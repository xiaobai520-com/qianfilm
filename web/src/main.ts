import { createApp, watch } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import router from './router'
import { setUnauthorizedHandler } from './api/http'
import { useAuthStore } from './stores/auth'
import { initTheme } from './composables/theme'
import { setJobStreamUser } from './composables/useJobEvents'
import { mediaFallback } from './utils/media'
// 原项目 10 张样式表按原顺序引入，见 styles/index.ts 顶部说明
import './styles/index'

// 主题必须在挂载前打标：index.html 里的内联脚本只负责「首帧不闪」，
// 这里补上系统主题监听（auto 模式下用户改系统设置能实时跟随）。
initTheme()

const app = createApp(App)
const pinia = createPinia()

app.use(pinia)
const auth = useAuthStore(pinia)

// 任何接口返回 401 都视为会话失效，清掉本地用户态并回到登录页。
// 原项目在 apiRequest 里做同样的事（app.js:192）。
setUnauthorizedHandler(() => {
  auth.clear()
  if (router.currentRoute.value.name !== 'login') {
    router.replace({ name: 'login', query: { redirect: router.currentRoute.value.fullPath } })
  }
})
watch(() => auth.user?.id, setJobStreamUser, { immediate: true, flush: 'sync' })

app.use(router)
app.mount('#app')

/*
 * 媒体地址全局兜底：CDN 不通时退回本服务的 /media/*。
 *
 * 后端 `MediaPublicURL` 中间件会把响应里的 `/media/xxx` 改写成 COS/CDN 绝对地址。
 * CDN 不通（企业网、代理、证书）、上传还在重试队列、或换过域名时，页面上的
 * `<img>` / `<video>` 会整片报错 —— 裂图、黑块、空白节点。
 * 而那份文件本地磁盘上还在（后端自己就能发），所以失败时换回规范路径重试一次。
 *
 * 为什么用 window 捕获阶段而不是逐个组件加 @error：
 * 图片出现在 20+ 个组件里（节点、资产卡、分镜台、监看、画廊……），
 * 逐一挂 @error 必漏；`error` 事件不冒泡但**会捕获**，一个监听器全覆盖。
 * 且已经退回本地还失败时（src 已是 /media/*）不会再换，天然不会死循环。
 */
window.addEventListener(
  'error',
  (event) => {
    const el = event.target
    if (!(el instanceof HTMLImageElement || el instanceof HTMLVideoElement || el instanceof HTMLAudioElement)) return
    const current = el.getAttribute('src') || ''
    const next = mediaFallback(current)
    if (!next || next === current) return
    el.setAttribute('src', next)
    // <video>/<audio> 换了 src 必须显式 load() 才会重新请求；<img> 设 src 即触发。
    if (el instanceof HTMLMediaElement) el.load()
  },
  true,
)
