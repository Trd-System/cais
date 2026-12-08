package core

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"github.com/trdSystemDev/cais/internal/apps"
	"github.com/trdSystemDev/cais/internal/backup"
	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/docker"
	"github.com/trdSystemDev/cais/internal/github"
	"github.com/trdSystemDev/cais/internal/host"
	"github.com/trdSystemDev/cais/internal/inflight"
	"github.com/trdSystemDev/cais/internal/nginx"
	"github.com/trdSystemDev/cais/internal/notify"
	"github.com/trdSystemDev/cais/internal/sysstat"
)

// Deps sao as dependencias externas do Core. Campos vazios recebem a
// implementacao real; os testes trocam por fakes.
type Deps struct {
	CheckDocker func(context.Context) docker.Status
	// Seguranca da VPS (padrao: o pacote host na propria maquina): a
	// checagem, o Preparar VPS, a correcao de um item, a confirmacao do SSH
	// (cancela a volta automatica) e se a config do SSH esta no lugar.
	CheckHost   func(context.Context) []host.Item
	HardenHost  func(context.Context, host.Options, func(host.Step)) (host.Result, error)
	FixHost     func(ctx context.Context, id string) (string, error)
	ConfirmSSH  func(context.Context) (bool, error)
	SSHHardened func() bool
	// Tailscale: o status, conectar (instala e devolve o link de login),
	// fechar o SSH pra internet e se ele ja so entra pela tailnet
	TailscaleStatus  func(context.Context) host.Tailscale
	ConnectTailscale func(context.Context) (host.Tailscale, error)
	CloseSSH         func(context.Context) (host.Result, error)
	SSHTailnetOnly   func() bool
	// Reinicio da VPS: o pendente e o agendado, agendar (no lugar do que
	// houver), desfazer e o horario automatico (vazio desliga)
	// Acessos por SSH: quem entra, dar acesso a uma chave, tirar uma chave
	// de todo lugar e tirar um admin
	ListAccess       func(context.Context) (host.Access, error)
	AddAccess        func(context.Context, host.AccessRequest) (string, error)
	RemoveKey        func(ctx context.Context, fingerprint string) (string, error)
	RevokeAdmin      func(ctx context.Context, fingerprint string) (string, error)
	RemoveAdmin      func(ctx context.Context, user string) (string, error)
	RebootStatus     func(context.Context) host.Reboot
	ScheduleReboot   func(context.Context, time.Time) error
	CancelReboot     func(context.Context) error
	EnsureAutoReboot func(ctx context.Context, clock string, now time.Time) error
	// RollbackDelay e em quanto o SSH volta sozinho sem a confirmacao
	// (padrao host.RollbackDelay, o mesmo do timer do systemd).
	RollbackDelay time.Duration
	Now           func() time.Time

	// Caminhos no disco (padrao: internal/config/paths.go).
	ConfigPath string
	SecretsDir string
	StackDir   func(name string) string

	// Comandos do docker usados pelo Setup.
	ComposeUp   func(ctx context.Context, file string, recreate bool) error
	ComposeDown func(ctx context.Context, file string) error
	// Parar e Reiniciar um servico ligado (Iniciar e o ComposeUp).
	ComposeStop    func(ctx context.Context, file string) error
	ComposeRestart func(ctx context.Context, file string) error
	ContainerLogs  func(context.Context, string, docker.LogsOptions) (string, error)
	ComposePS      func(ctx context.Context, file string) ([]docker.Container, error)
	// Backup: pastas do estado (o que entra no backup e onde ficam os
	// temporarios), o OAuth do Google e o Drive, o login da Microsoft e o
	// Graph do OneDrive (trocados nos testes) e o exec com stdin/stdout
	// ligados (dump e restore).
	DataDir           string
	BackupsDir        string
	GoogleEndpoint    oauth2.Endpoint
	DriveAPI          string
	DriveUpload       string
	MicrosoftEndpoint oauth2.Endpoint
	GraphAPI          string
	ExecStream        func(ctx context.Context, container string, stdin io.Reader, stdout io.Writer, args ...string) error
	// RunContainer roda um container de uma vez com stdin/stdout ligados
	// (a copia de um bucket), e ContainerNetworks diz as redes de um
	// container (false: nao existe). Padrao: docker.RunStream e
	// docker.ContainerNetworks.
	RunContainer      func(ctx context.Context, opts docker.RunOptions, stdin io.Reader, stdout io.Writer, args ...string) error
	ContainerNetworks func(ctx context.Context, name string) ([]string, bool)
	// Volumes e o docker do backup dos volumes (padrao: docker.CLI).
	Volumes VolumeDocker
	// PruneBuildCache e a limpeza diaria do cache de build.
	PruneBuildCache func(ctx context.Context) error
	// NginxPaths, RunHost e ProbeHTTPS sao o nginx da VPS (cais nginx
	// publish): as pastas do nginx e do certbot, um programa do host
	// (nginx, systemctl, certbot) e o codigo HTTP do dominio pelo nginx
	// (127.0.0.1:443 com o nome no TLS). Padrao: /etc/nginx e
	// /etc/letsencrypt, exec e um GET de verdade.
	NginxPaths nginx.Paths
	RunHost    nginx.Runner
	ProbeHTTPS func(ctx context.Context, domain string) (int, error)

	// BrevoURL troca a API de e-mail da Brevo (testes); vazio e a Brevo.
	BrevoURL string
	// Hostname e o nome da maquina, que identifica a VPS (backups,
	// avisos). Padrao: os.Hostname.
	Hostname func() (string, error)

	// GitHubURL troca a API do GitHub (testes); vazio e o GitHub.
	GitHubURL string

	// Apps: pasta dos apps, de onde vem o codigo (padrao: o GitHub App) e
	// as operacoes de projeto compose deles.
	AppsDir string
	// CaisBin e o binario do cais que o compose dos apps monta pro cais
	// run (padrao: o executavel deste processo).
	CaisBin   string
	AppSource apps.Source
	AppDocker apps.Docker
	// AppSettle e quanto o deploy observa os containers depois do up
	// (padrao 15s; negativo nao observa).
	AppSettle time.Duration
	// DeployTimeout e o limite de um deploy (padrao 30min; negativo nao
	// limita): build ou download travado prenderia o app pra sempre.
	DeployTimeout time.Duration
	Exec          func(ctx context.Context, container string, args ...string) (string, error)
	// StartTerminal roda args (vazio: o shell) num container, num pty, e
	// devolve o mestre (padrao: docker.StartTerminal).
	StartTerminal func(container, term string, rows, cols uint16, args ...string) (*os.File, error)
	// ExecInput e o Exec com stdin: SQL com senha nunca vai na linha de comando.
	ExecInput func(ctx context.Context, container string, input []byte, args ...string) (string, error)
	// ReadSystem le o uso da maquina (padrao: /proc e os discos da raiz,
	// do cais e do docker).
	ReadSystem func() (sysstat.Sample, error)
	// TraefikMetrics le os contadores do proxy (padrao: docker exec no
	// Traefik, formato do Prometheus).
	TraefikMetrics func(ctx context.Context) (string, error)
	// DockerStats le o uso de cada container rodando (padrao: docker stats).
	DockerStats func(ctx context.Context) ([]docker.ContainerStats, error)
	// Version e a versao do cais rodando (comparada com o release mais
	// novo); LatestRelease pergunta a tag dele (padrao: o GitHub).
	Version       string
	LatestRelease func(ctx context.Context) (string, error)
	// SelfUpdate comeca a atualizacao pro release version e volta sem
	// esperar (padrao: o install.sh da tag numa unidade do systemd), baixando
	// o binario numa pasta dentro de downloadDir.
	SelfUpdate func(ctx context.Context, version, downloadDir string) error
	// ProbeUpdate le o andamento da atualizacao comecada em since (padrao:
	// o journal e o estado da unidade cais-update e o arquivo baixando);
	// ReleaseSize, o tamanho do binario do release (0: nao sabe).
	ProbeUpdate func(ctx context.Context, since time.Time, downloadDir string) UpdateProbe
	ReleaseSize func(ctx context.Context, version string) int64
	// UpdateTick e de quanto em quanto tempo o andamento e lido (padrao 1s).
	UpdateTick time.Duration
	// Logger e o log do daemon (padrao: slog.Default(), que o main configura).
	Logger *slog.Logger
}

