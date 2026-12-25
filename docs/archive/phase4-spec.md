# DotaMoment Phase 4（`v0.4`）技术细化方案与验收目标

> **阶段定位**：创作者效率套件与高光智能（Week 9–12：交互式「先解析、后选片」预览、一键横竖屏双出与预设管理、自动电竞封面图 / 爆款文案 / 纯 Go 剪映草稿导出、高光算法深化与月卡赛后自动监测）  
> **前置基线**：Phase 1（`v0.3-alpha`）单机稳态底座、Phase 2（`v0.3-beta`）账号与原子积分商业化闭环、Phase 3（`v0.3 GA`）微信小程序 + 订阅消息 + 内容安全审核 + 漏斗埋点已全部验收交付（见 [`docs/product-strategy.md`](../product-strategy.md)、[`docs/phase1-spec.md`](phase1-spec.md)、[`docs/phase2-spec.md`](phase2-spec.md)、[`docs/phase3-spec.md`](phase3-spec.md)）。  
> **适用范围**：本文档是 Phase 4 全部 Wave 1 并行开发与 Wave 2 总装集成的**唯一冻结契约基线**。所有开发与验收 Worker 必须严格遵守本文档定义的目录边界、DDL、Go/Python/TS 接口、REST JSON 字段、错误码、锁序纪律、环境变量与测试矩阵。

---

## 1. Phase 4（`v0.4`）目标与可量化验收标准（Exit Criteria）

### 1.1 阶段核心目标
在不新增任何 Go 第三方依赖、不新增任何 Python 重依赖、不破坏既有 Phase 1/2/3 测试与零配置本地模式（`AUTH_ENABLED=0`）的前提下，通过 5 条工作流构建面向小主播与高频玩家的**创作者护城河**：
1. **WS1 — 交互式「先解析、后选片」预览（`internal/jobs` `match_previews` + `POST /api/matches/{match_id}/preview`）**：
   - 免费（0 积分、0 访客配额、不建渲染任务、不触发 GPU 录制）快速拉取并解析 `.dem`，返回结构化候选高光片段与中文标签；
   - 具备 per-`(match_id, steam32_id)` Singleflight 并发合并、SQLite 有界 TTL 缓存（`match_previews`）、可取消/带超时保护的 `analyzeSlots` 复用与 `tierWrite` 限流防护（防匿名刷 `.dem` 下载 DoS）；
   - 用户勾选/微调预览片段后以 `clip_source: "preview"` 送入单任务或批量建单，在服务端校验缓存存在性后免收手动 `custom_clips` 附加费，同时完全保持 Phase 2 手动自定义片段策略测试零回归。
2. **WS2 — 一键横竖屏双出（`POST /api/jobs/batch`）与创作者模板预设（`internal/creator` presets）**：
   - 支持同对局一次提交 `2..4` 个不重复模板（典型场景：B 站 `16:9` + 抖音 `9:16`），共享 `batch_id`；
   - **单事务原子计费与建单**：前置 `Moderator` 内容审核（不持锁）→ 逐模板去重 → 模板 #2..#N 自动按 `has_master_tape = true` 母带复用价（默认 `3` 积分而非 `10` 积分）计价 → 前置验证总积分/月卡配额/访客配额与 IP 在途上限 → 单 SQLite 事务内全部冻结/扣配额并建单（任一失败全量回滚，绝不产生半截批次）→ 共享单次 `.dem` 解析批量转入 `ready_to_render`；
   - 落地 `creator_presets` 表与 `GET/POST/DELETE /api/me/presets`，支持每用户保存最多 10 套命名预设（模板组合 + 画质 + BGM + 水印 + 角标 + 默认项）。
3. **WS3 — 创作者交付套件（`internal/creator` + `renderer/cover.py`）**：
   - **自动电竞高对比封面图（`renderer/cover.py` + `GET /api/jobs/{id}/cover`）**：纯 Pillow（镜像既有 `python3-pil` + `NotoSansCJK-Bold.ttc` + `templates/_assets/heroes/`）按模板比例生成 `1280×720`（16:9）或 `1080×1920`（9:16）高对比封面图，在 `renderer/worker.py` 尽力生成并作为可选 `cover` multipart 字段（`<= 4 MiB`）随结果上传；支持 Local/S3 双存储，访问权限与 `/poster` 一致，缺失时优雅回退至 `/poster`；
   - **三端爆款发布文案引擎（`internal/creator/copywriter.go` + `GET /api/jobs/{id}/publish-kit`）**：纯 Go 确定性文案生成器，依据英雄中文名、K/D/A、胜负与全量高光事件（含 v0.4 新增 3 类）即时生成**抖音（`douyin`）**、**B 站（`bilibili`，含时间轴章节）**、**微信视频号/群聊（`wechat`）**的标题、正文与话题标签；
   - **纯 Go 剪映 Pro 草稿包导出（`internal/creator/jianying.go` + `GET /api/jobs/{id}/jianying-draft`）**：纯 Go 标准库 `archive/zip` 流式导出合法剪映草稿压缩包（`draft_content.json` 含视频轨/高光标题字幕轨/空音频轨 + `draft_meta_info.json` + 中文导入 `README.txt` + 默认 `?mode=full` 在 `<= 256 MiB` 上限内以 `zip.Store` 零重压打包本地干净母带 `clips/clip-XX.mp4`，或 `?mode=meta` 仅导出轻量工程元数据）；`AUTH_ENABLED=1` 下严格校验有效创作者月卡/季卡或管理员权限（否则返回 `403 SUBSCRIPTION_REQUIRED`）。
4. **WS4 — 高光算法深化（`internal/analyzer`）与月卡赛后自动监测（`internal/watcher`）**：
   - 基于 `github.com/dotabuff/manta v1.5.2` 真实已验证的 `.dem` `CombatLog` / `ChatEvent` 字段（绝不虚构不存在字段），新增 3 类高辨识度高光检测器：`buyback_turnaround`（买活反杀）、`roshan_wipe`（肉山团灭）、`clutch_kill`（残血反杀），并在 Go / Python / React Web / 微信小程序 4 端统一补齐中文标签映射；
   - 落地 `match_watches` 与 `watch_alerts` 表及 `GET/PUT /api/me/watch`、`GET /api/me/watch/alerts`、`POST /api/me/watch/alerts/{id}/dismiss`、`POST /api/me/watch/check-now`，配套低 QPS 错峰后台巡检协程（`WATCHER_ENABLED=0` 默认关闭保障本地零噪音，生产可开启，跳过过期回放，支持优雅退出）。
5. **WS5 — React Web & 微信小程序创作者 UI 升级**：
   - React Web：工作台新增「高光预览选片弹窗」「横竖屏双出开关与批量预估」「创作者预设栏」「赛后自动监测开关与高光提醒横幅」；成片库新增「发布套件与剪映草稿弹窗」（封面预览下载、三端一键复制文案、剪映草稿导出与月卡引导）；重建 `web/dist/`；
   - 微信小程序：工作台集成双出开关与自动监测提醒卡片，成片库集成发布套件一键复制抽屉（`wx.setClipboardData`），保持 `tsc --noEmit` 与全量 Vitest 绿灯。

### 1.2 硬性工程与兼容性约束（Non-Negotiable）
- **零新增 Go / Python 外部依赖**：
  - `go.mod` 与 `go.sum` 必须保持 **零变更**（`git diff -- go.mod go.sum` 为空），保持 `CGO_ENABLED=0` 与 `FROM scratch` 生产镜像完全兼容；
  - `docker/Dockerfile.renderer` 保持 **零新增 apt/pip 依赖**（纯 Pillow + FFmpeg + Python stdlib，均已内置于镜像）；
  - `frontend/package.json` 与 `miniprogram/package.json` 不引入重型新依赖，保持现有构建与测试链零破坏。
- **严格向后兼容与零配置降级**：
  - 全部 Phase 1 / 2 / 3 测试（`go vet ./...`、`go test -race ./...`、`renderer` 167+ 单测、`frontend` Vitest、`miniprogram` Vitest、`web/embed_test.go`）必须 **100% 绿灯**；
  - `AUTH_ENABLED=0` 时，预览、批量双出、预设管理（归属 `local_default`）、封面图、发布套件、剪映草稿导出、自动监测配置均可在本地零配置环境下无缝使用；
  - 既有 `Store.FinishWithMedia`、`Store.DeleteReturningMedia`、`POST /api/billing/estimate`、`POST /api/jobs`（不传 `clip_source` 时）保持签名与语义 100% 向后兼容；旧任务无 `cover_key` 时 `GET /api/jobs/{id}/cover` 自动优雅回退至 `/poster`。
- **共享单写连接 SQLite（`data/jobs.db`）与严格并发/锁序纪律**：
  - `internal/creator`、`internal/watcher` 与 `internal/jobs` 共享同一个 `jobs.Store.DB()`（`WAL` + `busy_timeout(5000)` + `SetMaxOpenConns(1)`）；
  - **禁令 1（无嵌套 SQL）**：严禁在未关闭的 `*sql.Rows` 遍历期间执行任何第二条 SQL；
  - **禁令 2（不持锁发外网 HTTP / 不在 SQLite 事务内做 I/O）**：
    - `POST /api/jobs/batch` 的 `Moderator.CheckText` 必须在获取 `createMu` 与开启 SQLite 事务**之前**完成；
    - `POST /api/matches/{match_id}/preview` 严禁持有 `createMu` 或 `finishMu`，仅通过可取消 `select` 申请 `s.analyzeSlots`；
    - `handleResult` 上传 `cover` 到 S3 必须在获取 `finishMu` **之前**完成（与 `video`/`poster` 同纪律）；
    - `Watcher` 后台巡检拉取 OpenDota API 时严禁持有 SQLite 事务，逐玩家错峰 `WATCHER_STAGGER_MS` 且随时响应 `ctx.Done()`。
- **Wave 1 零交叉编译依赖**：
  - `internal/creator` 与 `internal/watcher` **仅导入 Go 1.23 标准库**（不导入 `internal/jobs`、`internal/auth`、`internal/billing`、`internal/analyzer`、`internal/replay`），通过消费者接口由 Wave 2 在 `cmd/server/main.go` 装配，确保 Wave 1 三条并行轨完全独立编译与自测。

### 1.3 可量化退出标准（Exit Criteria）

