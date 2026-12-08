package core

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trdSystemDev/cais/internal/apps"
	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/docker"
	"github.com/trdSystemDev/cais/internal/github/githubtest"
)

// fakeVolumes finge os volumes do docker em pastas do teste.
type fakeVolumes struct {
	root string

	mu      sync.Mutex
	vols    []docker.Volume
	running map[string]string // container -> volume que ele monta
	paused  []string
	calls   []string
	// onPause roda com os containers ja pausados
	onPause    func()
	unpauseErr error
}

func (f *fakeVolumes) add(app, volume, container string) string {
	name := app + "_" + volume
	v, _ := f.CreateVolume(context.Background(), name, map[string]string{"com.docker.compose.project": app, "com.docker.compose.volume": volume})
	if container != "" {
		f.running[container] = name
	}
	return v.Mountpoint
}

func (f *fakeVolumes) log(s string) { f.calls = append(f.calls, s) }

func (f *fakeVolumes) Volumes(context.Context) ([]docker.Volume, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.SortedFunc(slices.Values(f.vols), func(a, b docker.Volume) int { return strings.Compare(a.Name, b.Name) }), nil
}

func (f *fakeVolumes) CreateVolume(_ context.Context, name string, labels map[string]string) (docker.Volume, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := docker.Volume{Name: name, Labels: labels, Mountpoint: filepath.Join(f.root, name, "_data")}
	f.vols = append(f.vols, v)
	return v, os.MkdirAll(v.Mountpoint, 0o755)
}

