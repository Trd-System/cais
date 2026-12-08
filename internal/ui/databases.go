package ui

import (
	"context"
	"fmt"
	"image/color"
	"slices"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	zone "github.com/lrstanley/bubblezone/v2"

	"github.com/trdSystemDev/cais/internal/buckets"
	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/databases"
)

// dbPanel e o "Novo banco" (Postgres/MySQL) e o "Novo bucket" (Garage) da
// secao Geral do card na aba Infra: cria o database com usuario e senha
// nova, ou o bucket com uma chave so dele, e lista os ja criados. O app
// recebe a credencial nas variaveis ao ligar (Apps -> Bancos e buckets). Aberto
// (engine) enquanto o card do servico ligado esta selecionado; active diz
// se o foco do teclado esta nele.
type dbPanel struct {
	api   core.API
	zones *zone.Manager
	th    theme

	engine  string // postgres, mysql ou garage; aberto quando nao vazio
	active  bool   // o foco esta aqui (campos mostram o cursor)
	name    *textinput.Model
	exts    *textinput.Model
	src     *textinput.Model // string de conexao pra importar (tem senha)
	focus   int
	busy    bool
	err     string
	created *infraRow
	list    []infraRow
	done    string // aviso de exclusao feita

	// importing e a importacao em andamento, pelo estado do core
	importing *core.DBImport

	// creds e a credencial aberta (tem a senha: some ao fechar, ao trocar
	// de card e ao excluir); copied diz o que foi copiado dela
	creds  *core.DatabaseCredentials
	copied string

	// excluir: o nome do item aguardando confirmacao (digitar o nome)
	delName  string
	delInput *textinput.Model
}

// infraRow e um database ou bucket na lista: nome, secrets que o app
// recebe, apps ligados e espaco ocupado.
type infraRow struct {
	name string
	vars []string
	apps []string
	size string
	// imported e a origem quando o database (ou bucket) acabou de ser
	// importado; dumpSize o tamanho copiado e files os arquivos (bucket)
	imported string
	dumpSize string
	files    int64
}

type (
	dbCreatedMsg struct {
		row infraRow
		err error
	}
	dbListMsg struct {
		engine string
		list   []infraRow
		err    error
	}
	dbCredsMsg struct {
		engine, name string
		creds        core.DatabaseCredentials
		err          error
	}
	dbDeletedMsg struct {
		name string
		err  error
	}
)

func (p *dbPanel) buckets() bool { return p.engine == "garage" }

func newDBPanel(api core.API, zones *zone.Manager, th theme) *dbPanel {
	p := &dbPanel{api: api, zones: zones}
	mk := func(placeholder string) *textinput.Model {
		ti := textinput.New()
		ti.Prompt = ""
		ti.Placeholder = placeholder
		ti.SetWidth(28)
		return &ti
	}
	p.name = mk("")
	p.exts = mk("ex: postgis (opcional)")
	p.src = mk("opcional: postgres://...")
	p.src.EchoMode = textinput.EchoPassword
	p.src.CharLimit = 2048
	p.delInput = mk("digite o nome")
	p.setTheme(th)
	return p
}

func (p *dbPanel) setTheme(th theme) {
	p.th = th
	for _, ti := range []*textinput.Model{p.name, p.exts, p.src, p.delInput} {
		th.styleInput(ti)
	}
}

func (p *dbPanel) open() bool { return p.engine != "" }

// hideCreds tira a credencial da tela e da memoria.
func (p *dbPanel) hideCreds() { p.creds, p.copied = nil, "" }

// ids na ordem do Tab: o formulario (extensoes so no Postgres), as
// credenciais (so dos bancos) e o excluir de cada item da lista, e a
// credencial ou a confirmacao aberta
func (p *dbPanel) ids() []string {
	ids := []string{"db-name", "db-src", "db-create"}
	switch p.engine {
	case "postgres":
		ids = []string{"db-name", "db-exts", "db-src", "db-create"}
	case "mysql":
		ids = []string{"db-name", "db-src", "db-create"}
	}
	for _, d := range p.list {
		if !p.buckets() {
			ids = append(ids, "db-cred:"+d.name)
		}
		ids = append(ids, "db-del:"+d.name)
	}
	if p.creds != nil {
		ids = append(ids, "db-cred-pass", "db-cred-url", "db-cred-tunnel", "db-cred-hide")
	}
	if p.delName != "" {
		ids = append(ids, "db-del-confirm", "db-del-ok", "db-del-cancel")
	}
	return ids
}

