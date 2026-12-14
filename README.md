# 千影 v2 · 迁移工程

从原 `qianfilm-0.32.7`（零框架 Node + SQLite）迁移到 **Vue 3 + TypeScript + Pinia** 前端与 **Gin + GORM + MySQL + Redis** 后端。

> 与原项目的关系：**业务逻辑复刻，技术栈重写**。所有 JSON 字段名、错误提示文案、revision 乐观锁语义、scrypt 密码参数均保持不变，因此旧数据可直接导入。

## 目录

```
qianfilm-v2/
├── server/                 Go 后端
│   ├── cmd/api/            入口
│   ├── internal/
│   │   ├── apperr/         统一错误与参数校验（对应原 store.mjs 的 text/integer/choice）
│   │   ├── auth/           会话、scrypt 密码、CSRF
│   │   ├── config/         环境变量
│   │   ├── db/             MySQL / Redis 连接
│   │   ├── domain/         项目 JSON 领域模型（字段名与原项目逐一对齐）
│   │   ├── handler/        HTTP 处理
│   │   ├── middleware/     认证 / CSRF
│   │   ├── model/          GORM 表模型
│   │   ├── queue/          队列接口 + Redis / 内存两种实现
│   │   ├── repo/           数据访问（行锁 + 乐观锁）
│   │   └── router/         路由装配
│   └── scripts/            自检脚本
├── tools/schema/           MySQL 建表工具（46 张表）
└── web/                    Vue 3 前端
    └── src/
        ├── api/            axios 封装（CSRF 注入、错误归一）
        ├── layouts/        外壳布局
        ├── router/         路由与登录守卫
        ├── stores/         Pinia：auth / project
        ├── styles/         设计变量与基础组件类
        ├── types/          与 Go domain 包一一对应的 TS 类型
        └── views/          页面
```

## 本地启动

### 1. 依赖

- Go 1.23+
- MySQL 8.0+
- Node 20+
- Redis 5.0+（本地可选。留空 `REDIS_ADDR` 使用 MySQL 调度）

### 2. 建库建表

库表由 GORM 自动迁移（`server/internal/db` 里 `AutoMigrate`），带 `-seed` 的建表工具在原始工程的
`tools/schema/`，**未包含在本仓库**（该目录另有用途，故整体排除）。首次启动后端会自动建表并写入管理员种子账号。

### 3. 起后端

```bash
cd server
export APP_ENV=local
export PORT=8080
export MYSQL_DSN="root:123456@tcp(127.0.0.1:3306)/qianfilm"
export JWT_SECRET="local-dev-secret"
go run ./cmd/api
```

或直接双击 `server/scripts/dev.bat`，它会同时拉起前后端。

### 4. 起前端

```bash
cd web
npm install
npm run dev
```

浏览器打开 <http://127.0.0.1:5199>。Vite 会把 `/api` 代理到 `127.0.0.1:8080`。

## 自检

后端自检脚本会自己启动与关闭服务，可直接运行：

```bash
cd server
bash scripts/smoke_local.sh      # 健康检查、认证、CSRF、CRUD、乐观锁、历史、归档
bash scripts/ownership_test.sh   # 跨用户越权隔离
bash scripts/e2e_local.sh        # 前后端联调（走 Vite 代理验证 Cookie/CSRF）
```

> 脚本内会先 `go build`，避免测到旧二进制。

## Bonnie 登录与共享积分

在千影后端设置 `BONNIE_DIRECT_CLIENT_ID` 和 `BONNIE_DIRECT_CLIENT_SECRET_FILE`。Bonnie 应用须已开通短信和直连登录。登录页默认走 Bonnie 手机号验证码；新手机号会由 Bonnie 开通账号，千影再创建关联账号。已有千影账号可在同一页面切到「账号密码」登录；如果尚未关联 Bonnie，会弹出关联弹窗，验证该账号绑定的手机号后把 Bonnie 用户 ID 自动关联到原账号，原账号的项目、任务、订单和密码保持不变。网页 / 小程序登录同一个 Bonnie 账号后，都会进入该账号原来的千影项目。

用 `BONNIE_WALLET_CLIENT_ID` 与 `BONNIE_WALLET_CLIENT_SECRET_FILE` 配置钱包应用凭据。在 Bonnie 中开启 `wallet:read`、`wallet:spend` 和 `wallet:debit-refund`，并允许接入的用户读写。关联 Bonnie 后，画布、整剧、逐集和素材库的付费生成统一使用 Bonnie 余额。千影运营后台保留历史本地积分只读记录，历史余额迁移需按原订单和积分流水对账。

新用户注册赠分由 Bonnie 发放，计入 Bonnie 钱包。千影不再新增注册赠分，历史赠分保留在原账本。

`bonnie_point_outbox` 继续处理历史本地扣费的同步和原单退分。新任务在收到 Bonnie 扣款凭证后开始执行，按成功交付的项目结算。文本模型返回用量时按用量结算，结算金额以确认的报价为上限。差额按原扣款引用退回 Bonnie 钱包，退款异常进入待核对记录。

