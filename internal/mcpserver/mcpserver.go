// Package mcpserver expoe o cais como servidor MCP: cada ferramenta chama
// uma acao da core.API (as mesmas da TUI e do CLI, com as mesmas regras).
//
// O Setup da VPS e o que apaga de uma vez nao entram aqui: excluir app,
// banco ou bucket, ligar ou desligar servico e a config da VPS ficam so com
// o humano, pela TUI ou pelo CLI. Dentro de um database, a IA le e muda
// dados (database_query, database_execute), sem mexer na estrutura: o
// backup diario cobre um erro. Nos buckets, le os arquivos (bucket_objects,
// bucket_read), traz os de outro S3 (bucket_create com source,
// bucket_import) e leva pra outro S3 (bucket_export), sem apagar nenhum.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/trdSystemDev/cais/internal/apps"
	"github.com/trdSystemDev/cais/internal/core"
	"github.com/trdSystemDev/cais/internal/host"
)

const instructions = `cais administra uma VPS com Docker: proxy (Traefik), bancos Postgres/MySQL
compartilhados, storage S3 (Garage) e os apps. Cada app e um repositorio do
GitHub com o compose de producao pronto; o cais baixa um commit, faz o build
com a versao antiga no ar e sobe. Se o up falhar, a versao anterior volta.

Fluxo de um app novo:
1. app_create (nome, repositorio, branch, arquivo de compose).
2. app_guide: o modelo de compose de producao (labels do Traefik, redes e o
   entrypoint com o cais run, que injeta as variaveis no processo do app).
   O compose mora no repositorio do app: escreva la e faca push.
3. Banco/bucket se precisar: database_create ou bucket_create e depois
   app_link_database ou app_link_bucket (o app recebe a credencial como
   variaveis, ex: POSTGRES_<NOME>_URL). Arquivos que ja estao em outro S3
   (o MinIO do app antigo, AWS, R2...) vem com bucket_create com source ou
   bucket_import.
4. app_env_set: todas as variaveis do app, senhas e chaves inclusive.
5. app_deploy. Se o compose estiver fora do formato do cais, o deploy recusa
   antes do build e diz o motivo e a correcao: corrija no repositorio e tente
   de novo. Depois do deploy, apps_list e app_logs mostram como ficou.
   Se a versao nova subiu mas esta com bug, app_rollback volta pra anterior
   (sem build) enquanto a correcao nao chega.
6. So com o proxy do cais atras do nginx da VPS (nginx_sites e apps_list
   dizem: behind_proxy / behind_nginx): o deploy NAO publica o dominio. Ele
   so chega no app depois de nginx_publish (domain). O app_deploy, o
   app_promote e o app_rollback devolvem em next_steps cada dominio que
   ainda falta; apps_list, em nginx_pending. Sem o nginx na frente, o
   Traefik atende direto e este passo nao existe.

Homologacao: e um app com promote_to apontando pra producao (mesmo
repositorio, compose proprio, ex: docker-compose.homolog.yaml, e rotas com o
nome dela). Valide nela e use app_promote_check e app_promote pra levar o
commit pra producao; o deploy direto da producao pula a validacao.
auto_deploy faz o deploy sozinho a cada commit novo na branch do app.

Variaveis valem no proximo deploy. O cais run as injeta no processo do app:
nada vai pra config do container (docker inspect). Valores nunca sao
devolvidos aqui, so os nomes.

Seguranca da VPS: security_check roda a checagem agora (SSH, firewall,
Tailscale, atualizacoes, pacotes, portas abertas, reinicio pendente) e
devolve os itens com problema primeiro, cada um com o conserto. Ela so le:
corrigir, preparar a VPS, fechar o SSH, reiniciar e atualizar ficam com o
usuario, na TUI (Setup > Seguranca). Diga o que falta e onde corrigir.

Nginx da VPS na frente (o proxy do cais atras dele, comum na migracao de
apps que ja rodavam na VPS): o nginx recebe as portas 80 e 443 e so repassa
pro Traefik os dominios publicados com nginx_publish. Um dominio sem isso
continua no site antigo do nginx (state outro: o app antigo responde) ou
nao chega em lugar nenhum (state vazio). Ordem: deploy do app no cais,
importacao dos dados (se havia app antigo com dados), nginx_publish do
dominio, conferir o status HTTP devolvido. nginx_sites mostra o estado de
cada dominio. Num app que substitui um antigo, confirme com o usuario que os
dados ja vieram antes de publicar; num dominio novo (state vazio), publique
logo depois do deploy. Derrubar o compose antigo fica com o usuario.

Dados dos bancos: database_query roda um SELECT (so leitura) e
database_execute um INSERT, UPDATE ou DELETE num database do cais
(databases_list), como o usuario do app. Uma instrucao por chamada.
Estrutura (CREATE, ALTER, DROP, TRUNCATE, GRANT) nao: muda pela migracao do
app ou com o usuario. Antes de um UPDATE ou DELETE, confira com um SELECT
com o mesmo WHERE quantas linhas vao mudar; sem WHERE, so se o usuario
pediu isso. O backup diario e o que desfaz um erro (restaurar fica com o
usuario). Nas tabelas, o schema sai de information_schema (Postgres) ou
SHOW TABLES / DESCRIBE (MySQL).

Arquivos dos buckets: bucket_objects lista uma pasta e bucket_read le um
arquivo (texto, ate 512 KiB), de um bucket do cais (bucket, de
buckets_list) ou de outro S3 (source:
https://chave:segredo@host:porta/bucket, ?region=... no fim se precisar;
um container desta VPS pelo nome, ex: http://minio:9000). Pra trazer
arquivos de outro S3: confira a origem com bucket_objects (source) e
copie com bucket_create com source (bucket novo; se a copia falha, ele e
apagado) ou bucket_import (bucket que ja existe: os arquivos dele ficam, o
de mesmo nome e trocado pelo da origem; repetir copia so o que falta).
A origem so e lida, nunca muda. Depois, bucket_objects no bucket do cais
confere o que chegou. O caminho inverso (levar os arquivos de um bucket do
cais pra outro S3, ex: o Cloudflare R2) e bucket_export, com destination no
mesmo formato (R2: https://chave:segredo@<account_id>.r2.cloudflarestorage.com/<bucket>?region=auto;
o bucket de destino ja tem que existir). Confira com bucket_objects
(source = o destino) e compare files e bytes com o size do buckets_list.
A chave de outro S3 nao fica guardada no cais: passe de novo a cada
chamada. Apagar arquivos nao e pelo MCP.

Excluir app, banco ou bucket, o Setup da VPS e ligar ou desligar
servicos (Postgres, MySQL, Garage) nao estao disponiveis aqui, de proposito:
peca ao usuario pra fazer pela TUI ou pelo CLI do cais. Se database_create ou
bucket_create disser que a stack esta desligada, e isso que falta.`