// focusID e o campo em foco (a lista pode ter mudado desde o foco)
func (p *dbPanel) focusID() string {
	ids := p.ids()
	return ids[min(p.focus, len(ids)-1)]
}

func (p *dbPanel) input(id string) *textinput.Model {
	switch id {
	case "db-name":
		return p.name
	case "db-exts":
		return p.exts
	case "db-src":
		return p.src
	case "db-del-confirm":
		return p.delInput
	}
	return nil
}

func (p *dbPanel) typing() bool { return p.open() && p.active && p.input(p.focusID()) != nil }

// blur tira o foco do painel (foi pros botoes do servico ou saiu do card).
func (p *dbPanel) blur() {
	p.active = false
	for _, ti := range []*textinput.Model{p.name, p.exts, p.src, p.delInput} {
		ti.Blur()
	}
}

func (p *dbPanel) setFocus(i int) tea.Cmd {
	ids := p.ids()
	p.focus = ((i % len(ids)) + len(ids)) % len(ids)
	var cmd tea.Cmd
	for j, id := range ids {
		if ti := p.input(id); ti != nil {
			if j == p.focus && p.active {
				cmd = ti.Focus()
			} else {
				ti.Blur()
			}
		}
	}
	return cmd
}

func (p *dbPanel) show(engine string) tea.Cmd {
	p.hideCreds()
	p.engine, p.err, p.created, p.busy, p.list, p.done, p.delName, p.active = engine, "", nil, false, nil, "", "", false
	for _, ti := range []*textinput.Model{p.name, p.exts, p.src, p.delInput} {
		ti.SetValue("")
	}
	p.name.Placeholder = "nome (ex: meu_app)"
	p.src.Placeholder = "opcional: " + engine + "://usuario:senha@host/banco"
	if p.buckets() {
		p.name.Placeholder = "nome (ex: meu-app-arquivos)"
		p.src.Placeholder = "opcional: https://chave:segredo@host/bucket"
	}
	return tea.Batch(p.setFocus(0), p.listCmd())
}

func (p *dbPanel) close() {
	p.hideCreds()
	p.engine, p.delName, p.active = "", "", false
	p.src.SetValue("") // tem senha: nao fica no campo depois de fechar
	for _, ti := range []*textinput.Model{p.name, p.exts, p.src, p.delInput} {
		ti.Blur()
	}
}

func (p *dbPanel) listCmd() tea.Cmd {
	engine := p.engine
	return func() tea.Msg {
		ctx := context.Background()
		var rows []infraRow
		if engine == "garage" {
			list, err := p.api.Buckets(ctx)
			for _, b := range list {
				rows = append(rows, infraRow{name: b.Name, vars: b.Vars, apps: b.Apps, size: cmpOrStr(b.Size, "?")})
			}
			return dbListMsg{engine, rows, err}
		}
		list, err := p.api.Databases(ctx)
		for _, d := range list {
			if d.Engine == engine {
				size := "?"
				if d.Size != nil {
					size = databases.HumanSize(*d.Size)
				}
				rows = append(rows, infraRow{name: d.Name, vars: d.Vars, apps: d.Apps, size: size})
			}
		}
		return dbListMsg{engine, rows, err}
	}
}

func cmpOrStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (p *dbPanel) create() tea.Cmd {
	if p.busy {
		return nil
	}
	name := strings.TrimSpace(p.name.Value())
	if name == "" {
		p.err = "Informe o nome."
		return nil
	}
	p.busy, p.err, p.created, p.done = true, "", nil, ""
	if p.buckets() {
		req := core.BucketRequest{Name: name, Source: strings.TrimSpace(p.src.Value())}
		return func() tea.Msg {
			info, err := p.api.CreateBucket(context.Background(), req)
			row := infraRow{name: info.Name, vars: info.Vars, imported: info.Imported, files: info.ImportedFiles}
			if info.Imported != "" {
				row.dumpSize = databases.HumanSize(info.ImportedBytes)
			}
			return dbCreatedMsg{row, err}
		}
	}
	req := core.DatabaseRequest{Engine: p.engine, Name: name, Source: strings.TrimSpace(p.src.Value())}
	if p.engine == "postgres" {
		req.Extensions = splitComma(p.exts.Value())
	}
	return func() tea.Msg {
		info, err := p.api.CreateDatabase(context.Background(), req)
		row := infraRow{name: info.Name, vars: info.Vars, imported: info.Imported}
		if info.Imported != "" {
			row.dumpSize = databases.HumanSize(info.ImportedBytes)
		}
		return dbCreatedMsg{row, err}
	}
}

