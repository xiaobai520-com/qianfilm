# Bonnie 一键短剧 MCP 接入说明

千影一键短剧采用 Bonnie《08-MCP 与 Skill 接入及授权设计》中的直连 MCP。

```text
Bonnie 桌面
  → 用 Bonnie 会话向 IAM 申请 5 分钟 Ed25519 JWT
  → 直连千影 MCP 端点
  → 千影本地验签，按 JWT 的 sub 找到已关联的千影账号
  → 报价 / 创建运行 / 查询进度 / 读取产物
  → 付费任务照常使用 Bonnie 共享积分
```

Bonnie 桌面复用当前会话获取 MCP 凭证。

## 1. 产品侧配置

MCP 端点：

```text
https://<千影站点域名>/qianapi/integrations/bonnie/v1/mcp
```

Bonnie 能力清单里的产品 slug：

```text
qianfilm
```

千影后端环境变量：

```bash
# Bonnie 部署方提供的 Ed25519 验签公钥（对应环境，不是应用密钥）
# 生产建议用只读文件，避免多行 PEM 写进环境变量。
BONNIE_MCP_PUBLIC_KEY_FILE=/www/wwwroot/qianfilm/secrets/bonnie-mcp-public.pem
# 或直接写 PEM / base64 / hex：
# BONNIE_MCP_PUBLIC_KEY=

# 必须等于 Bonnie「应用接入」里的 AppID（client_id）。
# 留空时依次回退 BONNIE_WALLET_CLIENT_ID、BONNIE_DIRECT_CLIENT_ID。
BONNIE_MCP_APP_ID=

# 发布到 Bonnie 能力清单的产品 slug。
BONNIE_MCP_PRODUCT=qianfilm

# 浏览器带 Origin 时只接受这些来源；桌面 Host 通常不带 Origin。
BONNIE_MCP_ALLOWED_ORIGINS=https://bonnie.yuanjet.com
```

配置后重启 API。未配置公钥时，MCP 返回 `503 MCP_SIGNING_NOT_CONFIGURED`。公钥格式错误时，API 启动日志会记录 MCP 初始化失败的原因。

公钥解析支持：

- PKIX `PUBLIC KEY` PEM；
- `CERTIFICATE` PEM（取证书里的 Ed25519 公钥）；
- 32 字节 Ed25519 公钥的 base64 / hex 文本。

## 2. Bonnie 管理台发布

1. 在「应用接入」找到千影应用卡片，点「配置 MCP」。
2. 产品 slug 填 `qianfilm`，URL 填上面的 MCP 端点。
3. 绑定第一阶段登记的 `appId`。该应用需要已启用 Web 登录或已开启服务端钱包授权。
4. 按第 3 节手工录入并审核工具。联调时可使用 MCP 凭证请求 `tools/list` 核对工具定义。
5. 发布能力快照。桌面会通过 `GET /api/capabilities/release` 发现新地址。
6. 需要多步骤提示时，再发布第 5 节的 Skill。

## 3. 工具

所有工具都要求 JWT 验签通过且 `sub` 已关联千影账号。未关联或停用返回 `403`；
JWT 缺失、签名错误、过期、`aud`/`product` 不匹配返回 `401`。

### `drama_models`

列出当前 Bonnie 用户套餐内可用的文本、图片、视频、配音模型和默认模型。套餐外的模型不会返回。
把结果填进 `drama_quote.options.models`，即可按用户选择报价和执行。

返回示例：

```json
{
  "defaults": {"text": "fixture-text", "image": "fixture-image", "video": "fixture-video", "speech": "fixture-speech"},
  "text": ["fixture-text"],
  "image": ["fixture-image"],
  "video": ["fixture-video"],
  "speech": ["fixture-speech"],
  "speechVoices": ["fixture-voice"]
}
```

### `drama_quote`

为一次短剧生成报价。不扣积分、不创建项目。

输入要点：

| 字段 | 说明 |
| --- | --- |
| `contractVersion` | 固定 `2`。 |
| `clientRunId` | 调用方生成的运行 ID，同一 Bonnie 用户下唯一。 |
| `mode` | `whole`（整剧，千影估算集数）或 `episodic`（逐集，需 `episode.count`）。 |
| `source.type` | `prompt` 或 `script`；对应 `source.prompt` / `source.script`。 |
| `episode.count` | 逐集模式 1–120；整剧模式不要传。 |
| `episode.durationSeconds` | 单集 5–600 秒，默认 90。 |
| `style.ratio` | `16:9`、`9:16`、`1:1`，默认 `9:16`。 |
| `references[]` | 参考角色/场景/道具；`mediaRef` 用 `uploadId` 或公开 HTTPS `url`。 |
| `references[].audioRef` | 角色参考音频，仅 `kind=character`。 |
| `output` | `video` / `subtitle` / `project` / `fullSeriesVideo`；全部省略时默认保留视频、字幕和项目。 |

