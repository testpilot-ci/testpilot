# Prepares a Windows guest to be a runner image. Copy this folder into the
# guest and run it from an elevated PowerShell, giving it the Testpilot
# public key.
#
#   powershell -ExecutionPolicy Bypass -File setup-windows.ps1 -PublicKey "ssh-ed25519 AAAA..."
param([Parameter(Mandatory)][string]$PublicKey, [string]$Version)
$ErrorActionPreference = "Stop"
# download puts what one of its addresses has in a file, as fetch.sh does on
# Linux and macOS, by the curl that Windows has. A try ends when it cannot
# connect in 20 seconds or gets less than a kB a second for a minute, and
# the next takes the next address. Only a file whose sum the caller checks
# after, which it says with -Checked, goes on from where the last try
# stopped, as one that changed between two tries would otherwise be joined
# from both, and so a try of one that is not checked has all the time that
# is left. None may be over 2 GB. A slow one says how it goes once a
# minute, and what no other try can mend, as an address that is not there,
# ends it at once once each address has been asked. Else one that has not
# come in FETCH_MOST seconds, 900 unless set, stops with a line that says
# from where and how fast it came. [Math] is given numbers of one kind, as
# Windows PowerShell may find no one way to take two kinds.
# Schannel, which Windows' curl has, ends a try when it cannot reach the
# list of revoked certificates, and is told to go on then, as a browser does.
function download([string]$File, [string[]]$Urls, [switch]$Checked) {
  $most = 900
  if ($env:FETCH_MOST) {
    if ($env:FETCH_MOST -notmatch '^[1-9][0-9]*$') {
      throw "FETCH_MOST is $env:FETCH_MOST, and must be a whole number of seconds above 0"
    }
    $most = [int]$env:FETCH_MOST
  }
  $say = [int][Math]::Floor([double]$most / 15)
  if ($say -lt 1) { $say = 1 }
  if ($say -gt 60) { $say = 60 }
  $pause = [int][Math]::Floor([double]$most / 180)
  if ($pause -lt 1) { $pause = 1 }
  $share = [int][Math]::Floor([double]$most / $Urls.Count)
  if ($share -lt 1) { $share = 1 }
  $start = Get-Date
  $said = $start
  $was = 0
  $try = 0
  $code = 1
  $last = $null
  $err = "$File.err"
  $resume = if ($Checked) { "-C - " } else { "" }
  $none = 0
  Remove-Item $File -ErrorAction SilentlyContinue
  while (($left = $most - ((Get-Date) - $start).TotalSeconds) -gt 0) {
    if ($try) { Start-Sleep -Seconds $pause }
    $url = $Urls[$try % $Urls.Count]
    $try++
    $limit = [int][Math]::Floor([double]$most / 3)
    if (-not $Checked -or $limit -gt $left) { $limit = [int][Math]::Ceiling([double]$left) }
    # Of several addresses, none has more than its share of the time, so
    # that one that only drips leaves the next its turn.
    if ($Urls.Count -gt 1 -and $limit -gt $share) { $limit = $share }
    if (-not $Checked) { Remove-Item $File -ErrorAction SilentlyContinue }
    $had = [long](Get-Item $File -ErrorAction SilentlyContinue).Length
    # A process of .NET's has its exit once it has ended, which one from
    # Start-Process may not.
    $p = New-Object System.Diagnostics.Process
    $p.StartInfo.FileName = "curl.exe"
    $p.StartInfo.UseShellExecute = $false
    $p.StartInfo.Arguments = "--stderr `"$err`" -fsSL $resume--ssl-revoke-best-effort --connect-timeout 20 --speed-limit 1024 --speed-time 60 --max-time $limit --max-filesize 2000000000 -o `"$File`" `"$url`""
    $null = $p.Start()
    $t = 0
    while (-not $p.WaitForExit(1000)) {
      $t++
      if (($gone = ((Get-Date) - $said).TotalSeconds) -ge $say) {
        $now = [long](Get-Item $File -ErrorAction SilentlyContinue).Length
        # A try that started from nothing has less than was said before.
        if ($now -lt $was) { $was = 0 }
        Write-Host "fetching $url, $now bytes so far, at $([long](($now - $was) / $gone)) bytes a second"
        $said = Get-Date
        $was = $now
      }
      if ($t -ge $limit + 5) { try { $p.Kill() } catch {} }
    }
    $p.WaitForExit()
    $code = $p.ExitCode
    $p.Dispose()
    $last = Get-Content $err -Tail 1 -ErrorAction SilentlyContinue
    Remove-Item $err -ErrorAction SilentlyContinue
    if ($code -eq 0) { break }
    # What no other try can mend ends it now. That is an address curl cannot
    # read, a file it cannot write, one over the most, and an answer of the
    # server's other than that it is busy or failing for now. Each address is
    # asked once first, as another may have what one does not.
    if ($try -ge $Urls.Count -and ($code -in 2, 3, 23, 63)) { break }
    if ($try -ge $Urls.Count -and $code -eq 22 -and "$last" -notmatch 'error: (408|416|429|5\d\d)') { break }
    # Two tries in a row that went on from the middle and gained nothing are
    # followed by one from nothing, whatever the server said, as a server
    # that cannot go on, or has no more after a part that is whole, may
    # answer in any way. One alone keeps the part, as a host that stalled
    # for a try may go on after.
    if ([long](Get-Item $File -ErrorAction SilentlyContinue).Length -gt $had) {
      $none = 0
    } elseif ($had -gt 0) {
      $none++
      if ($none -ge 2) {
        Remove-Item $File -ErrorAction SilentlyContinue
        $none = 0
      }
    }
    if (((Get-Date) - $said).TotalSeconds -ge $say) {
      $was = [long](Get-Item $File -ErrorAction SilentlyContinue).Length
      Write-Host "fetching $url, $was bytes so far, and its last try ended with $(if ($last) { $last } else { 'no word from curl' })"
      $said = Get-Date
    }
  }
  if ($code -eq 0) { return }
  $got = [long](Get-Item $File -ErrorAction SilentlyContinue).Length
  # It says truly how long it took, in whole seconds.
  $took = [int][Math]::Floor([double]((Get-Date) - $start).TotalSeconds)
  $span = if ($took -lt 1) { "in under a second" } elseif ($took -eq 1) { "in a second" } else { "in $took seconds" }
  if ($took -lt 1) { $took = 1 }
  Remove-Item $File -ErrorAction SilentlyContinue
  $tries = if ($try -eq 1) { "one try" } else { "$try tries" }
  throw "$($Urls[0]) could not be fetched $span and $tries, as $(([uri]$url).Host) gave $got bytes of it at $([long]($got / $took)) bytes a second. The last try ended with $(if ($last) { $last } else { 'no word from curl, as it was stopped' })"
}

