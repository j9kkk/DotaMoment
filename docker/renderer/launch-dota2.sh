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
export MESA_SHADER_CACHE_DIR="${MESA_SHADER_CACHE_DIR:-/data/shader_cache}"
export MESA_SHADER_CACHE_DISABLE="${MESA_SHADER_CACHE_DISABLE:-false}"
mkdir -p "$MESA_SHADER_CACHE_DIR" 2>/dev/null || true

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

# Passive check: inspect /proc/net/tcp{,6} (and /proc/<pid>/fd socket inodes)
# instead of opening and immediately closing a TCP connection to :29000.
# An active probe connect+close during engine levelload interrupts VConComm's
# buffered-log flush and leaves the next client session prone to BrokenPipeError.
is_vconsole_listening() {
    python3 - "$1" "$2" <<'PY'
import os, sys

pid = int(sys.argv[1])
target_port = int(sys.argv[2])

def collect_tree_inodes(root_pid):
    pids = [root_pid]
    seen = {root_pid}
    idx = 0
    while idx < len(pids):
        cur = pids[idx]
        idx += 1
        task_dir = f"/proc/{cur}/task"
        try:
            tids = os.listdir(task_dir)
        except OSError:
            continue
        for tid in tids:
            try:
                with open(f"{task_dir}/{tid}/children", "r") as fh:
                    for tok in fh.read().split():
                        cpid = int(tok)
                        if cpid not in seen:
                            seen.add(cpid)
                            pids.append(cpid)
            except (OSError, ValueError):
                pass
    inodes = set()
    readable = False
    for p in pids:
        fd_dir = f"/proc/{p}/fd"
        try:
            fds = os.listdir(fd_dir)
            readable = True
        except OSError:
            continue
        for fd in fds:
            try:
                target = os.readlink(f"{fd_dir}/{fd}")
            except OSError:
                continue
            if target.startswith("socket:[") and target.endswith("]"):
                inodes.add(target[8:-1])
    return inodes, readable

def listening_inodes(port):
    out = set()
    for path in ("/proc/net/tcp", "/proc/net/tcp6"):
        try:
            with open(path, "r") as fh:
                lines = fh.readlines()[1:]
        except OSError:
            continue
        for line in lines:
            cols = line.split()
            if len(cols) < 10 or cols[3] != "0A":  # 0A = TCP_LISTEN
                continue
            try:
                local_port = int(cols[1].split(":")[1], 16)
            except (IndexError, ValueError):
                continue
            if local_port == port:
                out.add(cols[9])
    return out

listen = listening_inodes(target_port)
if not listen:
    sys.exit(1)
if pid <= 0:
    sys.exit(0)
owned, readable = collect_tree_inodes(pid)
if readable:
    sys.exit(0 if (listen & owned) else 1)
sys.exit(0)
PY
}

if is_vconsole_listening 0 "$VCONSOLE_PORT" 2>/dev/null; then
    log "WARNING: port $VCONSOLE_PORT is already in LISTEN state before launching dota2"
fi

log "launching: $BIN ${ARGS[*]}"
# -condebug appends to this file; drop the previous run so play-demo.sh and
# recorder.py can use its markers ("PregameHud", "Demo Skipping") as a state machine.
rm -f "$DOTA2_DIR/game/dota/console.log"
env LD_LIBRARY_PATH="$DOTA_LD_LIBRARY_PATH" LD_PRELOAD="$DOTA_LD_PRELOAD" \
    MESA_SHADER_CACHE_DIR="$MESA_SHADER_CACHE_DIR" \
    MESA_SHADER_CACHE_DISABLE="$MESA_SHADER_CACHE_DISABLE" \
    "$BIN" "${ARGS[@]}" >"$LOG" 2>&1 &
PID=$!
echo "$PID"

# Passively poll for VConsole2 LISTEN readiness owned by $PID (up to 60s)
# instead of blindly sleeping 60s or probing with connect()+close().
VCONSOLE_READY=0
for _ in $(seq 1 60); do
    if ! kill -0 "$PID" 2>/dev/null; then
        log "dota2 exited during startup; last lines of $LOG:"
        tail -n 30 "$LOG" >&2 || true
        if [ -f "$DOTA2_DIR/game/dota/console.log" ]; then
            log "last lines of console.log:"
            tail -n 30 "$DOTA2_DIR/game/dota/console.log" >&2 || true
        fi
        exit 1
    fi
    if is_vconsole_listening "$PID" "$VCONSOLE_PORT" 2>/dev/null; then
        VCONSOLE_READY=1
        break
    fi
    sleep 1
done

if [ "$VCONSOLE_READY" = 1 ]; then
    log "dota2 ready (pid $PID, vconsole port $VCONSOLE_PORT listening, log $LOG)"
else
    log "dota2 running (pid $PID, log $LOG, vconsole port $VCONSOLE_PORT still warming up)"
fi
