// Package nginx publica um dominio do cais pelo nginx da VPS, na migracao
// com outro proxy na frente (config proxy.behind_proxy): o nginx segura as
// portas 80/443 e repassa o dominio pro Traefik no 127.0.0.1. E o que o
// nginx-cais.sh fazia a mao: o site do dominio, o certificado do nginx
// (certbot) e o reload, com volta ao site anterior se algo falha.
//
// So mexe no arquivo <dominio>.conf de sites-available (e no link em
// sites-enabled). O site antigo com esse nome vira <dominio>.conf.antes-do-cais;
// outro arquivo que tambem atende o dominio so e avisado.
package nginx

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Marker abre o site escrito pelo cais: o que tem a marca e do cais.
const Marker = "# gerenciado pelo cais"

// BackupSuffix e o sufixo do site antigo guardado na primeira troca.
const BackupSuffix = ".antes-do-cais"

// Paths sao as pastas do nginx e do certbot (testes trocam).
type Paths struct {
	Nginx       string // /etc/nginx
	LetsEncrypt string // /etc/letsencrypt
}

// DefaultPaths sao as do Debian/Ubuntu.
var DefaultPaths = Paths{Nginx: "/etc/nginx", LetsEncrypt: "/etc/letsencrypt"}

// Runner roda um programa do host (nginx, systemctl, certbot) e devolve a
// saida junta (stdout e stderr).
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// State e como o dominio esta no nginx.
type State string

const (
	None  State = ""      // nenhum site atende o dominio
	Cais  State = "cais"  // o site do cais (repassa pro Traefik)
	Other State = "outro" // um site de fora do cais (o app antigo)
)

func (p Paths) site(domain string) string {
	return filepath.Join(p.Nginx, "sites-available", domain+".conf")
}

func (p Paths) enabled(domain string) string {
	return filepath.Join(p.Nginx, "sites-enabled", domain+".conf")
}

