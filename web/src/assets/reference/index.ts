// 把原项目 reference/ 目录按文件名建一张表，供 assetUrl('reference/xxx.webp') 使用。
// Vite 需要显式收集才能把静态资源打进产物，所以用 glob 一次性导入，
// 文件名保持和原项目一致（whole.png / episode.png / canvas.svg / style-001.webp …）。
const modules = import.meta.glob<string>('@/assets/reference/*.{png,webp,svg,jpg,jpeg}', {
  eager: true,
  query: '?url',
  import: 'default',
})

// SVG 单独处理。Vite 对 `?url` 的 SVG 在 dev 下直接返回 SVG 源码，
// 拼进 CSS 的 url() 会被判为非法，整条 background-image 就变成 none
// （canvas 模式卡片的背景图就是这么丢的）。这里用 ?raw 取源码转 data URI，
// 效果等同原项目 assetUrl('reference/canvas.svg') 直接引用文件。
import canvasSvgRaw from '@/assets/reference/canvas.svg?raw'

const byName: Record<string, string> = {}
for (const [path, url] of Object.entries(modules)) {
  const name = path.split('/').pop() || ''
  byName[name] = url
}
byName['canvas.svg'] = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(canvasSvgRaw).replace(/%20/g, ' ')}`

// 画风卡片预览图的 OSS 前缀（腾讯云 COS，media/ 目录需开匿名读）。
// 想换桶/换 CDN 域：构建时传 VITE_REFERENCE_OSS_BASE=https://xxx/media/ 即可，
// 传空字符串则退回全部使用打包进前端的本地图。
const OSS_MEDIA_BASE =
  (import.meta.env.VITE_REFERENCE_OSS_BASE as string | undefined) ??
  'https://qianying-1492321433.cos.ap-guangzhou.myqcloud.com/media/'

/** 去掉 `/reference/` 或 `reference/` 前缀，取出裸文件名 */
function bareName(file: string): string {
  return file.replace(/^\/?reference\//, '')
}

/** 对应原项目 paths.js assetUrl()，只处理 reference/ 下的资源
 *
 * 第二个参数 thumbWidth 只对 OSS 上的 style-* 生效，走 COS 图片处理把原图缩成
 * 指定宽度的缩略图（卡片只有 120×104，原图 130KB 起，一次 24 张光解码就卡）。
 * 实测 style-001.webp 原图 131KB → thumbnail/240x180 后 8.5KB。
 * 不传就不加参数，拿原图。
 */
export function referenceUrl(file: string, thumbWidth?: number): string {
  const name = bareName(file)
  // 画风卡片预览图统一走 OSS（换图不用重新打包前端）。
  // 只拦 style-*：whole.png / episode.png / canvas.svg 这些是界面插图，OSS 上没有，
  // 混进去会把首页模式卡片全部弄成裂图。
  if (name.startsWith('style-') && OSS_MEDIA_BASE) {
    const base = OSS_MEDIA_BASE.replace(/\/?$/, '/') + name
    if (!thumbWidth) return base
    // `>` 表示只缩不放，避免小图被放大糊掉
    const h = Math.round((thumbWidth * 3) / 4)
    return `${base}?imageMogr2/thumbnail/${thumbWidth}x${h}%3E`
  }
  return byName[name] || ''
}

/** 只取打包进前端的本地地址，供 OSS 加载失败时兜底（见 HomeView 的 @error） */
export function localReferenceUrl(file: string): string {
  return byName[bareName(file)] || ''
}

export function hasReference(file: string): boolean {
  return Boolean(byName[bareName(file)])
}
