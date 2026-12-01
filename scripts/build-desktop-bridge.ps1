param(
    [string]$SourceRoot = '',
    [string]$ToolsRoot = '',
    [string]$RustBin = '',
    [string]$RustfmtBin = '',
    [string]$FlutterRoot = '',
    [string]$LlvmRoot = '',
    [string]$CargoHome = '',
    [string]$PubCache = '',
    [string]$GoExe = '',
    [switch]$FullMetadata,
    [switch]$CheckOnly
)

# Prerequisites: Flutter 3.24.5 with app pub dependencies already resolved,
# LLVM 15, Rust/rustfmt, cargo-expand 1.0.95 and FRB codegen 1.80.1 (features uuid).
# The default adapter adds --no-deps ONLY to metadata during code generation:
# FRB's SourceGraph reads the root package; cbindgen parse_deps is false.
# It does not change Cargo.lock, skip checksums, or affect native compilation.
# Use -FullMetadata after the full native dependency graph is available.
$ErrorActionPreference = 'Stop'
$workspace = Split-Path -Parent $PSScriptRoot
if (!$ToolsRoot) { $ToolsRoot = Join-Path $workspace '.tools' }
if (!$SourceRoot) { $SourceRoot = Join-Path $ToolsRoot 'rustdesk-src/rustdesk-1.5.3' }
if (!$FlutterRoot) { $FlutterRoot = Join-Path $ToolsRoot 'flutter' }
if (!$LlvmRoot) { $LlvmRoot = Join-Path $ToolsRoot 'llvm-15.0.6' }
if (!$CargoHome) { $CargoHome = Join-Path $ToolsRoot 'cargo-home' }
if (!$PubCache) { $PubCache = Join-Path $ToolsRoot 'pub-cache' }
$ToolsRoot = [IO.Path]::GetFullPath($ToolsRoot)
$SourceRoot = [IO.Path]::GetFullPath($SourceRoot)
$FlutterRoot = [IO.Path]::GetFullPath($FlutterRoot)
$LlvmRoot = [IO.Path]::GetFullPath($LlvmRoot)
$CargoHome = [IO.Path]::GetFullPath($CargoHome)
$PubCache = [IO.Path]::GetFullPath($PubCache)
if (!$RustBin) {
    $cargoCommand = Get-Command cargo.exe -ErrorAction SilentlyContinue
    if ($cargoCommand) { $RustBin = Split-Path -Parent $cargoCommand.Source }
    else { throw 'Pass -RustBin pointing to a Rust toolchain containing cargo.exe and rustc.exe.' }
}
if (!$RustfmtBin) {
    if (Test-Path -LiteralPath (Join-Path $RustBin 'rustfmt.exe')) { $RustfmtBin = $RustBin }
    else { $RustfmtBin = Join-Path $ToolsRoot 'rustfmt/rustfmt-1.98.1-x86_64-pc-windows-msvc/rustfmt-preview/bin' }
}
if (!$GoExe) { $GoExe = Join-Path $ToolsRoot 'go/bin/go.exe' }
$RustBin = [IO.Path]::GetFullPath($RustBin)
$RustfmtBin = [IO.Path]::GetFullPath($RustfmtBin)
$GoExe = [IO.Path]::GetFullPath($GoExe)
$cargoExe = Join-Path $RustBin 'cargo.exe'
$generator = Join-Path $CargoHome 'bin/flutter_rust_bridge_codegen.exe'
$dart = Join-Path $FlutterRoot 'bin/cache/dart-sdk/bin/dart.exe'
$manifest = Join-Path $SourceRoot 'Cargo.toml'
$prerequisites = @($cargoExe, $generator, $dart, $manifest, (Join-Path $RustfmtBin 'rustfmt.exe'),
    (Join-Path $CargoHome 'bin/cargo-expand.exe'), (Join-Path $LlvmRoot 'bin/libclang.dll'),
    (Join-Path $SourceRoot 'flutter/.dart_tool/package_config.json'))
