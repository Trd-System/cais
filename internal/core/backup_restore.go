package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trdSystemDev/cais/internal/backup"
	"github.com/trdSystemDev/cais/internal/databases"
)

// RestoreRequest pede a volta de databases e volumes de um backup na nuvem.
type RestoreRequest struct {
	// File e o nome do backup no destino atual (BackupFiles).
	File string `json:"file"`
	// Identity e a chave privada do backup (AGE-SECRET-KEY-...): so passa
	// pela memoria do daemon durante o restore.
	Identity string `json:"identity"`
	// Items sao os que voltam: engine/database ou volumes/<app>
	// (volumes/garage sao os buckets, todos juntos); vazio so lista o que o
	// backup tem.
	Items []string `json:"items,omitempty"`
}

// RestoreResult e o que o backup tem e o que voltou.
type RestoreResult struct {
	Available []string `json:"available"`
	Restored  []string `json:"restored,omitempty"`
}

// RestoreBackup baixa o backup, abre com a chave e devolve cada database
// pedido ao estado do backup: o database atual e apagado (as conexoes
// abertas caem) e recriado com o mesmo usuario e senha antes do dump
// entrar. O database tem que existir no cais (a senha do usuario e a dele).
// Os volumes de um app voltam todos juntos (restoreSet).
func (c *Core) RestoreBackup(ctx context.Context, req RestoreRequest) (RestoreResult, error) {
	if len(req.Items) == 0 { // so lista o que o backup tem: nada muda
		return c.restoreBackup(ctx, req)
	}
	// a chave (req.Identity) nunca vai pro log
	l := c.deps.Logger.With("acao", "restore", "arquivo", req.File, "itens", strings.Join(req.Items, ","))
	l.Warn("restore comecou: os itens pedidos serao substituidos")
	began := time.Now()
	res, err := c.restoreBackup(ctx, req)
	took := time.Since(began).Round(time.Millisecond)
	if err != nil {
		l.Error("restore falhou", "duracao", took, "restaurados", strings.Join(res.Restored, ","), "erro", err)
	} else {
		l.Info("restore terminou", "duracao", took, "restaurados", strings.Join(res.Restored, ","))
	}
	return res, err
}

func (c *Core) restoreBackup(ctx context.Context, req RestoreRequest) (RestoreResult, error) {
	if !c.backup.mu.TryLock() {
		return RestoreResult{}, ErrBusy
	}
	defer c.backup.mu.Unlock()
	defer c.backupStep("")
	want := map[string]bool{}
	for _, item := range req.Items {
		kind, name, ok := strings.Cut(item, "/")
		if !ok {
			return RestoreResult{}, fmt.Errorf("%q: use engine/database (ex: postgres/loja) ou volumes/<app> (volumes/garage sao os buckets)", item)
		}
		if kind != "volumes" {
			if _, _, err := c.dbCredentials(kind, name); err != nil {
				return RestoreResult{}, err
			}
		} else if name != setGarage && name != setProxy {
			if _, err := c.appManager().Get(name); err != nil {
				return RestoreResult{}, fmt.Errorf("volumes/%s: %w", name, err)
			}
		}
		want[item] = true
	}
	p := c.backupProvider()
	d, err := c.store(p)
	if err != nil {
		return RestoreResult{}, err
	}
	disk := c.loadBackupDisk()
	folder, _ := disk.at(p)
	c.backupStep("baixando o backup")
	folders := []string{*folder}
	if *folder == "" || !c.hasBackup(ctx, d, *folder, req.File) {
		// de outra pasta da conta: a da VPS de onde esta foi recuperada
		all, err := d.Folders(ctx)
		if err != nil {
			return RestoreResult{}, err
		}
		for _, f := range all {
			folders = append(folders, f.ID)
		}
	}
	cb, err := c.openCloud(ctx, d, folders, req.File, req.Identity)
	if err != nil {
		return RestoreResult{}, err
	}
	defer cb.Close()
	r, err := cb.open()
	if err != nil {
		return RestoreResult{}, err
	}
	defer r.Close()
	var res RestoreResult
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return res, fmt.Errorf("lendo o backup: %w", err)
		}
		item, isDB := dumpName(h.Name)
		if !isDB {
			set, ok := backup.ManifestName(h.Name)
			if !ok {
				continue
			}
			item = "volumes/" + set
		}
		res.Available = append(res.Available, item)
		if !want[item] {
			continue
		}
		c.backupStep("restaurando " + item)
		if isDB {
			err = c.restoreDB(ctx, item, r)
		} else {
			m := &backup.Manifest{}
			if err = json.NewDecoder(r).Decode(m); err == nil && "volumes/"+m.Set != item {
				err = errors.New("manifesto de outro app")
			}
			if err == nil {
				err = c.restoreSet(ctx, m, cb, false)
			}
		}
		if err != nil {
			return res, fmt.Errorf("%s: %w", item, err)
		}
		res.Restored = append(res.Restored, item)
		delete(want, item)
	}
	if len(want) > 0 {
		return res, fmt.Errorf("o backup nao tem %s", strings.Join(slices.Sorted(maps.Keys(want)), ", "))
	}
	return res, nil
}