func splitComma(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func (p *dbPanel) press(id string) tea.Cmd {
	if name, ok := strings.CutPrefix(id, "db-del:"); ok {
		p.hideCreds()
		p.delName, p.err, p.done = name, "", ""
		p.delInput.SetValue("")
		return p.setFocus(slices.Index(p.ids(), "db-del-confirm"))
	}
	if name, ok := strings.CutPrefix(id, "db-cred:"); ok {
		if p.busy && p.delName != "" {
			return nil // excluindo: a confirmacao fica
		}
		open := p.creds != nil && p.creds.Database == name
		p.hideCreds()
		p.delName, p.err, p.done = "", "", ""
		if open {
			return nil
		}
		engine := p.engine
		return func() tea.Msg {
			creds, err := p.api.DatabaseCredentials(context.Background(), engine, name)
			return dbCredsMsg{engine, name, creds, err}
		}
	}
	if p.creds != nil {
		switch id {
		case "db-cred-pass":
			p.copied = "Senha copiada."
			return copyText(p.creds.Password)
		case "db-cred-url":
			p.copied = "URL copiada."
			return copyText(p.creds.URL)
		case "db-cred-tunnel":
			p.copied = "Comando do tunel copiado: troque <usuario>@<vps>."
			return copyText(p.creds.Tunnel)
		case "db-cred-hide":
			i := slices.Index(p.ids(), "db-cred:"+p.creds.Database)
			p.hideCreds()
			return p.setFocus(max(i, 0))
		}
	}
	switch id {
	case "db-create":
		return p.create()
	case "db-del-ok":
		return p.remove()
	case "db-del-cancel":
		p.delName = ""
		return p.setFocus(0)
	}
	return nil
}

// remove exclui o item confirmado (o nome digitado tem que bater)
func (p *dbPanel) remove() tea.Cmd {
	name := p.delName
	if p.busy || name == "" {
		return nil
	}
	if strings.TrimSpace(p.delInput.Value()) != name {
		p.err = "Digite " + name + " pra confirmar."
		p.delInput.SetValue("")
		return nil
	}
	p.busy, p.err = true, ""
	engine := p.engine
	return func() tea.Msg {
		ctx := context.Background()
		if engine == "garage" {
			return dbDeletedMsg{name, p.api.DeleteBucket(ctx, name)}
		}
		return dbDeletedMsg{name, p.api.DeleteDatabase(ctx, engine, name)}
	}
}

func (p *dbPanel) update(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case dbCreatedMsg:
		p.busy = false
		if msg.err != nil {
			p.err = msg.err.Error()
			return nil, true
		}
		p.created = &msg.row
		for _, ti := range []*textinput.Model{p.name, p.exts, p.src} {
			ti.SetValue("")
		}
		return p.listCmd(), true
	case dbCredsMsg:
		// trocou de card, abriu o excluir ou saiu do botao enquanto lia
		if msg.engine != p.engine || p.delName != "" || p.focusID() != "db-cred:"+msg.name {
			return nil, true
		}
		if msg.err != nil {
			p.err = msg.err.Error()
			return nil, true
		}
		p.creds, p.copied = &msg.creds, ""
		return p.setFocus(slices.Index(p.ids(), "db-cred-pass")), true
	case dbDeletedMsg:
		p.busy = false
		if msg.err != nil {
			p.err = msg.err.Error()
			return nil, true
		}
		p.delName, p.created = "", nil
		p.done = msg.name + " excluido."
		return tea.Batch(p.setFocus(0), p.listCmd()), true
	case dbListMsg:
		if msg.err == nil && msg.engine == p.engine {
			p.list = msg.list
		}
		return nil, true
	}
	return nil, false
}

