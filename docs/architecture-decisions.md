# 架构演进决策记录（M0 冻结）

本文档记录 DotaMoment「模板库扩充与全英雄/全场景识别架构重构」在 M0 阶段正式拍板冻结的工程决策，作为 M1–M5 及后续长期演进的唯一设计基准。

## 1. 工程与架构基线决策

| # | 决策项 | 冻结结论 | 理由 |
| --- | --- | --- | --- |
| D-01 | 模板 Schema 轨道 | **单一干净 Schema（不做 v1/v2 双轨）** | 项目尚未正式上线、无历史生产包袱；现有 5 套模板在 M2 一次性迁移至统一 Schema，消除双轨分支。 |
| D-02 | 模板合并与校验权威 | **只在 Go `internal/templatespec` 实现一次** | 单层 `extends: _bases/*`（map 深合并、list 整体替换）、默认值落地、严格校验、内容哈希与推荐评分全在 Go 完成；`claim` 下发完整无缺省 `template_snapshot` + `assets[]` + `required_features[]`，彻底消除 Go/Python 校验与浮点哈希漂移。 |
| D-03 | 远端 Worker 素材分发 | **内容寻址 `GET /api/worker/assets/sha256/{hash}` + `required_features` 能力握手** | 杜绝路径穿越与同路径内容歧义；新增纯素材类模板无需重打 Worker 镜像；新增滤镜/插件代码依赖 `required_features` 握手防旧 Worker 静默降级。 |
| D-04 | `Catalog` 与 `AssetRegistry` 边界 | **编译期语义（`go:embed`）与运行期资产分离** | `Catalog`（heroes/abilities/scenes/variants/tags/key_event_types/game_modes）编入 Go 二进制并随 Worker 镜像打包 `catalog.json`；Web/小程序以运行时 `GET /api/catalog`（ETag）为权威，构建期仅生成 TS 联合类型。 |
| D-05 | 不可变分析与母带复用 | **引入 `analyses` 一等实体 + `MasterTapeService`（`Probe`/`Resolve`/`Commit`/`Evict`）** | 消除 highlights 4 处冗余存储；新签名含 `recorder_profile` 且移除位置编号 `clip.id`，只在 Go 计算一次；统一支持单机 `local`（带 `node_id/volume_id`）与分布式 `s3`；`cleanup.go` 必须走 `Evict`。 |
| D-06 | 报价复用但 `claim` 未命中 | **平台承担差价（按创建时报价扣点）** | 对用户友好、杜绝计费争议；创建任务时锁定 `reuse_quoted` 与积分，实际未命中时照常录制并记录 `master_outcome` 指标。 |
| D-07 | 英雄与定位解耦 | **废弃静态英雄 `role_boost`，改用当场无量纲 `RoleProfile` + `NetWorth`/`GameMode`/插眼抽取** | 支持辅助转 C（`arc=support_to_core`）与核心打辅；击杀数不作为角色特征；角色永不当闸门，仅在击杀高光不足时有上限微调功能片段加分；推荐以片段场景分布为主。 |
| D-08 | 渲染分段策略 | **保留 `StandardSegmenter` + `MontageSegmenter` 双策略进 `renderer/ffmpeg/`** | `editing.mode` 唯一决定分段器（`none` → Standard，`montage` → Montage），共享 `InputRegistry`/overlays/audio/encode，兼顾纯享/原声/轻量模板与踩点混剪模板。 |
| D-09 | 英雄招牌识别引擎 | **3 个参数化 Go 构造器 + O(1) `HeroDetector` 路由 + 少量复杂英雄手写** | 不自研通用 YAML DSL；YAML 仅传参数并做 Schema 校验；英雄规则只产增量 `variant`（单值），不阻断任何通用检测器。 |
| D-10 | 高级模板环境变量覆盖 | **降级为单一紧急全局开关 `FREE_ALL_TEMPLATES=1`** | `tier` 以模板 YAML 为唯一来源，彻底移除 `PREMIUM_TEMPLATE_IDS` CSV 白名单；`FREE_ALL_TEMPLATES=1` 仅作应急限时全免开关。 |
| D-11 | 新 BGM 曲库来源 | **免版税 CC0 曲库（8–10 首），强制登记 `LICENSE` 清单并预生成 `.beats.json`** | 合规零版权风险，由 CI 校验 `LICENSE` 完整性。 |
| D-12 | 数据库迁移与本地数据 | **全库 7 个 store 收敛为统一迁移器 `internal/db/migrate`（从 v1 起步）；本地开发数据一次性重置** | 移除 40+ 条历史 `ALTER TABLE` 补丁与开发备份文件，保持数据库 DDL 干净整洁。 |
| D-13 | `web/dist` 构建产物管理 | **停止将 `web/dist/assets/*` 提交进 Git，仅保留 `web/dist/.keep`，由 CI/Docker 构建阶段生成** | 避免旧 JS bundle 残留硬编码表并保持 Git 仓库洁净。 |
| D-14 | 零硬编码机器防回潮 | **接入 `scripts/lint_no_hardcode.sh` 到 CI** | 扫描非白名单源码中的 `npc_dota_hero_`、英雄中文名、scene/tag/模板 id 字面量，命中即失败。 |
