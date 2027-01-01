<#
.SYNOPSIS
  获取内置 WireGuard for Windows 组件（官方 wireguard.exe + wintun.dll + licenses）到 bin\wireguard\。

.DESCRIPTION
  本机访问 download.wireguard.com 可能超时；脚本从 npm 包 the-wireguard-effect（其 dist/ 内附官方
  WireGuard for Windows 分发的 wireguard.exe v1.1、wintun.dll、license 与 wireguard-go 二进制）提取所需文件。

  产出：<Dest>\wireguard.exe（官方 WireGuard for Windows，ProductName=WireGuard）、wintun.dll、
        LICENSE-wintun.txt、LICENSE-wireguard-go.txt、LICENSE-wireguard-tools.txt、NOTICE.txt。
  scripts\package-client.ps1 与 scripts\package-server.ps1 会把该目录打进各自的一键包。

  如你能直接访问 https://www.wireguard.com/install/ ，也可手工安装/解压官方分发包后把
  wireguard.exe（及 wintun.dll 等）放到本目录，效果相同。

.EXAMPLE
  pwsh -File scripts\fetch-wireguard.ps1
  pwsh -File scripts\fetch-wireguard.ps1 -Version 0.0.73
#>
[CmdletBinding()]
param(
  [string]$Dest = (Join-Path (Split-Path -Parent $PSScriptRoot) 'bin\wireguard'),
  [string]$Version = 'latest',
  [string]$Package = 'the-wireguard-effect'
)
$ErrorActionPreference = 'Stop'

Write-Host "查询 npm $Package@$Version ..."
$metaUrl = if ($Version -eq 'latest') { "https://registry.npmjs.org/$Package/latest" } else { "https://registry.npmjs.org/$Package/$Version" }
$meta = Invoke-RestMethod -Uri $metaUrl -TimeoutSec 60
if (-not $meta.dist -or -not $meta.dist.tarball) { throw "npm 元数据缺少 dist.tarball（$metaUrl）" }
$tarball = $meta.dist.tarball
$ver = $meta.version
Write-Host "下载 $tarball ($ver) ..."

$work = Join-Path ([System.IO.Path]::GetTempPath()) ("crew-wg-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $work | Out-Null
try {
  $tgz = Join-Path $work 'pkg.tgz'
  & curl.exe -sS -L -m 300 -o $tgz $tarball
  if ($LASTEXITCODE -ne 0 -or -not (Test-Path $tgz)) { throw "下载失败：$tarball" }
  $tar = Get-ChildItem 'C:\Windows\System32\tar.exe' -ErrorAction SilentlyContinue
  if (-not $tar) { throw '找不到 Windows 自带 tar.exe（需要 Windows 10 1803+/Server 2019+）' }
  & $tar.FullName -xzf $tgz -C $work
  if ($LASTEXITCODE -ne 0) { throw '解压 npm 包失败' }
  $dist = Join-Path $work 'package\dist'
  foreach ($f in 'win32-amd64-wireguard.exe', 'wintun.dll', 'LICENSE-wintun', 'LICENSE-wireguard-go', 'LICENSE-wireguard-tools') {
    if (-not (Test-Path (Join-Path $dist $f))) { throw "包内缺少 $f（$Package@$ver 结构可能已变化）" }
  }
  $vi = (Get-Item (Join-Path $dist 'win32-amd64-wireguard.exe')).VersionInfo
  if ($vi.ProductName -notmatch 'WireGuard') { throw "win32-amd64-wireguard.exe 不是官方 WireGuard（ProductName=$($vi.ProductName)）" }

  New-Item -ItemType Directory -Force -Path $Dest | Out-Null
  Copy-Item (Join-Path $dist 'win32-amd64-wireguard.exe') (Join-Path $Dest 'wireguard.exe') -Force
  Copy-Item (Join-Path $dist 'wintun.dll') (Join-Path $Dest 'wintun.dll') -Force
  Copy-Item (Join-Path $dist 'LICENSE-wintun') (Join-Path $Dest 'LICENSE-wintun.txt') -Force
  Copy-Item (Join-Path $dist 'LICENSE-wireguard-go') (Join-Path $Dest 'LICENSE-wireguard-go.txt') -Force
  Copy-Item (Join-Path $dist 'LICENSE-wireguard-tools') (Join-Path $Dest 'LICENSE-wireguard-tools.txt') -Force
  @"
wireguard.exe (official WireGuard for Windows, version $($vi.FileVersion), $($vi.LegalCopyright))
Source: https://git.zx2c4.com/wireguard-windows/  (GPLv2)
Obtained from npm package $Package@$ver (bundled official distribution). This copy is bundled with Crew Platform
so users do not need to install WireGuard separately. wintun.dll is (c) WireGuard LLC, see LICENSE-wintun.txt.
"@ | Set-Content (Join-Path $Dest 'NOTICE.txt') -Encoding UTF8
  Write-Host "已安装内置 WireGuard 到: $Dest"
  Get-ChildItem $Dest | Select-Object Name, @{n = 'MB'; e = { [math]::Round($_.Length / 1MB, 2) } } | Format-Table -AutoSize | Out-String | Write-Host
} finally {
  Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
}
