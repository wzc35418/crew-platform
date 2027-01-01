<#
.SYNOPSIS
  下载并解压上游 gbe_fork release 到本地 GBE 载荷目录（供 crew-compat 使用）。

.DESCRIPTION
  gbe_fork 上游 release: https://github.com/Detanup01/gbe_fork/releases/tag/release-2026_09_27
  默认下载 emu-win-release-vs22.7z 并校验 SHA-256（2026-12-30 核对的值）。
  解压后把 release/ 下的内容平铺到 -Dest，使 -Dest 下直接有 regular/ 与 steamclient_experimental/。

  crew-compat 可以直接用 --gbe-dir 指向本脚本产出的目录（或指向你手工解压出来的 release/ 目录）。

.EXAMPLE
  pwsh -File scripts/fetch-gbe.ps1
  pwsh -File scripts/fetch-gbe.ps1 -Dest D:\gbe\2026_09_27 -Mirror https://ghproxy.net/
#>
[CmdletBinding()]
param(
  [string]$Version = 'release-2026_09_27',
  # 默认放到仓库 bin\gbe\2026_09_27（与客户端安装目录布局一致：<安装目录>\gbe\2026_09_27）。
  [string]$Dest = (Join-Path (Split-Path -Parent $PSScriptRoot) 'bin\gbe\2026_09_27'),
  [string]$Mirror = '',
  [switch]$Force
)

$ErrorActionPreference = 'Stop'

# 截至 2026-12-30 核对的官方 emu-win-release-vs22.7z 信息
$assetName = 'emu-win-release-vs22.7z'
$expectedSha256 = '300186c34f49a9ea75b33ce2af299267cc1dad0225cf45e81a229578d4e11c85'
$expectedSize = 13455496
$tag = $Version
if ($Version -notmatch '^release-') { $tag = "release-$Version" }

if ($tag -ne 'release-2026_09_27') {
  Write-Warning "脚本内置的 SHA-256 仅对应 release-2026_09_27；$tag 将跳过哈希校验，请自行核对下载文件。"
  $expectedSha256 = ''
}

if (-not (Test-Path $Dest) -or $Force) {
  $work = Join-Path ([System.IO.Path]::GetTempPath()) ("crew-gbe-" + [guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Force -Path $work | Out-Null
  $archive = Join-Path $work $assetName
  $official = "https://github.com/Detanup01/gbe_fork/releases/download/$tag/$assetName"
  $urls = @()
  if ($Mirror) { $urls += ($Mirror.TrimEnd('/') + '/' + $official) }
  $urls += $official
  $urls += ("https://ghproxy.net/" + $official)
  $urls += ("https://gh-proxy.com/" + $official)
  $urls += ("https://ghfast.top/" + $official)

  $ok = $false
  foreach ($u in $urls) {
    Write-Host "下载: $u"
    try {
      # -k: 某些网络环境下 GitHub 证书链/镜像证书异常；下载后用 SHA-256 校验完整性。
      & curl.exe -k -L -sS --max-time 600 -o $archive $u
      if ($LASTEXITCODE -eq 0 -and (Test-Path $archive) -and (Get-Item $archive).Length -gt 5000000) {
        $ok = $true
        break
      }
      Write-Warning "下载失败（exit=$LASTEXITCODE），尝试下一个镜像..."
    } catch {
      Write-Warning "下载异常: $($_.Exception.Message)"
    }
  }
  if (-not $ok) {
    Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
    throw "无法下载 $assetName（官方源与镜像均失败）。请手动从 https://github.com/Detanup01/gbe_fork/releases/tag/$tag 下载后解压，并把 release/ 目录内容放到 $Dest。"
  }

  $len = (Get-Item $archive).Length
  $sha = (Get-FileHash $archive -Algorithm SHA256).Hash.ToLower()
  Write-Host "已下载 $assetName  size=$len  sha256=$sha"
  if ($expectedSize -and $len -ne $expectedSize) {
    throw "文件大小不符（期望 $expectedSize，实际 $len）。已中止，未解压。"
  }
  if ($expectedSha256 -and $sha -ne $expectedSha256) {
    throw "SHA-256 不符（期望 $expectedSha256）。已中止，未解压。"
  }

  # bsdtar (Windows 自带 tar.exe) 可解 7z。解到临时目录后平铺 release/。
  $extract = Join-Path $work 'extract'
  New-Item -ItemType Directory -Force -Path $extract | Out-Null
  & tar.exe -xf $archive -C $extract
  if ($LASTEXITCODE -ne 0) { throw "解压失败（tar.exe exit=$LASTEXITCODE）" }
  $releaseRoot = Join-Path $extract 'release'
  if (-not (Test-Path $releaseRoot)) {
    $cand = Get-ChildItem $extract -Recurse -Directory -Filter 'steamclient_experimental' -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($cand) { $releaseRoot = $cand.Parent.FullName } else { throw "解压后找不到 release/ 目录" }
  }

  if (Test-Path $Dest) { Remove-Item -Recurse -Force $Dest }
  New-Item -ItemType Directory -Force -Path $Dest | Out-Null
  Copy-Item -Path (Join-Path $releaseRoot '*') -Destination $Dest -Recurse -Force
  Write-Host "已安装 GBE 载荷到: $Dest"
  Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
} else {
  Write-Host "目标已存在: $Dest（如需重新下载请加 -Force）"
}

$must = @('regular\x64\steam_api64.dll', 'steamclient_experimental\steamclient64.dll', 'steamclient_experimental\GameOverlayRenderer64.dll', 'steamclient_experimental\steamclient_loader_x64.exe')
$missing = @($must | Where-Object { -not (Test-Path (Join-Path $Dest $_)) })
if ($missing.Count -gt 0) {
  Write-Error ("载荷缺少文件: " + ($missing -join ', '))
} else {
  Write-Host "GBE 载荷就绪。使用示例: crew-compat install --game-dir <游戏目录> --manifest <crewpack.json> --gbe-dir `"$Dest`" --overlay=true --json"
}
