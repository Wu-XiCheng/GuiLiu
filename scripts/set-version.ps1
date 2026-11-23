# Keeps package.json, src-tauri/Cargo.toml and src-tauri/tauri.conf.json on the
# same version. Without -Version it only verifies; with it, all three are set.
param([string]$Version)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$pkgPath = Join-Path $root 'package.json'
$cargoPath = Join-Path $root 'src-tauri\Cargo.toml'
$confPath = Join-Path $root 'src-tauri\tauri.conf.json'

if ($Version -and $Version -notmatch '^\d+\.\d+\.\d+$') {
    throw "version must look like major.minor.patch, got '$Version'"
}

if ($Version) {
    $cargo = Get-Content $cargoPath -Raw
    $cargo = [regex]::Replace($cargo, '(?m)^version\s*=\s*"[^"]+"', ('version = "' + $Version + '"'))
    Set-Content -Path $cargoPath -Value $cargo -NoNewline -Encoding utf8

    $conf = Get-Content $confPath -Raw
    $conf = [regex]::Replace($conf, '"version"\s*:\s*"[^"]+"', ('"version": "' + $Version + '"'))
    Set-Content -Path $confPath -Value $conf -NoNewline -Encoding utf8

    $pkg = Get-Content $pkgPath -Raw | ConvertFrom-Json
    $pkg.version = $Version
    $pkg | ConvertTo-Json -Depth 10 | Set-Content -Path $pkgPath -Encoding utf8
    Write-Output "set version $Version in all three manifests"
}

$pkgVersion = (Get-Content $pkgPath -Raw | ConvertFrom-Json).version
$confVersion = (Get-Content $confPath -Raw | ConvertFrom-Json).version
$cargo = Get-Content $cargoPath -Raw
if ($cargo -notmatch '(?m)^version\s*=\s*"([^"]+)"') { throw 'Cargo.toml has no package version' }
$cargoVersion = $Matches[1]

Write-Output "package.json      : $pkgVersion"
Write-Output "Cargo.toml        : $cargoVersion"
Write-Output "tauri.conf.json   : $confVersion"
if ($pkgVersion -ne $cargoVersion -or $pkgVersion -ne $confVersion) {
    throw 'version drift between manifests'
}
Write-Output "version: $pkgVersion OK"
