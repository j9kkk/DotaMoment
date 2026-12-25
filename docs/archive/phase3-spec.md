# DotaMoment Phase 3（`v0.3 GA`）技术细化方案与验收目标

> **阶段定位**：原生微信小程序裂变入口、微信订阅消息异步推送、内容安全审核与转化漏斗埋点（Week 6–8）  
> **前置基线**：Phase 1（`v0.3-alpha`）单机生产稳态底座与 Phase 2（`v0.3-beta`）账号、服务端权益、原子积分账本、双通道支付及 React 前端已验收交付（见 [`docs/product-strategy.md`](../product-strategy.md)、[`docs/phase1-spec.md`](phase1-spec.md)、[`docs/phase2-spec.md`](phase2-spec.md)）。  
> **用户已确认架构决策**：
> 1. **小程序技术栈**：原生微信小程序（**TypeScript + WXML + WXSS**），独立置于仓库根目录 `miniprogram/` 下，具备轻量 TS 工程校验（`tsc --noEmit` + `vitest` 覆盖全部纯 TS 逻辑与服务层），且包含合法 `project.config.json` 可直接导入微信开发者工具调试与提审；
> 2. **控制面后端增量**：**微信订阅消息推送引擎**（`internal/notify`，支持 `sandbox` 与真实 `wechat` 模式）+ **内容安全审核**（`custom_tag` 本地敏感词过滤 + 可选微信 `msgSecCheck` v2 适配）+ **轻量转化漏斗埋点与管理后台分析**（`internal/analytics` `analytics_events` + `GET /api/admin/funnel` + React Admin 转化漏斗视图）。
>
> **适用范围**：本文档是 Phase 3 全部并行开发与 Wave 2 总装集成的唯一冻结契约基线。所有 Worker 必须严格遵守本文件定义的目录边界、DDL、Go 接口、REST JSON 字段、错误码、环境变量与验收测试矩阵。

---

## 1. Phase 3 目标与可量化验收标准（Exit Criteria）

### 1.1 阶段核心目标
在不引入任何新的 Go 第三方依赖、不破坏 Phase 1/2 零配置兼容与既有测试的前提下，补齐微信生态裂变闭环与数据驱动增长的 4 条工作流：
1. **WS1（`internal/notify`）微信订阅消息推送引擎与内容安全审核**：
   - 纯 Go 标准库实现微信小程序 `access_token` 并发安全缓存与自动刷新（`TokenManager`）；
   - 落地 `job_subscriptions` 订阅表、`POST /api/jobs/{id}/subscribe` 订阅登记接口、以及**提交事务外、释放 `finishMu` 之后**触发的非阻塞异步推送引擎（覆盖 `done` 与 `failed` 全部终态路径）；
   - 落地 `custom_tag` 两层内容安全审核（本地规范化敏感词过滤 + 可选微信 `wxa/msg_sec_check` v2 校验），拦截违规文本返回 `400`（`code: "CONTENT_UNSAFE"`）。
2. **WS2（`internal/analytics`）轻量埋点摄取、服务端权威漏斗事件与管理后台漏斗 API**：
   - 落地 `analytics_events` 埋点表与后台过期数据定期清理器（`ANALYTICS_RETENTION_DAYS=90`）；
   - 提供白名单校验的 `POST /api/analytics/events` 批量上报接口（`202 Accepted`），同时在服务端关键里程碑（`job_submit` / `job_done` / `register` / `order_paid`）强制写入权威事件，防止前端丢包或伪造指标；
   - 提供管理员专用 `GET /api/admin/funnel?days=7|30` 接口，返回 7 步转化漏斗、分模板表现、每日趋势与渠道来源对比。
3. **WS3（`miniprogram/`）原生微信小程序（TypeScript + WXML + WXSS）**：
   - 复用既有 REST API、Bearer Token 会话、服务端权益预估与 JSAPI/Sandbox 支付通道；
   - 交付 5 大暗黑电竞页面（工作台 `studio` / 成片库 `jobs` / 会员中心 `billing` / 群卡片分享播放 `share` / 公开比赛数据 3 步引导 `guide`），跑通“微信群卡片直达播放 → 一键保存相册 → 转发开黑群 / 生成同款 → 绑定 Steam32 → 提交渲染 + 订阅消息 → JSAPI 充值与邀请返点”主裂变闭环；
   - 纯 TS 服务层（`config`/`wx_adapter`/`request`/`auth`/`api`/`media`/`payment`/`analytics`/`format`）通过 `tsc --noEmit` 与 `vitest` 全绿验收。
4. **WS4（React Web 管理后台漏斗面板 + 双端客户端埋点）**：
   - 在 `frontend/src/pages/Admin.tsx` 新增「转化漏斗」Tab（7 天 / 30 天切换、7 步漏斗条形图、分模板转化表、渠道对比与每日趋势）；
   - 在 React Web 工作台与分享页接入非阻塞轻量埋点（`page_view`、`recent_lookup`、`share_open`、`share_cta_click`、`save_album`），重建 `web/dist/` 并保持 `web/embed_test.go` 100% 绿灯。

### 1.2 硬性工程与兼容性约束（Non-Negotiable）
- **零新增 Go 第三方依赖**：
  - `go.mod` 与 `go.sum` 保持 **零变更**；所有新增 Go 代码（`internal/notify`、`internal/analytics`）仅使用 Go 1.23 标准库与既有 `modernc.org/sqlite`，保持 `CGO_ENABLED=0` 与 `FROM scratch` 生产镜像完全兼容。
- **零回归向后兼容与优雅降级**：
  - 全部 Phase 1 & Phase 2 测试（`go vet ./...`、`go test -race ./...`、`frontend` Vitest、`renderer` unittest）保持 **100% 绿灯、零回归**；
  - `AUTH_ENABLED=0` 且未配置 `WECHAT_MP_APP_ID` / `WECHAT_MP_APP_SECRET` / `WECHAT_SUBSCRIBE_TEMPLATE_ID` 时，服务必须**零报错正常启动**；订阅推送默认以 `WECHAT_NOTIFY_PROVIDER=sandbox` 运行；若显式配置 `WECHAT_NOTIFY_PROVIDER=wechat` 但缺少 MP 凭证，打印 `WARN` 日志并优雅降级为 no-op，绝不阻断服务启动；
  - `WECHAT_MSG_SEC_CHECK` 默认 `0`（仅启用本地敏感词过滤）；开启为 `1` 时若 MP 凭证缺失或上游微信超时，在 `MODERATION_FAIL_OPEN=1`（默认）下记录 `WARN` 并放行，确保第三方抖动不拖垮核心渲染链路。
- **共享单写连接 SQLite（`data/jobs.db`）与严格锁序纪律**：
  - `internal/notify` 与 `internal/analytics` 共享 `jobs.Store.DB()`（`WAL` + `busy_timeout(5000)` + `SetMaxOpenConns(1)`）；
  - **严格禁令 1（无嵌套 SQL）**：绝不允许在未调用 `rows.Close()` 的 `*sql.Rows` 迭代体内执行任何第二条 SQL；
  - **严格禁令 2（严禁在 SQLite 事务内或持有 `finishMu` / `createMu` 期间发起外网 HTTP 请求）**：
    - `POST /api/jobs` 的 `Moderator.CheckText` 必须在获取 `createMu` 与开启写事务**之前**执行；
    - 订阅消息异步派发与终态埋点必须在 `FinishWithMedia` / `SetError` / `ReapStale` **SQLite 事务已 `Commit()` 且 `finishMu.Unlock()` 已释放之后**以非阻塞方式触发，并受有界并发与超时保护。

### 1.3 可量化退出标准（Exit Criteria）

