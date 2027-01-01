<#
.SYNOPSIS
  Crew Platform Windows Server 一键服务端（crewserver + 内置 WireGuard 隧道 + 防火墙 + 开机自启）。

.DESCRIPTION
  适用：Windows Server 2016/2019/2022/2025（x64），PowerShell 5.1+，以管理员身份运行。
  会做的事：
    1. 把 crewserver.exe 安装到 -InstallDir（默认 C:\CrewPlatform\server），复制内置 wireguard\ 组件；
    2. 生成/保留管理员密码与 WireGuard 服务端密钥，写入 crewserver.env 与 wg0.conf；
    3. 用内置 wireguard.exe 安装隧道服务 WireGuardTunnel$wg0（UDP 51820）；
    4. 注册开机启动计划任务 CrewPlatformServer（SYSTEM，运行 crewserver，自动重启用计划任务）；
    5. 防火墙放行 TCP 18080 与 UDP 51820（及 10.66.0.0/24 入站）；
    6. 开启 IP 转发（供 VPN 内两台客户端经服务器互通）；
    7. 输出访问地址 http://<公网IP>:18080/、管理员账号密码、WireGuard 公钥。
  之后客户端注册/撤销 VPN peer 时，crewserver 会自动重写 wg0.conf 的 [Peer] 并重启 WireGuard 隧道服务（无需手工同步）。

  安全提示：当前为 IP + HTTP 明文；有域名后建议改为 HTTPS 反代（见 docs/DEPLOYMENT.md）。
  云服务器（腾讯云/阿里云等）还需在控制台安全组放行 TCP 18080 与 UDP 51820。

.EXAMPLE
  # 在服务器上（管理员 PowerShell）：
  .\install-server.ps1 -AdminPassword 'Your-Strong-Pass-2026'
  .\install-server.ps1 -Port 18080 -VpnEndpoint 106.54.223.171:51820 -AdminPassword '...'
  .\install-server.ps1 -SkipWireGuard          # 不用 VPN，只跑平台
#>
[CmdletBinding()]
param(
  [string]$InstallDir = 'C:\CrewPlatform\server',
  [int]$Port = 18080,
  [string]$AdminUser = 'admin',
  [string]$AdminPassword = '',
  [string]$VpnEndpoint = '106.54.223.171:51820',
  [int]$VpnPort = 51820,
  [string]$VpnSubnet = '10.66.0.0/24',
  [string]$VpnDns = '10.66.0.1',
  [string]$WgIface = 'wg0',
  [string]$ServerExe = '',
  [string]$WireGuardExe = '',
  [string]$PublicIP = '',
  [switch]$SkipWireGuard,
  [switch]$SkipTunnel,
  [switch]$SkipFirewall,
  [switch]$SkipTask,
  [string]$TaskName = 'CrewPlatformServer'
)

$ErrorActionPreference = 'Stop'
$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path

# ---- 内嵌 WireGuard 载荷占位（仓库模板为空；scripts\package-server.ps1 打包时把 bin\wireguard\ 压成 zip+base64 填到这里）----
# 有了它，服务器上只需要 install-server.ps1 + crewserver.exe 两个文件即可装好 WireGuard（不再依赖同目录 wireguard\ 文件夹）。
$script:EmbeddedWireGuardZipB64 = ''

function Write-Info([string]$m) { Write-Host "[crew] $m" -ForegroundColor Cyan }
function Write-Ok([string]$m) { Write-Host "[crew] $m" -ForegroundColor Green }
function Write-Warn2([string]$m) { Write-Host "[crew][warn] $m" -ForegroundColor Yellow }
function Die([string]$m) { Write-Host "[crew][error] $m" -ForegroundColor Red; exit 1 }

function Test-Admin {
  try {
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    $p = New-Object Security.Principal.WindowsPrincipal($id)
    return $p.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
  } catch { return $false }
}

function Read-EnvFile([string]$path) {
  $h = @{}
  if (Test-Path $path) {
    foreach ($line in Get-Content $path -ErrorAction SilentlyContinue) {
      $t = $line.Trim()
      if (-not $t -or $t.StartsWith('#')) { continue }
      $i = $t.IndexOf('=')
      if ($i -gt 0) { $h[$t.Substring(0, $i).Trim()] = $t.Substring($i + 1) }
    }
  }
  return $h
}

