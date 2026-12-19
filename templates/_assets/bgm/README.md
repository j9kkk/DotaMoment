# 免版权 BGM 素材库（CC0 / Public Domain）

本目录存放 DotaMoment 渲染器按任务级 `bgm` 选项自动查找的真实母带级免版权背景音乐及节拍/Drop 分析索引（`<stem>.beats.json`）。
容器内默认挂载路径为 `/templates/_assets/bgm/`（对应宿主机仓库的 `templates/_assets/bgm/`）。

所有内置音频均为 **CC0 1.0 Public Domain** 真实编曲作品，已统一做响度归一化（`loudnorm=I=-14:TP=-1.5:LRA=9`）并转码为 **48 kHz 立体声 192 kbps MP3**。

## 内置曲目清单与版权来源

| `bgm` 选项 | 文件名 | 原曲名 | 作者 | 时长 | BPM | 主 Drop（秒） | 授权协议 | 来源链接 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `epic` | `epic.mp3` | Battle Theme A | cynicmusic | 95.85s | 146.0 | 51.48s（`[10.39, 26.83, 51.48, 62.99, 77.78]`） | CC0 1.0 Public Domain | [OpenGameArt](https://opengameart.org/content/battle-theme-a)（[直链](https://opengameart.org/sites/default/files/battleThemeA_0.mp3)） |
| `edm` | `edm.mp3` | Black Diamond | Joth | 201.46s | 143.0 | 107.43s（`[80.58, 94.00, 107.43, 152.75, 166.17]`） | CC0 1.0 Public Domain | [OpenGameArt](https://opengameart.org/content/black-diamond)（[直链](https://opengameart.org/sites/default/files/Black%20Diamond.mp3)） |
| `hype` | `hype.mp3` | A Flawless Getaway | vitalezzz | 175.44s | 130.0 | 55.42s（`[55.42, 66.50, 103.42, 129.27, 155.12]`） | CC0 1.0 Public Domain | [OpenGameArt](https://opengameart.org/content/a-flawless-getaway)（[直链](https://opengameart.org/sites/default/files/a_flawless_getaway.mp3)） |

- `epic`：史诗管弦/铜管与战鼓推进，适合暴走、史诗团战与横屏电竞剪辑（`cinema-combat-16x9` / `bilibili-esports-16x9`）。
- `edm`：143 BPM 高速电子 Drum & Bass 冲击力极强，适合竖屏高燃快剪（`combat-rush-9x16` / `phonk-montage-9x16`）。
- `hype`：130 BPM 强节奏电子律动，Drop 反差鲜明，适合节奏卡点与短视频传播（`douyin-viral-9x16`）。
- `none`：强制纯游戏原声，覆盖模板默认 BGM。
- `""`（空）：跟随模板 `audio.bgm_file` 配置。

## 节拍分析与 Section-Stitching

每个音频文件旁均配有由 `scripts/analyze_bgm.py` 生成的 `<stem>.beats.json`（包含 `bpm`、`beat_offset`、`bar_sec`、`drops`、`best_drop_sec`、`duration_sec`、`style`）。
渲染器通过 `renderer/audio_beats.py` 读取该文件，并在 FFmpeg `filter_complex` 中将真实音乐的 Pre-Drop Buildup 与高潮 Drop 精准切片拼接（`acrossfade` 三角交叉淡入淡出，误差 `< 5 ms`）对齐到每一个击杀高潮慢放点。

新增或替换曲目后，在渲染器容器内重新生成节拍索引：

```bash
python3 scripts/analyze_bgm.py
```

## 降级策略与自定义规范

- **缺素材不阻断出片**：若指定 BGM 文件不存在，渲染器会记录 `WARNING` 日志并安全降级为无 BGM（仅保留游戏原声）。
- **版权要求**：仅放置拥有商用/分发授权的免版权音乐（推荐 CC0 1.0 Public Domain）。
- **格式建议**：48 kHz 立体声、码率 ≥ 192 kbps（`.mp3` / `.wav` / `.ogg` / `.m4a`）、响度约 `-14 LUFS`，时长 ≥ 45s。
