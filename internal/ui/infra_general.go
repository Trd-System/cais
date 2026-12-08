package ui

import (
	"context"
	"image/color"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/stacks"
)

// Secoes do servico selecionado na aba Infra, como as do app na aba Apps.
var infraSections = []string{"Geral", "Logs"}

const (
	infraGeneral = 0
	infraLogs    = 1
)

// serviceCtlMsg e a volta do Iniciar, Parar ou Reiniciar de um servico.
type serviceCtlMsg struct {
	name, action string
	err          error
}

// running diz se algum container do servico esta rodando (o botao vira
// Parar; sem nenhum, Iniciar).
func running(st core.StackStatus) bool {
	for _, c := range st.Containers {
		if c.State == "running" || c.State == "restarting" {
			return true
		}
	}
	return false
}

// stopped: ligado e instalado, com containers, todos parados.
func stopped(st core.StackStatus) bool {
	return st.Enabled && st.Installed && len(st.Containers) > 0 && !running(st)
}

// controlService inicia, para ou reinicia os containers do servico ligado
// (a config nao muda).
func (m *model) controlService(name, action string) tea.Cmd {
	if m.busy() {
		return nil
	}
	m.controlling, m.controlAction = name, action
	m.infraMsgStack = name
	verb := map[string]string{core.ServiceStart: "Iniciando", core.ServiceStop: "Parando", core.ServiceRestart: "Reiniciando"}[action]
	m.infraMsgC, m.infraMsg = "warn", verb+" "+name+"..."
	return func() tea.Msg {
		return serviceCtlMsg{name, action, m.api.ControlService(context.Background(), name, action)}
	}
}

func (m *model) onServiceCtl(msg serviceCtlMsg) tea.Cmd {
	m.controlling, m.controlAction = "", ""
	m.infraMsgStack = msg.name
	switch {
	case msg.err != nil:
		m.infraMsgC, m.infraMsg = "danger", firstLine(msg.err.Error())
	case msg.action == core.ServiceStop:
		m.infraMsgC, m.infraMsg = "ok", msg.name+" parado (continua ligado: Iniciar volta)."
	case msg.action == core.ServiceStart:
		m.infraMsgC, m.infraMsg = "ok", msg.name+" iniciado."
	default:
		m.infraMsgC, m.infraMsg = "ok", msg.name+" reiniciado."
	}
	return tea.Batch(m.stacksCmd(), m.syncInfraLogs(true))
}

// serviceActions sao os botoes do servico selecionado, na ordem do Tab.
func (m *model) serviceActions(st core.StackStatus) []string {
	ids := []string{"toggle:" + st.Name}
	if st.Enabled && m.needsApply(st.Name) {
		ids = append(ids, "apply:"+st.Name)
	}
	if st.Enabled && st.Installed {
		ids = append(ids, "ctl:"+st.Name, "restart:"+st.Name)
		if (st.Name == "postgres" || st.Name == "mysql") && running(st) {
			ids = append(ids, "console:"+st.Name)
		}
	}
	return append(ids, m.nginxActions(st)...)
}

// cfgIDs sao os campos da config do servico (proxy, Garage), se tiver.
func (m *model) cfgIDs() []string {
	if m.svc.shown {
		return m.svc.ids()
	}
	return nil
}

// subIDs sao os campos dos paineis do servico, depois dos botoes: a config
// (proxy, Garage) e o Novo banco ou Novo bucket.
func (m *model) subIDs() []string {
	ids := m.cfgIDs()
	if m.db.open() {
		ids = append(ids, m.db.ids()...)
	}
	return ids
}

// infraPos e a posicao do foco no formulario do Geral: os botoes do
// servico e depois os paineis dele.
func (m *model) infraPos() int {
	if m.infraInSub {
		n := len(m.serviceActions(m.selectedStack()))
		if m.svc.active {
			return n + m.svc.focus
		}
		return n + len(m.cfgIDs()) + m.db.focus
	}
	return m.infraFocus
}

