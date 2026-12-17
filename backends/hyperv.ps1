# Runs one job in a Hyper-V virtual machine booted from a differencing disk
# on IMAGE, which is deleted afterwards. The guest is reached over SSH, like
# the other virtual machine backends.
# Settings are IMAGE, CPUS (4), MEMORY_MB (8192), which Testpilot works out
# from MEMORY, SWITCH (Default Switch), SECURE_BOOT (on), SSH_KEY, GUEST_USER
# (runner) and GUEST_CMD (start-runner).
$ErrorActionPreference = 'Stop'
if ($args[0]) { [Console]::Error.WriteLine("hyperv.ps1 has no $($args[0])"); exit 125 }
function setting($name, $default) { $v = [Environment]::GetEnvironmentVariable($name); if ($v) { $v } else { $default } }

$image = setting IMAGE $null
if (-not $image) { throw 'set IMAGE to a .vhdx runner image' }
$name = $env:TESTPILOT_NAME
$key = setting SSH_KEY "$HOME\.ssh\testpilot"
$user = setting GUEST_USER runner
$guestCmd = setting GUEST_CMD start-runner
$vhd = Join-Path $env:TEMP "$name.vhdx"

# A runner stopped by force leaves its machine behind. Remove any that an
# earlier run of this slot left, by the name it shares with this one. The
# name must end right after the next word, or it is some other pool's.
$slot = '^' + [regex]::Escape(($name -replace '-[^-]+$', '-')) + '[^-]+$'
Get-VM | Where-Object { $_.Name -match $slot } | ForEach-Object {
  Stop-VM $_ -TurnOff -Force; Remove-VM $_ -Force
  Remove-Item (Join-Path $env:TEMP "$($_.Name).vhdx") -ErrorAction SilentlyContinue
}

# A slot past a smaller SIZE never starts again, so its machine would stay.
# Each machine's notes hold the mark of the backend that made it, its process
# and when that began. When Testpilot sets TESTPILOT_SWEEP, which it does for
# the first machine after a pool starts, the machines of any slot of this pool
# whose backend is gone are removed. One with no mark is left alone.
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
    [Console]::Out.WriteLine("removed the machine $($_.Name), which $who left behind")
  }
}
$pool = [regex]::Escape(($name -replace '-\d+-[^-]+$', ''))
if ($env:TESTPILOT_SWEEP) { sweep "^$pool-\d+-[^-]+$" 'an earlier run of this pool' }

try {
  New-VHD -Path $vhd -ParentPath $image -Differencing | Out-Null
  New-VM -Name $name -Generation 2 -VHDPath $vhd -SwitchName (setting SWITCH 'Default Switch') -MemoryStartupBytes ([int64](setting MEMORY_MB 8192) * 1MB) | Out-Null
  Set-VM -Name $name -ProcessorCount (setting CPUS 4) -AutomaticCheckpointsEnabled $false -Notes (mark)
  if ((setting SECURE_BOOT on) -eq 'off') { Set-VMFirmware -VMName $name -EnableSecureBoot Off }
  Start-VM -Name $name

  # Wait for an address and for sshd, then run one job.
  # Testpilot stops a guest that takes longer than BOOT_TIMEOUT.
  # The runner configuration goes over standard input. Your own ssh settings
  # are left out, so that nothing in them reaches a guest.
  $ssh = '-F', 'NUL', '-i', $key, '-o', 'IdentitiesOnly=yes', '-o', 'StrictHostKeyChecking=no', '-o', 'UserKnownHostsFile=NUL',
         '-o', 'LogLevel=ERROR', '-o', 'ConnectTimeout=5', '-o', 'ServerAliveInterval=30', '-o', 'BatchMode=yes'
  while ($true) {
    if ((Get-VM -Name $name).State -eq 'Off') { throw 'the VM exited while booting' }
    $ip = (Get-VMNetworkAdapter -VMName $name).IPAddresses | Where-Object { $_ -match '^\d+\.\d+\.\d+\.\d+$' } | Select-Object -First 1
    # Windows PowerShell stops on any line ssh prints to stderr while the
    # guest is still booting, unless told to carry on.
    $up = $false
    if ($ip) { & { $ErrorActionPreference = 'Continue'; ssh @ssh "$user@$ip" exit 0 2>$null }; $up = $LASTEXITCODE -eq 0 }
    if ($up) { break }
    Start-Sleep 1
  }
  $env:TESTPILOT_KEY | ssh @ssh "$user@$ip" $guestCmd
  exit $LASTEXITCODE
} finally {
  Stop-VM -Name $name -TurnOff -Force -ErrorAction SilentlyContinue
  Remove-VM -Name $name -Force -ErrorAction SilentlyContinue
  Remove-Item $vhd -ErrorAction SilentlyContinue
}
