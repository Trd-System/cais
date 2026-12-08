package ui

import (
	"context"
	"image/color"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/host"
)

// A sub-aba Acessos do Setup: quem entra na VPS pelo SSH, uma linha por
// chave, com o que ela pode (TUI, admin). O formulario e o mesmo pra chave
// nova e pra editar: a chave e, com ela valida, os dois checks. Fora do MCP:
// a IA nao da nem tira acesso.

type (
	accessLoadedMsg struct {
		a   host.Access
		err error
	}
	accessDoneMsg struct {
		detail string
		saved  bool // foi o Salvar do formulario
		err    error
	}
)

// accessState e o que a sub-aba guarda.
type accessState struct {
	a      host.Access
	loaded bool
	err    string
	msg    string
	msgC   string
	// arm: o Remover (ou o Salvar que tira o admin) apertado uma vez
	arm string
	// fp e a impressao digital da chave no campo ("": vazia ou invalida);
	// tui e admin sao os checks dela
	fp                     string
	tui, admin             bool
	key, user, pass, pass2 *textinput.Model
}

func (p *setupPage) newAccessInputs(newInput func(string, bool) *textinput.Model) {
	p.acc.key = newInput("ssh-ed25519 AAAA... nome@computador", false)
	p.acc.key.SetWidth(60)
	p.acc.user = newInput("ex: maria", false)
	p.acc.pass = newInput("pelo menos 8 caracteres", true)
	p.acc.pass2 = newInput("a mesma senha", true)
}

// loadAccess pede ao daemon quem entra.
func (p *setupPage) loadAccess() tea.Cmd {
	api := p.api
	return func() tea.Msg {
		a, err := api.HostAccess(context.Background())
		return accessLoadedMsg{a, err}
	}
}

// accessItems sao os itens com teclado dos Acessos, na ordem do Tab.
func (p *setupPage) accessItems() []*item {
	var items []*item
	add := func(id, label string, kind int, input *textinput.Model) {
		items = append(items, &item{id: id, label: label, kind: kind, input: input, section: secAcessos})
	}
	for _, k := range p.acc.a.Keys {
		if k.Key != "" {
			add("aked:"+k.Fingerprint, "Editar", kindButton, nil)
		}
		add("akrm:"+k.Fingerprint, "Remover", kindButton, nil)
	}
	for _, ad := range p.acc.a.Admins {
		if ad.Keys == 0 {
			add("adrm:"+ad.Name, "Remover usuario", kindButton, nil)
		}
	}
	add("accKey", "Chave publica", kindInput, p.acc.key)
	add("accTUI", "TUI", kindButton, nil)
	add("accAdmin", "Admin", kindButton, nil)
	add("accUser", "Usuario", kindInput, p.acc.user)
	add("accPass", "Senha do sudo", kindInput, p.acc.pass)
	add("accPass2", "De novo", kindInput, p.acc.pass2)
	add("accSave", "Salvar", kindButton, nil)
	add("accCancel", "Cancelar", kindButton, nil)
	return items
}

// known e a chave da lista com essa impressao digital (nil: nova).
func (s *accessState) known(fp string) *host.SSHKey {
	for i := range s.a.Keys {
		if s.a.Keys[i].Fingerprint == fp {
			return &s.a.Keys[i]
		}
	}
	return nil
}

// keyAdmins sao as contas de admin em que a chave entra.
func keyAdmins(k *host.SSHKey) []string {
	var out []string
	for _, u := range k.Users {
		if u != "root" && u != host.CaisUser {
			out = append(out, u)
		}
	}
	return out
}

