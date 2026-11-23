# Keeps package.json, src-tauri/Cargo.toml, src-tauri/tauri.conf.json and
# extension/manifest.json on the same version. Without -Version it only
# verifies; with it, all four are set.
# Files are written as UTF-8 without BOM: a BOM in package.json breaks Vite's
# PostCSS config lookup ("Unexpected token '\uFEFF'"), and a BOM in
# tauri.conf.json breaks the Tauri config parser.
param([string]$Version)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$pkgPath = Join-Path $root 'package.json'
$cargoPath = Join-Path $root 'src-tauri\Cargo.toml'
$confPath = Join-Path $root 'src-tauri\tauri.conf.json'
$extPath = Join-Path $root 'extension\manifest.json'

$utf8NoBom = New-Object System.Text.UTF8Encoding($false)

function Write-TextFile([string]$path, [string]$text) {
    [System.IO.File]::WriteAllText($path, $text, $utf8NoBom)
}

# PowerShell 5.1 reads UTF-8 as the ANSI code page by default, which corrupts
# non-ASCII text (the window title). Always decode explicitly as UTF-8.
function Read-TextFile([string]$path) {
    return [System.IO.File]::ReadAllText($path, [System.Text.Encoding]::UTF8)
}

if ($Version -and $Version -notmatch '^\d+\.\d+\.\d+$') {
    throw "version must look like major.minor.patch, got '$Version'"
}

if ($Version) {
    # Rewrite only the version line so formatting and key order stay untouched.
    $cargo = Read-TextFile $cargoPath
    $cargo = [regex]::Replace($cargo, '(?m)^version\s*=\s*"[^"]+"', ('version = "' + $Version + '"'), 1)
    Write-TextFile $cargoPath $cargo

    $conf = Read-TextFile $confPath
    $conf = [regex]::Replace($conf, '"version"\s*:\s*"[^"]+"', ('"version": "' + $Version + '"'), 1)
    Write-TextFile $confPath $conf

    $pkg = Read-TextFile $pkgPath
    $pkg = [regex]::Replace($pkg, '"version"\s*:\s*"[^"]+"', ('"version": "' + $Version + '"'), 1)
    Write-TextFile $pkgPath $pkg

    # manifest_version is a number and does not match this pattern.
    $ext = Read-TextFile $extPath
    $ext = [regex]::Replace($ext, '"version"\s*:\s*"[^"]+"', ('"version": "' + $Version + '"'), 1)
    Write-TextFile $extPath $ext

    Write-Output "set version $Version in all four manifests"
}

$pkgVersion = (Read-TextFile $pkgPath | ConvertFrom-Json).version
$confVersion = (Read-TextFile $confPath | ConvertFrom-Json).version
$extVersion = (Read-TextFile $extPath | ConvertFrom-Json).version
$cargo = Read-TextFile $cargoPath
if ($cargo -notmatch '(?m)^version\s*=\s*"([^"]+)"') { throw 'Cargo.toml has no package version' }
$cargoVersion = $Matches[1]

Write-Output "package.json        : $pkgVersion"
Write-Output "Cargo.toml          : $cargoVersion"
Write-Output "tauri.conf.json     : $confVersion"
Write-Output "extension/manifest  : $extVersion"
if ($pkgVersion -ne $cargoVersion -or $pkgVersion -ne $confVersion -or $pkgVersion -ne $extVersion) {
    throw 'version drift between manifests'
}
Write-Output "version: $pkgVersion OK"
