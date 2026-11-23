#!/usr/bin/env bash
# Take a backup of everything Tierlist.fm keeps, now, while it runs: the backup
# service's `backup create` (backup contract v1) - a plain-SQL pg_dump of the
# `db` service in one archive (the database is the app's whole state - there are
# no uploaded files):
#   <BACKUP_LOCATION>/tierlist.fm-[<tag>-]YYYYmmdd-HHMMSS.tar.gz    (default ./backups)
# pg_dump reads one consistent snapshot, so no downtime.
#   scripts/backup.sh                 prints the new archive's name on the last line
#   scripts/backup.sh --tag <tag>     tierlist.fm-<tag>-<time>.tar.gz, never thinned out
# Restore one with scripts/restore.sh [name|latest]. Not in it: .env (secrets).
set -euo pipefail
source "$(dirname "$0")/common.sh"

args=()
while [ $# -gt 0 ]; do
  case "$1" in
    --tag) args+=(--tag "${2:?--tag needs a name}"); shift 2 ;;
    -h|--help) sed -n '2,11p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "Unknown argument: $1 (see scripts/backup.sh --help)" ;;
  esac
done

if [ -z "$(running db)" ]; then
  die "The db of project '$project' is not running - nothing to back up.
   Start it first: docker compose up -d db"
fi
# A folder Docker creates for the bind mount is root's; make it as you.
mkdir -p "$backups"

log "==> Backing up project '$project' into $backups"
backup_cmd create "${args[@]}"
