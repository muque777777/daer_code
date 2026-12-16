# 登录时自动拉起 Docker 依赖与 7 节点服务栈（Windows）。
# 由计划任务 "DaerStack" 在用户登录时调用；脚本退出后子进程继续运行。
# 可重复执行：已监听端口的节点会被跳过。
$ErrorActionPreference = 'Continue'
$root = 'E:\daer-workspace\daer_code'
$exe = Join-Path $root 'build\daer-v6.exe'
$logs = Join-Path $root 'run\logs'
New-Item -ItemType Directory -Force -Path $logs | Out-Null
Set-Location $root
$log = Join-Path $logs 'autostart.log'

function Write-Log([string]$message) {
    Add-Content -Path $log -Value ("{0} {1}" -f (Get-Date -Format 'yyyy-MM-dd HH:mm:ss'), $message)
}

# 1. 等待 Docker 引擎；未就绪时主动拉起 Docker Desktop。
docker info *> $null
if ($LASTEXITCODE -ne 0) {
    Write-Log 'docker engine not ready, starting Docker Desktop'
    Start-Process "C:\Program Files\Docker\Docker\Docker Desktop.exe"
    $deadline = (Get-Date).AddMinutes(5)
    $ready = $false
    do {
        Start-Sleep -Seconds 5
        docker info *> $null
        $ready = ($LASTEXITCODE -eq 0)
    } until ($ready -or (Get-Date) -gt $deadline)
    if (-not $ready) { Write-Log 'docker engine start timeout'; exit 1 }
}

# 2. 启动依赖容器并等待健康。
docker compose up -d
$deadline = (Get-Date).AddMinutes(2)
$healthy = $false
do {
    Start-Sleep -Seconds 3
    $pg = (docker inspect --format '{{.State.Health.Status}}' daer-postgres 2>$null)
    $rd = (docker inspect --format '{{.State.Health.Status}}' daer-redis 2>$null)
    $healthy = ($pg -eq 'healthy' -and $rd -eq 'healthy')
} until ($healthy -or (Get-Date) -gt $deadline)
if (-not $healthy) { Write-Log 'postgres/redis not healthy'; exit 1 }
Write-Log 'postgres/redis healthy'

# 3. 读取 .env，并叠加分布式部署覆盖项。
$base = New-Object 'System.Collections.Hashtable'
$envFile = Join-Path $root '.env'
if (-not (Test-Path -LiteralPath $envFile)) {
    Write-Log "$envFile not found"; exit 1
}
foreach ($line in (Get-Content -LiteralPath $envFile -Encoding UTF8)) {
    $t = $line.Trim()
    if (-not $t) { continue }
    if ($t.StartsWith('#')) { continue }
    $i = $t.IndexOf('=')
    if ($i -lt 1) { continue }
    $base[$t.Substring(0, $i).Trim()] = $t.Substring($i + 1).Trim()
}
$base['DAER_GATEWAY_LOCAL_ROOMS'] = '0'
$base['DAER_ROOM_NODES'] = 'room-1,room-2'
if ($base -isnot [hashtable] -or $base.Count -eq 0) {
    Write-Log 'env parse failed'; exit 1
}
Write-Log ("env keys loaded: {0}" -f $base.Count)

function Set-BaseEnv {
    foreach ($k in @('DAER_NODE_ID', 'DAER_HTTP_ADDR', 'DAER_GATEWAY_ADDR', 'DAER_ADMIN_ADDR')) {
        [Environment]::SetEnvironmentVariable($k, $null, 'Process')
    }
    foreach ($k in $base.Keys) {
        [Environment]::SetEnvironmentVariable($k, [string]$base[$k], 'Process')
    }
}

function Port-Listening([int]$port) {
    return [bool](Get-NetTCPConnection -State Listen -LocalPort $port -ErrorAction SilentlyContinue)
}

function Wait-Port([int]$port, [int]$timeoutSec = 40) {
    $deadline = (Get-Date).AddSeconds($timeoutSec)
    while ((Get-Date) -lt $deadline) {
        if (Port-Listening $port) { return $true }
        Start-Sleep -Milliseconds 300
    }
    return $false
}

function Start-Node([string]$name, [string]$mode, [hashtable]$envMap, [int]$port) {
    if (Port-Listening $port) {
        Write-Log "$name already listening on $port, skipped"
        return
    }
    Set-BaseEnv
    foreach ($k in $envMap.Keys) { [Environment]::SetEnvironmentVariable($k, [string]$envMap[$k], 'Process') }
    $p = Start-Process -FilePath $exe -ArgumentList @('-mode', $mode) -WorkingDirectory $root `
        -RedirectStandardOutput (Join-Path $logs "$name.log") `
        -RedirectStandardError (Join-Path $logs "$name.err.log") `
        -WindowStyle Hidden -PassThru
    if (-not (Wait-Port $port 40)) {
        Write-Log "$name failed to listen on $port"
        return
    }
    Write-Log ("{0} started pid={1} port={2}" -f $name, $p.Id, $port)
}

$nodes = @(
    [pscustomobject]@{ Name = 'meta-1';  Mode = 'meta';    Port = 18090; Env = @{ DAER_NODE_ID = 'meta-1'; DAER_HTTP_ADDR = '0.0.0.0:18090' } },
    [pscustomobject]@{ Name = 'meta-2';  Mode = 'meta';    Port = 18095; Env = @{ DAER_NODE_ID = 'meta-2'; DAER_HTTP_ADDR = '0.0.0.0:18095' } },
    [pscustomobject]@{ Name = 'gw-1';    Mode = 'gateway'; Port = 18091; Env = @{ DAER_NODE_ID = 'gw-1'; DAER_GATEWAY_ADDR = '0.0.0.0:18091'; DAER_ADMIN_ADDR = '127.0.0.1:18130' } },
    [pscustomobject]@{ Name = 'gw-2';    Mode = 'gateway'; Port = 18096; Env = @{ DAER_NODE_ID = 'gw-2'; DAER_GATEWAY_ADDR = '0.0.0.0:18096'; DAER_ADMIN_ADDR = '127.0.0.1:18135' } },
    [pscustomobject]@{ Name = 'room-2';  Mode = 'room';    Port = 18105; Env = @{ DAER_NODE_ID = 'room-2'; DAER_ADMIN_ADDR = '127.0.0.1:18105' } },
    [pscustomobject]@{ Name = 'room-1';  Mode = 'room';    Port = 18100; Env = @{ DAER_NODE_ID = 'room-1'; DAER_ADMIN_ADDR = '127.0.0.1:18100' } },
    [pscustomobject]@{ Name = 'admin-1'; Mode = 'admin';   Port = 18120; Env = @{ DAER_ADMIN_ADDR = '127.0.0.1:18120' } }
)

foreach ($n in $nodes) {
    Start-Node $n.Name $n.Mode $n.Env $n.Port
}
Write-Log 'stack autostart finished'
