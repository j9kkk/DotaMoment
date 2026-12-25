#!/usr/bin/env bash
# Reset local development runtime data (DBs, backups, master clips, outputs,
# samples, scratch work dirs) while preserving heavy downloaded assets
# (data/dota2, data/steamcmd, data/steamhome, data/steamruntime, data/replays).
#
# Safety: defaults to dry-run. Pass --yes to actually delete files.
# Usage:
#   scripts/reset_dev_data.sh             # dry-run preview
#   scripts/reset_dev_data.sh --yes       # execute cleanup
#   scripts/reset_dev_data.sh --yes --data-dir /custom/data
set -euo pipefail

DATA_DIR="${DATA_DIR:-data}"
DO_EXEC=0
KEEP_SAMPLES=0

usage() {
  cat <<'EOF'
Usage: scripts/reset_dev_data.sh [options]

Clean local dev runtime data so clean-slate DB migrations and master tapes
start from a fresh state. Preserves data/dota2, data/steam*, and data/replays.

Options:
  --yes            Execute deletions (without this flag, only prints dry-run).
  --data-dir DIR   Target data directory (default: ./data or $DATA_DIR).
  --keep-samples   Preserve data/samples/ preview videos & posters.
  -h, --help       Show this help message.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --yes)
      DO_EXEC=1
      shift
      ;;
    --data-dir)
      if [[ $# -lt 2 ]]; then
        echo "error: --data-dir requires a value" >&2
        exit 2
      fi
      DATA_DIR="$2"
      shift 2
      ;;
    --keep-samples)
      KEEP_SAMPLES=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ ! -d "$DATA_DIR" ]]; then
  echo "data directory does not exist: $DATA_DIR (nothing to reset)"
  exit 0
fi

# Guard against catastrophic paths (resolve symlinks with pwd -P)
ABS_DATA="$(cd "$DATA_DIR" && pwd -P)"
if [[ "$ABS_DATA" == "/" || "$ABS_DATA" == "$HOME" ]]; then
  echo "error: refusing to reset unsafe directory: $ABS_DATA" >&2
  exit 1
fi

TARGETS=(
  "$ABS_DATA/jobs.db"
  "$ABS_DATA/jobs.db-shm"
  "$ABS_DATA/jobs.db-wal"
  "$ABS_DATA/opendota_cache.db"
  "$ABS_DATA/opendota_cache.db-shm"
  "$ABS_DATA/opendota_cache.db-wal"
)

DIR_CONTENTS=(
  "$ABS_DATA/backups"
  "$ABS_DATA/clips"
  "$ABS_DATA/outputs"
  "$ABS_DATA/work"
)

if [[ "$KEEP_SAMPLES" -eq 0 ]]; then
  DIR_CONTENTS+=("$ABS_DATA/samples")
fi

echo "Target data dir : $ABS_DATA"
echo "Preserved dirs  : dota2/, replays/, steamcmd/, steamhome/, steamruntime/"
if [[ "$DO_EXEC" -eq 0 ]]; then
  echo "Mode            : DRY-RUN (pass --yes to apply)"
else
  echo "Mode            : EXECUTE"
fi
echo ""

found_any=0
for f in "${TARGETS[@]}"; do
  if [[ -e "$f" || -L "$f" ]]; then
    found_any=1
    if [[ "$DO_EXEC" -eq 1 ]]; then
      rm -f "$f"
      echo "  [removed] $f"
    else
      echo "  [would remove] $f"
    fi
  fi
done

for d in "${DIR_CONTENTS[@]}"; do
  if [[ -d "$d" ]]; then
    while IFS= read -r entry; do
      [[ -z "$entry" ]] && continue
      found_any=1
      if [[ "$DO_EXEC" -eq 1 ]]; then
        rm -rf "$entry"
        echo "  [removed] $entry"
      else
        echo "  [would remove] $entry"
      fi
    done < <(find "$d" -mindepth 1 -maxdepth 1 2>/dev/null | sort)
  fi
done

if [[ "$found_any" -eq 0 ]]; then
  echo "  (already clean)"
fi

if [[ "$DO_EXEC" -eq 0 ]]; then
  echo ""
  echo "Dry-run complete. Re-run with --yes to execute."
  echo "Note: if any files under data/clips or data/samples are owned by root"
  echo "(created inside Docker), run with sudo or via a Docker helper container."
fi
