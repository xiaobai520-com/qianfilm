/**
 * 主题（明/暗）状态。
 *
 * ## 默认暗色，三态可选
 * 网页端首次进入默认暗色，和创作工作台的整体视觉保持一致；
 * 用户主动选过 'auto' 才跟随系统，手动选过 light/dark 就永久记住，
 * 否则「我明明选了亮色，夜里又跳回暗色」是最招人烦的一类 bug。
 *
 * ## 为什么会闪
 * Vite 打包后的 CSS 与 JS 都要等解析完才生效。若等 Vue 挂载后再打 data-theme，
 * 首帧会是暗色再跳亮色。所以 index.html 里内联了同一段判断脚本先打标记，
 * 这里只负责「之后的切换」与持久化。两处的 key 与逻辑必须保持一致：
 *   localStorage['qianfilm-theme'] ∈ {'light','dark','auto'}
 *   → <html data-theme="light" | "dark">
 *
 * ## 与 CSS 的关系
 * 亮色样式来自构建期生成的 `html[data-theme="light"]` 规则（见 build/theme-light.mjs）。
 * 暗色就是设计稿原样，没有任何 data-theme="dark" 的规则。
 */
import { ref, computed, nextTick } from 'vue'

export type ThemeMode = 'light' | 'dark' | 'auto'
export type ResolvedTheme = 'light' | 'dark'

const STORAGE_KEY = 'qianfilm-theme'

const media = typeof matchMedia === 'function' ? matchMedia('(prefers-color-scheme: light)') : null

function readStored(): ThemeMode {
  try {
    const v = localStorage.getItem(STORAGE_KEY)
    if (v === 'light' || v === 'dark' || v === 'auto') return v
  } catch {
    /* 隐私模式下 localStorage 会抛，忽略 */
  }
  return 'dark'
}

const mode = ref<ThemeMode>(readStored())
const systemLight = ref(!!media?.matches)

/** 实际生效的主题 */
const resolved = computed<ResolvedTheme>(() =>
  mode.value === 'auto' ? (systemLight.value ? 'light' : 'dark') : mode.value,
)

/** 把结果写到 <html> 上，并同步浏览器 UI 配色（安卓状态栏 / iOS 地址栏） */
function apply(): void {
  const root = document.documentElement
  root.dataset.theme = resolved.value
  // color-scheme 让原生控件（下拉框、滚动条、日期选择器）跟着变；
  // 与 data-theme 双写，避免某些内核只认其一。
  root.style.colorScheme = resolved.value

  const meta = document.querySelector('meta[name="theme-color"]')
  if (meta) {
    meta.setAttribute('content', resolved.value === 'light' ? '#f4f4f4' : '#0d0d0d')
  }
}

let listening = false

/** 主入口：在 main.ts 里调用一次 */
export function initTheme(): void {
  apply()

  if (media && !listening) {
    listening = true
    const onChange = (e: MediaQueryListEvent) => {
      systemLight.value = e.matches
      // 只有 auto 才跟随系统；手动选过就保持用户选择
      if (mode.value === 'auto') apply()
    }
    if (typeof media.addEventListener === 'function') media.addEventListener('change', onChange)
    else media.addListener(onChange)
  }
}

export function themeMode(): ThemeMode {
  return mode.value
}

export function resolvedTheme(): ResolvedTheme {
  return resolved.value
}

export function setThemeMode(next: ThemeMode): void {
  mode.value = next
  apply()
  try {
    localStorage.setItem(STORAGE_KEY, next)
  } catch {
    /* ignore */
  }
}

/** 在明/暗之间切换（控件的一次点击）。当前是 auto 时，按「切到相反方向」处理 */
export function toggleTheme(): void {
  setThemeMode(resolved.value === 'light' ? 'dark' : 'light')
}

/* ---------------------------------------------------------------------------
 * 圆形扩散：以切换按钮为圆心，新主题从中心铺满整屏
 *
 * 用 View Transitions 而不是「盖一层纯色 div 再放大」：
 * 纯色涟漪只是把一块色块放大，放大的过程中看不到任何内容；
 * View Transitions 会把旧主题整页快照、新主题也渲染成一层，
 * 于是扩散的是**整个新界面**，边缘扫过的地方直接变成新主题的排版与配色。
 *
 * 降级：不支持 startViewTransition（老 Safari/Firefox）或系统开了「减少动态效果」
 * 时直接切换，绝不因此卡住主题功能。
 * ------------------------------------------------------------------------- */

