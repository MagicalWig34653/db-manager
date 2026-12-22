#!/usr/bin/env bash
# Update a running Swarm stack to the newest published image: find the newest `sha-<commit>` tag on GHCR,
# show what is new since the running image (change list in the image, see changes.sh), take the cross-host deployment
# lock (lock.sh), write the tag into the env file (DBM_IMAGE_TAG), run the migration job with the new image
# (scripts/swarm-deploy.sh, which takes the lock over), then watch the rolling update and the readiness check.
# Deployment lock: checked before the confirmation (who holds it, since when, what to do; an orphaned lock can be released
# after typing "freigeben", never with --yes) and taken after it; after the wait the script checks again whether the env
# file changed, the tag is live already or (after UPDATE_RECHECK_AFTER seconds, default 60) a newer tag exists.
# If swarm-deploy.sh fails, the env file is restored from its .bak copy.
#
# Usage: deploy/swarm/update.sh [options]
#   --env-file FILE   stack variables (default: .env in the repository root)
#   --tag TAG         use this tag (e.g. sha-6c074f7 or 0.1.0) instead of looking up the newest sha- tag
#   --stack NAME      stack name (default: dbmanager)
#   --dry-run         only show what would happen and what is new (no file change, no docker calls)
#   --force           also redeploy when the tag did not change
#   --yes             do not ask for confirmation
#
# How the newest tag is found: the Docker workflow pushes `latest` (newest main build) together with `sha-<commit>`
# on every push to main (and semver tags for v* tags). The sha- tag whose digest equals `latest` is the newest
# build. It is found in constant time via the image label org.opencontainers.image.revision (verified against the
# digest of `latest`); comparing all tags is only a fallback. Needs curl and docker.
# Back up the database first (scripts/backup-db.sh, docs/BETRIEB.md).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
STACK=dbmanager
STACK_SET=0
ENV_FILE=""
TAG=""
DRY=0
FORCE=0
YES=0
FOLLOW_TAG=latest
WAIT_SECONDS=600
RECHECK_AFTER="${UPDATE_RECHECK_AFTER:-60}"

# shellcheck source=secrets.sh
. "$SCRIPT_DIR/secrets.sh"

while [ $# -gt 0 ]; do
  case "$1" in
    --env-file) need_value "$@"; ENV_FILE="$2"; shift 2 ;;
    --tag) need_value "$@"; TAG="$2"; shift 2 ;;
    --stack) need_value "$@"; STACK="$2"; STACK_SET=1; shift 2 ;;
    --dry-run) DRY=1; shift ;;
    --force) FORCE=1; shift ;;
    --yes|-y) YES=1; shift ;;
    -h|--help) sed -n '2,23p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "Unbekannte Option: $1 (siehe --help)" >&2; exit 64 ;;
  esac
done
[[ "$STACK" =~ ^[a-z][a-z0-9-]*$ ]] || { echo "Ungültiger Stack-Name: $STACK" >&2; exit 64; }

START_TIME=$(date +%s)
elapsed() { local t=$(( $(date +%s) - START_TIME )); printf '%02d:%02d' $((t / 60)) $((t % 60)); }
say() { printf '[%s] %s\n' "$(elapsed)" "$*"; }
STEP=0; STEPS=6
step() { STEP=$((STEP + 1)); printf '\n[%s] == Schritt %d/%d: %s\n' "$(elapsed)" "$STEP" "$STEPS" "$*"; }
die() { echo "[$(elapsed)] Fehler: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "$1 wird benötigt"; }
need curl
[ "$DRY" = 1 ] || need docker

if [ -z "$ENV_FILE" ]; then
  ENV_FILE="$(env_default_file "$REPO_ROOT")"; env_default_note "$REPO_ROOT" "$ENV_FILE"
fi
[ -f "$ENV_FILE" ] || die "Einrichtung unvollständig (Env-Datei $ENV_FILE fehlt): zuerst deploy/swarm/setup.sh ausführen, es legt die .env an"
# Halb fertige Einrichtung vor dem ersten Fehler melden (deutscher Klartext, ohne Bash-Meldung "parameter null or not set").
env_incomplete_report "$ENV_FILE" || exit 1
[ "$DRY" = 1 ] || env_missing_secrets_report "$ENV_FILE" || exit 1

# setup.sh records the stack name as DBM_STACK; --stack wins.
if [ "$STACK_SET" = 0 ]; then
  env_stack="$(sed -n 's/^DBM_STACK=//p' "$ENV_FILE" | tail -n 1 | tr -d "\"'")"
  if [ -n "$env_stack" ]; then STACK="$env_stack"; fi
  [[ "$STACK" =~ ^[a-z][a-z0-9-]*$ ]] || die "Ungültiger Stack-Name: $STACK"
