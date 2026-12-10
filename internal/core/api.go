package core

import (
	"context"
	"time"

	"github.com/trdSystemDev/cais/internal/apps"
	"github.com/trdSystemDev/cais/internal/backup"
	"github.com/trdSystemDev/cais/internal/bootstrap"
	"github.com/trdSystemDev/cais/internal/config"
	"github.com/trdSystemDev/cais/internal/docker"
	"github.com/trdSystemDev/cais/internal/github"
	"github.com/trdSystemDev/cais/internal/host"
)

// API e o contrato que toda interface usa pra falar com o nucleo. *Core
// implementa direto (mesmo processo); rpc.Client implementa via socket do
// daemon. A interface nao sabe -- e nao deve saber -- qual das duas tem.
//
// Toda acao nova do core entra aqui, no rpc (servidor e cliente) e, quando
// existir, no MCP.
type API interface {
	// Snapshot devolve a foto atual do estado.
	Snapshot(ctx context.Context) (State, error)

	// Subscribe entrega o estado atual e depois cada mudanca (sempre a mais
	// recente). O canal fecha quando a funcao devolvida e chamada ou quando
	// a conexao com o daemon cai.
	Subscribe(ctx context.Context) (<-chan State, func(), error)

	// CheckEnvironment checa Docker e sistema e devolve o resultado.
	CheckEnvironment(ctx context.Context) (Environment, error)
	// SystemStats le o uso da maquina (processador, memoria, disco) e
	// devolve com o historico recente, pros graficos do dashboard.
	SystemStats(ctx context.Context) (SystemStats, error)
	// ContainerStats le o uso (processador e memoria) de cada container
	// rodando, pro dashboard dizer qual app pesa na maquina.
	ContainerStats(ctx context.Context) (ContainerUsage, error)
	// TrafficStats le as requisicoes que passam pelo proxy: a taxa, o
	// historico e por service.
	TrafficStats(ctx context.Context) (Traffic, error)
	// CheckHealth confere a validade dos certificados do proxy e se ha
	// versao nova do cais (com intervalo minimo entre consultas) e publica
	// em State.Health.
	CheckHealth(ctx context.Context) (Health, error)
	// CheckUpdate e o CheckHealth perguntando agora o release mais novo,
	// sem esperar o intervalo (o Verificar do dashboard).
	CheckUpdate(ctx context.Context) (Health, error)
	// CheckStacks pergunta ao docker o estado das stacks base.
	CheckStacks(ctx context.Context) (Infra, error)

	ContainerLogs(ctx context.Context, stack, container string, opt docker.LogsOptions) (string, error)

	// LoadConfig le o config.yaml. Sem arquivo, devolve Exists falso e a
	// config padrao (ponto de partida do Setup).
	LoadConfig(ctx context.Context) (ConfigInfo, error)
	// SaveConfig valida (inclusive as stacks) e grava o config.yaml.
	SaveConfig(ctx context.Context, c config.Config) error
	// SetSecret grava um secret que o usuario informa (ex: a chave do
	// GitHub App). Secrets gerados pelo cais nao podem ser sobrescritos.
	SetSecret(ctx context.Context, name, value string) error

	// HardenHost prepara a VPS (Preparar VPS da TUI, o cais host harden):
	// admin com chave, firewall, fail2ban, atualizacoes, SSH sem root e sem
	// senha. Bloqueia ate terminar; o progresso fica em State.Hardening.
	HardenHost(ctx context.Context, req HardenRequest) error
	// UpdateCais atualiza o cais pro release version (vazio: o mais novo)
	// pelo install.sh; volta quando comeca e o daemon reinicia no fim.
	UpdateCais(ctx context.Context, version string) (UpdateResult, error)
	// FixHostItem corrige so um item da checagem de seguranca (os Fixable).
	FixHostItem(ctx context.Context, id string) (string, error)
	// HostAccess le quem entra pelo SSH (as chaves e os admins).
	HostAccess(ctx context.Context) (host.Access, error)
	// AddAccess da acesso a uma chave: so a TUI (ssh cais@vps) ou como
	// admin (usuario proprio com sudo, criado se faltar).
	AddAccess(ctx context.Context, req host.AccessRequest) (string, error)
	// RemoveAccess tira uma chave de todo lugar ou um admin (sai do sudo e
	// a conta expira); recusa se ninguem ficar com chave pra administrar.
	RemoveAccess(ctx context.Context, req RemoveAccessRequest) (string, error)
	// ScheduleReboot agenda o reinicio da VPS pra proxima vez do horario
	// (HH:MM); vazio desfaz o agendamento.
	ScheduleReboot(ctx context.Context, at string) error
	// SetAutoReboot troca o horario (HH:MM; vazio desliga) em que a VPS
	// reinicia sozinha quando uma atualizacao pede.
	SetAutoReboot(ctx context.Context, at string) error
	// ConnectTailscale instala o Tailscale se faltar e devolve o link de
	// login (ou o status, ja conectado).
	ConnectTailscale(ctx context.Context) (host.Tailscale, error)
	// CloseSSHPublic fecha o SSH pra internet (so pela tailnet); volta
	// sozinho sem o ConfirmHost de uma sessao nova.
	CloseSSHPublic(ctx context.Context) error
	// ConfirmHost mantem o SSH do Preparar VPS; since e o inicio da sessao
	// que confirma (tem que ser depois da mudanca).
	ConfirmHost(ctx context.Context, since time.Time) error

	// TestNotify manda agora um e-mail de teste pros destinatarios dos
	// avisos (config notify, chave no secret brevo_api_key).
	TestNotify(ctx context.Context) error
	// TestGitHub confere o GitHub App (o GitHub aceita o App ID com a
	// chave) e diz em que contas ele esta instalado. appID 0 e key vazia
	// usam o que esta salvo.
	TestGitHub(ctx context.Context, appID int64, key string) (github.Check, error)
	// GitHubConnectLink e o link que cria o GitHub App do cais pelo
	// manifest (org vazia: na conta de quem abre).
	GitHubConnectLink(ctx context.Context, org string) (string, error)
	// ConnectGitHub troca o codigo da volta do GitHub pelo App ID e a chave
	// e grava os dois.
	ConnectGitHub(ctx context.Context, code string) (GitHubConnected, error)

	// PlanSetup diz como a config salva fica nos servicos ligados (o que
	// mudaria ao aplicar), sem mudar nada.
	PlanSetup(ctx context.Context) (bootstrap.Plan, error)
	// SetService liga ou desliga um servico (proxy, postgres, mysql,
	// garage) e aplica na hora; ligar o que ja esta ligado aplica a config
	// salva nele. O progresso vai pra State.Setup. Salvar a config nunca
	// sobe nada: so isto.
	SetService(ctx context.Context, name string, on bool) (Setup, error)
	// ControlService inicia (start), para (stop) ou reinicia (restart) os
	// containers de um servico ligado, sem mexer na config: parado, ele
	// continua ligado e volta no Iniciar (ou no proximo Aplicar).
	ControlService(ctx context.Context, name, action string) error

	// CheckApps le os apps e os containers deles e publica em State.Apps.
	CheckApps(ctx context.Context) (Apps, error)
	// CreateApp cria o app (repositorio, branch, compose); o codigo so vem
	// no deploy.
	CreateApp(ctx context.Context, a apps.App) (apps.App, error)
	// UpdateApp troca repositorio, branch, compose, a producao (quando o app
	// e homologacao) e o deploy automatico; o codigo novo vale no proximo
	// deploy.
	UpdateApp(ctx context.Context, a apps.App) error
	// DeployApp baixa o commit de ref (vazio = o mais novo da branch), faz
	// o build com a versao antiga no ar e sobe; se falhar, a anterior volta.
	DeployApp(ctx context.Context, name, ref string) (apps.DeployResult, error)
	// CheckPromotion diz se o commit no ar na homologacao pode ir pra
	// producao, e por que nao quando nao pode. Nao muda nada.
	CheckPromotion(ctx context.Context, from string) (apps.Promotion, error)
	// PromoteApp sobe na producao o commit validado na homologacao, pelo
	// deploy normal. Voltar a producao pra um commit mais velho so com
	// confirm.
	PromoteApp(ctx context.Context, from string, confirm bool) (apps.DeployResult, error)
	// RollbackApp volta o app pra um deploy anterior do historico que deu
	// certo (commit vazio: o anterior ao no ar), com as imagens guardadas
	// quando existem; o deploy automatico espera um commit novo.
	RollbackApp(ctx context.Context, name, commit string) (apps.DeployResult, error)
	// RestartApp reinicia um service do app (ou todos, com service vazio).
	RestartApp(ctx context.Context, name, service string) error
	// StopApp para o app sem apagar nada.
	StopApp(ctx context.Context, name string) error
	// DeleteApp remove o app (containers, imagens, codigo e variaveis). Com
	// volumes, apaga tambem os dados dos volumes. O database
	// da infra fica (aba Infra).
	DeleteApp(ctx context.Context, name string, volumes bool) error
	// AppLogs le as ultimas linhas de um container do app.
	AppLogs(ctx context.Context, name, container string, opt docker.LogsOptions) (string, error)
	// AppEnv le as variaveis do app (o cais run injeta no processo dele).
	AppEnv(ctx context.Context, name string) (map[string]string, error)
	// SetAppEnv troca as variaveis do app; valem no proximo deploy.
	SetAppEnv(ctx context.Context, name string, env map[string]string) error
	// AppGuide e o texto de ajuda pra escrever o compose de producao do app
	// (labels do Traefik, redes e as variaveis pelo cais run).
	AppGuide(ctx context.Context, name string) (string, error)

	// CreateDatabase cria um database e um usuario com senha nova no
	// Postgres ou MySQL da infra e devolve a credencial.
	CreateDatabase(ctx context.Context, req DatabaseRequest) (DatabaseInfo, error)
	// Databases lista os databases criados pelo cais, com os apps que usam
	// cada um e o espaco ocupado.
	Databases(ctx context.Context) ([]DatabaseInfo, error)
	// DatabaseCredentials e o usuario, a senha e o tunel SSH de um database
	// criado pelo cais, pra uma pessoa conectar (fora do MCP).
	DatabaseCredentials(ctx context.Context, engine, name string) (DatabaseCredentials, error)
	// QueryDatabase roda uma instrucao SQL de dados (SELECT; com Write,
	// INSERT, UPDATE ou DELETE) num database do cais, como o usuario do app.
	// Estrutura e varias instrucoes juntas sao recusadas.
	QueryDatabase(ctx context.Context, req QueryRequest) (QueryResult, error)
	// LinkAppDatabase liga o app a um database da infra: o deploy entrega as
	// variaveis <ENGINE>_<NOME>_USER, _PASS e _URL.
	LinkAppDatabase(ctx context.Context, app, engine, name string) error
	// UnlinkAppDatabase desliga o app do database (o database e os dados ficam).
	UnlinkAppDatabase(ctx context.Context, app, engine, name string) error
	// DeleteDatabase apaga o database, o usuario e a senha guardada; recusa
	// se algum app ainda usa o database.
	DeleteDatabase(ctx context.Context, engine, name string) error
	// CreateBucket cria um bucket no Garage e uma chave so dele; com
	// req.Source, copia pra ele os arquivos de um bucket de outro S3.
	CreateBucket(ctx context.Context, req BucketRequest) (BucketInfo, error)
	// ImportBucket copia pra um bucket do cais os arquivos de um bucket de
	// outro S3 (os que ja estao ficam; o de mesmo nome e trocado).
	ImportBucket(ctx context.Context, req BucketImportRequest) (BucketImport, error)
	// ExportBucket copia os arquivos de um bucket do cais pra um bucket de
	// outro S3 (no destino nada e apagado; o de mesmo nome e trocado).
	ExportBucket(ctx context.Context, req BucketExportRequest) (BucketExport, error)
	// BucketObjects lista uma pasta de um bucket do cais ou de outro S3.
	BucketObjects(ctx context.Context, req BucketObjectsRequest) (BucketObjects, error)
	// ReadBucketObject le o comeco de um arquivo de um bucket do cais ou de
	// outro S3 (o conteudo so se for texto).
	ReadBucketObject(ctx context.Context, req BucketReadRequest) (BucketObject, error)
	// DeleteBucket apaga o bucket (vazio) e a chave dele; recusa se algum
	// app ainda usa o bucket.
	DeleteBucket(ctx context.Context, name string) error
	// Buckets lista os buckets criados pelo cais, com os apps que usam
	// cada um e o espaco ocupado.
	Buckets(ctx context.Context) ([]BucketInfo, error)
	// NginxSites lista os dominios do cais e como cada um esta no nginx da
	// VPS (migracao com o proxy do cais atras dele).
	NginxSites(ctx context.Context) (NginxSites, error)
	// PublishNginx poe um dominio do cais no nginx, repassando pro Traefik
	// (site, certificado do nginx e reload; volta o anterior se falha).
	PublishNginx(ctx context.Context, domain string) (NginxPublish, error)
	// LinkAppBucket liga o app a um bucket: o deploy entrega as variaveis
	// S3_<BUCKET>_ACCESS_KEY, _SECRET_KEY e _ENDPOINT.
	LinkAppBucket(ctx context.Context, app, bucket string) error
	// UnlinkAppBucket desliga o app do bucket (o bucket e os arquivos ficam).
	UnlinkAppBucket(ctx context.Context, app, bucket string) error

	// RefreshBackup le a config do backup e publica em State.Backup.
	RefreshBackup(ctx context.Context) (BackupStatus, error)
	// SetBackupProvider troca o destino dos backups: google (Google Drive)
	// ou onedrive (OneDrive pessoal). O login de cada um fica guardado.
	SetBackupProvider(ctx context.Context, provider string) error
	// StartDriveLogin comeca o login no destino atual: o codigo pra digitar
	// (google.com/device ou microsoft.com/link) aparece em
	// State.Backup.Login, e o resultado tambem chega pelo estado.
	StartDriveLogin(ctx context.Context) (DriveLogin, error)
	// CancelDriveLogin desiste do login pendente.
	CancelDriveLogin(ctx context.Context) error
	// DisconnectDrive esquece o login no destino atual (os backups ficam
	// la).
	DisconnectDrive(ctx context.Context) error
	// NewBackupKey gera o par de chaves do backup, grava a publica e
	// devolve a privada, que nao fica na VPS.
	NewBackupKey(ctx context.Context) (string, error)
	// SetBackupSchedule troca o horario diario (HH:MM, vazio desliga o
	// automatico) e a retencao em dias.
	SetBackupSchedule(ctx context.Context, at string, days int) error
	// RunBackup faz um backup agora (bancos e estado, criptografado, pro
	// destino) e aplica a retencao.
	RunBackup(ctx context.Context) (BackupRun, error)
	// BackupFiles lista os backups no destino, do mais novo pro mais velho.
	BackupFiles(ctx context.Context) ([]backup.File, error)
	// BackupVolumes lista os volumes dos apps e o Garage, com o tamanho e
	// se entram no backup.
	BackupVolumes(ctx context.Context) ([]BackupVolume, error)
	// SetBackupVolume poe ou tira um volume do backup.
	SetBackupVolume(ctx context.Context, name string, on bool) error
	// RecoverBackup monta numa VPS nova tudo o que um backup tem; sem File,
	// lista os backups da conta.
	RecoverBackup(ctx context.Context, req RecoverRequest) (RecoverResult, error)
	// RestoreBackup devolve databases e volumes ao estado de um backup do destino (o
	// database atual e apagado); sem Databases so lista o que o backup tem.
	RestoreBackup(ctx context.Context, req RestoreRequest) (RestoreResult, error)
}

// ConfigInfo e o config.yaml atual.
type ConfigInfo struct {
	Exists bool          `json:"exists"`
	Path   string        `json:"path"`
	Config config.Config `json:"config"`
}

var _ API = (*Core)(nil)