| 验收项 | 量化通过条件 | 验证方式 |
| --- | --- | --- |
| **零新增依赖** | `git diff -- go.mod go.sum` 为空；`CGO_ENABLED=0 go build ./cmd/server` 成功；`docker/Dockerfile.renderer` 无新增包 | `git diff` + `go build` |
| **全量向后兼容** | Phase 1–3 全部 Go / Python / React / MiniProgram 既有测试 100% 通过；`AUTH_ENABLED=0` 本地工作流零报错 | `go vet ./... && go test -race ./...` |
| **WS1 交互式预览** | `POST /api/matches/{match_id}/preview` 0 扣点/0 建单；同 `(match_id, steam32_id)` 并发请求经 singleflight 仅解析 1 次；命中 `match_previews` 缓存返回 `cached:true`；空高光返回 `200` + `clips:[]`；`clip_source:"preview"` 经服务端校验缓存后免收 `custom_clips` 附加费，伪造未缓存对局仍按 `custom` 计费/拦访客；纳入 `tierWrite` 限流 | `go test -race ./internal/jobs/... ./internal/billing/...` |
| **WS2 批量双出与预设** | `POST /api/jobs/batch` 校验 2..4 去重模板；前置内容安全审核 `400 CONTENT_UNSAFE`；#2..#N 自动按 `has_master_tape=true` 计价；余额/月卡配额/访客配额不足或超 IP 上限时 0 建单、0 冻结（全量原子回滚）；单事务建单共享 `batch_id` 并共享单次 `.dem` 解析；`GET/POST/DELETE /api/me/presets` 校验归属、最多 10 条（`409 PRESET_LIMIT_EXCEEDED`）与默认互斥 | `go test -race ./internal/creator/... ./internal/jobs/...` |
| **WS3 交付套件与封面** | `renderer/cover.py` 纯 Pillow 生成 16:9(`1280×720`) 与 9:16(`1080×1920`) 有效 JPEG；`worker.py` 失败降级不中断任务；`handleResult` 接收可选 `cover`（`<=4 MiB`）写入 Local/S3；`GET /api/jobs/{id}/cover` 遵循多租户/`share_token` 且无封面回退 `/poster`；`GET /api/jobs/{id}/publish-kit` 输出抖音/B站/微信三端文案；`GET /api/jobs/{id}/jianying-draft` 输出可解压且结构合法的剪映 `.zip`（支持 `mode=meta/full`、上限 256 MiB、`zip.Store`），`AUTH_ENABLED=1` 非月卡返回 `403 SUBSCRIPTION_REQUIRED` | `PYTHONPATH=renderer python3 -m unittest discover -s renderer/tests -v` + `go test -race ./internal/creator/... ./internal/jobs/...` |
| **WS4 高光算法与自动监测** | `buyback_turnaround`、`roshan_wipe`、`clutch_kill` 三类检测器严格基于真实 `.dem` 字段且通过全边界单测，既有高光测试零回归；4 端中文标签 100% 对齐；`internal/watcher` CRUD、月卡门禁、`check-now` 冷却限流、首扫防刷屏水位线、过期回放过滤、错峰后台循环与 `ctx` 优雅退出全部验通 | `go test -race ./internal/analyzer/... ./internal/watcher/... ./internal/jobs/...` |
| **WS5 双端 UI 与嵌入** | `frontend` 通过 `npm run typecheck && npm test && npm run build` 并刷新 `web/dist/`，`go test -race ./web/...` 全绿；`miniprogram` 通过 `npm run typecheck && npm test` 全绿 | `cd frontend && ...` + `cd miniprogram && ...` + `go test -race ./web/...` |
| **生产编排校验** | `.env.example` 与 `docker-compose.prod.yml` 补齐 Phase 4 环境变量并通过 Compose 配置校验 | `docker compose -f docker-compose.yml -f docker-compose.prod.yml config -q` |

---

## 2. 分 Workstream 详细技术设计

### 2.1 WS1：交互式「先解析、后选片」预览（`internal/jobs` + `internal/billing`）

#### 2.1.1 SQLite Schema（位于 `data/jobs.db`，由 `jobs.Store.migrate()` 幂等创建）
```sql
CREATE TABLE IF NOT EXISTS match_previews (
    match_id INTEGER NOT NULL,
    steam32_id INTEGER NOT NULL,
    highlights_json TEXT NOT NULL,
    replay_path TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    PRIMARY KEY (match_id, steam32_id)
);
CREATE INDEX IF NOT EXISTS idx_match_previews_exp ON match_previews(expires_at);
```
- **有界容量与过期淘汰**：
  - 默认 TTL：`PREVIEW_CACHE_TTL_HOURS=24`（24 小时）；
  - 最大条目上限：`maxMatchPreviews = 500`；每次 `SaveMatchPreview` 写入前先删过期行（`expires_at <= now`），若总数仍 `>= 500` 则按 `created_at ASC` 淘汰最旧行；
  - `Cleaner.RunOnce` 同步顺带调用 `store.PruneExpiredPreviews(now)` 回收过期缓存。

#### 2.1.2 Singleflight、超时与 `analyzeSlots` 安全复用
- 在 `jobs.Server` 新增字段（均零值安全，由 `NewServer` 初始化）：
  - `PreviewCacheTTL time.Duration`（默认 `24 * time.Hour`，来自 `PREVIEW_CACHE_TTL_HOURS`）
  - `PreviewTimeout time.Duration`（默认 `120 * time.Second`，来自 `PREVIEW_TIMEOUT_SEC`）
  - `previewMu sync.Mutex`
  - `previewFlights map[[2]int64]*previewCall`
- 执行流程（`internal/jobs/preview.go`）：
  1. 校验路径参数 `match_id > 0` 与请求体（上限 `16 KiB`）`steam32_id > 0 && steam32_id <= math.MaxUint32`。
  2. 若 `!req.Force`：先查 `Store.GetMatchPreview(matchID, steam32ID, now)`，命中且未过期则直接构建 `PreviewResponse`（`cached: true`，`has_master_tape: s.Store.HasMasterTape(matchID, steam32ID)`）返回 `200 OK`。
  3. 缓存未命中或 `force: true`：进入 per-`[2]int64{matchID, steam32ID}` **singleflight**：
     - 首个发起者创建 `previewCall{done: make(chan struct{})}` 并在独立 goroutine 中执行（使用 `defer` 保证无论成功、失败或超时都会释放 `analyzeSlots`、从 `previewFlights` 删除键并 `close(call.done)`，避免 Caller A 断开导致并发等待的 Caller B 失败）：
       1. 可取消申请解析槽位：
          ```go
          slotCtx, slotCancel := context.WithTimeout(context.Background(), s.previewTimeout())
          defer slotCancel()
          select {
          case s.analyzeSlots <- struct{}{}:
              defer func() { <-s.analyzeSlots }()
          case <-slotCtx.Done():
              return nil, ErrPreviewTimeout
          }
          ```
       2. 调用 `replay.FetchReplay(s.OpenDota, matchID, s.Store.ReplayDir())`（复用 `.dem` 缓存）；
       3. 调用 `parseFn(demPath, analyzer.Options{MatchID: matchID, Steam32ID: steam32ID, ReplayURL: replayURL})`；
       4. 将结果写入 `Store.SaveMatchPreview(matchID, steam32ID, h, demPath, now, now.Add(s.previewCacheTTL()))`；
     - **HTTP 等待侧超时与取消兜底**：由于 `replay.FetchReplay` 与 `analyzer.ParseFile` 当前不接受 `context.Context`，所有等待 `call.done` 的 HTTP 处理器（含首个发起者与合并等待者）必须同时 `select` 三个事件：
       ```go
       timer := time.NewTimer(s.previewTimeout())
       defer timer.Stop()
       select {
       case <-call.done:
           // 返回结果或错误
       case <-timer.C:
           writeErr(w, http.StatusGatewayTimeout, "预览解析超时，请稍后重试")
           return
       case <-r.Context().Done():
           return
       }
       ```
       确保即使底层下载/解析缓慢也能精确返回 `504 GATEWAY_TIMEOUT`，绝不无限挂起 HTTP 连接。
  4. **速率限制**：`POST /api/matches/{match_id}/preview` 属于 `POST /api/...`，在 `classifyRateLimitTier` 中**自动归入 `tierWrite`**（20 RPM / 突桶 5），有效防止匿名访客高频触发 `.dem` 下载 DoS；**绝不**扣减积分或访客每日渲染配额。
  5. **空高光友好语义**：当 `len(h.Clips) == 0` 时，仍返回 `200 OK` 且 `"clips": []`（非 `null`），前端据此展示「未自动识别到高光，可展开手动添加片段」。
  6. **后续 `analyze()` / `analyzeBatch()` 缓存直通加速**：当用户随后提交自动检测模式任务（`len(opts.CustomClips) == 0` 且非 `force`）时，若 `match_previews` 中已有未过期预览记录且本地 `demPath` 满足 `replay.IsCompleteDem(demPath)`，可直接复用已解析的 `Highlights` 跳过二次 `.dem` 解析；**但必须依然执行 `len(h.Clips) == 0 -> fail(...)` 校验**，绝不允许将 0 片段的预览缓存直接推入 `ready_to_render`！

#### 2.1.3 `POST /api/matches/{match_id}/preview` REST 契约
- 请求：`POST /api/matches/{match_id}/preview`
  ```json
  {
    "steam32_id": 123456789,
    "force": false
  }
  ```
- 成功响应 `200 OK`（冻结结构 `PreviewResponse`）：
  ```json
  {
    "match_id": 8123456789,
    "steam32_id": 123456789,
    "hero_name": "npc_dota_hero_nevermore",
    "hero_cn": "影魔",
    "kills": 18,
    "deaths": 2,
    "assists": 9,
    "win": true,
    "match_duration_sec": 2415.5,
    "has_master_tape": false,
    "cached": false,
    "clips": [
      {
        "id": "clip-1",
        "type": "buyback_turnaround",
        "label": "BUYBACK TURNAROUND",
        "label_cn": "买活反杀",
        "start_tick": 45200,
        "end_tick": 46300,
        "start_sec": 1205.0,
        "end_sec": 1241.67,
        "score": 65,
        "key_events": [
          { "sec": 1215.2, "type": "kill", "target": "npc_dota_hero_lion" }
        ]
      }
    ]
  }
  ```
- 错误码：
  - `400 BAD_REQUEST`：非法 `match_id` 或 `steam32_id`；
  - `429`：触发 `tierWrite` 限流或 OpenDota 429（`replay.ErrRateLimited`）；
  - `502 BAD_GATEWAY`：回放拉取或 `.dem` 解析失败（如玩家不在该对局、回放已过期）；
  - `504 GATEWAY_TIMEOUT`：等待解析槽位或解析超过 `PREVIEW_TIMEOUT_SEC`。

#### 2.1.4 预览选片与 `EvaluatePolicy` 的零回归兼容设计
- 在 `jobs.RenderOptions`、`createJobReq`、`batchCreateJobReq`、`billing.estimateReq`、`billing.PolicyInput` 新增**可选字段**：
  - JSON 字段名：`clip_source`（取值 `""` | `"custom"` | `"preview"`，省略时默认 `""`）；
  - `RenderOptions.Normalize()`：当 `len(out.CustomClips) == 0` 时，自动清空 `out.ClipSource = ""`；`RenderOptions.Validate()` 仅允许 `"" | "custom" | "preview"`；`RenderOptions.Equal()` 保持比较 `Quality/BGM/Watermark/CustomTag/CustomClips`（不变更既有去重语义）。
- `billing.PolicyEngine.EvaluatePolicy(in PolicyInput)` 精确变更（仅 1 行逻辑调整）：
  ```go
  // 仅当存在自定义片段且非合法预览选片时，按高级功能 custom_clips 计费/限权。
  // Phase 2 所有既有调用未传 ClipSource（即 ""），行为 100% 不变。
  wantsCustomClips := in.CustomClips > 0 && strings.TrimSpace(in.ClipSource) != ClipSourcePreview
  ```
  其中常量 `ClipSourcePreview = "preview"`、`ClipSourceCustom = "custom"`。
