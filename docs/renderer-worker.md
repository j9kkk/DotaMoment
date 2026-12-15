# 渲染 Worker：VConsole2 控制 + 双进程录制 + FFmpeg 成片

本文件说明渲染 worker（`renderer/`）的协议、录制与合成实现，配套 `docs/renderer-env.md`
（镜像与显示栈说明）。代码在 `renderer/`，镜像里落在 `/opt/renderer/`（`PYTHONPATH=/opt/renderer`）。

```
renderer/
├── vconsole.py   Source 2 VConsole2 TCP 客户端（帧格式 + 控制台流解析）
├── recorder.py   回放控制 + 双进程录制 + 干净母带持久化/复用（合成交给 compositor）
├── templates.py  声明式模板包加载与校验（templates/<id>/template.yaml）
├── compositor.py Pillow 预渲染片头/片尾/角标 + FFmpeg filter_complex 模板合成
├── worker.py     控制面轮询、模板下发、阶段心跳、成片上传、信号优雅退出
└── tests/        unittest（容器内 python3 -m unittest discover 全绿）
```

---

## 1. 运行方式

一键编排（`docker-compose.yml`，server + renderer，均用 host 网络）：

```bash
DOTAMOMENT_PORT=8080 docker compose up -d --build   # 8080 被占用时换端口
# 浏览器打开 http://127.0.0.1:8080/
```

单独起 Worker：

```bash
docker run -d --name dm-worker --network host \
  --device /dev/dri:/dev/dri --group-add 44 --group-add 109 \
  -e RENDERER_BACKEND=wayland \
  -e SERVER_URL=http://127.0.0.1:8080 \
  -e DOTA2_DIR=/data/dota2 -e WORK_DIR=/data/work -e OUTPUTS_DIR=/data/outputs \
  --shm-size=2g -v "$PWD/data:/data" \
  dotamoment/renderer:0.1 python3 -u /opt/renderer/worker.py
```

| 环境变量 | 默认 | 说明 |
| --- | --- | --- |
| `SERVER_URL` | `http://127.0.0.1:8080` | 控制面地址。loopback 主机自动忽略容器级 `HTTP_PROXY` |
| `DOTA2_DIR` | `/data/dota2` | Dota 2 客户端根目录（也用于读 `game/dota/console.log`） |
| `WORK_DIR` | `/data/work` | 下载回放与临时切片 |
| `OUTPUTS_DIR` | `/data/outputs` | 成片落盘目录（上传后仍保留一份） |
| `POLL_INTERVAL_SEC` | `5` | 空闲轮询间隔 |
| `HEARTBEAT_INTERVAL_SEC` | `30` | 长阶段里重复上报当前阶段的心跳周期 |
| `WORKER_ONCE` | `0` | `1` = 处理完一个任务就退出（探针/测试用） |
| `CLIPS_DIR` | `/data/clips` | 干净母带根目录，母带落在 `{CLIPS_DIR}/{match_id}_{steam32_id}/` |
| `TEMPLATES_DIR` | `/templates` | 声明式模板包根目录，`{TEMPLATES_DIR}/{template_id}/template.yaml`（见 `docs/templates.md`） |
| `HUD_MODE` | `clean` | 画面形态：`clean` / `raw` / `cinematic`（见 §5） |
| `FORCE_RERECORD` | `0` | `1` = 忽略已有母带，重新录制 |
| `GPU_LOCK_PATH` | `$WORK_DIR/.gpu-render.lock` | 单机 GPU/VConsole 排他锁（`fcntl.flock`） |
| `RENDERER_*` / `VCONSOLE_PORT` | 见 `renderer-env.md` | 透传给录制链路 |

> **同机单实例约束**：`RenderWorker.process()` 渲染全程持有 `GPU_LOCK_PATH` 排他锁（`flock`，`finally` 释放），
> 第二个实例会阻塞等锁而不是抢 GPU。跨容器**不能用同一个文件锁**（各自 `/data/work` 不一定共享），
> 且两个容器同时开 sway/Xwayland 会争抢 `/dev/dri` 与宿主网络命名空间里的 X 抽象 socket，
> 画面直接黑屏（`grim` 抓出 6121 字节纯黑 PNG）。因此一台机器上只应跑 **一个** renderer 容器；
> 锁是给同容器内的并发/重入与多 worker 部署（共享 `WORK_DIR` 卷）兜底的第二道保险。

