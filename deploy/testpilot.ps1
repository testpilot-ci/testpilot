# Runs one pool on Windows, with the settings from github.env and the pool's
# own file. Task Scheduler starts one copy per pool at boot.
#
#   powershell -ExecutionPolicy Bypass -File C:\testpilot\testpilot.ps1 windows-hyperv
param([Parameter(Mandatory)][string]$Pool)
$ErrorActionPreference = 'Stop'
$dir = 'C:\testpilot'

foreach ($file in "$dir\github.env", "$dir\pools\$Pool.env") {
  foreach ($line in Get-Content $file) {
    if ($line -match '^\s*([A-Za-z_][A-Za-z0-9_]*)=(.*)$') {
      [Environment]::SetEnvironmentVariable($Matches[1], $Matches[2].Trim().Trim('"'))
    }
  }
}
Set-Location $dir
& "$dir\testpilot.exe" run
exit $LASTEXITCODE
