# 渲染镜像与运行环境（Linux 无头 GPU + 录屏）

本文件说明渲染镜像与运行环境：如何构建 `dotamoment/renderer:0.1`、如何在容器里跑
无头 GPU 渲染 + PulseAudio + FFmpeg VAAPI 录屏、Dota 2 客户端目录约定，以及验收记录。
`renderer/{vconsole,recorder,worker}.py` 直接复用这里的镜像、环境变量与录屏约束。

---

## 1. 镜像

| 项 | 值 |
| --- | --- |
| 镜像 | `dotamoment/renderer:0.1` |
| 基础镜像 | `debian:trixie-slim`（可用 `BASE_IMAGE` build-arg 覆盖） |
| 体量 | 约 1.3 GB |
| 构建文件 | `docker/Dockerfile.renderer` |
| 脚本目录 | `docker/renderer/` → 容器内 `/opt/renderer/`（并软链到 `/usr/local/bin/`） |

构建（仓库根执行；若你的网络访问 apt 源或 Valve CDN 需要代理，传入代理 build-arg）：

```bash
docker build --network host \
  --build-arg HTTP_PROXY=<proxy> \
  --build-arg HTTPS_PROXY=<proxy> \
  -t dotamoment/renderer:0.1 -f docker/Dockerfile.renderer .
```

> 注意：Dockerfile 里**故意不写 `# syntax=docker/dockerfile:1`**，避免构建依赖拉取
> 外部 Dockerfile 前端镜像；经典解析器足够。

### 镜像内容

- X/GL/Vulkan/VAAPI：`xvfb`、`x11-utils`、`x11-apps`、`xauth`、`libgl1`、`libegl1`、
  `libglx-mesa0`、`libgl1-mesa-dri`、`mesa-utils`、`libvulkan1`、`mesa-vulkan-drivers`
  （RADV）、`mesa-va-drivers`（radeonsi）、`vainfo`、`vulkan-tools`（含 `vkcube`）
- 无头合成/采集：`sway`（wlroots headless 合成器）、`xwayland`、`wf-recorder`
  （wlr-screencopy → VAAPI）、`grim`（截帧）
- 音频：`pulseaudio`、`pulseaudio-utils`、`libpulse0`
- 采集/编码：`ffmpeg`（`x11grab`、`pulse`、`h264_vaapi`、`drawtext`）
- 字体：`fonts-dejavu-core`、`fonts-noto-core`、`fonts-noto-cjk`（309 个字体面）
- Python：`python3` + `python3-requests` + `python3-yaml` + `python3-pil`（`renderer/*.py` 直接跑）
- Steam：`steamcmd`（`/opt/steamcmd/steamcmd.sh`）+ `lib32gcc-s1`、`libc6-i386`
- 其它：`tini`（PID 1）、`curl`、`procps`、`xdotool`（XTEST 点击回放 UI）、`tzdata`

镜像构建时自带断言：缺 `x11grab` / `h264_vaapi` / 任一必需二进制
（含 `sway`/`Xwayland`/`wf-recorder`/`grim`）/ `requests` 都会让 `docker build` 直接失败。

## 2. 运行参数

```bash
docker run --rm -it \
  --device /dev/dri:/dev/dri --group-add 44 --group-add 109 \
  -e RENDERER_BACKEND=wayland \
  -v "$PWD/data/dota2:/data/dota2" \
  -v "$PWD/data/replays:/data/replays" \
  -v "$PWD/data/outputs:/data/outputs" \
  dotamoment/renderer:0.1            # 默认 bash，显示 + PulseAudio 已就绪
```

- **必须**用与宿主 `video`/`render` 组一致的 gid（`getent group video render` 查看，
  常见默认 44 / 109）；compose 里由 `VIDEO_GID` / `RENDER_GID` 控制。
  用 `--group-add render` 会直接失败：容器内没有该组名。