// CertDir acha o certificado do certbot que cobre o dominio e ainda vale
// (live/<dominio>, ou outro nome como <dominio>-0001 ou um com varios
// dominios): o que vence por ultimo. Vazio: nenhum.
func CertDir(p Paths, domain string, now time.Time) string {
	dirs, _ := filepath.Glob(filepath.Join(p.LetsEncrypt, "live", "*"))
	best, bestEnd := "", time.Time{}
	for _, d := range dirs {
		b, err := os.ReadFile(filepath.Join(d, "fullchain.pem"))
		if err != nil {
			continue
		}
		block, _ := pem.Decode(b)
		if block == nil {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !now.Before(c.NotAfter) || c.VerifyHostname(domain) != nil {
			continue
		}
		// o de nome igual ao dominio ganha empate
		if c.NotAfter.After(bestEnd) || (c.NotAfter.Equal(bestEnd) && filepath.Base(d) == domain) {
			best, bestEnd = d, c.NotAfter
		}
	}
	return best
}

var validDomain = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// ValidDomain diz se o nome serve de dominio (e de nome de arquivo).
func ValidDomain(d string) bool { return len(d) <= 253 && validDomain.MatchString(d) }

// IsCais diz se o site repassa pro Traefik do cais: o escrito pelo cais
// (com a marca) ou um feito a mao no mesmo formato (o nginx-cais.sh), com
// proxy_pass pra https://127.0.0.1:<httpsPort>.
func IsCais(conf []byte, httpsPort int) bool {
	if bytes.HasPrefix(conf, []byte(Marker)) {
		return true
	}
	return regexp.MustCompile(fmt.Sprintf(`\bproxy_pass\s+https://127\.0\.0\.1:%d\s*;`, httpsPort)).Match(stripComments(conf))
}

// Status diz se o dominio tem site no nginx (do cais ou de fora) e quais
// outros arquivos ativos tambem declaram ele no server_name. httpsPort e a
// porta HTTPS do Traefik (o site que repassa pra ela e do cais).
func Status(p Paths, domain string, httpsPort int) (State, []string) {
	var others []string
	st := None
	files, _ := filepath.Glob(filepath.Join(p.Nginx, "sites-enabled", "*"))
	conf, _ := filepath.Glob(filepath.Join(p.Nginx, "conf.d", "*.conf"))
	for _, f := range append(files, conf...) {
		b, err := os.ReadFile(f)
		if err != nil || !servesDomain(b, domain) {
			continue
		}
		if f == p.enabled(domain) {
			st = Other
			if IsCais(b, httpsPort) {
				st = Cais
			}
			continue
		}
		others = append(others, filepath.Base(f))
	}
	if st == None && len(others) > 0 {
		st = Other
	}
	return st, others
}

var serverName = regexp.MustCompile(`\bserver_name\s+([^;]+);`)

func servesDomain(conf []byte, domain string) bool {
	for _, m := range serverName.FindAllSubmatch(stripComments(conf), -1) {
		if slices.Contains(strings.Fields(string(m[1])), domain) {
			return true
		}
	}
	return false
}

func stripComments(b []byte) []byte {
	lines := bytes.Split(b, []byte("\n"))
	for i, l := range lines {
		if j := bytes.IndexByte(l, '#'); j >= 0 {
			lines[i] = l[:j]
		}
	}
	return bytes.Join(lines, []byte("\n"))
}

// Render e o site do dominio: a 80 manda pro HTTPS (menos o desafio do
// Let's Encrypt, que vai pro Traefik: o certbot --nginx poe a regra exata
// dele na hora) e, com certificado, a 443 repassa pro Traefik com o nome
// do dominio no TLS (o Traefik escolhe o app pelo SNI).
// certDir vazio: so a 80 (o certbot emite antes da 443 existir).
func Render(p Paths, domain string, httpPort, httpsPort int, certDir string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `%s: cais nginx publish %s (o site antigo, se havia, ficou em %s%s)
server {
    listen 80;
    listen [::]:80;
    server_name %s;

    location /.well-known/acme-challenge/ {
        proxy_pass http://127.0.0.1:%d;
        proxy_set_header Host $host;
    }
    location / { return 301 https://$host$request_uri; }
}
`, Marker, domain, filepath.Base(p.site(domain)), BackupSuffix, domain, httpPort)
	if certDir == "" {
		return b.String()
	}
	le := p.LetsEncrypt
	fmt.Fprintf(&b, `
server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name %s;

    ssl_certificate %s;
    ssl_certificate_key %s;
    include %s;
    ssl_dhparam %s;

    client_max_body_size 0;
    location / {
        proxy_pass https://127.0.0.1:%d;
        proxy_ssl_server_name on;
        proxy_ssl_name $host;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_read_timeout 30m;
    }
}
`, domain, filepath.Join(certDir, "fullchain.pem"), filepath.Join(certDir, "privkey.pem"),
		filepath.Join(le, "options-ssl-nginx.conf"), filepath.Join(le, "ssl-dhparams.pem"), httpsPort)
	return b.String()
}

// Result e o que Publish fez.
type Result struct {
	Backup   string   // o site antigo guardado (vazio: nao havia ou ja era do cais)
	NewCert  bool     // o certbot emitiu o certificado agora
	Warnings []string // outros sites com o dominio, renovacao fora do nginx
}

