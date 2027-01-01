$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

# `go test` on some Windows Defender configurations receives an Access Denied
# when launching the tiny internal/bus test binary from %TEMP%. Build that one
# package to bin/ and launch it through Start-Process instead; all other Go
# packages use the normal `go test` runner.
$busPkg = "github.com/snowtraces/youyou/internal/bus"
$packages = @(& go list ./internal/... ./pkg/... | Where-Object { $_ -ne $busPkg })
if ($LASTEXITCODE -ne 0) { throw "go list failed" }
& go test @packages -count=1 -timeout 180s
if ($LASTEXITCODE -ne 0) { throw "go test failed" }

New-Item -ItemType Directory -Force bin | Out-Null
& go test -c -o bin\bus-check.exe ./internal/bus
if ($LASTEXITCODE -ne 0) { throw "failed to compile internal/bus tests" }
$busTest = Start-Process -FilePath (Resolve-Path ".\bin\bus-check.exe").Path `
  -ArgumentList "-test.v=true", "-test.count=1" -NoNewWindow -Wait -PassThru
if ($busTest.ExitCode -ne 0) { throw "internal/bus tests failed with exit code $($busTest.ExitCode)" }

$frontend = Join-Path $root "frontend\package.json"
if (Test-Path $frontend) {
    Push-Location (Join-Path $root "frontend")
    try {
        $npmCmd = if ($IsWindows -or $env:OS -eq "Windows_NT") { "npm.cmd" } else { "npm" }
        if (-not (Test-Path "node_modules")) { & $npmCmd install; if ($LASTEXITCODE -ne 0) { throw "npm install failed" } }
        & $npmCmd run typecheck; if ($LASTEXITCODE -ne 0) { throw "frontend typecheck failed" }
        & $npmCmd run build; if ($LASTEXITCODE -ne 0) { throw "frontend build failed" }
    } finally {
        Pop-Location
    }
}

Write-Host "All backend and frontend checks passed." -ForegroundColor Green
