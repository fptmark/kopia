#!/bin/zsh
# Creates a self-signed code-signing certificate "Kopia Local Signing" in the login keychain.
# Run it yourself (it asks for your login password once to let codesign use the key):
#   deploy/macos/create-signing-cert.sh
# With a stable certificate, KopiaServer.app keeps its identity across rebuilds, so macOS keeps the
# Full Disk Access and Local Network grants. deploy-server.sh picks the certificate up automatically.
set -euo pipefail

NAME="Kopia Local Signing"
KC="$HOME/Library/Keychains/login.keychain-db"

if security find-certificate -c "$NAME" "$KC" >/dev/null 2>&1; then
  echo "'$NAME' already exists in the login keychain; nothing to do."
  exit 0
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

cat > "$tmp/cert.cnf" <<EOF
[req]
distinguished_name = dn
x509_extensions = ext
prompt = no
[dn]
CN = $NAME
[ext]
basicConstraints = critical,CA:false
keyUsage = critical,digitalSignature
extendedKeyUsage = critical,codeSigning
EOF

openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -config "$tmp/cert.cnf" \
  -keyout "$tmp/key.pem" -out "$tmp/cert.pem" 2>/dev/null
pass=$(uuidgen)
openssl pkcs12 -export -inkey "$tmp/key.pem" -in "$tmp/cert.pem" -name "$NAME" \
  -certpbe PBE-SHA1-3DES -keypbe PBE-SHA1-3DES -macalg sha1 \
  -passout "pass:$pass" -out "$tmp/id.p12"   # OpenSSL 3's default encryption is not readable by macOS security

security import "$tmp/id.p12" -k "$KC" -P "$pass" -T /usr/bin/codesign
# Let codesign use the key without a prompt on every deploy.
read -rs "?Login password (to authorise codesign for the key): " lp; echo
security set-key-partition-list -S apple-tool:,apple:,codesign: -s -k "$lp" "$KC" >/dev/null
unset lp

echo
security find-identity -p codesigning | grep "$NAME" || echo "warning: identity not listed"
echo "Valid for 10 years. If 'find-identity -v' does not list it, that is fine: it is self-signed and untrusted, but codesign can still use it."
