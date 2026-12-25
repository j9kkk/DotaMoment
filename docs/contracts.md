# 跨层数据契约规范（M1 冻结）

本文档冻结 DotaMoment 分层架构的 4 份核心跨层数据契约，对应 JSON Schema（Draft 2020-12）位于 `docs/schemas/`：

| # | 契约 | 生产方 → 消费方 | Schema 文件 | 版本标识 |
| --- | --- | --- | --- | --- |
| C1 | `Highlights v2` | Analyzer → Control Plane (`analyses`) → Worker / Web / MiniProgram | [highlights.v2.schema.json](schemas/highlights.v2.schema.json) | `schema_version: 2` |
| C2 | `master.json v2` | Render Worker (Recorder) → `MasterTapeService` | [master.v2.schema.json](schemas/master.v2.schema.json) | `schema_version: 2` |
| C3 | `TemplateSpec (resolved) v2` | Control Plane (`internal/templatespec`) → Render Worker | [template_spec.v2.schema.json](schemas/template_spec.v2.schema.json) | `spec_version: 2` |
| C4 | `Claim Payload v2` | Control Plane (`/api/worker/claim`) → Render Worker | [claim_payload.v2.schema.json](schemas/claim_payload.v2.schema.json) | `protocol_version: 2` |

---

## 1. 设计原则与字段清理清单

1. **单一真相源（SSOT）**：跨层载荷只传**规范标识**（`hero_slug`、`type`、`variant`、`tags`），展示译名（中文英雄名、中文场景标题、场景色板、高冲击判定）由消费端从编译期/运行时 `Catalog` 解析（`ExportPayload` 完整包含 `heroes`、`hero_aliases`、`abilities`、`scenes`、`scene_label_aliases`、`variants`、`tags`、`key_event_types`、`game_modes`、`lobby_types`）。
2. **自定义片段标签统一**：`custom` 场景规范英文标签统一为 `"CUSTOM CLIP"`，中文标题统一为 `"自定义高光"`（`"CUSTOM"` 与 `"CUSTOM CLIP"` 均解析为 `"自定义高光"`，消除旧版 Go 与 Python `高光时刻`/`自定义高光` 不一致）。
3. **显式保留与新增的关键运行字段**：
   - `Highlights v2` 保留 `player_slot`（Valve 0..4 天辉 / 128..132 夜魇，录制器计算 `spectator_index` 必需）与 `tick_rate`（回放仿真帧率，通常 30）；`CameraPlan`/`CameraCue` 完整支持 `hero_chase`/`player_view`/`directed`/`free` 四种模式及 `subject_slot`（沿用 Valve `player_slot` 编号 `0..4`/`128..132`，兼容 `5..9`）/`shoulder_view`，且 `master.v2` 直接 `$ref` 复用 `highlights.v2` 的 `CameraPlan` 定义杜绝漂移。
   - `Highlights v2` 新增 `analyzer_version`（代码版本 + `Catalog.ShortHash()`）、`game_start_tick`、`game_mode`、`lobby_type`、`role_profile`（`{early, late, arc, confidence}`）；`Clip` 新增可选单值 `variant`（英雄招牌变体）。
   - `Highlights v2` 的 `kda` 改为显式结构 `{kills, deaths, assists}` 或 `null`：当非 `null` 时，三个字段始终完整输出（严禁 `omitempty` 省略），从而严格区分 `deaths: 0`（零死亡局）与 `kda: null`（无统计数据）。
   - `Claim Payload v2` 保留 `replay_local_path`（共享卷）与 `replay_download_url`（远端 GPU 节点 HTTP 下载），并在 `master.action == "record"` 时强制至少提供一个非空回放来源；`render_options` 完整保留 `quality`、`bgm`、`watermark`（bool 或 null 表示跟随模板）、可选 `show_callout`（bool 或 null）与 `custom_tag`。
   - `master.json v2` 的 `capture_stats` 沿用生产字段名 `total_frames`、`dup_frames`、`dup_ratio`、`eff_fps`、`max_dup_run`。