// New monta o servidor MCP sobre a API do cais.
func New(api core.API, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "cais", Version: version}, &mcp.ServerOptions{Instructions: instructions})
	t := tools{api}
	t.register(s)
	s.AddReceivingMiddleware(forAI)
	return s
}

type tools struct{ api core.API }

var (
	no  = false
	yes = true
)

// anotacoes: leitura, mudanca que se repete sem efeito novo, e mudanca
func readOnly() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &no}
}
func idempotent() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{DestructiveHint: &no, IdempotentHint: true, OpenWorldHint: &no}
}
func action() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{DestructiveHint: &no, OpenWorldHint: &yes}
}

// writeData e a escrita nos dados de um database: pode apagar (DELETE),
// entao o cliente pede confirmacao.
func writeData() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &no}
}

// writeOutside e a escrita fora da VPS (outro S3): pode trocar arquivos
// la, entao o cliente pede confirmacao.
func writeOutside() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{DestructiveHint: &yes, OpenWorldHint: &yes}
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// entradas das ferramentas: o schema sai das tags (json e jsonschema)
type (
	noArgs  struct{}
	appArgs struct {
		App string `json:"app" jsonschema:"nome do app"`
	}
	logsArgs struct {
		App       string `json:"app" jsonschema:"nome do app"`
		Container string `json:"container" jsonschema:"nome do container, como aparece em apps_list (ex: portal-web-1), ou deploy: o andamento e a saida do build do deploy em andamento ou do ultimo"`
		logFilter
	}
	infraLogsArgs struct {
		Stack     string `json:"stack" jsonschema:"stack da infra: proxy, postgres, mysql ou garage"`
		Container string `json:"container" jsonschema:"nome do container, como aparece em infra_status"`
		logFilter
	}
	envSetArgs struct {
		App   string            `json:"app" jsonschema:"nome do app"`
		Set   map[string]string `json:"set,omitempty" jsonschema:"variaveis a criar ou trocar (NOME: valor)"`
		Unset []string          `json:"unset,omitempty" jsonschema:"variaveis a remover"`
	}
	// envNames sao so os nomes: o valor de uma variavel nunca volta pela IA
	envNames struct {
		Vars  []string `json:"vars" jsonschema:"variaveis gravadas no app"`
		Infra []string `json:"infra,omitempty" jsonschema:"variaveis que os bancos e buckets ligados entregam no deploy"`
	}
	appCreateArgs struct {
		Name       string `json:"name" jsonschema:"nome do app: minusculas, numeros e -"`
		Repo       string `json:"repo" jsonschema:"repositorio do GitHub: dono/repo ou o link"`
		Branch     string `json:"branch,omitempty" jsonschema:"branch do deploy (padrao: a principal do repositorio)"`
		Compose    string `json:"compose,omitempty" jsonschema:"compose de producao a partir da raiz do repositorio (padrao docker-compose.yml)"`
		PromoteTo  string `json:"promote_to,omitempty" jsonschema:"o app novo e a homologacao deste app (a producao, mesmo repositorio)"`
		AutoDeploy bool   `json:"auto_deploy,omitempty" jsonschema:"deploy automatico a cada commit novo na branch"`
	}
	appUpdateArgs struct {
		App        string `json:"app" jsonschema:"nome do app"`
		Repo       string `json:"repo,omitempty" jsonschema:"novo repositorio (vazio mantem)"`
		Branch     string `json:"branch,omitempty" jsonschema:"nova branch (vazio mantem)"`
		Compose    string `json:"compose,omitempty" jsonschema:"novo arquivo de compose (vazio mantem)"`
		PromoteTo  string `json:"promote_to,omitempty" jsonschema:"vira homologacao deste app (off desfaz; vazio mantem)"`
		AutoDeploy *bool  `json:"auto_deploy,omitempty" jsonschema:"deploy automatico a cada commit novo na branch (ausente mantem)"`
	}
	promoteArgs struct {
		App     string `json:"app" jsonschema:"a homologacao"`
		Confirm bool   `json:"confirm,omitempty" jsonschema:"aceita voltar a producao pra um commit mais velho (so com o ok do usuario)"`
	}
	rollbackArgs struct {
		App    string `json:"app" jsonschema:"nome do app"`
		Commit string `json:"commit,omitempty" jsonschema:"commit do historico pra voltar (vazio: o deploy anterior ao no ar)"`
	}
	deployArgs struct {
		App string `json:"app" jsonschema:"nome do app"`
		Ref string `json:"ref,omitempty" jsonschema:"branch ou commit (vazio: o mais novo da branch do app)"`
	}
	restartArgs struct {
		App     string `json:"app" jsonschema:"nome do app"`
		Service string `json:"service,omitempty" jsonschema:"service do compose (vazio: todos)"`
	}
	dbCreateArgs struct {
		Engine     string   `json:"engine" jsonschema:"postgres ou mysql"`
		Name       string   `json:"name" jsonschema:"nome do database e do usuario: minusculas, numeros e _"`
		Extensions []string `json:"extensions,omitempty" jsonschema:"extensoes do Postgres (ex: postgis)"`
	}
	dbLinkArgs struct {
		App    string `json:"app" jsonschema:"nome do app"`
		Engine string `json:"engine" jsonschema:"postgres ou mysql"`
		Name   string `json:"name" jsonschema:"nome do database"`
	}
	bucketArgs struct {
		Name   string `json:"name" jsonschema:"nome do bucket: 3 a 63 minusculas, numeros e -"`
		Source string `json:"source,omitempty" jsonschema:"bucket de outro S3 pra copiar todos os arquivos pro bucket novo (vazio: bucket vazio): https://chave:segredo@host:porta/bucket (ou http://; regiao no fim: ?region=sa-east-1; container desta VPS pelo nome, ex: http://minio:9000/bucket)"`
	}
	bucketImportArgs struct {
		Bucket string `json:"bucket" jsonschema:"bucket do cais que recebe os arquivos (veja buckets_list)"`
		Source string `json:"source" jsonschema:"bucket de outro S3: https://chave:segredo@host:porta/bucket (ou http://; regiao no fim: ?region=sa-east-1; container desta VPS pelo nome, ex: http://minio:9000/bucket)"`
	}
	bucketExportArgs struct {
		Bucket      string `json:"bucket" jsonschema:"bucket do cais de onde os arquivos saem (veja buckets_list)"`
		Destination string `json:"destination" jsonschema:"bucket de outro S3 que recebe os arquivos, ja criado: https://chave:segredo@host:porta/bucket (ou http://; regiao no fim: ?region=auto no R2, ?region=sa-east-1 na AWS; container desta VPS pelo nome, ex: http://minio:9000/bucket)"`
	}
	bucketObjectsArgs struct {
		Bucket    string `json:"bucket,omitempty" jsonschema:"bucket do cais (veja buckets_list); ou source"`
		Source    string `json:"source,omitempty" jsonschema:"bucket de outro S3, em vez de bucket: https://chave:segredo@host:porta/bucket (ou http://; regiao no fim: ?region=sa-east-1; container desta VPS pelo nome, ex: http://minio:9000/bucket)"`
		Path      string `json:"path,omitempty" jsonschema:"pasta dentro do bucket, ex: uploads/2024 (vazio: a raiz)"`
		Recursive bool   `json:"recursive,omitempty" jsonschema:"todos os arquivos abaixo da pasta (sem ele: os da pasta e as subpastas, terminadas em /)"`
		MaxItems  int    `json:"max_items,omitempty" jsonschema:"maximo de itens devolvidos: 1 a 1000 (padrao 100)"`
	}
	bucketReadArgs struct {
		Bucket   string `json:"bucket,omitempty" jsonschema:"bucket do cais (veja buckets_list); ou source"`
		Source   string `json:"source,omitempty" jsonschema:"bucket de outro S3, em vez de bucket: https://chave:segredo@host:porta/bucket (ou http://; regiao no fim: ?region=sa-east-1; container desta VPS pelo nome, ex: http://minio:9000/bucket)"`
		Key      string `json:"key" jsonschema:"caminho do arquivo dentro do bucket, como sai em bucket_objects"`
		MaxBytes int64  `json:"max_bytes,omitempty" jsonschema:"maximo lido do comeco do arquivo: 1 a 524288 (padrao 65536)"`
	}
	nginxArgs struct {
		Domain string `json:"domain" jsonschema:"o dominio, ex: app.exemplo.com.br (os dos apps estao em nginx_sites)"`
	}
	queryArgs struct {
		Engine   string `json:"engine" jsonschema:"postgres ou mysql"`
		Database string `json:"database" jsonschema:"nome do database (veja databases_list)"`
		SQL      string `json:"sql" jsonschema:"uma instrucao SQL (o ; do fim e opcional)"`
		MaxRows  int    `json:"max_rows,omitempty" jsonschema:"maximo de linhas devolvidas: 1 a 1000 (padrao 100)"`
	}
	bucketLinkArgs struct {
		App    string `json:"app" jsonschema:"nome do app"`
		Bucket string `json:"bucket" jsonschema:"nome do bucket"`
	}
)

