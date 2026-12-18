package main

import (
	"fmt"
	"strings"

	"github.com/trdSystemDev/cais/internal/databases"
)

// command e um comando do CLI: o resumo vai no cais help e os detalhes no
// -h dele (cais app deploy -h).
type command struct {
	name  string // como o -h procura: "app deploy", "service"
	usage string // linha de uso, sem o "cais "
	short string // resumo; mais de uma linha com \n
	long  string // detalhes, flags e exemplos
}

// section agrupa os comandos no cais help. group e o comando que mostra so
// essa secao (cais app -h); vazio nas secoes sem grupo.
type section struct {
	title string
	group string
	cmds  []command
}

const socketNote = "O socket padrao e /run/cais/cais.sock (ou a variavel CAIS_SOCKET); todo comando aceita --socket."

var sections = []section{
	{title: "Uso:", cmds: []command{
		{name: "tui", usage: "[--socket caminho]", short: "abre a interface (TUI)"},
		{name: "daemon", usage: "daemon [--socket] [--group] [--auto-every 1m] [--deploy-timeout 30m]", short: "roda o daemon (dono do estado e das acoes)", long: `
Normalmente roda pelo systemd (assets/systemd/cais.service). A TUI e o CLI
sao clientes dele pelo socket, que nasce com permissao 0660: so o root, ou o
grupo de --group, usa o cais. Quem acessa o socket controla a VPS.

O daemon tambem faz o deploy automatico dos apps marcados: consulta o
GitHub a cada --auto-every e sobe o commit novo da branch.

Um deploy (download, build, troca) que passa de --deploy-timeout e
cancelado e a versao anterior volta. Ao parar (SIGTERM), o daemon espera os
deploys e backups em andamento; a unidade do systemd espera ate 45min.

Flags:
  --group grupo            grupo que tambem pode usar o cais, alem do root
  --auto-every tempo       intervalo da consulta do deploy automatico (padrao 1m)
  --deploy-timeout tempo   limite de um deploy (padrao 30m; 0 usa o padrao,
                           negativo nao limita)
  --log-format text|json   formato do log no stderr (padrao text: chave=valor)
  --log-level nivel        debug, info, warn ou error (padrao info)

O log tem campos pra filtrar (acao, app, commit, duracao, erro), ex:
journalctl -u cais | grep app=loja`},
		{name: "state", usage: "state [--socket]", short: "imprime o estado atual em JSON"},
		{name: "check", usage: "check [--socket]", short: "checa o ambiente e imprime o resultado em JSON", long: `
Confere Docker e Docker Compose (instalados, versao, daemon no ar).`},
		{name: "mcp", usage: "mcp [--socket] [--remotes]", short: "servidor MCP pelo stdin/stdout (pra IA, via ssh)", long: `
Expoe o cais como ferramentas MCP: ler o estado, logs e a ajuda do compose;
criar e atualizar app, deploy, restart, stop, variaveis (so os nomes voltam,
nunca os valores), criar e ligar banco e bucket, ler e mudar dados dos
bancos, ler os arquivos dos buckets e importar os de outro S3. Nada que
apaga de uma vez nem o Setup: excluir app, banco ou bucket, ligar ou
desligar servico e a config da VPS ficam so na TUI e no CLI.

Roda na VPS e conversa pelo stdin/stdout; o cliente MCP no seu computador
chama pelo ssh (a autenticacao e a sua chave SSH, sem porta nova).

Exemplo (Claude Code, no seu computador):
  claude mcp add cais -- ssh cais@vps cais mcp   # instalado com --ssh
  claude mcp add cais -- ssh root@vps cais mcp

Varias VPS num MCP so: com --remotes, roda no SEU computador e fala com as
VPS da lista (cais remote add) pelo ssh de cada uma. Toda ferramenta ganha o
argumento vps; mais o vps_list (versao e seguranca de cada uma) e o
security_check sem vps (todas):
  claude mcp add -s user cais -- cais mcp --remotes`},
		{name: "run", usage: "run [-env arquivo] -- <comando> [args...]", short: "no container do app: injeta as variaveis e roda", long: `
Roda dentro do container do app, como entrypoint: le as variaveis que o
deploy gravou (montadas em /run/cais/env), junta ao ambiente e vira o comando
(exec, os sinais chegam direto no app). Nada vai pra config do container
(docker inspect). Nao fala com o daemon; funciona em qualquer imagem Linux,
ate sem shell. O trecho do compose sai pronto em cais app guide.

Exemplo (no compose do app):
  entrypoint: ["/cais", "run", "--", "node", "server.js"]
  volumes:
    - ${CAIS_BIN}:/cais:ro
    - ${CAIS_ENV}:/run/cais/env:ro

Comando avulso com as variaveis (migracao, console):
  docker compose -p <app> exec web /cais run -- php artisan migrate`},
		{name: "update", usage: "update [-version v0.5.3]", short: "atualiza o cais pro release mais novo (os apps continuam no ar)", long: `
Pede ao daemon pra rodar o install.sh do release, o mesmo comando da
instalacao, com as opcoes que ja estao no lugar (grupo e usuario cais do
ssh). O install.sh confere o SHA-256 do binario e reinicia so o daemon, que
espera deploys e backups em andamento; os apps e os bancos nao param. O
comando espera o daemon voltar na versao nova.

Pelo daemon, nao precisa de sudo: do seu computador, ssh cais@vps update.

Sem o daemon (o seu computador, ou uma VPS so com o binario, instalado com
--client), troca so o binario: roda o install.sh do release com --client na
pasta onde ele esta (no Windows, o install.ps1), que confere o SHA-256 antes
de trocar. Pasta sem permissao de escrita (ex: /usr/local/bin): sudo cais
update.

Flags:
  -version tag   um release especifico (ex: v0.5.3); serve pra voltar de versao

O log da atualizacao: sudo journalctl -u cais-update`},
		{name: "version", usage: "version", short: "mostra a versao"},
		{name: "help", usage: "help [comando]", short: "esta ajuda; com o comando, os detalhes dele", long: `
Exemplos:
  cais help app            comandos de app
  cais help app deploy     o mesmo que: cais app deploy -h`},
	}},
	{title: "Varias VPS (no seu computador; cada uma pelo ssh):", group: "remote", cmds: []command{
		{name: "remote add", usage: "remote add NOME DESTINO", short: "poe a VPS na lista deste computador (cais -r e o MCP)", long: `
A lista fica em ~/.config/cais/remotes.yaml (ou CAIS_REMOTES), so pro seu
usuario; no Windows, em %AppData%\cais\remotes.yaml. O mesmo nome troca o
destino. Confere na hora: ssh DESTINO cais version, sem perguntar nada, como
o MCP vai entrar (a chave no ssh-agent e a chave do host ja aceita).

Depois:
  cais -r NOME                 a TUI da VPS
  cais -r NOME update          um comando nela (qualquer um do cais)
  cais mcp --remotes           o MCP de todas (claude mcp add ...)`},
		{name: "remote list", usage: "remote [list]", short: "as VPS da lista"},
		{name: "remote remove", usage: "remote remove NOME", short: "tira a VPS da lista (nada muda nela)"},
	}},
	{title: "Seguranca da VPS (na propria VPS, com sudo; nao usa o daemon):", group: "host", cmds: []command{
		{name: "host check", usage: "host [check]", short: "confere a seguranca da VPS e diz como corrigir", long: `
So le. Confere: sistema (Ubuntu/Debian), login do root e senha no SSH,
firewall (ufw), fail2ban, atualizacoes de seguranca automaticas, portas
abertas pra internet (inclusive as publicadas por containers, que passam
por cima do firewall), Docker (limite nos logs e live-restore) e reinicio
pendente.
Sai com 1 se algum item precisa de correcao. O mesmo aparece na TUI, em
Setup > Seguranca, com o Corrigir de cada item e o Preparar VPS.`},
		{name: "host harden", usage: "host harden -user NOME [-key arquivo] [-no-web] [-yes]", short: "prepara uma VPS nova: admin com sudo e so chave, SSH sem\nroot e sem senha, firewall, fail2ban, atualizacoes", long: `
Pra VPS recem-criada (Ubuntu ou Debian), logo depois do install.sh, como
root. Mostra o que vai fazer e pede "sim". Passos (rodar de novo so
completa o que falta):
  1. Docker (/etc/docker/daemon.json): limite nos logs dos containers e o
     live-restore (atualizar o Docker nao derruba os containers), antes
     da atualizacao
  2. atualiza o sistema; instala ufw, fail2ban e unattended-upgrades
  3. atualizacoes de seguranca automaticas, sem reiniciar sozinho
  4. o admin NOME: criado se faltar, nos grupos sudo e docker, com as
     chaves SSH do root (e as do -key); pede a senha do sudo dele
  5. firewall: entram so 22 (SSH), 80 e 443 (proxy); com -no-web, so o 22
  6. fail2ban no SSH (5 erros em 10 min bloqueiam o IP por 1 hora)
  7. SSH sem login do root e sem senha, so chave

Sem nenhuma chave SSH recusa: desligar a senha trancaria voce fora. Depois
do passo 7, entre de outro terminal com ssh NOME@vps e rode
"sudo cais host confirm" em ate 5 minutos; sem isso o SSH volta sozinho
a aceitar o root e a senha.

Flags:
  -user NOME     o admin que substitui o root no SSH (ex: deploy)
  -key arquivo   chave publica a mais pro admin (.pub ou authorized_keys)
  -no-web        nao abre a 80 e a 443 (e fecha se estao abertas): VPS sem
                 o proxy do cais, como a que publica pelo Cloudflare Tunnel.
                 Rodar o harden de novo sem ele abre as duas
  -yes           nao pede confirmacao (a senha do sudo ainda e pedida)

O mesmo pela TUI: Setup > Seguranca > Preparar VPS. Ou ja na instalacao:
  curl -fsSL <link do install.sh no README> | sh -s -- --ssh --harden deploy`},
		{name: "host confirm", usage: "host confirm", short: "do login novo do admin: mantem o SSH do harden ou do\nssh-close (senao volta sozinho em 5 min)", long: `
Rode de um login novo (ssh NOME@vps, depois sudo cais host confirm): e ele
que prova que a chave funciona. Da sessao do root, recusa. Com o SSH so pela
tailnet (ssh-close), a sessao tem que ter vindo pela tailnet: a aberta antes
pela internet continua viva e nao prova nada.`},
		{name: "host tailscale", usage: "host tailscale", short: "poe a VPS na tailnet (instala o Tailscale se faltar)", long: `
Instala o Tailscale se faltar (Ubuntu e Debian, pelo repositorio oficial),
roda o tailscale up e mostra o link de login: abra no navegador com a conta
da tailnet de voces. Espera a autorizacao e diz o nome e o IP da VPS la. Ja
conectada, so mostra. O DNS da VPS fica como esta (--accept-dns=false).

Depois, no painel do Tailscale, desligue a expiracao da chave da VPS
(Machines, menu dela, Disable key expiry): vencida, a VPS sai da tailnet.
Funciona sem o servico do cais (so o binario). O mesmo pela TUI: Setup >
Seguranca > Conectar ao Tailscale.`},
		{name: "host ssh-close", usage: "host ssh-close", short: "fecha o SSH pra internet: so entra pela tailnet (volta\nsozinho sem o confirm em 5 min)", long: `
Libera o 22 so na interface do Tailscale e tira as regras que abrem o 22
pra internet. Precisa do Tailscale conectado (cais host tailscale) e do
firewall ligado. Antes de fechar, agenda a volta: sem o "sudo cais host
confirm" de uma sessao nova pela tailnet em 5 minutos, o 22 abre de novo.
As sessoes ja abertas continuam.

  sudo cais host ssh-close
  ssh admin@vps-na-tailnet        # outro terminal
  sudo cais host confirm

Funciona sem o servico do cais (so o binario). O mesmo pela TUI: Setup >
Seguranca > Fechar o SSH publico.`},
		{name: "host access", usage: "host access [add [-admin NOME] arquivo.pub|- | remove [-keep-tui] SHA256:...|-admin NOME]", short: "quem entra pelo SSH; da acesso a uma chave (so a TUI ou\nadmin) e tira", long: `
O SSH so entra por chave: cada pessoa com a propria, e tire quando ela sair.
  cais host access                      lista as chaves (e onde entram) e os admins
  cais host access add joao.pub         so a TUI: ssh cais@vps (deploy, logs,
                                        apps; sem shell)
  cais host access add -admin maria maria.pub
                                        admin: usuario proprio com shell, sudo e
                                        o grupo docker
                                        (criado se faltar; pede a senha do sudo)
  cais host access remove SHA256:...    tira a chave de todo lugar (admins, TUI
                                        e root)
  cais host access remove -keep-tui SHA256:...
                                        tira so o admin: a chave fica na TUI
  cais host access remove -admin maria  tira o admin: sai do sudo, a conta
                                        expira e as chaves so dele saem
A chave e a PUBLICA (o .pub); "-" le da entrada (echo 'ssh-ed25519 ...' |
sudo cais host access add -). Recusa tirar a ultima chave de admin: todo
mundo ficaria trancado fora. Com o SSH so pela tailnet, a pessoa tambem
precisa da VPS no Tailscale dela (Share da maquina no painel do Tailscale).
O mesmo na TUI: Setup > Acessos.`},
		{name: "host reboot", usage: "host reboot [HH:MM | cancel | auto HH:MM|off]", short: "agenda o reinicio da VPS (uma vez, ou sempre que uma\natualizacao pedir, num horario fixo)", long: `
Uma atualizacao de kernel ou biblioteca so vale depois de reiniciar, e os
apps ficam fora 1 a 2 minutos. Em vez de reiniciar na hora:
  cais host reboot             mostra o reinicio pendente e o agendado
  cais host reboot 01:00       reinicia uma vez, na proxima 01:00
  cais host reboot cancel      desfaz o agendado
  cais host reboot auto 01:00  sempre que uma atualizacao pedir, reinicia
                               sozinha na proxima 01:00 (o daemon confere
                               de hora em hora)
  cais host reboot auto off    desliga o automatico
O reinicio espera os deploys e backups em andamento; os containers e o
daemon voltam sozinhos. O mesmo na TUI: Setup > Seguranca > Reinicio.`},
	}},
	{title: "Setup da VPS (so configura; os servicos ligam com cais service):", group: "setup", cmds: []command{
		{name: "setup plan", usage: "setup", short: "mostra a config, o que falta e o que aplicar", long: `
Nao muda nada. Mostra a configuracao, o que falta informar e, dos servicos
ligados, quais tem config salva ainda nao aplicada (aplique com
"cais service <nome> on").`},
		{name: "setup config", usage: "setup config [opcoes]", short: "grava o /etc/cais/config.yaml (so o que for passado)\n    --email --tls letsencrypt|selfsigned --test-domain --http-port --https-port\n    --dns cloudflare|none --wildcards --behind-proxy --github-app-id --host-s3\n    --notify-from --notify-to", long: `
So o que for passado muda; o resto fica como esta no arquivo. Gravar nao
sobe nada: vale ao ligar um servico, ou ao aplicar num que ja esta ligado
("cais service proxy on" de novo). Nao ha dominio da VPS: cada app traz o
proprio dominio no compose, e o certificado do Let's Encrypt sai pra ele.

Flags:
  --email e-mail          avisos do Let's Encrypt
  --tls modo              letsencrypt (padrao) ou selfsigned (teste local)
  --test-domain dominio   so no modo de teste: os nomes que a CA local assina
                          (ex: trd.localhost; apps em <app>.trd.localhost)
  --dns cloudflare|none   como o Let's Encrypt confere o dominio: none (padrao)
                          acessa o site pela porta 80; cloudflare cria um
                          registro TXT com o token da API (cais setup secret
                          cloudflare_dns_token, permissoes DNS: Edit e Zone:
                          Read na zona do dominio).
                          Pelo DNS sai certificado ate pra dominio que a
                          internet nao alcanca (IP do Tailscale); todo
                          dominio dos apps precisa estar na Cloudflare
  --wildcards dominios    certificado curinga, separados por virgula:
                          dev.exemplo.com.br cobre *.dev.exemplo.com.br (os
                          apps debaixo dele ja nascem com HTTPS); com --dns
  --http-port porta       porta http do proxy no host (padrao 80)
  --https-port porta      porta https do proxy no host (padrao 443); fora de
                          80/443 o Let's Encrypt nao emite (a nao ser pelo
                          --dns): so pra teste
  --behind-proxy          migracao com outro proxy da VPS (nginx) nas 80/443:
                          as portas escutam so no 127.0.0.1 e o Traefik aceita
                          o X-Forwarded-For dele (=false desliga, pra voltar
                          pras 80/443). Ver docs/setup.md, "Migrar de um nginx"
  --github-app-id id      App ID do GitHub App do cais (baixa o codigo dos apps)
  --host-s3 host          endpoint S3 do Garage (obrigatorio com o Garage)
  --notify-from e-mail    remetente dos avisos (um remetente validado na Brevo)
  --notify-to e-mails     destinatarios dos avisos, separados por virgula;
                          vazio desliga. A chave fica no secret brevo_api_key

Os avisos sao e-mails pela Brevo quando um deploy automatico falha de vez
(sem nova tentativa marcada) ou quando o backup automatico nao da certo.

Exemplos:
  cais setup config --email voce@exemplo.com.br --github-app-id 123456
  cais setup config --tls selfsigned --test-domain trd.localhost   # teste no PC
  cais setup secret cloudflare_dns_token        # cola o token (sem eco)
  cais setup config --dns cloudflare --wildcards dev.exemplo.com.br && cais service proxy on
  cais setup config --http-port 8080 --https-port 8443 && cais service proxy on
  cais setup config --http-port 8080 --https-port 8443 --behind-proxy   # atras do nginx`},
		{name: "setup secret", usage: "setup secret <nome>", short: "grava um secret informado (le do stdin), ex: github_app_key", long: `
No terminal le sem eco; com stdin redirecionado, le o arquivo.

Exemplo:
  cais setup secret github_app_key < chave.pem
  cais setup secret brevo_api_key            # cola a chave xkeysib-...`},
		{name: "setup notify-test", usage: "setup notify-test", short: "manda um e-mail de teste pros destinatarios dos avisos", long: `
Usa o remetente e os destinatarios da config (cais setup config
--notify-from --notify-to) e a chave da Brevo (cais setup secret
brevo_api_key). Se a Brevo recusar, o motivo aparece aqui.`},
		{name: "setup github-connect", usage: "setup github-connect [-org ORG]", short: "cria o GitHub App pelo navegador e grava o App ID e a chave", long: `
Mostra um link: ele abre o GitHub com o app do cais ja preenchido (privado,
so le o codigo, sem webhook), na sua conta ou na organizacao do -org. Depois
do Create GitHub App, a pagina mostra um codigo: cole aqui. O cais troca o
codigo (vale 1 hora, uma vez) pelo App ID e a chave e grava os dois. Falta
instalar o app nos repositorios: o link sai no fim. O mesmo pela TUI:
Setup > Geral > Conectar ao GitHub.

Flags:
  -org ORG   organizacao dona do app (padrao: a sua conta)`},
		{name: "setup github-test", usage: "setup github-test", short: "confere o GitHub App salvo e diz onde ele esta instalado", long: `
Usa o App ID da config e a chave (cais setup secret github_app_key). Se o
GitHub recusar, o motivo aparece aqui; nao abre nenhum repositorio.`},
	}},
	{title: "Servicos (nada sobe sem ser ligado):", cmds: []command{
		{name: "service", usage: "service <nome> on|off|start|stop|restart|version|port", short: "liga/desliga, inicia/para, reinicia, troca a versao ou a porta", long: `
Ligar gera os secrets que faltam, grava o compose e sobe o servico (e
mostra o progresso, tambem na TUI aberta). "on" num servico ja ligado
aplica nele a config salva no Setup. Desligar derruba os containers e
preserva os volumes (os dados); ligar de novo traz tudo de volta.

start, stop e restart so mexem nos containers de um servico ligado:
parado, ele continua ligado na config e volta no start (ou no proximo
"on"). Parar o postgres ou o mysql derruba os apps que usam o banco e faz
o backup falhar ate ele voltar.

O proxy (Traefik) publica os apps com HTTPS: sem ele, app com dominio nao
sobe. O Garage precisa do proxy ligado.

version mostra a versao (tag da imagem) do postgres, mysql ou garage;
com uma tag, grava e, ligado, aplica: baixa a imagem e recria o container
(os apps perdem o banco por alguns segundos). padrao volta pra do cais.
Os dados no volume nao voltam, entao o cais recusa: versao mais velha que
a do ar, outra major do Postgres (precisa de pg_upgrade ou dump e
restore) e outra major do Garage (garage migrate). O mesmo na TUI: aba
Infra, no servico, campo Versao.

port mostra a porta do postgres ou do mysql no loopback da VPS (a do
tunel SSH; padrao 5432 e 3306); com uma porta, grava e, ligado, aplica
(recria o container). Serve quando a padrao ja esta ocupada na VPS (ex:
um banco de fora do cais publicado nela). Os apps nao mudam: chegam em
postgres:5432 e mysql:3306 pela rede do banco. padrao volta pra do cais.
Na TUI: aba Infra, no banco, campo Porta.

Exemplos:
  cais service proxy on
  cais service postgres on
  cais service postgres restart
  cais service postgres version 18-3.6-alpine
  cais service mysql version padrao
  cais service mysql port 3307
  cais service garage off`},
	}},
	{title: "Bancos (no Postgres/MySQL da infra):", group: "db", cmds: []command{
		{name: "db create", usage: "db create postgres|mysql <nome> [-extensions postgis] [-import]", short: "database e usuario com senha nova (vazio ou importado)", long: `
Cria o database e um usuario de mesmo nome, que so acessa esse database. A
senha fica guardada no cais e chega no app pelas variaveis ao ligar o banco
(cais app db). Nome: minusculas, numeros e _, ate 32.

Com -import, o database novo ja nasce com o conteudo de um banco em outro
servidor: o cais pede a string de conexao (sem eco; ou le do stdin) e copia
tudo com pg_dump/mysqldump, de dentro do container do banco. No Postgres as
tabelas passam a ser do usuario do app; no MySQL o DEFINER das views e
triggers vira o do cais. Se a copia falhar, o database novo e apagado.

  postgres://usuario:senha@host:5432/banco?sslmode=require
  mysql://usuario:senha@host:3306/banco

O servidor de origem tem que aceitar conexao vinda do IP desta VPS. A
origem so e lida (nada muda nela). Banco no proprio servidor: use o IP dele
na rede do docker (ex: 172.17.0.1), nao localhost.

Flags:
  -extensions lista   extensoes do Postgres, separadas por virgula:
` + wrapList(databases.Extensions, 22, 78) + `
  -import             importa de outro servidor (pede a string de conexao)

Exemplos:
  cais db create postgres portal -extensions postgis
  cais db create mysql estoque -import
  cais app db portal postgres/portal      # liga ao app`},
		{name: "db list", usage: "db list", short: "databases criados pelo cais: variaveis, espaco e app"},
		{name: "db credentials", usage: "db credentials postgres|mysql <nome>", short: "usuario, senha, URL e o tunel SSH pra conectar no database", long: `
Mostra a credencial do database (a mesma que o app recebe ao ligar o banco)
com o endereco do loopback da VPS e o comando do tunel SSH, pra conectar do
seu computador com o DBeaver, o TablePlus, o psql. A senha aparece na tela.
O mesmo na TUI: aba Infra, card do banco, botao credenciais na lista.

O tunel precisa de um usuario comum da VPS: o usuario cais nao abre tunel.

Exemplos:
  cais db credentials postgres loja
  ssh cais@vps db credentials mysql blog`},
		{name: "db console", usage: "db console postgres|mysql [database]", short: "abre o psql ou o mysql, como administrador", long: `
Abre o cliente do banco neste terminal, dentro do container (psql como o
usuario postgres; mysql como root), no database pedido ou no padrao. Sai
com \q, exit ou ctrl+d. O mesmo na TUI: aba Infra, card do banco, botao
psql ou mysql.

Precisa de um terminal: pelo ssh, use -t.

Exemplos:
  cais db console postgres
  cais db console postgres loja
  ssh -t cais@vps db console mysql`},
		{name: "db restore", usage: "db restore postgres|mysql <nome> -yes < arquivo", short: "substitui o database pelo conteudo de um arquivo de dump", long: `
Apaga o database (as conexoes abertas caem), recria com o mesmo usuario e
senha (o app nao muda nada) e restaura o dump lido da entrada. Aceita o SQL
do pg_dump/mysqldump e o formato custom do pg_dump (-Fc), comprimidos com
gzip ou nao. No Postgres tudo passa a ser do usuario do app; o custom sai
sem dono e sem GRANT, mas o SQL tem que vir com --no-owner --no-privileges.
No MySQL o DEFINER das views e triggers vira o do cais.

O database tem que existir no cais (cais db create). Nao tem volta: o
conteudo atual some. A entrada e o arquivo, entao confirme com -yes. Pare o
app antes (cais app stop) pra ele nao gravar no meio.

Flags:
  -yes   confirma que o database sera substituido

Exemplos:
  cais db restore postgres loja -yes < loja.dump
  cais db restore mysql blog -yes < blog.sql.gz
  ssh cais@vps db restore postgres loja -yes < loja.dump
  cais -r prod db restore postgres loja -yes < loja.dump   # do seu computador`},
		{name: "db delete", usage: "db delete postgres|mysql <nome> [-yes]", short: "apaga o database e o usuario (nao pode estar ligado a app)", long: `
Apaga todos os dados do database, o usuario e a senha guardada. Nao tem
volta. Recusa se algum app ainda usa o banco: desligue antes com
"cais app db <app> off postgres/<nome>". Pede o nome digitado pra confirmar.

Flags:
  -yes   nao pede confirmacao`},
	}},
	{title: "Buckets (no Garage da infra):", group: "bucket", cmds: []command{
		{name: "bucket create", usage: "bucket create <nome> [-import]", short: "bucket e uma chave so dele (guardada no cais)", long: `
Cria o bucket (privado) e uma chave com leitura, escrita e dono so nele. A
chave fica guardada no cais e chega no app pelas variaveis ao ligar o bucket
(cais app bucket). Nome: 3 a 63 letras minusculas, numeros e -.

Com -import, o bucket nasce com os arquivos de um bucket de outro S3 (pede
o endereco sem eco: https://chave:segredo@host:porta/bucket, com
?region=... se a origem tiver regiao propria). Origem que e um container
desta VPS: o nome dele e a porta interna (http://meu-minio-1:9000/fotos).
Se a copia falha, o bucket novo e apagado.

Os arquivos dos buckets entram no backup do cais (cais backup volumes).

Flags:
  -import   copia os arquivos de um bucket de outro S3 (pede o endereco)

Exemplos:
  cais bucket create portal-fotos
  cais bucket create sinalronda -import
  cais app bucket portal portal-fotos     # liga ao app`},
		{name: "bucket list", usage: "bucket list", short: "buckets criados pelo cais: variaveis, espaco e app"},
		{name: "bucket import", usage: "bucket import <bucket>", short: "copia pro bucket os arquivos de um bucket de outro S3", long: `
Copia pra um bucket do cais que ja existe todos os arquivos de um bucket de
outro S3 (pede o endereco sem eco, como no create -import:
https://chave:segredo@host:porta/bucket, com ?region=... se precisar). A
origem so e lida. Os arquivos do bucket ficam; um com o mesmo caminho e
trocado pelo da origem (quando muda). Se a copia falha no meio, o que veio
fica: rodar de novo copia so o que falta.

Exemplos:
  cais bucket import portal-fotos
  echo "$ORIGEM" | cais bucket import portal-fotos   # endereco pelo stdin`},
		{name: "bucket export", usage: "bucket export <bucket>", short: "copia os arquivos do bucket pra um bucket de outro S3 (ex: R2)", long: `
O inverso do import: copia todos os arquivos de um bucket do cais pra um
bucket de outro S3 (pede o endereco sem eco, no mesmo formato:
https://chave:segredo@host:porta/bucket?region=...). O bucket do cais so e
lido. O bucket de destino ja tem que existir. La, nada e apagado; um
arquivo com o mesmo caminho e trocado (quando muda). Se a copia falha no
meio, o que foi fica: rodar de novo copia so o que falta.

Cloudflare R2: https://chave:segredo@<account_id>.r2.cloudflarestorage.com/<bucket>?region=auto
(a chave e o segredo sao os do token de API S3 do R2).

Exemplos:
  cais bucket export sinalronda
  cais bucket ls -source        # confere o destino depois`},
		{name: "bucket ls", usage: "bucket ls <bucket> [pasta] [-r] [-n N] [-source]", short: "arquivos de uma pasta do bucket (do cais ou de outro S3)", long: `
Lista uma pasta do bucket: tamanho, data e caminho de cada arquivo, e as
subpastas (terminadas em /). Com -source, le um bucket de outro S3 (pede o
endereco sem eco) e o primeiro argumento ja e a pasta: serve pra conferir a
origem antes do import.

Flags:
  -r        todos os arquivos abaixo da pasta
  -n N      maximo de itens (padrao 100, ate 1000)
  -source   bucket de outro S3, em vez de um do cais

Exemplos:
  cais bucket ls portal-fotos
  cais bucket ls portal-fotos uploads/2024 -r
  cais bucket ls -source uploads`},
		{name: "bucket cat", usage: "bucket cat <bucket> <arquivo> [-max N] [-source]", short: "um arquivo de texto do bucket (do cais ou de outro S3)", long: `
Mostra o comeco de um arquivo de texto (UTF-8) do bucket: ate 64 KiB, ou
-max (ate 512 KiB). Arquivo que nao e texto (imagem, PDF) mostra so o tipo e
o tamanho. Com -source, le de outro S3 (pede o endereco sem eco) e o unico
argumento e o arquivo.

Flags:
  -max N    maximo lido, em bytes (padrao 65536, ate 524288)
  -source   bucket de outro S3, em vez de um do cais

Exemplos:
  cais bucket cat portal-fotos config/site.json
  cais bucket cat -source leia-me.txt`},
		{name: "bucket delete", usage: "bucket delete <nome> [-yes]", short: "apaga o bucket (vazio) e a chave (nao pode estar ligado a app)", long: `
O Garage so apaga bucket vazio. Recusa se algum app ainda usa o bucket:
desligue antes com "cais app bucket <app> off <nome>". Pede o nome digitado
pra confirmar.

Flags:
  -yes   nao pede confirmacao`},
	}},
	{title: "Nginx da VPS (migracao, com o proxy do cais atras dele):", group: "nginx", cmds: []command{
		{name: "nginx list", usage: "nginx list", short: "dominios dos apps e como cada um esta no nginx"},
		{name: "nginx publish", usage: "nginx publish <dominio>", short: "leva o dominio pro cais no nginx (site, certificado, reload)", long: `
So com o proxy do cais atras do nginx da VPS (Infra > proxy > Portas: Outro
proxy). Escreve o site do dominio no nginx repassando pro Traefik, emite o
certificado do nginx com o certbot se ainda nao ha e recarrega. O site
antigo do dominio fica em /etc/nginx/sites-available/<dominio>.conf.antes-do-cais.
Se o nginx -t recusa ou o certbot falha, o site anterior volta. Qualquer
dominio com o DNS na VPS; o que nenhum app do cais atende ainda e
publicado com aviso (o Traefik responde 404 ate o deploy).

O dominio tem que ser de um app do cais no ar (ou o do S3): faca o deploy
do app, importe os dados e depois publique.

Exemplos:
  cais nginx list
  cais nginx publish loja.exemplo.com.br`},
	}},
	{title: "Backup (bancos, buckets, volumes e estado, criptografado, pro Google Drive ou OneDrive):", group: "backup", cmds: []command{
		{name: "backup status", usage: "backup status", short: "configuracao, proximo e ultimo backup", long: `
Mostra a configuracao, o proximo e o ultimo backup, e os volumes que ficam
de fora.`},
		{name: "backup provider", usage: "backup provider google|onedrive", short: "escolhe o destino: Google Drive ou OneDrive pessoal", long: `
O login de cada destino fica guardado: voltar pro outro nao pede login de
novo. Nao ha nada pra criar no Google Cloud nem no Azure: o cais ja vem com
o app dele nos dois. Os backups ja feitos ficam onde estao; files, restore e a
retencao olham so o destino atual.`},
		{name: "backup login", usage: "backup login", short: "conecta o destino (um codigo pra digitar em outro aparelho)", long: `
Mostra um endereco (google.com/device ou microsoft.com/link) e um codigo:
abra em qualquer aparelho, entre na conta e digite o codigo. O cais usa o
app dele: no Google so o escopo drive.file (os arquivos que ele cria); no
OneDrive so a pasta do app (Aplicativos/cais).`},
		{name: "backup logout", usage: "backup logout", short: "desconecta o destino (os backups ficam la)"},
		{name: "backup key", usage: "backup key [-yes]", short: "gera a chave e mostra a privada uma vez", long: `
A publica fica na config e criptografa os backups; a privada aparece so
agora e nao fica na VPS: guarde num gerenciador de senhas. Sem ela nenhum
backup abre. Trocar a chave nao reabre os backups antigos (eles continuam com
a privada anterior).`},
		{name: "backup schedule", usage: "backup schedule HH:MM|off [-days 30]", short: "horario diario (fuso da VPS) e retencao", long: `
O backup roda todo dia no horario; se a VPS estava desligada na hora, roda
assim que o daemon subir. Os backups mais velhos que -days dias saem do
destino (o mais novo fica sempre). "off" deixa so o backup manual.

Exemplo:
  cais backup schedule 03:00 -days 30`},
		{name: "backup now", usage: "backup now", short: "faz um backup agora"},
		{name: "backup volumes", usage: "backup volumes [on|off <volume>]", short: "volumes dos apps e buckets: tamanho e o que entra no backup", long: `
Todos entram; "off" tira um (cache, dado que o app baixa de novo). Os buckets
do Garage entram ou saem juntos, com o nome garage.

So os arquivos que mudaram sobem a cada backup. O app fica pausado enquanto
o que ele gravou nos ultimos minutos e copiado (segundos, normalmente); o
resto e copiado com ele no ar.

Exemplos:
  cais backup volumes
  cais backup volumes off clima_cache`},
		{name: "backup files", usage: "backup files", short: "lista os backups no destino"},
		{name: "backup restore", usage: "backup restore <backup> -key <arquivo> [item ...] [-yes]", short: "devolve bancos e volumes ao estado do backup", long: `
Sem itens, so lista o que o backup tem. Cada item e substituido pelo do
backup:
  postgres/<db>, mysql/<db>   o database e apagado (as conexoes caem) e
                              recriado com o mesmo usuario e senha
  volumes/<app>               todos os volumes do app; ele para so na troca
  volumes/garage              todos os buckets, com as chaves de entao
O database ou o app tem que existir no cais. A chave privada so passa pela
memoria do daemon.

Exemplos:
  cais backup files
  cais backup restore cais-vps-2026-11-13_0300.tar.gz.age -key chave.txt
  cais backup restore cais-vps-2026-11-13_0300.tar.gz.age -key chave.txt postgres/loja volumes/loja`},
		{name: "backup recover", usage: "backup recover [<backup> [<pasta>]] -key <arquivo> [-yes]", short: "monta numa VPS nova tudo o que o backup tem", long: `
Pra quando a VPS se perdeu. Numa VPS nova, com o cais instalado e mais nada:

  cais backup provider onedrive      # so se os backups estao no OneDrive
  cais backup login                  # a mesma conta dos backups
  cais backup recover                # lista os backups da conta
  cais backup recover <backup> -key chave.txt

Devolve o estado do cais (apps, variaveis, senhas), os buckets e os
certificados, sobe a infra, devolve os bancos e os volumes e faz o deploy de
cada app no commit que estava no ar. Um app so sobe depois de os dados dele
voltarem. Interrompido ou com erro, rodar de novo continua de onde parou.

Recusa uma VPS que ja tem apps, bancos ou infra. Ficam por sua conta o DNS
dos dominios e a seguranca da VPS (cais host harden).

Flags:
  -key arquivo   a chave privada do backup (sem ela, pede sem eco)
  -yes           nao pede confirmacao`},
		{name: "backup open", usage: "backup open <arquivo> -key <arquivo> -to <pasta>", short: "extrai um backup baixado (sem o daemon, ate numa VPS nova)", long: `
Abre um backup baixado do Drive (ou OneDrive) numa pasta: os dumps (postgres/, mysql/) e
o estado do cais (state/etc = /etc/cais, state/data = /var/lib/cais, com os
secrets). Os volumes saem em volumes/<app>/<volume> se os pacotes deles
(dados-*.tar.gz.age, na mesma pasta da nuvem) estiverem junto do backup; sem
eles, diz quais baixar. Pra montar uma VPS nova, use cais backup recover.`},
	}},
	{title: "Apps (repositorio no GitHub com o compose de producao pronto):", group: "app", cmds: []command{
		{name: "apps", usage: "apps", short: "lista os apps e o estado dos containers"},
		{name: "app create", usage: "app create <nome> <dono/repo> [-branch b] [-compose arquivo] [-promote-to app] [-auto on]", short: "cadastra o app (nao faz deploy)", long: `
O repositorio pode vir como dono/repo ou link do GitHub. O codigo e baixado
pelo GitHub App do cais. Nome do app: minusculas, numeros e -.

Flags:
  -branch branch     branch do deploy (padrao: a principal do repositorio)
  -compose arquivo   compose de producao, a partir da raiz (padrao docker-compose.yml)
  -promote-to app    o app novo e a homologacao deste (mesmo repositorio): o
                     commit validado nele vai pra producao com cais app promote
  -auto on           deploy automatico a cada commit novo na branch

Exemplos:
  cais app create portal Trd-System/portal-web -branch main -compose docker-compose.cais.yml
  cais app create portal-homolog Trd-System/portal-web -branch homolog \
      -compose docker-compose.homolog.yaml -promote-to portal -auto on
  cais app guide portal                 # como escrever o compose`},
		{name: "app set", usage: "app set <nome> [-repo r] [-branch b] [-compose f] [-promote-to app|off] [-auto on|off]", short: "troca repositorio, branch, compose, producao (homolog)\ne deploy automatico", long: `
So muda o que vier nas flags; vale no proximo deploy.

-repo: o repositorio mudou de dono (outra organizacao) ou de nome. A
homologacao do app (mesmo repositorio) vai junto. O GitHub App do cais
precisa estar instalado no dono novo (cais setup github-test).

Deploy automatico: o daemon consulta o GitHub a cada minuto (nenhuma porta
abre) e faz o deploy quando a branch ganha um commit novo. Um commit que
falhou nao e tentado de novo; o proximo commit sim.

Combinacoes comuns:
  so producao, manual             (padrao)
  so producao, automatica         cais app set portal -auto on
  homolog automatica, promocao manual
                                  cais app set portal-homolog -auto on
  homolog automatica e producao automatica no merge na main
                                  cais app set portal-homolog -auto on
                                  cais app set portal -auto on   (branch main)

Exemplos:
  cais app set portal-homolog -promote-to portal
  cais app set portal -auto off
  cais app set portal -repo Trd-System/portal-web`},
		{name: "app promote", usage: "app promote <homologacao> [-yes]", short: "sobe na producao o commit validado na homologacao", long: `
Sobe na producao o commit que esta no ar (e de pe) na homologacao, pelo
deploy normal: build com a versao atual no ar e, se falhar, a anterior volta.

Vale pra homologacao na mesma branch da producao (um commit a frente) ou numa
branch propria: o commit validado tem que estar na branch da producao (faca o
merge antes; squash merge tambem vale, pelo conteudo). Assim um deploy futuro
da branch nao desfaz a promocao.

Flags:
  -yes   aceita voltar a producao pra um commit mais velho

Exemplos:
  cais app promote portal-homolog`},
		{name: "app deploy", usage: "app deploy <nome> [-ref <branch ou commit>]", short: "baixa o commit, build com a versao no ar, sobe;\nse o up falhar, a versao anterior volta", long: `
Recusa compose fora do formato do cais antes do build, dizendo o motivo.

Flags:
  -ref ref   branch ou commit (padrao: o mais novo da branch do app)

Exemplos:
  cais app deploy portal
  cais app deploy portal -ref 1910cca`},
		{name: "app history", usage: "app history <nome>", short: "os ultimos deploys: quando, commit, origem e resultado"},
		{name: "app rollback", usage: "app rollback <nome> [commit]", short: "volta pra um deploy anterior que deu certo (sem build)", long: `
Sem commit, volta pro deploy anterior ao que esta no ar. O commit tem que
estar no historico (cais app history) com deploy que deu certo; pra qualquer
outro, use cais app deploy -ref.

Os ultimos 5 deploys que deram certo guardam as imagens: a volta nao refaz o
build e passa pela troca sem queda. As variaveis e os secrets sao os de
agora. Com deploy automatico ligado, ele espera um commit novo na branch (o
que estava no ar antes do rollback nao sobe sozinho).

Exemplos:
  cais app rollback portal
  cais app rollback portal 1910cca`},
		{name: "app guide", usage: "app guide <nome>", short: "modelo de compose: labels do Traefik, redes, cais run"},
		{name: "app env", usage: "app env <nome> [VAR=valor... | VAR] [-unset VAR,...] [-import arquivo.env] [-show]", short: "mostra ou muda as variaveis (senhas inclusive);\nVAR sozinho le o valor sem eco", long: `
Sem mudancas, mostra os nomes (-show mostra os valores). Todas as variaveis,
senhas e chaves inclusive, chegam no processo do app pelo cais run (veja
cais app guide): nada vai pro docker inspect. Valem no proximo deploy.

VAR sozinho (sem =) pede o valor sem eco, ou le do stdin: senha fora do
historico do shell, ou um valor com varias linhas (chave PEM, JSON).

Flags:
  -unset VAR,...      remove as variaveis
  -import arquivo     junta um .env (- le do stdin); a que ja existe recebe o valor novo
  -show               mostra os valores

Exemplos:
  cais app env portal
  cais app env portal NODE_ENV=production DOMINIO=portal.exemplo.com
  cais app env portal JWT_SECRET                  # pede o valor sem eco
  cais app env portal FIREBASE_KEY < chave.json
  cais app env portal -unset TESTE
  cais app env portal -import .env.producao`},
		{name: "app db", usage: "app db <nome> [postgres/<db> | off postgres/<db>]", short: "bancos da infra do app: o deploy entrega as variaveis\nPOSTGRES_<DB>_USER, _PASS e _URL", long: `
Sem banco, mostra os ligados. O database tem o nome do usuario; a URL vem
pronta (postgres://...@postgres:5432/<db>, ou mysql:3306). Desligar nao apaga
o database.

Exemplos:
  cais app db portal postgres/portal
  cais app db portal off postgres/portal`},
		{name: "app bucket", usage: "app bucket <nome> [<bucket> | off <bucket>]", short: "buckets do app: o deploy entrega as variaveis\nS3_<BUCKET>_ACCESS_KEY, _SECRET_KEY e _ENDPOINT", long: `
Sem bucket, mostra os ligados. O - do nome do bucket vira _ nas variaveis.
Endpoint http://garage:3900, regiao garage, path-style, na rede
garage_network. Desligar nao apaga o bucket.

Exemplos:
  cais app bucket portal portal-fotos
  cais app bucket portal off portal-fotos`},
		{name: "app restart", usage: "app restart <nome> [service]", short: "reinicia o app (ou um service)"},
		{name: "app stop", usage: "app stop <nome>", short: "para o app sem apagar nada", long: `
Volta com: cais app restart <nome>`},
		{name: "app logs", usage: "app logs <nome> <container>", short: "ultimas linhas do log", long: `
O nome do container aparece em "cais apps" (ex: portal-web-1). Com deploy, o
log do deploy em andamento ou do ultimo: os passos e a saida do build (o
mesmo na TUI: aba Apps, secao Logs, seletor Log).`},
		{name: "app shell", usage: "app shell <nome> [service]", short: "shell interativo (bash ou sh) num container do app", long: `
Abre o bash do container (ou o sh, se nao tiver bash) neste terminal, como
um docker exec -it. Sai com exit ou ctrl+d. Sem o service, vale quando o
app tem um container so rodando; com varios, diga qual (o service do
compose, ex: web, ou o nome do container). Imagem sem shell (distroless,
scratch) nao abre. O mesmo na TUI: aba Apps, secao Logs, botao Shell.

Precisa de um terminal: pelo ssh, use -t.

Exemplos:
  cais app shell loja
  cais app shell loja worker
  ssh -t cais@vps app shell loja`},
		{name: "app delete", usage: "app delete <nome> [-volumes] [-yes]", short: "exclui o app (containers, imagens, codigo, variaveis,\nsecrets); -volumes apaga tambem os dados. O database\nda infra fica", long: `
Pede o nome digitado pra confirmar. Bancos e buckets da infra ficam.

Flags:
  -volumes   apaga tambem os volumes do compose (os dados)
  -yes       nao pede confirmacao`},
	}},
}

