# DotaMoment Phase 1（`v0.3-alpha`）技术细化方案与验收目标

> **阶段定位**：公测安全底座与单机生产稳态（Week 1–2）  
> **前置基线**：`v0.2+` 单机控制面 + 渲染引擎（见 [`docs/product-strategy.md`](../product-strategy.md)、[`docs/roadmap.md`](../roadmap.md)）  
> **适用范围**：本规范为 Phase 1 全部代码开发的唯一契约基线，所有并行开发 Worker 须严格遵守本文件定义的接口、环境变量、错误码、数据迁移与文件归属边界。

---

## 1. Phase 1 战略目标与可量化验收标准（Exit Criteria）

### 1.1 阶段核心目标
在不破坏现有单机零配置开发体验与全部既有测试的前提下，补齐公网暴露与 7×24 无人值守运行所必需的 5 项底座能力：
1. **公网安全与防滥用**：Worker 协议强制 Token 鉴权、公开 API 限流与在途并发保护、结构化请求日志、存活/就绪探针。
2. **任务队列自愈与可观测性**：运行期 Lease 心跳超时回收器（自动重试/失败收口）+ Worker 离线/连续失败/低磁盘 Webhook 告警。
3. **媒体存储解耦与社交分享卡片**：`StorageProvider` 抽象（默认本地盘 + 零外部 SDK 依赖的 S3v4 兼容 OSS/COS）、自动提取与上传成片封面帧、`/share/{id}` 服务端动态注入 OG/微信分享元信息。
4. **上游抗限流与运维自动化**：OpenDota `API Key` 支持、429 退避、独立 SQLite 持久化缓存、生产反代模板（`Caddyfile` + `docker-compose.prod.yml`）与凌晨闲时 Dota 2 客户端金丝雀巡检更新脚本。
5. **渲染 Worker 同步升级**：支持 `Bearer` Token + `X-Worker-ID` 鉴权、401/409 优雅处理与成片封面帧提取上传。

### 1.2 硬性兼容性约束（Non-Negotiable）
- **零配置本地开发不受影响**：
  - 所有新增环境变量均有安全默认值；未配置 `WORKER_TOKEN` 时控制面仅输出启动警告并保持开放模式（方便本地开发与现有单测）；
  - `NewServer(store, web)` 默认不读取宿主环境变量开启强制鉴权/限流，由 `cmd/server/main.go` 显式装配配置，确保所有既有单测零改动直接通过。
- **既有测试 100% 全绿**：
  - `go vet ./... && go test -race ./...` 全部既有与新增测试通过（含 `TestStoreLegacyDBMigration`、`TestSharePageServesHTML`、`TestIndexHasForceAndDeleteControls`、`TestIndexPollErrorDoesNotPolluteNotice` 等契约测试）。
  - `python3 -m unittest discover -s renderer/tests -v` 全部既有与新增测试通过。
- **`Dockerfile.server` 纯静态约束**：
  - 服务端镜像为 `FROM scratch`（`CGO_ENABLED=0`），**无 shell、无 `ffmpeg` 二进制**；
  - 封面帧提取必须在 `renderer` 容器完成并通过 multipart 上传；
  - S3v4 签名与上传仅使用 Go 标准库实现，不引入重型云厂商 SDK 依赖。
- **SQLite 单连接约束**：
  - 延续 `modernc.org/sqlite` 的 `db.SetMaxOpenConns(1)`，任何查询绝不在持有未关闭 `sql.Rows` 时嵌套执行第二条 SQL；
  - `jobs` 表新增列全部使用幂等 `hasColumn` + `ALTER TABLE` 迁移，不破坏已有 `data/jobs.db`。

### 1.3 可量化退出标准（Exit Criteria）

| 验收项 | 量化通过条件 | 验证方式 |
| --- | --- | --- |
| **安全隔离** | 配置 `WORKER_TOKEN` 后，无头/错头访问 `/api/worker/*` 100% 返回 `401`；超限请求返回 `429` + `Retry-After`；错误响应均统一 JSON 格式 | Go 单元/集成测试 + `curl` 验证 |
| **队列自愈** | 模拟 Worker 假死超过 `RENDER_LEASE_TIMEOUT_SEC` 后，Reaper 在 1 个扫描周期内自动将任务重置为 `ready_to_render`（`retry_count+1`），超过 `JOB_MAX_RETRIES` 后置为 `failed`；迟到旧 Worker 上报返回 `409` 且不覆盖结果 | `reaper_test.go` + `api_test.go` 竞态测试 |
| **媒体与分享** | `local` 与 `s3`（mock S3 服务端验证 SigV4 签名与预签名 URL）双实现全绿；成片上传携带 `poster` 后 `GET /api/jobs/{id}/poster` 返回 JPEG；`GET /share/{id}` 返回含 HTML 转义后英雄名/KDA/封面图的 `og:*` 标签 | `internal/storage` + `share_meta_test.go` + `api_test.go` |
| **上游抗限流** | 携带 `OPENDOTA_API_KEY` 正确附加到 OpenDota 请求；遇到 `429` 按 `Retry-After`/指数退避重试；近期战绩与比赛元数据重启后可命中持久化 SQLite 缓存 | `internal/replay/*_test.go` |
| **Worker 同步** | Worker 正确携带 `Authorization: Bearer` 与 `X-Worker-ID`；`401` 不崩溃循环且明确告警退避；`ffmpeg` 自动提取封面帧随 `result` 上传，提取失败不阻断成片交付 | `renderer/tests/test_worker.py` |
| **运维与探针** | `GET /healthz`（DB 存活）与 `GET /readyz`（DB + Worker 活跃状态）行为符合预期；Webhook 告警在 Worker 离线、连续失败 ≥ N 次、低磁盘时正确触发且带冷却防风暴；`docker-compose.prod.yml` / `Caddyfile` / `update-dota2-canary.sh` 语法检查全绿 | Go 单测 + `bash -n` + `docker compose config` |

---

## 2. 分 Workstream 详细技术设计

### WS1：安全鉴权、限流、结构化日志与健康探针

