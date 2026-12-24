# 登录时自动拉起 Docker 依赖与 7 节点服务栈（Windows）。
# 由计划任务 "DaerStack" 在用户登录时调用；脚本退出后子进程继续运行。
# 可重复执行：已监听端口的节点会被跳过。
$ErrorActionPreference = 'Continue'
$root = 'E:\daer-workspace\daer_code'
$exe = Join-Path $root 'build\daer-v7.exe'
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
    $my = (docker inspect --format '{{.State.Health.Status}}' daer-mysql 2>$null)
    $rd = (docker inspect --format '{{.State.Health.Status}}' daer-redis 2>$null)
    $healthy = ($my -eq 'healthy' -and $rd -eq 'healthy')
} until ($healthy -or (Get-Date) -gt $deadline)
if (-not $healthy) { Write-Log 'mysql/redis not healthy'; exit 1 }
Write-Log 'mysql/redis healthy'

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

# 4. 启动 nginx 边缘层：网页客户端默认使用 18080/18081/18082。
function Render-NginxConfig {
    $nginxDir = Join-Path $root 'run\nginx'
    $dirs = @(
        $nginxDir,
        (Join-Path $nginxDir 'logs'),
        (Join-Path $nginxDir 'client_body_temp'),
        (Join-Path $nginxDir 'proxy_temp'),
        (Join-Path $nginxDir 'fastcgi_temp'),
        (Join-Path $nginxDir 'uwsgi_temp'),
        (Join-Path $nginxDir 'scgi_temp')
    )
    foreach ($d in $dirs) { New-Item -ItemType Directory -Force -Path $d | Out-Null }
    New-Item -ItemType Directory -Force -Path (Join-Path $root 'run\pids') | Out-Null

    # upstream 列表直接从 $nodes 推导，避免与上面的节点定义漂移。
    $metaServers = ''
    $gatewayServers = ''
    $adminServers = ''
    foreach ($n in $nodes) {
        if ($n.Mode -eq 'meta') { $metaServers += "server 127.0.0.1:$($n.Port); " }
        elseif ($n.Mode -eq 'gateway') { $gatewayServers += "server 127.0.0.1:$($n.Port); " }
        elseif ($n.Mode -eq 'admin') { $adminServers += "server 127.0.0.1:$($n.Port); " }
    }

    $runDir = (Join-Path $root 'run').Replace('\', '/')
    # 管理后台默认只绑回环；测试期在 .env 设 DAER_EDGE_ADMIN_BIND=0.0.0.0: 开放局域网，
    # 此时自动注入仅私网放行的白名单；上线阶段必须改回 127.0.0.1:。
    $adminBind = '127.0.0.1:'
    if ($base.ContainsKey('DAER_EDGE_ADMIN_BIND') -and $base['DAER_EDGE_ADMIN_BIND']) {
        $adminBind = ([string]$base['DAER_EDGE_ADMIN_BIND']).Trim()
    }
    $adminAccess = ''
    if ($adminBind -eq '0.0.0.0:' -or $adminBind -eq ':') {
        $adminAccess = 'allow 127.0.0.1; allow ::1; allow 10.0.0.0/8; allow 172.16.0.0/12; allow 192.168.0.0/16; deny all;'
    }
    $conf = Get-Content -LiteralPath (Join-Path $root 'configs\nginx.conf.template') -Raw -Encoding UTF8
    $conf = $conf.Replace('__RUN_DIR__', $runDir).
        Replace('__PID_FILE__', "$runDir/pids/nginx.pid").
        Replace('__EDGE_META_PORT__', '18080').
        Replace('__EDGE_GATEWAY_PORT__', '18081').
        Replace('__EDGE_ADMIN_PORT__', '18082').
        Replace('__EDGE_ADMIN_BIND__', $adminBind).
        Replace('__EDGE_ADMIN_ACCESS__', $adminAccess).
        Replace('__META_SERVERS__', $metaServers).
        Replace('__GATEWAY_SERVERS__', $gatewayServers).
        Replace('__ADMIN_SERVERS__', $adminServers)
    Write-Log ("admin edge bind={0} lan_acl={1}" -f $adminBind, [bool]$adminAccess)
    # nginx 无法解析带 BOM 的配置，必须写无 BOM 的 UTF-8。
    [System.IO.File]::WriteAllText((Join-Path $nginxDir 'nginx.conf'), $conf, (New-Object System.Text.UTF8Encoding($false)))
    return $nginxDir
}

function Start-NginxEdge {
    if (Port-Listening 18080) {
        Write-Log 'nginx already listening on 18080, skipped'
        return
    }
    $exe = Get-ChildItem -LiteralPath (Join-Path $root 'run\tools') -Filter 'nginx.exe' -Recurse -File -ErrorAction SilentlyContinue |
        Sort-Object LastWriteTime -Descending | Select-Object -First 1
    if (-not $exe) {
        Write-Log 'nginx.exe not found under run\tools, edge layer skipped'
        return
    }
    $nginxDir = Render-NginxConfig
    # 用 WMI 拉起，避免脚本退出时子进程树被回收。
    $cmd = '"' + $exe.FullName + '" -p "' + $nginxDir + '" -c "' + (Join-Path $nginxDir 'nginx.conf') + '"'
    $r = ([wmiclass]'Win32_Process').Create($cmd, $nginxDir)
    if ($r.ReturnValue -ne 0) {
        Write-Log ("nginx start failed return={0}" -f $r.ReturnValue)
        return
    }
    if (-not (Wait-Port 18080 15)) {
        Write-Log 'nginx failed to listen on 18080'
        return
    }
    Write-Log ("nginx started pid={0} ports=18080/18081/18082" -f $r.ProcessId)
}

Start-NginxEdge

# 5. 启动网页客户端静态服务（8088）。
function Start-WebStatic {
    if (Port-Listening 8088) {
        Write-Log 'web-static already listening on 8088, skipped'
        return
    }
    $node = (Get-Command node -ErrorAction SilentlyContinue).Source
    if (-not $node) {
        $candidate = 'E:\tools\node-v22.20.0-win-x64\node.exe'
        if (Test-Path -LiteralPath $candidate) { $node = $candidate }
    }
    if (-not $node) {
        Write-Log 'node.exe not found, web-static skipped'
        return
    }
    $scriptJs = Join-Path $root 'scripts\win\web-static-server.js'
    if (-not (Test-Path -LiteralPath $scriptJs)) {
        Write-Log "$scriptJs not found, web-static skipped"
        return
    }
    # 用 WMI 拉起，避免脚本退出时子进程树被回收。
    $cmd = '"' + $node + '" "' + $scriptJs + '" 8088'
    $r = ([wmiclass]'Win32_Process').Create($cmd, $root)
    if ($r.ReturnValue -ne 0) {
        Write-Log ("web-static start failed return={0}" -f $r.ReturnValue)
        return
    }
    if (-not (Wait-Port 8088 15)) {
        Write-Log 'web-static failed to listen on 8088'
        return
    }
    Write-Log ("web-static started pid={0} port=8088" -f $r.ProcessId)
}

Start-WebStatic
Write-Log 'stack autostart finished'