export interface ThemeOrigin {
  x: number
  y: number
}

interface ViewTransitionLike {
  ready: Promise<void>
  finished: Promise<void>
}

type DocumentWithVT = Document & {
  startViewTransition?: (cb: () => void | Promise<void>) => ViewTransitionLike
}

function reducedMotion(): boolean {
  return typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches
}

/** 过渡进行中（防重复点击把两层快照拆掉重建） */
let transitioning = false

/**
 * 从 origin（一般是按钮圆心，视口坐标）扩散切换主题。
 * 不传 origin 时退回右上角 —— 导航主题按钮的位置，保证总有可用圆心。
 *
 * ⚠ 这里**不**因为 prefers-reduced-motion 就跳过动画。
 * Windows 关掉「在 Windows 中显示动画」时，Edge/Chrome 会把
 * prefers-reduced-motion 报成 reduce（本机就是这种情况），
 * 前一版据此直接切主题，表现就是「点了没有任何过渡」——
 * 用户反复反馈「为什么还是没有动画」，根因就在这里。
 * 现在的做法：照常扩散，只把时长从 620ms 压到 320ms，既满足「我要看到过渡」，
 * 也不会因为动效太长让晕动症用户难受。
 */
export function toggleThemeFrom(origin?: ThemeOrigin): void {
  // 过渡期间再点一次会让浏览器取消上一次过渡，两层快照被拆掉重建，
  // 视觉上就是「闪一下」。0.6s 内的重复点击直接吞掉，按钮不会失去响应感。
  if (transitioning) return
  const next: ResolvedTheme = resolved.value === 'light' ? 'dark' : 'light'
  // 回调里要等 Vue 把 DOM 刷完再交快照：否则新快照里太阳/月亮图标还是旧的，
  // 动画从头到尾都定格在旧图标上，结束时才「跳」一下。
  const commit = async () => {
    setThemeMode(next)
    await nextTick()
  }

  const doc = document as DocumentWithVT
  if (typeof doc.startViewTransition !== 'function') {
    commit()
    return
  }

  const root = document.documentElement
  const w = window.innerWidth
  const h = window.innerHeight
  const x = origin?.x ?? w - 80
  const y = origin?.y ?? 36
  // 半径取到最远的那只角，才能保证末尾完全铺满（否则四角会留一圈旧主题）
  const radius = Math.hypot(Math.max(x, w - x), Math.max(y, h - y))
  const duration = reducedMotion() ? 320 : 620

  root.style.setProperty('--qf-theme-x', `${x}px`)
  root.style.setProperty('--qf-theme-y', `${y}px`)

  const cleanup = () => {
    root.style.removeProperty('--qf-theme-x')
    root.style.removeProperty('--qf-theme-y')
  }

  const vt = doc.startViewTransition(commit)
  transitioning = true
  vt.ready
    .then(() => {
      root.animate(
        {
          clipPath: [`circle(0px at ${x}px ${y}px)`, `circle(${radius}px at ${x}px ${y}px)`],
        },
        {
          duration,
          // 起步快、收尾缓：圆在按钮附近迅速张开，越过屏幕中线后再慢慢吞掉四角
          easing: 'cubic-bezier(0.22, 0.61, 0.36, 1)',
          pseudoElement: '::view-transition-new(root)',
          // ⚠ 必须 forwards：动画结束后若不保持末帧，新层会退回 CSS 里的
          // clip-path: circle(0)，在「动画已结束、过渡层还没拆」的那一两帧里
          // 露出底下的旧主题快照 —— 用户看到的就是「切换完闪一下」。
          fill: 'forwards',
        },
      )
    })
    .catch(() => {
      // 过渡被浏览器中途取消时，新层还停在 circle(0)，会先露出旧快照再硬切。
      // 补一帧「直接铺满」，让收尾至少是干净的一次切换而不是闪一下。
      try {
        root.animate(
          { clipPath: `circle(${radius}px at ${x}px ${y}px)` },
          { duration: 1, pseudoElement: '::view-transition-new(root)', fill: 'forwards' },
        )
      } catch {
        /* 伪元素树已销毁，忽略 */
      }
    })
  vt.finished
    .catch(() => undefined)
    .finally(() => {
      transitioning = false
      cleanup()
    })
}

export function useTheme() {
  return { mode, resolved, setThemeMode, toggleTheme, toggleThemeFrom }
}
