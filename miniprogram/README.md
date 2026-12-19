# DotaMoment 原生微信小程序（TypeScript + WXML + WXSS）

DotaMoment Phase 3 (`v0.3 GA`) 原生微信小程序客户端，复用控制面 REST API、Bearer Token 会话、服务端积分/月卡权益引擎、JSAPI/沙箱双通道支付、微信订阅消息推送与转化漏斗埋点。

## 目录结构

```text
miniprogram/
├── project.config.json          # 微信开发者工具工程配置（启用原生 TypeScript 编译插件）
├── package.json                 # TS 静态检查与 Vitest 单测脚本
├── tsconfig.json                # 严格 TS 编译检查配置
├── vitest.config.ts             # Node 环境纯 TS 服务层测试配置
├── miniprogram/
│   ├── app.{ts,json,wxss}       # 全局生命周期（解析 ?ref=、初始化静默登录与埋点）与暗黑电竞样式
│   ├── sitemap.json             # 小程序索引配置
│   ├── types/
│   │   ├── wx.d.ts              # 微信小程序全局 API 类型声明
│   │   └── api.ts               # 与 Go 后端 & Web 前端 100% 对齐的冻结接口契约
│   ├── services/
│   │   ├── config.ts            # 默认 API BaseURL、订阅模板 ID 与存储键常量
│   │   ├── wx_adapter.ts        # 可注入/可 Mock 的 wx API 统一适配层
│   │   ├── request.ts           # Bearer Token 注入、X-DM-Source: miniprogram、ApiError、401 清理
│   │   ├── auth.ts              # ensureLogin（wx.login + pendingRef）、devLogin 沙箱回退、Steam32/邀请码绑定
│   │   ├── api.ts               # 模板/战绩/估算/建单/订阅/成片库/计费/订单全量 REST 封装
│   │   ├── media.ts             # 相对/CDN 媒体 URL 安全解析与相册保存权限恢复闭环
│   │   ├── payment.ts           # wechat_v3 JSAPI 支付 + ?sync=1 轮询 / sandbox 模拟支付
│   │   ├── analytics.ts         # 转化漏斗埋点队列（POST /api/analytics/events，静默容错）
│   │   └── format.ts            # 英雄名/KDA/时间/高杀高亮判定/Steam64 转换/分转元
│   └── pages/
│       ├── studio/              # Tab 1：高光工作台（查战绩 → 选模板 → 预估 → 提交 + 订阅通知）
│       ├── jobs/                # Tab 2：我的成片库（实时进度轮询、保存相册、订阅提醒、删除）
│       ├── billing/             # Tab 3：会员与积分中心（JSAPI/沙箱购买、邀请返点、账本与订单）
│       ├── share/               # 群卡片直达播放页（9:16/16:9 原生播放、相册保存、转发开黑群、?ref= 裂变）
│       └── guide/               # Dota 2 公开比赛数据 3 步开启引导页
└── tests/                       # 7 个纯 TS 服务层 Vitest 测试套件
```

---

## 1. 微信开发者工具导入与联调

1. 打开 **微信开发者工具** → 选择「导入项目」；
2. 项目目录选择本仓库的 `miniprogram/` 目录（根目录包含 `project.config.json` 与 `miniprogramRoot: "miniprogram/"`）；
3. 填入你的真实小程序 **AppID**（或本地联调时暂用测试号；正式提审前请替换 `project.config.json` 中的 `appid`）；
4. 确认工具详情 → 本地设置中已开启：
   - **将 JS 编译成 ES5 / 增强编译**
   - **TypeScript 插件**（已通过 `useCompilerPlugins: ["typescript"]` 自动配置）