- 需要外网（`steamcmd`、Valve CDN）时加 `--network host`，代理通过
  `-e HTTP_PROXY=<proxy> -e HTTPS_PROXY=<proxy>` 传入（容器内 `127.0.0.1` 只指向容器
  自身，所以统一用 host 网络 + 宿主可达的代理地址）。
- `RENDERER_SKIP_ENV=1` 可跳过显示/音频拉起（纯诊断用，例如只跑 `ffprobe`）。

### 环境变量

| 变量 | 值 | 说明 |
| --- | --- | --- |
| `RENDERER_BACKEND` | `x11`（默认）/ `wayland` / `none` | 显示栈。**跑 Dota 2 必须 `wayland`**，见 §5 |
| `DISPLAY` | `:99`（x11）/ `:0`（wayland，Xwayland） | 入口脚本按 backend 覆盖 |
| `WAYLAND_DISPLAY` | `wayland-1`（自动探测） | sway 的 socket，名字由 sway 决定 |
| `XDG_RUNTIME_DIR` | `/tmp/xdg-runtime` | 入口脚本显式 `mkdir` + `chmod 700` |
| `PULSE_SERVER` | `unix:/tmp/pulse-native` | PulseAudio native socket |
| `DOTA2_DIR` | `/data/dota2` | 客户端目录（宿主持久卷） |
| `LIBVA_DRIVER_NAME` | 空（自动探测） | 留空由 libva 自动探测驱动；AMD GPU 可显式设为 `radeonsi` |

可覆盖的调优变量：`RENDERER_SIZE`（默认 `1920x1080`）、`RENDERER_FPS`（60）、
`RENDERER_BITRATE`（`12M`）、`RENDERER_VAAPI_QP`（22）、
`VAAPI_DEVICE`（`/dev/dri/renderD128`）、`RENDERER_AUDIO_SOURCE`（`virt.monitor`）、
`RENDERER_CAPTURE_BACKEND`（`wayland`/`x11grab`）。

## 3. 目录与宿主挂载

```text
./data/                              # 宿主持久卷（不入 git）
├── dota2/        -> /data/dota2        完整 Dota 2 Linux 客户端（约 88 GiB 落盘）
├── replays/      -> /data/replays      解压后的 .dem
└── outputs/      -> /data/outputs      成片 MP4 / 截帧 / 验收日志
```

`data/` 是宿主运行期持久卷，**不入 git**。

## 4. 录屏通路（硬约束）

### 4.1 为什么不能只用 Xvfb

`vkcube` 能在 Xvfb(RADV) 出画面，但 **Dota 2 在 Xvfb 上必然起不来**：

```text
vulkan: No DRI3 support detected - required for presentation
Note: you can probably enable DRI3 in your Xorg config
[弹窗] CreateSwapChain(): The selected graphics queue does not support presenting a swapchain image.
```

根因：Xvfb 虽然在 `xdpyinfo` 里列出 DRI3 扩展，但背后没有 DRM fd，
`xcb_dri3_open` 失败 → RADV 认为所有队列都不支持 present → 游戏要的 swapchain 建不出来。
`-gl` 无效（当前 Dota 2 Linux 客户端只带 `librendersystemvulkan.so`）。

### 4.2 实际交付通路

```text
sway --unsupported-gpu（wlroots headless backend，输出 HEADLESS-1 1920x1080）
   └─ Xwayland (:0，真 DRI3 + dmabuf)   ← Dota 2 作为 X11 客户端在这里跑
   └─ wlr-screencopy ─wf-recorder(dmabuf)→ h264_vaapi ──> video.mp4   [进程 1]
PulseAudio null-sink "virt"
   └─ -f pulse -i virt.monitor ──AAC 48k stereo──> audio.m4a          [进程 2]
                                                        └─ -c copy -shortest ──> out.mp4
```

**三条铁律（违反即掉帧/无声/黑屏）：**

