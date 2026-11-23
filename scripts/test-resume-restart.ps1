# Verifies crash recovery: kill the engine mid-download, start it again on the
# same data dir, and confirm the job comes back paused and can resume to a
# byte-correct file.
# Requires scripts/range_server.py running on 127.0.0.1:8899.
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
$exe = Join-Path $root 'engine\bin\guiliu-engine.exe'
$data = Join-Path $env:TEMP ('guiliu-resume-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$dl = Join-Path $data 'downloads'
New-Item -ItemType Directory -Force -Path $dl | Out-Null

function Start-Engine([string]$dir) {
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $exe
    $psi.Arguments = '--data-dir "' + $dir + '"'
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.CreateNoWindow = $true
    $proc = [System.Diagnostics.Process]::Start($psi)
    $line = $proc.StandardOutput.ReadLine()
    $parts = $line -split '\s+'
    if ($parts[0] -ne 'GLD_READY') { throw "bad handshake: $line" }
    return @{ Proc = $proc; Port = $parts[1]; Token = $parts[2] }
}

$first = Start-Engine $data
$base = "http://127.0.0.1:$($first.Port)"
$h = @{ 'X-Guiliu-Token' = $first.Token }

Invoke-RestMethod -Method Put -Uri "$base/api/settings" -Headers $h -ContentType 'application/json' `
    -Body (@{ downloadDir = $dl; connections = 8; maxConcurrent = 2; autoOpenFolder = $false; proxy = '' } | ConvertTo-Json) | Out-Null

$job = Invoke-RestMethod -Method Post -Uri "$base/api/jobs" -Headers $h -ContentType 'application/json' `
    -Body (@{ url = 'http://127.0.0.1:8899/file.bin'; connections = 8 } | ConvertTo-Json)
$id = $job.id
Write-Output "job: $id"

Start-Sleep -Seconds 2
$mid = Invoke-RestMethod -Uri "$base/api/jobs/$id" -Headers $h
Write-Output ('before kill: status={0} downloaded={1}' -f $mid.status, $mid.downloaded)
if ($mid.downloaded -le 0) { throw 'download did not start' }

# Simulate a crash: no graceful shutdown, no pause.
$first.Proc.Kill()
$first.Proc.WaitForExit(5000) | Out-Null
Write-Output 'engine killed'

$second = Start-Engine $data
$base2 = "http://127.0.0.1:$($second.Port)"
$h2 = @{ 'X-Guiliu-Token' = $second.Token }
try {
    $jobs = @(Invoke-RestMethod -Uri "$base2/api/jobs" -Headers $h2)
    Write-Output ('after restart: {0} job(s)' -f $jobs.Count)
    $restored = $jobs | Where-Object { $_.id -eq $id }
    if (-not $restored) { throw 'job was not restored' }
    Write-Output ('restored: status={0} downloaded={1} total={2}' -f $restored.status, $restored.downloaded, $restored.totalSize)
    if ($restored.status -ne 'paused') { throw "expected paused, got $($restored.status)" }
    if ($restored.downloaded -le 0) { throw 'restored progress is zero' }

    Invoke-RestMethod -Method Post -Uri "$base2/api/jobs/$id/resume" -Headers $h2 | Out-Null
    $cur = $restored
    for ($i = 0; $i -lt 400; $i++) {
        Start-Sleep -Milliseconds 250
        $cur = Invoke-RestMethod -Uri "$base2/api/jobs/$id" -Headers $h2
        if (@('completed', 'error', 'canceled') -contains $cur.status) { break }
    }
    Write-Output ('final: status={0} downloaded={1}' -f $cur.status, $cur.downloaded)
    if ($cur.status -ne 'completed') { throw "resume failed: $($cur.status) $($cur.error)" }

    $path = $cur.path
    $size = (Get-Item -LiteralPath $path).Length
    Write-Output "file: $path ($size bytes)"
    if ($size -ne $cur.totalSize) { throw "size mismatch: $size vs $($cur.totalSize)" }

    $check = & python -c "import sys; p=sys.argv[1]; b=bytes(range(256))*4096; d=open(p,'rb').read(); print('ok' if d==b*(len(d)//len(b))+b[:len(d)%len(b)] else 'corrupt')" $path
    Write-Output "content: $check"
    if ($check -ne 'ok') { throw 'downloaded bytes are corrupt' }
    Write-Output 'resume-test: PASS'
} finally {
    if (-not $second.Proc.HasExited) { $second.Proc.Kill() }
    Write-Output "data dir: $data"
}
