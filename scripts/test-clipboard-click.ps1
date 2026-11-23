# Clicks the dialog's primary button with a real mouse event (SendKeys proved
# unreliable across processes) and checks the engine's job directory afterwards.
param(
  [string]$Dir = "$env:TEMP\guiliu-clickflow",
  [string]$JobDir = "$env:APPDATA\com.guiliu.downloader\jobs"
)

$ErrorActionPreference = "Stop"
New-Item -ItemType Directory -Force -Path $Dir | Out-Null

Add-Type @'
using System;
using System.Runtime.InteropServices;
public class ClickFlow {
  [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h, IntPtr after, int x, int y, int cx, int cy, uint flags);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
  [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr h, IntPtr hdc, uint flags);
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
  [DllImport("user32.dll")] public static extern void mouse_event(uint flags, uint dx, uint dy, uint data, UIntPtr extra);
  public struct RECT { public int Left, Top, Right, Bottom; }
}
'@
Add-Type -AssemblyName System.Drawing

function Get-Rect([IntPtr]$Handle) {
  $r = New-Object ClickFlow+RECT
  [ClickFlow]::GetWindowRect($Handle, [ref]$r) | Out-Null
  return $r
}

function Save-Shot([IntPtr]$Handle, [string]$Path) {
  $r = Get-Rect $Handle
  $w = $r.Right - $r.Left
  $h = $r.Bottom - $r.Top
  $bmp = New-Object System.Drawing.Bitmap $w, $h
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $hdc = $g.GetHdc()
  [ClickFlow]::PrintWindow($Handle, $hdc, 2) | Out-Null
  $g.ReleaseHdc($hdc)
  $g.Dispose()
  $crop = $bmp.Clone((New-Object System.Drawing.Rectangle 9, 9, ($w - 18), ($h - 18)), $bmp.PixelFormat)
  $crop.Save($Path, [System.Drawing.Imaging.ImageFormat]::Png)
  $bmp.Dispose()
  $crop.Dispose()
}

function Click-At([IntPtr]$Handle, [int]$ClientX, [int]$ClientY) {
  $r = Get-Rect $Handle
  [ClickFlow]::SetCursorPos(($r.Left + 9 + $ClientX), ($r.Top + 9 + $ClientY)) | Out-Null
  Start-Sleep -Milliseconds 120
  [ClickFlow]::mouse_event(0x0002, 0, 0, 0, [UIntPtr]::Zero)
  Start-Sleep -Milliseconds 60
  [ClickFlow]::mouse_event(0x0004, 0, 0, 0, [UIntPtr]::Zero)
}

$proc = Get-Process guiliu -ErrorAction Stop
$handle = $proc.MainWindowHandle
[ClickFlow]::SetWindowPos($handle, [IntPtr]::new(-1), 0, 0, 0, 0, 0x0003) | Out-Null
[ClickFlow]::SetForegroundWindow($handle) | Out-Null
Start-Sleep -Milliseconds 800

Set-Clipboard -Value "http://127.0.0.1:8899/clip-a.bin"
Start-Sleep -Seconds 3
Save-Shot $handle (Join-Path $Dir "1-dialog.png")

# Primary button centre in client coordinates (measured from the 1078x711 shot).
Click-At $handle 755 489
Start-Sleep -Seconds 3
Save-Shot $handle (Join-Path $Dir "2-after-click.png")
$jobsAfter = @(Get-ChildItem $JobDir -Filter *.json -ErrorAction SilentlyContinue).Count

Set-Clipboard -Value "http://127.0.0.1:8899/clip-a.bin"
Start-Sleep -Seconds 2
Save-Shot $handle (Join-Path $Dir "3-same-link.png")

Set-Clipboard -Value "http://127.0.0.1:8899/clip-b.bin"
Start-Sleep -Seconds 3
Save-Shot $handle (Join-Path $Dir "4-other-link.png")

[ClickFlow]::SetWindowPos($handle, [IntPtr]::new(-2), 0, 0, 0, 0, 0x0003) | Out-Null
Write-Output "jobs=$jobsAfter shots=$Dir"
