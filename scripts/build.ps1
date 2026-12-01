$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path -Parent $PSScriptRoot
Set-Location -LiteralPath $projectRoot
$go = Join-Path $projectRoot '.tools\go\bin\go.exe'
if (-not (Test-Path -LiteralPath $go)) { $go = (Get-Command go -ErrorAction Stop).Source }
New-Item -ItemType Directory -Path 'dist' -Force | Out-Null
$previousOS = $env:GOOS
$previousArch = $env:GOARCH
$previousCGO = $env:CGO_ENABLED
try {
    $env:CGO_ENABLED = '0'
    foreach ($target in @('windows/amd64', 'darwin/amd64', 'darwin/arm64', 'linux/amd64')) {
        $env:GOOS, $env:GOARCH = $target.Split('/')
        $suffix = if ($env:GOOS -eq 'windows') { '.exe' } else { '' }
        $output = "dist/nexodesk-agent-$($env:GOOS)-$($env:GOARCH)$suffix"
        & $go build -trimpath -ldflags '-s -w' -o $output ./cmd/nexodesk-agent
        if ($LASTEXITCODE -ne 0) { throw "Agent build failed: $target" }
    }
    foreach ($targetOS in @('windows', 'linux')) {
        $env:GOOS = $targetOS
        $env:GOARCH = 'amd64'
        $suffix = if ($targetOS -eq 'windows') { '.exe' } else { '' }
        & $go build -trimpath -ldflags '-s -w' -o "dist/nexodesk-server-$targetOS-amd64$suffix" ./cmd/nexodesk-server
        if ($LASTEXITCODE -ne 0) { throw "Server build failed: $targetOS" }
    }
    Get-ChildItem -LiteralPath 'dist' -File | Where-Object { $_.Name -like 'nexodesk-*' } |
        ForEach-Object { '{0}  {1}' -f (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLower(), $_.Name } |
        Set-Content -LiteralPath 'dist/SHA256SUMS.txt' -Encoding utf8
} finally {
    $env:GOOS = $previousOS
    $env:GOARCH = $previousArch
    $env:CGO_ENABLED = $previousCGO
}
