#!/usr/bin/env bash
# Restore a DotaMoment SQLite online backup (.db or .db.gz) safely.
#
# Usage:
#   ./scripts/restore-db.sh <backup-file.db.gz|backup-file.db> [target-db-path]
#
# Example:
#   docker compose stop server
#   ./scripts/restore-db.sh data/backups/jobs-20261224-030000.db.gz data/jobs.db
#   docker compose start server
set -euo pipefail

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  echo "Usage: $0 <backup.db.gz|backup.db> [target_db_path]" >&2
  exit 2
fi

BACKUP_FILE="$1"
TARGET_DB="${2:-data/jobs.db}"

if [ ! -f "$BACKUP_FILE" ]; then
  echo "ERROR: backup file not found: $BACKUP_FILE" >&2
  exit 1
fi

TARGET_DIR="$(dirname "$TARGET_DB")"
mkdir -p "$TARGET_DIR"

TMP_DB="$(mktemp "${TARGET_DB}.restore.XXXXXX")"
trap 'rm -f "$TMP_DB"' EXIT

case "$BACKUP_FILE" in
  *.gz)
    echo "[restore] decompressing $BACKUP_FILE ..."
    gzip -dc "$BACKUP_FILE" > "$TMP_DB"
    ;;
  *)
    echo "[restore] copying $BACKUP_FILE ..."
    cp -f "$BACKUP_FILE" "$TMP_DB"
    ;;
esac

if [ ! -s "$TMP_DB" ]; then
  echo "ERROR: restored database file is empty" >&2
  exit 1
fi

# Verify SQLite header and integrity when python3 or sqlite3 is available.
if command -v python3 >/dev/null 2>&1; then
  echo "[restore] running SQLite PRAGMA integrity_check ..."
  python3 - "$TMP_DB" <<'PY'
import sqlite3, sys
db_path = sys.argv[1]
conn = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)
res = conn.execute("PRAGMA integrity_check").fetchall()
conn.close()
if res != [("ok",)]:
    print("ERROR: integrity_check failed:", res, file=sys.stderr)
    sys.exit(1)
print("[restore] integrity_check: ok")
PY
elif command -v sqlite3 >/dev/null 2>&1; then
  echo "[restore] running sqlite3 PRAGMA integrity_check ..."
  CHECK="$(sqlite3 "$TMP_DB" 'PRAGMA integrity_check;')"
  if [ "$CHECK" != "ok" ]; then
    echo "ERROR: integrity_check failed: $CHECK" >&2
    exit 1
  fi
  echo "[restore] integrity_check: ok"
fi

if [ -f "$TARGET_DB" ]; then
  STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
  PRE_BAK="${TARGET_DB}.pre-restore-${STAMP}.bak"
  echo "[restore] backing up current DB to $PRE_BAK"
  cp -a "$TARGET_DB" "$PRE_BAK"
fi

# Remove stale WAL/SHM sidecars so SQLite opens the restored snapshot cleanly.
rm -f "${TARGET_DB}-wal" "${TARGET_DB}-shm"
mv -f "$TMP_DB" "$TARGET_DB"
trap - EXIT
chmod 0644 "$TARGET_DB"

echo "[restore] successfully restored $TARGET_DB from $BACKUP_FILE"