#### 2.1 Worker 鉴权（`/api/worker/*`）
- **环境变量**：
  - `WORKER_TOKEN`（默认空）：非空时启用严格 Bearer 鉴权；为空时保持开放模式并在启动日志打印 `WARN`。
- **受保护路由**：
  - `POST /api/worker/claim`
  - `GET /api/worker/jobs/{id}/replay`
  - `POST /api/worker/jobs/{id}/heartbeat`
  - `POST /api/worker/jobs/{id}/result`
- **协议细节**：
  - 校验请求头 `Authorization: Bearer <token>`，使用 `crypto/subtle.ConstantTimeCompare` 防时序攻击；
  - 校验失败返回 `401 Unauthorized`，响应体 `{"error":"worker 未授权"}`，头 `WWW-Authenticate: Bearer`；
  - 读取可选请求头 `X-Worker-ID`（正则 `^[a-zA-Z0-9._-]{1,64}$`，非法值视为缺失）：
    - **DB 租约归属字段 `jobs.worker_id`**：请求未携带有效 `X-Worker-ID` 时保持空串 `""`（与既有 `store.ClaimNext()` 及无头单测 `api_test.go` 100% 兼容）；
    - **存活注册表 `WorkerRegistry` 与访问日志标签**：缺失时展示为 `"default"`，两者职责分离。

#### 2.2 公开 API 限流与在途并发保护
- **环境变量**（`cmd/server/main.go` 装配；`NewServer()` 默认关闭以保证单测无副作用）：
  - `RATE_LIMIT_ENABLED`（默认 `0`；`docker-compose.prod.yml` 默认 `1`）
  - `RATE_LIMIT_READ_RPM`（默认 `120`，突桶 `30`）：覆盖 `GET /api/players/*`、`GET /api/jobs*`、`GET /api/templates*`
  - `RATE_LIMIT_WRITE_RPM`（默认 `20`，突桶 `5`）：覆盖 `POST /api/jobs`、`POST /api/players/{id}/refresh`、`DELETE /api/jobs/{id}`
  - `MAX_INFLIGHT_JOBS_PER_IP`（默认 `3`，`0` 表示不限制）：限制同一客户端 IP 处于 `analyzing`/`ready_to_render`/`rendering` 的在途任务上限（仅拦截新创建的非复用任务）
  - `TRUST_PROXY_HEADERS`（默认 `0`；`docker-compose.prod.yml` 设为 `1`）：为 `1` 时从 `X-Forwarded-For`（取最左侧或可信反代注入值）/ `X-Real-IP` 提取客户端 IP，否则仅使用 `r.RemoteAddr` 防止伪造头绕过限流。
- **实现细节（`internal/jobs/middleware.go` + `internal/jobs/store.go`）**：
  - 纯 Go 标准库实现按 IP 分桶的令牌桶限流器（`sync.Mutex` + 惰性按时间戳补充令牌 + 定期/超容淘汰过期桶，桶数上限 `4096` 防止内存膨胀）；
  - 限流命中返回 `429 Too Many Requests`，响应头 `Retry-After: <ceil_sec>`，响应体 `{"error":"请求过于频繁，请稍后重试"}`；
  - **单 IP 在途任务数统计**：基于数据库真实状态（`jobs.client_ip` + `Store.CountInFlightByIP(ip)`），在 `handleCreateJob` 持有 `s.createMu` 时于去重未命中之后（及 `force=true` 建库前）原子校验并落库（`CreateWithOptionsAndIP`）；并发提交无法穿透上限，且 Reaper 回收 / `DELETE` / 进程重启均不会发生内存计数泄漏。超限时返回 `429 Too Many Requests`，响应体 `{"error":"当前排队任务数已达上限，请等待已有任务完成后再提交"}`；
  - 归属边界：Track B（`middleware.go`）仅提供 `ClientIP(r, trustProxy)` 与限流器，Track E（`store.go`/`api.go`）负责 `client_ip` 落库与 `CountInFlightByIP` 校验（零文件冲突）；
  - 注意：`/api/worker/*`、`/healthz`、`/readyz` **不经过**公网 IP 限流器。

#### 2.3 结构化日志（`internal/obs/logger.go`）
- 环境变量：`LOG_FORMAT`（`text` 默认 | `json` 生产推荐）、`LOG_LEVEL`（`info` 默认 | `debug` | `warn` | `error`）。
- 基于 Go 1.23 标准库 `log/slog` 初始化全局默认 logger；
- 替换 `internal/jobs/api.go:80` 空实现的 `logRequests` 为真实结构化访问日志中间件：
  - 为每个请求生成或透传 `X-Request-ID`（8 字节随机 hex，写回响应头）；
  - 通过 `statusRecorder`（注意实现 `http.Flusher` / `Unwrap()` 以兼容 `http.ServeFile` / `http.ResponseController`）记录 `method`、`path`、`status`、`bytes`、`duration_ms`、`client_ip`、`request_id`、`worker_id`；
  - 对高频静默路径（如 `/healthz` 或 `204` 的 `/api/worker/claim`）降级为 `DEBUG` 级别，避免刷屏日志。

#### 2.4 健康与就绪探针（`GET /healthz` & `GET /readyz`）
- `GET /healthz`：
  - 检查进程存活 + `Store.Ping(ctx)`（1 秒超时）；
  - 正常返回 `200 OK`：`{"ok":true,"db":"ok"}`；异常返回 `503 Service Unavailable`：`{"ok":false,"db":"error","error":"..."}`。
- `GET /readyz`：
  - 环境变量：`READY_REQUIRE_WORKER`（默认 `0`；生产配置可设 `1`）、`WORKER_OFFLINE_SEC`（默认 `120`）；
  - 检查 `Store.Ping(ctx)` 与 `WorkerRegistry.Snapshot(now, offlineWindow)`；
  - 返回字段：
    ```json
    {
      "ok": true,
      "db": "ok",
      "worker_online": true,
      "active_workers": 1,
      "last_worker_seen_sec": 4,
      "queue_depth": 0,
      "inflight_jobs": 0
    }
    ```
    - `queue_depth`：`status IN ('analyzing', 'ready_to_render')` 的排队任务数；
    - `inflight_jobs`：`status IN ('analyzing', 'ready_to_render', 'rendering')` 的全部在途任务数（含正在渲染的任务，供运维脚本判断是否可安全停机）。
  - 当 DB 异常，或 `READY_REQUIRE_WORKER=1` 且 `worker_online=false` 时返回 `503 Service Unavailable`。