已关联 Bonnie 的账号可在千影网页付款购买积分。Bonnie 应用需在共享钱包中开启「产品自有收款」或「两种方式」，登记 `BONNIE_RECHARGE_COLLECTOR` 对应的收款主体（默认 `qianfilm`）、微信/支付宝商户及套餐。所有 Bonnie 充值（包括固定套餐）统一使用 v2 的 `quote → bind → credit`：下单取报价，打开收银台前绑定订单并保存 `paymentExpiresAt`，支付成功后按报价快照提交 `quoteId`、本金/赠送积分、渠道交易号和实际支付时间。固定套餐使用千影商品 ID（例如 `reference_monthly_1`）匹配 Bonnie 的套餐键，不拼接千影内部版本号；商品版本只在新增商品时生成，编辑现有商品不会改变版本。固定套餐要求本金积分为 0、赠送积分等于千影商品积分，实付金额必须与报价一致（例如 `reference_monthly_1` 配置为 49.00 元时到账 4900）。按量购买提交 `mode=usage` 的 v2 报价，需要在 Bonnie「共享积分充值管理 → 按量规则」启用。旧版 `package-check` 通道已移除；升级前创建且尚未打开收银台的旧协议订单不能再支付，关闭后重新下单即可。已付款的旧订单仍可查单，入账和退款以 Bonnie 原单结果为准。入账、原路退款分别需要 `wallet:external-credit` 和 `wallet:external-refund`。支付确认和待入账消息同事务提交，Bonnie 确认后订单显示到账。原路退款先锁定 Bonnie 原单积分，再提交支付渠道，渠道确认后结算或释放。异常消息在 `/qianapi/billing/admin/bonnie-points` 查询和重放。旧的纯本地订单沿用原账本。

历史冻结凭证继续按原流程结算或释放。用户可在「积分与订单」查看 Bonnie 余额、流水和待核对的任务。配置项见 [server/.env.example](server/.env.example)。

## Bonnie 一键短剧 MCP

千影通过 Bonnie 直连 MCP 提供一键短剧。

```text
https://<千影域名>/qianapi/integrations/bonnie/v1/mcp
```

Bonnie 桌面用 5 分钟 Ed25519 JWT 直连；千影本地验签后按 `sub` 查找已关联账号。后端配置 `BONNIE_MCP_PUBLIC_KEY_FILE`（或 `BONNIE_MCP_PUBLIC_KEY`）、`BONNIE_MCP_APP_ID` 和 `BONNIE_MCP_PRODUCT=qianfilm`。工具包括报价、创建运行、查询状态、读取事件、取消/重试/二次报价确认、读取产物和上传参考媒体。报价与运行复用原有短剧 service 和 Bonnie 共享积分计费。

接入步骤、工具 schema、Skill 和联调探针见 [Bonnie 一键短剧 MCP 接入说明](docs/Bonnie一键短剧MCP接入说明-20261207.md)。

## 关键设计决策

### 用 MySQL 承载 JSON 文档

原项目每条记录是 `id + data(JSON) + version`。迁移保留了这一形态：`projects.data` 为 `LONGTEXT`，同时把 `title`、`archived`、`owner_id` 提取成独立列并建索引，让列表和搜索走索引而不是全表反序列化。

### 行锁替代 `BEGIN IMMEDIATE`

SQLite 的写事务天然串行，MySQL 不是。所有写路径改为 `SELECT ... FOR UPDATE` 加锁读取，再在同事务内更新，避免并发编辑互相覆盖。

### 乐观锁语义保持一致

客户端 PATCH 需带 `revision`，不匹配返回 **409「项目已更新，请刷新后再编辑」**，与原项目逐字一致。前端 `project` store 会把 409 映射为 `conflict` 状态。

### 密码哈希必须兼容

原项目用 Node 默认参数 `crypto.scrypt(password, salt, 64)`，即 **N=16384, r=8, p=1, keyLen=64**。Go 侧用 `scrypt.Key(..., 16384, 8, 1, 64)`，老用户迁移后可原密码登录，无需重置。

### CSRF token 要能从会话补回

token 只存内存，刷新页面即丢失。`GET /api/auth/session` 会连同 `csrf` 一起返回，前端启动时补回。这一点容易漏，漏了表现为「刷新后所有保存都 403」。

### 属主隔离

`projects` 有 `owner_id`。所有读写入口都走 `GetOwned` / `UpdateOwned`，越权与不存在统一返回 404，避免通过状态码探测项目是否存在。

### 队列可切换

后端通过 `REDIS_ADDR`、`REDIS_PASSWORD` 和 `REDIS_DB` 连接 Redis。连接成功后，Redis 保存会话和用户资料缓存、登录和短信限流、生成提交频率、短期用量汇总、待领取任务 ID 和实时进度，并通过 Pub/Sub 转发 SSE 通知。`GENERATION_SUBMITS_PER_MINUTE` 默认每账号 30 次，设为 `0` 可关闭这项限制。