if (!$FullMetadata) { $prerequisites += $GoExe }
foreach ($path in $prerequisites) {
    if (!(Test-Path -LiteralPath $path)) { throw "Missing bridge prerequisite: $path" }
}
$originalEnv = @{}
Get-ChildItem Env: | ForEach-Object { $originalEnv[$_.Name] = $_.Value }
$previousDirectory = Get-Location
try {
    $env:CARGO_HOME = [IO.Path]::GetFullPath($CargoHome)
    $env:PUB_CACHE = [IO.Path]::GetFullPath($PubCache)
    $env:FLUTTER_ROOT = [IO.Path]::GetFullPath($FlutterRoot)
    $env:LIBCLANG_PATH = Join-Path $LlvmRoot 'bin'
    $env:PATH = "$RustfmtBin;$RustBin;$CargoHome/bin;$FlutterRoot/bin;$FlutterRoot/bin/cache/dart-sdk/bin;$env:LIBCLANG_PATH;$env:PATH"
    $env:CI = 'true' # Prevent Flutter's automatic SDK version/git fetch.
    $env:RUST_LOG = 'info' # FRB 1.80.1 accepts only info/debug.
    if ((& $generator --version) -ne 'flutter_rust_bridge_codegen 1.80.1') { throw 'FRB generator must be exactly 1.80.1.' }
    if ((& (Join-Path $CargoHome 'bin/cargo-expand.exe') --version) -ne 'cargo-expand 1.0.95') { throw 'cargo-expand must be exactly 1.0.95.' }
    $env:CARGO = [IO.Path]::GetFullPath($cargoExe)
    if (!$FullMetadata) {
        $adapterDir = Join-Path $ToolsRoot 'bridge-metadata'
        New-Item -ItemType Directory -Force -Path $adapterDir | Out-Null
        $adapter = Join-Path $adapterDir 'cargo-metadata-root.exe'
        & $GoExe build -trimpath -o $adapter (Join-Path $PSScriptRoot 'bridge-metadata/main.go')
        if ($LASTEXITCODE -ne 0) { throw 'Bridge metadata adapter build failed.' }
        $env:NEXODESK_REAL_CARGO = [IO.Path]::GetFullPath($cargoExe)
        $env:CARGO = [IO.Path]::GetFullPath($adapter)
    }
    if ($CheckOnly) {
        $metadata = (& $env:CARGO metadata --format-version 1 --manifest-path $manifest) | ConvertFrom-Json
        if ($LASTEXITCODE -ne 0 -or !$metadata.resolve.root) { throw 'Root metadata check failed.' }
        $rootPackage = $metadata.packages | Where-Object { $_.id -eq $metadata.resolve.root }
        if ($rootPackage.name -ne 'rustdesk' -or $rootPackage.version -ne '1.5.3') { throw 'Expected RustDesk 1.5.3 root package.' }
        Write-Output 'Pinned bridge tools and root metadata verified; generated files were not changed.'
        return
    }
    Set-Location -LiteralPath $SourceRoot
    & $generator --rust-input './src/flutter_ffi.rs' --dart-output './flutter/lib/generated_bridge.dart' --c-output './flutter/macos/Runner/bridge_generated.h' --skip-add-mod-to-lib --no-build-runner --llvm-path $LlvmRoot
    if ($LASTEXITCODE -ne 0) { throw 'Flutter Rust bridge generation failed.' }
    Copy-Item -LiteralPath 'flutter/macos/Runner/bridge_generated.h' -Destination 'flutter/ios/Runner/bridge_generated.h' -Force
    Set-Location -LiteralPath (Join-Path $SourceRoot 'flutter')
    & $dart run build_runner build --delete-conflicting-outputs --build-filter 'lib/generated_bridge.freezed.dart'
    if ($LASTEXITCODE -ne 0) { throw 'Generated bridge freezed generation failed.' }
    & $dart analyze lib/generated_bridge.dart lib/generated_bridge.freezed.dart
    if ($LASTEXITCODE -ne 0) { throw 'Generated Dart bridge analysis failed.' }
}
finally {
    Set-Location -LiteralPath $previousDirectory.Path
    Get-ChildItem Env: | Where-Object { !$originalEnv.ContainsKey($_.Name) } | ForEach-Object { [Environment]::SetEnvironmentVariable($_.Name, $null, 'Process') }
    foreach ($entry in $originalEnv.GetEnumerator()) { [Environment]::SetEnvironmentVariable($entry.Key, $entry.Value, 'Process') }
}
