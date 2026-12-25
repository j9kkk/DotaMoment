# shellcheck shell=bash
# Shared display / PulseAudio bring-up helpers for the DotaMoment renderer image.
#
# Sourced by entrypoint.sh, record.sh, verify-stage-*.sh (and by worker.py if
# it prefers shell bring-up). Idempotent: calling twice is a no-op.
#
# libva treats an empty-but-set LIBVA_DRIVER_NAME as "load driver named ''" and
# fails to initialise, so unset it when empty to let libva auto-detect. An
# explicit value (e.g. radeonsi / iHD) is kept as-is.
#
# Two display backends exist for a reason (docs/renderer-env.md §5):
#
#   x11   : Xvfb :99. Cheap, enough for vkcube / ffmpeg-only checks (stage A).
#           It CANNOT present a Vulkan swapchain: Xvfb advertises the DRI3
#           extension but xcb_dri3_open has no DRM fd behind it, so RADV reports
#           "No DRI3 support detected - required for presentation" and Dota 2
#           dies with CreateSwapChain() / "graphics queue does not support
#           presenting a swapchain image".
#   wayland: sway --unsupported-gpu on the wlroots headless backend + Xwayland.
#           Xwayland does have a working DRI3 (dmabuf over wl_drm), so Dota 2
#           presents normally as an X11 client. Capture goes through
#           wlr-screencopy (wf-recorder), not x11grab.
#
# Contract (docs/renderer-env.md):
#   Xvfb backend   : DISPLAY=:99
#   Wayland backend: WAYLAND_DISPLAY=wayland-1, output HEADLESS-1 1920x1080@60Hz,
#                    Xwayland DISPLAY=:0
#   both           : XDG_RUNTIME_DIR=/tmp/xdg-runtime,
#                    PULSE_SERVER=unix:/tmp/pulse-native, sink "virt"
#                    (record virt.monitor).

if [ -z "${LIBVA_DRIVER_NAME:-}" ]; then
    unset LIBVA_DRIVER_NAME
fi

RENDERER_XVFB_LOG=${RENDERER_XVFB_LOG:-/tmp/xvfb.log}
RENDERER_PULSE_LOG=${RENDERER_PULSE_LOG:-/tmp/pulseaudio.log}
RENDERER_SCREEN=${RENDERER_SCREEN:-1920x1080x24}
RENDERER_XVFB_DEPTH=${RENDERER_XVFB_DEPTH:-24}
RENDERER_WAYLAND_LOG=${RENDERER_WAYLAND_LOG:-/tmp/sway.log}
RENDERER_WAYLAND_OUTPUT=${RENDERER_WAYLAND_OUTPUT:-HEADLESS-1}
RENDERER_WAYLAND_SCREEN=${RENDERER_WAYLAND_SCREEN:-1920x1080}
RENDERER_WAYLAND_REFRESH=${RENDERER_WAYLAND_REFRESH:-60}
RENDERER_XWAYLAND_DISPLAY=${RENDERER_XWAYLAND_DISPLAY:-:0}

renderer_log() { printf '[renderer] %s\n' "$*" >&2; }

renderer_prepare_runtime_dir() {
    export XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-/tmp/xdg-runtime}
    mkdir -p "$XDG_RUNTIME_DIR"
    chmod 700 "$XDG_RUNTIME_DIR"
}

renderer_x_ready() {
    [ -n "${DISPLAY:-}" ] || return 1
    xdpyinfo -display "$DISPLAY" >/dev/null 2>&1
}

renderer_start_x() {
    export DISPLAY=${DISPLAY:-:99}
    renderer_prepare_runtime_dir
    if renderer_x_ready; then
        renderer_log "X already up on $DISPLAY"
        return 0
    fi
    # -nolisten tcp: no X TCP listener; x11grab uses the unix socket.
    # +extension GLX: required for vkcube (Xvfb ships GLX by default).
    Xvfb "$DISPLAY" -screen 0 "$RENDERER_SCREEN" -nolisten tcp \
        >"$RENDERER_XVFB_LOG" 2>&1 &
    RENDERER_XVFB_PID=$!
    for _ in $(seq 1 100); do
        if renderer_x_ready; then
            renderer_log "Xvfb ready on $DISPLAY ($RENDERER_SCREEN) pid=$RENDERER_XVFB_PID"
            return 0
        fi
        sleep 0.1
    done
    renderer_log "Xvfb failed to come up on $DISPLAY; log follows:"
    cat "$RENDERER_XVFB_LOG" >&2 || true
    return 1
}

renderer_wayland_ready() {
    [ -n "${WAYLAND_DISPLAY:-}" ] || return 1
    [ -S "${XDG_RUNTIME_DIR:-/tmp/xdg-runtime}/${WAYLAND_DISPLAY}" ]
}

# sway picks the socket number itself (wayland-1 when wayland-0 is taken), so
# after starting it we have to discover the name instead of assuming one.
renderer_detect_wayland_display() {
    local f
    for f in "${XDG_RUNTIME_DIR:-/tmp/xdg-runtime}"/wayland-*; do
        if [ -S "$f" ]; then
            export WAYLAND_DISPLAY
            WAYLAND_DISPLAY=$(basename "$f")
            return 0
        fi
    done
    return 1
}