// syncKey acerta os checks quando a chave do campo muda: os de uma que ja
// entra sao os que ela tem; uma nova comeca so com a TUI. O usuario vem
// sugerido do comentario da chave (maria@pc: maria).
func (p *setupPage) syncKey() {
	a := &p.acc
	fp, comment := "", ""
	if _, k, err := host.ParseKey(a.key.Value()); err == nil {
		fp, comment = k.Fingerprint, k.Comment
	}
	if fp == a.fp {
		return
	}
	a.fp, a.arm, a.msg = fp, "", ""
	a.tui, a.admin = a.a.TUI, !a.a.TUI
	a.user.SetValue(suggestUser(comment))
	a.pass.SetValue("")
	a.pass2.SetValue("")
	if k := a.known(fp); k != nil {
		admins := keyAdmins(k)
		a.admin = len(admins) > 0 || !a.a.TUI
		a.tui = a.a.TUI && (a.admin || slices.Contains(k.Users, host.CaisUser))
		if len(admins) > 0 {
			a.user.SetValue(admins[0])
		}
	}
}

// suggestUser tira um nome de usuario do comentario da chave.
func suggestUser(comment string) string {
	name, _, _ := strings.Cut(comment, "@")
	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return -1
	}, strings.ToLower(name))
	name = strings.TrimLeft(name, "0123456789-_")
	if name == "root" || name == host.CaisUser {
		return ""
	}
	return name
}

func (p *setupPage) clearAccess() {
	for _, ti := range []*textinput.Model{p.acc.key, p.acc.user, p.acc.pass, p.acc.pass2} {
		ti.SetValue("")
	}
	p.acc.fp = ""
}

// accessUpdate trata as respostas do daemon.
func (p *setupPage) accessUpdate(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case accessLoadedMsg:
		p.acc.loaded = true
		p.acc.err = ""
		if msg.err != nil {
			p.acc.err = firstLine(msg.err.Error())
		} else {
			p.acc.a = msg.a
			p.acc.fp = "" // os checks seguem a lista nova
			p.syncKey()
		}
		p.rebuild()
	case accessDoneMsg:
		if msg.err != nil {
			p.acc.msgC, p.acc.msg = "danger", "Nao deu: "+firstLine(msg.err.Error())
			return nil
		}
		// a chave sai do campo so quando deu certo (com erro, corrige e
		// manda de novo)
		if msg.saved {
			p.clearAccess()
		}
		p.acc.msgC, p.acc.msg = "ok", msg.detail
		return p.loadAccess()
	}
	return nil
}

// accessActivate e o Enter ou clique num botao dos Acessos.
func (p *setupPage) accessActivate(id string, armed bool) tea.Cmd {
	api := p.api
	done := func(fn func(context.Context) (string, error)) tea.Cmd {
		return func() tea.Msg {
			d, err := fn(context.Background())
			return accessDoneMsg{d, id == "accSave", err}
		}
	}
	switch {
	case strings.HasPrefix(id, "aked:"):
		k := p.acc.known(strings.TrimPrefix(id, "aked:"))
		if k == nil {
			return nil
		}
		p.clearAccess()
		p.acc.msg = ""
		p.acc.key.SetValue(k.Key)
		p.syncKey()
		if p.acc.a.TUI {
			return p.focusAt(p.index("accTUI"))
		}
		return p.focusAt(p.index("accAdmin"))
	case id == "accCancel":
		p.clearAccess()
		p.acc.msg = ""
		return p.focusAt(p.index("accKey"))
	case id == "accTUI":
		switch {
		case !p.acc.a.TUI:
			p.acc.msgC, p.acc.msg = "warn", "Sem o usuario cais (o install.sh rodou sem --ssh), a TUI pelo SSH nao existe nesta VPS."
		case p.acc.admin:
			p.acc.msgC, p.acc.msg = "warn", "Todo admin entra tambem na TUI. Pra mudar, desmarque o Admin antes."
		default:
			p.acc.tui, p.acc.msg = !p.acc.tui, ""
		}
		return nil
	case id == "accAdmin":
		p.acc.admin, p.acc.msg = !p.acc.admin, ""
		if p.acc.admin {
			p.acc.tui = p.acc.a.TUI
		}
		return nil
	case strings.HasPrefix(id, "akrm:") || strings.HasPrefix(id, "adrm:"):
		if !armed {
			p.acc.arm = id
			what := "Tirar essa chave? Quem usa ela nao entra mais, nem na TUI nem como admin."
			if strings.HasPrefix(id, "adrm:") {
				what = "Tirar o usuario " + strings.TrimPrefix(id, "adrm:") + "? Sai do sudo e a conta expira: o que roda com ele (cron, scripts) para. A pasta fica."
			}
			p.acc.msgC, p.acc.msg = "warn", what+" Aperte de novo pra confirmar."
			return nil
		}
		p.acc.msgC, p.acc.msg = "warn", "Tirando..."
		req := core.RemoveAccessRequest{Fingerprint: strings.TrimPrefix(id, "akrm:")}
		if strings.HasPrefix(id, "adrm:") {
			req = core.RemoveAccessRequest{Admin: strings.TrimPrefix(id, "adrm:")}
		}
		return done(func(ctx context.Context) (string, error) { return api.RemoveAccess(ctx, req) })
	case id == "accSave":
		return p.saveAccess(armed, done)
	}
	return nil
}

