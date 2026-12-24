# DotaMoment Phase 7（Stage A：`v0.7-growth`）技术细化方案与冻结契约

> **阶段定位**：增长裂变、公开广场社区、福利兑换码、邀请里程碑、赛后自动成片与创作者高光生涯（C → B → A 演进路线第三阶段）  
> **前置基线**：Phase 6（`v0.6-creative`，`0ba2ec3`）动态机位、SSOT 中文高光标签、战况解说条与剪映草稿升级已全栈验收落地。  
> **适用范围**：本文档为 Stage A（WS1–WS5）Go 控制面、Web 前端与微信小程序三端协同的冻结接口契约基线。

---

## 1. 五大 Workstream 与硬性工程约束

### 1.1 Workstream 总览

1. **WS1 — 福利兑换码系统（Promo / Redeem Codes）**
   - 新增 SQLite 表 `promo_codes` 与 `promo_redemptions`（启动自动幂等迁移，单连接 `MaxOpenConns(1)` 事务内零嵌套 `s.db` 查询）。
   - 支持两类奖励：`credits`（发放可用积分并写入 `credit_ledger`）与 `trial_sub`（开通或顺延 `creator_sub` 体验会员与额度）。
   - 提供用户兑换端点 `POST /api/promo/redeem` 与管理员增查启停端点 `GET/POST /api/admin/promos`、`PATCH /api/admin/promos/{id}`（含操作审计日志）。
   - 兑换成功后若注入埋点仓库，自动落库 `promo_redeem` 服务端事件。

2. **WS2 — 公开广场与分享互动（Public Showcase Gallery & Engagement）**
   - 迁移 `jobs` 表新增 `is_public`、`is_featured`、`view_count`、`like_count`，新增防刷表 `job_likes` 与 `job_views`（按小时分桶去重）。
   - 支持开关 `SHOWCASE_REQUIRE_APPROVAL`（默认 `0` 免审直出；设 `1` 时需管理员精选后在广场展示，投稿返回 `pending_review: true`）。
   - 提供作者投稿/撤回 `PATCH /api/jobs/{id}/publish`、广场列表 `GET /api/showcase`、点赞 `POST /api/showcase/{id}/like`、浏览计数 `POST /api/showcase/{id}/view` 及管理员精选/下架 `PATCH /api/admin/jobs/{id}/feature`。
   - 对公开展出的广场成片，`/api/jobs/{id}/video`、`/poster`、`/cover` 无需登录态或 `share_token` 即可直接播放访问。

3. **WS3 — 邀请阶梯里程碑与增长埋点（Referral Milestones & Analytics）**
   - 新增幂等表 `referral_milestones (inviter_user_id, milestone_key, reward_kind, reward_value, granted_at, PRIMARY KEY(inviter_user_id, milestone_key))`。
   - 当被邀请人完成首次成片触发邀请返点、累计成功邀请人数跨过 `3` / `10` 人门槛时，在同事务内幂等发放里程碑奖励：
     - 满 3 人：`+30` 积分（可通过 `REFERRAL_MILESTONE_3_CREDITS` 配置）；
     - 满 10 人：`7` 天 `creator_sub` 体验卡 + `10` 次额度（可通过 `REFERRAL_MILESTONE_10_TRIAL_DAYS` / `REFERRAL_MILESTONE_10_TRIAL_QUOTA` 配置）。
   - `GET /api/me/referral` 增量返回 `milestones` 与 `next_milestone`。
   - `internal/analytics` 放行 4 个增长事件：`showcase_open`、`showcase_clone_click`、`promo_redeem`、`poster_download`，并在 `/api/admin/funnel` 返回 `growth` 汇总。

4. **WS4 — 赛后高光自动成片与触达增强（Watcher Auto-Render & Notify Reach）**
   - 迁移 `match_watches` 表新增 `auto_render`、`auto_render_daily_limit`（1..5，默认 2）、`email_notify`，迁移 `watch_alerts` 表新增 `auto_job_id`。
   - 保持 `GET/PUT /api/me/watch` 规范路由兼容，同时提供 `GET/PUT /api/creator/watch` 别名；返回 `auto_rendered_today`。
   - `Watcher` 注入可选 `AutoRenderer` 与 `AlertNotifier` 钩子：
     - 开启 `auto_render` 且满足高光门槛时，**仅当用户持有有效 `creator_sub` 且 `quota_remaining > 0` 且当日自动渲染次数未超上限**时自动入队（**绝不扣减付费积分**），并将 `job_id` 回写 `watch_alerts.auto_job_id`。
     - 触发新提醒或自动入队时，按冷却防骚扰策略尽力推送微信订阅消息或已验证邮箱邮件通知。

5. **WS5 — 创作者高光生涯（Creator Recap）**
   - 提供 `GET /api/me/recap?days=30`（支持 `7` / `30` / `0` 全部），聚合总任务数、已完成成片数、累计高光数、累计浏览/获赞、本命英雄榜（`top_heroes`）、高分名场面榜（`top_clips`）、最常用模板（`favorite_template`）与按周趋势（`weekly_trend`）。

### 1.2 硬性工程约束

- **零新增外部 Go 依赖**：`git diff 0ba2ec3 -- go.mod go.sum` 为空。
- **单连接 SQLite 零死锁**：严禁在已打开 `*sql.Tx` 内通过 `s.db` 发起查询；所有 `sql.Rows` 必须在后续 SQL 前显式关闭。
- **向后兼容**：既有接口、测试与默认配置行为 100% 保持兼容。

---

## 2. 冻结跨栈接口契约

### 2.1 WS1 — 福利兑换码

