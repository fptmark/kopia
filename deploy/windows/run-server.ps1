# What the "KopiaServer" scheduled task runs (installed next to kopia-server.exe by launch.ps1). It reads the server
# password from the credentials file, runs the server hidden, and starts it again 30 seconds after it stops.
param([int]$Port = 51515)

$dir = $PSScriptRoot
$creds = Join-Path $dir 'credentials'
$password = ((Get-Content $creds) | Where-Object { $_ -match '^password' } | Select-Object -First 1) -replace '^password:?\s*', ''

$env:KOPIA_SERVER_PASSWORD = $password
$env:KOPIA_CHECK_FOR_UPDATES = 'false'

$serverArgs = @('server', 'start', "--address=127.0.0.1:$Port", '--insecure', '--server-username=kopia', '--async-repo-connect')

while ($true) {
    # the logs hold what the server wrote since it last started
    Start-Process -FilePath (Join-Path $dir 'kopia-server.exe') -ArgumentList $serverArgs -WindowStyle Hidden -Wait `
        -RedirectStandardOutput (Join-Path $dir 'kopia-server.log') `
        -RedirectStandardError (Join-Path $dir 'kopia-server.err.log')
    Start-Sleep -Seconds 30
}
