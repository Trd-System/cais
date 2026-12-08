package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trdSystemDev/cais/internal/apps"
	"github.com/trdSystemDev/cais/internal/backup"
	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/databases"
	"github.com/trdSystemDev/cais/internal/fsx"
)

// RecoverRequest pede a recuperacao de uma VPS inteira, numa VPS nova.
type RecoverRequest struct {
	// Folder e a pasta de backups da VPS perdida (o nome) e File o backup;
	// sem File, so lista o que ha na nuvem.
	Folder string `json:"folder,omitempty"`
	File   string `json:"file,omitempty"`
	// Identity e a chave privada do backup: so passa pela memoria do daemon.
	Identity string `json:"identity,omitempty"`
}

// RecoverSource e a pasta de backups de uma VPS na nuvem.
type RecoverSource struct {
	Folder string        `json:"folder"`
	Files  []backup.File `json:"files"` // do mais novo pro mais velho
}

// RecoverResult e o que ha pra recuperar, ou o que voltou e o que nao.
type RecoverResult struct {
	Sources  []RecoverSource `json:"sources,omitempty"`
	Restored []string        `json:"restored,omitempty"`
	// Errors sao os itens que nao voltaram. Retry diz que rodar de novo
	// tenta so eles (o que ja voltou nao e tocado).
	Errors []string `json:"errors,omitempty"`
	Retry  bool     `json:"retry,omitempty"`
}

// recovery e o andamento no disco: uma recuperacao interrompida continua de
// onde parou.
type recovery struct {
	Folder string   `json:"folder"`
	File   string   `json:"file"`
	Done   []string `json:"done"`

	path string
}

func (r *recovery) did(item string) bool { return slices.Contains(r.Done, item) }

func (r *recovery) mark(item string) error {
	if item != "" {
		r.Done = append(r.Done, item)
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return err
	}
	return fsx.WriteAtomic(r.path, data, 0o600)
}

func (c *Core) recoveryPath() string { return filepath.Join(c.deps.BackupsDir, "recuperacao.json") }

// recovering diz se ha uma recuperacao pela metade.
func (c *Core) recovering() bool {
	_, err := os.Stat(c.recoveryPath())
	return err == nil
}

// RecoverBackup monta nesta VPS (nova, sem nada do cais) tudo o que o backup
// tem: o estado do cais, a infra, os bancos, os buckets, os volumes e os
// apps, com o deploy do commit que estava no ar. Um app so sobe depois de
// os dados dele voltarem.
func (c *Core) RecoverBackup(ctx context.Context, req RecoverRequest) (RecoverResult, error) {
	if !c.backup.mu.TryLock() {
		return RecoverResult{}, ErrBusy
	}
	defer c.backup.mu.Unlock()
	p := c.backupProvider()
	d, err := c.store(p)
	if err != nil {
		return RecoverResult{}, err
	}
	folders, err := d.Folders(ctx)
	if err != nil {
		return RecoverResult{}, err
	}
	if req.File == "" {
		var res RecoverResult
		for _, f := range folders {
			files, err := listBackups(ctx, d, f.ID)
			if err != nil {
				return RecoverResult{}, err
			}
			if len(files) > 0 {
				res.Sources = append(res.Sources, RecoverSource{Folder: f.Name, Files: files})
			}
		}
		return res, nil
	}

	rec := &recovery{Folder: req.Folder, File: req.File, path: c.recoveryPath()}
	resuming := false
	if data, err := os.ReadFile(rec.path); err == nil {
		if err := json.Unmarshal(data, rec); err != nil {
			return RecoverResult{}, err
		}
		if rec.File != req.File {
			return RecoverResult{}, fmt.Errorf("ha uma recuperacao do backup %s pela metade: continue com ele", rec.File)
		}
		resuming = true
	} else if err := c.checkEmpty(ctx); err != nil {
		return RecoverResult{}, err
	}

	l := c.deps.Logger.With("acao", "recuperacao", "arquivo", req.File)
	l.Warn("recuperacao da VPS comecou", "continuando", resuming)
	began := time.Now()
	c.backup.recovering.Store(true) // o deploy automatico espera
	c.update(func(s *State) { s.Backup.Running, s.Backup.Step = true, "baixando o backup" })
	defer func() {
		c.backup.recovering.Store(false)
		c.update(func(s *State) { s.Backup.Running, s.Backup.Step = false, "" })
		c.RefreshBackup(context.Background())
		c.CheckStacks(context.Background())
		c.CheckApps(context.Background())
	}()

	cb, err := c.openCloud(ctx, d, matchFolder(folders, req), req.File, req.Identity)
	if err != nil {
		return RecoverResult{}, err
	}
	defer cb.Close()
	res, err := c.recoverFrom(ctx, p, cb, rec, resuming)
	took := time.Since(began).Round(time.Second)
	if err != nil {
		l.Error("recuperacao parou", "duracao", took, "erro", err)
		return res, err
	}
	l.Info("recuperacao terminou", "duracao", took, "itens", len(res.Restored), "erros", len(res.Errors))
	return res, nil
}