| 验收项 | 量化通过条件 | 验证方式 |
| --- | --- | --- |
| **零新增 Go 依赖** | `git diff -- go.mod go.sum` 为空，`CGO_ENABLED=0 go build ./cmd/server` 成功 | `git status` + `go build` |
| **全量向后兼容** | `AUTH_ENABLED=0` 与未配微信凭证时正常启动；既有 Go / Frontend / Renderer 全部测试零回归 | `go vet ./... && go test -race ./...` + `PYTHONPATH=renderer python3 -m unittest discover -s renderer/tests -v` |
| **订阅消息闭环（WS1）** | `POST /api/jobs/{id}/subscribe` 校验登录（401）、归属（403）、存在性（404）、非终态（409）；`wechat` 模式绝不信任客户端传入的 `openid`（缺服务端 `wechat_mp_openid` 返回 400）；任务进入 `done` 或 `failed`（`FinishWithMedia`/`SetError`/`ReapStale`）在事务提交与解锁后异步推送并置 `sent`/`failed`，支持 `sandbox` 与 `wechat` mock 验通（含 `40001` token 失效自动刷新重试） | `go test -race ./internal/notify/... ./internal/jobs/...` |
| **内容安全审核（WS1）** | `POST /api/jobs` 提交含敏感词（含大小写变体、空格/符号插字、扩展词 `MODERATION_EXTRA_WORDS`）的 `custom_tag` 被本地拦截返回 `400` + `code: "CONTENT_UNSAFE"`；`WECHAT_MSG_SEC_CHECK=1` 调用 mock `msg_sec_check` 返回 `risky` 拦截 `400 CONTENT_UNSAFE`，网络超时按 `MODERATION_FAIL_OPEN` 精确表现 | `internal/notify/notify_test.go` + `phase3_e2e_test.go` |
| **漏斗埋点与分析（WS2）** | `POST /api/analytics/events` 严格校验白名单、拒绝客户端伪造服务端保留事件名、支持批量 <=20、单条 `meta <= 2048B`、返回 `202` 且归入读限流桶；服务端在 `job_submit`/`job_done`/`register`/`order_paid` 自动写入权威事件；`GET /api/admin/funnel?days=7\|30` 严格管理员鉴权（401/403/200，`AUTH_ENABLED=1` 忽略 `ADMIN_DEV_OPEN`），返回准确 7 步人数/转化率、分模板统计、每日分桶与来源对比；过期数据可被 `PruneOlderThan` 清理 | `go test -race ./internal/analytics/... ./internal/jobs/...` |
| **原生微信小程序（WS3）** | `miniprogram/` 具备合法 `project.config.json`、`app.json`、5 大暗黑电竞页面与完整服务层；`npm run typecheck`（`tsc --noEmit`）零错误，`npm test`（`vitest`）覆盖全部纯 TS 服务逻辑全绿 | `cd miniprogram && npm run typecheck && npm test` |
| **Web Admin 漏斗与嵌入（WS4）** | `frontend/` 通过 `npm run typecheck`、`npm test`、`npm run build` 更新 `web/dist/`；Admin「转化漏斗」Tab 支持 7/30 天切换与完整展示；`go test -race ./web/...` 通过 | `cd frontend && npm run typecheck && npm test && npm run build` + `go test -race ./web/...` |
| **生产编排校验** | `docker-compose.prod.yml` 与 `.env.example` 完整补齐 Phase 3 环境变量，通过 Compose 语法校验 | `docker compose -f docker-compose.yml -f docker-compose.prod.yml config -q` |

---

## 2. 分 Workstream 详细技术设计

### 2.1 WS1：`internal/notify` — 微信订阅消息推送引擎与内容安全审核

#### 2.1.1 包结构与零循环依赖设计
`internal/notify` **仅依赖 Go 标准库**（不导入 `internal/jobs`、`internal/auth` 等业务包），通过精简消费者接口由 Wave 2 装配，避免任何循环依赖：
- `internal/notify/config.go`：配置结构体与 `ConfigFromEnv()`。
- `internal/notify/token.go`：微信小程序 `access_token` 管理器 `TokenManager`。
- `internal/notify/store.go`：`job_subscriptions` 表迁移与持久化操作。
- `internal/notify/sender.go`：`Sender` 接口、`SandboxSender`、`WeChatSender`、`NoopSender`。
- `internal/notify/dispatcher.go`：非阻塞异步推送调度器 `Dispatcher`（含消息字段格式化与优雅退出 `Wait()`）。
- `internal/notify/moderation.go`：`Moderator`（本地敏感词过滤器 + 微信 `wxa/msg_sec_check` v2 适配）。
- `internal/notify/handlers.go`：`POST /api/jobs/{id}/subscribe` HTTP 处理器。
- `internal/notify/notify_test.go`：完整单元测试与并发 `-race` 测试。

#### 2.1.2 SQLite Schema（位于 `data/jobs.db`）

```sql
CREATE TABLE IF NOT EXISTS job_subscriptions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    job_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    mp_openid TEXT NOT NULL,
    template_id TEXT NOT NULL,
    page_path TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending', -- 'pending' | 'sent' | 'failed'
    error TEXT NOT NULL DEFAULT '',
    sent_at INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_job_subs_unique
    ON job_subscriptions(job_id, user_id, template_id);
CREATE INDEX IF NOT EXISTS idx_job_subs_job_status
    ON job_subscriptions(job_id, status);
```

#### 2.1.3 核心 Go 类型与接口

```go
package notify

const (
    ProviderSandbox = "sandbox"
    ProviderWeChat  = "wechat"

    SubStatusPending = "pending"
    SubStatusSent    = "sent"
    SubStatusFailed  = "failed"

    DefaultSandboxTemplateID = "sandbox_tpl_job_done"
    CodeContentUnsafe        = "CONTENT_UNSAFE"
)

type Config struct {
    Provider             string        // WECHAT_NOTIFY_PROVIDER: "sandbox"(默认) | "wechat"
    MPAppID              string        // WECHAT_MP_APP_ID（复用 Phase 2 环境变量）
    MPAppSecret          string        // WECHAT_MP_APP_SECRET（复用 Phase 2 环境变量）
    SubscribeTemplateID  string        // WECHAT_SUBSCRIBE_TEMPLATE_ID（默认订阅模板 ID）
    MiniProgramState     string        // WECHAT_SUBSCRIBE_MP_STATE: "formal"(默认) | "trial" | "developer"
    SendTimeout          time.Duration // WECHAT_NOTIFY_TIMEOUT_MS（默认 10000ms）
    MaxConcurrency       int           // 最大并发推送协程数（默认 4）
    WeChatAPIBaseURL     string        // 默认 "https://api.weixin.qq.com"（测试可注入）

    // 内容安全配置
    ModerationEnabled    bool          // MODERATION_ENABLED（默认 true，本地敏感词过滤开关）
    ModerationExtraWords []string      // MODERATION_EXTRA_WORDS（逗号分隔动态补充词）
    WeChatMsgSecCheck    bool          // WECHAT_MSG_SEC_CHECK（默认 false）
    ModerationTimeout    time.Duration // MODERATION_TIMEOUT_MS（默认 2500ms）
    ModerationFailOpen   bool          // MODERATION_FAIL_OPEN（默认 true）
}

// TokenManager 并发安全管理微信小程序稳定 access_token。
type TokenManager struct { ... }
func NewTokenManager(appID, appSecret string, opts ...TokenOption) *TokenManager
func (m *TokenManager) Configured() bool
func (m *TokenManager) GetToken(ctx context.Context) (string, error)
func (m *TokenManager) Invalidate()

type JobSubscription struct {
    ID         int64     `json:"subscription_id"`
    JobID      string    `json:"job_id"`
    UserID     string    `json:"user_id"`
    MPOpenID   string    `json:"-"`
    TemplateID string    `json:"template_id"`
    PagePath   string    `json:"page_path,omitempty"`
    Status     string    `json:"status"`
    Error      string    `json:"error,omitempty"`
    SentAt     time.Time `json:"sent_at,omitempty"`
    CreatedAt  time.Time `json:"created_at"`
}

type JobTerminalEvent struct {
    JobID       string
    MatchID     int64
    Status      string // "done" | "failed"
    HeroCN      string
    KDA         string
    TemplateID  string
    ShareToken  string
    Reason      string
    CompletedAt time.Time
}

type ModerationResult struct {
    Allowed  bool   // true=放行，false=违规拦截
    Source   string // "" | "local" | "wechat"
    Message  string // 拦截时的中文提示文案
    Degraded bool   // 微信内容安全接口异常触发 fail-open 降级放行时为 true
}

// 消费者接口（Wave 2 由 cmd/server 注入 auth & jobs 适配器）
type CallerInfo struct {
    UserID        string
    Role          string // "user" | "admin"
    MPOpenID      string // 服务端 users.wechat_mp_openid
    Authenticated bool
}

type IdentityProvider interface {
    Caller(r *http.Request) CallerInfo
}

type JobSummary struct {
    JobID      string
    UserID     string
    Status     string
    ShareToken string
}

var ErrJobNotFound = errors.New("notify: job not found")

type JobLookup interface {
    GetJobSummary(jobID string) (*JobSummary, error)
}
```

#### 2.1.4 `TokenManager` 与 `WeChatSender` 细则
1. **并发安全与安全余量**：
   - 使用 `sync.Mutex` 保护缓存的 `accessToken` 与 `expiresAt`；
   - 缓存命中条件：`token != "" && now.Add(safetyMargin).Before(expiresAt)`（默认提前 `300s` 刷新；若微信返回 `expires_in <= 600`，提前量取 `expires_in / 2`）；
   - 调用 `GET {BaseURL}/cgi-bin/token?grant_type=client_credential&appid=...&secret=...`（限制响应体 `1 MiB`），非 `0` `errcode` 返回明确错误，**日志严禁打印 `appSecret` 与 `access_token` 明文**。
