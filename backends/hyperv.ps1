# Runs one job in a Hyper-V virtual machine booted from a differencing disk
# on IMAGE, which is deleted afterwards. The guest is reached over SSH, like
# the other virtual machine backends.
# Settings are IMAGE, CPUS (4), MEMORY_MB (8192), which Testpilot works out
# from MEMORY, SWITCH (Default Switch), SECURE_BOOT (on), SSH_KEY, GUEST_USER
# (runner), GUEST_CMD (start-runner), KEEP_FAILED, how many machines with
# failed jobs to keep, and ALLOW_LOCAL, addresses on the local network that
# jobs may reach.
$ErrorActionPreference = 'Stop'
$word = $args[0]
if ($word -and $word -notin 'try', 'open') { [Console]::Error.WriteLine("hyperv.ps1 has no $word"); exit 125 }
function setting($name, $default) { $v = [Environment]::GetEnvironmentVariable($name); if ($v) { $v } else { $default } }

# testpilot try and open pass on what the backend exits with, as the status of what
# ran in the machine. Until something runs there, a failure is the backend's
# own and it exits with 125, so that nobody takes it for a failed test.
$own = [bool]$word
$image = setting IMAGE $null
$name = $env:TESTPILOT_NAME
$key = setting SSH_KEY "$HOME\.ssh\testpilot"
$user = setting GUEST_USER runner
$guestCmd = setting GUEST_CMD start-runner
# A machine of testpilot try or open has a name of its own, which no pool
# takes for one of its slots. One kept machine can be open more than once.
$vm = switch ($word) {
  try { "try-$name" }
  open { "open-$([guid]::NewGuid().ToString('N').Substring(0, 6))-$name" }
  default { $name }
}
$vhd = Join-Path $env:TEMP "$vm.vhdx"
# The disks of failed jobs are kept in LOG_DIR, with a file that has the time
# of the IMAGE they grew from.
$logs = setting LOG_DIR logs
$keep = if ($logs -eq 'off') { 0 } else { [int](setting KEEP_FAILED 0) }
$kept = Join-Path (Join-Path ([IO.Path]::Combine((Get-Location).Path, $logs)) kept) $env:POOL

# A slot past a smaller SIZE never starts again, so its machine would stay.
# Each machine's notes hold the mark of the backend that made it, its process
# and when that began. When Testpilot sets TESTPILOT_SWEEP, which it does for
# the first machine after a pool starts, the machines of any slot of this pool
# whose backend is gone are removed. One with no mark is left alone.
# testpilot try and open are killed at once on Windows when they are stopped,
# and leave their machine, so each removes those of earlier ones whose backend
# is gone.
function mark { "testpilot $PID $((Get-Process -Id $PID).StartTime.ToUniversalTime().Ticks)" }
function left($mark) {
  if ($mark -notmatch '^testpilot (\d+) (\d+)$') { return $false }
  $id, $began = [int]$Matches[1], [int64]$Matches[2]
  $p = Get-Process -Id $id -ErrorAction SilentlyContinue
  if (-not $p) { return $true }
  # A process of another user may not show when it began. Some systems give
  # the time a little differently each time it is read, and no other process
  # can have the number within a second.
  try { $t = $p.StartTime.ToUniversalTime().Ticks } catch { return $false }
  [Math]::Abs($t - $began) -ge 10000000
}
function sweep($pattern, $who) {
  Get-VM | Where-Object { $_.Name -match $pattern -and (left $_.Notes) } | ForEach-Object {
    Stop-VM $_ -TurnOff -Force; Remove-VM $_ -Force
    Remove-Item (Join-Path $env:TEMP "$($_.Name).vhdx") -ErrorAction SilentlyContinue
    [Console]::Error.WriteLine("removed the machine $($_.Name), which $who left behind")
  }
}
$pool = [regex]::Escape(($name -replace '-\d+-[^-]+$', ''))

# Windows PowerShell passes the quotes inside an argument on as they are, and
# ssh would drop them, so they are escaped as programs on Windows read them.
function quoted($s) {
  if ($PSVersionTable.PSVersion.Major -ge 6) { return $s }
  $s = $s -replace '(\\*)"', '$1$1\"'
  if ($s -match '\s') { $s = $s -replace '(\\+)$', '$1$1' }
  $s
}