// key: o Tab, as setas e o esc ficam com a aba Infra (passam dos botoes do
// servico pro painel e saem do card).
func (p *dbPanel) key(msg tea.KeyPressMsg) tea.Cmd {
	id := p.focusID()
	switch k := msg.String(); k {
	case "enter":
		if p.input(id) != nil {
			return p.setFocus(p.focus + 1)
		}
		return p.press(id)
	case "space":
		if p.input(id) == nil {
			return p.press(id)
		}
	}
	if ti := p.input(id); ti != nil {
		v, cmd := ti.Update(msg)
		*ti = v
		return cmd
	}
	return nil
}

func (p *dbPanel) paste(msg tea.PasteMsg) tea.Cmd {
	if ti := p.input(p.focusID()); ti != nil && p.open() && p.active {
		v, cmd := ti.Update(msg)
		*ti = v
		return cmd
	}
	return nil
}

// click no painel; ok diz se acertou algo dele (e o foco vem pra ca).
func (p *dbPanel) click(msg tea.MouseMsg) (tea.Cmd, bool) {
	for i, id := range p.ids() {
		if p.zones.Get(id).InBounds(msg) {
			p.active = true
			cmd := p.setFocus(i)
			if p.input(id) == nil {
				return tea.Batch(cmd, p.press(id)), true
			}
			return cmd, true
		}
	}
	return nil, false
}