- `POST /api/promo/redeem`（需登录）
  - 请求体：`{"code": "DOTA2026"}`
  - 错误码：`404 PROMO_NOT_FOUND`、`400 PROMO_DISABLED`、`400 PROMO_EXPIRED`、`409 PROMO_EXHAUSTED`、`409 PROMO_ALREADY_REDEEMED`
  - 成功 `200`：
    ```json
    {
      "ok": true,
      "code": "DOTA2026",
      "reward_kind": "credits",
      "credits_granted": 50,
      "trial_days": 0,
      "trial_quota": 0,
      "balance": 70,
      "subscription": null,
      "message": "兑换成功，已到账 50 积分"
    }
    ```
- `GET /api/admin/promos?limit=50&offset=0` → `200 {"items": PromoCode[], "total": N}`
- `POST /api/admin/promos` → 请求体 `{code?, prefix?, count?(1..50), reward_kind, credits_amount?, trial_days?, trial_quota?, max_uses, per_user_limit?, campaign?, expires_at?, note?}` → `201 {"items": PromoCode[]}`
- `PATCH /api/admin/promos/{id}` → 请求体 `{status: "active"|"disabled", note?}` → `200 {"ok": true, "promo": PromoCode}`

### 2.2 WS2 — 公开广场与分享互动

- `Job` JSON 增量字段：`is_public`、`is_featured`、`view_count`、`like_count`、`liked_by_me`。
- `AdminJobItem` JSON 增量字段：`is_public`、`is_featured`、`view_count`、`like_count`。
- `PATCH /api/jobs/{id}/publish`（归属者或管理员，要求 `status == "done"`）
  - 请求体：`{"is_public": true}`
  - 响应 `200`：`{"ok": true, "job_id": "...", "is_public": true, "is_featured": false, "pending_review": false}`
- `GET /api/showcase?sort=featured|hot|latest&aspect=16:9|9:16&hero=&limit=20&offset=0`（公开）
  - 响应 `200`：`{"items": ShowcaseItem[], "total": N, "require_approval": false}`
  - `ShowcaseItem` 字段：`job_id`, `share_token`, `author_nickname`, `template_id`, `template_name`, `aspect`, `hero_name`, `hero_cn`, `kills`, `deaths`, `assists`, `win?`, `top_label_cn`, `top_summary?`, `clip_count`, `video_url`, `poster_url`, `cover_url`, `is_featured`, `view_count`, `like_count`, `liked_by_me`, `render_options?: {bgm?, quality?, show_callout?}`, `created_at`
- `POST /api/showcase/{id}/like`（公开/登录/访客，按用户/访客/IP 哈希去重）
  - 请求体：`{}`（切换）或 `{"like": true|false}`
  - 响应 `200`：`{"ok": true, "job_id": "...", "liked": true, "like_count": 1}`
- `POST /api/showcase/{id}/view`（公开/登录/访客，按 actor+job+hour 去重）
  - 响应 `200`：`{"ok": true, "job_id": "...", "view_count": 1}`
- `PATCH /api/admin/jobs/{id}/feature`（管理员，写审计日志）
  - 请求体：`{"is_featured"?: bool, "is_public"?: bool, "reason"?: string}`
  - 响应 `200`：`{"ok": true, "job_id": "...", "is_public": true, "is_featured": true}`

### 2.3 WS3 — 邀请里程碑与埋点

- `GET /api/me/referral` 新增字段：
  - `milestones`: `Array<{key, target_count, reward_kind, reward_value, reward_label, unlocked, unlocked_at?}>`
  - `next_milestone`: `{key, target_count, remaining, reward_label}`（全部解锁时省略）
- 新增埋点白名单事件：`showcase_open`、`showcase_clone_click`、`promo_redeem`、`poster_download`。

### 2.4 WS4 — 赛后监测自动成片

- `GET/PUT /api/me/watch` 与别名 `GET/PUT /api/creator/watch`：
  - 请求新增可选字段：`auto_render`、`auto_render_daily_limit`（夹紧 `1..5`）、`email_notify`
  - 响应 `watch` 及顶层返回 `auto_rendered_today`
- `WatchAlert` 新增字段：`auto_job_id`（非空时输出）

### 2.5 WS5 — 创作者高光生涯

- `GET /api/me/recap?days=30`（需登录；支持 `7`、`30`、`0` 全部）：
  ```json
  {
    "days": 30,
    "total_jobs": 12,
    "done_jobs": 10,
    "total_clips": 28,
    "total_views": 340,
    "total_likes": 45,
    "top_heroes": [{"hero_name": "npc_dota_hero_nevermore", "hero_cn": "影魔", "count": 4, "wins": 3, "avg_kills": 14.5}],
    "top_clips": [{"job_id": "...", "match_id": 12345, "hero_cn": "影魔", "label_cn": "暴走", "summary": "...", "score": 98, "created_at": "..."}],
    "favorite_template": {"template_id": "cinema-combat-16x9", "count": 6},
    "weekly_trend": [{"week": "2026-W51", "jobs": 4}]
  }
  ```

---

## 3. 新增环境变量

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `SHOWCASE_REQUIRE_APPROVAL` | `0` | 广场投稿是否需管理员精选审核后展示（`0`=投稿即公开，`1`=需管理员设为精选） |
| `REFERRAL_MILESTONE_3_CREDITS` | `30` | 累计邀请满 3 位好友首次成片额外赠送积分 |
| `REFERRAL_MILESTONE_10_TRIAL_DAYS` | `7` | 累计邀请满 10 位好友首次成片赠送体验会员天数 |
| `REFERRAL_MILESTONE_10_TRIAL_QUOTA` | `10` | 累计邀请满 10 位好友首次成片赠送体验会员额度次数 |