---

### WS2：队列 Lease 超时回收器与 Webhook 告警

#### 2.1 数据库 Schema 增量迁移（`internal/jobs/store.go`）
在 `Store.migrate()` 现有幂等 `hasColumn` 迁移列表追加 5 列（零破坏，兼容旧 `jobs.db`）：

```sql
ALTER TABLE jobs ADD COLUMN retry_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN worker_id TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN client_ip TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN video_key TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN poster_key TEXT NOT NULL DEFAULT '';
```

同步扩展 `Job` 结构体与 `Store` 方法：
```go
type Job struct {
    // ...既有字段保持不变...
    RetryCount int    `json:"retry_count,omitempty"`
    WorkerID   string `json:"worker_id,omitempty"`
    PosterURL  string `json:"poster_url,omitempty"`
    ClientIP   string `json:"-"`
    VideoKey   string `json:"-"`
    PosterKey  string `json:"-"`
}
```
- 新增 `CreateWithOptionsAndIP(id string, matchID, steam32ID int64, templateID string, priority int, opts *RenderOptions, clientIP string) (*Job, error)`（原 `CreateWithOptions` 委托传入 `""`）与 `CountInFlightByIP(clientIP string) (int, error)`、`QueueStats() (queueDepth int, inflightJobs int, err error)`。

#### 2.2 状态机竞态加固（关键防覆盖补丁）
1. **分析阶段保护**：
   - `SetStage`、`SetError`、`SetReadyToRender` 全部补充条件 `WHERE id = ? AND status = 'analyzing'`，更新 0 行时返回 `ErrNotAnalyzing`（不覆盖已被 Reaper 标记超时的任务）；
   - `s.analyze()` 在调用 `SetReadyToRender` 收到 `errors.Is(err, ErrNotAnalyzing)` 时仅打印 `WARN` 日志并干净退出，**不再调用 `fail(...)`**（避免二次写错或误报）。
2. **渲染租约与 Worker 严格归属保护**：
   - 新增 `ClaimNextByWorker(workerID string) (*Job, error)`（原 `ClaimNext()` 保留为 `ClaimNextByWorker("")` 兼容既有单测），领单时写入 `worker_id = ?`（无 `X-Worker-ID` 时为 `""`）。
   - 新增 `UpdateWorkerWithID(id, workerID, stage string, progress int) error` 与 `FinishWithMedia(id, workerID, status, reason, videoKey, posterKey string) error`（原 `UpdateWorker` / `Finish` 保持签名不变，内部委托，保障所有既有单测零修改）：
     - **严格归属校验**：若任务当前 `cur.WorkerID != "" && cur.WorkerID != workerID`（即使请求未带 `X-Worker-ID` 也禁止覆盖已具名 Worker 的租约！），返回 `ErrWorkerMismatch` → API 映射为 `409 Conflict`；
     - 仅当 `cur.WorkerID == ""`（无名领单，如老版单测）或 `cur.WorkerID == workerID` 时才允许更新心跳与落盘收尾。
3. **消除 `Reaper` 与 `handleResult` / S3 上传的竞态**：
   - **禁止跨 S3 网络上传持有 `s.finishMu`**：在 `handleResult` 将 multipart 临时文件落盘后、执行 S3 `Put` 之前，先调用 `Store.UpdateWorkerWithID(id, workerID, "storing", 98)` —— 既提前拒绝失联/错归属 Worker（409），又刷新 `jobs.updated_at` 防止 `Reaper` 在上传大文件期间误判超时；
   - **按重试轮次隔离 S3 对象键（Attempt-Scoped Keys）**：S3 模式使用 `outputs/{job_id}-r{retry_count}.mp4` 与 `outputs/{job_id}-r{retry_count}.jpg`，确保迟到的旧尝试绝不会覆写新重试生成的对象；若后续 `FinishWithMedia` 返回 `409`，则 best-effort 调用 `Storage.Delete` 清理本次刚上传的孤儿对象；
   - **`Reaper` 与 `finishMu` 互斥同步**：`Reaper` 执行 `Store.ReapStale` 事务（纯本地 SQLite 事务，耗时 <1ms）时通过注入的共享锁（即 `Server.finishMu`）串行化，彻底消除 `handleResult` 在 `Get(id)` 与本地 `os.Rename` + `FinishWithMedia` 之间被 `Reaper` 切入的时间窗口。

#### 2.3 后台 Lease Reaper（`internal/jobs/reaper.go`）
- **环境变量**：
  - `RENDER_LEASE_TIMEOUT_SEC`（默认 `180`，即 3 分钟无心跳视为失联；Worker 默认心跳周期 30s，给足 6 次重试余量）
  - `ANALYZE_TIMEOUT_SEC`（默认 `900`，即 15 分钟回放下载+解析超时兜底）
  - `JOB_MAX_RETRIES`（默认 `1`，即 `rendering` 超时后最多自动重排 1 次）
  - `REAPER_INTERVAL_SEC`（默认 `30`）
- **核心逻辑（`Store.ReapStale(now, renderTimeout, analyzeTimeout, maxRetries)`）**：
  - 在单个 SQLite 事务内执行，避免与 `ClaimNext` 竞态：
    1. 查出 `status = 'rendering' AND updated_at <= now - renderTimeout`：
       - 若 `retry_count < maxRetries`：置 `status = 'ready_to_render'`, `stage = 'requeued_lease_timeout'`, `progress = 0`, `retry_count = retry_count + 1`, `worker_id = ''`, `updated_at = now`；
       - 若 `retry_count >= maxRetries`：置 `status = 'failed'`, `error = '渲染超时（worker 心跳失联，已达最大重试次数）'`, `worker_id = ''`, `updated_at = now`。
    2. 查出 `status = 'analyzing' AND updated_at <= now - analyzeTimeout`：
       - 置 `status = 'failed'`, `error = '回放拉取或解析超时，请重试'`, `updated_at = now`。
  - 返回 `ReapReport{RenderRequeued, RenderFailed, AnalyzeFailed int, FailedJobIDs []string}`。