// saveAccess aplica os checks na chave do campo: da o que falta ou, com o
// Admin desmarcado numa chave de admin, deixa so a TUI (dois apertos).
func (p *setupPage) saveAccess(armed bool, done func(func(context.Context) (string, error)) tea.Cmd) tea.Cmd {
	api, a := p.api, &p.acc
	req := host.AccessRequest{Key: strings.TrimSpace(a.key.Value())}
	fail := func(id, msg string) tea.Cmd {
		a.msgC, a.msg = "danger", msg
		return p.focusAt(p.index(id))
	}
	switch k := a.known(a.fp); {
	case !a.tui && !a.admin:
		return fail("accTUI", "Marque a TUI, o Admin ou os dois. Pra tirar a chave, use o Remover da lista.")
	case a.admin:
		req.Admin, req.Password = strings.TrimSpace(a.user.Value()), a.pass.Value()
		if req.Admin == "" {
			return fail("accUser", "Falta o usuario do admin (um por pessoa, ex: maria).")
		}
		if req.Password != a.pass2.Value() {
			a.pass2.SetValue("")
			return fail("accPass2", "As senhas nao conferem.")
		}
	case k != nil && len(keyAdmins(k)) > 0:
		if !armed {
			a.arm = "accSave"
			a.msgC, a.msg = "warn", "Tirar o admin dessa chave ("+strings.Join(keyAdmins(k), ", ")+")? Ela fica so na TUI. Aperte de novo pra confirmar."
			return nil
		}
		a.msgC, a.msg = "warn", "Tirando o admin..."
		rm := core.RemoveAccessRequest{Fingerprint: a.fp, KeepTUI: true}
		return done(func(ctx context.Context) (string, error) { return api.RemoveAccess(ctx, rm) })
	}
	// a senha sai dos campos na hora; a chave, quando der certo
	a.pass.SetValue("")
	a.pass2.SetValue("")
	a.msgC, a.msg = "warn", "Salvando..."
	return done(func(ctx context.Context) (string, error) { return api.AddAccess(ctx, req) })
}