// view e o conteudo do painel, sem borda (vai dentro da secao Geral).
func (p *dbPanel) view(w int) string {
	t := p.th
	muted := t.fg(t.muted)
	wrap := lipgloss.NewStyle().Width(w)
	what, nameLabel, link := "banco", "Database", "Ligar banco"
	desc := "Cria o database e um usuario com senha nova, que so acessa esse database. " +
		"O app chega pela rede " + p.engine + "_network."
	if p.buckets() {
		what, nameLabel, link = "bucket", "Bucket", "Ligar bucket"
		desc = "Cria o bucket e uma chave de acesso so dele (leitura, escrita e dono). O app chega pela rede " +
			"garage_network em http://garage:3900 (regiao garage, path-style)."
	}
	var b strings.Builder
	b.WriteString(t.bold().Render("Novo "+what+" no "+p.engine) + "\n")
	b.WriteString(wrap.Inherit(muted).Render(desc) + "\n\n")
	focusID := ""
	if p.active {
		focusID = p.focusID()
	}
	var buttons []string
	for _, id := range p.ids() {
		if id != "db-name" && id != "db-exts" && id != "db-src" && id != "db-create" {
			continue // excluir: na lista e na confirmacao
		}
		focused := id == focusID
		if ti := p.input(id); ti != nil {
			label := map[string]string{"db-name": nameLabel, "db-exts": "Extensoes", "db-src": "Importar de"}[id]
			marker, ls := "  ", t.fg(t.text).Width(12)
			if focused {
				marker, ls = t.fg(t.accent).Bold(true).Render("› "), t.fg(t.accent).Bold(true).Width(12)
			}
			b.WriteString(p.zones.Mark(id, marker+ls.Render(label)+t.input(ti, 29)) + "\n")
			if id == "db-src" {
				b.WriteString(p.viewSource(w) + "\n")
			}
			continue
		}
		label := "Criar"
		if strings.TrimSpace(p.src.Value()) != "" {
			label = "Criar e importar"
		}
		k := btnNormal
		if p.busy {
			k, label = btnOff, "Criando..."
			if strings.TrimSpace(p.src.Value()) != "" {
				label = "Importando..."
			}
		}
		buttons = append(buttons, " ", p.zones.Mark(id, t.button(label, k, focused)))
	}
	b.WriteString("\n" + lipgloss.JoinHorizontal(lipgloss.Top, buttons...) + "\n")
	if im := p.importing; im != nil && p.busy && im.Engine == p.engine {
		copied := databases.HumanSize(im.Bytes)
		if p.buckets() {
			copied = fmt.Sprintf("%d arquivos, %s", im.Files, copied)
		}
		b.WriteString("\n" + wrap.Foreground(t.warn).Render(fmt.Sprintf("Importando de %s: %s copiados. Pode sair da aba: a copia continua no daemon.",
			im.Source, copied)) + "\n")
	}
	if p.err != "" && p.delName == "" {
		b.WriteString("\n" + wrap.Foreground(t.danger).Render(p.err) + "\n")
	}
	if p.done != "" {
		b.WriteString("\n" + t.fg(t.ok).Bold(true).Render(p.done) + "\n")
	}
	if c := p.created; c != nil {
		msg := nameLabel + " " + c.name + " criado."
		if c.imported != "" {
			msg = nameLabel + " " + c.name + " criado com o conteudo de " + c.imported + " (dump de " + c.dumpSize + ")."
			if p.buckets() {
				msg = fmt.Sprintf("%s %s criado com os arquivos de %s (%d arquivos, %s).", nameLabel, c.name, c.imported, c.files, c.dumpSize)
			}
		}
		b.WriteString("\n" + wrap.Foreground(t.ok).Bold(true).Render(msg) + "\n")
		b.WriteString(wrap.Inherit(muted).Render("Ligue ao app em Apps -> Bancos e buckets -> "+link+": o app recebe as variaveis "+
			strings.Join(c.vars, ", ")+".") + "\n")
	}
	if len(p.list) > 0 {
		b.WriteString("\n" + t.bold().Render("Ja criados") + "\n")
		actions := func(name string) string {
			del := p.zones.Mark("db-del:"+name, t.chip("✕ excluir", btnDanger, focusID == "db-del:"+name || p.delName == name))
			if p.buckets() {
				return del
			}
			open := p.creds != nil && p.creds.Database == name
			return p.zones.Mark("db-cred:"+name, t.chip("credenciais", btnNormal, focusID == "db-cred:"+name || open)) + " " + del
		}
		writeInfraRows(&b, nameLabel, p.list, t, w, actions)
	}
	if p.creds != nil {
		b.WriteString(p.viewCreds(w, focusID))
	}
	if p.delName != "" {
		warn := "Excluir o database " + p.delName + " apaga todos os dados dele e o usuario. Nao tem volta."
		if p.buckets() {
			warn = "Excluir o bucket " + p.delName + " apaga o bucket e a chave dele (o Garage so exclui bucket vazio). Nao tem volta."
		}
		b.WriteString("\n" + t.fg(t.danger).Bold(true).Render("Excluir "+p.delName) + "\n")
		b.WriteString(wrap.Inherit(muted).Render(warn+" Digite "+p.delName+" pra confirmar.") + "\n")
		marker, ls := "  ", t.fg(t.text).Width(12)
		if focusID == "db-del-confirm" {
			marker, ls = t.fg(t.accent).Bold(true).Render("› "), t.fg(t.accent).Bold(true).Width(12)
		}
		b.WriteString(p.zones.Mark("db-del-confirm", marker+ls.Render("Confirmar")+t.input(p.delInput, 29)) + "\n")
		k, label := btnDanger, "Excluir"
		if p.busy {
			k, label = btnOff, "Excluindo..."
		}
		b.WriteString("\n" + lipgloss.JoinHorizontal(lipgloss.Top, "  ",
			p.zones.Mark("db-del-ok", t.button(label, k, focusID == "db-del-ok")), " ",
			p.zones.Mark("db-del-cancel", t.button("Cancelar", btnNeutral, focusID == "db-del-cancel"))) + "\n")
		if p.err != "" {
			b.WriteString("\n" + wrap.Foreground(t.danger).Render(p.err) + "\n")
		}
	}
	return b.String()
}

