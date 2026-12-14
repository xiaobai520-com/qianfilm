// 供 Vue 组件直接读取静态资源。对应原项目的 assetUrl(name)。
//
// 两类资源：
//   1. 打进 bundle 的（src/assets/ 下的图，Vite 会加 hash、自动 cache-bust）—— 登记在 assets 里；
//   2. 放在 public/ 的（customer-wordmark.png / customer-icon.svg）—— 原样拷到站点根，
//      直接按 BASE_URL 拼路径即可，不用登记，也不会被打包器重复拷一份。
//
// ⚠️ 品牌资源分工（别搞混）：
//   customer-wordmark.png → 首页顶部导航栏 + 登录页的字标（1886×834，黑底白字）
//   customer-icon.svg     → 浏览器标签页图标（64×64）
//   favicon.png           → 方形方标，仅作备用图标，导航/登录页不要用它
import faviconPng from '@/assets/favicon.png'
import loginHero from '@/assets/login-hero.webp'

export const assets = {
  'favicon.png': faviconPng,
  // 登录页左侧品牌面板背景（片场夜景，AI 生成后裁掉水印转 webp ~79KB）
  'login-hero.webp': loginHero,
} as const

export type BundledAsset = keyof typeof assets

/** 对应原项目 assetUrl(name)：先查打包资源，再回落 public/ 目录 */
export function assetUrl(name: BundledAsset | string): string {
  if (name in assets) {
    return assets[name as BundledAsset]
  }
  return `${import.meta.env.BASE_URL}${name}`
}
