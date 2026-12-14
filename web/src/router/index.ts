import { createRouter, createWebHashHistory } from 'vue-router'
import type { RouteRecordRaw } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { loadStudioConfig } from '@/config/studio'
// 登录页与登录后的大框架**同步引入**：它们是「能不能进系统」的关键路径，
// 不能额外依赖一次懒加载 chunk 请求。线上出过 AppLayout-xxx.js 拉不到
// 导致点登录直接白屏的事故，改成同步后这两个模块跟着入口 chunk 一起到，
// 入口能跑起来，登录就不会再被一个独立请求卡死。
import LoginView from '@/views/LoginView.vue'
import AppLayout from '@/layouts/AppLayout.vue'

/**
 * 路径设计：与原项目完全一致——hash 路由 #/projects、#/project/:id/:stage?episode=。
 * 1:1 还原要求 URL 形态也不能变，采集比对脚本直接用同一 hash 导航。
 */
const routes: RouteRecordRaw[] = [
  {
    path: '/login',
    name: 'login',
    component: LoginView,
    meta: { public: true },
  },
  {
    path: '/legal/:slug(user-agreement|privacy-agreement)',
    name: 'legal',
    component: () => import('@/views/LegalView.vue'),
    props: true,
    meta: { public: true, title: '协议' },
  },
  {
    // 客户端下载页：安装包链接会直接发给外部用户，必须匿名可访问，
    // 所以挂在 AppLayout 外面（不进主站导航，避免破坏与原版的导航对齐）。
    path: '/download',
    name: 'download',
    component: () => import('@/views/DownloadView.vue'),
    meta: { public: true, title: '下载客户端' },
  },
  {
    path: '/',
    component: AppLayout,
    children: [
      {
        // 原项目的首页 URL 就是 #/home（导航 href、登录后 location.hash 都写死这个），
        // 所以 /home 必须是可用的规范路径；根路径重定向过去，
        // 否则「首页」链接会落进 404，且 .tago-shell 拿不到 home-shell 类。
        path: '',
        redirect: '/home',
      },
      {
        path: 'home',
        name: 'home',
        component: () => import('@/views/HomeView.vue'),
        meta: { title: '工作台' },
      },
      {
        path: 'projects',
        name: 'projects',
        component: () => import('@/views/ProjectsView.vue'),
        meta: { title: '我的项目' },
      },
      {
        // 与原项目一致：第 2 段是阶段序号 0-4
        path: 'project/:id/:stage(\\d+)?',
        name: 'project',
        component: () => import('@/views/ProjectView.vue'),
        meta: { title: '项目工作台' },
        props: true,
      },
      {
        path: 'assets',
        name: 'assets',
        component: () => import('@/views/AssetsView.vue'),
        meta: { title: '资产中心' },
      },
      {
        // 回收站：重新识别替换掉的镜头/分段/视频/分镜图，60 天自动清除
        path: 'recycle',
        name: 'recycle',
        component: () => import('@/views/RecycleView.vue'),
        meta: { title: '回收站' },
      },
      {
        path: 'settings',
        name: 'settings',
        component: () => import('@/views/SettingsView.vue'),
        meta: { title: '账号与设置' },
      },
      {
        // 个人中心：对外展示的形象（头像/昵称/简介）+ 作品与关注数据
        path: 'profile',
        name: 'profile',
        component: () => import('@/views/ProfileView.vue'),
        meta: { title: '个人中心' },
      },
      // —— 以下页面原版已有完整实现，Vue 版按迁移进度逐个替换 ——
      {
        path: 'promotion',
        name: 'promotion',
        component: () => import('@/views/PromotionView.vue'),
        meta: { title: '推广中心' },
      },
      {
        path: 'books',
        name: 'books',
        component: () => import('@/views/BooksView.vue'),
        meta: { title: '小说库' },
      },
      {
        // 短剧中心：红果短剧目录浏览 + 在线播放（数据经后端 /qianapi/dramas 代理）
        path: 'dramas',
        name: 'dramas',
        component: () => import('@/views/DramaView.vue'),
        meta: { title: '短剧中心' },
      },
      {
        path: 'book/:id',
        name: 'book',
        component: () => import('@/views/BooksView.vue'),
        meta: { title: '小说章节' },
      },
      {
        path: 'templates',
        name: 'templates',
        component: () => import('@/views/TemplatesView.vue'),
        meta: { title: '创作模板' },
      },
      {
        // 广场：导出作品时选择「公开」的成片集合，可点赞与评论
        path: 'gallery',
        name: 'gallery',
        component: () => import('@/views/GalleryView.vue'),
        meta: { title: '广场' },
      },
      {
        path: 'canvas/:id',
        name: 'canvas',
        component: () => import('@/views/CanvasView.vue'),
        meta: { title: '自由画布' },
      },
      {
        // 白模预演：按参考项目 Toonflow 的 TrumanMap 首页 1:1 复刻
        path: 'truman-map',
        name: 'truman-map',
        component: () => import('@/views/TrumanMapView.vue'),
        meta: { title: '白模预演' },
      },
      {
        // 白模预演编辑器：挂载参考项目的 trumanMap 节点插件（全屏三维场景编辑）
        // ?dir= 指定工作目录，缺省取工作区里的第一个目录
        path: 'truman-studio',
        name: 'truman-studio',
        component: () => import('@/views/TrumanStudioView.vue'),
        meta: { title: '白模预演 · 场景编辑', fullscreen: true },
      },
      {
        path: 'jobs',
        name: 'jobs',
        component: () => import('@/views/JobsView.vue'),
        meta: { title: '任务中心' },
      },
      {
        path: 'teams',
        name: 'teams',
        component: () => import('@/views/TeamsView.vue'),
        meta: { title: '团队协作' },
      },
      {
        path: 'teams/:id',
        name: 'team-details',
        component: () => import('@/views/TeamsView.vue'),
        meta: { title: '团队管理' },
      },
      {
        path: 'billing',
        name: 'billing',
        component: () => import('@/views/BillingView.vue'),
        meta: { title: '积分与账单' },
      },
      {
        path: ':pathMatch(.*)*',
        name: 'not-found',
        component: () => import('@/views/NotFoundView.vue'),
        meta: { title: '页面不存在' },
      },
    ],
  },
]