func (m *model) setInfraPos(i int) tea.Cmd {
	actions, sub := m.serviceActions(m.selectedStack()), m.subIDs()
	n := len(actions) + len(sub)
	i = ((i % n) + n) % n
	if i < len(actions) {
		m.infraInSub, m.infraFocus = false, i
		m.db.blur()
		m.svc.blur()
		return m.nginxFocus(actions[i])
	}
	m.infraInSub = true
	m.nginx.input.Blur()
	i -= len(actions)
	if cfg := len(m.cfgIDs()); i < cfg {
		m.db.blur()
		m.svc.active = true
		return m.svc.setFocus(i)
	}
	i -= len(m.cfgIDs())
	m.svc.blur()
	m.db.active = true
	return m.db.setFocus(i)
}

// leaveInfraForm devolve o teclado pros cards.
func (m *model) leaveInfraForm() {
	m.infraForm, m.infraInSub, m.infraFocus = false, false, 0
	m.db.blur()
	m.svc.blur()
	m.nginx.input.Blur()
}

// pressAction e o clique ou enter num botao do servico.
func (m *model) pressAction(id string) tea.Cmd {
	kind, name, _ := strings.Cut(id, ":")
	switch kind {
	case "toggle":
		return m.toggle(name)
	case "apply":
		return m.apply(name)
	case "ctl":
		if running(m.selectedStack()) {
			return m.controlService(name, core.ServiceStop)
		}
		return m.controlService(name, core.ServiceStart)
	case "restart":
		return m.controlService(name, core.ServiceRestart)
	case "console":
		return m.openConsole(name)
	case "nginx":
		return m.publishNginx(name)
	case nginxGoID:
		return m.publishNginx(m.nginx.input.Value())
	}
	return nil
}

// syncInfraPanels abre no Geral os paineis do servico selecionado: a
// config (proxy, Garage) e o Novo banco ou Novo bucket (ligado e no ar).
func (m *model) syncInfraPanels() tea.Cmd {
	st := m.selectedStack()
	wantDB := ""
	if (st.Name == "postgres" || st.Name == "mysql" || st.Name == "garage") && st.Enabled && st.Installed {
		wantDB = st.Name
	}
	var cmd tea.Cmd
	if m.db.engine != wantDB {
		if wantDB == "" {
			m.db.close()
		} else {
			cmd = m.db.show(wantDB)
		}
		m.infraInSub = false
	}
	if want := hasConfig(st.Name); m.svc.shown != want || (want && m.svc.name != st.Name) {
		if want {
			m.svc.show(st.Name, m.setup.plan.Config)
		} else {
			m.svc.close()
		}
		m.infraInSub = false
	}
	if n := len(m.serviceActions(st)); !m.infraInSub && m.infraFocus >= n {
		m.infraFocus = max(0, n-1)
	}
	switch shown := m.nginxShown(st); {
	case shown && !m.nginx.asked:
		m.nginx.asked = true
		cmd = tea.Batch(cmd, m.nginxSitesCmd())
	case !shown:
		m.nginx.asked = false
	}
	return cmd
}

// selectInfra seleciona o card i (a secao aberta continua).
func (m *model) selectInfra(i int) tea.Cmd {
	if i != m.infraSel {
		m.leaveInfraForm()
		m.infraSel, m.infraContainer, m.infraScroll = i, 0, 0
	}
	return tea.Batch(m.syncInfraPanels(), m.syncInfraLogs(true))
}

func (m *model) viewSectionPills() string {
	var parts []string
	for i, s := range infraSections {
		parts = append(parts, m.zones.Mark("infra-sec:"+s, m.th.pill(i == m.infraSection).Render(s)), " ")
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, parts...)
}

// viewInfraHead e o titulo do servico com o estado e as secoes.
func (m *model) viewInfraHead(st core.StackStatus, w int) string {
	t := m.th
	mark, status, c := m.stackStatus(st)
	return ansi.Truncate(t.bold().Render(st.Name)+"  "+t.fg(c).Render(mark+" "+status), w, "…") + "\n" + m.viewSectionPills() + "\n"
}

