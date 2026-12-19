param(
    [string]$LegacyEngine,
    [string]$OutputDir,
    [string]$SevenZip,
    [string]$SdkRoot = $env:ANDROID_SDK_ROOT,
    [string]$PlatformJar,
    [string]$BuildTools
)
$ErrorActionPreference = 'Stop'

function Invoke-Step([string]$Tool, [string[]]$Parameters) {
    & $Tool @Parameters
    if ($LASTEXITCODE -ne 0) {
        throw "$Tool failed with exit code $LASTEXITCODE"
    }
}

$repo = Split-Path -Parent $PSScriptRoot
Push-Location $repo
try {
    if (!$OutputDir) { $OutputDir = Join-Path $repo '.tools/releases' }
    $OutputDir = [IO.Path]::GetFullPath($OutputDir)
    if ($LegacyEngine) { $LegacyEngine = (Resolve-Path -LiteralPath $LegacyEngine).Path }
    if (!$SevenZip) {
        $command = Get-Command 7z.exe -ErrorAction SilentlyContinue
        $SevenZip = if ($command) { $command.Source } else { Join-Path $env:ProgramFiles '7-Zip/7z.exe' }
    }
    $SevenZip = (Resolve-Path -LiteralPath $SevenZip).Path

    $package = Get-Content -LiteralPath 'package.json' -Raw -Encoding utf8 | ConvertFrom-Json
    $lock = Get-Content -LiteralPath 'package-lock.json' -Raw -Encoding utf8 | ConvertFrom-Json -AsHashtable
    if ($package.version -ne $lock.version -or $package.version -ne $lock.packages[''].version) {
        throw 'JavaScript lockfile has a different project version.'
    }
    Invoke-Step 'pwsh' @('-NoProfile', '-File', 'scripts/set-version.ps1')
    Invoke-Step 'pwsh' @('-NoProfile', '-File', 'scripts/test-engine.ps1')
    Invoke-Step 'node' @('scripts/test-capture-rules.mjs')
    Invoke-Step 'node' @('scripts/test-browser-context.mjs')
    Invoke-Step 'node' @('scripts/test-media-capture.mjs')

    $phoneArgs = @('-NoProfile', '-File', 'scripts/build-phone.ps1')
    if ($SdkRoot) { $phoneArgs += @('-SdkRoot', $SdkRoot) }
    if ($PlatformJar) { $phoneArgs += @('-PlatformJar', $PlatformJar) }
    if ($BuildTools) { $phoneArgs += @('-BuildTools', $BuildTools) }
    Invoke-Step 'pwsh' $phoneArgs
    Invoke-Step 'pwsh' @('-NoProfile', '-File', 'scripts/build-engine.ps1')
    Invoke-Step 'cargo' @('test', '--manifest-path', 'src-tauri/Cargo.toml', '--locked')
    if ($LegacyEngine) {
        Invoke-Step 'node' @('scripts/test-upgrade.mjs', $LegacyEngine, 'engine/bin/guiliu-engine.exe')
    }
    Invoke-Step 'npm' @('run', 'tauri:build', '--', '--bundles', 'nsis')

    $version = $package.version
    $installer = Get-Item -LiteralPath ('src-tauri/target/release/bundle/nsis/GuiLiu_{0}_x64-setup.exe' -f $version)
    $apk = Get-Item -LiteralPath 'engine/internal/api/phone/guiliu-share.apk'
    if ($installer.VersionInfo.ProductVersion -ne $version) {
        throw 'Windows installer has a different product version.'
    }

    $verify = Join-Path ([IO.Path]::GetTempPath()) ('guiliu-verify-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $verify | Out-Null
    try {
        Invoke-Step $SevenZip @('x', '-y', "-o$verify", $installer.FullName,
            'engine/guiliu-engine.exe', 'browser-extension/manifest.json')
        $embedded = Join-Path $verify 'engine/guiliu-engine.exe'
        $embeddedVersion = & $embedded --version
        if ($LASTEXITCODE -ne 0 -or $embeddedVersion -ne $version) {
            throw 'The installer embeds a different engine version.'
        }
        $localHash = (Get-FileHash -LiteralPath 'engine/bin/guiliu-engine.exe' -Algorithm SHA256).Hash
        if ((Get-FileHash -LiteralPath $embedded -Algorithm SHA256).Hash -ne $localHash) {
            throw 'The engine inside the installer differs from the freshly built engine.'
        }
        $extension = Get-Content -LiteralPath (Join-Path $verify 'browser-extension/manifest.json') -Raw -Encoding utf8 | ConvertFrom-Json
        if ($extension.version -ne $version) {
            throw 'The installer embeds a different extension version.'
        }
    } finally {
        $verified = (Resolve-Path -LiteralPath $verify).Path
        $temp = (Resolve-Path -LiteralPath ([IO.Path]::GetTempPath())).Path.TrimEnd('\','/')
        if ([IO.Path]::GetDirectoryName($verified) -eq $temp -and
            [IO.Path]::GetFileName($verified) -match '^guiliu-verify-[0-9a-f]{32}$') {
            Remove-Item -LiteralPath $verified -Recurse -Force
        }
    }

    $stamp = Get-Date -Format 'yyyyMMdd-HHmmss-fff'
    $release = Join-Path $OutputDir "v$version-$stamp"
    New-Item -ItemType Directory -Path $release | Out-Null
    $windows = Join-Path $release "GuiLiu-$version-windows-x64-setup.exe"
    $android = Join-Path $release "GuiLiu-Share-$version-android.apk"
    Copy-Item -LiteralPath $installer.FullName -Destination $windows
    Copy-Item -LiteralPath $apk.FullName -Destination $android
    Get-FileHash -LiteralPath $windows,$android -Algorithm SHA256 |
        ForEach-Object { '{0}  {1}' -f $_.Hash.ToLowerInvariant(), [IO.Path]::GetFileName($_.Path) } |
        Set-Content -LiteralPath (Join-Path $release 'SHA256SUMS') -Encoding ascii
    Write-Output "Verified release files: $release"
} finally {
    Pop-Location
}
