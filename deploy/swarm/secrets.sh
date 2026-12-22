#!/usr/bin/env bash
# Shared helpers for secrets and the completeness check (setup.sh, settings.sh, update.sh). Source this file.
# Secrets are typed in directly (hidden or via stdin) and the script creates the Swarm secret itself; a change creates
# a new secret with a versioned name (name_v2, name_v3 ...) and the old one is removed only after a successful rollout
# (sec_retire_run). Values never appear in arguments, files or output.

_sec_say() { if declare -F say >/dev/null 2>&1; then say "$*"; else printf '%s\n' "$*"; fi; }

# Default env file: .env in the repository root. An older deploy/swarm/stack.env is still read while there is no .env;
# env_default_note then explains how to move it. Prints the path.
env_default_file() { # WURZEL
  if [ ! -f "$1/.env" ] && [ -f "$1/deploy/swarm/stack.env" ]; then printf '%s' "$1/deploy/swarm/stack.env"; else printf '%s' "$1/.env"; fi
}
env_default_note() { # ROOT FILE -> hint on stderr when FILE is the old stack.env
  [ "$2" = "$1/deploy/swarm/stack.env" ] || return 0
  [ ! -f "$1/.env" ] || return 0
  printf '%s\n' "Hinweis: Alte Env-Datei $2 wird gelesen. Bitte umziehen: mv $2 $1/.env (Vorlage: $1/.env.example)." >&2
}

# Next free versioned name: dbmanager_db_password -> dbmanager_db_password_v2 -> dbmanager_db_password_v3.
sec_next_name() {
  local n="$1" base ver
  if [[ $n =~ ^(.*)_v([0-9]+)$ ]]; then base="${BASH_REMATCH[1]}"; ver=$((BASH_REMATCH[2] + 1)); else base="$n"; ver=2; fi
  while docker secret inspect "${base}_v${ver}" >/dev/null 2>&1; do ver=$((ver + 1)); done
  printf '%s_v%s' "$base" "$ver"
}

# Random values for keys nobody is asked for.
sec_random_hex() { openssl rand -hex 32; }
sec_random_b64() { openssl rand -base64 32 | tr -d '\n'; }

# List of secrets to remove after a successful rollout (names only, never values), next to the env file.
sec_retire_add() { # ENV_FILE NAME
  local list="$1.retire"
  if [ -f "$list" ] && grep -qxF -- "$2" "$list"; then return 0; fi
  ( umask 077; printf '%s\n' "$2" >> "$list" )
}
# True while a running task of a service of the stack still mounts the secret (old replicas during the rolling
# update, rollback target): it must not be removed then.
sec_in_use_by_tasks() { # STACK NAME
  local svc t
  for svc in $(docker service ls --filter "name=${1}_" --format '{{.Name}}' 2>/dev/null); do
    for t in $(docker service ps "$svc" --filter desired-state=running -q 2>/dev/null); do
      if docker inspect --format '{{range .Spec.ContainerSpec.Secrets}}{{.SecretName}} {{end}}' "$t" 2>/dev/null | grep -qw -- "$2"; then return 0; fi
    done
  done
  return 1
}
# Removes the noted secrets that no env variable names any more and no running task carries (with STACK: waits up to
# SEC_RETIRE_WAIT seconds, default 180, for the rolling update to end). A secret still in use stays noted; a failure
# is not fatal.
sec_retire_run() { # ENV_FILE [STACK]
  local env="$1" stack="${2:-}" list="$1.retire" name keep="" kept=0 waited limit="${SEC_RETIRE_WAIT:-180}"
  [ -s "$list" ] || return 0
  while IFS= read -r name || [ -n "$name" ]; do
    [ -n "$name" ] || continue
    if grep -qE "^[A-Z0-9_]*_SECRET=[\"']?${name}[\"']?\$" "$env" 2>/dev/null; then
      continue # still in use (e.g. after a restored update): neither remove nor keep noted
    fi
    if ! docker secret inspect "$name" >/dev/null 2>&1; then continue; fi
    waited=0
    while [ -n "$stack" ] && sec_in_use_by_tasks "$stack" "$name" && [ "$waited" -lt "$limit" ]; do sleep 3; waited=$((waited + 3)); done
    if { [ -z "$stack" ] || ! sec_in_use_by_tasks "$stack" "$name"; } && docker secret rm "$name" >/dev/null 2>&1; then
      _sec_say "Altes Secret '$name' entfernt."
    else
      _sec_say "Altes Secret '$name' ist noch in Benutzung und bleibt vorerst bestehen (wird beim nächsten Update erneut versucht)."
      keep+="$name"$'\n'; kept=1
    fi
  done < "$list"
  if [ "$kept" = 1 ]; then printf '%s' "$keep" > "$list"; else : > "$list"; fi
  return 0
}

