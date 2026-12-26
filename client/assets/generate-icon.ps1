# 从品牌母版（client/assets/icon-master.png，1024×1024 圆角方形）生成双端同源图标：
#   - client/assets/icon.png（256×256）与 icon.ico（16/24/32/48/64/128/256 多尺寸）
#   - client/frontend/public/icon.png、icon.svg 与 app/src/static/logo.svg（内嵌同一份 256 PNG，字节级同源）
#   - app/android/app/src/main/res/mipmap-{mdpi,hdpi,xhdpi,xxhdpi,xxxhdpi}/ic_launcher.png（48/72/96/144/192）
# 仅使用 Windows 自带 System.Drawing，不引入额外依赖。
param(
  [string]$Master = (Join-Path $PSScriptRoot 'icon-master.png'),
  [string]$OutDir = $PSScriptRoot
)

Add-Type -AssemblyName System.Drawing

if (-not (Test-Path -LiteralPath $Master)) {
  throw "缺少品牌母版：$Master"
}

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$masterImg = [System.Drawing.Image]::FromFile((Resolve-Path -LiteralPath $Master).Path)
if ($masterImg.Width -ne $masterImg.Height) {
  throw "品牌母版必须为正方形：$($masterImg.Width)x$($masterImg.Height)"
}

function ConvertTo-SquarePng([System.Drawing.Image]$src, [int]$size) {
  $bmp = New-Object System.Drawing.Bitmap($size, $size, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.CompositingMode = [System.Drawing.Drawing2D.CompositingMode]::SourceCopy
  $g.CompositingQuality = [System.Drawing.Drawing2D.CompositingQuality]::HighQuality
  $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
  $g.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
  $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
  $attr = New-Object System.Drawing.Imaging.ImageAttributes
  $attr.SetWrapMode([System.Drawing.Drawing2D.WrapMode]::TileFlipXY)
  $dest = New-Object System.Drawing.Rectangle(0, 0, $size, $size)
  $g.DrawImage($src, $dest, 0, 0, $src.Width, $src.Height, [System.Drawing.GraphicsUnit]::Pixel, $attr)
  $attr.Dispose()
  $g.Dispose()
  $ms = New-Object System.IO.MemoryStream
  $bmp.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
  $bytes = $ms.ToArray()
  $ms.Dispose()
  $bmp.Dispose()
  return ,$bytes
}

function Write-Bin([string]$path, [byte[]]$bytes) {
  $dir = Split-Path -Parent $path
  if ($dir -and -not (Test-Path -LiteralPath $dir)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }
  [System.IO.File]::WriteAllBytes($path, $bytes)
}

New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

# 1) 256 PNG 与多尺寸 ICO
$icon256 = ConvertTo-SquarePng $masterImg 256
Write-Bin (Join-Path $OutDir 'icon.png') $icon256

$icoSizes = @(16, 24, 32, 48, 64, 128, 256)
$frames = @()
foreach ($s in $icoSizes) { $frames += ,@($s, (ConvertTo-SquarePng $masterImg $s)) }

$icoPath = Join-Path $OutDir 'icon.ico'
$fs = [System.IO.File]::Create($icoPath)
$writer = New-Object System.IO.BinaryWriter($fs)
$writer.Write([UInt16]0)
$writer.Write([UInt16]1)
$writer.Write([UInt16]$frames.Count)
$offset = 6 + 16 * $frames.Count
foreach ($frame in $frames) {
  $s = [int]$frame[0]
  $data = [byte[]]$frame[1]
  $writer.Write([byte]$(if ($s -ge 256) { 0 } else { $s }))
  $writer.Write([byte]$(if ($s -ge 256) { 0 } else { $s }))
  $writer.Write([byte]0)
  $writer.Write([byte]0)
  $writer.Write([UInt16]1)
  $writer.Write([UInt16]32)
  $writer.Write([UInt32]$data.Length)
  $writer.Write([UInt32]$offset)
  $offset += $data.Length
}
foreach ($frame in $frames) { $writer.Write([byte[]]$frame[1]) }
$writer.Flush()
$writer.Close()
$fs.Close()

# 2) 前端 favicon / 品牌标记与 App 静态 logo：内嵌同一份 256 PNG，字节级同源
$b64 = [Convert]::ToBase64String($icon256)
$svg = "<svg xmlns=`"http://www.w3.org/2000/svg`" viewBox=`"0 0 256 256`" width=`"256`" height=`"256`" role=`"img`" aria-label=`"归墟 / CryHub`">`n  <image width=`"256`" height=`"256`" href=`"data:image/png;base64,$b64`"/>`n</svg>`n"
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)

$publicDir = Join-Path $repoRoot 'client\frontend\public'
$appStaticDir = Join-Path $repoRoot 'app\src\static'
if (Test-Path -LiteralPath (Join-Path $repoRoot 'client\frontend')) {
  Write-Bin (Join-Path $publicDir 'icon.png') $icon256
  [System.IO.File]::WriteAllText((Join-Path $publicDir 'icon.svg'), $svg, $utf8NoBom)
}
if (Test-Path -LiteralPath (Join-Path $repoRoot 'app\src')) {
  [System.IO.File]::WriteAllText((Join-Path $appStaticDir 'logo.svg'), $svg, $utf8NoBom)
}

# 3) Android mipmap
$mips = @(
  @('mdpi', 48),
  @('hdpi', 72),
  @('xhdpi', 96),
  @('xxhdpi', 144),
  @('xxxhdpi', 192)
)
$resDir = Join-Path $repoRoot 'app\android\app\src\main\res'
if (Test-Path -LiteralPath (Join-Path $repoRoot 'app\android')) {
  foreach ($m in $mips) {
    $png = ConvertTo-SquarePng $masterImg ([int]$m[1])
    Write-Bin (Join-Path $resDir ("mipmap-{0}\ic_launcher.png" -f $m[0])) $png
  }
}

$masterImg.Dispose()
Write-Host "generated icon.png / icon.ico / icon.svg / logo.svg / mipmap-* from $Master"