单测（容器内，107 项，含真跑 ffmpeg 合成与 mock 控制面）：

```bash
# renderer/ 已 COPY 进镜像的 /opt/renderer，直接跑
docker run --rm dotamoment/renderer:0.1 python3 -m unittest discover -s /opt/renderer/tests -v

# 或者挂仓库目录跑（不写临时容器名，跑完手动 docker rm dm-ut）
docker run --name dm-ut -v "$PWD/renderer:/src:ro" -w /src -e PYTHONPATH=/src \
  dotamoment/renderer:0.1 python3 -m unittest discover -s /src/tests -v
docker rm dm-ut
```

Worker 生命周期：`claim(204 → 睡) → 解析回放路径 → loading_replay → recording_clip×N → compositing → uploading → done`，
任何异常都会 `POST /result` 上报 `failed` + 原因；`SIGTERM/SIGINT` 会终止 Dota 2 与 ffmpeg 子进程并让任务失败退出。

回放优先读共享卷（`claim` 里的 `replay_local_path`），读不到才走 `GET /api/worker/jobs/{id}/replay` 流式下载。

失败上报：`ControlPlane.post_result()` **总是**发 `multipart/form-data`（`status`/`reason` 是普通字段，有视频时才多带 `video` 文件）。
控制面用 `r.MultipartReader()` 读 body，失败分支若不带 video，`requests` 会退回
`application/x-www-form-urlencoded` 而被直接 400（任务永远卡在 `rendering`）。

对局判定阈值：`wait_in_game()` 的 `floor_bytes` 按 `self.size` 像素面积缩放
`max(200_000, int(2_600_000 * w * h / (1920*1080)))`（1080p=2.6 MB，720p≈1.16 MB），
不再硬编码 1080p 常量（实测 720p 帧 PNG 只有 ~1.97 MB，旧阈值必挂）。

## 2. VConsole2 协议（实测字节，非猜测）

`renderer-env.md` 原本写着「VConsole2 能连上但 `demo_*` 命令不生效」——那是因为封包格式不对。
真实格式是一帧一帧的 **12 字节头 + payload**：

| 偏移 | 长度 | 内容 |
| --- | --- | --- |
| 0 | 4 | ASCII magic：服务器→客户端 `AINF`/`CHAN`/`PRNT`/`ADON`/`CVRB`；客户端→服务器 `CMND` |
| 4 | 4 | 协议版本，常量 `00 d4 00 00`（即 `0x00D40000`） |
| 8 | 2 | **总帧长（含 12 字节头），大端** |
| 10 | 2 | 保留 0 |
| 12 | n | payload；`PRNT` 的 payload 前 24 字节是回显/序号前言，其后是 UTF-8 控制台文本（`\0` 结尾） |

`pack_command_frame("echo hi")` 的实测字节：

```
43 4d 4e 44 | 00 d4 00 00 | 00 14 | 00 00 | 65 63 68 6f 20 68 69 00
"C M N D"     version       len=20          "echo hi\0"
```

`vconsole.py` 的 `iter_frames()` 负责拆帧（含断帧/错位重同步），`VConsole2.wait_for()` 在**原始文本流**上做子串等待
（PRNT 是分片，一行可能跨两帧，不能只匹配“完整行”）。

### 2.1 实测生效的命令

| 命令 | 效果 | 证据 |
| --- | --- | --- |
| `echo X` | 回显到 PRNT 流 | 回包出现 `X` |
| `demo_pause` / `demo_resume` | 暂停/继续回放 | 暂停后连续两帧 PNG 差异 YAVG≈0.19，继续后 ≈11.9 |
| `demo_gototick <tick>` | 跳到 replay tick | `console.log` 出现 `Demo Skipping finished at tick 40100`，画面跳到 10:18 |
| `demo_timescale <x>` | 回放倍速 | 同上日志链路 |
| `dota_spectator_hero_index <0..9>` | 选目标玩家（镜头跟随对象） | 面板显示 `HERO CHASE · Hoodwink` |
| `dota_spectator_mode <0..3>` | 0=Directed 1=Free 2=**Hero Chase** 3=PlayerView | 面板标签随之切换 |
| `spec_autodirector 0` | 关掉自动导播，避免抢镜头 | `cvarlist` 回读为 `false` |
| `tv_nochat 1` | 不接收聊天消息（隐藏聊天） | convar 存在并可写 |

