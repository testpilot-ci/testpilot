# Adds Bitbucket's runner to a Windows guest, with the Java 25 and Git it
# needs. Run it after setup-windows.ps1, from an elevated PowerShell.
#
#   powershell -ExecutionPolicy Bypass -File setup-bitbucket.ps1
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
. "$PSScriptRoot\fetch.ps1"
& "$PSScriptRoot\setup-git.ps1"

# start-bitbucket.ps1 stops the runner by what this version prints, and ends
# any other. Atlassian publishes no checksum, so this is the one of the file
# that setup-bitbucket.sh pins.
$version = '8.0.0'
$tar = "$env:TEMP\runner.tar.gz"
checked $tar f50f7a0af1fb397818928a926d0da8408b198b2e03f99a2376e2e7c296d589de "https://runners.bitbucket.org/downloads/runner-$version.tar.gz"
New-Item -ItemType Directory -Force C:\bitbucket-runner | Out-Null
tar -xzf $tar -C C:\bitbucket-runner
if ($LASTEXITCODE) { throw "Bitbucket's runner could not be unpacked" }
Remove-Item $tar

# Java 25 from Adoptium, with the sum it publishes for each file.
$arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'aarch64' } else { 'x64' }
$jre = (Invoke-RestMethod "https://api.adoptium.net/v3/assets/latest/25/hotspot?os=windows&architecture=$arch&image_type=jre&vendor=eclipse" -UseBasicParsing -TimeoutSec 60)[0].binary.package
$zip = "$env:TEMP\java.zip"
checked $zip $jre.checksum $jre.link
Remove-Item -Recurse -Force C:\java -ErrorAction SilentlyContinue
Expand-Archive $zip C:\java
Remove-Item $zip
$bin = (Get-ChildItem C:\java -Directory | Select-Object -First 1).FullName + '\bin'
$path = [Environment]::GetEnvironmentVariable('Path', 'Machine')
[Environment]::SetEnvironmentVariable('Path', "$path;$bin", 'Machine')

# Bitbucket's runner writes each step as a script and has PowerShell run it.
Set-ExecutionPolicy RemoteSigned -Scope LocalMachine -Force
New-Item -ItemType Directory -Force C:\testpilot | Out-Null
Copy-Item "$PSScriptRoot\start-bitbucket.ps1" C:\testpilot\
Write-Host "Done. Shut the guest down and use its disk as the image."
