# MCP (deploy por IA)

Usar o cais pelo Claude Code (ou outro cliente MCP).

`cais mcp` expoe o cais como servidor MCP pelo stdin/stdout. Ele roda na VPS e
o cliente MCP no seu computador chama pelo SSH: a autenticacao e a sua chave
SSH e nenhuma porta nova abre.

```sh
claude mcp add -s user cais -- ssh cais@vps cais mcp     # instalado com --ssh
claude mcp add -s user cais -- ssh root@vps cais mcp     # sem o --ssh
```

`-s user` deixa o cais disponivel em todos os projetos do Claude Code (sem
ele, so no projeto atual). O ssh do MCP nao pergunta nada: entre uma vez com
`ssh cais@vps` antes, pra aceitar a chave do servidor.

## Varias VPS num MCP so

Com mais de uma VPS, o cais do SEU computador junta todas num MCP so. A lista
fica em `~/.config/cais/remotes.yaml` (no Windows,
`%AppData%\cais\remotes.yaml`; so o seu usuario le):

```sh
cais remote add prod cais@prod.tailnet.ts.net     # confere na hora (ssh ... cais version)
cais remote add dev  cais@dev.tailnet.ts.net
cais remote list
claude mcp add -s user cais -- cais mcp --remotes
```

- Toda ferramenta ganha o argumento `vps` (obrigatorio): sem ele, ou com uma
  VPS que nao existe, a chamada e recusada e a resposta lista as VPS. Assim a
  IA nao faz um deploy na VPS errada sem perceber.
- `vps_list`: cada VPS com a versao do cais e o resumo da seguranca, as com
  problema primeiro; uma fora do ar aparece com o motivo do ssh, sem segurar
  as outras.
- `security_check` sem `vps` confere todas ao mesmo tempo.
- Por baixo, cada chamada vai pro `ssh <destino> cais mcp` daquela VPS (aberto
  na primeira chamada e reaproveitado): nada novo abre na VPS e as regras sao
  as dela (nada que exclui app, banco ou bucket, seguranca so leitura).
- O ssh do MCP nao pergunta nada: a chave no ssh-agent (ou sem senha) e a
  chave do host ja aceita. O `cais remote add` avisa quando nao entra assim.

A mesma lista serve no terminal: `cais -r prod` abre a TUI da prod, e
`cais -r dev update` (ou qualquer comando) roda na dev.

Sem o cais no computador, tambem da um MCP por VPS, com um nome pra cada (as
ferramentas se repetem por VPS):

```sh
claude mcp add -s user cais-prod -- ssh cais@vps-producao cais mcp
claude mcp add -s user cais-homolog -- ssh cais@vps-homologacao cais mcp
```

As ferramentas chamam as mesmas acoes da TUI e do CLI, com as mesmas regras
(o deploy recusa compose fora do formato e diz a correcao):

- ler: `status`, `security_check`, `infra_status`, `infra_logs`, `apps_list`,
  `app_logs`, `app_guide`, `app_env_get` (so os nomes),
  `databases_list`, `buckets_list`, `app_promote_check`, `nginx_sites`,
  `database_query` (SELECT num database), `bucket_objects` e `bucket_read`
  (arquivos de um bucket do cais ou de outro S3);
