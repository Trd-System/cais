# Bancos e storage

Databases no Postgres/MySQL compartilhados (vazios ou importados de outro servidor) e buckets S3 no Garage.

## Databases

Cada app usa um database proprio no banco compartilhado (o compose de
producao nao declara banco; o de desenvolvimento pode). Crie na aba **Infra**
(card do Postgres/MySQL, secao **Geral**: **Novo banco**) ou pelo CLI:

```sh
cais db create postgres meu_app -extensions postgis
cais db list
```

O cais cria o database e um usuario de mesmo nome com senha nova, que so
acessa esse database. A senha fica guardada no cais; `cais db list` mostra
cada database com as variaveis que o app recebe, o app ligado e o espaco
ocupado.

### Ver as credenciais

Pra conectar com um cliente no seu computador (DBeaver, TablePlus, psql), use
o botao **credenciais** do database na lista (aba **Infra**, card do banco; `/`
busca na lista pelo nome ou pelo app ligado) ou:

```sh
cais db credentials postgres meu_app
```

Mostra host, porta, database, usuario, senha, a URL pronta e o comando do
tunel SSH. Na TUI, clicar num valor copia ele e arrastar copia um trecho. Se
nao colar (o Terminal do macOS nao deixa a TUI copiar pelo SSH), o botao
**Selecionar** (ou `ctrl+t`) mostra os valores em texto puro: selecione com o
mouse e copie com `cmd+c` (`ctrl+shift+c` no Linux). O banco so escuta no loopback da VPS:
abra o tunel com o seu usuario da VPS (o usuario `cais` nao abre tunel) e
conecte em `127.0.0.1`. Nao existe pelo MCP: a senha nao passa pela IA.

## Importar um banco de outro servidor

Em vez de nascer vazio, o database pode nascer com o conteudo de um banco
que ja existe em outro lugar (a VPS antiga, um RDS, o Supabase). No campo
**Importar de** do Novo banco, ou pelo CLI:

```sh
cais db create postgres loja -import   # pede a string de conexao, sem eco
echo "$URL" | cais db create mysql blog -import
```

```
postgres://usuario:senha@host:5432/banco?sslmode=require
mysql://usuario:senha@host:3306/banco
```

- O dump (`pg_dump`/`mysqldump`) roda dentro do container do banco do cais e
  vai direto pro restore, sem passar pelo disco. A origem so e lida.
- No Postgres o dump sai sem dono e sem GRANT e, no fim, tudo (schemas,
  tabelas, sequences, views, funcoes, tipos) passa a ser do usuario do app.
  Extensoes do dump sao criadas como superusuario (a imagem e a do PostGIS).
- No MySQL o `DEFINER` das views, triggers e rotinas da origem e tirado (o
  usuario de la nao existe aqui).
- Se a copia falha (senha, rede, extensao que nao existe aqui), o database
  novo e apagado: nada fica pela metade. Nome que ja existe na instancia sem
  ter sido criado pelo cais e recusado.
- A senha da origem vai pro dump pelo stdin: nao aparece no `ps`, no log nem
  no estado. Senha com `@ : / #` pode ir como esta, sem codificar.
- A origem tem que aceitar conexao vinda do IP desta VPS. Banco na propria
  VPS: use o IP dela na rede do docker (ex: `172.17.0.1`), nao `localhost`.
- O `pg_dump` do cais e o do Postgres 18: le servidores ate a versao 18.
- Importar nao e oferecido pelo MCP: a string de conexao tem a senha da
  origem, e ela nao passa pela IA.

## Restaurar de um arquivo de dump

Um database que ja existe no cais pode ser substituido pelo conteudo de um
arquivo (o dump do banco local, de outro servidor sem acesso pela rede).
O arquivo vai pela entrada do comando:

```sh
cais db restore postgres loja -yes < loja.dump                 # na VPS
ssh cais@vps db restore postgres loja -yes < loja.dump         # do seu computador
cais -r prod db restore postgres loja -yes < loja.dump         # com cais remote add
```

- Aceita o formato custom do `pg_dump` (`-Fc`), o SQL do `pg_dump` e do
  `mysqldump`, e qualquer um deles comprimido com gzip. O formato tar do
  `pg_dump` e recusado.
