<#
.SYNOPSIS
  组装 Windows Server 一键服务端目录 dist\ServerOneclick\（可压缩后上传到服务器）。

.DESCRIPTION
  内容：install-server.ps1、uninstall-server.ps1、crewserver.exe（Windows x64）、
        wireguard\wireguard.exe（官方 WireGuard for Windows，内置，服务器无需单独安装）、license/notice、README.txt。
  上传到 Windows Server 后（管理员 PowerShell）：
        .\install-server.ps1 -AdminPassword '强密码'
  脚本会装到 C:\CrewPlatform\server，注册计划任务、WireGuard 隧道、防火墙。

.EXAMPLE
  pwsh -File scripts\package-server.ps1
  pwsh -File scripts\package-server.ps1 -Zip
#>
[CmdletBinding()]
param(
  [string]$OutDir = (Join-Path (Split-Path -Parent $PSScriptRoot) 'dist\ServerOneclick'),
  [switch]$Zip
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$bin = Join-Path $repo 'bin'
$oneclick = Join-Path $repo 'deploy\oneclick'

$need = @(
  (Join-Path $bin 'crewserver.exe'),
  (Join-Path $bin 'wireguard\wireguard.exe'),
  (Join-Path $oneclick 'install-server.ps1'),
  (Join-Path $oneclick 'uninstall-server.ps1')
)
foreach ($p in $need) {
  if (-not (Test-Path $p)) {
    throw "缺少 $p。请先构建 crewserver.exe（go build -o bin\crewserver.exe ./cmd/crewserver）、准备 bin\wireguard\wireguard.exe（官方 WireGuard for Windows）并确保 deploy\oneclick 脚本存在。"
  }
}

if (Test-Path $OutDir) { Remove-Item -Recurse -Force $OutDir }
New-Item -ItemType Directory -Force -Path $OutDir, (Join-Path $OutDir 'wireguard') | Out-Null
Copy-Item (Join-Path $bin 'crewserver.exe') (Join-Path $OutDir 'crewserver.exe') -Force
Copy-Item (Join-Path $oneclick 'uninstall-server.ps1') (Join-Path $OutDir 'uninstall-server.ps1') -Force
Copy-Item (Join-Path $bin 'wireguard\*') (Join-Path $OutDir 'wireguard') -Recurse -Force

# Windows PowerShell 5.1 会把无 BOM 的 UTF-8 脚本按 ANSI 解析导致中文乱码/语法错误；下面写 install-server.ps1 时强制 UTF-8 BOM。
$utf8Bom = New-Object System.Text.UTF8Encoding($true)

# 把 wireguard\ 压成 zip+base64 内嵌进 install-server.ps1：服务器上即使只复制了 install-server.ps1 + crewserver.exe 也能装好 WireGuard。
$tplPath = Join-Path $oneclick 'install-server.ps1'
$tpl = [System.IO.File]::ReadAllText($tplPath, [System.Text.Encoding]::UTF8)
$oldLine = '$script:EmbeddedWireGuardZipB64 = ' + "''"
if (-not $tpl.Contains($oldLine)) { throw "install-server.ps1 模板缺少内嵌占位行（$oldLine），无法注入 WireGuard 载荷。" }
$tmpZip = Join-Path ([System.IO.Path]::GetTempPath()) ('crew-wg-embed-' + [guid]::NewGuid().ToString('N') + '.zip')
try {
  Compress-Archive -Path (Join-Path $bin 'wireguard\*') -DestinationPath $tmpZip -Force
  $b64 = [Convert]::ToBase64String([System.IO.File]::ReadAllBytes($tmpZip))
  $chunked = $b64 -replace '(.{4000})', "`$1`r`n"
  $embeddedBlock = "`$script:EmbeddedWireGuardZipB64 = @'`r`n$chunked`r`n'@"
  $newTpl = $tpl.Replace($oldLine, $embeddedBlock)
  [System.IO.File]::WriteAllText((Join-Path $OutDir 'install-server.ps1'), $newTpl, $utf8Bom)
  Write-Host ("已内嵌 WireGuard 载荷到 install-server.ps1（zip {0:N1} MB → base64 {1:N1} MB）" -f ((Get-Item $tmpZip).Length / 1MB), ($b64.Length / 1MB))
} finally {
  Remove-Item -Force $tmpZip -ErrorAction SilentlyContinue
}
# uninstall 脚本也统一写 UTF-8 BOM
$uninstPath = Join-Path $OutDir 'uninstall-server.ps1'
$uninstTxt = [System.IO.File]::ReadAllText($uninstPath, [System.Text.Encoding]::UTF8)
[System.IO.File]::WriteAllText($uninstPath, $uninstTxt, $utf8Bom)

@'
Crew Platform Windows Server 一键服务端
=========================================

前置：Windows Server 2016/2019/2022/2025 x64；管理员 PowerShell；云服务器安全组已放行或准备放行 TCP 18080 与 UDP 51820。

安装（管理员 PowerShell，在本目录执行）：
  powershell -ExecutionPolicy Bypass -File .\install-server.ps1 -AdminPassword '换成至少10位的强密码'
  可选参数：-Port 18080  -VpnEndpoint 106.54.223.171:51820  -AdminUser admin  -SkipWireGuard（不用 VPN）
  不想配 Web 管理 IP 白名单可不设；如只允许 VPN 内访问管理后台，可在 C:\CrewPlatform\server\crewserver.env 里取消 CREW_ADMIN_ALLOW_CIDRS 注释后运行 restart-crewserver.cmd。
  说明：WireGuard 已同时内嵌在 install-server.ps1 里（base64），所以服务器上只需要 install-server.ps1 + crewserver.exe 两个文件即可；
        本目录的 wireguard\ 文件夹也随包附带（若存在则优先使用它，内容相同）。

脚本会做：
  - 安装 crewserver 到 C:\CrewPlatform\server\crewserver.exe，数据在 data\crew.db，日志在 logs\crewserver.log；
  - 用本目录 wireguard\wireguard.exe 安装 WireGuard 隧道服务（WireGuardTunnel$wg0，UDP 51820），生成服务端密钥并写入 crewserver.env 的 CREW_VPN_SERVER_PUBLIC_KEY；
  - 注册计划任务 CrewPlatformServer（开机自启，SYSTEM）；
  - 防火墙放行 TCP 18080、UDP 51820；
  - 输出访问地址 http://106.54.223.171:18080/、管理员账号密码、WireGuard 公钥。
之后客户端注册/撤销 VPN peer 时，crewserver 会自动重写 wg0.conf 的 [Peer] 并重启隧道服务，无需手工同步。

管理（C:\CrewPlatform\server 下）：
  stop-crewserver.cmd / run-crewserver.cmd / restart-crewserver.cmd
  schtasks /Query /TN CrewPlatformServer
  Get-Content .\logs\crewserver.log -Tail 50

卸载（管理员）：
  powershell -ExecutionPolicy Bypass -File .\uninstall-server.ps1            # 保留数据
  powershell -ExecutionPolicy Bypass -File .\uninstall-server.ps1 -RemoveInstallDir

安全提示：当前为 IP + HTTP 明文。有域名后建议用 Caddy/Nginx 做 HTTPS 反代并设 CREW_TRUST_PROXY=true、
关闭 18080 公网直连；管理后台可用 CREW_ADMIN_ALLOW_CIDRS=10.66.0.0/24 限制到 VPN 内访问。

内置组件：wireguard.exe 为官方 WireGuard for Windows（GPLv2，https://www.wireguard.com），仅用于本私有部署，来源与许可见 wireguard\NOTICE.txt 与各 LICENSE 文件。
'@ | Set-Content (Join-Path $OutDir 'README.txt') -Encoding UTF8

Write-Host "已组装: $OutDir"
Get-ChildItem $OutDir -Recurse -Depth 1 | ForEach-Object { $_.FullName.Substring((Resolve-Path $OutDir).Path.Length + 1) }
if ($Zip) {
  $zipPath = Join-Path (Split-Path -Parent $OutDir) 'ServerOneclick.zip'
  if (Test-Path $zipPath) { Remove-Item -Force $zipPath }
  Compress-Archive -Path (Join-Path $OutDir '*') -DestinationPath $zipPath -Force
  Write-Host "已压缩: $zipPath ($([math]::Round((Get-Item $zipPath).Length/1MB,1)) MB)"
}
