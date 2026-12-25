# DotaMoment Phase 2（`v0.3-beta`）技术细化方案与验收目标

> **阶段定位**：账号体系、积分/月卡变现闭环与 React 前端工程化重构（Week 3–5）  
> **前置基线**：Phase 1（`v0.3-alpha`）公测安全底座与单机生产稳态已验收交付（见 [`docs/product-strategy.md`](../product-strategy.md)、[`docs/phase1-spec.md`](phase1-spec.md)）  
> **已确认决策**：
> 1. 前端技术栈：**Vite + React + TypeScript**，生产构建产物输出至 `web/dist/` 并通过 Go `web/embed.go` 嵌入，保持单二进制部署与 `docker/Dockerfile.server`（`FROM scratch`）完整可用；
> 2. 鉴权与支付范围：**访客免费配额 + 微信网页扫码 / 小程序登录 API + Sandbox/Mock 支付通道 + 真实微信支付 V3 适配层**（支持本地与预发环境完整端到端闭环验收，同时与 ICP 备案/商户号审批并行推进）。
>
> **适用范围**：本文档为 Phase 2 全部并行开发与集成的唯一契约基线，所有 Worker 必须严格遵守本文件定义的目录边界、DDL、Go 接口、REST JSON 字段、状态码、环境变量与验收测试清单。

---

## 1. Phase 2 目标与可量化验收标准（Exit Criteria）

### 1.1 阶段核心目标
在不破坏本地零配置开发与全部既有测试的前提下，补齐商业化闭环与现代前端工程化的 4 条主线：
1. **账号与多租户隔离（WS1 `internal/auth`）**：建立用户、会话（Web `HttpOnly` Cookie + 小程序 `Bearer` Token 双传输）、签名访客 Cookie 与每日免费配额、微信网页扫码/小程序登录、开发期 `dev-login`、Steam32 绑定与邀请码绑定体系；开启 `AUTH_ENABLED=1` 后任务严格按归属者隔离，分享页受 `share_token` 保护。
2. **服务端权威权益与原子积分账本（WS2 `internal/billing`）**：所有渲染特权（队列优先级 `priority`、1080p60 原画 `quality: high`、去水印 `watermark: false`、主播角标 `custom_tag`、自定义片段 `custom_clips`、高级模板）100% 由服务端 `EvaluatePolicy` 强制裁决；建立「下单原子冻结 → 成片核销 + 首次成片邀请双方返点 → 任意失败/超时/删除自动退还」的幂等双录账本。
3. **双通道支付与轻量管理后台（WS3 `internal/payment`）**：抽象可插拔 `Gateway`，内置 `SandboxGateway`（零外部依赖即时模拟支付）与纯 Go 标准库实现的 `WeChatPayV3Gateway`（RSA-SHA256 签名、Native 扫码 + JSAPI 下单、AES-256-GCM 回调验签解密、主动查单兜底）；交付 `/api/admin/*` 管理接口支撑运营概览、任务/订单监控与人工调账。
4. **React 前端工程化与单二进制内嵌（WS4 `frontend/` + `web/`）**：将 1,919 行单体 `web/index.html` 重构为 `frontend/`（Vite + React + TypeScript）五大页面（工作台 / 我的成片库 / 会员与积分中心 / 轻量管理后台 / 独立分享页），产物内嵌于 Go 二进制并支持多阶段 Docker 自动构建。

### 1.2 硬性兼容性与依赖约束（Non-Negotiable）
- **零配置向后兼容（`AUTH_ENABLED=0` 默认）**：
  - `AUTH_ENABLED` 默认 `0`（关闭），`jobs.NewServer(store, web)` 默认不读取环境变量开启鉴权或扣点；
  - 当 `AUTH_ENABLED=0` 时，全部既有公开 API、Worker API、队列行为及 **全部既有 `go test -race ./...` 用例零修改 100% 通过**（含 `TestIndexHasForceAndDeleteControls`、`TestIndexPollErrorDoesNotPolluteNotice`、`TestSharePageServesHTML`、`TestStoreLegacyDBMigration` 等）；
  - 当 `AUTH_ENABLED=0` 时，`GET /api/auth/me` 与 `POST /api/billing/estimate` 仍返回合法 JSON（`auth_enabled: false`，`cost_credits: 0`），前端据此自动切入“本地开源无门槛模式”，隐藏强制登录/付费墙。
- **零新增 Go 第三方依赖（保持 `go.mod` 精简与 `FROM scratch` 兼容）**：
  - Phase 2 所有新增 Go 代码（HMAC 会话/访客令牌、微信 OAuth/小程序 HTTP 调用、微信支付 V3 RSA-SHA256 签名与验签、AES-256-GCM AEAD 解密、SQLite 持久化）**全部使用 Go 1.23 标准库 + 既有 `modernc.org/sqlite`**，不新增任何外部 Go SDK 依赖；
  - 服务端运行镜像保持 `FROM scratch`（`CGO_ENABLED=0` 静态二进制）。
- **单写连接共享 SQLite（`data/jobs.db`）约束**：
  - `auth`、`billing`、`payment` 共享 `jobs.Store` 持有的同一个 `*sql.DB`（通过新增 `(*jobs.Store).DB() *sql.DB` 暴露，沿用 `WAL` + `busy_timeout(5000)` + `SetMaxOpenConns(1)`），确保「扣点/冻结 + 建任务」「订单支付 + 充积分/开月卡」处于**同一 SQLite 原子事务**内，彻底避免跨库一致性问题与 `SQLITE_BUSY`；
  - **严格禁令**：在 `MaxOpenConns(1)` 下，**绝不允许在未 `rows.Close()` 的 `sql.Rows` 迭代体内执行任何第二条 SQL**（查询或写入均须先读完列表并显式 `rows.Close()`）。

### 1.3 可量化退出标准（Exit Criteria）

| 验收项 | 量化通过条件 | 验证方式 |
| --- | --- | --- |
| **零回归兼容** | `AUTH_ENABLED=0` 下 `go vet ./... && go test -race ./...` 全部既有测试 100% 绿灯，既有 `api_test.go` Web/Share 契约测试零修改通过 | `go vet ./... && go test -race ./...` |
| **账号与多租户隔离** | `AUTH_ENABLED=1` 下：访客超过 `GUEST_DAILY_LIMIT` 返回 `402`；不同用户 `GET /api/jobs` 严格互不可见；越权 `GET`/`DELETE /api/jobs/{id}` 返回 `403`；携带合法 `share_token` 可只读观看/拉流但不可删除；Cookie 与 `Bearer` 双认证均生效 | `internal/auth/auth_test.go` + `phase2_e2e_test.go` |
| **权益防篡改与去重一致** | 服务端 `EvaluatePolicy` 100% 裁决：访客伪造 `quality: high` / `watermark: false` / `custom_tag` / `custom_clips` / 高级模板返回 `403`；客户端传入 `priority` 被完全忽略；`watermark: nil` 经策略规范化后再执行同用户去重，二次相同提交必命中 `reused: true` 且 0 扣点；余额不足返回 `402` 并附明细；月卡有效期内全特权 `0` 扣点 + `priority=10` | `internal/billing/billing_test.go` + `phase2_e2e_test.go` |
| **账本原子与退款闭环** | 去重命中（`reused: true`）扣点为 `0`；并发下单在余额仅够 1 次时恰好 1 成功其余 `402` 且 `balance >= 0`；任务成功在**同一 SQLite 事务**内落 `done` + 核销 + 首单双返；任务在 `analyze` / Worker `result=failed` / `Reaper` 超时 / 启动 `RecoverInFlight` / `DELETE ready_to_render` 五条失败/取消路径下均在**同一 SQLite 事务**内原子幂等退款，且 `billing` 账本层基于 `idempotency_key` 强制防双核销/双退 | `internal/billing/billing_test.go` + `reaper_test.go` + `phase2_e2e_test.go` |
| **支付与回调安全** | `SandboxGateway` 下单 → 模拟支付 → 积分/月卡即时到账，重复回调幂等不双发；`PAYMENT_PROVIDER=sandbox` 时拒绝微信回调（`403`）；`WeChatPayV3Gateway` 缺密钥 fail-closed 报错，拒绝 `channel=sandbox`，通过真实生成 RSA-2048 密钥对验证签名、验签、时间戳重放拦截（>5 分钟）、`appid`/`mchid`/`currency`/`amount.total` 篡改拦截、AES-256-GCM 回调解密与主动查单；`PAYMENT_PROVIDER=wechat_v3` 时沙箱支付接口返回 `403` | `internal/payment/*_test.go` |
| **管理后台鉴权** | `/api/admin/*` 未登录返回 `401`、普通用户返回 `403`、管理员返回 `200`；`ADMIN_DEV_OPEN=1` 仅在 `AUTH_ENABLED=0` 生效；管理员手工调账写入 `admin_adjust` 幂等流水（支持重放幂等）且不允许将余额调为负值 | `internal/payment/admin_test.go` + `phase2_e2e_test.go` |
| **React 前端与嵌入** | `frontend/` 通过 `tsc --noEmit`、`npm run build`（产出 `web/dist/`）与 Vitest 单测全绿；`web/embed.go` 使用 `//go:embed all:dist` 且有 `web/embed_test.go`；Go 服务挂载 `web.DistFS()` 后 `/`、`/jobs`、`/billing`、`/admin` 返回 SPA，`/assets/*` 返回静态文件（拒绝目录浏览，仅 200 设 `immutable`），`/share/{id}` 注入动态 OG meta，任意 Method 未知 `/api/*` 返回 404 JSON；`Dockerfile.server` 多阶段构建清理旧产物后嵌入 | `npm run typecheck && npm test && npm run build` + `go test -race ./...` |

---

## 2. 分 Workstream 详细技术设计

### 2.1 WS1：`internal/auth` — 用户、会话、访客配额、微信登录与 Steam32 绑定

#### 2.1.1 包结构与核心职责
- `internal/auth/store.go`：共享 `*sql.DB` 表迁移（`users`、`sessions`、`guest_daily_usage`）、用户 CRUD、唯一邀请码生成、会话管理、访客日配额原子消费与回滚。
- `internal/auth/token.go`：HMAC-SHA256 访客 Cookie（`dm_guest`）签发与校验、CSRF OAuth `state` 令牌（10 分钟有效期）、随机 32 字节会话令牌生成与 SHA-256 哈希存储。
- `internal/auth/wechat.go`：微信开放平台网页扫码 OAuth2（授权 URL、`code → access_token + unionid/openid → userinfo`）与微信小程序 `jscode2session` 客户端（支持自定义 `BaseURL` 与 `HTTPClient` 注入单测）。
- `internal/auth/middleware.go`：`Identity` 上下文解析中间件（同时支持 Web `dm_session` Cookie、小程序 `Authorization: Bearer <token>` 与 `dm_guest` 访客 Cookie）、`RequireAuth`、`RequireAdmin`。
- `internal/auth/handlers.go`：`/api/auth/*` 与 `/api/me/*` HTTP 处理器。

#### 2.1.2 SQLite Schema（位于 `data/jobs.db`）

