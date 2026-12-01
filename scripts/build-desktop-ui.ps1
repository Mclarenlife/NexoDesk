param(
    [string]$SourceRoot = '',
    [string]$FlutterRoot = '',
    [string]$PubCache = '',
    [switch]$AnalyzeOnly
)
$ErrorActionPreference = 'Stop'
$project = Split-Path $PSScriptRoot -Parent
if (!$SourceRoot) { $SourceRoot = Join-Path $project '.tools/rustdesk-src/rustdesk-1.5.3' }
if (!$FlutterRoot) { $FlutterRoot = Join-Path $project '.tools/flutter' }
if (!$PubCache) { $PubCache = Join-Path $project '.tools/pub-cache' }
$flutter = Join-Path $FlutterRoot 'bin/flutter.bat'
foreach ($file in @($flutter, (Join-Path $SourceRoot 'flutter/lib/generated_bridge.dart'), (Join-Path $SourceRoot 'flutter/.dart_tool/package_config.json'))) {
    if (!(Test-Path -LiteralPath $file)) { throw "Missing SDK/dependency/bridge: $file" }
}
$priorDirectory = Get-Location
$priorPubCache = $env:PUB_CACHE
$priorStorage = $env:FLUTTER_STORAGE_BASE_URL
$priorHosted = $env:PUB_HOSTED_URL
$priorParallel = $env:CMAKE_BUILD_PARALLEL_LEVEL
try {
    $env:PUB_CACHE = [IO.Path]::GetFullPath($PubCache)
    $env:FLUTTER_STORAGE_BASE_URL = 'https://storage.flutter-io.cn'
    $env:PUB_HOSTED_URL = 'https://pub.flutter-io.cn'
    $env:CMAKE_BUILD_PARALLEL_LEVEL = '4'
    Set-Location -LiteralPath (Join-Path $SourceRoot 'flutter')
    # Directory junctions work without changing Windows Developer Mode. Flutter
    # treats the existing reparse points as links during --no-pub builds.
    $pluginManifest = Get-Content '.flutter-plugins-dependencies' -Raw | ConvertFrom-Json
    foreach ($platform in @('windows','linux')) {
        $links = Join-Path (Get-Location).Path "$platform/flutter/ephemeral/.plugin_symlinks"
        New-Item -ItemType Directory -Path $links -Force | Out-Null
        foreach ($plugin in $pluginManifest.plugins.$platform) {
            if ($plugin.name -notmatch '^[a-z0-9_]+$') { throw 'Invalid plugin name.' }
            $link = Join-Path $links $plugin.name
            $target = [IO.Path]::GetFullPath($plugin.path)
            if (!(Test-Path -LiteralPath $target -PathType Container)) { throw "Missing plugin: $($plugin.name)" }
            $currentLink = Get-Item -LiteralPath $link -Force -ErrorAction SilentlyContinue
            if ($currentLink) {
                if (!($currentLink.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw "Expected a plugin link, found an ordinary directory: $link" }
                $actualTarget = [IO.Path]::GetFullPath($currentLink.Target)
                if ($actualTarget.TrimEnd('\') -ne $target.TrimEnd('\')) {
                    # Remove only this junction, never recursively traverse its target.
                    [IO.Directory]::Delete($link)
                    $currentLink = $null
                }
            }
            if (!$currentLink) { New-Item -ItemType Junction -Path $link -Target $target | Out-Null }
        }
    }
    if (!(Test-Path 'windows/flutter/generated_plugins.cmake')) {
        & $flutter --no-version-check pub get --offline
        if ($LASTEXITCODE -ne 0) { throw 'Could not generate native plugin registration files.' }
    }
    & $flutter --no-version-check analyze --no-pub --no-fatal-infos lib/nexodesk lib/desktop/pages/desktop_tab_page.dart
    if ($LASTEXITCODE -ne 0) { throw 'Resolve the desktop analysis findings before building.' }
    if (!$AnalyzeOnly) {
        & $flutter --no-version-check build windows --release --no-pub --build-name=0.2.0 --build-number=2
        if ($LASTEXITCODE -ne 0) { throw 'Native Windows UI build failed.' }
    }
}
finally {
    Set-Location -LiteralPath $priorDirectory.Path
    $env:PUB_CACHE = $priorPubCache
    $env:FLUTTER_STORAGE_BASE_URL = $priorStorage
    $env:PUB_HOSTED_URL = $priorHosted
    $env:CMAKE_BUILD_PARALLEL_LEVEL = $priorParallel
}