fi

# Image repository: ghcr.io/magicalwig34653/db-manager (the same name as in stack.yaml).
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"
# shellcheck source=changes.sh
. "$SCRIPT_DIR/changes.sh"
# shellcheck source=lock.sh
. "$SCRIPT_DIR/lock.sh"
IMAGE_BASE="$(stack_image_base)"
[ -n "$IMAGE_BASE" ] || die "Der ghcr.io-Image-Name lässt sich aus stack.yaml nicht lesen"
REPO="${IMAGE_BASE#ghcr.io/}"
env_tag() { local t; t="$(sed -n 's/^DBM_IMAGE_TAG=//p' "$ENV_FILE" | tail -n 1 | tr -d "\"'")"; printf '%s' "${t:-latest}"; }
CURRENT_TAG="$(env_tag)"
CURRENT_IMAGE="${IMAGE_BASE}:${CURRENT_TAG}"

step "Neuestes Image-Tag suchen"
TAG_FROM_LOOKUP=0
if [ -z "$TAG" ]; then
  find_newest_sha_tag; TAG_FROM_LOOKUP=1
else
  say "Der Tag stammt aus --tag: ${TAG}"
fi

NEW_IMAGE="${IMAGE_BASE}:${TAG}"
echo "Stack:     ${STACK}"
echo "Env-Datei: ${ENV_FILE}"
echo "Aktuell:   ${CURRENT_IMAGE}"
echo "Neu:       ${NEW_IMAGE}"

# Tag the app runs now (empty in a dry run or without the service).
LIVE_TAG=""
if [ "$DRY" = 0 ]; then LIVE_TAG="$(running_app_tag "${STACK}_app")"; fi
[ -z "$LIVE_TAG" ] || echo "Live:      ${STACK}_app läuft mit ${LIVE_TAG}"
if [ "$TAG" = "$CURRENT_TAG" ] && [ "$FORCE" = 0 ]; then
  if [ -n "$LIVE_TAG" ] && [ "$LIVE_TAG" != "$TAG" ]; then
    echo "Die Env-Datei nennt schon ${TAG}, ${STACK}_app läuft aber mit ${LIVE_TAG} (z. B. nach einem abgebrochenen Update). Das Update wird ausgeführt."
  else
    echo "Schon auf dem neuesten Tag. Nichts zu tun (mit --force trotzdem ausrollen)."
    exit 0
  fi
elif [ "$LIVE_TAG" = "$TAG" ] && [ "$FORCE" = 0 ]; then
  echo "${STACK}_app läuft bereits mit ${TAG}; nichts zu tun. Die Env-Datei nennt noch ${CURRENT_TAG}."
  echo "Zum Angleichen (mit erneuter Migration und Rollout): update.sh --tag ${TAG} --force"
  exit 0
fi

