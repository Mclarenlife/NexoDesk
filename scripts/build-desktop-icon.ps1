# Render the code-native NexoDesk monogram into a Windows ICO and Flutter logo.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing
$project = Split-Path $PSScriptRoot -Parent
$assetDir = Join-Path $project 'desktop/overlays/flutter/assets'
$iconDir = Join-Path $project 'desktop/overlays/flutter/windows/runner/resources'
New-Item -ItemType Directory -Force $assetDir, $iconDir | Out-Null
$sizes = @(16, 24, 32, 48, 64, 128, 256)
$images = @()
foreach ($size in $sizes) {
    $bitmap = [Drawing.Bitmap]::new($size, $size)
    $graphics = [Drawing.Graphics]::FromImage($bitmap)
    $graphics.SmoothingMode = 'AntiAlias'
    $graphics.ScaleTransform($size / 256.0, $size / 256.0)
    $blue = [Drawing.SolidBrush]::new([Drawing.ColorTranslator]::FromHtml('#315BEA'))
    $path = [Drawing.Drawing2D.GraphicsPath]::new()
    $path.AddArc(4,4,96,96,180,90)
    $path.AddArc(156,4,96,96,270,90)
    $path.AddArc(156,156,96,96,0,90)
    $path.AddArc(4,156,96,96,90,90)
    $path.CloseFigure()
    $graphics.FillPath($blue,$path)
    $points = [Drawing.PointF[]]@(
        [Drawing.PointF]::new(58,188),[Drawing.PointF]::new(58,68),
        [Drawing.PointF]::new(89,68),[Drawing.PointF]::new(166,149),
        [Drawing.PointF]::new(166,68),[Drawing.PointF]::new(198,68),
        [Drawing.PointF]::new(198,188),[Drawing.PointF]::new(167,188),
        [Drawing.PointF]::new(90,107),[Drawing.PointF]::new(90,188))
    $graphics.FillPolygon([Drawing.Brushes]::White,$points)
    $stream = [IO.MemoryStream]::new()
    $bitmap.Save($stream,[Drawing.Imaging.ImageFormat]::Png)
    $images += ,$stream.ToArray()
    if ($size -eq 256) {
        [IO.File]::WriteAllBytes((Join-Path $assetDir 'logo.png'),$stream.ToArray())
        [IO.File]::WriteAllBytes((Join-Path $assetDir 'icon.png'),$stream.ToArray())
    }
    $stream.Dispose(); $path.Dispose(); $blue.Dispose(); $graphics.Dispose(); $bitmap.Dispose()
}
$iconStream = [IO.MemoryStream]::new()
$writer = [IO.BinaryWriter]::new($iconStream)
$writer.Write([uint16]0); $writer.Write([uint16]1); $writer.Write([uint16]$sizes.Count)
$offset = 6 + 16 * $sizes.Count
for ($i=0; $i -lt $sizes.Count; $i++) {
    $encodedSize = if ($sizes[$i] -eq 256) { 0 } else { $sizes[$i] }
    $writer.Write([byte]$encodedSize); $writer.Write([byte]$encodedSize)
    $writer.Write([byte]0); $writer.Write([byte]0)
    $writer.Write([uint16]1); $writer.Write([uint16]32)
    $writer.Write([uint32]$images[$i].Length); $writer.Write([uint32]$offset)
    $offset += $images[$i].Length
}
foreach ($image in $images) { $writer.Write([byte[]]$image) }
$writer.Flush()
[IO.File]::WriteAllBytes((Join-Path $iconDir 'app_icon.ico'),$iconStream.ToArray())
$writer.Dispose(); $iconStream.Dispose()
Write-Output 'Rendered NexoDesk logo and seven-size Windows icon.'
