param(
    [string]$SdkRoot = $env:ANDROID_SDK_ROOT,
    [string]$PlatformJar = '',
    [string]$BuildTools = ''
)

$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$version = (Get-Content -LiteralPath (Join-Path $repo 'package.json') -Raw | ConvertFrom-Json).version
$cache = Join-Path $env:LOCALAPPDATA 'GuiLiuBuild/android'
New-Item -ItemType Directory -Force -Path $cache | Out-Null
if (!$SdkRoot) { $SdkRoot = $env:ANDROID_HOME }
if (!$PlatformJar -and $SdkRoot) { $PlatformJar = Join-Path $SdkRoot 'platforms/android-35/android.jar' }
if (!$BuildTools -and $SdkRoot) { $BuildTools = Join-Path $SdkRoot 'build-tools/35.0.0' }
if (!$PlatformJar) { $PlatformJar = Join-Path $cache 'platform/android-35-ext15/android.jar' }
if (!$BuildTools) { $BuildTools = Join-Path $cache 'tools/android-15' }
$PlatformJar = (Resolve-Path -LiteralPath $PlatformJar).Path
$BuildTools = (Resolve-Path -LiteralPath $BuildTools).Path

function Run-Tool([string]$Tool, [string[]]$ToolArgs) {
    & $Tool @ToolArgs
    if ($LASTEXITCODE -ne 0) { throw "$Tool failed with exit code $LASTEXITCODE" }
}

$work = Join-Path $cache ('build-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $work | Out-Null
try {
    $drawable = Join-Path $work 'res/drawable'
    $classes = Join-Path $work 'classes'
    $dex = Join-Path $work 'dex'
    New-Item -ItemType Directory -Path $drawable,$classes,$dex | Out-Null
    Copy-Item -LiteralPath (Join-Path $repo 'src-tauri/icons/128x128.png') -Destination (Join-Path $drawable 'guiliu.png')
    $manifest = Join-Path $repo 'android-share/AndroidManifest.xml'
    $source = Join-Path $repo 'android-share/ShareActivity.java'
    $assets = Join-Path $work 'res.zip'
    $unsigned = Join-Path $work 'unsigned.apk'
    $aligned = Join-Path $work 'aligned.apk'
    $signed = Join-Path $work 'guiliu-share.apk'
    $destination = Join-Path $repo 'engine/internal/api/phone/guiliu-share.apk'
    $aapt = Join-Path $BuildTools 'aapt2.exe'
    Run-Tool $aapt @('compile', '--dir', (Join-Path $work 'res'), '-o', $assets)
    Run-Tool $aapt @('link', '-I', $PlatformJar, '--manifest', $manifest,
        '--min-sdk-version', '23', '--target-sdk-version', '35', '--version-code', '1',
        '--version-name', $version, '-o', $unsigned, $assets)
    Run-Tool 'javac' @('-encoding', 'UTF-8', '--release', '8',
        '-classpath', $PlatformJar, '-d', $classes, $source)
    $classFiles = @(Get-ChildItem -LiteralPath $classes -Recurse -Filter '*.class' -File | ForEach-Object FullName)
    Run-Tool (Join-Path $BuildTools 'd8.bat') (@('--lib', $PlatformJar, '--min-api', '23', '--output', $dex) + $classFiles)
    Run-Tool 'jar' @('uf', $unsigned, '-C', $dex, 'classes.dex')
    Run-Tool (Join-Path $BuildTools 'zipalign.exe') @('-f', '4', $unsigned, $aligned)
    $key = Join-Path $cache 'guiliu-local.keystore'
    if (!(Test-Path -LiteralPath $key)) {
        Run-Tool 'keytool' @('-genkeypair', '-keystore', $key, '-storepass', 'android', '-keypass', 'android',
            '-alias', 'guiliu-local', '-keyalg', 'RSA', '-keysize', '2048', '-validity', '3650',
            '-dname', 'CN=GuiLiu Local Build', '-noprompt')
    }
    $signer = Join-Path $BuildTools 'apksigner.bat'
    Run-Tool $signer @('sign', '--ks', $key, '--ks-pass', 'pass:android', '--ks-key-alias', 'guiliu-local',
        '--out', $signed, $aligned)
    Run-Tool $signer @('verify', '--verbose', $signed)
    Copy-Item -LiteralPath $signed -Destination $destination -Force
    Write-Output "built $destination"
} finally {
    $base = (Resolve-Path -LiteralPath $cache).Path.TrimEnd('\','/')
    $target = (Resolve-Path -LiteralPath $work).Path
    if ([IO.Path]::GetDirectoryName($target) -eq $base -and [IO.Path]::GetFileName($target) -match '^build-[0-9a-f]{32}$') {
        Remove-Item -LiteralPath $target -Recurse -Force
    }
}
