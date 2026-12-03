package ui

import (
	"os"
	"os/exec"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// copyText poe o texto na area de transferencia por dois caminhos: o OSC 52
// (o terminal copia; vale pelo SSH, mas o Terminal do macOS nao aceita) e o
// programa do sistema quando a TUI roda na maquina da pessoa (pbcopy no
// macOS, wl-copy/xclip/xsel no Linux, clip no Windows).
func copyText(text string) tea.Cmd {
	return tea.Batch(tea.SetClipboard(text), func() tea.Msg {
		nativeCopy(text)
		return nil
	})
}

// nativeCopy copia pelo programa do sistema; troca nos testes (nao mexe
// na area de transferencia de quem roda).
var nativeCopy = func(text string) {
	// pelo SSH a TUI roda na VPS: o programa daqui copiaria la
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "" {
		return
	}
	for _, c := range clipboardCommands() {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if cmd.Run() == nil {
			return
		}
	}
}

func clipboardCommands() [][]string {
	switch runtime.GOOS {
	case "darwin":
		return [][]string{{"pbcopy"}}
	case "windows":
		return [][]string{{"clip"}}
	}
	var cmds [][]string
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		cmds = append(cmds, []string{"wl-copy"})
	}
	if os.Getenv("DISPLAY") != "" {
		cmds = append(cmds, []string{"xclip", "-selection", "clipboard"}, []string{"xsel", "--clipboard", "--input"})
	}
	return cmds
}
