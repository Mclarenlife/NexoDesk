# Run real native TransferJob regressions using the same toolchain/environment
# as the production Windows build. No files are sent over the network.
$ErrorActionPreference = 'Stop'
$workspaceRoot = Split-Path -Parent $PSScriptRoot
$buildScript = Get-Content -LiteralPath (Join-Path $PSScriptRoot 'build-desktop-core.ps1') -Raw
$start = $buildScript.IndexOf('    $coreArgs = ')
$end = $buildScript.IndexOf("}`nfinally", $start)
if ($end -lt 0) { $end = $buildScript.IndexOf("}`r`nfinally", $start) }
if ($start -lt 0 -or $end -lt 0) { throw 'Native build environment changed; update the regression runner.' }
$testCommands = @'
    $testArgs = @('test','--locked','--lib','--release','--package','base','--jobs',"$Jobs",'--offline','nexo_','--','--test-threads=1')
    & $cargoExe @testArgs
    if ($LASTEXITCODE -ne 0) { throw "Native transfer regression failed (exit $LASTEXITCODE)." }
'@
$testScript = $buildScript.Substring(0,$start) + $testCommands + "`n" + $buildScript.Substring($end)
$runDirectory = Join-Path $workspaceRoot '.run'
New-Item -ItemType Directory -Path $runDirectory -Force | Out-Null
$testPath = Join-Path $runDirectory 'native-transfer-test-environment.ps1'
[IO.File]::WriteAllText($testPath, $testScript, [Text.UTF8Encoding]::new($false))
& $testPath -Jobs 4 -Offline