function New-RandomPassword {
  $chars = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'
  $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
  $bytes = New-Object byte[] 24
  $rng.GetBytes($bytes)
  $sb = New-Object System.Text.StringBuilder
  foreach ($b in $bytes) { [void]$sb.Append($chars[$b % $chars.Length]) }
  return $sb.ToString().Substring(0, 20)
}

function ConvertTo-CmdValue([string]$v) {
  # 在 run-crewserver.cmd 的 set "K=V" 中：% 需转义为 %%
  return ($v -replace '%', '%%')
}

# ---- 0. 前置检查 -------------------------------------------------------------
if (-not $SkipTask -and -not (Test-Admin)) {
  Die '需要管理员权限：请右键「以管理员身份运行」PowerShell 后再执行本脚本（本地冒烟可加 -SkipTask -SkipFirewall -SkipWireGuard）。'
}
if ($VpnEndpoint -notmatch ':') { Die "VpnEndpoint 需为 HOST:PORT 格式，当前：$VpnEndpoint" }
if ($VpnPort -lt 1 -or $VpnPort -gt 65535) { Die "VpnPort 非法：$VpnPort" }
if ($Port -lt 1 -or $Port -gt 65535) { Die "Port 非法：$Port" }
if (-not $PublicIP) { $PublicIP = ($VpnEndpoint -split ':')[0] }

# ---- 0. 停止旧服务（释放 crewserver.exe 文件锁，避免重跑时 Copy-Item 失败） ----------
if (-not $SkipTask) {
  try { Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue } catch { }
}
try { Start-Process -FilePath 'taskkill.exe' -ArgumentList '/IM', 'crewserver.exe', '/F' -WindowStyle Hidden -Wait -ErrorAction SilentlyContinue | Out-Null } catch { }
Start-Sleep -Milliseconds 600

# ---- 1. 找 crewserver.exe 并复制 -------------------------------------------------
if (-not $ServerExe) {
  foreach ($c in @(
      (Join-Path $ScriptDir 'crewserver.exe'),
      (Join-Path $ScriptDir 'crewserver-windows-amd64.exe'),
      (Join-Path $ScriptDir 'bin\crewserver.exe'),
      (Join-Path $ScriptDir '..\..\bin\crewserver.exe'),
      (Join-Path $ScriptDir '..\..\..\bin\crewserver.exe')
    )) {
    if (Test-Path $c) { $ServerExe = (Resolve-Path $c).Path; break }
  }
}
if (-not $ServerExe -or -not (Test-Path $ServerExe)) {
  Die "找不到 crewserver.exe。请把 crewserver.exe 放到脚本同目录，或用 -ServerExe 指定。"
}

New-Item -ItemType Directory -Force -Path $InstallDir, (Join-Path $InstallDir 'data'), (Join-Path $InstallDir 'logs') | Out-Null
$dstExe = Join-Path $InstallDir 'crewserver.exe'
try {
  Copy-Item $ServerExe $dstExe -Force
} catch {
  # 正在运行的 crewserver 会锁文件；提示先停服务
  Die "复制 crewserver.exe 失败（可能正在运行）：$($_.Exception.Message)。可先运行 stop-crewserver.cmd 或 schtasks /End /TN $TaskName 后重试。"
}
Write-Info "已安装 $dstExe"

