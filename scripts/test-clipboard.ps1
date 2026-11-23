# Verifies the clipboard watcher end to end: starts the installed app, copies a
# link, waits for the poller, and grabs the window with PrintWindow (which works
# even when the window is behind others).
param(
  [string]$AppExe = "$env:LOCALAPPDATA\GuiLiu\guiliu.exe",
  [string]$Link = "http://127.0.0.1:8899/clip-test.bin",
  [string]$Shot = "$env:TEMP\guiliu-clip.png",
  [int]$WaitMs = 2500
)

$ErrorActionPreference = "Stop"

Add-Type @'
using System;
using System.Runtime.InteropServices;
public class GuiliuShot {
  [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr h, IntPtr hdc, uint flags);
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
  public struct RECT { public int Left, Top, Right, Bottom; }
}
'@

Get-Process guiliu, guiliu-engine -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Milliseconds 600
$proc = Start-Process $AppExe -PassThru
for ($i = 0; $i -lt 40; $i++) {
  Start-Sleep -Milliseconds 250
  $proc.Refresh()
  if ($proc.MainWindowHandle -ne 0) { break }
}
if ($proc.MainWindowHandle -eq 0) { throw "app window did not appear" }
Start-Sleep -Milliseconds 1500

Set-Clipboard -Value $Link
Start-Sleep -Milliseconds $WaitMs

Add-Type -AssemblyName System.Drawing
$handle = $proc.MainWindowHandle
$rect = New-Object GuiliuShot+RECT
[GuiliuShot]::GetWindowRect($handle, [ref]$rect) | Out-Null
$w = $rect.Right - $rect.Left
$h = $rect.Bottom - $rect.Top
$bmp = New-Object System.Drawing.Bitmap $w, $h
$g = [System.Drawing.Graphics]::FromImage($bmp)
$hdc = $g.GetHdc()
$ok = [GuiliuShot]::PrintWindow($handle, $hdc, 2)
$g.ReleaseHdc($hdc)
$g.Dispose()
# The window rect is ~9px larger than the client area on frameless windows.
$crop = $bmp.Clone((New-Object System.Drawing.Rectangle 9, 9, ($w - 18), ($h - 18)), $bmp.PixelFormat)
$crop.Save($Shot, [System.Drawing.Imaging.ImageFormat]::Png)
$bmp.Dispose()
$crop.Dispose()

Write-Output "printwindow=$ok shot=$Shot size=${w}x${h}"
