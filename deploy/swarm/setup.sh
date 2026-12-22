#!/usr/bin/env bash
# Setup wizard for the db-manager Swarm stack: asks for (or reads) all settings, validates them, writes the env file (.env in
# the repository root, mode 600, gitignored), creates the Swarm secrets, labels the data node, deploys (migration first, then
# rollout via scripts/swarm-deploy.sh) and checks health. Messages are German.
#
# Usage: deploy/swarm/setup.sh [options]
#   --env-file FILE      env file to write and, when it exists, to read as defaults (default: .env in the repository root)
#   --answers-file FILE  KEY=VALUE answers (same names as in the env file, plus the secret values BOOTSTRAP_TOKEN,
#                        DB_PASSWORD, DB_MIGRATE_PASSWORD; automation only)
#   --non-interactive    never ask; use answers, existing env file and defaults
#   --reconfigure        ask again for every value, existing env values are the defaults
#                        (without it an existing env file is reused as is: idempotent re-run)
#   --stack NAME         stack name (default: dbmanager)
#   --tag TAG            image tag instead of the newest sha- tag
#   --swarm-init         non-interactive: run `docker swarm init` when no swarm is active
#   --skip-checks        skip the state database connectivity check
#   --no-deploy          write env file and create secrets only
#   --dry-run            no docker calls, no secrets; shows the plan and writes the env file to a temp directory
#   --yes                do not ask for the final confirmation
# Secret values are never written to the env file and never printed (except a generated access token, once).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
ENV_FILE=""
ANSWERS_FILE=""
NONINTERACTIVE=0
RECONFIGURE=0
STACK_ARG=""
TAG_ARG=""
SWARM_INIT=0
SKIP_CHECKS=0
NO_DEPLOY=0
DRY=0
YES=0

# shellcheck source=secrets.sh
. "$SCRIPT_DIR/secrets.sh"

while [ $# -gt 0 ]; do
  case "$1" in
    --env-file) need_value "$@"; ENV_FILE="$2"; shift 2 ;;
    --answers-file) need_value "$@"; ANSWERS_FILE="$2"; shift 2 ;;
    --non-interactive) NONINTERACTIVE=1; shift ;;
    --reconfigure) RECONFIGURE=1; shift ;;
    --stack) need_value "$@"; STACK_ARG="$2"; shift 2 ;;
    --tag) need_value "$@"; TAG_ARG="$2"; shift 2 ;;
    --swarm-init) SWARM_INIT=1; shift ;;
    --skip-checks) SKIP_CHECKS=1; shift ;;
    --no-deploy) NO_DEPLOY=1; shift ;;
    --dry-run) DRY=1; shift ;;
    --yes|-y) YES=1; shift ;;
    -h|--help) sed -n '2,21p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unbekannte Option: $1 (siehe --help)" >&2; exit 64 ;;
  esac
done
if [ -z "$ENV_FILE" ]; then ENV_FILE="$(env_default_file "$REPO_ROOT")"; env_default_note "$REPO_ROOT" "$ENV_FILE"; fi

START_TIME=$(date +%s)
elapsed() { local t=$(( $(date +%s) - START_TIME )); printf '%02d:%02d' $((t / 60)) $((t % 60)); }
say() { printf '[%s] %s\n' "$(elapsed)" "$*"; }
die() { echo "[$(elapsed)] Fehler: $*" >&2; exit 1; }
STEP=0
step() { STEP=$((STEP + 1)); printf '\n[%s] == Schritt %d: %s\n' "$(elapsed)" "$STEP" "$*"; }
need() { command -v "$1" >/dev/null 2>&1 || die "$1 wird benötigt, ist aber nicht installiert"; }
if [ "$NONINTERACTIVE" = 0 ] && [ ! -t 0 ]; then die "keine Terminal-Eingabe: --non-interactive mit --answers-file verwenden"; fi

# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