// DefaultDeployTimeout e o limite padrao de um deploy. Junto com a volta da
// versao anterior (apps.RollbackTimeout) cabe no TimeoutStopSec da unidade
// do systemd, que espera os deploys em andamento.
const DefaultDeployTimeout = 30 * time.Minute

// Core guarda o estado e executa as acoes. E seguro pra uso concorrente:
// a TUI e o MCP podem chamar acoes ao mesmo tempo.
type Core struct {
	deps Deps

	// infra serializa as acoes que mexem na VPS (Setup, bancos): uma
	// segunda chamada falha na hora em vez de esperar.
	infra sync.Mutex

	mu          sync.Mutex
	state       State
	subs        map[int]chan State
	nextSub     int
	checks      int // checagens de ambiente em andamento
	infraChecks int // checagens das stacks em andamento
	appChecks   int // checagens dos apps em andamento

	// appLocks tem uma trava por app: dois deploys do mesmo app nunca rodam
	// juntos, mas apps diferentes sim.
	appLocks sync.Map // nome -> *sync.Mutex
	// appsCheck serializa o CheckApps: duas checagens juntas (fim de dois
	// deploys) publicariam fora de ordem e a mais velha apagaria a nova
	appsCheck sync.Mutex
	// nginxMu: uma troca de site no nginx por vez (o reload e da VPS toda)
	nginxMu sync.Mutex
	// nginxWait e a espera entre o reload do nginx e o teste do dominio
	nginxWait time.Duration
	// autoErrs e o ultimo erro da consulta do deploy automatico por app
	// (pra registrar no log so quando muda); protegido por mu
	autoErrs map[string]string
	// gh guarda as sessoes do GitHub App por repositorio e o limite da API
	gh github.Sessions

	backup backupRuntime

	sys        systemRuntime
	containers containersRuntime
	traffic    trafficRuntime
	health     healthRuntime

	// builds e a fila global de build: um build por vez na VPS
	builds *apps.BuildQueue

	// work e o trabalho que o daemon dispara sozinho (deploy automatico,
	// backup, recuperacao): o Close espera ele terminar
	work inflight.Group
}

