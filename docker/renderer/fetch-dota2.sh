#!/bin/bash
# Fetch / update the Dota 2 Linux client (AppID 570) into $DOTA2_DIR.
#
#   fetch-dota2.sh                 # anonymous (INCOMPLETE: only ~775 MB, no gameinfo.gi)
#   STEAM_USER=<login> fetch-dota2.sh
#       -> prompts for the password / Steam Guard code interactively
#   docker run -it --network host \
#       -e STEAM_USER=<login> -v "$PWD/data/dota2:/data/dota2" \
#       dotamoment/renderer:0.1 fetch-dota2.sh
#
# Anonymous login CANNOT produce a runnable client: it downloads 775 MB of
# binaries/shader vpks and no `dota/gameinfo.gi` or `pak01.vpk`, so the game
# dies with "FATAL ERROR: Application unable to load gameinfo.gi". A real Steam
# account that owns Dota 2 is required (see docs/renderer-env.md §6).
#
# If the Valve CDN is not directly reachable, pass the proxy through the
# environment (`-e HTTP_PROXY=<proxy> -e HTTPS_PROXY=<proxy>`); nothing is
# hardcoded.
set -euo pipefail

DEST=${DOTA2_DIR:-/data/dota2}
RUNTIME_DIR=${STEAM_RUNTIME_DIR:-/data/steamruntime}
APPID=${STEAM_APPID:-570}
STEAMCMD=${STEAMCMD:-/opt/steamcmd/steamcmd.sh}
RUNTIME_APPID=1628350   # Steam Linux Runtime 3.0 (Sniper); needed by the client
VALIDATE=${VALIDATE:-0}

export HOME=${HOME:-/root}
[ -n "${HTTP_PROXY:-}" ] && export HTTP_PROXY
[ -n "${HTTPS_PROXY:-}" ] && export HTTPS_PROXY

log() { printf '[fetch-dota2] %s\n' "$*" >&2; }

[ -x "$STEAMCMD" ] || { log "steamcmd not found at $STEAMCMD"; exit 1; }
mkdir -p "$DEST"

if [ -n "${STEAM_USER:-}" ]; then
    log "logging in as $STEAM_USER (interactive password / Steam Guard)"
    LOGIN_ARGS=(+login "$STEAM_USER")
else
    log "ANONYMOUS login: this will NOT produce a runnable client (needs a real account)"
    LOGIN_ARGS=(+login anonymous)
fi

EXTRA=()
[ "$VALIDATE" = 1 ] && EXTRA=(validate)

# The Steam Linux Runtime (1628350) would otherwise be unpacked into the same
# directory as the game; keep it in its own dir.
log "installing the Steam Linux Runtime ($RUNTIME_APPID) into $RUNTIME_DIR"
mkdir -p "$RUNTIME_DIR"
"$STEAMCMD" \
    +@sSteamCmdForcePlatformType linux \
    +@sSteamCmdForcePlatformBitness 64 \
    "${LOGIN_ARGS[@]}" \
    +force_install_dir "$RUNTIME_DIR" \
    +app_update "$RUNTIME_APPID" \
    +quit || log "runtime install failed (non-fatal for stage B recording)"

log "installing app $APPID into $DEST (proxy ${HTTP_PROXY:-none})"
"$STEAMCMD" \
    +@sSteamCmdForcePlatformType linux \
    +@sSteamCmdForcePlatformBitness 64 \
    "${LOGIN_ARGS[@]}" \
    +force_install_dir "$DEST" \
    +app_update "$APPID" "${EXTRA[@]}" \
    +quit
rc=$?
[ "$rc" = 0 ] || { log "steamcmd exited $rc"; exit "$rc"; }

# ---------------------------------------------------------------- sanity ----
GAMEINFO="$DEST/game/dota/gameinfo.gi"
PAK="$DEST/game/dota/pak01.vpk"
BIN="$DEST/game/bin/linuxsteamrt64/dota2"

ok=1
for f in "$GAMEINFO" "$PAK" "$BIN"; do
    if [ -e "$f" ]; then
        log "present: $f ($(du -h "$f" | cut -f1))"
    else
        log "MISSING: $f"; ok=0
    fi
done

SIZE=$(du -sh "$DEST" 2>/dev/null | cut -f1)
log "client size: $SIZE"

if [ "$ok" = 1 ]; then
    log "Dota 2 client looks complete; ready for verify-stage-b.sh"
else
    log "client INCOMPLETE (anonymous login is the usual cause)"
    exit 2
fi
