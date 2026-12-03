package ui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/nginx"
)

// Nginx da VPS (migracao com o proxy do cais atras dele): no card do proxy,
// a lista dos dominios dos apps e o botao Publicar dos que ainda nao chegam
// no cais pelo nginx (o que o nginx-cais.sh fazia a mao). O campo Dominio
// publica qualquer um (o app pode subir depois).

// ids do campo e do botao de publicar o dominio digitado
const (
	nginxNewID = "nginx-new"
	nginxGoID  = "nginx-go"
)

type nginxPanel struct {
	sites  core.NginxSites
	loaded bool
	// asked: a lista ja foi pedida pra este card (o estado chega o tempo
	// todo; a lista pergunta ao docker de cada app, so ao abrir o card, no
	// Atualizar e depois de publicar)
	asked   bool
	err     string
	busy    string // dominio sendo publicado
	msg     string
	msgKind string // ok, danger, warn
	input   *textinput.Model
}

func newNginxInput() *textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = "ex: app.exemplo.com.br"
	ti.CharLimit = 253
	ti.SetWidth(30)
	return &ti
}

// nginxTyping: o foco esta no campo do dominio (as teclas vao pra ele).
func (m *model) nginxTyping() bool { return m.nginx.input.Focused() }

// nginxFocus foca o campo se id e ele (o foco dos botoes do servico mudou).
func (m *model) nginxFocus(id string) tea.Cmd {
	if id == nginxNewID {
		return m.nginx.input.Focus()
	}
	m.nginx.input.Blur()
	return nil
}

type nginxSitesMsg struct {
	sites core.NginxSites
	err   error
}

type nginxPublishMsg struct {
	res core.NginxPublish
	err error
}

// nginxShown: o card do proxy, ligado, com o proxy atras do nginx.
func (m *model) nginxShown(st core.StackStatus) bool {
	return st.Name == "proxy" && st.Enabled && m.setup.plan.Config.Proxy.BehindProxy
}

// nginxRefresh pede a lista de novo (Atualizar, r, aba aberta).
func (m *model) nginxRefresh() tea.Cmd {
	if !m.nginxShown(m.selectedStack()) {
		return nil
	}
	m.nginx.asked = true
	return m.nginxSitesCmd()
}

func (m *model) nginxSitesCmd() tea.Cmd {
	return func() tea.Msg {
		sites, err := m.api.NginxSites(context.Background())
		return nginxSitesMsg{sites, err}
	}
}

// nginxActions sao o campo do dominio, o Publicar dele e os botoes
// Publicar (dominios dos apps que nao estao no cais), depois dos botoes do
// servico: entram no Tab como eles.
func (m *model) nginxActions(st core.StackStatus) []string {
	if !m.nginxShown(st) {
		return nil
	}
	ids := []string{nginxNewID, nginxGoID}
	for _, s := range m.nginx.sites.Sites {
		if s.State != nginx.Cais {
			ids = append(ids, "nginx:"+s.Domain)
		}
	}
	return ids
}

func (m *model) publishNginx(domain string) tea.Cmd {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if m.busy() {
		return nil
	}
	if !nginx.ValidDomain(domain) {
		m.nginx.msgKind, m.nginx.msg = "danger", "Digite o dominio (ex: app.exemplo.com.br), sem https:// nem barra."
		if domain == "" {
			m.nginx.msg = "Digite o dominio no campo Dominio."
		}
		return nil
	}
	m.nginx.busy = domain
	m.nginx.msgKind, m.nginx.msg = "warn", "Publicando "+domain+" no nginx (site, certificado e reload)..."
	return func() tea.Msg {
		res, err := m.api.PublishNginx(context.Background(), domain)
		return nginxPublishMsg{res, err}
	}
}

func (m *model) onNginxPublish(msg nginxPublishMsg) tea.Cmd {
	m.nginx.busy = ""
	var b strings.Builder
	if msg.res.Backup != "" {
		b.WriteString("Site antigo guardado em " + msg.res.Backup + ". ")
	}
	switch {
	case msg.err != nil:
		m.nginx.msgKind = "danger"
		b.WriteString(firstLine(msg.err.Error()))
	case msg.res.ProbeError != "":
		m.nginx.msgKind = "warn"
		fmt.Fprintf(&b, "%s publicado, mas o teste falhou: %s", msg.res.Domain, firstLine(msg.res.ProbeError))
	default:
		m.nginx.msgKind = "ok"
		if msg.res.Domain == strings.ToLower(strings.TrimSpace(m.nginx.input.Value())) {
			m.nginx.input.SetValue("")
		}
		fmt.Fprintf(&b, "%s publicado: https://%s/ respondeu %d.", msg.res.Domain, msg.res.Domain, msg.res.Status)
	}
	for _, w := range msg.res.Warnings {
		b.WriteString("\nAviso: " + w)
		if m.nginx.msgKind == "ok" {
			m.nginx.msgKind = "warn"
		}
	}
	m.nginx.msg = b.String()
	// o foco pode estar num botao que sumiu (o dominio publicado)
	if n := len(m.serviceActions(m.selectedStack())); !m.infraInSub && m.infraFocus >= n {
		m.infraFocus = max(0, n-1)
	}
	return m.nginxSitesCmd()
}

