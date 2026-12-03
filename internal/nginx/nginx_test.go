package nginx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trdSystemDev/cais/internal/nginx/nginxtest"
)

var now = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func newPaths(t *testing.T) Paths {
	t.Helper()
	root := t.TempDir()
	p := Paths{Nginx: filepath.Join(root, "nginx"), LetsEncrypt: filepath.Join(root, "letsencrypt")}
	for _, d := range []string{"sites-available", "sites-enabled", "conf.d"} {
		os.MkdirAll(filepath.Join(p.Nginx, d), 0o755)
	}
	os.WriteFile(filepath.Join(p.Nginx, "nginx.conf"), []byte("http { include sites-enabled/*; }\n"), 0o644)
	return p
}

func writeCert(t *testing.T, p Paths, lineage string, notAfter time.Time, domains ...string) {
	nginxtest.WriteCert(t, p.LetsEncrypt, lineage, notAfter, domains...)
}

// fakeHost finge o nginx, o systemctl e o certbot: guarda as chamadas;
// nginxFail faz o nginx -t recusar, certbotFail faz o certbot falhar e
// certbot "emite" o certificado em live/<dominio>.
type fakeHost struct {
	t           *testing.T
	p           Paths
	calls       []string
	nginxFail   bool
	certbotFail bool
	// sites vistos pelo nginx -t (o conteudo do site do dominio a cada teste)
	tested []string
	domain string
}

func (f *fakeHost) run(_ context.Context, name string, args ...string) (string, error) {
	call := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, call)
	switch {
	case call == "nginx -t":
		b, _ := os.ReadFile(filepath.Join(f.p.Nginx, "sites-available", f.domain+".conf"))
		f.tested = append(f.tested, string(b))
		if f.nginxFail && strings.Contains(string(b), Marker) {
			return "nginx: [emerg] unknown directive\nnginx: configuration file test failed", errors.New("exit status 1")
		}
	case name == "certbot" && len(args) > 0 && args[0] == "certonly":
		if f.certbotFail {
			return "Challenge failed for domain " + f.domain, errors.New("exit status 1")
		}
		writeCert(f.t, f.p, f.domain, now.Add(90*24*time.Hour), f.domain)
	}
	return "", nil
}