- **防伪造服务端校验（位于 `internal/jobs` 与 `internal/billing` 双端一致）**：
  - 在 `POST /api/jobs` 与 `POST /api/jobs/batch` 服务端真正执行 `EvaluatePolicy` 之前，仅当同时满足：
    1. 请求 `clip_source == "preview"` 且 `len(opts.CustomClips) > 0`；
    2. `s.Store.GetMatchPreview(req.MatchID, req.Steam32ID, time.Now())` 命中有效缓存（证明用户确实先预览了该对局）；
    3. 每条所选片段满足 `0 <= start_sec < end_sec`，且当 `preview.MatchDurationSec > 0` 时 `end_sec <= preview.MatchDurationSec + 30.0`；
    才向 `PolicyInput` 传递 `ClipSource: billing.ClipSourcePreview`；否则一律降级为 `ClipSource: billing.ClipSourceCustom`（防止访客或普通用户伪造 `clip_source: "preview"` 绕过手动自定义片段计费/登录门禁）。
  - 在 `billing.HandlerDeps` 新增可选零值安全回调 `HasMatchPreview func(matchID, steam32ID int64) bool`（由 `cmd/server/main.go` 注入 `store.HasValidPreview`）：当 `handleEstimate` 收到 `req.ClipSource == "preview"` 且 `HasMatchPreview != nil` 时，若 `req.MatchID <= 0 || req.Steam32ID <= 0 || !HasMatchPreview(req.MatchID, req.Steam32ID)` 则同样降级为 `ClipSourceCustom`，保证 `POST /api/billing/estimate` 与 `POST /api/jobs` 计费裁决 100% 一致（`HasMatchPreview == nil` 时保持单测零依赖兼容）。

---

### 2.2 WS2：一键横竖屏双出（`POST /api/jobs/batch`）与创作者模板预设（`internal/creator`）

#### 2.2.1 `jobs` 表增量迁移（幂等 `ALTER TABLE`，绝不破坏旧库）
在 `internal/jobs/store.go` 的 `migrate()` 追加 2 列与 1 索引：
```sql
ALTER TABLE jobs ADD COLUMN batch_id TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN cover_key TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_jobs_batch_id ON jobs(batch_id) WHERE batch_id != '';
```
- `jobs.Job` 新增字段：
  - `BatchID string` (`json:"batch_id,omitempty"`)
  - `CoverURL string` (`json:"cover_url,omitempty"`)
  - `CoverKey string` (`json:"-"`)
- `jobs.CreateParams` 新增字段：`BatchID string`。
- `jobs.Store` 新增兼容方法（保留原 `FinishWithMedia` / `DeleteReturningMedia` 签名 100% 不变）：
  - `CoverPath(jobID string) string` → `filepath.Join(s.OutputDir(), jobID+"-cover.jpg")`
  - `FinishWithAllMedia(id, workerID, status, reason, videoKey, posterKey, coverKey string) error`（原 `FinishWithMedia` 委托调用本方法并传 `coverKey=""`）
  - `DeleteReturningAllMedia(id string) (videoKey, posterKey, coverKey string, err error)`（同时清理本地 `CoverPath(id)`；原 `DeleteReturningMedia` 委托调用本方法）
  - `CreateBatchWithBillingTx(items []BatchCreateItem) ([]*Job, error)`（单事务顺序执行每个子项的 `BeforeInsert(tx)` 与 `CreateInTx(tx, item.Params)`，任一出错即整体 `tx.Rollback()`）。

#### 2.2.2 `POST /api/jobs/batch` 与 `POST /api/jobs/batch/estimate` 契约
- 路由：
  - `POST /api/jobs/batch`（`tierWrite`）
  - `POST /api/jobs/batch/estimate`（`tierRead`，显式在 `classifyRateLimitTier` 归入 `tierRead`，避免切换开关频繁预估触发写限流）
- 请求 JSON（上限 `64 KiB`）：
  ```json
  {
    "match_id": 8123456789,
    "steam32_id": 123456789,
    "template_ids": ["esports-clean-16x9", "douyin-headline-9x16"],
    "force": false,
    "quality": "social",
    "bgm": "",
    "watermark": null,
    "custom_tag": "抖音@刀塔老哥",
    "custom_clips": [],
    "clip_source": ""
  }
  ```
- 校验规则：
  1. `match_id > 0`、`steam32_id > 0`；
  2. `template_ids` 数量严格限制为 `2 <= len(template_ids) <= 4`，逐项 `TrimSpace` 非空、**不得重复**（重复返回 `400`），且当模板目录已加载时每项必须存在于 `templates` 中；
  3. `opts.Validate()` 通过；
  4. **前置内容安全审核（仅 `POST /api/jobs/batch`，严格在 `createMu.Lock()` 与 SQLite 事务之前执行）**：`s.Moderator.CheckText(r.Context(), opts.CustomTag, mpOpenID)` 不通过直接返回 `400 CONTENT_UNSAFE`。
- **原子批价与单事务创建算法（`simulateBatchDecisions` — 供 `/batch/estimate` 与 `/batch` 共享，杜绝预估与扣费漂移）**：
  - **严格锁边界纪律（对齐 `handleCreateJobAuthed` `api.go:850-971`）**：
    - `Moderator.CheckText` 必须在 `s.createMu.Lock()` **之前**执行（绝不持锁发外网请求）；
    - 对于 `POST /api/jobs/batch`，以下全部步骤（刷新余额/订阅/访客配额 + 逐模板去重 + `simulateBatchDecisions` + `MaxInFlightPerIP` 校验 + `CreateBatchWithBillingTx`）必须**全程在 `s.createMu.Lock()` 临界区内串行执行**，彻底杜绝并发批次穿透去重、超扣余额或穿透单 IP 在途上限。
  - **算法步骤**：
    1. 初始状态：`masterAvailable := s.Store.HasMasterTape(matchID, steam32ID)`；在锁内读取当前用户的最新 `remBalance`、`remSubQuota`（基于 `activeSub.EffectiveAt(now)`）、`remGuestQuota`。
    2. 按顺序遍历 `template_ids`：
       - **先判越权（403）**：以当前 `masterAvailable` 调用 `EvaluatePolicy` 检查权限；若 `!dec.Allowed && dec.HTTPStatus == 403`，整个批次立即释放锁并返回 `403`（如访客尝试使用高级模板/去水印/原画），0 建单；
       - **构造规范化 `effectiveOpts`（防 `AUTH_ENABLED=0` `Watermark: nil` 去重破坏）**：
         - 当 `s.AuthEnabled == true`：服务端权威覆写 `effectiveOpts.Quality = dec.EffectiveQuality`，`wm := dec.EffectiveWatermark; effectiveOpts.Watermark = &wm`；
         - 当 `s.AuthEnabled == false`：**原样保留 `opts.Normalize()`（包括 `opts.Watermark == nil`）**，绝不强行改写为 `&true`，从而保持与 `POST /api/jobs`（`api.go:705-755`）`RenderOptions.Equal` 100% 一致，且不误给 `watermark.enabled: false` 的模板强加水印；
       - **查重（仅 `/batch` 且 `!req.Force`）**：调用 `FindReusableWithOptionsByUser`（`AUTH_ENABLED=1`）或 `FindReusableWithOptions`（`AUTH_ENABLED=0`）；若命中，该子项标记 `reused = true`、`cost_credits = 0`，并将 `masterAvailable = true`（因为该对局已有任务/母带）；
       - **新建子项计费模拟**：以当前 `masterAvailable`、`remBalance`、模拟后的 `Subscription`（`UsedQuota` 随已分配子项递增）与模拟后的 `GuestQuota`（`Remaining` 随已分配子项递减）调用 `EvaluatePolicy`：
         - 若 `!dec.Allowed`：记录失败原因（`402 INSUFFICIENT_CREDITS` 或 `402 GUEST_QUOTA_EXCEEDED`），继续汇总整个批次的 `totalRequiredCredits` 后统一释放锁并返回 `402`（携带完整 `required_credits` 与 `available_credits`），**0 建单、0 冻结**；
         - 若 `dec.Allowed`：按 `dec.BillingMode` 扣减模拟状态（`credits` 扣 `remBalance -= dec.CostCredits`；`sub_quota` 增 `simSubUsed++`；`guest_quota` 减 `simGuestRem--`），并立即将 **`masterAvailable = true`**，使第 2..N 个模板自动享受 `has_master_tape = true` 母带复用价！
    3. **全部复用与部分复用分支**：
       - **全部复用（`newCount == 0`）**：跳过 `MaxInFlightPerIP` 检查、跳过 `CreateBatchWithBillingTx`、跳过 `analyzeBatch`，立即释放 `createMu` 并返回 `200 OK`（`batch_id: ""`、`total_cost_credits: 0`、`jobs` 包含全部复用任务项）；
       - **部分复用或全新建（`newCount > 0`）**：
         - 先校验 IP 在途上限：`s.MaxInFlightPerIP > 0 && inFlight + newCount > s.MaxInFlightPerIP` → 释放锁返回 `429`（0 建单）；
         - 生成 `batchID = "b_" + randomHex(8)`，仅将 `newJobItems` 送入**单个 SQLite 事务** `CreateBatchWithBillingTx`（依次冻结积分/扣配额并 `CreateInTx` 全部新任务，共享 `BatchID`；任意一步报错自动 `tx.Rollback()`）。
    4. 释放 `s.createMu.Unlock()` 后：
       - 仅对本次新创建的任务逐条写入 `analytics.EventJobSubmit`（`meta` 携带 `batch_id`），并调用 `WatcherStore.MarkRenderedByMatch`（若已装配）；
       - 仅启动 **1 个** `go s.analyzeBatch(newJobIDs, matchID, steam32ID, batchOpts)` 协程：占用 1 次 `analyzeSlots`，仅下载/解析 1 次 `.dem`（或命中有效且非空 `clips` 的 `match_previews` 缓存）；在逐个对 `newJobIDs` 执行 `SetStage` / `SetReadyToRender` / `SetError` 时，**按单任务独立容错**（若某个子任务因超时/状态变更返回 `ErrNotAnalyzing`，记录 `WARN` 并继续处理其余兄弟任务，绝不中断整批；每个由 `SetError` 成功置 `failed` 的子任务均独立触发 `emitJobTerminal`）。
- 响应 `200 OK`（`POST /api/jobs/batch`）：
  ```json
  {
    "batch_id": "b_9f1a2b3c4d5e6f70",
    "total_cost_credits": 15,
    "jobs": [
      {
        "job_id": "1122334455667788",
        "batch_id": "b_9f1a2b3c4d5e6f70",
        "status": "analyzing",
        "template_id": "esports-clean-16x9",
        "render_options": { "quality": "social", "watermark": true },
        "reused": false,
        "priority": 5,
        "cost_credits": 10,
        "billing_state": "frozen",
        "share_token": "..."
      },
      {
        "job_id": "8877665544332211",
        "batch_id": "b_9f1a2b3c4d5e6f70",
        "status": "analyzing",
        "template_id": "douyin-headline-9x16",
        "render_options": { "quality": "social", "watermark": true },
        "reused": false,
        "priority": 5,
        "cost_credits": 5,
        "billing_state": "frozen",
        "share_token": "..."
      }
    ]
  }
  ```
- 响应 `200 OK`（`POST /api/jobs/batch/estimate`）：
  ```json
  {
    "allowed": true,
    "denial_code": "",
    "denial_message": "",
    "total_cost_credits": 15,
    "available_credits": 50,
    "sub_quota_used": 0,
    "sub_quota_remaining": 0,
    "items": [
      { "template_id": "esports-clean-16x9", "decision": { "...PolicyDecision..." } },
      { "template_id": "douyin-headline-9x16", "decision": { "...PolicyDecision..." } }
    ]
  }
  ```

