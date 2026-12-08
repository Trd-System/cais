package ui

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/docker"
	"github.com/trdSystemDev/cais/internal/host"
	"github.com/trdSystemDev/cais/internal/nginx"
	"github.com/trdSystemDev/cais/internal/nginx/nginxtest"
	"github.com/trdSystemDev/cais/internal/ptyio"
	"github.com/trdSystemDev/cais/internal/rpc"
	"github.com/trdSystemDev/cais/internal/stacks"
)

func okChecker(context.Context) docker.Status {
	return docker.Status{ClientVersion: "29.0.1", ServerVersion: "29.0.1", ComposeVersion: "2.40.0"}
}

func missingChecker(context.Context) docker.Status {
	return docker.Status{
		ClientErr:  docker.ErrNotInstalled,
		ServerErr:  docker.ErrNotInstalled,
		ComposeErr: docker.ErrNotInstalled,
	}
}

// testCore e um core com caminhos temporarios e docker falso: o Setup roda
// de verdade (secrets, compose no disco), so os comandos do docker nao.
// Devolve quantos compose up e compose ps foram pedidos.
func testCore(t *testing.T, check func(context.Context) docker.Status) (*core.Core, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"sites-available", "sites-enabled", "conf.d"} {
		os.MkdirAll(filepath.Join(root, "nginx", d), 0o755)
	}
	var ups, pss atomic.Int32
	// Parar deixa os containers da stack parados ate o proximo up
	var mu sync.Mutex
	stopped := map[string]bool{}
	vps := testVPS
	*vps = fakeVPS{}
	stack := func(file string) string { return filepath.Base(filepath.Dir(file)) }
	c := core.New(core.Deps{TraefikMetrics: noTraffic,
		CheckDocker: check,
		// nunca o systemd-run de verdade nos testes
		SelfUpdate: func(context.Context, string, string) error { return errors.New("sem atualizar nos testes") },
		// o nginx da VPS: pastas temporarias e programas de mentira (o
		// certbot "emite" o certificado), nunca o /etc/nginx
		NginxPaths: nginx.Paths{Nginx: filepath.Join(root, "nginx"), LetsEncrypt: filepath.Join(root, "letsencrypt")},
		RunHost: func(_ context.Context, name string, args ...string) (string, error) {
			if name == "certbot" && len(args) > 3 && args[0] == "certonly" {
				nginxtest.WriteCert(t, filepath.Join(root, "letsencrypt"), args[3], time.Now().Add(90*24*time.Hour), args[3])
			}
			return "", nil
		},
		ProbeHTTPS: func(context.Context, string) (int, error) { return 200, nil },
		// a VPS da aba Seguranca: o Corrigir liga o firewall e o Preparar
		// VPS acerta o SSH (e fica esperando a confirmacao)
		CheckHost: func(context.Context) []host.Item {
			mu.Lock()
			defer mu.Unlock()
			items := []host.Item{
				{ID: "ssh-root", Title: "Login do root pelo SSH", OK: vps.ssh, Detail: map[bool]string{true: "bloqueado", false: "permitido"}[vps.ssh]},
				{ID: "firewall", Title: "Firewall (ufw)", OK: vps.firewall, Detail: "desligado", Fixable: !vps.firewall, Fix: host.HardenFix},
				{ID: "ports", Title: "Portas abertas pra internet", Detail: "3306/tcp", Fix: "pare o servico ou escute so no 127.0.0.1"},
				{ID: "reboot", Title: "Reinicio pendente", OK: vps.rebooted, Detail: "kernel novo", Fixable: !vps.rebooted},
			}
			if vps.tsConnected {
				items = append(items, host.Item{ID: "ssh-tailnet", Title: "SSH so pela tailnet", OK: vps.sshTailnet, Detail: "o 22 esta aberto"})
			}
			return items
		},
		TailscaleStatus: func(context.Context) host.Tailscale {
			mu.Lock()
			defer mu.Unlock()
			return vps.tailscale()
		},
		ConnectTailscale: func(context.Context) (host.Tailscale, error) {
			mu.Lock()
			defer mu.Unlock()
			vps.tsInstalled, vps.tsAuth = true, "https://login.tailscale.com/a/abc123"
			return vps.tailscale(), nil
		},
		CloseSSH: func(context.Context) (host.Result, error) {
			mu.Lock()
			defer mu.Unlock()
			vps.sshTailnet = true
			return host.Result{PendingConfirm: true}, nil
		},
		SSHTailnetOnly: func() bool {
			mu.Lock()
			defer mu.Unlock()
			return vps.sshTailnet
		},
		// os acessos: o deploy com a chave do patrick, nunca o
		// authorized_keys de verdade
		ListAccess: func(context.Context) (host.Access, error) {
			mu.Lock()
			defer mu.Unlock()
			return vps.access(), nil
		},
		AddAccess: func(_ context.Context, r host.AccessRequest) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			vps.added = append(vps.added, r)
			return "acesso dado", nil
		},
		RemoveKey: func(_ context.Context, fp string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			vps.removed = append(vps.removed, fp)
			return "chave tirada", nil
		},
		RevokeAdmin: func(_ context.Context, fp string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			vps.removed = append(vps.removed, "so-tui:"+fp)
			return "ficou so na TUI", nil
		},
		RemoveAdmin: func(_ context.Context, u string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			vps.removed = append(vps.removed, "admin:"+u)
			return "admin tirado", nil
		},
		// o reinicio agendado, nunca o timer de verdade
		RebootStatus: func(context.Context) host.Reboot {
			mu.Lock()
			defer mu.Unlock()
			return host.Reboot{Pending: !vps.rebooted, At: vps.rebootAt, Auto: vps.rebootAuto}
		},
		ScheduleReboot: func(_ context.Context, at time.Time) error {
			mu.Lock()
			defer mu.Unlock()
			vps.rebootAt, vps.rebootAuto = at, false
			return nil
		},
		CancelReboot: func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			vps.rebootAt, vps.rebootAuto = time.Time{}, false
			return nil
		},
		EnsureAutoReboot: func(_ context.Context, clock string, now time.Time) error {
			mu.Lock()
			defer mu.Unlock()
			vps.autoClock = clock
			if clock != "" && (vps.rebootAt.IsZero() || vps.rebootAuto) {
				vps.rebootAt, vps.rebootAuto = now.Add(time.Hour), true
			} else if clock == "" && vps.rebootAuto {
				vps.rebootAt, vps.rebootAuto = time.Time{}, false
			}
			return nil
		},
		FixHost: func(_ context.Context, id string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			if id == "reboot" {
				vps.rebooted = true
				return "a VPS reinicia em 5 segundos", nil
			}
			vps.firewall = true
			return "ufw ligado", nil
		},
		HardenHost: func(_ context.Context, o host.Options, progress func(host.Step)) (host.Result, error) {
			progress(host.Step{ID: "admin", Desc: "Usuario admin " + o.User, Status: host.StepChanged})
			progress(host.Step{ID: "ssh", Desc: "SSH sem root e sem senha", Status: host.StepChanged})
			mu.Lock()
			defer mu.Unlock()
			vps.ssh, vps.user, vps.pass = true, o.User, o.Password
			return host.Result{PendingConfirm: true}, nil
		},
		ConfirmSSH:  func(context.Context) (bool, error) { return true, nil },
		SSHHardened: func() bool { return true },
		ConfigPath:  filepath.Join(root, "config.yaml"),
		SecretsDir:  filepath.Join(root, "secrets"),
		StackDir:    func(n string) string { return filepath.Join(root, "stacks", n) },
		ComposeUp: func(_ context.Context, file string, _ bool) error {
			ups.Add(1)
			mu.Lock()
			delete(stopped, stack(file))
			mu.Unlock()
			return nil
		},
		ComposeStop: func(_ context.Context, file string) error {
			mu.Lock()
			stopped[stack(file)] = true
			mu.Unlock()
			return nil
		},
		ComposeRestart: func(context.Context, string) error { return nil },
		ContainerLogs: func(context.Context, string, docker.LogsOptions) (string, error) {
			return "container iniciado\nouvindo conexoes", nil
		},
		ComposeDown: func(context.Context, string) error { return nil },
		// toda stack instalada aparece com um container saudavel
		ComposePS: func(_ context.Context, file string) ([]docker.Container, error) {
			pss.Add(1)
			name := stack(file)
			mu.Lock()
			defer mu.Unlock()
			if stopped[name] {
				return []docker.Container{{Name: name, Service: name, State: "exited", Status: "Exited (0)"}}, nil
			}
			return []docker.Container{{Name: name, Service: name, State: "running", Health: "healthy", Status: "Up 1 minute (healthy)"}}, nil
		},
		ExecInput: func(context.Context, string, []byte, ...string) (string, error) { return "", nil },
		Exec:      fakeGarage,
		// o psql/mysql da Infra: um sh local no lugar do docker exec
		StartTerminal: func(container, term string, rows, cols uint16, args ...string) (*os.File, error) {
			mu.Lock()
			vps.terminal = append([]string{container}, args...)
			mu.Unlock()
			return ptyio.Start(exec.Command("sh", "-c", "echo console"), rows, cols)
		},
		// sem docker stats de verdade nos testes
		DockerStats: func(context.Context) ([]docker.ContainerStats, error) { return nil, nil },
		Hostname:    func() (string, error) { return "vps-teste", nil },
		// importacao de banco: o dump escreve um SQL curto, o restore engole
		ExecStream: func(_ context.Context, _ string, stdin io.Reader, stdout io.Writer, args ...string) error {
			if strings.Contains(strings.Join(args, " "), "_dump") {
				_, err := io.WriteString(stdout, "CREATE TABLE t (id int);\n")
				return err
			}
			_, err := io.Copy(io.Discard, stdin)
			return err
		},
	})
	return c, &ups, &pss
}

