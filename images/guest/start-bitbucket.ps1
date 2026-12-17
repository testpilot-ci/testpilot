# Runs exactly one Bitbucket step on Windows, with the line
# services/bitbucket.sh made, from standard input, as start-bitbucket does on
# Linux and macOS. The step runs on the machine in Windows PowerShell, as
# Bitbucket's Windows runner runs it.
$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = New-Object Text.UTF8Encoding $false
# The service that watches the machine may end while a job runs, as a restart
# ends it. Then say prints nothing more, and the step goes on.
function say([string]$Line) { try { [Console]::Out.WriteLine($Line) } catch {} }

# A runner of a whole workspace has no repository. A later word of the line,
# which a later service may add as NAME=VALUE, is passed over.
$runner, $id, $secret, $account, $repo = ([Console]::In.ReadLine() -split ' ')[0..4]
$repo = if ($repo -and $repo -notlike '*=*') { "{$repo}" } else { '' }
$dir = if ($env:RUNNER_DIR) { $env:RUNNER_DIR } else { 'C:\bitbucket-runner\bin' }
$work = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
New-Item -ItemType Directory $work | Out-Null

# Windows has no signal that halts a program, and ntdll has a call for it.
Add-Type -Namespace Testpilot -Name Halt -MemberDefinition @'
[DllImport("ntdll.dll")] public static extern int NtSuspendProcess(IntPtr process);
[DllImport("ntdll.dll")] public static extern int NtResumeProcess(IntPtr process);
'@

# A step can read the runner's environment and its command line, so the
# secret reaches java in a file of options, which java reads as it starts and
# which is deleted once java first speaks, before any step can run. Java keeps
# no file of its options and lets no tool attach to it and ask. A runner that
# is told to stop waits thirty seconds for its step, and sending what the step
# made can take longer, so it is given a week.
$options = Join-Path $work options
[IO.File]::WriteAllText($options, "`"-Dbitbucket.pipelines.runner.oauth.client.secret=$secret`"")
$start = New-Object Diagnostics.ProcessStartInfo (Get-Command java).Source
$start.Arguments = "`"@$options`" -XX:+IgnoreUnrecognizedVMOptions -XX:UseAVX=2 -XX:-UsePerfData -XX:+DisableAttachMechanism " +
  "-Dbitbucket.pipelines.runner.environment=PRODUCTION -Dbitbucket.pipelines.runner.runtime=windows-powershell " +
  "-Dbitbucket.pipelines.runner.account.uuid={$account} -Dbitbucket.pipelines.runner.repository.uuid=$repo " +
  "-Dbitbucket.pipelines.runner.uuid={$runner} -Dbitbucket.pipelines.runner.oauth.client.id=$id " +
  "`"-Dbitbucket.pipelines.runner.directory.working=$work`" -Dbitbucket.pipelines.runner.shutdown.timeout.seconds=604800 " +
  "-Dfile.encoding=UTF-8 -Dstdout.encoding=UTF-8 -jar runner.jar"
$start.WorkingDirectory = $dir
$start.UseShellExecute = $false
$start.RedirectStandardInput = $true
$start.RedirectStandardOutput = $true
$start.RedirectStandardError = $true
$start.StandardOutputEncoding = [Text.Encoding]::UTF8
$java = [Diagnostics.Process]::Start($start)
$java.StandardInput.Close()
# What it says there is shown at its end, and must not fill up meanwhile.
$errors = $java.StandardError.ReadToEndAsync()

# end stops the runner at once, and the machine with it, before a step in it
# can run a command.
function end([string]$Why) {
  try { $java.Kill() } catch {}
  Remove-Item -Force $options -ErrorAction SilentlyContinue
  say "start-bitbucket ended the runner. $Why"
  exit 1
}
function sure { if (-not $script:known) { end 'It did not say which version it is.' } }
function online { if (-not $script:ready) { say 'Listening for Jobs' }; $script:ready = $true }

$known = $asked = $ready = $step = $told = $false
# The run log looks for the lines that GitHub's runner prints.
while ($null -ne ($line = $java.StandardOutput.ReadLine())) {
  Remove-Item -Force $options -ErrorAction SilentlyContinue
  say $line
  # Bitbucket has no runner that takes one step only, so this one is stopped
  # by what it prints, in the words of version 8.0.0.
  if ($line -like '*] Runner version: *') {
    $version = $line.Substring($line.LastIndexOf(': ') + 2)
    if ($version -ne '8.0.0') { end "It is version $version, and only 8.0.0 is known to stop after one step." }
    $known = $true
    say "Current runner version: '8.0.0'"
  }
  # The runner says this before it asks, every thirty seconds, and says
  # nothing when Bitbucket agrees. So the next time, with no error since, is
  # the proof that it is online.
  elseif ($line -like '*] Updating runner state to "ONLINE".') { sure; if ($asked) { online }; $asked = $true }
  elseif ($line -like '*] An error occurred whilst updating runner state to "ONLINE".') { $asked = $false }
  elseif ($line -like '*] Executing step. StepId{*') {
    sure
    if ($step) { end 'It took a second step.' }
    online
    $step = $true
    if ($line -match 'pipelineUuid=\{(.*)\}, stepUuid=\{(.*)\}\}') {
      say "::testpilot:: RUN_ID=$($Matches[1])"
      say "::testpilot:: JOB=$($Matches[2])"
      say "Running job: $($Matches[2])"
    }
  }
  # The runner prints IDs and no names. Its clone knows the repository's.
  elseif ($line -like '*] Updating step progress to BUILDING.') {
    $config = Get-ChildItem "$work\*\build\.git\config", "$work\*\*\build\.git\config" -ErrorAction SilentlyContinue | Select-Object -First 1
    $url = if ($config) { Select-String -Path $config.FullName -Pattern '^\s*url = [a-z]*://[^/]*/(.*?)(\.git)?$' | Select-Object -First 1 }
    say "::testpilot:: REPOSITORY=$(if ($url) { $url.Matches[0].Groups[1].Value })"
  }
  # The step's own work is over. Bitbucket fails the steps that wait when no
  # runner is online, so this one is halted, which keeps it online and busy,
  # until the pool ends standard input. That is at once unless it is the
  # last one online.
  elseif ($line -like '*] Updating step progress to PARSING_TEST_RESULTS.') {
    if (-not $told) {
      [Testpilot.Halt]::NtSuspendProcess($java.Handle) | Out-Null
      say '::testpilot:: LEAVING'
      try { $null = [Console]::In.ReadToEnd() } catch {}
      [Testpilot.Halt]::NtResumeProcess($java.Handle) | Out-Null
    }
    $told = $true
  }
  elseif ($line -like '*] Completing step with result Result{status=PASSED,*') { say 'Job completed with result: Succeeded' }
  elseif ($line -like '*] Completing step with result *') { say 'Job completed with result: Failed' }
  elseif ($line -like '*] Step was completed with result: *') { say 'Job completed with result: Canceled' }
  # Windows has no signal that tells java to finish its step and go, so once
  # the step is reported the runner is ended, before it asks for another.
  # One that had nothing to do is ended too.
  elseif ($line -like '*] Setting runner state to not executing step.') {
    if ($step) { try { $java.Kill() } catch {} }
  }
}
$java.WaitForExit()
Remove-Item -Force $options -ErrorAction SilentlyContinue
$said = $errors.GetAwaiter().GetResult()
if ($said) { say $said.TrimEnd() }
exit 0