- **生命周期**：与 `Cleaner` 一样挂在 `cmd/server/main.go` 的 `bgWG` 上，随 `ctx.Done()` 优雅退出。

#### 2.4 Worker 存活注册表与 Webhook 告警（`internal/obs/alert.go` + `internal/jobs/worker_registry.go`）
- **环境变量**：
  - `ALERT_WEBHOOK_URL`（默认空 = 禁用告警，仅写 `slog.Warn`）
  - `ALERT_WEBHOOK_FORMAT`（默认 `generic` | `feishu` | `wecom`，自动封装对应 JSON body：飞书 `msg_type=text`，企微 `msgtype=text`，通用 `{"event","severity","title","message","timestamp","meta"}`）
  - `ALERT_COOLDOWN_SEC`（默认 `600`，同类事件 10 分钟内去重防告警风暴）
  - `ALERT_CONSECUTIVE_FAILURES`（默认 `3`，连续渲染失败达到阈值触发）
  - `WORKER_OFFLINE_SEC`（默认 `120`，仅在“曾经见到过 Worker 上线”后离线超过阈值才告警，避免刚启动或纯测试环境误报）
- **触发事件**：
  1. `worker_offline`：活跃 Worker 超过 `WORKER_OFFLINE_SEC` 未调用 `claim`/`heartbeat`（由 Reaper 定时巡检触发），恢复上线时重置冷却并可发 `worker_recovered`。
  2. `consecutive_render_failures`：渲染结果连续 `failed` 达到阈值（任一 `done` 清零计数）。
  3. `low_disk_space`：`Cleaner` 执行完 LRU 清理后剩余空间仍低于 `MinFreeGiB` 时触发告警。
- **非阻塞保障**：告警 HTTP 请求异步或带短超时（`5s`），失败仅打日志，绝不阻塞控制面请求或清理循环。

---

### WS3：媒体存储抽象（Local + S3v4 兼容 OSS/COS）、封面帧与分享页动态 Meta

#### 3.1 `StorageProvider` 抽象（`internal/storage/`）
新增独立包 `internal/storage`，零第三方依赖：

```go
package storage

import (
    "context"
    "io"
    "time"
)

type Provider interface {
    Name() string // "local" | "s3"
    // Put 上传文件到指定逻辑 key（如 "outputs/<job_id>.mp4"、"outputs/<job_id>.jpg"）。
    Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
    // Delete 幂等删除指定 key（不存在视为 nil）。
    Delete(ctx context.Context, key string) error
    // PublicURL 返回可直接对外访问的 URL：
    //   - local 模式返回空串（由控制面本地路径 /api/jobs/{id}/video 直接服务）；
    //   - s3 模式优先拼接 CDN/自定义域名（若配置公开读），否则生成 AWS SigV4 预签名 GET URL。
    PublicURL(key string, ttl time.Duration) (string, error)
}
```

- **环境变量**：
  - `STORAGE_BACKEND`：`local`（默认）| `s3`
  - `S3_ENDPOINT`：如 `https://oss-cn-hangzhou.aliyuncs.com` 或 `https://cos.ap-shanghai.myqcloud.com` 或 `http://127.0.0.1:9000`
  - `S3_REGION`：如 `cn-hangzhou` / `ap-shanghai` / `us-east-1`
  - `S3_BUCKET`：存储桶名称
  - `S3_ACCESS_KEY_ID` / `S3_SECRET_ACCESS_KEY`
  - `S3_KEY_PREFIX`（可选，如 `dotamoment/`）
  - `S3_PATH_STYLE`（默认 `0` = virtual-hosted style，MinIO/本地测试可设 `1` 走 path-style）
  - `S3_PUBLIC_BASE_URL`（可选，如 `https://cdn.dotamoment.cn`，配置后直接拼装公开/CDN URL；未配置时走 SigV4 预签名 URL）
  - `S3_PRESIGN_TTL_SEC`（默认 `3600`）
  - `STORAGE_KEEP_LOCAL_COPY`（默认 `0`：S3 上传成功后清理本地临时文件省盘；设为 `1` 时双存）
- **S3v4 实现约束（`internal/storage/s3.go`）**：
  - 仅用 Go 标准库实现 SigV4 签名（`UNSIGNED-PAYLOAD` 用于流式大文件 `PUT`，或从落盘临时文件 `os.File` 计算 `Content-Length` 与可选 SHA256，兼容阿里云 OSS / 腾讯云 COS / MinIO / R2）；
  - `Put` 必须设置 `Content-Length` 与 `Content-Type`（OSS/COS 对未知长度的 chunked `PUT` 兼容性差，而 `handleResult` 已经先把上传流写到 `tmpFile`，可直接 `Seek(0,0)` + `Stat().Size()` 传入精确大小！）。

