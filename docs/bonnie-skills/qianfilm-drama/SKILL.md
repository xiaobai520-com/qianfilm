---
name: qianfilm-drama
description: 在 Bonnie 聊天里用千影一键短剧生成整剧或逐集视频。先报价，用户确认后创建运行，轮询进度并交付成片；也能读取项目资产图、分镜图和分镜视频、剧本。
version: 1.0.0
defaultEnabled: true
---

# 千影一键短剧

使用千影发布的 MCP 工具完成短剧生成。工具由 Bonnie 桌面直连千影，千影按 JWT 的
`sub` 识别用户并调用共享积分；不要要求用户再次登录千影，也不要在聊天里保存令牌。

## 流程

1. 收集故事或剧本、整剧或逐集、集数、单集时长、画幅、语言、画面风格和参考角色。
2. 有参考图或参考音频时，先调用 `drama_upload`，把返回的 `uploadId` 放进
   `references[].mediaRef` 或 `references[].audioRef`。图片支持 PNG/JPEG/WebP，
   音频支持 MP3/WAV，单文件不超过 16 MB。
3. 先调用 `drama_models` 查看当前用户套餐内可用的文本/图片/视频/配音模型；
   把用户选择的模型放进 `drama_quote.options.models`。
4. 调用 `drama_quote`。只展示预计积分和 `breakdown` 里的文本/图片/视频/配音/浮动，
   以及集数、是否需要二次确认。
5. 只有用户明确确认预计费用后，才调用 `drama_create_run`，`approval` 传 `confirmed`。
   同一个 `clientRunId` 是幂等的，重复调用不会重复创建。
6. 用 `drama_get_run` 或 `drama_list_events` 轮询。增量拉取时保留上一次的
   `afterSeq`；`terminal=true` 后停止轮询。
7. 出现 `quote.updated` 时，把新的实际预估告诉用户；用户确认后调用
   `drama_run_action` 的 `approve_quote`，并带上事件里的 `quoteHash`。
8. 运行完成或失败后调用 `drama_artifacts`，交付每集成片、字幕、全集合集和千影项目链接。
9. 用户要某个项目的资产图、分镜图、分镜视频或剧本时，调用 `drama_project`。
   `projectId` 可从项目链接或 `drama_artifacts` 获取，未知时让用户提供项目链接/ID；
   有 `runId` 可直接传。需要单集时传 `episodeIndex`。
10. 用户取消时调用 `drama_run_action` 的 `cancel`；不要用新的 `clientRunId` 重复创建。
11. 失败时优先用原运行重试（`retry_stage` / `retry_episode`）；无法恢复时再向用户说明。

## 注意

- 报价不扣积分；创建运行和后续任务会使用 Bonnie 共享积分。
- 对外只有一个预计积分；实际生产费用高于预估时会再次确认。
- 未关联千影账号、账号停用或越权 `runId` 会被拒绝，不要把错误当作重试理由。
- 参考图会作为资产主图使用，不会重新生图；角色参考音频会作为视频模型的参考音频。
- 本地存储的 `/media` 地址需要千影登录态；需要直接内嵌播放时，让千影配置 OSS/CDN。
- 不要在工具参数、Skill 或聊天记录里放千影应用密钥、Bonnie 会话令牌或 MCP JWT。