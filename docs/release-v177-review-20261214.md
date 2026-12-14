# 千影 v177 变更说明

构建日期：2026-12-14。本版修复短信滑块验证图片在 App 端加载失败，并补充 Bonnie 登录错误提示。

## 短信滑块验证图片

之前 `/auth/sms-challenge` 直接把背景图和拼图块以 `data:image/png;base64,...` 放进 JSON：

- 背景图约 69 KB base64；
- App 原生 `<image>` 组件对这种长 data URL 的加载不稳定；
- 失败后界面只显示「验证图片加载失败」。

现在改为：

- 新增 `GET /qianapi/auth/sms-challenge/:id/background`；
- 新增 `GET /qianapi/auth/sms-challenge/:id/piece`；
- 挑战响应额外返回 `imageUrl` 和 `pieceUrl` 两个 HTTPS 地址；
- 仍保留 `image` / `piece` 的 base64 字段，兼容旧客户端；
- 挑战 ID 只保存种子和坐标，图片按需生成，不额外占用大块内存；
- 图片接口返回 `Cache-Control: no-store`。

App 端优先加载 `imageUrl` / `pieceUrl`；如果 URL 加载失败，会自动退回旧版 base64 字段。

## Bonnie 登录

- `/auth/session` 增加 `Cache-Control: no-store`，避免客户端缓存旧的 `bonnieApiEnabled`；
- Bonnie 登录错误拆分：
  - 短信登录未开通；
  - 密码登录未开通；
  - 应用凭据无效；
  - 手机号或密码错误。

## 验证

- 滑块图片背景和拼图块仍能正常解码为 PNG；
- 新增图片 URL 能返回 `image/png`；
- 挑战一次性、手机号绑定和旧小程序兼容测试通过；
- App 0.33.27 已通过 HBuilderX Android 资源编译。

## 部署

1. 替换后端二进制并重启 `qianfilm-api`；
2. 重新打 App 0.33.27 的 APK 并安装；
3. 不需要数据库迁移或 Nginx 修改。

滑块验证图片接口走现有 `/qianapi/` 反代，不需要新增 Nginx location。