// fakeGarage responde o CLI do Garage como o container de verdade (layout
// ja aplicado, chave nova, bucket vazio).
func fakeGarage(_ context.Context, _ string, args ...string) (string, error) {
	cmd := strings.Join(args, " ")
	switch {
	case strings.Contains(cmd, "layout show"):
		return "Current cluster layout version: 1", nil
	case strings.Contains(cmd, "key create"):
		return "Key ID:              GK5d0e\nSecret key:          6c9b79\n", nil
	case strings.Contains(cmd, "bucket info"):
		return "Size:            0 B (0 B)\n", nil
	}
	return "", nil
}

// open monta a TUI sobre uma core.API, como o Run faz, numa tela de 130x34.
// O teste faz o papel do Bubble Tea: entrega as fotos do core e executa os
// comandos.
func open(t *testing.T, api core.API) *model {
	t.Helper()
	states, unsub, err := api.Subscribe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unsub)
	m := newModel(api, states)
	t.Cleanup(m.zones.Close)
	m.Update(tea.WindowSizeMsg{Width: 130, Height: 34})
	// o Subscribe entrega a foto atual na hora; o programa real a recebe
	// logo no Init
	m.Update(stateMsg(<-states))
	run(t, m, m.checkCmd())
	run(t, m, m.setup.load())
	return m
}

// run executa um comando e entrega a mensagem ao modelo, seguindo os
// comandos que ela gerar (menos a espera de estado, que o teste conduz).
func run(t *testing.T, m *model, cmd tea.Cmd) tea.Msg {
	t.Helper()
	var last tea.Msg
	for cmd != nil {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				last = run(t, m, c)
			}
			return last
		}
		if msg == nil {
			return last
		}
		last = msg
		_, cmd = m.Update(msg)
		if _, ok := msg.(infraLogsMsg); ok {
			return last
		}
		if _, ok := msg.(appLogsMsg); ok {
			return last
		}
		if _, ok := msg.(sysStatsMsg); ok {
			return last
		}
		if _, ok := msg.(hostTick); ok {
			return last // a contagem do SSH pendente se repete a cada segundo
		}
		if _, ok := msg.(stateMsg); ok {
			return last
		}
	}
	return last
}

