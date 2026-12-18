# Instalacao

Como instalar, atualizar e remover o cais. O caminho rapido esta no [README](../README.md#instalar).

O cais vai em dois lugares, com o mesmo `install.sh` (no Windows, o
[`install.ps1`](#no-windows)):

| Onde | Comando | O que fica |
|---|---|---|
| **VPS** | `curl ... \| sudo sh -s -- --ssh` | binario, servico (o daemon), o usuario `cais` do ssh; Docker se faltar |
| **Seu computador** (opcional) | `curl ... \| sh -s -- --client` | so o binario em `~/.local/bin`: sem sudo, sem servico, sem Docker |

No seu computador o cais so serve pra varias VPS: `cais remote add`,
`cais -r NOME` (a TUI ou um comando de uma VPS) e `cais mcp --remotes` (um MCP
so pra todas). Com uma VPS so, nao precisa: `ssh cais@vps` ja abre a TUI e
`ssh cais@vps cais mcp` e o MCP.

## Na VPS

A VPS precisa de Linux (amd64 ou arm64) com systemd. Sem Docker no Ubuntu
ou no Debian, o `install.sh` instala o Docker e o Compose pelo repositorio
oficial do Docker; em outra distro, instale antes. O `install.sh` baixa o
binario do ultimo release do GitHub: sem clone, sem Go e sem compilar nada na
VPS.

```sh
curl -fsSL https://github.com/Trd-System/cais/releases/latest/download/install.sh | sudo sh -s -- --ssh
```

O mesmo comando atualiza: baixa o release mais novo, confere o SHA-256 e
reinicia so o daemon (os containers ficam). Na mesma versao, nao faz nada.
`--version v0.3.0` instala uma versao especifica (inclusive mais velha, pra
voltar).

Depois de instalado, `cais update` faz o mesmo sem o curl e sem sudo
(`ssh cais@vps update` do seu computador): o daemon roda o `install.sh` do
release numa unidade do systemd (`cais-update`, log em
`sudo journalctl -u cais-update`), com as opcoes que ja estao no lugar, e o
comando espera ele voltar na versao nova. `cais update -version v0.3.0` vai
pra uma versao especifica. Fora do MCP: a IA nao atualiza o cais.

Instala `/usr/local/bin/cais` e o servico `cais` (a unidade do systemd vai
dentro do `install.sh`). Opcoes (passe depois do `sh -s --`):

- `--group cais`: libera o cais pra quem esta no grupo, sem sudo (cria o grupo
  e coloca nele quem rodou o sudo). Quem esta no grupo controla a VPS, como no
  grupo `docker`.
- `--ssh`: cria o usuario `cais` pro ssh, com as chaves de quem rodou o sudo
  (ou `--ssh-key arquivo.pub`). `ssh cais@vps` abre direto a TUI,
  `ssh cais@vps apps` roda um comando do cais e `ssh cais@vps cais mcp` e o
  MCP. Sem shell, sem tunel e so por chave (a config fica em
  `/etc/ssh/sshd_config.d/cais.conf`, conferida com `sshd -T` pra nao mudar o
  ssh dos outros usuarios). Implica `--group cais`.
- `--harden NOME`: VPS nova. No fim, roda o `cais host harden -user NOME`
  (admin com sudo e chave, SSH sem root e sem senha, firewall, fail2ban,
  atualizacoes); as perguntas vao pro terminal. Ver
  [Seguranca da VPS](seguranca.md).
- `--dry-run`: mostra o que faria, sem mudar nada.
- `--version vX.Y.Z`: pelo release, essa versao em vez da mais nova.
- `--uninstall`: remove o binario, o servico e o usuario `cais` do ssh;
  `/etc/cais`, `/var/lib/cais` e os containers ficam.

Depois da instalacao, numa VPS nova: `cais host harden -user deploy`
([Seguranca da VPS](seguranca.md)). Em seguida, o [Setup](setup.md).

## No seu computador (varias VPS)

Linux ou macOS (Intel ou Apple Silicon), sem sudo; o Windows esta [logo abaixo](#no-windows):

```sh
curl -fsSL https://github.com/Trd-System/cais/releases/latest/download/install.sh | sh -s -- --client
```

Baixa o binario do seu sistema, confere o SHA-256 e poe em `~/.local/bin/cais`
(ou na pasta de `CAIS_BIN_DIR`); avisa se a pasta nao estiver no PATH. Nada
roda em segundo plano. Pra atualizar, `cais update` (ou o mesmo comando de
novo): sem o daemon, ele roda o install.sh com `--client` na pasta do
binario. Deixe o cais do computador na mesma versao das VPS, ou mais novo
(as ferramentas do MCP de varias VPS vem dele). Pra remover, apague o `~/.local/bin/cais` e o
`~/.config/cais/remotes.yaml`.

### No Windows

Windows 10 ou 11 (amd64 ou arm64), no PowerShell, sem administrador:

```powershell
irm https://github.com/Trd-System/cais/releases/latest/download/install.ps1 | iex
```

Baixa o `cais.exe`, confere o SHA-256 e poe em
`%LOCALAPPDATA%\Programs\cais`, que entra no PATH do usuario. Com
`$env:CAIS_BIN_DIR`, vai pra outra pasta (e o PATH fica como esta); com
`$env:CAIS_VERSION = "v0.9.0"`, instala essa versao. `cais update` atualiza. A
lista de VPS fica em `%AppData%\cais\remotes.yaml`. Pra remover, apague as duas
pastas.

O cais usa o `ssh` do Windows (Recursos opcionais > Cliente OpenSSH, em geral
ja instalado). Cada pessoa usa a propria chave:

```powershell
ssh-keygen -t ed25519                          # cria a chave
Get-Content $HOME\.ssh\id_ed25519.pub          # a parte publica, pra cadastrar na VPS
ssh cais@vps                                   # a primeira vez aceita a chave do servidor
cais remote add prod cais@vps
cais -r prod
```

Quem entra como `cais` controla a VPS inteira. Com senha na chave, o MCP
precisa dela no `ssh-agent`: num PowerShell de administrador,
`Set-Service ssh-agent -StartupType Automatic; Start-Service ssh-agent`, e
depois `ssh-add` na sua janela. O `cais.exe` nao tem assinatura digital: baixado
pelo navegador, o Windows pode avisar ao abrir.

### As VPS

Depois, as VPS e o MCP: ver [MCP](mcp.md#varias-vps-num-mcp-so).

---

[Voltar pra documentacao](README.md)