# Parsed KEY=VALUE files (never sourced): answers go to A_<KEY>, the existing env file to E_<KEY>.
parse_kv() { # FILE PREFIX
  local line key val
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    [[ "$line" =~ ^([A-Z][A-Z0-9_]*)=(.*)$ ]] || continue
    key="${BASH_REMATCH[1]}"; val="${BASH_REMATCH[2]}"
    case "$val" in \"*\"|\'*\') val="${val:1:${#val}-2}" ;; esac
    printf -v "$2$key" '%s' "$val"
  done < "$1"
}
HAVE_ENV=0
if [ -f "$ENV_FILE" ]; then HAVE_ENV=1; parse_kv "$ENV_FILE" E_; fi
if [ -n "$ANSWERS_FILE" ]; then
  [ -f "$ANSWERS_FILE" ] || die "Antwortdatei nicht gefunden: $ANSWERS_FILE"
  parse_kv "$ANSWERS_FILE" A_
fi
REUSE=0
if [ "$HAVE_ENV" = 1 ] && [ "$RECONFIGURE" = 0 ]; then REUSE=1; fi

# Precedence: answers file > existing env file > default. Sets LV and SRC (answer, existing, default).
SRC=default
LV=""
lookup() { # KEY DEFAULT
  local v
  v="A_$1"; if [ -n "${!v+x}" ]; then SRC=answer; LV="${!v}"; return 0; fi
  v="E_$1"; if [ -n "${!v+x}" ]; then SRC=existing; LV="${!v}"; return 0; fi
  SRC=default; LV="$2"
}
bad() { echo "  ungültig: $*" >&2; return 1; }
valid_stack() { [[ "$1" =~ ^[a-z][a-z0-9-]{0,30}$ ]] || bad "Stack-Name: Kleinbuchstaben, Ziffern, '-', beginnt mit Buchstabe"; }
valid_tag() { [[ "$1" =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]] || bad "Image-Tag (z. B. sha-abc1234, 0.1.0, latest)"; }
valid_port() { { [[ "$1" =~ ^[0-9]{1,5}$ ]] && [ "$1" -ge 1 ] && [ "$1" -le 65535 ]; } || bad "Port 1-65535"; }
valid_hosts() { [[ "$1" =~ ^[A-Za-z0-9.:_-]+(,[A-Za-z0-9.:_-]+)*$ ]] || bad "Hostnamen ohne Port, kommagetrennt, z. B. db.example.org,localhost"; }
valid_dbhost() { [ -z "$1" ] || [[ "$1" =~ ^[A-Za-z0-9][A-Za-z0-9.:_-]*$ ]] || bad "Hostname oder IP-Adresse (leer = lokaler Zustand)"; }
valid_dbname() { [[ "$1" =~ ^[a-zA-Z][a-zA-Z0-9_]{0,63}$ ]] || bad "Buchstabe am Anfang, dann Buchstaben, Ziffern, _"; }
valid_dbuser() { [[ "$1" =~ ^[a-zA-Z][a-zA-Z0-9_.-]{0,63}$ ]] || bad "Buchstabe am Anfang, dann Buchstaben, Ziffern, _ . -"; }
valid_tls() { [[ "$1" == disable || "$1" == verify ]] || bad "disable oder verify"; }
valid_path() { [ -z "$1" ] || [ -r "$1" ] || bad "Datei nicht lesbar: $1"; }
ask() { # VAR "German prompt" DEFAULT VALIDATOR
  local var="$1" prompt="$2" validator="$4" cur val
  lookup "$var" "$3"; cur="$LV"
  if [ "$NONINTERACTIVE" = 1 ] || [ "$SRC" = answer ] || { [ "$REUSE" = 1 ] && [ "$SRC" = existing ]; }; then
    if "$validator" "$cur"; then printf -v "$var" '%s' "$cur"; return 0; fi
    die "ungültiger Wert für $var ('$cur', Quelle: $SRC)"
  fi
  while :; do
    printf '%s [%s]: ' "$prompt" "$cur"
    IFS= read -r val || die "Eingabe abgebrochen"
    val="${val:-$cur}"
    if "$validator" "$val"; then printf -v "$var" '%s' "$val"; return 0; fi
  done
}
confirm() { # PROMPT
  local a
  [ "$NONINTERACTIVE" = 0 ] || return 0
  printf '%s [j/N] ' "$1"; IFS= read -r a || die "Eingabe abgebrochen"
  case "$a" in j|J|ja|Ja|y|Y|yes) return 0 ;; *) return 1 ;; esac
}

step "Voraussetzungen prüfen"
need curl
need openssl
if [ "$DRY" = 1 ]; then
  say "Trockenlauf: keine Docker-Aufrufe."
