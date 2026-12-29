<#
.SYNOPSIS
Builds the custom Kopia server (UI + Go) on Windows and installs it to start when you sign in.

.DESCRIPTION
The Windows counterpart of deploy-server.sh. Start it with deploy\deploy-server.cmd (a standard Windows setup
refuses to run .ps1 files directly).

  deploy\deploy-server.cmd              build, then install and restart the service
  deploy\deploy-server.cmd -Test        run the UI and Go tests first, stop if they fail
  deploy\deploy-server.cmd -DryRun      print what would happen
  deploy\deploy-server.cmd -BuildOnly   build build\kopia-custom.exe, install and restart nothing
  deploy\deploy-server.cmd -Port N      serve the UI on port N (KOPIA_PORT works too); default is the port the
                                        installed service already uses, else 51515

It checks that Git, Go and Node.js are installed and new enough. If not, it says so and offers to install them with
winget (which a current Windows has), or tells you where to download them. It stops before changing anything if
another program already uses the port. The launch part is in deploy\windows\launch.ps1.
#>
[CmdletBinding()]
param(
    [switch]$Test,
    [switch]$DryRun,
    [switch]$BuildOnly,
    [int]$Port = 0
)

$ErrorActionPreference = 'Stop'

$DeployDir = $PSScriptRoot
if ($env:KOPIA_HOME) { $Src = $env:KOPIA_HOME } else { $Src = Split-Path -Parent $DeployDir }
$Bin = Join-Path $Src 'build\kopia-custom.exe'
if ($Port -eq 0 -and $env:KOPIA_PORT) { $Port = [int]$env:KOPIA_PORT }

function Write-Step([string]$Text) { Write-Host "==> $Text" }

# Runs the block, or only says what it would do with -DryRun.
function Invoke-Do([string]$What, [scriptblock]$Block) {
    if ($DryRun) { Write-Host "   [dry-run] $What" } else { & $Block }
}

# Runs a program and stops with a message if it fails (PowerShell does not do that by itself for programs).
function Invoke-Native([string]$What, [scriptblock]$Block) {
    & $Block
    if ($LASTEXITCODE -ne 0) { throw "$What failed (exit code $LASTEXITCODE)." }
}

. (Join-Path $DeployDir 'windows\launch.ps1')

