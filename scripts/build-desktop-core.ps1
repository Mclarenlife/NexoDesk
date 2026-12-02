param(
    [string]$SourceRoot = '',
    [string]$ToolsRoot = '',
    [string]$RustBin = '',
    [string]$VisualStudioRoot = '',
    [string]$VcpkgRoot = '',
    [string]$LlvmRoot = '',
    [string]$CargoHome = '',
    [int]$Jobs = 4,
    [switch]$Offline,
    [switch]$SkipVirtualDisplay
)

$ErrorActionPreference = 'Stop'
$workspace = Split-Path -Parent $PSScriptRoot
if (!$ToolsRoot) { $ToolsRoot = Join-Path $workspace '.tools' }
if (!$SourceRoot) { $SourceRoot = Join-Path $ToolsRoot 'rustdesk-src/rustdesk-1.5.3' }
if (!$VcpkgRoot) { $VcpkgRoot = Join-Path $ToolsRoot 'vcpkg-9e593bb18ea69cc5095e012465dcd675a822ed0d' }
if (!$LlvmRoot) { $LlvmRoot = Join-Path $ToolsRoot 'llvm-15.0.6' }
if (!$CargoHome) { $CargoHome = Join-Path $ToolsRoot 'cargo-home' }
if (!$RustBin) {
    $cargo = Get-Command cargo.exe -ErrorAction SilentlyContinue
    if ($cargo) { $RustBin = Split-Path -Parent $cargo.Source }
    else {
        $RustBin = Join-Path (Split-Path -Parent $workspace) 'Paperead/.tools/rustup/toolchains/stable-x86_64-pc-windows-msvc/bin'
    }
}
if (!$VisualStudioRoot) {
    $vswhere = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio/Installer/vswhere.exe'
    if (Test-Path -LiteralPath $vswhere) {
        $VisualStudioRoot = (& $vswhere -latest -products '*' -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath | Select-Object -First 1)
    }
}
if (!$VisualStudioRoot) { throw 'No Visual Studio C++ Build Tools found; pass -VisualStudioRoot.' }
$vcvars = Join-Path $VisualStudioRoot 'VC/Auxiliary/Build/vcvars64.bat'
$cargoExe = Join-Path $RustBin 'cargo.exe'
$rustcExe = Join-Path $RustBin 'rustc.exe'
foreach ($path in @($vcvars, $cargoExe, $rustcExe, (Join-Path $LlvmRoot 'bin/libclang.dll'), (Join-Path $SourceRoot 'Cargo.lock'))) {
    if (!(Test-Path -LiteralPath $path)) { throw "Missing build prerequisite: $path" }
}
foreach ($library in @('aom.lib','vpx.lib','yuv.lib','opus.lib','jpeg.lib')) {
    $path = Join-Path $VcpkgRoot "installed/x64-windows-static/lib/$library"
    if (!(Test-Path -LiteralPath $path)) { throw "Missing native library: $path" }
}
foreach ($bridge in @('src/bridge_generated.rs','src/bridge_generated.io.rs')) {
    if (!(Test-Path -LiteralPath (Join-Path $SourceRoot $bridge))) { throw "Generate the FRB 1.80.1 bridge first: $bridge" }
}

