# DotaMoment Phase 6（Stage B：`v0.6-creative`）技术细化方案与冻结契约

> **阶段定位**：创意成片质量跃升、动态机位导演、战况解说条与剪映草稿升级（C → B → A 演进路线第二阶段）  
> **前置基线**：Phase 5（`v0.5-infra`，`174cae2`）单机双池并发、S3 母带同步、SQLite 热备与 Prometheus 可观测性均已验收落地。  
> **适用范围**：本文档是 Stage B（WS1–WS5）Go 控制面、Python 渲染器、Web 与小程序四端协同的冻结契约基线。

---

## 1. 五大 Workstream 与硬性工程约束

### 1.1 Workstream 总览

1. **WS1 — 高价值新场景检测 + 唯一真相源（SSOT `label_cn`）**
   - 激活 `MatchTimeline` 已采集的战斗事实信号（`Interrupts`、`SpellAbsorbs` / `SpellDodges`、`Teleports`、`BuildingKills`）：
     - 新增 `ClutchInterruptDetector`（`type="clutch_interrupt"`, `label="CLUTCH INTERRUPT"`, `label_cn="极限断大"`, `base_score=58`, `priority=6`）：识别打断敌方持续施法大招（黑洞、极寒领域、死亡守卫、魔爪、地震、冲击波等）或打断敌方 TP 并在 6 秒内击杀该目标。
     - 新增 `TPCountergankDetector`（`type="tp_countergank"`, `label="TP COUNTERGANK"`, `label_cn="千里支援"`, `base_score=56`, `priority=6`）：识别主角传送落地后 10 秒内取得 `>= 1` 次直接击杀，或救下队友且同时伴随敌方阵亡。
     - 新增 `CounterplayEnricher`：消费 `tl.SpellAbsorbs`（兼容 `tl.SpellDodges`，莲花/林肯/敌法反制盾挡下或弹反致死/强控技能 → `spell_reflect` 标签、`+8` 分与 `KeyEvent`）与 `tl.BuildingKills`（高地三塔/四塔/兵营/基地摧毁前后 15s → `highground_fight` 标签、`+6` 分），并在 [summary.go](../../internal/analyzer/summary.go) 生成丰富中文战况解说。
   - **SSOT**：在 `analyzer.Clip` 新增 `label_cn` 字段（`json:"label_cn,omitempty"`），由 `ClipSynthesizer` / `BuildClips` / `BuildCustomClips` 自动基于 `analyzer.ClipLabelCN` 填充；`internal/creator/copywriter.go` 删除冗余字典直接委托 `analyzer.ClipLabelCN`；Python、Web 与小程序优先读取 `clip.label_cn`，回退各自兜底字典。

2. **WS2 — `CameraDirector` 动态机位指令（`CameraPlan.Cues`）与母带签名兼容**
   - **默认 `hero_chase` 演进**：为避免观战第一视角（`player_view`）频繁切屏/黑边/抖动影响观感，默认配置（`ALLOW_PLAYER_VIEW` 未设或为 `0`）下 `CameraDirector` 对远距/盲杀 `skillshot_kill`（L2 / L2b `dist >= 1600`）与 `tp_countergank` 统一使用 `hero_chase`（保留 `reason: "rule:skillshot_long_range"` 以便统计与追踪），不发射无意义的 `player_view -> hero_chase` 兜底 cue，亦不附加 `（第一视角）` 摘要后缀；L1 `ForceMode` 依然保持最高优先级。
   - **灰度/回退开关（`ALLOW_PLAYER_VIEW=1`）**：显式设置 `ALLOW_PLAYER_VIEW=1/true/yes/on` 且 `ENABLE_CAMERA_CUES != "0"` 时，恢复既有 `player_view` 起手 + 确定性 `CameraPlan.Cues`（单段最多 2 条、间距 `>= 1.8s`、首条 `at_sec >= 1.8`）：
     - `skillshot_kill`（命中远距/盲杀标签或距离 `>= 1600`，且片段时长 `>= 4.5s`）：以 `player_view` 起手，在命中前 0.3s（或命中点）切换为 `hero_chase`。
     - `tp_countergank`：以 `player_view` 观察切屏起手，TP 落地偏移 `>= 1.8s` 时切换为 `hero_chase`。
   - Go 提供幂等迁移函数 `NormalizeCameraPlan` / `NormalizeHighlightsCameras`，并在 `BuildCustomClips` 入口自动归一化旧 `player_view` 计划与残留 `（第一视角）` 后缀。
   - Python [recorder.py](../../renderer/recorder.py) 在 `record_clip()` 中按片段已录制时长调度 VConsole2 机位切换（`dota_spectator_mode` / 可选 `dota_spectator_hero_index` / `dota_spectator_shoulder_view`）；任意 VConsole2 指令异常仅记 WARN 绝不导致录制失败。
   - Go `ClipsSignature` 与 Python `clips_signature` 严格保持字节一致与旧母带 100% 向后兼容（详见 §2.1）。