#### 2.2.3 创作者模板预设（`internal/creator/presets.go`）
- **SQLite Schema（位于 `data/jobs.db`）**：
  ```sql
  CREATE TABLE IF NOT EXISTS creator_presets (
      id TEXT PRIMARY KEY,
      user_id TEXT NOT NULL,
      name TEXT NOT NULL,
      template_ids_json TEXT NOT NULL,
      quality TEXT NOT NULL DEFAULT 'social',
      bgm TEXT NOT NULL DEFAULT '',
      watermark INTEGER,
      custom_tag TEXT NOT NULL DEFAULT '',
      is_default INTEGER NOT NULL DEFAULT 0,
      created_at INTEGER NOT NULL,
      updated_at INTEGER NOT NULL
  );
  CREATE INDEX IF NOT EXISTS idx_creator_presets_user
      ON creator_presets(user_id, is_default DESC, updated_at DESC);
  ```
- **核心约束与权限**：
  - `MaxPresetsPerUser = 10`；达到 10 条后再创建返回 `409 Conflict`（`code: "PRESET_LIMIT_EXCEEDED"`）；
  - `AUTH_ENABLED=1`：必须登录（未登录返回 `401 UNAUTHORIZED`），按 `caller.UserID` 严格隔离；
  - `AUTH_ENABLED=0`：若已登录使用 `caller.UserID`，否则归属 `DefaultLocalOwnerID = "local_default"`，本地零配置可直接体验；
  - 校验：`name`（去除首尾空白后 `1..32` 字符）、`template_ids`（`1..4` 个去重合法 ID，匹配 `^[a-z0-9][a-z0-9_-]{0,63}$`）、`quality`（`""|"social"|"high"`）、`bgm`（`""` 或 `^[a-zA-Z0-9_-]{1,64}$`）、`custom_tag`（`<= 32` 字符，且若注入 `TextModerator` 则前置校验，违规返回 `400 CONTENT_UNSAFE`）；
  - 当 `is_default == true` 时，在同一 SQLite 事务内先将该用户其他预设 `is_default` 置为 `0` 再插入新预设。
- **REST 契约**：
  - `GET /api/me/presets` → `200 OK`：`{"items": [CreatorPreset...], "max_presets": 10}`
  - `POST /api/me/presets`（请求体上限 `16 KiB`）→ `201 Created`：返回 `CreatorPreset` 对象：
    ```json
    {
      "preset_id": "pr_a1b2c3d4e5f60708",
      "user_id": "u_...",
      "name": "B站+抖音双出常用",
      "template_ids": ["esports-clean-16x9", "douyin-headline-9x16"],
      "quality": "high",
      "bgm": "edm",
      "watermark": false,
      "custom_tag": "抖音@刀塔老哥",
      "is_default": true,
      "created_at": "2026-12-20T04:00:00Z",
      "updated_at": "2026-12-20T04:00:00Z"
    }
    ```
  - `DELETE /api/me/presets/{id}` → 校验存在（`404 NOT_FOUND`）与归属（非本人且非管理员 `403 FORBIDDEN`）→ `200 OK`：`{"ok": true, "preset_id": "..."}`。

---

### 2.3 WS3：创作者交付套件（`internal/creator` + `renderer/cover.py`）

#### 2.3.1 自动电竞封面图（`renderer/cover.py` + `renderer/worker.py` + `GET /api/jobs/{id}/cover`）
1. **纯 Pillow 封面生成器（`renderer/cover.py`）**：
   - 导出函数：
     ```python
     def generate_cover(
         highlights: Mapping[str, Any],
         template: templates.Template,
         dest_path: str,
         *,
         render_options: Optional[Mapping[str, Any]] = None,
         templates_dir: Optional[str] = None,
         poster_path: Optional[str] = None,
     ) -> Optional[str]:
     ```
   - 输出尺寸：
     - `template.aspect == "9:16"` → **`1080 × 1920`**；
     - 其他（默认 `"16:9"`）→ **`1280 × 720`**。
   - 视觉排版规范（高对比电竞风）：
     - **底图**：若 `poster_path` 存在且可读，cover-crop 到目标画布并施以高斯模糊（radius=12）+ 深蓝黑暗角渐变遮罩（`rgba(8, 12, 22, 0.72)`）；否则绘制 `#0B101C → #172034` 对角电竞渐变底并叠加 `template.badge.accent_color` 柔和径向光晕；
     - **英雄肖像卡**：通过 `heroes.find_hero_portrait(hero_slug, templates_dir)` 加载 `templates/_assets/heroes/<slug>.{png,jpg,webp}`，渲染圆角发光卡片（缺失时降级为英雄中文首字/几何徽章，绝不抛错）；
     - **核心大字主标题**：从 `highlights["clips"]` 取 `score` 最高的片段（同分取首段），经 `heroes.clip_label_cn(...)` 转为爆款中文短标题（如 `五杀暴走` / `肉山团灭` / `买活反杀` / `残血反杀`），使用 `compositor.find_font(bold=True)`（`NotoSansCJK-Bold.ttc` SC face，降级 DejaVu）绘制粗描边 + 亮金/主色大字；
     - **战绩信息卡**：绘制英雄中文名（`hero_cn`）+ K/D/A 徽章（如 `18 / 2 / 9`）+ 胜负标签（`胜利` 绿 / `惜败` 红）+ 片段数（`N 段高光`）；
     - **角标/水印**：若 `render_options.custom_tag` 非空，在右上角渲染高对比主播标签胶囊；若水印开启，右下角轻量标注 `DotaMoment`；
     - 保存为 RGB JPEG（`quality=90, optimize=True`），异常一律 `log.warning` 并返回 `None`（**best-effort，绝不导致渲染任务失败**）。
2. **Worker 上传协议同步（`renderer/worker.py`）**：
   - `ControlPlane.post_result` 签名向后兼容扩展：
     ```python
     def post_result(self, job_id: str, status: str, reason: str = "",
                     video_path: Optional[str] = None,
                     poster_path: Optional[str] = None,
                     cover_path: Optional[str] = None) -> Dict:
     ```
     当 `cover_path` 非空且文件存在且 `size > 0` 时，附加 multipart 字段 `cover`（`image/jpeg`）。
   - `RenderWorker.process` 在 `extract_poster(...)` 之后调用 `cover.generate_cover(...)` 输出到 `os.path.join(work, "%s-cover.jpg" % job_id)` 并传入 `post_result(..., poster_path=poster, cover_path=cover_file)`。
3. **控制面接收、存储与分发（`internal/jobs/api.go`）**：
   - 新增 `const maxCoverUpload = 4 << 20`（4 MiB），`maxResultBody` 扩容为 `int64(maxVideoUpload + maxPosterUpload + maxCoverUpload + formFieldSlack)`；
   - `handleResult` 的 multipart 循环新增 `case "cover":`（防重复字段、独立临时文件 `id+".*.cover.part"`、超 4 MiB 返回 `413`）；
   - 对象键命名：
     - S3 模式：`outputs/{id}-r{retry_count}-cover.jpg`（上传严格位于 `finishMu.Lock()` 之前；冲突或失败时 `deleteS3BestEffort` 清理）；
     - Local 模式：`outputs/{id}-cover.jpg`（重命名至 `s.Store.CoverPath(id)`）；
   - `handleResult` 200 JSON 响应：当 `coverKey != ""` 时附加 `"cover_url": doneJob.CoverURL`（与 `"poster_url"` 同约定）；
   - `handleDeleteJob`：改用 `s.Store.DeleteReturningAllMedia(id)` 并在 S3 模式下将 3 个对象键一并传给 `s.deleteS3BestEffort(videoKey, posterKey, coverKey)`，杜绝删除任务时遗留 S3 封面孤儿对象；
   - `decorateJobMediaURLs`：`job.CoverKey != ""` 时填充 `job.CoverURL`（Local/预签名 S3 输出 `/api/jobs/{id}/cover`，固定 CDN 输出 CDN 公开 URL，相对路径按需附加 `?share_token=`）；
   - `handleShare`：OG `og:image` / `twitter:image` 优先使用 `job.CoverURL`，为空时回落 `job.PosterURL`；
   - `GET /api/jobs/{id}/cover`：
     - 复用 `authorizeJobRead(r, job)`（归属者 / 管理员 / 合法 `share_token` / `AUTH_ENABLED=0`）；
     - 任务未 `done` → `404`；
     - 优先分发 `job.CoverKey`（S3 302 或本地 `CoverPath(id)`）；
     - **优雅回退**：若 `job.CoverKey == ""` 或本地封面文件不存在，自动回退分发 `poster`（S3 `PosterKey` 302 或本地 `PosterPath(id)`）；两者皆无才返回 `404`。
   - `cleanup.go` 同步保护与清理：
     - `isActiveOutput(name, active)` 必须同步匹配 `name == jobID+"-cover.jpg"`（因为现有 `strings.HasPrefix(name, jobID+".")` 无法匹配连字符 `-cover.jpg`）；
     - `cleanOutputsTTL` 中 `*-cover.jpg` 与 `.jpg` 同样跟随对应 `{job_id}.mp4` 的生命周期一同跳过或同步删除，避免误拆或残留孤立封面文件。