```sql
CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,                        -- "u_" + 16 位小写 hex
    role TEXT NOT NULL DEFAULT 'user',          -- 'user' | 'admin'
    nickname TEXT NOT NULL DEFAULT '',
    avatar_url TEXT NOT NULL DEFAULT '',
    wechat_unionid TEXT NOT NULL DEFAULT '',
    wechat_web_openid TEXT NOT NULL DEFAULT '',
    wechat_mp_openid TEXT NOT NULL DEFAULT '',
    steam32_id INTEGER NOT NULL DEFAULT 0,
    referral_code TEXT NOT NULL UNIQUE,         -- 8 位大写字母数字（剔除 0/O/1/I）
    referred_by TEXT NOT NULL DEFAULT '',       -- 邀请人 user_id，终身只允许绑定一次
    status TEXT NOT NULL DEFAULT 'active',      -- 'active' | 'banned'
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_unionid
    ON users(wechat_unionid) WHERE wechat_unionid != '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_web_openid
    ON users(wechat_web_openid) WHERE wechat_web_openid != '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_mp_openid
    ON users(wechat_mp_openid) WHERE wechat_mp_openid != '';
CREATE INDEX IF NOT EXISTS idx_users_steam32
    ON users(steam32_id) WHERE steam32_id > 0;

CREATE TABLE IF NOT EXISTS sessions (
    token_hash TEXT PRIMARY KEY,                -- hex(sha256(raw_token))，库内不存明文
    user_id TEXT NOT NULL,
    client_type TEXT NOT NULL DEFAULT 'web',    -- 'web' | 'miniprogram' | 'dev'
    user_agent TEXT NOT NULL DEFAULT '',
    client_ip TEXT NOT NULL DEFAULT '',
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_exp ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS guest_daily_usage (
    guest_key TEXT NOT NULL,                    -- "gid:<guest_id>" 或 "ip:<client_ip>"
    day TEXT NOT NULL,                          -- 北京时间 (UTC+8) "YYYY-MM-DD"
    used_count INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (guest_key, day)
);
CREATE INDEX IF NOT EXISTS idx_guest_daily_day ON guest_daily_usage(day);
```

#### 2.1.3 核心 Go 类型与接口

```go
package auth

const (
    RoleUser  = "user"
    RoleAdmin = "admin"

    SessionCookieName = "dm_session"
    GuestCookieName   = "dm_guest"
)

type User struct {
    ID           string    `json:"user_id"`
    Role         string    `json:"role"`
    Nickname     string    `json:"nickname"`
    AvatarURL    string    `json:"avatar_url,omitempty"`
    Steam32ID    int64     `json:"steam32_id"`
    ReferralCode string    `json:"referral_code"`
    ReferredBy   string    `json:"referred_by,omitempty"`
    Status       string    `json:"status"`
    CreatedAt    time.Time `json:"created_at"`
    UpdatedAt    time.Time `json:"updated_at"`
}

// Identity 表示当前 HTTP 请求解析出的调用方身份（已登录用户或访客）。
type Identity struct {
    Authenticated bool
    IsGuest       bool
    GuestID       string // 访客标识（无前导 "guest:"）
    User          *User  // Authenticated=true 时非 nil
    TokenHash     string // 当前会话哈希（供 logout 销毁）
}

// OwnerKey 返回用于 jobs.user_id 多租户隔离的稳定归属键：
// 登录用户为 user.ID（"u_..."），访客为 "guest:<guest_id>"。
func (id Identity) OwnerKey() string
func (id Identity) IsAdmin() bool

type GuestQuotaStatus struct {
    Day       string `json:"day"`
    Used      int    `json:"used"`
    Limit     int    `json:"limit"`
    Remaining int    `json:"remaining"`
}

type Config struct {
    Enabled             bool     // AUTH_ENABLED（默认 false）
    SessionSecret       string   // AUTH_SESSION_SECRET（为空时在 AUTH_ENABLED=1 时自动生成进程临时密钥并打 WARN）
    SessionTTLDays      int      // AUTH_SESSION_TTL_DAYS（默认 30）
    CookieSecure        bool     // AUTH_COOKIE_SECURE（默认 false，生产 HTTPS 设 1）
    DevLoginEnabled     bool     // AUTH_DEV_LOGIN（默认 false，生产严禁开启）
    GuestDailyLimit     int      // GUEST_DAILY_LIMIT（默认 2）
    GuestDailyIPLimit   int      // GUEST_DAILY_IP_LIMIT（默认 GuestDailyLimit*2 = 4，防清 Cookie 刷单同时兼容网吧/宿舍 NAT）
    AdminUserIDs        []string // ADMIN_USER_IDS（逗号分隔 user_id）
    PublicBaseURL       string   // PUBLIC_BASE_URL（拼装微信回调 URL 与邀请链接）
    WeChatWebAppID      string   // WECHAT_WEB_APP_ID
    WeChatWebAppSecret  string   // WECHAT_WEB_APP_SECRET
    WeChatWebRedirect   string   // WECHAT_WEB_REDIRECT_URI（默认 {PUBLIC_BASE_URL}/api/auth/wechat/callback）
    WeChatMPAppID       string   // WECHAT_MP_APP_ID
    WeChatMPAppSecret   string   // WECHAT_MP_APP_SECRET
}
```

#### 2.1.4 认证中间件与访客配额防绕过策略
1. **双通道令牌解析顺序**：
   - 优先解析 `Authorization: Bearer <token>`（小程序与 API 客户端使用；注意 `/api/worker/*` 由 `WorkerAuthMiddleware` 独立处理，不经过用户认证中间件）；
   - 其次解析 HttpOnly Cookie `dm_session`（Web 端使用）；
   - 命中有效未过期且用户 `status == "active"` 的会话后，写入 `Identity{Authenticated: true, User: u}`，并在 `last_seen_at` 超过 5 分钟时惰性刷新；
   - 若用户 `id` 在 `Config.AdminUserIDs` 列表中，自动视为 `RoleAdmin`；
   - 未命中有效会话时：校验 `dm_guest` 签名 Cookie（`<guest_id>.<base64url(hmac)>`）；若缺失或签名非法，生成 16 位随机 hex `guest_id` 并写回 `dm_guest`（`HttpOnly`, `SameSite=Lax`, `MaxAge=365d`），构建 `Identity{IsGuest: true, GuestID: gid}`。
2. **访客每日配额双维度校验（`ConsumeGuestQuotaTx` / `RefundGuestQuotaTx`）**：
   - 日期统一按 `UTC+8`（北京时间）计算 `YYYY-MM-DD`；
   - 在创建任务同一 SQLite 事务中同时检查并递增：
     - `gid:<guest_id>` 当日计数 `< GuestDailyLimit`（默认 2）；
     - 若 `clientIP != ""`：`ip:<client_ip>` 当日计数 `< GuestDailyIPLimit`（默认 4）；
   - 任一超限返回 `ErrGuestQuotaExceeded` → API 映射为 `402 Payment Required`，`code: "GUEST_QUOTA_EXCEEDED"`；
   - 若访客任务最终失败（含分析失败/渲染失败/Reaper 超时/删除未开始任务），通过 `RefundGuestQuotaTx` 将两项计数原子回退（`MAX(0, used_count - 1)`）。
3. **登录后访客任务归集（可选回调 `OnLogin`）**：
   - 当浏览器携带有效 `dm_guest` Cookie 完成 `dev-login` 或微信扫码回调登录时，通过注入回调 `OnUserLogin(ctx, guestOwnerKey, userID)` 将该访客此前生成的任务（`UPDATE jobs SET user_id = ? WHERE user_id = ?`）平滑迁移至已登录账号名下，同时对新注册用户触发一次幂等注册赠礼（`SIGNUP_BONUS_CREDITS`，默认 `20` 积分）。

#### 2.1.5 账号与个人中心 REST 契约

| 路由 | 鉴权要求 | 请求体 / 查询参数 | 响应结构与状态码 |
| --- | --- | --- | --- |
| `GET /api/auth/me` | 公开（始终可用） | 无 | `200`: `{"auth_enabled":bool, "authenticated":bool, "is_guest":bool, "guest_id":string, "user":User\|null, "balance":int, "frozen":int, "subscription":Subscription\|null, "guest_quota":GuestQuotaStatus, "features":{"dev_login_enabled":bool, "wechat_web_enabled":bool, "wechat_mp_enabled":bool, "payment_provider":string}}` |
| `POST /api/auth/dev-login` | 需 `AUTH_DEV_LOGIN=1`（关闭时返回 `403`） | `{"username":"alice","nickname":"刀塔老哥","role":"user"\|"admin","steam32_id":170896543,"initial_credits":50}` | `200` + `Set-Cookie: dm_session`: `{"token":string,"expires_at":string,"user":User}`。**幂等语义**：相同 `username` 确定性映射到同一 `user_id`（`u_dev_<sha256前12位>`）并复用已有账号（显式传 `role`/`nickname`/`steam32_id` 时同步更新）；`initial_credits` **仅首次创建该开发用户时按幂等键 `dev_init:<user_id>` 发放一次**（重复登录绝不重复刷分） |
| `GET /api/auth/wechat/qr` | 公开 | `?return_to=/studio`（仅允许 `/` 开头且非 `//` 的站内相对路径防开放重定向） | 已配置 `200`: `{"authorize_url":string,"state":string,"expires_in":600}`；未配置 `503`: `{"error":"尚未配置微信开放平台网页应用（WECHAT_WEB_APP_ID）"}` |
| `GET /api/auth/wechat/callback` | 公开 | `?code=...&state=...` | 验签 `state` 失败 `400`；成功换取 OpenID/UnionID 建会话写 `dm_session` Cookie 并 `302` 跳回 `return_to`（默认 `/`） |
| `POST /api/auth/wechat/miniprogram` | 公开 | `{"code":"...","nickname":"...","avatar_url":"...","referral_code":"..."}` | 未配置 `503`；成功 `200`: `{"token":string,"expires_at":string,"user":User,"is_new_user":bool}` |
| `POST /api/auth/logout` | 公开 | 无 | 销毁数据库 session + 清除 `dm_session` Cookie，`200`: `{"ok":true}` |
| `PATCH /api/me/steam32` | 需登录（`401`） | `{"steam32_id":170896543}`（`0` 解绑，`1..4294967295` 绑定） | 非法值 `400`；成功 `200`: `{"ok":true,"steam32_id":170896543}` |
| `GET /api/me/referral` | 需登录（`401`） | 无 | `200`: `{"referral_code":string,"share_url":string,"referred_by":string,"reward_inviter":int,"reward_invitee":int,"stats":{"invited_count":int,"rewarded_count":int,"total_earned_credits":int}}` |
| `POST /api/me/referral/bind` | 需登录（`401`） | `{"referral_code":"ABCD2345"}` | 邀请码不存在 `404`；自邀/已绑定过邀请人 `409`；成功 `200`: `{"ok":true,"inviter_user_id":string,"inviter_nickname":string}` |

---

### 2.2 WS2：`internal/billing` — 服务端权益裁决、原子积分账本、订阅月卡与邀请返点

#### 2.2.1 包结构与核心职责
- `internal/billing/store.go`：表迁移（`credit_accounts`、`credit_ledger`、`subscriptions`、`referrals`）、事务方法（`*Tx` 供跨表原子提交与非 `*Tx` 独立包装）、幂等冻结/核销/退款/充值/调账/订阅激活/邀请首单返点。
- `internal/billing/policy.go`：定价配置（`PricingConfigFromEnv()`）、商品 SKU 目录（`Catalog()`）、服务端权威裁决引擎 `EvaluatePolicy(...)`。
- `internal/billing/handlers.go`：`/api/billing/plans`、`/api/billing/balance`、`/api/billing/ledger`、`/api/billing/estimate`。

#### 2.2.2 SQLite Schema（位于 `data/jobs.db`）

