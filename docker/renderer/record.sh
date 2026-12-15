#!/bin/bash
# Dual-process screen+audio recorder for the headless renderer.
#
#   record.sh -o /data/outputs/out.mp4 [-d 10] [-s 1920x1080] [-r 60]
#             [-b 12M] [--no-audio] [--backend wayland|x11grab]
#
# Backends
#   wayland (default for Dota 2): wf-recorder grabs sway's HEADLESS-1 output via
#           wlr-screencopy (dmabuf -> h264_vaapi). Required because Xvfb cannot
#           present a Vulkan swapchain, so the game itself runs under
#           sway+Xwayland (docs/renderer-env.md §5).
#   x11grab: Xvfb :99 -> x11grab -> h264_vaapi. Only useful for X11-only clients
#           (vkcube, test patterns); Dota 2 cannot run on it.
#
# WHY TWO PROCESSES (hard constraint, docs/renderer-env.md §5):
#   Putting `-f x11grab` and `-f pulse` into the SAME ffmpeg process collapses
#   the capture to ~4.4 fps (drop≈180/20s) no matter what thread_queue_size /
#   fps_mode / input order you use. Video and audio are therefore captured by
#   two independent processes and muxed afterwards with `-c copy` (no re-encode,
#   no A/V drift). Same split applies to wf-recorder + pulse.
#
# Audio: -f pulse -i virt.monitor -> AAC 48 kHz stereo  (NOT -i virt)
set -euo pipefail

# shellcheck source=/opt/renderer/xenv.sh
. /opt/renderer/xenv.sh

OUT=""
DURATION=10
SIZE="${RENDERER_SIZE:-1920x1080}"
FPS="${RENDERER_FPS:-60}"
BITRATE="${RENDERER_BITRATE:-12M}"
VAAPI_DEVICE="${VAAPI_DEVICE:-/dev/dri/renderD128}"
VAAPI_QP="${RENDERER_VAAPI_QP:-22}"
BACKEND="${RENDERER_CAPTURE_BACKEND:-wayland}"
WITH_AUDIO=1
START_ENV=0
AUDIO_SOURCE="${RENDERER_AUDIO_SOURCE:-virt.monitor}"
AUDIO_RATE=48000

usage() {
    sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'
    exit "${1:-0}"
}

while [ $# -gt 0 ]; do
    case "$1" in
        -o|--output) OUT=$2; shift 2 ;;
        -d|--duration) DURATION=$2; shift 2 ;;
        -s|--size) SIZE=$2; shift 2 ;;
        -r|--fps) FPS=$2; shift 2 ;;
        -b|--bitrate) BITRATE=$2; shift 2 ;;
        --backend) BACKEND=$2; shift 2 ;;
        --no-audio) WITH_AUDIO=0; shift ;;
        --start-env) START_ENV=1; shift ;;
        -h|--help) usage 0 ;;
        *) echo "record.sh: unknown argument: $1" >&2; usage 1 ;;
    esac
done

[ -n "$OUT" ] || { echo "record.sh: -o/--output is required" >&2; usage 1; }
case "$BACKEND" in
    wayland|x11grab) ;;
    *) echo "record.sh: --backend must be wayland or x11grab" >&2; exit 1 ;;
esac
mkdir -p "$(dirname "$OUT")"

WORK=$(mktemp -d "${TMPDIR:-/tmp}/record.XXXXXX")
VID="$WORK/video.mp4"
AUD="$WORK/audio.m4a"
VPID=""; APID=""; CLEANUP_DONE=0

cleanup() {
    [ "$CLEANUP_DONE" = 1 ] && return 0
    CLEANUP_DONE=1
    for p in "$VPID" "$APID"; do
        [ -n "$p" ] && kill "$p" 2>/dev/null || true
    done
    wait 2>/dev/null || true
    rm -rf "$WORK"
}
trap cleanup EXIT INT TERM

if [ "$START_ENV" = 1 ]; then
    if [ "$BACKEND" = wayland ]; then
        renderer_start_wayland || exit 1
    else
        renderer_start_x || exit 1
    fi
    renderer_start_audio || exit 1
else
    renderer_prepare_runtime_dir
fi
export DISPLAY=${DISPLAY:-:99}
export PULSE_SERVER=${PULSE_SERVER:-unix:/tmp/pulse-native}

renderer_log "recording ${DURATION}s ${SIZE}@${FPS} from ${BACKEND} -> $OUT"

# --- video process ----------------------------------------------------------
if [ "$BACKEND" = wayland ]; then
    # wf-recorder renders/encodes in one process; -r pins the capture rate so a
    # static scene still produces exactly FPS frames (no damage-driven gaps).
    wf-recorder -o "$RENDERER_WAYLAND_OUTPUT" -r "$FPS" -f "$VID" \
        --codec h264_vaapi --codec-param "qp=${VAAPI_QP}" \
        >"$WORK/wf-recorder.log" 2>&1 &
    VPID=$!
else
    ffmpeg -hide_banner -loglevel warning -nostdin \
        -f x11grab -draw_mouse 0 -framerate "$FPS" -video_size "$SIZE" -i "$DISPLAY.0" \
        -t "$DURATION" \
        -vaapi_device "$VAAPI_DEVICE" \
        -vf "format=nv12,hwupload" \
        -c:v h264_vaapi -profile:v high -b:v "$BITRATE" -maxrate "$BITRATE" \
        -g $((FPS * 2)) -rc_mode CQP -qp "$VAAPI_QP" \
        -movflags +faststart \
        "$VID" &
    VPID=$!
fi

# --- audio process (separate!) ---------------------------------------------
if [ "$WITH_AUDIO" = 1 ]; then
    ffmpeg -hide_banner -loglevel warning -nostdin \
        -f pulse -i "$AUDIO_SOURCE" -t "$DURATION" \
        -ac 2 -ar "$AUDIO_RATE" -c:a aac -b:a 160k \
        "$AUD" >"$WORK/ffmpeg-audio.log" 2>&1 &
    APID=$!
fi

FAIL=0
if [ "$BACKEND" = wayland ]; then
    # wf-recorder has no -t: stop it with SIGINT after DURATION and give it time
    # to finalise the mp4 (moov). SIGKILL before that leaves an unplayable file.
    sleep "$DURATION"
    kill -INT "$VPID" 2>/dev/null || true
    for _ in $(seq 1 60); do kill -0 "$VPID" 2>/dev/null || break; sleep 0.5; done
    kill -9 "$VPID" 2>/dev/null || true
    wait "$VPID" 2>/dev/null || FAIL=1
else
    wait "$VPID" || FAIL=1
fi
if [ -n "$APID" ]; then wait "$APID" || FAIL=1; fi

if [ ! -s "$VID" ]; then
    renderer_log "video capture produced no file; wf/ffmpeg log follows:"
    cat "$WORK/wf-recorder.log" "$WORK/ffmpeg-audio.log" 2>/dev/null >&2 || true
    exit 1
fi

if [ "$WITH_AUDIO" = 1 ] && [ -s "$AUD" ] && [ "$FAIL" = 0 ]; then
    # mux without re-encoding; -shortest keeps the two streams aligned.
    ffmpeg -hide_banner -loglevel warning -nostdin \
        -i "$VID" -i "$AUD" -map 0:v:0 -map 1:a:0 \
        -c copy -shortest -movflags +faststart "$OUT" -y
else
    renderer_log "audio stream missing/failed; delivering video only"
    cp -f "$VID" "$OUT"
fi

renderer_log "wrote $OUT ($(du -h "$OUT" | cut -f1))"
exit "$FAIL"