func screen(m *model) string { return ansi.Strip(m.View().Content) }

// waitFor entrega as fotos do core ate o texto aparecer na tela.
func waitFor(t *testing.T, m *model, text string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !onScreen(m, text) {
		select {
		case s, ok := <-m.states:
			if !ok {
				m.Update(closedMsg{})
				if !strings.Contains(screen(m), text) {
					t.Fatalf("conexao fechou e %q nao apareceu:\n%s", text, screen(m))
				}
				return
			}
			// como o programa: a foto e o que ela dispara (menos a espera
			// da proxima, que este laco faz)
			run(t, m, m.onState(core.State(s)))
		case <-deadline:
			t.Fatalf("texto %q nao apareceu na tela:\n%s", text, screen(m))
		}
	}
}

// onScreen diz se o texto aparece na tela; no Geral da Infra, que rola,
// vale em qualquer ponto do painel (como a pessoa rolando ate ele).
func onScreen(m *model, text string) bool {
	if strings.Contains(screen(m), text) {
		return true
	}
	if m.tab != tabInfra {
		return false
	}
	scroll, follow := m.infraScroll, m.infraFollow
	defer func() { m.infraScroll, m.infraFollow = scroll, follow }()
	// de 10 em 10 linhas ate o fim (o desenho limita o scroll ao conteudo)
	for i := 10; ; i += 10 {
		m.infraScroll, m.infraFollow = i, false
		if strings.Contains(screen(m), text) {
			return true
		}
		if m.infraScroll < i {
			return false
		}
	}
}