2. **订阅消息下发（`POST /cgi-bin/message/subscribe/send`）**：
   - 请求体：
     ```json
     {
       "touser": "<mp_openid>",
       "template_id": "<template_id>",
       "page": "pages/share/index?id=<job_id>&t=<share_token>",
       "miniprogram_state": "formal",
       "lang": "zh_CN",
       "data": {
         "thing1": { "value": "影魔 高光集锦" },
         "phrase2": { "value": "已生成" },
         "thing3": { "value": "KDA 18/2/9 · 点击观看" },
         "time4": { "value": "2026-12-19 21:30" }
       }
     }
     ```
   - 严格按微信字段长度上限安全截断（按 Unicode rune 截断：`thing*` <= 20 字符，`phrase*` <= 5 汉字，`time*` 使用 UTC+8 `2006-01-02 15:04`）；
   - 失败容错：当微信返回 `errcode == 40001 || errcode == 42001`（token 失效/过期）时，调用 `TokenManager.Invalidate()` 并立即自动重刷重试 1 次；其余错误（如 `43101` 用户拒收）标记该订阅记录为 `failed` 并写入截断后的 `error`（<= 256 字符），绝不重试风暴。
3. **非阻塞异步派发与优雅停机竞态防护（`Dispatcher.DispatchJobTerminal` / `Wait` / `Close`）**：
   - 调用点（均满足 **SQLite 事务已 Commit 且 `finishMu` 已 Unlock**）：
     1. `Server.handleResult`（S3 & local 模式 `StatusDone` 和 `StatusFailed`）；
     2. `Server.handleResultForm`（`StatusFailed`）；
     3. `Server.analyze`（`Store.SetError` 成功返回 `nil` 时）；
     4. `Reaper.RunOnce`（`finishMu.Unlock()` 后遍历 `rep.FailedJobIDs` 触发终态失败推送）。
   - **停机竞态防护（防 `wg.Add(1)` / `wg.Wait()` 并发 panic 与 `store.Close()` 后访库）**：
     - `Dispatcher` 内部以 `mu sync.Mutex` 保护 `closed bool` 状态位与 `wg.Add(1)`：
       - `DispatchJobTerminal(ev)` 先获取 `mu`，若 `closed == true` 立即解锁返回（no-op）；否则在持锁期间完成 `wg.Add(1)` 后解锁并启动后台 goroutine；
       - 后台 goroutine 获取有界并发信号量（`sem chan struct{}`，容量 `MaxConcurrency=4`），基于**独立后台上下文** `context.WithTimeout(context.Background(), cfg.SendTimeout)`（绝不耦合 HTTP `r.Context()`）执行 `store.ListPendingByJob(ev.JobID)`（读取完毕立即 `rows.Close()`），逐条发送并回写 `MarkSent` / `MarkFailed`，退出时释放信号量并 `wg.Done()`；
       - `Wait()`：等待当前所有在途推送协程排空，不置 `closed`（供测试中间态断言使用）；
       - `Close()`：幂等加锁置 `closed = true` 后解锁并执行 `wg.Wait()`，确保后续即使仍有未受 `bgWG` 跟踪的 `analyze` 协程调用 `DispatchJobTerminal` 也不会触发 `sync.WaitGroup` 竞态或访问已关闭的 SQLite 连接；
     - `cmd/server/main.go` 停机收尾阶段在 `defer store.Close()` 之前按序调用 `bgWG.Wait()`、`notifyDispatcher.Close()` 与 `alerter.Wait()`。

#### 2.1.5 `POST /api/jobs/{id}/subscribe` 契约与安全约束

| 维度 | 规格 |
| --- | --- |
| **路由** | `POST /api/jobs/{id}/subscribe` |
| **请求体** | 上限 `16 KiB`：`{"template_id":"可选","page_path":"可选","mock_openid":"仅 sandbox 模式可选"}` |
| **鉴权与隔离** | 1. 未登录返回 `401`（`code: "UNAUTHORIZED"`）；<br>2. 任务不存在返回 `404`（`code: "NOT_FOUND"`）；<br>3. 非任务归属者且非管理员返回 `403`（`code: "FORBIDDEN"`）；<br>4. 任务已终态（`done`/`failed`）返回 `409`（`code: "JOB_ALREADY_TERMINAL"`） |
| **`template_id` 解析与校验** | 解析顺序：`strings.TrimSpace(req.TemplateID)` → `cfg.SubscribeTemplateID` →（仅 `sandbox` 模式回落 `DefaultSandboxTemplateID`）→ 仍为空返回 `400`（`code: "MISSING_TEMPLATE_ID"`）；合法性校验：长度 `<= 128` 且不得包含空白或 ASCII 控制字符（`<= 0x20` 或 `0x7f`），非法返回 `400`（`code: "BAD_REQUEST"`） |
| **`mp_openid` 防伪造** | - **`wechat` 模式**：**强制且仅使用服务端 `CallerInfo.MPOpenID`**，完全忽略请求体中的任何 `openid`/`mock_openid` 字段；若 `MPOpenID == ""` 返回 `400`（`code: "MISSING_MP_OPENID"`）；<br>- **`sandbox` 模式**：优先使用服务端 `CallerInfo.MPOpenID`；为空时允许取 `req.MockOpenID`（长度 `<= 128`、无空白/控制字符）或默认生成 `"sandbox_openid_" + caller.UserID` |
| **`page_path` 校验** | 仅允许以 `pages/` 开头且长度 `<= 256`、不含 `..` / `://` / `\r` / `\n` / ASCII 控制字符（`< 0x20`）的小程序内路径（非法返回 `400 BAD_REQUEST`）；未传时自动生成 `pages/share/index?id={job_id}&t={share_token}`（`share_token` 为空时省略 `&t=`） |
| **幂等写入** | 唯一索引 `(job_id, user_id, template_id)`：重复订阅同一 pending 记录幂等更新 `page_path` 并返回 `200`，绝不覆盖已 `sent` 状态 |
| **成功响应** | `200 OK`: `{"ok":true,"subscription_id":12,"job_id":"...","template_id":"...","page_path":"...","status":"pending","provider":"sandbox"}` |

#### 2.1.6 内容安全审核引擎（`internal/notify/moderation.go`）
- **触发位置**：`POST /api/jobs` 在 `opts.Validate()` 通过之后、**获取 `createMu` 之前**对非空 `opts.CustomTag` 调用 `Moderator.CheckText(ctx, opts.CustomTag, mpOpenID)`。
- **两层检测流程**：
  1. **本地敏感词过滤器（始终低延迟执行）**：
     - 文本规范化函数 `normalizeForModeration(text string) string`：将全角 ASCII 转为半角、转为小写，并剔除所有空白字符、零宽字符（`\u200b`–`\u200f`, `\ufeff`）及常见干扰插符（`*`, `.`, `_`, `-`, `/`, `\`, `|`, `·`, `—`, `~`, `!`, `@`, `#`, `$`, `%`, `^`, `&`, `(`, `)`, `[`, `]`, `{`, `}`, `,`, `，`, `。`, `、`, `：`, `:`, `;`, `；`, `'`, `"`）；
     - 匹配内置基线违禁词表（涉黄/赌博博彩/诈骗代充黑产/违禁引流/违法违规词）与 `MODERATION_EXTRA_WORDS` 扩展词（启动时一并规范化并去重）；
     - 命中即返回 `ModerationResult{Allowed: false, Source: "local", Message: "自定义角标包含违规内容，请修改后重试"}`。
  2. **微信 `wxa/msg_sec_check` v2 适配（`WECHAT_MSG_SEC_CHECK=1` 时启用）**：
     - 若 `TokenManager == nil || !TokenManager.Configured()`：记录 `WARN`，按 `ModerationFailOpen`（默认 `true`）决定放行或拦截；
     - 在独立子 `context.WithTimeout(ctx, cfg.ModerationTimeout)`（默认 `2500ms`）内获取 `access_token` 并调用 `POST {BaseURL}/wxa/msg_sec_check?access_token=...`：
       - 当 `mpOpenID != ""` 时发送 v2 载荷：`{"content": text, "version": 2, "scene": 2, "openid": mpOpenID}`；
       - 当 `mpOpenID == ""`（如 Web 端用户）时发送兼容载荷：`{"content": text}`（v1，微信若返回 `errcode == 87014` 同样拦截）；
     - 拦截条件：`resp.ErrCode == 87014` 或 `resp.Result.Suggest == "risky"` 或 `resp.Result.Suggest == "review"`；
     - 遇到 `errcode == 40001 || 42001` 自动失效并重试 1 次；
     - 遇到网络错误/超时/其它上游故障：记录 `WARN` 日志，当 `ModerationFailOpen == true` 时放行并标记 `Degraded: true`，当 `ModerationFailOpen == false` 时拒绝（`Message: "内容安全服务暂不可用，请稍后重试"`）。