func (f *fakeHost) count(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func TestPublishDominioNovo(t *testing.T) {
	p := newPaths(t)
	f := &fakeHost{t: t, p: p, domain: "app.exemplo.com.br"}
	res, err := Publish(context.Background(), p, f.run, f.domain, 8080, 8443, now)
	if err != nil {
		t.Fatal(err)
	}
	if !res.NewCert || res.Backup != "" {
		t.Errorf("resultado %+v", res)
	}
	// primeiro so a 80 (o certbot precisa dela), depois com a 443
	if len(f.tested) != 2 || strings.Contains(f.tested[0], "listen 443") || !strings.Contains(f.tested[1], "listen 443") {
		t.Fatalf("sites testados: %q", f.tested)
	}
	site, _ := os.ReadFile(filepath.Join(p.Nginx, "sites-available", f.domain+".conf"))
	for _, want := range []string{Marker, "proxy_pass https://127.0.0.1:8443;", "proxy_pass http://127.0.0.1:8080;",
		filepath.Join(p.LetsEncrypt, "live", f.domain, "fullchain.pem"), "server_name app.exemplo.com.br;"} {
		if !strings.Contains(string(site), want) {
			t.Errorf("falta %q no site:\n%s", want, site)
		}
	}
	if dst, err := os.Readlink(filepath.Join(p.Nginx, "sites-enabled", f.domain+".conf")); err != nil || !strings.HasSuffix(dst, "sites-available/"+f.domain+".conf") {
		t.Errorf("link: %q %v", dst, err)
	}
	if _, err := os.Stat(filepath.Join(p.Nginx, "conf.d", "connection-upgrade.conf")); err != nil {
		t.Error("sem o map do websocket")
	}
	if f.count("systemctl reload nginx") != 2 {
		t.Errorf("chamadas: %q", f.calls)
	}
	if st, _ := Status(p, f.domain, 8443); st != Cais {
		t.Errorf("status %q", st)
	}

	// de novo: ja e do cais, o certificado existe; sem certbot nem backup
	f.calls = nil
	res, err = Publish(context.Background(), p, f.run, f.domain, 8080, 8443, now)
	if err != nil || res.Backup != "" || res.NewCert || f.count("certbot certonly") != 0 {
		t.Errorf("segunda vez: %+v %v %q", res, err, f.calls)
	}
}

// migracao: o site antigo do app (com o certificado dele, de outro nome)
// vira backup e o do cais ja nasce com a 443, sem certbot
func TestPublishTrocaOSiteAntigo(t *testing.T) {
	p := newPaths(t)
	d := "loja.exemplo.com.br"
	f := &fakeHost{t: t, p: p, domain: d}
	old := "server {\n  listen 443 ssl;\n  server_name " + d + ";\n  location / { proxy_pass http://127.0.0.1:4035; }\n}\n"
	site := filepath.Join(p.Nginx, "sites-available", d+".conf")
	os.WriteFile(site, []byte(old), 0o644)
	os.Symlink(site, filepath.Join(p.Nginx, "sites-enabled", d+".conf"))
	// outro arquivo antigo que tambem atende o dominio
	os.WriteFile(filepath.Join(p.Nginx, "sites-enabled", "proxy-reverso.conf"), []byte("server { server_name outro.com.br "+d+"; }\n"), 0o644)
	writeCert(t, p, d+"-0001", now.Add(30*24*time.Hour), d)
	writeCert(t, p, "vencido", now.Add(-time.Hour), d)
	os.MkdirAll(filepath.Join(p.LetsEncrypt, "renewal"), 0o755)
	os.WriteFile(filepath.Join(p.LetsEncrypt, "renewal", d+"-0001.conf"), []byte("[renewalparams]\nauthenticator = webroot\n"), 0o644)
	os.WriteFile(filepath.Join(p.Nginx, "conf.d", "upgrade.conf"), []byte("map $http_upgrade $connection_upgrade { default upgrade; }\n"), 0o644)

	if st, others := Status(p, d, 8443); st != Other || len(others) != 1 {
		t.Fatalf("status antes: %q %v", st, others)
	}
	res, err := Publish(context.Background(), p, f.run, d, 8080, 8443, now)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(site + BackupSuffix); string(b) != old || res.Backup != site+BackupSuffix {
		t.Errorf("backup %q: %q", res.Backup, b)
	}
	if f.count("certbot certonly") != 0 || len(f.tested) != 1 {
		t.Errorf("chamadas %q", f.calls)
	}
	b, _ := os.ReadFile(site)
	if !strings.Contains(string(b), filepath.Join(p.LetsEncrypt, "live", d+"-0001", "fullchain.pem")) {
		t.Errorf("certificado errado:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(p.Nginx, "conf.d", "connection-upgrade.conf")); err == nil {
		t.Error("criou o map do websocket que ja existia")
	}
	warn := strings.Join(res.Warnings, "\n")
	if !strings.Contains(warn, "proxy-reverso.conf") || !strings.Contains(warn, "webroot") {
		t.Errorf("avisos: %q", res.Warnings)
	}
	// a troca de novo nao sobrescreve o backup com o site do cais
	if _, err := Publish(context.Background(), p, f.run, d, 8080, 8443, now); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(site + BackupSuffix); string(b) != old {
		t.Errorf("backup trocado: %q", b)
	}
}

func TestPublishFalhaVoltaOSiteAnterior(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		nginx, cb  bool
		oldSite    bool
	}{
		{name: "nginx -t recusa, com site antigo", want: "nginx -t recusou", nginx: true, oldSite: true},
		{name: "certbot falha, sem site antigo", want: "o DNS aponta", cb: true},
		{name: "certbot falha, com site antigo", want: "certbot nao emitiu", cb: true, oldSite: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPaths(t)
			d := "app.exemplo.com.br"
			f := &fakeHost{t: t, p: p, domain: d, nginxFail: tc.nginx, certbotFail: tc.cb}
			site, link := filepath.Join(p.Nginx, "sites-available", d+".conf"), filepath.Join(p.Nginx, "sites-enabled", d+".conf")
			old := "server { server_name " + d + "; }\n"
			if tc.oldSite {
				os.WriteFile(site, []byte(old), 0o644)
				os.Symlink(site, link)
			}
			_, err := Publish(context.Background(), p, f.run, d, 8080, 8443, now)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("erro: %v", err)
			}
			b, rerr := os.ReadFile(site)
			_, lerr := os.Lstat(link)
			if tc.oldSite && (string(b) != old || lerr != nil) {
				t.Errorf("o site antigo nao voltou: %q %v", b, lerr)
			}
			if !tc.oldSite && (rerr == nil || lerr == nil) {
				t.Errorf("sobrou o site do cais: %q, link %v", b, lerr)
			}
			// a volta recarrega o nginx com o que era
			if last := f.calls[len(f.calls)-1]; last != "systemctl reload nginx" && !tc.nginx {
				t.Errorf("ultima chamada %q", last)
			}
		})
	}
}

