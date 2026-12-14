import App from './App.vue'
import { createApp } from 'vue'
import { initStore } from './store'                 // Store
import { initRouter } from './router'               // Router
import language from './locales'                    // 国际化
import '@styles/core/tailwind.css'                  // tailwind
import '@styles/index.scss'                         // 样式
import '@utils/sys/console.ts'                      // 控制台输出内容
import { setupGlobDirectives } from './directives'
import { setupErrorHandle } from './utils/sys/error-handle'
import { setUnauthorizedHandler } from './api/http'
import { useUserStore } from './store/modules/user'

document.addEventListener(
  'touchstart',
  function () {},
  { passive: false }
)

const app = createApp(App)
initStore(app)
initRouter(app)
setupGlobDirectives(app)
setupErrorHandle(app)

// 会话失效（401）统一踢回登录页，任何接口触发都生效
setUnauthorizedHandler(() => {
  const userStore = useUserStore()
  if (userStore.isLogin) userStore.logOut()
})

app.use(language)
app.mount('#app')