$originalEnv = @{}
Get-ChildItem Env: | ForEach-Object { $originalEnv[$_.Name] = $_.Value }
$previousDirectory = Get-Location
$physicalSourceRoot = [IO.Path]::GetFullPath($SourceRoot)
$mappedBuildDrive = $null
$proofSources = @('src/nexodesk.rs','src/lib.rs','src/core_main.rs','src/flutter_ffi.rs','src/common.rs','src/hbbs_http/sync.rs','src/privacy_mode/win_topmost_window.rs','src/bridge_generated.rs','src/bridge_generated.io.rs','Cargo.toml','Cargo.lock')
$proofSources += @('libs/base/src/fs.rs','libs/base/src/fs/nexo_rate_budget.rs')
$proofSources += @('src/ui_interface.rs','src/ui_cm_interface.rs')
$sourceHashesBefore = [ordered]@{}
foreach ($relative in $proofSources) {
    $sourceHashesBefore[$relative] = (Get-FileHash -LiteralPath (Join-Path $physicalSourceRoot $relative) -Algorithm SHA256).Hash.ToLowerInvariant()
}
try {
    # A few upstream Git submodule test filenames exceed MAX_PATH under a long
    # workspace path. Keep the filesystem in place and give this build a short alias.
    $drive = @('N','O','P','Q','R','S','T','U','V','W','X','Y','Z') | Where-Object { !(Test-Path -LiteralPath ("{0}:\" -f $_)) } | Select-Object -First 1
    if (!$drive) { throw 'A free drive letter is required for the native build path.' }
    $alias = "${drive}:"
    & subst.exe $alias $workspace
    if ($LASTEXITCODE -ne 0) { throw "Unable to create temporary build mapping $alias" }
    $mappedBuildDrive = $alias
    function Convert-BuildPath([string]$Path) {
        $full = [IO.Path]::GetFullPath($Path)
        $prefix = $workspace.TrimEnd('\','/') + [IO.Path]::DirectorySeparatorChar
        if ($full.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
            return Join-Path "$alias\" $full.Substring($prefix.Length)
        }
        return $full
    }
    $SourceRoot = Convert-BuildPath $SourceRoot
    $CargoHome = Convert-BuildPath $CargoHome
    $VcpkgRoot = Convert-BuildPath $VcpkgRoot
    $LlvmRoot = Convert-BuildPath $LlvmRoot
    $command = 'call "{0}" >nul && set' -f $vcvars
    $vcEnvironment = & $env:COMSPEC /d /s /c $command
    if ($LASTEXITCODE -ne 0) { throw 'vcvars64.bat failed.' }
    foreach ($line in $vcEnvironment) {
        $split = $line.IndexOf('=')
        if ($split -gt 0) { [Environment]::SetEnvironmentVariable($line.Substring(0,$split), $line.Substring($split+1), 'Process') }
    }
    $env:CARGO_HOME = [IO.Path]::GetFullPath($CargoHome)
    $env:CARGO_TARGET_DIR = Join-Path $SourceRoot 'target'
    $env:RUSTC = $rustcExe
    $env:CARGO_NET_GIT_FETCH_WITH_CLI = 'true'
    $env:VCPKG_ROOT = [IO.Path]::GetFullPath($VcpkgRoot)
    $env:VCPKG_INSTALLED_ROOT = Join-Path $VcpkgRoot 'installed'
    $env:LIBCLANG_PATH = Join-Path $LlvmRoot 'bin'
    $env:LLVMInstallDir = $LlvmRoot
    $env:PATH = "$RustBin;$CargoHome/bin;$LlvmRoot/bin;$env:PATH"
    $cmake = Join-Path $VisualStudioRoot 'Common7/IDE/CommonExtensions/Microsoft/CMake/CMake/bin/cmake.exe'
    if (Test-Path -LiteralPath $cmake) { $env:CMAKE = $cmake; $env:PATH = "$(Split-Path -Parent $cmake);$env:PATH" }
    New-Item -ItemType Directory -Path $CargoHome -Force | Out-Null
    Set-Location -LiteralPath $SourceRoot
    & $rustcExe --version
    & $cargoExe --version
    $coreArgs = @('build','--locked','--lib','--release','--features','flutter','--jobs',"$Jobs")
    if ($Offline) { $coreArgs += '--offline' }
    & $cargoExe @coreArgs
    if ($LASTEXITCODE -ne 0) { throw "Core build failed (exit $LASTEXITCODE)." }
    if (!$SkipVirtualDisplay) {
        $displayArgs = @('build','--locked','--release','--package','dylib_virtual_display','--jobs',"$Jobs")
        if ($Offline) { $displayArgs += '--offline' }
        & $cargoExe @displayArgs
        if ($LASTEXITCODE -ne 0) { throw "Virtual-display DLL build failed (exit $LASTEXITCODE)." }
    }
    $outputs = @((Join-Path $physicalSourceRoot 'target/release/librustdesk.dll'))
    if (!$SkipVirtualDisplay) { $outputs += (Join-Path $physicalSourceRoot 'target/release/dylib_virtual_display.dll') }
    Get-FileHash -LiteralPath $outputs -Algorithm SHA256
    foreach ($relative in $proofSources) {
        $after = (Get-FileHash -LiteralPath (Join-Path $physicalSourceRoot $relative) -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($sourceHashesBefore[$relative] -ne $after) { throw "Source changed during compilation; rebuild before packaging: $relative" }
    }
    $buildProof = [ordered]@{
        core_sha256 = (Get-FileHash -LiteralPath $outputs[0] -Algorithm SHA256).Hash.ToLowerInvariant()
        source_sha256 = $sourceHashesBefore
        rustc = (& $rustcExe --version | Out-String).Trim()
        features = @('flutter')
        lto = $(if ($env:CARGO_PROFILE_RELEASE_LTO) { $env:CARGO_PROFILE_RELEASE_LTO } else { 'true' })
        built_at = [DateTime]::UtcNow.ToString('o')
    }
    $proofPath = Join-Path $physicalSourceRoot 'target/release/nexodesk-core-build.json'
    [IO.File]::WriteAllText($proofPath, ($buildProof | ConvertTo-Json -Depth 5), [Text.UTF8Encoding]::new($false))
    Write-Output "Build proof: $proofPath"
}
finally {
    Set-Location -LiteralPath $previousDirectory.Path
    if ($mappedBuildDrive) { & subst.exe $mappedBuildDrive /d }
    Get-ChildItem Env: | Where-Object { !$originalEnv.ContainsKey($_.Name) } | ForEach-Object { [Environment]::SetEnvironmentVariable($_.Name, $null, 'Process') }
    foreach ($entry in $originalEnv.GetEnumerator()) { [Environment]::SetEnvironmentVariable($entry.Key, $entry.Value, 'Process') }
}