3. **WS3 — 动态混剪视听升级（Python Renderer）**
   - **多杀微震打击（Multi-Hit Micro-Punch）**：除主高潮外，识别同段内与主高潮及彼此间距 `>= 1.2s` 的其他 `kill` 事件，输出 `micro_hit_times` 并叠加 0.07s 白闪、微震动与合成打击音效。
   - **高潮定格顿帧（Hit-Stop Freeze）**：支持 `editing.hit_stop_sec`（`0..0.25s`），在高速降速高潮（`climax_speed < 0.7` 且高分/高冲击片段）通过纯 FFmpeg `tpad` 顿帧并严格保持音画同步。
   - **智能侧链避让与响度标准化**：支持 `audio.smart_duck`（游戏音驱动 `sidechaincompress` 安全避让 BGM）、`audio.loudnorm`（单遍 `loudnorm=I=-14:TP=-1.5:LRA=11`）与 `editing.climax_speed`。

4. **WS4 — 声明式模板元数据、`show_callout` 选项与模板矩阵升级**
   - Go [templates.go](../../internal/jobs/templates.go) 解析 `template.yaml` 的 `editing.mode` 与 `callout.enabled`，在 `GET /api/templates` 暴露 `editing_mode`、`is_montage`（`cinema_montage | combat_fast`）与 `callout_enabled`。
   - Go [eta.go](../../internal/jobs/eta.go) 优先依据声明式模板目录的 `IsMontage` 判定混剪模板（仅当目录未加载时回退 `isMontageTemplateID` 名称启发式）。
   - 全栈透传 `show_callout?: boolean`（`RenderOptions`、`WorkerRenderOptions`、单任务/批量/预估请求、`CreatorPreset`）：纯合成项（0 额外积分、不失效母带、参与任务去重与预设保存）。
   - Python 渲染半透明电竞下三分之一 `clip.summary` 解说条，升级 `phonk-montage-9x16`、`cinema-combat-16x9`、`combat-rush-9x16`，并新增免费 16:9 模板 `pro-cast-16x9`（`natural_pro` 调色）。

5. **WS5 — 高潮智能封面帧与增强剪映 Pro 草稿**
   - Python 合成器计算 `recommended_poster_sec` 供 `extract_poster()` 精准抽取高潮瞬间帧，并在电竞封面渲染 Top 片段 `summary` 副标题。
   - Go [jianying.go](../../internal/creator/jianying.go) 在片段存在 `summary` 时新增下三分之一样式次字幕轨 `track-text-commentary`（`战况解说轨`），并在 `draft_content.json` 嵌入微秒级高光打点数组 `key_events`（含中文描述）。

### 1.2 硬性工程约束

- **零新增外部依赖**：`git diff -- go.mod go.sum docker/Dockerfile.renderer` 为空。
- **母带 100% 向后兼容**：无 `cues` 片段的 `ClipsSignature` 与既有母带完全一致；`show_callout` 不影响母带复用。
- **全栈单测绿灯**：Go (`-race`)、Python (`unittest` + 真实 FFmpeg/Pillow)、Frontend & MiniProgram (`typecheck` + `vitest` + `vite build`) 全部通过。

---

## 2. 冻结跨栈接口契约

### 2.1 `ClipsSignature` / `clips_signature` 字节对齐契约

