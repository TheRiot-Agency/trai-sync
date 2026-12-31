# Makes the icon and the setup pictures from the TRA app icon (trai-favicon.svg, the master in
# tra_brain/public/brand/). Run it again only when the brand icon changes. Commit the results.
#   powershell -NoProfile -ExecutionPolicy Bypass -File install\windows\make-art.ps1
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName PresentationCore, PresentationFramework, WindowsBase

$svg = [xml][IO.File]::ReadAllText("$PSScriptRoot\trai-favicon.svg")
$mark = [Windows.Media.Geometry]::Parse($svg.svg.g.path.d)

function New-Brush([string]$hex) { New-Object Windows.Media.SolidColorBrush ([Windows.Media.ColorConverter]::ConvertFromString($hex)) }
$olive = New-Brush '#aebf52'; $charcoal = New-Brush '#212122'; $ink = New-Brush '#181c1c'; $white = New-Brush '#ffffff'; $soft = New-Brush '#c9cbc7'

# Draws the mark in a square of $size at ($x, $y), with the same transform as the SVG.
function Add-Mark($dc, [double]$x, [double]$y, [double]$size) {
    $m = New-Object Windows.Media.Matrix
    $m.Scale(0.6952, 0.6952); $m.Translate(-192.4345, 81.3191); $m.Scale($size / 512, $size / 512); $m.Translate($x, $y)
    $dc.PushTransform((New-Object Windows.Media.MatrixTransform $m)); $dc.DrawGeometry($olive, $null, $mark); $dc.Pop()
}
function Add-Icon($dc, [double]$x, [double]$y, [double]$size) {
    $r = 112 * $size / 512
    $dc.DrawRoundedRectangle($charcoal, $null, (New-Object Windows.Rect $x, $y, $size, $size), $r, $r)
    Add-Mark $dc $x $y $size
}
function New-Picture([int]$w, [int]$h, [scriptblock]$draw) {
    $v = New-Object Windows.Media.DrawingVisual; $dc = $v.RenderOpen(); & $draw $dc; $dc.Close()
    $b = New-Object Windows.Media.Imaging.RenderTargetBitmap $w, $h, 96, 96, ([Windows.Media.PixelFormats]::Pbgra32); $b.Render($v); $b
}
function Add-Words($dc, [string]$text, $brush, [double]$px, [double]$x, [double]$y, [string]$weight) {
    $face = New-Object Windows.Media.Typeface (New-Object Windows.Media.FontFamily 'Space Grotesk, Segoe UI'), ([Windows.FontStyles]::Normal), ([Windows.FontWeights]::$weight), ([Windows.FontStretches]::Normal)
    $t = New-Object Windows.Media.FormattedText $text, ([Globalization.CultureInfo]::InvariantCulture), ([Windows.FlowDirection]::LeftToRight), $face, $px, $brush, 1.0
    $dc.DrawText($t, (New-Object Windows.Point $x, $y)); $t.WidthIncludingTrailingWhitespace
}