**不生效**：`spec_mode` / `spec_player` / `spec_goto`（客户端命令，VConsole 是“服务端控制台”，只会静默忽略），
`dota_hud_chat_enable`（该 convar 不存在）。

### 2.2 踩过的两个坑

1. **暂停时 `demo_gototick` 不切画面**：跳过确实发生了（`console.log` 有 `Demo Skipping finished`），
   但暂停状态下 Panorama 仍画着选人界面。`recorder.seek()` 因此是「先 resume → gototick → 轮询画面直到进入对局 → 再 pause」。
2. **`+playdemo` 会弹 `SELECT A BROADCASTER`**：它盖在选人界面上，`seek()` 每次重试都会用 xdotool 点掉
   `(965,465)`（该坐标来自 `renderer-env.md` §7.4）。

## 3. 显示栈与输入注入

- Dota 2 用 SDL3，`DISPLAY`/`WAYLAND_DISPLAY` 同时存在时**优先走原生 Wayland**；那样 `xdotool`（XTEST）点不到任何东西。
- 修法：`recorder._env()` 强制 `DISPLAY=:0`（Xwayland）+ `SDL_VIDEO_DRIVER=x11`，游戏以 X11 客户端跑在 Xwayland 上，
  `xdotool` 可用；渲染仍然进入 sway 的 HEADLESS-1，`wf-recorder` 照常抓。
- `xenv.sh` 里 `export DISPLAY=${DISPLAY:-:0}` 会在镜像自带 `DISPLAY=:99` 时保留 `:99`，worker 侧已改成强制 `:0`
  （否则游戏落到没有 X server 的 `:99`，只剩 Wayland 表面）。

## 4. 录制与合成

- 每段：`record.sh -o clip.mp4 -d <end_sec-start_sec> -s 1920x1080 -r 60 -b 12M --backend wayland`
  —— 视频 `wf-recorder`(h264_vaapi) 与音频 `ffmpeg -f pulse -i virt.monitor`(AAC 48k stereo) **两个进程**并行，
  录完 `-c copy` 复用（硬约束，见 `renderer-env.md` §4）。录制前 0.5 s 先 resume，避免 `PLAYBACK PAUSED` 横幅进画面。
- 合成（全部走声明式模板引擎，详见 `docs/templates.md`）：worker 从 `claim` 取
  `job.get("template_id") or "esports-clean-16x9"`，`templates.load_template()` 校验后把 `Template`
  传给 `ReplayRenderer`；`compositor.compose_template()` 负责：
  1. Pillow 预渲染片头卡/片尾卡（整帧 PNG）与每段高光的透明角标 PNG（Noto CJK 粗体 + 强调条）；
  2. FFmpeg `filter_complex`：每段 `setpts=PTS-STARTPTS,fps=<fps>` → `fit`（等比缩放+黑边）或
     `blur_pad`（模糊背景 + 居中清晰前景带）→ 片头/片段/片尾串 `xfade=transition=<type>` /
     `acrossfade` → **在转场链之后**按精确时间窗叠加透明角标 PNG → 可选 BGM 混音 →
     `libx264 -preset veryfast -crf 20 -profile:v high -pix_fmt yuv420p -r <fps>`、`aac 160k 48k stereo`、`-movflags +faststart`。
- **角标必须在 `xfade` 之后**：先把标签烧进各自输入再交叉淡化，转场期间两份文字会随画面互相叠加
  （实测转场中点出现 “TULTRA KILL”，两段标签都不可读）。现在角标 PNG 在转场链之后叠加，每张带
  `enable='gte(t,a)*lt(t,b)'`（半开区间），窗口在**转场中点**切换（`compositor.badge_windows()`）：
  进入某段的转场中点开始显示，离开该段的转场中点结束；相邻窗口首尾相接、互不重叠，任一时刻屏幕上
  只有一个角标；片头/片尾独占时段（含进入片头后的转场前半段）不显示角标。
  `ComposeIntegrationTests.test_transition_frames_show_exactly_one_badge` 用同色双段素材 + 单标签参考帧做
  逐帧比对（正确帧与参考帧平均绝对差 < 3.0，另一标签 > 5.0），先烧字再 xfade 的旧实现会被直接打红。
