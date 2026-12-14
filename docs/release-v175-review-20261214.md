# 千影 v175 变更说明

构建日期：2026-12-14。本版在 v174 的 MCP 连接修复之上，把报价收敛为一个预估，不再返回或展示自动执行上限。

## 变更

### 1. 报价只保留一个预估

`drama_quote` 现在只返回：

- `estimatedCredits`：预计积分；
- `planningCredits`、`productionCredits`：预估的文本与制作汇总；
- `breakdown`：文本、图片、视频、配音、浮动五项拆分。

`upperCredits` 已从报价响应和运行视图中移除。`breakdown` 各项相加仍然等于
`estimatedCredits`，预估计算规则不变：制作部分仍保留 10% 浮动。

### 2. 预估就是用户确认的金额

- 报价时 `wallet.canStart` 改用 `availableCredits >= estimatedCredits` 判断；
- 创建运行时也按 `estimatedCredits` 复查余额；
- 规划完成后如果实际生产费用高于初始预估，运行进入 `awaiting_approval`，
  发出 `quote.updated`，由用户确认新的实际预估后继续；
- 实际费用不超过预估时自动继续。

这样对外只有一个金额，同时保留“实际费用变高时再次确认”的保护。

### 3. 兼容旧数据库

`drama_quotes.upper_credits` 和 `drama_runs.upper_credits` 是历史 `NOT NULL` 列。
本版保留列，但新数据把值写成对应的 `estimated_credits`，不再对外返回，也不需要数据库迁移。
这样即使回滚到 v174，旧二进制仍能读取新行。

### 4. 文档与 Skill

- `drama_quote`、`drama_run_action` 的工具描述不再提“自动执行上限”；
- Bonnie Skill 只展示预计积分和拆分；
- MCP 接入说明同步更新，`quote.updated` 解释为“实际费用高于初始预估”。

## 验证

- 报价拆分各项相加等于 `estimatedCredits`；
- MCP 报价响应中不存在 `upperCredits`；
- 创建运行、幂等、二次确认、过期报价测试通过；
- 全量后端测试和 `go vet` 通过；
- Bonnie 同版本 MCP 客户端联调仍可在 100 ms 内加载 8 个工具并完成查模型、报价。

## 部署

1. 备份后替换 `bin/qianfilm-api-linux-amd64`；
2. 重启 `qianfilm-api`；
3. 不需要数据库迁移，不需要修改 Nginx；
4. 建议在 Bonnie 管理台重新拉取千影 `tools/list` 并发布能力快照，让工具描述同步更新；
5. 更新 Bonnie 的千影 Skill，按“只展示一个预计积分”的流程发布。

## 上线检查

- 聊天里的报价只出现一个预计金额；
- 报价拆分仍显示文本/图片/视频/配音/浮动；
- 用户确认后能创建运行；
- 实际费用高于预估时出现二次确认；
- 确认后任务继续，不重复创建运行。