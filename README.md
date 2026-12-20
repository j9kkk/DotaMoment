# DotaMoment

DotaMoment `v0.1` 是一个自托管的 Dota 2 高光视频生成器：给定 `match_id` 与 `steam32_id`，
它会自动拉取比赛回放、识别目标玩家的高光事件，在无头 Linux GPU 环境下驱动 Dota 2 回放并录制，
再按声明式模板合成横屏 / 竖屏成片，最终在 Web 界面里预览与下载。

```text
match_id + steam32_id + template_id
        │
        ▼
  拉取 .dem 回放 ──▶ 解析并识别高光（三杀 / 四杀 / 暴走 / 抢盾）
        │
        ▼
  渲染 worker：无头 Dota 2 回放 ──▶ 录干净母带 ──▶ 模板合成 ──▶ MP4
        │
        ▼
  Web 界面预览 / 下载
```

## 功能特性

- **高光自动识别**：解析 Valve `.dem` 回放，按 Dota 原生 18 秒连杀窗口聚合，识别
  `TRIPLE KILL` / `ULTRA KILL` / `RAMPAGE` 与 `AEGIS SNATCH`（Roshan 死亡后 20 秒内拾盾）；
  每段事件首点前扩 10 s、末点后扩 5 s，重叠区间按优先级合并去重，只保留目标玩家的高光。
- **无头 GPU 回放与录制**：sway headless + Xwayland 上以 X11 客户端运行 Dota 2，通过
  VConsole2（TCP 29000）精确跳转 tick / 暂停 / 切镜头；视频走 `h264_vaapi` 硬件编码
  （`wf-recorder`），音频走 PulseAudio null-sink + AAC，双进程并行采集后 `-c copy` 复用，
  无重编码、无音画漂移。
- **干净母带复用**：每局录完的原始片段原子落盘到 `data/clips/{match_id}_{steam32_id}/`
  （`clip-*.mp4` + `timeline.json`），相同母带参数再次提交直接命中母带、跳过 Dota 2 录制秒级出片；
  换模板直接按母带重新合成，改变 `HUD_MODE` / 尺寸 / 帧率 / 片段组成时自动重录。
- **声明式模板引擎**：`templates/<id>/template.yaml` 定义画幅、布局（`fit` / `blur_pad`）、
  片头/片尾文案、转场、角标、BGM；新增模板只需新增一个目录，无需改代码、无需重启服务。
- **内置两套首发模板**：
  - `esports-clean-16x9`（默认）：1920x1080@60，16:9 电竞简洁风，右上角角标；
  - `vertical-hype-9x16`：1080x1920@60，模糊背景 + 清晰前景带的竖屏高燃风。
- **Web 控制面**：内嵌单页界面 + REST API（提交/列表/详情/预览/下载/删除任务，模板实时扫描），
  SQLite 持久化任务状态；`match_id + steam32_id + template_id` 三元组去重。

## 架构

```text
┌──────────┐   HTTP :8080    ┌──────────────────────────────────────┐
│ Browser  │────────────────▶│ server (Go)                          │
└──────────┘                 │ · 内嵌 Web UI（web/）                 │
                             │ · 任务队列 + SQLite（internal/jobs）  │
                             │ · OpenDota / Valve 回放下载（replay） │
                             │ · .dem 解析与高光识别（analyzer）      │
                             └───────▲───────────────────┬──────────┘
                          claim / result                 │ /api/jobs/{id}/video
                                     │                   ▼
                     ┌───────────────┴────────────────────────────────┐
                     │ renderer（Python worker，host 网络 + /dev/dri）│
                     │ · 轮询任务 / 心跳 / 上传成片（worker.py）        │
                     │ · 回放控制 + 双进程录制 + 母带缓存（recorder.py）│
                     │ · VConsole2 客户端（vconsole.py）               │
                     │ · 声明式模板校验与合成（templates/compositor）  │
                     └────────────────────────────────────────────────┘
```