- 数学：`总长 = 片头(若启用) + Σ片段时长 + 片尾(若启用) - 转场时长 × (段数 - 1)`
  （`compositor.build_timeline()` 给出期望值，集成测试再用 ffprobe 复核）。
- **ffmpeg 7.1 的坑**：`setpts=PTS-STARTPTS` 必须排在 `fps` **之前**。排在后面会把 link 的帧率置成 `1/0`，
  `xfade` 直接报 `The inputs needs to be a constant frame rate` 并以 rc 234 退出。
- `blur_pad` 的背景模糊在 1/4 分辨率上以 `blur_sigma/4` 施加后放大（视觉等价、CPU 成本低一个数量级，
  母带命中要秒级出片）；`fit` 不产生 `gblur`。

## 5. 画面形态 `HUD_MODE`

`recorder.ReplayRenderer(hud_mode=...)` / 环境变量 `HUD_MODE`（默认 `clean`）：

| 值 | 画面 | 实际发送的命令 |
| --- | --- | --- |
| `raw` | P0 原始画面（右上角回放控制面板完整可见） | 不发送任何 HUD 命令 |
| `cinematic` | 只留 3D 场景 + 血条/伤害数字等世界内浮层，Panorama 全隐 | `sv_cheats 1`、`r_drawpanorama 0`、`dota_hide_cursor 1` |
| `clean`（默认） | 保留对局 HUD（顶栏/底部英雄面板/小地图/击杀播报/血条），**去掉右上角回放控制面板** | prepare 阶段不发命令；进对局后 xdotool 点折叠钮，成功后发 `dota_hide_cursor 1` |

### 5.1 `clean` 为什么是「点击折叠」而不是 convar

实测（`libclient.so` 字符串 + 运行时客户端 `cvarlist` 全量 2639 条）：

- **没有**任何 convar/concommand 能只隐藏回放面板：`dota_spectator_hudhide`、
  `dota_spectator_options_autohide`、`dota_hud_replay_scrubber`、`dota_clip_builder_hide_game_ui`、
  `dota_hud_hide_*`、`hidehud`、`gameui_hide` 全是 Panorama 侧标识符，不是 convar
  （`cvarlist dota_spectator` 只有 5 条：`mode`/`hero_index`/`pin_open`/`shoulder_view`/`use_broadcaster_stats_panel`）；
- 唯一能关 UI 的 `r_drawpanorama` 是 cheat（必须先 `sv_cheats 1`），且关掉的是**全部** Panorama → 即 `cinematic`；
- 面板右上角 `X` 是「离开游戏」（点了弹 `Confirm Disconnect`），**不能点**；面板标题栏的 `>>` 是折叠钮。

`clean` 因此：进入对局后（`seek()` 成功、画面已经在回放里），用 `xdotool` 点折叠钮
`(1905, 68)`，再把指针停到屏幕中心 `(960, 540)`（避免悬停重新展开）。**只点一次**：面板折叠后
同一坐标就是 `<<` 展开钮，再点会把面板点开。点击前后各用 `grim` 截面板区域算 `signalstats`
平均亮度做对比（面板是半透明黑盒，绝对值随场景变，但一次折叠会让该区域亮度变化 40+，阈值取 12），
差值达标才算折叠成功并随后发 `dota_hide_cursor 1`；差值不足只记 warning、不重试。
每局只在第一段前做一次：`_panel_attempted` 在点击前就置位（`_panel_collapsed` 只记录经亮度校验确认的折叠），
因此即使亮度校验读不到数也绝不会在下一段重试——同一坐标折叠后是 `<<` 展开钮，重试会把面板点开。
该坐标来自 1920x1080 实测截帧（§5.2），**换成别的 `RENDERER_SIZE` 需重测**。

**踩坑（实测）**：`dota_hide_cursor 1` 不能在 `prepare_replay()` 里发 —— 回放还没进对局就
隐藏指针，之后面板会**静默忽略鼠标点击**（A/B 实测：`HUD_MODE=raw` 下同一坐标点击折叠成功，
`clean` 预先发 `dota_hide_cursor 1` 后点 3 次都无效；进对局后再发则不影响）。所以 `clean`
在 `prepare_replay()` 阶段**不发任何 HUD 命令**，指针隐藏挪到折叠成功之后（`_hide_cursor()`）。
另：`wf-recorder`/`wlr-screencopy` 本来就不录指针，所以隐藏指针只影响屏上状态。

