package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/trdSystemDev/cais/internal/backup"
	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/docker"
	"github.com/trdSystemDev/cais/internal/fsx"
	"github.com/trdSystemDev/cais/internal/sysstat"
)

// VolumeDocker e o que o backup dos volumes usa do docker.
type VolumeDocker interface {
	Volumes(ctx context.Context) ([]docker.Volume, error)
	CreateVolume(ctx context.Context, name string, labels map[string]string) (docker.Volume, error)
	VolumeUsers(ctx context.Context, volumes []string) ([]string, error)
	Pause(ctx context.Context, ids []string) error
	Unpause(ctx context.Context, ids []string) error
	StopContainers(ctx context.Context, ids []string) error
	StartContainers(ctx context.Context, ids []string) error
}

// Conjuntos da infra que entram no backup como volumes: os buckets (dados e
// metadados do Garage, que so valem juntos) e os certificados do proxy (sem
// eles, uma VPS nova pediria todos de novo ao Let's Encrypt, que tem limite).
// Os dados do Postgres e do MySQL vao como dump, nunca como volume.
const (
	setGarage = "garage"
	setProxy  = "proxy"
)

// BackupVolume e um volume que entra (ou nao) no backup.
type BackupVolume struct {
	// Set e o app dono do volume, ou garage.
	Set string `json:"set"`
	// Name e o volume do docker; pro Garage, "garage" (os dois volumes
	// entram ou saem juntos).
	Name  string `json:"name"`
	Files int    `json:"files"`
	Size  int64  `json:"size"`
	// On diz se entra no backup.
	On bool `json:"on"`
	// Error e por que o tamanho nao foi lido.
	Error string `json:"error,omitempty"`
}

var (
	// pauseLimit e o maximo que um app fica pausado: passou, ele volta e a
	// copia dele falha.
	pauseLimit = 10 * time.Minute
	// lockWait e quanto a copia espera um deploy do app terminar, e
	// lockEvery de quanto em quanto tempo tenta.
	lockWait  = 15 * time.Minute
	lockEvery = 2 * time.Second
)

// volumeSet e um conjunto copiado junto (e pausado junto).
type volumeSet struct {
	name    string
	volumes []docker.Volume
	all     []string // os volumes do conjunto, os de fora do backup inclusive
}

// volumeSets sao os conjuntos da VPS: os apps do cais com volume nomeado, o
// Garage e o proxy. skip tira os volumes que a pessoa deixou de fora.
func (c *Core) volumeSets(ctx context.Context, skip []string) ([]volumeSet, error) {
	vols, err := c.deps.Volumes.Volumes(ctx)
	if err != nil {
		return nil, err
	}
	list, err := c.appManager().List()
	if err != nil {
		return nil, err
	}
	names := []string{setProxy, setGarage}
	for _, a := range list {
		names = append(names, a.Name)
	}
	var out []volumeSet
	for _, n := range names {
		s := volumeSet{name: n}
		for _, v := range vols {
			if v.Project() != n || v.Tmpfs() {
				continue
			}
			s.all = append(s.all, v.Name)
			if !slices.Contains(skip, skipKey(n, v.Name)) {
				s.volumes = append(s.volumes, v)
			}
		}
		if len(s.all) > 0 {
			out = append(out, s)
		}
	}
	return out, nil
}

// skipKey e o nome com que um volume fica de fora do backup.
func skipKey(set, volume string) string {
	if set == setGarage {
		return setGarage
	}
	return volume
}

