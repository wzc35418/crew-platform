# Load local toolchains (portable, workspace-local) for this project.
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$env:GO_ROOT = Join-Path $root '.tools\go'
$env:GOROOT = $env:GO_ROOT
$env:PATH = "$(Join-Path $root '.tools\go\bin');$(Join-Path $root '.tools\cargo\bin');$env:PATH"
$env:GOCACHE = Join-Path $root '.tools\gocache'
$env:GOMODCACHE = Join-Path $root '.tools\gomodcache'
$env:GOPROXY = 'https://goproxy.cn,direct'
$env:GOSUMDB = 'sum.golang.org'
$env:RUSTUP_HOME = Join-Path $root '.tools\rustup'
$env:CARGO_HOME = Join-Path $root '.tools\cargo'
$env:CARGO_TARGET_DIR = Join-Path $root '.tools\target'
# Project-local npm cache/prefix
$env:NPM_CONFIG_CACHE = Join-Path $root '.tools\npm-cache'
