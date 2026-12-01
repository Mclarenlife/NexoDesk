param([int]$Jobs = 8, [string]$VisualStudioRoot = '')
$ErrorActionPreference = 'Stop'
$workspace = [IO.Path]::GetFullPath((Split-Path -Parent $PSScriptRoot))
$vcpkgRelative = '.tools/vcpkg-9e593bb18ea69cc5095e012465dcd675a822ed0d'
if (!(Test-Path -LiteralPath (Join-Path $workspace "$vcpkgRelative/vcpkg.exe"))) { throw 'Prepare the pinned vcpkg toolchain in .tools first.' }
if (!$VisualStudioRoot) {
    $vswhere = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio/Installer/vswhere.exe'
    $VisualStudioRoot = (& $vswhere -latest -products '*' -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath | Select-Object -First 1)
}
if (!$VisualStudioRoot) { throw 'Visual Studio C++ Build Tools were not found.' }
$drive = @('N','O','P','Q','R','S','T','U','V','W','X','Y','Z') | Where-Object { !(Test-Path -LiteralPath ("{0}:\" -f $_)) } | Select-Object -First 1
if (!$drive) { throw 'A free drive letter is needed for libvpx paths without spaces.' }
$alias = "${drive}:"
$originalEnv = @{}
Get-ChildItem Env: | ForEach-Object { $originalEnv[$_.Name] = $_.Value }
$mapped = $false
try {
    & subst.exe $alias $workspace
    if ($LASTEXITCODE -ne 0) { throw "Unable to create temporary build mapping $alias" }
    $mapped = $true
    $env:VCPKG_ROOT = "$alias/$vcpkgRelative"
    $env:VCPKG_DISABLE_METRICS = '1'
    $env:VCPKG_MAX_CONCURRENCY = "$Jobs"
    $env:VCPKG_VISUAL_STUDIO_PATH = $VisualStudioRoot
    $env:VCPKG_DEFAULT_BINARY_CACHE = "$alias/.tools/vcpkg-cache"
    New-Item -ItemType Directory -Path $env:VCPKG_DEFAULT_BINARY_CACHE -Force | Out-Null
    & "$env:VCPKG_ROOT/vcpkg.exe" install --classic --disable-metrics `
        aom:x64-windows-static libvpx:x64-windows-static libyuv:x64-windows-static `
        opus:x64-windows-static libjpeg-turbo:x64-windows-static `
        "--overlay-ports=$alias/desktop/native-ports" `
        "--overlay-ports=$alias/.tools/rustdesk-src/rustdesk-1.5.3/res/vcpkg"
    if ($LASTEXITCODE -ne 0) { throw "Native dependency build failed (exit $LASTEXITCODE)." }
    foreach ($name in @('aom','vpx','yuv','opus','jpeg')) {
        Get-FileHash -LiteralPath "$env:VCPKG_ROOT/installed/x64-windows-static/lib/$name.lib" -Algorithm SHA256
    }
}
finally {
    if ($mapped) { & subst.exe $alias /d }
    Get-ChildItem Env: | Where-Object { !$originalEnv.ContainsKey($_.Name) } | ForEach-Object { [Environment]::SetEnvironmentVariable($_.Name, $null, 'Process') }
    foreach ($entry in $originalEnv.GetEnumerator()) { [Environment]::SetEnvironmentVariable($entry.Key, $entry.Value, 'Process') }
}
