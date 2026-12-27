#!/bin/zsh
# Builds the custom Kopia server (UI + Go) and, where a launch config exists for this OS, installs it
# and restarts the service.
#
#   deploy/deploy-server.sh            build, then install + restart if this OS has a launch config
#   deploy/deploy-server.sh --test     run the UI and Go tests first, stop if they fail
#   deploy/deploy-server.sh --dry-run  print what would happen
#   deploy/deploy-server.sh --build-only  build the binary (build/kopia-custom), install and restart nothing
#   deploy/deploy-server.sh --port N   serve the UI on port N (KOPIA_PORT works too); default is the port
#                                      the installed service already uses, else 51515
#
# It checks that Go and Node are new enough (and says how to install them if not), prints the URL to open, and stops before changing anything if another program already uses the port.
# Launch configs live in deploy/<os>/launch.sh (it defines launch_default_port and launch_server). Only macOS
# has one today; on any other OS the build still runs and the binary is left in build/kopia-custom.
set -eu

SRC=${KOPIA_HOME:-$(cd "$(dirname "$0")/.." && pwd)}
BIN=$SRC/build/kopia-custom
NODE24=$HOME/.nvm/versions/node/v24.18.0/bin   # the UI tests need Node 24; the build works with 20+
[[ -d $NODE24 ]] && PATH=$NODE24:$PATH

PORT=${KOPIA_PORT:-}
run_tests=0
dry=0
build_only=0
while (( $# )); do
  case $1 in
    --test) run_tests=1 ;;
    --dry-run) dry=1 ;;
    --build-only) build_only=1 ;;
    --port) shift; PORT=${1:-} ;;
    --port=*) PORT=${1#--port=} ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
  shift
done
if [[ -n $PORT && ! $PORT =~ ^[0-9]+$ ]]; then
  echo "--port needs a number, got '$PORT'" >&2
  exit 2
fi

step() { echo "==> $*"; }
do_() { if (( dry )); then echo "   [dry-run] $*"; else eval "$*"; fi; }

case $(uname -s) in
  Darwin) OS=macos ;;
  Linux) OS=linux ;;
  MINGW*|MSYS*|CYGWIN*) OS=windows ;;
  *) OS=$(uname -s | tr '[:upper:]' '[:lower:]') ;;
esac

LAUNCH=$SRC/deploy/$OS/launch.sh
if [[ -f $LAUNCH ]]; then
  source "$LAUNCH"
  [[ -z $PORT ]] && PORT=$(launch_default_port)   # the port the installed service already uses
fi
PORT=${PORT:-51515}
URL=http://127.0.0.1:$PORT

# --- prerequisites: sources, Go and Node ---
ver_ge() { [[ $(printf '%s\n%s\n' "$2" "$1" | sort -V | head -1) == "$2" ]]; }   # $1 >= $2

if [[ ! -f $SRC/server/go.mod || ! -f $SRC/gui/package.json ]]; then
  echo "error: server/ or gui/ is empty. Fetch them first: git -C $SRC submodule update --init" >&2
  exit 1
fi

GO_NEED=$(awk '/^go /{print $2; exit}' $SRC/server/go.mod)   # what server/go.mod asks for
NODE_MIN=20
missing=()
if ! command -v go >/dev/null 2>&1; then
  echo "Go is not installed (need $GO_NEED or newer)." >&2
  missing+=(go)
else
  GO_HAVE=$(go env GOVERSION | awk '{print $1}' | sed 's/^go//')
  if ! ver_ge "$GO_HAVE" 1.21; then
    echo "Go $GO_HAVE is too old (need $GO_NEED or newer; 1.21+ can fetch the exact version itself)." >&2
    missing+=(go)
  elif ! ver_ge "$GO_HAVE" "$GO_NEED"; then
    echo "note: Go $GO_HAVE is older than $GO_NEED; go will download the newer toolchain on its own."
  fi
fi
if ! command -v node >/dev/null 2>&1 || ! command -v npm >/dev/null 2>&1; then
  echo "Node.js with npm is not installed (need $NODE_MIN or newer)." >&2
  missing+=(node)
