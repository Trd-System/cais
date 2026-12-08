# Backups e disco

Backup diario criptografado pro Google Drive ou pro OneDrive (conta pessoal), restore, recuperacao da VPS inteira, e o que o cais faz pra o disco nao encher.

Todo dia no horario configurado (e no "Fazer backup agora"), o cais guarda:

- o dump de cada database criado pelo cais (`pg_dump` / `mysqldump` rodando
  dentro do container do banco, com os donos das tabelas);
- o estado do cais: `/etc/cais` e `/var/lib/cais` (apps, variaveis, senhas
  dos bancos), sem o codigo dos apps (volta no deploy) e sem os
  proprios backups.

- os volumes nomeados dos apps, os buckets do Garage e os certificados do
  proxy, so o que mudou desde o ultimo backup ([Volumes](#volumes)).

Os dumps e o estado vao num arquivo por dia; o conteudo dos volumes, em
pacotes na mesma pasta.

O arquivo (`cais-<hostname>-<data>.tar.gz.age`) e criptografado com
[age](https://age-encryption.org) pra uma chave publica e sobe pra uma pasta
`cais-backups-<hostname>` no destino escolhido (o cais guarda o id da pasta:
trocar o hostname depois nao separa os backups). A chave privada aparece uma vez
quando e gerada e **nao fica na VPS**: quem invade a VPS nao abre os backups
que ja estao na nuvem. Guarde num gerenciador de senhas; sem ela nenhum
backup abre. Os mais velhos que a retencao (padrao 30 dias) saem da nuvem; o
mais novo fica sempre. Um database ou volume que falha nao impede os outros.

## Volumes

Cada arquivo sobe uma vez: o backup do dia leva a lista dos arquivos de cada
volume, e o conteudo fica em pacotes `dados-<data>-<id>.tar.gz.age`, tambem
criptografados, que varios backups usam. Por isso **nao apague pacotes na
mao**: o cais apaga os que nenhum backup usa mais. O primeiro backup sobe
tudo; trocar a chave do backup tambem (os pacotes antigos so abrem com a
chave antiga).

Pra copia sair inteira (um SQLite no meio de uma gravacao nao serve), os
containers que usam os volumes sao pausados (`docker pause`), um app por vez.
O que esta parado ha mais de 10 minutos e copiado antes, com o app no ar, e o
envio acontece fora da pausa: ela dura o tempo de copiar o que o app acabou de
gravar. O limite e 10 minutos; se passar, o app volta, o erro aparece e vai a
copia do backup anterior. Se o daemon cair no meio, o app volta quando ele
subir. O proxy nao pausa.

`cais backup volumes` (ou o botao **Volumes** na sub-aba Backups) mostra o
tamanho de cada um. Todos entram; tire os que o app refaz sozinho:

```sh
cais backup volumes
cais backup volumes off clima_cache
cais backup volumes off garage        # os buckets, todos juntos
```

Ficam de fora: volumes em memoria (tmpfs), sockets e fifos, atributos
estendidos (xattr, ACL) e pastas da VPS montadas no app (bind). Hard links
voltam como arquivos separados. Os dados do Postgres e do MySQL da infra vao
como dump; um banco proprio do app, num volume, vai como os arquivos dele com
o container pausado (volta como depois de uma queda de energia).

## Destino: Google Drive ou OneDrive

O destino e um so por vez (`cais backup provider google|onedrive`, ou o
**Destino** no topo da sub-aba Backups). Nos dois nao ha nada pra criar: o
cais ja vem com o app dele (`cais`, da TRD System) no Google e na Microsoft,
e e so conectar. O login de cada um fica guardado: trocar e voltar nao pede
login de novo. Os backups ja feitos ficam
onde estao; `files`, `restore` e a retencao olham so o destino atual. Nos
dois, o cais so ve a pasta que ele mesmo cria, nada mais da sua nuvem.

**Google Drive** (padrao): o escopo e `drive.file`, so os arquivos que o
cais cria (a pasta `cais-backups-<hostname>`). O login e o codigo em
google.com/device.

**OneDrive** (so conta pessoal: outlook.com, hotmail.com, live.com): o
escopo e
`Files.ReadWrite.AppFolder`: os backups ficam em
`Aplicativos/cais/cais-backups-<hostname>`. O login e o codigo em microsoft.com/link. A
Microsoft troca o refresh token a cada renovacao; o cais grava o novo, entao
o login nao expira enquanto os backups rodarem (parado mais de 90 dias, pede
login de novo). Backup apagado pela retencao vai pra lixeira do OneDrive,
que se esvazia sozinha (e ocupa espaco ate la).

## Configuracao

TUI: aba Setup, sub-aba Backups, que tambem faz um backup agora e mostra o
proximo e o ultimo. Ou o CLI:

1. `cais backup provider onedrive` (so pro OneDrive; o padrao e o Google).
2. `cais backup login`: abra o endereco em qualquer aparelho e digite o
   codigo (funciona pelo SSH, nada volta colado).
3. `cais backup key`: guarde a chave privada que aparece.
4. `cais backup schedule 03:00 -days 30` (fuso da VPS). Se a VPS estava
   desligada na hora, o backup sai assim que o daemon subir. Um backup que
   nao chega na nuvem (fora do ar, rede, disco) e tentado de novo a cada
   hora ate subir, sem esperar o dia seguinte; o "Proximo" mostra a nova
   tentativa. Backup que subiu sem algum database nao repete (o database
   quebrado falharia de novo): o erro fica no ultimo backup.

O que o cais acessa e onde ficam os dados: [privacidade](privacidade.md).

## Restaurar

```sh
cais backup files                                    # backups no destino
cais backup restore <arquivo> -key chave.txt         # lista o que tem
cais backup restore <arquivo> -key chave.txt postgres/loja mysql/blog
cais backup restore <arquivo> -key chave.txt volumes/loja
cais backup restore <arquivo> -key chave.txt volumes/garage   # todos os buckets
```

O restore apaga o conteudo atual do database (as conexoes abertas caem),
recria com o mesmo usuario e senha e poe o dump. A chave so passa pela
memoria do daemon.

Os volumes de um app voltam todos juntos. Sao montados ao lado dos atuais,
conferidos pelo SHA-256, e o app para so na troca; se algo falha antes, os
dados de agora ficam como estavam. Precisa de espaco pros dois. `volumes/garage`
volta o Garage inteiro, com as chaves daquele dia: bucket criado depois some.

Pra olhar um backup fora da VPS, baixe o arquivo e extraia sem o daemon:
`cais backup open <arquivo> -key chave.txt -to /root/restore` (dumps em
`postgres/` e `mysql/`, estado em `state/etc` e `state/data`). Com os pacotes
`dados-*` na mesma pasta do arquivo, os volumes saem em
`volumes/<app>/<volume>`; sem eles, o comando diz quais baixar.

## Recuperar a VPS inteira

A VPS se perdeu. Numa nova, com o cais instalado e mais nada:

```sh
cais backup provider onedrive                  # so se os backups estao no OneDrive
cais backup login                              # a mesma conta
cais backup recover                            # lista os backups da conta
cais backup recover <backup> -key chave.txt
```

Na ordem: o estado do cais (config, apps, variaveis, senhas), os certificados
e os buckets, a infra, os bancos, os volumes e o deploy de cada app no commit
que estava no ar. Um app so sobe depois de os dados dele voltarem. Se parar no
meio (rede, um erro), rodar de novo com o mesmo backup continua de onde parou;
ate terminar, o backup automatico espera. Deploy que falha nao segura os
outros: o app e os dados ja estao la, e so fazer o deploy de novo.

Ela recusa uma VPS que ja tem apps, bancos ou infra. Fica por sua conta o que
nao e do cais: o DNS dos dominios, a seguranca da VPS (`cais host harden`,
Tailscale, chaves SSH) e o nginx da VPS, se ele ficava na frente. Se a antiga
ainda esta no ar, pare os apps dela antes: filas e robos rodariam em dobro.

A VPS nova faz os backups na pasta dela (o hostname novo) e o primeiro sobe
tudo de novo. Os da antiga ficam na conta ate voce apagar, e o
`cais backup restore` ainda abre qualquer um deles pelo nome.

## Disco

Disco cheio derruba tudo de uma vez, bancos inclusive. O cais segura o que
mais cresce:

- **cache de build**: cada `build --pull` guarda camadas novas e nada as
  apaga. O daemon limpa uma vez por dia (a primeira 10 minutos depois de
  subir): o que esta sem uso ha uma semana e, depois, o que passar de 10 GB.
  So deixa o proximo build mais lento; nenhuma imagem ou container e tocado.
- **imagens antigas**: no storage classico (overlay2) cada build deixa a
  versao anterior da imagem sem tag. Depois de cada deploy que deu certo, o
  cais remove as do app (`image prune` com o label do projeto; o que e de
  fora do cais fica). No image store do containerd (padrao do Docker novo)
  isso nao acontece.
- **logs**: o log `json-file` padrao do Docker nao tem limite. As stacks da
  infra saem com 20 MB x 5 arquivos por container, e a validacao do compose
  avisa service de app sem limite (o modelo da Ajuda ja vem com ele).

---

[Voltar pra documentacao](README.md)
