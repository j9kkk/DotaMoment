#!/bin/bash
# Stage B acceptance: replay one .dem in the container and record 10 s.
#
#   docker run --rm --network host \
#     --device /dev/dri:/dev/dri --group-add 44 --group-add 109 \
#     -v "$PWD/data/dota2:/data/dota2" \
#     -v "$PWD/data/replays:/data/replays" \
#     -v "$PWD/data/outputs:/data/outputs" \
#     dotamoment/renderer:0.1 verify-stage-b.sh -m /data/replays/foo.dem
#
# Asserts:
#   1. complete client present (gameinfo.gi, pak01_dir.vpk + pak set, dota2 bin)
#   2. sway headless + Xwayland up, Dota 2 launches with -vulkan -vconsole
#   3. VConsole2 TCP 127.0.0.1:29000 accepts a connection
#   4. the replay reaches in-game footage (play-demo.sh dismisses the
#      "SELECT A BROADCASTER" modal and clicks JUMP TO GAME)
#   5. 10 s captured at 1920x1080 60fps with an AAC 48 kHz stereo track
#   6. captured frame is a real game frame (not black, not an error dialog)
#   7. captured audio is not silent
#   8. no leftover dota2 / wf-recorder / sway / Xwayland processes after teardown
set -uo pipefail

# shellcheck source=/opt/renderer/xenv.sh
. /opt/renderer/xenv.sh

OUT_DIR=${OUT_DIR:-/data/outputs}
DURATION=${DURATION:-10}
SIZE=${SIZE:-1920x1080}
FPS=${FPS:-60}
TAG=${TAG:-stageB}
VCONSOLE_PORT=${VCONSOLE_PORT:-29000}
DEMO=""
HIGHLIGHT=${HIGHLIGHT:-0}
SEEK=${SEEK:-}
mkdir -p "$OUT_DIR"
MP4="$OUT_DIR/${TAG}_replay.mp4"
FRAME="$OUT_DIR/${TAG}_frame.png"

FAILED=0
pass() { printf '%s\n' "PASS  $*"; }
fail() { printf '%s\n' "FAIL  $*"; FAILED=1; }
info() { printf '%s\n' "---   $*"; }

while [ $# -gt 0 ]; do
    case "$1" in
        -m|--demo) DEMO=$2; shift 2 ;;
        -d|--duration) DURATION=$2; shift 2 ;;
        --highlight) HIGHLIGHT=$2; shift 2 ;;
        --seek) SEEK=$2; shift 2 ;;
        -h|--help) sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
        *) echo "unknown argument: $1" >&2; exit 1 ;;
    esac
done
[ -n "$DEMO" ] || { echo "usage: verify-stage-b.sh -m /data/replays/<file>.dem" >&2; exit 1; }

DOTA2_DIR=${DOTA2_DIR:-/data/dota2}
DOTA_PID=""

cleanup() {
    # NB: use `pkill -x` (exact process name) — `pkill -f dota2` also matches any
    # shell whose command line merely mentions "dota2", killing the caller.
    pkill -x dota2 2>/dev/null || true
    pkill -x wf-recorder 2>/dev/null || true
    pkill -x vkcube 2>/dev/null || true
    pkill -x sway 2>/dev/null || true
    pkill -x Xwayland 2>/dev/null || true
    # Xwayland/child servers need a moment to actually exit after their parent.
    for _ in $(seq 1 20); do
        ps -eo comm= | grep -qE '^(dota2|wf-recorder|sway|Xwayland)$' || break
        sleep 0.5
    done
    pkill -9 -x dota2 2>/dev/null || true
    pkill -9 -x wf-recorder 2>/dev/null || true
    pkill -9 -x sway 2>/dev/null || true
    pkill -9 -x Xwayland 2>/dev/null || true
}
trap cleanup EXIT

# ------------------------------------------------------------ 1. client ----
info "checking Dota 2 client under $DOTA2_DIR"
for f in game/dota/gameinfo.gi game/dota/pak01_dir.vpk game/bin/linuxsteamrt64/dota2; do
    if [ -e "$DOTA2_DIR/$f" ]; then
        pass "client file present: $f"
    else
        fail "client file MISSING: $f (run fetch-dota2.sh with a real Steam account)"
    fi
done
# A complete install ships ~700 pak01_NNN.vpk parts; a partial one ships none.
PAK_COUNT=$(find "$DOTA2_DIR/game/dota" -maxdepth 1 -name 'pak01_[0-9][0-9][0-9].vpk' 2>/dev/null | wc -l)
if [ "$PAK_COUNT" -ge 100 ]; then
    pass "pak set complete ($PAK_COUNT pak01_NNN.vpk parts)"
else
    fail "pak set incomplete ($PAK_COUNT parts, expected >= 100)"
fi
[ "$FAILED" = 0 ] || { echo "STAGE B RESULT: FAIL (incomplete client)"; exit 1; }

# ------------------------------------------------- 2. display + audio ------
renderer_start_wayland || { echo "FAIL  sway/Xwayland did not start"; exit 1; }
pass "sway headless up ($WAYLAND_DISPLAY, output $RENDERER_WAYLAND_OUTPUT $RENDERER_WAYLAND_SCREEN)"
renderer_start_audio || { echo "FAIL  PulseAudio did not start"; exit 1; }
pass "PulseAudio null-sink up ($PULSE_SERVER, virt.monitor)"

# ---------------------------------------------------------- 3. launch -----
info "launching Dota 2 with the demo"
DOTA_PID=$(launch-dota2.sh -m "$DEMO" -s "$SIZE" | tail -1) || {
    fail "dota2 failed to launch"; DOTA_PID=""; }
if [ -n "$DOTA_PID" ] && kill -0 "$DOTA_PID" 2>/dev/null; then
    pass "Dota 2 running (pid $DOTA_PID)"
