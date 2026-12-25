#!/usr/bin/env bash
# Zero-hardcode anti-regression gate (D-14).
# Detects duplicated hero tables, hero CN literals, scene/tag/key_event maps,
# hardcoded template IDs, and legacy billing template whitelists outside the
# single authoritative internal/catalog/ and generated artifacts.
#
# Modes:
#   scripts/lint_no_hardcode.sh           # default: strict mode (exit 1 on any violation)
#   scripts/lint_no_hardcode.sh --report  # print full violation report, exit 0
set -euo pipefail

MODE="strict"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --strict) MODE="strict"; shift ;;
    --report) MODE="report"; shift ;;
    -h|--help)
      echo "Usage: scripts/lint_no_hardcode.sh [--strict|--report]"
      exit 0
      ;;
    *)
      echo "error: unknown option: $1" >&2
      exit 2
      ;;
  esac
done

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
cd "$ROOT_DIR"

TARGETS=(cmd internal renderer frontend/src miniprogram/miniprogram)
for d in "${TARGETS[@]}"; do
  if [[ ! -d "$d" ]]; then
    echo "error: required scan directory missing: $d" >&2
    exit 2
  fi
done

HEROES_YAML="internal/catalog/data/heroes.yaml"
if [[ ! -f "$HEROES_YAML" ]]; then
  echo "error: missing catalog SSOT file: $HEROES_YAML" >&2
  exit 2
fi

# Exact exempt paths: SSOT directory (internal/catalog/) and its Go-generated artifacts.
EXEMPT_RE='^(internal/catalog/|renderer/catalog\.json:|renderer/resolved_templates\.json:|frontend/src/types/catalog\.gen\.ts:)'
# Pure comment lines (Go/TS/JS //, /*, *, Python #) for literal-content rules.
COMMENT_LINE_RE='^[^:]+:[0-9]+:[[:space:]]*(//|#|/\*|\*)'

VIOLATIONS=0

run_check() {
  local rule_id="$1"
  local desc="$2"
  local pattern="$3"
  local skip_comments="${4:-0}"
  local extra_exclude_re="${5:-}"

  local raw_hits
  set +e
  raw_hits="$(grep -rnE --color=never \
    --exclude='*_test.go' \
    --exclude='test_*.py' \
    --exclude='*.test.ts' \
    --exclude='*.test.tsx' \
    --exclude='*.spec.ts' \
    --exclude-dir='node_modules' \
    --exclude-dir='dist' \
    --exclude-dir='__pycache__' \
    --exclude-dir='.git' \
    "$pattern" "${TARGETS[@]}")"
  local rc=$?
  set -e
  if [[ "$rc" -gt 1 ]]; then
    echo "error: grep failed with exit code $rc in $rule_id" >&2
    exit 2
  fi

  local hits="$raw_hits"
  if [[ -n "$hits" ]]; then
    hits="$(printf '%s\n' "$hits" | grep -vE "$EXEMPT_RE" || true)"
  fi
  if [[ -n "$hits" && "$skip_comments" -eq 1 ]]; then
    hits="$(printf '%s\n' "$hits" | grep -vE "$COMMENT_LINE_RE" || true)"
  fi
  if [[ -n "$hits" && -n "$extra_exclude_re" ]]; then
    hits="$(printf '%s\n' "$hits" | grep -vE "$extra_exclude_re" || true)"
  fi

  if [[ -n "$hits" ]]; then
    local count
    count="$(printf '%s\n' "$hits" | wc -l | tr -d ' ')"
    echo "[$rule_id] $desc ($count hits):"
    printf '%s\n' "$hits" | head -n 20 | sed 's/^/  /'
    if [[ "$count" -gt 20 ]]; then
      echo "  ... ($((count - 20)) more hits)"
    fi
    echo ""
    VIOLATIONS=$((VIOLATIONS + count))
  fi
}

# Rule 1: Hardcoded hero NPC literals (npc_dota_hero_<slug>) in code outside internal/catalog/
run_check "R01-HERO-NPC" \
  "Hardcoded npc_dota_hero_<slug> literals outside internal/catalog/" \
  'npc_dota_hero_[a-z0-9]+' \
  1

