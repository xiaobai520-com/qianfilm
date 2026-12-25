/**
 * Toonflow 节点类型 ⇄ 后端 kind 的映射。
 *
 * 这是整个 canvas3 里唯一一处「为了兼容旧后端而做的妥协」，所以单独一个文件，
 * 让妥协被关在这里、不渗进画布逻辑。
 *
 * 为什么要妥协：后端的执行链（quote → worker → SSE 写回）只认 8 个 kind，
 * 用户要的是「只保留旧的积分计费，其余全按 Toonflow」。于是画布上跑 Toonflow 的
 * 10 类节点，落库时记成后端认识的能力：
 *
 *   remote-textNode            → text    （活体，能运行、按 token 计价）
 *   remote-imageGenerationNode → image   （活体，按次计价）
 *   remote-videoGenerationNode → video   （活体，按秒计价）
 *   remote-audioGenerationNode → audio   （活体，但后端已停用 TTS，见下）
 *   remote-imageNode           → image   ＋ data.readonly = true
 *   remote-videoNode           → video   ＋ data.readonly = true
 *   remote-audioNode           → audio   ＋ data.readonly = true
 *   remote-frameAnalysisNode   → tool
 *   remote-director3dNode      → tool
 *   remote-trumanMap           → tool
 *   canvasGroup                → group
 *
 * `readonly` 是关键：素材节点也要能「跑」，但素材节点的运行语义是「我上传/
 * 接进来的那份东西」，不是「让模型再画一张」。带上 readonly 后后端的
 * CheckRunnable 不会向用户要提示词，前端也不会给它画运行按钮。
 *
 * 真实类型存在 `data.tn`（后端把 data 当自由 map 存，不校验键），
 * 读回来优先认它 —— 这样即使后端将来再加 kind，也不用迁移老数据。
 */
import type { CanvasNode } from '@/types'
import type { NodeType } from './nodes'
import type { NodeOutputs } from './dataType'

/** 后端认得、且会真正调用模型的 kind。 */
export type LiveKind = 'text' | 'image' | 'video' | 'audio'

/** 后端认得、但不会调模型的结构/工具 kind。 */
export type DeadKind = 'group' | 'tool'

export interface BackendShape {
  kind: LiveKind | DeadKind | 'script' | 'shot-breakdown' | 'clip' | 'timeline' | 'style' | 'video-switch'
  /** 素材节点：产物是用户塞进来的，不向模型要提示词。 */
  readonly: boolean
}

const SHAPE: Record<NodeType, BackendShape> = {
  'remote-textNode': { kind: 'text', readonly: false },
  'remote-imageGenerationNode': { kind: 'image', readonly: false },
  'remote-videoGenerationNode': { kind: 'video', readonly: false },
  // 后端 2026-11-25 恢复了画布 TTS（`CheckRunnable` 不再对 speech 直接 409，
  // `ResolveRun` 会补默认音色）。`CustomVoiceEnabled` 现在只影响「视频成片
  // 要不要后期补配音」，与这个节点无关 —— 它是独立的 TTS 产出。
  'remote-audioGenerationNode': { kind: 'audio', readonly: false },
  'remote-scriptNode': { kind: 'script', readonly: true },
  'remote-shotBreakdownNode': { kind: 'shot-breakdown', readonly: false },
  'remote-styleNode': { kind: 'style', readonly: true },
  'remote-videoSwitchNode': { kind: 'video-switch', readonly: true },
  'remote-videoClipNode': { kind: 'clip', readonly: false },
  'remote-videoTimelineNode': { kind: 'timeline', readonly: false },

  'remote-imageNode': { kind: 'image', readonly: true },
  'remote-videoNode': { kind: 'video', readonly: true },
  'remote-audioNode': { kind: 'audio', readonly: true },

  'remote-frameAnalysisNode': { kind: 'tool', readonly: true },
  'remote-director3dNode': { kind: 'tool', readonly: true },
  'remote-trumanMap': { kind: 'tool', readonly: true },

  canvasGroup: { kind: 'group', readonly: true },
}