### 5.2 截帧对照（2026-12-15 实测，9115058345.dem @ tick 45000，1080p）

| 操作 | 右上角（crop 400x340 @ 1520,0） | 结论 |
| --- | --- | --- |
| 基线 | 回放面板完整（5 个播放键 / `NEXT HIGHLIGHT` / 时间轴 / 剪刀 / `1x` / 图钉） | 面板在 |
| `dota_spectator_hudhide 1`、`dota_spectator_options_autohide 1`（含 `sv_cheats 1`） | 面板原样 | 无效（非 convar） |
| `dota_clip_builder_hide_game_ui 1` | 面板原样 | 无效（非 convar） |
| `sv_cheats 1; r_drawpanorama 0` | 全部 Panorama 消失，只剩 3D + 血条/飘字 | 即 `cinematic` |
| 点 `(1905, 68)` 折叠钮 + 指针移开 5s | 面板收起，只剩右上角 `X` 和 `<<` 两个小图标 | 即 `clean` 的母带形态 |
| 点 `(1890, 22)`（`X`） | 弹出 `Confirm Disconnect` 对话框 | **禁用** |

> 注意：`clean` 母带右上角残留的 `X` / `<<` 是折叠把手（约 35x20 px 两个小字形），不是回放面板本身。
> 需要「完全无 UI」的镜头（片头、封面）用 `cinematic` 母带或 P1 模板裁切。

## 6. 干净母带持久化（跨 P1 契约）

环境变量：`CLIPS_DIR`（默认 `/data/clips`）、`FORCE_RERECORD`（默认 `0`）。

录完未加角标/未拼转场的各段原片后（`ReplayRenderer.persist_master()`），原子落盘到
`{CLIPS_DIR}/{match_id}_{steam32_id}/`：

```
/data/clips/9115058345_123456789/
├── clip-01.mp4          # 与 highlights.clips 顺序一致的干净段（无角标/无转场）
├── clip-02.mp4
└── timeline.json        # 先写 .tmp + fsync 再 os.replace；每个 clip 同样 .tmp → os.replace
```

`timeline.json`（`schema_version: 1`）：

```json
{
  "schema_version": 1,
  "match_id": 9115058345,
  "steam32_id": 123456789,
  "player_slot": 0,
  "hero_name": "npc_dota_hero_...",
  "tick_rate": 30,
  "size": "1920x1080",
  "fps": 60,
  "hud_mode": "clean",
  "clips": [
    {"id": "clip-1", "file": "clip-01.mp4", "type": "ultra_kill", "label": "ULTRA KILL",
     "start_tick": 0, "end_tick": 0, "start_sec": 0.0, "end_sec": 0.0, "duration_sec": 0.0, "score": 80}
  ]
}
```

**复用判定**（`ReplayRenderer.load_master()`，`FORCE_RERECORD != 1` 时才走）：
`timeline.json` 可解析、`schema_version==1`、`hud_mode`/`size`/`fps` 与当前一致、
`clips` 数量与顺序一致且每段 `id`/`start_tick`/`end_tick` 相等、且每个 `clip-*.mp4` 存在且非空。
`fps` 等数值解析带 `try/except (TypeError, ValueError)`：损坏的 `timeline.json` 返回 `None` 安全降级重录，不会崩。
命中则**完全跳过启动 Dota 2**，直接 `compose()` 走模板引擎出成片（模板取 worker 从 `claim` 传下来的
`template_id`，缺省 `esports-clean-16x9`；进度文案「命中干净母带 … 跳过 Dota 2 录制」）；
任何一条不符（比如换了 `HUD_MODE` 或 `RENDERER_SIZE`）就重新录制并覆盖母带。
`timeline.json` 最后写、写完才 `os.replace`，所以半成品目录不会被误判为「完整母带」。
> 母带是 `wf-recorder` 录的 `yuvj420p`（pc range）；模板合成末端统一 `scale=out_range=tv,format=yuv420p`，
> 成片 ffprobe 为 `yuv420p`（limited range）而不是 `yuvj420p`。

## 7. 验收记录

参考实机（`dotamoment/renderer` 镜像 + 控制面 `dotamoment/server`，端口 18099）实测
`9115058345.dem` / `steam32=1171243748`（clips: ULTRA KILL 75760–76372、TRIPLE KILL 134602–135422）：

