#!/bin/bash
# Launch Dota 2 headless and play one .dem back.
#
#   launch-dota2.sh -m /data/replays/foo.dem [-- --extra args]
#
# Prints the Dota 2 PID on stdout and leaves the client running (play-demo.sh
# drives the replay UI, worker.py drives it through VConsole2 on :29000).
#
# Display: sway headless + Xwayland (docs/renderer-env.md §5). The game is an
# X11 client on DISPLAY=:0 because Xvfb (DISPLAY=:99) cannot present a Vulkan
# swapchain; native Wayland SDL segfaults on this client build, so Xwayland is
# the only working surface.
#
# Requires a COMPLETE client in $DOTA2_DIR (see fetch-dota2.sh): a partial /
# anonymous install has no gameinfo.gi and dies on startup.
set -euo pipefail

# shellcheck source=/opt/renderer/xenv.sh
. /opt/renderer/xenv.sh

DOTA2_DIR=${DOTA2_DIR:-/data/dota2}
BIN="$DOTA2_DIR/game/bin/linuxsteamrt64/dota2"
VCONSOLE_PORT=${VCONSOLE_PORT:-29000}
LOG=${DOTA2_LOG:-/tmp/dota2.log}
DEMO=""
RES="${RENDERER_SIZE:-1920x1080}"
EXTRA=()

log() { printf '[launch-dota2] %s\n' "$*" >&2; }

while [ $# -gt 0 ]; do
    case "$1" in
        -m|--demo) DEMO=$2; shift 2 ;;
        -s|--size) RES=$2; shift 2 ;;
        --) shift; EXTRA=("$@"); break ;;
        -h|--help) sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *) log "unknown argument: $1"; exit 1 ;;
    esac
done

[ -x "$BIN" ] || { log "dota2 binary missing at $BIN (client not installed)"; exit 1; }
[ -e "$DOTA2_DIR/game/dota/gameinfo.gi" ] || { log "game/dota/gameinfo.gi missing: incomplete client"; exit 1; }
[ -n "$DEMO" ] || { log "-m/--demo <file.dem> is required"; exit 1; }
[ -r "$DEMO" ] || { log "cannot read demo $DEMO"; exit 1; }

renderer_start_wayland || { log "wayland/Xwayland bring-up failed"; exit 1; }
renderer_start_audio || log "PulseAudio unavailable (recording will be video-only)"

export SteamAppId=570 SteamGameId=570
export DISPLAY=${DISPLAY:-:0}

# The client ships its own (older) copies of libfreetype/libmpg123/libpango etc.
# in game/bin/linuxsteamrt64. Putting that dir on LD_LIBRARY_PATH is required for
# libserver.so (it needs libv8.so from there), but it also shadows the system
# libs that the ALSA pulse plugin and pango are linked against:
#   * libsndfile.so.1 -> libmpg123.so.0: dota's build has no mpg123_info2, so
#     libasound_module_conf_pulse.so fails to load and the game ends up with
#     "Device Sampling Rate: 0" (completely silent recording).
#   * libharfbuzz.so.0 -> libfreetype.so.6: dota's freetype is too old for
#     FT_Get_Color_Glyph_Layer, which breaks libpanorama_text_pango.so.
# Preloading the system copies of exactly those two libs fixes both while
# leaving the rest of the client's bundled libraries in place.
DOTA_LD_LIBRARY_PATH="$DOTA2_DIR/game/bin/linuxsteamrt64:$DOTA2_DIR/game/dota/bin/linuxsteamrt64"
DOTA_LD_PRELOAD="/usr/lib/x86_64-linux-gnu/libfreetype.so.6 /usr/lib/x86_64-linux-gnu/libmpg123.so.0"

# -vulkan        : RADV on /dev/dri (presented through Xwayland's DRI3)
# -vconsole      : VConsole2 TCP listener (Source 2 default port 29000)
# -insecure      : offline play, no VAC / no game coordinator
# -novid -window : no intro movie, windowed (the headless output has no WM)
# -noborder      : no decorations, so the window fills HEADLESS-1 1:1
# -condebug      : mirror the console to game/dota/console.log for diagnosis
# -width/-height : match the sway output / recorder resolution
# +playdemo      : load the .dem and start the replay
#
# NOTE: no `-nosound` — stage B asserts an AAC track, so game audio must reach
# the PulseAudio null sink (virt). PULSE_SERVER is inherited from xenv.sh.
# NOTE: the VConsole2 port is not settable by a verified launch flag; 29000 is
# the Source 2 default and is what verify-stage-b.sh probes.
ARGS=(
    -vulkan -vconsole -insecure -novid -window -noborder -condebug
    -width "${RES%x*}" -height "${RES#*x}"
    +playdemo "$DEMO"
)
[ ${#EXTRA[@]} -gt 0 ] && ARGS+=("${EXTRA[@]}")

log "launching: $BIN ${ARGS[*]}"
# -condebug appends to this file; drop the previous run so play-demo.sh can use
# its markers ("PregameHud", "Demo Skipping") as a state machine.
rm -f "$DOTA2_DIR/game/dota/console.log"
env LD_LIBRARY_PATH="$DOTA_LD_LIBRARY_PATH" LD_PRELOAD="$DOTA_LD_PRELOAD" \
    "$BIN" "${ARGS[@]}" >"$LOG" 2>&1 &
PID=$!
echo "$PID"

# Poll for VConsole2 TCP readiness (up to 60s) instead of blindly sleeping a
# full 60s on every cold launch — typically saves 35-45s per match.
VCONSOLE_READY=0
for _ in $(seq 1 60); do
    if ! kill -0 "$PID" 2>/dev/null; then
        log "dota2 exited during startup; last lines of $LOG:"
        tail -n 30 "$LOG" >&2 || true
        exit 1
    fi
    if python3 -c 'import socket, sys
try:
    s = socket.create_connection(("127.0.0.1", int(sys.argv[1])), 0.3)
    s.close()
    sys.exit(0)
except OSError:
    sys.exit(1)
' "$VCONSOLE_PORT" 2>/dev/null; then
        VCONSOLE_READY=1
        break
    fi
    sleep 1
done

if [ "$VCONSOLE_READY" = 1 ]; then
    log "dota2 ready (pid $PID, vconsole port $VCONSOLE_PORT reachable, log $LOG)"
else
    log "dota2 running (pid $PID, log $LOG, vconsole port $VCONSOLE_PORT still warming up)"
fi