export function shapeOf(type: string): BackendShape {
  return SHAPE[type as NodeType] ?? { kind: 'tool', readonly: true }
}

/** 后端 kind → Toonflow 类型（老数据没有 data.tn 时的兜底）。 */
export function typeFromKind(kind: string | undefined, readonly: boolean): NodeType | null {
  switch (kind) {
    case 'text':
      return 'remote-textNode'
    case 'image':
    case 'imageEdit':
    case 'storyboard':
    case 'cover':
      return readonly ? 'remote-imageNode' : 'remote-imageGenerationNode'
    case 'video':
      return readonly ? 'remote-videoNode' : 'remote-videoGenerationNode'
    case 'timeline': return 'remote-videoTimelineNode'
    case 'clip': return 'remote-videoClipNode'
    case 'video-switch': return 'remote-videoSwitchNode'
    case 'style': return 'remote-styleNode'
    case 'script': return 'remote-scriptNode'
    case 'shot-breakdown': return 'remote-shotBreakdownNode'
    case 'audio':
      return readonly ? 'remote-audioNode' : 'remote-audioGenerationNode'
    case 'group':
      return 'canvasGroup'
    case 'tool':
      return 'remote-frameAnalysisNode'
  }
  return null
}

// ---------- 产物 ⇄ 后端字段 ----------

/**
 * 产物 → 后端字段。
 *
 * 后端 worker 只往 `data.text / imageUrl / videoUrl / audioUrl` 写字
 * （见 server/internal/worker/finish.go 的 applyCanvasNodeResult），
 * 而 Toonflow 的节点读 `data.outputs`。两边都要，所以双写：
 * outputs 给前端渲染，后端字段给后端自己读上游。
 */
export function outputsToFields(outputs: NodeOutputs | undefined): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const [port, item] of Object.entries(outputs || {})) {
    if (!item) continue
    if (item.dataType === 'STRING') {
      // text 端口写 text；其它文本类端口（将来可能有）都不覆盖 text
      if (port === 'text') out.text = item.value
      continue
    }
    const url = (item.value as { url?: string }).url || ''
    if (!url) continue
    if (item.dataType === 'IMAGE' || item.dataType === 'MASK') out.imageUrl = url
    else if (item.dataType === 'VIDEO') out.videoUrl = url
    else if (item.dataType === 'AUDIO') out.audioUrl = url
  }
  return out
}

/**
 * 后端字段 → 产物（仅在 outputs 为空时用）。
 *
 * 典型场景：用户在 canvas2 里跑过一个图片节点，升级到 canvas3 后打开 ——
 * data 里只有 imageUrl，没有 outputs，节点就显示「没有产物」。
 * 素材（mimeType）按节点能力推断，不从 URL 猜后缀：猜错会让下游校验失败。
 */
export function fieldsToOutputs(n: { kind?: CanvasNode['kind']; data?: object }): NodeOutputs {
  const d = (n.data || {}) as Record<string, unknown>
  const out: NodeOutputs = {}
  const text = typeof d.text === 'string' ? d.text : ''
  const image = typeof d.imageUrl === 'string' ? d.imageUrl : ''
  const video = typeof d.videoUrl === 'string' ? d.videoUrl : ''
  const audio = typeof d.audioUrl === 'string' ? d.audioUrl : ''

  if (text && (n.kind === 'text' || n.kind === 'script' || n.kind === 'shot-breakdown' || n.kind === 'style')) {
    out.text = { dataType: 'STRING', value: text }
  }
  if (image) out.image = { dataType: 'IMAGE', value: { url: image, mimeType: 'image/png' } }
  if (video) out.video = { dataType: 'VIDEO', value: { url: video, mimeType: 'video/mp4' } }
  if (audio) out.audio = { dataType: 'AUDIO', value: { url: audio, mimeType: 'audio/mpeg' } }
  return out
}

/** 产物里的文本（上游提示词参考用）。 */
export function textOf(outputs: NodeOutputs | undefined): string {
  const v = outputs?.text
  return v && v.dataType === 'STRING' ? v.value : ''
}