// BackupVolumes lista os volumes dos apps e o Garage com o tamanho e se
// entram no backup. Os certificados do proxy entram sempre.
func (c *Core) BackupVolumes(ctx context.Context) ([]BackupVolume, error) {
	cfg, err := config.Load(c.deps.ConfigPath)
	if err != nil && !errors.Is(err, config.ErrNotFound) {
		return nil, err
	}
	sets, err := c.volumeSets(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := []BackupVolume{}
	for _, s := range sets {
		if s.name == setProxy {
			continue
		}
		for _, v := range s.volumes {
			key := skipKey(s.name, v.Name)
			if len(out) == 0 || out[len(out)-1].Name != key {
				out = append(out, BackupVolume{Set: s.name, Name: key, On: !slices.Contains(cfg.Backup.SkipVolumes, key)})
			}
			b := &out[len(out)-1]
			files, size, err := backup.DirSize(v.Mountpoint)
			if err != nil {
				b.Error = err.Error()
			}
			b.Files += files
			b.Size += size
		}
	}
	return out, nil
}

// SetBackupVolume poe ou tira um volume do backup (o nome de BackupVolumes).
// Os backups ja feitos ficam como estao.
func (c *Core) SetBackupVolume(ctx context.Context, name string, on bool) error {
	sets, err := c.volumeSets(ctx, nil)
	if err != nil {
		return err
	}
	var known []string
	for _, s := range sets {
		if s.name != setProxy {
			for _, v := range s.all {
				known = append(known, skipKey(s.name, v))
			}
		}
	}
	known = slices.Compact(known)
	if !slices.Contains(known, name) && !on {
		return fmt.Errorf("volume %q nao existe (os que entram no backup: %s)", name, cmpOr(strings.Join(known, ", "), "nenhum"))
	}
	return c.changeConfig(func(cfg *config.Config) {
		skip := slices.DeleteFunc(slices.Clone(cfg.Backup.SkipVolumes), func(s string) bool { return s == name })
		if !on {
			skip = append(skip, name)
			slices.Sort(skip)
		}
		cfg.Backup.SkipVolumes = skip
	})
}

func (c *Core) volumesDir() string { return filepath.Join(c.deps.BackupsDir, "volumes") }
func (c *Core) pausedPath() string { return filepath.Join(c.deps.BackupsDir, "pausados.json") }
func (c *Core) packsDir() string   { return filepath.Join(c.deps.BackupsDir, "packs") }
func (c *Core) manifests() []string {
	m, _ := filepath.Glob(filepath.Join(c.volumesDir(), "*.json"))
	return m
}

func (c *Core) indexPath(provider string) string {
	return filepath.Join(c.deps.BackupsDir, "packs-"+provider+".json")
}

func (c *Core) freeDisk(path string) func() (uint64, error) {
	return func() (uint64, error) { return sysstat.Free(path) }
}

// copyVolumes copia o que mudou nos volumes desde o ultimo backup e envia em
// pacotes. Devolve os manifestos (vao no backup do dia), o indice e os
// conjuntos que falharam. Nada aqui impede o backup dos bancos.
func (c *Core) copyVolumes(ctx context.Context, cfg config.Config, p string, d backup.Store, folder string, run *BackupRun) ([]*backup.Manifest, *backup.Index, []string) {
	fail := func(err error) ([]*backup.Manifest, *backup.Index, []string) {
		return nil, nil, []string{"volumes: " + err.Error()}
	}
	sets, err := c.volumeSets(ctx, cfg.Backup.SkipVolumes)
	if err != nil {
		return fail(err)
	}
	ix, err := backup.LoadIndex(c.indexPath(p), folder)
	if err != nil {
		return fail(err)
	}
	if len(sets) == 0 {
		return nil, ix, nil
	}
	files, err := d.List(ctx, folder)
	if err != nil {
		return fail(err)
	}
	ix.Sync(files)
	prev := map[string]*backup.Manifest{}
	var last []*backup.Manifest
	for _, f := range c.manifests() {
		m := &backup.Manifest{}
		if set := strings.TrimSuffix(filepath.Base(f), ".json"); !slices.ContainsFunc(sets, func(s volumeSet) bool { return s.name == set && len(s.volumes) > 0 }) {
			os.Remove(f) // app excluido ou fora do backup
			continue
		}
		if data, err := os.ReadFile(f); err == nil && json.Unmarshal(data, m) == nil {
			prev[m.Set] = m
			last = append(last, m)
		}
	}
	ix.Retire(last)
	os.RemoveAll(c.packsDir()) // sobra de um backup interrompido
	defer os.RemoveAll(c.packsDir())
	cp := &backup.Copier{Recipient: cfg.Backup.Recipient, Index: ix, Dir: c.packsDir(), Free: c.freeDisk(c.deps.BackupsDir), Now: c.deps.Now,
		Upload: func(ctx context.Context, path, name string) error { return upload(ctx, d, folder, path, name) }}
	defer cp.Abort()
	var out []*backup.Manifest
	var errs []string
	// o conjunto que falhou vai com a copia do ultimo backup, se ela ainda
	// esta na nuvem: dado de ontem e melhor que nenhum
	stale := func(set string) string {
		m := prev[set]
		if m == nil || !ix.Has(m, cfg.Backup.Recipient) {
			return ""
		}
		out = append(out, m)
		return " (vai a copia de " + m.At.Local().Format("02/01 15:04") + ")"
	}
	for _, s := range sets {
		if len(s.volumes) == 0 {
			continue
		}
		c.backupStep("copiando os volumes de " + s.name)
		var srcs []backup.Source
		for _, v := range s.volumes {
			srcs = append(srcs, backup.Source{Name: v.Name, Labels: v.Labels, Dir: v.Mountpoint})
		}
		pause := func(ctx context.Context) (context.Context, func() error, error) { return c.freeze(ctx, s) }
		if s.name == setProxy {
			pause = nil // um arquivo pequeno; pausar o proxy pararia todos os sites
		}
		m, err := cp.Copy(ctx, s.name, srcs, prev[s.name], pause)
		if cp.Err() != nil {
			break
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("volumes/%s: %v%s", s.name, err, stale(s.name)))
			continue
		}
		out = append(out, m)
	}
	if err := cp.Finish(ctx); err != nil {
		// sem os pacotes, nada do que foi copiado agora vale
		out = nil
		note := ""
		for _, s := range sets {
			if len(s.volumes) > 0 {
				note = cmpOr(stale(s.name), note)
			}
		}
		errs = append(errs, "volumes: "+err.Error()+note)
	}
	run.Sent = cp.Sent()
	for _, m := range out {
		files, size := m.Totals()
		run.VolumeFiles += files
		run.VolumeSize += size
		if m.Set != setProxy {
			run.Volumes++
		}
	}
	return out, ix, errs
}

