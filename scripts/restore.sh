#!/usr/bin/env bash
# Restore Tierlist.fm's whole state (its database) from one backup, replacing
# everything in it (backup contract v1, section 5).
#   scripts/restore.sh                     the newest backup (not a pre-restore one)
#   scripts/restore.sh latest --yes        same, without asking (for scripts)
#   scripts/restore.sh tierlist.fm-20261121-030000.tar.gz
#   scripts/restore.sh daily/yt-20261011.sql.gz      an older-format backup
#   scripts/restore.sh --list              list the backups, newest first
# A backup is named relative to BACKUP_LOCATION (a path inside it works too).
# What it does: checks the backup (loads it into a scratch database - a broken
# one changes nothing) and asks; stops the backend; the backup service's
# `backup restore` takes a safety backup of the current data
# (tierlist.fm-pre-restore-<time>.tar.gz, so the restore can itself be undone),
# swaps the restored database in and checks it, rolling back on a failure;
# then starts the backend again. On a new machine it starts the db by itself.
set -euo pipefail
source "$(dirname "$0")/common.sh"

usage() { sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'; }

name="" yes=false list=false
while [ $# -gt 0 ]; do
  case "$1" in
    -y|--yes) yes=true; shift ;;
    -l|--list) list=true; shift ;;
    -h|--help) usage; exit 0 ;;
    -*) die "Unknown option: $1 (see scripts/restore.sh --help)" ;;
    *) [ -z "$name" ] || die "One backup at a time (got '$name' and '$1')"; name="$1"; shift ;;
  esac
done
[ "${RESTORE_CONFIRM:-}" = "$project" ] && yes=true   # the older way to say --yes

# user_rows in a backup's manifest; empty when unknown (older formats, unreadable).
user_rows() {
  tar -xzOf "$backups/$1" backup-info.txt 2>/dev/null | sed -n 's/^user_rows=\([0-9][0-9]*\)$/\1/p' || true
}

# --- The db must be up (on a new machine: start just the db) -------------------
if [ -z "$(running db)" ]; then
  log "==> The db of project '$project' isn't running - starting it"
  "${compose[@]}" up -d --wait db >&2
fi

if $list; then
  backup_cmd list | while IFS=$'\t' read -r n size created tag; do
    printf '  %s  %8s  %s%s\n' "$created" "$size" "$n" "${tag:+  [$tag]}"
  done
  exit 0
fi

# --- Which backup: a name in BACKUP_LOCATION, a path to one, or latest ----------
if [ -z "$name" ] || [ "$name" = latest ]; then
  list="$(backup_cmd list)" || die "Could not list the backups"
  name="$(awk -F'\t' '$4 != "pre-restore" && !found { print $1; found = 1 }' <<<"$list")"
  [ -n "$name" ] || die "No backups in $backups (BACKUP_LOCATION)"
  # Section 5, step 0: an empty "latest" is not restored over a backup with data.
  if [ "$(user_rows "$name")" = 0 ]; then
    while IFS=$'\t' read -r other _ _ tag; do
      [ "$tag" != pre-restore ] && [ "$other" != "$name" ] || continue
      [ "$(user_rows "$other")" != 0 ] || continue
      log "!! latest ($name) has no user data; the newest backup with data is $other - restore it by name"
      exit 2
    done <<<"$list"
  fi
elif [ -e "$name" ]; then
  abs="$(readlink -f "$name")"; dir="$(readlink -f "$backups")"
  case "$abs" in
    "$dir"/*) name="${abs#"$dir"/}" ;;
    *) die "$name is not in $backups (BACKUP_LOCATION) - copy it there first" ;;
  esac
fi

# --- 1. Verify (nothing changes if this fails) -------------------------------------
log "==> Checking $name"
backup_cmd verify "$name" || { code=$?; log "!! $name did not pass the check - nothing was changed"; exit "$code"; }

# --- 2. Confirm ----------------------------------------------------------------------
cat >&2 <<INFO

  Restore project '$project' from $backups/$name
  This REPLACES ALL DATA in the database. A safety backup of the current data
  is taken first. The backend restarts, so everyone is logged out.

INFO
if ! $yes; then
  [ -t 0 ] || die "Not a terminal - pass --yes to restore without asking"
  read -r -p "Restore? [y/N] " answer
  case "$answer" in [yY]|[yY][eE][sS]) ;; *) echo "Aborted - nothing was changed." >&2; exit 1 ;; esac
fi

# --- 3. Stop the services that write (the ones that run) ---------------------------
stopped=()
for s in $(stop_services); do
  if [ -n "$(running "$s")" ]; then stopped+=("$s"); fi
done
restart() {
  [ ${#stopped[@]} -gt 0 ] || return 0
  log "==> Starting ${stopped[*]} again"
  if docker compose start --help 2>/dev/null | grep -q -- '--wait'; then
    "${compose[@]}" start --wait --wait-timeout 300 "${stopped[@]}" >&2 \
      || log "!! ${stopped[*]} didn't come up healthy - check: docker compose logs ${stopped[*]}"
  else
    "${compose[@]}" start "${stopped[@]}" >&2
  fi
  stopped=()
}
trap restart EXIT
if [ ${#stopped[@]} -gt 0 ]; then
  log "==> Stopping ${stopped[*]}"
  "${compose[@]}" stop "${stopped[@]}" >&2
fi

# --- 4. Restore (the db stays up) ------------------------------------------------------
set +e
safety="$(backup_cmd restore "$name" | tail -1)"   # pipefail: backup's exit code
code=$?
set -e

# --- 5. Start them again ---------------------------------------------------------------
restart

case "$code" in
  0) log "==> Restored project '$project' from $name"
     [ -z "$safety" ] || log "    Undo with: scripts/restore.sh $safety"
     [ -n "$(running backend)" ] || log "    The app isn't running - start it: docker compose up -d"
     [ -z "$safety" ] || echo "$safety" ;;
  4) log "!! The restore failed and was rolled back - the old data is in place${safety:+ (safety backup: $safety)}"; exit 4 ;;
  3) log "!! $name did not pass the check - nothing was changed"; exit 3 ;;
  *) log "!! The restore failed (exit $code) - see the messages above"; exit 1 ;;
esac
