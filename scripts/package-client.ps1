<#
.SYNOPSIS
  组装可直接发给朋友的便携客户端目录 dist\CrewPlatform\（可再压缩成 zip 分发）。

.DESCRIPTION
  内容：crew-platform.exe（Tauri 客户端）、crewpack.exe、crew-compat.exe、gbe\2026_09_27\（上游 GBE 载荷，拖入游戏 zip 后自动安装用）、README.txt。
  客户端是“便携”的：游戏库默认在 <本目录>\Games，GBE 载荷在 <本目录>\gbe\2026_09_27，VPN 在 <本目录>\vpn，设置/密钥在 <本目录>\data。
  平台服务器地址已内置在客户端里（默认 http://106.54.223.171:18080），界面上没有改服务器的地方；
  本地联调时可用环境变量 CREW_SERVER_URL=http://127.0.0.1:18080 覆盖（不写入任何配置文件）。

.EXAMPLE
  pwsh -File scripts\package-client.ps1
  pwsh -File scripts\package-client.ps1 -Zip
#>
[CmdletBinding()]
param(
  [string]$OutDir = (Join-Path (Split-Path -Parent $PSScriptRoot) 'dist\CrewPlatform'),
  [string]$GbeDir = (Join-Path (Split-Path -Parent $PSScriptRoot) 'bin\gbe\2026_09_27'),
  [switch]$SkipGbe,
  [switch]$SkipWireGuard,
  [switch]$Zip
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$bin = Join-Path $repo 'bin'

$need = @('crew-platform.exe', 'crewpack.exe', 'crew-compat.exe')
foreach ($n in $need) {
  $p = Join-Path $bin $n
  if (-not (Test-Path $p)) {
    throw "缺少 $p。请先构建：client 前端 npm run build、client\src-tauri cargo build --features custom-protocol 并复制 exe 到 bin\crew-platform.exe；go build -o bin\crewpack.exe ./cmd/crewpack；go build -o bin\crew-compat.exe ./cmd/crew-compat。"
  }
}
if (-not $SkipGbe) {
  if (-not (Test-Path (Join-Path $GbeDir 'steamclient_experimental\steamclient64.dll'))) {
    throw "未找到 GBE 载荷 $GbeDir。请先运行 pwsh -File scripts\fetch-gbe.ps1（或 -GbeDir 指定已解压的 release 目录）。"
  }
}
$wgDir = Join-Path $bin 'wireguard'
if (-not $SkipWireGuard) {
  if (-not (Test-Path (Join-Path $wgDir 'wireguard.exe'))) {
    throw "未找到内置 WireGuard 组件 $wgDir\wireguard.exe（官方 WireGuard for Windows）。可加 -SkipWireGuard 跳过（不推荐：朋友将无法自动使用 VPN）。"
  }
}

# Build in a fresh staging directory first: dist\CrewPlatform\wireguard\wireguard.exe (and
# crew-platform.exe) may be locked by a running WireGuardManager service / the running client
# (the client installs the manager service pointing at its own portable wireguard\ folder).
$stage = Join-Path ([System.IO.Path]::GetTempPath()) ('crew-client-stage-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $stage | Out-Null
$buildDir = $stage
foreach ($n in $need) { Copy-Item (Join-Path $bin $n) (Join-Path $buildDir $n) -Force }

if (-not $SkipWireGuard) {
  $wdst = Join-Path $buildDir 'wireguard'
  New-Item -ItemType Directory -Force -Path $wdst | Out-Null
  Copy-Item (Join-Path $wgDir '*') $wdst -Recurse -Force
}

if (-not $SkipGbe) {
  $dst = Join-Path $buildDir 'gbe\2026_09_27'
  New-Item -ItemType Directory -Force -Path $dst | Out-Null
  Copy-Item (Join-Path $GbeDir '*') $dst -Recurse -Force
}

@'
Crew Platform 客户端（便携版）
================================

启动：双击 crew-platform.exe
首次使用：用管理员给你创建的账号登录（支持「用户名+密码」或「用户名+本机密钥」两种方式）。
  - 密钥登录：登录页切到「密钥登录」→「生成登录密钥」→ 把显示的公钥发给管理员在后台绑定（或先用密码登录后在「设置」里绑定本机密钥）。
  - 本目录的 data\ 下会保存设置与登录密钥（仅本机），vpn\ 下保存 WireGuard 密钥与配置，Games\ 下保存已导入游戏，gbe\ 下是 GBE 兼容层文件。

管理员添加游戏并发布（需要管理员账号）：
  游戏库 → 右上角「+」→ 选择游戏目录 → 填最少信息（游戏名/版本/AppID/启动 exe）→「添加并发布」。
  客户端会自动：生成可玩的本地游戏、生成分发包（dist\<gameId>-<version>.crewpack.zip）、把游戏信息上传到服务器。
  把这个分发包 zip 发给朋友即可。

朋友怎么玩：
  打开客户端并登录 → 把收到的分发包 zip 直接拖进客户端窗口（或游戏库「+」→ 选择分发包）→ 自动校验、导入并安装 GBE → 点「启动」直接玩。不需要改任何设置。
  点「启动」时客户端会自动连上 VPN（内置 WireGuard，无需安装 WireGuard；首次连接会弹一次 Windows 管理员确认 UAC），游戏退出后自动断开；VPN 页也保留手动连接/断开。

说明：
  - 服务器地址已内置，界面没有改服务器的入口。
  - 游戏库、GBE 载荷、内置 WireGuard（wireguard\）、VPN 配置、设置和密钥都在本目录内（便携）。
  - GBE 来自上游 gbe_fork（LGPL-3.0），仅用于合法拥有、无反作弊的私有游戏；不内置 DRM 绕过。
  - wireguard\wireguard.exe 为官方 WireGuard for Windows（GPLv2，https://www.wireguard.com），许可见 wireguard\LICENSE* 与 NOTICE.txt。
'@ | Set-Content (Join-Path $buildDir 'README.txt') -Encoding UTF8

if ($Zip) {
  $zipPath = Join-Path (Split-Path -Parent $OutDir) 'CrewPlatform.zip'
  if (Test-Path $zipPath) { Remove-Item -Force $zipPath }
  Compress-Archive -Path (Join-Path $buildDir '*') -DestinationPath $zipPath -Force
  Write-Host "已压缩: $zipPath ($([math]::Round((Get-Item $zipPath).Length/1MB,1)) MB)"
}

# Refresh dist\CrewPlatform from the staging directory. Locked files (running client /
# WireGuardManager service using this portable folder's wireguard.exe) are kept as-is; the exe
# the user runs next is the one from the new zip (or re-extract over a fresh folder).
$refreshWarn = $null
if (Test-Path $OutDir) {
  try { Remove-Item -Recurse -Force $OutDir -ErrorAction Stop }
  catch { $refreshWarn = $_.Exception.Message }
}
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
if (Get-Command robocopy.exe -ErrorAction SilentlyContinue) {
  & robocopy.exe $buildDir $OutDir /E /IS /NFL /NDL /NJH /NJS /NP /R:0 /W:0 2>$null | Out-Null
} else {
  Copy-Item (Join-Path $buildDir '*') $OutDir -Recurse -Force -ErrorAction SilentlyContinue
}
Remove-Item -Recurse -Force $buildDir -ErrorAction SilentlyContinue

Write-Host "已组装: $OutDir"
Get-ChildItem $OutDir | ForEach-Object { "  " + $_.Name }
if ($refreshWarn) {
  Write-Warning "部分旧文件正被运行中的客户端 / WireGuard 服务占用，已保留；dist\CrewPlatform 可能未完全更新（请先关闭客户端后重跑，或直接解压新 zip 到新目录）：$refreshWarn"
}