- **拒绝响应契约（`POST /api/jobs`）**：
  - HTTP `400 Bad Request`：
    ```json
    {
      "error": "自定义角标包含违规内容，请修改后重试",
      "code": "CONTENT_UNSAFE"
    }
    ```

---

### 2.2 WS2：`internal/analytics` — 轻量埋点摄取、服务端权威事件与管理后台漏斗 API

#### 2.2.1 包结构与零循环依赖设计
`internal/analytics` **仅依赖 Go 标准库**：
- `internal/analytics/config.go`：`Config` 与 `ConfigFromEnv()`（`ANALYTICS_RETENTION_DAYS=90`）。
- `internal/analytics/store.go`：`analytics_events` 建表、事件批量入库、权威事件入库、漏斗聚合查询、定期过期清理 `PruneOlderThan` / `StartPruner`。
- `internal/analytics/handlers.go`：`POST /api/analytics/events` 与 `GET /api/admin/funnel`。
- `internal/analytics/analytics_test.go`：全量单测与竞态测试。

#### 2.2.2 SQLite Schema（位于 `data/jobs.db`）

```sql
CREATE TABLE IF NOT EXISTS analytics_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    event_name TEXT NOT NULL,
    user_id TEXT NOT NULL DEFAULT '',
    session_key TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT 'web', -- 'web' | 'miniprogram' | 'share'
    template_id TEXT NOT NULL DEFAULT '',
    job_id TEXT NOT NULL DEFAULT '',
    meta_json TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_analytics_event_created
    ON analytics_events(event_name, created_at);
CREATE INDEX IF NOT EXISTS idx_analytics_tpl_created
    ON analytics_events(template_id, created_at);
CREATE INDEX IF NOT EXISTS idx_analytics_created
    ON analytics_events(created_at);
```

#### 2.2.3 核心 Go 类型与接口契约（Wave 1 ↔ Wave 2 冻结）

```go
package analytics

const (
    SourceWeb         = "web"
    SourceMiniprogram = "miniprogram"
    SourceShare       = "share"

    // 客户端允许上报的事件白名单
    EventPageView        = "page_view"
    EventRecentLookup    = "recent_lookup"
    EventTemplatePreview = "template_preview"
    EventSubscribePrompt = "subscribe_prompt"
    EventSubscribeAccept = "subscribe_accept"
    EventShareOpen       = "share_open"
    EventShareCTAClick   = "share_cta_click"
    EventSaveAlbum       = "save_album"

    // 服务端权威事件（仅 RecordServerEvent 可写入，客户端上报一律 400 INVALID_EVENT 拒绝）
    EventJobSubmit = "job_submit"
    EventJobDone   = "job_done"
    EventRegister  = "register"
    EventOrderPaid = "order_paid"

    MaxBatchSize         = 20
    MaxMetaBytes         = 2048
    DefaultRetentionDays = 90

    CodeInvalidEvent = "INVALID_EVENT"
    CodeMetaTooLarge = "META_TOO_LARGE"
)

type Config struct {
    RetentionDays int           // ANALYTICS_RETENTION_DAYS（默认 90，0 表示不自动清理）
    PruneInterval time.Duration // 后台清理周期（默认 6h）
    NowFunc       func() time.Time
}

// 消费者接口（Wave 2 由 cmd/server 注入 auth 上下文适配器）
type CallerInfo struct {
    UserID        string
    Role          string // "user" | "admin"
    GuestID       string // 未登录访客 dm_guest ID（无 "guest:" 前缀）
    Authenticated bool
}

type IdentityProvider interface {
    Caller(r *http.Request) CallerInfo
}

// Event 为入库与服务端权威埋点结构体（RecordServerEvent 直接消费）。
type Event struct {
    EventName  string
    UserID     string         // 严格仅存注册用户 ID（u_...）；访客任务请写入 SessionKey 并置空 UserID
    SessionKey string         // 匿名会话键或 "guest:<gid>"
    Source     string         // "web" | "miniprogram" | "share"（空时默认 "web"）
    TemplateID string
    JobID      string
    Meta       map[string]any // 若 MetaJSON 为空且 Meta 非空，入库前自动序列化（<= 2048B）
    MetaJSON   string         // 已序列化的 JSON 对象字符串（优先于 Meta）
    CreatedAt  time.Time      // 零值时自动取当前 UTC 时间
}

type FunnelStep struct {
    Key                 string  `json:"key"`
    Label               string  `json:"label"`
    Count               int     `json:"count"`
    DistinctActors      int     `json:"distinct_actors"`
    StepConversionRate  float64 `json:"step_conversion_rate"`
    TotalConversionRate float64 `json:"total_conversion_rate"`
}

type TemplatePerfItem struct {
    TemplateID string `json:"template_id"`
    Submits    int    `json:"submits"`
    Done       int    `json:"done"`
    ShareOpens int    `json:"share_opens"`
    PaidOrders int    `json:"paid_orders"`
}

type DailyBucket struct {
    Day          string `json:"day"` // "YYYY-MM-DD" (UTC+8)
    PageViews    int    `json:"page_views"`
    RecentLookup int    `json:"recent_lookups"`
    JobSubmits   int    `json:"job_submits"`
    JobDone      int    `json:"job_done"`
    ShareOpens   int    `json:"share_opens"`
    Registers    int    `json:"registers"`
    PaidOrders   int    `json:"paid_orders"`
}

type SourceBreakdownItem struct {
    Source         string `json:"source"` // "web" | "miniprogram" | "share"
    Events         int    `json:"events"`
    DistinctActors int    `json:"distinct_actors"`
    JobSubmits     int    `json:"job_submits"`
    ShareOpens     int    `json:"share_opens"`
    PaidOrders     int    `json:"paid_orders"`
}

type FunnelReport struct {
    Days        int                   `json:"days"`
    FromDay     string                `json:"from_day"`
    ToDay       string                `json:"to_day"`
    GeneratedAt time.Time             `json:"generated_at"`
    Steps       []FunnelStep          `json:"steps"`
    Templates   []TemplatePerfItem    `json:"templates"`
    Daily       []DailyBucket         `json:"daily"`
    Sources     []SourceBreakdownItem `json:"sources"`
}
```

#### 2.2.4 事件分类白名单与服务端权威发射点

| 事件名 (`event_name`) | 写入权限 | 触发时机与关键字段 |
| --- | --- | --- |
| `page_view` | 客户端可报 | 进入工作台/主页；`source`: `web`\|`miniprogram` |
| `recent_lookup` | 客户端可报 | 查询玩家近期 20 场战绩；`meta`: `{"match_count":N}` |
| `template_preview` | 客户端可报 | 预览模板样片；`template_id` |
| `subscribe_prompt` | 客户端可报 | 小程序唤起订阅消息弹窗；`job_id` |
| `subscribe_accept` | 客户端可报 | 用户授权同意订阅消息；`job_id` |
| `share_open` | 客户端可报 | 打开分享页或微信群卡片；`source: "share"`, `job_id`, `template_id` |
| `share_cta_click` | 客户端可报 | 分享页点击“生成同款高光”裂变 CTA；`source: "share"`, `job_id`, `template_id` |
| `save_album` | 客户端可报 | 小程序保存视频至相册 / Web 点击下载保存；`job_id`, `template_id` |
| **`job_submit`** | **仅服务端权威写入** | `POST /api/jobs` 新建非复用任务成功落库后写入（若 `job.UserID` 以 `"guest:"` 开头则写入 `SessionKey` 并将 `UserID` 置空，确保 `user_id` 严格只存注册用户 ID；`source` 由 `X-DM-Source` 头或默认 `web` 识别） |
| **`job_done`** | **仅服务端权威写入** | `FinishWithMedia(..., StatusDone, ...)` 事务提交并释放 `finishMu` 后写入（同上规则区分注册用户与 `"guest:"` 访客；`source` 沿用对应 `job_submit` 来源或默认 `web`） |
| **`register`** | **仅服务端权威写入** | `auth` 新用户首次建号（`created == true`）后通过 `OnUserRegistered` 写入（`miniprogram` → `source: "miniprogram"`，其余 → `source: "web"`） |
| **`order_paid`** | **仅服务端权威写入** | `payment.Service.CompleteOrderTx` 首次由 `pending -> paid` 提交后通过 `OnOrderPaid` 写入（`user_id`, `meta: {"order_no","sku","amount_fen","channel"}`；`source` 由 `channel=="jsapi"` 归为 `miniprogram` 否则 `web`；`template_id` 自动归因该用户最近一次 `job_submit` 的 `template_id`） |

