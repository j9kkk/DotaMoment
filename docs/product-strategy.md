# DotaMoment 产品化演进战略目标与开发计划

本文档在既有商业化基线（[`docs/roadmap.md`](roadmap.md)）与爆款内容调研（[`docs/viral-templates-research.md`](viral-templates-research.md)）之上，结合当前代码库真实工程状态，定义 DotaMoment 从“自托管高光引擎”演进为“可公网运营、可闭环变现的商业化产品”的**战略目标、架构取舍、五阶段开发计划与风险预案**。

> **阶段门控推进原则（Stage-Gated Execution）**
> 本计划按 Phase 1 → Phase 5 渐进推进。**每个阶段正式编码前，必须先基于当时代码库与上一阶段验收结果产出该阶段的细化技术方案与验收目标**（如 Phase 1 对应 [`docs/phase1-spec.md`](phase1-spec.md)，后续 Phase 2–5 启动前依次产出 `phase2-spec.md` … `phase5-spec.md`），经评审确认无接口/文件冲突且满足向后兼容后，再启动并行实现。

---

## 一、现状盘点：核心壁垒与 6 大产品化断层

### 1. 已验证的工程与产品壁垒（`v0.1 → v0.2+`）

- **无头 GPU 自动化录制与干净母带复用**：基于 sway headless + Xwayland + VConsole2 + VAAPI 硬件编码（[`renderer/recorder.py`](../renderer/recorder.py)、[`docs/renderer-worker.md`](renderer-worker.md)），录制原始干净母带并持久化至 `data/clips/{match_id}_{steam32_id}/`；同一对局切换模板、画质、BGM 或角标时跳过 Dota 2 录制实现秒级重合成，显著摊薄单机 GPU 边际成本。
- **中文高光识别与爆款包装能力**：内置全量 128 英雄中文名与肖像素材，支持多类高光识别（暴走/四杀/三杀/双杀/抢盾/团战/超神 + 自定义时间段 + 峰值 `KeyEvents`），具备 8 套声明式模板（[`docs/templates.md`](templates.md)）、真实 CC0 BGM 节拍/Drop 拼接（[`renderer/audio_beats.py`](../renderer/audio_beats.py)）以及动态变速混剪引擎（[`renderer/montage.py`](../renderer/montage.py)）。
- **单机轻资产稳态基础**：Go 控制面已落地 SQLite WAL 任务队列（[`internal/jobs/store.go`](../internal/jobs/store.go)）、优先级调度（`priority DESC, created_at ASC`）、`queue_position`、参数级去重以及后台 TTL + 低水位 LRU 防爆盘清理器（[`internal/jobs/cleanup.go`](../internal/jobs/cleanup.go)）。

### 2. 阻断公网运营与变现的 6 大产品化断层（代码级诊断）

| 断层领域 | 代码现状与证据 | 对产品化的直接影响 |
| --- | --- | --- |
| **1. 零鉴权与零隔离** | [`internal/jobs/api.go`](../internal/jobs/api.go) 中所有公开接口与 `/api/worker/*` 均无鉴权与限流；`GET /api/jobs` 全局可见、`DELETE /api/jobs/{id}` 可删除任意任务 | 公网暴露即面临刷单打爆单机 GPU、数据串访、伪造 Worker 领取任务或上传恶意视频的高危风险 |
| **2. 权益未在服务端闭环** | [`internal/jobs/api.go`](../internal/jobs/api.go) 直接信任客户端传入的 `quality` / `watermark` / `custom_tag` / `custom_clips`；`priority` 无权益绑定；缺少用户、会员、订单与积分账本表 | 无法区分免费体验、积分包与创作者月卡用户，无法防止越权使用 1080p60 原画与去水印，商业模式无法闭环 |
| **3. 媒体分发耦合单机带宽** | 成片与样片直接由 Go 控制面经 `http.ServeFile` 从本地磁盘输出，且服务默认以 `network_mode: host` 暴露（[`docker-compose.yml`](../docker-compose.yml)） | 微信群一旦出现爆款转发，几十 MB MP4 并发拉流会瞬间打满单机上行带宽，并拖垮控制面接口响应 |
| **4. 渲染韧性与可观测性不足** | 仅在进程启动时执行 `RecoverInFlight()`（[`cmd/server/main.go`](../cmd/server/main.go)），运行期无租约/心跳超时回收；`logRequests` 为空实现（[`internal/jobs/api.go`](../internal/jobs/api.go)）；Dota 2 更新易引发回放不兼容或硬编码坐标漂移（[`renderer/recorder.py`](../renderer/recorder.py)） | Worker 假死会导致任务永久卡在 `rendering`；游戏版本更新或磁盘/队列异常时无法自动发现、告警与自愈 |
| **5. 上游依赖与单机算力脆弱** | [`internal/replay/replay.go`](../internal/replay/replay.go) 与 [`internal/replay/recent.go`](../internal/replay/recent.go) 依赖免费 OpenDota API（无 API Key 配置、内存短缓存）；当前提交任务直接进入全流程，未预览确认高光即消耗数分钟 GPU 录制 | 稍有公网并发即触发 OpenDota `429` 限流；误提交或高光不符预期造成高比例无效 GPU 算力浪费 |
| **6. 前端单体与微信裂变缺口** | [`web/index.html`](../web/index.html) 已达 1,919 行单文件；`/share/{id}` 返回通用 SPA HTML，无动态 OG/微信卡片元信息；尚未建设微信小程序端 | 难以持续迭代登录、支付、会员与工作台；微信群内分享为裸链接形态，缺乏“群卡片预览 → 一键出片 → 订阅消息推送”主裂变闭环 |