// viewInfraGeneral e a secao Geral: os botoes do servico e o painel dele.
func (m *model) viewInfraGeneral(w, h int) string {
	t := m.th
	inner := w - 6
	wrap := lipgloss.NewStyle().Width(inner)
	muted := t.fg(t.muted)
	st := m.selectedStack()
	def, _ := stacks.Get(st.Name)

	top := m.viewInfraHead(st, inner) + "\n"
	var b strings.Builder
	b.WriteString(wrap.Inherit(muted).Render(def.Desc) + "\n\n")

	focusID := ""
	if m.infraForm && !m.infraInSub {
		actions := m.serviceActions(st)
		focusID = actions[min(m.infraFocus, len(actions)-1)]
	}
	btn := func(id, label string, k btnKind) string {
		if m.busy() {
			k = btnOff
		}
		return m.zones.Mark(id, t.button(label, k, id == focusID))
	}
	parts := []string{"  "}
	for _, id := range m.serviceActions(st) {
		if strings.HasPrefix(id, "nginx") {
			continue // na secao dos dominios, embaixo
		}
		var label string
		var k btnKind
		switch kind, _, _ := strings.Cut(id, ":"); kind {
		case "toggle":
			label, k = "Ligar", btnNormal
			if st.Enabled {
				label, k = "Desligar", btnDanger
			}
		case "apply":
			label, k = "Aplicar", btnNormal
		case "ctl":
			label, k = "Iniciar", btnNormal
			if running(st) {
				label, k = "Parar", btnWarn
			}
		case "restart":
			label, k = "Reiniciar", btnInfo
		case "console":
			label, k = map[string]string{"postgres": "psql", "mysql": "mysql"}[st.Name], btnInfo
		}
		if len(parts) > 1 {
			parts = append(parts, " ")
		}
		parts = append(parts, btn(id, label, k))
	}
	b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, parts...) + "\n")
	if _, detail, changing := m.serviceOperation(st.Name); changing && detail != "" {
		b.WriteString(wrap.Foreground(t.warn).Render("◌ "+detail) + "\n")
	}
	if m.infraMsg != "" && m.infraMsgStack == st.Name {
		c := map[string]lipgloss.Style{"ok": t.fg(t.ok), "danger": t.fg(t.danger)}[m.infraMsgC]
		if m.infraMsgC != "ok" && m.infraMsgC != "danger" {
			c = t.fg(t.warn)
		}
		b.WriteString(wrap.Inherit(c).Render(m.infraMsg) + "\n")
	}
	switch {
	case !st.Enabled:
		b.WriteString(wrap.Inherit(muted).Render("Desligado: Ligar grava na config e sobe o servico.") + "\n")
	case m.needsApply(st.Name):
		b.WriteString(wrap.Inherit(muted).Render("A config salva muda este servico (ou ele ainda nao subiu): Aplicar sobe de novo com ela.") + "\n")
	}
	if st.Enabled && st.Installed {
		b.WriteString(wrap.Inherit(muted).Render("Parar e Reiniciar: so os containers, continua ligado. "+
			"Desligar: tira da config e derruba os containers (os volumes ficam).") + "\n")
		if st.Name == "postgres" || st.Name == "mysql" {
			b.WriteString(wrap.Foreground(t.warn).Render("Parado, os apps que usam o banco caem e o backup falha.") + "\n")
		}
	}

	if st.Name == "garage" && st.Enabled && slices.Contains(m.state.Backup.SkipVolumes, "garage") {
		b.WriteString(wrap.Foreground(t.warn).Render("Os buckets estao fora do backup (Setup > Backups > Volumes).") + "\n")
	}
	if m.nginxShown(st) {
		b.WriteString("\n" + m.viewNginx(inner, focusID))
	}
	var subs []string
	if m.svc.shown {
		m.svc.fill(m.setup.plan.Config)
		m.svc.running = ""
		for _, ct := range st.Containers {
			if tag := stacks.TagOf(st.Name, ct.Image); tag != "" && ct.State == "running" {
				m.svc.running = tag
			}
		}
		subs = append(subs, m.svc.view(m.setup.plan.Config, st.Enabled, inner))
	}
	switch {
	case m.db.open():
		subs = append(subs, m.db.view(inner))
	case (st.Name == "postgres" || st.Name == "mysql" || st.Name == "garage") && st.Enabled:
		what := map[string]string{"postgres": "Novo banco", "mysql": "Novo banco", "garage": "Novo bucket"}[st.Name]
		subs = append(subs, wrap.Inherit(muted).Render(what+" aparece aqui quando o servico estiver no ar.")+"\n")
	}
	if !m.infraForm && len(subs) == 0 {
		b.WriteString("\n" + muted.Render("enter ou tab entra nos botoes · ←→ secao") + "\n")
	}
	var sub string
	for _, s := range subs {
		sub += t.rule(inner) + "\n" + s
	}
	// teclado: a linha do item em foco no corpo (-1: nao mexe no scroll)
	follow := -1
	if id := m.infraFocusID(); m.infraFollow && id != "" {
		if marker := zoneStart(m.zones.Mark(id, "\x00")); marker != "" {
			for i, l := range splitLines(b.String() + "\n" + sub) {
				if strings.Contains(l, marker) {
					follow = i
					break
				}
			}
		}
	}
	m.infraFollow = false
	var content string
	content, m.infraScroll = scrollGeneral(top, b.String(), sub, m.infraScroll, follow, h, muted)
	return t.panel(m.infraForm, w-2, h).MaxHeight(h + 2).Render(content)
}

