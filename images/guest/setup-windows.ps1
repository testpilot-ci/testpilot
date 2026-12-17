# Prepares a Windows guest to be a runner image. Copy this folder into the
# guest and run it from an elevated PowerShell, giving it the Testpilot
# public key.
#
#   powershell -ExecutionPolicy Bypass -File setup-windows.ps1 -PublicKey "ssh-ed25519 AAAA..."
param([Parameter(Mandatory)][string]$PublicKey, [string]$Version)
$ErrorActionPreference = "Stop"
. "$PSScriptRoot\fetch.ps1"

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