---

## 二、产品化演进战略目标

坚持 [`docs/roadmap.md`](roadmap.md) 既定商业化定稿（**国内中文圈层、C 端玩家 + 小主播双客群、单机轻资产先验证正现金流、积分包 + 创作者月卡**），确立 **北极星指标 + 五阶段里程碑** 演进框架。

### 1. 北极星指标（North Star Metrics）

1. **单机有效日产能（Effective Clips / GPU-Day）**：单台 GPU 宿主机日均成功交付成片 ≥ 120 条（含母带秒级复用），端到端渲染成功率 ≥ 95%。
2. **社交裂变系数（分享转化漏斗）**：成片分享打开率 ≥ 35%，新访客经由 H5 分享页或微信小程序卡片完成首次查战绩/出片的转化率 ≥ 12%。
3. **商业化单元经济（Unit Economics）**：单机月度净营收覆盖电费、CDN/存储、域名与上游 API 成本并验证正向现金流（付费转化率 ≥ 3%～5%，创作者月卡次月留存率 ≥ 40%）。

### 2. 五阶段演进里程碑与退出标准（Exit Criteria）

| 阶段 | 版本定位 | 预计周期 | 核心战略目标 | 量化验收标准（Exit Criteria） |
| --- | --- | --- | --- | --- |
| **Stage 1（Phase 1）** | `v0.3-alpha` 公测稳态底座 | 第 1–2 周 | 补齐公网安全、媒体分发、任务自愈与运维告警，实现 7×24 无人值守运行 | `/api/worker/*` 强制 Token 鉴权；公开 API 限流与 `slog` 结构化日志生效；支持 Local/S3(OSS/COS) 成片与封面分发及动态 `/share/{id}` OG 元信息；后台 Lease Reaper 超时回收生效；`OPENDOTA_API_KEY` + 429 退避 + 持久化缓存就绪；现有 Go/Python 单测 100% 绿灯，连续 7 天无人干预渲染成功率 ≥ 95% |
| **Stage 2（Phase 2）** | `v0.3-beta` 账号与变现闭环 | 第 3–5 周 | 跑通“登录绑定 → 权益裁决 → 支付充值/扣点 → 失败自动退还 → 邀请返点”闭环 | 微信登录与 Steam32 绑定上线；积分账本（冻结/核销/退款）与微信支付 V3 对账压测通过；免费/积分/月卡权益 100% 服务端强制校验；前端完成工程化拆分并上线轻量管理后台 `/admin` |
| **Stage 3（Phase 3）** | `v0.3 GA` 微信生态裂变发布 | 第 6–8 周 | 打通微信开黑群传播主航道，完成首批真实用户冷启动与商业验证 | ICP 备案、小程序主体与微信支付过审上线；实现群卡片直达播放、一键保存相册、战绩提交、订阅消息推送；核心转化漏斗埋点上线；完成 50–100 位种子玩家 + 10–20 位切片创作者公测并产生首批复购订单 |
| **Stage 4（Phase 4）** | `v0.4` 创作者护城河 | 第 9–12 周 | 深挖小主播与高频玩家 LTV，最大化单机 GPU 有效产出比 | 上线“先解析预览、后确认渲染”、一鱼两吃（16:9 + 9:16 同步联出）、自动封面图与爆款文案、剪映草稿导出（`pyJianYingDraft`）、月卡赛后自动监测；月卡收入占比 ≥ 50% |
| **Stage 5（Phase 5）** | `v1.0` 弹性算力与生态扩展 | 收入验证后触发 | 仅在晚高峰持续排队 > 15–20 分钟且净收入稳定覆盖 ≥ 2× 新增算力成本时扩容 | 多 Worker 租约调度（`needs_record` GPU 节点与 `compose_only` CPU 节点分流）；母带对象存储共享；数据层平滑支持 PostgreSQL |