// click clica no meio da zona, com as coordenadas reais da tela. O
// bubblezone registra as zonas numa goroutine depois do View.
func click(t *testing.T, m *model, id string) tea.Msg {
	t.Helper()
	m.View()
	// as zonas desta tela sao registradas numa goroutine: sem esperar, o
	// clique pode usar a posicao da tela anterior (layout mudou) e acertar
	// o vizinho
	time.Sleep(15 * time.Millisecond)
	deadline := time.Now().Add(2 * time.Second)
	for tries := 0; ; tries++ {
		if z := m.zones.Get(id); z != nil && !z.IsZero() {
			_, cmd := m.Update(tea.MouseReleaseMsg{X: (z.StartX + z.EndX) / 2, Y: z.StartY, Button: tea.MouseLeft})
			return run(t, m, cmd)
		}
		if time.Now().After(deadline) {
			t.Fatalf("zona %q nao esta na tela:\n%s", id, screen(m))
		}
		// como a pessoa: fora da tela no painel que rola, a roda desce
		if tries%10 == 9 && m.tab == tabInfra {
			if g := m.zones.Get("infra-general"); g != nil && !g.IsZero() {
				m.Update(tea.MouseWheelMsg{X: (g.StartX + g.EndX) / 2, Y: (g.StartY + g.EndY) / 2, Button: tea.MouseWheelDown})
				m.View()
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func press(t *testing.T, m *model, text string) tea.Msg {
	t.Helper()
	_, cmd := m.Update(tea.KeyPressMsg{Code: rune(text[0]), Text: text})
	return run(t, m, cmd)
}

func TestDashboardMostraDockerOK(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	m := open(t, c)
	waitFor(t, m, "Pronto.")
	waitFor(t, m, "29.0.1")
	waitFor(t, m, "2.40.0")
}

func TestDashboardMostraDockerAusente(t *testing.T) {
	c, _, _ := testCore(t, missingChecker)
	m := open(t, c)
	waitFor(t, m, "docker nao encontrado")
	waitFor(t, m, "Daemon   depende do CLI")
	waitFor(t, m, "Resolva os itens em vermelho")
}

// a tela tem que refletir uma acao disparada fora dela -- e o caso do MCP
// publicando um app enquanto alguem esta com a TUI aberta
func TestUIReageAAcaoExternaNoCore(t *testing.T) {
	var installed atomic.Bool
	c, _, _ := testCore(t, func(ctx context.Context) docker.Status {
		if installed.Load() {
			return okChecker(ctx)
		}
		return missingChecker(ctx)
	})
	m := open(t, c)
	waitFor(t, m, "docker nao encontrado")

	installed.Store(true)
	c.CheckEnvironment(context.Background()) // ninguem clicou em nada
	waitFor(t, m, "Pronto.")
}

func TestBotaoVerificarDisparaAcao(t *testing.T) {
	var calls atomic.Int32
	c, _, _ := testCore(t, func(ctx context.Context) docker.Status {
		calls.Add(1)
		return okChecker(ctx)
	})
	m := open(t, c)
	waitFor(t, m, "Pronto.")
	click(t, m, "check")
	if n := calls.Load(); n < 2 {
		t.Fatalf("esperava a checagem inicial + a do clique, houve %d", n)
	}
}

// ponta a ponta: daemon real no socket, TUI como um cliente e um segundo
// cliente fazendo o papel do MCP
func TestTUIViaDaemonReageAOutroCliente(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cais.sock")
	ln, err := rpc.Listen(path, "")
	if err != nil {
		t.Fatal(err)
	}
	var installed atomic.Bool
	daemonCore, _, _ := testCore(t, func(ctx context.Context) docker.Status {
		if installed.Load() {
			return okChecker(ctx)
		}
		return missingChecker(ctx)
	})
	ctx, stopDaemon := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- rpc.Serve(ctx, ln, daemonCore) }()
	defer func() { stopDaemon(); <-served }()

	tuiClient, err := rpc.Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer tuiClient.Close()
	m := open(t, tuiClient)
	waitFor(t, m, "docker nao encontrado")

	mcp, err := rpc.Dial(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer mcp.Close()
	installed.Store(true)
	if _, err := mcp.CheckEnvironment(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, "Pronto.")

	// daemon cai com a TUI aberta: ela tem que avisar em vez de mostrar
	// dados velhos como se estivessem certos
	stopDaemon()
	waitFor(t, m, "A conexao com o daemon do cais caiu.")
	waitFor(t, m, "Veja: systemctl status cais")
	if _, ok := click(t, m, "quit").(tea.QuitMsg); !ok {
		t.Fatal("Sair do aviso nao saiu")
	}
}

func TestCliqueTrocaDeAba(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	m := open(t, c)
	waitFor(t, m, "Pronto.")

	click(t, m, "tab:Apps")
	waitFor(t, m, "+ Novo app")

	click(t, m, "tab:Setup")
	waitFor(t, m, "GitHub App")
}

func TestAtalhoNumericoTrocaDeAba(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	m := open(t, c)
	waitFor(t, m, "Pronto.")

	press(t, m, "3")
	waitFor(t, m, "nada sobe sem ligar")
	if m.tab != tabInfra {
		t.Fatalf("aba %d", m.tab)
	}
}

// num campo de texto, numero e digitacao, nao troca de aba
func TestNumeroNoCampoNaoTrocaDeAba(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	m := open(t, c)
	press(t, m, "4")
	click(t, m, "ghAppID")
	press(t, m, "4")
	if m.tab != tabSetup {
		t.Fatalf("trocou pra aba %d digitando no campo", m.tab)
	}
	if v := m.setup.get("ghAppID").input.Value(); !strings.HasSuffix(v, "4") {
		t.Fatalf("campo = %q, o 4 tinha que entrar nele", v)
	}
}

func TestSairPeloBotaoEPeloAtalho(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	m := open(t, c)
	if _, ok := click(t, m, "quit").(tea.QuitMsg); !ok {
		t.Fatal("clique em Sair nao saiu")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Mod: tea.ModCtrl})
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+q nao saiu")
	}
}

// configura a VPS e roda o Setup pelo core, com os servicos pedidos
func setupDone(t *testing.T, c *core.Core, services ...string) {
	t.Helper()
	ctx := context.Background()
	info, _ := c.LoadConfig(ctx)
	cfg := info.Config
	cfg.TestDomain, cfg.Email, cfg.TLS = "trd.localhost", "a@exemplo.com.br", "selfsigned"
	cfg.Stacks, cfg.Hosts.S3 = services, "s3.trd.localhost"
	if err := c.SaveConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RunSetup(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestInfraMostraAsStacks(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	setupDone(t, c, "proxy", "postgres")
	// mysql ligado na config depois, sem aplicar
	info, _ := c.LoadConfig(context.Background())
	info.Config.Stacks = append(info.Config.Stacks, "mysql")
	c.SaveConfig(context.Background(), info.Config)

	m := open(t, c)
	click(t, m, "tab:Infra")
	waitFor(t, m, "Ultima verificacao")
	out := screen(m)
	for _, want := range []string{
		"HTTPS dos apps", "✓ proxy", "Geral", "Logs", "Desligar", "Parar", "Reiniciar", "Certificados", "Porta HTTPS",
		"✓ postgres", "ainda nao subiu", // mysql
		"· garage",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tela sem %q:\n%s", want, out)
		}
	}
	// o card so tem o estado; os botoes ficam no Geral do selecionado. Todos
	// ligam e desligam; o mysql, ligado na config sem subir, tem o Aplicar
	// e ainda nao tem Parar/Reiniciar
	for _, name := range []string{"proxy", "postgres", "mysql", "garage"} {
		click(t, m, "stack:"+name)
		m.View()
		time.Sleep(20 * time.Millisecond) // as zonas da tela nova
		if z := m.zones.Get("toggle:" + name); z == nil || z.IsZero() {
			t.Errorf("%s sem botao de ligar/desligar", name)
		}
		up := name == "proxy" || name == "postgres"
		if z := m.zones.Get("ctl:" + name); (z != nil && !z.IsZero()) != up {
			t.Errorf("%s: Iniciar/Parar aparece = %v, esperava %v", name, !up, up)
		}
		if z := m.zones.Get("restart:" + name); (z != nil && !z.IsZero()) != up {
			t.Errorf("%s: Reiniciar aparece = %v, esperava %v", name, !up, up)
		}
		if z := m.zones.Get("apply:" + name); (z != nil && !z.IsZero()) != (name == "mysql") {
			t.Errorf("%s: Aplicar errado:\n%s", name, screen(m))
		}
	}
}

func TestInfraLigaEDesligaServico(t *testing.T) {
	c, ups, _ := testCore(t, okChecker)
	setupDone(t, c)
	m := open(t, c)
	click(t, m, "tab:Infra")
	waitFor(t, m, "Ultima verificacao")

	before := ups.Load()
	click(t, m, "stack:postgres")
	click(t, m, "toggle:postgres")
	waitFor(t, m, "postgres ligado.")
	if info, _ := c.LoadConfig(context.Background()); !info.Config.HasStack("postgres") {
		t.Fatal("postgres nao ligou na config")
	}
	if ups.Load() <= before {
		t.Fatal("ligar nao subiu nada")
	}
	waitFor(t, m, "✓ postgres")

	// pelo teclado: enter entra nos botoes (o primeiro e o Desligar)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	press(t, m, " ")
	waitFor(t, m, "postgres desligado")
	if info, _ := c.LoadConfig(context.Background()); info.Config.HasStack("postgres") {
		t.Fatal("postgres continua ligado")
	}
}

// numa VPS sem config os servicos ligam direto pela Infra (nao dependem
// do Setup); o proxy com Let's Encrypt so pede o e-mail, no painel dele
func TestInfraSemConfigLigaServico(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	m := open(t, c)
	click(t, m, "tab:Infra")
	waitFor(t, m, "Ultima verificacao")
	click(t, m, "toggle:proxy")
	waitFor(t, m, "preencha no proxy, na aba Infra")
	click(t, m, "stack:mysql")
	click(t, m, "toggle:mysql")
	waitFor(t, m, "mysql ligado.")
}

func TestInfraAtualizaAoAbrirEPeloBotao(t *testing.T) {
	c, _, pss := testCore(t, okChecker)
	setupDone(t, c, "proxy", "postgres")
	m := open(t, c)

	click(t, m, "tab:Infra")
	waitFor(t, m, "Ultima verificacao")
	opened := pss.Load()
	if opened == 0 {
		t.Fatal("abrir a aba nao perguntou ao docker")
	}
	click(t, m, "infra-refresh")
	if pss.Load() <= opened {
		t.Fatal("Atualizar nao perguntou ao docker de novo")
	}
	press(t, m, "r")
	if pss.Load() <= opened+2 {
		t.Fatal("tecla r nao atualizou")
	}
}

// o proxy liga pela Infra, com o e-mail do Let's Encrypt no painel dele;
// mudar a config ali com o proxy ligado ja aplica, e mudar por fora (CLI)
// mostra o Aplicar, que sobe de novo so com a config nova
func TestInfraLigaOProxyEAplicaAConfig(t *testing.T) {
	c, ups, _ := testCore(t, okChecker)
	m := open(t, c)
	click(t, m, "tab:Infra")
	waitFor(t, m, "· proxy")
	// sem o e-mail o proxy com Let's Encrypt nao liga, e diz onde por
	click(t, m, "toggle:proxy")
	waitFor(t, m, "preencha no proxy, na aba Infra")
	if ups.Load() != 0 {
		t.Fatal("subiu o proxy sem o e-mail")
	}
	click(t, m, "cert-email")
	m.svc.email.SetValue("admin@exemplo.com.br")
	click(t, m, "cfg-save")
	waitFor(t, m, "vale quando ele ligar")
	if ups.Load() != 0 {
		t.Fatal("salvar subiu stack")
	}
	click(t, m, "toggle:proxy")
	waitFor(t, m, "proxy ligado.")
	waitFor(t, m, "✓ proxy")
	if ups.Load() != 1 {
		t.Fatalf("%d compose up, esperava 1 (proxy)", ups.Load())
	}

	// e-mail novo pelo painel, com o proxy ligado: Salvar e aplicar
	click(t, m, "cert-email")
	m.svc.email.SetValue("outro@exemplo.com.br")
	click(t, m, "cfg-save")
	waitFor(t, m, "config aplicada no proxy.")
	if ups.Load() != 2 {
		t.Fatalf("%d compose up, esperava 2", ups.Load())
	}

	// mudanca por fora (CLI): a Infra mostra o Aplicar
	info, _ := c.LoadConfig(context.Background())
	info.Config.Email = "terceiro@exemplo.com.br"
	if err := c.SaveConfig(context.Background(), info.Config); err != nil {
		t.Fatal(err)
	}
	// a TUI ve a config nova ao reabrir a aba
	click(t, m, "tab:Setup")
	click(t, m, "tab:Infra")
	waitFor(t, m, "Aplicar")
	click(t, m, "apply:proxy")
	waitFor(t, m, "config aplicada no proxy.")
	if ups.Load() != 3 {
		t.Fatalf("%d compose up, esperava 3", ups.Load())
	}
	if info, _ := c.LoadConfig(context.Background()); !info.Config.HasStack("proxy") || info.Config.Email != "terceiro@exemplo.com.br" {
		t.Fatalf("config depois do aplicar: %+v", info.Config)
	}
}

// Novo banco: database e usuario com senha nova, e a lista com as variaveis e o espaco
func TestInfraNovoBanco(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	setupDone(t, c, "postgres")
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:postgres")
	waitFor(t, m, "Novo banco no postgres")
	typeIn(t, m, "db-name", "loja")
	// numero no campo nao troca de aba
	typeIn(t, m, "db-exts", "postgis")
	click(t, m, "db-create")
	waitFor(t, m, "Database loja criado")
	waitFor(t, m, "POSTGRES_LOJA_URL (sem app)")
	list, err := c.Databases(context.Background())
	if err != nil || len(list) != 1 || list[0].Name != "loja" {
		t.Fatalf("databases %+v %v", list, err)
	}

	// repetido: o motivo aparece
	typeIn(t, m, "db-name", "loja")
	click(t, m, "db-create")
	waitFor(t, m, "ja existe")
}

// Novo bucket no Garage: bucket e chave, e a lista com as variaveis do app
func TestInfraNovoBucket(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	setupDone(t, c, "proxy", "garage")
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:garage")
	waitFor(t, m, "Novo bucket no garage")
	typeIn(t, m, "db-name", "portal-fotos")
	click(t, m, "db-create")
	waitFor(t, m, "Bucket portal-fotos criado")
	waitFor(t, m, "S3_PORTAL_FOTOS_ENDPOINT (sem app)")
	if list, err := c.Buckets(context.Background()); err != nil || len(list) != 1 {
		t.Fatalf("buckets %+v %v", list, err)
	}
}

// o endereco do S3 e config do Garage: fica no card dele, na Infra. Sem
// ele o Garage nao liga e diz onde por; com o Garage no ar, o painel fica
// acima do Novo bucket e o Tab passa de um pro outro
func TestInfraEnderecoDoS3NoGarage(t *testing.T) {
	c, ups, _ := testCore(t, okChecker)
	setupDone(t, c, "proxy")
	info, _ := c.LoadConfig(context.Background())
	info.Config.Hosts.S3 = ""
	c.SaveConfig(context.Background(), info.Config)
	m := open(t, c)
	click(t, m, "tab:Setup")
	waitFor(t, m, "GitHub App")
	if strings.Contains(screen(m), "S3 do Garage") {
		t.Fatal("o endereco do S3 ainda esta no Setup")
	}

	click(t, m, "tab:Infra")
	click(t, m, "stack:garage")
	waitFor(t, m, "Endereco do S3")
	click(t, m, "toggle:garage")
	waitFor(t, m, "preencha no Garage, na aba Infra")

	typeIn(t, m, "s3-host", "s3.trd.localhost")
	click(t, m, "cfg-save")
	waitFor(t, m, "Config do garage salva: vale quando ele ligar.")
	if info, _ := c.LoadConfig(context.Background()); info.Config.Hosts.S3 != "s3.trd.localhost" {
		t.Fatalf("hosts.s3 = %q", info.Config.Hosts.S3)
	}
	before := ups.Load()
	click(t, m, "toggle:garage")
	waitFor(t, m, "garage ligado.")
	waitFor(t, m, "Novo bucket no garage")
	if ups.Load() == before {
		t.Fatal("o Garage nao subiu")
	}
	// os dois paineis no Tab: do Salvar da config pro nome do bucket
	click(t, m, "s3-host")
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab}) // Versao
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab}) // Salvar
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab}) // nome do bucket
	if !m.db.active || m.db.focusID() != "db-name" || m.svc.active {
		t.Fatalf("o Tab nao passou pro Novo bucket: db %v %q, cfg %v", m.db.active, m.db.focusID(), m.svc.active)
	}
}