/**
 * 路径设计：与原项目完全一致——hash 路由 #/projects、#/project/:id/:stage。
 * 1:1 还原要求 URL 形态也不能变，采集比对脚本直接用同一 hash 导航。
 */
const router = createRouter({
  history: createWebHashHistory(),
  routes,
  scrollBehavior: () => ({ top: 0 }),
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  // 首次进入先拉会话，避免刷新页面后被踢回登录页
  if (!auth.initialized) {
    try {
      await auth.loadSession()
    } catch {
      // 服务端不可达时仍允许进入，由页面自身展示错误
    }
  }
  void loadStudioConfig(auth.user?.id)
  if (!to.meta.public && !auth.user) {
    return { name: 'login', query: { redirect: to.fullPath } }
  }
  if (to.name === 'login' && auth.user) {
    return { name: 'home' }
  }
  return true
})

/**
 * 路由懒加载 chunk 拉不到时的兜底。
 *
 * 报错长这样，而且只有控制台里一行，页面就是白屏：
 *   Uncaught (in promise) TypeError: Failed to fetch dynamically imported module
 *
 * 两种成因，处理方式不同：
 *  1. 前端重新发布过，浏览器里还留着旧 index.html 和旧模块图 → 旧 chunk 名字已经不存在。
 *  2. 发布进行到一半（index.html 先落地、assets 还在拷贝）时用户正好在访问 → 浏览器把
 *     「缺失文件」的响应缓存了。线上是 Caddy 托管，assets 开头的路径没命中会 try_files
 *     回落到 index.html 并回 200 + text/html，于是这个坏响应被当成 JS 缓存住，
 *     之后即使文件补齐了，普通刷新仍然拿缓存里的 HTML → 一直白屏。
 *
 * 所以不能只 reload：先用 cache:'reload' 穿透 HTTP 缓存把那个 chunk 重新拉一遍，
 * 确认服务端现在能给出真 JS，再带着 cache-bust 参数重载页面。
 * 全程只用一次（sessionStorage 打标记）；真失败就给一个能看见的提示 + 手动重试，
 * 绝不停在白屏上。
 */
const CHUNK_RELOAD_KEY = 'qianfilm.chunk-reload'

const CHUNK_ERROR_ID = 'qianfilm-chunk-error'

