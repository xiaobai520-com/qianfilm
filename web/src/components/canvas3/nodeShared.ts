/**
 * 节点内容组件的公共小工具。
 *
 * 所有节点组件都按同一套约定写，才能保证「选中一个节点，各部分都对得上」：
 *
 *   1. 参数一律从 `props.data` 里读写（后端把 data 当自由 map 存，不校验键）；
 *   2. 写完立刻 `fireNode(..., 'dirty')` —— 只改 data 不标脏，用户改完刷新就丢；
 *   3. 产物只认 `data.outputs[port]`，不认后端字段（后端字段是给后端读的，见 backend.ts）。
 */
import { computed, type WritableComputedRef } from 'vue'
import { useVueFlow, type NodeProps } from '@vue-flow/core'
import { fireNode, type FlowNodeData } from '@/canvas3/adapter'
import type { NodeOutput, NodeOutputs } from '@/canvas3/dataType'
import { mediaUrl } from '@/utils/media'

/** 与后端按 Unicode 字符计数的口径一致。 */
export function canvasCharacterCount(value: string): number {
  return [...value].length
}

/**
 * 视频生成模式（存在节点 data 上，后端 canvas.ResolveRun 读同一组键）。
 *
 *   frames    首尾帧：firstFrame / lastFrame
 *   reference 参考模式：referenceImages / referenceVideos / referenceAudios
 */
export interface VideoConfig {
  mode: 'frames' | 'reference'
  firstFrame: string
  lastFrame: string
  referenceImages: string[]
  referenceVideos: string[]
  referenceAudios: string[]
}

/** 一个 data 字段的双向绑定（带标脏）。 */
export function useField<K extends keyof FlowNodeData>(
  props: NodeProps<FlowNodeData>,
  key: K,
): WritableComputedRef<FlowNodeData[K]> {
  return computed({
    get: () => props.data[key],
    set: (value) => {
      ;(props.data as Record<string, unknown>)[key as string] = value
      fireNode(props.data, props.id, 'dirty')
    },
  }) as WritableComputedRef<FlowNodeData[K]>
}

/** 字符串字段（模板里 v-model 用）。 */
export function useStr(props: NodeProps<FlowNodeData>, key: string): WritableComputedRef<string> {
  return computed({
    get: () => String((props.data as Record<string, unknown>)[key] ?? ''),
    set: (value: string) => {
      ;(props.data as Record<string, unknown>)[key] = value
      fireNode(props.data, props.id, 'dirty')
    },
  })
}

/** 数字字段。 */
export function useNum(props: NodeProps<FlowNodeData>, key: string, fallback: number): WritableComputedRef<number> {
  return computed({
    get: () => {
      const raw = (props.data as Record<string, unknown>)[key]
      return typeof raw === 'number' && Number.isFinite(raw) ? raw : fallback
    },
    set: (value: number) => {
      ;(props.data as Record<string, unknown>)[key] = Number.isFinite(value) ? value : fallback
      fireNode(props.data, props.id, 'dirty')
    },
  })
}

/** 取某个端口的产物（没有 / 类型不符返回 undefined）。 */
export function outOf(props: NodeProps<FlowNodeData>, port: string): NodeOutput | undefined {
  return props.data.outputs?.[port]
}

/** 取某个端口的媒体地址（已转成可直接放进 src 的路径）。 */
export function mediaOf(props: NodeProps<FlowNodeData>, port: string): string {
  const out = outOf(props, port)
  if (!out || out.dataType === 'STRING') return ''
  return mediaUrl((out.value as { url?: string }).url || '')
}

/**
 * 按真实媒体宽高算节点显示尺寸。
 *
 * 画布节点不能写死成 16:9：生成 9:16 / 1:1 时会被裁掉。这里把媒体完整
 * 装进 560×520 的显示区，再算上卡片的内边距和边框。
 */