- agir: `app_create`, `app_update`, `app_deploy`, `app_rollback`, `app_promote`, `app_restart`, `app_stop`,
  `app_env_set` (senhas inclusive), `database_create`, `bucket_create`
  (vazio ou copiado de outro S3), `bucket_import` (copia de outro S3 pra um bucket que ja existe),
  `bucket_export` (copia de um bucket do cais pra outro S3, ex: Cloudflare R2),
  `app_link_database`/`app_unlink_database`, `app_link_bucket`/`app_unlink_bucket`,
  `database_execute` (INSERT, UPDATE, DELETE num database),
  `nginx_publish` (migracao atras do nginx: leva um dominio
  pro Traefik, com o site antigo guardado; veja [setup](setup.md#migrar-de-um-nginx-app-por-app)).

**Com o nginx da VPS na frente**, o deploy sozinho nao publica o dominio.
Pra IA nao esquecer o `nginx_publish`, o `app_deploy`, o `app_promote` e o
`app_rollback` devolvem `next_steps` com cada dominio do app que o nginx
ainda nao repassa pro cais (o site antigo ainda atende, ou nenhum site), e o
`apps_list` traz `behind_nginx` e `nginx_pending`. Sem o nginx na frente,
nada disso aparece.

**"Esta tudo certo com a VPS?"**: o `security_check` roda a checagem de
seguranca na hora (a mesma do Checar de novo da TUI) e devolve so ela: o
resumo, os itens com problema primeiro (cada um com o conserto), o Tailscale
(conectado, nome, IP, vencimento da chave) e se ha versao nova do cais. So
le: corrigir, Preparar VPS, fechar o SSH, reiniciar e atualizar ficam na TUI
(Setup > Seguranca). O link de login do Tailscale nunca sai pelo MCP (quem o
abre poe a VPS na propria tailnet).

**Dados dos bancos**: `database_query` le e `database_execute` muda dados
de um database do cais, uma instrucao por chamada:

- so dados: SELECT, WITH, VALUES, TABLE e EXPLAIN (no MySQL tambem SHOW e
  DESCRIBE) no `database_query`; INSERT, UPDATE e DELETE (no MySQL tambem
  REPLACE) no `database_execute`. Estrutura (CREATE, ALTER, DROP, TRUNCATE,
  GRANT), varias instrucoes juntas, `SELECT ... INTO` e os comandos do psql e
  do mysql (`\!` e afins) sao recusados antes de chegar no banco;
- roda como o usuario do app (so o database dele, nunca como administrador),
  com limite de 30s; a senha vai pelo stdin, nunca na linha de comando;
- o `database_query` roda numa transacao so de leitura e devolve no maximo
  `max_rows` linhas (padrao 100, ate 1000; `truncated` diz que havia mais).
  No Postgres, um cursor traz so essas linhas, sem ler a tabela toda;
- o `database_execute` e marcado como destrutivo: o cliente de IA pede
  confirmacao antes de cada um (a nao ser que voce libere). Desfazer um erro
  e restaurar o backup diario;
- o SQL nao vai pro log do cais (pode ter dado pessoal): so o tipo, o
  database e quantas linhas.

**Arquivos dos buckets**: a IA consulta os arquivos e traz os de outro S3
(o MinIO do app antigo, AWS, R2...) sozinha:

- `bucket_objects` lista uma pasta (`path`; com `recursive`, tudo abaixo
  dela), no maximo `max_items` itens (padrao 100, ate 1000; `truncated`
  diz que havia mais), e `bucket_read` le o comeco de um arquivo (texto
  UTF-8, padrao 64 KiB, ate 512 KiB; imagem e PDF voltam so com `binary`,
  tamanho e tipo). Os dois leem um bucket do cais (`bucket`) ou de outro S3
  (`source`, o mesmo endereco da importacao):
  `https://chave:segredo@host:porta/bucket`, com `?region=...` no fim se
  precisar; um container desta VPS pelo nome (`http://minio:9000/bucket`),
  e a leitura entra nas redes dele;
- `bucket_create` com `source` cria o bucket e copia todos os arquivos (se a
  copia falha, o bucket novo e apagado); `bucket_import` copia pra um bucket
  que ja existe: os arquivos dele ficam e o de mesmo caminho e trocado pelo
  da origem (por isso e marcado como destrutivo). Se falha no meio, repetir
  copia so o que falta. O andamento aparece no `status` (`import`);
- `bucket_export` e o caminho inverso: copia de um bucket do cais pra um
  bucket de outro S3 (`destination`, no mesmo formato; no R2,
  `https://chave:segredo@<account_id>.r2.cloudflarestorage.com/<bucket>?region=auto`).
  O bucket de destino ja tem que existir. Mesmo comportamento do import: o
  bucket do cais so e lido, no destino nada e apagado, o de mesmo caminho e
  trocado so quando mudou, e repetir depois de uma falha copia so o que
  falta. Devolve `files` e `bytes` (compare com o `size` do `buckets_list`).
  No R2, o rclone usa o provedor Cloudflare: path-style, regiao `auto` e
  multipart (partes iguais) nos arquivos grandes;
- a origem so e lida, nunca muda, e a chave dela nao fica no cais (vai pelo
  stdin pro rclone, nunca pro log nem pra linha de comando); os nomes dos
  arquivos tambem nao vao pro log. Apagar arquivo nao existe no MCP.

Nada mais apaga nem o Setup: excluir app, banco ou bucket, ligar ou
desligar servico e a config da VPS ficam so na TUI e no CLI. Valores de
variavel nunca sao devolvidos (a IA ve so os nomes): a IA pode gravar uma
senha, mas nao ler.

---

[Voltar pra documentacao](README.md)