# ---- 2. 找/复制 WireGuard 组件（优先同目录 wireguard\，其次脚本内嵌载荷）----------------
$wgDstDir = Join-Path $InstallDir 'wireguard'
$wgDstExe = Join-Path $wgDstDir 'wireguard.exe'
$wgReady = $false
if (-not $SkipWireGuard) {
  $wgSrc = $WireGuardExe
  if (-not $wgSrc) {
    foreach ($c in @(
        (Join-Path $ScriptDir 'wireguard\wireguard.exe'),
        (Join-Path $ScriptDir 'wireguard.exe'),
        (Join-Path $ScriptDir '..\..\bin\wireguard\wireguard.exe'),
        (Join-Path $env:ProgramFiles 'WireGuard\wireguard.exe')
      )) {
      if (Test-Path $c) { $wgSrc = (Resolve-Path $c).Path; break }
    }
  }
  New-Item -ItemType Directory -Force -Path $wgDstDir | Out-Null
  if ($wgSrc -and (Test-Path $wgSrc)) {
    # 目标 wireguard.exe 可能正被 WireGuardManager / 隧道服务占用（重跑安装脚本时很常见）：
    # 同路径或目标已被占用但已存在可用文件时，保留已安装版本继续，不要因 Copy-Item 失败中断整个脚本。
    $samePath = $false
    if (Test-Path $wgDstExe) {
      try { $samePath = ((Resolve-Path $wgSrc).Path -ieq (Resolve-Path $wgDstExe).Path) } catch { $samePath = $false }
    }
    if ($samePath) {
      Write-Info "WireGuard 已在安装目录（无需复制）: $wgDstExe"
    } else {
      try {
        Copy-Item $wgSrc $wgDstExe -Force -ErrorAction Stop
        Write-Info "已安装内置 WireGuard（同目录组件）: $wgDstExe"
      } catch {
        if (Test-Path $wgDstExe) {
          Write-Warn2 "目标 wireguard.exe 正在被 WireGuard 服务占用，保留现有已安装版本：$wgDstExe（$($_.Exception.Message)）"
        } else { throw }
      }
    }
    $wgDirSrc = Split-Path -Parent $wgSrc
    foreach ($extra in 'wintun.dll', 'LICENSE-wintun.txt', 'LICENSE-wireguard-go.txt', 'LICENSE-wireguard-tools.txt', 'NOTICE.txt') {
      $p = Join-Path $wgDirSrc $extra
      if (-not (Test-Path $p)) { continue }
      $extraDst = Join-Path $wgDstDir $extra
      try { Copy-Item $p $extraDst -Force -ErrorAction Stop } catch {
        if (-not (Test-Path $extraDst)) { Write-Warn2 "复制 $extra 失败：$($_.Exception.Message)" }
      }
    }
  } elseif ($script:EmbeddedWireGuardZipB64 -and $script:EmbeddedWireGuardZipB64.Trim().Length -gt 0) {
    # 脚本内嵌的 WireGuard 压缩包（base64 zip）：服务器上无需 wireguard\ 文件夹
    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $b64 = ($script:EmbeddedWireGuardZipB64 -replace '\s', '')
    $bytes = [Convert]::FromBase64String($b64)
    $ms = New-Object System.IO.MemoryStream(, $bytes)
    $za = New-Object System.IO.Compression.ZipArchive($ms, [System.IO.Compression.ZipArchiveMode]::Read)
    try {
      foreach ($e in $za.Entries) {
        $name = $e.FullName
        if (-not $name -or $name -match '[\\/]' -or $name -eq '.' -or $name -eq '..') { continue }
        $target = Join-Path $wgDstDir $name
        try {
          [System.IO.Compression.ZipFileExtensions]::ExtractToFile($e, $target, $true)
        } catch {
          # 文件被服务占用：若目标已存在就保留现有版本，避免整个脚本中断
          if (Test-Path $target) { Write-Warn2 "WireGuard 文件 $name 正在被使用，保留现有版本：$($_.Exception.Message)" }
          else { throw }
        }
      }
    } finally {
      $za.Dispose()
      $ms.Dispose()
    }
    if (-not (Test-Path $wgDstExe)) { Die '脚本内嵌的 WireGuard 载荷解压后缺少 wireguard.exe，请重新下载一键包。' }
    Write-Info "已安装内置 WireGuard（脚本内嵌载荷）: $wgDstExe"
  } else {
    Die '找不到内置 WireGuard 组件（wireguard.exe）。请确认一键包里的 wireguard\ 目录存在，或用 -WireGuardExe 指定；不用 VPN 可加 -SkipWireGuard。'
  }
  $wgReady = $true
}

# ---- 3. 读取已有配置（重复运行保留密码/密钥/数据库） --------------------------------
$envFile = Join-Path $InstallDir 'crewserver.env'
$old = Read-EnvFile $envFile
$wgConf = Join-Path $InstallDir "$WgIface.conf"
$oldWgConf = ''
if (Test-Path $wgConf) { $oldWgConf = Get-Content $wgConf -Raw -ErrorAction SilentlyContinue }

if (-not $AdminPassword) {
  if ($old.ContainsKey('CREW_ADMIN_PASSWORD') -and $old['CREW_ADMIN_PASSWORD']) { $AdminPassword = $old['CREW_ADMIN_PASSWORD'] }
  else { $AdminPassword = New-RandomPassword }
}

