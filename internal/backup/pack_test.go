package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// cloud e a nuvem falsa dos pacotes.
type cloud struct {
	files map[string][]byte
	err   error
	puts  int
}

func (c *cloud) put(_ context.Context, path, name string) error {
	if c.err != nil {
		return c.err
	}
	data, err := os.ReadFile(path)
	c.files[name] = data
	c.puts++
	return err
}

func (c *cloud) get(_ context.Context, name string) (io.ReadCloser, error) {
	data, ok := c.files[name]
	if !ok {
		return nil, ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (c *cloud) list(created time.Time) []File {
	var out []File
	for n := range c.files {
		out = append(out, File{Name: n, Created: created})
	}
	return out
}

type rig struct {
	t         *testing.T
	cloud     *cloud
	ix        *Index
	pub, priv string
	now       time.Time
	tmp       string
}

func newRig(t *testing.T) *rig {
	pub, priv, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	ix, err := LoadIndex(filepath.Join(tmp, "packs.json"), "pasta")
	if err != nil {
		t.Fatal(err)
	}
	// uma hora na frente: os arquivos do teste ja estao parados
	return &rig{t: t, cloud: &cloud{files: map[string][]byte{}}, ix: ix, pub: pub, priv: priv, now: time.Now().Add(time.Hour), tmp: tmp}
}

func (r *rig) copier() *Copier {
	return &Copier{Recipient: r.pub, Index: r.ix, Dir: filepath.Join(r.tmp, "packs"), Upload: r.cloud.put, Now: func() time.Time { return r.now }}
}

func (r *rig) backup(dir string, prev *Manifest) *Manifest {
	r.t.Helper()
	c := r.copier()
	m, err := c.Copy(context.Background(), "loja", []Source{{Name: "loja_dados", Dir: dir}}, prev, nil)
	if err == nil {
		err = c.Finish(context.Background())
	}
	if err != nil {
		r.t.Fatal(err)
	}
	// como o backup do dia: passa pelo JSON
	data, _ := json.Marshal(m)
	out := &Manifest{}
	if err := json.Unmarshal(data, out); err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *rig) restore(m *Manifest) string {
	r.t.Helper()
	dir := r.t.TempDir()
	if err := Restore(context.Background(), m, map[string]string{"loja_dados": dir}, r.priv, os.Geteuid() == 0, r.cloud.get); err != nil {
		r.t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, dir, name, data string) {
	t.Helper()
	p := filepath.Join(dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestVolumeVaiEVolta(t *testing.T) {
	r, dir := newRig(t), t.TempDir()
	write(t, dir, "fotos/a.jpg", "foto a")
	write(t, dir, "fotos/copia.jpg", "foto a") // mesmo conteudo: um so no pacote
	write(t, dir, "vazio", "")
	write(t, dir, "latin1-\xe7\xe3o.txt", "nome que nao e UTF-8")
	write(t, dir, "grande", strings.Repeat("x", 600<<10))
	os.Symlink("../../etc/passwd", filepath.Join(dir, "fotos", "link"))
	os.MkdirAll(filepath.Join(dir, "so-leitura"), 0o755)
	write(t, dir, "so-leitura/b", "b")
	os.Chmod(filepath.Join(dir, "so-leitura", "b"), 0o400)
	os.Chmod(filepath.Join(dir, "so-leitura"), 0o555)
	t.Cleanup(func() { os.Chmod(filepath.Join(dir, "so-leitura"), 0o755) })
	os.Chmod(filepath.Join(dir, "grande"), 0o755|os.ModeSetuid)
	syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600) // fica de fora, sem prender
	old := time.Unix(1700000000, 123456789)
	os.Chtimes(filepath.Join(dir, "fotos", "a.jpg"), old, old)
	os.Chtimes(filepath.Join(dir, "fotos"), old, old)
	os.Chmod(dir, 0o750)

	m := r.backup(dir, nil)
	for name, data := range r.cloud.files {
		if bytes.Contains(data, []byte("foto a")) || !IsPack(name) {
			t.Errorf("pacote %s sem criptografia ou com nome errado", name)
		}
	}
	got := r.restore(m)
	t.Cleanup(func() { os.Chmod(filepath.Join(got, "so-leitura"), 0o755) })
	seen := 0
	filepath.Walk(dir, func(p string, want os.FileInfo, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(dir, p)
		info, err := os.Lstat(filepath.Join(got, rel))
		if rel == "fifo" {
			if err == nil {
				t.Error("o fifo entrou no backup")
			}
			return nil
		}
		if err != nil {
			t.Errorf("%q: %v", rel, err)
			return nil
		}
		seen++
		if info.Mode() != want.Mode() {
			t.Errorf("%q: modo %v, era %v", rel, info.Mode(), want.Mode())
		}
		if want.Mode()&os.ModeSymlink != 0 {
			if l, _ := os.Readlink(filepath.Join(got, rel)); l != "../../etc/passwd" {
				t.Errorf("link %q", l)
			}
			return nil
		}
		if !info.ModTime().Equal(want.ModTime()) {
			t.Errorf("%q: data %v, era %v", rel, info.ModTime(), want.ModTime())
		}
		if want.Mode().IsRegular() {
			a, _ := os.ReadFile(p)
			b, _ := os.ReadFile(filepath.Join(got, rel))
			if !bytes.Equal(a, b) {
				t.Errorf("%q: conteudo diferente", rel)
			}
		}
		return nil
	})
	if seen != 10 {
		t.Errorf("conferiu %d itens", seen)
	}
}

func TestVolumeSoSobeOQueMudou(t *testing.T) {
	r, dir := newRig(t), t.TempDir()
	write(t, dir, "a", "conteudo a")
	write(t, dir, "b", "conteudo b")
	m1 := r.backup(dir, nil)
	m2 := r.backup(dir, m1)
	if r.cloud.puts != 1 {
		t.Fatalf("sem mudanca subiu de novo: %d envios", r.cloud.puts)
	}
	// sem mudar, nem le: a permissao tirada so falharia numa leitura
	write(t, dir, "c", "conteudo c")
	os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "a2")) // mudou de nome: o conteudo ja esta la
	m3 := r.backup(dir, m2)
	if r.cloud.puts != 2 || len(m3.Packs) != 2 {
		t.Fatalf("%d envios, pacotes %v", r.cloud.puts, m3.Packs)
	}
	var last *Pack
	for _, p := range r.ix.Packs {
		if last == nil || len(p.Blobs) < len(last.Blobs) {
			last = p
		}
	}
	if len(last.Blobs) != 1 {
		t.Errorf("o segundo pacote tem %d conteudos, so c e novo", len(last.Blobs))
	}
	// cada backup volta como era
	old, cur := r.restore(m1), r.restore(m3)
	if _, err := os.Stat(filepath.Join(old, "c")); err == nil {
		t.Error("o backup velho tem o arquivo novo")
	}
	if b, _ := os.ReadFile(filepath.Join(cur, "a2")); string(b) != "conteudo a" {
		t.Errorf("a2 = %q", b)
	}

	// chave trocada: a privada nova nao abre os pacotes velhos
	r.pub, r.priv, _ = NewKey()
	m4 := r.backup(dir, m3)
	if slices.Contains(m4.Packs, m1.Packs[0]) {
		t.Error("usou um pacote da chave antiga")
	}
	r.restore(m4)
}

// O arquivo que o app grava o tempo todo so e lido com ele pausado, e o
// envio espera o app voltar.
func TestVolumePausaSoProQueMudouHaPouco(t *testing.T) {
	r, dir := newRig(t), t.TempDir()
	r.now = time.Now() // tudo acabou de ser gravado
	write(t, dir, "banco.db", "antes")
	c := r.copier()
	c.PackSize = 1 // cada arquivo fecha um pacote
	paused, resumed := false, false
	c.Upload = func(ctx context.Context, path, name string) error {
		if paused && !resumed {
			t.Error("enviou com o app pausado")
		}
		return r.cloud.put(ctx, path, name)
	}
	m, err := c.Copy(context.Background(), "loja", []Source{{Name: "loja_dados", Dir: dir}}, nil,
		func(ctx context.Context) (context.Context, func() error, error) {
			if r.cloud.puts != 0 || c.cur != nil {
				t.Error("leu o arquivo quente com o app no ar")
			}
			write(t, dir, "banco.db", "depois")
			paused = true
			return ctx, func() error { resumed = true; return nil }, nil
		})
	if err != nil || !resumed || r.cloud.puts != 1 {
		t.Fatalf("err %v, voltou %v, envios %d", err, resumed, r.cloud.puts)
	}
	if b, _ := os.ReadFile(filepath.Join(r.restore(m), "banco.db")); string(b) != "depois" {
		t.Errorf("copiou %q", b)
	}
}

func TestVolumeFalhas(t *testing.T) {
	r, dir := newRig(t), t.TempDir()
	write(t, dir, "a", "conteudo")
	ctx := context.Background()
	srcs := []Source{{Name: "loja_dados", Dir: dir}}
	resumed := 0
	pause := func(ctx context.Context) (context.Context, func() error, error) {
		return ctx, func() error { resumed++; return nil }, nil
	}

	c := r.copier()
	c.Free = func() (uint64, error) { return 1 << 20, nil }
	if _, err := c.Copy(ctx, "loja", srcs, nil, pause); err == nil || !strings.Contains(err.Error(), "disco quase cheio") || resumed != 1 {
		t.Errorf("disco cheio: %v (voltou %d)", err, resumed)
	}
	if c.Err() != nil {
		t.Error("um conjunto que nao cabe impediu os outros")
	}

	// a pausa passou do limite: o app volta e a copia falha
	c = r.copier()
	cause := errors.New("passou do limite")
	_, err := c.Copy(ctx, "loja", srcs, nil, func(ctx context.Context) (context.Context, func() error, error) {
		fctx, cancel := context.WithCancelCause(ctx)
		cancel(cause)
		return fctx, func() error { resumed++; return nil }, nil
	})
	if !errors.Is(err, cause) || resumed != 2 {
		t.Errorf("limite: %v (voltou %d)", err, resumed)
	}
	c.Abort()

	// nuvem fora do ar: nada deste backup vale, e nao sobra no disco
	c = r.copier()
	r.cloud.err = errors.New("503")
	c.Copy(ctx, "loja", srcs, nil, pause)
	if err := c.Finish(ctx); err == nil || c.Err() == nil {
		t.Error("o envio falhou calado")
	}
	if left, _ := os.ReadDir(c.Dir); len(left) != 0 || len(r.ix.Packs) != 0 {
		t.Errorf("sobrou %v, indice %v", left, r.ix.Packs)
	}

	// pacote corrompido nao vira volume
	r.cloud.err = nil
	m := r.backup(dir, nil)
	m.Volumes[0].Entries[1].Hash = strings.Repeat("0", 64)
	if err := Restore(ctx, m, map[string]string{"loja_dados": t.TempDir()}, r.priv, false, r.cloud.get); err == nil || !strings.Contains(err.Error(), "faltam 1") {
		t.Errorf("conteudo que nao esta no pacote: %v", err)
	}
	// manifesto com caminho pra fora
	m = r.backup(dir, nil)
	m.Volumes[0].Entries[1].Path = "../fora"
	if err := Restore(ctx, m, map[string]string{"loja_dados": t.TempDir()}, r.priv, false, r.cloud.get); err == nil {
		t.Error("gravou fora do volume")
	}
}

func TestPacotesLimpeza(t *testing.T) {
	r, dir := newRig(t), t.TempDir()
	write(t, dir, "fica", strings.Repeat("f", 100))
	write(t, dir, "sai", strings.Repeat("s", 900))
	m1 := r.backup(dir, nil)
	b1, b2 := "cais-vps-2026-01-01_0300.tar.gz.age", "cais-vps-2026-01-02_0300.tar.gz.age"
	r.ix.Backups[b1] = m1.Packs
	os.Remove(filepath.Join(dir, "sai"))
	m2 := r.backup(dir, m1)
	r.ix.Backups[b2] = m2.Packs

	// 10% em uso: o que vale sobe num pacote novo
	r.ix.Retire([]*Manifest{m2})
	m3 := r.backup(dir, m2)
	if slices.Equal(m3.Packs, m1.Packs) {
		t.Fatal("o pacote quase vazio continua em uso")
	}
	b3 := "cais-vps-2026-01-03_0300.tar.gz.age"
	r.ix.Backups[b3] = m3.Packs

	old := r.now.Add(-72 * time.Hour)
	folder := func(backups ...string) []File {
		fs := r.cloud.list(old)
		for _, b := range backups {
			fs = append(fs, File{Name: b, Created: old})
		}
		return fs
	}
	if g := r.ix.Garbage(folder(b1, b2, b3), r.now); len(g) != 0 {
		t.Errorf("apagaria pacote em uso: %v", g)
	}
	// backup que o indice nao conhece: pode usar qualquer um
	if g := r.ix.Garbage(folder(b3, "cais-outra-2026-01-01_0300.tar.gz.age"), r.now); len(g) != 0 {
		t.Errorf("apagaria com um backup desconhecido: %v", g)
	}
	if g := r.ix.Garbage(folder(b3), r.now); len(g) != 1 || g[0].Name != m1.Packs[0] {
		t.Errorf("limpeza: %v", g)
	}
	if g := r.ix.Garbage(append(folder(b3), File{Name: packName(r.now), Created: r.now}), r.now); len(g) != 1 {
		t.Errorf("apagaria um pacote recente: %v", g)
	}

	// apagado na mao da nuvem: sobe de novo
	r.ix.Sync(nil)
	puts := r.cloud.puts
	r.backup(dir, m3)
	if r.cloud.puts == puts {
		t.Error("confiou num pacote que sumiu")
	}
}

func TestPacotesPequenosSeJuntam(t *testing.T) {
	r, dir := newRig(t), t.TempDir()
	var m *Manifest
	for i := range maxSmall + 1 {
		write(t, dir, fmt.Sprint("f", i), fmt.Sprint("conteudo ", i))
		m = r.backup(dir, m)
		r.ix.Backups[fmt.Sprintf("cais-vps-%d.tar.gz.age", i)] = m.Packs
	}
	if len(m.Packs) != maxSmall+1 {
		t.Fatalf("%d pacotes", len(m.Packs))
	}
	r.ix.Retire([]*Manifest{m})
	if m = r.backup(dir, m); len(m.Packs) != 1 {
		t.Errorf("continuam %d pacotes", len(m.Packs))
	}
	r.restore(m)
}
