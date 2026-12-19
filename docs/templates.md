# 声明式模板包与合成引擎（P1）

模板是 **目录 + YAML**：`templates/<id>/template.yaml`。渲染 worker 与 Go 控制面读取同一个
`TEMPLATES_DIR`（默认 `/templates`，镜像内由 `COPY templates/ /templates/` 提供；仓库里
就是 `templates/`），所以新增模板只要放一个目录，无需改代码、无需重启服务（控制面每次请求
实时扫描，worker 每个任务 `claim` 时按 `template_id` 加载）。

```
templates/
├── esports-clean-16x9/template.yaml     # 默认模板：16:9 电竞简洁风
└── vertical-hype-9x16/template.yaml     # 竖屏高燃风：9:16 blur_pad
```

代码：

| 文件 | 职责 |
| --- | --- |
| `renderer/templates.py` | 加载 + 严格校验 `template.yaml`（缺失/非法抛 `TemplateError`，带路径与字段名） |
| `renderer/compositor.py` | Pillow 预渲染片头/片尾/角标 PNG + FFmpeg `filter_complex` 合成出片 |
| `renderer/montage.py` | 高潮峰值校准、Audio-First 节拍锁死变速 EDL（1.25x 蓄力→1x 切入→0.5x 慢动作→1.12x 收尾）与轻量重低音/转场音效 |
| `renderer/audio_beats.py` | 真实无版权 BGM 节拍/Drop 分析（`.beats.json`）与 FFmpeg 段落踩点拼接滤镜链 |
| `renderer/recorder.py` | 母带命中后直接调 `compositor.compose_template()`，不启动 Dota 2 |
| `renderer/worker.py` | 从 `claim` 读 `job.get("template_id") or "esports-clean-16x9"`，加载模板传给渲染器 |

---

## 1. Schema（`template.yaml`）

```yaml
id: esports-clean-16x9          # 必填，必须与目录名一致，^[a-z0-9][a-z0-9_-]{0,63}$
name: "电竞简洁风 (16:9)"        # 必填，控制面/Web 展示名
description: "…"                # 可选
aspect: "16:9"                  # 必填，16:9 或 9:16，且必须与 width:height 一致
width: 1920                     # 必填，偶数（H.264 yuv420p）
height: 1080                    # 必填，偶数
fps: 60                         # 必填，1..240
is_default: true                # 可选，默认 false；控制面用它排首位并作为缺省模板

layout:
  mode: fit                     # fit（等比缩放 + 黑边）| blur_pad（模糊背景 + 清晰前景带）
  crop_width_ratio: 1.0         # 0.1..1.0；blur_pad 下前景裁剪源画面宽度的比例（居中裁）
  blur_sigma: 0                 # 0..200；blur_pad 背景高斯模糊半径（按 1/4 分辨率施加后放大）
  fg_y_ratio: 0.5               # 0..1；前景带纵向位置，0=顶、0.5=居中、1=底

intro:
  enabled: true                 # 片头卡开关
  duration_sec: 2.5             # enabled=true 时必须 > 0（<= 30）
  title_template: "高光时刻"     # 支持占位符，见 §3
  subtitle_template: "{hero_name} · MATCH {match_id}"

outro:
  enabled: true
  duration_sec: 2.0
  title_template: "本局战绩"
  subtitle_template: "{clip_count} 段高光 · MATCH {match_id}"

transition:
  type: fade                    # ffmpeg xfade 名：fade/dissolve/fadeblack/fadewhite/
                                # wipeleft/wiperight/slideleft/slideright/smoothleft/
                                # smoothright/circleopen/circleclose
  duration_sec: 0.6             # 0..5；0 表示直接 concat（无转场）；必须小于每个片段时长

badge:
  enabled: true                 # 每段高光的角标（Pillow 预渲染透明 PNG）
  position: top_right           # top_left|top_right|top_center|bottom_left|bottom_right|bottom_center
  margin_x: 64                  # 距画布边缘像素
  margin_y: 56
  accent_color: "#ffb020"       # #RRGGBB，角标左侧强调条 / 片头片尾强调线

audio:
  bgm_file: ""                  # 相对模板目录的路径（或绝对路径）；空 = 不混 BGM
  bgm_volume: 0.25              # 0..2
  duck_game_volume: 1.0         # 0..1，混 BGM 时的游戏原声音量（ducking）；无 BGM 时不生效
```

校验规则（`renderer/templates.py::validate_template`）：字段类型严格（`fps`/`width` 等不接受
字符串或布尔）、缺必填字段直接报错、未知 `layout.mode` / `transition.type` / `badge.position`
/ 非法颜色 / 负时长一律 `TemplateError`，绝不静默回退。`audio` 段可整体省略（取默认值）。