func (t tools) register(s *mcp.Server) {
	t.registerRead(s)
	t.registerApps(s)
	t.registerAppOps(s)
	t.registerData(s)
}

// registerRead registra as ferramentas so de leitura: estado, logs, listas.
func (t tools) registerRead(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "status", Annotations: readOnly(),
		Description: "Estado geral da VPS: ambiente (Docker e a checagem de seguranca: SSH, firewall, fail2ban, atualizacoes, portas abertas, cada item com o conserto), Setup, stacks da infra e apps com os containers."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, core.State, error) {
			st, err := t.api.Snapshot(ctx)
			// o link de login do Tailscale poe a VPS na tailnet de quem
			// abrir: nao sai daqui
			st.Environment.Tailscale.AuthURL = ""
			st.Environment.Security = withoutOKFixes(st.Environment.Security)
			return nil, st, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "security_check", Annotations: readOnly(),
		Description: "Roda agora a checagem de seguranca da VPS e devolve so ela: o resumo, os itens com problema (cada um com o conserto) e os que estao certos; " +
			"o Tailscale (conectado, nome, IP, vencimento da chave); a versao do cais e se ha atualizacao. So le: os consertos o usuario faz na TUI, em Setup > Seguranca."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, securityReport, error) {
			env, err := t.api.CheckEnvironment(ctx)
			if err != nil {
				return nil, securityReport{}, err
			}
			h, _ := t.api.CheckHealth(ctx)
			return nil, newSecurityReport(env, h), nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "infra_status", Annotations: readOnly(),
		Description: "Pergunta ao Docker o estado das stacks da infra (proxy, postgres, mysql, garage) e dos containers delas."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, core.Infra, error) {
			infra, err := t.api.CheckStacks(ctx)
			return nil, infra, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "infra_logs", Annotations: readOnly(),
		Description: "Ultimas linhas do log de um container da infra (" + logsHelp + ")."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in infraLogsArgs) (*mcp.CallToolResult, any, error) {
			opt, err := in.options()
			if err != nil {
				return nil, nil, err
			}
			out, err := t.api.ContainerLogs(ctx, in.Stack, in.Container, opt)
			if err != nil {
				return nil, nil, err
			}
			return text(in.apply(out)), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "apps_list", Annotations: readOnly(),
		Description: "Lista os apps: repositorio, branch, compose, commit no ar, ultimo deploy, containers (estado, saude e urls: os enderecos publicados pelo Traefik), bancos e buckets ligados. " +
			"Com o proxy do cais atras do nginx da VPS (behind_nginx), uma url so chega no app depois do nginx_publish: nginx_pending lista os dominios que ainda faltam."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, appsOut, error) {
			list, err := t.api.CheckApps(ctx)
			out := appsOut{Apps: list}
			if err == nil {
				out.BehindNginx, out.NginxPending = t.nginxPending(ctx, "")
			}
			return nil, out, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_logs", Annotations: readOnly(),
		Description: "Ultimas linhas do log de um container do app (o nome do container sai de apps_list; " + logsHelp + "). " +
			"Com container deploy, o log do deploy em andamento ou do ultimo: os passos (==>) e a saida do docker compose build, pra acompanhar um app_deploy que ainda roda ou ver por que falhou."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in logsArgs) (*mcp.CallToolResult, any, error) {
			opt, err := in.options()
			if err != nil {
				return nil, nil, err
			}
			out, err := t.api.AppLogs(ctx, in.App, in.Container, opt)
			if err != nil {
				return nil, nil, err
			}
			return text(in.apply(out)), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_guide", Annotations: readOnly(),
		Description: "Modelo do compose de producao do app no formato do cais: labels do Traefik, redes da infra, o entrypoint com o cais run e os nomes das variaveis. Use antes de escrever ou corrigir o compose."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in appArgs) (*mcp.CallToolResult, any, error) {
			out, err := t.api.AppGuide(ctx, in.App)
			return text(out), nil, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_env_get", Annotations: readOnly(),
		Description: "Nomes das variaveis do app e das que os bancos e buckets ligados entregam. O valor nunca e devolvido (pode ser senha)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in appArgs) (*mcp.CallToolResult, envNames, error) {
			env, err := t.api.AppEnv(ctx, in.App)
			if err != nil {
				return nil, envNames{}, err
			}
			out := envNames{Vars: slices.Sorted(maps.Keys(env))}
			if a, err := t.app(ctx, in.App); err == nil {
				out.Infra = apps.InfraVars(a)
			}
			return nil, out, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "databases_list", Annotations: readOnly(),
		Description: "Databases criados pelo cais no Postgres/MySQL da infra: host, variaveis que o app recebe, apps ligados e espaco ocupado (sem a senha)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, []core.DatabaseInfo, error) {
			list, err := t.api.Databases(ctx)
			if list == nil {
				list = []core.DatabaseInfo{}
			}
			return nil, list, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "buckets_list", Annotations: readOnly(),
		Description: "Buckets do Garage criados pelo cais: endpoint, variaveis que o app recebe, apps ligados e espaco ocupado (sem a chave)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, []core.BucketInfo, error) {
			list, err := t.api.Buckets(ctx)
			if list == nil {
				list = []core.BucketInfo{}
			}
			return nil, list, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "nginx_sites", Annotations: readOnly(),
		Description: "Com o proxy do cais atras do nginx da VPS (migracao): cada dominio dos apps do cais (e o do S3) e como esta no nginx. " +
			"behind_proxy false: o Traefik atende direto, nao ha nginx na frente e nginx_publish nao se aplica. " +
			"state cais: o nginx repassa pro Traefik (pronto); outro: um site de fora do cais (o app antigo) ainda atende; vazio: nenhum site, o dominio nao chega. " +
			"Todo dominio que nao esta em cais precisa de nginx_publish pra chegar no app do cais. " +
			"others: outros arquivos do nginx que tambem declaram o dominio."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, core.NginxSites, error) {
			list, err := t.api.NginxSites(ctx)
			return nil, list, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "nginx_publish", Annotations: action(),
		Description: "Poe um dominio no nginx da VPS, repassando pro Traefik (so com o proxy do cais atras do nginx: e o passo que falta depois do deploy, o deploy sozinho nao publica o dominio). " +
			"Troca o site antigo do dominio (guardado como <dominio>.conf.antes-do-cais), emite o certificado do nginx (certbot) se falta e recarrega; " +
			"se algo falha, o site anterior volta. Use depois do deploy do app novo e da importacao dos dados: a partir dai o dominio vai pro cais. " +
			"Qualquer dominio com o DNS na VPS; o que nenhum app do cais atende ainda vira aviso (o Traefik responde 404 ate o deploy). " +
			"Devolve o codigo HTTP de https://<dominio>/ e avisos (outro site com o mesmo dominio, renovacao do certificado)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in nginxArgs) (*mcp.CallToolResult, core.NginxPublish, error) {
			res, err := t.api.PublishNginx(ctx, in.Domain)
			return nil, res, err
		})
}

