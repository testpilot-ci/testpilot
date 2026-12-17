# Adds Git for Windows to a Windows guest, which the runners of GitLab and
# Bitbucket need there. setup-gitlab.ps1 and setup-bitbucket.ps1 run it.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
. "$PSScriptRoot\fetch.ps1"

$git = 'C:\Program Files\Git\cmd\git.exe'
if (-not (Test-Path $git)) {
  $arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { '64-bit' }
  $file = gitHubAsset git-for-windows/git "^Git-[0-9.]+-$arch\.exe$"
  $exe = "$env:TEMP\git-setup.exe"
  checked $exe $file.Sum $file.Url
  $p = Start-Process $exe -ArgumentList '/VERYSILENT', '/NORESTART', '/NOCANCEL', '/SP-', '/SUPPRESSMSGBOXES' -Wait -PassThru
  Remove-Item $exe
  if ($p.ExitCode) { throw "Git for Windows did not install, and its setup ended with $($p.ExitCode)" }
}
# A job's fetch has its token in hand. Git's own credential manager would try
# to keep it, and cannot in a session over ssh, so a job's git has none.
& $git config --system --unset-all credential.helper
# Git writes files much faster with a worker for each core.
& $git config --system checkout.workers 0
if ($LASTEXITCODE) { throw "git could not be set up" }
