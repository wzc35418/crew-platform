<#
.SYNOPSIS
  卸载 Crew Platform Windows Server 一键服务端（保留/删除数据可参数控制）。

.DESCRIPTION
  停止并删除计划任务 CrewPlatformServer、卸载 WireGuard 隧道服务、移除防火墙规则；
  默认保留安装目录（数据/配置/日志）方便备份；加 -RemoveInstallDir 彻底删除。
  需管理员 PowerShell。

.EXAMPLE
  .\uninstall-server.ps1
  .\uninstall-server.ps1 -RemoveInstallDir
#>
[CmdletBinding()]
param(
  [string]$InstallDir = 'C:\CrewPlatform\server',
  [string]$WgIface = 'wg0',
  [string]$TaskName = 'CrewPlatformServer',
  [int]$Port = 18080,
  [int]$VpnPort = 51820,
  [switch]$RemoveInstallDir
)
$ErrorActionPreference = 'Continue'
function Write-Info([string]$m) { Write-Host "[crew] $m" -ForegroundColor Cyan }
function Write-Warn2([string]$m) { Write-Host "[crew][warn] $m" -ForegroundColor Yellow }

$isAdmin = $false
try {
  $id = [Security.Principal.WindowsIdentity]::GetCurrent()
  $isAdmin = (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
} catch { }
if (-not $isAdmin) { Write-Warn2 '建议以管理员身份运行（否则可能无法删除计划任务/隧道服务/防火墙规则）'; }

Write-Info "停止计划任务 $TaskName ..."
schtasks /End /TN $TaskName 2>$null | Out-Null
& taskkill /IM crewserver.exe /F 2>$null | Out-Null
schtasks /Delete /TN $TaskName /F 2>$null | Out-Null

$wgExe = Join-Path $InstallDir 'wireguard\wireguard.exe'
if (Test-Path $wgExe) {
  Write-Info "卸载 WireGuard 隧道 $WgIface ..."
  & $wgExe /uninstalltunnelservice $WgIface 2>$null | Out-Null
} else {
  Write-Warn2 "未找到 $wgExe（跳过隧道卸载；如有 WireGuardTunnel`$$WgIface 服务请手动移除）"
}

Write-Info '移除防火墙规则 ...'
foreach ($n in @("Crew Platform HTTP ($Port)", "Crew Platform WireGuard (UDP $VpnPort)", 'Crew Platform VPN Subnet')) {
  Get-NetFirewallRule -DisplayName $n -ErrorAction SilentlyContinue | Remove-NetFirewallRule -ErrorAction SilentlyContinue
}

if ($RemoveInstallDir) {
  Write-Info "删除安装目录 $InstallDir ..."
  Remove-Item -Recurse -Force $InstallDir -ErrorAction SilentlyContinue
} else {
  Write-Info "已保留安装目录 $InstallDir（数据/配置/日志；需要彻底删除请加 -RemoveInstallDir）"
}
Write-Info '完成。'
