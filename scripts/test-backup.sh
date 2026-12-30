#!/usr/bin/env bash
# Tests for backup/backup and scripts/restore.sh with stub psql / pg_dump / docker and fake
# archives in a temporary folder; no Docker or database.   scripts/test-backup.sh
# Needs GNU date, tar and flock.
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d)" || exit 1
trap 'rm -rf "${TMP:?}"' EXIT
DIR="$TMP/backups" DBS="$TMP/dbs" BIN="$TMP/bin"
mkdir -p "$BIN"
FAILED=0

# A "database" is a file holding its dump.
cat > "$BIN/psql" <<'STUB'
#!/usr/bin/env bash
: "${DBS:?}"
db="" sql="" file=""
while [ $# -gt 0 ]; do
  case "$1" in
    -d) db="$2"; shift ;;
    -c) sql+="$2"$'\n'; shift ;;
    -f) file="$2"; shift ;;
    -F) shift ;;
  esac
  shift
done
[ -z "$file" ] || { cp "$file" "$DBS/$db"; exit; }
[ -n "$sql" ] || sql="$(cat)"
rows() { awk '/^COPY public\.app_user / { i = 1; next } $0 == "\\." { i = 0 } i { n++ } END { print n + 0 }' "$DBS/$db"; }
while IFS= read -r q; do
  case "$q" in
    *"FROM pg_database"*) [ -z "${FAIL_QUERY:-}" ] || exit 2
      n="${q#*datname = \'}"; [ ! -e "$DBS/${n%%\'*}" ] || echo 1 ;;
    "CREATE DATABASE "*) n="${q#*\"}"; : > "$DBS/${n%\"*}" ;;
    "DROP DATABASE "*) n="${q#*\"}"; n="${n%%\"*}"; rm -f "${DBS:?}/${n:?}" ;;
    "ALTER DATABASE "*" RENAME TO "*) IFS='"' read -r _ from _ to _ <<<"$q"; mv "$DBS/$from" "$DBS/$to" || exit 3 ;;
    *to_regclass*) echo t ;;
    "SELECT 1, count(*) FROM "*) awk '/^COPY / { n = 0; i = 1; next } i && $0 == "\\." { print ++t, n; i = 0; next } i { n++ }' "$DBS/$db" ;;
    *"count(*) FROM public.app_user"*) rows ;;
  esac
done <<<"$sql"
STUB
cat > "$BIN/pg_dump" <<'STUB'
#!/usr/bin/env bash
while [ $# -gt 0 ]; do case "$1" in -d) db="$2"; shift ;; -f) out="$2"; shift ;; esac; shift; done
[ -z "${FAIL_DUMP:-}" ] || { echo "partial" > "$out"; exit 1; }
cp "$DBS/$db" "$out"
STUB
printf '#!/bin/sh\nexit 0\n' > "$BIN/pg_isready"
# docker compose, as far as restore.sh uses it; `run ... backup backup <cmd>` runs the script.
cat > "$BIN/docker" <<'STUB'
#!/usr/bin/env bash
echo "$*" >> "$DOCKER_LOG"
while [ $# -gt 0 ]; do
  case "$1" in
    ps) echo id; exit ;;
    run) while [ "$1" != backup ]; do shift; done; shift 2; exec bash "$BACKUP" "$@" ;;
  esac
  shift
