#!/bin/bash
# Container entrypoint: bring up a headless display + the PulseAudio null-sink,
# then exec the requested command.
#
#   docker run ... dotamoment/renderer:0.1                       # bash with env up
#   docker run ... dotamoment/renderer:0.1 record.sh ...         # record
#   docker run ... dotamoment/renderer:0.1 -- some-command
#
# RENDERER_BACKEND selects the display stack (docs/renderer-env.md §5):
#   x11     (default) : Xvfb :99. vkcube / X11-only clients / stage A checks.
#   wayland           : sway headless + Xwayland (:0). Required for Dota 2 —
#                       Xvfb cannot present a Vulkan swapchain.
#   none              : skip display bring-up.
# Set RENDERER_SKIP_ENV=1 to skip everything (pure diagnostics).
set -euo pipefail

# shellcheck source=/opt/renderer/xenv.sh
. /opt/renderer/xenv.sh

if [ "${RENDERER_SKIP_ENV:-0}" != "1" ]; then
    case "${RENDERER_BACKEND:-x11}" in
        wayland) renderer_start_wayland ;;
        x11)     renderer_start_x ;;
        none)    ;;
        *) echo "entrypoint: unknown RENDERER_BACKEND=${RENDERER_BACKEND}" >&2; exit 1 ;;
    esac
    renderer_start_audio
fi

# Hand PID 1 duties to tini (it is our parent): just exec the workload.
exec "$@"
