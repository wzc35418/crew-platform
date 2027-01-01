<#
.SYNOPSIS
  Crew Platform 一键可重复冒烟（只依赖仓库内 testdata 夹具与 .tools 工具链，可在干净 clone 上运行）。

.DESCRIPTION
  流程：go build/vet/test → 构建 bin 下 3 个 CLI/服务端 → 临时目录内 crewpack build/verify/inspect/extract
  → crew-compat 用 testdata/gbe 夹具做 install/verify/launch-info/篡改检测/repair/uninstall 快照对比
  → 在 18090 端口用独立临时 DB 启动 crewserver → REST 冒烟（健康/无注册/登录/建 member/403/聊天/VPN/清单/限流/安全头）
  → 停止进程并清理临时目录。任何失败最终以非零退出码结束。

  不会修改仓库内的产品文件；临时数据放在 .tools/qa/smoke-<时间戳>/（.tools 已 gitignore，结束时删除）。
  不依赖 .tools/research 下的真实 GBE release。

.EXAMPLE
  pwsh -NoProfile -File scripts/smoke.ps1
  pwsh -NoProfile -File scripts/smoke.ps1 -SkipGoTests   # 仅跳过 go test，其余照跑
#>
[CmdletBinding()]
param(
  [int]$Port = 18090,
  [switch]$SkipGoTests
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
. (Join-Path $root 'scripts\env.ps1')

$script:Failures = New-Object System.Collections.Generic.List[string]
$script:Passed = 0
function Pass([string]$name) { $script:Passed++; Write-Host "  [PASS] $name" }
function Fail([string]$name, [string]$detail = '') { $script:Failures.Add("$name $detail"); Write-Host "  [FAIL] $name $detail" -ForegroundColor Red }
function Assert([string]$name, [bool]$cond, [string]$detail = '') { if ($cond) { Pass $name } else { Fail $name $detail } }
function Step([string]$title) { Write-Host "`n== $title ==" -ForegroundColor Cyan }

function Invoke-Rest {
  param([string]$Method, [string]$Path, [string]$Token = '', $Body = $null, [hashtable]$Headers = @{})
  $h = @{}
  foreach ($k in $Headers.Keys) { $h[$k] = $Headers[$k] }
  if ($Token) { $h['Authorization'] = "Bearer $Token" }
  $args = @{ Method = $Method; Uri = ($script:Base + $Path); Headers = $h; SkipHttpErrorCheck = $true; TimeoutSec = 15 }
  if ($null -ne $Body) {
    $args['ContentType'] = 'application/json'
    $args['Body'] = ($Body | ConvertTo-Json -Depth 20 -Compress)
  }
  $resp = Invoke-WebRequest @args
  $data = $null
  if ($resp.Content) { try { $data = $resp.Content | ConvertFrom-Json -Depth 30 } catch { $data = $resp.Content } }
  return [pscustomobject]@{ Status = [int]$resp.StatusCode; Data = $data; Text = [string]$resp.Content; Headers = $resp.Headers }
}

function Snapshot([string]$dir) {
  $res = @{}
  Get-ChildItem -LiteralPath $dir -Recurse -Force | ForEach-Object {
    $rel = $_.FullName.Substring($dir.Length).TrimStart('\')
    if ($_.PSIsContainer) { $res["$rel/"] = 'DIR' }
    else { $res[$rel] = (Get-FileHash -Algorithm SHA256 -LiteralPath $_.FullName).Hash }
  }
  return $res
}
function Compare-Snapshot($a, $b) {
  $diff = @()
  foreach ($k in $a.Keys) {
    if (-not $b.ContainsKey($k)) { $diff += "missing:$k" }
    elseif ($a[$k] -ne $b[$k]) { $diff += "changed:$k" }
  }
  foreach ($k in $b.Keys) { if (-not $a.ContainsKey($k)) { $diff += "extra:$k" } }
  return $diff
}

$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$work = Join-Path $root ".tools\qa\smoke-$stamp"
New-Item -ItemType Directory -Force -Path $work | Out-Null
$serverProc = $null
$binDir = Join-Path $root 'bin'
$pack = Join-Path $binDir 'crewpack.exe'
$compat = Join-Path $binDir 'crew-compat.exe'
$serverExe = Join-Path $binDir 'crewserver.exe'
$fixtureGbe = Join-Path $root 'testdata\gbe\fixture-gbe-2026_09_27'
$sampleGame = Join-Path $root 'testdata\crewpack\sample-game'
$exeRel = 'DemoGame/Binaries/Win64/DemoGame-Win64-Shipping.exe'
$adminUser = 'admin'
$adminPass = 'Smoke-Admin-Pass-2026'
$memberPass = 'Smoke-Member-Pass-2026'

try {
  Step '1. Go build / vet / test'
  Push-Location $root
  try {
    & go build ./... 2>&1 | ForEach-Object { Write-Host "    $_" }
    Assert 'go build ./...' ($LASTEXITCODE -eq 0)
    & go vet ./... 2>&1 | ForEach-Object { Write-Host "    $_" }
    Assert 'go vet ./...' ($LASTEXITCODE -eq 0)
    if (-not $SkipGoTests) {
      & go test ./... -count=1 2>&1 | ForEach-Object { Write-Host "    $_" }
      Assert 'go test ./... -count=1' ($LASTEXITCODE -eq 0)
    } else { Write-Host '    (go test skipped by -SkipGoTests)' }
    & go build -o $serverExe ./cmd/crewserver 2>&1 | Out-Null; Assert 'build bin/crewserver.exe' ($LASTEXITCODE -eq 0)
    & go build -o $pack ./cmd/crewpack 2>&1 | Out-Null; Assert 'build bin/crewpack.exe' ($LASTEXITCODE -eq 0)
    & go build -o $compat ./cmd/crew-compat 2>&1 | Out-Null; Assert 'build bin/crew-compat.exe' ($LASTEXITCODE -eq 0)
  } finally { Pop-Location }

  Step '2. crewpack build / verify / inspect / extract（夹具）'
  $gameDir = Join-Path $work 'sample-game'
  Copy-Item -Recurse $sampleGame $gameDir
  $zip = Join-Path $work 'demo-game-1.0.0.zip'
  $out = & $pack build --game-dir $gameDir --id demo-game --title 'Demo Game' --version '1.0.0' --mode prepared --appid 4824220 --exe $exeRel --installed=true --gbe-release 2026_09_27 --out $zip 2>&1 | Out-String
  Assert 'crewpack build exit 0' ($LASTEXITCODE -eq 0) $out.Trim()
  $bj = $out.Trim() | ConvertFrom-Json
  Assert 'build JSON has archiveSha256/fileCount' ([bool]$bj.archiveSha256 -and $bj.fileCount -eq 5) $out.Trim()
  $zipHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $zip).Hash.ToLower()
  Assert 'build JSON sha == actual zip sha' ($bj.archiveSha256 -eq $zipHash)
  Assert 'sidecar <zip>.sha256 exists and matches' ((Test-Path "$zip.sha256") -and ((Get-Content "$zip.sha256" -Raw).Trim().StartsWith($zipHash)))
  & $pack verify --json $zip *> $null; Assert 'verify --json <zip> exit 0' ($LASTEXITCODE -eq 0)
  & $pack verify $zip --json *> $null; Assert 'verify <zip> --json exit 0' ($LASTEXITCODE -eq 0)
  $insp = (& $pack inspect --json $zip 2>&1 | Out-String).Trim() | ConvertFrom-Json
  Assert 'inspect returns manifest + archiveSha256' ($insp.manifest.gameId -eq 'demo-game' -and $insp.archiveSha256 -eq $zipHash)
  $dest = Join-Path $work 'extracted'
  $ex = (& $pack extract --dest $dest --json $zip 2>&1 | Out-String)
  Assert 'extract exit 0' ($LASTEXITCODE -eq 0) $ex.Trim()
  $man = Get-Content (Join-Path $dest 'crewpack.json') -Raw | ConvertFrom-Json
  $hashOk = $true
  foreach ($f in $man.files) {
    $p = Join-Path $dest $f.path
    if (-not (Test-Path -LiteralPath $p) -or ((Get-FileHash -Algorithm SHA256 -LiteralPath $p).Hash.ToLower() -ne $f.sha256)) { $hashOk = $false }
  }
  Assert 'extracted files match manifest sha256' $hashOk
  $again = (& $pack extract --dest $dest --json $zip 2>&1 | Out-String)
  Assert 'second extract to same dest rejected (exit 2)' ($LASTEXITCODE -eq 2) $again.Trim()
  $again2 = (& $pack extract --dest $dest --replace --json $zip 2>&1 | Out-String)
  Assert 'extract --replace succeeds' ($LASTEXITCODE -eq 0) $again2.Trim()
  Assert 'no .partial/.old leftovers after replace' (@(Get-ChildItem (Join-Path $work 'extracted.*') -Force -ErrorAction SilentlyContinue).Count -eq 0)
  $tampered = Join-Path $work 'tampered.zip'
  Copy-Item $zip $tampered
  $bytes = [System.IO.File]::ReadAllBytes($tampered); $bytes[100] = $bytes[100] -bxor 0xFF; [System.IO.File]::WriteAllBytes($tampered, $bytes)
  & $pack verify $tampered --json *> $null
  Assert 'verify rejects tampered zip (exit 2)' ($LASTEXITCODE -eq 2)

  Step '3. crew-compat 全流程（夹具 GBE 载荷，逐文件快照对比）'
  $manifestPath = Join-Path $dest 'crewpack.json'
  function Run-CompatFlow([string]$label, [string]$mode, [string]$overlay) {
    $g = Join-Path $work ("game-" + $label)
    Copy-Item -Recurse (Join-Path $dest 'game') $g
    $before = Snapshot $g
    $origSteam = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $g 'steam_api64.dll')).Hash
    $inst = (& $compat install --game-dir $g --manifest $manifestPath --appid 4824220 --gbe-dir $fixtureGbe --account-name 'Smoke Tester' --language schinese --mode $mode "--overlay=$overlay" --json 2>&1 | Out-String).Trim()
    Assert "[$label] install exit 0" ($LASTEXITCODE -eq 0) $inst
    $st = Get-Content (Join-Path $g '.crewcompat\state.json') -Raw | ConvertFrom-Json
    if ($mode -eq 'steamclient') {
      Assert "[$label] mode=steamclient launchVia=loader" ($st.mode -eq 'steamclient' -and $st.launchVia -eq 'loader') "mode=$($st.mode) via=$($st.launchVia)"
      Assert "[$label] original steam_api64.dll untouched" ((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $g 'steam_api64.dll')).Hash -eq $origSteam)
      Assert "[$label] ColdClientLoader.ini generated" (Test-Path (Join-Path $g 'ColdClientLoader.ini'))
    } else {
      Assert "[$label] mode=regular launchVia=direct" ($st.mode -eq 'regular' -and $st.launchVia -eq 'direct') "mode=$($st.mode) via=$($st.launchVia)"
      Assert "[$label] steam_api64.dll replaced" ((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $g 'steam_api64.dll')).Hash -ne $origSteam)
      Assert "[$label] original steam_api64.dll backed up" ((Test-Path (Join-Path $g '.crewcompat\backup\steam_api64.dll')) -and ((Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $g '.crewcompat\backup\steam_api64.dll')).Hash -eq $origSteam))
    }
    $vf = (& $compat verify --game-dir $g --json 2>&1 | Out-String).Trim()
    Assert "[$label] verify ok" ($LASTEXITCODE -eq 0 -and $vf -match '"ok":true') $vf
    $li = (& $compat launch-info --game-dir $g --json 2>&1 | Out-String).Trim() | ConvertFrom-Json
    if ($mode -eq 'steamclient') { Assert "[$label] launch-info -> loader" ($li.launchVia -eq 'loader' -and $li.executable -eq 'steamclient_loader_x64.exe') $li | Out-Null }
    else { Assert "[$label] launch-info -> manifest exe" ($li.launchVia -eq 'direct' -and $li.executable -eq $exeRel) $li | Out-Null }
    $tfile = if ($mode -eq 'steamclient') { 'steamclient64.dll' } else { 'steam_api64.dll' }
    [System.IO.File]::AppendAllText((Join-Path $g $tfile), "`nTAMPERED-BY-SMOKE")
    $vt = (& $compat verify --game-dir $g --json 2>&1 | Out-String).Trim()
    Assert "[$label] verify detects tamper (exit 2, file_*_mismatch)" ($LASTEXITCODE -eq 2 -and $vt -match 'file_(hash|size)_mismatch') $vt
    $rp = (& $compat repair --game-dir $g --gbe-dir $fixtureGbe --json 2>&1 | Out-String).Trim()
    Assert "[$label] repair exit 0" ($LASTEXITCODE -eq 0) $rp
    $vr = (& $compat verify --game-dir $g --json 2>&1 | Out-String).Trim()
    Assert "[$label] verify ok after repair" ($LASTEXITCODE -eq 0 -and $vr -match '"ok":true') $vr
    $un = (& $compat uninstall --game-dir $g --json 2>&1 | Out-String).Trim()
    Assert "[$label] uninstall exit 0" ($LASTEXITCODE -eq 0) $un
    $diff = @(Compare-Snapshot $before (Snapshot $g))
    Assert "[$label] uninstall restores initial snapshot" ($diff.Count -eq 0) ($diff -join ',')
  }
  Run-CompatFlow 'steamclient' 'steamclient' 'true'
  Run-CompatFlow 'regular' 'regular' 'false'

  Step '4. crewserver 独立实例（端口 18090，全新 DB）'
  $srvDir = Join-Path $work 'server'
  New-Item -ItemType Directory -Force -Path $srvDir | Out-Null
  $env:CREW_LISTEN = "127.0.0.1:$Port"
  $env:CREW_DATA_DIR = $srvDir
  $env:CREW_DB = (Join-Path $srvDir 'crew.db')
  $env:CREW_ADMIN_USER = $adminUser
  $env:CREW_ADMIN_PASSWORD = $adminPass
  $env:CREW_LOG_LEVEL = 'info'
  $serverLog = Join-Path $srvDir 'server.log'
  $serverProc = Start-Process -FilePath $serverExe -RedirectStandardOutput $serverLog -RedirectStandardError (Join-Path $srvDir 'server.err.log') -PassThru -WindowStyle Hidden
  $script:Base = "http://127.0.0.1:$Port"
  $ready = $false
  for ($i = 0; $i -lt 40; $i++) {
    Start-Sleep -Milliseconds 250
    try { $h = Invoke-Rest -Method GET -Path '/healthz'; if ($h.Status -eq 200) { $ready = $true; break } } catch { }
  }
  if (-not $ready) { throw "crewserver 未在 18090 就绪（日志：$serverLog）" }
  Pass 'server started on 127.0.0.1:18090 with fresh DB'

  $h = Invoke-Rest -Method GET -Path '/healthz'
  Assert 'GET /healthz -> 200 {status:ok}' ($h.Status -eq 200 -and $h.Data.status -eq 'ok' -and @($h.Data.PSObject.Properties).Count -eq 1)
  foreach ($pair in @(@('POST', '/register'), @('POST', '/signup'), @('POST', '/api/v1/auth/register'), @('POST', '/api/v1/auth/signup'))) {
    $x = Invoke-Rest -Method $pair[0] -Path $pair[1] -Body @{ username = 'hacker'; password = 'Hacker-Pass-12345' }
    Assert "no registration: $($pair[0]) $($pair[1]) -> 404/405" (@(404, 405) -contains $x.Status) "got $($x.Status)"
  }
  $x = Invoke-Rest -Method POST -Path '/api/v1/auth/login' -Body @{ username = $adminUser; password = 'wrong-password-123' }
  Assert 'wrong password -> 401 invalid_credentials' ($x.Status -eq 401 -and $x.Data.error -eq 'invalid_credentials')
  $x = Invoke-Rest -Method POST -Path '/api/v1/auth/login' -Body @{ username = $adminUser; password = $adminPass }
  Assert 'admin login -> 200 token/user' ($x.Status -eq 200 -and [bool]$x.Data.token -and $x.Data.user.role -eq 'admin')
  $adminToken = $x.Data.token; $adminId = $x.Data.user.id
  $x = Invoke-Rest -Method GET -Path '/api/v1/me' -Token $adminToken
  Assert 'GET /me admin' ($x.Status -eq 200 -and $x.Data.username -eq $adminUser)
  $x = Invoke-Rest -Method GET -Path '/api/v1/me'
  Assert 'GET /me without token -> 401 unauthorized' ($x.Status -eq 401 -and $x.Data.error -eq 'unauthorized')
  $x = Invoke-Rest -Method POST -Path '/api/v1/admin/users' -Token $adminToken -Body @{ username = 'member1'; displayName = 'Smoke Member'; password = $memberPass; role = 'member' }
  Assert 'admin creates member1 -> 201' ($x.Status -eq 201 -and $x.Data.role -eq 'member')
  $memberId = $x.Data.id
  $x = Invoke-Rest -Method POST -Path '/api/v1/auth/login' -Body @{ username = 'member1'; password = $memberPass }
  Assert 'member login -> 200' ($x.Status -eq 200 -and $x.Data.user.role -eq 'member')
  $memberToken = $x.Data.token
  $x = Invoke-Rest -Method GET -Path '/api/v1/admin/users' -Token $memberToken
  Assert 'member -> admin API 403 forbidden' ($x.Status -eq 403 -and $x.Data.error -eq 'forbidden') "got $($x.Status)"
  $x = Invoke-Rest -Method GET -Path '/api/v1/admin/users' -Token $adminToken
  Assert 'admin list users includes member1' ($x.Status -eq 200 -and @($x.Data.users | Where-Object { $_.username -eq 'member1' }).Count -eq 1)

  $x = Invoke-Rest -Method GET -Path '/api/v1/chat/channels' -Token $memberToken
  Assert 'channels includes general' ($x.Status -eq 200 -and @($x.Data.channels | Where-Object { $_.id -eq 'general' }).Count -eq 1)
  $x = Invoke-Rest -Method POST -Path '/api/v1/chat/messages' -Token $memberToken -Body @{ channel = 'general'; content = '  hello from smoke  ' }
  Assert 'POST chat message -> 201 trimmed content' ($x.Status -eq 201 -and $x.Data.content -eq 'hello from smoke' -and $x.Data.senderId -eq $memberId)
  $msg1Id = $x.Data.id
  $x = Invoke-Rest -Method POST -Path '/api/v1/chat/messages' -Token $memberToken -Body @{ channel = 'general'; content = '   ' }
  Assert 'empty chat message -> 400' ($x.Status -eq 400)
  $x = Invoke-Rest -Method POST -Path '/api/v1/chat/messages' -Token $memberToken -Body @{ channel = 'general'; content = ('x' * 2001) }
  Assert '2001-char message -> 400' ($x.Status -eq 400)
  $x = Invoke-Rest -Method POST -Path '/api/v1/chat/messages' -Token $memberToken -Body @{ channel = 'nope'; content = 'hi' }
  Assert 'unknown channel -> 404 channel_not_found' ($x.Status -eq 404 -and $x.Data.error -eq 'channel_not_found')
  $x = Invoke-Rest -Method POST -Path '/api/v1/chat/messages' -Token $adminToken -Body @{ channel = 'general'; content = 'second message' }
  Assert 'admin posts second message' ($x.Status -eq 201)
  $x = Invoke-Rest -Method GET -Path '/api/v1/chat/messages?channel=general&limit=1' -Token $memberToken
  Assert 'history limit=1 returns newest 1 with hasMore=true' ($x.Status -eq 200 -and @($x.Data.messages).Count -eq 1 -and $x.Data.messages[0].content -eq 'second message' -and $x.Data.hasMore -eq $true)
  $x = Invoke-Rest -Method GET -Path "/api/v1/chat/messages?channel=general&before=$msg1Id&limit=50" -Token $memberToken
  Assert 'history before= returns only older messages' ($x.Status -eq 200 -and @($x.Data.messages).Count -eq 0 -and $x.Data.hasMore -eq $false)
  $x = Invoke-Rest -Method GET -Path '/api/v1/chat/messages?channel=general&limit=101' -Token $memberToken
  Assert 'limit=101 -> 400' ($x.Status -eq 400)

  $pub = [Convert]::ToBase64String((1..32 | ForEach-Object { [byte]$_ }))
  $x = Invoke-Rest -Method POST -Path '/api/v1/vpn/peers' -Token $memberToken -Body @{ publicKey = $pub; label = 'smoke-laptop' }
  Assert 'VPN peer create 201' ($x.Status -eq 201 -and $x.Data.publicKey -eq $pub -and $x.Data.enabled -eq $true)
  $peerId = $x.Data.id
  $x = Invoke-Rest -Method POST -Path '/api/v1/vpn/peers' -Token $memberToken -Body @{ publicKey = $pub; label = 'dup' }
  Assert 'VPN duplicate key idempotent 200 same id' ($x.Status -eq 200 -and $x.Data.id -eq $peerId)
  $x = Invoke-Rest -Method POST -Path '/api/v1/vpn/peers' -Token $memberToken -Body @{ publicKey = 'not-a-key' }
  Assert 'VPN invalid key -> 400' ($x.Status -eq 400)
  $x = Invoke-Rest -Method GET -Path "/api/v1/vpn/config?peerId=$peerId" -Token $memberToken
  Assert 'VPN config text/plain has Interface/Peer/PrivateKey placeholder' ($x.Status -eq 200 -and $x.Text -match '\[Interface\]' -and $x.Text -match 'REPLACE_WITH_CLIENT_PRIVATE_KEY' -and $x.Text -match '\[Peer\]' -and $x.Text -match 'AllowedIPs = 10\.66\.0\.0/24')
  $x = Invoke-Rest -Method GET -Path "/api/v1/vpn/config?peerId=$peerId" -Token $adminToken
  Assert "VPN config of other user's peer -> 404" ($x.Status -eq 404)
  $x = Invoke-Rest -Method DELETE -Path "/api/v1/vpn/peers/$peerId" -Token $memberToken
  Assert 'VPN delete own peer -> 204' ($x.Status -eq 204)
  $x = Invoke-Rest -Method GET -Path "/api/v1/vpn/config?peerId=$peerId" -Token $memberToken
  Assert 'VPN config after revoke -> 404' ($x.Status -eq 404)

  $goodManifest = @{
    formatVersion = 1; gameId = 'demo-game'; title = 'Demo Game'; version = '1.0.0'; mode = 'prepared'; platform = 'win64'
    launch = @{ executable = $exeRel; workingDir = '.'; args = @() }
    files = @(@{ path = 'game/steam_api64.dll'; sha256 = ('a' * 64) })
  } | ConvertTo-Json -Depth 10 -Compress
  $x = Invoke-Rest -Method POST -Path '/api/v1/admin/catalog' -Token $adminToken -Body @{ slug = 'demo-game'; title = 'Demo Game'; description = 'smoke'; latestVersion = '1.0.0'; packageSha256 = ('a' * 64); manifestJson = $goodManifest; distributionNote = 'manual' }
  Assert 'catalog valid manifest -> 201' ($x.Status -eq 201 -and $x.Data.slug -eq 'demo-game')
  $x = Invoke-Rest -Method POST -Path '/api/v1/admin/catalog' -Token $adminToken -Body @{ slug = 'demo-game'; title = 'x'; manifestJson = '{bad json' }
  Assert 'catalog bad JSON -> 400 invalid_manifest' ($x.Status -eq 400 -and $x.Data.error -eq 'invalid_manifest')
  $badManifest = @{ formatVersion = 1; gameId = 'demo-game'; title = 'Demo'; version = '1.0.0'; mode = 'prepared'; platform = 'win64'; launch = @{ executable = 'Game.exe'; workingDir = '.'; args = @() }; files = @(@{ path = 'game/a'; sha256 = 'zz' }) } | ConvertTo-Json -Depth 10 -Compress
  $x = Invoke-Rest -Method POST -Path '/api/v1/admin/catalog' -Token $adminToken -Body @{ slug = 'demo-game'; title = 'x'; manifestJson = $badManifest }
  Assert 'catalog bad file sha -> 400 invalid_manifest' ($x.Status -eq 400 -and $x.Data.error -eq 'invalid_manifest')
  $x = Invoke-Rest -Method POST -Path '/api/v1/admin/catalog' -Token $adminToken -Body @{ slug = 'other-game'; title = 'x'; manifestJson = $goodManifest }
  Assert 'catalog slug != gameId -> 400 gameid_mismatch' ($x.Status -eq 400 -and $x.Data.error -eq 'gameid_mismatch')
  $x = Invoke-Rest -Method GET -Path '/api/v1/catalog/demo-game' -Token $memberToken
  Assert 'member reads catalog entry' ($x.Status -eq 200 -and $x.Data.slug -eq 'demo-game')
  $x = Invoke-Rest -Method DELETE -Path '/api/v1/admin/catalog/demo-game' -Token $adminToken
  Assert 'admin deletes catalog -> 204' ($x.Status -eq 204)

  # 登录限流：独立 username，5 次失败后即使密码正确也 429
  $x = Invoke-Rest -Method POST -Path '/api/v1/admin/users' -Token $adminToken -Body @{ username = 'member2'; displayName = 'Smoke Two'; password = $memberPass; role = 'member' }
  Assert 'admin creates member2 (for login rate limit)' ($x.Status -eq 201)
  for ($i = 0; $i -lt 5; $i++) { Invoke-Rest -Method POST -Path '/api/v1/auth/login' -Body @{ username = 'member2'; password = "bad-$i" } | Out-Null }
  $x = Invoke-Rest -Method POST -Path '/api/v1/auth/login' -Body @{ username = 'member2'; password = $memberPass }
  Assert 'login rate limit: 6th attempt with correct password -> 429 rate_limited + retryAfterSec' ($x.Status -eq 429 -and $x.Data.error -eq 'rate_limited' -and [int]$x.Data.retryAfterSec -gt 0) "got $($x.Status) $($x.Text)"

  # 禁用联动：token 失效、登录 403 account_disabled
  $x = Invoke-Rest -Method POST -Path "/api/v1/admin/users/$memberId/disable" -Token $adminToken
  Assert 'admin disables member1 -> 200 disabled' ($x.Status -eq 200 -and $x.Data.disabled -eq $true)
  $x = Invoke-Rest -Method GET -Path '/api/v1/me' -Token $memberToken
  Assert 'disabled user token -> 401' ($x.Status -eq 401)
  $x = Invoke-Rest -Method POST -Path '/api/v1/auth/login' -Body @{ username = 'member1'; password = $memberPass }
  Assert 'disabled user login -> 403 account_disabled' ($x.Status -eq 403 -and $x.Data.error -eq 'account_disabled')
  $x = Invoke-Rest -Method POST -Path "/api/v1/admin/users/$adminId/disable" -Token $adminToken
  Assert 'cannot disable last admin -> 400 last_admin' ($x.Status -eq 400 -and $x.Data.error -eq 'last_admin')

  # CORS / 安全头 / 路由
  $x = Invoke-Rest -Method OPTIONS -Path '/api/v1/chat/messages' -Headers @{ Origin = 'http://tauri.localhost'; 'Access-Control-Request-Method' = 'POST'; 'Access-Control-Request-Headers' = 'authorization,content-type' }
  Assert 'OPTIONS preflight -> 204 + ACAO * + allow Authorization/Content-Type' ($x.Status -eq 204 -and $x.Headers['Access-Control-Allow-Origin'] -eq '*' -and ($x.Headers['Access-Control-Allow-Headers'] -join ',') -match 'Authorization' -and ($x.Headers['Access-Control-Allow-Headers'] -join ',') -match 'Content-Type')
  $x = Invoke-Rest -Method GET -Path '/'
  Assert 'GET / -> SPA with no-cache + nosniff + DENY + no-referrer' ($x.Status -eq 200 -and $x.Text -match '<html' -and ($x.Headers['Cache-Control'] -join ',') -match 'no-cache' -and $x.Headers['X-Content-Type-Options'] -eq 'nosniff' -and $x.Headers['X-Frame-Options'] -eq 'DENY' -and $x.Headers['Referrer-Policy'] -eq 'no-referrer')
  Assert 'GET / has no registration entry' (-not ($x.Text -match 'register|signup|注册'))
  $x = Invoke-Rest -Method GET -Path '/admin'
  Assert 'GET /admin -> SPA 200' ($x.Status -eq 200 -and $x.Text -match '<html')
  $x = Invoke-Rest -Method GET -Path '/api/v1/does-not-exist' -Token $adminToken
  Assert 'unknown API route -> 404' ($x.Status -eq 404)
  $x = Invoke-Rest -Method PUT -Path '/api/v1/me' -Token $adminToken -Body @{}
  Assert 'wrong method -> 405' ($x.Status -eq 405)

  $x = Invoke-Rest -Method POST -Path '/api/v1/auth/logout' -Token $adminToken
  Assert 'logout -> 204' ($x.Status -eq 204)
  $x = Invoke-Rest -Method GET -Path '/api/v1/me' -Token $adminToken
  Assert 'token invalid after logout -> 401' ($x.Status -eq 401)

  # 日志不含密码/token 明文
  $logText = ''
  if (Test-Path $serverLog) { $logText += (Get-Content $serverLog -Raw) }
  $errLog = Join-Path $srvDir 'server.err.log'
  if (Test-Path $errLog) { $logText += (Get-Content $errLog -Raw) }
  Assert 'server logs do not contain admin/member passwords or tokens' (-not ($logText -match [regex]::Escape($adminPass)) -and -not ($logText -match [regex]::Escape($memberPass)) -and -not ($logText -match [regex]::Escape($memberToken)) -and -not ($logText -match [regex]::Escape($adminToken)))
} catch {
  Fail 'smoke script aborted by exception' $_.Exception.Message
  Write-Host $_.ScriptStackTrace -ForegroundColor DarkYellow
} finally {
  if ($serverProc -and -not $serverProc.HasExited) {
    try { Stop-Process -Id $serverProc.Id -Force -ErrorAction SilentlyContinue } catch { }
    Start-Sleep -Milliseconds 300
  }
  Remove-Item -Recurse -Force -Path $work -ErrorAction SilentlyContinue
  $env:CREW_LISTEN = $null; $env:CREW_DATA_DIR = $null; $env:CREW_DB = $null; $env:CREW_ADMIN_USER = $null; $env:CREW_ADMIN_PASSWORD = $null; $env:CREW_LOG_LEVEL = $null
}

Write-Host ""
if ($script:Failures.Count -eq 0) {
  Write-Host "SMOKE OK: $($script:Passed) checks passed" -ForegroundColor Green
  exit 0
} else {
  Write-Host "SMOKE FAILED: $($script:Passed) passed, $($script:Failures.Count) failed" -ForegroundColor Red
  foreach ($f in $script:Failures) { Write-Host "  - $f" -ForegroundColor Red }
  exit 1
}