func TestValidDomain(t *testing.T) {
	for _, d := range []string{"a.com", "pmiu.trds.com.br", "www.trdsystem.com.br", "x-1.y.io"} {
		if !ValidDomain(d) {
			t.Errorf("recusou %q", d)
		}
	}
	for _, d := range []string{"", "localhost", "../etc", "a.com/x", "A.com", "-a.com", "a..com", "a.com;", "*.a.com"} {
		if ValidDomain(d) {
			t.Errorf("aceitou %q", d)
		}
	}
}

// o site ativo que nao e o link pro sites-available: recusa sem mexer
func TestPublishRecusaSiteAtivoQueNaoELink(t *testing.T) {
	p := newPaths(t)
	d := "app.exemplo.com.br"
	f := &fakeHost{t: t, p: p, domain: d}
	link := filepath.Join(p.Nginx, "sites-enabled", d+".conf")
	os.WriteFile(link, []byte("server { server_name "+d+"; }\n"), 0o644)
	_, err := Publish(context.Background(), p, f.run, d, 8080, 8443, now)
	if err == nil || !strings.Contains(err.Error(), "nao e o link") {
		t.Fatalf("erro: %v", err)
	}
	if _, err := os.Stat(filepath.Join(p.Nginx, "sites-available", d+".conf")); err == nil || f.count("systemctl") != 0 {
		t.Errorf("mexeu: %q", f.calls)
	}
	// link relativo pro site certo vale
	os.Remove(link)
	os.WriteFile(filepath.Join(p.Nginx, "sites-available", d+".conf"), []byte("server { server_name "+d+"; }\n"), 0o644)
	os.Symlink("../sites-available/"+d+".conf", link)
	if _, err := Publish(context.Background(), p, f.run, d, 8080, 8443, now); err != nil {
		t.Errorf("link relativo: %v", err)
	}
}

// o site feito a mao no formato do cais (o nginx-cais.sh, sem a marca) ja
// e do cais: Publicar reescreve sem guardar backup
func TestStatusSiteDoScriptEDoCais(t *testing.T) {
	p := newPaths(t)
	d := "pmiu.exemplo.com.br"
	f := &fakeHost{t: t, p: p, domain: d}
	script := "server {\n  listen 443 ssl;\n  server_name " + d + ";\n  location / {\n    proxy_pass https://127.0.0.1:8443;\n  }\n}\n"
	site := filepath.Join(p.Nginx, "sites-available", d+".conf")
	os.WriteFile(site, []byte(script), 0o644)
	os.Symlink(site, filepath.Join(p.Nginx, "sites-enabled", d+".conf"))
	if st, _ := Status(p, d, 8443); st != Cais {
		t.Errorf("status %q", st)
	}
	// outra porta do Traefik: nao e o cais desta config
	if st, _ := Status(p, d, 9443); st != Other {
		t.Errorf("status com outra porta %q", st)
	}
	// comentado nao vale
	os.WriteFile(site, []byte("server { server_name "+d+"; # proxy_pass https://127.0.0.1:8443;\n}\n"), 0o644)
	if st, _ := Status(p, d, 8443); st != Other {
		t.Errorf("status comentado %q", st)
	}
	os.WriteFile(site, []byte(script), 0o644)
	writeCert(t, p, d, now.Add(60*24*time.Hour), d)
	res, err := Publish(context.Background(), p, f.run, d, 8080, 8443, now)
	if err != nil || res.Backup != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(site + BackupSuffix); err == nil {
		t.Error("guardou backup do site do script")
	}
}