## 2. 内置模板

| id | 名称 | 画幅 | layout | 片头 | 转场 | 角标 | 视觉特效 / 包装 | 片尾 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `esports-clean-16x9`（默认） | 电竞简洁风 (16:9) | 1920x1080@60 | `fit` | 2.5s | `fade` 0.6s | 右上角 `#ffb020` | 经典简约 | 2.0s |
| `vertical-hype-9x16` | 竖屏高燃风 (9:16) | 1080x1920@60 | `blur_pad` (`0.62`, `sigma 28`) | 2.0s | `fade` 0.5s | 底部居中 `#ff3b5c` | 经典竖屏 | 2.0s |
| `douyin-headline-9x16` | 抖音大字报 (9:16) | 1080x1920@60 | `blur_pad` (`0.68`, `sigma 30`) | 1.5s | `fade` 0.4s | 底部居中 `#ffbe0b` | 经典顶部/底部大字报 | 1.8s |
| `douyin-viral-9x16` | 抖音爆款高燃 (9:16) | 1080x1920@60 | `blur_pad` (`0.68`, `sigma 32`, `bg_dim 0.22`) | **0s（直接进高潮）** | `fadewhite` 0.25s | `douyin_fire` 滑入双语 | 抖音安全区 + 英雄肖像双色大字报 + 发光边框 + `vivid_esports` + 切段闪白 + 进度条 | 1.6s `esports_pro`（KDA卡） |
| `phonk-montage-9x16` | Phonk 暗黑踩点 (9:16) | 1080x1920@60 | `blur_pad` (`0.64`, `sigma 34`, `bg_dim 0.30`) | **0s（直接开秀）** | `fadeblack` 0.22s | `phonk_slash` 滑入双语 | `phonk_dark` 调色 + 强暗角 + 闪白/RGB色差/微距震动 + 赛博红青大字报 + 绯红进度条 | 1.5s `phonk_dark`（KDA卡） |
| `bilibili-esports-16x9` | B站赛事级集锦 (16:9) | 1920x1080@60 | `fit` | 1.8s `esports_pro` | `smoothleft` 0.35s | 左上安全位 `esports_banner` 滑入双语 | `cinematic_gold` 鎏金调色 + 轻暗角 + 切段闪白 + 底部鎏金进度条 | 2.2s `esports_pro`（KDA卡） |
| `cinema-combat-16x9` | 电影级战斗混剪 (16:9) | 1920x1080@60 | `fit` + 2.35:1 宽银幕黑边 | **0s（开场高潮闪切 Hook）** | `hblur` 0.28s 甩镜 | 仅在高潮慢动作瞬间滑入 | **动态剪辑引擎**：峰值自动定位 + 4段自然变速（~1.25x蓄力→1x切入→0.5x慢动作1.30x推镜→~1.12x收尾）+ RGB 技能 Bloom 辉光 + 高潮帧闪白/RGB撕裂/震动/重低音冲击 + 真实 `epic` BGM 段落踩点拼接 | 2.0s `esports_pro` |
| `combat-rush-9x16` | 极速高能战斗剪辑 (9:16) | 1080x1920@60 | `blur_pad` (`0.64`, `bg_dim 0.32`) | **0s（开场高潮闪切 Hook）** | `zoomin` 0.24s 冲击 | 仅在高潮慢动作瞬间滑入 | **动态剪辑引擎**：峰值裁空窗 + 4段自然变速（~1.25x蓄力→1x→0.5x慢动作）+ 前景窗 1.28x 推镜 + RGB 技能 Bloom + 高潮闪白/色差/震动/重低音冲击 + 真实 `edm` BGM 段落踩点拼接 | 1.6s `phonk_dark` |

> 爆款拆解、安全区参数与 GitHub 工具调研详见 [`docs/viral-templates-research.md`](viral-templates-research.md)。
> 官方英雄肖像素材可用 `python3 scripts/fetch_hero_portraits.py`（或 `--all`）拉取到 `templates/_assets/heroes/`。

## 3. 文本占位符

`title_template` / `subtitle_template` 用 Python `str.format_map` 渲染，可用：

| 占位符 | 示例 |
| --- | --- |
| `{hero_name}` | `npc_dota_hero_antimage` → `Antimage` |
| `{match_id}` | `9115058345` |
| `{steam32_id}` | `1171243748` |
| `{clip_count}` | `2` |

未知占位符渲染为空串，不报错。字体优先用镜像里的 `NotoSansCJK-Bold/Regular.ttc`
（自动选 SC 字面），缺字时回退 `DejaVuSans-Bold.ttf`。

## 4. 合成管线（`renderer/compositor.py`）

