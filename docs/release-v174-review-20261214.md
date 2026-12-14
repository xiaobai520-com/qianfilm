# 千影 v174 变更说明

构建日期：2026-12-14。本版只修 Bonnie MCP 断连，网页、运营后台和小程序代码均无改动。

## 问题

Bonnie 桌面从 2026-12-12 起无法保持千影 MCP 连接：

- 12 月 8 日、9 日工具调用正常；
- 12 月 12 日 v164 升级 MCP SDK 后开始出现 `MCP_REQUEST_FAILED`；
- 12 月 14 日 Bonnie 显示 `mcp-client(qianfilm): server is disconnected`。

线上 HTTPS 日志显示，每次 `server/discover` 返回 `200 346` 后，恰好 30 秒出现一次 `200 0`，随后客户端重连。30 秒与 Bonnie MCP 客户端的初始化预算一致，连续 10 次失败后 Bonnie 停止重连并移除千影工具。

## 根因

两个问题叠加：

1. **千影声明了不需要的工具列表变化订阅。**
   MCP SDK 1.9.1 在注册固定工具后默认声明 `tools.listChanged=true`。Bonnie 客户端看到该能力后，会自动发起 `subscriptions/listen`，等待订阅确认。

2. **媒体地址中间件缓存了事件流。**
   `server/internal/middleware/mediaurl.go` 为改写 `/media/xxx` 地址，会缓存文本响应到请求结束。MCP 路径同时承载 JSON 和 `text/event-stream`，中间件没有区分，订阅确认事件被留在缓冲区，Bonnie 收不到确认，30 秒后超时。

启用云存储（COS/OSS）时才会触发第二个问题；本地存储下连接正常。这也解释了为什么过去联调通过、线上却一直断开。

## 修复

- `server/internal/handler/bonnie_mcp_tools.go`
  - 固定声明 `tools.listChanged=false`。千影每次发布都携带完整且固定的 8 个工具，不需要订阅通知。
- `server/internal/middleware/mediaurl.go`
  - `text/event-stream` 直接写入底层响应，不再进入媒体地址改写缓冲；
  - JSON 响应继续改写 `/media/xxx`，不影响素材地址。
- `server/internal/handler/bonnie_mcp.go`
  - 增加 MCP RPC 方法、来源拒绝和账号关联失败日志，便于线上直接定位 401/403 和协议问题。
- 测试
  - 新增事件流确认消息即时送达测试；
  - 新增 `server/discover` 不声明 `tools.listChanged` 的测试；
  - 使用与 Bonnie 0.2.12 相同的 `@modelcontextprotocol/client@2.2.0` 做真实握手、工具列表、查模型和报价联调，分别覆盖本地存储与启用 COS 远端存储两种模式。

## 验证结果

- 本地存储：握手到工具就绪约 57 ms，返回 8 个工具；
- 模拟 COS：握手到工具就绪约 49 ms，返回 8 个工具；
- `drama_models`、`drama_quote` 均成功，报价拆分各项相加等于预计合计；
- 修复后客户端请求序列只有 `server/discover`、`tools/list`、`tools/call`，不再发起 `subscriptions/listen`；
- `server/discover` 响应从 346 字节降到 315 字节，与移除 `listChanged` 一致。

联调中的积分数字来自测试套餐，仅用于验证拆分逻辑，不代表线上价格。

## 部署

1. 备份现有二进制后，替换 `bin/qianfilm-api-linux-amd64`。
2. 重启 `qianfilm-api`。
3. 无需修改 Nginx、数据库或 Bonnie 能力清单。
4. 在 Bonnie 中重新启用千影 MCP。若客户端仍保留“已放弃”状态，重启 Bonnie 桌面。
5. 正常日志应看到 `[bonnie-mcp] rpc method="server/discover"` 和 `method="tools/list"`，不应再出现同一连接的 `subscriptions/listen`。

## 上线检查

- Bonnie 能加载千影 8 个工具，不再显示已断开；
- 查模型、报价、创建、查进度、取成片正常；
- 云存储开启时 MCP 连接同样稳定；
- 若仍出现 30 秒断开，检查是否仍在运行旧二进制，或 Nginx 是否对 MCP 路径开启了响应缓冲。