// excluir da lista: pede o nome digitado, recusa ligado a app, depois apaga
func TestInfraExcluirBancoEBucket(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	setupDone(t, c, "proxy", "postgres", "garage")
	ctx := context.Background()
	c.CreateDatabase(ctx, core.DatabaseRequest{Engine: "postgres", Name: "loja"})
	c.CreateBucket(ctx, core.BucketRequest{Name: "loja-fotos"})
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:postgres")
	waitFor(t, m, "Ja criados")
	click(t, m, "db-del:loja")
	waitFor(t, m, "apaga todos os dados dele")
	typeIn(t, m, "db-del-confirm", "outro")
	click(t, m, "db-del-ok")
	waitFor(t, m, "Digite loja pra confirmar.")
	typeIn(t, m, "db-del-confirm", "loja")
	click(t, m, "db-del-ok")
	waitFor(t, m, "loja excluido.")
	if list, _ := c.Databases(ctx); len(list) != 0 {
		t.Fatalf("banco continua: %+v", list)
	}

	click(t, m, "stack:garage")
	waitFor(t, m, "loja-fotos")
	click(t, m, "db-del:loja-fotos")
	waitFor(t, m, "Excluir o bucket loja-fotos apaga")
	click(t, m, "db-del-cancel")
	if strings.Contains(screen(m), "Nao tem volta") {
		t.Error("confirmacao continua aberta depois de cancelar")
	}
	click(t, m, "db-del:loja-fotos")
	typeIn(t, m, "db-del-confirm", "loja-fotos")
	click(t, m, "db-del-ok")
	waitFor(t, m, "loja-fotos excluido.")
	if list, _ := c.Buckets(ctx); len(list) != 0 {
		t.Fatalf("bucket continua: %+v", list)
	}
}