---

## 三、五大核心架构与产品取舍决策

1. **「先解析预览，再确认渲染」两段式体验（兼容一键直出）**
   - 约 10 秒完成 `.dem` 解析并展示本局识别到的候选高光（时间点、事件类型、KDA），允许用户勾选/微调片段与模板后再扣点送入 GPU 录制；普通 C 端用户亦保留一键极速出片入口。
   - **取舍收益**：大幅削减无效 GPU 录制时长与客诉退款，直接抬升单机日产能。
2. **控制面与大文件分发解耦（对象存储 OSS/COS + CDN）**
   - 抽象统一的 `StorageProvider`（保留本地磁盘零配置模式用于自托管开发，生产一键切换 S3 兼容 OSS/COS + CDN 签名/公开域名），成片与静态封面图异步/同步推送对象存储，对外仅交付 CDN HTTPS 地址。
   - **取舍收益**：单机家用/轻量宽带彻底摆脱并发拉流瓶颈，天然满足微信小程序合法下载域名与防盗链要求。
3. **「预冻结 → 成片核销 → 失败自动回滚」积分账本模型**
   - 杜绝直接扣减余额带来的失败人工退款成本；每笔渲染任务对应幂等账本流水（`frozen → settled | refunded`），服务端统一按用户套餐覆盖/校验 `priority`、`quality`、`watermark`、`custom_tag`。
   - **取舍收益**：保证资金零差错与可审计对账，支撑高并发幂等重试与邀请返利结算。
4. **Dota 2 防漂移与单机 Worker 自治机制**
   - 控制面引入后台 **Lease Reaper**（定时回收心跳超时的 `rendering` / `analyzing` 任务并受控重试），配合 `/healthz` & `/readyz` 探针、Webhook 实时告警及低峰期 Dota 2 更新 + 金丝雀冒烟巡检脚本（`scripts/update-dota2-canary.sh`）。
   - **取舍收益**：将“人工盯守重启的脚本集群”升级为可 7×24 无人值守运行的生产单机节点。
5. **前端渐进式工程化与双端同构 API**
   - 将单体 [`web/index.html`](../web/index.html) 逐步演进为现代前端工程（Vite + Vue 3 / React + TypeScript），构建产物仍支持嵌入或交由反向代理/CDN 托管；服务端为 `GET /share/{id}` 注入动态 OG/微信分享元信息；微信小程序 100% 复用同一套 REST API、账号与积分体系。

---

## 四、分阶段开发计划（WBS 路线图）

> 每个 Phase 启动前均需产出对应 `docs/phaseN-spec.md` 细化设计文档，冻结接口契约、数据结构、并行文件归属与验收测试用例。

### Phase 1（Week 1–2）：公测安全底座与单机生产稳态（`v0.3-alpha`）

详细设计与验收标准见 [`docs/phase1-spec.md`](phase1-spec.md)。

- **WS1 安全、鉴权与可观测性（Go 控制面）**
  - `/api/worker/*` 增加 `Authorization: Bearer <WORKER_TOKEN>` 鉴权与 `X-Worker-ID` 标识（未配置时保持本地开发零配置兼容，配置后强制校验）。
  - 公开 API 接入按 IP 维度的令牌桶限流与单 IP 在途任务上限保护。
  - 实现基于 `log/slog` 的结构化访问日志中间件（请求 ID、路径、耗时、状态码）及 `/healthz`、`/readyz` 健康探针。