// matchFolder sao os ids das pastas em que o backup pode estar: a pedida ou,
// sem ela, todas. No Google Drive duas pastas podem ter o mesmo nome.
func matchFolder(folders []backup.File, req RecoverRequest) []string {
	var ids []string
	for _, f := range folders {
		if req.Folder == "" || f.Name == req.Folder {
			ids = append(ids, f.ID)
		}
	}
	return ids
}

// checkEmpty recusa a recuperacao por cima de uma VPS em uso.
func (c *Core) checkEmpty(ctx context.Context) error {
	const only = "a recuperacao e so pra uma VPS nova: "
	if list, err := c.appManager().List(); err != nil {
		return err
	} else if len(list) > 0 {
		return fmt.Errorf(only+"esta tem %d apps (pra voltar um banco ou volume, use cais backup restore)", len(list))
	}
	names, err := c.secretStore().List()
	if err != nil {
		return err
	}
	for _, n := range names {
		if strings.HasPrefix(n, "db_") {
			return errors.New(only + "esta tem databases criados pelo cais")
		}
	}
	infra := []string{"postgres", "mysql", setGarage}
	for _, st := range infra {
		if c.stackEverUp(st) {
			return errors.New(only + "o " + st + " ja subiu nesta")
		}
	}
	vols, err := c.deps.Volumes.Volumes(ctx)
	if err != nil {
		return err
	}
	for _, v := range vols {
		if slices.Contains(infra, v.Project()) {
			return fmt.Errorf(only+"ja existe o volume %s no docker, com dados de antes", v.Name)
		}
	}
	return nil
}