- 输入为按顺序排列的片段列表，每段构造一行并以 `\n` 拼接后做 UTF-8 SHA-256（小写 hex）：
  - **无 Cues（`len(cues) == 0`）**：严格保持既有格式  
    `<id>|<start_tick>|<end_tick>|<cam>`  
    其中 `cam` 仅取 `player_view` 或 `hero_chase`（缺省回退 `hero_chase`）。
  - **含 Cues（`len(cues) > 0`）**：追加 `|` + 紧凑 JSON 数组（无空格）：  
    `<id>|<start_tick>|<end_tick>|<cam>|[[at_ms,"mode",slot_or_neg1,shoulder_0_or_1],...]`  
    字段规范化规则：
    - `at_ms = int(round_half_away_from_zero(at_sec * 1000))`（Go `int(math.Round(at_sec * 1000))` / Python `int(math.floor(at_sec * 1000.0 + 0.5))`）
    - `mode` 规范为 `hero_chase | player_view | directed | free`（缺省/非法回退 `hero_chase`）
    - `slot_or_neg1 = subject_slot`（未指定时 `-1`）
    - `shoulder_0_or_1 = 1`（`shoulder_view == true`）或 `0`
    - 数组按 `(at_ms, mode, slot_or_neg1, shoulder_0_or_1)` 升序排列。
- 本地母带 `timeline.json` 在 `clips[i].camera.cues` 中记录录制时生效的 cues；Go `MatchesLocalMasterTape` 与 Python `load_master` 均比对规范化 cues 元组。

### 2.2 模板与渲染选项契约

- `GET /api/templates` 单项增量字段：
  ```json
  {
    "id": "pro-cast-16x9",
    "editing_mode": "cinema_montage",
    "is_montage": true,
    "callout_enabled": true
  }
  ```
- `POST /api/jobs`、`POST /api/jobs/batch`、`POST /api/jobs/batch/estimate`、`POST /api/me/presets` 与 `POST /api/worker/claim` 增量可选字段：
  ```json
  {
    "show_callout": true
  }
  ```
  语义：`null` / 省略表示遵循模板 `callout.enabled`；`true` / `false` 显式覆写；0 额外积分、纯合成阶段生效。

### 2.3 剪映草稿 `draft_content.json` 增量契约

- 当任意片段包含非空 `summary` 时，新增字幕轨：
  - `id: "track-text-commentary"`, `type: "text"`, `name: "战况解说轨"`，对应文本素材含下三分之一样式参数（`position: "lower_third"`, `transform_y: -0.78`）。
- 当任意片段包含 `key_events` 时，根对象新增 `key_events` 数组：
  ```json
  {
    "clip_id": "clip-1",
    "time_us": 4200000,
    "clip_offset_us": 4200000,
    "type": "interrupt",
    "role": "climax",
    "description": "打断 谜团 黑洞"
  }
  ```

### 2.4 新增环境变量

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `ENABLE_CAMERA_CUES` | `1` | 是否启用 `CameraDirector` 动态机位切换指令发射与 VConsole2 执行（设 `0` 关闭） |
| `ALLOW_PLAYER_VIEW` | `0` | 是否允许 `CameraDirector` 与规范化迁移保留 `player_view`（第一视角）及对应 `player_view -> hero_chase` cue（默认 `0` 统一使用 `hero_chase`；设为 `1`/`true`/`yes`/`on` 启用历史第一视角策略） |

---

## 3. 验收命令矩阵

1. `git diff 174cae2 -- go.mod go.sum docker/Dockerfile.renderer` 为空
2. Go：`go vet ./... && go test -race ./... && CGO_ENABLED=0 go build ./cmd/server`
3. Python：`python3 -m unittest discover -s /src/tests -v`（含 `pro-cast-16x9` 真实 FFmpeg 端到端渲染）
4. Frontend：`cd frontend && npm run typecheck && npm test && npm run build`
5. MiniProgram：`cd miniprogram && npm run typecheck && npm test`
6. 跨栈签名校验：Go `ClipsSignature` 与 Python `clips_signature` 在有/无 cues 场景下 SHA-256 字节一致
