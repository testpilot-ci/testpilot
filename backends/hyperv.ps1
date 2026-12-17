# Runs one job in a Hyper-V virtual machine booted from a differencing disk
# on IMAGE, which is deleted afterwards. The guest is reached over SSH, like
# the other virtual machine backends.
# Settings are IMAGE, CPUS (4), MEMORY_MB (8192), which Testpilot works out
# from MEMORY, SWITCH (Default Switch), SECURE_BOOT (on), SSH_KEY, GUEST_USER
# (runner) and GUEST_CMD (start-runner).
$ErrorActionPreference = 'Stop'
$word = $args[0]
if ($word -and $word -ne 'try') { [Console]::Error.WriteLine("hyperv.ps1 has no $word"); exit 125 }
function setting($name, $default) { $v = [Environment]::GetEnvironmentVariable($name); if ($v) { $v } else { $default } }

# testpilot try passes on what the backend exits with, as the status of what
# ran in the machine. Until something runs there, a failure is the backend's
# own and it exits with 125, so that nobody takes it for a failed test.
$own = [bool]$word
$image = setting IMAGE $null
$name = $env:TESTPILOT_NAME
$key = setting SSH_KEY "$HOME\.ssh\testpilot"
$user = setting GUEST_USER runner
$guestCmd = setting GUEST_CMD start-runner
# A machine of testpilot try has a name of its own, which no pool takes for
# one of its slots.
$vm = if ($word) { "$word-$name" } else { $name }
$vhd = Join-Path $env:TEMP "$vm.vhdx"

# A slot past a smaller SIZE never starts again, so its machine would stay.
# Each machine's notes hold the mark of the backend that made it, its process
# and when that began. When Testpilot sets TESTPILOT_SWEEP, which it does for
# the first machine after a pool starts, the machines of any slot of this pool
# whose backend is gone are removed. One with no mark is left alone.
# testpilot try is killed at once on Windows when it is stopped, and leaves
# its machine, so each one removes those of earlier ones whose backend is gone.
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

try {
  if (-not $image) { throw 'set IMAGE to a .vhdx runner image' }
  if ($word) {
    sweep "^try-$pool-\d+-[^-]+$" 'an earlier testpilot try'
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

  New-VHD -Path $vhd -ParentPath $image -Differencing | Out-Null
  New-VM -Name $vm -Generation 2 -VHDPath $vhd -SwitchName (setting SWITCH 'Default Switch') -MemoryStartupBytes ([int64](setting MEMORY_MB 8192) * 1MB) | Out-Null
  Set-VM -Name $vm -ProcessorCount (setting CPUS 4) -AutomaticCheckpointsEnabled $false -Notes (mark)
  if ((setting SECURE_BOOT on) -eq 'off') { Set-VMFirmware -VMName $vm -EnableSecureBoot Off }
  Start-VM -Name $vm

  # Wait for an address and for sshd, then run one job.
  # Testpilot stops a guest that takes longer than BOOT_TIMEOUT.
  # The runner configuration goes over standard input. Your own ssh settings
  # are left out, so that nothing in them reaches a guest.
  $ssh = '-F', 'NUL', '-i', $key, '-o', 'IdentitiesOnly=yes', '-o', 'StrictHostKeyChecking=no', '-o', 'UserKnownHostsFile=NUL',
         '-o', 'LogLevel=ERROR', '-o', 'ConnectTimeout=5', '-o', 'ServerAliveInterval=30', '-o', 'BatchMode=yes'
  while ($true) {
    if ((Get-VM -Name $vm).State -eq 'Off') { throw 'the VM exited while booting' }
    $ip = (Get-VMNetworkAdapter -VMName $vm).IPAddresses | Where-Object { $_ -match '^\d+\.\d+\.\d+\.\d+$' } | Select-Object -First 1
    # Windows PowerShell stops on any line ssh prints to stderr while the
    # guest is still booting, unless told to carry on. -n keeps ssh from
    # reading standard input, which is for what runs after.
    $up = $false
    if ($ip) { & { $ErrorActionPreference = 'Continue'; ssh -n @ssh "$user@$ip" exit 0 2>$null }; $up = $LASTEXITCODE -eq 0 }
    if ($up) { break }
    Start-Sleep 1
  }

  # testpilot try runs a command in the new machine, with this standard input.
  if ($word -eq 'try') {
    $own = $false
    ssh @ssh "$user@$ip" (quoted $args[1])
    exit $LASTEXITCODE
  }
  $env:TESTPILOT_KEY | ssh @ssh "$user@$ip" $guestCmd
  exit $LASTEXITCODE
} catch {
  if (-not $own) { throw }
  [Console]::Error.WriteLine($_)
  exit 125
} finally {
  Stop-VM -Name $vm -TurnOff -Force -ErrorAction SilentlyContinue
  Remove-VM -Name $vm -Force -ErrorAction SilentlyContinue
  Remove-Item $vhd -ErrorAction SilentlyContinue
}
