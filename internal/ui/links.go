package ui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Tela dos links (ctrl+t): os links e codigos abertos agora (GitHub App,
// Tailscale, login do backup, chave do backup, credencial do banco), um por linha, sem moldura e
// com o mouse liberado pro terminal: da pra selecionar e copiar com o mouse
// e abrir com cmd/ctrl+clique. Serve quando o Copiar nao chega na area de
// transferencia (o Terminal do macOS nao aceita o OSC 52 pelo SSH).

type copyable struct{ label, text string }

// openLinksMsg abre a tela dos links (o botao Selecionar de um painel).
type openLinksMsg struct{}

// copyables sao os links e codigos que a TUI mostra agora.
func (m *model) copyables() []copyable {
	var out []copyable
	if m.tab == tabInfra && m.db.open() && m.db.creds != nil {
		for _, f := range credFields(m.db.creds) {
			out = append(out, copyable{f.label + " (" + m.db.creds.Database + ")", f.value})
		}
	}
	if m.setup.ghLink != "" {
		out = append(out, copyable{"GitHub App", m.setup.ghLink})
	}
	if l := m.setup.tsLinkShown(); l != "" {
		out = append(out, copyable{"Tailscale (login)", l})
	}
	if lg := m.state.Backup.Login; lg != nil {
		out = append(out, copyable{"Backup: pagina do login", lg.URL}, copyable{"Backup: codigo", lg.Code})
	}
	if m.bk.priv != "" {
		out = append(out, copyable{"Chave privada do backup (guarde agora)", m.bk.priv})
	}
	return out
}

// linksKey: ctrl+t ou esc volta; o resto e ignorado.
func (m *model) linksKey(k string) {
	if k == "ctrl+t" || k == "esc" || k == "q" {
		m.linksOpen = false
	}
}

// viewLinks e texto puro: estilo e moldura atrapalham a selecao.
func (m *model) viewLinks() string {
	var b strings.Builder
	b.WriteString("Links e codigos pra copiar\n\n")
	b.WriteString(ansi.Wrap("Selecione com o mouse e copie (cmd+c no macOS; ctrl+shift+c no Linux). "+
		"No macOS, cmd+clique abre o link. ctrl+t ou esc volta.", m.w, " ") + "\n\n")
	list := m.copyables()
	if len(list) == 0 {
		b.WriteString("Nada pra copiar agora: os links aparecem aqui quando a tela mostra um (GitHub App, Tailscale, login do backup, credenciais de um banco).\n")
	}
	for _, c := range list {
		b.WriteString(c.label + ":\n")
		if m.w > 0 && len(c.text) > m.w {
			// mais largo que a tela: quebra em pedacos (junte ao colar)
			b.WriteString("(" + "em varias linhas: junte ao colar)\n")
			for s := c.text; s != ""; {
				n := min(m.w, len(s))
				b.WriteString(s[:n] + "\n")
				s = s[n:]
			}
		} else {
			b.WriteString(c.text + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}