- **WS2 队列租约回收与运维告警**
  - 新增后台 Lease Reaper 协程：自动扫描超时未心跳的 `rendering` / `analyzing` 任务，按上限重试入队或标记失败。
  - 记录活跃 Worker 心跳状态供 `/readyz` 检查；接入 `ALERT_WEBHOOK_URL` 告警通道（Worker 离线、连续渲染失败、低磁盘水位）。
- **WS3 媒体存储抽象（Local + S3/OSS/COS）与分享页动态元信息**
  - 新增 `internal/storage` 抽象层：默认 `local` 模式零回归，支持 S3v4 兼容对象存储（阿里云 OSS / 腾讯云 COS）上传成片与封面海报并输出 CDN URL。
  - 为 `GET /share/{id}` 实现服务端动态 HTML Meta / OpenGraph 注入（英雄中文名、KDA、封面图、分享文案）。
- **WS4 OpenDota 抗限流与生产部署运维套件**
  - 支持 `OPENDOTA_API_KEY`、HTTP `429 Retry-After` 指数退避，以及近期战绩/比赛元数据的持久化缓存加固。
  - 提供生产反向代理模板（`Caddyfile` + `docker-compose.prod.yml`）收敛端口至 `127.0.0.1` 并启用自动 HTTPS；提供 `scripts/update-dota2-canary.sh` 低峰更新与金丝雀冒烟脚本。
- **WS5 Renderer Worker 协议同步**
  - [`renderer/worker.py`](../renderer/worker.py) 支持携带 `Authorization: Bearer <WORKER_TOKEN>` 与 `X-Worker-ID`，妥善处理 `401`/`409` 状态码，并支持随成片一并上传静态封面帧（`poster.jpg`）。

### Phase 2（Week 3–5）：账号体系、商业化闭环与前端重构（`v0.3-beta`）

*(启动前先产出 `docs/phase2-spec.md` 细化数据表 DDL、支付状态机与前端路由设计)*

- **数据层平滑演进（SQLite 迁移 + Repository 解耦）**：新增 `users`、`subscriptions`、`credit_accounts`、`credit_ledger`、`orders`、`referrals` 表；在 Phase 1 已落地的 `video_key`/`poster_key`（及 `video_url`/`poster_url` 含 CDN 地址）基础上，`jobs` 表进一步扩展 `user_id`、`cost_credits`、`share_token`，所有查询与删除严格按 `user_id` 隔离。
- **认证与服务端权益引擎（`internal/billing`）**：支持微信扫码 / 小程序 `code2Session` / 手机号登录与 Steam32 绑定；实现免费体验 / 积分包 / 创作者月卡三级权益强制裁决，任务创建原子冻结积分、成功核销、失败自动退还。
- **微信支付 V3 与邀请裂变**：接入 Native 扫码 + JSAPI 支付、严格验签与幂等回调、定时主动查单兜底；上线专属邀请码与好友首次成片双方自动返点。
- **前端工程化与轻量管理后台**：拆分 [`web/index.html`](../web/index.html) 为 `frontend/`（工作台 / 我的成片库 / 会员与积分中心 / 管理员 `/admin` 面板），升级移动端与桌面端交互体验。

### Phase 3（Week 6–8）：微信小程序裂变上线与种子冷启动（`v0.3 GA`）

*(启动前先产出 `docs/phase3-spec.md` 细化小程序页面协议、订阅消息模板与埋点口径)*

- **微信小程序端（`miniprogram/`）**：群分享卡片直达播放页 + 一键保存相册；Steam32 好友代码绑定与公开数据开启引导；近期战绩一键提交 + 模板样片流式预览；接入微信订阅消息实现成片/失败异步推送。
- **转化漏斗埋点**：落地轻量 `analytics_events` 事件统计，追踪 `访问 → 查战绩 → 提交 → 出片 → 分享打开 → 绑定 → 付费` 与分模板转化效率。
- **种子冷启动**：定向邀请 50–100 位开黑群核心玩家与 10–20 位抖音/B 站切片主播公测，依据真实数据迭代定价、队列等待提示与模板表现。

### Phase 4（Week 9–12）：创作者护城河与高阶内容能力（`v0.4`）

*(启动前先产出 `docs/phase4-spec.md` 细化预览选片接口、双版本调度与剪映草稿格式)*

