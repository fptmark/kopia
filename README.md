# Kopia, custom build

A fork of [Kopia](https://github.com/kopia/kopia) with a rebuilt web UI, several backup targets per
source, policy templates, a task scheduler and notifications. This repo ties the pieces together:

| Folder | What it is |
|---|---|
| `server/` | The Go server (branch `server-custom`, a git submodule) |
| `gui/` | The React web UI source (branch `gui-custom`, a git submodule) |
| `gui-build/` | Go module stub that embeds the built UI; its `build/` folder is generated |
| `deploy/` | `deploy-server.sh` (macOS) and `deploy-server.cmd` (Windows), with the per-OS launch configs in `deploy/<os>/` |
| `local.work` | Makes the Go build use `gui-build/` instead of upstream's published UI |

## Requirements

- Go 1.25 or newer, Node.js 20 or newer (with npm), git.
- The deploy script checks the versions and tells you how to install anything missing. On Windows it offers to
  install them for you with `winget`.

## Get it and run it

macOS (see Windows below):

```bash
git clone --recurse-submodules https://github.com/fptmark/kopia.git
cd kopia
deploy/deploy-server.sh
```

The script builds the UI and the server, then installs and starts the service if there is a launch config for
your OS, and prints the URL to open. Options:

| Option | Does |
|---|---|
| `--port N` | Serve on port N (also `KOPIA_PORT`). The default is the port already configured, else the built-in one. |
| `--build-only` | Build `build/kopia-custom` and stop. Nothing is installed or restarted. |
| `--test` | Run the UI and Go tests first and stop if they fail. |
| `--dry-run` | Print what would happen. |

It warns, and changes nothing, if another program already uses the port.

## Windows

On a standard Windows 10 or 11 with nothing installed, you need only git to fetch this (`winget install --id Git.Git -e`
in a Command Prompt or PowerShell window, then open a new window). Then:

```bat
git clone --recurse-submodules https://github.com/fptmark/kopia.git
cd kopia
deploy\deploy-server.cmd
```

`deploy-server.cmd` starts `deploy-server.ps1` in a way that works even though Windows normally refuses to run
PowerShell scripts. It checks for Git, Go and Node.js and says which are missing or too old. If `winget` is
there it offers to install them (Windows may ask for permission); if not it prints the download addresses. After
an install it carries on in the same window; if it cannot find a program that was just installed, open a new
window and run it again.

It then builds the UI and the server, and installs them under `%LOCALAPPDATA%\KopiaServer`:

| File | What it is |
|---|---|
| `kopia-server.exe`, `run-server.ps1` | The server, and what starts it |
| `credentials` | The login (`kopia` plus a random password) and the URL. Readable by you only. |
| `kopia-server.log`, `kopia-server.err.log` | What the server wrote since it last started |

A scheduled task named `KopiaServer` starts the server when you sign in, hidden, and starts it again 30 seconds
after it stops. It runs as you, with no administrator rights, so it only runs while you are signed in. The script
starts it right away and prints the address (`http://127.0.0.1:51515` unless you chose another). Sign in as `kopia`
with the password in `credentials`, then create or connect a repository.

Options (`deploy\deploy-server.cmd -Test`, and so on): `-Test` runs the UI and Go tests first, `-DryRun` prints what
would happen, `-BuildOnly` builds `build\kopia-custom.exe` and installs nothing, `-Port N` picks the port (also
`KOPIA_PORT`). To update: `git pull`, `git submodule update --init`, then run it again. To remove it: in PowerShell,
`Unregister-ScheduledTask KopiaServer -Confirm:$false`, then delete `%LOCALAPPDATA%\KopiaServer`.

The server's own settings and databases are in `%APPDATA%\kopia`. Two things work only on macOS: holding back
scheduled snapshots while the lid is closed or on battery, and the system-notification and iMessage destinations.

## macOS

`deploy/macos/launch.sh` installs the server as a LaunchAgent. On the first run it creates what is missing:
`~/Applications/KopiaServer.app`, `~/Library/LaunchAgents/com.markmalamut.kopia-server.plist`, and a login
(`kopia` plus a random password) in `~/.config/kopia-server/credentials`. Sign in with that login, then
create or connect a repository in the UI. macOS may ask to allow KopiaServer on the Local Network and to
access your folders.

To keep the macOS permissions across rebuilds, run `deploy/macos/create-signing-cert.sh` once (it creates a
local code-signing certificate; the deploy script uses it when present).

## Linux

There is no launch config. `deploy-server.sh` builds `build/kopia-custom`, warns that it has no launch config, and
prints the command to start it yourself. To add one, create `deploy/linux/launch.sh` defining
`launch_default_port` and `launch_server`, using `deploy/macos/launch.sh` as the model.

## Updating

```bash
git pull
git submodule update --init
deploy/deploy-server.sh      # on Windows: deploy\deploy-server.cmd
```
