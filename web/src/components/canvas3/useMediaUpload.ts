/**
 * 素材节点的上传逻辑（图片 / 视频 / 音频三种共用）。
 *
 * 三条必须一起做到，少一条用户就会卡在「传不上去」：
 *
 *   1. **后端要的 MIME 必须和真实文件一致**。产物校验（dataType.ts 的
 *      isNodeOutput）会检查 `mimeType.startsWith('image/')`，写死 image/png
 *      传一张 jpg 进去，节点会显示「没有产物」而不是「传错了」。
 *   2. **上传失败要回滚输入框状态**，否则用户重选同一个文件不触发 change 事件。
 *   3. **边传边显示进度**，大视频传几十秒，没反馈等于卡死。
 */
import { ref, type Ref } from 'vue'
import { uploadMedia } from '@/api/workspace'
import { toast } from '@/composables/toast'
import { t } from '@/i18n'

export type MediaKind = 'image' | 'video' | 'audio'

const ACCEPT: Record<MediaKind, string> = {
  image: 'image/*',
  video: 'video/*',
  audio: 'audio/*',
}

/** 文件后缀 → MIME。浏览器给的 file.type 偶尔是空串（某些 mkv / heic）。 */
const FALLBACK_MIME: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  webp: 'image/webp',
  gif: 'image/gif',
  avif: 'image/avif',
  mp4: 'video/mp4',
  mov: 'video/quicktime',
  webm: 'video/webm',
  mkv: 'video/x-matroska',
  mp3: 'audio/mpeg',
  wav: 'audio/wav',
  m4a: 'audio/mp4',
  aac: 'audio/aac',
  ogg: 'audio/ogg',
}

export function mimeOf(file: File, kind: MediaKind): string {
  if (file.type && file.type.includes('/')) return file.type
  const ext = file.name.split('.').pop()?.toLowerCase() || ''
  return FALLBACK_MIME[ext] || `${kind}/octet-stream`
}

export function useMediaUpload(kind: MediaKind, onDone: (url: string, mimeType: string, file: File, duration?: number) => void) {
  const input: Ref<HTMLInputElement | null> = ref(null)
  const uploading = ref(false)
  const progress = ref(0)

  /**
   * 模板里给隐藏 input 用的函数 ref。
   *
   * 不能写 `ref="uploading.input"`：Vue 的字符串 ref 只认组件作用域里的顶层变量名，
   * 带点的路径不会被解析，结果 input 永远是 null、点上传毫无反应且不报错。
   */
  function setInput(el: unknown) {
    input.value = (el as HTMLInputElement | null) ?? null
  }

  function pick() {
    input.value?.click()
  }

  async function handle(file: File | undefined | null) {
    if (!file) return
    if (uploading.value) return
    uploading.value = true
    progress.value = 0
    try {
      // 进度是假的：uploadMedia 走的是 base64 单请求，拿不到真实进度。
      // 用一个缓动的假进度条表达「正在传」，比完全没反馈好得多。
      const ticker = setInterval(() => {
        progress.value = Math.min(90, progress.value + 7)
      }, 220)
      try {
        const { url, duration } = await uploadMedia(kind, file)
        progress.value = 100
        onDone(url, mimeOf(file, kind), file, duration)
      } finally {
        clearInterval(ticker)
      }
    } catch (err) {
      toast(err instanceof Error ? err.message : t('上传失败'), true)
    } finally {
      uploading.value = false
      progress.value = 0
    }
  }

  function onChange(event: Event) {
    const el = event.target as HTMLInputElement
    const file = el.files?.[0]
    // 先清空再传：否则用户想重传同一个文件时 change 不触发。
    el.value = ''
    void handle(file)
  }

  /** 直接把文件丢到节点上（拖拽）。 */
  function onDrop(event: DragEvent) {
    event.preventDefault()
    event.stopPropagation()
    void handle(event.dataTransfer?.files?.[0])
  }

  return { input, setInput, accept: ACCEPT[kind], uploading, progress, pick, onChange, onDrop, handle }
}