$wgPriv = '';
$wgPub = '';
if ($wgReady) {
  if ($old.ContainsKey('CREW_WG_SERVER_PRIVATE_KEY') -and $old['CREW_WG_SERVER_PRIVATE_KEY']) {
    $wgPriv = $old['CREW_WG_SERVER_PRIVATE_KEY']
    if ($old.ContainsKey('CREW_VPN_SERVER_PUBLIC_KEY') -and $old['CREW_VPN_SERVER_PUBLIC_KEY']) { $wgPub = $old['CREW_VPN_SERVER_PUBLIC_KEY'] }
  }
  if (-not $wgPriv -and $oldWgConf -match '(?m)^\s*PrivateKey\s*=\s*(\S+)\s*$') { $wgPriv = $Matches[1] }
  if ($wgPriv -and -not $wgPub) {
    # 从已有环境变量取公钥（env 键名是 CREW_VPN_SERVER_PUBLIC_KEY；私钥来自 wg0.conf 或 env）
    if ($old.ContainsKey('CREW_VPN_SERVER_PUBLIC_KEY') -and $old['CREW_VPN_SERVER_PUBLIC_KEY']) { $wgPub = $old['CREW_VPN_SERVER_PUBLIC_KEY'] }
  }
  if ($wgPriv -and $wgPub) { Write-Info "已保留现有 WireGuard 服务端密钥（公钥: $wgPub）" }
  if (-not $wgPriv -or -not $wgPub) {
    # 用 crewserver.exe keygen 生成新密钥对
    $kgRaw = & $dstExe keygen 2>$null
    $kg = $null
    try { $kg = ($kgRaw | Out-String) | ConvertFrom-Json } catch { $kg = $null }
    if ($kg -and $kg.privateKey -and $kg.publicKey) {
      $wgPriv = $kg.privateKey; $wgPub = $kg.publicKey
      Write-Info "已生成 WireGuard 服务端密钥，公钥: $wgPub"
    } else {
      Write-Warn2 "无法通过 crewserver keygen 生成 WireGuard 密钥（输出：$kgRaw）。跳过 WireGuard 配置。"
      $wgReady = $false
    }
  }
}

# ---- 4. 写 wg0.conf（保留已有 [Interface] 之外的 [Peer] 由 crewserver 自动维护） -------
if ($wgReady) {
  $serverAddr = (($VpnSubnet -split '/')[0] -split '\.')[0..2] -join '.'
  $serverAddr = "$serverAddr.1"
  $prefix = ($VpnSubnet -split '/')[1]
  if (-not $prefix -or $prefix -notmatch '^\d+$') { $prefix = 24 }
  $peers = ''
  if ($oldWgConf) {
    # 只提取真正的 [Peer] 段：逐行查找“恰好是 [Peer]”的行。
    # 不能用全文 IndexOf('[Peer]')：旧版头部注释里就含 [Peer] 字样，重跑会把旧配置整段拼到新配置后面，
    # 生成两个 [Interface] 的非法 wg0.conf（WireGuard 隧道服务会以 ErrorLoadConfiguration 启动失败）。
    $oldLines = $oldWgConf -split "`r?`n"
    $firstPeer = -1
    for ($li = 0; $li -lt $oldLines.Count; $li++) {
      if ($oldLines[$li].Trim() -eq '[Peer]') { $firstPeer = $li; break }
    }
    if ($firstPeer -ge 0) { $peers = (($oldLines[$firstPeer..($oldLines.Count - 1)]) -join "`r`n").Trim() }
  }
  $conf = @(
    '# Generated by Crew Platform one-click server install. Peer sections are maintained by crewserver (CREW_WG_AUTO_SYNC).'
    '[Interface]'
    "Address = $serverAddr/$prefix"
    "ListenPort = $VpnPort"
    "PrivateKey = $wgPriv"
  ) -join "`r`n"
  if ($peers) { $conf += "`r`n`r`n" + $peers }
  Set-Content -Path $wgConf -Value ($conf + "`r`n") -Encoding ASCII
  $ifaceCount = @($conf -split "`r?`n" | Where-Object { $_.Trim() -eq '[Interface]' }).Count
  if ($ifaceCount -ne 1) { Write-Warn2 "生成的 wg0.conf 含 $ifaceCount 个 [Interface] 段（应只有 1 个），请检查 $wgConf" }
}