# A job is untried code, so each machine gets rules of its own in Hyper-V,
# which go with it, that keep it to the internet. It may ask any server for
# DNS and get an address by DHCP, but reaches no other address on the local
# network, link-local ones such as a cloud's metadata at 169.254.169.254, this
# host, or another machine. Only this host may reach its sshd. ALLOW_LOCAL
# names addresses or networks it may reach after all, such as a git service.
# The rules that weigh more come first, no two of them alike, and what none
# of them matches passes.
function fence($vm) {
  $w = 1000
  $private = '10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '100.64.0.0/10', '169.254.0.0/16', 'fc00::/7', 'fe80::/10'
  $hostIPs = @(Get-NetIPAddress | ForEach-Object { $_.IPAddress -replace '%.*$', '' } | Where-Object { $_ -notmatch '^(127\.|::1$)' })
  foreach ($a in $hostIPs) {
    Add-VMNetworkAdapterExtendedAcl -VMName $vm -Action Allow -Direction Inbound -RemoteIPAddress $a -LocalPort 22 -Protocol TCP -Weight ($w--) -Stateful $true -IdleSessionTimeout 3600
  }
  foreach ($protocol in 'TCP', 'UDP') {
    Add-VMNetworkAdapterExtendedAcl -VMName $vm -Action Allow -Direction Outbound -RemotePort 53 -Protocol $protocol -Weight ($w--) -Stateful $true -IdleSessionTimeout 3600
  }
  Add-VMNetworkAdapterExtendedAcl -VMName $vm -Action Allow -Direction Outbound -RemotePort 67 -Protocol UDP -Weight ($w--)
  Add-VMNetworkAdapterExtendedAcl -VMName $vm -Action Allow -Direction Inbound -LocalPort 68 -Protocol UDP -Weight ($w--)
  # A rule that lets the answers back in is for TCP or UDP alone.
  foreach ($a in (setting ALLOW_LOCAL '') -split '[,\s]+' | Where-Object { $_ }) {
    foreach ($protocol in 'TCP', 'UDP') {
      Add-VMNetworkAdapterExtendedAcl -VMName $vm -Action Allow -Direction Outbound -RemoteIPAddress $a -Protocol $protocol -Weight ($w--) -Stateful $true -IdleSessionTimeout 3600
    }
  }
  foreach ($a in $private + $hostIPs) {
    foreach ($direction in 'Inbound', 'Outbound') {
      Add-VMNetworkAdapterExtendedAcl -VMName $vm -Action Deny -Direction $direction -RemoteIPAddress $a -Weight ($w--)
    }
  }
}

# A program on Windows gets its words on one line, each in quotes where it
# holds a space or a quote.
function argument($s) {
  if ($s -and $s -notmatch '[\s"]') { return $s }
  '"' + ($s -replace '(\\*)"', '$1$1\"' -replace '(\\+)$', '$1$1') + '"'
}

