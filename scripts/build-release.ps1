param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^\d+\.\d+\.\d+$')]
    [string]$Version
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root
$tag = "v$Version"

function Assert-Matches {
    param(
        [Parameter(Mandatory = $true)][string]$Text,
        [Parameter(Mandatory = $true)][string]$Pattern,
        [Parameter(Mandatory = $true)][string]$Label
    )
    if ($Text -notmatch $Pattern) {
        throw "version mismatch: $Label"
    }
}

# Every user-facing version and Windows resource must describe the same build.
Assert-Matches (Get-Content -Raw -LiteralPath "Taskfile.yml") "(?m)^\s*APP_VERSION:\s*`"$([regex]::Escape($Version))`"\s*$" "Taskfile.yml APP_VERSION"
Assert-Matches (Get-Content -Raw -LiteralPath "internal\app\core.go") "(?m)^var Version = `"$([regex]::Escape($Version))`"$" "internal/app/core.go Version"
Assert-Matches (Get-Content -Raw -LiteralPath "build\config.yml") "(?m)^\s*version:\s*`"$([regex]::Escape($Version))`"\s*# The application version" "build/config.yml info.version"

$windowsInfo = Get-Content -Raw -LiteralPath "build\windows\info.json" | ConvertFrom-Json
if ($windowsInfo.fixed.file_version -ne $Version -or $windowsInfo.fixed.product_version -ne $Version) {
    throw "version mismatch: build/windows/info.json fixed versions"
}
$translation = $windowsInfo.info.'0409'
if ($translation.FileVersion -ne $Version -or $translation.ProductVersion -ne $Version) {
    throw "version mismatch: build/windows/info.json translation versions"
}

$package = Get-Content -Raw -LiteralPath "frontend\package.json" | ConvertFrom-Json
if ($package.version -ne $Version) {
    throw "version mismatch: frontend/package.json"
}
$lock = Get-Content -Raw -LiteralPath "frontend\package-lock.json" | ConvertFrom-Json -AsHashtable
$rootPackage = $lock.packages['']
if ($lock.version -ne $Version -or $rootPackage.version -ne $Version) {
    throw "version mismatch: frontend/package-lock.json root versions"
}

Assert-Matches (Get-Content -Raw -LiteralPath "README.md") "当前为 ``$([regex]::Escape($Version))``" "README.md current version"
Assert-Matches (Get-Content -Raw -LiteralPath "SECURITY.md") "最新 ``$([regex]::Escape($Version))`` 发布" "SECURITY.md supported release"
Assert-Matches (Get-Content -Raw -LiteralPath "CHANGELOG.md") "(?m)^## \[$([regex]::Escape($Version))\] - \d{4}-\d{2}-\d{2}$" "CHANGELOG.md release section"

Write-Host "== Quality gates ==" -ForegroundColor Cyan
& pwsh -NoProfile -ExecutionPolicy Bypass -File .\scripts\test.ps1
if ($LASTEXITCODE -ne 0) { throw "tests failed" }

& go vet ./internal/... ./pkg/...
if ($LASTEXITCODE -ne 0) { throw "go vet failed" }

$unformatted = @()
foreach ($file in @(& git ls-files '*.go')) {
    $output = & gofmt -l -- $file
    if ($output) { $unformatted += $output }
}
if ($unformatted.Count -gt 0) {
    throw "gofmt reported unformatted files: $($unformatted -join ', ')"
}

$artifactName = "youyou-$tag-windows-amd64.exe"
$artifact = Join-Path $root "dist\$artifactName"
if (Test-Path -LiteralPath $artifact) {
    Remove-Item -LiteralPath $artifact -Force
}

Write-Host "== Build release executable ==" -ForegroundColor Cyan
& pwsh -NoProfile -ExecutionPolicy Bypass -File .\scripts\build.ps1
if ($LASTEXITCODE -ne 0) { throw "Wails build failed" }

$built = Join-Path $root "bin\YOUYOU.exe"
if (-not (Test-Path -LiteralPath $built -PathType Leaf)) {
    throw "build did not produce bin/YOUYOU.exe"
}
New-Item -ItemType Directory -Force -Path (Join-Path $root "dist") | Out-Null
Copy-Item -LiteralPath $built -Destination $artifact -Force

Write-Host "== Verify release artifact ==" -ForegroundColor Cyan
$versionOutput = (& $artifact version 2>&1 | Out-String).Trim()
if ($LASTEXITCODE -ne 0 -or -not $versionOutput.Contains("呦呦 YOUYOU $Version")) {
    throw "unexpected release version output: $versionOutput"
}

$item = Get-Item -LiteralPath $artifact
$fileVersion = $item.VersionInfo.FileVersion
$productVersion = $item.VersionInfo.ProductVersion
$expectedVersionPattern = "^$([regex]::Escape($Version))(\.0)?$"
if ($fileVersion -notmatch $expectedVersionPattern -or $productVersion -notmatch $expectedVersionPattern) {
    throw "Windows version resource mismatch: FileVersion=$fileVersion ProductVersion=$productVersion"
}

# A Console-subsystem executable makes Explorer create a console before main()
# can detach it, which shows up as a black-window flash on desktop launch.
$bytes = [System.IO.File]::ReadAllBytes($artifact)
$peOffset = [BitConverter]::ToInt32($bytes, 0x3c)
if ([System.Text.Encoding]::ASCII.GetString($bytes, $peOffset, 4) -ne "PE`0`0") {
    throw "release artifact has no valid PE header"
}
$subsystem = [BitConverter]::ToUInt16($bytes, $peOffset + 24 + 68)
if ($subsystem -ne 2) {
    throw "release artifact must use the GUI subsystem (2), got $subsystem (3 = Console can flash a console window)"
}

$sha256 = (Get-FileHash -LiteralPath $artifact -Algorithm SHA256).Hash.ToUpperInvariant()
Write-Host "Artifact: dist\$artifactName"
Write-Host "Size: $($item.Length) bytes"
Write-Host "SHA-256: $sha256"
Write-Host "CLI version: $versionOutput"
Write-Host "Windows FileVersion: $fileVersion"
Write-Host "Windows ProductVersion: $productVersion"
Write-Host "PE subsystem: $subsystem (GUI)"
Write-Host "Release build passed." -ForegroundColor Green
