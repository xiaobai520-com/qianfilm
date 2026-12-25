// 对应原项目 paths.js 的 mediaUrl()。
// 原项目里媒体路径存成 "/media/xxx.png" 这种绝对路径，由同一个 http 服务托管；
// 新工程前后端分离，开发期走后端 8080，所以这里统一改写成本服务的 /media 前缀。
// 空值、data:、blob:、http(s): 一律原样返回。
export function mediaUrl(value?: string | null): string {
  if (!value) return ''
  if (/^(data:|blob:|https?:)/.test(value)) return value
  return value.startsWith('/') ? value : `/${value}`
}

/**
 * 远端媒体地址 → 本服务的 `/media/*` 规范路径。
 *
 * 后端 `MediaPublicURL` 中间件会把接口响应里的 `/media/xxx` 改写成 COS/CDN 绝对地址
 * （`https://<bucket>.cos.<region>.myqcloud.com/media/xxx`）。正常情况下浏览器直连 CDN 更快，
 * 但下面几种情况会让画面整片裂开：
 *   - CDN / 桶不通（企业网、代理、证书、跨域策略）→ 图片 404/ERR，节点显示成空白块；
 *   - 上传到 OSS 失败进了重试队列 → 本地有文件、云端还没有；
 *   - 换过桶或域名 → 老数据里存的是旧域名。
 *
 * 这三种情况本地磁盘上都还有那份文件（后端 `/media/*` 自己就能发），
 * 所以 `<img>` / `<video>` 加载失败时用它换回规范路径重试一次。
 *
 * 已经规范化过的、非媒体地址原样返回（返回值和入参相同 = 调用方不必重试）。
 */
export function mediaFallback(value?: string | null): string {
  if (!value) return ''
  // 只处理「绝对地址里含 /media/<文件名>」的情况；相对路径本来就是规范键。
  const m = /^https?:\/\/[^/]+\/media\/([^/?#]+)(\?[^#]*)?$/.exec(value)
  if (!m) return value
  return `/media/${m[1]}${m[2] ?? ''}`
}

export async function downloadImageFile(url: string, name: string) {
  const fallback = mediaFallback(url).split(/[?#]/, 1)[0]
  // The media route can stream stored images on the same origin instead of
  // redirecting to object storage, where browsers can ignore `download`.
  const local = /^\/media\/[a-f\d-]{32,36}\.(png|jpe?g|webp|svg)$/i.test(fallback)
    ? `${fallback}?imagePixels=1`
    : ''
  let image: Blob | undefined
  for (const source of local ? [local, url] : [url]) {
    try {
      const response = await fetch(source)
      if (response.ok && response.headers.get('Content-Type')?.startsWith('image/')) {
        image = await response.blob()
        if (image.size) break
      }
    } catch {
      // A local media entry may be unavailable for an externally hosted image.
    }
  }
  if (!image?.size) throw new Error('图片下载失败')
  const format = image.type.split(';', 1)[0]?.split('/')[1] ?? ''
  const extension = format === 'jpeg' ? 'jpg' : format === 'svg+xml' ? 'svg' : format
  const filename = name.trim().replace(/\.(png|jpe?g|webp|gif|avif|svg|bmp)$/i, '') || 'image'
  const objectURL = URL.createObjectURL(image)
  const link = document.createElement('a')
  link.href = objectURL
  link.download = extension ? `${filename}.${extension}` : filename
  document.body.append(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(objectURL), 30_000)
}
