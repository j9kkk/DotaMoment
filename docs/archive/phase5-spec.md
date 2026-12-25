# DotaMoment Phase 5（Stage C：`v0.5-infra`）技术细化方案与验收目标

> **阶段定位**：单机极致性能、配置收口与多节点就绪（C → B → A 演进路线第一阶段）  
> **前置基线**：Phase 1–4 工程闭环、邮箱用户体系、重构版高光检测引擎与 `CameraDirector`、多 Worker 最小堆 ETA 预估与 VConsole2 稳定性加固均已验收落地。  
> **适用范围**：本文档是 Stage C（Wave 1 / Wave 2 / Wave 3）全部并行开发与集成验收的冻结契约基线。

---

## 1. 阶段目标与硬性工程约束

### 1.1 五大 Workstream 总览

1. **WS1 — P0 配置漂移修复、CI 门禁与 SQLite 在线热备**：
   - 修复精简模板（`0e84d0c`）遗留的旧默认模板（`esports-clean-16x9`）与旧收费高级模板（`douyin-headline-9x16`）漂移，统一对齐为现存默认模板 `cinema-combat-16x9` 与默认高级模板 `combat-rush-9x16,phonk-montage-9x16`；
   - 冻结 [web/index.html](../../web/index.html)（仅保留为极端无 `web/dist` 回退），更新 [README.md](../../README.md) 至当前架构与模板矩阵；
   - 落地 `.github/workflows/ci.yml`（Go / Renderer Python / React Frontend / MiniProgram 4 轨并行门禁）；
   - 在 Go 控制面内置零依赖 SQLite 在线热备（`internal/jobs/backup.go`，基于 `VACUUM INTO` + gzip + 本地轮转 + 可选 S3 上传）与恢复演练脚本 `scripts/restore-db.sh`。
2. **WS2 — 单机 GPU 锁拆离 + `gpu_record` / `compose_only` 能力分流与双池 ETA**：
   - 缩窄 [renderer/worker.py](../../renderer/worker.py) / [renderer/recorder.py](../../renderer/recorder.py) 的 `GpuRenderLock` 临界区，仅包裹 Dota 2 冷录与母带落盘；命中母带、FFmpeg 合成、封面提取与 HTTP 上传全部移出锁外，配合 per-match `MasterDirLock` 与 Double-Check 杜绝同局重复冷录；
   - 扩展 `POST /api/worker/claim` 支持可选请求头 `X-Worker-Capability: full | gpu_record | compose_only`（缺省 `full`，向后兼容）；新增 `Store.MatchesMasterTape` 精确校验 `timeline.json`（含 `clips` 的 `id/start_tick/end_tick/camera_mode` 与文件存在性）；
   - 新增 `POST /api/worker/jobs/{id}/release` 无损回队接口（不递增 `retry_count`、不退款、标记 `jobs.needs_record=1` 防 `compose_only` 死循环）；
   - 升级 `ETACalculator` 支持 GPU 池 + Compose 池双堆仿真；在 [docker-compose.prod.yml](../../docker-compose.prod.yml) 新增可选 `compose-worker` 服务（`profiles: ["multi-worker"]`）。
3. **WS3 — 跨节点母带 S3 共享同步（默认 `MASTER_SYNC_ENABLED=0`）**：
   - 在 [internal/storage/s3.go](../../internal/storage/s3.go) 扩展 AWS SigV4 `PresignPut` / `PresignGet` 能力；
   - 新增 `master_tapes` SQLite 表记录远端母带指纹、清单与过期时间，并与 `Cleaner` 联动清理过期 S3 母带对象；
   - 新增 `POST /api/worker/masters/presign-upload`、`POST /api/worker/masters/commit` 与 `GET /api/worker/masters/{match_id}/{steam32_id}/presign-download` 三个内部接口，支持 Worker 预签名直传/直拉，不经过控制面中转大流量。