#### 3.2 成片封面帧（Poster）链路
- **上传契约（`POST /api/worker/jobs/{id}/result`）**：
  - 定义 `maxPosterUpload = 4 << 20`（4 MiB），将 `handleResult` 的 `http.MaxBytesReader` 上限提升至 `maxVideoUpload + maxPosterUpload + formFieldSlack`；
  - 新增可选 multipart 字段 `poster`（JPEG，大小上限 `4 MiB`）；缺失时完全向后兼容，不报错；
  - 重复传入多个 `poster` 字段返回 `400 Bad Request`，单封面超过 `4 MiB` 返回 `413 Request Entity Too Large`；封面写入 `OutputDir()` 下的独立临时文件（`id + ".*.poster.part"`）并通过 `defer` 在任何报错/409 分支自动清理；
  - **双模式统一持久化 `video_key` / `poster_key`**：
    - `local` 模式：成片落盘至 `data/outputs/{job_id}.mp4`（`video_key = "outputs/{job_id}.mp4"`），有封面时落盘至 `data/outputs/{job_id}.jpg`（`Store.PosterPath(id)`，`poster_key = "outputs/{job_id}.jpg"`）；
    - `s3` 模式：使用尝试隔离键 `outputs/{job_id}-r{retry_count}.mp4` 与 `outputs/{job_id}-r{retry_count}.jpg`（如有）上传至 S3 并在 `FinishWithMedia` 写入 `video_key` / `poster_key`；若 S3 上传失败返回 `500` 并不置为 `done`；若 `FinishWithMedia` 因 `409` 被拒，best-effort 删除刚上传的 S3 对象；
    - `Store.Get` / `Store.List` 直接根据 `j.Status == StatusDone && j.PosterKey != ""` 填充 `j.PosterURL`，**杜绝列表查询的 N+1 `os.Stat` 系统调用**；
  - **删除与清理联动**：
    - `DELETE /api/jobs/{id}`（`handleDeleteJob`）：本地模式删除 `.mp4` 与 `.jpg`；S3 模式在数据库删除成功后 best-effort 调用 `Storage.Delete` 清理非空的 `video_key` 与 `poster_key`；
    - `Cleaner.cleanOutputsTTL`：清理过期 `.mp4` 时同步清理同 ID 的 `.jpg` 封面文件。
- **读取与分发**：
  - 新增路由 `GET /api/jobs/{id}/poster`：
    - 若任务非 `done` 返回 `404`；
    - 若配置 `s3` 且 `job.PosterKey != ""`，返回 `302 Found` 跳转到 `Storage.PublicURL(job.PosterKey, ttl)`（`Cache-Control: private, max-age=300`）；
    - 若本地文件存在，直接 `http.ServeFile`（`Content-Type: image/jpeg`）；否则返回 `404`。
  - `GET /api/jobs/{id}/video` 同理：
    - 若 `s3` 模式且 `job.VideoKey != ""` 且本地文件不存在（或始终优先 CDN），返回 `302 Found` 跳转到 `Storage.PublicURL(job.VideoKey, ttl)`；
    - `local` 模式保持现有 `http.ServeFile`（支持 Range 拖动播放）完全不变。
  - `GET /api/jobs/{id}` / `GET /api/jobs` JSON 中的 `video_url` 与 `poster_url`：
    - `local` 模式：`video_url` 为 `/api/jobs/{id}/video`，存在封面时 `poster_url` 为 `/api/jobs/{id}/poster`；
    - `s3` 模式：`video_url` / `poster_url` 仍可输出 `/api/jobs/{id}/video`（302 跳转，避免前端缓存过期的预签名链接）或当配置固定 `S3_PUBLIC_BASE_URL` 时直接输出 CDN URL（推荐：无签名过期问题的 CDN URL 直出，预签名模式走 302 代理端点，两全其美！）。

#### 3.3 分享页服务端动态 OG/微信 Meta 注入（`internal/jobs/share_meta.go`）
- 环境变量：`PUBLIC_BASE_URL`（如 `https://dotamoment.cn`，默认空时由请求 `Host` + `X-Forwarded-Proto`/`http` 推断）。
- 函数签名：`func InjectShareMeta(baseHTML []byte, job *Job, publicBaseURL, posterURL string) []byte`
- 规则：
  - 当 `job == nil`（例如 `TestSharePageServesHTML` 访问 `/share/abc123`）或未查到记录时，原样返回 `baseHTML`（状态码仍为 `200 OK`），100% 保持既有测试契约；
  - 当 `job != nil` 时，提取英雄中文名（优先 `HeroCN`，回退 `HeroName`）、战绩 `K/D/A`、胜负与高光标签，经 `html.EscapeString` 严格转义后注入到 `</head>` 之前：
    - 替换原 `<title>...</title>` 为 `<title>{hero} {K}/{D}/{A} 高光时刻 · DotaMoment</title>`（保留 `"DotaMoment"` 子串）；
    - 注入 `og:title`、`og:description`、`og:type="video.other"`、`og:url`、`og:image`（优先任务 `posterURL`，无则回退 `{base}/api/templates/{template_id}/poster`）、`twitter:card="summary_large_image"`。

---

### WS4：OpenDota 抗限流、持久化缓存与生产运维自动化

#### 4.1 OpenDota 客户端加固（`internal/replay/`）
- **零值结构体向后兼容（保障既有 `recent_test.go` 零改动全绿）**：
  - 既有测试 `TestRecentMatchesCacheAndExpiry`（在 `+61s` 断言过期）与 `TestRecentMatchesEmptyAndErrorsNotCached`（第 1 次返回 `429`、第 2 次返回 `200 []`，断言第 1 次调用直接返回错误）均直接构造零值 `&Client{}`；
  - 因此零值 `&Client{}` **必须保持** `defaultRecentCacheTTL = 60s` 且 `APIRetryBackoff == nil`（即 0 次 API 重试）；
  - `NewClient()` 与新增 `NewClientFromEnv()` 负责装配生产默认配置：`APIRetryBackoff = []time.Duration{time.Second, 2 * time.Second}`，读取 `OPENDOTA_API_KEY`、`OPENDOTA_RECENT_CACHE_TTL_SEC`（默认 `120`）、`OPENDOTA_MATCH_CACHE_TTL_HOURS`（默认 `24`）。
- **环境变量**：
  - `OPENDOTA_API_KEY`（默认空）：非空时自动为所有发往 OpenDota 的 GET/POST 请求附加查询参数 `api_key=<key>`（对 URL 日志脱敏，绝不打印明文 key）。
  - `OPENDOTA_CACHE_DB`（默认 `{DATA_DIR}/opendota_cache.db`，单测可为空/跳过持久化）：独立 SQLite 文件，**不争抢 `jobs.db` 单连接**。
  - `OPENDOTA_RECENT_CACHE_TTL_SEC`（默认 `120`，通过 `NewClientFromEnv()` 注入；零值 `&Client{}` 仍为 `60s`）。
  - `OPENDOTA_MATCH_CACHE_TTL_HOURS`（默认 `24`）：成功获取到 `replay_url` / `replay_salt` 的比赛元数据持久化缓存 24 小时，避免同场多模板/多玩家重复打 OpenDota。
