package core

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trdSystemDev/cais/internal/apps"
	"github.com/trdSystemDev/cais/internal/docker"
	"github.com/trdSystemDev/cais/internal/nginx"
	"github.com/trdSystemDev/cais/internal/nginx/nginxtest"
)

// newNginxCore: um app no ar com loja.exemplo.com.br, o Garage com o S3 e o
// nginx (pastas e programas) de mentira; o certbot "emite" sempre.
func newNginxCore(t *testing.T, behind bool) (*Core, nginx.Paths, *[]string) {
	t.Helper()
	c, d, _ := newAppsCore(t)
	ctx := context.Background()
	if _, err := c.CreateApp(ctx, apps.App{Name: "meu-app", Repo: "trdSystemDev/meu-app"}); err != nil {
		t.Fatal(err)
	}
	d.ps = []docker.Container{{Name: "meu-app-web-1", Service: "web", State: "running", URLs: []string{"https://loja.exemplo.com.br"}}}
	if _, err := c.DeployApp(ctx, "meu-app", ""); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	p := nginx.Paths{Nginx: filepath.Join(root, "nginx"), LetsEncrypt: filepath.Join(root, "le")}
	for _, dir := range []string{"sites-available", "sites-enabled", "conf.d"} {
		os.MkdirAll(filepath.Join(p.Nginx, dir), 0o755)
	}
	var calls []string
	c.deps.NginxPaths = p
	c.deps.RunHost = func(_ context.Context, name string, args ...string) (string, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))
		if name == "certbot" && len(args) > 0 && args[0] == "certonly" {
			nginxtest.WriteCert(t, p.LetsEncrypt, args[3], fixedNow.Add(90*24*time.Hour), args[3])
		}
		return "", nil
	}
	c.deps.ProbeHTTPS = func(_ context.Context, domain string) (int, error) { return 302, nil }
	c.nginxWait = 0
	info, err := c.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cfg := info.Config
	cfg.Stacks = append(cfg.Stacks, "proxy", "garage")
	cfg.Hosts.S3 = "s3.exemplo.com.br"
	if behind {
		cfg.Proxy.HTTPPort, cfg.Proxy.HTTPSPort, cfg.Proxy.BehindProxy = 8080, 8443, true
	}
	if err := c.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	return c, p, &calls
}

func TestNginxSitesEPublicar(t *testing.T) {
	c, p, calls := newNginxCore(t, true)
	ctx := context.Background()
	// o site antigo da loja (o app de antes)
	old := "server { server_name loja.exemplo.com.br; location / { proxy_pass http://127.0.0.1:4035; } }\n"
	site := filepath.Join(p.Nginx, "sites-available", "loja.exemplo.com.br.conf")
	os.WriteFile(site, []byte(old), 0o644)
	os.Symlink(site, filepath.Join(p.Nginx, "sites-enabled", "loja.exemplo.com.br.conf"))

	sites, err := c.NginxSites(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !sites.BehindProxy || len(sites.Sites) != 2 ||
		!reflect.DeepEqual(sites.Sites[0], NginxSite{Domain: "loja.exemplo.com.br", App: "meu-app", State: nginx.Other}) ||
		sites.Sites[1].Domain != "s3.exemplo.com.br" || sites.Sites[1].App != "" || sites.Sites[1].State != nginx.None {
		t.Fatalf("sites %+v", sites)
	}

	res, err := c.PublishNginx(ctx, " Loja.Exemplo.com.br ")
	if err != nil {
		t.Fatal(err)
	}
	if res.Domain != "loja.exemplo.com.br" || res.Backup != site+nginx.BackupSuffix || !res.NewCert || res.Status != 302 {
		t.Errorf("resultado %+v", res)
	}
	b, _ := os.ReadFile(site)
	if !strings.Contains(string(b), "proxy_pass https://127.0.0.1:8443;") || !strings.Contains(string(b), "proxy_pass http://127.0.0.1:8080;") {
		t.Errorf("site com as portas erradas:\n%s", b)
	}
	if !strings.Contains(strings.Join(*calls, "|"), "certbot certonly --nginx -d loja.exemplo.com.br") {
		t.Errorf("chamadas %q", *calls)
	}
	if sites, _ := c.NginxSites(ctx); sites.Sites[0].State != nginx.Cais {
		t.Errorf("depois: %+v", sites.Sites[0])
	}
	// o S3 tambem e do cais
	if _, err := c.PublishNginx(ctx, "s3.exemplo.com.br"); err != nil {
		t.Errorf("s3: %v", err)
	}
}

// dominio que nenhum app atende (ainda): publica, com aviso
func TestPublicarNginxDominioSemApp(t *testing.T) {
	c, p, _ := newNginxCore(t, true)
	res, err := c.PublishNginx(context.Background(), "novo.exemplo.com.br")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "nenhum app do cais") {
		t.Errorf("avisos: %q", res.Warnings)
	}
	if _, err := os.Stat(filepath.Join(p.Nginx, "sites-available", "novo.exemplo.com.br.conf")); err != nil {
		t.Error(err)
	}
}

func TestPublicarNginxRecusa(t *testing.T) {
	c, p, calls := newNginxCore(t, true)
	ctx := context.Background()
	// dominio invalido: nada muda
	for _, d := range []string{"../../etc/passwd", "", "a.com;"} {
		if _, err := c.PublishNginx(ctx, d); err == nil {
			t.Errorf("%q: aceitou", d)
		}
	}
	if len(*calls) != 0 {
		t.Errorf("mexeu no nginx: %q", *calls)
	}
	if files, _ := filepath.Glob(filepath.Join(p.Nginx, "sites-available", "*")); len(files) != 0 {
		t.Errorf("escreveu %v", files)
	}

	// sem o nginx na frente
	c2, _, calls2 := newNginxCore(t, false)
	_, err := c2.PublishNginx(ctx, "loja.exemplo.com.br")
	if err == nil || !strings.Contains(err.Error(), "Outro proxy") || len(*calls2) != 0 {
		t.Errorf("sem behind_proxy: %v %q", err, *calls2)
	}
}