else
  NODE_HAVE=$(node -v | sed 's/^v//')
  if (( ${NODE_HAVE%%.*} < NODE_MIN )); then
    echo "Node $NODE_HAVE is too old (need $NODE_MIN or newer)." >&2
    missing+=(node)
  fi
fi

if (( ${#missing[@]} )); then
  echo "" >&2
  echo "To install what is missing:" >&2
  cmds=()
  for t in $missing; do
    case $OS:$t in
      macos:go|macos:node)
        if command -v brew >/dev/null 2>&1; then
          echo "  brew install $t" >&2; cmds+=("brew install $t")
        else
          echo "  install Homebrew (https://brew.sh), then: brew install $t   -- or download from $([[ $t == go ]] && echo https://go.dev/dl || echo https://nodejs.org)" >&2
        fi ;;
      linux:go) echo "  download Go from https://go.dev/dl (distro packages are often too old), or: sudo snap install go --classic" >&2 ;;
      linux:node) echo "  https://nodejs.org (or your package manager: sudo apt install nodejs npm / sudo dnf install nodejs npm; check it is $NODE_MIN+)" >&2 ;;
      windows:go) echo "  winget install GoLang.Go" >&2 ;;
      windows:node) echo "  winget install OpenJS.NodeJS.LTS" >&2 ;;
      *) echo "  see https://go.dev/dl and https://nodejs.org" >&2 ;;
    esac
  done
  if (( ${#cmds[@]} )) && (( ! dry )) && [[ -t 0 ]]; then
    read -q "?Run the brew command(s) above now? [y/N] " && { echo; for c in $cmds; do eval "$c"; done; echo "Done. Open a new terminal (so PATH updates) and re-run this script."; } || echo
  else
    echo "Then re-run this script." >&2
  fi
  exit 1
fi

# Is a program other than a Kopia server already listening on the port?
if command -v lsof >/dev/null 2>&1; then
  pid=$(lsof -nP -iTCP:$PORT -sTCP:LISTEN -t 2>/dev/null | head -1 || true)
  if [[ -n $pid ]]; then
    cmd=$(ps -o command= -p $pid 2>/dev/null || true)
    exe=${cmd%% *}   # the program itself, so a path that merely contains "kopia" does not count
    if [[ ${exe:t} != kopia* ]]; then
      echo "warning: port $PORT is already in use by pid $pid: ${cmd:0:100}" >&2
      if [[ -f $LAUNCH ]]; then
        echo "Nothing was changed. Re-run with --port <free port>." >&2
        exit 1
      fi
      echo "Pick another port with --port when you start the server." >&2
    fi
  fi
else
  echo "note: lsof not found, so port $PORT was not checked" >&2
fi
echo "The UI will be at $URL"

if (( run_tests )); then
  step "UI tests"
  do_ "(cd $SRC/gui && npx vitest run)"
  step "Go server tests"
  do_ "(cd $SRC/server && GOWORK=$SRC/local.work go test -tags testing ./internal/server/ -count=1)"
fi

step "Build UI"
do_ "(cd $SRC/gui && { [[ -d node_modules ]] || npm ci; } && npm run build && rm -rf $SRC/gui-build/build && cp -R build $SRC/gui-build/build)"

step "Build server with the new UI embedded"
do_ "mkdir -p $SRC/build"
do_ "(cd $SRC/server && GOWORK=$SRC/local.work go build -o $BIN .)"

if (( build_only )); then
  echo "Built $BIN. Nothing was installed or restarted."
  exit 0
fi

if [[ ! -f $LAUNCH ]]; then
  echo "warning: no launch config for $OS (expected $LAUNCH)." >&2
  echo "Build finished: $BIN. Nothing was installed or restarted." >&2
  echo "Start it yourself (set KOPIA_SERVER_PASSWORD first):" >&2
  echo "  $BIN server start --address=127.0.0.1:$PORT --insecure --server-username=kopia" >&2
  echo "then open $URL" >&2
  exit 0
fi

launch_server
echo "Open $URL"