// credenciais da lista: a senha so aparece depois do botao, copia e some
// ao esconder, com esc e ao trocar de card; bucket nao tem o botao
func TestInfraCredenciaisDoBanco(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	setupDone(t, c, "proxy", "postgres", "garage")
	ctx := context.Background()
	c.CreateDatabase(ctx, core.DatabaseRequest{Engine: "postgres", Name: "loja"})
	c.CreateBucket(ctx, core.BucketRequest{Name: "loja-fotos"})
	creds, err := c.DatabaseCredentials(ctx, "postgres", "loja")
	if err != nil {
		t.Fatal(err)
	}
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:postgres")
	waitFor(t, m, "Ja criados")
	if strings.Contains(screen(m), creds.Password) {
		t.Fatal("a senha aparece sem pedir")
	}
	hidden := func(when string) {
		t.Helper()
		if m.db.creds != nil || strings.Contains(screen(m), creds.Password) {
			t.Fatalf("a senha continua %s", when)
		}
	}
	click(t, m, "db-cred:loja")
	waitFor(t, m, "Credenciais de loja")
	if !strings.Contains(m.db.view(120), creds.Password) || !strings.Contains(m.db.view(120), "ssh -N -L 5432:127.0.0.1:5432") {
		t.Fatalf("faltou a senha ou o tunel:\n%s", m.db.view(120))
	}
	for id, want := range map[string]string{"db-cred-pass": creds.Password, "db-cred-url": creds.URL, "db-cred-tunnel": creds.Tunnel} {
		if got := clipboardText(m.db.press(id)); got != want {
			t.Errorf("%s copiou %q", id, got)
		}
	}
	click(t, m, "db-cred-hide")
	hidden("depois de esconder")
	click(t, m, "db-cred:loja")
	waitFor(t, m, "Credenciais de loja")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	hidden("depois do esc")
	click(t, m, "db-cred:loja")
	waitFor(t, m, "Credenciais de loja")
	click(t, m, "stack:garage")
	waitFor(t, m, "loja-fotos")
	hidden("em outro card")
	if slices.Contains(m.db.ids(), "db-cred:loja-fotos") {
		t.Error("bucket com credenciais de banco")
	}
}