返回：

```json
{
  "quoteId": "quote-01",
  "quoteHash": "sha256:...",
  "expiresAt": "2026-12-07T13:00:00Z",
  "mode": "episodic",
  "plannedEpisodeCount": 6,
  "episodeCountSource": "user",
  "assetPlan": {
    "mode": "mixed",
    "provided": [{"refId": "hero-girl", "kind": "character", "name": "林晚", "action": "import_reference"}],
    "toGenerate": [{"kind": "scene", "name": "场景 1", "action": "estimate"}]
  },
  "planningCredits": 320,
  "productionCredits": 4800,
  "estimatedCredits": 5120,
  "breakdown": {"text": 320, "image": 1600, "video": 2800, "speech": 200, "buffer": 200},
  "wallet": {"availableCredits": 10000, "heldCredits": 0, "canStart": true},
  "requiresFinalApproval": true
}
```

`estimatedCredits` 是对外唯一的报价，也是创建运行前需要用户确认的金额。
`breakdown` 是给用户看的积分拆分：`text` 为大纲/资产/分镜等文本任务，`image` 为资产图和分镜图，
`video` 为分段视频，`speech` 为配音，`buffer` 为 10% 保守浮动；各项相加等于 `estimatedCredits`。
用户通过 `options.models` 选择模型时，报价会按所选模型重新计算。

规划阶段结束后千影会用真实资产、镜头和分段重新报价：

- 实际生产费用 ≤ `estimatedCredits`：自动继续；
- 实际生产费用 > `estimatedCredits`：进入 `awaiting_approval`，事件流出现 `quote.updated`，
  需要用户确认新的实际预估后调用 `drama_run_action` 的 `approve_quote`。

### `drama_create_run`

用已确认的报价创建运行。**会按千影正常任务计费冻结/结算 Bonnie 共享积分。**

```json
{
  "clientRunId": "bonnie-run-001",
  "quoteId": "quote-01",
  "quoteHash": "sha256:...",
  "approval": "confirmed"
}
```

- `approval` 必须是 `confirmed`，表示用户已确认报价和费用上限。
- 同一 `clientRunId` 幂等；重复调用返回同一个运行，`existing=true`。
- 返回 `{ "run": {...}, "existing": false }`。

### `drama_get_run`

输入 `runId`，返回 `{ "run": {...} }`。用于轮询状态、阶段、进度和错误。
终态为 `completed`、`failed`、`cancelled`。

### `drama_list_events`

输入 `runId`、可选 `afterSeq`、`limit`（默认 200，最大 500）。返回：

```json
{
  "runId": "run-01",
  "status": "running",
  "stage": "generating_video",
  "progress": 76,
  "events": [
    {
      "seq": 12,
      "type": "stage.progress",
      "stage": "generating_video",
      "episodeIndex": 3,
      "episodeCount": 6,
      "progress": 76,
      "message": "视频生成中",
      "createdAt": "2026-12-07T12:00:00Z"
    }
  ],
  "latestSeq": 12,
  "terminal": false
}
```

千影保存运行事件。客户端用 `afterSeq` 增量轮询，收到 `terminal=true` 后停止。

主要事件：

```text
run.created
stage.started
stage.progress
job.created
project.created
outline.ready
reference.imported
quote.final
quote.updated
asset.generation.completed
artifact.ready
run.failed
run.cancelled
run.completed
```

### `drama_run_action`

```json
{"runId":"run-01","action":"cancel"}
```

支持：

| action | 说明 |
| --- | --- |
| `cancel` | 取消运行，并取消该项目下排队/运行中的任务。 |
| `retry_stage` | 重试失败运行；`stage` 仅作为调用方提示，当前实现会从失败阶段继续。 |
| `retry_episode` | 重试失败集；`episodeIndex` 从 1 开始。 |
| `approve_quote` | 确认二次报价；必须带 `quote.updated` 事件里的 `quoteHash`。 |

返回 `{ "run": {...}, "accepted": true }`。`cancel` 返回 `accepted=false`。

### `drama_artifacts`

输入 `runId`，返回：

```json
{
  "runId": "run-01",
  "projectId": "project-01",
  "mode": "episodic",
  "episodeCount": 6,
  "episodes": [
    {
      "index": 1,
      "title": "第 1 集",
      "video": "https://qianfilm.example.com/media/episode-01.mp4",
      "subtitle": "https://qianfilm.example.com/media/episode-01.srt",
      "durationSeconds": 90
    }
  ],
  "fullSeriesVideo": "https://qianfilm.example.com/media/full-series.mp4",
  "project": {
    "id": "project-01",
    "url": "https://qianfilm.example.com/#/project/project-01"
  }
}
```

