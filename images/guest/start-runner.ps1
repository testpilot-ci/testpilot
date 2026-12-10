# Runs exactly one job with the runner configuration from standard input,
# and prints the details testpilot-job-hook.ps1 saves about it.
$ErrorActionPreference = 'Stop'
$key = [Console]::In.ReadLine()
$job = 'C:\testpilot\job.txt'
Remove-Item $job -ErrorAction SilentlyContinue
$env:ACTIONS_RUNNER_HOOK_JOB_STARTED = 'C:\testpilot\testpilot-job-hook.ps1'

$p = Start-Process C:\actions-runner\run.cmd -ArgumentList '--jitconfig', $key -NoNewWindow -PassThru
$null = $p.Handle  # needed to read ExitCode later
$shown = $false
while (-not $p.HasExited) {
  if (-not $shown -and (Test-Path $job)) { Get-Content $job; $shown = $true }
  Start-Sleep -Milliseconds 500
}
if (-not $shown -and (Test-Path $job)) { Get-Content $job }
exit $p.ExitCode
