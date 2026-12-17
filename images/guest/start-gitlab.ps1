# Runs exactly one GitLab job on Windows, with the line services/gitlab.sh
# made, from standard input, as start-gitlab does on Linux and macOS. The job's
# script runs on the machine in PowerShell 7, pwsh, which is GitLab's own
# choice for its shell executor on Windows.
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object Text.UTF8Encoding $false
# The service that watches the machine may end while a job runs, as a restart
# ends it. Then say prints nothing more, and the job goes on.
function say([string]$Line) { try { [Console]::Out.WriteLine($Line) } catch {} }

# A later word of the line, which a later service may add, is passed over.
$null, $token, $url = ([Console]::In.ReadLine() -split ' ')[0..2]
$runner = (Get-Command gitlab-runner).Source

$dir = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
New-Item -ItemType Directory $dir | Out-Null
[IO.File]::WriteAllText("$dir\config.toml", @"
[[runners]]
  name = "testpilot"
  url = "$url"
  token = "$token"
  executor = "shell"
  shell = "pwsh"
"@)

# The runner logs to standard error, which cmd joins to its output in order.
# The run log looks for the lines that GitHub's runner prints.
$start = New-Object Diagnostics.ProcessStartInfo $env:ComSpec
$start.Arguments = "/d /s /c `"`"$runner`" --log-format text run-single --config config.toml --runner testpilot --max-builds 1 2>&1`""
$start.WorkingDirectory = $dir
$start.UseShellExecute = $false
$start.RedirectStandardOutput = $true
$start.StandardOutputEncoding = [Text.Encoding]::UTF8
$p = [Diagnostics.Process]::Start($start)
$repoAt = 'repo_url="' + [regex]::Escape("$url/") + '(.*?)(\.git)?"'
while ($null -ne ($line = $p.StandardOutput.ReadLine())) {
  say $line
  if ($line -like '*msg="Starting runner for *') { say 'Listening for Jobs' }
  elseif ($line -like '*msg="Checking for jobs... received"*') {
    $repo = if ($line -match $repoAt) { $Matches[1] } else { '' }
    $job = if ($line -match ' job_name=("([^"]*)"|([^ ]*))') { "$($Matches[2])$($Matches[3])" } else { '' }
    say "::testpilot:: REPOSITORY=$repo"
    say "::testpilot:: JOB=$job"
    say "Running job: $job"
  }
  elseif ($line -like '*msg="Job succeeded"*') { say 'Job completed with result: Succeeded' }
  elseif ($line -like '*msg="Job failed*') { say 'Job completed with result: Failed' }
}
$p.WaitForExit()
exit $p.ExitCode
