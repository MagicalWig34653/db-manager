#!/usr/bin/env bash
# Shows what is new in an image: the change list written by scripts/image-changes.sh, which the Docker workflow puts into
# the image label org.dbmanager.changes (gzip + base64). Source this file, do not execute it. Pure text in, text out
# (no registry access), so other deploy scripts can reuse it: read the image config however they like, then call
# changes_from_config and print_changes. Needs awk, base64 and gzip.

CHANGES_LABEL="${CHANGES_LABEL:-org.dbmanager.changes}"
CHANGES_SHOW_MAX="${CHANGES_SHOW_MAX:-40}"

# changes_from_config CONFIG_JSON: prints the change list (Markdown) from the label; returns 1 when there is none.
changes_from_config() {
  local value
  value="$(printf '%s' "$1" | tr -d '\n ' | grep -o "\"${CHANGES_LABEL//./\\.}\":\"[A-Za-z0-9+/=]*\"" | head -n 1 | sed 's/.*:"\(.*\)"$/\1/' || true)"
  [ -n "$value" ] || return 1
  printf '%s' "$value" | base64 -d 2>/dev/null | gzip -dc 2>/dev/null | grep -q '^# ' || return 1
  printf '%s' "$value" | base64 -d | gzip -dc
}

# print_changes LIST RUNNING_REVISION: prints the bullets of all commits after the running revision (a commit prefix,
# empty when unknown), newest first, at most CHANGES_SHOW_MAX.
print_changes() {
  printf '%s\n' "$1" | awk -v cur="$2" -v max="$CHANGES_SHOW_MAX" '
    function hit(s) { return cur != "" && index(s, cur) == 1 }
    /^## [0-9a-f]+ / { if (hit($2)) { found = 1; exit } sha = substr($2, 1, 7); next }
    /^<!-- skip [0-9a-f]+ -->/ { if (hit($3)) { found = 1; exit } next }
    /^- / { total++; if (total <= max) line[total] = "  " $0 " (" sha ")"; next }
    END {
      if (cur == "") print "  Laufende Revision unbekannt; hier die neuesten Einträge der Liste:"
      else if (!found) print "  Laufende Revision " substr(cur, 1, 7) " steht nicht in der Liste (älter als die Liste); hier die neuesten Einträge:"
      if (total == 0) { print "  - keine für Nutzer sichtbaren Änderungen (nur Tests, CI, Doku oder Merges)"; exit }
      for (i = 1; i <= total && i <= max; i++) print line[i]
      if (total > max) print "  - … und " (total - max) " weitere"
    }'
}