#### 2.3.2 爆款发布文案引擎（`internal/creator/copywriter.go` + `GET /api/jobs/{id}/publish-kit`）
- **纯 Go 确定性生成（零外网依赖、`< 1ms` 响应）**：
  - 路由：`GET /api/jobs/{id}/publish-kit`（归入 `tierRead`）
  - 鉴权与 `jianying_eligible` 计算规则：
    - 读取权限与 `GET /api/jobs/{id}` 一致（由 `JobLookup.GetJobForRead` 校验：归属者、管理员、有效 `share_token`/`t` 或 `AUTH_ENABLED=0`）；任务不存在返回 `404 NOT_FOUND`，无权返回 `403 FORBIDDEN`，未完成返回 `409 JOB_NOT_DONE`；
    - **`jianying_eligible` 严格对齐草稿导出门禁**：当 `AUTH_ENABLED=0` 时恒为 `true`；当 `AUTH_ENABLED=1` 时，仅当请求方是**已登录且为管理员或该任务归属者（非 `share_token` 外部访客）**且满足月卡/管理员权限时为 `true`，**对于通过 `share_token` 访问他人任务的外部访客，即使该访客本人持有月卡，`jianying_eligible` 也必须为 `false`**（因为 `GET /api/jobs/{id}/jianying-draft` 禁止下载他人草稿）。
  - 依据 `JobSnapshot`（`HeroCN`、`Kills/Deaths/Assists`、`Win`、`Clips` 含 `buyback_turnaround`/`roshan_wipe`/`clutch_kill` 等全部 12 类、`CustomTag`、`TemplateID`、`Aspect`、`CoverURL`、`PosterURL`、`ShareURL`）生成三端定制文案：
    - `douyin`：高冲击短视频标题（≤ 30 字，如 `影魔18杀买活反杀！这波操作对手直接破防`）、节奏感简介 + 6–8 个高流量标签（`#Dota2`, `#刀塔2`, `#Dota2高光`, `#影魔`, `#买活反杀`, `#电竞名场面` 等）；
    - `bilibili`：信息密度高的电竞向标题（≤ 50 字，如 `【Dota2高光】影魔 18/2/9 买活反杀+肉山团灭！全员拉满名场面实录`）、带**高光时间轴章节列表**的正文简介（逐段列出游戏内时间 `MM:SS` 与中文高光名）+ B 站标签数组；
    - `wechat`：适合开黑微信群/视频号的社交口语化文案（含战绩晒图话术、可选自定义角标、分享链接与话题标签）。
  - 响应 `200 OK`（冻结结构 `PublishKitResponse`）：
    ```json
    {
      "job_id": "7f9a1b2c3d4e5f60",
      "match_id": 8123456789,
      "hero_cn": "影魔",
      "kda": "18/2/9",
      "top_highlight_cn": "买活反杀",
      "cover_url": "/api/jobs/7f9a1b2c3d4e5f60/cover",
      "poster_url": "/api/jobs/7f9a1b2c3d4e5f60/poster",
      "share_url": "https://dotamoment.example.com/share/7f9a1b2c3d4e5f60?t=...",
      "jianying_eligible": true,
      "jianying_draft_url": "/api/jobs/7f9a1b2c3d4e5f60/jianying-draft",
      "platforms": {
        "douyin": {
          "platform": "douyin",
          "platform_name": "抖音",
          "title": "...",
          "description": "...",
          "hashtags": ["#Dota2", "#刀塔2", "#Dota2高光", "#影魔", "#买活反杀"],
          "full_text": "..."
        },
        "bilibili": {
          "platform": "bilibili",
          "platform_name": "B站",
          "title": "...",
          "description": "...",
          "hashtags": ["Dota2", "刀塔2", "电子竞技", "影魔", "买活反杀"],
          "full_text": "..."
        },
        "wechat": {
          "platform": "wechat",
          "platform_name": "微信视频号 / 开黑群",
          "title": "...",
          "description": "...",
          "hashtags": ["#Dota2", "#开黑高光", "#影魔"],
          "full_text": "..."
        }
      }
    }
    ```

#### 2.3.3 纯 Go 剪映 Pro 草稿包导出（`internal/creator/jianying.go` + `GET /api/jobs/{id}/jianying-draft`）
- **路由与参数**：`GET /api/jobs/{id}/jianying-draft?mode=full|meta`（默认 `mode=full`；非法值返回 `400 BAD_REQUEST`）。
- **权益门禁（严格服务端强制）**：
  - `AUTH_ENABLED=1`：
    1. 未登录 → `401 UNAUTHORIZED`；
    2. 任务不存在 → `404 NOT_FOUND`；
    3. 非归属者且非管理员 → `403 FORBIDDEN`（不支持 `share_token` 匿名下载他人草稿）；
    4. 非管理员且无有效 `creator_monthly` / `creator_quarterly` 订阅 → `403 Forbidden`（`code: "SUBSCRIPTION_REQUIRED"`, `error: "剪映草稿导出为创作者月卡/季卡专属权益，请先开通会员"`）；
    5. 任务未完成 → `409 JOB_NOT_DONE`。
  - `AUTH_ENABLED=0`：直接放行（仍校验 `404` 与 `409 JOB_NOT_DONE`）。
- **压缩包目录结构与安全上限**：
  - 根目录：`DotaMoment_<job_id>_JianYing/`
  - 必备文件：
    1. `draft_content.json`：剪映 Pro 标准结构（微秒级时间轴 `1s = 1_000_000 μs`，`fps: 60`，`canvas_config` 按模板比例输出 `1920×1080` 或 `1080×1920`）：
       - `materials.videos`：每段高光片段条目，路径使用剪映官方相对占位符 `##_draftpath_placeholder_0E685133-18CE-45ED-8CB8-2904A212EC80##/clips/clip-01.mp4`；
       - `materials.texts`：每段高光对应的中文标题字幕素材（如 `五杀暴走 · 20:05`）；
       - `materials.audios`：空数组占位（便于主播直接拖入自备 BGM）；
       - `tracks`：顺序无重叠的 `video` 轨道、`text` 标题标记轨道（每段前 3 秒显示）与空 `audio` 轨道；
    2. `draft_meta_info.json`：剪映工程索引元信息（`draft_id`、`draft_name`、`tm_draft_create`、`tm_draft_modified`、`tm_duration`）；
    3. `README.txt`：中文导入说明（解压至剪映专业版 `JianyingPro Drafts` 目录即可打开二次精剪，若本次未包含本地母带则提示下载成片或重新录制）。
  - 可选本地母带打包（`mode=full`）：
    - 扫描本地干净母带目录 `data/clips/{match_id}_{steam32_id}/` 中的 `clip-XX.mp4`（严格校验文件名匹配 `^clip-\d{2,3}\.mp4$` 防路径穿越）；
    - 当匹配文件总字节数 `> 0 && <= MaxBundleBytes`（默认 `JIANYING_MAX_BUNDLE_MIB=256`，即 `256 MiB`）时，以 **`zip.Store`（仅存储不压缩，零 CPU 浪费）**流式写入 `DotaMoment_<job_id>_JianYing/clips/clip-XX.mp4`；
    - 当本地母带已过期清理、为空、超过 `256 MiB` 或请求 `?mode=meta` 时，自动优雅降级为纯元数据工程包，并在 `README.txt` 说明。
  - **前置校验与安全响应头顺序**：在向 `http.ResponseWriter` 写入任何响应头或创建 `zip.NewWriter(w)` **之前**，必须先完成全部鉴权、归属、月卡权益、`status == "done"`、`?mode=` 合法性校验，以及 `ClipsDir` 本地母带预扫描（判定 `includeMedia` 与文件清单及总大小 `<= MaxBundleBytes`），确保任何错误分支均返回干净的 JSON HTTP 状态码，绝不产生半截损坏的 ZIP 流；全部就绪后再按序设置响应头并流式写 ZIP：
    - `Content-Type: application/zip`
    - `Content-Disposition: attachment; filename="dotamoment-<job_id>-jianying.zip"`
    - `X-Draft-Media-Included: true` 或 `false`
    - `Cache-Control: private, no-store`

---

### 2.4 WS4：高光算法深化（`internal/analyzer`）与月卡赛后自动监测（`internal/watcher`）

#### 2.4.1 `internal/analyzer` 新增高光检测器（100% 基于 `manta v1.5.2` 真实字段）

经核查 `github.com/dotabuff/manta@v1.5.2/dota/{dota_shared_enums,dota_usermessages}.pb.go`，以下全部字段均真实存在，绝不虚构任何字段：

| 新增类型 (`Clip.Type`) | 英文标签 (`Clip.Label`) | 中文标签 (`ClipLabelCN`) | 权重分 (`typeScore`) | 合并优先级 (`typePriority`) | 真实 `.dem` 数据源字段 | 判定算法（纯函数，单测全覆盖） |
| --- | --- | --- | --- | --- | --- | --- |
| `buyback_turnaround` | `BUYBACK TURNAROUND` | `买活反杀` | `65` | `8` | `DOTA_COMBATLOG_BUYBACK`（`Value` = 玩家索引/slot，`p.Tick`）+ `CHAT_MESSAGE_BUYBACK`（`Playerid_1` `>=128` 经 `PlayerSlotToIndex` 归一化，时刻取 `m.GetTime() > 0` 时的 `float64(m.GetTime())`，否则回退 `toSec(p.Tick)`），2s 去重 | 玩家买活时刻 `bbSec` 后 `45.0s` 内（且在玩家下一次真实阵亡前），目标玩家直接击杀敌方英雄 `>= 1` 次 **或** 参与敌方阵亡（击杀+助攻）`>= 2` 次；事件区间：若首次击杀/助攻距 `bbSec <= 15s` 取 `[bbSec, lastActionSec]`，否则取 `[firstActionSec, lastActionSec]`（避免前扩过多泉水跑图） |
| `roshan_wipe` | `ROSHAN WIPE` | `肉山团灭` | `70` | `9` | `CHAT_MESSAGE_ROSHAN_KILL`（`Time`）+ `DOTA_COMBATLOG_DEATH`（**必须在 `if !m.GetIsTargetHero() \|\| m.GetIsTargetIllusion()` 提前返回之前**检测 `TargetName == "npc_dota_roshan"`，`toSec(p.Tick)`），5s 去重 | 任一 Roshan 死亡时刻 `rSec` 前后 `±30.0s` 窗口（`[rSec-30, rSec+30]`）内，敌方真实英雄阵亡 `>= 3` 名 **且** 目标玩家参与（击杀或助攻）其中 `>= 1` 次；事件区间 `[firstEnemyDeathSec, lastEnemyDeathSec]` |
| `clutch_kill` | `CLUTCH KILL` | `残血反杀` | `55` | `6` | `DOTA_COMBATLOG_DAMAGE`（**必须在 `if !m.GetIsAttackerHero()` 提前返回之前**，对满足 `m.GetIsTargetHero() && !m.GetIsTargetIllusion() && m.GetValue() > 0` 的条目读取 **`m.GetHealth()`** 受伤后剩余血量，以覆盖防御塔/小兵/肉山打残后的反杀）+ `DOTA_COMBATLOG_DEATH` | 目标玩家受伤后剩余血量满足 `0 < health <= 200`（`ClutchMaxHealth = 200`），且在随后 `8.0s` 内（`ClutchKillWindow = 8.0`）未阵亡并完成敌方英雄直接击杀；事件区间 `[lowHPSec, killSec]`，连续 `10s` 内合并去重 |

- **完整优先级与分值表（严格保持既有 8 类相对顺序与分值零变更）**：
  - `solo_kill` (prio 1, score 35) < `teamfight` (prio 2, score 45/30) < `godlike` (prio 3, score 42) < `double_kill` (prio 4, score 48) < `triple_kill` (prio 5, score 50) < **`clutch_kill` (prio 6, score 55)** < `aegis_snatch` (prio 7, score 60) < **`buyback_turnaround` (prio 8, score 65)** < **`roshan_wipe` (prio 9, score 70)** < `ultra_kill` (prio 10, score 80) < `rampage` (prio 11, score 100)。
- **导出纯函数与辅助接口（`internal/analyzer/aggregate.go`）**：
  ```go
  const (
      TypeBuybackTurnaround  = "buyback_turnaround"
      TypeRoshanWipe         = "roshan_wipe"
      TypeClutchKill         = "clutch_kill"

      LabelBuybackTurnaround = "BUYBACK TURNAROUND"
      LabelRoshanWipe        = "ROSHAN WIPE"
      LabelClutchKill        = "CLUTCH KILL"

      BuybackTurnaroundWindow    = 45.0
      BuybackAnchorMaxGap        = 15.0
      RoshanWipeWindow           = 30.0
      RoshanWipeMinEnemyDeaths   = 3
      RoshanWipeMinParticipation = 1
      ClutchMaxHealth            = 200
      ClutchKillWindow           = 8.0
  )

  func BuybackTurnaroundEvents(buybackSecs, targetDeathSecs []float64, enemyDeaths []CombatDeath) []Event
  func RoshanWipeEvents(roshanSecs []float64, enemyDeaths []CombatDeath) []Event
  func ClutchKillEvents(lowHPSecs, killSecs, deathSecs []float64) []Event
  func ClipLabelCN(clipTypeOrLabel string) string
  ```
