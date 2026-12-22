#!/usr/bin/env bash
# Run from a manager. A Swarm config provides a cross-host deployment mutex.
set -euo pipefail
cd "$(dirname "$0")/../deploy/swarm"
STACK=${STACK:-dbmanager}
[[ "$STACK" =~ ^[a-z][a-z0-9-]*$ ]] || exit 2
# shellcheck source=../deploy/swarm/lock.sh
. ./lock.sh
lock=$(lock_name)
# deploy/swarm/update.sh takes the lock before it writes the tag and hands it over with DBM_DEPLOY_LOCK_TOKEN.
if [[ -n "${DBM_DEPLOY_LOCK_TOKEN:-}" ]]; then
  if ! lock_read || [[ "$LOCK_SEEN_TOKEN" != "$DBM_DEPLOY_LOCK_TOKEN" ]]; then
    echo "Deploy-Sperre $lock gehört nicht diesem Lauf (Übergabe von update.sh fehlgeschlagen); nichts geändert." >&2
    exit 2
  fi
elif ! lock_acquire swarm-deploy.sh "${DBM_IMAGE_TAG:-latest}"; then
  if lock_read; then lock_report >&2; else echo "Deploy-Sperre $lock konnte nicht angelegt werden: $LOCK_ERR" >&2; fi
  exit 1
fi
migration_running=0
# German explanation of a failed migration: what happened, the last log lines, and the next step.
migration_failed_report() { # TASK-ID
  local task="$1" lines
  lines=$(docker service logs --tail 60 --no-task-ids "${STACK}_migrate" 2>&1 | grep -iE 'denied|access|error|fehler|fatal|refused|unknown|timed out|connect' | tail -n 3 || true)
  {
    echo "Die Datenbank-Migration ist fehlgeschlagen (Task $task). Es wurde nichts ausgerollt, die laufende Version bleibt unverändert."
    [[ -z "$lines" ]] || { echo "Letzte Zeilen der Migration:"; printf '%s\n' "$lines" | sed 's/^/  /'; }
    echo "Meist stimmt der Datenbank-Zugang nicht (Passwort, Host, Benutzerrechte) oder die Datenbank ist nicht erreichbar."
    echo "Nächster Schritt: Passwort im Datenbankserver und im Secret auf denselben Wert bringen (ALTER USER ... IDENTIFIED BY ...;"
    echo "deploy/swarm/settings.sh --secret DB_MIGRATE_PASSWORD legt das Secret neu an), dann deploy/swarm/update.sh erneut starten."
  } >&2
}
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/${STACK}-deploy.XXXXXX")
placement_overlay="$work_dir/placement.yaml"
cleanup() {
  rm -rf "$work_dir"
  if [[ $migration_running == 1 ]]; then
    echo "Migration state uncertain; deployment lock retained: $lock. Inspect task before manually removing lock." >&2
  else
    docker config rm "$lock" >/dev/null
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
image=ghcr.io/magicalwig34653/db-manager:${DBM_IMAGE_TAG:-latest}
# Swarm configs are immutable: the content hash in the name lets a changed file roll out.
HEALTHCHECK_HASH=$(cksum < healthcheck.sh | cut -d' ' -f1); export HEALTHCHECK_HASH
if [[ -n "${DB_CA_FILE:-}" ]]; then DB_CA_HASH=$(cksum < "$DB_CA_FILE" | cut -d' ' -f1); export DB_CA_HASH; fi
compose_args=(-c stack.yaml)
migrate_args=(-c stack.state.yaml)
services=(app)
# The external MariaDB for the server state is optional: only with DB_HOST (needs the state secrets, see stack.state.yaml).
if [[ -n "${DB_HOST:-}" ]]; then
  compose_args+=(-c stack.state.yaml -c stack.state-app.yaml); services+=(migrate)
  if [[ -n "${DB_CA_FILE:-}" ]]; then
    compose_args+=(-c stack.state-ca.yaml -c stack.state-app-ca.yaml); migrate_args+=(-c stack.state-ca.yaml)
  fi
fi
# Optional placement (PLACEMENT_CONSTRAINTS, PLACEMENT_PREFERENCES, EXCLUDE_LABEL): see placement.sh.
# shellcheck source=../deploy/swarm/placement.sh
. ./placement.sh
rc=0; placement_prepare "$placement_overlay" "${services[@]}" || rc=$?
case $rc in 0) compose_args+=(-c "$placement_overlay") ;; 1) ;; *) exit 2 ;; esac
# Extra stack files (e.g. a test override) may be passed as space-separated STACK_EXTRA_FILES.
for f in ${STACK_EXTRA_FILES:-}; do compose_args+=(-c "$f"); done
if [[ -z "${DB_HOST:-}" ]]; then
  docker stack deploy --resolve-image never "${compose_args[@]}" "$STACK"
  # A migrate service left over from an earlier state configuration is removed: stack deploy does not prune.
  if docker service inspect "${STACK}_migrate" >/dev/null 2>&1; then docker service rm "${STACK}_migrate" >/dev/null; fi
  echo "Rollout started. Check health before accepting it."
  exit 0
fi
# Only the migrate service first (stack deploy does not prune, so a running app stays as it is).
rc=0; placement_prepare "$work_dir/placement-migrate.yaml" migrate || rc=$?
case $rc in 0) migrate_args+=(-c "$work_dir/placement-migrate.yaml") ;; 1) ;; *) exit 2 ;; esac
docker stack deploy --resolve-image never "${migrate_args[@]}" "$STACK"
old_tasks=$(docker service ps --no-trunc --format '{{.ID}}' "${STACK}_migrate")
docker service scale "${STACK}_migrate=0" >/dev/null
migration_running=1
docker service update --detach --image "$image" --force --replicas 1 "${STACK}_migrate" >/dev/null
for ((i=0; i<120; i++)); do
  task=''
  while IFS= read -r candidate; do
    if ! grep -Fxq "$candidate" <<< "$old_tasks"; then task=$candidate; break; fi
  done < <(docker service ps --no-trunc --format '{{.ID}}' "${STACK}_migrate")
  if [[ -z "$task" ]]; then sleep 2; continue; fi
  state=$(docker inspect --format '{{.Status.State}}' "$task")
  case "$state" in
    complete) migration_running=0; break ;;
    failed|rejected) migration_running=0; migration_failed_report "$task"; exit 1 ;;
  esac
  sleep 2
done
[[ $i -lt 120 ]] || { echo 'Die Migration wurde nach 4 Minuten nicht fertig. Prüfen: docker service ps --no-trunc '"${STACK}_migrate"'; danach deploy/swarm/update.sh erneut starten.' >&2; exit 1; }
docker stack deploy --resolve-image never "${compose_args[@]}" "$STACK"
echo "Migration complete; rollout started. Check health before accepting rollout."