// registerApps registra cadastro, deploy, promocao e rollback de apps.
func (t tools) registerApps(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "app_create", Annotations: action(),
		Description: "Cadastra um app (nao faz deploy). O codigo vem do GitHub pelo GitHub App do cais no deploy."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in appCreateArgs) (*mcp.CallToolResult, apps.App, error) {
			a, err := t.api.CreateApp(ctx, apps.App{Name: in.Name, Repo: in.Repo, Branch: in.Branch, Compose: in.Compose,
				PromoteTo: in.PromoteTo, AutoDeploy: in.AutoDeploy})
			return nil, a, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_update", Annotations: idempotent(),
		Description: "Troca repositorio, branch, arquivo de compose, a producao (quando o app e homologacao) ou o deploy automatico (vale no proximo deploy). Campo vazio mantem o atual."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in appUpdateArgs) (*mcp.CallToolResult, any, error) {
			a, err := t.app(ctx, in.App)
			if err != nil {
				return nil, nil, err
			}
			if in.Repo != "" {
				a.Repo = in.Repo
			}
			if in.Branch != "" {
				a.Branch = in.Branch
			}
			if in.Compose != "" {
				a.Compose = in.Compose
			}
			switch in.PromoteTo {
			case "":
			case "off":
				a.PromoteTo = ""
			default:
				a.PromoteTo = in.PromoteTo
			}
			if in.AutoDeploy != nil {
				a.AutoDeploy = *in.AutoDeploy
			}
			if err := t.api.UpdateApp(ctx, a); err != nil {
				return nil, nil, err
			}
			mode := "manual"
			if a.AutoDeploy {
				mode = "automatico a cada commit na branch"
			}
			out := fmt.Sprintf("%s: repositorio %s, branch %s, compose %s, deploy %s (vale no proximo deploy).", a.Name, a.Repo, cmpOr(a.Branch, "a principal"), a.ComposeFile(), mode)
			if a.PromoteTo != "" {
				out += " Homologacao de " + a.PromoteTo + "."
			}
			return text(out), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_promote_check", Annotations: readOnly(),
		Description: "Diz se o commit no ar na homologacao pode ir pra producao: state ready (pode), same (ja esta), older (voltaria a producao: pede confirmacao do usuario) ou blocked (reason diz o que fazer, ex: merge). unvalidated sao commits na branch da producao que nao passaram pela homologacao."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in appArgs) (*mcp.CallToolResult, apps.Promotion, error) {
			p, err := t.api.CheckPromotion(ctx, in.App)
			return nil, p, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_promote", Annotations: action(),
		Description: "Sobe na producao o commit validado (no ar e de pe) na homologacao, pelo deploy normal: build com a versao no ar e volta automatica se falhar. O commit tem que estar na branch da producao (merge antes). Voltar a producao pra um commit mais velho so com confirm, depois de perguntar ao usuario. Pode levar minutos. " + nextStepsHelp},
		func(ctx context.Context, _ *mcp.CallToolRequest, in promoteArgs) (*mcp.CallToolResult, deployOut, error) {
			res, err := t.api.PromoteApp(ctx, in.App, in.Confirm)
			out, err := t.withNginx(ctx, res, err)
			return nil, out, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_deploy", Annotations: action(),
		Description: "Deploy do app: baixa o commit, faz o build com a versao antiga no ar e sobe esperando os healthchecks. Se o up falhar, a versao anterior volta. Compose fora do formato do cais e recusado antes do build, com o motivo e a correcao. Pode levar minutos. " + nextStepsHelp},
		func(ctx context.Context, _ *mcp.CallToolRequest, in deployArgs) (*mcp.CallToolResult, deployOut, error) {
			res, err := t.api.DeployApp(ctx, in.App, in.Ref)
			if err != nil && len(res.Problems) > 0 && !strings.Contains(err.Error(), res.Problems[0]) {
				err = fmt.Errorf("%w\n- %s", err, strings.Join(res.Problems, "\n- "))
			}
			out, err := t.withNginx(ctx, res, err)
			return nil, out, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_rollback", Annotations: action(),
		Description: "Volta o app pra um deploy anterior que deu certo (commit vazio: o anterior ao que esta no ar; o historico esta em apps_list). Usa as imagens guardadas dos ultimos deploys, sem build, e troca sem queda. As variaveis sao as de agora. Com auto_deploy, o automatico espera um commit novo na branch. " + nextStepsHelp},
		func(ctx context.Context, _ *mcp.CallToolRequest, in rollbackArgs) (*mcp.CallToolResult, deployOut, error) {
			res, err := t.api.RollbackApp(ctx, in.App, in.Commit)
			out, err := t.withNginx(ctx, res, err)
			return nil, out, err
		})
}