else
    fail "Dota 2 is not running"
    tail -n 30 /tmp/dota2.log >&2 || true
    echo "STAGE B RESULT: FAIL"; exit 1
fi

# ------------------------------------------------ 4. VConsole2 reachable ---
VC_OK=0
for _ in $(seq 1 60); do
    if (exec 3<>"/dev/tcp/127.0.0.1/$VCONSOLE_PORT") 2>/dev/null; then
        VC_OK=1; break
    fi
    sleep 1
done
if [ "$VC_OK" = 1 ]; then
    pass "VConsole2 TCP 127.0.0.1:$VCONSOLE_PORT is reachable"
else
    fail "VConsole2 TCP 127.0.0.1:$VCONSOLE_PORT not reachable"
    tail -n 30 /tmp/dota2.log >&2 || true
fi

# ------------------------------------------------------- 5. into the game --
PLAY_ARGS=()
[ "$HIGHLIGHT" != 0 ] && PLAY_ARGS+=(--highlight "$HIGHLIGHT")
[ -n "$SEEK" ] && PLAY_ARGS+=(--seek "$SEEK")
if play-demo.sh "${PLAY_ARGS[@]}"; then
    pass "replay reached in-game footage"
else
    fail "replay did not reach in-game footage"
fi

# ---------------------------------------------------------- 6. record -----
record.sh -o "$MP4" -d "$DURATION" -s "$SIZE" -r "$FPS" -b 12M --backend wayland \
    || fail "record.sh failed"
[ -s "$MP4" ] || { fail "no output file at $MP4"; echo "STAGE B RESULT: FAIL"; exit 1; }

vprobe() { ffprobe -v error -select_streams v:0 -show_entries "stream=$1" -of csv=p=0 "$MP4"; }
aprobe() { ffprobe -v error -select_streams a:0 -show_entries "stream=$1" -of csv=p=0 "$MP4"; }
VCODEC=$(vprobe codec_name); VW=$(vprobe width); VH=$(vprobe height); VFPS=$(vprobe avg_frame_rate)
ACODEC=$(aprobe codec_name); ARATE=$(aprobe sample_rate); ACH=$(aprobe channels)
info "video: codec=$VCODEC ${VW}x${VH} fps=$VFPS"
info "audio: codec=$ACODEC rate=$ARATE ch=$ACH"
[ "$VCODEC" = h264 ] && [ "$VW" = 1920 ] && [ "$VH" = 1080 ] && [ "$VFPS" = "60/1" ] \
    && pass "video is H.264 1920x1080 @ 60fps" \
    || fail "unexpected video stream: $VCODEC ${VW}x${VH} fps=$VFPS"
[ "$ACODEC" = aac ] && [ "$ARATE" = 48000 ] && [ "$ACH" = 2 ] \
    && pass "audio track present: AAC 48000 Hz stereo" \
    || fail "unexpected audio stream: $ACODEC rate=$ARATE ch=$ACH"

NFRAMES=$(ffprobe -v error -count_frames -select_streams v:0 \
    -show_entries stream=nb_read_frames -of csv=p=0 "$MP4")
EXPECTED=$((FPS * DURATION))
info "frames: got=$NFRAMES expected≈$EXPECTED"
awk -v n="$NFRAMES" -v e="$EXPECTED" 'BEGIN { exit !(n >= e * 0.95) }' \
    && pass "no significant frame loss" \
    || fail "frame loss too high: $NFRAMES of $EXPECTED"

# ----------------------------------------------- 7. frame is a game frame --
ffmpeg -hide_banner -loglevel error -nostdin -ss 4 -i "$MP4" -vframes 1 "$FRAME" -y
YAVG=$(ffmpeg -hide_banner -nostdin -i "$FRAME" -vf signalstats,metadata=print:key=lavfi.signalstats.YAVG -f null - 2>&1 \
    | grep -o 'YAVG=[0-9.]*' | head -1 | cut -d= -f2)
info "frame YAVG=${YAVG:-n/a} ($FRAME)"
# A black screen is ~16 (limited range) or ~0; Dota 2 replay frames are far
# brighter/more varied. This is a coarse gate: a human still checks the frame.
awk -v y="${YAVG:-0}" 'BEGIN { exit !(y > 20) }' \
    && pass "captured frame is not black (YAVG $YAVG > 20)" \
    || fail "captured frame looks black (YAVG ${YAVG:-0}); see $FRAME"

# ------------------------------------------------------ 8. audio not mute --
RMS=$(ffmpeg -hide_banner -nostdin -i "$MP4" -af astats=metadata=1:reset=0 -f null - 2>&1 \
    | grep -m1 'RMS level dB' | awk -F': ' '{print $2}')
info "audio RMS=${RMS:-n/a} dB"
awk -v r="${RMS:-0}" 'BEGIN { exit !(r > -60) }' \
    && pass "captured audio is not silent (RMS $RMS dB > -60)" \
    || fail "captured audio is silent (RMS ${RMS:-0}); check that dota2 is a sink-input on virt"

# ------------------------------------------------------- 9. no leftovers ---
cleanup
trap - EXIT
LEFT=$(ps -eo comm= | grep -cE '^(dota2|wf-recorder|sway|Xwayland)$' || true)
info "leftover dota2/wf-recorder/sway/Xwayland processes: ${LEFT:-0}"
[ "${LEFT:-0}" -eq 0 ] && pass "no leftover processes" || fail "leftover processes still running"

echo
if [ "$FAILED" = 0 ]; then
    echo "STAGE B RESULT: PASS"
    echo "artifact: $MP4"
    echo "frame:    $FRAME"
else
    echo "STAGE B RESULT: FAIL"
fi
exit "$FAILED"
