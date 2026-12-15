#!/bin/bash
# Stage A acceptance: headless GPU rendering + dual-process capture.
#
#   verify-stage-a.sh                      # inside the renderer container
#   docker run --rm --device /dev/dri:/dev/dri \
#     --group-add 44 --group-add 109 \
#     -v "$PWD/data/outputs:/data/outputs" dotamoment/renderer:0.1 verify-stage-a.sh
#
# Asserts (all must pass):
#   1. Vulkan reports a real GPU device (not llvmpipe/lavapipe)
#   2. The VAAPI driver exposes H.264 EncSlice (hardware encode); any driver
#      that advertises `VAProfileH264.*EncSlice` is accepted
#   3. vkcube renders on Xvfb :99 and ≥5 s is captured at 1920x1080 60fps via
#      x11grab→h264_vaapi (video process) + virt.monitor→AAC (audio process)
#   4. ffprobe: h264 1920x1080 60fps, AAC 48k stereo, ≤5% frame loss,
#      |video_dur - audio_dur| ≤ 0.2 s
#   5. extracted frame is not black (YAVG > 8), audio is not silent (RMS > -60 dB)
#
# Exit 0 = stage A verified. Artifacts land in $OUT_DIR (default /data/outputs).
set -uo pipefail

# shellcheck source=/opt/renderer/xenv.sh
. /opt/renderer/xenv.sh

OUT_DIR=${OUT_DIR:-/data/outputs}
VAAPI_DEVICE=${VAAPI_DEVICE:-/dev/dri/renderD128}
DURATION=${DURATION:-8}
SIZE=${SIZE:-1920x1080}
FPS=${FPS:-60}
TAG=${TAG:-stageA}
mkdir -p "$OUT_DIR"
MP4="$OUT_DIR/${TAG}_av.mp4"
FRAME="$OUT_DIR/${TAG}_frame.png"

FAILED=0
pass() { printf '%s\n' "PASS  $*"; }
fail() { printf '%s\n' "FAIL  $*"; FAILED=1; }
info() { printf '%s\n' "---   $*"; }

cleanup() {
    # exact-process-name match: `pkill -f` would also hit shells whose command
    # line merely mentions vkcube/sine.
    pkill -x vkcube 2>/dev/null || true
    pkill -f 'lavfi.*sine' 2>/dev/null || true
    if [ "$FAILED" != 0 ]; then
        info "tail of /tmp/xvfb.log:"; tail -n 20 /tmp/xvfb.log 2>/dev/null >&2 || true
        info "tail of /tmp/vkcube.log:"; tail -n 20 /tmp/vkcube.log 2>/dev/null >&2 || true
    fi
}
trap cleanup EXIT

renderer_start_x || { echo "FAIL  Xvfb did not start"; exit 1; }
renderer_start_audio || { echo "FAIL  PulseAudio did not start"; exit 1; }

# ---------------------------------------------------------------- 1. Vulkan --
VK_SUMMARY=$(vulkaninfo --summary 2>/dev/null)
DEVICE=$(printf '%s\n' "$VK_SUMMARY" | grep -m1 'deviceName' | sed 's/.*= *//')
DRIVER=$(printf '%s\n' "$VK_SUMMARY" | grep -m1 'driverName' | sed 's/.*= *//')
info "vulkan deviceName=$DEVICE driverName=$DRIVER"
if [ -n "$DEVICE$DRIVER" ] && printf '%s' "$DRIVER $DEVICE" | grep -qiE 'llvmpipe|swrast|lavapipe'; then
    fail "Vulkan fell back to a software rasteriser ($DRIVER / $DEVICE)"
elif [ -n "$DEVICE$DRIVER" ]; then
    pass "Vulkan runs on a GPU device ($DRIVER / $DEVICE)"
else
    fail "no Vulkan device reported by vulkaninfo"
fi

# ----------------------------------------------------------------- 2. VAAPI --
# NOTE: libva must be queried on the DRM node. With DISPLAY set it tries the
# X11/wayland path first and the driver init can fail inside Xvfb (no DRI3) —
# that is a libva display-probe artefact, not a missing encoder.
VAINFO=$(DISPLAY= vainfo --display drm --device "$VAAPI_DEVICE" 2>/dev/null)
info "vainfo: $(printf '%s\n' "$VAINFO" | grep -m1 'Driver version')"
if printf '%s' "$VAINFO" | grep -qE 'VAProfileH264[A-Za-z0-9]* *:.*EncSlice'; then
    pass "VAAPI exposes H.264 EncSlice (hardware encode)"
else
    fail "VAAPI H.264 EncSlice missing on $VAAPI_DEVICE"
fi

# ---------------------------------------------------- 3. capture with vkcube --
# 440 Hz tone into the null sink so virt.monitor carries real audio.
ffmpeg -hide_banner -loglevel error -nostdin -re \
    -f lavfi -i "sine=frequency=440:sample_rate=48000:duration=$((DURATION + 6))" \
    -f pulse virt >/tmp/tone.log 2>&1 &
