# 声明式模板体系与渲染合成引擎（Architecture v2）

> 本文档对应冻结架构决策 [architecture-decisions.md](architecture-decisions.md)（D-01..D-14）与契约 [contracts.md](contracts.md)。

## 1. 架构概览（Go-Only 解析 + 内容寻址素材分发）

- **唯一解析源（D-02）**：`internal/templatespec` 是模板继承合并、默认值补全、合法性校验、`required_features` 推导与 `template_hash` 计算的**唯一实现**。
  - 模板目录结构：`templates/_bases/*.yaml`（单层继承基类：`landscape-16x9.yaml` / `portrait-9x16.yaml`）、`templates/_index.yaml`（BGM 目录）、`templates/<id>/template.yaml`、`templates/_assets/{bgm,luts,sfx,heroes}/`。
  - 严格禁止多层继承（基类不得再声明 `extends`）与未知字段（`KnownFields(true)`）。
  - 离线导出包：`go run ./cmd/catalogctl resolve-templates -templates-dir templates -out renderer/resolved_templates.json`，由 `catalogctl verify` 门禁校验零漂移。
- **远端 Worker 无盘拉取（D-03）**：
  - Control Plane 在 `POST /api/worker/claim`（`protocol_version=2`）中下发完整的 `template_snapshot`、`template_hash`、`required_features` 与 `assets[]`（含 `rel_path`、`sha256`、`size_bytes`）。
  - Worker 注册与认领时上报 `features[]`；不满足模板 `required_features` 的旧 Worker 不会领到该任务（零静默降级）。
  - 远端 GPU Worker 无需挂载 `templates/`，通过 `GET /api/worker/assets/sha256/{hash}`（带 Worker Token 鉴权与快照白名单校验）按需拉取 BGM、`.beats.json`、`.cube` LUT、SFX `.wav` 与英雄肖像，落盘至内容寻址缓存 `AssetCache`。
- **双分段器策略架构（D-08）**：`renderer/ffmpeg/` 按 `editing.mode` 路由至 `StandardSegmenter`（`none`）或 `MontageSegmenter`（`montage`），不读取模板 ID；无第三条合成路径。

## 2. Schema v2 示例（可直接通过 `catalogctl resolve-templates` 严格校验）

以下为仓库内置模板 [`templates/sniper-lock-16x9/template.yaml`](../templates/sniper-lock-16x9/template.yaml) 的真实声明（继承 `landscape-16x9` 基类）：

```yaml
extends: landscape-16x9
id: sniper-lock-16x9
name: "远程狙杀锁定 (16:9)"
description: "专为天火/神箭/肉钩/超远斩杀打造：高潮时刻弹出战术准星锁定 + 远程距离播报卡片 + 赛事清脆 SFX 音效包 + 赛博脉冲电音。"
tier: premium
extra_credits: 3
status: ga
is_default: false
tags:
  - skillshot
  - cyber
  - montage
  - landscape
scene_affinity:
  skillshot_kill: 2.0
  burst_delete: 1.4
  solo_outplay: 1.3
  first_blood: 1.2
  shutdown: 1.2

outro:
  enabled: true
  duration_sec: 1.6
  title_template: "{hero_cn} // TARGET LOCKED"
  subtitle_template: "{kda} · MATCH {match_id}"
  style: esports_pro
  show_hero_portrait: true
  cta_text: "百步穿杨 · 下一发锁定谁？"

transition:
  type: zoomin
  duration_sec: 0.22

badge:
  enabled: true
  position: top_left
  margin_x: 56
  margin_y: 48
  accent_color: "#22d3ee"
  style: esports_banner
  animate: slide_in
  bilingual: true

audio:
  bgm_file: "cyber_pulse"
  bgm_volume: 0.35
  duck_game_volume: 0.80
  smart_duck: true
  loudnorm: true
  sfx_pack: "esports_clean"

effects:
  color_grade: vivid_esports
  lut_file: "esports_crisp.cube"
  vignette: 0.30
  clip_flash: white
  clip_flash_sec: 0.08
  rgb_glitch: true
  impact_shake: false
  bg_dim: 0.0
  fg_frame: false
  progress_bar: true
  progress_bar_color: "#22d3ee"
  audio_fade_sec: 0.30

editing:
  mode: montage
  preset: combat_fast
  sequencing: chronological
  hook_preview: true
  trim_dead_air: true
  speed_ramp: true
  climax_zoom: 1.26
  climax_shake: true
  spell_bloom: 0.34
  cinema_bars: 0.0
  hit_stop_sec: 0.08
  impact_sfx: true
  target_clip_sec: 9.5

callout:
  enabled: true
  duration_sec: 2.6
  delay_sec: 0.4
  style: esports_bar
  position: bottom_center

events:
  - plugin: crosshair
    params:
      duration_sec: 1.15
  - plugin: distance_callout
    params:
      duration_sec: 2.0
      prefix: "远程锁定"
```