# Deployment lock: an existing one is explained; an orphaned one can be released after typing "freigeben" (never with
# --yes). Returns only when the lock was released, otherwise the run ends here, before anything is changed.
handle_existing_lock() {
  local answer
  lock_report update
  if [ "$LOCK_STATE" = orphan ]; then
    if [ "$YES" = 1 ]; then
      echo "Mit --yes wird keine Sperre freigegeben. Nach Prüfung: docker config rm ${LOCK_ID} (oder update.sh ohne --yes starten)."
    else
      printf 'Verwaiste Sperre %s jetzt freigeben? Zum Freigeben „freigeben“ eintippen, alles andere bricht ab: ' "$LOCK_ID"
      read -r answer || answer=""
      if [ "$answer" = freigeben ]; then
        # Removed by id: if the lock was replaced meanwhile, the new one stays.
        docker config rm "$LOCK_ID" >/dev/null || die "Freigabe fehlgeschlagen; die Sperre wurde inzwischen ersetzt oder entfernt. update.sh neu starten."
        say "Sperre ${LOCK_ID} freigegeben."
        return 0
      fi
    fi
  fi
  echo "Abgebrochen."
  exit 1
}
LOCK_HELD=0; LOCK_HANDED=0; TAG_WRITTEN=0; DEPLOYED=0
on_exit() {
  if [ "$TAG_WRITTEN" = 1 ] && [ "$DEPLOYED" = 0 ] && [ -f "${ENV_FILE}.bak" ]; then
    cat "${ENV_FILE}.bak" > "$ENV_FILE"
    echo "[$(elapsed)] Env-Datei aus ${ENV_FILE}.bak zurückgespielt (DBM_IMAGE_TAG=$(env_tag)); das Update ist nicht durchgelaufen. Ursache steht oben; nach der Korrektur update.sh erneut starten." >&2
  fi
  if [ "$LOCK_HELD" = 1 ] && [ "$LOCK_HANDED" = 0 ]; then lock_release_own || true; fi
}
if [ "$DRY" = 0 ]; then
  trap on_exit EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  if lock_read; then handle_existing_lock; fi
fi
# What is new: the change list the CI put into the new image (public registry, no GitHub token), from the running
# revision on (its label, else its sha- tag). Without a list the update goes on.
show_whats_new() {
  local config list running=""
  [ -n "${TOKEN:-}" ] || TOKEN="$(registry_token 2>/dev/null || true)"
  config="$(image_config_of "$TAG" 2>/dev/null || true)"
  if ! list="$(changes_from_config "$config")"; then
    echo "Was ist neu: keine Änderungsliste im Image ${NEW_IMAGE} (das Update geht trotzdem weiter)."
    return 0
  fi
  local from="${LIVE_TAG:-$CURRENT_TAG}"
  config="$(image_config_of "$from" 2>/dev/null || true)"
  running="$(revision_in_config "$config")"
  if [ -z "$running" ] && [[ "$from" =~ ^sha-[0-9a-f]{7,40}$ ]]; then running="${from#sha-}"; fi
  echo "Was ist neu (${from} -> ${TAG}):"
  print_changes "$list" "$running"
}
echo
show_whats_new || echo "Was ist neu: keine Änderungsliste im Image ${NEW_IMAGE} (das Update geht trotzdem weiter)."
echo

if [ "$DRY" = 1 ]; then
  echo "Trockenlauf: würde DBM_IMAGE_TAG=${TAG} setzen, die Migration ausführen und danach ${STACK}_app ausrollen."
  exit 0
fi

step "Bestätigen"
ASKED_AT=$(date +%s)
if [ "$YES" = 0 ]; then
  printf 'Ist die Datenbank gesichert? Mit dem Update fortfahren? [j/N] '
  read -r answer
  case "$answer" in y|Y|yes|j|J|ja) ;; *) echo "Abgebrochen."; exit 1 ;; esac
else
  say "Bestätigung übersprungen (--yes)."
fi

step "Deploy-Sperre nehmen und noch einmal prüfen"
if ! lock_acquire update.sh "$TAG"; then
  lock_read || die "Die Deploy-Sperre $(lock_name) ließ sich nicht anlegen: ${LOCK_ERR}"
  handle_existing_lock
  lock_acquire update.sh "$TAG" || die "Die Deploy-Sperre $(lock_name) ließ sich nach der Freigabe nicht anlegen: ${LOCK_ERR}"