```sql
CREATE TABLE IF NOT EXISTS credit_accounts (
    user_id TEXT PRIMARY KEY,
    balance INTEGER NOT NULL DEFAULT 0 CHECK (balance >= 0),
    frozen  INTEGER NOT NULL DEFAULT 0 CHECK (frozen >= 0),
    total_earned INTEGER NOT NULL DEFAULT 0,
    total_spent  INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS credit_ledger (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    kind TEXT NOT NULL,                -- 'signup_bonus' | 'freeze' | 'settle' | 'refund' | 'topup' | 'sub_grant' | 'referral_reward' | 'admin_adjust'
    delta_balance INTEGER NOT NULL,
    delta_frozen  INTEGER NOT NULL,
    balance_after INTEGER NOT NULL,
    frozen_after  INTEGER NOT NULL,
    ref_type TEXT NOT NULL DEFAULT '', -- 'job' | 'order' | 'referral' | 'subscription' | 'admin' | 'signup'
    ref_id   TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL UNIQUE,
    note TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_ledger_user_created ON credit_ledger(user_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_ledger_ref ON credit_ledger(ref_type, ref_id);

CREATE TABLE IF NOT EXISTS subscriptions (
    id TEXT PRIMARY KEY,               -- "sub_" + 16 位 hex
    user_id TEXT NOT NULL,
    plan_code TEXT NOT NULL,           -- 'creator_monthly' | 'creator_quarterly'
    status TEXT NOT NULL DEFAULT 'active', -- 'active' | 'expired' | 'cancelled'
    started_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    monthly_quota INTEGER NOT NULL DEFAULT 60,
    used_quota INTEGER NOT NULL DEFAULT 0,
    quota_reset_at INTEGER NOT NULL,
    source_order_no TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_subs_user_exp ON subscriptions(user_id, expires_at DESC);

CREATE TABLE IF NOT EXISTS referrals (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    inviter_user_id TEXT NOT NULL,
    invitee_user_id TEXT NOT NULL UNIQUE, -- 被邀请人终身仅可触发一次返点
    status TEXT NOT NULL DEFAULT 'bound', -- 'bound' | 'rewarded'
    inviter_credits INTEGER NOT NULL DEFAULT 0,
    invitee_credits INTEGER NOT NULL DEFAULT 0,
    trigger_job_id TEXT NOT NULL DEFAULT '',
    rewarded_at INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_referrals_inviter ON referrals(inviter_user_id);
```

**`jobs` 表幂等迁移（由 `internal/jobs/store.go` 在 Wave 2 执行）**：

```sql
ALTER TABLE jobs ADD COLUMN user_id TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN cost_credits INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN billing_state TEXT NOT NULL DEFAULT 'none'; -- 'none' | 'guest_quota' | 'sub_quota' | 'frozen' | 'settled' | 'refunded'
ALTER TABLE jobs ADD COLUMN share_token TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_jobs_user_created ON jobs(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_billing_frozen ON jobs(billing_state) WHERE billing_state = 'frozen';
```

#### 2.2.3 定价模型与商品 SKU 目录

**1. 积分计费标准（可通过环境变量覆写，默认基线如下）**：

| 计费项 | 环境变量 | 默认积分 | 说明 |
| --- | --- | --- | --- |
| 基础录制合成（无母带缓存） | `PRICE_BASE_RENDER` | `10` | 首次拉回放并 GPU 录制 |
| 母带复用重合成（`hasMasterTape=true`） | `PRICE_MASTER_REUSE` | `3` | 命中 `data/clips/{match_id}_{steam32_id}/` 跳过 Dota 2 录制，享 3 折 |
| 高级模板附加（默认 `douyin-headline-9x16`） | `PRICE_PREMIUM_TEMPLATE` | `+2` | 由 `PREMIUM_TEMPLATE_IDS` 配置（逗号分隔） |
| 1080p60 原画（`quality == "high"`） | `PRICE_QUALITY_HIGH` | `+5` | 访客禁用 |
| 去除品牌水印（`watermark == false`） | `PRICE_NO_WATERMARK` | `+3` | 访客强制水印 |
| 主播自定义角标（`custom_tag != ""`） | `PRICE_CUSTOM_TAG` | `+3` | 访客禁用 |
| 自定义高光时间段（`len(custom_clips) > 0`） | `PRICE_CUSTOM_CLIPS` | `+5` | 访客禁用 |
| 新用户注册赠礼 | `SIGNUP_BONUS_CREDITS` | `20` | 首次登录自动发放一次（`idempotency_key="signup_bonus:<uid>"`） |
| 邀请返点（邀请人 / 被邀请人） | `REFERRAL_REWARD_INVITER` / `REFERRAL_REWARD_INVITEE` | `20` / `10` | 被邀请人**首个成功任务（`done`）**结算时各发一次 |

**2. 商品 SKU 目录（`GET /api/billing/plans` 返回）**：

| `sku` | `kind` | 名称 | 价格（`amount_fen`） | 权益说明 |
| --- | --- | --- | --- | --- |
| `credits_50` | `credits` | 体验积分包（50 积分） | `990`（¥9.90） | 到账 50 积分，长期有效 |
| `credits_150` | `credits` | 开黑积分包（150 积分） | `2490`（¥24.90） | 到账 150 积分（含赠 30），长期有效 |
| `credits_400` | `credits` | 战队积分包（400 积分） | `5990`（¥59.90） | 到账 400 积分（含赠 100），长期有效 |
| `sub_creator_monthly` | `subscription` | 创作者月卡（30 天） | `3990`（¥39.90） | 30 天内 60 次全特效免扣点 + VIP 优先插队（`priority=10`）+ 超额享 5 折 |
| `sub_creator_quarterly` | `subscription` | 创作者季卡（90 天） | `9900`（¥99.00） | 90 天内每月 60 次全特效免扣点 + VIP 优先插队 + 额外赠 100 积分 |

#### 2.2.4 服务端权威权益裁决引擎（`EvaluatePolicy`）

```go
package billing

type PolicyInput struct {
    AuthEnabled   bool
    Identity      auth.Identity
    Subscription  *Subscription // 有效期内订阅，无则为 nil
    Balance       int           // 当前可用积分
    GuestQuota    auth.GuestQuotaStatus
    TemplateID    string
    Quality       string        // "social" | "high"
    BGM           string
    Watermark     *bool         // nil 表示未显式指定
    CustomTag     string
    CustomClips   int           // 自定义片段数量
    HasMasterTape bool          // data/clips/{match}_{steam32} 是否已有干净母带
}

type CostBreakdownItem struct {
    Code    string `json:"code"`    // "base_render" | "master_reuse" | "premium_template" | "quality_high" | "no_watermark" | "custom_tag" | "custom_clips" | "member_discount" | "sub_quota_cover"
    Label   string `json:"label"`
    Credits int    `json:"credits"`
}

type PolicyDecision struct {
    Allowed          bool                `json:"allowed"`
    HTTPStatus       int                 `json:"-"`              // 拒绝时 402 或 403
    DenialCode       string              `json:"denial_code,omitempty"`
    DenialMessage    string              `json:"denial_message,omitempty"`
    PlanUsed         string              `json:"plan_used"`      // "open" | "guest" | "credits" | "creator_sub" | "admin"
    BillingMode      string              `json:"billing_mode"`   // "none" | "guest_quota" | "sub_quota" | "credits"
    Priority         int                 `json:"priority"`       // 服务端强制：guest=0, credits=5, creator_sub/admin=10
    CostCredits      int                 `json:"cost_credits"`   // 本次需冻结积分
    EffectiveQuality string              `json:"effective_quality"`
    EffectiveWatermark bool              `json:"effective_watermark"`
    HasMasterTape    bool                `json:"has_master_tape"`
    Breakdown        []CostBreakdownItem `json:"breakdown"`
    AvailableCredits int                 `json:"available_credits"`
    SubQuotaRemaining int                `json:"sub_quota_remaining"`
}

func (p *PolicyEngine) EvaluatePolicy(in PolicyInput) PolicyDecision
```

**裁决规则（严格防客户端伪造）**：
1. **`AuthEnabled == false`**：返回 `Allowed=true, PlanUsed="open", BillingMode="none", Priority=0, CostCredits=0`，保持客户端选项原样（100% 兼容既有单测）。
2. **`Identity.IsAdmin()`**：返回 `Allowed=true, PlanUsed="admin", BillingMode="none", Priority=10, CostCredits=0`，全部特权放行（`Watermark == nil` 时默认 `false`）。
3. **访客（`!Identity.Authenticated`）**：
   - 若请求高级模板、`Quality == "high"`、`Watermark != nil && !*Watermark`、`CustomTag != ""` 或 `CustomClips > 0` → `Allowed=false, HTTPStatus=403, DenialCode="FEATURE_REQUIRES_LOGIN"`（明确提示“该高级功能需登录后使用”）；
   - 规范化选项始终确定为：`EffectiveQuality = "social"`, `EffectiveWatermark = true`（即使客户端传 `nil` 也显式落盘 `&true`），`Priority = 0`, `BillingMode = "guest_quota"`, `CostCredits = 0`；
   - 若 `GuestQuota.Remaining <= 0` → `Allowed=false, HTTPStatus=402, DenialCode="GUEST_QUOTA_EXCEEDED"`（仍填充上述 `EffectiveQuality`/`EffectiveWatermark` 供去重前规范化使用）。
4. **有效创作者月卡/季卡用户（`Subscription != nil && Subscription.IsActive(now)`）**：
   - 全部模板、1080p60、去水印、自定义角标与片段全部放行；`Watermark == nil` 时默认 `false`（去水印）；`Priority = 10`；
   - **季卡月度配额滚动重置**：在 `GetActiveSubscription`（只读视图按 `now` 推导有效周期余量）与 `ConsumeSubQuotaTx`（写事务内落库）中，若 `now >= sub.QuotaResetAt && now < sub.ExpiresAt`，将 `used_quota` 归零并按 30 天步进推进 `quota_reset_at`（`while quota_reset_at <= now { quota_reset_at += 30*24h }`，封顶 `expires_at`）；
   - 若当前周期 `UsedQuota < MonthlyQuota`：`BillingMode = "sub_quota"`, `CostCredits = 0`；
   - 若当前周期额度已耗尽：按标准积分公式计算后享 **5 折向上取整**，`BillingMode = "credits"`；若 `Balance < CostCredits` → `Allowed=false, HTTPStatus=402, DenialCode="INSUFFICIENT_CREDITS"`（仍填充 `EffectiveQuality`/`EffectiveWatermark`）。
5. **普通登录用户（积分模式）**：
   - 全部模板与高级选项均可通过积分按项解锁；`Watermark == nil` 时默认 `true`（不加收去水印积分）；`Priority = 5`；
   - 计算 `CostCredits`：若 `Balance < CostCredits` → `Allowed=false, HTTPStatus=402, DenialCode="INSUFFICIENT_CREDITS"`（仍填充 `EffectiveQuality`/`EffectiveWatermark`）；否则 `BillingMode = "credits"`。
