$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$wailsBin = Join-Path (go env GOPATH) "bin"
$env:PATH = "$wailsBin;$env:PATH"
if (-not (Test-Path (Join-Path $wailsBin "wails3.exe"))) {
    & go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0
    if ($LASTEXITCODE -ne 0) { throw "failed to install Wails 3 CLI" }
}

# Builds the single multi-mode GUI-subsystem executable: frontend/dist, bindings,
# Windows resources and bin\YOUYOU.exe (desktop / agent / backup / restore /
# integrity). CLI modes attach to a terminal or inherited pipe when invoked.
& wails3 build
if ($LASTEXITCODE -ne 0) { throw "Wails build failed" }
Write-Host "Built bin\YOUYOU.exe (desktop / agent / backup / restore / integrity)" -ForegroundColor Green