1. **Pillow 预渲染**到 `work_dir/template-assets/`：
   - `intro.png` / `outro.png`：整帧渐变底 + 强调线 + 标题/副标题 + `DOTAMOMENT` 品牌角标；
   - `badge-XX.png`：每段 `label` 一张透明 PNG（半透明圆角底板 + 强调竖条 + 白色粗体文字）。
2. **FFmpeg `filter_complex`**：
   - 每个片段先 `setpts=PTS-STARTPTS,fps=<fps>`（`setpts` 必须在 `fps` 之前，否则 xfade 报
     `The inputs needs to be a constant frame rate`）；
   - `fit`：`scale=W:H:force_original_aspect_ratio=decrease,pad=W:H:(ow-iw)/2:(oh-ih)/2:color=black`；
   - `blur_pad`：`split=2` → 背景 `scale(cover)+crop+gblur(sigma/4)`（1/4 分辨率模糊后放大，
     视觉等价且快一个数量级）→ 前景 `crop=iw*crop_width_ratio:ih:居中` 后 `scale=W:-2` →
     `overlay=x=(W-w)/2:y=(H-h)*fg_y_ratio`；
   - 片头/片尾用 `-loop 1 -t <duration> -i card.png` + `anullsrc` 静音轨参与同一条
     `xfade` / `acrossfade` 链；片头/片尾卡已按模板画布整幅预渲染，只做
     `fps`/`scale=W:H`/`setsar`/`format=yuv420p` 归一化，**不套用 `fit` 黑边或 `blur_pad`
     的裁剪/模糊/放大**（否则会裁掉品牌角标并二次放大文字）；
   - **角标在转场链之后叠加**：每段角标带 `enable='gte(t,a)*lt(t,b)'` 门控。窗口在转场中点
     切换（`badge_windows()`）：进入某段的转场中点开始显示，离开该段的转场中点结束；半开区间
     首尾相接，任一时刻屏幕上只有一个角标，片头/片尾独占时段没有角标；
   - 可选 BGM：`-stream_loop -1 -i bgm`，`volume=duck_game_volume` 压游戏声，
     `amix=inputs=2:duration=first:normalize=0` 混音；
   - 输出：`libx264 -preset veryfast -crf 20 -profile:v high -pix_fmt yuv420p -r <fps>`、
     `aac 160k 48k stereo`、`-movflags +faststart`。
3. 期望总长 = `片头(若启用) + Σ片段时长 + 片尾(若启用) - 转场时长 × (段数 - 1)`。

## 5. 扩展示例

新增一套 1080p 竖屏「赛事集锦」模板（只放目录即可）：

```bash
mkdir -p templates/event-recap-9x16
cat > templates/event-recap-9x16/template.yaml <<'YAML'
id: event-recap-9x16
name: "赛事集锦 (9:16)"
description: "竖屏赛事集锦：白描边角标 + 2.5s 片头"
aspect: "9:16"
width: 1080
height: 1920
fps: 60
is_default: false

layout:
  mode: blur_pad
  crop_width_ratio: 0.70
  blur_sigma: 20
  fg_y_ratio: 0.45

intro:
  enabled: true
  duration_sec: 2.5
  title_template: "MATCH HIGHLIGHTS"
  subtitle_template: "{hero_name} · {clip_count} 段高光"

outro:
  enabled: true
  duration_sec: 1.5
  title_template: "GG"
  subtitle_template: "MATCH {match_id}"

transition:
  type: dissolve
  duration_sec: 0.4

badge:
  enabled: true
  position: top_center
  margin_x: 0
  margin_y: 120
  accent_color: "#22d3ee"

audio:
  bgm_file: "assets/hype.wav"   # 相对 templates/event-recap-9x16/；文件缺失时合成报明确错误
  bgm_volume: 0.3
  duck_game_volume: 0.8
YAML
```

- 控制面 `GET /api/templates` 下次请求即出现该模板；`POST /api/jobs` 传 `template_id: event-recap-9x16` 即可。
- 校验单测可直接 `load_template("event-recap-9x16", "templates")` 冒烟。

## 6. 测试

```bash
docker run --rm dotamoment/renderer:0.1 \
  python3 -m unittest discover -s /opt/renderer/tests -v
```

- `renderer/tests/test_templates.py`：两套首发模板字段契约 + 全部非法输入（缺字段/类型错/画幅不符/时长非法/颜色非法/目录不匹配/YAML 损坏）。
- `renderer/tests/test_compositor.py`：时间线/角标窗口/滤镜串纯逻辑断言 + 真实 FFmpeg 合成
  （16:9 与 9:16 的分辨率/60fps/时长/双轨 AAC、片头/主体/角标/片尾抽帧断言、转场单角标逐帧比对、BGM 混音）。