> **安全防刷与去重边界规则**：
> 1. `POST /api/analytics/events` 请求体 JSON **不定义也不接收 `user_id` 字段**；`user_id` 恒由服务端鉴权上下文派生（已登录强制取 `caller.UserID`，未登录强制为 `""`），彻底杜绝客户端伪造他人身份；
> 2. 严格拒绝任何不在客户端白名单中的事件名（含试图伪造 `job_submit`/`job_done`/`register`/`order_paid` 的请求），返回 `400 Bad Request`（`code: "INVALID_EVENT"`）；
> 3. `session_key` 缺省兜底：客户端未传有效 `session_key` 时，若 `caller.GuestID != ""` 自动补全为 `"guest:" + caller.GuestID`，否则存 `""`；
> 4. `QueryFunnel` 的 `distinct_actors` 严格采用以下 SQL 去重公式，避免多个空 `session_key` 匿名事件被错误折叠成同 1 个 `""` actor：
>    `CASE WHEN user_id != '' THEN 'u:' || user_id WHEN session_key != '' THEN 's:' || session_key ELSE 'ev:' || CAST(id AS TEXT) END`。

#### 2.2.5 埋点摄取与漏斗查询 REST 契约

1. **`POST /api/analytics/events`**（公开/已登录均可用，限流归类至 `tierRead` 避免挤占写桶）：
   - 请求体（支持批量或单对象，批量上限 `20` 条，总请求体上限 `64 KiB`）：
     ```json
     {
       "events": [
         {
           "event_name": "share_open",
           "session_key": "sess_abc123",
           "source": "share",
           "template_id": "douyin-headline-9x16",
           "job_id": "7f9a1b2c3d4e5f60",
           "meta": { "has_ref": true }
         }
       ]
     }
     ```
     （同时兼容直接提交单事件对象 `{"event_name":"page_view",...}`）
   - 校验规则：
     - `len(events) == 0 || len(events) > 20` → `400`；
     - `event_name` 不在客户端白名单 → `400`（`code: "INVALID_EVENT"`）；
     - `source` 为空时默认 `"web"`，非 `web|miniprogram|share` → `400`；
     - `meta` 序列化 JSON 字节数 `> 2048` → `400`（`code: "META_TOO_LARGE"`）；
     - `session_key` / `template_id` / `job_id` 超 64 字符 → `400`。
   - 响应：`202 Accepted`：`{"ok": true, "accepted": 1}`。

2. **`GET /api/admin/funnel?days=7`**（严格管理员鉴权，复用 `authEnabled` + `adminDevOpen` 护栏）：
   - 查询参数：`days` 默认 `7`；若传入整数则夹紧（clamp）至 `[1, 90]`（非法非数字回落 `7`）；
   - 响应 `200 OK`（冻结结构 `FunnelReport`）：
     ```json
     {
       "days": 7,
       "from_day": "2026-12-13",
       "to_day": "2026-12-19",
       "generated_at": "2026-12-19T14:00:00Z",
       "steps": [
         { "key": "page_view",     "label": "访问曝光", "count": 420, "distinct_actors": 180, "step_conversion_rate": 1.0,    "total_conversion_rate": 1.0 },
         { "key": "recent_lookup", "label": "查询战绩", "count": 210, "distinct_actors": 110, "step_conversion_rate": 0.6111, "total_conversion_rate": 0.6111 },
         { "key": "job_submit",    "label": "提交渲染", "count": 135, "distinct_actors": 72,  "step_conversion_rate": 0.6545, "total_conversion_rate": 0.4 },
         { "key": "job_done",      "label": "成片交付", "count": 128, "distinct_actors": 70,  "step_conversion_rate": 0.9722, "total_conversion_rate": 0.3889 },
         { "key": "share_open",    "label": "分享打开", "count": 96,  "distinct_actors": 64,  "step_conversion_rate": 0.9143, "total_conversion_rate": 0.3556 },
         { "key": "register",      "label": "账号注册", "count": 32,  "distinct_actors": 32,  "step_conversion_rate": 0.5,    "total_conversion_rate": 0.1778 },
         { "key": "order_paid",    "label": "订单成交", "count": 9,   "distinct_actors": 7,   "step_conversion_rate": 0.2188, "total_conversion_rate": 0.0389 }
       ],
       "templates": [
         { "template_id": "douyin-headline-9x16", "submits": 62, "done": 60, "share_opens": 48, "paid_orders": 5 },
         { "template_id": "esports-clean-16x9",   "submits": 45, "done": 43, "share_opens": 30, "paid_orders": 3 }
       ],
       "daily": [
         { "day": "2026-12-13", "page_views": 55, "recent_lookups": 28, "job_submits": 18, "job_done": 17, "share_opens": 12, "registers": 4, "paid_orders": 1 }
       ],
       "sources": [
         { "source": "web",         "events": 310, "distinct_actors": 95, "job_submits": 70, "share_opens": 14, "paid_orders": 4 },
         { "source": "miniprogram", "events": 280, "distinct_actors": 80, "job_submits": 65, "share_opens": 18, "paid_orders": 5 },
         { "source": "share",       "events": 110, "distinct_actors": 64, "job_submits": 0,  "share_opens": 64, "paid_orders": 0 }
       ]
     }
     ```
   - **转化率计算边界**：若上一步或首步 `distinct_actors == 0`，转化率安全返回 `0`（绝不出现 `NaN`/`Inf`）；比例保留 4 位小数（`math.Round(v*10000)/10000`）。

---

### 2.3 WS3：`miniprogram/` — 原生微信小程序（TypeScript + WXML + WXSS）

#### 2.3.1 目录与工程配置
```text
miniprogram/
├── project.config.json            # 微信开发者工具直接导入配置（useCompilerPlugins: ["typescript"]）
├── package.json                   # scripts: typecheck (tsc --noEmit), test (vitest run)
├── tsconfig.json                  # strict: true, target: ES2020, moduleResolution: bundler/node
├── vitest.config.ts               # Node 环境纯 TS 单元测试
├── README.md                      # 微信开发者工具导入、合法域名、订阅模板 ID 与真机联调说明
├── miniprogram/
│   ├── app.ts                     # 全局 App（启动解析 ?ref=、初始化会话与埋点）
│   ├── app.json                   # 5 页面路由 + 暗黑电竞 tabBar (studio/jobs/billing)
│   ├── app.wxss                   # 暗黑电竞全局样式（对齐 tokens.css 色板）
│   ├── types/
│   │   ├── wx.d.ts                # 轻量强类型微信小程序全局 API 声明
│   │   └── api.ts                 # 与后端 100% 一致的冻结 TS 接口契约
│   ├── services/
│   │   ├── config.ts              # 默认 API BaseURL、默认订阅模板 ID、存储键常量
│   │   ├── wx_adapter.ts          # 可注入/可 Mock 的 wx API 统一适配器
│   │   ├── request.ts             # 封装 wx.request：Bearer Token、X-DM-Source: miniprogram、ApiError、401 清理
│   │   ├── auth.ts                # 静默微信登录 ensureLogin（带 ref）、getAuthMe、updateSteam32、bindReferral、沙箱 devLogin 回退
│   │   ├── api.ts                 # 全量业务 REST 封装（模板/战绩/估算/建单/订阅/成片库/计费/订单）
│   │   ├── media.ts               # 绝对媒体 URL 解析（仅相对路径附 ?share_token=）、saveVideoToAlbum（含 scope.writePhotosAlbum 拒绝后 openSetting 引导恢复）
│   │   ├── payment.ts             # 统一下单与拉起支付（wechat_v3 -> channel:"jsapi" + wx.requestPayment；sandbox -> sandboxPay 兜底；轮询确认 paid）
│   │   ├── analytics.ts           # 埋点队列与上报（POST /api/analytics/events，静默容错）
│   │   └── format.ts              # 英雄名/KDA/时间/战绩高亮判定（高杀>=10、胜局、有效回放）/状态文案/分转元
│   └── pages/
│       ├── studio/index.{ts,wxml,wxss,json}   # Tab 1：高光工作台
│       ├── jobs/index.{ts,wxml,wxss,json}     # Tab 2：我的成片库
│       ├── billing/index.{ts,wxml,wxss,json}  # Tab 3：积分与月卡中心
│       ├── share/index.{ts,wxml,wxss,json}    # 群卡片直达播放页
│       └── guide/index.{ts,wxml,wxss,json}    # Dota 2 公开比赛数据 & Steam32 3步引导页
└── tests/
    ├── request.test.ts
    ├── auth.test.ts
    ├── api.test.ts
    ├── media.test.ts
    ├── payment.test.ts
    ├── analytics.test.ts
    └── format.test.ts
```