// recoverFrom faz os passos na ordem em que um depende do outro. O erro
// devolvido para tudo (estado, infra); o que e de um app so vai pra
// res.Errors.
func (c *Core) recoverFrom(ctx context.Context, provider string, cb *cloudBackup, rec *recovery, resuming bool) (res RecoverResult, err error) {
	stage := filepath.Join(c.deps.BackupsDir, "recuperacao")
	if err := os.RemoveAll(stage); err != nil {
		return res, err
	}
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return res, err
	}
	defer os.RemoveAll(stage)
	sets, dumps, err := unpackBackup(cb, stage)
	if err != nil {
		return res, err
	}
	if !resuming {
		vols, err := c.deps.Volumes.Volumes(ctx)
		if err != nil {
			return res, err
		}
		for _, m := range sets {
			for _, v := range m.Volumes {
				for _, h := range vols {
					if h.Name == v.Name && m.Set != setProxy {
						return res, fmt.Errorf("ja existe o volume %s no docker desta VPS: a recuperacao nao passa por cima dele", v.Name)
					}
				}
			}
		}
	}
	// step roda um passo uma vez so, mesmo continuando
	step := func(item, desc string, fn func() error) error {
		if rec.did(item) {
			return nil
		}
		c.backupStep(desc)
		if err := fn(); err != nil {
			return err
		}
		res.Restored = append(res.Restored, item)
		return rec.mark(item)
	}

	// 1. estado do cais, menos os apps (cada um entra quando os dados dele
	// ja voltaram)
	if err := step("estado", "devolvendo o estado do cais", func() error { return c.recoverState(stage, provider, rec) }); err != nil {
		return res, fmt.Errorf("estado do cais: %w", err)
	}
	// 2. buckets e certificados, antes de a infra subir com eles vazios
	for _, set := range []string{setProxy, setGarage} {
		if m := sets[set]; m != nil {
			if err := step("volumes/"+set, "devolvendo os volumes do "+set, func() error { return c.restoreSet(ctx, m, cb, true) }); err != nil {
				return res, fmt.Errorf("volumes do %s: %w", set, err)
			}
		}
	}
	// 3. infra
	if err := step("infra", "subindo a infra", func() error { _, err := c.RunSetup(ctx); return err }); err != nil {
		return res, fmt.Errorf("infra (corrija e rode de novo: continua daqui): %w", err)
	}
	// 4. bancos e volumes dos apps
	failed := map[string]bool{}
	try := func(item, desc string, fn func() error) {
		if err := step(item, desc, fn); err != nil {
			failed[item] = true
			res.Retry = true
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", item, err))
		}
	}
	if err := c.recoverDBs(ctx, cb, dumps, try); err != nil {
		return res, err
	}
	// banco que falhou no dump daquele dia: o app entra, mas sem deploy
	dbs, err := c.backupDBs()
	if err != nil {
		return res, err
	}
	missing := map[string]bool{}
	for _, db := range dbs {
		if id := db.Engine + "/" + db.Name; !slices.Contains(dumps, id) {
			missing[id] = true
			res.Errors = append(res.Errors, id+": nao esta neste backup (o dump falhou naquele dia). Traga de um anterior: cais backup restore <backup> "+id)
		}
	}
	for _, set := range sortedSets(sets) {
		if set != setProxy && set != setGarage {
			try("volumes/"+set, "devolvendo os volumes de "+set, func() error { return c.restoreSet(ctx, sets[set], cb, true) })
		}
	}
	// 5. apps
	if err := c.recoverApps(ctx, filepath.Join(stage, "state", "data", "apps"), failed, missing, &res, step); err != nil {
		return res, err
	}
	if res.Retry {
		return res, nil
	}
	return res, fsx.Remove(rec.path)
}

func sortedSets(sets map[string]*backup.Manifest) []string {
	var out []string
	for s := range sets {
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// unpackBackup extrai o estado em stage e devolve os manifestos dos volumes
// e os databases que o backup tem.
func unpackBackup(cb *cloudBackup, stage string) (map[string]*backup.Manifest, []string, error) {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	r, err := cb.open()
	if err != nil {
		return nil, nil, err
	}
	defer r.Close()
	var dumps []string
	if _, err := backup.Extract(r.Reader, root, func(name string) bool {
		if db, ok := dumpName(name); ok {
			dumps = append(dumps, db)
		}
		_, manifest := backup.ManifestName(name)
		return manifest || strings.HasPrefix(name, "state/")
	}); err != nil {
		return nil, nil, fmt.Errorf("lendo o backup: %w", err)
	}
	sets := map[string]*backup.Manifest{}
	files, _ := filepath.Glob(filepath.Join(stage, "volumes", "*.json"))
	for _, f := range files {
		m := &backup.Manifest{}
		data, err := os.ReadFile(f)
		if err == nil {
			err = json.Unmarshal(data, m)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("lendo os volumes do backup: %w", err)
		}
		sets[m.Set] = m
	}
	return sets, dumps, nil
}

// recoverState poe a config e o /var/lib/cais do backup no lugar, menos os
// apps. O login da nuvem desta VPS fica: e com ele que o resto baixa.
func (c *Core) recoverState(stage, provider string, rec *recovery) error {
	etc, data := filepath.Join(stage, "state", "etc"), filepath.Join(stage, "state", "data")
	file := filepath.Join(etc, filepath.Base(c.deps.ConfigPath))
	cfg, err := config.Load(file)
	if err != nil {
		return err
	}
	cfg.Backup.Provider = provider
	if provider == backup.ProviderGoogle {
		cfg.Backup.Provider = ""
	}
	if err := config.Save(file, cfg); err != nil {
		return err
	}
	// a partir daqui a VPS nao esta mais vazia: anota pra poder continuar
	if err := rec.mark(""); err != nil {
		return err
	}
	for _, s := range []string{secretDriveToken, secretOneDriveToken} {
		if _, err := c.secretStore().Get(s); err == nil {
			os.Remove(filepath.Join(data, "secrets", s))
		}
	}
	if err := copyTree(data, c.deps.DataDir, "apps", "update", "backups"); err != nil {
		return err
	}
	return copyTree(etc, filepath.Dir(c.deps.ConfigPath))
}

// copyTree copia from por cima de to, com as permissoes; skip sao entradas
// da raiz que ficam de fora.
func copyTree(from, to string, skip ...string) error {
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		if slices.Contains(skip, rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, info.Mode().Perm())
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return fsx.WriteAtomic(dst, data, info.Mode().Perm())
	})
}