done
STUB
chmod +x "$BIN"/*
export PATH="$BIN:$PATH" DBS BACKUP_DIR="$DIR" BACKUP_LOCATION="$DIR" DOCKER_LOG="$TMP/docker.log" BACKUP="$ROOT/backup/backup"
unset BACKUP_KEEP_LAST BACKUP_KEEP_HOURS BACKUP_KEEP_DAYS BACKUP_KEEP_WEEKS BACKUP_KEEP_MONTHS PGDATABASE \
  COMPOSE_ENV_FILES COMPOSE_FILE COMPOSE_PROJECT_NAME RESTORE_CONFIRM FAIL_DUMP FAIL_QUERY

# dump <rows of app_user> [rows of another table]
dump() {
  echo "COPY public.app_user (id) FROM stdin;"; [ "$1" = 0 ] || seq "$1"; echo '\.'
  echo "COPY public.duel (id) FROM stdin;"; [ "${2:-0}" = 0 ] || seq "$2"; echo '\.'
  echo "-- PostgreSQL database dump complete"
}
reset() { rm -rf "${DIR:?}" "${DBS:?}"; mkdir -p "$DIR" "$DBS"; : > "$DOCKER_LOG"; }
# fake <hours ago> <app_user rows> [other rows]  -> prints the archive's name
fake() {
  local name d="$TMP/fake"
  name="tierlist.fm-$(date -d "-$1 hours" +%Y%m%d-%H%M%S).tar.gz"
  mkdir -p "$d"; dump "$2" "${3:-0}" > "$d/db.sql"
  printf 'format=1\napp=tierlist.fm\ndb=postgres\nuser_rows=%s\nsha256.db.sql=%s\n' "$2" "$(sha256sum "$d/db.sql" | cut -d' ' -f1)" > "$d/backup-info.txt"
  tar -czf "$DIR/$name" -C "$d" backup-info.txt db.sql
  echo "$name"
}
bk() { bash "$BACKUP" "$@" 2>"$TMP/err"; }
check() { # <label> <command...>
  local label="$1"; shift
  if "$@"; then echo "ok   $label"; else echo "FAIL $label"; cat "$TMP/err" 2>/dev/null; FAILED=1; fi
}
archives() { find "$DIR" -type f ! -name '.backup.lock' | wc -l; }

reset; dump 1 > "$DBS/yt"
FAIL_DUMP=1 bk create >/dev/null; check "a failed pg_dump is exit 1" [ $? = 1 ]
check "... and publishes nothing" [ "$(archives)" = 0 ]

reset; dump 1 > "$DBS/yt"
big=$(fake 10 1 500); for h in 4 3 2 1; do fake $h 1 >/dev/null; done
bk scheduled
check "retention keeps the archive with the most data" [ -f "$DIR/$big" ]
check "... besides the last 3" [ "$(archives)" = 4 ]

reset; dump 0 > "$DBS/yt"; full=$(fake 2 1 5); empty=$(fake 1 0)
bk restore latest >/dev/null; check "an empty latest is refused" [ $? = 2 ]
check "... naming the backup with data" grep -q "$full" "$TMP/err"
bash "$ROOT/scripts/restore.sh" latest --yes >/dev/null 2>"$TMP/err"; check "restore.sh refuses it too" [ $? = 2 ]
check "... before stopping anything" bash -c '! grep -q " stop " "$DOCKER_LOG"'
bk restore "$empty" >/dev/null; check "by name it restores" [ $? = 0 ]

reset; a=$(fake 1 2 3)
out=$(bk restore "$a"); check "restore with no database succeeds" [ $? = 0 ]
check "... with no safety backup" [ -z "$out" ]
check "... and the data is there" [ -s "$DBS/yt" ]

reset; dump 1 7 > "$DBS/yt"; a=$(fake 1 2 3)
out=$(FAIL_DUMP=1 bk restore "$a"); check "restore over data that can't be dumped succeeds" [ $? = 0 ]
check "... keeping the old database" cmp -s <(dump 1 7) "$DBS"/yt_broken_*
check "... and restoring the new data" cmp -s <(dump 2 3) "$DBS/yt"

reset; dump 1 7 > "$DBS/yt"; a=$(fake 1 2 3)
FAIL_QUERY=1 bk restore "$a" >/dev/null; check "a failed query stops the restore" [ $? = 1 ]
check "... and is not read as 'no database'" grep -q "could not ask Postgres" "$TMP/err"
check "... changing nothing" cmp -s <(dump 1 7) "$DBS/yt"

exit "$FAILED"
