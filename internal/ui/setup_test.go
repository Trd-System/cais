package ui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/trdSystemDev/cais/internal/apps"
	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/docker"
	"github.com/trdSystemDev/cais/internal/github"
	"github.com/trdSystemDev/cais/internal/github/githubtest"
	"github.com/trdSystemDev/cais/internal/host"
)

// openSetup abre a TUI ja na aba Setup.
func openSetup(t *testing.T) (*model, func() int32) {
	t.Helper()
	c, ups, _ := testCore(t, okChecker)
	m := open(t, c)
	click(t, m, "tab:Setup")
	waitFor(t, m, "Ainda sem configuracao")
	return m, ups.Load
}

// fill preenche o formulario do Setup como o usuario faria (a config dos
// servicos fica no card de cada um, na Infra).
func fill(t *testing.T, m *model, appID string) {
	t.Helper()
	m.setup.get("ghAppID").input.SetValue(appID)
}

// o Setup so tem configuracoes: quais servicos ligar fica na aba Infra
func TestSetupNaoTemServicos(t *testing.T) {
	m, _ := openSetup(t)
	m.View()
	time.Sleep(50 * time.Millisecond) // o bubblezone registra as zonas depois
	for _, name := range optional() {
		if z := m.zones.Get("stack:" + name); z != nil && !z.IsZero() {
			t.Errorf("caixa de %s no Setup", name)
		}
	}
	if !strings.Contains(screen(m), "ligue o proxy") {
		t.Errorf("Setup nao aponta pra aba Infra:\n%s", screen(m))
	}
}

func TestSetupSalvaPeloFormularioEMostraOPlano(t *testing.T) {
	m, _ := openSetup(t)
	fill(t, m, "5512022")
	click(t, m, "save")
	waitFor(t, m, "Config salva.")
	waitFor(t, m, "Nenhum servico ligado")

	info, err := m.api.LoadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !info.Exists || info.Config.GitHub.AppID != 5512022 {
		t.Fatalf("config gravada: %+v", info)
	}
	if len(info.Config.Stacks) != 0 {
		t.Errorf("Setup ligou servico sozinho: %v", info.Config.Stacks)
	}
}

func TestSetupMostraErroDeValidacao(t *testing.T) {
	m, _ := openSetup(t)
	fill(t, m, "abc")
	click(t, m, "save")
	waitFor(t, m, "id invalido")
	if info, _ := m.api.LoadConfig(context.Background()); info.Exists {
		t.Fatal("gravou config invalida")
	}
}

// Salvar so grava a config: nada sobe, nem o proxy, e nao ha botao de
// executar; os servicos se ligam na aba Infra
func TestSetupSalvarNaoSobeNada(t *testing.T) {
	m, ups := openSetup(t)
	fill(t, m, "5512022")
	click(t, m, "save")
	waitFor(t, m, "Config salva.")
	waitFor(t, m, "Nenhum servico ligado")
	if n := ups(); n != 0 {
		t.Fatalf("salvar subiu %d stacks", n)
	}
	if z := m.zones.Get("run"); z != nil && !z.IsZero() {
		t.Fatal("a aba Setup ainda tem o botao de executar")
	}
	if strings.Contains(screen(m), "Executar") {
		t.Fatalf("a aba Setup ainda fala em executar:\n%s", screen(m))
	}
}

func openSetupGitHub(t *testing.T) (*model, *githubtest.Server) {
	t.Helper()
	gh := githubtest.New(t, 5512022, map[string]map[string]string{
		"trdSystemDev/loja": {"docker-compose.yml": "services: {}\n"},
	})
	root := t.TempDir()
	c := core.New(core.Deps{TraefikMetrics: noTraffic, CheckDocker: okChecker, ConfigPath: filepath.Join(root, "config.yaml"),
		SecretsDir: filepath.Join(root, "secrets"), AppsDir: filepath.Join(root, "apps"), GitHubURL: gh.URL,
		AppDocker: &fakeApps{up: map[string]bool{}},
		AppSettle: -1,
		ComposePS: func(context.Context, string) ([]docker.Container, error) { return nil, nil }})
	m := open(t, c)
	click(t, m, "tab:Setup")
	waitFor(t, m, "Ainda sem configuracao")
	fill(t, m, "5512022")
	return m, gh
}

// a chave colada no campo de uma linha (quebras viram espaco) e refeita e
// gravada; o import pelo GitHub passa a funcionar
func TestSetupGravaAChaveDoGitHubColada(t *testing.T) {
	m, gh := openSetupGitHub(t)
	m.setup.get("ghKey").input.SetValue(strings.ReplaceAll(string(gh.Key), "\n", " "))
	click(t, m, "save")
	waitFor(t, m, "chave do GitHub App gravada")
	if v := m.setup.get("ghKey").input.Value(); v != "" {
		t.Error("o campo da chave nao foi limpo depois de gravar")
	}
	if strings.Contains(screen(m), "PRIVATE KEY") {
		t.Fatal("a chave apareceu na tela")
	}
	deployWithKey(t, m)
}