- **4 端中文标签 100% 同步映射**：
  - Go `internal/analyzer/aggregate.go` (`ClipLabelCN`) & `internal/creator/copywriter.go`
  - Python `renderer/heroes.py` (`CLIP_LABEL_CN_MAP` 新增 `"BUYBACK TURNAROUND": "买活反杀"`, `"ROSHAN WIPE": "肉山团灭"`, `"CLUTCH KILL": "残血反杀"`, `"CUSTOM CLIP": "自定义高光"`)
  - React `frontend/src/utils/format.ts` (`CLIP_TYPE_LABEL_CN` + `clipLabelCN`)
  - MiniProgram `miniprogram/miniprogram/services/format.ts` (`CLIP_TYPE_LABEL_CN` + `clipLabelCN`)

#### 2.4.2 月卡赛后自动监测（`internal/watcher`）
- **包结构（仅依赖 Go 标准库，零循环依赖）**：
  - `internal/watcher/config.go`：`Config` 与 `ConfigFromEnv()`
  - `internal/watcher/store.go`：`match_watches` / `watch_alerts` DDL 迁移与 CRUD
  - `internal/watcher/watcher.go`：判定算法 `EvaluateMatchAlert`、单用户扫描 `CheckUser`、后台错峰轮询 `Run(ctx)`
  - `internal/watcher/handlers.go`：5 个 `/api/me/watch*` REST 处理器与 per-user 手动检测冷却器
  - `internal/watcher/watcher_test.go`：全量单测与并发 `-race` 测试
- **SQLite Schema（位于 `data/jobs.db`）**：
  ```sql
  CREATE TABLE IF NOT EXISTS match_watches (
      user_id TEXT PRIMARY KEY,
      steam32_id INTEGER NOT NULL,
      enabled INTEGER NOT NULL DEFAULT 1,
      min_kills INTEGER NOT NULL DEFAULT 10,
      notify_wechat INTEGER NOT NULL DEFAULT 0,
      last_seen_match_id INTEGER NOT NULL DEFAULT 0,
      last_checked_at INTEGER NOT NULL DEFAULT 0,
      created_at INTEGER NOT NULL,
      updated_at INTEGER NOT NULL
  );
  CREATE INDEX IF NOT EXISTS idx_match_watches_enabled
      ON match_watches(enabled, last_checked_at ASC);

  CREATE TABLE IF NOT EXISTS watch_alerts (
      id INTEGER PRIMARY KEY AUTOINCREMENT,
      user_id TEXT NOT NULL,
      match_id INTEGER NOT NULL,
      steam32_id INTEGER NOT NULL,
      hero_cn TEXT NOT NULL DEFAULT '',
      kills INTEGER NOT NULL DEFAULT 0,
      deaths INTEGER NOT NULL DEFAULT 0,
      assists INTEGER NOT NULL DEFAULT 0,
      win INTEGER NOT NULL DEFAULT 0,
      reason TEXT NOT NULL DEFAULT '',
      status TEXT NOT NULL DEFAULT 'unread', -- 'unread' | 'dismissed' | 'rendered'
      created_at INTEGER NOT NULL
  );
  CREATE UNIQUE INDEX IF NOT EXISTS idx_watch_alerts_user_match
      ON watch_alerts(user_id, match_id);
  CREATE INDEX IF NOT EXISTS idx_watch_alerts_user_status
      ON watch_alerts(user_id, status, created_at DESC);
  ```
- **核心算法与防刷屏/抗限流机制**：
  1. **高光局判定（`EvaluateMatchAlert(m RecentMatch, minKills int) (bool, string)`）**：
     - `m.ReplayExpired == true` → 一律返回 `(false, "")`（绝不推送回放已过期的旧对局）；
     - `minKills` 夹紧至 `[5, 30]`（默认 `10`）；
     - 满足 `m.Kills >= minKills` → `(true, fmt.Sprintf("单场 %d 杀高光对局", m.Kills))`；
     - 或满足 `m.Win && m.Kills >= max(minKills-2, 8) && float64(m.Kills+m.Assists)/math.Max(1, float64(m.Deaths)) >= 6.0` → `(true, fmt.Sprintf("超高 KDA 胜局 (%d/%d/%d)", m.Kills, m.Deaths, m.Assists))`。
  2. **首扫水位线保护**：当 `watch.LastSeenMatchID == 0` 且拉到多场历史对局时，只评估**最新 1 场**且距离当前不超过 24 小时的对局，并将 `last_seen_match_id` 推进到最大 `match_id`，避免首次开启监测时瞬间刷出 20 条旧提醒。
  3. **低 QPS 错峰后台巡检（`Watcher.Run(ctx)`）与单连接安全**：
     - 由 `WATCHER_ENABLED=0|1` 控制（默认 `0`，生产按需开启 `1`），周期 `WATCHER_INTERVAL_SEC=300`（默认 5 分钟），每轮最多巡检 `WATCHER_MAX_PER_TICK=20` 位按 `last_checked_at ASC` 排序的启用用户；
     - **SQLite 单连接纪律（`MaxOpenConns(1)`）**：`Store.ListDueWatches(limit)` 必须将全部到期监测记录扫描到内存切片并显式 `rows.Close()` 之后再返回；严禁在持打开 `*sql.Rows` 期间调用 `CheckUser`、写入提醒或发起 OpenDota 请求；
     - 每次扫描玩家之间暂停 `WATCHER_STAGGER_MS=1500`（使用 `select { case <-ctx.Done(): return case <-timer.C: }`），避免并发打爆 OpenDota 配额；
     - 若 `authEnabled == true`，巡检前通过 `EntitlementChecker.HasCreatorSubscription(userID)` 检查该用户月卡/管理员权限，过期用户自动跳过（不删配置，续费后自动恢复）；
     - 遇到单用户拉取错误（含 429）仅记录 `WARN` 并更新 `last_checked_at` 防止热点死循环，若遇到 `ErrRateLimited` 提前终止本轮剩余用户扫描以保护全局 OpenDota 额度。
- **REST 契约（全部 5 个接口统一归属解析规则：`AUTH_ENABLED=1` 要求已登录且取 `caller.UserID`；`AUTH_ENABLED=0` 已登录取 `caller.UserID`，未登录回退 `DefaultLocalOwnerID = "local_default"` 且恒视为 `eligible: true`）**：
  - `GET /api/me/watch`：
    - `AUTH_ENABLED=1` 未登录 → `401 UNAUTHORIZED`；
    - `200 OK`：`{"watch": WatchConfig | null, "eligible": true, "unread_count": 2, "watcher_enabled": true}`（非月卡登录用户也可正常读取，`eligible: false` 供前端引导开通月卡）。
  - `PUT /api/me/watch`（请求体上限 `16 KiB`）：
    - 请求体：`{"steam32_id": 123456789, "enabled": true, "min_kills": 10, "notify_wechat": false}`；
    - `AUTH_ENABLED=1`：未登录 `401`；当 `enabled == true` 且非有效创作者月卡/季卡且非管理员 → `403 SUBSCRIPTION_REQUIRED`（允许到期用户提交 `enabled: false` 关闭监测）；`AUTH_ENABLED=0` 回落 `local_default` 直接放行；
    - 校验 `steam32_id > 0 && steam32_id <= math.MaxUint32`，`min_kills` 默认 `10`、允许范围 `[5, 30]`；
    - 响应 `200 OK`：`{"ok": true, "watch": WatchConfig, "eligible": true}`。
  - `GET /api/me/watch/alerts?status=unread|all&limit=20`（`limit` 夹紧 `[1, 50]`）：
    - 响应 `200 OK`：`{"items": [WatchAlert...], "unread_count": 2}`。
  - `POST /api/me/watch/alerts/{id}/dismiss`：
    - 校验存在（`404 NOT_FOUND`）与归属（`403 FORBIDDEN`），置 `status = 'dismissed'` → `200 OK`：`{"ok": true, "alert_id": 12}`。
  - `POST /api/me/watch/check-now`：
    - 归入 `tierWrite`；额外内置 per-user 冷却保护（默认 `60s`，测试可配置 `ManualCheckCooldown`），冷却期内返回 `429 RATE_LIMITED` + `Retry-After` 头；
    - 校验已配置 `match_watches`（未配置返回 `400 WATCH_NOT_CONFIGURED`）及月卡权限（`AUTH_ENABLED=1` 非月卡/管理员返回 `403 SUBSCRIPTION_REQUIRED`；`AUTH_ENABLED=0` 落 `local_default` 放行）；
    - 同步执行 `CheckUser(r.Context(), ownerID)`，响应 `200 OK`：`{"ok": true, "checked_matches": 15, "new_alerts": [WatchAlert...], "unread_count": 3}`。
  - **自动联动**：用户通过 `POST /api/jobs` 或 `POST /api/jobs/batch` 为某 `match_id` 成功创建任务时，控制面顺带调用 `WatcherStore.MarkRenderedByMatch(watchOwnerID, matchID)` 将对应未读提醒自动置为 `rendered`（其中 `watchOwnerID` 在 `AUTH_ENABLED=1` 时取已登录 `user_id`，在 `AUTH_ENABLED=0` 且未登录时同样回落 `watcher.DefaultLocalOwnerID = "local_default"`）。

---

### 2.5 WS5：React Web & 微信小程序创作者 UI 升级

#### 2.5.1 React Web（`frontend/` + `web/dist/`）
1. **类型与格式化层**：
   - `frontend/src/types/api.ts`：
     - `APIErrorPayload.code` 补充 `'SUBSCRIPTION_REQUIRED' | 'PRESET_LIMIT_EXCEEDED' | 'JOB_NOT_DONE' | 'WATCH_NOT_CONFIGURED' | 'RATE_LIMITED'`；
     - `RenderOptions` / `CreateJobRequest` / `EstimateRequest` 补充可选 `clip_source?: 'custom' | 'preview' | ''`；
     - `Job` / `CreateJobResponse` 补充可选 `batch_id?: string`、`cover_url?: string`；
     - 新增冻结类型：`PreviewClip`、`PreviewResponse`、`BatchCreateJobRequest`、`BatchCreateJobResponse`、`BatchEstimateResponse`、`CreatorPreset`、`CreatePresetRequest`、`PresetsListResponse`、`PlatformCopy`、`PublishKitResponse`、`WatchConfig`、`WatchAlert`、`WatchStatusResponse`、`WatchAlertsResponse`、`WatchCheckNowResponse`。
   - `frontend/src/utils/format.ts`：新增 `CLIP_TYPE_LABEL_CN`（覆盖全部 12 类高光含 `buyback_turnaround` / `roshan_wipe` / `clutch_kill`）与 `clipLabelCN(type, label)`。
   - `frontend/src/api/creator.ts`（新增）：封装全部 Phase 4 REST 请求与草稿/封面下载 URL 构造。