- **429 / 5xx 退避重试（`internal/replay/replay.go`）**：
  - `getJSON` 与 `postJSON`（`RequestParse`、`RefreshPlayerContext`）统一收口到带重试的请求辅助方法：
    - 当 `len(c.APIRetryBackoff) > 0` 且遇到 `429 Too Many Requests` 或 `502`/`503`/`504` 时，按 `c.APIRetryBackoff` 序列重试（`NewClient()` 默认最多重试 2 次：`1s -> 2s`）；
    - 若响应头包含 `Retry-After`（数字秒数，上限封顶 `10s`），优先采用 `Retry-After` 等待时长（支持 `ctx.Done()` 立即取消，单测可显式设 `APIRetryBackoff = []time.Duration{0, 0}` 实现零等待重试验证）；
    - 最终仍为 `429` 时返回包装 `ErrRateLimited` 的错误（带中文提示“OpenDota 接口限流，请 1 分钟后重试”）；控制面 `handleRecentMatches` **仅在 `errors.Is(err, replay.ErrRateLimited)` 时返回 `429`**，其他上游失败维持 `502 Bad Gateway`（保障 `api_test.go:1133` 契约不变）。
- **持久化缓存层（`internal/replay/cache.go`）**：
  - 表结构：
    ```sql
    CREATE TABLE IF NOT EXISTS api_cache (
        cache_key TEXT PRIMARY KEY,
        payload   BLOB NOT NULL,
        expires_at INTEGER NOT NULL,
        updated_at INTEGER NOT NULL
    );
    CREATE INDEX IF NOT EXISTS idx_api_cache_exp ON api_cache(expires_at);
    ```
  - 支持 `Get(key, now)` / `Set(key, payload, expiresAt)` / `Delete(key)` / `Prune(now)`；
  - 缓存键规范：`recent:{steam32_id}`、`match_replay:{match_id}`；
  - `RefreshPlayerContext` 成功后同步删除内存缓存与 SQLite `recent:{steam32_id}`；
  - 空结果或错误结果**绝不写入**持久化缓存（延续 `TestRecentMatchesEmptyAndErrorsNotCached` 语义）；
  - 当 OpenDota 触发 `429` 且存在已过期的陈旧 `recent:{steam32_id}` 缓存（例如过期 1 小时内）时，可选择降级返回陈旧数据或明确报错（默认：未过期直接命中；陈旧降级仅针对近期战绩且在 30 分钟宽限期内，响应头标 `X-Cache-Stale: true`，避免玩家列表白屏）。

#### 4.2 生产部署反代与网络收敛
- **`cmd/server/main.go` 监听地址支持**：
  - 新增 `LISTEN_ADDR` 环境变量（默认 `:` + `PORT` 保持向后兼容；生产环境可设为 `127.0.0.1:8080`，彻底避免 `network_mode: host` 下 `:8080` 裸露公网）。
- **`docker-compose.prod.yml`**（叠加 `docker-compose.yml` 使用：`docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d`）：
  - `server`：设置 `LISTEN_ADDR=127.0.0.1:${DOTAMOMENT_PORT:-8080}`、`LOG_FORMAT=json`、`RATE_LIMIT_ENABLED=1`、`TRUST_PROXY_HEADERS=1`、`READY_REQUIRE_WORKER=1`，透传 `WORKER_TOKEN`、`OPENDOTA_API_KEY`、`STORAGE_*`、`S3_*`、`ALERT_*`、`PUBLIC_BASE_URL`；增加 Docker `healthcheck`（调用 `/healthz` 或由 Caddy 探活，注意 `scratch` 无 curl，故由 `caddy` 或宿主机探活）。
  - `renderer`：透传 `WORKER_TOKEN`、`WORKER_ID=${WORKER_ID:-gpu-host-1}`。
  - `caddy`（`caddy:2-alpine`，`network_mode: host`）：读取 `docker/Caddyfile`，自动签发 Let's Encrypt HTTPS 证书，反向代理 `127.0.0.1:8080`，屏蔽外部直接访问 `/api/worker/*`（除鉴权外再加一层网络防线，返回 `403`），对 `/api/templates/*/sample` 与 `/api/templates/*/poster` 开启缓存头。
- **`.env.example`**：补全 Phase 1 全部可选配置项及中文/英文注释，保持默认注释态以免干扰本地 Quick Start。

#### 4.3 Dota 2 客户端凌晨闲时更新与金丝雀冒烟脚本（`scripts/update-dota2-canary.sh`）
- 设计用于宿主机 `cron` / `systemd timer`（如每日 04:30 执行）：
  1. **全量在途空闲检查（严禁中断渲染中任务）**：请求 `${SERVER_URL}/readyz` 解析 `inflight_jobs`（包含 `analyzing` + `ready_to_render` + `rendering`），**必须严格确认 `inflight_jobs == 0`** 后才允许停机；若忙碌或接口不可达则跳过本次（最多重试 3 次，间隔 5 分钟）并退出 0，绝不强杀正在录制的渲染任务。
  2. **停 Worker → 非交互增量更新客户端**：`docker compose stop renderer` → 启动临时容器执行 `fetch-dota2.sh`，**必须同时挂载持久化 Steam 凭据目录 `-v "$PWD/data/steamhome:/root"`**（与 `STEAM_USER` 环境变量配合，复用已登录缓存凭据完成非交互 `app_update 570`；未配置 `STEAM_USER` 时跳过更新并告警）。
  3. **金丝雀冒烟验证**：指定固定测试回放（`CANARY_DEMO_PATH`，默认取 `data/replays/` 中最新的 `.dem` 或配置路径），在临时容器内运行 `verify-stage-b.sh -m "$CANARY_DEMO_PATH" -d 5`。
  4. **结果处理与告警**：
     - 冒烟通过：`docker compose start renderer`，记录成功日志；
     - 冒烟失败或更新失败：仍然评估是否拉起 renderer（若 `gameinfo.gi` 完好则拉起并标记告警），并向 `ALERT_WEBHOOK_URL` 发送高优告警（含失败阶段与尾部日志）。