# Value of a variable from the env file (without quotes; empty when missing or commented out).
env_file_value() { # DATEI KEY
  sed -n "s/^$2=//p" "$1" | tail -n 1 | tr -d "\"'\r"
}

# Completeness of the env file: says in German what is missing and what to do. Returns 1 on gaps, else 0 without output.
env_incomplete_report() { # DATEI
  local f="$1" missing="" k verb
  [ -f "$f" ] || { printf 'Einrichtung unvollständig (Env-Datei %s fehlt): zuerst deploy/swarm/setup.sh ausführen.\n' "$f" >&2; return 1; }
  _need() { for k in "$@"; do [ -n "$(env_file_value "$f" "$k")" ] || missing+="${missing:+, }$k"; done; }
  if [ -n "$(env_file_value "$f" DB_HOST)" ]; then _need DB_NAME DB_USER; fi
  if [ -n "$(env_file_value "$f" DB_CA_FILE)" ]; then _need DB_HOST; fi
  unset -f _need
  [ -z "$missing" ] && return 0
  verb=fehlt; case "$missing" in *,*) verb=fehlen ;; esac
  printf 'Einrichtung unvollständig (%s %s in %s): zuerst deploy/swarm/setup.sh ausführen, es übernimmt die vorhandenen Werte und ergänzt die fehlenden.\n' "$missing" "$verb" "$f" >&2
  return 1
}

# Missing Swarm secrets named by the env file (or the default names). Needs docker on a manager.
env_missing_secrets_report() { # DATEI
  local f="$1" pair var def name missing=""
  local pairs="BOOTSTRAP_TOKEN_SECRET:dbmanager_bootstrap_token"
  if [ -n "$(env_file_value "$f" DB_HOST)" ]; then
    pairs+=" DB_PASSWORD_SECRET:dbmanager_db_password DB_MIGRATE_PASSWORD_SECRET:dbmanager_db_migrate_password STATE_SERVER_KEY_SECRET:dbmanager_state_server_key"
  fi
  for pair in $pairs; do
    var="${pair%%:*}"; def="${pair#*:}"; name="$(env_file_value "$f" "$var")"; name="${name:-$def}"
    docker secret inspect "$name" >/dev/null 2>&1 || missing+="${missing:+, }$name"
  done
  [ -z "$missing" ] && return 0
  printf 'Einrichtung unvollständig (Swarm-Secret %s fehlt): zuerst deploy/swarm/setup.sh ausführen, es legt fehlende Secrets an (Werte werden verdeckt abgefragt, Zufallsschlüssel entstehen selbst).\n' "$missing" >&2
  return 1
}

# Check the value after "--option": without one a German message instead of "parameter null or not set".
need_value() { # OPTION [WERT...]  (Aufruf: need_value "$@" im case-Zweig)
  if [ $# -lt 2 ] || [ -z "${2:-}" ]; then
    printf 'Fehler: %s braucht einen Wert (siehe --help).\n' "$1" >&2
    exit 64
  fi
}
