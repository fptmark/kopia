# macOS launch config, sourced by deploy/deploy-server.sh (uses its SRC, BIN, dry, step and do_).
# Installs the built binary into ~/Applications/KopiaServer.app, re-signs it, restarts the LaunchAgent
# and waits until it serves the UI again. Re-signing gives the app a new identity unless the
# "Kopia Local Signing" certificate exists (deploy/macos/create-signing-cert.sh), so macOS may ask
# again for Local Network / folder access.
#
# One-time setup it relies on: the KopiaServer.app bundle, and ~/Library/LaunchAgents/$LABEL.plist
# made from com.markmalamut.kopia-server.plist.template, with the password in
# ~/.config/kopia-server/credentials.

# The port the installed service listens on (read from its LaunchAgent), if there is one.
launch_default_port() {
  sed -n 's/.*--address=[^:<]*:\([0-9]*\).*/\1/p' "$HOME/Library/LaunchAgents/com.markmalamut.kopia-server.plist" 2>/dev/null | head -1
}

# First run on a Mac: create whatever is missing (the login, the app bundle, the LaunchAgent). Never
# touches anything that already exists.
launch_first_run() {
  local APP=$HOME/Applications/KopiaServer.app
  local PLIST=$HOME/Library/LaunchAgents/com.markmalamut.kopia-server.plist
  local CREDS=$HOME/.config/kopia-server/credentials
  local CFG=$SRC/deploy/macos
  local made=0 pw content ph='__PASSWORD_FROM_~/.config/kopia-server/credentials__'

  if [[ ! -f $CREDS ]]; then
    made=1
    step "Create the server login (random password) in $CREDS"
    if (( dry )); then echo "   [dry-run] write $CREDS"; else
      mkdir -p ${CREDS:h}
      ( umask 077; printf 'username: kopia\npassword: %s\nurl: %s\n' "$(openssl rand -hex 12)" "$URL" > $CREDS )
    fi
  fi
  if [[ ! -d $APP/Contents ]]; then
    made=1
    step "Create $APP"
    do_ "mkdir -p $APP/Contents/MacOS && cp $CFG/Info.plist.template $APP/Contents/Info.plist"
  fi
  if [[ ! -f $PLIST ]]; then
    made=1
    step "Create the LaunchAgent $PLIST"
    if (( dry )); then echo "   [dry-run] write $PLIST from the template"; else
      pw=$(awk '/^password/{print $2}' $CREDS)
      content=$(<$CFG/com.markmalamut.kopia-server.plist.template)
      content=${content//__HOME__/$HOME}
      content=${content//"$ph"/$pw}
      mkdir -p ${PLIST:h}
      ( umask 077; print -r -- "$content" > $PLIST )
    fi
  fi
  (( made )) && FIRST_RUN=1 || true
}

launch_server() {
  local APP=$HOME/Applications/KopiaServer.app
  local LABEL=com.markmalamut.kopia-server
  local PLIST=$HOME/Library/LaunchAgents/$LABEL.plist
  local CREDS=$HOME/.config/kopia-server/credentials
  FIRST_RUN=0

  launch_first_run

  step "Stop the running server"
  do_ "launchctl bootout gui/\$(id -u)/$LABEL 2>/dev/null || true"
  do_ "pkill -f 'KopiaServer.app/Contents/MacOS/kopia-server' || true"
  do_ "sleep 2"

  step "Install and sign"
  do_ "cp $BIN $APP/Contents/MacOS/kopia-server"
  if security find-certificate -c "Kopia Local Signing" >/dev/null 2>&1; then
    do_ "codesign --force --sign 'Kopia Local Signing' $APP"
  else
    echo "   (no 'Kopia Local Signing' certificate: signing ad hoc; run deploy/macos/create-signing-cert.sh)"
    do_ "codesign --force --sign - $APP"
  fi

  step "Start"
  do_ "sed -i '' 's/--address=\\([^:<]*\\):[0-9]*/--address=\\1:$PORT/' $PLIST"
  do_ "rm -f $HOME/Library/Logs/kopia-server.log"
  do_ "launchctl bootstrap gui/\$(id -u) $PLIST"

  step "Wait for the UI"
  if (( dry )); then
    echo "   [dry-run] poll $URL/ until it serves a bundle"
    return 0
  fi
  local PW i
  PW=$(awk '/^password/{print $2}' $CREDS)
  for i in {1..60}; do
    if curl -s -m 3 -u "kopia:$PW" $URL/ | grep -q 'index-'; then
      echo "serving: $(curl -s -u "kopia:$PW" $URL/ | grep -o 'index-[A-Za-z0-9_-]*\.js')"
      if (( FIRST_RUN )); then
        echo "First run: sign in as user kopia with the password in $CREDS, then create or connect a repository."
        echo "macOS may ask to allow KopiaServer on the Local Network and for access to your folders; say yes."
      fi
      return 0
    fi
    sleep 3
  done
  echo "server did not come up; see ~/Library/Logs/kopia-server.log." >&2
  echo "If it says 'no route to host', enable KopiaServer in System Settings > Privacy & Security > Local Network." >&2
  return 1
}