1. **严禁把视频采集与 `-f pulse` 放进同一个 ffmpeg 进程。** 实测 x11grab+pulse 同进程
   20 s 只出 85 帧（4.4 fps，drop≈180），加 `-thread_queue_size` / `-fps_mode cfr` /
   调换输入顺序都无效。必须视频、音频两个进程并行采集，再 `-c copy` 复用
   （无重编码、无音画漂移）。`wf-recorder` 本身就是独立的视频进程，音频用另一个 ffmpeg。
2. **音频输入必须是 `virt.monitor`，不是 `virt`。** 用 sink 名录不到声音。
3. **Dota 2 不能跑在 Xvfb(`:99`) 上。** 必须 `RENDERER_BACKEND=wayland` +
   `DISPLAY=:0`（Xwayland）。Xvfb 只留给 `vkcube` 这类纯 X11 用例（阶段 A）。

`record.sh` 已固化这些约束，命令行即契约：

```bash
# Dota 2（默认 wayland）
record.sh -o /data/outputs/out.mp4 -d 10 -s 1920x1080 -r 60 -b 12M --backend wayland
# 阶段 A 的 vkcube（Xvfb）
record.sh -o /data/outputs/out.mp4 -d 8 -s 1920x1080 -r 60 -b 12M --backend x11grab
```

### 4.3 客户端自带旧库的两个坑（已在 launch-dota2.sh 里修掉）

`game/bin/linuxsteamrt64/` 里带了一批旧版 `.so`，而 `libserver.so` 需要该目录在
`LD_LIBRARY_PATH` 上（它要 `libv8.so`）。副作用是顶掉系统库：

| 现象 | 根因 | 修法 |
| --- | --- | --- |
| 录出来完全没声（`Device Sampling Rate: 0`） | `libasound_module_conf_pulse.so` → 系统 `libsndfile` → dota 自带 `libmpg123` 没有 `mpg123_info2` 符号，ALSA 初始化失败，游戏回落到没有设备 | `LD_PRELOAD=/usr/lib/x86_64-linux-gnu/libmpg123.so.0` |
| `libpanorama_text_pango.so` 加载失败（UI 文字糊/缺字） | 系统 `libharfbuzz` 需要 `FT_Get_Color_Glyph_Layer`，dota 自带 freetype 太老 | `LD_PRELOAD=/usr/lib/x86_64-linux-gnu/libfreetype.so.6` |

## 5. 已交付脚本

| 脚本 | 作用 |
| --- | --- |
| `entrypoint.sh` | 按 `RENDERER_BACKEND` 拉起 Xvfb 或 sway+Xwayland，再拉起 PulseAudio，然后 `exec` 目标命令（`tini` 为 PID 1） |
| `xenv.sh` | `renderer_start_x` / `renderer_start_wayland` / `renderer_start_audio`，幂等；被下面所有脚本 source |
| `record.sh` | 双进程采集 + `-c copy` 复用；`--backend wayland` 用 wf-recorder，`--backend x11grab` 用 ffmpeg |
| `verify-stage-a.sh` | 阶段 A 验收：Vulkan/VAAPI/vkcube/双进程录制 + ffprobe/截帧/响度断言（VAAPI 接受任意暴露 `VAProfileH264.*EncSlice` 的驱动） |
| `fetch-dota2.sh` | `steamcmd` 拉 AppID 570（+ Linux runtime 1628350）到 `/data/dota2`，并校验客户端完整性 |
| `launch-dota2.sh` | sway+Xwayland 上 `-vulkan -vconsole -insecure -condebug +playdemo <dem>` 离线回放，VConsole2 监听 `29000` |
| `play-demo.sh` | 用 xdotool 关掉 `SELECT A BROADCASTER`、点 `JUMP TO GAME`，可选 `--seek`/`--highlight`；靠 console.log 的 `PregameHud` / `Demo Skipping` 标记判断阶段 |
| `verify-stage-b.sh` | 阶段 B 验收：客户端完整性 → 启动 → VConsole TCP 29000 → 进入对局 → 10 s 录制 → 截帧/响度/残留进程断言 |

