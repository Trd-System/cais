package ui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/trdSystemDev/cais/internal/core"
)

// A selecao dos valores da credencial aberta: clicar num valor copia ele
// inteiro e arrastar copia o trecho, sem as quebras de linha da tela. Onde o
// terminal nao deixa a TUI copiar (o Terminal do macOS pelo SSH), o ctrl+t
// mostra os mesmos valores com o mouse solto pro terminal.

type credField struct{ label, value string }

func credFields(c *core.DatabaseCredentials) []credField {
	return []credField{{"Host", c.Host}, {"Porta", fmt.Sprint(c.Port)}, {"Database", c.Database},
		{"Usuario", c.User}, {"Senha", c.Password}, {"URL", c.URL}, {"Tunel SSH", c.Tunnel}}
}

// credSelection e o trecho marcado: de from a to (inclusive), em caracteres
// do valor. x e y sao onde o valor comeca na tela e width, a largura dele.
type credSelection struct {
	on, dragging bool
	field        int
	from, to     int
	x, y, width  int
}

func (s credSelection) bounds() (int, int) { return min(s.from, s.to), max(s.from, s.to) }

// credLines corta o valor na largura, sem mexer nos espacos (a quebra por
// palavra mudaria o que se copia).
func credLines(value string, width int) [][]rune {
	r := []rune(value)
	var out [][]rune
	for len(r) > width {
		out = append(out, r[:width])
		r = r[width:]
	}
	return append(out, r)
}

func credZone(field, line int) string { return fmt.Sprintf("db-val:%d:%d", field, line) }

// viewCredValue desenha o valor, com o trecho marcado invertido. Cada linha
// e uma zona: o painel rola e pode mostrar so parte delas.
func (p *dbPanel) viewCredValue(field int, value string, width int) string {
	plain := p.th.fg(p.th.text)
	marked := plain.Reverse(true)
	from, to := p.sel.bounds()
	var lines []string
	for i, l := range credLines(value, width) {
		a, b := 0, 0
		if p.sel.on && p.sel.field == field {
			a = max(0, min(from-i*width, len(l)))
			b = max(a, min(to+1-i*width, len(l)))
		}
		text := plain.Render(string(l[:a])) + marked.Render(string(l[a:b])) + plain.Render(string(l[b:]))
		lines = append(lines, p.zones.Mark(credZone(field, i), lipgloss.NewStyle().Width(width).Render(text)))
	}
	return strings.Join(lines, "\n")
}

// startCredSelection comeca a marcar o valor embaixo do mouse.
func (p *dbPanel) startCredSelection(msg tea.MouseClickMsg) bool {
	p.sel = credSelection{}
	if p.creds == nil || msg.Button != tea.MouseLeft {
		return false
	}
	for f, c := range credFields(p.creds) {
		for i := range credLines(c.value, p.credW) {
			if z := p.zones.Get(credZone(f, i)); z.InBounds(msg) {
				p.sel = credSelection{on: true, dragging: true, field: f, x: z.StartX, y: z.StartY - i, width: p.credW}
				p.sel.from = p.credPos(msg.X, msg.Y)
				p.sel.to = p.sel.from
				return true
			}
		}
	}
	return false
}

// credPos e o caractere do valor marcado na posicao da tela; fora dele, o
// mais perto.
func (p *dbPanel) credPos(x, y int) int {
	s := p.sel
	n := len([]rune(credFields(p.creds)[s.field].value))
	switch line := y - s.y; {
	case line < 0:
		return 0
	default:
		return max(0, min(line*s.width+max(0, min(x-s.x, s.width-1)), n-1))
	}
}

// finishCredSelection copia o trecho (ou o valor todo, num clique).
func (p *dbPanel) finishCredSelection(x, y int) tea.Cmd {
	p.sel.dragging = false
	if p.creds == nil {
		p.sel = credSelection{}
		return nil
	}
	p.sel.to = p.credPos(x, y)
	f := credFields(p.creds)[p.sel.field]
	r := []rune(f.value)
	if len(r) == 0 {
		return nil
	}
	p.copied = "Copiado: trecho de " + f.label + "."
	if p.sel.from == p.sel.to {
		p.sel.from, p.sel.to = 0, len(r)-1
		p.copied = "Copiado: " + f.label + "."
	}
	a, b := p.sel.bounds()
	return copyText(string(r[a : b+1]))
}