MySQL 持久化项目、会话、任务状态、服务商任务号和账务记录。Worker 从 Redis 取出任务 ID 后，由 MySQL 原子确认领取。启动和每 5 秒从 MySQL 补投待处理任务。单机仍由同一个后端进程执行生成任务，重启时已运行的任务按现有恢复流程处理。

画布多节点运行按依赖关系并发：互不依赖的文本、图片、视频节点同时开始，任意节点完成后立即写回并解锁下游；同一项目仍只允许一个画布任务，避免并发写坏项目。需要限流时可设 `CANVAS_PARALLELISM`，留空表示不限。

## 与原项目的差异

| 项 | 原项目 | 本工程 |
|---|---|---|
| 前端状态 | 无框架，`innerHTML` 全量重渲染 | Vue 3 响应式 + Pinia |
| 前端路由 | hash | History 模式 |
| 状态库 | — | **Pinia**（Vue 3 生态下 Vuex 已停止迭代） |
| 数据库 | SQLite 单文件 | MySQL 8.0 |
| 队列 | `setInterval(300ms)` 轮询 | Redis 调度、MySQL 确认与恢复 |
| 会话 Cookie | `tago_cloud_session` | `qianfilm_session` |
| 列表查询 | 全量下发后前端过滤 | `?view=summary` + SQL `LIKE` |

## 本仓库包含什么

**只有网页端（`web/`）与后端（`server/`）的源码。**

| 端 | 是否包含 | 说明 |
|---|---|---|
| 网页端 `web/` | ✅ | Vue 3 + TypeScript + Pinia，Vite 构建 |
| 后端 `server/` | ✅ | Go + Gin + GORM + MySQL |
| 微信小程序 `AITV/` | ❌ | uni-app x 工程，独立维护 |
| 运营后台 `art-design-pro/` | ❌ | 独立 Vue 工程，独立维护 |
| 测试 / 探针 / 验证产物 | ❌ | `_work/` `_verify/` `.shots/` 及各类 `*probe*` |

`.gitignore` 采用**白名单**（默认忽略全部，只放行 `web/` 与 `server/`）。
原因是工程根目录混着大量与代码无关的重物：调试截图 `.shots/` 5.5G、参考素材 `cankao/` 2.7G、
ASR 模型 `asr-models/` 464M。黑名单一定会漏。

## 视频 / 图片 → 三维场景

画布上把**参考图或参考视频**连到「3D 导演台」节点，节点上会出现「照视频搭场景」按钮，
一键把画面还原成可编辑的三维场景。链路：

```
视频/图片 → 后端 /ai/scene/from-video        ffmpeg 抽帧 + 多模态模型读画面
          → 结构化 scene spec（JSON）        人物(人/动物)、道具、地面、时间天气
          → 前端 buildScenePlan()            编译成世界工具调用序列
          → trumanMap 引擎                    worldBegin → worldRead → worldTool×N → worldApply
          → assets/<nodeId>/scene.json       真实落盘的可编辑场景
```

几个实现上必须注意的点（都在源码注释里）：

- **上游产物要按边去找**。画布从不写 `outputs.in`，上游在 `edge.source` 节点的
  `data.outputs[sourceHandle]` 里，见 `web/src/canvas3/upstream.ts`。
- **`useVueFlow()` 只能在 setup 顶层调用**。放进 `computed` getter 会拿到一个空 store，
  表现为明明有连线却读不到上游。
- **世界协议有强制顺序**。任何写操作前必须 `worldRead`，否则报
  「请先调用 worldRead，读取接受态、真实 ID 与当前能力」。`worldBegin` 只能成功调一次，
  它会 `clearPublicDraft()`，重复调用会丢掉刚建的草稿。
- **`createModel` 的 `height` 是几何底面**，`position.y` 是模型原点。只给 `position.y`
  会让物件额外抬高半个身高，看起来像悬空。
- **动物不能用胶囊人压扁**。引擎的 `person` 是头/身/腿三段人形，压扁当羊会变成畸形小人；
  动物走 `createModel` 用球体躯干 + 头 + 双耳 + 尾 + 四腿拼装。
- **`setWeather` 的 `timeOfDay` 默认是 `day`**。只传 `condition` 会把 21 点渲染成白天。

## 未完成

- **真实贴图复用**：引擎程序化部件目前只有 `color`，没有 `texture` / `uv` 字段，
  所以「拿节点里的贴图」这一步是**颜色采样近似**（视觉模型取画面里物体的实际观感色）。
  真贴图需要扩展 `modelGeometry.ts` 的 partSchema 与材质加载。
- 模型识别存在波动：偶发漏识别小动物，属于多模态模型的稳定性问题，不是归一化逻辑。