else
  need docker
  docker info >/dev/null 2>&1 || die "Docker-Daemon nicht erreichbar (docker info schlägt fehl)"
  case "$(docker info --format '{{.Swarm.LocalNodeState}}')" in
    active) [ "$(docker info --format '{{.Swarm.ControlAvailable}}')" = true ] || die "dieser Knoten ist ein Swarm-Worker; das Skript muss auf einem Manager laufen" ;;
    inactive)
      if [ "$SWARM_INIT" != 1 ]; then
        [ "$NONINTERACTIVE" = 0 ] || die "kein aktiver Swarm; mit --swarm-init erlauben oder 'docker swarm init' ausführen"
        confirm "'docker swarm init' jetzt ausführen (macht diesen Host zum Swarm-Manager)?" || die "ohne Swarm kein Deploy"
      fi
      docker swarm init >/dev/null || die "docker swarm init fehlgeschlagen (ggf. manuell mit --advertise-addr)"
      say "Swarm initialisiert." ;;
    *) die "Swarm-Status wird nicht unterstützt (erwartet: active oder inactive)" ;;
  esac
fi

step "Stack und Image"
lookup STACK dbmanager; STACK="${STACK_ARG:-$LV}"
valid_stack "$STACK" || die "ungültiger Stack-Name"
if [ -n "$TAG_ARG" ]; then
  valid_tag "$TAG_ARG" || die "ungültiger Image-Tag"
  DBM_IMAGE_TAG="$TAG_ARG"
else
  lookup DBM_IMAGE_TAG ""
  if [ -n "$LV" ] && [ "$LV" != latest ]; then DBM_IMAGE_TAG="$LV"
  elif [ "$DRY" = 1 ]; then DBM_IMAGE_TAG="${LV:-latest}"
  else
    REPO="$(stack_image_base)"; REPO="${REPO#ghcr.io/}"; export REPO
    TAG=""; find_newest_sha_tag; DBM_IMAGE_TAG="$TAG"
  fi
fi
say "Image-Tag: $DBM_IMAGE_TAG"

step "Zugriff"
ask DBM_ALLOWED_HOSTS "Hostnamen, unter denen die App aufgerufen wird (ohne Port, kommagetrennt)" "localhost,127.0.0.1,::1" valid_hosts
ask DBM_PORT "Veröffentlichter Port" 8080 valid_port

# Installs of the former deploy/swarm*.yaml keep their "_v1" secrets: a new server key would orphan the stored state.
secret_exists() { docker secret inspect "$1" >/dev/null 2>&1; }
LEGACY_STATE=0
legacy_secret() { # VAR NEW_DEFAULT OLD_NAME
  local v="A_$1" e="E_$1"
  [ -z "${!v+x}${!e+x}" ] || return 1
  [ "$DRY" = 0 ] && ! secret_exists "$2" && secret_exists "$3" || return 1
  printf -v "E_$1" '%s' "$3"
  say "Vorhandenes Secret $3 wird weiterverwendet."
}
legacy_secret BOOTSTRAP_TOKEN_SECRET dbmanager_bootstrap_token dbmanager_api_token_v1 || true
legacy_secret DB_PASSWORD_SECRET dbmanager_db_password dbmanager_state_db_password_v1 || true
legacy_secret DB_MIGRATE_PASSWORD_SECRET dbmanager_db_migrate_password dbmanager_state_db_migrate_password_v1 || true
if legacy_secret STATE_SERVER_KEY_SECRET dbmanager_state_server_key dbmanager_state_server_key_v1; then LEGACY_STATE=1; fi

step "Serverzustand (externe MariaDB, optional)"
ask DB_HOST "Host der MariaDB (leer = lokale Dateien auf dem Knoten)" "" valid_dbhost
lookup DB_PORT 3306; DB_PORT="$LV"; lookup DB_NAME dbmanager_state; DB_NAME="$LV"; lookup DB_USER dbmanager_runtime; DB_USER="$LV"
lookup DB_MIGRATE_USER dbmanager_migrate; DB_MIGRATE_USER="$LV"; lookup DB_TLS "$([ "$LEGACY_STATE" = 1 ] && echo verify || echo disable)"; DB_TLS="$LV"; lookup DB_CA_FILE ""; DB_CA_FILE="$LV"
if [ -n "$DB_HOST" ]; then
  ask DB_PORT "Port" "$DB_PORT" valid_port
  ask DB_NAME "Datenbankname" "$DB_NAME" valid_dbname
  ask DB_USER "Laufzeitbenutzer" "$DB_USER" valid_dbuser
  ask DB_MIGRATE_USER "Migrationsbenutzer (Schema-Rechte)" "$DB_MIGRATE_USER" valid_dbuser
  [ "$DB_MIGRATE_USER" != "$DB_USER" ] || die "Migrations- und Laufzeitbenutzer müssen verschieden sein"
  ask DB_TLS "Verschlüsselung (disable oder verify)" "$DB_TLS" valid_tls
  if [ "$DB_TLS" = verify ]; then ask DB_CA_FILE "Pfad zur privaten CA (leer = System-CAs)" "$DB_CA_FILE" valid_path; else DB_CA_FILE=""; fi
