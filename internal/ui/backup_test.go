package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/trdSystemDev/cais/internal/backup/drivetest"
	"github.com/trdSystemDev/cais/internal/backup/onedrivetest"
	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/core/coretest"
	"github.com/trdSystemDev/cais/internal/docker"
)

// a aba Setup configura o backup do zero pela TUI: client, login no Drive
// pelo codigo, chave (mostrada uma vez), horario e um backup agora; a Infra
// nao tem mais o card Backups
func TestBackupConfiguradoPelaTUI(t *testing.T) {
	s := drivetest.New()
	defer s.Close()
	root := t.TempDir()
	data := filepath.Join(root, "data")
	c := core.New(core.Deps{TraefikMetrics: noTraffic,
		CheckDocker: okChecker, ConfigPath: filepath.Join(root, "etc", "config.yaml"),
		Volumes: noVolumes{}, DataDir: data, SecretsDir: filepath.Join(data, "secrets"), BackupsDir: filepath.Join(data, "backups"),
		AppsDir: filepath.Join(data, "apps"), StackDir: func(n string) string { return filepath.Join(data, "stacks", n) },
		GoogleEndpoint: s.Endpoint(), DriveAPI: s.API(), DriveUpload: s.Upload(),
		Hostname:  func() (string, error) { return "vps-teste", nil },
		ComposePS: func(context.Context, string) ([]docker.Container, error) { return nil, nil },
		ExecStream: func(_ context.Context, _ string, _ io.Reader, w io.Writer, args ...string) error {
			_, err := io.WriteString(w, "-- dump "+args[len(args)-1])
			return err
		},
	})
	os.MkdirAll(filepath.Join(root, "etc"), 0o755)
	cfg := config.Default()
	cfg.Email = "a@exemplo.com.br"
	if err := c.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	m := open(t, c)
	click(t, m, "tab:Infra")
	waitFor(t, m, "nada sobe sem ligar")
	if strings.Contains(screen(m), "Backups") {
		t.Fatalf("a Infra ainda tem o card Backups:\n%s", screen(m))
	}

	click(t, m, "tab:Setup")
	// Backups e uma sub-aba propria, fora do formulario da config
	if strings.Contains(screen(m), "OAuth client do Google") {
		t.Fatalf("Backups na sub-aba Geral:\n%s", screen(m))
	}
	click(t, m, "setup-sec:Backups")
	waitFor(t, m, "1 · Google Drive")
	if strings.Contains(screen(m), "Client") {
		t.Fatalf("o Google pede client:\n%s", screen(m))
	}
	// o Tab entra no painel de Backups, pelo [i] do titulo e depois o destino
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.bk.active || m.bk.focusID(m.state.Backup) != "bk-info" {
		t.Fatalf("tab na sub-aba Backups: foco %q", m.bk.focusID(m.state.Backup))
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.bk.focusID(m.state.Backup) != "bk-provider" {
		t.Fatalf("tab na sub-aba Backups: foco %q", m.bk.focusID(m.state.Backup))
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.bk.active || m.bk.focusID(m.state.Backup) != "bk-connect" || m.setup.typing() {
		t.Fatalf("tab na sub-aba Backups: bk ativo %v, foco %q", m.bk.active, m.bk.focusID(m.state.Backup))
	}

	// 1. login pelo codigo (o client e o app do cais)
	click(t, m, "bk-connect")
	waitFor(t, m, "ABCD-EFGH")
	waitFor(t, m, "https://www.google.com/device")
	s.Approve()
	waitFor(t, m, "pessoa@exemplo.com")

	// 2. chave: aparece uma vez
	click(t, m, "bk-key")
	waitFor(t, m, "AGE-SECRET-KEY-")
	waitFor(t, m, "Ela NAO fica")
	click(t, m, "bk-key-done")
	waitFor(t, m, "nao aparece mais")
	if strings.Contains(screen(m), "AGE-SECRET-KEY-") {
		t.Fatal("a chave privada continua na tela")
	}
	// gerar outra pede confirmacao
	click(t, m, "bk-key")
	waitFor(t, m, "Confirmar: gerar outra")

	// 3. horario
	m.bk.at.SetValue("03:00")
	m.bk.days.SetValue("14")
	click(t, m, "bk-schedule")
	waitFor(t, m, "todo dia as 03:00, guarda 14 dias")

	// backup agora
	click(t, m, "bk-run")
	waitFor(t, m, "no Google Drive (")
	waitFor(t, m, "Ultimo: ")
	if len(s.Names()) != 1 || !strings.HasPrefix(s.Names()[0], "cais-vps-teste-") {
		t.Errorf("no Drive: %v", s.Names())
	}
}

// a sub-aba Backups troca o destino pro OneDrive: sem passo de client (o app
// e o do cais), o 1 ja e o login da Microsoft, com o Copiar codigo
func TestBackupNoOneDrivePelaTUI(t *testing.T) {
	o := onedrivetest.New()
	defer o.Close()
	root := t.TempDir()
	data := filepath.Join(root, "data")
	c := core.New(core.Deps{TraefikMetrics: noTraffic,
		CheckDocker: okChecker, ConfigPath: filepath.Join(root, "etc", "config.yaml"),
		Volumes: noVolumes{}, DataDir: data, SecretsDir: filepath.Join(data, "secrets"), BackupsDir: filepath.Join(data, "backups"),
		AppsDir: filepath.Join(data, "apps"), StackDir: func(n string) string { return filepath.Join(data, "stacks", n) },
		MicrosoftEndpoint: o.Endpoint(), GraphAPI: o.API(),
		ComposePS: func(context.Context, string) ([]docker.Container, error) { return nil, nil },
	})
	os.MkdirAll(filepath.Join(root, "etc"), 0o755)
	cfg := config.Default()
	cfg.Email = "a@exemplo.com.br"
	if err := c.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}

	m := open(t, c)
	click(t, m, "tab:Setup")
	click(t, m, "setup-sec:Backups")
	waitFor(t, m, "‹ Google Drive ›")
	click(t, m, "bk-provider")
	// sem passo de client: o 1 ja e conectar, com o app do cais
	waitFor(t, m, "1 · OneDrive")
	waitFor(t, m, "3 · Horario")
	if strings.Contains(screen(m), "Client") || strings.Contains(screen(m), "App proprio") {
		t.Fatalf("OneDrive pede client:\n%s", screen(m))
	}
	if ids := m.bk.ids(m.state.Backup); slices.ContainsFunc(ids, func(id string) bool { return strings.HasPrefix(id, "bk-client") }) {
		t.Fatalf("o Tab passa pelo client no OneDrive: %v", ids)
	}
	click(t, m, "bk-info-login")
	waitFor(t, m, "app dele na Microsoft")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.bk.info != nil || strings.Contains(screen(m), "app dele na Microsoft") {
		t.Fatalf("esc nao fechou a ajuda:\n%s", screen(m))
	}

	// sem gravar nada: Conectar ja pede o codigo pelo app do cais
	click(t, m, "bk-connect")
	waitFor(t, m, "MSFT-1234")
	waitFor(t, m, "https://www.microsoft.com/link")
	if ids := m.bk.ids(m.state.Backup); !slices.Contains(ids, "bk-login-copy") {
		t.Fatalf("o Tab nao passa pelo Copiar codigo: %v", ids)
	}
	click(t, m, "bk-login-copy")
	waitFor(t, m, "Codigo copiado")
	if z := m.zones.Get("bk-login-url"); z == nil || z.IsZero() {
		t.Fatal("sem o Copiar link")
	}
	_, cmd := m.Update(tea.MouseReleaseMsg{X: m.zones.Get("bk-login-url").StartX, Y: m.zones.Get("bk-login-url").StartY, Button: tea.MouseLeft})
	if got := clipboardText(cmd); got != "https://www.microsoft.com/link" {
		t.Fatalf("copiou %q", got)
	}
	// ctrl+t: os links em texto puro, com o mouse solto pro terminal
	if !strings.Contains(screen(m), "ctrl+t textos pra selecionar") {
		t.Fatalf("o rodape nao fala do ctrl+t:\n%s", screen(m))
	}
	m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	v := m.View()
	if v.MouseMode != tea.MouseModeNone || !strings.Contains(v.Content, "https://www.microsoft.com/link\n") || !strings.Contains(v.Content, "MSFT-1234\n") {
		t.Fatalf("tela dos links (mouse %v):\n%s", v.MouseMode, v.Content)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.linksOpen || m.View().MouseMode == tea.MouseModeNone {
		t.Fatal("esc nao voltou")
	}
	o.Approve()
	waitFor(t, m, "pessoa@outlook.com")

	// volta pro Google: o client do OneDrive fica guardado
	click(t, m, "bk-provider")
	waitFor(t, m, "1 · Google Drive")
	if strings.Contains(screen(m), "Client") {
		t.Fatalf("o Google pede client:\n%s", screen(m))
	}
	click(t, m, "bk-provider")
	waitFor(t, m, "pessoa@outlook.com")
}

// noVolumes e um docker sem volume nenhum.
type noVolumes struct{ core.VolumeDocker }

func (noVolumes) Volumes(context.Context) ([]docker.Volume, error) { return nil, nil }

// Volumes abre a lista com o tamanho de cada um; enter poe e tira do backup,
// e a lista rola em terminal baixo
func TestVolumesDoBackupPelaTUI(t *testing.T) {
	f := coretest.NewRecorder()
	var vols []core.BackupVolume
	for i := range 40 {
		vols = append(vols, core.BackupVolume{Set: "app", Name: fmt.Sprintf("app%02d_dados", i), Files: 3, Size: 2 << 20, On: true})
	}
	f.SetOut("BackupVolumes", vols)
	m := open(t, f)
	click(t, m, "tab:Setup")
	click(t, m, "setup-sec:Backups")
	click(t, m, "bk-vols")
	waitFor(t, m, "app00_dados")
	if strings.Contains(screen(m), "app39_dados") {
		t.Fatal("a lista nao cabe e apareceu inteira")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp}) // do Voltar pro ultimo
	waitFor(t, m, "app39_dados")
	vols[39].On = false
	f.SetOut("BackupVolumes", vols)
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter no volume nao fez nada")
	}
	m.Update(cmd())
	waitFor(t, m, "✗ app39_dados")
	calls := f.Take()
	if !slices.ContainsFunc(calls, func(c coretest.Call) bool { return c.Method == "SetBackupVolume" }) {
		t.Errorf("chamadas %v", calls)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	waitFor(t, m, "Backup agora")
	if m.bk.focusID(m.state.Backup) != "bk-vols" {
		t.Errorf("foco em %s", m.bk.focusID(m.state.Backup))
	}
}