// registerAppOps registra a operacao do dia a dia dos apps: restart, stop e variaveis.
func (t tools) registerAppOps(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "app_restart", Annotations: idempotent(),
		Description: "Reinicia o app, ou so um service do compose."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in restartArgs) (*mcp.CallToolResult, any, error) {
			if err := t.api.RestartApp(ctx, in.App, in.Service); err != nil {
				return nil, nil, err
			}
			return text(in.App + " reiniciado."), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_stop", Annotations: idempotent(),
		Description: "Para os containers do app sem apagar nada; app_restart volta."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in appArgs) (*mcp.CallToolResult, any, error) {
			if err := t.api.StopApp(ctx, in.App); err != nil {
				return nil, nil, err
			}
			return text(in.App + " parado. Volta com app_restart."), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_env_set", Annotations: idempotent(),
		Description: "Cria, troca ou remove variaveis do app, mantendo as outras. Senhas e chaves tambem: o cais run injeta no processo, nada vai pro docker inspect. Valem no proximo deploy. O retorno traz so os nomes."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in envSetArgs) (*mcp.CallToolResult, any, error) {
			if len(in.Set) == 0 && len(in.Unset) == 0 {
				return nil, nil, errors.New("informe set ou unset")
			}
			env, err := t.api.AppEnv(ctx, in.App)
			if err != nil {
				return nil, nil, err
			}
			for k, v := range in.Set {
				env[k] = v
			}
			for _, k := range in.Unset {
				delete(env, k)
			}
			if err := t.api.SetAppEnv(ctx, in.App, env); err != nil {
				return nil, nil, err
			}
			names := make([]string, 0, len(env))
			for k := range env {
				names = append(names, k)
			}
			sort.Strings(names)
			return text(fmt.Sprintf("Variaveis de %s gravadas (valem no proximo deploy): %s.", in.App, strings.Join(names, ", "))), nil, nil
		})
}