5. 配置后端 API 地址：
   - 生产发布：修改 `miniprogram/services/config.ts` 中的 `DEFAULT_API_BASE_URL` 为你的 HTTPS 域名（如 `https://api.dotamoment.com`）；
   - 本地开发联调：在开发者工具「详情 → 本地设置」勾选「不校验合法域名」，并在 Console 执行：
     ```js
     wx.setStorageSync('dm_api_base_url', 'http://127.0.0.1:8080')
     ```
     后重新编译，即可直接对接本地 Go 控制面（支持 `AUTH_DEV_LOGIN=1` 一键沙箱测试登录与 `PAYMENT_PROVIDER=sandbox` 模拟支付）。

---

## 2. 微信小程序后台配置清单（上线必备）

登录 [微信公众平台](https://mp.weixin.qq.com/) → **开发管理 → 开发设置 → 服务器域名**：

| 域名类别 | 需配置的域名 | 用途说明 |
| --- | --- | --- |
| **`request` 合法域名** | `https://<你的控制面域名>` | 登录、战绩查询、建单、订阅登记、支付下单、埋点上报 |
| **`downloadFile` 合法域名** | `https://<你的控制面域名>` 及 `https://<对象存储 CDN 域名>`（若启用 S3/R2/OSS 静态 CDN） | `wx.downloadFile` 下载高光视频至本地并保存到手机相册 |

### 订阅消息模板配置

1. 在微信公众平台 → **功能 → 订阅消息** 申请一次性订阅模板（例如「视频生成完成通知」），字段对应后端 `internal/notify/dispatcher.go`：
   - `thing1`：任务/英雄名称（≤ 20 字符）
   - `phrase2`：状态（≤ 5 汉字，如 `已生成` / `生成失败`）
   - `thing3`：战绩摘要或提示（≤ 20 字符）
   - `time4`：完成时间（`YYYY-MM-DD HH:mm`）
2. 将审核通过的模板 ID 写入服务端 `.env`：
   ```dotenv
   WECHAT_MP_APP_ID=wx...
   WECHAT_MP_APP_SECRET=...
   WECHAT_NOTIFY_PROVIDER=wechat
   WECHAT_SUBSCRIBE_TEMPLATE_ID=<你的模板 ID>
   WECHAT_SUBSCRIBE_MP_STATE=formal
   ```
3. 小程序启动时会自动从 `GET /api/auth/me` 的 `features.subscribe_template_id` 读取服务端下发的模板 ID，无需硬编码发版；同时可在 `miniprogram/services/config.ts` 中更新默认回退值 `DEFAULT_SUBSCRIBE_TEMPLATE_ID`。

---

## 3. 提审合规与权限核查清单

- **用户隐私保护指引（`mp.weixin.qq.com` 后台配置）**：
  - 声明使用「相册（仅写入）权限」（`scope.writePhotosAlbum`）用于用户主动点击保存高光视频至系统相册；
  - 声明使用「剪切板」用于复制专属邀请码；
  - 已实现相册权限拒绝后的 `wx.showModal` → `wx.openSetting` 自动重试恢复闭环，避免拒绝后无法再次保存。
- **内容安全审核**：
  - 自定义角标（`custom_tag`）提交至 `POST /api/jobs` 前会经过后端本地敏感词过滤 + 可选微信 `wxa/msg_sec_check` v2 双层审核；拦截时返回 `400 CONTENT_UNSAFE`，小程序已做清晰弹窗引导修改。
- **虚拟支付 / 微信支付合规**：
  - 小程序内通过 `channel: "jsapi"` 调用微信支付 V3 (`wx.requestPayment`) 并轮询 `GET /api/billing/orders/{order_no}?sync=1` 确认到账；
  - 请根据微信最新类目规范确认 iOS/Android 端支付展示策略，提审期间确保后端已关闭 `AUTH_DEV_LOGIN=0` 且切换为正式 `PAYMENT_PROVIDER=wechat_v3`。

---

## 4. 本地工程校验与单元测试

在 `miniprogram/` 目录下运行：

```bash
npm install
npm run typecheck   # tsc --noEmit（要求 0 错误）
npm test            # vitest run（运行全部 7 个服务层测试套件）
```
