// 功能开关：只影响「创作端是否暴露入口」。
//
// 运营后台统一使用独立构建产物 art-design-pro，部署在 /admin-pro/；
// 创作端 web 里不再保留旧 /admin 页面。
export const ADMIN_ENTRY_ENABLED = true

/**
 * 「下载客户端」入口。
 *
 * 2026-11-18 用户要求先隐藏：客户端还没准备好，指过去只有空页，
 * 留着入口反而像功能坏了。`/download` 的路由与页面都还在，
 * 客户端上线后把这里改回 true 即可恢复，不用改模板。
 */
export const DOWNLOAD_ENTRY_ENABLED = false

/**
 * 「推广中心」入口。
 *
 * 2026-11-18 用户要求先隐藏。页面 `/promotion`、路由、接口全部保留，
 * 改回 true 即恢复 —— 不要删页面，推广规则随时可能重新启用。
 *
 * 隐藏的范围（四处都要一起，否则会出现「导航没了但个人中心还挂着死链」）：
 *   1. AppLayout 顶部导航；
 *   2. SettingsView 的侧边快捷入口；
 *   3. PromotionView 自身（直接访问 URL 时给出「已关闭」而不是半残页面）；
 *   4. BillingView 里指向推广中心的引导链接。
 */
export const PROMOTION_ENTRY_ENABLED = false

/**
 * 对外分享用的站点地址（推广中心邀请链接等）。
 *
 * 为什么要写死：邀请链接原来是拿 `window.location` 拼的，本地或内网打开时
 * 复制出去就是 `http://127.0.0.1:8080/...#/home`，对方根本打不开。
 * 构建时可以用 VITE_PUBLIC_ORIGIN 覆盖，默认就是线上域名。
 */
export const PUBLIC_SITE_ORIGIN = (
  (import.meta.env.VITE_PUBLIC_ORIGIN as string | undefined) || 'https://qianfilm.yuanjet.com'
).replace(/\/+$/, '')

const LOCAL_HOSTS = new Set(['localhost', '127.0.0.1', '0.0.0.0', '::1', '[::1]', 'host.docker.internal'])

/** 当前浏览器地址是不是「本机 / 内网」——这种地址不能拿去分享 */
function isLocalHost(hostname: string): boolean {
  if (LOCAL_HOSTS.has(hostname)) return true
  if (hostname.endsWith('.local')) return true
  if (/^192\.168\./.test(hostname)) return true
  if (/^10\./.test(hostname)) return true
  if (/^172\.(1[6-9]|2\d|3[01])\./.test(hostname)) return true
  return false
}

/**
 * 生成对外链接时该用哪个源：
 * - 用域名访问 → 就用当前域名（换域名、加 https 都不用改代码）；
 * - 用 localhost / 内网 IP 打开 → 换成 PUBLIC_SITE_ORIGIN，避免分享出本地地址。
 */
export function publicOrigin(): string {
  if (typeof window === 'undefined') return PUBLIC_SITE_ORIGIN
  const { hostname, origin } = window.location
  return isLocalHost(hostname) ? PUBLIC_SITE_ORIGIN : origin
}