6. **`POST /api/jobs`（`AUTH_ENABLED=1`）规范化 → 去重 → 扣费严格执行顺序（修复 `Watermark: nil != &true` 去重穿透漏洞）**：
   - 既有 [`internal/jobs/store.go`](../../internal/jobs/store.go#L150-L155) 中 `RenderOptions.Equal` 严格区分 `Watermark == nil` 与 `&true`。为避免首次 `watermark: nil` 落盘为 `&true` 后，二次相同提交因 `nil != &true` 穿透去重导致重复扣点，**必须严格按以下 4 步执行**：
     1. 校验请求体基础字段与模板合法性后，**先调用 `EvaluatePolicy(in)`**：若因权限越权返回 `HTTPStatus == 403`（`FEATURE_REQUIRES_LOGIN`），立即返回 `403`；否则基于 `decision` 构造规范化 `effectiveOpts`（`effectiveOpts.Quality = decision.EffectiveQuality`，显式设置 `wm := decision.EffectiveWatermark; effectiveOpts.Watermark = &wm`）；
     2. 持有 `s.createMu` 后，若 `!req.Force`，使用 **`effectiveOpts`** 调用 `FindReusableWithOptionsByUser(ownerKey, matchID, steam32ID, templateID, effectiveOpts)`：若命中已有非 `failed` 任务，**直接释放锁并返回 `200 reused: true`（0 扣点、0 配额消耗，即使当前余额或访客配额已为 0）**；
     3. 去重未命中（或 `req.Force == true`）时，先校验 `MaxInFlightPerIP`（`429`），再校验 `!decision.Allowed`（`402 INSUFFICIENT_CREDITS` / `GUEST_QUOTA_EXCEEDED`）；
     4. 在**单个 SQLite 事务**内完成「冻结积分 / 扣减月卡配额 / 扣减访客配额 + `INSERT jobs`（写入 `user_id`、`cost_credits`、`billing_state`、`share_token`、`priority`、`effectiveOpts`）」并提交，释放 `createMu` 后启动 `go s.analyze(...)`。

#### 2.2.5 账本单事务原子生命周期与全路径退款保障

**核心架构原则：所有任务状态终结/删除必须与积分结算/退款处于同一个 `*sql.Tx` 中，彻底消除窗口期与崩溃死账。**

在 `internal/jobs/store.go` 注入可选事务内生命周期钩子（`AUTH_ENABLED=0` 时保持 `nil`，零行为变化）：

```go
// JobBillingInfo 在单事务内向 billing/auth 钩子传递最小计费上下文。
type JobBillingInfo struct {
    JobID        string
    UserID       string // "u_..." 或 "guest:<gid>"
    ClientIP     string
    BillingState string // "none" | "guest_quota" | "sub_quota" | "frozen" | "settled" | "refunded"
    CostCredits  int
    CreatedAt    time.Time
}

type LifecycleHooks struct {
    // OnJobDoneTx 与 jobs 置 done 在同一 *sql.Tx 内执行；返回新的 billing_state（如 "settled"）。
    OnJobDoneTx   func(tx *sql.Tx, info JobBillingInfo) (newBillingState string, err error)
    // OnJobFailedTx 与 jobs 置 failed 或 DELETE ready_to_render 在同一 *sql.Tx 内执行；返回新的 billing_state（如 "refunded"）。
    OnJobFailedTx func(tx *sql.Tx, info JobBillingInfo) (newBillingState string, err error)
}
```

```text
POST /api/jobs (去重未命中)
  └─ 单个 SQLite Tx (CreateWithBillingTx):
       ├─ billing_mode == "credits"     -> FreezeTx(tx, uid, cost, jobID) + INSERT jobs(billing_state='frozen', cost_credits=cost)
       ├─ billing_mode == "sub_quota"   -> ConsumeSubQuotaTx(tx, subID)   + INSERT jobs(billing_state='sub_quota')
       └─ billing_mode == "guest_quota" -> ConsumeGuestQuotaTx(tx, gid,ip)+ INSERT jobs(billing_state='guest_quota')

状态终结 / 取消（五条路径全部在 Store 同一 *sql.Tx 内完成，零窗口期）：
  ├─ 路径 A: Worker 上报 status=done (FinishWithMedia)
  │    └─ 同一 Tx: 读取计费字段 → UPDATE jobs SET status='done' → Hooks.OnJobDoneTx(tx, info):
  │         1) 若 billing_state=='frozen' -> SettleTx(tx, uid, cost, jobID) + UPDATE jobs SET billing_state='settled'
  │         2) TriggerReferralRewardTx(tx, inviteeUserID, jobID)（仅被邀请人首单触发一次，幂等键 referral:inviter:<invitee> / referral:invitee:<invitee>）
  ├─ 路径 B: analyze() 失败 (SetError 升级为单事务)
  ├─ 路径 C: Worker 上报 status=failed (FinishWithMedia 升级为单事务)
  ├─ 路径 D: Reaper 超时失败 (ReapStale 单事务内对每个失败任务调用 Hooks.OnJobFailedTx) & 启动恢复 (RecoverInFlight 单事务内对每个 analyzing→failed 任务调用 Hooks.OnJobFailedTx)
  └─ 路径 E: DELETE /api/jobs/{id} 删除 ready_to_render 任务 (DeleteReturningMedia 单事务内：先调用 Hooks.OnJobFailedTx 再执行 DELETE FROM jobs，ClaimNext 绝无抢单窗口)
       └─ B/C/D/E 的 Hooks.OnJobFailedTx 统一逻辑（单 Tx 内）：
            ├─ 'frozen'      -> RefundTx(tx, uid, cost, jobID) + billing_state='refunded'（非 DELETE 时回写）
            ├─ 'sub_quota'   -> RefundSubQuotaTx(tx, uid) + billing_state='refunded'
            ├─ 'guest_quota' -> 按 info.CreatedAt 的 UTC+8 日期回退：仅当 strings.HasPrefix(info.UserID, "guest:") 时回退 gid:<guest_id>（防止访客登录后 jobs.user_id 已归集为 u_... 时写出脏 gid:u_... 键），同时若 info.ClientIP != "" 则回退 ip:<client_ip>
            └─ 'settled'/'refunded'/'none' -> 幂等 no-op
```

**双保险防双扣/防双退硬不变量（同时在 `internal/billing/store.go` 独立强制）**：
- `FreezeTx(tx, userID, amount, jobID)`：幂等键 `freeze:job:<jobID>`，要求 `balance >= amount`；
- `SettleTx(tx, userID, amount, jobID)`：在同一 `tx` 内直接查询 `credit_ledger`：
  - 若已存在 `settle:job:<jobID>` → 幂等返回 `nil`；
  - 若已存在 `refund:job:<jobID>` → 返回 `ErrAlreadyRefunded`；
  - 若不存在 `freeze:job:<jobID>` → 返回 `ErrFreezeNotFound`；
  - 否则原子扣减 `frozen -= amount, total_spent += amount` 并插入 `settle:job:<jobID>`；
- `RefundTx(tx, userID, amount, jobID)`：在同一 `tx` 内直接查询 `credit_ledger`：
  - 若已存在 `refund:job:<jobID>` → 幂等返回 `nil`；
  - 若已存在 `settle:job:<jobID>` → 返回 `ErrAlreadySettled`；
  - 若不存在 `freeze:job:<jobID>` → 返回 `ErrFreezeNotFound`；
  - 否则原子回滚 `balance += amount, frozen -= amount` 并插入 `refund:job:<jobID>`；
- 全系统固定幂等键命名规范：
  - 注册赠礼：`signup_bonus:<user_id>`
  - 开发账号首建赠礼：`dev_init:<user_id>`
  - 订单积分充值：`order:topup:<order_no>`
  - 订阅附赠积分（如季卡赠 100）：`order:sub_bonus:<order_no>`
  - 邀请首单返点：`referral:inviter:<invitee_user_id>`、`referral:invitee:<invitee_user_id>`
  - 任务冻结/核销/退款：`freeze:job:<job_id>`、`settle:job:<job_id>`、`refund:job:<job_id>`
  - 管理员人工调账：`admin_adj:<key>`（请求未传 `idempotency_key` 时服务端生成随机 16 字节 hex；客户端显式传入同 key 重放时幂等返回 `200` 及原流水结果）。

#### 2.2.6 计费与账本 REST 契约

| 路由 | 鉴权要求 | 请求参数 | 响应结构 |
| --- | --- | --- | --- |
| `GET /api/billing/plans` | 公开 | 无 | `200`: `{"plans":[SKU...],"pricing":{...}}` |
| `GET /api/billing/balance` | 需登录（`401`） | 无 | `200`: `{"user_id":string,"balance":int,"frozen":int,"total_earned":int,"total_spent":int,"subscription":Subscription\|null}` |
| `GET /api/billing/ledger` | 需登录（`401`） | `?limit=30&offset=0` | `200`: `{"items":[LedgerEntry...],"total":int,"limit":int,"offset":int}` |
| `POST /api/billing/estimate` | 公开（读取当前身份） | `{"match_id":int64,"steam32_id":int64,"template_id":string,"quality":string,"bgm":string,"watermark":*bool,"custom_tag":string,"custom_clips":[...]}` | `200`: `PolicyDecision`（前端工作台据此实时显示预计扣点、母带折扣徽章、月卡免扣或“登录/充值解锁”提示） |

---

### 2.3 WS3：`internal/payment` + Admin APIs

#### 2.3.1 包结构与 Wave 1 零依赖解耦接口
- `internal/payment/store.go`：`orders` 表迁移与订单状态机操作。
- `internal/payment/gateway.go`：`Gateway` 接口定义、`ConfigFromEnv()`、`NewGateway(cfg)`。
- `internal/payment/sandbox.go`：`SandboxGateway`（`PAYMENT_PROVIDER=sandbox`）。
- `internal/payment/wechat_v3.go`：`WeChatPayV3Gateway`（`PAYMENT_PROVIDER=wechat_v3`，纯 Go 标准库实现）。
- `internal/payment/service.go`：下单、沙箱模拟支付、微信回调处理、主动查单与后台对账协程 `Reconciler`。
- `internal/payment/handlers.go`：`/api/billing/orders*`、`/api/billing/sandbox/pay/{order_no}`、`/api/billing/webhooks/wechat`。
- `internal/payment/admin_handlers.go`：`/api/admin/*` 管理接口。

为保证 Wave 1 期间 `internal/payment` 独立编译与 `-race` 测试通过，在 `internal/payment` 内定义精简消费者接口，Wave 2 由集成器注入真实实现：

```go
package payment

// CatalogProvider 提供 SKU 查询（Wave 2 注入 billing.PolicyEngine）。
type CatalogProvider interface {
    GetSKU(code string) (SKUInfo, bool)
}

// Fulfiller 在支付成功同一 SQLite 事务内发放积分或激活/续期月卡（Wave 2 注入 billing.Store）。
type Fulfiller interface {
    FulfillOrderTx(tx *sql.Tx, order *Order, sku SKUInfo) error
}

// IdentityProvider 从请求提取当前调用方（Wave 2 注入 auth 中间件读取函数）。
type CallerInfo struct {
    UserID        string
    Role          string // "user" | "admin"
    MPOpenID      string // 服务端 users.wechat_mp_openid，供 JSAPI 支付构建 payer.openid（绝不信任客户端传参）
    Authenticated bool
}

type IdentityProvider interface {
    Caller(r *http.Request) CallerInfo
}

// AdminBackend 提供管理后台所需的用户/任务/调账读写能力（Wave 2 注入组合适配器）。
type AdminBackend interface {
    Overview(ctx context.Context) (*AdminOverview, error)
    ListJobs(ctx context.Context, filter AdminJobFilter) ([]AdminJobItem, int, error)
    ListUsers(ctx context.Context, q string, limit, offset int) ([]AdminUserItem, int, error)
    AdjustUserCredits(ctx context.Context, userID string, delta int, reason, idempotencyKey, operatorID string) (*AdminCreditAdjustResult, error)
}
```

#### 2.3.2 SQLite Schema（`orders` 表，位于 `data/jobs.db`）

```sql
CREATE TABLE IF NOT EXISTS orders (
    order_no TEXT PRIMARY KEY,                 -- "DM" + YYYYMMDDHHMMSS + 8 位随机 hex
    user_id TEXT NOT NULL,
    sku TEXT NOT NULL,
    title TEXT NOT NULL,
    amount_fen INTEGER NOT NULL,
    currency TEXT NOT NULL DEFAULT 'CNY',
    channel TEXT NOT NULL DEFAULT 'native',    -- 'sandbox' | 'native' | 'jsapi'
    provider TEXT NOT NULL,                    -- 'sandbox' | 'wechat_v3'
    status TEXT NOT NULL DEFAULT 'pending',    -- 'pending' | 'paid' | 'closed' | 'refunded'
    pay_url TEXT NOT NULL DEFAULT '',          -- Native code_url 或沙箱支付路径
    prepay_params_json TEXT NOT NULL DEFAULT '', -- JSAPI 小程序拉起支付参数 JSON
    provider_trade_no TEXT NOT NULL DEFAULT '',
    raw_notify TEXT NOT NULL DEFAULT '',
    paid_at INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL,               -- 默认下单后 30 分钟过期
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_orders_user_created ON orders(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_orders_status_exp ON orders(status, expires_at);
```

#### 2.3.3 可插拔 `Gateway` 与微信支付 V3 纯标准库密码学规格

```go
type Gateway interface {
    Name() string // "sandbox" | "wechat_v3"
    CreatePrepay(ctx context.Context, req PrepayRequest) (*PrepayResult, error)
    VerifyAndParseNotify(r *http.Request, rawBody []byte) (*NotifyEvent, error)
    QueryOrder(ctx context.Context, orderNo string) (*QueryOrderResult, error)
}
```

1. **`SandboxGateway`（`PAYMENT_PROVIDER=sandbox`，默认）**：
   - `CreatePrepay`：生成 `pay_url = "/billing?sandbox_order=" + req.OrderNo`，`channel = "sandbox"`；
   - `POST /api/billing/sandbox/pay/{order_no}`：仅当 `provider == "sandbox"` 时生效（当 `PAYMENT_PROVIDER=wechat_v3` 时一律返回 `403 Forbidden`），且仅订单本人或管理员可触发；调用与微信回调**完全相同的原子履约函数 `CompleteOrderTx`**，确保沙箱测试 100% 覆盖真实入账路径；
   - 当 `PAYMENT_PROVIDER=sandbox` 时，`POST /api/billing/webhooks/wechat` 直接返回 `403 Forbidden`（防止未配置微信支付时收到伪造回调）。
2. **`WeChatPayV3Gateway`（`PAYMENT_PROVIDER=wechat_v3`）**：
   - **Fail-Closed 启动校验**：`NewGateway(cfg)` 在 `Provider == "wechat_v3"` 时**必须严格校验** `MchID`、`AppID`、`MchSerialNo`、可解析的 RSA 私钥、恰好 32 字节的 `APIV3Key` 以及可解析的微信平台公钥/证书；任一缺失或格式非法立即返回错误阻止启动（绝不降级放行）。
   - **下单通道校验**：当 `PAYMENT_PROVIDER=wechat_v3` 时，请求 `channel == "sandbox"` 一律返回 `400 Bad Request`；`channel == "jsapi"` 时强制从服务端 `CallerInfo.MPOpenID` 读取 `payer.openid`，为空则返回 `400 Bad Request`（`"请先通过微信小程序登录后再发起 JSAPI 支付"`）。
   - **环境变量**：
     - `WECHAT_PAY_MCH_ID`：商户号
     - `WECHAT_PAY_APP_ID`：绑定公众号/小程序 AppID
     - `WECHAT_PAY_MCH_SERIAL_NO`：商户 API 证书序列号
     - `WECHAT_PAY_PRIVATE_KEY_PEM` / `WECHAT_PAY_PRIVATE_KEY_PATH`：商户私钥 PKCS#8 PEM
     - `WECHAT_PAY_API_V3_KEY`：32 字节 APIv3 密钥（AES-256-GCM 解密用）
     - `WECHAT_PAY_PLATFORM_SERIAL_NO`：微信支付平台证书/公钥 ID
     - `WECHAT_PAY_PLATFORM_PUBLIC_KEY_PEM` / `WECHAT_PAY_PLATFORM_PUBLIC_KEY_PATH`：平台证书或微信支付公钥 PEM（同时支持解析 `CERTIFICATE` 与 `PUBLIC KEY` PEM 块！）
     - `WECHAT_PAY_NOTIFY_URL`：回调地址（默认 `{PUBLIC_BASE_URL}/api/billing/webhooks/wechat`）
     - `WECHAT_PAY_BASE_URL`：默认 `https://api.mch.weixin.qq.com`（支持单测注入 `httptest.Server`）
   - **出站请求签名（纯 Go `crypto/rsa` + `crypto/sha256`）**：
     - 签名串：`METHOD + "\n" + canonicalURL + "\n" + timestamp + "\n" + nonce + "\n" + body + "\n"`；
     - `rsa.SignPKCS1v15(rand.Reader, privKey, crypto.SHA256, sha256(msg))` → Base64；
     - 头：`Authorization: WECHATPAY2-SHA256-RSA2048 mchid="...",nonce_str="...",timestamp="...",serial_no="...",signature="..."`。
   - **下单通道**：
     - `channel == "native"`：`POST /v3/pay/transactions/native` → 返回 `code_url` 存入 `orders.pay_url`；
     - `channel == "jsapi"`：`POST /v3/pay/transactions/jsapi`（携带 `payer.openid`）→ 返回 `prepay_id`，服务端用商户私钥二次签名生成小程序 `wx.requestPayment` 所需 `{timeStamp, nonceStr, package:"prepay_id=...", signType:"RSA", paySign}` 存入 `prepay_params_json`。
   - **回调验签与 AES-256-GCM 解密（`POST /api/billing/webhooks/wechat`）**：
     - 校验 `Wechatpay-Timestamp` 与当前时间偏差 `<= 300s`（防重放）；
     - 校验 `Wechatpay-Serial`（若已配置 `WECHAT_PAY_PLATFORM_SERIAL_NO`）与 `Wechatpay-Signature`（`rsa.VerifyPKCS1v15` 验签 `timestamp + "\n" + nonce + "\n" + rawBody + "\n"`）；
     - 使用 `aes.NewCipher(apiV3Key)` + `cipher.NewGCM` 解密 `resource.ciphertext`（传入 `nonce` 与 `associated_data`）；
     - 严格核对解密报文中的 `appid == cfg.AppID`、`mchid == cfg.MchID`、`out_trade_no` 存在、`trade_state == "SUCCESS"`、`amount.currency == order.Currency`（`"CNY"`）且 `amount.total == order.AmountFen`（防串号与金额篡改）；
     - 原子履约后返回 HTTP `200` `{"code":"SUCCESS","message":"成功"}`；验签失败返回 `401`，商户/金额不匹配返回 `400`。
   - **主动查单与后台对账**：
     - `GET /api/billing/orders/{order_no}?sync=1`：若订单仍为 `pending` 且超过 3 秒未查询，主动调用 `Gateway.QueryOrder`，如已支付立即原子履约并返回最新 `paid` 状态；
     - 后台 `Reconciler` 协程（默认每 60 秒）：对超过 `expires_at` 仍为 `pending` 的订单先主动查单一次，未支付则置为 `closed`。

#### 2.3.4 支付与管理后台 REST 契约

| 路由 | 鉴权要求 | 请求体 / 查询参数 | 响应结构 |
| --- | --- | --- | --- |
| `POST /api/billing/orders` | 需登录（`401`） | `{"sku":"credits_50","channel":"native"\|"jsapi"\|"sandbox"}` | `200`: `{"order":Order,"pay_url":string,"prepay_params":object\|null}` |
| `GET /api/billing/orders/{order_no}` | 需登录（本人或管理员，否则 `403`） | `?sync=1`（可选主动查单） | `200`: `{"order":Order}` |
| `GET /api/billing/orders` | 需登录（`401`） | `?limit=20&offset=0` | `200`: `{"items":[Order...],"total":int}` |
| `POST /api/billing/sandbox/pay/{order_no}` | 需登录（本人或管理员）且 `PAYMENT_PROVIDER=sandbox` | 无 | `200`: `{"ok":true,"order":Order}`；非沙箱模式 `403` |
| `POST /api/billing/webhooks/wechat` | 微信支付 V3 RSA-SHA256 签名校验（豁免公网写限流） | 微信 V3 通知 JSON | `200`: `{"code":"SUCCESS","message":"成功"}`；验签失败 `401` |
| `GET /api/admin/overview` | 仅管理员（未登录 `401` / 非管理员 `403`） | 无 | `200`: `{"users_total":int,"active_subs":int,"jobs_total":int,"jobs_today":int,"jobs_by_status":{...},"queue_depth":int,"inflight_jobs":int,"revenue_fen_total":int,"revenue_fen_today":int,"paid_orders_total":int,"worker_online":bool,"active_workers":int}` |
| `GET /api/admin/jobs` | 仅管理员 | `?status=&user_id=&limit=50&offset=0` | `200`: `{"items":[AdminJobItem...],"total":int}` |
| `GET /api/admin/orders` | 仅管理员 | `?status=&user_id=&limit=50&offset=0` | `200`: `{"items":[Order...],"total":int}` |
| `GET /api/admin/users` | 仅管理员 | `?q=&limit=50&offset=0` | `200`: `{"items":[AdminUserItem...],"total":int}` |
| `POST /api/admin/users/{id}/credits` | 仅管理员 | `{"delta":100,"reason":"补偿渲染失败","idempotency_key":"..."}` | `200`: `{"ok":true,"user_id":string,"balance":int,"frozen":int,"ledger_id":int64}`；扣成负数返回 `400` |

> **Admin 安全护栏**：`/api/admin/*` 默认要求已登录且 `role == "admin"`；`ADMIN_DEV_OPEN=1` **仅当 `AUTH_ENABLED=0` 时生效**，当 `AUTH_ENABLED=1` 时强制忽略 `ADMIN_DEV_OPEN`，绝不允许商业公网模式下绕过管理员鉴权。

---

### 2.4 WS4：`frontend/` + `web/` — Vite + React + TypeScript 重构与内嵌 SPA

#### 2.4.1 目录结构与技术栈

```text
frontend/
├── package.json              # react ^19, react-dom ^19, react-router-dom ^7, vite ^6, typescript ^5.8, vitest ^3, @testing-library/react, jsdom
├── package-lock.json
├── tsconfig.json
├── vite.config.ts            # build.outDir = process.env.VITE_OUT_DIR || '../web/dist', emptyOutDir: true
├── index.html                # <title>DotaMoment · Dota 2 高光视频生成器</title> + <div id="root"></div>
└── src/
    ├── main.tsx
    ├── App.tsx               # Routes: /, /studio, /jobs, /billing, /admin, /share/:id
    ├── styles/tokens.css     # 延续暗色电竞主题 + 移动端响应式断点
    ├── types/api.ts          # 与本文档 Go JSON 字段 100% 一致的严格类型定义
    ├── api/
    │   ├── client.ts         # 统一 fetch（credentials:'include'，解析 {error,code} 抛出 ApiError）
    │   ├── auth.ts
    │   ├── jobs.ts
    │   ├── billing.ts
    │   └── admin.ts
    ├── context/AuthContext.tsx
    ├── components/
    │   ├── Navbar.tsx        # 导航栏 + 积分余额/月卡徽章 + 登录/登出入口 + 管理员入口
    │   ├── AuthModal.tsx     # 微信扫码登录 + Dev 一键登录（仅 dev_login_enabled 时展示）+ Steam32 绑定
    │   ├── TemplatePicker.tsx# 模板卡片 + 样片播放预览 + 高级模板角标
    │   ├── CostPreviewBar.tsx# 调用 POST /api/billing/estimate 实时展示明细/母带折扣/解锁引导
    │   ├── JobCard.tsx       # 任务状态/排队位次/高光表/视频播放/封面/复制带 ?t= 的分享链接/删除
    │   └── CheckoutModal.tsx # 订单收银台：Sandbox 一键模拟付款 & 微信 Native QR 码 + 轮询查单
    └── pages/
        ├── Studio.tsx        # 核心工作台（近期战绩查询+刷新同步、模板/画质/BGM/水印/角标/自定义片段/强制重录、实时计费条、最近任务）
        ├── Jobs.tsx          # 我的成片库（状态过滤、pollError 与 notice 严格分离、播放与分享、删除）
        ├── Billing.tsx       # 会员与积分中心（余额/冻结/月卡余量、SKU 购买、订单记录、邀请码复制/绑定/统计、积分流水）
        ├── Admin.tsx         # 管理后台（运营 KPI 卡片、全站任务表、订单表、用户列表与人工调账弹窗）
        └── Share.tsx         # 独立分享页（/share/:id?t=...）：支持 9:16 竖屏与 16:9 横屏播放、英雄 KDA 与高光表、一键做同款裂变按钮
```

#### 2.4.2 关键兼容性设计：既有 `api_test.go` Web 断言 100% 保持绿灯
经代码核查，[`internal/jobs/api_test.go`](../../internal/jobs/api_test.go#L1054-L1123) 存在 3 个 Web 契约测试：
1. `TestIndexHasForceAndDeleteControls`：调用 `NewServer(store, web.IndexHTML)`，断言 `GET /` 包含 `id="force"`、`强制重录`、`删除`、`DELETE`、`reused`；
2. `TestIndexPollErrorDoesNotPolluteNotice`：调用 `NewServer(store, web.IndexHTML)`，断言 `GET /` 包含既有单页的 `let notice = '';` / `let loadError = '';` 源码片段；
3. `TestSharePageServesHTML`：调用 `newTestServer(t)`，断言 `GET /share/abc123` 返回 `200 text/html` 且含 `DotaMoment`。

**零破坏双轨内嵌设计（`web/embed.go` + `internal/jobs/api.go`）**：
1. **保留 `web/index.html` 与 `web.IndexHTML()` 签名及语义不变**：确保 `TestIndexHasForceAndDeleteControls` 与 `TestIndexPollErrorDoesNotPolluteNotice` **一行不改 100% 通过**，同时也充当未运行 `vite build` 时纯 Go 编译的零依赖兜底页；
2. **新增 `web/dist/` 内嵌入口**（`web/embed.go`）：
   > **重要陷阱规避**：Go `//go:embed dist` 默认忽略以 `.` 开头的点文件（如 `.keep`），若未预构建前端产物会导致编译报错。**必须使用 `//go:embed all:dist`** 并在仓库保留 `web/dist/.keep`！
   ```go
   package web

   import (
       "embed"
       "io/fs"
   )

   //go:embed index.html
   var indexHTML []byte

   //go:embed all:dist
   var distEmbed embed.FS

   // IndexHTML 返回经典单页 HTML（保持向后兼容与既有单测契约）。
   func IndexHTML() []byte { return indexHTML }

   // DistFS 返回 Vite 构建产物子文件系统（仅当 dist/index.html 存在且非空时 ok=true）。
   func DistFS() (fs.FS, bool) {
       sub, err := fs.Sub(distEmbed, "dist")
       if err != nil {
           return nil, false
       }
       data, err := fs.ReadFile(sub, "index.html")
       if err != nil || len(data) == 0 {
           return nil, false
       }
       return sub, true
   }

   // SPAIndexHTML 优先返回 React SPA 的 dist/index.html，未构建时优雅回退至经典 index.html。
   func SPAIndexHTML() []byte {
       if sub, ok := DistFS(); ok {
           if data, err := fs.ReadFile(sub, "index.html"); err == nil && len(data) > 0 {
               return data
           }
       }
       return indexHTML
   }
   ```
3. **`jobs.Server` 路由装配（`internal/jobs/api.go`）**：
   - 新增字段 `WebFS fs.FS`（`NewServer` 默认为 `nil`）；
   - `cmd/server/main.go` 装配 `srv := jobs.NewServer(store, web.SPAIndexHTML)`，并在 `if fs, ok := web.DistFS(); ok { srv.WebFS = fs }` 时启用静态资源与 SPA 路由；
   - 路由规则：
     - `GET /assets/{path...}`：当 `s.WebFS != nil` 时，清理路径并调用 `fs.Stat(s.WebFS, cleanPath)` 校验——**若不存在、含 `..` 或 `info.IsDir()`（含 `/assets/` 自身）一律返回 `404 Not Found`**，禁止目录列表暴露；仅对存在的普通文件设置 `Cache-Control: public, max-age=31536000, immutable` 并使用 `http.ServeContent` / `FileServerFS` 返回 `200`；
     - `GET /share/{id}`：读取 `s.Web()`，若查到任务则注入 `InjectShareMeta`（与 Phase 1 完全一致；当 `AUTH_ENABLED=1` 且任务带 `share_token` 时，若 URL 携带合法 `?t=<token>` / `?share_token=<token>` 或当前用户为归属者/管理员才注入任务详情，防未授权枚举泄露英雄/KDA 信息！无有效凭证时返回默认 OG meta）；
     - `GET /` 及 SPA 客户端页面路径（`/studio`、`/jobs`、`/billing`、`/admin`）：当 `s.WebFS != nil` 时返回 `s.Web()`（`Content-Type: text/html; charset=utf-8`，`Cache-Control: no-cache`）；当 `s.WebFS == nil` 时保持仅 `/` 返回 `s.Web()`、其他路径 `404`（与既有单测 100% 一致）；
     - 未知 `/api/*` 兜底：注册 `mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { writeErr(w, http.StatusNotFound, "接口不存在") })`（在 Go 1.22+ `ServeMux` 中，任意显式注册的具体 `/api/...` 路由优先级均高于兜底前缀），确保**任意 HTTP Method（GET/POST/PUT/PATCH/DELETE）的未匹配 `/api/*` 路径一律返回 `404` JSON**，绝不回落 SPA HTML。
4. **React 端同步保障原有 UI 契约**：
   - 在 `Studio.tsx` 保留 `id="force"` 强制重录复选框与复用提示；
   - 在 `Jobs.tsx` 严格分离 `pollError` 与 `notice` 状态（轮询成功清空 `pollError` 而不覆盖持久化 `notice`），并用 Vitest 单元测试锁定该行为！

#### 2.4.3 构建环境与多阶段 `docker/Dockerfile.server`
- **本机开发环境实测**：本宿主机已安装 Node `v26.12.1` + npm `11.20.0`（路径 `/home/joker/.hermes/tools/node-26.12.1-linux-x64/bin`，以及 `pnpm 12.15.0`），构建前将 `/home/joker/.hermes/tools/node-26.12.1-linux-x64/bin` 加入 `PATH` 即可本地执行 `npm ci && npm run build` 与 `npm test`。
- **多阶段 `docker/Dockerfile.server`**：
  ```dockerfile
  ARG NODE_IMAGE=node:22-alpine
  ARG GO_IMAGE=golang:1.23

  FROM ${NODE_IMAGE} AS web-build
  ARG NPM_REGISTRY=https://registry.npmjs.org
  WORKDIR /frontend
  COPY frontend/package.json frontend/package-lock.json* ./
  RUN npm config set registry ${NPM_REGISTRY} \
   && if [ -f package-lock.json ]; then npm ci; else npm install; fi
  COPY frontend/ ./
  RUN VITE_OUT_DIR=/out/web-dist npm run build

  FROM ${GO_IMAGE} AS build
  # ...保留原有 GOPROXY / go mod download ...
  COPY . .
  # 先清理可能带入的旧静态产物，再拷入本轮刚构建的 web-dist，杜绝旧哈希文件残留。
  RUN rm -rf ./web/dist
  COPY --from=web-build /out/web-dist ./web/dist
  RUN go vet ./... \
   && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/server ./cmd/server \
   && mkdir -p /out/tmp && chmod 1777 /out/tmp

  FROM scratch
  # ...保持原纯静态运行层完全不变...
  ```
- **`.dockerignore`**：追加 `frontend/node_modules`、`web/dist/*` 与 `!web/dist/.keep`，既避免宿主机旧静态文件混入构建上下文，又确保 `web/dist/` 目录结构完好（仓库内仍可保留最新构建产物供本地 `go run ./cmd/server` 直接启动 React UI）。

---

### 2.5 前后端冻结 JSON 数据模型契约（Go Struct ↔ `frontend/src/types/api.ts`）

> 所有时间字段统一使用 Go `time.Time` 序列化为 **RFC3339 字符串**（如 `"2026-12-19T20:30:00Z"`）；金额统一为人民币分（`amount_fen: int`）；积分统一为整数（`int`）。Wave 1 三条并行轨道（Track A / B / C）必须 100% 严格遵守以下 JSON 字段名。

1. **统一错误响应体**（所有 `4xx`/`5xx` JSON 接口）：
   ```go
   type APIError struct {
       Error            string          `json:"error"`
       Code             string          `json:"code,omitempty"`              // "FEATURE_REQUIRES_LOGIN" | "GUEST_QUOTA_EXCEEDED" | "INSUFFICIENT_CREDITS" | "FORBIDDEN" | "UNAUTHORIZED"
       RequiredCredits  int             `json:"required_credits,omitempty"`
       AvailableCredits int             `json:"available_credits,omitempty"`
       Decision         *PolicyDecision `json:"decision,omitempty"`
   }
   ```
2. **`Job` 新增字段与 `POST /api/jobs` 响应扩展**（既有字段全部保留）：
   ```go
   // Job 新增字段（AUTH_ENABLED=0 时为空串/0，用 omitempty 保持既有响应整洁）
   UserID       string `json:"user_id,omitempty"`
   CostCredits  int    `json:"cost_credits,omitempty"`
   BillingState string `json:"billing_state,omitempty"` // "none" | "guest_quota" | "sub_quota" | "frozen" | "settled" | "refunded"
   ShareToken   string `json:"share_token,omitempty"`   // 仅归属者/管理员/创建响应可见；分享访客视图省略敏感计费字段

   // POST /api/jobs 200 响应（向后兼容既有 job_id/status/template_id/render_options/reused 字段）
   // 新增可选字段：priority, cost_credits, billing_state, share_token
   ```
3. **`Subscription`（`internal/billing`）**：
   ```go
   type Subscription struct {
       ID             string    `json:"subscription_id"`
       UserID         string    `json:"user_id"`
       PlanCode       string    `json:"plan_code"`       // "creator_monthly" | "creator_quarterly"
       Status         string    `json:"status"`          // "active" | "expired" | "cancelled"
       StartedAt      time.Time `json:"started_at"`
       ExpiresAt      time.Time `json:"expires_at"`
       MonthlyQuota   int       `json:"monthly_quota"`
       UsedQuota      int       `json:"used_quota"`
       QuotaRemaining int       `json:"quota_remaining"` // max(0, MonthlyQuota - UsedQuota)
       QuotaResetAt   time.Time `json:"quota_reset_at"`
       SourceOrderNo  string    `json:"source_order_no,omitempty"`
   }
   ```
4. **`SKU` 与 `PricingSummary`（`GET /api/billing/plans`）**：
   ```go
   type SKU struct {
       Code         string `json:"sku"`
       Kind         string `json:"kind"`                    // "credits" | "subscription"
       Name         string `json:"name"`
       Description  string `json:"description"`
       AmountFen    int    `json:"amount_fen"`
       Currency     string `json:"currency"`                // "CNY"
       Credits      int    `json:"credits,omitempty"`       // 积分包到账积分或订阅额外赠积分
       PlanCode     string `json:"plan_code,omitempty"`
       DurationDays int    `json:"duration_days,omitempty"`
       MonthlyQuota int    `json:"monthly_quota,omitempty"`
       Badge        string `json:"badge,omitempty"`         // 如 "最受欢迎" / "超值"
   }

   type PricingSummary struct {
       BaseRenderCredits      int      `json:"base_render_credits"`
       MasterReuseCredits     int      `json:"master_reuse_credits"`
       PremiumTemplateCredits int      `json:"premium_template_credits"`
       QualityHighCredits     int      `json:"quality_high_credits"`
       NoWatermarkCredits     int      `json:"no_watermark_credits"`
       CustomTagCredits       int      `json:"custom_tag_credits"`
       CustomClipsCredits     int      `json:"custom_clips_credits"`
       SignupBonusCredits     int      `json:"signup_bonus_credits"`
       ReferralInviterCredits int      `json:"referral_inviter_credits"`
       ReferralInviteeCredits int      `json:"referral_invitee_credits"`
       PremiumTemplateIDs     []string `json:"premium_template_ids"`
   }
   ```
5. **`LedgerEntry`（`GET /api/billing/ledger`）**：
   ```go
   type LedgerEntry struct {
       ID           int64     `json:"id"`
       UserID       string    `json:"user_id"`
       Kind         string    `json:"kind"`
       DeltaBalance int       `json:"delta_balance"`
       DeltaFrozen  int       `json:"delta_frozen"`
       BalanceAfter int       `json:"balance_after"`
       FrozenAfter  int       `json:"frozen_after"`
       RefType      string    `json:"ref_type,omitempty"`
       RefID        string    `json:"ref_id,omitempty"`
       Note         string    `json:"note,omitempty"`
       CreatedAt    time.Time `json:"created_at"`
   }
   ```
6. **`Order` 与 `JSAPIPrepayParams`（`internal/payment`）**：
   ```go
   type JSAPIPrepayParams struct {
       TimeStamp string `json:"timeStamp"`
       NonceStr  string `json:"nonceStr"`
       Package   string `json:"package"`   // "prepay_id=..."
       SignType  string `json:"signType"`  // "RSA"
       PaySign   string `json:"paySign"`
   }

   type Order struct {
       OrderNo         string             `json:"order_no"`
       UserID          string             `json:"user_id"`
       SKU             string             `json:"sku"`
       Title           string             `json:"title"`
       AmountFen       int                `json:"amount_fen"`
       Currency        string             `json:"currency"`
       Channel         string             `json:"channel"`  // "sandbox" | "native" | "jsapi"
       Provider        string             `json:"provider"` // "sandbox" | "wechat_v3"
       Status          string             `json:"status"`   // "pending" | "paid" | "closed" | "refunded"
       PayURL          string             `json:"pay_url,omitempty"`
       PrepayParams    *JSAPIPrepayParams `json:"prepay_params,omitempty"`
       ProviderTradeNo string             `json:"provider_trade_no,omitempty"`
       PaidAt          *time.Time         `json:"paid_at,omitempty"`
       ExpiresAt       time.Time          `json:"expires_at"`
       CreatedAt       time.Time          `json:"created_at"`
       UpdatedAt       time.Time          `json:"updated_at"`
   }
   ```
7. **Admin 响应模型（`internal/payment/admin_handlers.go`）**：
   ```go
   type AdminOverview struct {
       UsersTotal      int            `json:"users_total"`
       ActiveSubs      int            `json:"active_subs"`
       JobsTotal       int            `json:"jobs_total"`
       JobsToday       int            `json:"jobs_today"`
       JobsByStatus    map[string]int `json:"jobs_by_status"`
       QueueDepth      int            `json:"queue_depth"`
       InFlightJobs    int            `json:"inflight_jobs"`
       RevenueFenTotal int64          `json:"revenue_fen_total"`
       RevenueFenToday int64          `json:"revenue_fen_today"`
       PaidOrdersTotal int            `json:"paid_orders_total"`
       WorkerOnline    bool           `json:"worker_online"`
       ActiveWorkers   int            `json:"active_workers"`
   }

   type AdminJobItem struct {
       JobID        string    `json:"job_id"`
       UserID       string    `json:"user_id"`
       MatchID      int64     `json:"match_id"`
       Steam32ID    int64     `json:"steam32_id"`
       TemplateID   string    `json:"template_id"`
       Status       string    `json:"status"`
       Stage        string    `json:"stage"`
       Progress     int       `json:"progress"`
       Priority     int       `json:"priority"`
       CostCredits  int       `json:"cost_credits"`
       BillingState string    `json:"billing_state"`
       RetryCount   int       `json:"retry_count"`
       WorkerID     string    `json:"worker_id,omitempty"`
       Error        string    `json:"error,omitempty"`
       CreatedAt    time.Time `json:"created_at"`
       UpdatedAt    time.Time `json:"updated_at"`
   }

   type AdminUserItem struct {
       UserID        string     `json:"user_id"`
       Role          string     `json:"role"`
       Nickname      string     `json:"nickname"`
       Steam32ID     int64      `json:"steam32_id"`
       ReferralCode  string     `json:"referral_code"`
       Status        string     `json:"status"`
       Balance       int        `json:"balance"`
       Frozen        int        `json:"frozen"`
       ActivePlan    string     `json:"active_plan,omitempty"`
       SubExpiresAt  *time.Time `json:"sub_expires_at,omitempty"`
       CreatedAt     time.Time  `json:"created_at"`
   }

   type AdminCreditAdjustResult struct {
       OK       bool   `json:"ok"`
       UserID   string `json:"user_id"`
       Balance  int    `json:"balance"`
       Frozen   int    `json:"frozen"`
       LedgerID int64  `json:"ledger_id"`
   }
   ```

---

## 3. 多租户隔离、限流例外与安全细则（`AUTH_ENABLED=1`）

| 端点 | `AUTH_ENABLED=0`（本地默认） | `AUTH_ENABLED=1`（商业公网模式） |
| --- | --- | --- |
| `POST /api/jobs` | 无鉴权、无扣点、全局去重 | 校验访客配额 / 用户积分 / 月卡；去重仅限当前 `OwnerKey()`；服务端强制 `EvaluatePolicy`；原子冻结/扣配额与建库 |
| `GET /api/jobs` | 返回全部最近任务 | 仅返回 `user_id = caller.OwnerKey()` 的任务（管理员可走 `/api/admin/jobs` 查看全站） |
| `GET /api/jobs/{id}` | 全局可读 | 仅归属者、管理员、历史无归属任务（`user_id=""`），或携带正确 `?share_token=<token>`（或 `?t=<token>`）的分享访客可读；分享访客视图隐藏 `cost_credits`/`billing_state`/`worker_id` |
| `GET /api/jobs/{id}/video`<br>`GET /api/jobs/{id}/poster` | 全局可读 | 与 `GET /api/jobs/{id}` 同源校验（归属者 / 管理员 / 有效 `share_token` / 历史任务）；`decorateJobMediaURLs` **仅对控制面相对路径（`/api/jobs/...`）**自动附加 `?share_token=<token>`，绝不向静态外链 CDN URL 追加无关参数 |
| `DELETE /api/jobs/{id}` | 全局可删 | **仅归属者或管理员可删**（`share_token` 不可删，返回 `403`）；删除 `ready_to_render` 且已冻结/扣配额的任务时自动原子退款 |
| `GET /share/{id}` | 注入该任务 OG Meta | 仅当 `t`/`share_token` 匹配或当前 Cookie 为归属者/管理员或 `share_token==""` 时注入任务 OG Meta，否则返回通用站点 Meta |
| `POST /api/billing/webhooks/wechat` | 允许（供测试） | 豁免公网 IP 写限流器（`classifyRateLimitTier` 返回 `tierNone`），完全依赖微信 V3 RSA-SHA256 验签保护 |
| `/api/admin/*` | 需管理员会话或 `ADMIN_DEV_OPEN=1` | 严格 `RequireAdmin`（未登录 `401`，非管理员 `403`） |

---

## 4. 新增环境变量汇总（全部含安全默认值）

| 类别 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| **账号鉴权** | `AUTH_ENABLED` | `0` | `0`=本地零配置兼容模式，`1`=开启账号、隔离、权益与计费闭环 |
| | `AUTH_SESSION_SECRET` | 空（自动生成临时密钥） | HMAC 签名密钥（生产必配 32+ 字节随机串，重启不断开 Cookie） |
| | `AUTH_SESSION_TTL_DAYS` | `30` | 登录会话有效期（天） |
| | `AUTH_COOKIE_SECURE` | `0` | 生产 HTTPS（Caddy 后）设为 `1` |
| | `AUTH_DEV_LOGIN` | `0` | 本地/预发开发快捷登录开关（生产必须 `0`） |
| | `ADMIN_USER_IDS` | 空 | 逗号分隔的管理员 `user_id` 列表 |
| | `ADMIN_DEV_OPEN` | `0` | 仅限本地 `AUTH_ENABLED=0` 调试 `/api/admin/*` 使用 |
| | `GUEST_DAILY_LIMIT` | `2` | 单访客每日免费体验出片上限 |
| | `GUEST_DAILY_IP_LIMIT` | `4` | 单 IP 访客每日免费体验总上限（防清 Cookie 绕过） |
| **微信登录** | `WECHAT_WEB_APP_ID` / `WECHAT_WEB_APP_SECRET` | 空 | 微信开放平台网站应用凭证 |
| | `WECHAT_WEB_REDIRECT_URI` | `{PUBLIC_BASE_URL}/api/auth/wechat/callback` | 扫码登录回调地址 |
| | `WECHAT_MP_APP_ID` / `WECHAT_MP_APP_SECRET` | 空 | 微信小程序 `jscode2session` 凭证 |
| **定价权益** | `SIGNUP_BONUS_CREDITS` | `20` | 新用户首次注册赠礼积分 |
| | `PRICE_BASE_RENDER` / `PRICE_MASTER_REUSE` | `10` / `3` | 标准录制与母带复用基础积分 |
| | `PRICE_PREMIUM_TEMPLATE` / `PRICE_QUALITY_HIGH` | `2` / `5` | 高级模板与 1080p60 原画加价 |
| | `PRICE_NO_WATERMARK` / `PRICE_CUSTOM_TAG` / `PRICE_CUSTOM_CLIPS` | `3` / `3` / `5` | 去水印、自定义角标、自定义片段加价 |
| | `PREMIUM_TEMPLATE_IDS` | `douyin-headline-9x16` | 高级模板 ID 列表（逗号分隔） |
| | `REFERRAL_REWARD_INVITER` / `REFERRAL_REWARD_INVITEE` | `20` / `10` | 好友首次成片双方奖励积分 |
| **支付通道** | `PAYMENT_PROVIDER` | `sandbox` | `sandbox`（模拟支付）\| `wechat_v3`（微信支付 V3） |
| | `WECHAT_PAY_MCH_ID` / `WECHAT_PAY_APP_ID` / `WECHAT_PAY_MCH_SERIAL_NO` | 空 | 微信支付 V3 商户基础信息 |
| | `WECHAT_PAY_PRIVATE_KEY_PEM` / `WECHAT_PAY_PRIVATE_KEY_PATH` | 空 | 商户私钥 PEM 内容或文件路径 |
| | `WECHAT_PAY_API_V3_KEY` | 空 | 32 字节 APIv3 回调解密密钥 |
| | `WECHAT_PAY_PLATFORM_SERIAL_NO` | 空 | 微信支付平台证书/公钥序列号 |
| | `WECHAT_PAY_PLATFORM_PUBLIC_KEY_PEM` / `_PATH` | 空 | 平台公钥/证书 PEM（验签用） |
| | `WECHAT_PAY_NOTIFY_URL` | `{PUBLIC_BASE_URL}/api/billing/webhooks/wechat` | 支付结果回调 URL |

---

## 5. 并行开发文件归属与集成顺序（零冲突矩阵）

Phase 2 拆分为 **Wave 1（3 条完全无文件重叠的并行轨道）→ Wave 2（1 条控面总装集成轨道）**：

| 阶段 & 轨道 | 角色名 | 归属 Workstream | 独占新增/修改文件（其他轨道严禁触碰） | 独立验证命令 |
| --- | --- | --- | --- | --- |
| **Wave 1 · Track A** | `auth-billing-dev` | WS1 `internal/auth` + WS2 `internal/billing` | `internal/auth/store.go`<br>`internal/auth/token.go`<br>`internal/auth/wechat.go`<br>`internal/auth/middleware.go`<br>`internal/auth/handlers.go`<br>`internal/auth/auth_test.go`<br>`internal/billing/store.go`<br>`internal/billing/policy.go`<br>`internal/billing/handlers.go`<br>`internal/billing/billing_test.go` | `go test -race ./internal/auth/... ./internal/billing/...` |
| **Wave 1 · Track B** | `payment-dev` | WS3 `internal/payment` + Admin APIs | `internal/payment/store.go`<br>`internal/payment/gateway.go`<br>`internal/payment/sandbox.go`<br>`internal/payment/wechat_v3.go`<br>`internal/payment/service.go`<br>`internal/payment/handlers.go`<br>`internal/payment/admin_handlers.go`<br>`internal/payment/payment_test.go`<br>`internal/payment/wechat_v3_test.go`<br>`internal/payment/admin_test.go` | `go test -race ./internal/payment/...` |
| **Wave 1 · Track C** | `react-frontend-dev` | WS4 `frontend/` + `web/` + Dockerfile | `frontend/**`（含 `package.json`, `vite.config.ts`, `tsconfig.json`, `index.html`, `src/**`）<br>`web/embed.go`<br>`web/embed_test.go`<br>`web/dist/**`<br>`docker/Dockerfile.server`<br>`.dockerignore` | `npm run typecheck && npm test && npm run build` + `go test -race ./web/...` |
| **Wave 2 · Track D** | `phase2-integrator` | 控制面总装、多租户隔离、Reaper/Delete 退款闭环与全量联调 | `internal/jobs/store.go`<br>`internal/jobs/store_test.go`<br>`internal/jobs/middleware.go`<br>`internal/jobs/middleware_test.go`<br>`internal/jobs/reaper.go`<br>`internal/jobs/reaper_test.go`<br>`internal/jobs/api.go`<br>`internal/jobs/api_test.go`<br>`internal/jobs/phase2_e2e_test.go`<br>`cmd/server/main.go`<br>`docker-compose.prod.yml`<br>`docker/Caddyfile`<br>`.env.example` | `go vet ./... && go test -race ./...` |

### Wave 1 ↔ Wave 2 冻结对齐契约（防止接口漂移）
1. **`internal/auth` 导出契约**：
   - `ConfigFromEnv() Config`、`NewStore(db *sql.DB, cfg Config) (*Store, error)`（含 `Migrate()`）
   - `NewMiddleware(store *Store, cfg Config) *Middleware`（暴露 `Wrap(next http.Handler) http.Handler`、`RequireAuth`、`RequireAdmin`、`IdentityFromContext(ctx) Identity`）
   - `NewHandlers(store *Store, cfg Config, deps HandlerDeps) *Handlers`（暴露 `Register(mux *http.ServeMux)`；`HandlerDeps` 注入 `GetBillingSummary(userID)`、`OnUserLogin(ctx, guestOwnerKey, userID)`、`OnNewUser(ctx, userID)`、`ReferralStats(userID)`、`BindReferral(inviterID, inviteeID)`）
   - `(*Store).ConsumeGuestQuotaTx(tx *sql.Tx, guestID, clientIP string, now time.Time) error`、`(*Store).RefundGuestQuotaTx(tx *sql.Tx, guestID, clientIP, day string) error`、`(*Store).GetGuestQuota(guestID, clientIP string, now time.Time) (GuestQuotaStatus, error)`
2. **`internal/billing` 导出契约**：
   - `PricingConfigFromEnv() PricingConfig`、`NewStore(db *sql.DB, pricing PricingConfig) (*Store, error)`（含 `Migrate()`）
   - `NewPolicyEngine(pricing PricingConfig) *PolicyEngine`（暴露 `EvaluatePolicy(in PolicyInput) PolicyDecision`、`Catalog() []SKU`、`GetSKU(code string) (SKU, bool)`）
   - `NewHandlers(store *Store, policy *PolicyEngine, deps HandlerDeps) *Handlers`（暴露 `Register(mux *http.ServeMux)`；`HandlerDeps` 注入 `AuthEnabled bool`、`IdentityFromReq`、`HasMasterTape(matchID, steam32ID)`、`GetGuestQuota`）
   - 原子事务方法：`FreezeTx(tx, userID, amount, jobID)`、`SettleTx(tx, userID, amount, jobID)`、`RefundTx(tx, userID, amount, jobID)`、`ConsumeSubQuotaTx(tx, subID)`、`RefundSubQuotaTx(tx, userID)`、`GrantTx(tx, userID, amount, kind, refType, refID, idemKey, note)`、`ActivateSubscriptionTx(tx, userID, planCode, durationDays, monthlyQuota, bonusCredits, orderNo)`、`TriggerReferralRewardTx(tx, inviteeUserID, jobID)`、`AdminAdjust(userID, delta, reason, idemKey, operatorID)`。
3. **`internal/payment` 导出契约**：
   - `ConfigFromEnv() Config`、`NewStore(db *sql.DB) (*Store, error)`、`NewGateway(cfg Config) (Gateway, error)`
   - `NewService(store *Store, gw Gateway, catalog CatalogProvider, fulfiller Fulfiller, cfg Config) *Service`
   - `NewHandlers(svc *Service, idProvider IdentityProvider) *Handlers`（暴露 `Register(mux *http.ServeMux)`）
   - `NewAdminHandlers(backend AdminBackend, orderStore *Store, idProvider IdentityProvider, authEnabled, devOpen bool) *AdminHandlers`（暴露 `Register(mux *http.ServeMux)`；当 `authEnabled==true` 时强制忽略 `devOpen`）
   - `(*Service).StartReconciler(ctx context.Context)`（随 `bgWG` 优雅退出）。
4. **`web` 导出契约**：
   - `web.IndexHTML() []byte`（保持原样返回 `web/index.html`）
   - `web.DistFS() (fs.FS, bool)`（底层 `//go:embed all:dist`）
   - `web.SPAIndexHTML() []byte`

---

## 6. 验证与测试矩阵

### 6.1 Go 控制面测试清单（须全量通过 `go vet ./... && go test -race ./...`）
- **`internal/auth/auth_test.go`**：
  - 访客签名 Cookie 签发、篡改拒绝与每日限额（`gid` 与 `ip` 双维度）消费/超限/回滚；
  - `dev-login` 在 `AUTH_DEV_LOGIN=0` 时返回 `403`，开启时创建会话并写 `dm_session` Cookie；同 `username` 重复登录复用账号且 `initial_credits` 仅首建发放一次；
  - Web Cookie 与小程序 `Authorization: Bearer` 双通道认证与 `logout` 立即失效；
  - 微信网页 OAuth2 授权 URL、`state` 篡改/过期拒绝、mock 微信接口回调换 token + `unionid` 关联账号 + 防开放重定向；
  - 微信小程序 `jscode2session` mock 登录；
  - `PATCH /api/me/steam32` 校验与绑定/解绑；
  - 邀请码绑定（正常绑定、自邀 409、重复绑定 409、不存在 404）。
- **`internal/billing/billing_test.go`**：
  - `EvaluatePolicy` 全矩阵表驱动测试：开放模式 / 访客 / 积分用户 / 有效月卡（额度内 & 超额 5 折 & 季卡 30 天滚动重置 `quota_reset_at`）/ 管理员；校验访客越权 403、余额不足 402、母带复用折扣、服务端强制水印与优先级；
  - 积分账本并发冻结竞态压测（10 协程并发争抢仅够 1 次任务的余额 → 严格 1 成功 9 失败，`balance >= 0`）；
  - 冻结 → 核销、冻结 → 退款、重复核销/重复退款幂等、`SettleTx` 拒绝已退（`ErrAlreadyRefunded`）或未冻（`ErrFreezeNotFound`）、`RefundTx` 拒绝已核销（`ErrAlreadySettled`）；
  - 月卡新购与续期时长叠加 + 额外赠积分（`order:sub_bonus:<order_no>` 幂等）；
  - 邀请返点仅在被邀请人首单成功时触发一次，二单不再重复发奖。
- **`internal/payment/payment_test.go` & `wechat_v3_test.go` & `admin_test.go`**：
  - `SandboxGateway` 创建订单 → 模拟支付 → 积分/月卡到账 → 重复支付幂等；沙箱模式下微信回调接口返回 `403`；切换 `wechat_v3` 后沙箱支付接口返回 `403` 且下单 `channel=sandbox` 返回 `400`；
  - `WeChatPayV3Gateway` 缺密钥 fail-closed 报错；使用测试现场生成的 RSA-2048 密钥对验证：Native & JSAPI（含无 `MPOpenID` 返回 `400`）出站请求 `WECHATPAY2-SHA256-RSA2048` 签名头合法性、AES-256-GCM 回调加密与解密、合法回调入账、伪造签名 401、超时重放（>300s）401、`appid`/`mchid`/`currency`/`amount.total` 篡改 400、主动 `QueryOrder` 补单与过期关单；
  - `AdminHandlers`：未登录 401、普通用户 403、管理员 200（概览/任务/订单/用户列表/手工正负调账、同 `idempotency_key` 重放幂等及余额不可为负保护）；验证 `AUTH_ENABLED=1` 时强制忽略 `ADMIN_DEV_OPEN=1`。
- **`web/embed_test.go`**：
  - 验证 `web.IndexHTML()`、`web.DistFS()`、`web.SPAIndexHTML()` 均正常工作且 `all:dist` 嵌入不因点文件失效。
- **`internal/jobs/phase2_e2e_test.go` & `reaper_test.go` & `api_test.go`**：
  - 全量既有 `api_test.go` / `store_test.go` / `reaper_test.go` 在 `AUTH_ENABLED=0` 下零修改全绿；
  - `AUTH_ENABLED=1` 端到端闭环：
    1. 访客连交 2 单成功、第 3 单返回 `402 GUEST_QUOTA_EXCEEDED`；访客伪造 `quality: high` 返回 `403`；访客 `watermark: nil` 连续提交两次相同对局，第二次命中 `reused: true` 且仅扣 1 次配额（即使配额已满）；
    2. 注册用户获赠 20 积分 → 提交任务冻结 10 积分 → 相同请求（含 `watermark: nil`）再提交命中 `reused: true` 不重复扣点 → Worker 上传 `done` 同事务核销 10 积分并触发邀请人/被邀请人返点；
    3. 全失败路径单事务退款闭环：`analyze` 失败自动退还、Worker `result=failed` 自动退还、`Reaper` 超时失败自动退还、启动 `RecoverInFlight` 自动退还、删除 `ready_to_render` 同事务退还（且访客登录后任务失败不产生脏 `gid:u_...` 键）；
    4. 多租户隔离：用户 A 的任务用户 B 列表不可见、`GET`/`DELETE` 返回 `403`，但凭 `share_token` 可读 `GET /api/jobs/{id}` 与 `/video`（且仅相对路径追加 `?share_token=`，不污染外链 CDN URL）、仍不可 `DELETE`；
    5. 支付闭环：沙箱下单购买 `sub_creator_monthly` → 模拟支付 → 提交 1080p60 + 去水印 + 自定义角标任务 `cost_credits=0` 且 `priority=10` 优先于普通任务被 Worker 领取；
    6. SPA 嵌入服务：挂载 `web.DistFS()` 后 `/`、`/jobs`、`/billing`、`/admin` 返回 SPA HTML，`/assets/*` 返回正确静态文件与 200 `immutable` 缓存头（`/assets/` 目录及不存在资源返回 404 且无 `immutable` 头），`/share/{id}` 动态注入 OG Meta，任意 Method 的 `/api/nonexistent` 返回 `404` JSON。

### 6.2 Frontend 测试与构建清单
在 `frontend/` 下（确保 `node` 与 `npm` 在 `PATH` 中）：
1. `npm run typecheck`（`tsc --noEmit`）零类型错误；
2. `npm test`（Vitest + React Testing Library）：
   - `Studio` 组件：表单参数与实时 `estimate` 计费条联动、高级功能锁定态提示、强制重录复选框（`id="force"`）与复用提示；
   - `Jobs` 组件：`pollError` 与 `notice` 严格分离（轮询瞬断不覆盖操作提示，恢复后自动清空 `pollError`）、删除按钮与分享链接复制；
   - `Billing` 组件：SKU 展示、沙箱下单与一键支付流程、积分流水渲染；
   - `Share` 组件：携带 `?t=` 参数请求任务与视频播放地址、9:16 竖屏容器样式与裂变 CTA。
3. `npm run build`：成功生成 `web/dist/index.html` 与 `web/dist/assets/*` 且无打包警告/错误。

---

## 7. 风险与回滚策略
- **一键开关回滚**：生产环境只需将 `AUTH_ENABLED=0` 即可立即退回 Phase 1 开放稳态模式，且所有既有任务与媒体文件 100% 兼容。
- **数据迁移安全**：所有新增表均为 `CREATE TABLE IF NOT EXISTS`，`jobs` 表仅做幂等 `ADD COLUMN` 增量迁移，不改写既有列；发版前常规备份 `data/jobs.db`。
- **微信商户与备案并行不阻塞**：在备案与微信支付商户号审批期间，测试/预发环境运行 `PAYMENT_PROVIDER=sandbox` + `AUTH_DEV_LOGIN=1` 完成全链路验收；资质下发后仅需在 `.env` 填入 `WECHAT_WEB_*` / `WECHAT_MP_*` / `WECHAT_PAY_*` 并将 `PAYMENT_PROVIDER=wechat_v3`、`AUTH_DEV_LOGIN=0` 即可零代码切换至生产商业模式。