启用 OSS/CDN 时返回 CDN 地址；本地存储时返回千影站点下的 `/media/...` 绝对地址。
`/media` 需要千影登录态，用户在千影网页打开即可；Bonnie 若要直接内嵌播放，
应让千影配置 OSS/CDN，或由 Bonnie 侧通过用户浏览器打开项目链接。

### `drama_project`

读取一个项目的完整素材，用于用户要“这个项目的分镜图、分镜视频、资产图和剧本”。

输入：

```json
{"projectId": "project-01"}
```

也可以传 `runId` 定位项目；两者二选一：

```json
{"runId": "run-01"}
```

可选 `episodeIndex`（从 1 开始）只返回指定集：

```json
{"projectId": "project-01", "episodeIndex": 1}
```

返回示例：

```json
{
  "projectId": "project-01",
  "title": "雨夜",
  "projectUrl": "https://qianfilm.example.com/#/project/project-01",
  "outline": "故事大纲",
  "episodeCount": 1,
  "assets": [
    {
      "id": "asset-01",
      "kind": "character",
      "name": "女主",
      "imageUrl": "https://cdn.example.com/media/hero.png",
      "appearances": [
        {"id": "look-01", "name": "默认造型", "imageUrl": "https://cdn.example.com/media/hero-look.png"}
      ]
    }
  ],
  "episodes": [
    {
      "index": 1,
      "title": "第 1 集",
      "script": "女主走进雨里……",
      "videoUrl": "https://cdn.example.com/media/episode-01.mp4",
      "subtitleUrl": "https://cdn.example.com/media/episode-01.srt",
      "shots": [
        {
          "index": 1,
          "description": "雨夜街道",
          "dialogue": "有人吗？",
          "durationSeconds": 5,
          "imageUrl": "https://cdn.example.com/media/shot-01.png",
          "videoUrl": "https://cdn.example.com/media/shot-01.mp4"
        }
      ],
      "segments": [
        {
          "index": 1,
          "shotIds": ["shot-01"],
          "durationSeconds": 5,
          "videoUrl": "https://cdn.example.com/media/shot-01.mp4"
        }
      ]
    }
  ]
}
```

`assets` 是项目的角色、场景、道具资产；分镜图和视频在每个 `shots` 里。
`episodes[].script` 是该集当前剧本，项目级 `outline` 是大纲。
返回的媒体地址已经转成可直接打开的绝对地址；项目归属按当前 JWT `sub` 校验。

### `drama_upload`

上传参考图或参考音频，返回 `uploadId`：

```json
{
  "kind": "image",
  "base64": "<图片 base64>"
}
```

- 图片：PNG / JPEG / WebP；
- 音频：MP3 / WAV；
- 单文件 ≤16 MB；MCP 请求体上限 26 MB；
- 上传记录默认 2 小时有效；
- 返回 `{ "uploadId": "...", "url": "/media/...", "expiresAt": "..." }`。

把 `uploadId` 放进 `references[].mediaRef` 或 `references[].audioRef`。
参考图会作为资产主图使用，不会重新生图；角色参考音频会作为视频模型的
`reference_audio` 传入。

## 4. 联调

以下命令在 Bonnie 侧或受控联调环境执行。`BONNIE_SESSION` 是 Bonnie 桌面/网页会话，
`MCP_JWT` 从 IAM 签发响应读取；不要把长期密钥放进命令历史。

```bash
IAM='https://iam.yuanjet.com'
MCP_URL='https://qianfilm.example.com/qianapi/integrations/bonnie/v1/mcp'
BONNIE_SESSION='<bonnie-session-token>'

curl -sS -H "Authorization: Bearer $BONNIE_SESSION" "$IAM/api/capabilities/release"
REVISION='<release 响应里的数字 revision>'
curl -sS -H "Authorization: Bearer $BONNIE_SESSION" -H 'Content-Type: application/json' \
  --data "{\"revision\":$REVISION}" "$IAM/api/capabilities/mcp/qianfilm/token"
```

把返回的 `token` 设为 `MCP_JWT`，然后：

```bash
mcp_post() {
  curl -sS -i -N -H "Authorization: Bearer $MCP_JWT" \
    -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
    "$@" "$MCP_URL"
}

mcp_post --data '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"qianfilm-smoke","version":"1.0.0"}}}'
mcp_post -H 'MCP-Protocol-Version: 2025-06-18' --data '{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}'
```

`tools/list` 应返回 9 个工具：

