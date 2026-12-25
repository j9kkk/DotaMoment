# DotaMoment

DotaMoment 是一个面向 Dota 2 玩家与短视频创作者的高光视频生成平台：输入好友代码（Steam32）查最近战绩或指定 `match_id`，自动拉取 Valve `.dem` 回放、智能识别多类操作与团战高光，在无头 Linux GPU 环境下驱动 Dota 2 自动录制干净母带，按声明式爆款模板与节拍变速引擎合成横屏 / 竖屏成片，并提供 Web 工作台、微信小程序、封面/文案/剪映草稿交付套件及商业化计费闭环。

```text
Steam32 查战绩 / match_id ──▶ 拉取 .dem 回放 ──▶ 高光引擎 + CameraDirector（可选预览选片）
                                                       │
                                                       ▼
                     GPU 录制干净母带（持 GPU 锁）──▶ 释放锁 ──▶ CPU/FFmpeg 变速混剪 + 封面
                                                       │
                                                       ▼
                       Web 工作台 / 微信小程序 / H5 分享页 / 剪映 Pro 草稿 / S3+CDN
```

## 核心特性

- **高光引擎与自动镜头导演（`internal/analyzer`）**：
  - 支持 17 类高光场景（五杀暴走、四杀、三杀、双杀、极限抢盾、肉山团灭、买活反杀、残血反杀、预判狙杀、完美团控、极限救人、以少打多、瞬间秒杀、连续收割、超神、团战、兜底单杀）及用户自定义/预览选片时间段；
  - `CameraDirector` 自动按场景与距离/盲杀标签在 `hero_chase` 与 `player_view` 间决策视角。
- **无头 GPU 录制 + 干净母带复用 + 能力分流（`renderer/`）**：
  - sway headless + Xwayland + VConsole2 + `h264_vaapi` 硬件编码 + PulseAudio 无漂移音画采集；
  - 干净母带原子落盘至 `data/clips/{match_id}_{steam32_id}/`，支持秒级复用换模板/换画质/换 BGM；
  - GPU 锁仅包裹 Dota 2 冷录阶段，支持 `full` / `gpu_record` / `compose_only` Worker 能力分流、双池 ETA 与可选 S3 预签名母带跨节点同步。
- **声明式爆款模板与节拍混剪（`templates/`）**：
  - `cinema-combat-16x9`（默认）：16:9 电影级高燃战斗混剪（非线性变速 + 节拍踩点 + Bloom 辉光 + 宽银幕）；
  - `combat-rush-9x16`：9:16 极速高能竖屏战斗剪辑；
  - `phonk-montage-9x16`：9:16 Phonk 暗黑踩点混剪；
  - `vertical-hype-9x16`：9:16 竖屏高燃风。
- **全栈商业化与创作者套件**：
  - React SPA（`frontend/`，内嵌至 Go 二进制 `web/dist/`）+ 原生 TypeScript 微信小程序（`miniprogram/`）；
  - 邮箱优先 / 微信 OAuth / 小程序登录、原子积分账本与月卡/季卡订阅、微信支付 V3 + Sandbox、邀请返点、订阅消息推送、内容安全审核、转化漏斗与 Admin 管理台；
  - 交互式先解析后选片、一键横竖屏批量双出、创作者预设、自动 Pillow 电竞封面、抖音/B站/微信三端文案、纯 Go 剪映 Pro 草稿包导出与月卡赛后自动监测。
- **生产稳态与可观测性**：
  - Worker Bearer Token 鉴权、分级 IP 限流、Lease Reaper 租约自愈、磁盘 TTL/LRU 清理、SQLite `VACUUM INTO` 在线热备（支持推送 S3）、Prometheus `/metrics` 与飞书/企微/通用 Webhook 告警。

## 目录结构

