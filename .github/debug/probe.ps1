$ssh = '-F', 'NUL', '-i', 'C:\hv\key', '-o', 'IdentitiesOnly=yes', '-o', 'StrictHostKeyChecking=no', '-o', 'UserKnownHostsFile=NUL',
       '-o', 'LogLevel=ERROR', '-o', 'ConnectTimeout=5', '-o', 'ServerAliveInterval=30', '-o', 'BatchMode=yes'
$ip = '192.168.77.10'; $user = 'runner'
"A plain"; & { $ErrorActionPreference = 'Continue'; ssh @ssh "$user@$ip" exit 0 }; "rc $LASTEXITCODE"
"B piped"; & { $ErrorActionPreference = 'Continue'; '' | ssh @ssh "$user@$ip" exit 0 }; "rc $LASTEXITCODE"
"C piped 2>null"; & { $ErrorActionPreference = 'Continue'; '' | ssh @ssh "$user@$ip" exit 0 2>$null }; "rc $LASTEXITCODE"
"D -v"; & { $ErrorActionPreference = 'Continue'; '' | ssh -v @ssh "$user@$ip" exit 0 2>&1 | Select-Object -Last 8 }; "rc $LASTEXITCODE"