#### 2.3.2 关键服务层交互与异常兜底协议
1. **认证与会话（`services/auth.ts`）**：
   - `ensureLogin(adapter, pendingRefCode)`：先查本地缓存 `dm_mp_token` 调 `GET /api/auth/me`；若未登录且 `features.wechat_mp_enabled` 为真，调用 `wx.login()` 获取 `code` 提交 `POST /api/auth/wechat/miniprogram`（自动携带本地暂存的 `pendingRefCode` 并在成功登录后清空）；若仅开启了 `features.dev_login_enabled`（本地沙箱联调），提供一键测试登录入口，并持久化返回 `token`；
   - 所有业务请求头自动携带 `Authorization: Bearer <token>` 与 `X-DM-Source: miniprogram`。
2. **提交任务 + 订阅消息授权（`pages/studio/index.ts`）**：
   - 用户点击「生成高光视频」→ 调用 `createJob(...)`：
     - 命中 `400 CONTENT_UNSAFE` → 弹窗提示修改自定义角标；
     - 命中 `402 INSUFFICIENT_CREDITS` / `GUEST_QUOTA_EXCEEDED` → 弹窗引导跳转 `pages/billing/index`；
   - 建单成功且非 `reused` 且任务未完成 → 读取 `me.features.subscribe_template_id || config.subscribeTemplateId` → 上报 `subscribe_prompt` → 调用 `wx.requestSubscribeMessage({ tmplIds: [tplId] })` → 若返回 `res[tplId] === 'accept'`，上报 `subscribe_accept` 并调用 `POST /api/jobs/{id}/subscribe`（传入 `template_id` 与 `page_path: "pages/share/index?id=...&t=..."`）→ 提示「成片生成后将通过微信服务通知提醒您」并可一键前往成片库。
3. **保存视频到系统相册权限闭环（`services/media.ts`）**：
   - 构造绝对下载 URL（对齐 [`frontend/src/utils/format.ts`](../../frontend/src/utils/format.ts) 的 `appendShareTokenToMediaURL` 语义）：
     - 若原 URL 为外链 `http://` 或 `https://`（CDN 直链），**原样返回绝不改写**；
     - 若原 URL 为相对路径（如 `/api/jobs/{id}/video`）：仅当 URL 尚不包含 `share_token=` 且不包含 `t=` 时，才按是否存在 `?` 选择 `?` 或 `&` 追加 `share_token=<encoded>`（防止与后端 `decorateJobMediaURLs` 已注入的 `?share_token=` 重复拼接），再与 `apiBaseUrl` 拼装为完整 URL；若走控制面鉴权则附带 `Authorization` 头；
   - 调用 `wx.downloadFile` 下载至本地临时文件 → 调用 `wx.saveVideoToPhotosAlbum({ filePath })`；
   - 若因权限拒绝报错（`errMsg` 含 `auth deny` / `authorize` / `denied`）：弹出 `wx.showModal` 引导「请开启相册保存权限」→ 用户确认后调用 `wx.openSetting` → 若 `authSetting['scope.writePhotosAlbum'] === true` 自动重试保存，避免用户被永久卡死！
4. **群卡片分享与邀请裂变（`pages/share/index.ts`）**：
   - `onLoad(query)` 解析 `id`、`t`（或 `share_token`）、`ref`：
     - 若存在 `ref`，写入本地存储 `dm_pending_ref`（用户首次登录时自动绑定邀请关系）；
     - 上报 `share_open`（`source: "share"`, `job_id: id`, `template_id`）；
   - `onShareAppMessage()`：返回包含动态标题（如 `【暴走】影魔 18/2/9 · Dota 2 高光时刻`）、封面 `imageUrl`（绝对 `poster_url`）及路径 `/pages/share/index?id=${id}&t=${t}&ref=${myRefCode || ref}` 的群卡片配置；
   - 点击「我也要生成同款高光」→ 上报 `share_cta_click`（`source: "share"`）→ 跳转 `pages/studio/index`（并通过全局状态/存储传递 `ref`）。
5. **JSAPI 与沙箱双通道支付（`services/payment.ts`）**：
   - 当 `payment_provider === 'wechat_v3'`：调用 `POST /api/billing/orders`（`channel: 'jsapi'`）→ 校验返回 `prepay_params` 完整 → 调用 `wx.requestPayment(prepay_params)` → 支付完成后调用 `GET /api/billing/orders/{order_no}?sync=1` 轮询确认 `status === 'paid'`；
   - 当 `payment_provider === 'sandbox'`：调用 `POST /api/billing/orders`（`channel: 'sandbox'`）→ 弹窗确认模拟支付 → 调用 `POST /api/billing/sandbox/pay/{order_no}` 即时入账。

---

### 2.4 WS4：React Web 管理后台漏斗面板与客户端轻量埋点

#### 2.4.1 前端新增/变更范围
1. **`frontend/src/types/api.ts`**：
   - `APIErrorPayload.code` 补充 `'CONTENT_UNSAFE'`；
   - `AuthFeatures` 补充可选 `notify_provider?: string` 与 `subscribe_template_id?: string`；
   - 新增 `AnalyticsEventInput`、`FunnelStep`、`TemplatePerfItem`、`DailyBucket`、`SourceBreakdownItem`、`FunnelReport`。
2. **`frontend/src/api/analytics.ts`**（新增）：
   - `getSessionKey(): string`（读取/生成持久化 `dm_session_key`）；
   - `trackEvent(event: AnalyticsEventInput): void`（非阻塞异步上报 `POST /api/analytics/events`，静默忽略网络错误，绝不干扰页面交互）；
   - 接入点：
     - `frontend/src/pages/Studio.tsx`：挂载上报 `page_view`（`source: 'web'`）；查战绩成功上报 `recent_lookup`；提交任务捕获 `CONTENT_UNSAFE` 显示清晰角标违规提示；
     - `frontend/src/pages/Share.tsx`：加载到任务详情上报 `share_open`（`source: 'share'`, `job_id`, `template_id`）；点击「一键做同款高光视频」上报 `share_cta_click`；点击「下载保存视频」上报 `save_album`。
3. **`frontend/src/api/admin.ts` & `frontend/src/pages/Admin.tsx`**：
   - `getAdminFunnel(days?: number): Promise<FunnelReport>`；
   - `Admin.tsx` 新增 `tab: 'funnel'`（「转化漏斗」Tab）：
     - 顶部提供「近 7 天」「近 30 天」切换按钮；
     - **核心 7 步转化漏斗**：暗黑电竞水平进度条展示每步 `distinct_actors`、`count`、步进转化率与累计转化率；
     - **渠道来源分布**：`web` / `miniprogram` / `share` 对比表；
     - **模板转化表现排行**：按提交量排序展示模板 ID、提交数、出片数、出片率、分享打开数、归因成交订单数；
     - **每日趋势明细**：展示每日访问、查战绩、提交、成片、分享、注册、成交；
   - 兼容性保证：Admin 首页初始默认 Tab 仍为 `jobs`，且 `getAdminFunnel` 在切换到 `funnel` Tab 时加载（或独立容错不阻断原有 KPI/任务/订单/用户展示），确保既有 `Admin.test.tsx` 零破坏。
4. **`web/dist/` 重建**：运行 `npm run build` 更新嵌入静态资源并通过 `go test -race ./web/...` 校验。

---

## 3. 冻结契约总表（Go 接口、JSON 字段、错误码与环境变量）

### 3.1 新增/扩展 REST 端点与错误码

| 端点 | 方法 | 鉴权 | 限流桶 | 关键状态码与错误 `code` |
| --- | --- | --- | --- | --- |
| `/api/jobs` | `POST` | 同 Phase 2 | `tierWrite` | 新增 `400` `CONTENT_UNSAFE`（`custom_tag` 审核未通过） |
| `/api/jobs/{id}/subscribe` | `POST` | 必登录 + 本人/管理员 | `tierWrite` | `200` / `400`（`MISSING_MP_OPENID` / `MISSING_TEMPLATE_ID` / `BAD_REQUEST`）/ `401` `UNAUTHORIZED` / `403` `FORBIDDEN` / `404` `NOT_FOUND` / `409` `JOB_ALREADY_TERMINAL` |
| `/api/analytics/events` | `POST` | 公开或已登录 | `tierRead` | `202 Accepted` / `400`（`INVALID_EVENT` / `META_TOO_LARGE` / `BAD_REQUEST`） |
| `/api/admin/funnel` | `GET` | 管理员（`AUTH_ENABLED=0 && ADMIN_DEV_OPEN=1` 可调试） | `tierRead` | `200` / `401` `UNAUTHORIZED` / `403` `FORBIDDEN` |
| `/api/auth/me` | `GET` | 公开 | `tierRead` | `features` 向后兼容新增可选字段 `notify_provider`、`subscribe_template_id` |