// infraFocusID e a zona do item em foco no Geral (botao do servico ou
// campo de um painel); vazio sem foco.
func (m *model) infraFocusID() string {
	switch {
	case !m.infraForm:
		return ""
	case !m.infraInSub:
		actions := m.serviceActions(m.selectedStack())
		return actions[min(m.infraFocus, len(actions)-1)]
	case m.svc.active:
		return m.svc.focusID()
	case m.db.open():
		return m.db.focusID()
	}
	return ""
}

// zoneStart e o marcador de inicio de uma zona: Mark(id, "\x00") e
// inicio + \x00 + fim. Vazio se as zonas estao desligadas.
func zoneStart(marked string) string {
	start, _, ok := strings.Cut(marked, "\x00")
	if !ok {
		return ""
	}
	return start
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// scrollGeneral junta o Geral na altura h: o titulo e as secoes sempre no
// topo, o resto (botoes do servico e paineis) rolado em scroll linhas. Com
// follow >= 0 (a linha do item em foco no corpo), rola so o necessario pra
// ela aparecer. Devolve o desenho e o scroll ajustado ao conteudo.
func scrollGeneral(top, mid, sub string, scroll, follow, h int, muted lipgloss.Style) (string, int) {
	head, body := splitLines(top), splitLines(mid)
	if sub != "" {
		body = append(body, append([]string{""}, splitLines(sub)...)...)
	}
	avail := max(1, h-len(head))
	if follow >= 0 {
		// a linha de cima e a de baixo podem virar o aviso de mais
		// conteudo; embaixo do foco ficam umas linhas a vista (o resultado
		// do botao, o erro do campo)
		below := min(4, max(0, avail-4))
		if follow < scroll+1 {
			scroll = max(0, follow-1)
		}
		if follow+below > scroll+avail-2 {
			scroll = follow + below - avail + 2
		}
	}
	scroll = max(0, min(scroll, len(body)-avail))
	visible := body
	if len(body) > avail {
		visible = append([]string(nil), body[scroll:scroll+avail]...)
		if scroll > 0 {
			visible[0] = muted.Render("  ↑ mais acima (roda do mouse)")
		}
		if scroll+avail < len(body) {
			visible[len(visible)-1] = muted.Render("  ↓ mais abaixo (roda do mouse)")
		}
	}
	return strings.Join(append(head, visible...), "\n"), scroll
}

// stackStatus e o estado curto do servico (card e titulo).
func (m *model) stackStatus(st core.StackStatus) (string, string, color.Color) {
	t := m.th
	if m.controlling == st.Name {
		return "◌", map[string]string{core.ServiceStart: "iniciando...", core.ServiceStop: "parando...", core.ServiceRestart: "reiniciando..."}[m.controlAction], t.warn
	}
	if on, _, changing := m.serviceOperation(st.Name); changing {
		if on {
			return "◌", "ligando...", t.warn
		}
		return "◌", "desligando...", t.warn
	}
	switch {
	case st.Error != "":
		return "✗", "erro", t.danger
	case !st.Enabled:
		return "·", "desligado", t.muted
	case !st.Installed:
		return "○", "ainda nao subiu", t.muted
	case stopped(st):
		return "■", "parado", t.muted
	case st.Healthy():
		return "✓", "no ar", t.ok
	}
	return "✗", "com problema", t.danger
}
