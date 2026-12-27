#!/bin/zsh
# Builds the custom Kopia server (UI + Go) and, where a launch config exists for this OS, installs it
# and restarts the service.
#
#   deploy/deploy-server.sh            build, then install + restart if this OS has a launch config
#   deploy/deploy-server.sh --test     run the UI and Go tests first, stop if they fail
#   deploy/deploy-server.sh --dry-run  print what would happen
#
# Launch configs live in deploy/<os>/launch.sh (it defines launch_server). Only macOS has one today;
# on any other OS the build still runs and the binary is left in build/kopia-custom to start yourself.
set -eu

SRC=${KOPIA_HOME:-$(cd "$(dirname "$0")/.." && pwd)}
BIN=$SRC/build/kopia-custom
NODE24=$HOME/.nvm/versions/node/v24.18.0/bin   # the UI tests need Node 24; the build works with 20+
[[ -d $NODE24 ]] && PATH=$NODE24:$PATH

run_tests=0
dry=0
for a in "$@"; do
  case $a in
    --test) run_tests=1 ;;
    --dry-run) dry=1 ;;
    *) echo "unknown option $a" >&2; exit 2 ;;
  esac
done

step() { echo "==> $*"; }
do_() { if (( dry )); then echo "   [dry-run] $*"; else eval "$*"; fi; }

if (( run_tests )); then
  step "UI tests"
  do_ "(cd $SRC/gui && npx vitest run)"
  step "Go server tests"
  do_ "(cd $SRC/server && GOWORK=$SRC/local.work go test -tags testing ./internal/server/ -count=1)"
fi

step "Build UI"
do_ "(cd $SRC/gui && npm run build && rm -rf $SRC/gui-build/build && cp -R build $SRC/gui-build/build)"

step "Build server with the new UI embedded"
do_ "mkdir -p $SRC/build"
do_ "(cd $SRC/server && GOWORK=$SRC/local.work go build -o $BIN .)"

case $(uname -s) in
  Darwin) OS=macos ;;
  Linux) OS=linux ;;
  MINGW*|MSYS*|CYGWIN*) OS=windows ;;
  *) OS=$(uname -s | tr '[:upper:]' '[:lower:]') ;;
esac

LAUNCH=$SRC/deploy/$OS/launch.sh
if [[ ! -f $LAUNCH ]]; then
  echo "warning: no launch config for $OS (expected $LAUNCH)." >&2
  echo "Built $BIN; install and start it yourself. Nothing was restarted." >&2
  exit 0
fi

source "$LAUNCH"
launch_server