TONE_PID=$!

vkcube --width 1920 --height 1080 >/tmp/vkcube.log 2>&1 &
VCUBE_PID=$!
sleep 4
if kill -0 "$VCUBE_PID" 2>/dev/null; then
    pass "vkcube is running on $DISPLAY (1920x1080)"
else
    fail "vkcube exited early"; tail -n 20 /tmp/vkcube.log >&2 || true
fi

record.sh -o "$MP4" -d "$DURATION" -s "$SIZE" -r "$FPS" -b 12M --backend x11grab || fail "record.sh failed"
kill "$VCUBE_PID" "$TONE_PID" 2>/dev/null || true
wait 2>/dev/null || true
[ -s "$MP4" ] || { fail "no output file at $MP4"; exit 1; }

# ------------------------------------------------------ 4. ffprobe assertions --
vprobe() { ffprobe -v error -select_streams v:0 -show_entries "stream=$1" -of csv=p=0 "$MP4"; }
aprobe() { ffprobe -v error -select_streams a:0 -show_entries "stream=$1" -of csv=p=0 "$MP4"; }
VCODEC=$(vprobe codec_name); VW=$(vprobe width); VH=$(vprobe height)
VFPS=$(vprobe avg_frame_rate); VPIX=$(vprobe pix_fmt)
ACODEC=$(aprobe codec_name); ARATE=$(aprobe sample_rate); ACH=$(aprobe channels)
info "video: codec=$VCODEC ${VW}x${VH} fps=$VFPS pix_fmt=$VPIX"
info "audio: codec=$ACODEC rate=$ARATE ch=$ACH"

[ "$VCODEC" = h264 ] && [ "$VW" = 1920 ] && [ "$VH" = 1080 ] && [ "$VFPS" = "60/1" ] \
    && pass "video is H.264 1920x1080 @ 60fps" \
    || fail "unexpected video stream: $VCODEC ${VW}x${VH} fps=$VFPS"
[ "$ACODEC" = aac ] && [ "$ARATE" = 48000 ] && [ "$ACH" = 2 ] \
    && pass "audio is AAC 48000 Hz stereo" \
    || fail "unexpected audio stream: $ACODEC rate=$ARATE ch=$ACH"

VDUR=$(vprobe duration); ADUR=$(aprobe duration)
info "durations: video=${VDUR}s audio=${ADUR}s"
awk -v v="$VDUR" -v a="$ADUR" 'BEGIN { d = v - a; if (d < 0) d = -d; exit !(d <= 0.2) }' \
    && pass "video/audio durations agree within 0.2 s" \
    || fail "A/V duration mismatch (video=$VDUR audio=$ADUR)"

NFRAMES=$(ffprobe -v error -count_frames -select_streams v:0 \
    -show_entries stream=nb_read_frames -of csv=p=0 "$MP4")
EXPECTED=$(awk -v f="$FPS" -v d="$DURATION" 'BEGIN { printf "%d", f * d }')
info "frames: got=$NFRAMES expected≈$EXPECTED (${DURATION}s @ ${FPS}fps)"
awk -v n="$NFRAMES" -v e="$EXPECTED" 'BEGIN { exit !(n >= e * 0.95) }' \
    && pass "no significant frame loss ($NFRAMES >= 95% of $EXPECTED)" \
    || fail "frame loss too high: $NFRAMES of $EXPECTED"

# --------------------------------------- 5. frame not black / audio not silent --
ffmpeg -hide_banner -loglevel error -nostdin -ss 3 -i "$MP4" -vframes 1 "$FRAME" -y
YAVG=$(ffmpeg -hide_banner -nostdin -i "$FRAME" -vf signalstats,metadata=print:key=lavfi.signalstats.YAVG -f null - 2>&1 \
    | grep -o 'YAVG=[0-9.]*' | head -1 | cut -d= -f2)
info "frame YAVG=${YAVG:-n/a}  ($FRAME)"
awk -v y="${YAVG:-0}" 'BEGIN { exit !(y > 8) }' \
    && pass "captured frame is not black (YAVG $YAVG > 8)" \
    || fail "captured frame looks black (YAVG ${YAVG:-0})"

RMS=$(ffmpeg -hide_banner -nostdin -i "$MP4" -vn -af astats=measure_overall=RMS_level:measure_perchannel=none -f null - 2>&1 \
    | grep -m1 'RMS level dB' | sed 's/.*: *//')
info "audio RMS level: ${RMS:-n/a} dB"
awk -v r="${RMS:--999}" 'BEGIN { exit !(r > -60) }' \
    && pass "captured audio is not silent (RMS ${RMS:-n/a} dB > -60)" \
    || fail "captured audio is silent (RMS ${RMS:-n/a} dB)"

echo
if [ "$FAILED" = 0 ]; then
    echo "STAGE A RESULT: PASS"
    echo "artifact: $MP4"
    echo "frame:    $FRAME"
else
    echo "STAGE A RESULT: FAIL"
fi
exit "$FAILED"