2. **新增核心交互组件**：
   - `frontend/src/components/HighlightPreviewModal.tsx`：
     - 展示预览对局英雄中文名、KDA、胜负、母带复用状态、`cached` 标记；
     - 每段候选高光支持复选框勾选/取消、中文事件徽章 + 评分 + 关键时刻预览、内联开始/结束秒数微调；
     - 底部「按所选片段出片」按钮（根据工作台是否开启「横竖屏双出」自动调用 `createJob` 或 `createBatchJobs`，携带 `clip_source: 'preview'`）。
   - `frontend/src/components/PublishKitModal.tsx`：
     - 封面预览区：优先展示 `cover_url`（加载失败自动降级 `poster_url`），提供「下载封面 JPG」按钮；
     - 平台文案 Tab（抖音 / B站 / 微信视频号与群聊）：一键复制标题、一键复制正文、一键复制话题标签、一键复制整套文案；
     - 剪映专业版草稿区：提供模式切换（`完整草稿包（含干净母带）` / `仅工程时间轴（轻量）`）与「导出剪映草稿 .zip」按钮；当 `jianying_eligible === false` 时显示创作者月卡角标与「去开通月卡」快捷跳转 `/billing`。
3. **页面增强**：
   - `frontend/src/pages/Studio.tsx`：
     - **创作者预设栏**：展示用户已保存的预设胶囊（点击一键套用模板组合/画质/BGM/水印/角标）、`+ 保存当前为预设` 表单与删除按钮；
     - **横竖屏双出开关**：开启后支持选择副模板（默认自动配对与主模板不同纵横比的模板，如 `esports-clean-16x9` + `douyin-headline-9x16`），实时调用 `POST /api/jobs/batch/estimate` 展示两版本总积分与第二套母带复用折扣明细；
     - **战绩列表与手动区**：每场有效对局新增「预览高光」按钮（旁边保留「一键生成高光」/「双出生成」），手动输入区同样支持「先预览高光」；
     - **赛后自动监测条与未读提醒横幅**：展示自动监测开关、最低击杀阈值设置、「立即检测」按钮；有未读高光局提醒时在顶部展示快捷卡片（「预览选片」「一键出片」「忽略」）。
   - `frontend/src/pages/Jobs.tsx` & `frontend/src/components/JobCard.tsx`：
     - 属于双出/批量任务时在卡片头部展示 `批次 #...` 徽章；
     - `done` 状态卡片操作栏新增「发布套件 / 剪映草稿」按钮，点击打开 `PublishKitModal`。
   - 构建并提交更新后的 `web/dist/`，确保 `go test -race ./web/...` 通过。

#### 2.5.2 微信小程序（`miniprogram/`）
- `miniprogram/miniprogram/types/api.ts`：同步新增 Phase 4 全部冻结 TS 类型；
- `miniprogram/miniprogram/services/api.ts`：新增 `previewMatch`、`createBatchJobs`、`estimateBatchJobs`、`listPresets`、`createPreset`、`deletePreset`、`getPublishKit`、`getWatchConfig`、`updateWatchConfig`、`listWatchAlerts`、`dismissWatchAlert`、`checkWatchNow`；
- `miniprogram/miniprogram/services/format.ts`：补齐 `CLIP_TYPE_LABEL_CN`、`clipLabelCN` 与 `formatPublishKitCopy(kit, platform)` 纯函数；
- `miniprogram/miniprogram/pages/studio/index.{ts,wxml,wxss}`：
  - 新增「横竖屏双出」开关（自动配对 16:9 + 9:16 模板调用 `createBatchJobs`）；
  - 新增「未读高光局提醒」顶部卡片（展示自动监测发现的高杀局，支持一键出片或忽略）与「预览本局高光」弹窗；
- `miniprogram/miniprogram/pages/jobs/index.{ts,wxml,wxss}`：
  - 已完成成片卡片新增「发布文案/封面」按钮，打开底部抽屉切换抖音/B站/微信文案并调用 `adapter.setClipboardData(...)` 一键复制，同时展示封面预览图。

---

## 3. 冻结跨包 Go 接口、REST 汇总与环境变量契约

### 3.1 `internal/creator` 冻结 Go 接口（纯标准库，Wave 1 Track B ↔ Wave 2）

```go
package creator

const (
    DefaultLocalOwnerID       = "local_default"
    MaxPresetsPerUser         = 10
    DefaultMaxBundleBytes     = 256 << 20 // 256 MiB
    CodeSubscriptionRequired  = "SUBSCRIPTION_REQUIRED"
    CodePresetLimitExceeded   = "PRESET_LIMIT_EXCEEDED"
    CodeJobNotDone            = "JOB_NOT_DONE"
    CodeContentUnsafe         = "CONTENT_UNSAFE"
)

type CallerInfo struct {
    UserID        string
    Role          string // "user" | "admin"
    MPOpenID      string
    Authenticated bool
}

type IdentityProvider interface {
    Caller(r *http.Request) CallerInfo
}

type EntitlementChecker interface {
    HasCreatorSubscription(userID string) (bool, error)
}

type TextModerator interface {
    CheckText(ctx context.Context, text, mpOpenID string) (allowed bool, message string)
}

type ClipSnapshot struct {
    ID        string
    Type      string
    Label     string
    StartSec  float64
    EndSec    float64
    Score     int
}

type JobSnapshot struct {
    JobID          string
    UserID         string
    IsShareVisitor bool // true 表示经由 share_token 访问他人任务（此时 jianying_eligible 必为 false）
    MatchID        int64
    Steam32ID      int64
    TemplateID  string
    Aspect      string // "16:9" | "9:16"
    Width       int
    Height      int
    FPS         int
    Status      string
    HeroName    string
    HeroCN      string
    Kills       int
    Deaths      int
    Assists     int
    Win         *bool
    CustomTag   string
    CoverURL    string
    PosterURL   string
    ShareURL    string
    Clips       []ClipSnapshot
    ClipsDir    string // 本地 data/clips/{match}_{steam32} 目录绝对路径
}

var (
    ErrJobNotFound     = errors.New("creator: job not found")
    ErrJobForbidden    = errors.New("creator: job access forbidden")
    ErrPresetNotFound  = errors.New("creator: preset not found")
    ErrPresetLimit     = errors.New("creator: preset limit exceeded")
)

type JobLookup interface {
    // GetJobForRead 校验读取权限（用于 publish-kit，允许 share_token）。
    GetJobForRead(r *http.Request, jobID string) (*JobSnapshot, error)
    // GetJobForOwner 校验归属权限（用于 jianying-draft，仅允许归属者或管理员，不接受 share_token）。
    GetJobForOwner(r *http.Request, jobID string) (*JobSnapshot, error)
}

type Config struct {
    AuthEnabled    bool
    MaxBundleBytes int64 // 默认 256 MiB（JIANYING_MAX_BUNDLE_MIB）
}
```

### 3.2 `internal/watcher` 冻结 Go 接口（纯标准库，Wave 1 Track B ↔ Wave 2）

```go
package watcher

const (
    DefaultLocalOwnerID       = "local_default"
    DefaultMinKills           = 10
    MinAllowedKills           = 5
    MaxAllowedKills           = 30
    StatusUnread              = "unread"
    StatusDismissed           = "dismissed"
    StatusRendered            = "rendered"
    CodeSubscriptionRequired  = "SUBSCRIPTION_REQUIRED"
    CodeWatchNotConfigured    = "WATCH_NOT_CONFIGURED"
    CodeRateLimited           = "RATE_LIMITED"
)

var ErrRateLimited = errors.New("watcher: upstream rate limited")

type CallerInfo struct {
    UserID        string
    Role          string // "user" | "admin"
    Authenticated bool
}

type IdentityProvider interface {
    Caller(r *http.Request) CallerInfo
}

type EntitlementChecker interface {
    HasCreatorSubscription(userID string) (bool, error)
}

type RecentMatch struct {
    MatchID       int64
    HeroID        int
    HeroCN        string
    Win           bool
    Kills         int
    Deaths        int
    Assists       int
    Duration      int
    StartTime     int64
    ReplayExpired bool
}

type MatchFetcher interface {
    RecentMatches(ctx context.Context, steam32ID int64) ([]RecentMatch, error)
}

type Config struct {
    Enabled             bool          // WATCHER_ENABLED（默认 false）
    AuthEnabled         bool
    Interval            time.Duration // WATCHER_INTERVAL_SEC（默认 300s）
    Stagger             time.Duration // WATCHER_STAGGER_MS（默认 1500ms）
    MaxPerTick          int           // WATCHER_MAX_PER_TICK（默认 20）
    ManualCheckCooldown time.Duration // 默认 60s（测试可注入 0 或短值）
    NowFunc             func() time.Time
}
```

### 3.3 Phase 4 新增 REST API 总览

| Method & Path | 限流桶 | 鉴权与权益门禁（`AUTH_ENABLED=1`） | 说明 |
| --- | --- | --- | --- |
| `POST /api/matches/{match_id}/preview` | `tierWrite` | 公开/访客/登录均可（0 扣点） | 先解析后选片预览（singleflight + 24h SQLite 缓存） |
| `POST /api/jobs/batch/estimate` | `tierRead` | 公开/访客/登录均可 | 多模板批量预估（#2..#N 自动按母带复用价） |
| `POST /api/jobs/batch` | `tierWrite` | 同 `POST /api/jobs`（原子全批成功或全批回滚） | 一键横竖屏双出（2..4 模板共享 `batch_id` 与单次 `.dem` 解析） |
| `GET /api/me/presets` | `tierRead` | 登录（`AUTH_ENABLED=0` 落 `local_default`） | 列出创作者模板预设（上限 10） |
| `POST /api/me/presets` | `tierWrite` | 登录 + `custom_tag` 内容审核 | 新建创作者模板预设 |
| `DELETE /api/me/presets/{id}` | `tierWrite` | 登录且为归属者/管理员 | 删除创作者模板预设 |
| `GET /api/jobs/{id}/cover` | `tierRead` | 同 `/poster`（归属者/管理员/`share_token`） | 获取自动生成的电竞高对比封面图（无则回退 `/poster`） |
| `GET /api/jobs/{id}/publish-kit` | `tierRead` | 同 `GET /api/jobs/{id}`（需 `status=done`） | 获取抖音/B站/微信三端爆款文案与封面/分享地址 |
| `GET /api/jobs/{id}/jianying-draft` | `tierRead` | 登录 + 归属者 + 创作者月卡/季卡或管理员 | 流式下载剪映 Pro 草稿 `.zip`（`?mode=full\|meta`） |
| `GET /api/me/watch` | `tierRead` | 登录（非月卡返回 `eligible:false`） | 查询赛后自动监测配置与未读数 |
| `PUT /api/me/watch` | `tierWrite` | 登录（启用需创作者月卡/季卡或管理员） | 创建或更新赛后自动监测配置 |
| `GET /api/me/watch/alerts` | `tierRead` | 登录 | 获取赛后高光提醒列表 |
| `POST /api/me/watch/alerts/{id}/dismiss` | `tierWrite` | 登录且为归属者/管理员 | 忽略单条高光提醒 |
| `POST /api/me/watch/check-now` | `tierWrite` | 登录 + 月卡/管理员 + per-user 60s 冷却 | 手动立即触发一次赛后高光扫描 |

### 3.4 新增环境变量（`.env.example` 与 `docker-compose.prod.yml`）

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `PREVIEW_CACHE_TTL_HOURS` | `24` | `match_previews` SQLite 缓存有效期（小时） |
| `PREVIEW_TIMEOUT_SEC` | `120` | 单次 `POST /api/matches/{match_id}/preview` 最长等待与解析超时（秒） |
| `JIANYING_MAX_BUNDLE_MIB` | `256` | 剪映草稿 `?mode=full` 打包本地母带 `clips/*.mp4` 的最大允许体积（MiB） |
| `WATCHER_ENABLED` | `0` | 是否启用月卡赛后自动监测后台协程（`0` 本地默认关闭，`1` 生产按需开启） |
| `WATCHER_INTERVAL_SEC` | `300` | 后台监测巡检周期（秒） |
| `WATCHER_STAGGER_MS` | `1500` | 单轮巡检相邻玩家之间的错峰间隔（毫秒，保护 OpenDota 配额） |
| `WATCHER_MAX_PER_TICK` | `20` | 单轮巡检最多扫描的启用用户数 |