/** 兜底提示：只在自动重载也救不回来时出现，避免用户面对纯白页面。 */
function showChunkErrorHint(chunkUrl: string, fullPath: string) {
  if (document.getElementById(CHUNK_ERROR_ID)) return
  const box = document.createElement('div')
  box.id = CHUNK_ERROR_ID
  box.setAttribute(
    'style',
    [
      'position:fixed',
      'inset:0',
      'z-index:99999',
      'display:flex',
      'flex-direction:column',
      'align-items:center',
      'justify-content:center',
      'gap:14px',
      'padding:24px',
      'font:14px/1.6 system-ui,-apple-system,"Segoe UI","Microsoft YaHei",sans-serif',
      'color:#1b1b1f',
      'background:#f7f7f8',
      'text-align:center',
    ].join(';'),
  )
  const title = document.createElement('div')
  title.textContent = '页面资源加载失败'
  title.setAttribute('style', 'font-size:18px;font-weight:600')
  const desc = document.createElement('div')
  desc.textContent = '多半是版本刚更新，本地缓存还是旧的。点下面按钮重新加载即可。'
  desc.setAttribute('style', 'max-width:420px;color:#5b5b66')
  const btn = document.createElement('button')
  btn.textContent = '重新加载'
  btn.setAttribute(
    'style',
    [
      'margin-top:6px',
      'padding:10px 26px',
      'border:0',
      'border-radius:8px',
      'background:#e0372d',
      'color:#fff',
      'font-size:14px',
      'cursor:pointer',
    ].join(';'),
  )
  btn.onclick = () => hardReload(fullPath)
  box.appendChild(title)
  box.appendChild(desc)
  if (chunkUrl) {
    const detail = document.createElement('div')
    detail.textContent = chunkUrl
    detail.setAttribute('style', 'max-width:520px;color:#8b8b95;font-size:12px;word-break:break-all')
    box.appendChild(detail)
  }
  box.appendChild(btn)
  document.body.appendChild(box)
}

/** 带 cache-bust 参数重载文档，绕过 index.html 的启发式缓存。 */
function hardReload(fullPath: string) {
  const url = new URL(window.location.href)
  url.searchParams.set('_v', String(Date.now()))
  // When a lazy import fails, the router has not committed the new hash yet.
  url.hash = fullPath
  window.location.replace(url.href)
}

router.onError((error, to) => {
  const msg = String((error as Error)?.message || error || '')
  const chunkFailed =
    /Failed to fetch dynamically imported module|error loading dynamically imported module|Importing a module script failed/i.test(
      msg,
    )
  if (!chunkFailed) return

  // 报错文本里通常带着完整 chunk 地址，取出来做缓存穿透
  const matched = msg.match(/https?:\/\/[^\s'"]+\.(?:js|mjs|css)(?:\?[^\s'"]*)?/i)
  const chunkUrl = matched ? matched[0] : ''

  let alreadyTried = false
  try {
    alreadyTried = !!sessionStorage.getItem(CHUNK_RELOAD_KEY)
    if (!alreadyTried) sessionStorage.setItem(CHUNK_RELOAD_KEY, '1')
  } catch {
    // 隐私模式下 sessionStorage 不可用：不做自动重载，直接给提示，避免无限刷新
    showChunkErrorHint(chunkUrl, to.fullPath)
    return
  }
  if (alreadyTried) {
    showChunkErrorHint(chunkUrl, to.fullPath)
    return
  }
  if (!chunkUrl) {
    hardReload(to.fullPath)
    return
  }
  fetch(chunkUrl, { cache: 'reload' })
    .then((res) => {
      const type = res.headers.get('content-type') || ''
      if (!res.ok || !/javascript|ecmascript/i.test(type)) {
        // 服务端确实给不出 JS（缺文件，或回落成了 index.html），重载也没意义
        throw new Error(`chunk unavailable: ${res.status} ${type}`)
      }
      hardReload(to.fullPath)
    })
    .catch(() => {
      try {
        sessionStorage.removeItem(CHUNK_RELOAD_KEY)
      } catch {
        /* 忽略 */
      }
      showChunkErrorHint(chunkUrl, to.fullPath)
    })
})

router.afterEach((to, _from, failure) => {
  if (failure) return
  const title = typeof to.meta.title === 'string' ? to.meta.title : ''
  document.title = title ? `${title} · 千影` : '千影 · 影视创作工作台'
  // 导航成功说明模块图是新的，清掉「chunk 拉取失败」的重试标记
  try {
    sessionStorage.removeItem(CHUNK_RELOAD_KEY)
  } catch {
    /* 隐私模式下 sessionStorage 可能不可用，忽略 */
  }
})

export default router