# ---- 5. 写 crewserver.env -------------------------------------------------------
$envLines = New-Object System.Collections.Generic.List[string]
$envLines.Add('# Crew Platform 服务端配置（勿泄露；请保持在 ACL 限制的目录内）')
$envLines.Add("CREW_LISTEN=0.0.0.0:$Port")
$envLines.Add("CREW_DB=$InstallDir\data\crew.db")
$envLines.Add("CREW_DATA_DIR=$InstallDir\data")
$envLines.Add("CREW_ADMIN_USER=$AdminUser")
$envLines.Add("CREW_ADMIN_PASSWORD=$AdminPassword")
$envLines.Add('CREW_TRUST_PROXY=false')
$envLines.Add('CREW_LOG_LEVEL=info')
$envLines.Add('# 如只允许通过 VPN 访问管理接口，取消下一行注释后重启：')
$envLines.Add('# CREW_ADMIN_ALLOW_CIDRS=10.66.0.0/24')
$envLines.Add("CREW_VPN_ENDPOINT=$VpnEndpoint")
$envLines.Add("CREW_VPN_SERVER_PUBLIC_KEY=$wgPub")
$envLines.Add("CREW_VPN_SUBNET=$VpnSubnet")
$envLines.Add("CREW_VPN_DNS=$VpnDns")
$envLines.Add("CREW_WG_AUTO_SYNC=$(if ($wgReady) { '1' } else { '0' })")
if ($wgReady) {
  $envLines.Add('CREW_WG_SYNC_MODE=service')
  $envLines.Add("CREW_WG_INTERFACE=$WgIface")
  $envLines.Add("CREW_WG_CONFIG=$wgConf")
  $envLines.Add("CREW_WG_WIREGUARD_EXE=$wgDstExe")
}
Set-Content -Path $envFile -Value ($envLines -join "`r`n") -Encoding UTF8