---

### WS5：Renderer Worker 同步（`renderer/worker.py`）

#### 5.1 鉴权与身份标识
- **环境变量**：
  - `WORKER_TOKEN`（默认空）：非空时 `ControlPlane` 在 `session.headers` 默认注入 `Authorization: Bearer <token>`；
  - `WORKER_ID`（默认 `socket.gethostname()`）：在 `session.headers` 注入 `X-Worker-ID: <worker_id>`。
- **401 / 409 优雅处理**：
  - `claim()` / `heartbeat()` / `post_result()` 收到 `401` 时，记录明确 `ERROR` 日志（`"worker 鉴权失败 (401)，请检查 WORKER_TOKEN 配置"`），在 `_claim()` 中增大退避间隔（如 `max(poll_interval * 4, 30.0)`）避免死循环刷爆日志；
  - `heartbeat()` 与 `post_result()` 收到 `409` 时维持现有行为（记录 warning 并继续，不崩溃 Worker 循环）；若 `HeartbeatThread` 收到 `409`（说明任务已被终结或被其他 Worker 接管），立即停止该任务的心跳线程并记录日志。

#### 5.2 成片封面帧（Poster）自动提取与上传
- 新增辅助函数 `extract_poster(video_path: str, dest_path: str, at_sec: Optional[float] = None) -> Optional[str]`（复用 `scripts/render_samples.py` 已验证的 FFmpeg 参数）：
  - 默认抽帧时间点：若模板启用 `editing.mode != "none"` 取 `min(duration*0.35, 9.5)`，否则取 `min(intro_duration + 3.0, duration*0.5)`（保证不超出视频总长，兜底 `0.5s`）；
  - 执行 `ffmpeg -hide_banner -loglevel error -y -ss <t> -i <video> -frames:v 1 -q:v 3 <dest>`；
  - **Best-Effort 非致命原则**：提取失败（如单测 mock 假 MP4 或 ffmpeg 缺失）仅打 `warning` 日志返回 `None`，绝不导致整条渲染任务失败！
- `ControlPlane.post_result(...)` 签名向后兼容扩展：
  ```python
  def post_result(self, job_id: str, status: str, reason: str = "",
                  video_path: Optional[str] = None,
                  poster_path: Optional[str] = None) -> Dict:
  ```
  - 当 `poster_path` 存在且文件非空时，附加 multipart 字段 `files["poster"] = (os.path.basename(poster_path), poster_fh, "image/jpeg")`，并在 `finally` 中确保关闭文件句柄。

---

## 3. 并行开发文件归属与集成顺序（零冲突矩阵）

为确保 Phase 1 可由多个编程 Worker 并行推进且**零文件合并冲突**，按如下严格归属表拆分：

| 开发轨道 | 归属 Workstream | 独占新增/修改文件（其他轨道严禁触碰） | 能否并行 |
| --- | --- | --- | --- |
| **Track A (`storage-share-dev`)** | WS3 核心包与分享 Meta | `internal/storage/storage.go`<br>`internal/storage/local.go`<br>`internal/storage/s3.go`<br>`internal/storage/local_test.go`<br>`internal/storage/s3_test.go`<br>`internal/jobs/share_meta.go`<br>`internal/jobs/share_meta_test.go` | **Wave 1 并行** |
| **Track B (`security-ops-dev`)** | WS1 中间件 + WS2 告警/注册表 | `internal/obs/logger.go`<br>`internal/obs/alert.go`<br>`internal/obs/alert_test.go`<br>`internal/jobs/middleware.go`<br>`internal/jobs/middleware_test.go`<br>`internal/jobs/worker_registry.go`<br>`internal/jobs/worker_registry_test.go` | **Wave 1 并行** |
| **Track C (`replay-ops-dev`)** | WS4 OpenDota 韧性与运维脚本 | `internal/replay/replay.go`<br>`internal/replay/recent.go`<br>`internal/replay/cache.go`<br>`internal/replay/replay_test.go`<br>`internal/replay/recent_test.go`<br>`internal/replay/cache_test.go`<br>`docker-compose.prod.yml`<br>`docker/Caddyfile`<br>`scripts/update-dota2-canary.sh`<br>`.env.example` | **Wave 1 并行** |
| **Track D (`renderer-sync-dev`)** | WS5 Python Worker 同步 | `renderer/worker.py`<br>`renderer/tests/test_worker.py` | **Wave 1 并行** |
| **Track E (`core-integrator`)** | 控面总装与 Reaper/Cleanup 集成 | `internal/jobs/store.go`<br>`internal/jobs/store_test.go`<br>`internal/jobs/reaper.go`<br>`internal/jobs/reaper_test.go`<br>`internal/jobs/cleanup.go`<br>`internal/jobs/cleanup_test.go`<br>`internal/jobs/api.go`<br>`internal/jobs/api_test.go`<br>`cmd/server/main.go` | **Wave 2（待 A/B/C 接口落地后总装）** |

> **关键接口约定（Wave 1 与 Wave 2 对齐契约）**：
> - `internal/storage` 暴露 `ConfigFromEnv() Config`、`NewFromConfig(cfg Config, localOutputsDir string) (Provider, error)`、`NewLocal(outputsDir string) *LocalProvider`、`NewS3(cfg S3Config) (*S3Provider, error)`。
> - `internal/obs` 暴露 `InitLoggerFromEnv() *slog.Logger`、`AlertConfigFromEnv() AlertConfig`、`NewAlerter(cfg AlertConfig) *Alerter`、`(*Alerter).Notify(ctx, event, severity, title, message, meta)`。
> - `internal/jobs/middleware.go` 暴露 `WorkerAuthMiddleware(token string)`、`RateLimitConfig`、`RateLimitConfigFromEnv()`、`NewRateLimiter(cfg)`、`RequestLogMiddleware(logger *slog.Logger)`、`ClientIP(r *http.Request, trustProxy bool) string`。
> - `internal/jobs/worker_registry.go` 暴露 `NewWorkerRegistry()`、`Touch(workerID string, now time.Time)`、`Snapshot(now time.Time, offlineAfter time.Duration) WorkerStatusSnapshot`。
> - `internal/jobs/share_meta.go` 暴露 `InjectShareMeta(baseHTML []byte, job *Job, publicBaseURL, posterURL string) []byte`。
> - `internal/replay` 暴露 `NewClientFromEnv()`、`Client.APIKey string`、`Client.APIRetryBackoff []time.Duration`、`Client.SetCache(c *SQLiteCache)`、`OpenCache(dbPath string) (*SQLiteCache, error)`、`ErrRateLimited`。