4. **显式移除的冗余/歧义字段**（相比旧版）：
   - `Highlights` 移除 `hero_cn`、`replay_url`；`Clip` 移除 `label_cn`、`impact`（高冲击判定统一由 `Catalog.scenes[].high_impact` 提供）。
   - `TemplateSpec` 移除冗余派生字段 `aspect`（由 `canvas.width / canvas.height` 推导）与 `is_montage`（唯一由 `editing.mode == "montage"` 决定）；`editing.mode` 仅限 `none`（`StandardSegmenter`）或 `montage`（`MontageSegmenter`），具体混剪节奏预设由 `editing.preset`（`none`/`cinema_montage`/`combat_fast`/`pro_cast`）表达。
   - 母带签名 `signature` **仅在 Go 端计算一次**，输入为规范化 JSON `{recorder_profile, clips[{start_tick, end_tick, camera}]}`，**不包含**按位置递增的 `clip.id`，避免局部增删片段导致整盘签名雪崩。

---

## 2. 版本握手与能力协商（Worker ↔ Control Plane）

Worker 在调用 `POST /api/worker/claim` 时必须上报自身协议与能力声明：

```json
{
  "worker_id": "gpu-node-01",
  "node_id": "vol-sh-01",
  "protocol_version": 2,
  "capabilities": ["record", "compose"],
  "features": [
    "segmenter.standard",
    "segmenter.montage",
    "overlay.precompose",
    "effect.lut3d",
    "event.kill_counter",
    "event.crosshair",
    "event.distance_callout",
    "event.chapter_card",
    "audio.sfx"
  ]
}
```

控制面调度强约束：
1. `protocol_version` 必须为 `2`；版本不匹配时拒绝派单（HTTP `426 Upgrade Required`）。
2. 目标模板 `template_snapshot.required_features` 必须是 Worker `features` 的子集，否则跳过该任务，严禁旧 Worker 静默降级产出错误成片。
3. 母带复用决策由控制面 `MasterTapeService.Resolve` 一次性裁决并通过 `master` 字段下发：
   - `action = "reuse_local"`：仅当 `master_tapes.storage_backend == "local"` 且 `master_tapes.node_id == worker.node_id` 时派发，必须携带非空 `node_id` 与 `local_dir`。
   - `action = "reuse_s3"`：任何具备 `compose` 能力的 Worker 均可拉取并复用，必须携带非空 `remote_key` 与 `remote_url`。
   - `action = "record"`：仅派发给具备 `record` 能力的 GPU Worker，必须携带非空 `replay_local_path` 或 `replay_download_url`；若任务创建时报价已按复用计费（`reuse_quoted = true`），按决策 **D-06** 由平台承担差价，记录 `master_outcome = "quoted_reuse_missed"` 并照常录制。

---

## 3. 远端素材内容寻址拉取（D-03）

`TemplateSpec.assets[]` 列出该模板合成所需的全部外部资产（BGM、`.beats.json`、LUT、SFX、字体、静态装饰层、当前对局英雄头像等），每条含 `{rel_path, sha256, size_bytes, kind}`。

- Worker 本地缓存以 `sha256` 为键；缺失时请求 `GET /api/worker/assets/sha256/{sha256}`（需携带 Worker Bearer Token）。
- 服务端仅放行已注册资产白名单中的 `sha256`，杜绝路径穿越与同路径内容漂移。
- Worker 下载到临时文件，校验字节数上限与 `sha256` 一致后原子 `rename` 到缓存路径，再映射至 `rel_path`。

---

## 4. `Highlights` 时间序与 `sequencing` 边界

- `Highlights.clips[]` **始终按 `start_tick` 严格升序排列**。
- 模板的片段重排策略（如 `sequencing: climax_first` 或 `hook_preview`）仅在 Worker Compositor 合成阶段执行，**绝不修改** `Highlights.clips[]` 顺序，也绝不进入母带 `signature` 计算。