# ---- 6. 生成 cmd 管理脚本 ---------------------------------------------------------
$runCmd = Join-Path $InstallDir 'run-crewserver.cmd'
$cmdLines = New-Object System.Collections.Generic.List[string]
$cmdLines.Add('@echo off')
$cmdLines.Add('rem Generated by Crew Platform one-click server install (run by scheduled task at startup).')
$cmdLines.Add('setlocal')
$cmdLines.Add("cd /d `"$InstallDir`"")
foreach ($l in $envLines) {
  if ($l -match '^\s*#' -or $l -notmatch '=') { continue }
  $k = $l.Substring(0, $l.IndexOf('='))
  $v = $l.Substring($l.IndexOf('=') + 1)
  $cmdLines.Add("set `"$k=$(ConvertTo-CmdValue $v)`"")
}
$cmdLines.Add('if not exist "data" mkdir "data"')
$cmdLines.Add('if not exist "logs" mkdir "logs"')
$cmdLines.Add("`"$dstExe`" >> `"logs\crewserver.log`" 2>&1")
Set-Content -Path $runCmd -Value ($cmdLines -join "`r`n") -Encoding ASCII
$stopLines = @(
  '@echo off',
  'taskkill /IM crewserver.exe /F >nul 2>&1',
  'echo stopped'
)
Set-Content -Path (Join-Path $InstallDir 'stop-crewserver.cmd') -Value ($stopLines -join "`r`n") -Encoding ASCII
$restartLines = @(
  '@echo off',
  "schtasks /End /TN `"$TaskName`" >nul 2>&1",
  'taskkill /IM crewserver.exe /F >nul 2>&1',
  'timeout /t 1 /nobreak >nul',
  "schtasks /Run /TN `"$TaskName`" >nul 2>&1",
  'echo restarted'
)
Set-Content -Path (Join-Path $InstallDir 'restart-crewserver.cmd') -Value ($restartLines -join "`r`n") -Encoding ASCII

# ---- 7. WireGuard 管理器服务 + 隧道服务 -------------------------------------------
$tunnelRunning = $false
if ($wgReady -and -not $SkipWireGuard -and -not $SkipTunnel) {
  $svc = "WireGuardTunnel`$$WgIface"
  $mgrRunning = $false
  try {
    # 关键：干净的 Windows 上必须先安装 WireGuard 管理器服务（wireguard.exe /installmanagerservice），
    # 否则 /installtunnelservice 会失败并报 “The specified service does not exist as an installed service.”
    # （管理器服务会以自身路径注册为开机自启；隧道驱动/适配器由 wireguard.exe 的内嵌资源在启动时安装。）
    $m = Get-Service -Name 'WireGuardManager' -ErrorAction SilentlyContinue
    if ($m -and $m.Status -eq 'Running') {
      $mgrRunning = $true
      Write-Info 'WireGuard 管理器服务已在运行（WireGuardManager）'
    } else {
      Write-Info '首次安装 WireGuard：安装管理器服务并注册驱动组件（可能耗时几秒）...'
      try { Start-Process -FilePath $wgDstExe -ArgumentList '/installmanagerservice' -WindowStyle Hidden -ErrorAction Stop | Out-Null } catch { Write-Warn2 "启动 /installmanagerservice 失败：$($_.Exception.Message)" }
      for ($i = 0; $i -lt 40; $i++) {
        Start-Sleep -Milliseconds 500
        $s = Get-Service -Name 'WireGuardManager' -ErrorAction SilentlyContinue
        if ($s -and $s.Status -eq 'Running') { $mgrRunning = $true; break }
      }
      if ($mgrRunning) { Write-Ok '已安装并启动 WireGuard 管理器服务：WireGuardManager' }
      else { Write-Warn2 "WireGuard 管理器服务未就绪（WireGuardManager 不存在或未运行）。请手动执行：`"$wgDstExe`" /installmanagerservice 后重跑本脚本。" }
    }
    if ($mgrRunning) {
      Write-Info '安装 WireGuard 隧道服务（可能短暂中断现有 VPN）...'
      # 清理旧隧道：用 sc.exe stop/delete（不弹窗），而不是 wireguard.exe /uninstalltunnelservice
      # ——对不存在的服务调用 /uninstalltunnelservice 时 wireguard.exe 会弹出模态错误框（The specified service does not exist...）。
      $oldTunnel = Get-Service -Name $svc -ErrorAction SilentlyContinue
      if ($oldTunnel) {
        try { Start-Process -FilePath 'sc.exe' -ArgumentList 'stop', $svc -WindowStyle Hidden -Wait -ErrorAction SilentlyContinue | Out-Null } catch { }
        try { Start-Process -FilePath 'sc.exe' -ArgumentList 'delete', $svc -WindowStyle Hidden -Wait -ErrorAction SilentlyContinue | Out-Null } catch { }
        for ($i = 0; $i -lt 20; $i++) {
          Start-Sleep -Milliseconds 500
          if (-not (Get-Service -Name $svc -ErrorAction SilentlyContinue)) { break }
        }
      }
      $wgProc = $null
      try { $wgProc = Start-Process -FilePath $wgDstExe -ArgumentList '/installtunnelservice', $wgConf -WindowStyle Hidden -PassThru -ErrorAction Stop } catch { Write-Warn2 "启动 /installtunnelservice 失败：$($_.Exception.Message)" }
      for ($i = 0; $i -lt 40; $i++) {
        Start-Sleep -Milliseconds 500
        $s = Get-Service -Name $svc -ErrorAction SilentlyContinue
        if ($s -and $s.Status -eq 'Running') { $tunnelRunning = $true; break }
      }
      if ($tunnelRunning) { Write-Ok "WireGuard 隧道服务已运行：$svc" }
      else {
        $diag = @()
        try {
          if ($wgProc) {
            $wgProc.Refresh()
            if ($wgProc.HasExited) { $diag += "wireguard.exe 退出码 $($wgProc.ExitCode)" }
            else { $diag += 'wireguard.exe 仍在运行（可能弹出了 WireGuard 错误提示框，请查看桌面并关闭后把文字发我）' }
          }
        } catch { }
        $svcNow = Get-Service -Name $svc -ErrorAction SilentlyContinue
        if ($svcNow) { $diag += "服务 $svc 存在但状态为 $($svcNow.Status)" } else { $diag += "服务 $svc 不存在" }
        Write-Warn2 ("WireGuard 隧道服务未确认运行（{0}）。{1}。请手动在管理员 PowerShell 执行：`"{2}`" /installtunnelservice `"{3}`"（管理器服务：Get-Service WireGuardManager）；如弹出 WireGuard 错误框请把文字发给我。" -f $svc, ($diag -join '；'), $wgDstExe, $wgConf)
      }
    }
  } catch {
    Write-Warn2 "安装 WireGuard 服务失败：$($_.Exception.Message)"
  }
}