fi

[ "$LEGACY_STATE" = 0 ] || [ -n "$DB_HOST" ] || die "bisher lag der Zustand in einer externen MariaDB: DB_HOST angeben (früher DBM_STATE_DB_HOST)"
if [ "$LEGACY_STATE" = 1 ] && [ "$DB_TLS" = verify ] && [ -z "$DB_CA_FILE" ]; then
  say "Hinweis: Bei einer privaten CA die PEM-Datei als DB_CA_FILE eintragen (das frühere CA-Secret lässt sich nicht auslesen)."
fi

step "Secrets"
lookup BOOTSTRAP_TOKEN_SECRET dbmanager_bootstrap_token; BOOTSTRAP_TOKEN_SECRET="$LV"
lookup DB_PASSWORD_SECRET dbmanager_db_password; DB_PASSWORD_SECRET="$LV"
lookup DB_MIGRATE_PASSWORD_SECRET dbmanager_db_migrate_password; DB_MIGRATE_PASSWORD_SECRET="$LV"
lookup STATE_SERVER_KEY_SECRET dbmanager_state_server_key; STATE_SERVER_KEY_SECRET="$LV"
# Creates the secret from stdin unless it exists; never prints the value.
create_secret() { # NAME VALUE
  printf '%s' "$2" | docker secret create "$1" - >/dev/null || die "docker secret create $1 fehlgeschlagen"
  say "Secret $1 angelegt."
}
prompt_secret() { # KEY LABEL -> SECRET_VALUE
  local v="A_$1" a b
  SECRET_VALUE="${!v-}"
  [ -z "$SECRET_VALUE" ] || return 0
  [ "$NONINTERACTIVE" = 0 ] || die "$1 fehlt in der Antwortdatei (das Secret gibt es noch nicht)"
  while :; do
    printf '%s (Eingabe wird nicht angezeigt): ' "$2"; IFS= read -rs a || die "Eingabe abgebrochen"; echo
    printf '%s (Wiederholung): ' "$2"; IFS= read -rs b || die "Eingabe abgebrochen"; echo
    [ -n "$a" ] && [ "$a" = "$b" ] && { SECRET_VALUE="$a"; return 0; }
    echo "  leer oder nicht gleich" >&2
  done
}
if [ "$DRY" = 1 ]; then
  say "Trockenlauf: Secrets werden nicht geprüft oder angelegt."
else
  if ! secret_exists "$BOOTSTRAP_TOKEN_SECRET"; then
    token="${A_BOOTSTRAP_TOKEN-}"
    if [ -z "$token" ]; then
      token="$(sec_random_hex 32)"
      printf '\nZugriffstoken (jetzt notieren, er wird nicht wieder angezeigt): %s\n\n' "$token"
    fi
    [ "${#token}" -ge 32 ] || die "BOOTSTRAP_TOKEN braucht mindestens 32 Zeichen"
    create_secret "$BOOTSTRAP_TOKEN_SECRET" "$token"; token=""
  fi
  if [ -n "$DB_HOST" ]; then
    if ! secret_exists "$DB_PASSWORD_SECRET"; then prompt_secret DB_PASSWORD "Passwort von $DB_USER"; create_secret "$DB_PASSWORD_SECRET" "$SECRET_VALUE"; fi
    if ! secret_exists "$DB_MIGRATE_PASSWORD_SECRET"; then prompt_secret DB_MIGRATE_PASSWORD "Passwort von $DB_MIGRATE_USER"; create_secret "$DB_MIGRATE_PASSWORD_SECRET" "$SECRET_VALUE"; fi
    SECRET_VALUE=""
    secret_exists "$STATE_SERVER_KEY_SECRET" || create_secret "$STATE_SERVER_KEY_SECRET" "$(openssl rand -base64 32 | tr -d '\n')"
  fi
fi