- 单测：`Ran 74 tests in 31.196s OK`（`docker run --rm dotamoment/renderer:0.1 python3 -m unittest discover -s /opt/renderer/tests`）。
- 首次渲染（`FORCE_RERECORD=1`，`HUD_MODE=clean`）：日志
  `replay control panel collapsed (chevron 1905,68, luma 62.3 -> 77.8, pointer parked 960,540)`；
  母带落盘 `/data/clips/9115058345_1171243748/{timeline.json,clip-01.mp4(102 MB),clip-02.mp4(183 MB)}`；
  成片 `abad5e628654bbe6.mp4` 46.85 s / h264 1920x1080 60fps + aac / 111.8 MB；抽帧确认顶栏、底部英雄面板、小地图、
  击杀播报都在，右上角只剩折叠后的 `X` + `<<`（`ULTRA KILL` 角标在 `xfade` 后正确叠加）。
- 二次提交（无 `FORCE_RERECORD`）：`命中干净母带 … 跳过 Dota 2 录制`，无 `launching Dota 2`，
  14 s 出片 `6c43d4559a99c264.mp4`（46.845 s / 111,819,939 B，与首次逐字节等长）。
- 失败上报：`POST /api/worker/jobs/{id}/result` 用 `multipart/form-data`（`status=failed` + `reason`）被服务端正常解析
  （对非 rendering 任务回 409，而不是旧的 400）。
- 残留：worker 容器 `--rm` 退出，`docker ps` 无 renderer/probe 容器，无 dota2 / sway / wf-recorder 进程。

> 注意：同机只应运行一个 renderer 容器——两个 renderer 争 `/dev/dri` 与宿主 netns 下的 X 抽象 socket
> 会抓出 6121 B 纯黑帧。

### 7.1 模板引擎验收

- 镜像：`docker build --network host -t dotamoment/renderer:0.1 -f docker/Dockerfile.renderer .`
  （通过；镜像内 `python3-yaml`/`python3-pil` 就绪，`/templates/{esports-clean-16x9,vertical-hype-9x16}` 已打包，`TEMPLATES_DIR=/templates`；网络需要代理时加 `--build-arg HTTP_PROXY=<proxy> --build-arg HTTPS_PROXY=<proxy>`）。
- 全量单测：`docker run --rm dotamoment/renderer:0.1 python3 -m unittest discover -s /opt/renderer/tests -v` →
  `Ran 109 tests OK`（含 `test_templates.py` 契约/非法输入、`test_compositor.py` 纯滤镜断言 + 真跑两套模板 FFmpeg 合成/转场单角标/全范围转 yuv420p/BGM 混音）。
- 母带直出（容器挂载 `data/clips:ro`，`ReplayRenderer.render()` 命中 `9115058345_1171243748`，把 `_launch_dota` / `prepare_replay` 换成直接抛错以证明未启动 Dota 2、未碰 VConsole）：
  - `esports-clean-16x9`：16.1 s 出片 `job-esports-clean-16x9.mp4` 96,915,243 B，`ffprobe` 1920x1080 / 60/1 / h264 High / `yuv420p` / 50.167 s + aac 48000 2ch；
  - `vertical-hype-9x16`：28.5 s 出片 `job-vertical-hype-9x16.mp4` 62,997,480 B，`ffprobe` 1080x1920 / 60/1 / h264 High / `yuv420p` / 49.967 s + aac 48000 2ch。
  - 时长核对：`2.5+20.267+27.2+2.0-3×0.6 = 50.167`、`2.0+20.267+27.2+2.0-3×0.5 = 49.967`。
  - 抽帧视觉（拼 2×2 联系表逐张核对）：16:9 片头 `高光时刻 / Antimage · MATCH 9115058345`、主体右上角 `ULTRA KILL` / `TRIPLE KILL`、片尾 `本局战绩 / 2 段高光 · MATCH 9115058345`；9:16 清晰中央带 + 模糊上下填充、底部居中 `ULTRA KILL` / `TRIPLE KILL`、片头 `高燃时刻`、片尾 `战绩回顾`；中文字形无豆腐块/错位。
  - 转场抽帧（16:9 clip1→clip2 中点 21.87 s）：t=21.80 只显示 `ULTRA KILL`，t=21.95 只显示 `TRIPLE KILL`，无叠影。