## 6. 阶段 A 验收记录（参考实机）

```bash
docker run --rm --device /dev/dri:/dev/dri --group-add 44 --group-add 109 \
  -v "$PWD/data/outputs:/data/outputs" \
  dotamoment/renderer:0.1 verify-stage-a.sh
```

参考输出（`RENDERER_BACKEND=x11` 默认；断言文案以当前脚本为准）：

```text
PASS  Vulkan runs on a GPU device (RADV / AMD Radeon Graphics (RADV PHOENIX))
PASS  VAAPI exposes H.264 EncSlice (hardware encode)
PASS  vkcube is running on :99 (1920x1080)
PASS  video is H.264 1920x1080 @ 60fps
PASS  audio is AAC 48000 Hz stereo
PASS  video/audio durations agree within 0.2 s
PASS  no significant frame loss (480 >= 95% of 480)
PASS  captured frame is not black (YAVG 55.7579 > 8)
PASS  captured audio is not silent (RMS -21.089252 dB > -60)
STAGE A RESULT: PASS
```

产物：`data/outputs/stageA_av.mp4`（8 s，480 帧零丢帧）、`stageA_frame.png`（vkcube 立方体）。

**已知非阻断噪声：** `amdgpu: os_same_file_description couldn't determine…` 是 Mesa
在同一 DRM fd 被多次打开时的提示，不影响编码。

## 7. 阶段 B 验收记录（参考实机）

### 7.1 客户端与回放文件

- 客户端：`data/dota2`，`steamapps/appmanifest_570.acf`
  记录 `SizeOnDisk=81523511228`（约 88 GiB 落盘），`gameinfo.gi` + 712 个
  `pak01_*.vpk` 齐全。
- 回放：从公开站点取（OpenDota 索引 → Valve 公开回放 CDN）：
  `https://api.opendota.com/api/matches/9117197032` → `replay_url`
  `http://replay378.valve.net/570/9117197032_897466614.dem.bz2`（154 MB，
  实为 zstd 流）→ `zstd -d` 得 262 MB 的 `.dem`。
  落在 `data/replays/9117197032.dem`（TI 级职业对局，59 分钟）。

### 7.2 验收命令

```bash
docker run --rm --network host \
  --device /dev/dri:/dev/dri --group-add 44 --group-add 109 \
  -e RENDERER_BACKEND=wayland \
  -v "$PWD/data/dota2:/data/dota2" \
  -v "$PWD/data/replays:/data/replays" \
  -v "$PWD/data/outputs:/data/outputs" \
  dotamoment/renderer:0.1 verify-stage-b.sh -m /data/replays/9117197032.dem
```

### 7.3 参考输出

```text
PASS  client file present: game/dota/gameinfo.gi
PASS  client file present: game/dota/pak01_dir.vpk
PASS  client file present: game/bin/linuxsteamrt64/dota2
PASS  pak set complete (712 pak01_NNN.vpk parts)
PASS  sway headless up (wayland-1, output HEADLESS-1 1920x1080)
PASS  PulseAudio null-sink up (unix:/tmp/pulse-native, virt.monitor)
PASS  Dota 2 running (pid 95)
PASS  VConsole2 TCP 127.0.0.1:29000 is reachable
PASS  replay reached in-game footage
PASS  video is H.264 1920x1080 @ 60fps
PASS  audio track present: AAC 48000 Hz stereo
PASS  no significant frame loss (592 >= 95% of 600)
PASS  captured frame is not black (YAVG 82.3066 > 20)
PASS  captured audio is not silent (RMS -25.805634 dB > -60)
PASS  no leftover processes
STAGE B RESULT: PASS
```

`ffprobe` 明细（`stageB_replay.mp4`）：