fi
LOCK_HELD=1
say "Deploy-Sperre $(lock_name) gehalten."
# Things may have changed while the confirmation waited.
[ "$(env_tag)" = "$CURRENT_TAG" ] || die "Die Env-Datei wurde während der Bestätigung geändert: DBM_IMAGE_TAG ist jetzt $(env_tag) (vorher ${CURRENT_TAG}). Nichts geändert; update.sh neu starten."
LIVE_NOW="$(running_app_tag "${STACK}_app")"
if [ "$LIVE_NOW" = "$TAG" ] && [ "$LIVE_NOW" != "$LIVE_TAG" ] && [ "$FORCE" = 0 ]; then
  say "${STACK}_app läuft inzwischen bereits mit ${TAG} (ein anderer Deploy war schneller). Nichts geändert."
  exit 0
fi
if [ "$TAG_FROM_LOOKUP" = 1 ] && [ $(( $(date +%s) - ASKED_AT )) -ge "$RECHECK_AFTER" ]; then
  NEWEST="$(find_newest_sha_tag >/dev/null 2>&1 && printf '%s' "$TAG")" || NEWEST=""
  if [ -z "$NEWEST" ]; then say "Neuester Tag nach der Wartezeit nicht prüfbar (Registry); es bleibt bei ${TAG}."
  elif [ "$NEWEST" != "$TAG" ]; then die "Während der Bestätigung kam ein neuerer Tag: ${NEWEST} (bestätigt war ${TAG}). Nichts geändert; update.sh neu starten."
  else say "Nach der Wartezeit geprüft: ${TAG} ist weiter der neueste Tag."; fi
fi

step "Neues Tag in ${ENV_FILE} schreiben"
cp "$ENV_FILE" "${ENV_FILE}.bak"
TAG_WRITTEN=1
TMP="$(mktemp "${ENV_FILE}.XXXXXX")"
awk -v tag="$TAG" 'BEGIN{done=0} /^DBM_IMAGE_TAG=/ {print "DBM_IMAGE_TAG=" tag; done=1; next} {print} END{if(!done) print "DBM_IMAGE_TAG=" tag}' "$ENV_FILE" > "$TMP"
cat "$TMP" > "$ENV_FILE"; rm -f "$TMP"
say "DBM_IMAGE_TAG=${TAG} geschrieben (Sicherung: ${ENV_FILE}.bak)."

step "Migrieren und Rolling Update starten (scripts/swarm-deploy.sh)"
# Only the env file counts for the public URL; a PUBLIC_BASE_URL exported in the caller's shell (e.g. for another app) must not leak in.
unset PUBLIC_BASE_URL
set -a
# shellcheck disable=SC1090
. "$ENV_FILE"
set +a
export DBM_IMAGE_TAG="$TAG" STACK DBM_DEPLOY_LOCK_TOKEN="$LOCK_TOKEN"
# swarm-deploy.sh takes the lock over (same token) and releases it, or keeps it while a migration state is uncertain.
LOCK_HANDED=1
"$SCRIPT_DIR/../../scripts/swarm-deploy.sh" || die "scripts/swarm-deploy.sh ist gescheitert (Exit $?)."
DEPLOYED=1

step "Rollout abwarten und Ergebnis prüfen"
APP="${STACK}_app"
wait_for_rollout "$APP" "$WAIT_SECONDS"
# Rotated secrets: remove the old ones only now, after the rollout succeeded (settings.sh noted them).
sec_retire_run "$ENV_FILE" "$STACK"
docker service ps "$APP" --filter desired-state=running --format 'table {{.Name}}\t{{.Node}}\t{{.Image}}\t{{.CurrentState}}'

# The ingress port is reachable on the manager itself; localhost is part of the default DBM_ALLOWED_HOSTS.
BASE_URL="http://127.0.0.1:${DBM_PORT:-8080}"
if ready_out="$(curl -fsS "${BASE_URL}/readyz" 2>&1)"; then say "GET ${BASE_URL}/readyz -> $ready_out"
else say "Achtung: ${BASE_URL}/readyz antwortet nicht (DBM_ALLOWED_HOSTS ohne localhost oder Zustandsdatenbank prüfen; oben ist der Dienst als bereit gemeldet)."; fi
say "Fertig nach $(elapsed)."