renderer_wayland_mode() {
    local mode="${1:-${RENDERER_WAYLAND_SCREEN:-1920x1080}}"
    local refresh="${2:-${RENDERER_WAYLAND_REFRESH:-60}}"
    refresh="${refresh%Hz}"
    refresh="${refresh%hz}"
    refresh="${refresh:-60}"
    case "$mode" in
        *@*) printf '%s\n' "$mode" ;;
        *) printf '%s@%sHz\n' "$mode" "$refresh" ;;
    esac
}

# Bring up sway on the wlroots headless backend plus Xwayland.
# Exports WAYLAND_DISPLAY and DISPLAY (=:0, the Xwayland server) on success.
renderer_start_wayland() {
    renderer_prepare_runtime_dir
    if pgrep -x sway >/dev/null 2>&1; then
        renderer_detect_wayland_display || true
        # NOTE: never honour an inherited DISPLAY here. The image ships
        # DISPLAY=:99, but in wayland mode the game must talk to Xwayland (:0);
        # keeping :99 made SDL3 fall back to a native Wayland surface where
        # xdotool cannot inject anything (upstream P0-1 bug).
        export DISPLAY=$RENDERER_XWAYLAND_DISPLAY
        renderer_log "sway already running ($WAYLAND_DISPLAY), Xwayland on $DISPLAY"
        return 0
    fi
    if renderer_wayland_ready; then
        export DISPLAY=$RENDERER_XWAYLAND_DISPLAY
        renderer_log "Wayland already up ($WAYLAND_DISPLAY), Xwayland on $DISPLAY"
        return 0
    fi
    local conf=/tmp/renderer-sway.conf
    local wayland_mode
    wayland_mode=$(renderer_wayland_mode "$RENDERER_WAYLAND_SCREEN" "$RENDERER_WAYLAND_REFRESH")
    cat >"$conf" <<EOF
output ${RENDERER_WAYLAND_OUTPUT} resolution ${wayland_mode}
xwayland force
EOF
    WLR_BACKENDS=headless WLR_RENDERER=gles2 WLR_LIBINPUT_NO_DEVICES=1 \
        sway --unsupported-gpu -c "$conf" >"$RENDERER_WAYLAND_LOG" 2>&1 &
    RENDERER_SWAY_PID=$!
    for _ in $(seq 1 100); do
        renderer_detect_wayland_display && break
        sleep 0.1
    done
    if ! renderer_wayland_ready; then
        renderer_log "sway failed to come up; log follows:"
        cat "$RENDERER_WAYLAND_LOG" >&2 || true
        return 1
    fi
    export WAYLAND_DISPLAY
    export DISPLAY=$RENDERER_XWAYLAND_DISPLAY
    # Xwayland only binds its socket a moment after sway starts.
    for _ in $(seq 1 100); do
        [ -S /tmp/.X11-unix/X0 ] && break
        sleep 0.1
    done
    if renderer_x_ready; then
        renderer_log "sway ready ($WAYLAND_DISPLAY, output $RENDERER_WAYLAND_OUTPUT $wayland_mode), Xwayland on $DISPLAY"
        return 0
    fi
    renderer_log "Xwayland did not come up on $DISPLAY; sway log follows:"
    tail -n 20 "$RENDERER_WAYLAND_LOG" >&2 || true
    return 1
}

renderer_audio_ready() {
    pactl info >/dev/null 2>&1
}

renderer_start_audio() {
    export PULSE_SERVER=${PULSE_SERVER:-unix:/tmp/pulse-native}
    renderer_prepare_runtime_dir
    if renderer_audio_ready; then
        renderer_log "PulseAudio already up ($PULSE_SERVER)"
    else
        # --system is NOT usable here (Access denied as root); -n + explicit
        # null-sink + native unix socket is the combination that works.
        pulseaudio -n --daemonize=yes --exit-idle-time=-1 \
            --load="module-null-sink sink_name=virt rate=48000 channels=2" \
            --load="module-native-protocol-unix socket=/tmp/pulse-native auth-anonymous=1" \
            >"$RENDERER_PULSE_LOG" 2>&1 || true
        for _ in $(seq 1 100); do
            renderer_audio_ready && break
            sleep 0.1
        done
        if ! renderer_audio_ready; then
            renderer_log "PulseAudio failed to come up; log follows:"
            cat "$RENDERER_PULSE_LOG" >&2 || true
            return 1
        fi
        renderer_log "PulseAudio ready ($PULSE_SERVER, null-sink virt)"
    fi
    pactl set-default-sink virt >/dev/null 2>&1 || true
}

# Stop everything we started (used by scripts, not by the long-running entrypoint).
renderer_stop() {
    if [ -n "${RENDERER_SWAY_PID:-}" ]; then
        kill "$RENDERER_SWAY_PID" 2>/dev/null || true
        unset RENDERER_SWAY_PID
    fi
    if [ -n "${RENDERER_XVFB_PID:-}" ]; then
        kill "$RENDERER_XVFB_PID" 2>/dev/null || true
        unset RENDERER_XVFB_PID
    fi
}
