package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Os arquivos dos volumes vao em pacotes separados do backup do dia: um
// tar.gz.age com os conteudos novos, cada um com o SHA-256 no nome. O backup
// do dia leva o Manifest, que diz em que pacote esta cada arquivo: so o que
// mudou sobe de novo.
const packPrefix = "dados-"

// packName e um nome novo de pacote.
func packName(now time.Time) string {
	var b [6]byte
	rand.Read(b[:])
	return packPrefix + now.Format("2006-01-02") + "-" + hex.EncodeToString(b[:]) + ".tar.gz.age"
}

// IsPack diz se o arquivo da pasta e um pacote de volumes.
func IsPack(name string) bool {
	return strings.HasPrefix(name, packPrefix) && strings.HasSuffix(name, ".tar.gz.age") && !strings.ContainsAny(name, `/\`)
}

// packSize e quando um pacote fecha e o proximo comeca.
const packSize = 256 << 20

// diskReserve e o que fica livre no disco durante a copia: encher o disco
// derrubaria os bancos.
const diskReserve = 1 << 30

// Source e um volume a copiar.
type Source struct {
	Name   string
	Labels map[string]string
	Dir    string // a pasta dos dados no host
}

// Copier copia volumes: descobre o que mudou, junta os conteudos novos em
// pacotes e os envia. Um Copier por backup.
type Copier struct {
	Recipient string
	Index     *Index
	// Dir e a pasta (do root) dos pacotes antes do envio.
	Dir string
	// Upload envia o arquivo path pra nuvem com o nome name.
	Upload func(ctx context.Context, path, name string) error
	// Free e o espaco livre no disco de Dir (nil: nao confere).
	Free func() (uint64, error)
	Now  func() time.Time
	// PackSize troca o tamanho dos pacotes nos testes.
	PackSize int64

	where map[string]string // conteudo -> pacote que serve
	cur   *openPack
	held  bool // containers pausados: nada de envio agora
	queue []*openPack
	sent  int64
	err   error // envio ou disco que falhou: nada mais entra
}

type openPack struct {
	name, path string
	f          *os.File
	w          *Writer
	pack       *Pack
	bytes      int64
}

// Sent e quanto ja subiu em pacotes.
func (c *Copier) Sent() int64 { return c.sent }

// Err e o que impediu os pacotes de subir: sem eles nenhum manifesto deste
// backup vale.
func (c *Copier) Err() error { return c.err }

// Copy copia um conjunto de volumes em duas passadas. A primeira, com o app
// no ar, le e envia o que esta parado; a segunda, depois de pause, so o que
// mudou ha pouco, entao a pausa e curta mesmo com muito dado. O envio do que
// ela copiou fica pra depois de resume. prev e o manifesto do ultimo backup
// (nil: nenhum). pause nil copia sem pausar.
func (c *Copier) Copy(ctx context.Context, set string, srcs []Source, prev *Manifest, pause func(context.Context) (context.Context, func() error, error)) (*Manifest, error) {
	if c.err != nil {
		return nil, c.err
	}
	if c.where == nil {
		c.where = c.Index.lookup(c.Recipient)
	}
	known := make([]map[Name]Entry, len(srcs))
	for i, s := range srcs {
		known[i] = map[Name]Entry{}
		if prev == nil {
			continue
		}
		for _, v := range prev.Volumes {
			if v.Name == s.Name {
				for _, e := range v.Entries {
					known[i][e.Path] = e
				}
			}
		}
	}
	for i, s := range srcs {
		entries, err := c.scan(ctx, s, known[i], true)
		if err != nil {
			return nil, err
		}
		known[i] = make(map[Name]Entry, len(entries))
		for _, e := range entries {
			known[i][e.Path] = e
		}
	}

	resume := func() error { return nil }
	frozen := ctx
	if pause != nil {
		var err error
		if frozen, resume, err = pause(ctx); err != nil {
			return nil, err
		}
		c.held = true
	}
	m := &Manifest{Set: set, At: c.Now()}
	err := func() error {
		for i, s := range srcs {
			entries, err := c.scan(frozen, s, known[i], false)
			if err != nil {
				return err
			}
			m.Volumes = append(m.Volumes, Volume{Name: s.Name, Labels: s.Labels, Entries: entries})
		}
		return nil
	}()
	c.held = false
	if rerr := resume(); rerr != nil {
		err = errors.Join(err, rerr)
	}
	for _, p := range c.queue {
		c.send(ctx, p)
	}
	c.queue = nil
	if err = errors.Join(err, c.err); err != nil {
		return nil, err
	}
	c.locate(m)
	return m, nil
}

// locate preenche em que pacote esta cada arquivo.
func (c *Copier) locate(m *Manifest) {
	at := map[string]int{}
	for _, v := range m.Volumes {
		for i := range v.Entries {
			e := &v.Entries[i]
			if e.Hash == "" {
				continue
			}
			p := c.where[e.Hash]
			n, ok := at[p]
			if !ok {
				n = len(m.Packs)
				at[p] = n
				m.Packs = append(m.Packs, p)
			}
			e.Pack = n
		}
	}
}

// scan le a arvore de um volume e guarda o que ainda nao esta em nenhum
// pacote. hot: o app esta no ar; arquivo que mudou ha pouco fica pra
// passada com ele pausado.
func (c *Copier) scan(ctx context.Context, s Source, known map[Name]Entry, hot bool) ([]Entry, error) {
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, fmt.Errorf("volume %s: %w", s.Name, err)
	}
	defer root.Close()
	var out []Entry
	err = walk(root, ".", func(p string, info fs.FileInfo) error {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		e := Entry{Path: Name(p), Mode: unixMode(info.Mode()), MTime: info.ModTime().UnixNano(), Seen: c.Now().UnixNano()}
		statEntry(&e, info)
		switch {
		case info.IsDir():
			e.Type = TypeDir
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := root.Readlink(p)
			if err != nil {
				return skipGone(err)
			}
			e.Type, e.Link = TypeLink, Name(link)
		case !info.Mode().IsRegular():
			return nil // socket, fifo, device
		default:
			e.Size = info.Size()
			if prev, ok := known[e.Path]; ok && e.same(prev) {
				e.Hash, e.Seen = prev.Hash, prev.Seen
				if e.Size == 0 || c.where[e.Hash] != "" {
					break
				}
			}
			if e.Size == 0 {
				break
			}
			if hot && e.Seen-e.CTime < int64(settled) {
				return nil
			}
			hash, err := c.store(ctx, root, p, e.Size)
			// no ar, qualquer tropeco (mudou, sumiu, virou outra coisa) fica
			// pra passada com o app pausado; pausado, e erro
			if os.IsNotExist(err) || err != nil && hot && c.err == nil && ctx.Err() == nil {
				return nil
			}
			if err != nil {
				return fmt.Errorf("volume %s: %s: %w", s.Name, p, err)
			}
			e.Hash = hash
		}
		out = append(out, e)
		return nil
	})
	return out, err
}

func skipGone(err error) error {
	if os.IsNotExist(err) || errors.Is(err, fs.ErrInvalid) {
		return nil
	}
	return err
}

// errChanged e o arquivo que mudou enquanto era lido.
var errChanged = errors.New("mudou durante a copia (algo fora do app grava no volume?)")

// store devolve o SHA-256 do arquivo e, se o conteudo ainda nao esta em
// nenhum pacote, o guarda.
func (c *Copier) store(ctx context.Context, root *os.Root, path string, size int64) (string, error) {
	f, err := root.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return "", err
	} else if !info.Mode().IsRegular() || info.Size() != size {
		return "", errChanged
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(ctxReader{ctx, f}, size+1))
	if err != nil {
		return "", err
	}
	if n != size {
		return "", errChanged
	}
	hash := hex.EncodeToString(h.Sum(nil))
	if c.where[hash] != "" {
		return hash, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	p, err := c.room(ctx, size)
	if err != nil {
		return "", err
	}
	got, err := p.w.addBlob(hash, size, ctxReader{ctx, f})
	if err != nil {
		// leitura que falhou nao estraga o pacote; escrita sim
		var we *writeError
		if errors.As(err, &we) {
			c.err = err
		}
		return "", err
	}
	if got != hash {
		return "", errChanged
	}
	p.pack.Blobs[hash] = size
	p.bytes += size
	c.where[hash] = p.name
	if p.bytes >= c.packSize() {
		err = c.closePack(ctx)
	}
	return hash, err
}

func (c *Copier) packSize() int64 {
	if c.PackSize > 0 {
		return c.PackSize
	}
	return packSize
}

// room devolve o pacote aberto com lugar no disco pra size bytes.
func (c *Copier) room(ctx context.Context, size int64) (*openPack, error) {
	if c.err != nil {
		return nil, c.err
	}
	full := func() (bool, error) {
		if c.Free == nil {
			return false, nil
		}
		free, err := c.Free()
		return err == nil && free < uint64(size)+diskReserve, err
	}
	low, err := full()
	if low && !c.held && c.cur != nil {
		// o que ja esta no pacote sobe e sai do disco
		if err := c.closePack(ctx); err != nil {
			return nil, err
		}
		low, err = full()
	}
	if err != nil {
		return nil, err
	}
	if low {
		return nil, fmt.Errorf("disco quase cheio: o arquivo (%d MB) passa pelo disco da VPS antes de subir", size>>20)
	}
	if c.cur != nil {
		return c.cur, nil
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return nil, err
	}
	name := packName(c.Now())
	p := &openPack{name: name, path: filepath.Join(c.Dir, name), pack: &Pack{Recipient: c.Recipient, Created: c.Now(), Blobs: map[string]int64{}}}
	if p.f, err = os.OpenFile(p.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err != nil {
		return nil, err
	}
	// os containers podem estar pausados: rapido antes de pequeno
	if p.w, err = newWriter(p.f, c.Recipient, c.Dir, c.Now(), gzip.BestSpeed); err != nil {
		p.f.Close()
		os.Remove(p.path)
		return nil, err
	}
	c.cur = p
	return p, nil
}

// closePack fecha o pacote aberto e o envia (ou deixa na fila, com os
// containers pausados).
func (c *Copier) closePack(ctx context.Context) error {
	p := c.cur
	if p == nil {
		return c.err
	}
	c.cur = nil
	if err := errors.Join(p.w.Close(), p.f.Close()); err != nil {
		os.Remove(p.path)
		c.err = err
		return err
	}
	if c.held {
		c.queue = append(c.queue, p)
		return nil
	}
	c.send(ctx, p)
	return c.err
}

func (c *Copier) send(ctx context.Context, p *openPack) {
	defer os.Remove(p.path)
	if c.err != nil || len(p.pack.Blobs) == 0 {
		return
	}
	info, err := os.Stat(p.path)
	if err == nil {
		err = c.Upload(ctx, p.path, p.name)
	}
	if err != nil {
		c.err = fmt.Errorf("enviando os arquivos dos volumes: %w", err)
		return
	}
	p.pack.Size = info.Size()
	c.sent += p.pack.Size
	c.Index.Packs[p.name] = p.pack
	// gravado a cada pacote: um backup cortado no meio continua de onde parou
	if err := c.Index.Save(); err != nil {
		c.err = err
	}
}

// Finish envia o pacote que ficou aberto. So depois dele os manifestos
// valem.
func (c *Copier) Finish(ctx context.Context) error { return c.closePack(ctx) }

// Abort larga o que nao subiu.
func (c *Copier) Abort() {
	if c.cur != nil {
		c.cur.f.Close()
		os.Remove(c.cur.path)
		c.cur = nil
	}
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := context.Cause(r.ctx); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// writeError e a falha ao escrever no arquivo do backup (disco).
type writeError struct{ err error }

func (e *writeError) Error() string { return e.err.Error() }
func (e *writeError) Unwrap() error { return e.err }

// addBlob grava size bytes de r com o nome name e devolve o SHA-256 do que
// entrou. Se r acaba antes ou falha, o resto vai com zeros: o pacote
// continua valido e o conteudo errado e recusado pelo hash.
func (b *Writer) addBlob(name string, size int64, r io.Reader) (string, error) {
	if err := b.tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: b.now, Typeflag: tar.TypeReg}); err != nil {
		return "", &writeError{err}
	}
	h := sha256.New()
	buf := make([]byte, 256<<10)
	var readErr error
	for left := size; left > 0; {
		chunk := buf[:min(int64(len(buf)), left)]
		n := len(chunk)
		if readErr == nil {
			n, readErr = io.ReadFull(r, chunk)
			if readErr != nil {
				clear(chunk[n:])
				n = len(chunk)
			}
		} else {
			clear(chunk)
		}
		h.Write(chunk[:n])
		if _, err := b.tw.Write(chunk[:n]); err != nil {
			return "", &writeError{err}
		}
		left -= int64(n)
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return "", readErr
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
