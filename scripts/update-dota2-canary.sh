#!/usr/bin/env bash
# Nightly idle-window Dota 2 client update & Stage B canary smoke check.
#
# Intended for host cron / systemd timer (e.g. 04:30 daily):
#   30 4 * * * cd /path/to/dotamoment && ./scripts/update-dota2-canary.sh >> data/update-canary.log 2>&1
#
# Flow (docs/phase1-spec.md §2 WS4.3):
#   1. Query ${SERVER_URL}/readyz and strictly verify `inflight_jobs == 0`
#      (analyzing + ready_to_render + rendering). Retry up to IDLE_MAX_RETRIES
#      (default 3) spaced by IDLE_RETRY_INTERVAL_SEC (default 300s). If busy or
#      unreachable, skip this window cleanly (exit 0) — NEVER kill active renders.
#   2. Verify STEAM_USER is configured (skip + alert if missing), stop renderer,
#      and run non-interactive `fetch-dota2.sh` in a temporary container with
#      `data/steamhome:/root` mounted so cached Steam credentials are reused.
#   3. Run Stage B canary smoke test (`verify-stage-b.sh -m <demo> -d 5`) in a
#      temporary container against CANARY_DEMO_PATH (or newest data/replays/*.dem).
#   4. Restart renderer when healthy (or if gameinfo.gi remains intact on canary
#      failure, restart with alert) and send webhook alerts on any failure.

set -euo pipefail

SCRIPT_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_DIR=$(cd "$SCRIPT_DIR/.." && pwd)
cd "$REPO_DIR"

