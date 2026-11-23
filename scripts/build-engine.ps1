# Builds the Go sidecar into engine/bin, stamping the version from package.json.
# Run from anywhere: pwsh -File scripts/build-engine.ps1
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
$version = (Get-Content (Join-Path $root 'package.json') -Raw | ConvertFrom-Json).version
$go = $env:GUILIU_GO
if (-not $go) { $go = 'C:\Users\WuXicheng\go-sdk\go\bin\go.exe' }
if (-not (Test-Path $go)) { throw "go not found at $go — set GUILIU_GO to your go.exe" }

$out = Join-Path $root 'engine\bin\guiliu-engine.exe'
New-Item -ItemType Directory -Force -Path (Split-Path $out) | Out-Null

$env:CGO_ENABLED = '0'
Push-Location (Join-Path $root 'engine')
try {
  & $go build -trimpath `
    -ldflags "-s -w -X guiliu/engine/internal/version.Version=$version" `
    -o $out ./cmd/guiliu-engine
  if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
} finally {
  Pop-Location
}

$info = Get-Item $out
Write-Output ('built {0} ({1:N1} MB) version {2}' -f $info.FullName, ($info.Length / 1MB), $version)
