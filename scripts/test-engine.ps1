# Runs the engine's static checks and unit tests.
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
$go = $env:GUILIU_GO
if (-not $go) { $go = 'C:\Users\WuXicheng\go-sdk\go\bin\go.exe' }
if (-not (Test-Path $go)) { throw "go not found at $go - set GUILIU_GO" }

Push-Location (Join-Path $root 'engine')
try {
    & $go vet ./...
    if ($LASTEXITCODE -ne 0) { throw "go vet failed ($LASTEXITCODE)" }
    & $go test ./... -count=1
    if ($LASTEXITCODE -ne 0) { throw "go test failed ($LASTEXITCODE)" }
} finally {
    Pop-Location
}
Write-Output 'engine: vet + tests PASS'