# --- prerequisites: sources, Git, Go and Node ---
$GoMod = Join-Path $Src 'server\go.mod'
if (-not (Test-Path $GoMod) -or -not (Test-Path (Join-Path $Src 'gui\package.json'))) {
    Write-Host "error: server\ or gui\ is empty. Fetch them first: git -C `"$Src`" submodule update --init" -ForegroundColor Red
    exit 1
}
$GoNeed = (Select-String -Path $GoMod -Pattern '^go\s+(\S+)' | Select-Object -First 1).Matches[0].Groups[1].Value
$NodeMin = 20

function Test-AtLeast([string]$Have, [string]$Need) {
    try { return ([version]$Have) -ge ([version]$Need) } catch { return $false }
}

# What is missing or too old: a list of @{ Why; Id (the winget package); Url }.
function Get-Problems {
    $found = @()
    if (-not (Get-Command git -ErrorAction SilentlyContinue)) {
        $found += @{ Why = 'Git is not installed.'; Id = 'Git.Git'; Url = 'https://git-scm.com/download/win' }
    }
    if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
        $found += @{ Why = "Go is not installed (need $GoNeed or newer)."; Id = 'GoLang.Go'; Url = 'https://go.dev/dl/' }
    } else {
        $have = ((& go env GOVERSION) -replace '^go', '').Trim().Split(' ')[0]
        if (-not (Test-AtLeast $have '1.21')) {
            $found += @{ Why = "Go $have is too old (need $GoNeed or newer; 1.21+ can fetch the exact version itself)."; Id = 'GoLang.Go'; Url = 'https://go.dev/dl/' }
        } elseif (-not (Test-AtLeast $have $GoNeed)) {
            Write-Host "note: Go $have is older than $GoNeed; go will download the newer toolchain on its own."
        }
    }
    if (-not (Get-Command node -ErrorAction SilentlyContinue) -or -not (Get-Command npm -ErrorAction SilentlyContinue)) {
        $found += @{ Why = "Node.js with npm is not installed (need $NodeMin or newer)."; Id = 'OpenJS.NodeJS.LTS'; Url = 'https://nodejs.org/' }
    } else {
        $have = ((& node -v) -replace '^v', '').Trim()
        if ([int]($have.Split('.')[0]) -lt $NodeMin) {
            $found += @{ Why = "Node.js $have is too old (need $NodeMin or newer)."; Id = 'OpenJS.NodeJS.LTS'; Url = 'https://nodejs.org/' }
        }
    }
    return $found
}

# A program that was just installed is on the PATH of new windows only; take the new PATH into this one.
function Update-SessionPath {
    $env:Path = [Environment]::GetEnvironmentVariable('Path', 'Machine') + ';' + [Environment]::GetEnvironmentVariable('Path', 'User')
}

$problems = @(Get-Problems)
if ($problems.Count -gt 0) {
    Write-Host ''
    foreach ($p in $problems) { Write-Host $p.Why -ForegroundColor Yellow }
    Write-Host ''
    $winget = Get-Command winget -ErrorAction SilentlyContinue
    if ($winget) {
        Write-Host 'To install what is missing (Windows may ask for permission):'
        foreach ($p in $problems) { Write-Host "  winget install --id $($p.Id) -e" }
    } else {
        Write-Host 'To install what is missing, download it from:'
        foreach ($p in $problems) { Write-Host "  $($p.Url)" }
    }
    $interactive = [Environment]::UserInteractive -and -not [Console]::IsInputRedirected
    if ($winget -and $interactive -and -not $DryRun) {
        Write-Host ''
        $answer = Read-Host 'Install them now? [y/N]'
        if ($answer -match '^(y|yes)$') {
            foreach ($p in $problems) {
                Write-Host "Installing $($p.Id) ..."
                & winget install --id $p.Id -e --accept-package-agreements --accept-source-agreements
                if ($LASTEXITCODE -ne 0) { throw "winget could not install $($p.Id) (exit code $LASTEXITCODE)." }
            }
            Update-SessionPath
            $problems = @(Get-Problems)
        }
    }
    if ($problems.Count -gt 0) {
        Write-Host ''
        Write-Host 'Install what is missing, open a new PowerShell or Command Prompt window (so the PATH is updated) and run this again.'
        exit 1
    }
    Write-Host 'Everything needed is installed.'
}

# --- the port ---
if ($Port -eq 0) { $Port = Get-LaunchDefaultPort }   # the port the installed service already uses
if ($Port -eq 0) { $Port = 51515 }
$Url = "http://127.0.0.1:$Port"

# Is a program other than a Kopia server already listening on the port?
if (-not $BuildOnly) {
    $listener = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($listener) {
        $owner = Get-Process -Id $listener.OwningProcess -ErrorAction SilentlyContinue
        if (-not $owner -or $owner.ProcessName -notlike 'kopia*') {
            $name = if ($owner) { $owner.ProcessName } else { 'unknown' }
            Write-Host "warning: port $Port is already in use by pid $($listener.OwningProcess) ($name)." -ForegroundColor Yellow
            Write-Host 'Nothing was changed. Run this again with -Port <free port>.'
            exit 1
        }
    }
    Write-Host "The UI will be at $Url"
}

if ($Test) {
    Write-Step 'UI tests'
    Invoke-Do 'npx vitest run (in gui)' {
        Push-Location (Join-Path $Src 'gui')
        try {
            if (-not (Test-Path node_modules)) { Invoke-Native 'npm ci' { npm ci } }
            Invoke-Native 'the UI tests' { npx vitest run }
        } finally { Pop-Location }
    }
    Write-Step 'Go server tests'
    Invoke-Do 'go test -tags testing ./internal/server/ (in server)' {
        $env:GOWORK = Join-Path $Src 'local.work'
        Push-Location (Join-Path $Src 'server')
        try { Invoke-Native 'the Go tests' { go test -tags testing ./internal/server/ -count=1 } } finally { Pop-Location }
    }
}

Write-Step 'Build UI'
Invoke-Do 'npm ci (if needed) and npm run build in gui, then copy gui\build to gui-build\build' {
    Push-Location (Join-Path $Src 'gui')
    try {
        if (-not (Test-Path node_modules)) { Invoke-Native 'npm ci' { npm ci } }
        Invoke-Native 'npm run build' { npm run build }
    } finally { Pop-Location }
    $dest = Join-Path $Src 'gui-build\build'
    if (Test-Path $dest) { Remove-Item $dest -Recurse -Force }
    Copy-Item (Join-Path $Src 'gui\build') $dest -Recurse
}

Write-Step 'Build server with the new UI embedded'
Invoke-Do "go build -o $Bin (in server)" {
    New-Item -ItemType Directory -Force (Join-Path $Src 'build') | Out-Null
    $env:GOWORK = Join-Path $Src 'local.work'
    $env:CGO_ENABLED = '0'   # the server is pure Go; this keeps the build from needing a C compiler
    Push-Location (Join-Path $Src 'server')
    try { Invoke-Native 'go build' { go build -o $Bin . } } finally { Pop-Location }
}

if ($BuildOnly) {
    Write-Host "Built $Bin. Nothing was installed or restarted."
    exit 0
}

Invoke-LaunchServer
Write-Host "Open $Url"
