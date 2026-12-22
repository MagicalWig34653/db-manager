#!/usr/bin/env bash
# Deployment lock for scripts/swarm-deploy.sh and deploy/swarm/update.sh. Source this file, do not execute it.
# The lock is the Swarm config <STACK>_deployment-lock: it can be created only once in the cluster, so it is a mutex
# across all managers. Labels name the holder (tool, host, user, pid, tag) and a token, so a second run can say who
# holds it and since when (CreatedAt), and update.sh can hand its lock over to swarm-deploy.sh (DBM_DEPLOY_LOCK_TOKEN).
# A lock without labels comes from an older script version.
# Expects STACK. Works with bash 3.2.

LOCK_ORPHAN_AFTER="${LOCK_ORPHAN_AFTER:-900}"   # seconds: a lock of another host counts as orphaned only when older

lock_name() { printf '%s_deployment-lock' "$STACK"; }
lock_host() { hostname 2>/dev/null || uname -n; }

# lock_acquire TOOL TAG: creates the lock; sets LOCK_TOKEN. Fails (docker error in LOCK_ERR) when it exists.
lock_acquire() {
  local host user
  host="$(lock_host)"; user="$(id -un 2>/dev/null || echo unknown)"
  LOCK_TOKEN="$(date +%s)-$$-${RANDOM}${RANDOM}"
  LOCK_ERR="$(printf 'deployment in progress: %s on %s by %s (pid %s, tag %s)\n' "$1" "$host" "$user" "$$" "${2:-}" \
    | docker config create --label "dbmanager.lock.tool=$1" --label "dbmanager.lock.host=$host" --label "dbmanager.lock.user=$user" \
      --label "dbmanager.lock.pid=$$" --label "dbmanager.lock.tag=${2:-}" --label "dbmanager.lock.token=$LOCK_TOKEN" "$(lock_name)" - 2>&1 >/dev/null)"
}

# lock_read: sets LOCK_ID, LOCK_CREATED (epoch), LOCK_TOOL, LOCK_HOST, LOCK_USER, LOCK_PID, LOCK_TAG, LOCK_SEEN_TOKEN.
# Fails when there is no lock.
lock_read() {
  local out l='{{index .Spec.Labels'
  out="$(docker config inspect --format "{{.ID}}|{{.CreatedAt.Unix}}|$l \"dbmanager.lock.tool\"}}|$l \"dbmanager.lock.host\"}}|$l \"dbmanager.lock.user\"}}|$l \"dbmanager.lock.pid\"}}|$l \"dbmanager.lock.tag\"}}|$l \"dbmanager.lock.token\"}}" "$(lock_name)" 2>/dev/null)" || return 1
  [ -n "$out" ] || return 1
  out="${out//<no value>/}"   # a missing label prints "<no value>" in some docker versions
  IFS='|' read -r LOCK_ID LOCK_CREATED LOCK_TOOL LOCK_HOST LOCK_USER LOCK_PID LOCK_TAG LOCK_SEEN_TOKEN <<EOF
$out
EOF
}

# lock_release_own: removes the lock only when it is the one this run created (same token).
lock_release_own() {
  lock_read || return 0
  [ -n "${LOCK_TOKEN:-}" ] && [ "$LOCK_SEEN_TOKEN" = "$LOCK_TOKEN" ] || return 0
  docker config rm "$LOCK_ID" >/dev/null
}

# Newest task of <STACK>_migrate as "state id" (empty when there is none).
lock_migration_state() {
  local ids
  ids="$(docker service ps --no-trunc --format '{{.ID}}' "${STACK}_migrate" 2>/dev/null)" || return 0
  [ -n "$ids" ] || return 0
  # shellcheck disable=SC2086  # one argument per task id
  docker inspect --format '{{.CreatedAt.Unix}} {{.Status.State}} {{.ID}}' $ids 2>/dev/null | sort -n | tail -n 1 | cut -d' ' -f2,3 || true
}

lock_time() { date -d "@$1" '+%d.%m.%Y %H:%M:%S %Z' 2>/dev/null || date -r "$1" '+%d.%m.%Y %H:%M:%S %Z'; }
lock_age() { local m=$(( ($(date +%s) - $1) / 60 )); if [ "$m" -lt 120 ]; then printf '%d min' "$m"; else printf '%d h %d min' $((m / 60)) $((m % 60)); fi; }