- **交互式「先解析、后选片」与双版本联出**：新增 `POST /api/matches/{match_id}/preview` 预览接口；支持同母带一键联出 B 站 16:9 + 抖音 9:16 双版本。
- **创作者交付套件**：自动生成 16:9 / 3:4 / 9:16 高对比静态封面图；一键生成抖音/B 站爆款标题与话题标签；月卡专属支持基于 `pyJianYingDraft` 导出剪映草稿包。
- **高光算法深化与赛后自动巡检**：拓展买活反杀、肉山团灭、关键抢圣剑等高光事件；为月卡用户提供后台赛后自动监测与高光推送。
- **内容资产与预设管理**：扩充免版权多风格 BGM 曲库，支持主播保存个人模板/角标/BGM 预设组合。

### Phase 5（收入验证后触发）：弹性算力与生态扩展（`v1.0`）

*(触发条件：连续 7 天晚高峰平均排队 > 15–20 分钟且月度净收入 ≥ 2× 新增算力成本；启动前产出 `docs/phase5-spec.md`)*

- **多节点租约调度与任务分流**：拆分 `needs_record`（GPU 录制节点）与 `compose_only`（廉价 CPU 合成节点），释放单卡 GPU 专注回放录制。
- **跨节点母带共享**：高频母带同步至对象存储/共享 NAS，实现多 Worker 跨机复用。
- **数据层平滑升级**：支持 PostgreSQL 驱动切换，支撑多实例控制面与高并发运营分析。

---

## 五、核心风险矩阵与合规前置清单

### 1. 风险矩阵

| 风险类别 | 等级 | 具体风险 | 预防与缓解策略 |
| --- | --- | --- | --- |
| **Dota 2 客户端漂移** | 高 | Valve 频繁更新导致旧客户端拒播新 `.dem`，或 UI 改版导致 [`renderer/recorder.py`](../renderer/recorder.py) 硬编码点击坐标失效 | 每日低峰期自动更新 + 金丝雀回放冒烟校验（`update-dota2-canary.sh`）；优先用 VConsole2 convar 替代坐标点击，保留画面状态校验与异常告警 |
| **上游 API 限流与延迟** | 高 | OpenDota 免费额度触发 `429`，或新对局 `replay_salt` 延迟就绪 | 接入 `OPENDOTA_API_KEY` + 持久化缓存 + `429 Retry-After` 退避；后续调研 Steam Web API / Valve GC 作为备援 |
| **合规审批周期阻塞** | 中高 | 域名 ICP 备案、小程序企业/个体主体认证、微信支付商户号审核耗时 2–4 周 | **在 Phase 1 同步启动合规流程**；产品定位为“游戏数据工具/个人相册导出”，成片仅私人可见与定向分享，不做公开 UGC 信息流以规避视听许可证门槛 |
| **晚高峰单机排队拥堵** | 中 | 21:00–23:00 集中提单导致免费用户等待过久流失 | 清晰展示排队位次与预计分钟数 + 微信订阅消息完成推送；母带复用任务与录制任务分流；将队列稀缺性自然转化为月卡“优先插队”价值 |
| **版权与内容安全** | 中 | BGM 版权纠纷或恶意自定义角标文本（`custom_tag`） | 严格限定 CC0 / 可商用授权音乐并保留声明；对 `custom_tag` 接入本地敏感词过滤及微信 `msgSecCheck` 内容安全校验 |

### 2. 前置合规检查清单（建议与 Phase 1 并行启动）

- [ ] 选定国内公网域名并提交 ICP 备案与公安联网备案。
- [ ] 完成小程序认证主体准备（企业或个体工商户，用于开通微信支付 V3）。
- [ ] 申请微信支付商户号并准备 Native + JSAPI 支付资质。
- [ ] 开通对象存储（OSS/COS）与国内备案 CDN 加速域名（配置 HTTPS 证书与防盗链）。
- [ ] 申请 OpenDota API Key（或配置小额按量计费额度）。

---

## 六、立即可执行的 P0 行动清单

1. **合规并行**：本周启动域名 ICP 备案、小程序主体认证及对象存储/CDN 资源准备。
2. **锁定 Phase 1 细化方案**：评审并定稿 [`docs/phase1-spec.md`](phase1-spec.md)，明确各工作流接口契约、默认零配置兼容性与并行开发边界。
3. **推进 Phase 1（`v0.3-alpha`）落地**：按 `docs/phase1-spec.md` 的文件归属切分并行实现安全鉴权、限流日志、Lease Reaper、存储抽象、OpenDota 抗限流与 Worker 协议同步，并通过全量 Go/Python 竞态与集成测试验收。