// viewCreds e a credencial aberta: os campos pro cliente do banco, o tunel
// e os botoes de copiar.
func (p *dbPanel) viewCreds(w int, focusID string) string {
	t, c := p.th, p.creds
	wrap := lipgloss.NewStyle().Width(w)
	var b strings.Builder
	b.WriteString("\n" + t.bold().Render("Credenciais de "+c.Database) + "\n")
	for _, f := range [][2]string{
		{"Host", c.Host}, {"Porta", fmt.Sprint(c.Port)}, {"Database", c.Database},
		{"Usuario", c.User}, {"Senha", c.Password}, {"URL", c.URL}, {"Tunel SSH", c.Tunnel},
	} {
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, t.fg(t.muted).Width(14).Render("  "+f[0]),
			t.fg(t.text).Width(max(w-14, 10)).Render(f[1])) + "\n")
	}
	b.WriteString(wrap.Inherit(t.fg(t.muted)).Render("Rode o tunel no seu computador, com o seu usuario da VPS (o usuario cais nao abre tunel), "+
		"e conecte no host e na porta acima.") + "\n\n")
	btn := func(id, label string, k btnKind) string { return p.zones.Mark(id, t.button(label, k, focusID == id)) }
	row := []string{"  ", btn("db-cred-pass", "Copiar senha", btnNormal), " ", btn("db-cred-url", "Copiar URL", btnNormal)}
	rest := []string{btn("db-cred-tunnel", "Copiar tunel", btnNormal), " ", btn("db-cred-hide", "Esconder", btnNeutral)}
	first, second := lipgloss.JoinHorizontal(lipgloss.Top, row...), lipgloss.JoinHorizontal(lipgloss.Top, rest...)
	if lipgloss.Width(first)+1+lipgloss.Width(second) <= w {
		b.WriteString(lipgloss.JoinHorizontal(lipgloss.Top, first, " ", second) + "\n")
	} else {
		b.WriteString(first + "\n" + lipgloss.JoinHorizontal(lipgloss.Top, "  ", second) + "\n")
	}
	if p.copied != "" {
		b.WriteString(wrap.Foreground(t.ok).Render(p.copied+" Se nao colar, ctrl+t mostra pra selecionar com o mouse.") + "\n")
	}
	return b.String()
}

// viewSource mostra, embaixo do campo Importar de, o que o cais entendeu da
// string de conexao (sem a senha), ou por que nao entendeu.
func (p *dbPanel) viewSource(w int) string {
	t := p.th
	raw := strings.TrimSpace(p.src.Value())
	// alinhado com o campo, inclusive nas linhas quebradas
	line := func(c color.Color, text string) string {
		return t.fg(c).PaddingLeft(14).Width(w).Render(text)
	}
	if p.buckets() {
		if raw == "" {
			return line(t.muted, "vazio cria o bucket vazio")
		}
		s, err := buckets.ParseSource(raw)
		if err != nil {
			return line(t.danger, err.Error())
		}
		return line(t.ok, "copia os arquivos de "+s.String())
	}
	if raw == "" {
		return line(t.muted, "vazio cria o banco vazio")
	}
	s, err := databases.ParseSource(p.engine, raw)
	if err != nil {
		return line(t.danger, err.Error())
	}
	return line(t.ok, "copia de "+s.String())
}

// writeInfraRows e a tabela dos databases ou buckets: nome, variaveis que o
// app recebe (e o app ligado) e espaco ocupado. Se nao cabe em w, as
// variaveis vao numa segunda linha de cada item.
func writeInfraRows(b *strings.Builder, nameLabel string, list []infraRow, t theme, w int, actions func(name string) string) {
	nameW, secW := len(nameLabel), len("Variaveis")
	secs := make([]string, len(list))
	for i, d := range list {
		app := "sem app"
		if len(d.apps) > 0 {
			app = strings.Join(d.apps, ", ")
		}
		secs[i] = strings.Join(d.vars, ", ") + " (" + app + ")"
		nameW, secW = max(nameW, len(d.name)), max(secW, len(secs[i]))
	}
	head := t.fg(t.muted).Bold(true)
	actW := 0
	for _, d := range list {
		actW = max(actW, lipgloss.Width(actions(d.name)))
	}
	if 2+nameW+2+secW+2+9+2+actW > w {
		row := func(name, size string) string { return fmt.Sprintf("  %-*s  %9s", nameW, name, size) }
		b.WriteString(head.Render(row(nameLabel, "Espaco")) + "\n")
		for i, d := range list {
			b.WriteString(row(d.name, d.size) + "  " + actions(d.name) + "\n")
			b.WriteString(t.fg(t.muted).Width(w).Render("    "+secs[i]) + "\n")
		}
		return
	}
	row := func(name, secrets, size string) string {
		return fmt.Sprintf("  %-*s  %-*s  %9s", nameW, name, secW, secrets, size)
	}
	b.WriteString(head.Render(row(nameLabel, "Variaveis", "Espaco")) + "\n")
	for i, d := range list {
		b.WriteString(row(d.name, secs[i], d.size) + "  " + actions(d.name) + "\n")
	}
}
