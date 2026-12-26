Add-Type -AssemblyName System.Drawing
$code = @'
using System;
using System.Drawing;
using System.Runtime.InteropServices;
public static class ShellIconProbe {
 [StructLayout(LayoutKind.Sequential, CharSet=CharSet.Unicode)] public struct SHFILEINFO { public IntPtr hIcon; public int iIcon; public uint dwAttributes; [MarshalAs(UnmanagedType.ByValTStr, SizeConst=260)] public string szDisplayName; [MarshalAs(UnmanagedType.ByValTStr, SizeConst=80)] public string szTypeName; }
 [DllImport("shell32.dll", CharSet=CharSet.Unicode)] static extern IntPtr SHGetFileInfo(string pszPath, uint dwFileAttributes, ref SHFILEINFO psfi, uint cbFileInfo, uint uFlags);
 [DllImport("user32.dll")] static extern bool DestroyIcon(IntPtr hIcon);
 public static string Probe(string path) {
   SHFILEINFO fi = new SHFILEINFO();
   uint flags = 0x100;
   IntPtr r = SHGetFileInfo(path, 0, ref fi, (uint)Marshal.SizeOf(fi), flags);
   if (r == IntPtr.Zero || fi.hIcon == IntPtr.Zero) return "NOICON";
   try { using (Icon ic = Icon.FromHandle(fi.hIcon)) using (Bitmap b = ic.ToBitmap()) { int x=b.Width/2, y=b.Height/2; var c=b.GetPixel(x,y); return b.Width + "x" + b.Height + " center=" + c.R + "," + c.G + "," + c.B; } } finally { DestroyIcon(fi.hIcon); }
 }
}
'@
Add-Type -TypeDefinition $code -ReferencedAssemblies System.Drawing
[Environment]::OSVersion.VersionString
"exe shell icon: " + [ShellIconProbe]::Probe('D:\soft\CryHub\CryHub.exe')
"shortcut shell icon: " + [ShellIconProbe]::Probe("$env:APPDATA\Microsoft\Windows\Start Menu\Programs\归墟.lnk")
"dist exe shell icon: " + [ShellIconProbe]::Probe('D:\mkwork\aiwork\cryHub\dist\CryHub\CryHub.exe')