4. **WS4 — 可观测性升级（零依赖 Prometheus `/metrics` + Admin 性能摘要 + 告警增强）**：
   - 新增 `internal/obs/metrics.go`：零外部依赖实现线程安全 `Counter` / `Gauge` / `Histogram` 及标准 Prometheus Text 0.0.4 输出；
   - 暴露 `GET /metrics`（支持可选 `METRICS_TOKEN` Bearer 鉴权，[docker/Caddyfile](../../docker/Caddyfile) 外网返回 `403`）；
   - 新增 `GET /api/admin/metrics/summary` 提供过去 24h 母带命中率、冷录/复用中位耗时、失败分类 Top、OpenDota 429 统计与最近备份状态，接入 Admin 面板；
   - 告警通道接入 SQLite 备份失败与 OpenDota 连续 429 冷却告警。
5. **WS5 — 热点大文件模块化重构（纯结构重构，0 行为变更）**：
   - 拆分 [renderer/compositor.py](../../renderer/compositor.py) 为 `compositor_assets.py` + `compositor_filters.py` + `compositor.py`（保留全量导出 re-export）；
   - 拆分 [frontend/src/pages/Studio.tsx](../../frontend/src/pages/Studio.tsx) 为专用 Hooks 与子组件；
   - 拆分 [frontend/src/pages/Admin.tsx](../../frontend/src/pages/Admin.tsx) 为按 Tab 组织的子组件（并在 WorkersTab 接入 WS2 能力标签与 WS4 指标摘要）。

### 1.2 硬性工程约束（Non-Negotiable）

- **零新增外部依赖**：`git diff -- go.mod go.sum` 为空；`CGO_ENABLED=0 go build ./cmd/server` 绿灯；`docker/Dockerfile.renderer` 无新增 apt/pip 依赖。
- **单写连接 SQLite 纪律**：`VACUUM INTO` 通过共享 `store.DB()` 执行，文件 gzip 与 S3 上传必须在 DB 调用之外完成；严禁持锁做外网 I/O 或嵌套查询。
- **全量向后兼容**：既有 Go / Python / Frontend / MiniProgram 测试（含 `web/embed_test.go`）100% 绿灯；旧 Worker 不带 `X-Worker-Capability` 行为零变化。

---

## 2. 关键接口、Schema 与环境变量契约

### 2.1 数据库增量迁移（`data/jobs.db`，幂等）

```sql
-- jobs 表新增列（标记需强制冷录，防止 compose_only 重复认领失效母带）
ALTER TABLE jobs ADD COLUMN needs_record INTEGER NOT NULL DEFAULT 0;

-- WS3: 跨节点母带 S3 共享索引表
CREATE TABLE IF NOT EXISTS master_tapes (
    tape_key TEXT PRIMARY KEY,
    match_id INTEGER NOT NULL,
    steam32_id INTEGER NOT NULL,
    hud_mode TEXT NOT NULL,
    size TEXT NOT NULL,
    fps INTEGER NOT NULL,
    clips_hash TEXT NOT NULL,
    storage_prefix TEXT NOT NULL,
    manifest_json TEXT NOT NULL,
    total_bytes INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_master_tapes_exp ON master_tapes(expires_at);
```

### 2.2 Worker 能力分流与无损回队协议

- **请求头**：`X-Worker-Capability: full | gpu_record | compose_only`（缺省/非法值规范为 `full`）。
- **`POST /api/worker/claim` 响应增量字段**：
  ```json
  {
    "job_id": "...",
    "master_expected_reuse": true,
    "remote_master": {
      "available": true,
      "clips_hash": "sha256..."
    }
  }
  ```
- **`POST /api/worker/jobs/{id}/release`**（受 `WorkerAuthMiddleware` 保护）：
  - 请求体：`{"reason": "master_miss", "needs_record": true}`
  - 行为：校验任务当前 `status == "rendering"` 且 `worker_id` 匹配；原子重置 `status = "ready_to_render"`, `worker_id = ""`, `stage = ""`, `progress = 0`, `needs_record = 1`（若 `needs_record` 为真），**不递增 `retry_count`、不触发计费回滚**。
  - 返回：`200 {"ok": true, "job_id": "...", "status": "ready_to_render"}`；租约不匹配返回 `409 Conflict`。

### 2.3 跨节点母带 S3 同步协议（受 `WorkerAuthMiddleware` 保护）