// vpsName e o nome que identifica a VPS nos backups e nos avisos: o
// hostname da maquina.
func (c *Core) vpsName() string {
	if h, err := c.deps.Hostname(); err == nil && h != "" {
		return strings.ToLower(h)
	}
	return "vps"
}

// Close desliga o trabalho de fundo: nada novo comeca, e espera o deploy
// automatico, o backup e a recuperacao em andamento terminarem. Cortar um
// deploy no meio deixaria o app metade numa versao, metade na outra.
func (c *Core) Close() {
	if n := c.work.Count(); n > 0 {
		c.deps.Logger.Info("desligando: esperando as acoes em andamento terminarem", "acao", "desligamento", "em_andamento", n)
	}
	c.work.Close()
}

// New cria o Core. Nenhuma acao roda aqui: quem decide quando checar o
// ambiente e a interface (ou o cliente MCP).
func New(d Deps) *Core {
	if d.CheckDocker == nil {
		d.CheckDocker = docker.Check
	}
	if d.CheckHost == nil {
		d.CheckHost = func(ctx context.Context) []host.Item { return host.Check(ctx, host.Local()) }
	}
	if d.HardenHost == nil {
		d.HardenHost = func(ctx context.Context, o host.Options, p func(host.Step)) (host.Result, error) {
			return host.Harden(ctx, host.Local(), o, p)
		}
	}
	if d.FixHost == nil {
		d.FixHost = func(ctx context.Context, id string) (string, error) { return host.Fix(ctx, host.Local(), id) }
	}
	if d.ConfirmSSH == nil {
		d.ConfirmSSH = func(ctx context.Context) (bool, error) { return host.Confirm(ctx, host.Local()) }
	}
	if d.SSHHardened == nil {
		d.SSHHardened = func() bool { return host.SSHHardened(host.Local()) }
	}
	if d.TailscaleStatus == nil {
		d.TailscaleStatus = func(ctx context.Context) host.Tailscale { return host.TailscaleStatus(ctx, host.Local()) }
	}
	if d.ConnectTailscale == nil {
		d.ConnectTailscale = func(ctx context.Context) (host.Tailscale, error) { return host.ConnectTailscale(ctx, host.Local()) }
	}
	if d.CloseSSH == nil {
		d.CloseSSH = func(ctx context.Context) (host.Result, error) { return host.CloseSSH(ctx, host.Local()) }
	}
	if d.SSHTailnetOnly == nil {
		d.SSHTailnetOnly = func() bool { return host.SSHTailnetOnly(context.Background(), host.Local()) }
	}
	if d.ListAccess == nil {
		d.ListAccess = func(ctx context.Context) (host.Access, error) { return host.ListAccess(ctx, host.Local()) }
	}
	if d.AddAccess == nil {
		d.AddAccess = func(ctx context.Context, r host.AccessRequest) (string, error) {
			return host.AddAccess(ctx, host.Local(), r)
		}
	}
	if d.RevokeAdmin == nil {
		d.RevokeAdmin = func(ctx context.Context, fp string) (string, error) { return host.RevokeAdmin(ctx, host.Local(), fp) }
	}
	if d.RemoveKey == nil {
		d.RemoveKey = func(ctx context.Context, fp string) (string, error) { return host.RemoveKey(ctx, host.Local(), fp) }
	}
	if d.RemoveAdmin == nil {
		d.RemoveAdmin = func(ctx context.Context, u string) (string, error) { return host.RemoveAdmin(ctx, host.Local(), u) }
	}
	if d.RebootStatus == nil {
		d.RebootStatus = func(ctx context.Context) host.Reboot { return host.RebootStatus(ctx, host.Local()) }
	}
	if d.ScheduleReboot == nil {
		d.ScheduleReboot = func(ctx context.Context, at time.Time) error {
			return host.ScheduleReboot(ctx, host.Local(), at, false)
		}
	}
	if d.CancelReboot == nil {
		d.CancelReboot = func(ctx context.Context) error { return host.CancelReboot(ctx, host.Local()) }
	}
	if d.EnsureAutoReboot == nil {
		d.EnsureAutoReboot = func(ctx context.Context, clock string, now time.Time) error {
			_, err := host.EnsureAutoReboot(ctx, host.Local(), clock, now)
			return err
		}
	}
	if d.RollbackDelay == 0 {
		d.RollbackDelay = host.RollbackDelay
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.ConfigPath == "" {
		d.ConfigPath = config.ConfigFile()
	}
	if d.SecretsDir == "" {
		d.SecretsDir = config.SecretsDir()
	}
	if d.StackDir == nil {
		d.StackDir = config.StackDir
	}
	if d.ComposeUp == nil {
		d.ComposeUp = docker.ComposeUp
	}
	if d.ComposeDown == nil {
		d.ComposeDown = docker.ComposeDown
	}
	if d.ComposeStop == nil {
		d.ComposeStop = docker.ComposeStop
	}
	if d.ComposeRestart == nil {
		d.ComposeRestart = docker.ComposeRestart
	}
	if d.ContainerLogs == nil {
		d.ContainerLogs = docker.ContainerLogs
	}
	if d.ComposePS == nil {
		d.ComposePS = docker.ComposePS
	}
	if d.DataDir == "" {
		d.DataDir = config.DataDir()
	}
	if d.BackupsDir == "" {
		d.BackupsDir = config.BackupsDir()
	}
	if d.GoogleEndpoint.TokenURL == "" {
		d.GoogleEndpoint = backup.GoogleEndpoint
	}
	if d.MicrosoftEndpoint.TokenURL == "" {
		d.MicrosoftEndpoint = backup.MicrosoftEndpoint
	}
	if d.ExecStream == nil {
		d.ExecStream = docker.ExecStream
	}
	if d.RunContainer == nil {
		d.RunContainer = docker.RunStream
	}
	if d.ContainerNetworks == nil {
		d.ContainerNetworks = docker.ContainerNetworks
	}
	if d.Volumes == nil {
		d.Volumes = docker.CLI{}
	}
	if d.PruneBuildCache == nil {
		d.PruneBuildCache = docker.PruneBuildCache
	}
	if d.NginxPaths.Nginx == "" {
		d.NginxPaths = nginx.DefaultPaths
	}
	if d.RunHost == nil {
		d.RunHost = runHost
	}
	if d.ProbeHTTPS == nil {
		d.ProbeHTTPS = probeHTTPS
	}
	if d.Hostname == nil {
		d.Hostname = os.Hostname
	}
	if d.BrevoURL == "" {
		d.BrevoURL = notify.BrevoAPI
	}
	if d.AppsDir == "" {
		d.AppsDir = filepath.Join(config.DataDir(), "apps")
	}
	if d.CaisBin == "" {
		d.CaisBin = caisBin()
	}
	if d.AppSettle == 0 {
		d.AppSettle = 15 * time.Second
	}
	if d.DeployTimeout == 0 {
		d.DeployTimeout = DefaultDeployTimeout
	}
	if d.AppDocker == nil {
		d.AppDocker = docker.CLI{}
	}
	if d.Exec == nil {
		d.Exec = docker.Exec
	}
	if d.StartTerminal == nil {
		d.StartTerminal = docker.StartTerminal
	}
	if d.ExecInput == nil {
		d.ExecInput = docker.ExecInput
	}
	if d.TraefikMetrics == nil {
		d.TraefikMetrics = docker.TraefikMetrics
	}
	if d.DockerStats == nil {
		d.DockerStats = docker.Stats
	}
	if d.LatestRelease == nil {
		d.LatestRelease = latestRelease
	}
	if d.SelfUpdate == nil {
		d.SelfUpdate = selfUpdate
	}
	if d.ProbeUpdate == nil {
		d.ProbeUpdate = probeUpdate
	}
	if d.ReleaseSize == nil {
		d.ReleaseSize = releaseSize
	}
	if d.UpdateTick <= 0 {
		d.UpdateTick = time.Second
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.ReadSystem == nil {
		dataDir := d.DataDir
		d.ReadSystem = func() (sysstat.Sample, error) {
			return sysstat.Read("/proc", "/", dataDir, "/var/lib/docker")
		}
	}
	c := &Core{deps: d, subs: map[int]chan State{}, builds: apps.NewBuildQueue(1), nginxWait: 3 * time.Second}
	c.builds.Waiting = c.setBuildQueued
	return c
}

// caisBin e o caminho do executavel deste processo: o binario do cais que
// os apps montam pro cais run. Trocado no disco por uma atualizacao, o
// /proc/self/exe diz "(deleted)"; o caminho continua o mesmo.
func caisBin() string {
	p, err := os.Executable()
	if err != nil {
		return "/usr/local/bin/cais"
	}
	return strings.TrimSuffix(p, " (deleted)")
}

// Snapshot devolve a foto atual do estado. Localmente nunca falha; o erro
// existe pelo contrato da API (via socket pode falhar).
func (c *Core) Snapshot(context.Context) (State, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, nil
}

// Subscribe devolve um canal que recebe o estado atual na hora e depois
// cada mudanca. Se o leitor atrasar, fotos intermediarias sao descartadas
// e ele recebe so a mais recente -- interface reativa so precisa do ultimo
// estado, e um leitor lento nunca trava o Core. A funcao devolvida cancela
// a inscricao e fecha o canal; pode ser chamada mais de uma vez.
func (c *Core) Subscribe(context.Context) (<-chan State, func(), error) {
	ch := make(chan State, 1)

	c.mu.Lock()
	id := c.nextSub
	c.nextSub++
	c.subs[id] = ch
	ch <- c.state
	c.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			c.mu.Lock()
			delete(c.subs, id)
			close(ch)
			c.mu.Unlock()
		})
	}, nil
}

// update aplica fn no estado, publica a nova foto pra todos os inscritos e
// a devolve. fn roda com o lock, entao tambem pode mexer em campos internos
// do Core (ex: contadores) de forma atomica com o estado.
func (c *Core) update(fn func(*State)) State {
	c.mu.Lock()
	defer c.mu.Unlock()

	fn(&c.state)
	c.state.Version++
	s := c.state

	for _, ch := range c.subs {
		// so o Core envia nesses canais, e sempre com o lock: depois de
		// esvaziar, o envio seguinte nunca bloqueia
		select {
		case <-ch:
		default:
		}
		ch <- s
	}
	return s
}