- O database e apagado (as conexoes abertas caem) e recriado com o mesmo
  usuario e senha: o app nao muda nada. O conteudo atual some e nao tem
  volta, por isso o `-yes`. Pare o app antes (`cais app stop`) pra ele nao
  gravar no meio, e inicie de novo depois.
- No Postgres tudo passa a ser do usuario do app. O formato custom entra sem
  dono e sem GRANT e numa transacao so (um erro deixa o database vazio). O
  SQL tem que ter sido gerado com `pg_dump --no-owner --no-privileges`: com
  os donos da origem ele para no primeiro `OWNER TO`.
- No MySQL o `DEFINER` das views, triggers e rotinas e tirado.
- O `pg_restore` do cais e o do Postgres 18: le dumps ate essa versao.
- Nao e oferecido pelo MCP nem pela TUI: o arquivo esta com quem roda o
  comando.

Depois ligue o database ao app (Apps -> Bancos e buckets -> Ligar banco, ou
pelo CLI):

```sh
cais app db portal postgres/portal       # liga
cais app db portal off postgres/portal   # desliga (o database fica)
cais db delete postgres portal         # apaga database e usuario (desligado de todos os apps)
```

A cada deploy o cais le a credencial guardada e o app recebe, pelo `cais run`
(veja [apps.md](apps.md#variaveis-e-o-cais-run)), as variaveis
`<ENGINE>_<DATABASE>_USER`, `_PASS` e `_URL` (ex: `POSTGRES_PORTAL_USER`,
`POSTGRES_PORTAL_PASS` e `POSTGRES_PORTAL_URL=postgres://portal:...@postgres:5432/portal`,
com a senha escapada). O database tem o nome do usuario; o app chega no banco
por `postgres:5432` (ou `mysql:3306`). Senha nova no cais vale no proximo
deploy. Enquanto o banco esta ligado, o app nao pode ter variavel com esses
nomes.

## Buckets S3 (Garage)

O Garage publica a API S3 em `https://<hosts.s3>` (o endereco do S3, no
card do Garage na aba **Infra**, ou `cais setup config --host-s3`), com
regiao `garage` e enderecamento por caminho (path-style). O Setup prepara
o layout de no unico na primeira subida; execucoes seguintes preservam o
layout. Os volumes `garage_meta` e `garage_data` persistem ao desligar.
Esse layout nao oferece redundancia entre maquinas.

Crie os buckets na aba **Infra** (card do Garage, secao **Geral**: **Novo bucket**)
ou pelo CLI. Cada bucket ganha uma chave so dele (leitura, escrita e dono),
guardada no cais:

```sh
cais bucket create portal-fotos
cais bucket list                       # variaveis, espaco e app de cada bucket
cais app bucket portal portal-fotos        # liga ao app
cais app bucket portal off portal-fotos    # desliga (o bucket e os arquivos ficam)
cais bucket delete portal-fotos          # apaga (vazio e desligado de todos os apps)
```

A cada deploy o app recebe a chave nas variaveis `S3_<BUCKET>_ACCESS_KEY`,
`_SECRET_KEY` e `_ENDPOINT` (`-` do nome vira `_`; ex: `S3_PORTAL_FOTOS_ACCESS_KEY`).
Dentro da `garage_network` o endpoint e `http://garage:3900`, regiao `garage` e
path-style. O secret RPC e o token de admin sao internos,
nao sao chaves S3.

### Importar um bucket de outro S3

Como o banco, o bucket pode nascer com os arquivos de um bucket que ja existe
(o MinIO do compose antigo, a AWS, o R2). No campo **Importar de** do Novo
bucket, ou pelo CLI:

```sh
cais bucket create sinalronda -import   # pede o endereco, sem eco
cais bucket import sinalronda           # pra um bucket que ja existe
```

```
https://chave:segredo@host:porta/bucket
http://minioadmin:segredo@meu-minio-1:9000/fotos?region=sa-east-1
```

- A copia roda num container de uma vez com o rclone (`rclone/rclone`, versao
  fixa), na rede do Garage. Todos os arquivos (com as pastas) vao pro bucket
  novo; a origem so e lida.
- Origem que e um container desta VPS: use o nome dele e a porta interna (ex:
  `http://sinalronda-storage-1:9000`). A copia entra nas redes dele sozinha,
  sem publicar porta nem ligar rede a mao. Nao use `localhost`.
- `?region=` e a regiao da origem (padrao `us-east-1`). O MinIO com
  `MINIO_REGION_NAME` recusa assinatura de outra.
- Se a copia falha (chave, regiao, bucket que nao existe), os arquivos ja
  copiados, o bucket novo e a chave dele sao apagados: nada fica pela metade,
  e o nome fica livre pra tentar de novo.
- A chave e o segredo da origem vao pro rclone pelo stdin: nao aparecem no
  `ps`, no log nem no estado. Segredo com `@ : /` pode ir como esta.
- `cais bucket import` copia pra um bucket que ja existe: os arquivos dele
  ficam e o de mesmo caminho e trocado pelo da origem. Se falha no meio, o
  que veio fica (o bucket nao e apagado) e rodar de novo copia so o que
  falta.
- Pelo MCP, a IA importa com `bucket_create` (argumento `source`) e
  `bucket_import`; o endereco vai na chamada e nao fica guardado no cais.
- O que nao vem junto: politica de acesso do bucket (o Garage nao tem leitura
  anonima) e CORS. Se o navegador envia direto pro bucket (URL assinada de
  PUT), configure o CORS com a chave do bucket, que e dona dele.

### Exportar pra outro S3 (ex: Cloudflare R2)

O inverso do import: leva os arquivos de um bucket do cais pra um bucket de
outro S3, ja criado no painel do provedor (pede o endereco, sem eco):

```sh
cais bucket export sinalronda
```

```
https://chave:segredo@<account_id>.r2.cloudflarestorage.com/<bucket>?region=auto
```

- No R2, a chave e o segredo sao os de um token de API S3 com escrita no
  bucket. O rclone usa o provedor Cloudflare: path-style, regiao `auto` e
  arquivos grandes em multipart com partes iguais.
- O bucket do cais so e lido. No destino nada e apagado: o arquivo com o
  mesmo caminho e trocado so quando mudou, e o igual e pulado. Se a copia
  falha no meio, rodar de novo copia so o que falta.
- O fim mostra os arquivos e os bytes copiados; compare com o espaco do
  `cais bucket list` e confira o destino com `cais bucket ls -source`.
- Pelo MCP: `bucket_export`.

### Ver os arquivos

Pra conferir a origem antes de importar, ou o bucket depois:

```sh
cais bucket ls portal-fotos                     # a raiz: arquivos e pastas
cais bucket ls portal-fotos uploads/2024 -r     # tudo abaixo da pasta
cais bucket cat portal-fotos config/site.json   # um arquivo de texto
cais bucket ls -source                          # a origem (pede o endereco, sem eco)
cais bucket cat -source leia-me.txt
```

O `ls` mostra ate 100 itens (`-n`, ate 1000) e o `cat` ate 64 KiB de texto
(`-max`, ate 512 KiB); arquivo que nao e texto mostra so o tipo e o tamanho.
Pelo MCP: `bucket_objects` e `bucket_read`. Apagar arquivo e com o app ou um
cliente S3.

Os bancos nunca entram na `proxy_network`.

## Console do banco (psql e mysql)

Pra rodar SQL a mao, abra o cliente do banco dentro do container, como
administrador (psql como o usuario `postgres`; mysql como `root`, com a
senha que ja esta no container). Sai com `\q`, `exit` ou ctrl+d.

- **TUI:** aba **Infra**, card do **postgres** ou do **mysql** (no ar):
  botao **psql** ou **mysql**. A TUI sai da tela enquanto o console roda e
  volta quando ele termina.
- **CLI:** `cais db console postgres [database]` ou
  `cais db console mysql [database]`. Pelo ssh, use `-t`:
  `ssh -t cais@vps db console postgres loja`.

Como o shell dos apps, quem abre e o daemon: funciona pelo usuario `cais`
do ssh, sem porta nem tunel. Nao existe pelo MCP. Pra usar um cliente
grafico (DBeaver, TablePlus), veja o acesso por tunel SSH em
[setup](setup.md#acesso-aos-bancos).

---

[Voltar pra documentacao](README.md)