// viewAccess desenha os Acessos: as chaves e o formulario.
func (p *setupPage) viewAccess(w int) string {
	t, a := p.th, p.acc.a
	muted := t.fg(t.muted)
	wrap := lipgloss.NewStyle().Width(w)
	focusID := ""
	if p.inForm {
		focusID = p.items[p.focus].id
	}
	button := func(id, label string, k btnKind) string {
		return focusMarked(focusID == id, p.zones.Mark(id, t.button(label, k, focusID == id)))
	}
	chip := func(id, label string) string {
		if p.acc.arm == id {
			label = "Confirmar"
		}
		return focusMarked(focusID == id, p.zones.Mark(id, t.chip(label, btnNormal, focusID == id)))
	}
	var rows []string
	if p.env.Tailscale.Connected() && !p.sshPublic() {
		rows = append(rows, "", wrap.Foreground(t.warn).Render("O SSH so entra pela tailnet: alem da chave, a pessoa precisa da VPS no Tailscale dela. "+
			"No painel do Tailscale (login.tailscale.com/admin/machines), menu ... da VPS > Share (so esta maquina), "+
			"ou Users > Invite (a tailnet inteira)."))
	}
	switch {
	case p.acc.err != "":
		rows = append(rows, "", wrap.Foreground(t.danger).Render("Nao deu pra ler os acessos: "+p.acc.err))
	case !p.acc.loaded:
		rows = append(rows, "", muted.Render("Lendo..."))
	default:
		rows = append(rows, "", t.bold().Render("Chaves")+muted.Render("  uma por pessoa"))
		if len(a.Keys) == 0 {
			rows = append(rows, muted.Render("  nenhuma"))
		}
		// colunas alinhadas: nome, TUI e admin
		nameW, adminW := 0, 0
		for i := range a.Keys {
			nameW = max(nameW, lipgloss.Width(keyName(&a.Keys[i])))
			adminW = max(adminW, lipgloss.Width(adminLabel(&a.Keys[i])))
		}
		nameW, adminW = min(nameW, 36), min(adminW, 34)
		cell := func(on bool, text string, width int) string {
			mark, style := t.fg(t.ok).Render("✓ "), t.fg(t.text)
			if !on {
				mark, style = muted.Render("✗ "), muted
			}
			return mark + style.Width(width).Render(ansi.Truncate(text, width, "…")) + "  "
		}
		for i := range a.Keys {
			k := &a.Keys[i]
			line := "  " + t.bold().Width(nameW).Render(ansi.Truncate(keyName(k), nameW, "…")) + "  " +
				cell(slices.Contains(k.Users, host.CaisUser), "TUI", 3) + cell(len(keyAdmins(k)) > 0, adminLabel(k), adminW)
			if k.Key != "" {
				line += chip("aked:"+k.Fingerprint, "Editar") + " "
			}
			line += chip("akrm:"+k.Fingerprint, "Remover")
			if sameName(a.Keys, k) {
				line += muted.Render("  " + shortFP(k.Fingerprint))
			}
			if slices.Contains(k.Users, "root") {
				line += muted.Render("  +root")
			}
			rows = append(rows, wrap.Render(line))
		}
		// admin que ficou sem chave nao aparece em nenhuma linha de cima
		first := true
		for _, ad := range a.Admins {
			if ad.Keys > 0 {
				continue
			}
			if first {
				rows = append(rows, "", t.bold().Render("Usuarios admin sem chave")+muted.Render("  nao entram pelo SSH, mas a conta e o sudo continuam"))
				first = false
			}
			rows = append(rows, "  "+t.bold().Render(ad.Name)+"  "+chip("adrm:"+ad.Name, "Remover usuario"))
		}
	}

	title := "Dar acesso"
	if k := p.acc.known(p.acc.fp); k != nil {
		title = "Acesso de " + keyName(k)
	}
	rows = append(rows, "", t.rule(w), t.bold().Render(title))
	if p.acc.fp == "" {
		rows = append(rows, muted.Width(w).Render("Cole a chave PUBLICA da pessoa (o conteudo do ~/.ssh/id_ed25519.pub; se ela nao tiver: ssh-keygen -t ed25519) e escolha o que ela pode."))
	}
	field := func(id, label, note string, in *textinput.Model, width, pad int) {
		marker, style := "  ", t.fg(t.text)
		if focusID == id {
			marker, style = t.fg(t.accent).Bold(true).Render("› "), t.fg(t.accent).Bold(true)
		}
		rows = append(rows, strings.Repeat(" ", pad)+focusMarked(focusID == id, p.zones.Mark(id, marker+style.Width(16).Render(label)+t.input(in, width)))+muted.Render(note))
	}
	check := func(id, label, note string, on bool) {
		box, marker, style := "[ ] ", "  ", t.fg(t.text)
		if on {
			box = "[x] "
		}
		if focusID == id {
			marker, style = t.fg(t.accent).Bold(true).Render("› "), t.fg(t.accent).Bold(true)
		}
		head := focusMarked(focusID == id, p.zones.Mark(id, marker+style.Width(11).Render(box+label)))
		rows = append(rows, lipgloss.JoinHorizontal(lipgloss.Top, head, muted.Width(max(10, w-14)).Render(note)))
	}
	rows = append(rows, "")
	field("accKey", "Chave publica", "", p.acc.key, min(80, max(20, w-20)), 0)
	if hint, c := p.keyHint(); hint != "" {
		rows = append(rows, lipgloss.NewStyle().Width(w).PaddingLeft(18).Foreground(c).Render(hint))
	}
	if p.acc.fp != "" {
		tui := "ssh cais@<vps> abre a TUI: deploy, logs, apps; sem shell. Ela controla a VPS inteira."
		if !a.TUI {
			tui = "nao existe nesta VPS (install.sh sem --ssh)"
		}
		rows = append(rows, "")
		check("accTUI", "TUI", tui, p.acc.tui)
		check("accAdmin", "Admin", "ssh usuario@<vps> com shell, sudo e docker. Entra tambem na TUI.", p.acc.admin)
		if p.acc.admin {
			field("accUser", "Usuario", "  um por pessoa; criado se nao existir", p.acc.user, 24, 4)
			field("accPass", "Senha do sudo", "  so pra usuario novo; vazia, fica a que ele ja tem", p.acc.pass, 24, 4)
			field("accPass2", "De novo", "", p.acc.pass2, 24, 4)
		}
		save := "Salvar"
		if p.acc.arm == "accSave" {
			save = "Confirmar"
		}
		rows = append(rows, "", "  "+button("accSave", save, btnNormal)+" "+button("accCancel", "Cancelar", btnNeutral))
	}
	if p.acc.msg != "" {
		c := map[string]color.Color{"ok": t.ok, "warn": t.warn, "danger": t.danger}[p.acc.msgC]
		rows = append(rows, "", wrap.Foreground(c).Render(p.acc.msg))
	}
	return strings.Join(rows, "\n")
}