// wrapList escreve os itens separados por virgula, com recuo, em linhas de
// ate width colunas.
func wrapList(items []string, indent, width int) string {
	var lines []string
	line := strings.Repeat(" ", indent)
	for i, it := range items {
		if i < len(items)-1 {
			it += ","
		}
		if len(line)+len(it)+1 > width && strings.TrimSpace(line) != "" {
			lines = append(lines, strings.TrimRight(line, " "))
			line = strings.Repeat(" ", indent)
		}
		line += it + " "
	}
	return strings.Join(append(lines, strings.TrimRight(line, " ")), "\n")
}

// overview e o cais help: todos os comandos com o resumo.
func overview() string {
	var b strings.Builder
	b.WriteString("cais -- painel da VPS\n")
	for _, s := range sections {
		writeSection(&b, s)
	}
	b.WriteString("\nDetalhes de um comando: cais <comando> -h (ex: cais app deploy -h).\n" + socketNote + "\n")
	return b.String()
}

func writeSection(b *strings.Builder, s section) {
	b.WriteString("\n" + s.title + "\n")
	for _, c := range s.cmds {
		usage := strings.TrimSpace("cais " + c.usage)
		lines := strings.Split(c.short, "\n")
		if len(usage) <= 33 {
			fmt.Fprintf(b, "  %-34s %s\n", usage, lines[0])
			lines = lines[1:]
		} else {
			fmt.Fprintf(b, "  %s\n", usage)
		}
		for _, l := range lines {
			if strings.HasPrefix(l, "    ") {
				fmt.Fprintf(b, "  %s\n", l) // flags listadas embaixo do uso
				continue
			}
			fmt.Fprintf(b, "%37s%s\n", "", l)
		}
	}
}

