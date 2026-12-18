# Instala (ou atualiza) o cais no SEU computador com Windows 10 ou 11, pelo
# release do GitHub. No PowerShell, sem administrador:
#
#   irm https://github.com/Trd-System/cais/releases/latest/download/install.ps1 | iex
#
# So o binario (cais remote, cais -r NOME e cais mcp --remotes): nada roda em
# segundo plano. Baixa o cais.exe desta arquitetura, confere o SHA-256 e poe
# em %LOCALAPPDATA%\Programs\cais, que entra no PATH do usuario. Na VPS
# (Linux) e o install.sh.
#
# CAIS_VERSION   uma versao especifica (ex: v0.9.0) em vez da mais nova
# CAIS_BIN_DIR   outra pasta (o PATH fica como esta)
#
# So ASCII: o PowerShell 5.1 le arquivo sem BOM na codificacao do Windows.
param([string]$Version = $env:CAIS_VERSION)

# numa funcao: pelo iex, as variaveis e o ErrorActionPreference nao ficam na
# janela de quem rodou (e um exit a fecharia: erro e throw)
function Install-Cais([string]$Version) {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue' # a barra deixa o download lento no 5.1
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $releases = 'https://github.com/Trd-System/cais/releases'
    if ($env:CAIS_RELEASE_URL) { $releases = $env:CAIS_RELEASE_URL }
    $base = "$releases/latest/download"
    $label = 'mais novo'
    if ($Version) { $base = "$releases/download/$Version"; $label = $Version }

    $cpu = $env:PROCESSOR_ARCHITECTURE
    if ($env:PROCESSOR_ARCHITEW6432) { $cpu = $env:PROCESSOR_ARCHITEW6432 }
    switch ($cpu) {
        'AMD64' { $arch = 'amd64' }
        'ARM64' { $arch = 'arm64' }
        default { throw "install.ps1: arquitetura $cpu sem binario do cais (so amd64 e arm64)" }
    }
    $name = "cais-windows-$arch.exe"

    $custom = [bool]$env:CAIS_BIN_DIR
    if ($custom) { $dest = $env:CAIS_BIN_DIR } else { $dest = Join-Path $env:LOCALAPPDATA 'Programs\cais' }
    $exe = Join-Path $dest 'cais.exe'

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ('cais-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "==> Baixando o cais $label ($arch) do release do GitHub"
        $sums = Join-Path $tmp 'SHA256SUMS'
        $new = Join-Path $tmp 'cais.exe'
        try {
            Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sums
            Invoke-WebRequest -UseBasicParsing -Uri "$base/$name" -OutFile $new
        } catch {
            throw "install.ps1: nao consegui baixar o release $label de ${base}: $($_.Exception.Message)"
        }

        $want = ''
        foreach ($line in [IO.File]::ReadAllLines($sums)) {
            $f = $line -split '\s+'
            if ($f.Count -eq 2 -and $f[1] -eq $name) { $want = $f[0] }
        }
        $sha = [Security.Cryptography.SHA256]::Create()
        $stream = [IO.File]::OpenRead($new)
        try { $got = [BitConverter]::ToString($sha.ComputeHash($stream)) -replace '-', '' } finally { $stream.Dispose() }
        if (-not $want -or $got -ne $want) {
            throw "install.ps1: o SHA-256 de $name nao confere com o SHA256SUMS do release: download corrompido, nada foi instalado"
        }

        $newVersion = & $new version
        if ($LASTEXITCODE -ne 0) { throw 'install.ps1: o binario nao roda neste computador' }
        $oldVersion = ''
        if (Test-Path -LiteralPath $exe) { try { $oldVersion = & $exe version } catch { $oldVersion = '' } }

        if ($oldVersion -and "$oldVersion" -eq "$newVersion") {
            Write-Host "==> $newVersion ja esta em $exe"
        } else {
            Write-Host "==> Instalando $newVersion em $exe (so o binario: sem servico)"
            New-Item -ItemType Directory -Force -Path $dest | Out-Null
            # o Windows nao apaga nem sobrescreve um .exe aberto (o cais
            # update, um cais mcp --remotes), mas deixa trocar o nome dele: o
            # antigo sai da frente e e apagado numa proxima instalacao
            Get-ChildItem -LiteralPath $dest -Filter 'cais.exe.old-*' | Remove-Item -Force -ErrorAction SilentlyContinue
            $staged = Join-Path $dest 'cais.exe.new'
            Copy-Item -LiteralPath $new -Destination $staged -Force
            $old = ''
            if (Test-Path -LiteralPath $exe) {
                $old = "$exe.old-" + [Guid]::NewGuid().ToString('N')
                [IO.File]::Move($exe, $old)
            }
            try {
                [IO.File]::Move($staged, $exe)
            } catch {
                if ($old) { [IO.File]::Move($old, $exe) }
                throw
            }
            if ($old) { Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue }
        }
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }

    $inPath = ($env:Path -split ';' | ForEach-Object { $_.TrimEnd('\') }) -contains $dest.TrimEnd('\')
    if (-not $inPath) {
        if ($custom) {
            Write-Host "    Atencao: $dest nao esta no PATH"
        } else {
            # pelo registro, sem expandir: o SetEnvironmentVariable trocaria
            # os %USERPROFILE% que ja estao no PATH pelos valores
            $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
            try {
                $path = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
                if (($path -split ';' | ForEach-Object { $_.TrimEnd('\') }) -notcontains $dest.TrimEnd('\')) {
                    $path = (@($path.TrimEnd(';'), $dest) | Where-Object { $_ }) -join ';'
                    $key.SetValue('Path', $path, [Microsoft.Win32.RegistryValueKind]::ExpandString)
                }
            } finally { $key.Close() }
            # avisa o Windows da mudanca (as janelas novas ja abrem com ela)
            [Environment]::SetEnvironmentVariable('CAIS_INSTALL_TMP', '1', 'User')
            [Environment]::SetEnvironmentVariable('CAIS_INSTALL_TMP', $null, 'User')
            $env:Path = "$env:Path;$dest"
            Write-Host "    $dest entrou no PATH (vale nesta janela e nas novas)"
        }
    }
    if (-not (Get-Command ssh -ErrorAction SilentlyContinue)) {
        Write-Host '    Atencao: falta o ssh. Configuracoes > Sistema > Recursos opcionais > Cliente OpenSSH'
    }

    Write-Host ''
    Write-Host 'Pronto. As VPS deste computador:'
    Write-Host '  cais remote add prod cais@prod.exemplo.com.br        # o mesmo destino do seu ssh'
    Write-Host '  cais -r prod                                         # a TUI da prod'
    Write-Host '  claude mcp add -s user cais -- cais mcp --remotes    # um MCP pra todas'
}

Install-Cais $Version
