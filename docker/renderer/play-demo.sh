#!/bin/bash
# Drive a loaded Dota 2 replay from the splash/draft screen into in-game footage.
#
#   play-demo.sh [--wait-vconsole 120] [--highlight N] [--seek 0.0-1.0]
#                [--no-broadcaster-click] [--dry-run]
#
# Why this exists: `+playdemo` opens the replay at the draft phase and puts a
# "SELECT A BROADCASTER" modal in front of it. Without dismissing it the only
# thing on screen is the pick/ban UI — not usable footage. The replay UI has no
# console command for this (VConsole2 `demo_*` commands do not reach the
# Panorama spectator UI), so the clicks are done with XTEST through Xwayland
# (xdotool). Coordinates are for the fixed 1920x1080 HEADLESS-1 output and can
# be overridden through the env vars below if the client layout ever moves.
#
# Prints progress lines; exit code 0 once the replay shows in-game footage.
set -uo pipefail

# shellcheck source=/opt/renderer/xenv.sh
. /opt/renderer/xenv.sh

VCONSOLE_PORT=${VCONSOLE_PORT:-29000}
WAIT_VCONSOLE=${WAIT_VCONSOLE:-120}
WAIT_DRAFT=${WAIT_DRAFT:-25}          # seconds until the draft UI is up
WAIT_GAME=${WAIT_GAME:-120}           # seconds for the map to load after JUMP
SHOT=${SHOT:-/tmp/play-demo.png}

# 1920x1080 layout of the spectator UI (see docs/renderer-env.md §6)
XY_BROADCASTER=${XY_BROADCASTER:-"965 465"}   # "No Broadcaster" row
XY_JUMP=${XY_JUMP:-"1788 178"}                # JUMP TO GAME
XY_HIGHLIGHT=${XY_HIGHLIGHT:-"1783 166"}      # NEXT HIGHLIGHT
TIMELINE_X0=${TIMELINE_X0:-1668}
TIMELINE_X1=${TIMELINE_X1:-1899}
TIMELINE_Y=${TIMELINE_Y:-212}

HIGHLIGHT=0
SEEK=""
DO_BROADCASTER_CLICK=1
DRY_RUN=0

log() { printf '[play-demo] %s\n' "$*"; }

while [ $# -gt 0 ]; do
    case "$1" in
        --highlight) HIGHLIGHT=$2; shift 2 ;;
        --seek) SEEK=$2; shift 2 ;;
        --no-broadcaster-click) DO_BROADCASTER_CLICK=0; shift ;;
        --wait-vconsole) WAIT_VCONSOLE=$2; shift 2 ;;
        --dry-run) DRY_RUN=1; shift ;;
        -h|--help) sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *) log "unknown argument: $1"; exit 1 ;;
    esac
done

export DISPLAY=${DISPLAY:-:0}
command -v xdotool >/dev/null || { log "xdotool missing"; exit 1; }
command -v grim >/dev/null || { log "grim missing"; exit 1; }

click() { # click "x y"
    local x=${1% *} y=${1#* }
    log "click ($x,$y)"
    [ "$DRY_RUN" = 1 ] || xdotool mousemove "$x" "$y" click 1
}

shot_bytes() {
    grim -o "$RENDERER_WAYLAND_OUTPUT" "$SHOT" >/dev/null 2>&1 || { echo 0; return; }
    stat -c%s "$SHOT" 2>/dev/null || echo 0
}

log "waiting for VConsole2 on 127.0.0.1:$VCONSOLE_PORT (max ${WAIT_VCONSOLE}s)"
for _ in $(seq 1 "$WAIT_VCONSOLE"); do
    if (exec 3<>"/dev/tcp/127.0.0.1/$VCONSOLE_PORT") 2>/dev/null; then
        log "VConsole2 reachable"
        break
    fi
    sleep 1
done

# The draft/spectator HUD logs "PregameHud" once it is actually on screen; the
# splash logo phase does not. Waiting on it is what makes the two clicks land on
# real UI instead of a black window.
CONSOLE_LOG="${DOTA2_DIR:-/data/dota2}/game/dota/console.log"
log "waiting up to 90s for the draft UI (PregameHud)"
DRAFT=0
for _ in $(seq 1 90); do
    if [ -f "$CONSOLE_LOG" ] && grep -q 'PregameHud' "$CONSOLE_LOG"; then DRAFT=1; break; fi
    [ "$DRY_RUN" = 1 ] && break
    sleep 1
done
[ "$DRAFT" = 1 ] && log "draft UI is up" || log "draft UI marker not seen, falling back to a fixed ${WAIT_DRAFT}s wait"
[ "$DRY_RUN" = 1 ] || { [ "$DRAFT" = 1 ] || sleep "$WAIT_DRAFT"; }

if [ "$DO_BROADCASTER_CLICK" = 1 ]; then
    click "$XY_BROADCASTER"
    [ "$DRY_RUN" = 1 ] || sleep 5
fi

click "$XY_JUMP"

# "JUMP TO GAME" makes the demo skip the draft; the engine logs the skip.
log "waiting up to 60s for the demo to skip into the game"
SKIPPED=0
for _ in $(seq 1 60); do
    if [ -f "$CONSOLE_LOG" ] && grep -q 'Demo Skipping' "$CONSOLE_LOG"; then SKIPPED=1; break; fi
    [ "$DRY_RUN" = 1 ] && break
    sleep 1
done
[ "$SKIPPED" = 1 ] && log "demo skipped the draft phase" || log "no skip marker; relying on the fixed wait"
[ "$DRY_RUN" = 1 ] || sleep 5

log "waiting up to ${WAIT_GAME}s for the map to load"
READY=0
for i in $(seq 1 "$WAIT_GAME"); do
    sleep 2
    SZ=$(shot_bytes)
    # Splash logo / plain draft frames are ~2.2 MB of PNG at 1080p; a rendered
    # in-game frame is 2.6-3.5 MB. Cheap heuristic, no OCR needed. The human
    # frame check in verify-stage-b.sh is the authoritative gate.
    if [ "${SZ:-0}" -gt 2400000 ]; then
        log "map visible after $((i * 2))s (screenshot ${SZ} bytes)"
        READY=1
        break
    fi
done
[ "$READY" = 1 ] || { log "replay did not reach in-game footage"; exit 1; }

if [ "$HIGHLIGHT" -gt 0 ]; then
    for _ in $(seq 1 "$HIGHLIGHT"); do
        click "$XY_HIGHLIGHT"
        [ "$DRY_RUN" = 1 ] || sleep 3
    done
    log "jumped to highlight #$HIGHLIGHT"
fi

if [ -n "$SEEK" ]; then
    # SEEK is a 0..1 fraction of the demo timeline; click on the seek bar.
    X=$(awk -v a="$TIMELINE_X0" -v b="$TIMELINE_X1" -v f="$SEEK" \
        'BEGIN { printf "%d", a + (b - a) * f }')
    click "$X $TIMELINE_Y"
    [ "$DRY_RUN" = 1 ] || sleep 3
    log "seeked to ${SEEK} of the timeline (x=$X)"
fi

log "replay is in-game; ready to record"
exit 0