### 3.2 Wave 1 ↔ Wave 2 冻结 Go 导出接口契约

1. **`internal/notify` 导出契约**：
   - `ConfigFromEnv() Config`
   - `NewStore(db *sql.DB) (*Store, error)`（内含 `Migrate()`）
   - `NewTokenManager(appID, appSecret string, opts ...TokenOption) *TokenManager`
   - `NewSender(cfg Config, tm *TokenManager, logger *slog.Logger) Sender`（根据 `cfg.Provider` 返回 `*SandboxSender`、`*WeChatSender` 或 `*NoopSender`；`wechat` 缺凭证时打 WARN 降级 `*NoopSender` 不报错）
   - `NewDispatcher(store *Store, sender Sender, cfg Config, logger *slog.Logger) *Dispatcher`
     - `(*Dispatcher).DispatchJobTerminal(ev JobTerminalEvent)`（`mu` 保护 `closed` 与 `wg.Add(1)`，非阻塞异步派发；关闭后 no-op）
     - `(*Dispatcher).Wait()`（等待当前在途推送排空，不关闭）
     - `(*Dispatcher).Close()`（幂等置 `closed = true` 并排空全部在途推送，供 `cmd/server/main.go` 在 `store.Close()` 前优雅退出调用）
     - `(*Dispatcher).Provider() string`
     - `(*Dispatcher).DefaultTemplateID() string`
   - `NewModerator(cfg Config, tm *TokenManager, logger *slog.Logger) *Moderator`
     - `(*Moderator).CheckText(ctx context.Context, text, mpOpenID string) ModerationResult`
   - `NewHandlers(store *Store, jobs JobLookup, idProvider IdentityProvider, cfg Config) *Handlers`
     - `(*Handlers).Register(mux *http.ServeMux)`（注册 `POST /api/jobs/{id}/subscribe`）
2. **`internal/analytics` 导出契约**：
   - `ConfigFromEnv() Config`
   - `NewStore(db *sql.DB, cfg Config) (*Store, error)`（内含 `Migrate()`）
   - `(*Store).RecordServerEvent(ev Event) error`（供服务端权威写入 `job_submit`/`job_done`/`register`/`order_paid`）
   - `(*Store).LastSubmitTemplateForUser(userID string) (string, error)`（供 `order_paid` 轻量模板归因）
   - `(*Store).JobSubmitSource(jobID string) (string, error)`（供 `job_done` 继承 `job_submit` 来源）
   - `(*Store).QueryFunnel(days int, now time.Time) (*FunnelReport, error)`
   - `(*Store).PruneOlderThan(cutoff time.Time) (int64, error)`
   - `(*Store).StartPruner(ctx context.Context, logger *slog.Logger)`
   - `NewHandlers(store *Store, idProvider IdentityProvider, authEnabled, adminDevOpen bool) *Handlers`
     - `(*Handlers).Register(mux *http.ServeMux)`（注册 `POST /api/analytics/events` 与 `GET /api/admin/funnel`）
3. **Wave 2 既有包最小扩展点**：
   - `internal/auth/handlers.go`：`HandlerDeps` 新增可选字段 `NotifyProvider string`、`SubscribeTemplateID string`、`OnUserRegistered func(ctx context.Context, userID, clientType string)`；`authFeaturesResp` 新增 `NotifyProvider string `json:"notify_provider,omitempty"`` 与 `SubscribeTemplateID string `json:"subscribe_template_id,omitempty"``。
   - `internal/payment/service.go`：`Service` 新增 `SetOnOrderPaid(fn func(order *Order))`，仅在 `CompleteOrderTx` 首次由 `pending -> paid` 且 `tx.Commit()` 成功后触发。
   - `internal/jobs/reaper.go`：`Reaper` 新增 `SetOnJobFailed(fn func(jobID string))`，严格在 `finishMu.Unlock()` **之后**对 `rep.FailedJobIDs` 逐个触发。
   - `internal/jobs/middleware.go`：`classifyRateLimitTier` 将 `POST /api/analytics/events` 归入 `tierRead`。
   - `internal/jobs/api.go`：`Server` 新增可选字段 `Moderator *notify.Moderator`、`NotifyHandlers *notify.Handlers`、`NotifyDispatcher *notify.Dispatcher`、`AnalyticsStore *analytics.Store`、`AnalyticsHandlers *analytics.Handlers`；在 `handleCreateJob` 加锁前执行 `custom_tag` 内容安全审核，建单成功后发射 `job_submit`；在 `handleResult`/`handleResultForm`/`analyze` 解锁后统一调用 `emitJobTerminal` 触发订阅推送与 `job_done` 埋点。

### 3.3 新增环境变量汇总（全部含安全默认值）

| 类别 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| **订阅推送** | `WECHAT_NOTIFY_PROVIDER` | `sandbox` | `sandbox`（模拟推送记录）\| `wechat`（真实微信小程序订阅消息，缺 MP 凭证自动降级 no-op 并打 WARN） |
| | `WECHAT_SUBSCRIBE_TEMPLATE_ID` | 空（`sandbox` 回落 `sandbox_tpl_job_done`） | 微信公众平台申请的“视频生成完成通知”订阅模板 ID |
| | `WECHAT_SUBSCRIBE_MP_STATE` | `formal` | 跳转小程序版本：`formal`（正式）\| `trial`（体验）\| `developer`（开发） |
| | `WECHAT_NOTIFY_TIMEOUT_MS` | `10000` | 单次订阅消息推送 HTTP 超时（毫秒） |
| **内容安全** | `MODERATION_ENABLED` | `1` | 本地敏感词过滤总开关（`1`=开启，`0`=关闭） |
| | `MODERATION_EXTRA_WORDS` | 空 | 逗号分隔的额外自定义敏感词列表 |
| | `WECHAT_MSG_SEC_CHECK` | `0` | 是否启用微信 `wxa/msg_sec_check` v2 内容安全 API（需配置 `WECHAT_MP_APP_ID/SECRET`） |
| | `MODERATION_TIMEOUT_MS` | `2500` | 微信内容安全接口超时（毫秒） |
| | `MODERATION_FAIL_OPEN` | `1` | 微信内容安全接口网络异常/超时时是否放行（`1`=放行不阻断主链路，`0`=严格拦截） |
| **漏斗埋点** | `ANALYTICS_RETENTION_DAYS` | `90` | `analytics_events` 保留天数（后台定时清理，`0` 表示不自动清理） |

*(注：`WECHAT_MP_APP_ID` 与 `WECHAT_MP_APP_SECRET` 直接复用 Phase 2 既有环境变量，不重复定义。)*

---

## 4. 并行开发文件归属与集成顺序（零冲突矩阵）

Phase 3 按 **Wave 1（3 条严格文件隔离的并行轨道）→ Wave 2（1 条控制面总装与端到端联调轨道）** 推进：

| 阶段 & 轨道 | 角色名 | 归属 Workstream | 独占新增/修改文件（其他轨道严禁触碰） | 独立验收命令 |
| --- | --- | --- | --- | --- |
| **Wave 1 · Track A** | `notify-analytics-dev` | WS1 `internal/notify` + WS2 `internal/analytics` | `internal/notify/config.go`<br>`internal/notify/token.go`<br>`internal/notify/store.go`<br>`internal/notify/sender.go`<br>`internal/notify/dispatcher.go`<br>`internal/notify/moderation.go`<br>`internal/notify/handlers.go`<br>`internal/notify/notify_test.go`<br>`internal/analytics/config.go`<br>`internal/analytics/store.go`<br>`internal/analytics/handlers.go`<br>`internal/analytics/analytics_test.go` | `go test -race ./internal/notify/... ./internal/analytics/...` |
| **Wave 1 · Track B** | `miniprogram-dev` | WS3 `miniprogram/` 原生微信小程序 | `miniprogram/**`（含 `project.config.json`, `package.json`, `tsconfig.json`, `vitest.config.ts`, `README.md`, `miniprogram/**`, `tests/**`） | `cd miniprogram && npm run typecheck && npm test` |
| **Wave 1 · Track C** | `web-funnel-dev` | WS4 React Web Admin 漏斗面板与客户端埋点 | `frontend/src/types/api.ts`<br>`frontend/src/api/admin.ts`<br>`frontend/src/api/analytics.ts`<br>`frontend/src/pages/Admin.tsx`<br>`frontend/src/pages/Studio.tsx`<br>`frontend/src/pages/Share.tsx`<br>`frontend/src/styles/tokens.css`<br>`frontend/src/test/Admin.test.tsx`<br>`frontend/src/test/Analytics.test.tsx`<br>`web/dist/**` | `cd frontend && npm run typecheck && npm test && npm run build && cd .. && go test -race ./web/...` |
| **Wave 2 · Track D** | `phase3-integrator` | 控制面总装、审核/订阅/埋点接线、Reaper 终态回调、限流分级、配置模板与 Phase 3 E2E | `internal/auth/handlers.go`<br>`internal/payment/service.go`<br>`internal/jobs/middleware.go`<br>`internal/jobs/middleware_test.go`<br>`internal/jobs/reaper.go`<br>`internal/jobs/reaper_test.go`<br>`internal/jobs/api.go`<br>`internal/jobs/phase3_e2e_test.go`<br>`cmd/server/main.go`<br>`docker-compose.prod.yml`<br>`.env.example` | `go vet ./... && go test -race ./...` + `docker compose -f docker-compose.yml -f docker-compose.prod.yml config -q` |

