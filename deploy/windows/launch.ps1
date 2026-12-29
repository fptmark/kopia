# Windows launch config, dot-sourced by deploy\deploy-server.ps1 (uses its $DeployDir, $Bin, $Port, $Url, $DryRun,
# Write-Step and Invoke-Do).
#
# Installs the built server into %LOCALAPPDATA%\KopiaServer, registers a scheduled task that starts it when you sign
# in (and starts it again 30 seconds after it stops, as the macOS LaunchAgent does), starts it now, and waits until
# it serves the UI. No administrator rights are needed: the task runs as you, while you are signed in.
#
# What lives in %LOCALAPPDATA%\KopiaServer:
#   kopia-server.exe     the built server
#   run-server.ps1       what the task runs (copied from deploy\windows\run-server.ps1)
#   credentials          the server login: username, a random password, the URL. Readable by you only.
#   kopia-server.log     what the server wrote since it last started (kopia-server.err.log holds its messages)

$LaunchAppDir = Join-Path $env:LOCALAPPDATA 'KopiaServer'
$LaunchTask = 'KopiaServer'

# The port the installed service listens on (read from its scheduled task), or 0 if there is none.
function Get-LaunchDefaultPort {
    $task = Get-ScheduledTask -TaskName $LaunchTask -ErrorAction SilentlyContinue
    if ($task -and $task.Actions[0].Arguments -match '-Port\s+(\d+)') { return [int]$Matches[1] }
    return 0
}

function Invoke-LaunchServer {
    $creds = Join-Path $LaunchAppDir 'credentials'
    $exe = Join-Path $LaunchAppDir 'kopia-server.exe'
    $runner = Join-Path $LaunchAppDir 'run-server.ps1'
    $firstRun = $false

    # First run: the login. Never touches one that exists.
    if (-not (Test-Path $creds)) {
        $firstRun = $true
        Write-Step "Create the server login (random password) in $creds"
        Invoke-Do "write $creds" {
            New-Item -ItemType Directory -Force $LaunchAppDir | Out-Null
            $bytes = New-Object byte[] 12
            $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
            $rng.GetBytes($bytes)
            $rng.Dispose()
            $password = ($bytes | ForEach-Object { $_.ToString('x2') }) -join ''
            Set-Content -Path $creds -Value @('username: kopia', "password: $password", "url: $Url") -Encoding ASCII
            & icacls $creds /inheritance:r /grant:r "$($env:USERNAME):(R,W)" | Out-Null
        }
    }

    Write-Step 'Stop the running server'
    Invoke-Do 'stop the scheduled task and any kopia-server process' {
        try { Stop-ScheduledTask -TaskName $LaunchTask -ErrorAction Stop } catch { }
        Get-Process -Name 'kopia-server' -ErrorAction SilentlyContinue | Stop-Process -Force
        Start-Sleep -Seconds 2
    }

    Write-Step "Install into $LaunchAppDir"
    Invoke-Do "copy the server and run-server.ps1 into $LaunchAppDir" {
        New-Item -ItemType Directory -Force $LaunchAppDir | Out-Null
        Copy-Item $Bin $exe -Force
        Copy-Item (Join-Path $DeployDir 'windows\run-server.ps1') $runner -Force
    }

    Write-Step "Register the scheduled task $LaunchTask (starts at sign-in)"
    Invoke-Do "register $LaunchTask, port $Port" {
        $me = "$($env:USERDOMAIN)\$($env:USERNAME)"
        $action = New-ScheduledTaskAction -Execute 'powershell.exe' `
            -Argument "-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$runner`" -Port $Port"
        $trigger = New-ScheduledTaskTrigger -AtLogOn -User $me
        $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable `
            -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew
        $principal = New-ScheduledTaskPrincipal -UserId $me -LogonType Interactive -RunLevel Limited
        Register-ScheduledTask -TaskName $LaunchTask -Action $action -Trigger $trigger -Settings $settings `
            -Principal $principal -Description 'Kopia server (custom build)' -Force | Out-Null
    }

    Write-Step 'Start'
    Invoke-Do "start $LaunchTask" { Start-ScheduledTask -TaskName $LaunchTask }

    Write-Step 'Wait for the UI'
    if ($DryRun) {
        Write-Host "   [dry-run] poll $Url/ until it serves a bundle"
        return
    }
    $password = ((Get-Content $creds) | Where-Object { $_ -match '^password' } | Select-Object -First 1) -replace '^password:?\s*', ''
    $auth = 'Basic ' + [Convert]::ToBase64String([Text.Encoding]::ASCII.GetBytes("kopia:$password"))
    for ($i = 0; $i -lt 60; $i++) {
        try {
            $page = Invoke-WebRequest -Uri "$Url/" -Headers @{ Authorization = $auth } -UseBasicParsing -TimeoutSec 3
            if ($page.Content -match 'index-[A-Za-z0-9_-]*\.js') {
                Write-Host "serving: $($Matches[0])"
                if ($firstRun) {
                    Write-Host "First run: sign in as user kopia with the password in $creds, then create or connect a repository."
                }
                return
            }
        } catch { }
        Start-Sleep -Seconds 3
    }
    throw "The server did not come up; see $LaunchAppDir\kopia-server.err.log."
}