func (f *fakeVolumes) VolumeUsers(_ context.Context, volumes []string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range slices.Sorted(maps.Keys(f.running)) {
		if slices.Contains(volumes, f.running[c]) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeVolumes) Pause(_ context.Context, ids []string) error {
	f.mu.Lock()
	f.paused = append(f.paused, ids...)
	f.log("pause " + strings.Join(ids, " "))
	fn := f.onPause
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
	return nil
}

func (f *fakeVolumes) Unpause(_ context.Context, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unpauseErr != nil {
		return f.unpauseErr
	}
	f.paused = slices.DeleteFunc(f.paused, func(p string) bool { return slices.Contains(ids, p) })
	f.log("unpause " + strings.Join(ids, " "))
	return nil
}

func (f *fakeVolumes) StopContainers(_ context.Context, ids []string) error {
	f.log("stop " + strings.Join(ids, " "))
	return nil
}

func (f *fakeVolumes) StartContainers(_ context.Context, ids []string) error {
	f.log("start " + strings.Join(ids, " "))
	return nil
}

func put(t *testing.T, p, data string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func has(t *testing.T, p, want string) {
	t.Helper()
	if data, err := os.ReadFile(p); err != nil || string(data) != want {
		t.Errorf("%s = %q %v, esperava %q", p, data, err, want)
	}
}

func packs(names []string) int {
	n := 0
	for _, s := range names {
		if strings.HasPrefix(s, "dados-") {
			n++
		}
	}
	return n
}

func TestBackupDosVolumes(t *testing.T) {
	c, s, _, _ := newBackupCore(t)
	ctx := context.Background()
	priv := setupBackup(t, c, s)
	uploadRetryDelay = 0
	defer func() { uploadRetryDelay = 5 * time.Second }()
	now := c.deps.Now()
	f := c.deps.Volumes.(*fakeVolumes)
	up := f.add("loja", "uploads", "loja-web")
	cache := f.add("loja", "cache", "loja-web2")
	meta, data := f.add("garage", "meta", "garage-1"), f.add("garage", "data", "garage-1")
	acme := f.add("proxy", "acme", "traefik")
	f.add("postgres", "data", "postgres-1") // vai como dump
	put(t, f.add("de-fora", "x", "de-fora-1")+"/x", "nao e do cais")
	put(t, up+"/foto.jpg", "foto 1")
	put(t, cache+"/c", "cache")
	put(t, meta+"/db", "meta")
	put(t, data+"/bloco", "bloco")
	put(t, acme+"/acme.json", "certs")

	if err := c.SetBackupVolume(ctx, "nao_existe", false); err == nil {
		t.Error("tirou um volume que nao existe")
	}
	if err := c.SetBackupVolume(ctx, "loja_cache", false); err != nil {
		t.Fatal(err)
	}
	list, err := c.BackupVolumes(ctx)
	if err != nil || len(list) != 3 || list[0].Name != "garage" || list[0].Files != 2 || list[1].Name != "loja_cache" || list[1].On || !list[2].On {
		t.Fatalf("volumes %+v %v", list, err)
	}

	run, err := c.RunBackup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if run.Volumes != 2 || run.VolumeFiles != 4 || run.Sent == 0 {
		t.Errorf("backup %+v", run)
	}
	// so quem usa os volumes copiados pausa, um conjunto por vez; o proxy nao
	if got := strings.Join(f.calls, ","); got != "pause garage-1,unpause garage-1,pause loja-web,unpause loja-web" {
		t.Errorf("chamadas %s", got)
	}

	// nada mudou: nenhum pacote novo
	first := packs(s.Names())
	c.deps.Now = func() time.Time { return now.Add(time.Minute) }
	if run, err := c.RunBackup(ctx); err != nil || run.Sent != 0 || packs(s.Names()) != first {
		t.Errorf("sem mudanca subiu %d bytes, %v", run.Sent, err)
	}

	// restore: lista, recusa app que nao existe e devolve so o pedido
	res, err := c.RestoreBackup(ctx, RestoreRequest{File: run.File, Identity: priv})
	if err != nil || !slices.Contains(res.Available, "volumes/loja") || !slices.Contains(res.Available, "volumes/garage") || !slices.Contains(res.Available, "postgres/loja") {
		t.Fatalf("lista %+v %v", res, err)
	}
	if _, err := c.RestoreBackup(ctx, RestoreRequest{File: run.File, Identity: priv, Items: []string{"volumes/outro"}}); err == nil {
		t.Error("restaurou volumes de um app que nao existe")
	}
	put(t, up+"/foto.jpg", "estragada")
	put(t, up+"/nova.jpg", "de depois do backup")
	put(t, cache+"/c", "cache de agora")
	f.calls = nil
	if _, err := c.RestoreBackup(ctx, RestoreRequest{File: run.File, Identity: priv, Items: []string{"volumes/loja"}}); err != nil {
		t.Fatal(err)
	}
	has(t, up+"/foto.jpg", "foto 1")
	has(t, cache+"/c", "cache de agora")
	if _, err := os.Stat(up + "/nova.jpg"); err == nil {
		t.Error("o restore deixou arquivo que nao era do backup")
	}
	if got := strings.Join(f.calls, ","); got != "stop loja-web,start loja-web" {
		t.Errorf("chamadas do restore %s", got)
	}
	if left, _ := filepath.Glob(filepath.Join(f.root, "*", ".cais-restore")); len(left) != 0 {
		t.Errorf("sobrou %v", left)
	}
}

// o volume que falha nao impede os bancos, e vai a copia do ultimo backup
func TestBackupDosVolumesFalha(t *testing.T) {
	c, s, _, _ := newBackupCore(t)
	ctx := context.Background()
	priv := setupBackup(t, c, s)
	uploadRetryDelay = 0
	defer func() { uploadRetryDelay = 5 * time.Second }()
	now := c.deps.Now()
	f := c.deps.Volumes.(*fakeVolumes)
	up := f.add("loja", "uploads", "loja-web")
	put(t, up+"/foto.jpg", "foto 1")
	if _, err := c.RunBackup(ctx); err != nil {
		t.Fatal(err)
	}

	defer func(d time.Duration) { pauseLimit = d }(pauseLimit)
	pauseLimit = 20 * time.Millisecond
	f.onPause = func() { time.Sleep(50 * time.Millisecond) }
	put(t, up+"/foto.jpg", "foto 2")
	c.deps.Now = func() time.Time { return now.Add(time.Minute) }
	run, err := c.RunBackup(ctx)
	if err == nil || !strings.Contains(err.Error(), "passou de") || !strings.Contains(err.Error(), "vai a copia de") || run.Size == 0 || !slices.Contains(s.Names(), run.File) {
		t.Fatalf("backup %+v %v", run, err)
	}
	if len(f.paused) != 0 {
		t.Errorf("ficou pausado %v", f.paused)
	}
	f.onPause = nil
	if _, err := c.RestoreBackup(ctx, RestoreRequest{File: run.File, Identity: priv, Items: []string{"volumes/loja", "postgres/loja"}}); err != nil {
		t.Fatal(err)
	}
	has(t, up+"/foto.jpg", "foto 1")

	// docker que nao responde na volta: a anotacao fica e o laco descongela
	f.unpauseErr = errors.New("docker fora")
	pauseLimit = time.Minute
	c.deps.Now = func() time.Time { return now.Add(2 * time.Minute) }
	if _, err := c.RunBackup(ctx); err == nil || !strings.Contains(err.Error(), "continuam pausados") {
		t.Fatalf("volta que falhou: %v", err)
	}
	f.unpauseErr = nil
	c.thawLeft(ctx)
	if len(f.paused) != 0 {
		t.Errorf("ficou pausado %v", f.paused)
	}
	if _, err := os.Stat(c.pausedPath()); err == nil {
		t.Error("a anotacao ficou")
	}

	// pacote que sumiu da nuvem: o restore falha e os dados de agora ficam
	run, err = c.RunBackup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	put(t, up+"/foto.jpg", "foto de agora")
	s.SetDown("GET /drive/v3/files/")
	if _, err := c.RestoreBackup(ctx, RestoreRequest{File: run.File, Identity: priv, Items: []string{"volumes/loja"}}); err == nil {
		t.Error("restaurou sem a nuvem")
	}
	has(t, up+"/foto.jpg", "foto de agora")
}

// a VPS se perdeu: uma nova, so com o login da nuvem, volta inteira
func TestRecuperarVPSInteira(t *testing.T) {
	const repo = "trdSystemDev/loja"
	gh := githubtest.New(t, 5512022, map[string]map[string]string{repo: {"docker-compose.yml": "services: {web: {build: .}}\n", "v": "1"}})
	ctx := context.Background()
	old, s, _, _ := newBackupCore(t)
	uploadRetryDelay = 0
	defer func() { uploadRetryDelay = 5 * time.Second }()
	infra := func(c *Core, d *appDocker, ups *[]string) {
		c.deps.AppDocker, c.deps.AppSettle, c.deps.GitHubURL = d, -1, gh.URL
		c.deps.ComposeDown = func(context.Context, string) error { return nil }
		c.deps.ComposeUp = func(_ context.Context, file string, _ bool) error {
			*ups = append(*ups, filepath.Base(filepath.Dir(file)))
			return nil
		}
		c.deps.ComposePS = func(context.Context, string) ([]docker.Container, error) { return nil, nil }
		c.deps.Exec = func(_ context.Context, _ string, args ...string) (string, error) {
			if strings.Contains(strings.Join(args, " "), "layout show") {
				return "Current cluster layout version: 1", nil
			}
			return "", nil
		}
	}
	var ups []string
	infra(old, &appDocker{}, &ups)
	os.RemoveAll(filepath.Join(old.deps.AppsDir, "loja"))
	cfg, _ := config.Load(old.deps.ConfigPath)
	cfg.Hosts.S3 = "s3.exemplo.com.br"
	cfg.GitHub.AppID, cfg.Stacks = gh.AppID, []string{"proxy", "postgres", "mysql", "garage"}
	if err := old.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := old.SetSecret(ctx, GitHubKeySecret, string(gh.Key)); err != nil {
		t.Fatal(err)
	}
	if _, err := old.CreateApp(ctx, apps.App{Name: "loja", Repo: repo}); err != nil {
		t.Fatal(err)
	}
	if err := old.SetAppEnv(ctx, "loja", map[string]string{"CHAVE": "valor"}); err != nil {
		t.Fatal(err)
	}
	dep, err := old.DeployApp(ctx, "loja", "")
	if err != nil {
		t.Fatal(err)
	}
	gh.SetFile(repo, "v", "2") // commit novo que nao estava no ar
	f := old.deps.Volumes.(*fakeVolumes)
	put(t, f.add("loja", "uploads", "loja-web")+"/foto.jpg", "foto")
	put(t, f.add("garage", "data", "garage-1")+"/bloco", "bloco")
	put(t, f.add("proxy", "acme", "")+"/acme.json", "certs")
	priv := setupBackup(t, old, s)
	run, err := old.RunBackup(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// em VPS em uso, nem comeca
	if _, err := old.RecoverBackup(ctx, RecoverRequest{File: run.File, Identity: priv}); err == nil || !strings.Contains(err.Error(), "VPS nova") {
		t.Fatalf("recuperou por cima: %v", err)
	}

	c, _, _, _ := newBackupCore(t)
	for _, p := range []string{c.deps.DataDir, c.deps.ConfigPath} {
		os.RemoveAll(p)
	}
	c.deps.GoogleEndpoint, c.deps.DriveAPI, c.deps.DriveUpload = s.Endpoint(), s.API(), s.Upload()
	c.deps.Hostname = func() (string, error) { return "vps-nova", nil }
	d, dbs := &appDocker{}, &fakeDBs{restored: map[string]string{}}
	c.deps.ExecStream, c.deps.ExecInput = dbs.stream, dbs.execInput
	ups = nil
	infra(c, d, &ups)
	if _, err := c.StartDriveLogin(ctx); err != nil {
		t.Fatal(err)
	}
	s.Approve()
	waitBackupEmail(t, c, "pessoa@exemplo.com")

	res, err := c.RecoverBackup(ctx, RecoverRequest{})
	if err != nil || len(res.Sources) != 1 || res.Sources[0].Folder != "cais-backups-vps-teste" || res.Sources[0].Files[0].Name != run.File {
		t.Fatalf("lista %+v %v", res, err)
	}
	// a infra falha na primeira vez: rodar de novo continua
	good := c.deps.ComposeUp
	c.deps.ComposeUp = func(context.Context, string, bool) error { return errors.New("docker hub fora") }
	if _, err := c.RecoverBackup(ctx, RecoverRequest{File: run.File, Identity: priv}); err == nil || !strings.Contains(err.Error(), "docker hub fora") {
		t.Fatalf("infra quebrada: %v", err)
	}
	if _, err := c.RunBackup(ctx); err == nil || !strings.Contains(err.Error(), "pela metade") {
		t.Errorf("backup no meio da recuperacao: %v", err)
	}
	c.deps.ComposeUp = good
	res, err = c.RecoverBackup(ctx, RecoverRequest{File: run.File, Identity: priv})
	if err != nil || len(res.Errors) != 0 {
		t.Fatalf("recuperacao %+v %v", res, err)
	}
	if slices.Contains(res.Restored, "estado") || !slices.Contains(res.Restored, "app loja") {
		t.Errorf("recuperados %v", res.Restored)
	}
	nf := c.deps.Volumes.(*fakeVolumes)
	has(t, filepath.Join(nf.root, "loja_uploads", "_data", "foto.jpg"), "foto")
	has(t, filepath.Join(nf.root, "garage_data", "_data", "bloco"), "bloco")
	has(t, filepath.Join(nf.root, "proxy_acme", "_data", "acme.json"), "certs")
	if dbs.restored["postgres/loja"] == "" || dbs.restored["mysql/blog"] == "" {
		t.Errorf("bancos %v", dbs.restored)
	}
	if !slices.Contains(ups, "garage") || !slices.Contains(ups, "postgres") {
		t.Errorf("infra %v", ups)
	}
	a, err := c.appManager().Get("loja")
	if err != nil || a.Commit != dep.Commit || !slices.Contains(d.calls, "up loja") {
		t.Errorf("app %+v %v, docker %v", a, err, d.calls)
	}
	has(t, filepath.Join(c.deps.AppsDir, "loja", apps.SrcDir, "v"), "1")
	if c.recovering() {
		t.Error("a recuperacao nao terminou")
	}

	// a VPS nova ja faz backup, na pasta dela, e ainda restaura dos antigos
	c.deps.Now = func() time.Time { return time.Date(2026, 11, 14, 3, 0, 0, 0, time.Local) }
	if _, err := c.RunBackup(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RestoreBackup(ctx, RestoreRequest{File: run.File, Identity: priv, Items: []string{"postgres/loja"}}); err != nil {
		t.Errorf("restore de um backup da VPS antiga: %v", err)
	}
}