```text
drama_models
drama_quote
drama_create_run
drama_get_run
drama_list_events
drama_run_action
drama_artifacts
drama_project
drama_upload
```

只读冒烟先调用 `drama_get_run` 或 `drama_list_events`；报价会写一条 30 分钟有效的
`drama_quotes` 记录，但不扣积分。真实付费工具用测试账号和受控金额验收。

## 5. Skill

多步骤流程建议在 Bonnie 管理台发布 Skill。正文可参考：

```md
---
name: qianfilm-drama
description: 在 Bonnie 聊天里用千影一键短剧生成整剧或逐集视频。先报价，用户确认后创建运行，轮询进度并交付成片；也能读取项目资产图、分镜图和分镜视频、剧本。
---

# 千影一键短剧

1. 收集故事/剧本、整剧或逐集、集数、单集时长、画幅、语言和参考角色。
2. 有参考图或参考音频时，先调用 `drama_upload`，把返回的 uploadId 放进 references。
3. 调用 `drama_quote`。只展示预计积分、拆分和是否整剧/逐集。
4. 只有用户明确确认预计费用后，才调用 `drama_create_run`，approval 传 confirmed。
5. 用 `drama_get_run` 或 `drama_list_events` 轮询；不要把旧的 afterSeq 丢掉。
6. 出现 quote.updated 时，把新的实际预估告诉用户；用户确认后调用
   `drama_run_action` 的 approve_quote，并带事件里的 quoteHash。
7. 运行完成或失败后调用 `drama_artifacts`，交付每集成片、字幕、合集和千影项目链接。
8. 用户要项目资产图、分镜图/视频或剧本时，调用 `drama_project`，传 projectId 或 runId。
9. 用户取消时调用 `drama_run_action` 的 cancel；不要重复创建 clientRunId。
```

Skill 只提供流程说明，每一步仍通过 MCP 直连并由千影按 JWT `sub` 鉴权。
不要把千影应用密钥、Bonnie 会话或 MCP JWT 写进 Skill。

## 6. 计费与权限

- 统一使用 Bonnie 共享积分；官网/MCP 共用同一余额和同一计费规则。
- 千影后端用应用凭据、`sub` 和幂等键调用钱包；浏览器和 MCP 客户端不接触钱包密钥。
- `drama_quote` 不扣费；`drama_create_run` 之后的实际任务按千影正常报价冻结/结算。
- 任务取消/部分失败只结算成功结果，未使用部分释放。
- 参考图导入不产生图片生成积分；使用参考图的资产不再生图。
- 以 Bonnie 验证后的 `sub` 查千影账号，禁止从工具参数指定用户 ID。
- 未关联账号、停用账号、越权 runId 均拒绝。

## 7. 安全

- JWT：`alg=EdDSA`、`typ=bonnie-mcp+jwt`、`iss=bonnie-iam`、
  `aud=<BONNIE_MCP_APP_ID>`、`product=qianfilm`，有效期固定 300 秒。
- 千影只信本地配置的 Ed25519 公钥，不读取 JWT 自带公钥，也不回源 IAM 取钥。
- MCP 端点无状态，不依赖 `Mcp-Session-Id` 作为身份；每个请求都重新验签。
- 请求体上限 26 MB；`Origin` 存在时只接受 `BONNIE_MCP_ALLOWED_ORIGINS`
  （本地开发额外放行 loopback）。
- 日志不记录 Bearer、JWT 或上传文件内容。
- 公钥、应用密钥、钱包密钥分别存放；公钥不是密钥，不能签发 token。

## 8. 任务续跑

API 重启会恢复未完成的运行。启用 MCP 后，可以用原 `runId` 查询状态。重复提交同一 `clientRunId` 时返回已有运行。

## 9. 连接排障

v174 起千影固定声明 `tools.listChanged=false`。千影每次发布都携带完整工具清单，Bonnie
不应再发起 `subscriptions/listen`；正常请求序列是 `server/discover`、`tools/list` 和
`tools/call`。

启用 COS/OSS 时，MCP 的 `text/event-stream` 必须直接透传，不能经过媒体地址改写缓冲。
如果 Bonnie 仍显示断开，按顺序检查：

1. 后端日志有 `[bonnie-mcp] rpc method="server/discover"`，说明请求已到达千影；
2. 同一连接没有 `subscriptions/listen`，说明运行的是 v174 或更新版本；
3. Nginx 的 MCP `location` 保持 `proxy_buffering off`，且 `Host` 为 `127.0.0.1:8023`；
4. 出现 403 时看日志里的 `MCP_ORIGIN_NOT_ALLOWED`、`DRAMA_USER_NOT_LINKED` 或
   `DRAMA_USER_DISABLED`，分别检查来源白名单和 Bonnie/千影账号关联。