# Rule 2: Duplicate static hero tables across Go / Python / Frontend / MiniProgram
run_check "R02-HERO-TABLE" \
  "Duplicated static hero lookup tables (HERO_CN_MAP / heroIDToCN / HERO_RECORDS / HERO_SLUG_ALIASES / allHeroes)" \
  '\b(HERO_CN_MAP|_HERO_ALIASES|HERO_RECORDS|HERO_SLUG_ALIASES|heroIDToCN|allHeroes)\b' \
  1

# Rule 3: Duplicated scene/tag/key_event CN maps & high-impact/color switches
run_check "R03-SCENE-TAG-MAP" \
  "Duplicated scene/tag/key_event maps (CLIP_TYPE_LABEL_CN / CLIP_LABEL_CN_MAP / CLIP_TAG_CN / KEY_EVENT_VERB_CN / HIGH_IMPACT_TYPES / segmentColor / abilityCNMap)" \
  '\b(CLIP_TYPE_LABEL_CN|CLIP_LABEL_CN_MAP|CLIP_TAG_CN|KEY_EVENT_VERB_CN|HIGH_IMPACT_TYPES|segmentColor|abilityCNMap)\b' \
  1

# Rule 4: Hardcoded template IDs in source code (must come from templates/_index.yaml or API)
run_check "R04-TEMPLATE-ID" \
  "Hardcoded template IDs in source code (cinema-combat-16x9 / combat-rush-9x16 / phonk-montage-9x16 / pro-cast-16x9 / vertical-hype-9x16)" \
  '(cinema-combat-16x9|combat-rush-9x16|phonk-montage-9x16|pro-cast-16x9|vertical-hype-9x16)' \
  1

# Rule 5: Hardcoded template name maps & legacy billing premium ID whitelist (D-10)
run_check "R05-TEMPLATE-BILLING" \
  "Hardcoded template name maps or PREMIUM_TEMPLATE_IDS / isPremiumTpl / BUILTIN_TEMPLATE_NAMES / TEMPLATE_NAME_TEXT" \
  '\b(PREMIUM_TEMPLATE_IDS|isPremiumTpl|IsPremiumTemplate|BUILTIN_TEMPLATE_NAMES|TEMPLATE_NAME_TEXT|FALLBACK_TEMPLATE|planPremiumIds)\b' \
  1

# Rule 6: Duplicated game mode whitelists / maps outside internal/catalog/
run_check "R06-GAME-MODES" \
  "Duplicated game_mode / lobby_type maps outside internal/catalog/" \
  '\b(allowedRecentGameModes|allowedRecentLobbyTypes|GAME_MODE_TEXT|LOBBY_TYPE_TEXT)\b' \
  1

# Rule 7: Quoted Chinese hero name literals (derived dynamically from heroes.yaml).
# Use LC_ALL=C byte length >= 6 (2+ CJK chars in UTF-8) to exclude 1-char names (陈/獸/凯) deterministically across locales.
HERO_CN_RE="$(sed -nE 's/^[[:space:]]*cn:[[:space:]]*"?([^"]+)"?[[:space:]]*$/\1/p' "$HEROES_YAML" | LC_ALL=C awk 'length($0) >= 6' | paste -sd'|' -)"
if [[ -z "$HERO_CN_RE" ]]; then
  echo "error: failed to derive hero CN pattern from $HEROES_YAML" >&2
  exit 2
fi
run_check "R07-HERO-CN-LITERAL" \
  "Hardcoded quoted hero CN literals outside internal/catalog/ (derived from heroes.yaml)" \
  "['\"](${HERO_CN_RE})['\"]" \
  1 \
  'placeholder='

if [[ "$VIOLATIONS" -eq 0 ]]; then
  echo "lint_no_hardcode: PASS (0 violations)"
  exit 0
fi

echo "lint_no_hardcode: FOUND $VIOLATIONS violation(s) (mode=$MODE)"
if [[ "$MODE" == "strict" ]]; then
  exit 1
fi
exit 0