# --- trai-sync.ico: 256 as PNG, the others as 32-bit bitmaps ---
$images = foreach ($s in 16, 20, 24, 32, 40, 48, 64, 256) {
    $b = New-Picture $s $s { param($dc) Add-Icon $dc 0 0 $s }
    $ms = New-Object IO.MemoryStream
    if ($s -eq 256) {
        $e = New-Object Windows.Media.Imaging.PngBitmapEncoder; $e.Frames.Add([Windows.Media.Imaging.BitmapFrame]::Create($b)); $e.Save($ms)
    } else {
        $c = New-Object Windows.Media.Imaging.FormatConvertedBitmap $b, ([Windows.Media.PixelFormats]::Bgra32), $null, 0
        $px = New-Object byte[] ($s * $s * 4); $c.CopyPixels($px, $s * 4, 0)
        $w = New-Object IO.BinaryWriter $ms
        $w.Write([int]40); $w.Write([int]$s); $w.Write([int]($s * 2)); $w.Write([int16]1); $w.Write([int16]32)
        $w.Write([int]0); $w.Write([int]$px.Length); $w.Write([int]0); $w.Write([int]0); $w.Write([int]0); $w.Write([int]0)
        for ($y = $s - 1; $y -ge 0; $y--) { $w.Write($px, $y * $s * 4, $s * 4) }
        $w.Write((New-Object byte[] ([int]([math]::Ceiling($s / 32) * 4 * $s)))) # the AND mask: the alpha channel does the work
        $w.Flush()
    }
    [pscustomobject]@{ Size = $s; Bytes = $ms.ToArray() }
}
$out = New-Object IO.MemoryStream; $w = New-Object IO.BinaryWriter $out
$w.Write([int16]0); $w.Write([int16]1); $w.Write([int16]$images.Count); $at = 6 + 16 * $images.Count
foreach ($i in $images) {
    $d = [byte]($i.Size % 256)
    $w.Write($d); $w.Write($d); $w.Write([byte]0); $w.Write([byte]0); $w.Write([int16]1); $w.Write([int16]32)
    $w.Write([int]$i.Bytes.Length); $w.Write([int]$at); $at += $i.Bytes.Length
}
foreach ($i in $images) { $w.Write([byte[]]$i.Bytes) }
$w.Flush(); [IO.File]::WriteAllBytes("$PSScriptRoot\trai-sync.ico", $out.ToArray())

# --- the setup pictures, for 100% and 200% screens ---
function Save-Bmp($b, [string]$name) {
    $c = New-Object Windows.Media.Imaging.FormatConvertedBitmap $b, ([Windows.Media.PixelFormats]::Bgr24), $null, 0
    $e = New-Object Windows.Media.Imaging.BmpBitmapEncoder; $e.Frames.Add([Windows.Media.Imaging.BitmapFrame]::Create($c))
    $fs = [IO.File]::Create("$PSScriptRoot\$name"); try { $e.Save($fs) } finally { $fs.Close() }
}
foreach ($k in 1, 2) {
    $b = New-Picture (164 * $k) (314 * $k) { param($dc)
        $dc.DrawRectangle($ink, $null, (New-Object Windows.Rect 0, 0, (164 * $k), (314 * $k)))
        Add-Mark $dc (32 * $k) (62 * $k) (100 * $k)
        $wide = Add-Words $dc 'TRAi ' $white (22 * $k) (26 * $k) (178 * $k) 'SemiBold'
        [void](Add-Words $dc 'Sync' $olive (22 * $k) (26 * $k + $wide) (178 * $k) 'SemiBold')
        [void](Add-Words $dc 'TheRiot Agency' $soft (11 * $k) (27 * $k) (284 * $k) 'Normal')
    }
    Save-Bmp $b "wizard-$($k)x.bmp"
    $b = New-Picture (55 * $k) (55 * $k) { param($dc)
        $dc.DrawRectangle($white, $null, (New-Object Windows.Rect 0, 0, (55 * $k), (55 * $k)))
        Add-Icon $dc (4 * $k) (4 * $k) (47 * $k)
    }
    Save-Bmp $b "wizard-small-$($k)x.bmp"
}
# --- the Mac pictures: the app icon (with the margin that Mac icons have) and the setup mark ---
function Save-Png($b, [string]$path) {
    $e = New-Object Windows.Media.Imaging.PngBitmapEncoder; $e.Frames.Add([Windows.Media.Imaging.BitmapFrame]::Create($b))
    $fs = [IO.File]::Create($path); try { $e.Save($fs) } finally { $fs.Close() }
}
$mac = Join-Path (Split-Path $PSScriptRoot) 'mac'
Save-Png (New-Picture 1024 1024 { param($dc) Add-Icon $dc 100 100 824 }) "$mac\icon-1024.png"
Save-Png (New-Picture 150 150 { param($dc) Add-Icon $dc 24 14 104 }) "$mac\resources\background.png"
Get-ChildItem $PSScriptRoot, $mac | Select-Object Name, Length