| 路径 | 职责 |
| --- | --- |
| `cmd/server/`、`internal/jobs/` | Go 控制面：HTTP API、任务状态机、SQLite 存储、模板扫描、内嵌 Web UI |
| `internal/replay/` | OpenDota 元数据查询 + Valve 回放 CDN 下载与解压（输出 `.dem`） |
| `internal/analyzer/` | `.dem` 解析与高光识别（`highlights.json` 契约） |
| `web/` | 单页 Web 界面（Go `embed`） |
| `renderer/` | Python 渲染 worker：`worker.py` / `recorder.py` / `vconsole.py` / `templates.py` / `compositor.py` |
| `docker/` | `Dockerfile.server`、`Dockerfile.renderer` 与渲染容器内脚本（`docker/renderer/`） |
| `templates/` | 声明式模板包（`templates/<id>/template.yaml`） |

## 环境要求

- Linux x86_64 宿主机，Docker Engine + Docker Compose v2（`docker compose`）。
- GPU 与 `/dev/dri`：需要 Vulkan 与 VAAPI H.264 硬件编码能力（AMD RADV / `radeonsi` 已实测；
  任意暴露 `VAProfileH264.*EncSlice` 的 VAAPI 驱动均可）。renderer 容器使用 host 网络，
  需要宿主 `video` / `render` 组的 GID（默认 44 / 109，可用 `getent group video render` 确认）。
- 磁盘：完整 Dota 2 Linux 客户端约 88 GiB，加上回放、母带与成片，建议预留 100 GiB 以上。
- Steam 账号：下载 Dota 2 客户端需要拥有 Dota 2 的 Steam 账号（`fetch-dota2.sh` 交互输入密码 /
  Steam Guard）。
- 网络：构建期需要访问 Docker 镜像源、`proxy.golang.org`、Debian apt 源；运行期需要访问
  OpenDota API 与 Valve 回放 CDN。网络受限时在 `.env` 里配置 `HTTP_PROXY` / `HTTPS_PROXY`
  以及可选的镜像源覆盖项。

## Quick Start

```bash
# 1. 获取代码并生成环境文件
git clone <your-repo-url> dotamoment
cd dotamoment
cp .env.example .env
getent group video render   # 把输出的 gid 填进 .env 的 VIDEO_GID / RENDER_GID

# 2. 构建镜像
docker compose build

# 3. 下载 Dota 2 客户端（需要拥有 Dota 2 的 Steam 账号，交互输入密码 / Steam Guard）
docker run --rm -it --network host \
  -v "$PWD/data/dota2:/data/dota2" \
  -e STEAM_USER=<your-steam-login> \
  dotamoment/renderer:0.1 fetch-dota2.sh

# 4. 启动服务（控制面 + 渲染 worker）
docker compose up -d --build

# 5. 打开 Web 界面，提交 match_id + steam32_id 并选择模板
#    http://127.0.0.1:8080/
```

说明：

- 如果第 3 步访问 Valve CDN 需要代理，追加
  `-e HTTP_PROXY=<proxy> -e HTTPS_PROXY=<proxy>`；`fetch-dota2.sh` 只在环境变量非空时才透传代理。
- 第 3 步匿名登录下载的客户端不完整（缺 `gameinfo.gi`），必须用真实账号。
- 8080 被占用时在 `.env` 里改 `DOTAMOMENT_PORT`，然后重新 `docker compose up -d`。
- 镜像标签默认 `dotamoment/server:0.1` / `dotamoment/renderer:0.1`，可用 `DOTAMOMENT_VERSION` 覆盖。
- 渲染链路自检（可选）：

```bash
docker compose exec renderer verify-stage-a.sh
docker compose exec renderer verify-stage-b.sh -m /data/replays/<file>.dem
```

## 声明式模板扩展

新增模板只需在 `templates/` 下放一个目录，无需改代码、无需重启：