if [ -n "$DB_HOST" ] && [ "$SKIP_CHECKS" = 0 ] && [ "$DRY" = 0 ]; then
  step "Verbindungsprüfung"
  if (exec 3<>"/dev/tcp/$DB_HOST/$DB_PORT") 2>/dev/null; then say "$DB_HOST:$DB_PORT erreichbar."
  else say "WARNUNG: $DB_HOST:$DB_PORT ist von diesem Rechner aus nicht erreichbar (aus dem Swarm-Netz kann es trotzdem klappen)."; fi
fi

step "Env-Datei schreiben"
if [ "$DRY" = 1 ]; then ENV_FILE="$(mktemp -d)/.env"; fi
# Every other line of the existing file (comments, further settings) is kept; a new file starts from .env.example.
tmp="$(umask 077; mktemp "${ENV_FILE}.XXXXXX")"
if [ -f "$ENV_FILE" ]; then cat "$ENV_FILE" > "$tmp"; else cat "$REPO_ROOT/.env.example" > "$tmp"; fi
set_env() { # KEY VALUE: replaces the active or commented line, else appends
  local next; next="$(umask 077; mktemp "${ENV_FILE}.XXXXXX")"
  awk -v k="$1" -v v="$2" '
    !done && ($0 ~ "^" k "=" || $0 ~ "^# " k "=") { print k "=" v; done = 1; next }
    $0 ~ "^" k "=" { next }
    { print } END { if (!done) print k "=" v }' "$tmp" > "$next"
  mv "$next" "$tmp"
}
for k in STACK DBM_IMAGE_TAG DBM_PORT DBM_ALLOWED_HOSTS BOOTSTRAP_TOKEN_SECRET; do set_env "$k" "${!k}"; done
if [ -n "$DB_HOST" ]; then
  for k in DB_HOST DB_PORT DB_NAME DB_USER DB_MIGRATE_USER DB_TLS DB_PASSWORD_SECRET DB_MIGRATE_PASSWORD_SECRET STATE_SERVER_KEY_SECRET; do set_env "$k" "${!k}"; done
  [ -z "$DB_CA_FILE" ] || set_env DB_CA_FILE "$DB_CA_FILE"
fi
if [ -f "$ENV_FILE" ] && ! cmp -s "$tmp" "$ENV_FILE"; then cp -p "$ENV_FILE" "$ENV_FILE.bak"; chmod 600 "$ENV_FILE.bak"; fi
chmod 600 "$tmp"; mv "$tmp" "$ENV_FILE"
say "Env-Datei geschrieben: $ENV_FILE (Modus 600)"

if [ "$DRY" = 1 ]; then
  step "Trockenlauf: geplante Aktionen"
  say "Knoten-Label dbmanager.data=true setzen, scripts/swarm-deploy.sh für Stack $STACK ausführen, Bereitschaft prüfen."
  exit 0
fi
if [ "$NO_DEPLOY" = 1 ]; then say "Ohne Deploy (--no-deploy). Später: deploy/swarm/update.sh"; exit 0; fi
[ "$YES" = 1 ] || confirm "Stack $STACK jetzt ausrollen?" || { say "Nicht ausgerollt."; exit 0; }

step "Daten-Knoten"
if [ -z "$(docker node ls -q --filter node.label=dbmanager.data=true)" ]; then
  docker node update --label-add dbmanager.data=true "$(docker info --format '{{.Swarm.NodeID}}')" >/dev/null
  say "Dieser Knoten ist jetzt der Daten-Knoten (Label dbmanager.data=true)."
fi

step "Deploy (Migration, dann Rollout)"
( set -a; . "$ENV_FILE"; set +a; STACK="$STACK" "$REPO_ROOT/scripts/swarm-deploy.sh" ) || die "Deploy fehlgeschlagen (Ursache steht oben)"

step "Rollout abwarten"
wait_for_rollout "${STACK}_app" 600
BASE_URL="http://127.0.0.1:$DBM_PORT"
if ready_out="$(curl -fsS "$BASE_URL/readyz" 2>&1)"; then say "GET $BASE_URL/readyz -> $ready_out"
else say "Achtung: $BASE_URL/readyz antwortet noch nicht (DBM_ALLOWED_HOSTS ohne localhost oder Datenbank prüfen)."; fi
say "Fertig nach $(elapsed). Davor gehört ein TLS-Reverse-Proxy; Sicherung der Datenbank siehe docs/BETRIEB.md."