---

## 4. 零冲突并行开发文件归属表（Wave 1 → Wave 2）

> **铁律**：Wave 1 的 3 条 Track 完全并行，**严禁跨 Track 修改任何文件**；Wave 2 在 Wave 1 全部合并/通过单测后执行控制面总装与全量端到端集成。

### 4.1 Wave 1（3 条严格无交集并行轨）

| Track | Worker 角色 | 独占创建 / 修改文件清单 | 严禁触碰 |
| --- | --- | --- | --- |
| **Track A** | `analyzer-cover-dev` | **Go 高光检测**：<br>• `internal/analyzer/analyzer.go`<br>• `internal/analyzer/aggregate.go`<br>• `internal/analyzer/types.go`<br>• `internal/analyzer/phase4_detectors_test.go`（新增）<br>**Python 封面与 Worker**：<br>• `renderer/heroes.py`<br>• `renderer/cover.py`（新增）<br>• `renderer/worker.py`<br>• `renderer/tests/test_cover.py`（新增）<br>• `renderer/tests/test_worker.py`<br>• `renderer/tests/test_heroes.py` | `internal/jobs/*`、`internal/billing/*`、`internal/creator/*`、`internal/watcher/*`、`cmd/*`、`frontend/*`、`miniprogram/*`、`web/dist/*` |
| **Track B** | `creator-watcher-dev` | **纯标准库交付套件**：<br>• `internal/creator/types.go`（新增）<br>• `internal/creator/presets.go`（新增）<br>• `internal/creator/copywriter.go`（新增）<br>• `internal/creator/jianying.go`（新增）<br>• `internal/creator/handlers.go`（新增）<br>• `internal/creator/creator_test.go`（新增）<br>**纯标准库赛后监测**：<br>• `internal/watcher/config.go`（新增）<br>• `internal/watcher/store.go`（新增）<br>• `internal/watcher/watcher.go`（新增）<br>• `internal/watcher/handlers.go`（新增）<br>• `internal/watcher/watcher_test.go`（新增）<br>**计费预览选片兼容**：<br>• `internal/billing/policy.go`<br>• `internal/billing/handlers.go`<br>• `internal/billing/billing_test.go` | `internal/analyzer/*`、`internal/jobs/*`、`cmd/*`、`renderer/*`、`frontend/*`、`miniprogram/*`、`web/dist/*` |
| **Track C** | `clients-v04-dev` | **React Web**：<br>• `frontend/src/types/api.ts`<br>• `frontend/src/utils/format.ts`<br>• `frontend/src/api/creator.ts`（新增）<br>• `frontend/src/components/HighlightPreviewModal.tsx`（新增）<br>• `frontend/src/components/PublishKitModal.tsx`（新增）<br>• `frontend/src/components/JobCard.tsx`<br>• `frontend/src/pages/Studio.tsx`<br>• `frontend/src/pages/Jobs.tsx`<br>• `frontend/src/styles/tokens.css`<br>• `frontend/src/test/Phase4Creator.test.tsx`（新增）<br>• `web/dist/**`（通过 `cd frontend && npm run build` 刷新）<br>**微信小程序**：<br>• `miniprogram/miniprogram/types/api.ts`<br>• `miniprogram/miniprogram/services/api.ts`<br>• `miniprogram/miniprogram/services/format.ts`<br>• `miniprogram/miniprogram/pages/studio/index.{ts,wxml,wxss}`<br>• `miniprogram/miniprogram/pages/jobs/index.{ts,wxml,wxss}`<br>• `miniprogram/tests/phase4.test.ts`（新增） | 所有 `internal/*`、`cmd/*`、`renderer/*`、`docker-compose.prod.yml`、`.env.example`、`go.mod`、`go.sum` |

### 4.2 Wave 2（控制面总装与端到端集成 — 在 Wave 1 完成后启动）

| Worker 角色 | 独占创建 / 修改文件清单 | 职责说明 |
| --- | --- | --- |
| `phase4-integrator` | • `internal/jobs/store.go`<br>• `internal/jobs/preview.go`（新增）<br>• `internal/jobs/batch.go`（新增）<br>• `internal/jobs/api.go`<br>• `internal/jobs/cleanup.go`<br>• `internal/jobs/middleware.go`<br>• `internal/jobs/phase4_e2e_test.go`（新增）<br>• `cmd/server/main.go`<br>• `docker-compose.prod.yml`<br>• `.env.example` | 1. 完成 `jobs` 迁移（`batch_id`/`cover_key`/`match_previews`）、`POST /api/matches/{match_id}/preview`、`POST /api/jobs/batch` & `/estimate`、`cover` multipart 上传与 `GET /api/jobs/{id}/cover` 回退、`clip_source:"preview"` 防伪造校验；<br>2. 在 `cmd/server/main.go` 装配 `creator` 与 `watcher` 适配器、启动受 `bgWG` 管理的 `Watcher.Run(ctx)` 优雅停机；<br>3. 编写覆盖 WS1–WS4 完整链路的 `phase4_e2e_test.go`（含并发 `-race`、S3/Local 封面、原子批量回滚、月卡门禁与 `AUTH_ENABLED=0` 兼容）；<br>4. 补齐生产编排配置并跑通全仓库验收测试。 |

---

## 5. 全量验证与测试计划

### 5.1 分层单元测试矩阵

| 层级 | 测试文件 | 必测核心用例 |
| --- | --- | --- |
| **Go 高光检测** | `internal/analyzer/phase4_detectors_test.go` | `BuybackTurnaroundEvents`（45s 窗口内单杀/双助攻触发、超时不触发、买活后先死再杀不触发、锚点 `<=15s` 含买活时刻 / `>15s` 仅取首行动）；`RoshanWipeEvents`（±30s 窗口 >=3 敌死且参与触发、未参与不触发、敌死 <3 不触发）；`ClutchKillEvents`（`0<HP<=200` 8s 内反杀触发、`HP>200` 或中间死亡不触发）；`ClipLabelCN` 全部 12 类完整映射；优先级合并顺序零回归 |
| **Python 封面与 Worker** | `renderer/tests/test_cover.py`、`test_worker.py`、`test_heroes.py` | 16:9（`1280×720`）与 9:16（`1080×1920`）有效 JPEG 输出；有无底图 `poster_path`、有无英雄肖像、自定义 `custom_tag`、新 3 类高光中文主标题渲染；`cover.generate_cover` 异常时 `worker.process` 仍成功上传视频与 poster；`post_result` 正确附加 `cover` multipart 字段 |
| **Go 交付套件** | `internal/creator/creator_test.go` | Presets CRUD、最多 10 条返回 `409 PRESET_LIMIT_EXCEEDED`、默认预设互斥、跨用户删除返回 `403`、`custom_tag` 审核拦截 `400 CONTENT_UNSAFE`、`AUTH_ENABLED=0` `local_default` 放行；Copywriter 覆盖三端（`douyin`/`bilibili` 含时间轴/`wechat`）及新 3 类高光；JianYing `.zip` 解压校验 `draft_content.json`（轨道/微秒时间轴/画布分辨率）、`draft_meta_info.json`、`README.txt`、`mode=full` 打包 `clip-01.mp4`（`zip.Store`）与超上限自动降级 `X-Draft-Media-Included: false`、非月卡返回 `403 SUBSCRIPTION_REQUIRED` |
| **Go 赛后监测** | `internal/watcher/watcher_test.go` | `EvaluateMatchAlert`（高杀触发、超高 KDA 胜局触发、过期回放严格跳过）；首扫水位线防刷屏；重复 `match_id` 幂等不重复插入；`PUT /api/me/watch` 非月卡启用返回 `403 SUBSCRIPTION_REQUIRED` 但允许关闭；`check-now` 冷却限流 `429 RATE_LIMITED` + `Retry-After`；`Watcher.Run(ctx)` 错峰巡检、429 熔断、过期订阅跳过与 `ctx` 取消即刻退出 |
| **Go 计费策略** | `internal/billing/billing_test.go` | `ClipSource: "preview"` 免收 `custom_clips` 附加费且不触发访客 `FEATURE_REQUIRES_LOGIN`；`ClipSource: ""` 与 `"custom"` 100% 保持 Phase 2 原计费与访客拦截行为 |
| **Go 端到端集成** | `internal/jobs/phase4_e2e_test.go` | 1. 预览 singleflight（5 并发仅 1 次解析）+ SQLite 缓存命中 + 0 扣点 + 预览选片提交免附加费 + 伪造未缓存 `clip_source:"preview"` 仍扣费/拦访客；<br>2. 双出批量提交（#1 基础价 + #2 母带复用价）、余额差 1 积分全批 `402` 0 建单 0 冻结、访客配额不足全批回滚、超 IP 上限全批 `429`、违规 `custom_tag` 全批 `400 CONTENT_UNSAFE`、共享单次 `.dem` 解析；<br>3. Worker 上传 `video+poster+cover`（Local 与 mock S3 模式）、`GET /api/jobs/{id}/cover` 多租户/`share_token` 与无封面回退 `/poster`、`cleanup` 同步清理 `*-cover.jpg`；<br>4. 全链路 `publish-kit` + `jianying-draft`（普通用户 403 → 买月卡后 200 合法 `.zip`）+ `watch` 扫描提醒 → 建单后自动置 `rendered`；<br>5. `AUTH_ENABLED=0` 零配置全功能回归 |
| **React & MiniProgram** | `frontend/src/test/Phase4Creator.test.tsx`、`miniprogram/tests/phase4.test.ts` | React 预览弹窗勾选/微调并提交 `clip_source:"preview"`、双出开关调用 `/api/jobs/batch`、预设保存/应用/删除、发布套件弹窗三端复制与剪映草稿月卡引导、监测提醒横幅操作；MiniProgram API 封装、12 类高光中文标签与发布文案格式化全绿 |

### 5.2 最终全量验收命令清单
```bash
# 1. 零新增 Go 依赖校验与静态编译
git diff --exit-code -- go.mod go.sum
CGO_ENABLED=0 go build -o /tmp/dotamoment-server ./cmd/server

# 2. Go 全包静态检查与竞态测试（涵盖 analyzer / auth / billing / payment / notify / analytics / creator / watcher / jobs / replay / storage / obs / web）
go vet ./...
go test -race -count=1 ./...

# 3. Python Renderer 全量单测（含新增 test_cover.py；宿主机或 renderer 镜像内执行）
PYTHONPATH=renderer python3 -m unittest discover -s renderer/tests -v

# 4. React 前端类型检查、单测、生产构建并复验嵌入包
cd frontend && npm run typecheck && npm test && npm run build
cd .. && go test -race ./web/...

# 5. 微信小程序 TypeScript 类型检查与 Vitest 全量单测
cd miniprogram && npm run typecheck && npm test

# 6. 生产 Compose 配置语法校验
docker compose -f docker-compose.yml -f docker-compose.prod.yml config -q
```
