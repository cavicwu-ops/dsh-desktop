# build.ps1 - assemble and build the DeepSeek Harness Windows installer.
#
# Usage:  powershell -ExecutionPolicy Bypass -File build.ps1
#
# Produces: output\DeepSeekHarness-Setup-<version>.exe  (single-file installer)
#
# NOTE: keep this file ASCII-only. Windows PowerShell 5.1 reads .ps1 files
# without a BOM using the ANSI codepage, so non-ASCII literals would garble.
#
# Prerequisites:
#   - Go 1.21+ on PATH
#   - Node.js on PATH (its node.exe is bundled as the runtime)
#   - A completed `npm install @deepseek-ai/dsh` in .\app  (see README)

$ErrorActionPreference = 'Stop'

$root    = Split-Path -Parent $MyInvocation.MyCommand.Path
$src     = Join-Path $root 'src'
$appDir  = Join-Path $root 'app'
$assets  = Join-Path $root 'assets'
$outDir  = Join-Path $root 'output'
$payload = Join-Path $root '_payload'
$zipPath = Join-Path $src 'installer\payload.zip'

$version = '0.1.0-rc.6'

# Redirect Go caches into the workspace so sandboxed builds can write them.
$env:GOPATH     = Join-Path $root '.go'
$env:GOMODCACHE = Join-Path $root '.go\pkg\mod'
$env:GOCACHE    = Join-Path $root '.go-build'
$goBin          = Join-Path $root '.go\bin'
$env:PATH       = "$goBin;$env:PATH"

# Ensure go-winres (for embedding icon + version info) is available.
if (-not (Test-Path (Join-Path $goBin 'go-winres.exe'))) {
    Write-Host "==> Installing go-winres (one-time)" -ForegroundColor Cyan
    go install github.com/tc-hib/go-winres@latest
    if ($LASTEXITCODE -ne 0) { throw "go-winres install failed" }
}

function Make-Res($pkg, $desc, $orig) {
    & go-winres simply --icon (Join-Path $assets 'DeepSeekHarness.png') --manifest gui `
        --product-name 'DeepSeek Harness' --file-description $desc --original-filename $orig `
        --product-version '0.1.0.6' --file-version '0.1.0.6' --arch amd64 `
        --out (Join-Path $src "$pkg\rsrc")
    if ($LASTEXITCODE -ne 0) { throw "go-winres failed for $pkg" }
}

Write-Host "==> Verifying prerequisites" -ForegroundColor Cyan
$dshBin = Join-Path $appDir 'node_modules\@deepseek-ai\dsh\lib\bin.js'
if (-not (Test-Path $dshBin)) {
    throw "dsh package not installed. Run: npm install --prefix `"$appDir`" @deepseek-ai/dsh@$version --no-audit --no-fund"
}
$nodeExe = (Get-Command node).Source
if (-not $nodeExe) { throw "node.exe not found on PATH" }

Write-Host "==> Generating icon" -ForegroundColor Cyan
New-Item -ItemType Directory -Force -Path $assets | Out-Null
Push-Location $src
$env:NODE_PATH = Join-Path $appDir 'node_modules'
# Official DeepSeek whale logo, committed in the repo (the source of truth is
# deepseek-harness/website/public/favicon.svg — keep a copy here so the build is
# self-contained and does not depend on node_modules contents).
$logo = Join-Path $assets 'logo.svg'
if (Test-Path $logo) {
    node (Join-Path $root 'tools\render-icon.cjs') $logo $assets
    if ($LASTEXITCODE -ne 0) { throw "icon generation failed" }
} else {
    Write-Host "    assets/logo.svg not found; using committed icon assets" -ForegroundColor Yellow
}

Write-Host "==> Building launcher and uninstaller" -ForegroundColor Cyan
New-Item -ItemType Directory -Force -Path $payload, $outDir | Out-Null
Make-Res 'launcher' 'DeepSeek Harness Launcher' 'DeepSeekHarness.exe'
go build -trimpath -ldflags "-s -w -H=windowsgui" -o (Join-Path $payload 'DeepSeekHarness.exe') ./launcher
if ($LASTEXITCODE -ne 0) { throw "launcher build failed" }
Make-Res 'uninstall' 'DeepSeek Harness Uninstaller' 'uninstall.exe'
go build -trimpath -ldflags "-s -w -H=windowsgui" -o (Join-Path $payload 'uninstall.exe') ./uninstall
if ($LASTEXITCODE -ne 0) { throw "uninstall build failed" }

Write-Host "==> Assembling payload" -ForegroundColor Cyan
# icon
Copy-Item (Join-Path $assets 'DeepSeekHarness.ico') (Join-Path $payload 'DeepSeekHarness.ico') -Force
# usage guide (any .txt file under assets, e.g. the localized usage guide)
Copy-Item (Join-Path $assets '*.txt') $payload -Force
# runtime (node.exe only; self-contained on Windows)
New-Item -ItemType Directory -Force -Path (Join-Path $payload 'runtime') | Out-Null
Copy-Item $nodeExe (Join-Path $payload 'runtime\node.exe') -Force
# app (node_modules + package.json)
New-Item -ItemType Directory -Force -Path (Join-Path $payload 'app') | Out-Null
Copy-Item (Join-Path $appDir 'node_modules') (Join-Path $payload 'app\node_modules') -Recurse -Force
Copy-Item (Join-Path $appDir 'package.json') (Join-Path $payload 'app\package.json') -Force

Write-Host "==> Compressing payload" -ForegroundColor Cyan
if (Test-Path $zipPath) { Remove-Item $zipPath -Force }
# bsdtar (built into Windows) produces the zip; fast and handles long paths.
& tar.exe -a -c -f $zipPath -C $payload .
if ($LASTEXITCODE -ne 0) { throw "payload compression failed" }
$zipMB = [math]::Round((Get-Item $zipPath).Length / 1MB, 1)
Write-Host "    payload.zip: $zipMB MB"

Write-Host "==> Building installer (embeds payload.zip)" -ForegroundColor Cyan
$setupPath = Join-Path $outDir "DeepSeekHarness-Setup-$version.exe"
Make-Res 'installer' 'DeepSeek Harness Setup' "DeepSeekHarness-Setup-$version.exe"
go build -trimpath -ldflags "-s -w -H=windowsgui" -o $setupPath ./installer
if ($LASTEXITCODE -ne 0) { throw "installer build failed" }
Pop-Location

# Clean up the staging payload dir (keep the zip and exe).
Remove-Item $payload -Recurse -Force -ErrorAction SilentlyContinue

$setupMB = [math]::Round((Get-Item $setupPath).Length / 1MB, 1)
Write-Host ""
Write-Host "==> Done: $setupPath ($setupMB MB)" -ForegroundColor Green