| 路径 | 职责 |
| --- | --- |
| `cmd/server/`、`internal/jobs/` | Go 控制面：HTTP API、能力分流队列、多池 ETA、Lease Reaper、在线热备与磁盘清理 |
| `internal/analyzer/`、`internal/replay/` | `.dem` 解析、17 类高光识别与 `CameraDirector`；OpenDota 抗限流查询与 Valve 回放下载 |
| `internal/auth/`、`internal/billing/`、`internal/payment/` | 账号认证与生命周期、服务端权益与原子积分账本、微信支付 V3 / Sandbox |
| `internal/creator/`、`internal/watcher/`、`internal/notify/`、`internal/analytics/` | 预设/文案/剪映草稿、赛后监测、微信订阅推送与内容审核、转化漏斗 |
| `internal/storage/`、`internal/obs/` | Local + 零依赖 SigV4 S3 存储（含母带预签名）、结构化日志、Webhook 告警与 Prometheus 指标 |
| `frontend/`、`web/`、`miniprogram/` | React + Vite Web 应用（内嵌产物 `web/dist/`）与原生 TypeScript 微信小程序 |
| `renderer/`、`templates/` | Python 渲染 Worker、VConsole2 录制器、声明式模板与节拍混剪引擎 |
| `docker/`、`scripts/` | Dockerfiles、生产 Caddyfile、Dota 2 金丝雀更新与数据库恢复脚本 |

## Quick Start（本地零配置）

```bash
# 1. 生成环境文件并填写宿主 GPU video / render 组 GID
cp .env.example .env
getent group video render

# 2. 构建镜像
docker compose build

# 3. 下载 Dota 2 Linux 客户端（需要拥有 Dota 2 的 Steam 账号）
docker run --rm -it --network host \
  -v "$PWD/data/dota2:/data/dota2" \
  -e STEAM_USER=<your-steam-login> \
  dotamoment/renderer:0.1 fetch-dota2.sh

# 4. 启动控制面与渲染 Worker
docker compose up -d --build

# 5. 访问 http://127.0.0.1:8080/
```

生产部署（自动 HTTPS + 鉴权 + 在线热备 + 可选纯 CPU 合成并发节点）：

```bash
docker compose -f docker-compose.yml -f docker-compose.prod.yml --profile multi-worker up -d
```

## 文档索引

| 文档 | 内容 |
| --- | --- |
| [`docs/product-strategy.md`](docs/product-strategy.md) | 产品化演进战略目标与五阶段路线图 |
| [`docs/archive/phase1-spec.md`](docs/archive/phase1-spec.md) – [`docs/archive/phase4-spec.md`](docs/archive/phase4-spec.md) | Phase 1–4 历史技术规格书与验收标准（已归档） |
| [`docs/archive/phase5-spec.md`](docs/archive/phase5-spec.md) | Stage C（`v0.5-infra`）历史规格书（已归档） |
| [`docs/templates.md`](docs/templates.md) | 声明式模板包 schema 与扩展说明 |
| [`docs/renderer-env.md`](docs/renderer-env.md) / [`docs/renderer-worker.md`](docs/renderer-worker.md) | 渲染环境、VConsole2 协议与干净母带复用规范 |
| [`.env.example`](.env.example) | 全量环境变量配置模板 |

## 开发与测试

```bash
# Go：静态检查 + 竞态检测单测 + 纯静态构建
go vet ./... && go test -race ./... && CGO_ENABLED=0 go build ./cmd/server

# Python 渲染侧单测（在 renderer 镜像内跑，含真实 Pillow & FFmpeg）
docker run --rm -v "$PWD/renderer:/src:ro" -v "$PWD/templates:/templates:ro" \
  -w /src -e PYTHONPATH=/src -e TEMPLATES_DIR=/templates \
  dotamoment/renderer:0.1 python3 -m unittest discover -s /src/tests -v

# React Web 与微信小程序
(cd frontend && npm run typecheck && npm test && npm run build)
(cd miniprogram && npm run typecheck && npm test)
```
