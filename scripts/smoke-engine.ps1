# End-to-end smoke test of the built sidecar binary: handshake, settings,
# probe, a real ranged download, then a graceful shutdown.
# Run from the repo root: pwsh -File scripts/smoke-engine.ps1
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
$exe = Join-Path $root 'engine\bin\guiliu-engine.exe'
if (-not (Test-Path $exe)) { throw "engine not built: $exe" }

$data = Join-Path $env:TEMP ('guiliu-smoke-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$dl = Join-Path $data 'downloads'
New-Item -ItemType Directory -Force -Path $dl | Out-Null

$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = $exe
$psi.Arguments = '--data-dir "' + $data + '"'
$psi.UseShellExecute = $false
$psi.RedirectStandardOutput = $true
$psi.RedirectStandardError = $true
$psi.CreateNoWindow = $true
$proc = [System.Diagnostics.Process]::Start($psi)

$line = $proc.StandardOutput.ReadLine()
Write-Output "handshake: $line"
$parts = $line -split '\s+'
if ($parts[0] -ne 'GLD_READY') { throw 'unexpected handshake' }
$port = $parts[1]
$token = $parts[2]
$base = "http://127.0.0.1:$port"
$headers = @{ 'X-Guiliu-Token' = $token }

try {
    $health = Invoke-RestMethod -Uri "$base/api/health" -Headers $headers
    Write-Output ('health: ' + ($health | ConvertTo-Json -Compress))

    $settings = @{ downloadDir = $dl; connections = 8; maxConcurrent = 2; autoOpenFolder = $false } | ConvertTo-Json
    Invoke-RestMethod -Method Put -Uri "$base/api/settings" -Headers $headers -ContentType 'application/json' -Body $settings | Out-Null
    Write-Output 'settings: written'

    $target = 'https://proof.ovh.net/files/10Mb.dat'
    $probe = Invoke-RestMethod -Method Post -Uri "$base/api/probe" -Headers $headers -ContentType 'application/json' -Body (@{ url = $target } | ConvertTo-Json)
    Write-Output ('probe: ' + ($probe | ConvertTo-Json -Compress))

    $job = Invoke-RestMethod -Method Post -Uri "$base/api/jobs" -Headers $headers -ContentType 'application/json' -Body (@{ url = $target; connections = 8 } | ConvertTo-Json)
    $id = $job.id
    Write-Output "job: $id"

    $cur = $job
    $peak = 0
    for ($i = 0; $i -lt 200; $i++) {
        Start-Sleep -Milliseconds 250
        $cur = Invoke-RestMethod -Uri "$base/api/jobs/$id" -Headers $headers
        $proc.Refresh()
        if ($proc.WorkingSet64 -gt $peak) { $peak = $proc.WorkingSet64 }
        if (@('completed', 'error', 'canceled') -contains $cur.status) { break }
    }
    Write-Output ('final: status={0} downloaded={1} total={2} connections={3} ranges={4} speed={5}' -f $cur.status, $cur.downloaded, $cur.totalSize, $cur.connections, $cur.supportsRange, $cur.speed)
    if ($cur.status -ne 'completed') {
        Write-Output ('error: ' + $cur.error)
        throw "download did not complete: $($cur.status)"
    }

    $file = Get-Item -LiteralPath $cur.path
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $cur.path).Hash
    Write-Output ('file: {0} ({1} bytes)' -f $file.FullName, $file.Length)
    Write-Output "sha256: $hash"

    $list = Invoke-RestMethod -Uri "$base/api/jobs" -Headers $headers
    Write-Output ('list: ' + @($list).Count + ' job(s)')

    Invoke-RestMethod -Method Post -Uri "$base/api/shutdown" -Headers $headers | Out-Null
    if ($proc.WaitForExit(6000)) {
        Write-Output 'shutdown: engine exited cleanly'
    } else {
        $proc.Kill()
        throw 'engine ignored shutdown'
    }
    Write-Output ('memory: peak working set {0:N1} MB' -f ($peak / 1MB))
    Write-Output 'smoke: PASS'
} finally {
    if (-not $proc.HasExited) { $proc.Kill() }
    Write-Output "data dir: $data"
}