export function fitMediaNodeSize(
  width: number,
  height: number,
  maxWidth = 560,
  maxHeight = 520,
  padding = 26,
): { width: number; height: number } | null {
  const w = Number(width)
  const h = Number(height)
  if (!Number.isFinite(w) || !Number.isFinite(h) || w <= 0 || h <= 0) return null
  const aspect = w / h
  let displayWidth = maxWidth
  let displayHeight = displayWidth / aspect
  if (displayHeight > maxHeight) {
    displayHeight = maxHeight
    displayWidth = displayHeight * aspect
  }
  return {
    width: Math.round(displayWidth + padding),
    height: Math.round(displayHeight + padding),
  }
}

/** 图片加载后更新 Vue Flow 的节点尺寸，端口会随卡片一起移动。 */
export function useImageNodeFit(nodeId: string) {
  const { findNode, updateNode } = useVueFlow()

  return (event: Event) => {
    const image = event.currentTarget as HTMLImageElement
    const size = fitMediaNodeSize(image.naturalWidth, image.naturalHeight)
    const node = findNode(nodeId)
    if (!size || !node) return

    // 为极宽或极窄的图片保留可操作的卡片面积。
    const width = `${Math.max(146, size.width)}px`
    const height = `${Math.max(146, size.height)}px`
    const style = typeof node.style === 'object' && node.style ? node.style : {}
    if (style.width === width && style.height === height) return
    updateNode(nodeId, { style: { ...style, width, height } })
  }
}

/** Video nodes use the reference canvas' compact 320px media column. */
export function fitVideoNodeSize(
  width: number,
  height: number,
  ratio = '16:9',
  nodeWidth = 320,
): { width: number; height: number } {
  const measured = Number(width) > 0 && Number(height) > 0 ? Number(width) / Number(height) : 0
  const match = String(ratio || '').match(/^(\d+(?:\.\d+)?)\s*:\s*(\d+(?:\.\d+)?)$/)
  const selected = match ? Number(match[1]) / Number(match[2]) : 16 / 9
  const aspect = selected > 0 ? selected : measured > 0 ? measured : 16 / 9
  return {
    width: nodeWidth,
    height: Math.max(120, Math.round(nodeWidth / aspect)),
  }
}

/** 取某个端口的文本。 */
export function textOf(props: NodeProps<FlowNodeData>, port = 'text'): string {
  const out = outOf(props, port)
  return out && out.dataType === 'STRING' ? out.value : ''
}

/**
 * 写入产物。
 *
 * 走主页面的事件桥而不是直接改 data：产物写回同时要更新「后端字段」（imageUrl 之类）
 * 并标脏，两边字段必须一起动，改漏一个就出现「节点显示有图、后端说没有」。
 */
export function emitOutput(props: NodeProps<FlowNodeData>, port: string, output: NodeOutputs[string]): void {
  fireNode(props.data, props.id, 'setOutput', port, output)
}

/** 按 MIME 造一个媒体产物。 */
export function mediaOutput(dataType: 'IMAGE' | 'VIDEO' | 'AUDIO' | 'FILE', url: string, mimeType: string): NodeOutput {
  return { dataType, value: { url, mimeType } } as NodeOutput
}

/** 媒体节点空态文案（每种节点说清「这一步该干什么」）。 */
export function emptyHint(type: string): string {
  switch (type) {
    case 'remote-imageNode':
      return '拖一张图进来，或点上传'
    case 'remote-videoNode':
      return '拖一条片子进来，或点上传'
    case 'remote-audioNode':
      return '拖一段音频进来，或点上传'
    case 'remote-imageGenerationNode':
      return '写提示词，点右下角生成'
    case 'remote-videoGenerationNode':
      return '写提示词（可接图和文本），点生成'
    case 'remote-audioGenerationNode':
      return '写台词，点生成'
    case 'remote-textNode':
      return '点「编辑」写正文，或在下面写提示词让 AI 写'
    case 'remote-frameAnalysisNode':
      return '把视频节点连到左边'
    case 'remote-director3dNode':
      return '打开导演台摆机位'
    case 'remote-trumanMap':
      return '打开预演台排剧本'
  }
  return ''
}

/** 文件大小 → 人读文本（媒体节点的角标）。 */
export function sizeText(bytes: number | undefined): string {
  if (!bytes || bytes <= 0) return ''
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`
}