func (m *model) onNginxSites(msg nginxSitesMsg) {
	m.nginx.loaded = true
	m.nginx.err = ""
	if msg.err != nil {
		m.nginx.err = firstLine(msg.err.Error())
		return
	}
	m.nginx.sites = msg.sites
}

// viewNginx e a secao dos dominios no card do proxy; focusID e o botao em
// foco (teclado).
func (m *model) viewNginx(w int, focusID string) string {
	t := m.th
	muted := t.fg(t.muted)
	wrap := lipgloss.NewStyle().Width(w)
	var b strings.Builder
	b.WriteString(t.bold().Render("Dominios no nginx da VPS") + "\n")
	b.WriteString(wrap.Inherit(muted).Render("O nginx segura as portas 80/443 e repassa pro cais so os dominios publicados aqui. "+
		"Publicar troca o site antigo do dominio (guardado como .antes-do-cais), emite o certificado do nginx se falta e recarrega; "+
		"se algo falha, o site anterior volta. Publique depois do deploy e da importacao dos dados.") + "\n\n")
	{
		label := "  " + lipgloss.NewStyle().Width(10).Render("Dominio")
		if focusID == nginxNewID {
			label = t.fg(t.accent).Bold(true).Render("› ") + t.fg(t.accent).Bold(true).Width(10).Render("Dominio")
		}
		btnLabel, k := "Publicar", btnNormal
		if m.nginx.busy != "" && m.nginx.busy == strings.ToLower(strings.TrimSpace(m.nginx.input.Value())) {
			btnLabel = "Publicando..."
		}
		if m.busy() {
			k = btnOff
		}
		b.WriteString(m.zones.Mark(nginxNewID, label+t.input(m.nginx.input, 30)) + "  " +
			m.zones.Mark(nginxGoID, t.button(btnLabel, k, focusID == nginxGoID)) + "\n")
		b.WriteString(muted.Render("  qualquer dominio com o DNS nesta VPS; os dos apps do cais estao abaixo") + "\n\n")
	}
	if m.nginx.msg != "" {
		c := map[string]lipgloss.Style{"ok": t.fg(t.ok), "danger": t.fg(t.danger)}[m.nginx.msgKind]
		if m.nginx.msgKind != "ok" && m.nginx.msgKind != "danger" {
			c = t.fg(t.warn)
		}
		b.WriteString(wrap.Inherit(c).Render(m.nginx.msg) + "\n\n")
	}
	switch {
	case m.nginx.err != "":
		b.WriteString(wrap.Foreground(t.danger).Render(m.nginx.err) + "\n")
	case !m.nginx.loaded:
		b.WriteString(muted.Render("carregando...") + "\n")
	case len(m.nginx.sites.Sites) == 0:
		b.WriteString(muted.Render("Nenhum dominio de app no ar.") + "\n")
	}
	domW := 12
	for _, s := range m.nginx.sites.Sites {
		domW = max(domW, min(40, len(s.Domain)))
	}
	for _, s := range m.nginx.sites.Sites {
		app := s.App
		if app == "" {
			app = "S3"
		}
		var state string
		switch s.State {
		case nginx.Cais:
			state = t.fg(t.ok).Render("✓ no cais")
		case nginx.Other:
			state = t.fg(t.warn).Render("site antigo")
		default:
			state = t.fg(t.danger).Render("sem site")
		}
		if len(s.Others) > 0 {
			state += muted.Render(" (tambem em " + strings.Join(s.Others, ", ") + ")")
		}
		line := "  " + lipgloss.NewStyle().Width(domW+2).Render(truncate(s.Domain, domW)) +
			muted.Width(16).Render(truncate(app, 14)) + state
		if s.State != nginx.Cais {
			id := "nginx:" + s.Domain
			label, k := "Publicar", btnNormal
			if m.nginx.busy == s.Domain {
				label = "Publicando..."
			}
			if m.busy() {
				k = btnOff
			}
			line += "  " + m.zones.Mark(id, t.button(label, k, id == focusID))
		}
		b.WriteString(truncate(line, w) + "\n")
	}
	return b.String()
}