// registerData registra bancos e buckets: criar e ligar aos apps.
func (t tools) registerData(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "database_create", Annotations: action(),
		Description: "Cria um database e um usuario de mesmo nome com senha nova no Postgres ou MySQL da infra. A senha fica no cais; o app recebe ao ligar com app_link_database."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in dbCreateArgs) (*mcp.CallToolResult, core.DatabaseInfo, error) {
			info, err := t.api.CreateDatabase(ctx, core.DatabaseRequest{Engine: in.Engine, Name: in.Name, Extensions: in.Extensions})
			return nil, info, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "database_query", Annotations: readOnly(),
		Description: "Roda um SELECT num database do cais e devolve colunas e linhas (cada valor como texto; null e NULL). " +
			"Aceita SELECT, WITH, VALUES, TABLE e EXPLAIN (no MySQL tambem SHOW e DESCRIBE), uma instrucao por vez, numa transacao so de leitura, " +
			"como o usuario do app (so o database dele), com limite de 30s. Volta no maximo max_rows linhas; truncated diz que havia mais (use WHERE, LIMIT ou COUNT). " +
			"Pra mudar dados, database_execute."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in queryArgs) (*mcp.CallToolResult, core.QueryResult, error) {
			res, err := t.api.QueryDatabase(ctx, core.QueryRequest{Engine: in.Engine, Database: in.Database, SQL: in.SQL, MaxRows: in.MaxRows})
			return nil, res, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "database_execute", Annotations: writeData(),
		Description: "Roda um INSERT, UPDATE ou DELETE (no MySQL tambem REPLACE; WITH ... com eles no Postgres) num database do cais e devolve affected, " +
			"quantas linhas mudaram (e as do RETURNING, no Postgres). Uma instrucao por vez, como o usuario do app, com limite de 30s. " +
			"Estrutura (CREATE, ALTER, DROP, TRUNCATE, GRANT) e recusada. Muda dados de verdade: confira antes com database_query (mesmo WHERE) " +
			"e nao rode UPDATE ou DELETE sem WHERE se o usuario nao pediu. O backup diario e o que desfaz um erro."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in queryArgs) (*mcp.CallToolResult, core.QueryResult, error) {
			res, err := t.api.QueryDatabase(ctx, core.QueryRequest{Engine: in.Engine, Database: in.Database, SQL: in.SQL, MaxRows: in.MaxRows, Write: true})
			return nil, res, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_link_database", Annotations: idempotent(),
		Description: "Liga o app a um database da infra: o app recebe as variaveis <ENGINE>_<NOME>_USER, _PASS e _URL (URL pronta; o database tem o nome do usuario; host postgres:5432 ou mysql:3306). Vale no proximo deploy."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in dbLinkArgs) (*mcp.CallToolResult, any, error) {
			if err := t.api.LinkAppDatabase(ctx, in.App, in.Engine, in.Name); err != nil {
				return nil, nil, err
			}
			l := apps.DBLink{Engine: in.Engine, Name: in.Name}
			return text(fmt.Sprintf("%s ligado a %s: variaveis %s (no proximo deploy).", in.App, l.ID(), strings.Join(l.Vars(), ", "))), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_unlink_database", Annotations: idempotent(),
		Description: "Desliga o app do database: as variaveis dele saem no proximo deploy; o database e os dados ficam."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in dbLinkArgs) (*mcp.CallToolResult, any, error) {
			if err := t.api.UnlinkAppDatabase(ctx, in.App, in.Engine, in.Name); err != nil {
				return nil, nil, err
			}
			return text(fmt.Sprintf("%s desligado de %s/%s (o database fica).", in.App, in.Engine, in.Name)), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "bucket_create", Annotations: action(),
		Description: "Cria um bucket privado no Garage e uma chave so dele. A chave fica no cais; o app recebe ao ligar com app_link_bucket. " +
			"Com source, copia pra ele todos os arquivos de um bucket de outro S3 (a origem so e lida) e devolve imported_files e imported_bytes; " +
			"se a copia falha, o bucket novo e apagado e o nome fica livre pra tentar de novo. Uma copia grande pode levar minutos."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in bucketArgs) (*mcp.CallToolResult, core.BucketInfo, error) {
			info, err := t.api.CreateBucket(ctx, core.BucketRequest{Name: in.Name, Source: in.Source})
			return nil, info, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "bucket_import", Annotations: writeData(),
		Description: "Copia pra um bucket do cais que ja existe os arquivos de um bucket de outro S3 (a origem so e lida). Os arquivos do bucket ficam; " +
			"um com o mesmo caminho e trocado pelo da origem (quando muda). Devolve files e bytes copiados. Se falha no meio, o que veio fica: " +
			"repetir copia so o que falta. Uma copia grande pode levar minutos. Pra um bucket novo, bucket_create com source."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in bucketImportArgs) (*mcp.CallToolResult, core.BucketImport, error) {
			res, err := t.api.ImportBucket(ctx, core.BucketImportRequest{Bucket: in.Bucket, Source: in.Source})
			return nil, res, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "bucket_export", Annotations: writeOutside(),
		Description: "Copia os arquivos de um bucket do cais pra um bucket de outro S3 (ex: Cloudflare R2, AWS, MinIO), o inverso do bucket_import. O bucket do cais so e lido. " +
			"No destino nada e apagado; um arquivo com o mesmo caminho e trocado (quando muda) e o igual e pulado. Devolve files e bytes copiados. Se falha no meio, o que foi fica: " +
			"repetir copia so o que falta. O bucket de destino ja tem que existir (crie no painel do provedor). No R2, o rclone usa o provedor Cloudflare (path-style, regiao auto, multipart nos grandes). " +
			"Uma copia grande pode levar minutos."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in bucketExportArgs) (*mcp.CallToolResult, core.BucketExport, error) {
			res, err := t.api.ExportBucket(ctx, core.BucketExportRequest{Bucket: in.Bucket, Destination: in.Destination})
			return nil, res, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "bucket_objects", Annotations: readOnly(),
		Description: "Lista uma pasta de um bucket do cais (bucket) ou de outro S3 (source): key (caminho completo), size, modified; pastas com dir e / no fim. " +
			"Com recursive, todos os arquivos abaixo da pasta. Volta no maximo max_items; truncated diz que havia mais (entre numa pasta com path). " +
			"Use pra conferir a origem antes de importar e o bucket do cais depois."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in bucketObjectsArgs) (*mcp.CallToolResult, core.BucketObjects, error) {
			res, err := t.api.BucketObjects(ctx, core.BucketObjectsRequest{Bucket: in.Bucket, Source: in.Source, Path: in.Path, Recursive: in.Recursive, MaxItems: in.MaxItems})
			return nil, res, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "bucket_read", Annotations: readOnly(),
		Description: "Le o comeco de um arquivo de um bucket do cais (bucket) ou de outro S3 (source): size, mime_type, modified e content (texto UTF-8, ate max_bytes; " +
			"truncated diz que o arquivo e maior). Arquivo que nao e texto (imagem, PDF) volta com binary e sem content."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in bucketReadArgs) (*mcp.CallToolResult, core.BucketObject, error) {
			res, err := t.api.ReadBucketObject(ctx, core.BucketReadRequest{Bucket: in.Bucket, Source: in.Source, Key: in.Key, MaxBytes: in.MaxBytes})
			return nil, res, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_link_bucket", Annotations: idempotent(),
		Description: "Liga o app a um bucket: o app recebe as variaveis S3_<BUCKET>_ACCESS_KEY, _SECRET_KEY e _ENDPOINT (- vira _; endpoint http://garage:3900, regiao garage, path-style, rede garage_network). Vale no proximo deploy."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in bucketLinkArgs) (*mcp.CallToolResult, any, error) {
			if err := t.api.LinkAppBucket(ctx, in.App, in.Bucket); err != nil {
				return nil, nil, err
			}
			l := apps.BucketLink{Name: in.Bucket}
			return text(fmt.Sprintf("%s ligado ao bucket %s: variaveis %s (no proximo deploy).", in.App, in.Bucket, strings.Join(l.Vars(), ", "))), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "app_unlink_bucket", Annotations: idempotent(),
		Description: "Desliga o app do bucket: as variaveis dele saem no proximo deploy; o bucket e os arquivos ficam."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in bucketLinkArgs) (*mcp.CallToolResult, any, error) {
			if err := t.api.UnlinkAppBucket(ctx, in.App, in.Bucket); err != nil {
				return nil, nil, err
			}
			return text(fmt.Sprintf("%s desligado do bucket %s (o bucket fica).", in.App, in.Bucket)), nil, nil
		})
}