# GitHub stops sending jobs to old runners, so get the newest.
if (-not $Version) { $Version = (Invoke-RestMethod https://api.github.com/repos/actions/runner/releases/latest -TimeoutSec 60).tag_name.TrimStart("v") }
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "x64" }

Add-WindowsCapability -Online -Name OpenSSH.Server~~~~0.0.1.0
Set-Service sshd -StartupType Automatic
Start-Service sshd
New-NetFirewallRule -Name sshd -DisplayName "OpenSSH" -Protocol TCP -LocalPort 22 -Action Allow -ErrorAction SilentlyContinue
# Windows reads administrators' keys from here rather than from ~/.ssh.
Set-Content -Path C:\ProgramData\ssh\administrators_authorized_keys -Value $PublicKey
# A job that reaches another machine must not be able to guess its way in.
# The first line that sets something is the one that counts.
$config = "C:\ProgramData\ssh\sshd_config"
Set-Content -Path $config -Encoding ascii -Value (@("PasswordAuthentication no") + (Get-Content $config))
icacls C:\ProgramData\ssh\administrators_authorized_keys /inheritance:r /grant "Administrators:F" /grant "SYSTEM:F"

New-Item -ItemType Directory -Force C:\actions-runner, C:\testpilot | Out-Null
$zip = "$env:TEMP\runner.zip"
download $zip "https://github.com/actions/runner/releases/download/v$Version/actions-runner-win-$arch-$Version.zip"
Expand-Archive $zip C:\actions-runner -Force

Copy-Item "$PSScriptRoot\start-runner.ps1", "$PSScriptRoot\testpilot-job-hook.ps1" C:\testpilot\
Write-Host "Done. Shut the guest down and use its disk as the image."