> **零碰撞检查**：Wave 1 三条轨道的文件集合完全不相交（`internal/notify/*` + `internal/analytics/*` vs `miniprogram/**` vs `frontend/src/*` + `web/dist/**`），且 `go.mod` / `go.sum` 全程只读。

---

## 5. 验证与测试矩阵

### 5.1 Go 控制面测试矩阵（`go vet ./... && go test -race ./...`）
1. **`internal/notify/notify_test.go`**：
   - `TokenManager`：首次拉取、缓存命中不重复请求、安全余量到期自动续期、`Invalidate()` 立即重刷、并发 16 协程 `-race` 安全；
   - `Store`：`job_subscriptions` 幂等 Upsert、已 `sent` 记录不被覆盖回 `pending`、按 `job_id` 查询 pending 与标记 `sent`/`failed`；
   - `Sender` & `Dispatcher`：`SandboxSender` 记录校验、`WeChatSender` mock 成功下发 + `40001` 自动刷 token 重试成功 + `43101` 标记失败、`NoopSender` 缺失凭证降级；`Dispatcher.DispatchJobTerminal` 异步非阻塞 + `Wait()` 排空；
   - `Handlers`：`POST /api/jobs/{id}/subscribe` 401/403/404/409 全覆盖；验证 `wechat` 模式下客户端伪造 `mock_openid` 被彻底忽略（缺服务端 `MPOpenID` 返回 400）；验证 `page_path` 拦截路径穿越与外链协议；
   - `Moderator`：本地过滤命中大小写变体、空格/星号/全角插符绕过与 `MODERATION_EXTRA_WORDS`；正常中文电竞标签放行；`WECHAT_MSG_SEC_CHECK=1` mock 返回 `risky`/`87014` 拦截、`pass` 放行、超时在 `fail_open=true` 放行与 `fail_open=false` 拦截。
2. **`internal/analytics/analytics_test.go`**：
   - `POST /api/analytics/events`：单条与批量（<=20）返回 `202`；批量 21 条拒绝 `400`；非法事件名拒绝 `400`；伪造服务端事件（`job_submit`/`order_paid` 等）拒绝 `400`；`meta > 2048B` 拒绝 `400`；已登录请求强制覆盖 `user_id`；
   - `QueryFunnel`：7 步完整漏斗事件数、独立去重 `distinct_actors`（区分登录用户与匿名 `session_key`）、步进/累计转化率（含 0 分母防 `NaN`）、分模板 `submits`/`done`/`share_opens`/`paid_orders` 统计、UTC+8 每日分桶、`web`/`miniprogram`/`share` 来源分布、`days` 边界夹紧（`1..90`）；
   - `PruneOlderThan`：精准清理超过保留天数的历史记录而不影响窗口内数据；
   - `GET /api/admin/funnel`：未登录 401、普通用户 403、管理员 200、`AUTH_ENABLED=1` 忽略 `ADMIN_DEV_OPEN=1`。
3. **`internal/jobs/phase3_e2e_test.go` & `middleware_test.go` & `reaper_test.go`**：
   - 端到端订阅推送闭环：创建任务 → `POST /api/jobs/{id}/subscribe` → Worker 上报 `done` → `Dispatcher.Wait()` → 验证 `SandboxSender` 收到 1 条含正确 `page_path` 与英雄信息的推送，且 `job_subscriptions.status == "sent"`；
   - 失败路径推送闭环：`analyze` 失败（`SetError`）、Worker 上报 `failed`（`FinishWithMedia`）、`Reaper` 超时终态失败（`ReapStale`）三条路径均在事务提交与解锁后触发失败订阅推送；
   - 内容安全端到端：`POST /api/jobs` 提交违规 `custom_tag` 返回 `400` + `code: "CONTENT_UNSAFE"` 且 **0 扣点、不创建任务**；正常角标放行；
   - 漏斗端到端：上报 `page_view`/`recent_lookup`/`share_open` + 真实新用户注册 + 建单 + 成片交付 + 沙箱下单支付 → 管理员查询 `GET /api/admin/funnel?days=7` 验证 7 步漏斗全部有准确数值且分模板 `paid_orders` 归因正确；
   - 限流回归：`POST /api/analytics/events` 走 `tierRead` 桶，高频埋点不触发 20 RPM 的 `tierWrite` 限流。

### 5.2 原生微信小程序测试矩阵（`cd miniprogram && npm run typecheck && npm test`）
- `npm run typecheck`（`tsc --noEmit`）零类型错误；
- `vitest run` 覆盖 7 个纯 TS 模块测试套件：
  - `request.test.ts`：Bearer Token 注入、`X-DM-Source: miniprogram` 请求头、`ApiError` 解析（含 `CONTENT_UNSAFE`/`INSUFFICIENT_CREDITS`）、`401` 清理本地失效令牌；
  - `auth.test.ts`：`wx.login` → `POST /api/auth/wechat/miniprogram` 自动携带并消费 `pendingRefCode`、`updateSteam32`、`bindReferral`；
  - `api.test.ts`：全部 REST 路径、参数与响应映射（含 `subscribeJob`、`estimateJobCost`、`createJob`、`listJobs`）；
  - `media.test.ts`：相对/CDN URL 处理（仅相对路径附 `?share_token=`）、保存相册成功路径、拒绝授权后 `showModal` → `openSetting` 自动重试恢复路径；
  - `payment.test.ts`：`wechat_v3` 模式调用 `channel: "jsapi"` + `wx.requestPayment` + 轮询查单确认 `paid`；`sandbox` 模式确认弹窗 + `sandboxPay` 闭环；
  - `analytics.test.ts`：事件队列、持久化 `session_key`、`share` vs `miniprogram` 来源区分、接口失败静默降级不抛错；
  - `format.test.ts`：高击杀/胜利/有效回放高亮标记、KDA 与时长格式化、分转元与状态中文文案。

### 5.3 React Frontend & Python Renderer & Compose 回归矩阵
- `cd frontend && npm run typecheck && npm test && npm run build`（含新增 Admin 漏斗视图与埋点单测全绿）；
- `go test -race ./web/...`（校验新构建的 `web/dist/` 嵌入完好）；
- `PYTHONPATH=renderer python3 -m unittest discover -s renderer/tests -v`（Python 渲染端 167 项用例零回归）；
- `docker compose -f docker-compose.yml -f docker-compose.prod.yml config -q`（生产编排语法合法）。

---

## 6. 风险与上线回滚预案
- **微信资质与审核解耦**：在小程序提审、订阅消息模板审核与支付商户号审批期间，测试/预发环境运行 `WECHAT_NOTIFY_PROVIDER=sandbox` + `WECHAT_MSG_SEC_CHECK=0` + `PAYMENT_PROVIDER=sandbox` 完成全链路验收；过审后仅需更新 `.env` 填入 `WECHAT_MP_*`、`WECHAT_SUBSCRIBE_TEMPLATE_ID`、`WECHAT_NOTIFY_PROVIDER=wechat`、`WECHAT_MSG_SEC_CHECK=1` 即可零代码切换上线。
- **单向开关快速降级**：
  - 微信订阅接口异常时切回 `WECHAT_NOTIFY_PROVIDER=sandbox` 即可止血；
  - 微信内容安全接口异常时依靠默认 `MODERATION_FAIL_OPEN=1` 自动降级至本地敏感词过滤，不影响正常出片；
  - `analytics_events` 仅增新表、不改写 Phase 1/2 任何既有表结构，配合 `ANALYTICS_RETENTION_DAYS=90` 防止 SQLite 体积无限膨胀。