关键字段说明：
- `tier`（`free` / `premium`）与 `extra_credits` 为计费唯一来源（D-10）；紧急促销开关 `FREE_ALL_TEMPLATES=1` 可临时全免。
- `audio.sfx_pack`：`esports_clean` / `phonk_heavy` / `cinema_boom`（位于 `audio` 下）。
- `effects.lut_file`：33×33×33 `.cube` 3D LUT（FFmpeg `lut3d` 使用 `interp=nearest`，并自动为远端无扩展名 `AssetCache` 创建 `.cube` 符号链接）。
- `effects.hero_theme_inject`：按英雄 slug 确定性派生 HSV 主题强调色。
- `editing.sequencing`：`chronological` / `climax_first` / `score_desc`。
- `events[]`：`kill_counter` / `crosshair` / `distance_callout` / `chapter_card`（所有事件叠加层均采用有界短时解码 `-t` + `setpts=PTS+<begin>/TB`）。

## 3. 文本占位符

`intro` / `outro` / `headline` 中的 `title_template`、`subtitle_template`、`top_title_template`、`top_subtitle_template`、`cta_text` 使用 Python `str.format_map` 渲染，支持以下占位符（未知占位符安全渲染为空串）：

| 占位符 | 说明与示例 |
| --- | --- |
| `{hero_cn}` | 英雄中文名（来自 `catalog.json`，如 `祈求者`） |
| `{hero_name}` | 规范化英文英雄名（如 `Invoker`） |
| `{kda}` | 本局战绩摘要（如 `13/2/18`） |
| `{match_id}` | 对局编号（如 `9118867283`） |
| `{steam32_id}` | 玩家 Steam32 ID |
| `{clip_count}` | 高光片段总数 |
| `{custom_tag}` | 用户自定义角标/主播署名 |

## 4. 已上线 15 套模板（与 `renderer/resolved_templates.json` 一致）