// a busca da lista: / leva pra ela, filtra pelo nome ou pelo app ligado, o
// enter vai pro primeiro achado e o esc limpa; o que abriu de um item some
// quando a busca muda
func TestInfraBuscaNaLista(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	setupDone(t, c, "proxy", "postgres")
	ctx := context.Background()
	for _, n := range []string{"geocrm", "loja", "medko"} {
		c.CreateDatabase(ctx, core.DatabaseRequest{Engine: "postgres", Name: n})
	}
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:postgres")
	waitFor(t, m, "buscar pelo nome ou app")
	for i := range m.db.list {
		if m.db.list[i].name == "geocrm" {
			m.db.list[i].apps = []string{"vendas"}
		}
	}
	key := func(k tea.KeyPressMsg) { t.Helper(); run(t, m, m.key(k)) }
	write := func(s string) {
		for _, r := range s {
			key(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
	shown := func(want ...string) {
		t.Helper()
		var got []string
		for _, d := range m.db.shown() {
			got = append(got, d.name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("lista %v, esperava %v", got, want)
		}
	}
	write("/")
	if m.db.focusID() != "db-search" || !m.db.typing() || m.db.search.Value() != "" {
		t.Fatalf("/ foi pra %q, busca %q", m.db.focusID(), m.db.search.Value())
	}
	write("MED")
	shown("medko")
	if v := m.db.view(100); !strings.Contains(v, "1 de 3") || strings.Contains(v, "geocrm") {
		t.Errorf("a tela nao filtrou:\n%s", v)
	}
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.db.focusID() != "db-cred:medko" {
		t.Fatalf("enter foi pra %q", m.db.focusID())
	}
	key(tea.KeyPressMsg{Code: tea.KeyEnter})
	waitFor(t, m, "Credenciais de medko")
	write("/")
	write("x")
	shown()
	if m.db.creds != nil || !strings.Contains(m.db.view(100), "esc limpa a busca") {
		t.Error("a credencial ficou aberta sem o item na lista")
	}
	key(tea.KeyPressMsg{Code: tea.KeyEscape})
	shown("geocrm", "loja", "medko")
	write("vendas")
	shown("geocrm")
	key(tea.KeyPressMsg{Code: tea.KeyEscape})
	key(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.infraForm {
		t.Error("o segundo esc nao saiu do formulario")
	}
}

// Novo banco importado: o campo esconde a senha, a previa mostra a origem
// sem ela, e o resultado diz de onde veio
func TestInfraImportarBanco(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	setupDone(t, c, "postgres")
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:postgres")
	waitFor(t, m, "vazio cria o banco vazio")
	typeIn(t, m, "db-name", "loja")
	typeIn(t, m, "db-src", "mysql://antigo:S3gredo@db.antigo.com/loja")
	waitFor(t, m, `de "mysql", mas o banco`)
	m.db.src.SetValue("")
	typeIn(t, m, "db-src", "postgres://antigo:S3gredo@db.antigo.com/loja")
	waitFor(t, m, "copia de antigo@db.antigo.com:5432/loja")
	waitFor(t, m, "Criar e importar")
	if strings.Contains(screen(m), "S3gredo") {
		t.Fatal("a senha da origem aparece na tela")
	}
	click(t, m, "db-create")
	waitFor(t, m, "criado com o conteudo de antigo@db.antigo.com:5432/loja")
	if v := m.db.src.Value(); v != "" {
		t.Errorf("a string de conexao ficou no campo: %q", v)
	}
}

// fakeVPS e a maquina que a aba Seguranca ve nos testes.
type fakeVPS struct {
	ssh, firewall bool
	rebooted      bool
	// o reinicio agendado (zero: nada) e o horario automatico aplicado
	rebootAt   time.Time
	rebootAuto bool
	autoClock  string
	// Tailscale: instalado, o link de login, conectado e o SSH so pela tailnet
	tsInstalled, tsConnected, sshTailnet bool
	tsAuth                               string
	user, pass                           string
	terminal                             []string // o ultimo console aberto: container e comando
	// acessos dados (AddAccess) e tirados (fingerprint ou admin:nome)
	added   []host.AccessRequest
	removed []string
}

// access sao os acessos que a aba Acessos ve: o deploy e o que foi dado.
func (v *fakeVPS) access() host.Access {
	a := host.Access{TUI: true, Admins: []host.Admin{{Name: "deploy", Keys: 1}},
		Keys: []host.SSHKey{{Type: "ssh-ed25519", Comment: "patrick@note", Fingerprint: "SHA256:patrick", Users: []string{"root", "deploy", "cais"}}}}
	for _, r := range v.added {
		_, k, _ := host.ParseKey(r.Key)
		k.Users = []string{"cais"}
		if r.Admin != "" {
			k.Users = []string{r.Admin, "cais"}
			a.Admins = append(a.Admins, host.Admin{Name: r.Admin, Keys: 1})
		}
		a.Keys = append(a.Keys, k)
	}
	return a
}

var testVPS = &fakeVPS{}

// noTraffic e o proxy dos testes: metricas ligadas, sem requisicao (nunca
// o docker de verdade da maquina).
func noTraffic(context.Context) (string, error) {
	return "# HELP traefik_config_reloads_total x\ntraefik_config_reloads_total 1\n", nil
}

// tailscale e o status que a aba Seguranca ve.
func (v *fakeVPS) tailscale() host.Tailscale {
	t := host.Tailscale{Installed: v.tsInstalled, State: "NeedsLogin", AuthURL: v.tsAuth}
	if !v.tsInstalled {
		t.State = ""
	}
	if v.tsConnected {
		t = host.Tailscale{Installed: true, State: "Running", Name: "srv.tail1234.ts.net", IPs: []string{"100.90.100.127"}, Tailnet: "patrick",
			KeyExpiry: time.Date(2027, 5, 24, 12, 0, 0, 0, time.Local)}
	}
	return t
}

// a versao do banco pelo painel dele: Salvar e aplicar grava e sobe de novo;
// outra major do Postgres nao passa (os dados no volume sao da de agora)
func TestInfraVersaoDoBanco(t *testing.T) {
	c, ups, _ := testCore(t, okChecker)
	setupDone(t, c, "postgres")
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:postgres")
	waitFor(t, m, "postgres  ✓ no ar")
	waitFor(t, m, "postgis/postgis")
	if !strings.Contains(screen(m), "vazio: "+stacks.Images["postgres"].Default) {
		t.Fatalf("sem a padrao no campo:\n%s", screen(m))
	}
	before := ups.Load()
	typeIn(t, m, "svc-version", "18-3.5-alpine")
	click(t, m, "cfg-save")
	waitFor(t, m, "config aplicada no postgres.")
	if info, _ := c.LoadConfig(context.Background()); info.Config.Versions["postgres"] != "18-3.5-alpine" {
		t.Fatalf("versions = %v", info.Config.Versions)
	}
	if ups.Load() == before {
		t.Fatal("nao aplicou")
	}

	click(t, m, "svc-version")
	m.svc.version.SetValue("19-3.6-alpine")
	click(t, m, "cfg-save")
	waitFor(t, m, "pg_upgrade")
	if info, _ := c.LoadConfig(context.Background()); info.Config.Versions["postgres"] != "18-3.5-alpine" {
		t.Fatalf("gravou a outra major: %v", info.Config.Versions)
	}
}

// a porta do banco no loopback pelo painel dele: grava, aplica e vazio
// volta pra padrao (sai da config)
func TestInfraPortaDoBanco(t *testing.T) {
	c, ups, _ := testCore(t, okChecker)
	setupDone(t, c, "mysql")
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:mysql")
	waitFor(t, m, "mysql  ✓ no ar")
	waitFor(t, m, "pro tunel SSH: outra se a 3306")
	before := ups.Load()
	typeIn(t, m, "svc-port", "3307")
	click(t, m, "cfg-save")
	waitFor(t, m, "config aplicada no mysql.")
	if info, _ := c.LoadConfig(context.Background()); info.Config.DBPorts["mysql"] != 3307 {
		t.Fatalf("db_ports = %v", info.Config.DBPorts)
	}
	if ups.Load() == before {
		t.Fatal("nao aplicou")
	}

	click(t, m, "svc-port")
	m.svc.port.SetValue("abc")
	click(t, m, "cfg-save")
	waitFor(t, m, "porta invalida")
	if info, _ := c.LoadConfig(context.Background()); info.Config.DBPorts["mysql"] != 3307 {
		t.Fatalf("gravou porta invalida: %v", info.Config.DBPorts)
	}

	m.svc.port.SetValue("")
	click(t, m, "cfg-save")
	waitFor(t, m, "config aplicada no mysql.")
	if info, _ := c.LoadConfig(context.Background()); info.Config.DBPorts != nil {
		t.Fatalf("vazio devia voltar pra padrao: %v", info.Config.DBPorts)
	}
}

// Muitos bancos: a roda no Geral rola o painel ate o fim da lista (sem
// trocar o card), a roda nos cards troca o servico e o Tab traz o campo em
// foco pra tela.
func TestInfraGeralRolaComMuitosBancos(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	setupDone(t, c, "postgres")
	for i := range 25 {
		if _, err := c.CreateDatabase(context.Background(), core.DatabaseRequest{Engine: "postgres", Name: "banco_" + string(rune('a'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:postgres")
	waitFor(t, m, "Novo banco no postgres")
	sel := m.infraSel
	if strings.Contains(screen(m), "banco_y") {
		t.Fatal("a lista inteira coube: o teste nao testa a rolagem")
	}
	g := m.zones.Get("infra-general")
	for range 40 {
		m.Update(tea.MouseWheelMsg{X: (g.StartX + g.EndX) / 2, Y: (g.StartY + g.EndY) / 2, Button: tea.MouseWheelDown})
	}
	s := screen(m)
	if !strings.Contains(s, "banco_y") || m.infraSel != sel || !strings.Contains(s, "mais acima") {
		t.Fatalf("a roda nao rolou ate o fim (card %d, era %d):\n%s", m.infraSel, sel, s)
	}
	// o Tab volta pro primeiro botao e a tela vai atras dele
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if s := screen(m); !strings.Contains(s, "Desligar") {
		t.Fatalf("o botao em foco ficou fora da tela:\n%s", s)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	// nos cards, a roda troca o servico
	card := m.zones.Get("stack:proxy")
	m.Update(tea.MouseWheelMsg{X: card.StartX + 2, Y: card.StartY, Button: tea.MouseWheelDown})
	if m.infraSel == sel {
		t.Fatal("a roda nos cards nao trocou o servico")
	}
}

// Proxy atras do nginx da VPS: o card do proxy lista os dominios do cais e
// o Publicar leva o do S3 pro cais no nginx (o site antigo vira backup).
func TestInfraPublicaDominioNoNginx(t *testing.T) {
	c, _, _ := testCore(t, okChecker)
	setupDone(t, c, "proxy", "garage")
	ctx := context.Background()
	info, _ := c.LoadConfig(ctx)
	info.Config.Proxy.HTTPPort, info.Config.Proxy.HTTPSPort, info.Config.Proxy.BehindProxy = 8080, 8443, true
	if err := c.SaveConfig(ctx, info.Config); err != nil {
		t.Fatal(err)
	}
	m := open(t, c)
	click(t, m, "tab:Infra")
	click(t, m, "stack:proxy")
	waitFor(t, m, "Dominios no nginx da VPS")
	waitFor(t, m, "s3.trd.localhost")
	waitFor(t, m, "sem site")

	click(t, m, "nginx:s3.trd.localhost")
	waitFor(t, m, "s3.trd.localhost publicado: https://s3.trd.localhost/ respondeu 200.")
	waitFor(t, m, "✓ no cais")
	if sites, _ := c.NginxSites(ctx); len(sites.Sites) != 1 || sites.Sites[0].State != nginx.Cais {
		t.Fatalf("sites %+v", sites)
	}
	// publicado, o botao some
	m.View()
	if z := m.zones.Get("nginx:s3.trd.localhost"); z != nil && !z.IsZero() {
		t.Fatal("o Publicar continuou na tela")
	}
	// qualquer dominio pelo campo (o numero vai pro campo, nao troca a aba)
	typeIn(t, m, "nginx-new", "App1.Exemplo.com.br")
	if m.tab != tabInfra || m.nginx.input.Value() != "App1.Exemplo.com.br" {
		t.Fatalf("aba %d, campo %q", m.tab, m.nginx.input.Value())
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	run(t, m, cmd)
	waitFor(t, m, "app1.exemplo.com.br publicado")
	waitFor(t, m, "nenhum app do cais no ar")
	if m.nginx.input.Value() != "" {
		t.Errorf("o campo ficou com %q", m.nginx.input.Value())
	}
	// vazio: avisa, sem chamar o daemon
	click(t, m, "nginx-go")
	waitFor(t, m, "Digite o dominio no campo Dominio.")
}