// keyHint diz, enquanto a chave e colada, se ela ja entra ou e nova; com a chave invalida, o porque.
func (p *setupPage) keyHint() (string, color.Color) {
	t := p.th
	v := strings.TrimSpace(p.acc.key.Value())
	if v == "" {
		return "", nil
	}
	_, k, err := host.ParseKey(v)
	if err != nil {
		return err.Error(), t.danger
	}
	if p.acc.known(k.Fingerprint) != nil {
		return "Essa chave ja entra: os checks mostram o que ela pode hoje.", t.ok
	}
	return "Chave nova: " + cmpOrUI(k.Comment, k.Fingerprint) + " ainda nao entra.", t.ok
}

func keyName(k *host.SSHKey) string { return cmpOrUI(k.Comment, shortFP(k.Fingerprint)) }

func shortFP(fp string) string { return ansi.Truncate(fp, 20, "…") }

// adminLabel e a coluna do admin: com que usuarios a chave entra.
func adminLabel(k *host.SSHKey) string {
	return strings.TrimSpace("admin " + strings.Join(keyAdmins(k), ", "))
}

// sameName diz se outra chave tem o mesmo comentario: ai so a impressao
// digital diz qual e qual.
func sameName(keys []host.SSHKey, k *host.SSHKey) bool {
	n := 0
	for i := range keys {
		if keyName(&keys[i]) == keyName(k) {
			n++
		}
	}
	return n > 1
}