```yaml
# templates/my-recap-9x16/template.yaml
id: my-recap-9x16              # 必须与目录名一致
name: "我的集锦 (9:16)"
aspect: "9:16"                 # 16:9 或 9:16，须与 width:height 一致
width: 1080
height: 1920
fps: 60
is_default: false

layout:
  mode: blur_pad               # fit | blur_pad
  crop_width_ratio: 0.70
  blur_sigma: 20
  fg_y_ratio: 0.45

intro:
  enabled: true
  duration_sec: 2.5
  title_template: "高光时刻"
  subtitle_template: "{hero_name} · MATCH {match_id}"

outro:
  enabled: true
  duration_sec: 2.0
  title_template: "本局战绩"
  subtitle_template: "{clip_count} 段高光 · MATCH {match_id}"

transition:
  type: fade
  duration_sec: 0.5

badge:
  enabled: true
  position: bottom_center
  margin_x: 0
  margin_y: 120
  accent_color: "#ff3b5c"

audio:
  bgm_file: ""                 # 相对模板目录的路径，留空 = 不混 BGM
  bgm_volume: 0.25
  duck_game_volume: 1.0
```

保存后下一次 `GET /api/templates` 即会出现该模板，提交任务时传 `template_id: my-recap-9x16` 即可。
完整 schema、占位符与合成管线见 [`docs/templates.md`](docs/templates.md)。

## 文档索引

| 文档 | 内容 |
| --- | --- |
| [`docs/product-strategy.md`](docs/product-strategy.md) | 产品化演进战略目标、现状断层诊断、五阶段开发计划（`v0.3-alpha → v1.0`）与风险预案 |
| [`docs/phase1-spec.md`](docs/phase1-spec.md) | Phase 1（`v0.3-alpha`）公测安全底座与单机生产稳态细化技术方案与验收标准 |
| [`docs/phase2-spec.md`](docs/phase2-spec.md) | Phase 2（`v0.3-beta`）账号体系、积分/月卡变现闭环与 React 前端重构细化技术方案与验收标准 |
| [`docs/phase3-spec.md`](docs/phase3-spec.md) | Phase 3（`v0.3 GA`）原生微信小程序裂变入口、微信订阅消息推送、内容安全与转化漏斗埋点细化技术方案与验收标准 |
| [`docs/phase4-spec.md`](docs/phase4-spec.md) | Phase 4（`v0.4`）创作者效率套件与高光智能（预览选片、横竖屏双出与预设、封面/文案/剪映草稿、新检测器与月卡赛后自动监测）技术方案与验收标准 |
| [`docs/roadmap.md`](docs/roadmap.md) | 商业化战略定稿、双客群定价框架与 `v0.2 → v0.4` 产品演进路线图 |
| [`docs/viral-templates-research.md`](docs/viral-templates-research.md) | Dota 2 爆款视频拆解、开源工具调研与爆款模板复刻方案 |
| [`docs/templates.md`](docs/templates.md) | 声明式模板包 schema、校验规则、文本占位符、合成管线与扩展示例 |
| [`docs/renderer-env.md`](docs/renderer-env.md) | 渲染镜像内容、运行参数、无头显示栈、VAAPI 录制约束、阶段 A/B 验收记录 |
| [`docs/renderer-worker.md`](docs/renderer-worker.md) | worker 生命周期、VConsole2 协议、`HUD_MODE` 画面形态、干净母带持久化与复用 |
| [`.env.example`](.env.example) | 端口、GPU GID、VAAPI 驱动、代理与镜像源覆盖项模板 |

## 开发与测试

```bash
# Go：静态检查 + 竞态检测单测
go vet ./... && go test -race ./...

# Python 渲染侧单测（在 renderer 镜像内跑，含真实 FFmpeg 合成）
docker run --rm -v "$PWD/renderer:/src:ro" -w /src -e PYTHONPATH=/src \
  dotamoment/renderer:0.1 python3 -m unittest discover -s /src/tests -v
```