```text
codec_name=h264  profile=High  1920x1080  avg_frame_rate=60/1  nb_frames=592
codec_name=aac   profile=LC    sample_rate=48000  channels=2  nb_frames=463
duration=9.866667  size=14.7 MB   audio RMS=-25.81 dB
```

截帧 `stageB_frame.png` 经视觉复核为 Directed Camera 的 Dota 2 回放画面（英雄特写 +
观战控制条，非黑屏、非报错弹窗）。

另交付一条 30 s 成品片段（同一通路，`--seek 0.35` 跳到 24:53，完整 HUD+小地图）：
`data/outputs/p0_demo_30s.mp4`（1792 帧 / 29.867 s / 1080p60 / AAC 48k / RMS -22.0 dB），
审核用小体积版 `p0_demo_30s_review.mp4`（16 MB，CRF25）。

### 7.4 回放 UI 的坐标契约

`play-demo.sh` 用 XTEST 点击固定的观战 UI（1920x1080，可用 env 覆盖）：

| 元素 | 坐标 |
| --- | --- |
| `SELECT A BROADCASTER` → `No Broadcaster` | `(965, 465)` |
| `JUMP TO GAME` | `(1788, 178)` |
| `NEXT HIGHLIGHT` | `(1783, 166)` |
| 进度条 | x `1668`–`1899`，y `212` |

判定阶段不靠 OCR：`-condebug` 的 `game/dota/console.log` 里 `PregameHud`
表示选人界面已出，`Demo Skipping` 表示已经跳进对局。

> VConsole2（`127.0.0.1:29000`）的封包格式已通过实测反向确认：
> `CMND` + `00 d4 00 00` + 大端 2 字节总帧长 + 2 字节保留 + `命令\0`。
> 用这个头封装后 `demo_pause` / `demo_resume` / `demo_gototick` / `demo_timescale`
> 全部生效，`dota_spectator_mode` / `dota_spectator_hero_index` 也能把镜头锁到目标英雄。
> 之前「命令对 Panorama 观战 UI 不生效」的结论是**错误封装**导致的误判，详见
> `docs/renderer-worker.md` §2。客户端命令（`spec_mode` / `spec_player` / `spec_goto`）
> 仍然无效——VConsole 是服务端控制台。回放定位优先用 `demo_gototick`，
> XTEST 点击只是兜底（关广播员弹窗）。

## 8. 与 render worker 的接口约定

- 容器跑法：`docker run -e RENDERER_BACKEND=wayland ... dotamoment/renderer:0.1 python3 /opt/renderer/worker.py`；
  `DISPLAY`（`:0`，Xwayland）/`WAYLAND_DISPLAY`/`PULSE_SERVER`/`XDG_RUNTIME_DIR` 已由
  `entrypoint.sh` 准备好。**注意**：`xenv.sh` 的 wayland 分支已改为强制 `DISPLAY=:0`
  （镜像自带 `DISPLAY=:99`，沿用 `:99` 会让 SDL3 退回原生 Wayland 表面，xdotool 点不到）。
- 录制请调用 `record.sh --backend wayland`（不要自己拼单进程 ffmpeg，见 §4）。
- 回放启动/进对局请调用 `launch-dota2.sh` + `play-demo.sh`（客户端旧库的
  `LD_PRELOAD`、广播员弹窗、JUMP TO GAME 都已封装）。`worker.py` 的实际实现是：`launch-dota2.sh`
  起回放，之后用 VConsole2 `demo_gototick` 定段、`dota_spectator_*` 锁镜头，
  XTEST 只在需要关广播员弹窗时用（见 `docs/renderer-worker.md`）。
- 事件角标用 `drawtext`，中文族用
  `fontfile=/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc`（已实测中文不糊、不乱码）。
- VConsole2：`127.0.0.1:29000`，容器需 `--network host` 才能和宿主同端口空间。