---

## 4. 验证与测试矩阵

### 4.1 Go 控制面测试清单（须通过 `go vet ./... && go test -race ./...`）
- **`internal/storage`**：
  - `local_test.go`：`Put`/`Delete`/幂等删除/路径穿越 key（含 `..`）拒绝。
  - `s3_test.go`：基于 `httptest.Server` 校验 AWS SigV4 `Authorization` 头、`x-amz-date`、`x-amz-content-sha256`、`Content-Length`、`Content-Type`；校验 path-style 与 virtual-host-style URL；校验 `PublicURL` 在 CDN 域名与预签名 URL（含 `X-Amz-Signature`、`X-Amz-Expires`）双模式下的输出；校验 `Delete` 404 幂等处理。
- **`internal/obs`**：
  - `alert_test.go`：校验 `generic` / `feishu` / `wecom` 三种 payload 格式；校验冷却窗口内重复事件抑制、超过冷却期再次发送、不同事件互不干扰、空 URL 静默降级、Webhook 超时不阻塞。
- **`internal/jobs`**：
  - `middleware_test.go`：Worker Token 空放行 / 正确放行 / 缺失与错误 401；公网读写分层限流 429 + `Retry-After`；`TRUST_PROXY_HEADERS=0` 忽略伪造 `X-Forwarded-For`；`X-Request-ID` 生成与透传；`statusRecorder` 保留 `http.Flusher`。
  - `worker_registry_test.go`：未见过 Worker 时不报离线告警；上线后失联超时标记离线；恢复后重置状态。
  - `share_meta_test.go`：`job=nil` 原样返回；有高光任务正确替换 `<title>` 并注入 `og:*`；恶意 `HeroCN`/`CustomTag` 含 `<script>"'` 时被严格 HTML 转义。
  - `reaper_test.go` & `store_test.go`：`rendering` 超时首次自动重排（`retry_count=1`）→ 二次超时置 `failed`；`analyzing` 超时置 `failed` 且迟到 `SetReadyToRender` 返回 `ErrNotAnalyzing`（`s.analyze` 仅告警退出，不覆盖）；严格 `worker_id` 校验（具名租约拒绝错名与无头请求返回 `ErrWorkerMismatch`）；`client_ip` 持久化与 `CountInFlightByIP` / `QueueStats`；旧版 `jobs.db` 5 列迁移幂等通过。
  - `cleanup_test.go`：过期 `.mp4` 清理时联动删除对应 `.jpg` 封面；低磁盘无法回收到水位时触发 `onLowDisk` 回调。
  - `api_test.go`：端到端测试 `/healthz`、`/readyz`（含 `queue_depth` / `inflight_jobs` 与 `READY_REQUIRE_WORKER=1`）、Worker Token 鉴权全链路、`result` 带 `poster` 上传（含重复 `poster` 400 与 >4 MiB 413）与 `GET /api/jobs/{id}/poster`、`s3` 存储模式 302 跳转、尝试隔离键在 409 时自动清理、`DELETE` 联动删除 S3 对象、单 IP 在途任务上限并发 429、并发/迟到 Worker 409。
- **`internal/replay`**：
  - `cache_test.go`：SQLite 缓存写入/命中/过期清理/重启持久化/`Delete`。
  - `replay_test.go` & `recent_test.go`：零值 `&Client{}` 保持 60s 缓存与 0 重试向后兼容；`NewClientFromEnv()` 注入 `OPENDOTA_API_KEY` 与 120s 缓存及重试退避；`429` + `Retry-After` 退避重试成功与耗尽返回 `ErrRateLimited`（仅限流映 429，其余上游错误维持 502）；`RefreshPlayerContext` 同步清理持久化缓存；`429` 时近期战绩宽限期陈旧缓存降级。

### 4.2 Python 渲染侧测试清单（须通过 `unittest` 全绿）
- `renderer/tests/test_worker.py`：
  - `ControlPlane` 携带 `WORKER_TOKEN` 时所有请求（`claim`/`heartbeat`/`download_replay`/`post_result`）均带 `Authorization: Bearer ...` 与 `X-Worker-ID`；
  - `claim` 返回 `401` 时不抛未捕获异常退出循环，并触发长退避；
  - `heartbeat` 返回 `409` 时停止心跳线程；
  - `post_result` 传入 `poster_path` 时 multipart 同时包含 `video` 与 `poster` 字段，并正确关闭文件句柄；
  - `extract_poster` 失败时（模拟坏视频/ffmpeg 失败）主任务依然正常上传视频并 `done`。

### 4.3 静态与运维脚本校验
- `bash -n scripts/update-dota2-canary.sh`
- `docker compose -f docker-compose.yml -f docker-compose.prod.yml config > /dev/null`
- `docker/Caddyfile` 路由与头规则人工/容器 `caddy validate` 复核。

---

## 5. 风险与回滚策略
- **配置回滚**：所有 Phase 1 新能力均可通过环境变量一键关闭（`WORKER_TOKEN=""`、`RATE_LIMIT_ENABLED=0`、`STORAGE_BACKEND=local`、`ALERT_WEBHOOK_URL=""`、`READY_REQUIRE_WORKER=0`），零代码改动即可回退到 `v0.2` 行为模式。
- **数据库兼容**：SQLite 仅做 `ADD COLUMN` 增量迁移，旧版二进制忽略新增列仍可读取核心字段（建议发版前备份 `data/jobs.db`）。
- **单机资源保护**：`opendota_cache.db` 独立于 `jobs.db`，并定期 `Prune` 过期记录；S3 模式默认不保留本地重复大文件，避免双份占盘。
