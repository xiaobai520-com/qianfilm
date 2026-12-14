/**
 * 视频节点「截帧」：把播放器当前画面截成图片，铺成画布上的图片节点。
 *
 * 为什么单独抽成 composable：
 *   - 素材视频节点和视频生成节点都要这个按钮，逻辑完全一样；
 *   - 截帧必须走 `captureFrame`（同源回源），不能直接 drawImage 页面里的
 *     CDN `<video>`，否则 canvas 会被跨域污染；
 *   - 上传失败要在节点旁给出具体原因，不能静默。
 */
import { ref, type Ref } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import { captureFrame, formatSeconds } from '@/canvas3/frameDetect'
import { uploadMedia } from '@/api/workspace'
import { toast } from '@/composables/toast'
import { t } from '@/i18n'

export function useFrameCapture(
  props: NodeProps<FlowNodeData>,
  video: Ref<HTMLVideoElement | null>,
  source: () => string,
  label: () => string,
) {
  const capturing = ref(false)

  async function capture(): Promise<void> {
    if (capturing.value) return
    const url = source()
    if (!url) return
    capturing.value = true
    try {
      // 用户拖到哪一帧就截哪一帧；还没加载元数据时落到第 0 秒。
      const at = video.value && Number.isFinite(video.value.currentTime) ? video.value.currentTime : 0
      const frame = await captureFrame(url, at, { maxWidth: 1920 })
      const millis = Math.max(0, Math.round(frame.time * 1000))
      const file = new File([frame.blob], `frame-${millis}ms.jpg`, { type: 'image/jpeg' })
      const { url: uploaded } = await uploadMedia('image', file)

      const base = label().replace(/\.(mp4|mov|webm|m4v)$/i, '').trim()
      fireNode(props.data, props.id, 'placeImageUrls', [
        {
          url: uploaded,
          label: `${base || t('视频')} · ${formatSeconds(frame.time)}`,
          width: frame.width,
          height: frame.height,
        },
      ])
      toast(t('已截取当前画面，右侧生成图片节点'))
    } catch (err) {
      toast(err instanceof Error ? err.message : t('截帧失败，请重试'), true)
    } finally {
      capturing.value = false
    }
  }

  return { capturing, capture }
}