try {
  if (-not $image) { throw 'set IMAGE to a .vhdx runner image' }
  if ($word) {
    sweep "^(try|open-\w+)-$pool-\d+-[^-]+$" 'an earlier testpilot try or open'
  } else {
    # A runner stopped by force leaves its machine behind. Remove any that an
    # earlier run of this slot left, by the name it shares with this one. The
    # name must end right after the next word, or it is some other pool's.
    $slot = '^' + [regex]::Escape(($name -replace '-[^-]+$', '-')) + '[^-]+$'
    Get-VM | Where-Object { $_.Name -match $slot } | ForEach-Object {
      Stop-VM $_ -TurnOff -Force; Remove-VM $_ -Force
      Remove-Item (Join-Path $env:TEMP "$($_.Name).vhdx") -ErrorAction SilentlyContinue
    }
    if ($env:TESTPILOT_SWEEP) { sweep "^$pool-\d+-[^-]+$" 'an earlier run of this pool' }
  }

  # testpilot open wants a shell in a copy of a machine that was kept.
  $parent = $image
  if ($word -eq 'open') {
    $parent = Join-Path $kept "$name.vhdx"
    if (-not (Test-Path $parent)) { throw 'that machine is no longer kept' }
    if ((Get-Item $image).LastWriteTimeUtc -gt (Get-Item (Join-Path $kept "$name.base")).LastWriteTimeUtc) { throw 'IMAGE has been rebuilt since, so that machine is lost' }
  }
  New-VHD -Path $vhd -ParentPath $parent -Differencing | Out-Null
  New-VM -Name $vm -Generation 2 -VHDPath $vhd -SwitchName (setting SWITCH 'Default Switch') -MemoryStartupBytes ([int64](setting MEMORY_MB 8192) * 1MB) | Out-Null
  Set-VM -Name $vm -ProcessorCount (setting CPUS 4) -AutomaticCheckpointsEnabled $false -Notes (mark)
  if ((setting SECURE_BOOT on) -eq 'off') { Set-VMFirmware -VMName $vm -EnableSecureBoot Off }
  fence $vm
  Start-VM -Name $vm

  # Wait for an address and for sshd, then run one job.
  # Testpilot stops a guest that takes longer than BOOT_TIMEOUT.
  # The runner configuration goes over standard input. Your own ssh settings
  # are left out, so that nothing in them reaches a guest.
  # Windows' own ssh takes NUL for no file. Another first on the PATH, such
  # as Git's in Git Bash, does not, so it is used only where there is none.
  $sshExe = 'ssh'
  if ($env:SystemRoot -and (Test-Path "$env:SystemRoot\System32\OpenSSH\ssh.exe")) { $sshExe = "$env:SystemRoot\System32\OpenSSH\ssh.exe" }
  $ssh = '-F', 'NUL', '-i', $key, '-o', 'IdentitiesOnly=yes', '-o', 'StrictHostKeyChecking=no', '-o', 'UserKnownHostsFile=NUL',
         '-o', 'LogLevel=ERROR', '-o', 'ConnectTimeout=5', '-o', 'ServerAliveInterval=30', '-o', 'BatchMode=yes'
  while ($true) {
    if ((Get-VM -Name $vm).State -eq 'Off') { throw 'the VM exited while booting' }
    $ip = (Get-VMNetworkAdapter -VMName $vm).IPAddresses | Where-Object { $_ -match '^\d+\.\d+\.\d+\.\d+$' } | Select-Object -First 1
    # Windows PowerShell stops on any line ssh prints to stderr while the
    # guest is still booting, unless told to carry on. It is given
    # standard input of its own, which keeps it from reading the backend's,
    # as that is for what runs after.
    $up = $false
    if ($ip) { & { $ErrorActionPreference = 'Continue'; '' | & $sshExe @ssh "$user@$ip" exit 0 2>$null }; $up = $LASTEXITCODE -eq 0 }
    if ($up) { break }
    Start-Sleep 1
  }

  # testpilot try runs a command in the new machine, with this standard input.
  if ($word -eq 'try') {
    $own = $false
    & $sshExe @ssh "$user@$ip" (quoted $args[1])
    exit $LASTEXITCODE
  }
  if ($word -eq 'open') {
    & $sshExe -t @ssh "$user@$ip"
    if ($LASTEXITCODE -eq 255) { throw 'the shell did not start' } # which is when ssh itself fails
    exit 0
  }
  if ($keep -le 0) {
    $env:TESTPILOT_KEY | & $sshExe @ssh "$user@$ip" $guestCmd
    exit $LASTEXITCODE
  }

  # To know whether the job failed, the backend reads what it prints. It
  # takes it in pieces, as a job could print a line that fills the memory,
  # and passes it on as it came.
  $p = New-Object Diagnostics.Process
  $p.StartInfo.FileName = $sshExe
  $p.StartInfo.Arguments = (@($ssh) + "$user@$ip" + $guestCmd | ForEach-Object { argument $_ }) -join ' '
  $p.StartInfo.UseShellExecute = $false
  $p.StartInfo.RedirectStandardInput = $true
  $p.StartInfo.RedirectStandardOutput = $true
  [void]$p.Start()
  # A guest command that has ended takes no input, which is no fault here.
  try { $p.StandardInput.Write($env:TESTPILOT_KEY + [Environment]::NewLine); $p.StandardInput.Close() } catch { }
  $from, $to = $p.StandardOutput.BaseStream, [Console]::OpenStandardOutput()
  $piece, $last, $failed = (New-Object byte[] 4096), '', $false
  while (($n = $from.Read($piece, 0, $piece.Length)) -gt 0) {
    $to.Write($piece, 0, $n)
    $to.Flush()
    # The words may be split between two pieces.
    $text = $last + [Text.Encoding]::ASCII.GetString($piece, 0, $n)
    if ($text.Contains('completed with result: Failed')) { $failed = $true }
    $last = $text.Substring([Math]::Max(0, $text.Length - 32))
  }
  $p.WaitForExit()
  $code = $p.ExitCode
  # The job failed. Keep its disk, and drop the oldest.
  if ($failed) {
    # Windows has no sync.
    & { $ErrorActionPreference = 'Continue'; '' | & $sshExe @ssh "$user@$ip" sync 2>$null }
    Stop-VM -Name $vm -TurnOff -Force
    Remove-VM -Name $vm -Force
    New-Item -ItemType Directory -Force $kept | Out-Null
    Move-Item $vhd (Join-Path $kept "$name.vhdx")
    (New-Item -ItemType File -Force (Join-Path $kept "$name.base")).LastWriteTimeUtc = (Get-Item $image).LastWriteTimeUtc
    [Console]::Out.WriteLine('::testpilot:: KEPT=yes')
    Get-ChildItem (Join-Path $kept '*.vhdx') | Sort-Object LastWriteTimeUtc -Descending | Select-Object -Skip $keep | ForEach-Object {
      Remove-Item $_.FullName, ($_.FullName -replace '\.vhdx$', '.base') -ErrorAction SilentlyContinue
    }
  }
  exit $code
} catch {
  if (-not $own) { throw }
  [Console]::Error.WriteLine($_)
  exit 125
} finally {
  Stop-VM -Name $vm -TurnOff -Force -ErrorAction SilentlyContinue
  Remove-VM -Name $vm -Force -ErrorAction SilentlyContinue
  Remove-Item $vhd -ErrorAction SilentlyContinue
}