- **`POST /api/worker/masters/presign-upload`**
  - 请求：`{"match_id": 123, "steam32_id": 456, "hud_mode": "clean", "size": "1920x1080", "fps": 60, "clips_hash": "...", "files": [{"name": "timeline.json", "content_type": "application/json"}, {"name": "clip-01.mp4", "content_type": "video/mp4"}]}`
  - 校验：仅允许 `timeline.json` 与 `^clip-\d{2,3}\.mp4$`，`clips_hash` 为 16..64 位 hex，禁止路径穿越。
  - 响应：`200 {"enabled": true, "storage_prefix": "masters/123_456/<hash>/", "uploads": [{"name": "...", "key": "...", "put_url": "...", "content_type": "..."}]}`（未启用或非 S3 返回 `200 {"enabled": false}`）。
- **`POST /api/worker/masters/commit`**
  - 请求：`{"match_id": 123, "steam32_id": 456, "hud_mode": "clean", "size": "1920x1080", "fps": 60, "clips_hash": "...", "storage_prefix": "...", "manifest": {...}, "total_bytes": 123456}`
  - 行为：写入/覆盖 `master_tapes`（TTL 继承 `CLIPS_TTL_DAYS`），若覆盖旧 `clips_hash` 则尽力清理旧 S3 文件。
- **`GET /api/worker/masters/{match_id}/{steam32_id}/presign-download`**
  - 响应：`200 {"available": true, "clips_hash": "...", "manifest": {...}, "files": [{"name": "timeline.json", "get_url": "..."}, {"name": "clip-01.mp4", "get_url": "..."}]}`。

### 2.4 新增环境变量清单

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `PREMIUM_TEMPLATE_IDS` | `combat-rush-9x16,phonk-montage-9x16` | 高级收费模板白名单 |
| `BACKUP_INTERVAL_HOURS` | `0`（prod 为 `24`） | SQLite 在线热备周期（小时，0 禁用） |
| `BACKUP_KEEP_DAYS` | `7` | 本地热备保留天数 |
| `BACKUP_MAX_FILES` | `14` | 本地热备最大保留份数 |
| `BACKUP_UPLOAD_S3` | `0` | 为 `1` 且 `STORAGE_BACKEND=s3` 时同步推送至 S3 `backups/` |
| `METRICS_TOKEN` | 空 | 可选 `/metrics` Bearer 鉴权令牌（Caddy 外网恒定 403） |
| `WORKER_CAPABILITY` | `full` | Renderer Worker 能力角色：`full` \| `gpu_record` \| `compose_only` |
| `GPU_WORKER_ACCEPT_REUSE` | `1` | `gpu_record` Worker 在无冷录任务时是否兜底领取复用任务 |
| `FFMPEG_THREADS` | `0`（自动） | 可选限制 `compose_only` 节点 FFmpeg 线程数 |
| `MASTER_SYNC_ENABLED` | `0` | 是否启用跨节点 S3 母带预签名同步（需 `STORAGE_BACKEND=s3`） |

---

## 3. 分波实施与量化验收矩阵

- **Wave 1（WS1 + WS4）**：配置与默认模板收口、`.github/workflows/ci.yml`、SQLite 在线热备 + 恢复脚本、`README.md` 更新、`internal/obs/metrics.go` + `/metrics` + Caddy 403 + `GET /api/admin/metrics/summary` + 告警增强。
- **Wave 2（WS2 + WS3）**：`GpuRenderLock` 拆离 + `MasterDirLock` + Double-Check、`MatchesMasterTape` + 能力感知 Claim + `/release` 无损回队 + 双池 ETA、S3 `PresignPut`/`PresignGet` + `master_tapes` 索引与预签名同步 + `docker-compose.prod.yml` `compose-worker` profile。
- **Wave 3（WS5）**：`renderer/compositor.py`、`frontend/src/pages/Studio.tsx`、`frontend/src/pages/Admin.tsx` 模块化拆分并重建 `web/dist`。

### 最终验收命令矩阵
1. `git diff -- go.mod go.sum` 为空
2. `go vet ./... && go test -race ./...` 全绿
3. `CGO_ENABLED=0 go build ./cmd/server` 成功
4. `PYTHONPATH=renderer python3 -m unittest discover -s renderer/tests -v` 全绿
5. `cd frontend && npm run typecheck && npm test && npm run build` 全绿，且 `go test -race ./web/...` 全绿
6. `cd miniprogram && npm run typecheck && npm test` 全绿
7. `docker compose -f docker-compose.yml -f docker-compose.prod.yml config -q` 与 `--profile multi-worker` 校验通过