# ---- 8. IP 转发 + 防火墙 -----------------------------------------------------------
if (-not $SkipFirewall) {
  try {
    & netsh interface ipv4 set global forwarding=enabled | Out-Null
    Set-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Services\Tcpip\Parameters' -Name 'IPEnableRouter' -Value 1 -Type DWord -ErrorAction SilentlyContinue
    # IPEnableRouter 需要重启才生效；同时按接口立即启用 IPv4 转发（wg0 与物理网卡都启用），保证 VPN 内客户端经服务器互访马上可用
    try {
      Get-NetIPInterface -AddressFamily IPv4 -ErrorAction SilentlyContinue | ForEach-Object {
        try { Set-NetIPInterface -InterfaceIndex $_.ifIndex -Forwarding Enabled -AddressFamily IPv4 -ErrorAction SilentlyContinue } catch { }
      }
    } catch { }
    Write-Info '已开启 IP 转发（供 VPN 内客户端互通）'
  } catch { Write-Warn2 "开启 IP 转发失败（可能影响 VPN 内互访）：$($_.Exception.Message)" }

  try {
    $rules = @(
      @{ Name = "Crew Platform HTTP ($Port)"; Proto = 'TCP'; LPort = $Port; Remote = $null },
      @{ Name = "Crew Platform WireGuard (UDP $VpnPort)"; Proto = 'UDP'; LPort = $VpnPort; Remote = $null }
    )
    foreach ($r in $rules) {
      Get-NetFirewallRule -DisplayName $r.Name -ErrorAction SilentlyContinue | Remove-NetFirewallRule -ErrorAction SilentlyContinue
      New-NetFirewallRule -DisplayName $r.Name -Direction Inbound -Protocol $r.Proto -LocalPort $r.LPort -Action Allow -Profile Any | Out-Null
      Write-Info "已放行 $($r.Proto) $($r.LPort)"
    }
    if ($wgReady) {
      $vn = 'Crew Platform VPN Subnet'
      Get-NetFirewallRule -DisplayName $vn -ErrorAction SilentlyContinue | Remove-NetFirewallRule -ErrorAction SilentlyContinue
      New-NetFirewallRule -DisplayName $vn -Direction Inbound -RemoteAddress $VpnSubnet -Action Allow -Profile Any | Out-Null
      Write-Info "已放行 VPN 子网入站 $VpnSubnet"
    }
  } catch {
    Write-Warn2 "Windows 防火墙规则设置失败：$($_.Exception.Message)。请手动放行 TCP $Port 与 UDP $VpnPort。"
  }
}

# ---- 9. 计划任务 + 启动 + 健康检查 --------------------------------------------------
$healthy = $false
function Wait-CrewHealth([int]$port, [int]$tries = 30) {
  for ($i = 0; $i -lt $tries; $i++) {
    Start-Sleep -Milliseconds 500
    try {
      $r = Invoke-WebRequest -Uri "http://127.0.0.1:$port/healthz" -UseBasicParsing -TimeoutSec 2
      if ($r.StatusCode -eq 200) { return $true }
    } catch { }
  }
  return $false
}
if (-not $SkipTask) {
  try {
    # 用 ScheduledTasks 模块（参数直接传给 Task Scheduler，避免 schtasks.exe 在 PowerShell 5.1 下对带引号 /TR 的解析问题）
    $action = New-ScheduledTaskAction -Execute 'cmd.exe' -Argument "/c `"$runCmd`"" -WorkingDirectory $InstallDir
    $trigger = New-ScheduledTaskTrigger -AtStartup
    $principal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
    $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit ([TimeSpan]::Zero)
    if (Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue) {
      Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
      # 用 Start-Process 调 taskkill：没有 crewserver 进程时它写 stderr，直接 & 调用在 PS5.1 + EAP Stop 下会抛“没有找到进程”并中断本段
      try { Start-Process -FilePath 'taskkill.exe' -ArgumentList '/IM', 'crewserver.exe', '/F' -WindowStyle Hidden -Wait -ErrorAction SilentlyContinue | Out-Null } catch { }
      Start-Sleep -Milliseconds 800
      Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
    }
    Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Description 'Crew Platform server (crewserver)' -Force | Out-Null
    Start-ScheduledTask -TaskName $TaskName
    Write-Info "已注册并启动计划任务 $TaskName（开机自启，SYSTEM 最高权限）"
    $healthy = Wait-CrewHealth $Port 30
  } catch {
    Write-Warn2 "计划任务/启动失败：$($_.Exception.Message)"
    # 回退：schtasks 直接运行 .cmd（仅当路径不含空格，避免 PS5.1 引号问题）
    try {
      if ($runCmd -notmatch '\s') {
        schtasks /Create /TN $TaskName /TR $runCmd /SC ONSTART /RU SYSTEM /RL HIGHEST /F | Out-Null
        if ($LASTEXITCODE -eq 0) {
          schtasks /Run /TN $TaskName | Out-Null
          Write-Info "已通过 schtasks 回退注册并启动计划任务 $TaskName"
          $healthy = Wait-CrewHealth $Port 30
        } else { Write-Warn2 "schtasks 回退注册失败（exit=$LASTEXITCODE）" }
      } else { Write-Warn2 '安装目录含空格，无法用 schtasks 回退；请把安装目录改为无空格路径后重跑。' }
    } catch { Write-Warn2 "schtasks 回退失败：$($_.Exception.Message)" }
    if (-not $healthy) {
      Write-Warn2 "可以手动运行 `"$runCmd`" 启动服务，然后重跑本脚本以注册开机自启。"
    }
  }
}