// app le o app pelo nome no estado dos apps.
func (t tools) app(ctx context.Context, name string) (apps.App, error) {
	list, err := t.api.CheckApps(ctx)
	if err != nil {
		return apps.App{}, err
	}
	i := slices.IndexFunc(list.List, func(a core.AppStatus) bool { return a.Name == name })
	if i < 0 {
		return apps.App{}, fmt.Errorf("app %s nao existe (veja apps_list)", name)
	}
	return list.List[i].App, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// securityReport e a resposta do security_check: so a seguranca, os
// problemas primeiro.
type securityReport struct {
	CheckedAt time.Time   `json:"checked_at"`
	Summary   string      `json:"summary"`
	Failed    []host.Item `json:"failed"`
	OK        []host.Item `json:"ok"`
	// Tailscale sem o link de login
	Tailscale       host.Tailscale `json:"tailscale"`
	Version         string         `json:"version,omitempty"`
	Latest          string         `json:"latest,omitempty"`
	UpdateAvailable bool           `json:"update_available"`
	// Where e onde o usuario corrige
	Where string `json:"where"`
}

func newSecurityReport(env core.Environment, h core.Health) securityReport {
	r := securityReport{CheckedAt: env.CheckedAt, Failed: []host.Item{}, OK: []host.Item{}, Tailscale: env.Tailscale,
		Version: h.Version, Latest: h.Latest, UpdateAvailable: h.UpdateAvailable(),
		Where: "TUI do cais (ssh cais@<vps>): Setup > Seguranca, com o Corrigir de cada item, o Preparar VPS e o Tailscale; a atualizacao do cais no Dashboard (ou cais update)"}
	r.Tailscale.AuthURL = ""
	for _, it := range withoutOKFixes(env.Security) {
		if it.OK {
			r.OK = append(r.OK, it)
		} else {
			r.Failed = append(r.Failed, it)
		}
	}
	switch {
	case len(env.Security) == 0:
		r.Summary = "sem checagem (fora do Linux, ou o daemon sem root)"
	case len(r.Failed) == 0:
		r.Summary = fmt.Sprintf("tudo certo: %d itens conferidos", len(env.Security))
	default:
		r.Summary = fmt.Sprintf("%d de %d itens pra corrigir", len(r.Failed), len(env.Security))
	}
	if r.UpdateAvailable {
		r.Summary += "; ha versao nova do cais (" + h.Latest + ")"
	}
	return r
}

// withoutOKFixes tira o conserto dos itens que ja estao certos: so ruido, e
// levaria a IA a sugerir um conserto que nao precisa.
func withoutOKFixes(items []host.Item) []host.Item {
	out := slices.Clone(items)
	for i := range out {
		if out[i].OK {
			out[i].Fix = ""
		}
	}
	return out
}

// Instructions sao as instrucoes do MCP de uma VPS (o agregador soma as
// dele).
func Instructions() string { return instructions }

// Tools sao as ferramentas do MCP de uma VPS, como o cliente ve (o
// agregador de VPS repete cada uma com o argumento vps). Nenhuma e chamada.
func Tools(ctx context.Context, version string) ([]*mcp.Tool, error) {
	st, ct := mcp.NewInMemoryTransports()
	ss, err := New(nil, version).Connect(ctx, st, nil)
	if err != nil {
		return nil, err
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "cais-tools"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		return nil, err
	}
	defer cs.Close()
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	return res.Tools, nil
}
