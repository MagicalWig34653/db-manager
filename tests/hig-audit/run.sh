#!/usr/bin/env bash
# SPDX-License-Identifier: AGPL-3.0-only
# Evidence only (HIG audit): builds the server, starts it with seeded SQLite and a TLS MariaDB on the
# agent VM and captures every view. Not part of CI. Output: $HOME/hig-audit-out.
set -euo pipefail
repo=$(pwd)
cache=$HOME/.cache/hig-audit
out=$HOME/hig-audit-out
rm -rf "$out"; mkdir -p "$cache/tmp" "$out"
# /tmp on the VM is too small for the Go build.
export TMPDIR=$cache/tmp
work=$(mktemp -d)

if [ ! -x "$cache/go/bin/go" ]; then
  version=$(curl -fsSL 'https://go.dev/VERSION?m=text' | head -1)
  curl -fsSL "https://go.dev/dl/${version}.linux-amd64.tar.gz" | tar -xz -C "$cache"
fi
export PLAYWRIGHT_BROWSERS_PATH="$cache/browsers"
export PATH="$cache/go/bin:$PATH:/usr/sbin" GOPATH="$cache/gopath" GOCACHE="$cache/gocache"
go build -o "$work/db-manager" ./cmd/db-manager

cd "$cache"
[ -d node_modules/playwright ] || npm install --silent --no-save playwright@1 @axe-core/playwright@4 >/dev/null
npx playwright install chromium >/dev/null
cd "$repo"

# TLS material: the server refuses unverified database connections.
cd "$work"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=audit-ca -keyout ca.key -out ca.pem 2>/dev/null
openssl req -newkey rsa:2048 -nodes -subj /CN=localhost -keyout server.key -out server.csr 2>/dev/null
printf 'subjectAltName=DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' >ext.cnf
openssl x509 -req -days 1 -in server.csr -CA ca.pem -CAkey ca.key -CAcreateserial -extfile ext.cnf -out server.pem 2>/dev/null

mariadb-install-db --no-defaults --datadir="$work/maria" --auth-root-authentication-method=normal >/dev/null
mariadbd --no-defaults --datadir="$work/maria" --socket="$work/sock" --bind-address=127.0.0.1 --port=13399 \
  --skip-log-bin --ssl-ca="$work/ca.pem" --ssl-cert="$work/server.pem" --ssl-key="$work/server.key" >"$work/maria.log" 2>&1 &
maria=$!
server=
trap 'kill $maria $server 2>/dev/null || true; wait 2>/dev/null || true; rm -rf "$work"' EXIT
for _ in $(seq 1 60); do mariadb-admin --no-defaults -S "$work/sock" -uroot ping >/dev/null 2>&1 && break; sleep 0.5; done
mariadb --no-defaults -S "$work/sock" -uroot <"$repo/tests/hig-audit/seed.sql"

mkdir -p "$work/data"
python3 -c "import secrets;print(secrets.token_hex(24))" >"$work/token"
DBM_TOKEN_FILE="$work/token" DBM_DATA_DIR="$work/data" DBM_ADDRESS=127.0.0.1:18391 \
  DBM_ALLOWED_HOSTS=localhost DBM_DB_CA_FILE="$work/ca.pem" "$work/db-manager" >"$work/server.log" 2>&1 &
server=$!
for _ in $(seq 1 60); do curl -fs http://127.0.0.1:18391/healthz >/dev/null && break; sleep 0.5; done

curl -sS -X POST http://127.0.0.1:18391/api/v1/connections/test -H "Authorization: Bearer $(cat "$work/token")" \
  -H 'Content-Type: application/json' -d '{"connection":{"driver":"mysql","host":"localhost","port":13399,"database":"bookshop","username":"auditor","password":"auditpw-only"}}' -w ' HTTP %{http_code}\n'
probe() {
  curl -sS -X POST http://127.0.0.1:18391/api/v15/accounts/list -H "Authorization: Bearer $(cat "$work/token")" -H 'Content-Type: application/json' \
    -d '{"connection":{"driver":"mysql","host":"localhost","port":13399,"database":"bookshop","username":"auditor","password":"auditpw-only"}}' -w " HTTP %{http_code} accounts-$1\n" | head -c 900; echo
}
probe default-install
cp "$repo/tests/hig-audit/capture.mjs" "$cache/capture.mjs"
BASE=http://127.0.0.1:18391 TOKEN=$(cat "$work/token") OUT="$out" node "$cache/capture.mjs"