# Load defaults from .env without overriding variables already exported by caller.
if [ -f .env ]; then
    while IFS= read -r line || [ -n "$line" ]; do
        line="${line%$'\r'}"
        case "$line" in
            ''|'#'*) continue ;;
            *=*)
                key="${line%%=*}"
                val="${line#*=}"
                key="${key#"${key%%[![:space:]]*}"}"
                key="${key%"${key##*[![:space:]]}"}"
                if [[ "$key" =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]] && [ -z "${!key+x}" ]; then
                    val="${val%\"}"
                    val="${val#\"}"
                    val="${val%\'}"
                    val="${val#\'}"
                    export "$key=$val"
                fi
                ;;
        esac
    done < .env
fi

DOTAMOMENT_PORT="${DOTAMOMENT_PORT:-8080}"
DOTAMOMENT_VERSION="${DOTAMOMENT_VERSION:-0.1}"
SERVER_URL="${SERVER_URL:-http://127.0.0.1:${DOTAMOMENT_PORT}}"
DATA_DIR="${DATA_DIR:-$PWD/data}"
STEAM_HOME_DIR="${STEAM_HOME_DIR:-$DATA_DIR/steamhome}"
RENDERER_IMAGE="${RENDERER_IMAGE:-dotamoment/renderer:${DOTAMOMENT_VERSION}}"
VIDEO_GID="${VIDEO_GID:-44}"
RENDER_GID="${RENDER_GID:-109}"
LIBVA_DRIVER_NAME="${LIBVA_DRIVER_NAME:-}"
HTTP_PROXY="${HTTP_PROXY:-}"
HTTPS_PROXY="${HTTPS_PROXY:-}"
STEAM_USER="${STEAM_USER:-}"
CANARY_DEMO_PATH="${CANARY_DEMO_PATH:-}"
CANARY_DURATION_SEC="${CANARY_DURATION_SEC:-5}"
IDLE_MAX_RETRIES="${IDLE_MAX_RETRIES:-3}"
IDLE_RETRY_INTERVAL_SEC="${IDLE_RETRY_INTERVAL_SEC:-300}"
ALERT_WEBHOOK_URL="${ALERT_WEBHOOK_URL:-}"
ALERT_WEBHOOK_FORMAT="${ALERT_WEBHOOK_FORMAT:-generic}"

# Compose command (auto-detect docker-compose.prod.yml when present).
COMPOSE_ARGS=(-f docker-compose.yml)
if [ -f docker-compose.prod.yml ]; then
    COMPOSE_ARGS+=(-f docker-compose.prod.yml)
fi

log() {
    printf '[%s] [update-dota2-canary] %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"
}

send_alert() {
    local severity="$1"
    local title="$2"
    local message="$3"

    log "ALERT [$severity] $title: $message"
    if [ -z "$ALERT_WEBHOOK_URL" ]; then
        return 0
    fi

    local payload
    payload=$(python3 - "$ALERT_WEBHOOK_FORMAT" "$severity" "$title" "$message" <<'PY'
import datetime, json, sys

fmt, severity, title, message = sys.argv[1:5]
ts = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
text = f"[{severity.upper()}] {title}\n{message}\n({ts})"

if fmt == "feishu":
    body = {"msg_type": "text", "content": {"text": text}}
elif fmt == "wecom":
    body = {"msgtype": "text", "text": {"content": text}}
else:
    body = {
        "event": "dota2_canary_update",
        "severity": severity,
        "title": title,
        "message": message,
        "timestamp": ts,
        "meta": {"source": "update-dota2-canary.sh"},
    }
print(json.dumps(body, ensure_ascii=False))
PY
    ) || return 0

    curl -fsS --max-time 10 \
        -H "Content-Type: application/json" \
        -X POST \
        -d "$payload" \
        "$ALERT_WEBHOOK_URL" >/dev/null 2>&1 || log "WARN: failed to deliver webhook alert"
}

check_inflight_jobs() {
    local body
    # Note: /readyz may return 503 when READY_REQUIRE_WORKER=1 and worker is offline,
    # yet still return a valid JSON body containing `inflight_jobs`.
    body=$(curl -sS --max-time 10 "${SERVER_URL%/}/readyz" 2>/dev/null) || return 1
    python3 -c '
import json, sys
try:
    data = json.loads(sys.stdin.read())
except Exception:
    sys.exit(2)
val = data.get("inflight_jobs")
if isinstance(val, bool) or not isinstance(val, int):
    sys.exit(3)
print(val)
' <<<"$body"
}

wait_for_idle_window() {
    local attempt=1
    while [ "$attempt" -le "$IDLE_MAX_RETRIES" ]; do
        local inflight=""
        if inflight=$(check_inflight_jobs); then
            if [ "$inflight" = "0" ]; then
                log "Control plane idle (inflight_jobs=0); safe to proceed with update."
                return 0
            fi
            log "Control plane busy (inflight_jobs=$inflight) [attempt $attempt/$IDLE_MAX_RETRIES]."
        else
            log "Control plane /readyz unreachable or missing inflight_jobs [attempt $attempt/$IDLE_MAX_RETRIES]."
        fi

        if [ "$attempt" -lt "$IDLE_MAX_RETRIES" ]; then
            log "Waiting ${IDLE_RETRY_INTERVAL_SEC}s before next idle check..."
            sleep "$IDLE_RETRY_INTERVAL_SEC"
        fi
        attempt=$((attempt + 1))
    done

    log "Skipping Dota 2 update window: server remained busy or unreachable after $IDLE_MAX_RETRIES attempts."
    return 1
}

resolve_canary_demo_container_path() {
    local host_demo="$CANARY_DEMO_PATH"
    if [ -z "$host_demo" ]; then
        if [ -d "$DATA_DIR/replays" ]; then
            host_demo=$(find "$DATA_DIR/replays" -maxdepth 1 -type f -name '*.dem' -printf '%T@ %p\n' 2>/dev/null \
                | sort -nr | head -n 1 | cut -d' ' -f2- || true)
        fi
    fi

    if [ -z "$host_demo" ]; then
        return 1
    fi

    case "$host_demo" in
        /data/*)
            printf '%s\n' "$host_demo"
            ;;
        "$DATA_DIR"/*)
            printf '/data/%s\n' "${host_demo#"$DATA_DIR"/}"
            ;;
        *)
            local abs_demo
            abs_demo=$(cd "$(dirname "$host_demo")" && pwd)/$(basename "$host_demo")
            if [[ "$abs_demo" == "$DATA_DIR"/* ]]; then
                printf '/data/%s\n' "${abs_demo#"$DATA_DIR"/}"
            else
                log "WARN: CANARY_DEMO_PATH ($host_demo) is outside DATA_DIR ($DATA_DIR); passing path as-is."
                printf '%s\n' "$host_demo"
            fi
            ;;
    esac
}

client_is_intact() {
    [ -f "$DATA_DIR/dota2/game/dota/gameinfo.gi" ] && [ -x "$DATA_DIR/dota2/game/bin/linuxsteamrt64/dota2" ]
}

LOG_TMP=$(mktemp /tmp/dota2-canary.XXXXXX.log)
RENDERER_STOPPED=0

cleanup() {
    rm -f "$LOG_TMP"
}
trap cleanup EXIT

main() {
    # 1. Check STEAM_USER before stopping anything.
    if [ -z "$STEAM_USER" ]; then
        send_alert "warning" "Dota 2 自动更新跳过：未配置 STEAM_USER" \
            "未设置 STEAM_USER 环境变量，无法执行非交互 app_update 570（匿名登录无法获取完整客户端）。"
        exit 0
    fi

    # 2. Strict idle check: inflight_jobs MUST be 0 (never interrupt an active render).
    if ! wait_for_idle_window; then
        exit 0
    fi

    # 3. Stop renderer gracefully and run incremental SteamCMD update with persisted Steam home.
    mkdir -p "$STEAM_HOME_DIR" "$DATA_DIR/dota2" "$DATA_DIR/work/canary"

    log "Stopping renderer service..."
    docker compose "${COMPOSE_ARGS[@]}" stop renderer
    RENDERER_STOPPED=1

    log "Running non-interactive Dota 2 update (fetch-dota2.sh, STEAM_USER=$STEAM_USER)..."
    local update_rc=0
    : > "$LOG_TMP"
    docker run --rm --network host \
        -e STEAM_USER="$STEAM_USER" \
        -e DOTA2_DIR=/data/dota2 \
        -e HTTP_PROXY="$HTTP_PROXY" \
        -e HTTPS_PROXY="$HTTPS_PROXY" \
        -v "$STEAM_HOME_DIR:/root" \
        -v "$DATA_DIR:/data" \
        "$RENDERER_IMAGE" \
        fetch-dota2.sh >"$LOG_TMP" 2>&1 || update_rc=$?

    if [ "$update_rc" -ne 0 ]; then
        local tail_log
        tail_log=$(tail -n 40 "$LOG_TMP" 2>/dev/null || true)
        if client_is_intact; then
            log "Update failed (exit=$update_rc), but gameinfo.gi is intact; restarting renderer."
            docker compose "${COMPOSE_ARGS[@]}" start renderer || true
            send_alert "critical" "Dota 2 客户端更新失败（已恢复拉起 renderer）" \
                "阶段: fetch-dota2.sh (exit=$update_rc)\ngameinfo.gi 仍完好，已重新启动 renderer。\n尾部日志:\n$tail_log"
        else
            log "Update failed (exit=$update_rc) and client files are incomplete; keeping renderer stopped."
            send_alert "critical" "Dota 2 客户端更新失败且文件不完整（renderer 已保持停止）" \
                "阶段: fetch-dota2.sh (exit=$update_rc)\ngameinfo.gi 或 dota2 二进制缺失，需人工介入修复。\n尾部日志:\n$tail_log"
        fi
        exit 1
    fi
    log "Dota 2 client update completed cleanly."

    # 4. Canary smoke test via verify-stage-b.sh.
    local container_demo=""
    if ! container_demo=$(resolve_canary_demo_container_path); then
        log "WARN: no canary .dem found (CANARY_DEMO_PATH unset and no .dem in $DATA_DIR/replays); skipping Stage B smoke check."
        docker compose "${COMPOSE_ARGS[@]}" start renderer
        RENDERER_STOPPED=0
        send_alert "warning" "Dota 2 更新完成但跳过金丝雀冒烟（未找到 .dem 回放）" \
            "已在未运行冒烟验证的情况下重新启动 renderer，建议配置 CANARY_DEMO_PATH。"
        exit 0
    fi

    log "Running Stage B canary smoke test: verify-stage-b.sh -m $container_demo -d $CANARY_DURATION_SEC"
    local canary_rc=0
    : > "$LOG_TMP"
    docker run --rm --network host \
        --device /dev/dri:/dev/dri \
        --group-add "$VIDEO_GID" \
        --group-add "$RENDER_GID" \
        --shm-size 2gb \
        -e RENDERER_BACKEND=wayland \
        -e DOTA2_DIR=/data/dota2 \
        -e OUT_DIR=/data/work/canary \
        -e TAG=canary \
        -e LIBVA_DRIVER_NAME="$LIBVA_DRIVER_NAME" \
        -v "$DATA_DIR:/data" \
        "$RENDERER_IMAGE" \
        verify-stage-b.sh -m "$container_demo" -d "$CANARY_DURATION_SEC" >"$LOG_TMP" 2>&1 || canary_rc=$?

    if [ "$canary_rc" -ne 0 ]; then
        local tail_log
        tail_log=$(tail -n 40 "$LOG_TMP" 2>/dev/null || true)
        if client_is_intact; then
            log "Canary smoke test FAILED (exit=$canary_rc); gameinfo.gi is intact so restarting renderer with alert."
            docker compose "${COMPOSE_ARGS[@]}" start renderer || true
            send_alert "critical" "Dota 2 金丝雀冒烟失败（已带告警重启 renderer）" \
                "阶段: verify-stage-b.sh (exit=$canary_rc, demo=$container_demo)\ngameinfo.gi 完好，已拉起 renderer，请尽快排查渲染链路。\n尾部日志:\n$tail_log"
        else
            log "Canary smoke test FAILED (exit=$canary_rc) and client incomplete; leaving renderer stopped."
            send_alert "critical" "Dota 2 金丝雀冒烟失败且客户端异常（renderer 保持停止）" \
                "阶段: verify-stage-b.sh (exit=$canary_rc, demo=$container_demo)\n需人工介入检查 Dota 2 客户端。\n尾部日志:\n$tail_log"
        fi
        exit 1
    fi

    # 5. All green: bring renderer back online.
    log "Canary smoke test PASSED; starting renderer service..."
    docker compose "${COMPOSE_ARGS[@]}" start renderer
    RENDERER_STOPPED=0
    log "Nightly Dota 2 update & canary verification completed successfully."
}

main "$@"
