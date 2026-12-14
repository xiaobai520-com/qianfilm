/**
 * 图片查看器状态，对应原项目 public/image-viewer.js。
 *
 * 原版是一个挂在 document 上的委托监听：
 *   document.addEventListener('click', e => {
 *     const node = e.target.closest('[data-preview-image]')
 *     if (!node) return
 *     e.preventDefault()
 *     open(node.dataset.previewImage, node.dataset.previewTitle || node.querySelector('img')?.alt, node)
 *   })
 *
 * Vue 里没必要保留字符串 data-* 属性（拼错不会报错、ts 也查不出来），
 * 但**必须保留原版那条「任意位置声明即可预览」的语义**：
 * 卡片封面、详情主图、造型缩略图、历史图，只要写了 `data-preview-image` 就能点，
 * 不必在每个组件里各写一遍 click 处理。所以这里仍然用委托，
 * 由 <ImageViewer> 在挂载时装一次监听。
 *
 * 与 dialog.ts 分开是因为语义不同：
 *   dialog.ts 走的是**唯一**的 #dialog 容器，一次只能开一个，且会与业务弹窗抢位置；
 *   图片预览是覆盖全屏的独立层，可以叠在业务弹窗之上（点详情里的主图就是这种场景）。
 */

import { reactive } from 'vue'

export interface PreviewRequest {
  /** 已解析成绝对地址的图片 URL */
  url: string
  /** 标题：优先 data-preview-title，其次 img 的 alt */
  title: string
  /** 触发元素，关闭后把焦点还回去 */
  opener: HTMLElement | null
}

export const previewState = reactive<{
  open: boolean
  url: string
  title: string
  opener: HTMLElement | null
}>({
  open: false,
  url: '',
  title: '',
  opener: null,
})

/**
 * 打开预览。
 *
 * 原版（image-viewer.js:44）有一道同源限制：`if (target.origin !== location.origin) return`。
 * 那是因为原项目前后端一体，媒体就挂在同一个 origin 的 /media 下。
 * **v2 不能照抄**：后端 middleware/mediaurl.go::RewriteJSON 会把 `/media/x.jpg`
 * 改写成 COS/OSS 的公网绝对地址（如 https://xxx.cos.ap-guangzhou.myqcloud.com/media/x.jpg），
 * 于是每个真实图片都是跨域的，照抄等于预览功能永远打不开。
 *
 * 安全边界改成「协议白名单」：
 *   - http/https：我们的媒体都在这里（COS/OSS/自建），显示图片无风险；
 *   - blob：本地上传前预览；
 *   - data:image/...：内联小图。
 * `javascript:` 这类能执行脚本的协议必须挡住 —— img.src 虽然不执行，
 * 但 download 链接 href 会，所以统一下白名单最省心。
 */
const SAFE_PROTOCOLS = new Set(['http:', 'https:', 'blob:'])

export function openPreview(url: string, title = '', opener: HTMLElement | null = null) {
  if (!url) return
  let target: URL
  try {
    target = new URL(url, location.href)
  } catch {
    return
  }
  if (target.protocol === 'data:') {
    if (!/^data:image\//i.test(url)) return
  } else if (!SAFE_PROTOCOLS.has(target.protocol)) {
    return
  }
  previewState.url = target.href
  previewState.title = title || ''
  previewState.opener = opener
  previewState.open = true
}

export function closePreview() {
  previewState.open = false
}

/**
 * 全局委托：任何带 `data-preview-image` 的元素被点击都会开预览。
 *
 * 用捕获阶段（capture: true）而不是冒泡：详情弹窗里的图外面套着按钮壳时，
 * 冒泡阶段业务监听可能先 stopPropagation，预览就静默失效。捕获阶段先拿到点击。
 *
 * 但**不能 stopPropagation**：原版（image-viewer.js:29）也只 preventDefault。
 * 捕获阶段一旦停掉传播，目标元素自己的监听器就永远不会执行 ——
 * 图若嵌在「选中这一套造型」这类按钮里，点了图会只开预览、切造型失效。
 * 只 preventDefault 是安全的：它只拦默认行为（比如 <a download> 直接下载），
 * 不影响任何 JS 监听。
 *
 * @returns 卸载函数，交给组件 onUnmounted 调用。
 */
export function bindPreviewDelegate(): () => void {
  const handler = (event: MouseEvent) => {
    const target = event.target as HTMLElement | null
    const node = target?.closest?.('[data-preview-image]') as HTMLElement | null
    if (!node) return
    const url = node.dataset.previewImage || ''
    if (!url) return
    // 原版就是 preventDefault：图片若包在 <a download> 里，不能让浏览器直接下载
    event.preventDefault()
    const title = node.dataset.previewTitle || node.querySelector('img')?.alt || ''
    openPreview(url, title, node)
  }
  document.addEventListener('click', handler, true)
  return () => document.removeEventListener('click', handler, true)
}