// o deploy baixa o codigo pelo GitHub App com a chave gravada pela TUI
func deployWithKey(t *testing.T, m *model) {
	t.Helper()
	ctx := context.Background()
	if _, err := m.api.CreateApp(ctx, apps.App{Name: "loja", Repo: "trdSystemDev/loja"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.api.DeployApp(ctx, "loja", ""); err != nil {
		t.Fatalf("deploy com a chave gravada pela TUI: %v", err)
	}
}

func TestSetupGravaAChaveDoGitHubPeloCaminho(t *testing.T) {
	m, gh := openSetupGitHub(t)
	file := filepath.Join(t.TempDir(), "cais.private-key.pem")
	os.WriteFile(file, gh.Key, 0o600)
	m.setup.get("ghKey").input.SetValue(file)
	click(t, m, "save")
	waitFor(t, m, "chave do GitHub App gravada")
	deployWithKey(t, m)
}

func TestSetupRecusaChaveInvalida(t *testing.T) {
	m, _ := openSetupGitHub(t)
	m.setup.get("ghKey").input.SetValue("-----BEGIN RSA PRIVATE KEY----- nao e base64 -----END RSA PRIVATE KEY-----")
	click(t, m, "save")
	waitFor(t, m, "chave do GitHub App invalida")
	// nada foi gravado: nem a config
	if info, _ := m.api.LoadConfig(context.Background()); info.Exists {
		t.Fatal("gravou a config com a chave invalida")
	}
}

// os avisos por e-mail: remetente, destinatarios e a chave da Brevo saem
// do mesmo Salvar; a chave some do campo depois de gravada
func TestSetupAvisosPorEmail(t *testing.T) {
	m, _ := openSetup(t)
	fill(t, m, "5512022")
	m.setup.get("notifyFrom").input.SetValue("cais@exemplo.com.br")
	m.setup.get("brevoKey").input.SetValue("xkeysib-teste")
	// os avisos tem sub-aba propria; o Salvar dela grava o formulario todo
	click(t, m, "setup-sec:Avisos")
	waitFor(t, m, "nenhum destinatario")
	// os destinatarios sao uma lista, como as variaveis de um app: cada
	// "+ Novo e-mail" abre uma linha com o excluir ao lado
	for _, addr := range []string{"a@exemplo.com.br", "x@exemplo.com.br", "b@exemplo.com.br"} {
		click(t, m, "to-add")
		if !m.setup.typing() {
			t.Fatal("o + Novo e-mail nao levou o foco pra linha nova")
		}
		m.setup.to[len(m.setup.to)-1].SetValue(addr)
	}
	waitFor(t, m, "✕ excluir")
	click(t, m, "to-del:1")
	if len(m.setup.to) != 2 || m.setup.to[1].Value() != "b@exemplo.com.br" {
		t.Fatalf("excluir tirou a linha errada: %d linhas", len(m.setup.to))
	}
	click(t, m, "save")
	waitFor(t, m, "Config salva e chave da Brevo gravada.")
	if !strings.Contains(screen(m), "Testar e-mail") {
		t.Errorf("sem o botao de teste:\n%s", screen(m))
	}
	if v := m.setup.get("brevoKey").input.Value(); v != "" {
		t.Errorf("chave ficou no campo: %q", v)
	}
	info, _ := m.api.LoadConfig(context.Background())
	if n := info.Config.Notify; n.From != "cais@exemplo.com.br" || len(n.To) != 2 || n.To[1] != "b@exemplo.com.br" {
		t.Fatalf("avisos gravados: %+v", n)
	}
}

// os certificados ficam no proxy, na Infra: com Let's Encrypt pede o
// e-mail e, com a CA local, o dominio do teste no lugar dele (o Tab so
// passa pelo que aparece)
func TestInfraCertificadosNoProxy(t *testing.T) {
	m, _ := openSetup(t)
	if s := screen(m); strings.Contains(s, "‹ Let's Encrypt ›") || strings.Contains(s, "Dominio (teste)") || strings.Contains(s, "E-mail  ") {
		t.Fatalf("os certificados ainda estao no Setup:\n%s", s)
	}
	click(t, m, "tab:Infra")
	waitFor(t, m, "Certificados")
	waitFor(t, m, "‹ Let's Encrypt ›")
	if strings.Contains(screen(m), "trd.localhost") || slices.Contains(m.svc.ids(), "cert-domain") {
		t.Fatal("dominio do teste aparece com Let's Encrypt")
	}
	click(t, m, "cert-email")
	m.svc.email.SetValue("admin@exemplo.com.br")
	click(t, m, "cfg-save")
	waitFor(t, m, "Config do proxy salva")
	if info, _ := m.api.LoadConfig(context.Background()); info.Config.Email != "admin@exemplo.com.br" || !info.Config.LetsEncrypt() {
		t.Fatalf("config: %+v", info.Config)
	}

	// Let's Encrypt pelo DNS da Cloudflare: token (vai pro secret) e curingas
	click(t, m, "cert-tls")
	waitFor(t, m, "‹ Let's Encrypt (DNS Cloudflare) ›")
	if !slices.Contains(m.svc.ids(), "cert-token") || !slices.Contains(m.svc.ids(), "cert-wild") {
		t.Fatalf("sem token e curingas: %v", m.svc.ids())
	}
	m.svc.token.SetValue("  tok-cloudflare  ")
	m.svc.wild.SetValue("*.dev.trdsystem.cloud, DEV.trdsystem.cloud x.trdsystem.cloud")
	click(t, m, "cfg-save")
	// com o token e os curingas o painel passa da altura do terminal do
	// teste: a mensagem fica embaixo, na rolagem
	if !strings.Contains(m.infraMsg, "Config do proxy salva") || m.svc.err != "" {
		t.Fatalf("salvar pelo DNS: %q %q", m.infraMsg, m.svc.err)
	}
	info, _ := m.api.LoadConfig(context.Background())
	if !info.Config.DNSChallenge() || !slices.Equal(info.Config.Proxy.Wildcards, []string{"dev.trdsystem.cloud", "x.trdsystem.cloud"}) {
		t.Fatalf("DNS nao gravado: %+v", info.Config.Proxy)
	}
	if tok, err := os.ReadFile(filepath.Join(filepath.Dir(info.Path), "secrets", "cloudflare_dns_token")); err != nil || string(tok) != "tok-cloudflare" {
		t.Fatalf("token: %q %v", tok, err)
	}
	if m.svc.token.Value() != "" {
		t.Fatal("o token ficou no campo")
	}

	click(t, m, "cert-tls")
	waitFor(t, m, "‹ CA local (teste) ›")
	if slices.Contains(m.svc.ids(), "cert-email") {
		t.Fatal("o e-mail continua no Tab com a CA local")
	}
	click(t, m, "cert-domain")
	m.svc.domain.SetValue("trd.local")
	click(t, m, "cfg-save")
	waitFor(t, m, "reservado pro mDNS")
	m.svc.domain.SetValue("trd.localhost")
	click(t, m, "cfg-save")
	waitFor(t, m, "Config do proxy salva")
	info, _ = m.api.LoadConfig(context.Background())
	if info.Config.LetsEncrypt() || info.Config.TestDomain != "trd.localhost" || info.Config.Proxy.DNS != "" || info.Config.Proxy.Wildcards != nil {
		t.Fatalf("CA local nao gravada: %+v", info.Config)
	}
}

// trocar a porta do proxy: Infra -> Portas no card do proxy -> Salvar e
// aplicar (o proxy sobe de novo, com o compose nas portas novas)
func TestInfraTrocaAPortaDoProxy(t *testing.T) {
	c, ups, _ := testCore(t, okChecker)
	setupDone(t, c, "proxy")
	before := ups.Load()
	m := open(t, c)
	click(t, m, "tab:Setup")
	waitFor(t, m, "GitHub App")
	if strings.Contains(screen(m), "Porta HTTP") {
		t.Fatal("as portas do proxy ainda estao no Setup")
	}

	click(t, m, "tab:Infra")
	waitFor(t, m, "✓ proxy")
	// o proxy e o primeiro card: as portas ficam no Geral dele
	waitFor(t, m, "Porta HTTPS")
	waitFor(t, m, "Salvar e aplicar")
	if v := m.svc.https.Value(); v != "443" {
		t.Fatalf("porta HTTPS no painel = %q", v)
	}
	click(t, m, "ports-http")
	m.svc.http.SetValue("8080")
	click(t, m, "ports-https")
	m.svc.https.SetValue("8443")
	click(t, m, "cfg-save")
	waitFor(t, m, "config aplicada no proxy.")
	waitFor(t, m, ":8080/:8443")
	if ups.Load() != before+1 {
		t.Fatalf("salvar nao subiu o proxy de novo (%d -> %d)", before, ups.Load())
	}
	info, _ := c.LoadConfig(context.Background())
	if info.Config.Proxy.HTTPPort != 8080 || info.Config.Proxy.HTTPSPort != 8443 || !info.Config.HasStack("proxy") {
		t.Fatalf("config: %+v", info.Config)
	}
	plan, _ := c.PlanSetup(context.Background())
	compose, _ := os.ReadFile(plan.Stacks[0].File)
	if !strings.Contains(string(compose), `"8080:80"`) || !strings.Contains(string(compose), "entrypoint.to=:8443") {
		t.Errorf("compose do proxy sem as portas novas:\n%s", compose)
	}

	// porta invalida: nao grava e diz por que
	click(t, m, "ports-https")
	m.svc.https.SetValue("8080")
	click(t, m, "cfg-save")
	waitFor(t, m, "nao podem ser iguais")
	if ups.Load() != before+1 {
		t.Fatal("porta invalida subiu o proxy")
	}

	// atras do nginx: so no loopback, e o aviso diz o que o nginx repassa
	m.svc.https.SetValue("8443")
	click(t, m, "ports-behind")
	waitFor(t, m, "[x] atras do nginx desta VPS")
	click(t, m, "cfg-save")
	waitFor(t, m, ":8080/:8443 atras do nginx")
	info, _ = c.LoadConfig(context.Background())
	if !info.Config.Proxy.BehindProxy {
		t.Fatalf("nao gravou o atras do nginx: %+v", info.Config.Proxy)
	}
	compose, _ = os.ReadFile(plan.Stacks[0].File)
	if !strings.Contains(string(compose), `"127.0.0.1:8443:443"`) {
		t.Errorf("compose do proxy fora do loopback:\n%s", compose)
	}
}

// o Setup e dividido em sub-abas de tela cheia: ←→ trocam de sub-aba, tab
// entra no formulario dela, esc volta; fora dos campos o numero troca de aba
func TestSetupSubAbasPeloTeclado(t *testing.T) {
	m, _ := openSetup(t)
	key := func(code rune) { m.Update(tea.KeyPressMsg{Code: code}) }
	// o GitHub App fica no Geral; avisos e backups nas sub-abas deles
	waitFor(t, m, "GitHub App")
	if s := screen(m); strings.Contains(s, "Chave da Brevo") || strings.Contains(s, "OAuth client") || strings.Contains(s, "Dar acesso") {
		t.Fatalf("a sub-aba Geral mostra outras secoes:\n%s", s)
	}
	key(tea.KeyRight)
	waitFor(t, m, "Chave da Brevo")
	if strings.Contains(screen(m), "GitHub App") {
		t.Fatal("Avisos ainda mostra o Geral")
	}
	key(tea.KeyTab)
	if !m.setup.typing() || m.setup.items[m.setup.focus].id != "notifyFrom" {
		t.Fatalf("tab nao entrou no Remetente: foco %q", m.setup.items[m.setup.focus].id)
	}
	// o Tab da a volta so na sub-aba: 3 campos, Salvar e Testar e-mail
	for range 5 {
		key(tea.KeyTab)
	}
	if id := m.setup.items[m.setup.focus].id; id != "notifyFrom" {
		t.Fatalf("o Tab saiu da sub-aba: foco %q", id)
	}
	key(tea.KeyEscape)
	if m.setup.typing() {
		t.Fatal("esc nao saiu do formulario")
	}
	key(tea.KeyRight)
	waitFor(t, m, "1 · Google Drive")
	key(tea.KeyRight)
	waitFor(t, m, "Checar de novo")
	key(tea.KeyRight)
	waitFor(t, m, "Cole a chave PUBLICA")
	key(tea.KeyRight)
	waitFor(t, m, "GitHub App")
	press(t, m, "1")
	if m.tab != tabDashboard {
		t.Fatalf("fora dos campos o 1 nao trocou de aba: %d", m.tab)
	}
}

// o Testar do GitHub App confere o que esta no formulario, sem salvar: App
// ID e chave aceitos pelo GitHub, e as contas em que o app esta instalado
func TestSetupTestaOGitHubApp(t *testing.T) {
	m, gh := openSetupGitHub(t)
	click(t, m, "ghTest")
	waitFor(t, m, "falta a chave do GitHub App")

	m.setup.get("ghKey").input.SetValue(strings.ReplaceAll(string(gh.Key), "\n", " "))
	m.setup.get("ghAppID").input.SetValue("999")
	click(t, m, "ghTest")
	waitFor(t, m, "o GitHub recusou o App ID 999")

	m.setup.get("ghAppID").input.SetValue("5512022")
	click(t, m, "ghTest")
	waitFor(t, m, `Conectou no app "cais-teste", instalado em: trdSystemDev.`)
	if info, _ := m.api.LoadConfig(context.Background()); info.Exists {
		t.Fatal("o Testar gravou a config")
	}

	// salvo, o campo da chave fica vazio e o Testar usa a gravada
	click(t, m, "save")
	waitFor(t, m, "chave do GitHub App gravada")
	m.setup.ghMsg = ""
	click(t, m, "ghTest")
	waitFor(t, m, "instalado em: trdSystemDev.")
}

// a Seguranca mostra a checagem da VPS que o daemon fez; o Corrigir de um
// item e o Preparar VPS rodam pelo daemon, e o SSH so se confirma por uma
// sessao aberta depois da mudanca
func TestSetupSeguranca(t *testing.T) {
	m, _ := openSetup(t)
	click(t, m, "setup-sec:Seguranca")
	waitFor(t, m, "4 de 4 itens pra corrigir")
	s := screen(m)
	for _, want := range []string{"✗ Login do root pelo SSH", "corrige no Preparar VPS", "✗ Firewall (ufw)  desligado  [Corrigir]",
		"pare o servico ou escute so no 127.0.0.1", "Preparar VPS"} {
		if !strings.Contains(s, want) {
			t.Errorf("falta %q:\n%s", want, s)
		}
	}

	// corrigir so o firewall
	click(t, m, "fix:firewall")
	waitFor(t, m, "Corrigido. ufw ligado")
	waitFor(t, m, "3 de 4 itens pra corrigir")

	// reiniciar: o primeiro Corrigir so pergunta
	click(t, m, "fix:reboot")
	waitFor(t, m, "Reiniciar a VPS agora? Os apps ficam fora")
	if testVPS.rebooted {
		t.Fatal("reiniciou no primeiro aperto")
	}
	click(t, m, "fix:reboot")
	waitFor(t, m, "Reiniciando: a VPS reinicia em 5 segundos")
	waitFor(t, m, "2 de 4 itens pra corrigir")

	// Preparar VPS: fica embaixo (a pagina passa da tela): a roda do mouse
	// desce ate ele. Senhas diferentes nao vao
	for range 5 {
		m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	}
	waitFor(t, m, "↑ mais acima")
	click(t, m, "harden-open")
	if !m.setup.typing() || m.setup.items[m.setup.focus].id != "hUser" {
		t.Fatal("o formulario nao abriu no Admin")
	}
	m.setup.hUser.SetValue("deploy")
	m.setup.hPass.SetValue("s3nha-forte")
	m.setup.hPass2.SetValue("outra")
	click(t, m, "harden-apply")
	waitFor(t, m, "As senhas nao conferem.")
	m.setup.hPass2.SetValue("s3nha-forte")
	click(t, m, "harden-apply")
	waitFor(t, m, "O SSH mudou: confirme em")
	s = screen(m)
	if !strings.Contains(s, "✓ SSH sem root e sem senha") || !strings.Contains(s, "ssh deploy@<ip-da-vps>") ||
		!strings.Contains(s, "Esta janela foi aberta antes da mudanca") {
		t.Errorf("pendente:\n%s", s)
	}
	if testVPS.user != "deploy" || testVPS.pass != "s3nha-forte" || m.setup.hPass.Value() != "" {
		t.Errorf("harden: %+v, senha no campo: %q", testVPS, m.setup.hPass.Value())
	}
	if m.setup.index("hostConfirm") >= 0 {
		t.Fatal("a sessao antiga pode confirmar")
	}

	// a sessao nova confirma
	m.setup.started = time.Now()
	m.setup.setState(m.state)
	click(t, m, "hostConfirm")
	waitFor(t, m, "SSH confirmado: so chave, sem o root.")
	waitFor(t, m, "SSH confirmado: entra so com chave")
}

// o Reinicio: agendar uma vez, cancelar e o automatico (fica na config)
func TestSetupReinicio(t *testing.T) {
	m, _ := openSetup(t)
	click(t, m, "setup-sec:Seguranca")
	waitFor(t, m, "4 de 4 itens pra corrigir")
	if all := ansi.Strip(m.setup.viewSecurity(120)); !strings.Contains(all, "Pendente, sem horario.") || !strings.Contains(all, "Automatico desligado") {
		t.Fatalf("sem agendar:\n%s", all)
	}
	for range 10 {
		m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	}
	m.setup.rbTime.SetValue("1:00")
	click(t, m, "rbOnce")
	waitFor(t, m, "Horario invalido")
	m.setup.rbTime.SetValue("03:00")
	click(t, m, "rbOnce")
	waitFor(t, m, "Agendado: a VPS reinicia uma vez, na proxima 03:00.")
	waitFor(t, m, "Cancelar o agendado")
	if testVPS.rebootAt.Format("15:04") != "03:00" || testVPS.rebootAuto {
		t.Fatalf("agendar: %v %v", testVPS.rebootAt, testVPS.rebootAuto)
	}
	click(t, m, "rbCancel")
	waitFor(t, m, "Agendamento desfeito.")
	if !testVPS.rebootAt.IsZero() {
		t.Fatal("nao cancelou")
	}

	m.setup.rbTime.SetValue("01:00")
	click(t, m, "rbAuto")
	waitFor(t, m, "Automatico ligado: quando uma atualizacao pedir")
	waitFor(t, m, "Desligar o automatico")
	if testVPS.autoClock != "01:00" || !testVPS.rebootAuto {
		t.Fatalf("automatico: %q %v", testVPS.autoClock, testVPS.rebootAuto)
	}
	if info, err := m.setup.api.LoadConfig(context.Background()); err != nil || info.Config.RebootTime != "01:00" {
		t.Fatalf("config: %q %v", info.Config.RebootTime, err)
	}
	// agendado pelo automatico: sem o Cancelar (quem desfaz e o Desligar)
	waitFor(t, m, "(automatico)")
	if all := ansi.Strip(m.setup.viewSecurity(120)); !strings.Contains(all, "(automatico)") || strings.Contains(all, "Cancelar o agendado") {
		t.Errorf("automatico agendado:\n%s", all)
	}
	click(t, m, "rbAutoOff")
	waitFor(t, m, "Automatico desligado.")
	if testVPS.autoClock != "" || testVPS.rebootAuto {
		t.Errorf("desligar: %q %v", testVPS.autoClock, testVPS.rebootAuto)
	}
}

// o Conectar ao GitHub: o link cria o app pelo manifest (na pagina do
// cais), o codigo da volta vira App ID e chave gravados, e o link seguinte
// instala o app nos repositorios
func TestSetupConectaAoGitHub(t *testing.T) {
	m, gh := openSetupGitHub(t)
	m.setup.get("ghAppID").input.SetValue("")
	if m.setup.visible(m.setup.get("ghCode")) {
		t.Fatal("o Codigo aparece antes do Conectar")
	}
	m.setup.get("ghOrg").input.SetValue("trd empresa")
	click(t, m, "ghConnect")
	waitFor(t, m, "organizacao invalida")

	m.setup.get("ghOrg").input.SetValue("trdSystemDev")
	click(t, m, "ghConnect")
	waitFor(t, m, "clique em Create GitHub App")
	if !strings.HasPrefix(m.setup.ghLink, github.ConnectPage+"?name=cais-") || !strings.Contains(m.setup.ghLink, "&org=trdSystemDev") {
		t.Fatalf("link: %s", m.setup.ghLink)
	}

	click(t, m, "ghDone")
	waitFor(t, m, "Cole o codigo que a pagina mostrou")
	m.setup.get("ghCode").input.SetValue("codigo-errado")
	click(t, m, "ghDone")
	waitFor(t, m, "o GitHub nao aceitou o codigo")

	m.setup.get("ghCode").input.SetValue(" " + gh.ManifestCode + " ")
	click(t, m, "ghDone")
	waitFor(t, m, `Conectado: app "cais-teste" (App ID 5512022) em trdSystemDev`)
	waitFor(t, m, "Instale o app nos repositorios")
	if !m.setup.plan.Configured {
		t.Fatal("o plano nao foi relido depois do Conectar (Ainda sem configuracao)")
	}
	if m.setup.ghLink != "https://github.com/apps/cais-teste/installations/new" || m.setup.visible(m.setup.get("ghCode")) {
		t.Fatalf("link de instalacao: %s", m.setup.ghLink)
	}
	if v := m.setup.get("ghAppID").input.Value(); v != "5512022" {
		t.Fatalf("App ID no formulario: %q", v)
	}
	// gravou: o Testar (com o formulario vazio de chave) usa o salvo
	info, _ := m.api.LoadConfig(context.Background())
	if info.Config.GitHub.AppID != 5512022 {
		t.Fatalf("App ID na config: %d", info.Config.GitHub.AppID)
	}
	click(t, m, "ghTest")
	waitFor(t, m, "instalado em: trdSystemDev.")
}

// o Tailscale na Seguranca: Instalar e conectar mostra o link de login; o
// Ja autorizei confere; conectado, Fechar o SSH publico (dois apertos)
// espera o Confirmar de uma sessao nova, como o Preparar VPS
func TestSetupTailscale(t *testing.T) {
	m, _ := openSetup(t)
	click(t, m, "setup-sec:Seguranca")
	waitFor(t, m, "Instalar e conectar")
	click(t, m, "tsConnect")
	waitFor(t, m, "https://login.tailscale.com/a/abc123")
	click(t, m, "tsCheck")
	waitFor(t, m, "Ainda nao: autorize no link")

	testVPS.tsConnected = true
	click(t, m, "tsCheck")
	waitFor(t, m, "Conectado na tailnet: srv.tail1234.ts.net.")
	waitFor(t, m, "✓ conectado")
	waitFor(t, m, "A chave da VPS vence em 24/05/2027")
	if m.setup.index("tsCopy") >= 0 {
		t.Fatal("o link continua depois de conectar")
	}

	click(t, m, "sshClose")
	waitFor(t, m, "Aperte de novo pra fechar")
	if testVPS.sshTailnet {
		t.Fatal("fechou no primeiro aperto")
	}
	click(t, m, "sshClose")
	waitFor(t, m, "O SSH fechou pra internet: confirme em")
	waitFor(t, m, "cais@srv.tail1234.ts.net")
	if !testVPS.sshTailnet || m.setup.index("hostConfirm") >= 0 {
		t.Fatalf("fechar: tailnet=%v, a sessao antiga confirma=%v", testVPS.sshTailnet, m.setup.index("hostConfirm") >= 0)
	}
	// o painel inteiro: o Preparar VPS fica abaixo da rolagem
	if all := m.setup.viewSecurity(120); !strings.Contains(all, "Esperando a confirmacao do SSH pela tailnet") {
		t.Errorf("o Preparar VPS nao aponta pro Tailscale:\n%s", all)
	}

	// a sessao nova (pela tailnet) confirma
	m.setup.started = time.Now()
	m.setup.setState(m.state)
	click(t, m, "hostConfirm")
	waitFor(t, m, "SSH confirmado: so pela tailnet")
}

// a linha do tempo do Preparar VPS: feitos com ✓, o rodando com o tempo, a
// fase e o andamento, os que faltam com ○
func TestSetupPrepararLinhaDoTempo(t *testing.T) {
	m, _ := openSetup(t)
	m.setup.hard = core.Hardening{Running: true, Steps: []host.Step{
		{ID: "packages", Desc: "Atualizar o sistema", Status: host.StepChanged, Detail: "146 pacotes atualizados"},
		{ID: "updates", Desc: "Atualizacoes de seguranca automaticas", Status: host.StepOK},
		{ID: "docker-logs", Desc: "Limite nos logs", Status: host.StepRunning, Started: time.Now().Add(-75 * time.Second),
			Detail: "atualizando 146 pacotes", Progress: "37 de 146 instalados"},
		{ID: "ssh", Desc: "SSH sem root e sem senha", Status: host.StepPending},
	}}
	got := ansi.Strip(strings.Join(m.setup.viewSteps(120), "\n"))
	for _, want := range []string{"✓ Atualizar o sistema", "146 pacotes atualizados", "✓ Atualizacoes de seguranca automaticas  ja estava",
		"Limite nos logs  1:15", "atualizando 146 pacotes · 37 de 146 instalados", "○ SSH sem root e sem senha"} {
		if !strings.Contains(got, want) {
			t.Errorf("falta %q:\n%s", want, got)
		}
	}
}

// os Acessos: uma linha por chave com o que ela pode; a chave colada abre os
// checks (TUI e admin, com os campos dele), o Editar os traz marcados, e
// tirar pede dois apertos
func TestSetupAcessos(t *testing.T) {
	m, _ := openSetup(t)
	click(t, m, "setup-sec:Acessos")
	waitFor(t, m, "patrick@note")
	s := screen(m)
	if !strings.Contains(s, "✓ TUI") || !strings.Contains(s, "✓ admin deploy") || strings.Contains(s, "[ ] Admin") || strings.Contains(s, "Salvar") {
		t.Errorf("lista, ou checks sem chave:\n%s", s)
	}
	paste := func(v string) {
		t.Helper()
		m.setup.acc.key.SetValue("")
		click(t, m, "accKey")
		m.Update(tea.PasteMsg{Content: v})
	}

	// chave privada nao abre os checks
	paste("-----BEGIN OPENSSH PRIVATE KEY-----")
	waitFor(t, m, "isso e a chave PRIVADA")
	if strings.Contains(screen(m), "Salvar") {
		t.Error("checks com a chave invalida")
	}

	// chave nova: a TUI ja marcada, sem os campos do admin
	const joao = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBk4wXnWdS7nV8jYqE3cT2oK9pL5mR1hU6aZ0xF4gQ7e joao@pc"
	paste(joao)
	waitFor(t, m, "Chave nova: joao@pc")
	if s := screen(m); !strings.Contains(s, "[x] TUI") || !strings.Contains(s, "[ ] Admin") || strings.Contains(s, "Senha do sudo") {
		t.Fatalf("checks da chave nova:\n%s", s)
	}
	click(t, m, "accTUI")
	click(t, m, "accSave")
	waitFor(t, m, "Marque a TUI, o Admin ou os dois")
	click(t, m, "accTUI")
	click(t, m, "accSave")
	waitFor(t, m, "acesso dado")
	waitFor(t, m, "✗ admin")
	if len(testVPS.added) != 1 || testVPS.added[0].Admin != "" || m.setup.acc.key.Value() != "" {
		t.Fatalf("tui: %+v, campo %q", testVPS.added, m.setup.acc.key.Value())
	}

	// editar: os checks que ela tem; marcar o admin abre os campos, com o
	// usuario sugerido, e a senha confere
	_, kj, _ := host.ParseKey(joao)
	click(t, m, "aked:"+kj.Fingerprint)
	waitFor(t, m, "Acesso de joao@pc")
	click(t, m, "accAdmin")
	waitFor(t, m, "Senha do sudo")
	click(t, m, "accTUI")
	waitFor(t, m, "Todo admin entra tambem na TUI")
	if m.setup.acc.user.Value() != "joao" || !m.setup.acc.tui {
		t.Fatalf("editar: usuario %q, tui %v", m.setup.acc.user.Value(), m.setup.acc.tui)
	}
	m.setup.acc.pass.SetValue("s3nha-forte")
	m.setup.acc.pass2.SetValue("outra")
	click(t, m, "accSave")
	waitFor(t, m, "As senhas nao conferem.")
	m.setup.acc.pass2.SetValue("s3nha-forte")
	click(t, m, "accSave")
	waitFor(t, m, "acesso dado")
	if r := testVPS.added[1]; r.Admin != "joao" || r.Password != "s3nha-forte" || m.setup.acc.pass.Value() != "" {
		t.Fatalf("admin: %+v", r)
	}

	// desmarcar o admin: dois apertos, e a chave fica na TUI
	const maria = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHnD6ePWgnF2tO2Tu7NfQ8cFTaPhrYm2pXkF0hm8iEh3 maria@pc"
	_, km, _ := host.ParseKey(maria)
	paste(maria)
	click(t, m, "accAdmin")
	click(t, m, "accSave")
	waitFor(t, m, "✓ admin maria")
	click(t, m, "aked:"+km.Fingerprint)
	waitFor(t, m, "[x] Admin")
	click(t, m, "accAdmin")
	click(t, m, "accSave")
	waitFor(t, m, "Tirar o admin dessa chave (maria)?")
	if len(testVPS.removed) > 0 {
		t.Fatal("tirou no primeiro aperto")
	}
	click(t, m, "accSave")
	waitFor(t, m, "ficou so na TUI")

	// remover a chave: o primeiro aperto so pergunta
	click(t, m, "akrm:SHA256:patrick")
	waitFor(t, m, "Aperte de novo pra confirmar")
	click(t, m, "akrm:SHA256:patrick")
	waitFor(t, m, "chave tirada")
	if !slices.Equal(testVPS.removed, []string{"so-tui:" + km.Fingerprint, "SHA256:patrick"}) {
		t.Errorf("tirados: %q", testVPS.removed)
	}

	// admin sem chave nenhuma continua a vista, pra tirar a conta
	m.setup.acc.a.Admins = append(m.setup.acc.a.Admins, host.Admin{Name: "antigo"})
	m.setup.rebuild()
	waitFor(t, m, "Usuarios admin sem chave")
	click(t, m, "adrm:antigo")
	click(t, m, "adrm:antigo")
	waitFor(t, m, "admin tirado")
}

func TestSuggestUser(t *testing.T) {
	for in, want := range map[string]string{"maria@pc": "maria", "patrick.n.souza@outlook.com": "patricknsouza", "Francisco@Mac": "francisco",
		"script-deploy": "script-deploy", "root@vps": "", "123@x": "", "": ""} {
		if got := suggestUser(in); got != want {
			t.Errorf("%q: %q, esperava %q", in, got, want)
		}
	}
}

// O Corrigir do Docker so pergunta quando vai reiniciar o Docker (pool de
// redes): so o limite dos logs nao derruba nada e corrige direto.
func TestCorrigirDockerPerguntaAntesDeReiniciar(t *testing.T) {
	p := &setupPage{}
	p.env.Security = []host.Item{{ID: "docker-logs", Detail: "logs sem limite: um container falando muito enche o disco"}}
	if got := p.confirmFixText("fix:docker-logs"); got != "" {
		t.Errorf("so os logs perguntou: %q", got)
	}
	p.env.Security[0].Detail = "pool de redes padrao do Docker: cabem ~31 redes"
	if got := p.confirmFixText("fix:docker-logs"); !strings.Contains(got, "Ele reinicia") {
		t.Errorf("pool sem pergunta: %q", got)
	}
	if got := p.confirmFixText("fix:firewall"); got != "" {
		t.Errorf("firewall perguntou: %q", got)
	}
}