# lock_assess (after lock_read): sets LOCK_STATE to busy | orphan | migration_failed and LOCK_REASON (German).
# Orphaned means: no migration task runs, no rollout of <STACK>_app runs, and the holder is gone
# (its process on this host has ended, or the lock of another or unknown host is older than LOCK_ORPHAN_AFTER).
lock_assess() {
  local mig state id ustate age
  mig="$(lock_migration_state)"; state="${mig%% *}"; id="${mig#* }"
  case "$state" in
    new|allocated|pending|assigned|accepted|preparing|ready|starting|running)
      LOCK_STATE=busy; LOCK_REASON="Die Migration läuft (Task ${id}, Zustand ${state})."; return ;;
    failed|rejected|orphaned)
      LOCK_STATE=migration_failed; LOCK_REASON="Die letzte Migration endete mit „${state}“ (Task ${id}); das Schema kann teilweise geändert sein."; return ;;
  esac
  ustate="$(docker service inspect --format '{{if .UpdateStatus}}{{.UpdateStatus.State}}{{end}}' "${STACK}_app" 2>/dev/null || true)"
  case "$ustate" in
    updating|rollback_started)
      LOCK_STATE=busy; LOCK_REASON="Das Rolling Update von ${STACK}_app läuft (${ustate})."; return ;;
  esac
  age=$(( $(date +%s) - ${LOCK_CREATED:-0} ))
  if [ -n "$LOCK_HOST" ] && [ "$LOCK_HOST" = "$(lock_host)" ] && [ -n "$LOCK_PID" ]; then
    if kill -0 "$LOCK_PID" 2>/dev/null; then
      LOCK_STATE=busy; LOCK_REASON="Der Prozess ${LOCK_PID} (${LOCK_TOOL:-?}) läuft auf diesem Rechner noch."
    else
      LOCK_STATE=orphan; LOCK_REASON="Der Prozess ${LOCK_PID} (${LOCK_TOOL:-?}) auf diesem Rechner ist beendet; keine Migration und kein Rollout laufen."
    fi
    return
  fi
  if [ "$age" -lt "$LOCK_ORPHAN_AFTER" ]; then
    LOCK_STATE=busy; LOCK_REASON="Die Sperre ist jünger als $((LOCK_ORPHAN_AFTER / 60)) min; der Halter kann noch arbeiten (anderer Rechner oder unbekannt, nicht prüfbar)."
  else
    LOCK_STATE=orphan; LOCK_REASON="Älter als $((LOCK_ORPHAN_AFTER / 60)) min, keine Migration und kein Rollout laufen."
  fi
}

# lock_report MODE (after lock_read): explains the existing lock and what to do; also runs lock_assess.
# MODE update: update.sh offers the guided release itself; MODE plain: only the commands.
lock_report() {
  local holder
  lock_assess
  if [ -n "$LOCK_TOOL" ]; then
    holder="${LOCK_TOOL} auf ${LOCK_HOST:-?} durch ${LOCK_USER:-?} (PID ${LOCK_PID:-?}, Tag ${LOCK_TAG:-?})"
  else
    holder="unbekannt (Sperre ohne Angaben, von einer älteren Skriptversion)"
  fi
  echo "Deploy-Sperre $(lock_name) besteht bereits, ein anderer Deploy hält sie oder hielt sie."
  echo "  Gesetzt von: ${holder}"
  echo "  Seit:        $(lock_time "${LOCK_CREATED:-0}") (vor $(lock_age "${LOCK_CREATED:-0}"))"
  echo "  Zustand:     ${LOCK_REASON}"
  echo "  Nichts wurde geändert (Env-Datei und Dienste unverändert)."
  case "$LOCK_STATE" in
    busy)
      echo "Was tun: warten, bis der andere Deploy fertig ist, dann erneut starten. Ansehen: docker service ps ${STACK}_migrate; docker service ps ${STACK}_app" ;;
    migration_failed)
      echo "Was tun: Migration prüfen (docker service ps --no-trunc ${STACK}_migrate; docker inspect <Task>), Schema bewerten (docs/BETRIEB.md, Start und Migration)."
      echo "         Erst danach die Sperre freigeben: docker config rm ${LOCK_ID}" ;;
    orphan)
      if [ "${1:-plain}" = update ]; then
        echo "Was tun: Die Sperre sieht verwaist aus. update.sh bietet die Freigabe an (nicht mit --yes)."
      else
        echo "Was tun: Die Sperre sieht verwaist aus. Freigeben mit deploy/swarm/update.sh (fragt nach) oder nach Prüfung: docker config rm ${LOCK_ID}"
      fi ;;
  esac
}
