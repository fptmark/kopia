@echo off
rem Starts deploy-server.ps1 without the "scripts are disabled" error a standard Windows setup gives for .ps1 files.
rem Same options as the script: -Test, -DryRun, -BuildOnly, -Port N
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0deploy-server.ps1" %*
exit /b %ERRORLEVEL%