| ID | 名称 | 画布 | 分段器 (`editing.mode` / `preset`) | 定价分级 | 语义槽位（LUT / 主题 / SFX / BGM / 排序 / 事件插件） |
| --- | --- | --- | --- | --- | --- |
| `cinema-combat-16x9` | 电影级战斗混剪 (16:9) | 1920x1080@60 | Montage (`cinema_montage`) | free (+0) | BGM `epic`，`chronological` |
| `clutch-cinema-16x9` | 绝境反杀电影 (16:9) | 1920x1080@60 | Montage (`cinema_montage`) | premium (+5) | LUT `cinematic_teal_orange.cube`，SFX `cinema_boom`，BGM `ambient_clutch`，`climax_first`，`chapter_card` |
| `combat-rush-9x16` | 极速高能战斗剪辑 (9:16) | 1080x1920@60 | Montage (`combat_fast`) | premium (+2) | BGM `edm`，`chronological` |
| `cyber-neon-9x16` | 赛博霓虹极限 (9:16) | 1080x1920@60 | Montage (`combat_fast`) | premium (+5) | LUT `cyber_neon.cube`，SFX `phonk_heavy`，BGM `cyber_pulse`，`crosshair` |
| `dnb-rampage-9x16` | 极速暴走鼓点 (9:16) | 1080x1920@60 | Montage (`combat_fast`) | premium (+5) | SFX `phonk_heavy`，BGM `neon_overdrive`，`score_desc`，`kill_counter` + `distance_callout` |
| `douyin-viral-9x16` | 抖音爆款大字报 (9:16) | 1080x1920@60 | Montage (`combat_fast`) | free (+0) | `hero_theme_inject`，SFX `esports_clean`，BGM `hype`，`kill_counter` |
| `esports-clean-16x9` | 赛事极简纯享 (16:9) | 1920x1080@60 | Standard (`none`) | free (+0) | BGM `victory_anthem`，`chapter_card` |
| `hero-aura-16x9` | 英雄主题光环 (16:9) | 1920x1080@60 | Montage (`cinema_montage`) | free (+0) | `hero_theme_inject`，SFX `esports_clean`，BGM `champion_march`，`kill_counter` |
| `phonk-montage-9x16` | Phonk 暗黑踩点 (9:16) | 1080x1920@60 | Montage (`combat_fast`) | premium (+2) | BGM `hype`，`chronological` |
| `pro-cast-16x9` | 赛事纯享解说 (16:9) | 1920x1080@60 | Montage (`pro_cast`) | free (+0) | BGM `epic`，`chronological` |
| `retro-film-16x9` | 胶片纪实高光 (16:9) | 1920x1080@60 | Standard (`none`) | free (+0) | LUT `vintage_film.cube`，BGM `ambient_clutch`，`chapter_card` |
| `sniper-lock-16x9` | 远程狙杀锁定 (16:9) | 1920x1080@60 | Montage (`combat_fast`) | premium (+3) | LUT `esports_crisp.cube`，SFX `esports_clean`，BGM `cyber_pulse`，`crosshair` + `distance_callout` |
| `support-mvp-9x16` | 最佳辅助竖屏 (9:16) | 1080x1920@60 | Montage (`pro_cast`) | free (+0) | BGM `tactical_focus`，`chapter_card` |
| `support-tactical-16x9` | 辅助视野战术风 (16:9) | 1920x1080@60 | Montage (`pro_cast`) | free (+0) | LUT `esports_crisp.cube`，BGM `tactical_focus`，`chapter_card` |
| `vertical-hype-9x16` | 竖屏高燃风 (9:16) | 1080x1920@60 | Standard (`none`) | free (+0) | `blur_pad` 竖屏极简（无默认 BGM） |

## 5. 免版权素材库（CC0）

所有音频与 LUT 素材均附带 `LICENSE` 清单（D-11）：
- **10 首 BGM**（`templates/_assets/bgm/`，均附 `.beats.json`）：`ambient_clutch`, `champion_march`, `cyber_pulse`, `edm`, `epic`, `hype`, `neon_overdrive`, `phonk_drift`, `tactical_focus`, `victory_anthem`。
- **4 套 33×33×33 3D LUT**（`templates/_assets/luts/`）：`cinematic_teal_orange.cube`, `cyber_neon.cube`, `esports_crisp.cube`, `vintage_film.cube`。
- **3 套 SFX 音效包**（`templates/_assets/sfx/`）：`cinema_boom`, `esports_clean`, `phonk_heavy`（每套含 `hit.wav`, `micro_hit.wav`, `whoosh.wav`）。

## 6. 开发、校验与性能基准工作流

```bash
# 1. 新增或修改模板 YAML 后重新导出离线包并校验一致性
go run ./cmd/catalogctl resolve-templates -templates-dir templates -out renderer/resolved_templates.json
go run ./cmd/catalogctl verify -check-json renderer/catalog.json -check-ts frontend/src/types/catalog.gen.ts -templates-dir templates -check-templates renderer/resolved_templates.json

# 2. 全量 15 套模板合成冒烟 + 1080p60 LUT 渲染性能开销预算检查（<= 15%）
python3 scripts/render_samples.py --check --bench

# 3. 全局无硬编码门禁（Go / Python / Web / MiniProgram）
./scripts/lint_no_hardcode.sh --strict
```