func (c *Core) hasBackup(ctx context.Context, d backup.Store, folder, name string) bool {
	files, err := d.List(ctx, folder)
	return err == nil && slices.ContainsFunc(files, func(f backup.File) bool { return f.Name == name })
}

// cloudBackup e um backup baixado da nuvem, com os pacotes dos volumes a um
// download de distancia.
type cloudBackup struct {
	d        backup.Store
	files    map[string]string // nome -> id, da pasta do backup
	dir      string
	path     string
	identity string
}

// openCloud acha o backup numa das pastas, baixa e confere a chave.
func (c *Core) openCloud(ctx context.Context, d backup.Store, folders []string, name, identity string) (*cloudBackup, error) {
	if !backup.IsBackup(name) || strings.ContainsAny(name, `/\`) {
		return nil, fmt.Errorf("%q nao e um backup do cais", name)
	}
	cb := &cloudBackup{d: d, dir: filepath.Join(c.deps.BackupsDir, "restore"), identity: identity}
	for _, folder := range folders {
		if folder == "" {
			continue
		}
		files, err := d.List(ctx, folder)
		if err != nil {
			return nil, err
		}
		ids := map[string]string{}
		for _, f := range files {
			ids[f.Name] = f.ID
		}
		if ids[name] != "" {
			cb.files = ids
			break
		}
	}
	if cb.files == nil {
		return nil, fmt.Errorf("backup %s nao encontrado na nuvem", name)
	}
	os.RemoveAll(cb.dir)
	if err := os.MkdirAll(cb.dir, 0o700); err != nil {
		return nil, err
	}
	path, err := cb.download(ctx, name)
	if err == nil {
		cb.path = path
		var r *openBackup
		if r, err = cb.open(); err == nil {
			r.Close()
		}
	}
	if err != nil {
		cb.Close()
		return nil, err
	}
	return cb, nil
}

func (b *cloudBackup) Close() { os.RemoveAll(b.dir) }

// download baixa um arquivo da pasta, com novas tentativas (rede instavel:
// uma recuperacao baixa muitos).
func (b *cloudBackup) download(ctx context.Context, name string) (string, error) {
	id := b.files[name]
	if id == "" {
		return "", fmt.Errorf("%s nao esta mais na nuvem", name)
	}
	path := filepath.Join(b.dir, name)
	var err error
	for i := 0; i < 3; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(uploadRetryDelay):
			}
		}
		var f *os.File
		if f, err = os.Create(path); err != nil {
			return "", err
		}
		if err = errors.Join(b.d.Get(ctx, id, f), f.Close()); err == nil {
			return path, nil
		}
	}
	os.Remove(path)
	return "", fmt.Errorf("baixando %s: %w", name, err)
}

// pack baixa um pacote dos volumes; fechar apaga o arquivo.
func (b *cloudBackup) pack(ctx context.Context, name string) (io.ReadCloser, error) {
	path, err := b.download(ctx, name)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	os.Remove(path) // o arquivo aberto continua legivel e nao sobra no disco
	return f, nil
}

// openBackup e uma leitura do backup do comeco.
type openBackup struct {
	*backup.Reader
	f *os.File
}

func (b *cloudBackup) open() (*openBackup, error) {
	f, err := os.Open(b.path)
	if err != nil {
		return nil, err
	}
	r, err := backup.NewReader(f, b.identity)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &openBackup{r, f}, nil
}

func (o *openBackup) Close() { o.Reader.Close(); o.f.Close() }

func (c *Core) restoreDB(ctx context.Context, db string, dump io.Reader) error {
	engine, name, _ := strings.Cut(db, "/")
	_, pw, err := c.dbCredentials(engine, name)
	if err != nil {
		return err
	}
	e, _ := databases.Get(engine)
	if err := databases.Drop(ctx, c.deps.ExecInput, e, name); err != nil {
		return err
	}
	if err := databases.Provision(ctx, c.deps.ExecInput, e, name, []byte(pw), nil); err != nil {
		return err
	}
	cmd, err := databases.RestoreCommand(e, name)
	if err != nil {
		return err
	}
	return c.deps.ExecStream(ctx, e.Container, dump, io.Discard, cmd...)
}
