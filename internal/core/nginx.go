package core

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/nginx"
)

// NginxSite e um dominio do cais e como ele esta no nginx da VPS.
type NginxSite struct {
	Domain string `json:"domain"`
	// App e o app que atende o dominio (vazio: o S3 do Garage).
	App string `json:"app,omitempty"`
	// State: "cais" (repassa pro Traefik), "outro" (o site de fora do
	// cais, o app antigo) ou vazio (nenhum site: o dominio nao chega).
	State nginx.State `json:"state,omitempty"`
	// Others sao outros arquivos do nginx que tambem atendem o dominio.
	Others []string `json:"others,omitempty"`
}

// NginxSites e a lista dos dominios do cais no nginx.
type NginxSites struct {
	// BehindProxy: o proxy do cais esta atras do nginx (sem isso o Traefik
	// atende direto e nada aqui se aplica).
	BehindProxy bool        `json:"behind_proxy"`
	Sites       []NginxSite `json:"sites,omitempty"`
}

// NginxPublish e o resultado de publicar um dominio no nginx.
type NginxPublish struct {
	Domain string `json:"domain"`
	// Backup e o site antigo guardado (vazio: nao havia, ou ja era do cais).
	Backup string `json:"backup,omitempty"`
	// NewCert: o certbot emitiu o certificado do nginx agora.
	NewCert bool `json:"new_cert,omitempty"`
	// Status e o codigo HTTP de https://<dominio>/ pelo nginx (0: o teste
	// falhou, motivo em ProbeError).
	Status     int      `json:"status,omitempty"`
	ProbeError string   `json:"probe_error,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
}

// errNotBehindProxy: sem o nginx na frente nao ha site pra trocar.
var errNotBehindProxy = errors.New("o proxy do cais nao esta atras de outro (Infra > proxy > Portas: Outro proxy): " +
	"o Traefik atende os dominios direto, sem o nginx")

// NginxSites lista os dominios dos apps (e o do S3) com o estado de cada
// um no nginx da VPS.
func (c *Core) NginxSites(ctx context.Context) (NginxSites, error) {
	cfg, err := config.Load(c.deps.ConfigPath)
	if err != nil {
		return NginxSites{}, err
	}
	out := NginxSites{BehindProxy: cfg.Proxy.BehindProxy}
	list, err := c.CheckApps(ctx)
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	add := func(domain, app string) {
		if domain == "" || seen[domain] {
			return
		}
		seen[domain] = true
		st, others := nginx.Status(c.deps.NginxPaths, domain, cfg.Proxy.HTTPSPort)
		out.Sites = append(out.Sites, NginxSite{Domain: domain, App: app, State: st, Others: others})
	}
	for _, a := range list.List {
		for _, ct := range a.Containers {
			for _, u := range ct.URLs {
				add(strings.TrimPrefix(u, "https://"), a.Name)
			}
		}
	}
	if cfg.HasStack("garage") {
		add(cfg.Hosts.S3, "")
	}
	slices.SortFunc(out.Sites, func(a, b NginxSite) int { return strings.Compare(a.Domain, b.Domain) })
	return out, nil
}

// PublishNginx poe um dominio do cais no nginx da VPS, repassando pro
// Traefik (o que o nginx-cais.sh fazia): guarda o site antigo do dominio,
// emite o certificado do nginx se falta e recarrega; se algo falha, o site
// anterior volta. Qualquer dominio: o que nenhum app do cais no ar atende
// (ainda) vira aviso, o Traefik responde 404 ate o deploy.
func (c *Core) PublishNginx(ctx context.Context, domain string) (NginxPublish, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	res := NginxPublish{Domain: domain}
	cfg, err := config.Load(c.deps.ConfigPath)
	if err != nil {
		return res, err
	}
	if !cfg.Proxy.BehindProxy {
		return res, errNotBehindProxy
	}
	if !nginx.ValidDomain(domain) {
		return res, fmt.Errorf("dominio invalido: %q", domain)
	}
	sites, err := c.NginxSites(ctx)
	if err != nil {
		return res, err
	}
	served := slices.ContainsFunc(sites.Sites, func(s NginxSite) bool { return s.Domain == domain })

	c.nginxMu.Lock()
	defer c.nginxMu.Unlock()
	l := c.deps.Logger.With("acao", "nginx", "dominio", domain)
	start := time.Now()
	r, err := nginx.Publish(ctx, c.deps.NginxPaths, c.deps.RunHost, domain, cfg.Proxy.HTTPPort, cfg.Proxy.HTTPSPort, c.deps.Now())
	res.Backup, res.NewCert, res.Warnings = r.Backup, r.NewCert, r.Warnings
	if !served {
		res.Warnings = append(res.Warnings, domain+" nao e dominio de nenhum app do cais no ar: o Traefik responde 404 "+
			"ate o deploy do app com ele (DOMINIO nas variaveis e a regra Host no compose)")
	}
	if err != nil {
		l.Error("publicar no nginx falhou", "erro", err)
		return res, err
	}
	l.Info("publicado no nginx", "certificado_novo", r.NewCert, "duracao", time.Since(start).Round(time.Millisecond))
	// o reload troca os workers aos poucos
	time.Sleep(c.nginxWait)
	if code, err := c.deps.ProbeHTTPS(ctx, domain); err != nil {
		res.ProbeError = err.Error()
	} else {
		res.Status = code
	}
	return res, nil
}

// runHost roda um programa do host com a saida junta.
func runHost(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// probeHTTPS pede https://<dominio>/ ao nginx desta VPS (127.0.0.1:443,
// com o nome no TLS e o certificado conferido) e devolve o codigo, sem
// seguir redirecionamento.
func probeHTTPS(ctx context.Context, domain string) (int, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	client := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, "127.0.0.1:443")
			},
			TLSClientConfig: &tls.Config{ServerName: domain},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+domain+"/", nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}