// recoverDBs devolve os databases numa leitura so do backup.
func (c *Core) recoverDBs(ctx context.Context, cb *cloudBackup, dumps []string, try func(item, desc string, fn func() error)) error {
	if len(dumps) == 0 {
		return nil
	}
	r, err := cb.open()
	if err != nil {
		return err
	}
	defer r.Close()
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lendo o backup: %w", err)
		}
		if db, ok := dumpName(h.Name); ok {
			try(db, "devolvendo o banco "+db, func() error { return c.restoreDB(ctx, db, r) })
		}
	}
}

// recoverApps poe cada app no lugar e faz o deploy do commit que estava no
// ar. App com banco ou volume que nao voltou fica de fora: subiria vazio e
// gravaria por cima do que ainda falta. Deploy que falha nao repete aqui: o
// app ja esta no cais, com os dados.
func (c *Core) recoverApps(ctx context.Context, from string, failed, missing map[string]bool, res *RecoverResult, step func(item, desc string, fn func() error) error) error {
	list, err := apps.Manager{Root: from}.List()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, a := range list {
		miss, hold := "", ""
		if failed["volumes/"+a.Name] {
			miss = "os volumes dele"
		}
		for _, l := range a.Databases {
			if failed[l.Engine+"/"+l.Name] {
				miss = "o banco " + l.Engine + "/" + l.Name
			}
			if missing[l.Engine+"/"+l.Name] {
				hold = l.Engine + "/" + l.Name
			}
		}
		if miss != "" {
			res.Errors = append(res.Errors, fmt.Sprintf("app %s: espera %s", a.Name, miss))
			continue
		}
		var deployErr error
		err := step("app "+a.Name, "deploy de "+a.Name, func() error {
			dir := filepath.Join(c.deps.AppsDir, a.Name)
			if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
				if err := os.MkdirAll(c.deps.AppsDir, 0o700); err != nil {
					return err
				}
				if err := fsx.Rename(filepath.Join(from, a.Name), dir); err != nil {
					return err
				}
			}
			if a.Commit != "" && hold == "" {
				_, deployErr = c.DeployApp(ctx, a.Name, a.Commit)
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("app %s: %w", a.Name, err)
		}
		if hold != "" {
			res.Errors = append(res.Errors, fmt.Sprintf("app %s: sem deploy ate o banco %s voltar", a.Name, hold))
		}
		if deployErr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("app %s: o deploy falhou (o app e os dados voltaram; faca o deploy de novo): %v", a.Name, deployErr))
		}
	}
	return nil
}

// listBackups sao os backups de uma pasta, do mais novo pro mais velho.
func listBackups(ctx context.Context, d backup.Store, folder string) ([]backup.File, error) {
	files, err := d.List(ctx, folder)
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(f backup.File) bool { return !backup.IsBackup(f.Name) })
	slices.Reverse(files)
	return files, nil
}

// dumpName e o database de uma entrada postgres/<db>.sql ou mysql/<db>.sql.
func dumpName(name string) (string, bool) {
	engine, file, _ := strings.Cut(name, "/")
	db, ok := strings.CutSuffix(file, ".sql")
	if !ok || engine != databases.Postgres && engine != databases.MySQL || strings.Contains(db, "/") {
		return "", false
	}
	return engine + "/" + db, true
}