// Publish poe o dominio no nginx repassando pro Traefik: guarda o site
// antigo, escreve o do cais (so a 80 se ainda nao ha certificado, pro
// certbot emitir), confere com nginx -t e recarrega. Qualquer falha volta
// o site anterior e recarrega.
func Publish(ctx context.Context, p Paths, run Runner, domain string, httpPort, httpsPort int, now time.Time) (Result, error) {
	var res Result
	if !ValidDomain(domain) {
		return res, fmt.Errorf("dominio invalido: %q", domain)
	}
	if _, err := run(ctx, "nginx", "-v"); err != nil {
		return res, errors.New("nginx nao encontrado nesta VPS")
	}
	site, link := p.site(domain), p.enabled(domain)
	prev, err := os.ReadFile(site)
	hadSite := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, err
	}
	li, linkErr := os.Lstat(link)
	hadLink := linkErr == nil
	// o site ativo tem que ser o link pro de sites-available: outro arquivo
	// com esse nome continuaria valendo (e nao e do cais pra trocar)
	if hadLink {
		dst, err := os.Readlink(link)
		if li.Mode()&os.ModeSymlink == 0 || err != nil || (dst != site && filepath.Join(filepath.Dir(link), dst) != site) {
			return res, fmt.Errorf("%s nao e o link pra %s: ajuste a mao (o cais so troca o site de sites-available)", link, site)
		}
	}
	if hadSite && !IsCais(prev, httpsPort) {
		backup := site + BackupSuffix
		if _, err := os.Stat(backup); errors.Is(err, os.ErrNotExist) {
			if err := os.WriteFile(backup, prev, 0o644); err != nil {
				return res, fmt.Errorf("guardando o site antigo: %w", err)
			}
			res.Backup = backup
		}
	}
	// volta ao que era: o site anterior (ou nenhum) e o reload
	restore := func(cause error) error {
		if hadSite {
			os.WriteFile(site, prev, 0o644)
		} else {
			os.Remove(site)
		}
		if !hadLink {
			os.Remove(link)
		}
		if _, err := run(ctx, "nginx", "-t"); err == nil {
			run(ctx, "systemctl", "reload", "nginx")
		}
		return cause
	}
	if err := ensureUpgradeMap(p); err != nil {
		return res, err
	}
	apply := func(certDir string) error {
		if err := os.WriteFile(site, []byte(Render(p, domain, httpPort, httpsPort, certDir)), 0o644); err != nil {
			return err
		}
		if _, err := os.Lstat(link); errors.Is(err, os.ErrNotExist) {
			if err := os.Symlink(site, link); err != nil {
				return err
			}
		}
		if out, err := run(ctx, "nginx", "-t"); err != nil {
			return fmt.Errorf("nginx -t recusou o site: %s", lastLine(out, err))
		}
		if out, err := run(ctx, "systemctl", "reload", "nginx"); err != nil {
			return fmt.Errorf("reload do nginx: %s", lastLine(out, err))
		}
		return nil
	}

	cert := CertDir(p, domain, now)
	if err := apply(cert); err != nil {
		return res, restore(err)
	}
	if cert == "" {
		if _, err := run(ctx, "certbot", "--version"); err != nil {
			return res, restore(errors.New("certbot nao encontrado (apt install certbot python3-certbot-nginx)"))
		}
		out, err := run(ctx, "certbot", "certonly", "--nginx", "-d", domain, "--non-interactive", "--keep-until-expiring")
		if err != nil {
			return res, restore(fmt.Errorf("certbot nao emitiu o certificado de %s (o DNS aponta pra esta VPS?): %s", domain, lastLine(out, err)))
		}
		res.NewCert = true
		if cert = CertDir(p, domain, now); cert == "" {
			return res, restore(fmt.Errorf("o certbot terminou mas nao achei o certificado de %s em %s/live", domain, p.LetsEncrypt))
		}
		if err := apply(cert); err != nil {
			return res, restore(err)
		}
	}
	if a := renewalAuthenticator(p, filepath.Base(cert)); a != "" && a != "nginx" {
		res.Warnings = append(res.Warnings, fmt.Sprintf("o certificado do nginx renova pelo %s, que nao passa por este site: "+
			"rode certbot certonly --nginx -d %s --force-renewal (uma vez) pra renovar pelo nginx", a, domain))
	}
	if _, others := Status(p, domain, httpsPort); len(others) > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("outro site do nginx tambem atende %s: %s (o nginx usa so um; desative o antigo)",
			domain, strings.Join(others, ", ")))
	}
	return res, nil
}

// ensureUpgradeMap cria o map do $connection_upgrade (websocket: o
// Connection: upgrade so quando o cliente pede) se o nginx nao tem.
func ensureUpgradeMap(p Paths) error {
	files, _ := filepath.Glob(filepath.Join(p.Nginx, "conf.d", "*.conf"))
	for _, f := range append(files, filepath.Join(p.Nginx, "nginx.conf")) {
		if b, err := os.ReadFile(f); err == nil && bytes.Contains(b, []byte("$connection_upgrade")) {
			return nil
		}
	}
	return os.WriteFile(filepath.Join(p.Nginx, "conf.d", "connection-upgrade.conf"),
		[]byte("map $http_upgrade $connection_upgrade { default upgrade; '' close; }\n"), 0o644)
}

var authenticator = regexp.MustCompile(`(?m)^\s*authenticator\s*=\s*(\S+)`)

func renewalAuthenticator(p Paths, lineage string) string {
	b, err := os.ReadFile(filepath.Join(p.LetsEncrypt, "renewal", lineage+".conf"))
	if err != nil {
		return ""
	}
	if m := authenticator.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

func lastLine(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}