# ---- 10. 摘要 ----------------------------------------------------------------------
$urlIp = if ($PublicIP) { $PublicIP } else { '<服务器公网IP>' }
Write-Host ''
Write-Host '==============================================================' -ForegroundColor Green
if ($SkipTask) { Write-Host ' Crew Platform 服务端已安装（-SkipTask：未注册/启动计划任务）' -ForegroundColor Yellow }
elseif ($healthy) { Write-Host ' Crew Platform 服务端已启动' -ForegroundColor Green }
else { Write-Host ' 服务端未通过健康检查（请看 install日志/手动运行 run-crewserver.cmd）' -ForegroundColor Yellow }
Write-Host '==============================================================' -ForegroundColor Green
Write-Host " 网页 / API : http://${urlIp}:${Port}/   （管理后台：/admin）"
Write-Host " 管理员账号 : $AdminUser"
Write-Host " 管理员密码 : $AdminPassword   （保存在 $envFile）"
if ($wgReady) {
  Write-Host " WireGuard  : ${VpnEndpoint}  （UDP ${VpnPort}）"
  Write-Host " WG 服务端公钥 : $wgPub"
  Write-Host " WG 配置    : $wgConf（[Peer] 由 crewserver 自动同步；隧道服务 $WgIface）"
  if ($SkipTunnel) {
    Write-Host ' WireGuard 隧道服务 : 未安装（-SkipTunnel 本地演练）' -ForegroundColor Yellow
  } elseif ($tunnelRunning) {
    Write-Host " WireGuard 隧道服务 : 已运行（WireGuardTunnel`$$WgIface）" -ForegroundColor Green
  } else {
    Write-Host ' WireGuard 隧道服务 : 未运行（见上方 [warn]；VPN 暂不可用，平台其余功能仍可用）' -ForegroundColor Yellow
  }
} else {
  Write-Host ' WireGuard  : 未启用（平台可运行，VPN 不可用）'
}
Write-Host '--------------------------------------------------------------'
Write-Host " 请确认云服务器安全组已放行：TCP ${Port}、UDP ${VpnPort}（SSH/RDP 保持）"
Write-Host ' 管理命令（均在安装目录）：run-crewserver.cmd / stop-crewserver.cmd / restart-crewserver.cmd'
Write-Host " 计划任务：schtasks /Query /TN $TaskName；日志：$InstallDir\logs\crewserver.log"
Write-Host ' 客户端已内置 http://106.54.223.171:18080（或修改客户端构建期地址）'
Write-Host ' 安全提示：当前是 IP + HTTP 明文；有域名后建议加 Caddy/Nginx HTTPS 反代，并设 CREW_ADMIN_ALLOW_CIDRS。'
Write-Host '==============================================================' -ForegroundColor Green
if (-not $SkipTask -and -not $healthy) { exit 1 }