// helpFor e o -h de um comando ("app deploy"), de um grupo ("app") ou, se
// nao achar, o cais help inteiro.
func helpFor(name string) string {
	name = strings.TrimSpace(name)
	for _, s := range sections {
		if s.group != "" && s.group == name {
			var b strings.Builder
			writeSection(&b, s)
			fmt.Fprintf(&b, "\nDetalhes: cais %s <comando> -h.\n%s\n", s.group, socketNote)
			return strings.TrimPrefix(b.String(), "\n")
		}
		for _, c := range s.cmds {
			if c.name == name && c.name != "tui" {
				var b strings.Builder
				fmt.Fprintf(&b, "Uso: cais %s\n\n", c.usage)
				var parts []string
				for _, l := range strings.Split(c.short, "\n") {
					if !strings.HasPrefix(l, "    ") { // flags: ficam no long
						parts = append(parts, l)
					}
				}
				short := strings.Join(parts, "\n")
				b.WriteString(strings.ToUpper(short[:1]) + short[1:] + ".\n")
				if c.long != "" {
					b.WriteString(c.long + "\n")
				}
				b.WriteString("\n" + socketNote + "\n")
				return b.String()
			}
		}
	}
	return overview()
}

// usageOf e a linha de uso de um comando, pras mensagens de erro.
func usageOf(name string) string {
	for _, s := range sections {
		for _, c := range s.cmds {
			if c.name == name {
				return "cais " + c.usage
			}
		}
	}
	return "cais " + name
}

// groupError e o erro de subcomando faltando ou desconhecido, com os
// comandos do grupo.
func groupError(group, sub string) error {
	if sub == "" {
		return fmt.Errorf("falta o comando de %s\n\n%s", group, helpFor(group))
	}
	return fmt.Errorf("comando desconhecido: %s %s\n\n%s", group, sub, helpFor(group))
}
