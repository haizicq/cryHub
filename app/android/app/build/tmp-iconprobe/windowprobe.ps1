Add-Type -AssemblyName System.Drawing
$code = @'
using System;
using System.Drawing;
using System.Text;
using System.Collections.Generic;
using System.Runtime.InteropServices;
public static class WinProbe {
 public delegate bool EnumProc(IntPtr hWnd, IntPtr lParam);
 [DllImport("user32.dll")] public static extern bool EnumWindows(EnumProc cb, IntPtr lParam);
 [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint pid);
 [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr hWnd);
 [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetWindowText(IntPtr hWnd, StringBuilder sb, int max);
 [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetClassName(IntPtr hWnd, StringBuilder sb, int max);
 [DllImport("user32.dll")] public static extern IntPtr SendMessage(IntPtr hWnd, uint msg, IntPtr wParam, IntPtr lParam);
 [DllImport("user32.dll")] public static extern IntPtr CopyImage(IntPtr hImage, uint type, int cx, int cy, uint flags);
 [DllImport("user32.dll")] public static extern bool DestroyIcon(IntPtr hIcon);
 public static List<IntPtr> WindowsOf(uint targetPid) {
   var list = new List<IntPtr>();
   EnumWindows((h, l) => { uint pid; GetWindowThreadProcessId(h, out pid); if (pid == targetPid) list.Add(h); return true; }, IntPtr.Zero);
   return list;
 }
 public static string Describe(IntPtr h) {
   var title = new StringBuilder(256); GetWindowText(h, title, 256);
   var cls = new StringBuilder(256); GetClassName(h, cls, 256);
   return "hwnd=" + h + " visible=" + IsWindowVisible(h) + " class=" + cls + " title=" + title;
 }
 public static string IconInfo(IntPtr hwnd, IntPtr hIcon) {
   if (hIcon == IntPtr.Zero) return "NULL";
   IntPtr copy = CopyImage(hIcon, 1, 32, 32, 0);
   if (copy == IntPtr.Zero) return "COPY_FAIL";
   try { using (Icon ic = Icon.FromHandle(copy)) using (Bitmap b = ic.ToBitmap()) { var c = b.GetPixel(b.Width/2, b.Height/2); return "icon " + b.Width + "x" + b.Height + " center=" + c.R + "," + c.G + "," + c.B; } }
   catch (Exception e) { return "ERR " + e.Message; }
   finally { DestroyIcon(copy); }
 }
}
'@
Add-Type -TypeDefinition $code -ReferencedAssemblies System.Drawing
$exe = 'D:\mkwork\aiwork\cryHub\dist\CryHub\CryHub.exe'
$p = Start-Process -FilePath $exe -PassThru
Start-Sleep -Seconds 2
try {
  $ws = [WinProbe]::WindowsOf([uint32]$p.Id)
  "pid=$($p.Id) windows=$($ws.Count)"
  foreach ($h in $ws) {
    "  " + [WinProbe]::Describe($h)
    if ([WinProbe]::IsWindowVisible($h)) {
      $big = [WinProbe]::SendMessage($h, 0x007F, [IntPtr]1, [IntPtr]::Zero)  # WM_GETICON ICON_BIG
      $small = [WinProbe]::SendMessage($h, 0x007F, [IntPtr]0, [IntPtr]::Zero)
      "    big=" + [WinProbe]::IconInfo($h, $big)
      "    small=" + [WinProbe]::IconInfo($h, $small)
    }
  }
} finally {
  if (-not $p.HasExited) { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue }
}
$ws = New-Object -ComObject WScript.Shell
foreach ($lnk in @("$env:APPDATA\Microsoft\Windows\Start Menu\Programs\归墟.lnk", "$env:USERPROFILE\Desktop\归墟.lnk")) {
  if (Test-Path -LiteralPath $lnk) { $s = $ws.CreateShortcut($lnk); "shortcut $lnk -> target=$($s.TargetPath) icon=$($s.IconLocation) desc=$($s.Description)" }
}