// saveManifests guarda os manifestos: o proximo backup parte deles.
func (c *Core) saveManifests(ms []*backup.Manifest) error {
	if err := os.MkdirAll(c.volumesDir(), 0o700); err != nil {
		return err
	}
	for _, m := range ms {
		data, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if err := fsx.WriteAtomic(filepath.Join(c.volumesDir(), m.Set+".json"), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// lockSet pega a trava do dono do conjunto, esperando o que estiver em
// andamento: um deploy no meio da pausa falharia (e vice-versa).
func (c *Core) lockSet(ctx context.Context, set string) (func(), error) {
	try := func() (func(), error) {
		if set != setGarage && set != setProxy {
			return c.lockApp(set)
		}
		if !c.infra.TryLock() {
			return nil, ErrBusy
		}
		return c.infra.Unlock, nil
	}
	deadline := time.Now().Add(lockWait)
	for {
		unlock, err := try()
		if err == nil || time.Now().After(deadline) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockEvery):
		}
	}
}

// freeze pausa os containers que usam os volumes do conjunto. Quem esta
// pausado fica anotado no disco antes: se o daemon cair no meio, o proximo
// descongela (thaw).
func (c *Core) freeze(ctx context.Context, s volumeSet) (context.Context, func() error, error) {
	unlock, err := c.lockSet(ctx, s.name)
	if err != nil {
		return nil, nil, err
	}
	// alguem que ficou pausado antes: a anotacao dele nao pode se perder
	if err := c.thaw(ctx); err != nil {
		unlock()
		return nil, nil, err
	}
	var names []string
	for _, v := range s.volumes {
		names = append(names, v.Name)
	}
	ids, err := c.deps.Volumes.VolumeUsers(ctx, names)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	if len(ids) == 0 {
		return ctx, func() error { unlock(); return nil }, nil
	}
	data, _ := json.Marshal(ids)
	if err := fsx.WriteAtomic(c.pausedPath(), data, 0o600); err != nil {
		unlock()
		return nil, nil, err
	}
	began := time.Now()
	fctx, cancel := context.WithTimeoutCause(ctx, pauseLimit,
		fmt.Errorf("a copia com o app pausado passou de %s (muito dado mudando o tempo todo); o app voltou e os volumes ficaram fora deste backup", pauseLimit))
	resume := func() error {
		defer unlock()
		cancel()
		err := c.thaw(context.WithoutCancel(ctx))
		c.deps.Logger.Info("app pausado pro backup voltou", "acao", "backup", "app", s.name, "pausa", time.Since(began).Round(time.Millisecond))
		return err
	}
	if err := c.deps.Volumes.Pause(fctx, ids); err != nil {
		return nil, nil, errors.Join(err, resume())
	}
	return fctx, resume, nil
}

// thaw descongela os containers anotados por freeze. Falhou, a anotacao
// fica e o laco dos backups tenta de novo.
func (c *Core) thaw(ctx context.Context) error {
	data, err := os.ReadFile(c.pausedPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var ids []string
	if err := json.Unmarshal(data, &ids); err != nil {
		return err
	}
	for i := 0; i < 3; i++ {
		uctx, cancel := context.WithTimeout(ctx, time.Minute)
		err = c.deps.Volumes.Unpause(uctx, ids)
		cancel()
		if err == nil {
			return fsx.Remove(c.pausedPath())
		}
	}
	c.deps.Logger.Error("containers continuam pausados", "acao", "backup", "containers", strings.Join(ids, ","), "erro", err)
	return fmt.Errorf("os containers continuam pausados (o cais tenta de novo a cada minuto; na mao: docker unpause): %w", err)
}

// restoreSet devolve os volumes do conjunto ao estado do manifesto. Tudo e
// montado ao lado, com o app no ar; so a troca das pastas o para. Se algo
// falha antes dela, os dados de agora nao sao tocados. create cria o volume
// que falta (VPS nova).
func (c *Core) restoreSet(ctx context.Context, m *backup.Manifest, cb *cloudBackup, create bool) (err error) {
	have, err := c.deps.Volumes.Volumes(ctx)
	if err != nil {
		return err
	}
	type swap struct{ stage, data string }
	var swaps []swap
	dirs := map[string]string{}
	var names []string
	for _, v := range m.Volumes {
		i := slices.IndexFunc(have, func(h docker.Volume) bool { return h.Name == v.Name })
		var vol docker.Volume
		switch {
		case i >= 0:
			vol = have[i]
		case v.Labels["com.docker.compose.project"] != m.Set:
			return fmt.Errorf("o volume %s nao e de %s", v.Name, m.Set)
		case !create:
			return fmt.Errorf("o volume %s nao existe na VPS: faca o deploy de %s antes", v.Name, m.Set)
		default:
			if vol, err = c.deps.Volumes.CreateVolume(ctx, v.Name, v.Labels); err != nil {
				return err
			}
		}
		if vol.Project() != m.Set {
			return fmt.Errorf("o volume %s nao e de %s", v.Name, m.Set)
		}
		stage := filepath.Join(filepath.Dir(vol.Mountpoint), ".cais-restore")
		if err := os.RemoveAll(stage); err != nil {
			return err
		}
		if err := os.Mkdir(stage, 0o700); err != nil {
			return err
		}
		defer os.RemoveAll(stage) // na falha, o meio restore; no sucesso, os dados de antes
		dirs[v.Name] = stage
		names = append(names, v.Name)
		swaps = append(swaps, swap{stage, vol.Mountpoint})
	}
	if len(swaps) == 0 {
		return nil
	}
	_, size := m.Totals()
	if free, err := sysstat.Free(swaps[0].stage); err == nil && free < uint64(size)+1<<30 {
		return fmt.Errorf("sem espaco: os volumes tem %d MB e o disco tem %d MB livres (os dados atuais ficam ate o restore terminar)", size>>20, free>>20)
	}
	if err := backup.Restore(ctx, m, dirs, cb.identity, os.Geteuid() == 0, cb.pack); err != nil {
		return err
	}

	unlock, err := c.lockSet(ctx, m.Set)
	if err != nil {
		return err
	}
	defer unlock()
	ids, err := c.deps.Volumes.VolumeUsers(ctx, names)
	if err != nil {
		return err
	}
	// daqui em diante vai ate o fim: parar no meio deixaria o app parado
	ctx = context.WithoutCancel(ctx)
	defer func() { err = errors.Join(err, c.deps.Volumes.StartContainers(ctx, ids)) }()
	if err := c.deps.Volumes.StopContainers(ctx, ids); err != nil {
		return err
	}
	for i, s := range swaps {
		if err := fsx.Exchange(s.stage, s.data); err != nil {
			for _, done := range swaps[:i] {
				err = errors.Join(err, fsx.Exchange(done.stage, done.data))
			}
			return err
		}
	}
	return nil
}
