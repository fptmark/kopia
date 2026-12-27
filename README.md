# Kopia, custom build

A fork of [Kopia](https://github.com/kopia/kopia) with a rebuilt web UI, several backup targets per
source, policy templates, a task scheduler and notifications. This repo ties the pieces together:

| Folder | What it is |
|---|---|
| `server/` | The Go server (branch `server-custom`, a git submodule) |
| `gui/` | The React web UI source (branch `gui-custom`, a git submodule) |
| `gui-build/` | Go module stub that embeds the built UI; its `build/` folder is generated |
| `deploy/` | `deploy-server.sh` and the per-OS launch configs (`deploy/<os>/launch.sh`) |
| `local.work` | Makes the Go build use `gui-build/` instead of upstream's published UI |

## Requirements

- Go 1.25 or newer, Node.js 20 or newer (with npm), git.
- The script checks the versions and tells you how to install anything missing.

## Get it and run it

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

## macOS

`deploy/macos/launch.sh` installs the server as a LaunchAgent. On the first run it creates what is missing:
`~/Applications/KopiaServer.app`, `~/Library/LaunchAgents/com.markmalamut.kopia-server.plist`, and a login
(`kopia` plus a random password) in `~/.config/kopia-server/credentials`. Sign in with that login, then
create or connect a repository in the UI. macOS may ask to allow KopiaServer on the Local Network and to
access your folders.

To keep the macOS permissions across rebuilds, run `deploy/macos/create-signing-cert.sh` once (it creates a
local code-signing certificate; the deploy script uses it when present).

## Other systems

Only macOS has a launch config today. On Linux or Windows the script builds `build/kopia-custom`, warns that
it has no launch config, and prints the command to start it yourself. To add one, create
`deploy/<linux|windows>/launch.sh` defining `launch_default_port` and `launch_server`, using
`deploy/macos/launch.sh` as the model.

## Updating

```bash
git pull
git submodule update --init
deploy/deploy-server.sh
```
