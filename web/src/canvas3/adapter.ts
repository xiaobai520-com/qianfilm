/**
 * 后端 ⇄ vue-flow 的适配层（前端用 Toonflow 节点形状，后端只认 kind）。
 *
 * 后端（`domain.CanvasNode`）能存的字段是固定的：
 *   id / kind / x / y / width / height / groupId / title / data(任意 map)
 * Toonflow 的节点形状是：
 *   { type, position, data: { label, handles, outputs } }
 *
 * 于是 `data` 里直接装 Toonflow 的 `{label, handles, outputs}` —— 后端把它当
 * 自由 map 存回来，前端原样拿回去用，**不需要给每种节点加后端字段**：
 * 白模预演的相机参数、拉片的分段结果都塞在 data 里，后端只当 JSON blob。
 *
 * 必须显式映射的只有三件事：
 *   1. 类型：`type: remote-xxx` ⇄ `kind: text|image|video|...`（见 backend.ts）
 *   2. 坐标：后端绝对坐标 ⇄ vue-flow 相对父节点
 *   3. 分组：后端 groupId ⇄ vue-flow parentNode
 */
import type { Edge, Node } from '@vue-flow/core'
import type { Canvas, CanvasEdge, CanvasNode } from '@/types'
import { defOf, isGroupType, type NodeType } from './nodes'
import type { NodeData, NodeOutputs } from './dataType'
import { isNodeOutput } from './dataType'
import { fieldsToOutputs, outputsToFields, shapeOf, typeFromKind } from './backend'
import type { CanvasShot, ScriptScene, StoryboardVideoMode } from './storyboard'
import type { ImageAngleRequest } from './imageAngles'

export const GROUP_TYPE = 'canvasGroup'

/**
 * 后端不认 `remote-xxx` 这种 type，所以真实类型放在 data.tn 里带过去。
 * 这是一个不该被业务代码直接读的键 —— 请用 tnOf()。
 */
const TN_KEY = 'tn'
/** 素材节点的标记：不给运行按钮、不向用户要提示词。 */
export const READONLY_KEY = 'readonly'

export interface TimelineClip {
  id: string
  source: string
  start: number
  end: number
  speed: number
  volume: number
  holdStart?: number
  holdEnd?: number
  at?: number
}

export interface TimelineSubtitle {
  start: number
  end: number
  text: string
  hidden?: boolean
  style?: Partial<{
    font: string; size: number; color: string; bold: boolean; italic: boolean
    spacing: number; lineHeight: number; stroke: string; strokeWidth: number; strokeOpacity: number
    position: number; width: number; align: 'left' | 'center' | 'right'
  }>
}

export interface FlowNodeData extends NodeData {
  /** 画布 → 组件的事件桥（不参与序列化，装配节点时注入） */
  emit?: FlowNodeEmit
  /** 后端保存的最近一次节点执行状态。 */
  status?: string
  /** 运行中/失败状态，由 SSE 推来，不落库 */
  runtime?: {
    status?: string
    error?: string
    progress?: number
    /** 产生这条状态的后台任务 ID；节点「取消」按钮靠它找到要停的任务。 */
    jobId?: string
    /** 后端尚未提交到上游时才能取消；false 时隐藏取消入口。 */
    cancelable?: boolean
  }
  /** 素材节点：产物由用户提供，不跑模型 */
  readonly?: boolean
  canvasReadonly?: boolean
  directorSceneId?: string
  scriptScenes?: ScriptScene[]
  scriptMode?: StoryboardVideoMode
  shots?: CanvasShot[]
  storyboardGroup?: boolean
  selectedVideoSource?: string
  joinOrder?: string[]
  joinClips?: Array<{ source: string; start: number; end: number; speed: number; volume: number }>
  timeline?: { video: TimelineClip[]; audio: TimelineClip[] }
  timelineSubtitles?: TimelineSubtitle[]
  timelineAspect?: string
  timelineNotes?: Array<{ at: number; text: string }>
  videoMode?: 'reference' | 'frames'
  clipStart?: number
  clipEnd?: number
  /** 节点自己的生成参数（落在 data 里，后端原样保存） */
  prompt?: string
  model?: string
  voiceId?: string
  voiceCharacter?: string
  characterTemplate?: { id: string; name: string; description: string; prompt: string; image?: string }
  aiImageStage?: 'character' | 'scene' | 'storyboard'
  resolution?: string
  aspect?: string
  ratio?: string
  size?: string
  quality?: string
  imageAngleSource?: string
  imageElementSource?: string
  imageUpscaleSource?: string
  imageAnnotations?: import('@/types').ImageAnnotations
  imageEditMode?: 'region' | 'upscale'
  timelineDubbing?: boolean
  duration?: number
  /**
   * 自己上传的参考素材（`@` 引用用）。
   *
   * 每项 `{ name, url, kind }`：`name` 是提示词里 `@` 的那个词，
   * `kind` 为 image / video / audio。
   *
   * 和后端 `canvas.nodeRefs()` 读同一个键 —— 用户在提示词里写 `@人物形象图`，
   * 后端按名称绑定素材，视频参考图模式再按引用顺序编号。
   */
  refs?: Array<{ name: string; url: string; kind?: 'image' | 'video' | 'audio' }>
  /** 老画布遗留字段，只读展示用 */
  legacyType?: string
  legacyText?: string
  legacyRef?: string
}

export type FlowNode = Node<FlowNodeData>

export interface FlowNodeEmit {
  run: (id: string) => void
  recognizeTimelineSubtitles: (id: string) => void
  generateTimelineDubbing: (id: string, text: string, voiceId: string, addClip: (source: string) => boolean) => Promise<void>
  addTimelineMedia: (id: string, media: { kind: 'video' | 'audio'; url: string; label: string; mimeType: string }, addClip: (source: string) => boolean) => void
  connectTimelineMedia: (id: string, source: string, kind: 'video' | 'audio', addClip: (source: string) => boolean) => boolean
  pickTimelineMedia: (id: string, kind: 'video' | 'audio', from: 'library' | 'canvas', addClip: (source: string) => boolean) => void
  remove: (id: string) => void
  duplicate: (id: string) => void
  open: (id: string, url: string) => void
  dirty: (id: string) => void
  ungroup: (id: string) => void
  toggleFold: (id: string) => void
  history: (id: string) => void
  disconnectInputs: (id: string, edgeIds: ReadonlySet<string>, updateReferences: () => void) => boolean
  /** 打开画布 Agent，并把当前节点作为 @ 引用插入输入框。 */
  agent: (id: string, label?: string) => void
  /** 创建一个引用原图的图片生成节点来执行编辑。 */
  editImage: (id: string, prompt: string) => Promise<boolean>
  splitImage: (id: string, source: string) => void
  angleImage: (id: string, request: ImageAngleRequest) => Promise<boolean>
  /** 取消这个节点正在跑的后台任务。 */
  cancel: (id: string) => void
  placeStoryboard: (id: string, shots: CanvasShot[], mode: StoryboardVideoMode) => Promise<void>
  runStoryboard: (id: string) => void
  splitClip: (id: string, start: number, splitAt: number, end: number) => void
  /** 上传/选择素材后写回产物 */
  setOutput: (id: string, handleId: string, output: NodeOutputs[string]) => void
  /** 拉片/预演这类「打开工作台」的动作 */
  openTool: (id: string, tool: string) => void
  /** 三维导演台截图：上传图片并在源节点右侧创建图片节点，返回图片 URL 给节点预览。 */
  placeImages: (
    id: string,
    items: Array<{ file: File; label: string }>,
    signal: AbortSignal,
    onNode?: () => void,
  ) => Promise<Array<{ url: string; label: string }>>
  /** 三维导演台参考视频：上传 MP4 并在源节点右侧创建视频节点。 */
  placeVideos: (
    id: string,
    items: Array<{ file: File; label: string }>,
    signal: AbortSignal,
    onNode?: () => void,
  ) => Promise<Array<{ url: string; label: string }>>
  /** 视频节点分离音轨：上传 WAV 并在源节点右侧创建音频节点。 */
  placeAudios: (
    id: string,
    items: Array<{ file: File; label: string }>,
    signal: AbortSignal,
    onNode?: () => void,
  ) => Promise<Array<{ url: string; label: string }>>
  /** 分离结果中的音频和无声视频一起加入画布。 */
  placeSeparatedMedia: (
    id: string,
    audio: { url: string; label: string },
    video?: { url: string; label: string },
  ) => Promise<void>
  /**
   * 视频节点截帧：图片已经上传好，直接在源节点右侧铺图片节点。
   *
   * 上传放在节点里做（要显示截帧进度、也要能 toast 出具体错误）；
   * 这里只负责建节点，所以同步返回。
   */
  placeImageUrls: (
    id: string,
    items: Array<{ url: string; label: string; width?: number; height?: number }>,
  ) => void
}

/** 触发事件桥；桥不存在时静默（单测里裸渲染节点组件）。 */
export function fireNode(
  data: FlowNodeData | undefined,
  id: string,
  name: keyof FlowNodeEmit,
  ...args: unknown[]
): void {
  const fn = data?.emit?.[name] as ((...rest: unknown[]) => void) | undefined
  fn?.(id, ...args)
}

/**
 * 后端 → vue-flow。
 *
 * 父节点必须排在子节点前面：vue-flow 的 createGraphNodes 用
 * `nextNodes.find()` 找父节点，只能看到数组里靠前的元素。
 * Toonflow 为此打了 patch，我们不 patch，改在排序上规避。
 */
export function toFlow(canvas: Canvas | undefined | null): FlowNode[] {
  const src = canvas?.nodes || []
  const byId = new Map(src.map((n) => [n.id, n]))

  const depthCache = new Map<string, number>()
  const depthOf = (id: string, guard = new Set<string>()): number => {
    const cached = depthCache.get(id)
    if (cached !== undefined) return cached
    if (guard.has(id)) return 0
    guard.add(id)
    const parent = byId.get(id)?.groupId
    const d = parent && byId.has(parent) ? depthOf(parent, guard) + 1 : 0
    depthCache.set(id, d)
    return d
  }
  const ordered = [...src].sort((a, b) => depthOf(a.id) - depthOf(b.id))

  return ordered.map((n) => {
    const parent = n.groupId && byId.has(n.groupId) ? n.groupId : undefined
    let x = n.x
    let y = n.y
    if (parent) {
      const p = byId.get(parent)!
      x = n.x - p.x
      y = n.y - p.y
    }
    let group = parent
    const seen = new Set<string>([n.id])
    let hidden = false
    while (group && !seen.has(group)) {
      seen.add(group)
      const ancestor = byId.get(group)
      if (ancestor?.data?.collapsed === true) {
        hidden = true
        break
      }
      group = ancestor?.groupId
    }
    return { ...flowNodeOf(n, { x, y }, parent), ...(hidden ? { hidden } : {}) }
  })
}

/** 单个后端节点 → vue-flow 节点（新建/复制时也复用，保证两条路一致）。 */
export function flowNodeOf(
  n: CanvasNode,
  position: { x: number; y: number },
  parent?: string,
): FlowNode {
  const type = resolveType(n)
  const def = defOf(type)
  const data = (n.data || {}) as NodeData & Record<string, unknown>

  // handles 以注册表为准：后端的旧 data 里可能没有 handles（老数据），
  // 这时必须补上，否则节点渲染出来一个端口都没有，用户以为「连不上」。
  const handles = Array.isArray(data.handles) && data.handles.length ? data.handles : def?.handles ?? []

  // Worker results use the media/text fields. Overlay them for the node's
  // declared outputs so a reload cannot revive an older saved thumbnail.
  const outputs: NodeOutputs = {}
  for (const [key, value] of Object.entries(data.outputs || {})) {
    if (isNodeOutput(value)) outputs[key] = value
  }
  const fields = fieldsToOutputs(n)
  for (const handle of def?.handles ?? []) {
    const output = fields[handle.id]
    if (handle.type === 'source' && output) outputs[handle.id] = output
  }

  const shape = shapeOf(type)
  /**
   * 旧画布里的 `width` 是当时节点的默认宽度（文本 300 / 图片 320 / 视频 340…）。
   * libtv 的节点实际尺寸更大（文本 350×350、图片/视频 622×350），
   * 如果继续沿用旧默认宽度，看起来会像一堆小卡片。这里只忽略「旧默认宽度」，
   * 用户手改过的其它宽度仍然保留。
   */
  const legacyWidths: Record<string, number[]> = {
    'remote-textNode': [284, 300],
    'remote-imageNode': [284, 320, 622],
    'remote-videoNode': [504, 340, 622],
    'remote-audioNode': [320],
    'remote-imageGenerationNode': [320, 350, 400, 504, 622],
    'remote-videoGenerationNode': [340, 504, 622],
    'remote-audioGenerationNode': [320, 504, 622],
    'remote-frameAnalysisNode': [360, 504],
    'remote-director3dNode': [380, 504, 622],
    'remote-videoTimelineNode': [300, 622, 1080],
  }
  // 视频节点刚改过一次高度（350 → 420），旧保存里已有的默认高度也要迁移。
  const legacyHeights: Record<string, number[]> = {
    'remote-videoNode': [284, 350],
    'remote-videoGenerationNode': [284, 350],
    'remote-imageNode': [350],
    'remote-imageGenerationNode': [350],
    'remote-videoTimelineNode': [270, 350, 750],
  }
  const legacy = n.width ? (legacyWidths[type] || []).includes(n.width) : false
  const legacyH = n.height ? (legacyHeights[type] || []).includes(n.height) : false
  const width = (n.width && !legacy ? n.width : def?.width) || n.width || 300
  // 音频卡沿用紧凑高度，兼容以前保存的高卡片。
  const useSavedHeight = shape.kind !== 'audio' && n.height && !legacyH
  const height = (useSavedHeight ? n.height : def?.height) || n.height || 220

  return {
    id: n.id,
    type,
    position,
    ...(parent ? { parentNode: parent, expandParent: false } : {}),
    style: {
      width: `${width}px`,
      ...(type !== 'canvasGroup' || n.height ? { height: `${height}px` } : {}),
    },
    data: {
      ...data,
      label: type === 'remote-videoTimelineNode' && ['合成', '视频合成'].includes(n.title || data.label || '')
        ? '多轨剪辑' : n.title || data.label || def?.label || '节点',
      handles,
      outputs,
      readonly: shape.readonly,
      ...(n.type && !n.kind ? { legacyType: n.type, legacyText: n.text, legacyRef: n.ref } : {}),
    } as FlowNodeData,
  }
}

/**
 * 推断节点类型。
 *
 * 优先级：data.tn（canvas3 自己写的）→ 前端 type 已是 remote-xxx → kind 兜底。
 * 四代数据都要能读：1 代 `type: note|asset|shot`、2 代 `kind`、3 代 `type: remote-xxx`、
 * 4 代 `kind + data.tn`。老画布一存就打不开是最伤的场景，所以这里全量兜底。
 */
export function resolveType(n: CanvasNode): NodeType {
  const tn = (n.data as Record<string, unknown> | undefined)?.[TN_KEY]
  if (tn === 'remote-videoMergeNode' || String(n.kind) === 'merge') return 'remote-videoTimelineNode'
  if (typeof tn === 'string' && defOf(tn)) return tn as NodeType

  if (n.type && isGroupType(n.type)) return GROUP_TYPE
  if (n.type && n.type.startsWith('remote-') && defOf(n.type)) return n.type as NodeType
  if (n.kind === 'group') return GROUP_TYPE

  const readonly = (n.data as Record<string, unknown> | undefined)?.[READONLY_KEY] === true
  const mapped = typeFromKind(n.kind, readonly)
  if (mapped) return mapped

  // 1 代卡片：当只读便签处理
  if (n.type === 'note' || n.type === 'asset' || n.type === 'shot') return 'remote-textNode'
  return 'remote-textNode'
}

/** 后端连线 → vue-flow 边。端口 id 直接用 handle id（in / text / image…）。 */
export function edgesToFlow(canvas: Canvas | undefined | null): Edge[] {
  const timelineNodes = new Set((canvas?.nodes || []).filter((node) => resolveType(node) === 'remote-videoTimelineNode').map((node) => node.id))
  return (canvas?.edges || []).map((edge) => {
    const mapped = edgeOf(edge)
    if (timelineNodes.has(edge.to)) mapped.targetHandle = 'in'
    return mapped
  })
}

export function edgeOf(e: CanvasEdge): Edge {
  return {
    id: e.id || `e_${e.from}_${e.to}`,
    source: e.from,
    target: e.to,
    sourceHandle: barePort(e.fromPort),
    targetHandle: barePort(e.toPort),
    type: 'qi-edge',
    ...(e.label ? { label: e.label } : {}),
  }
}

/** `out-image` / `in-image` → `image`。老数据里两种写法都有。 */
function barePort(port: string | undefined): string | undefined {
  if (!port) return undefined
  return port.replace(/^(out|in)-/, '')
}

/**
 * vue-flow → 后端。
 *
 * 只写后端 struct 里有的字段 —— 未声明字段会被 JSON 反序列化静默丢弃，
 * 悄悄丢数据比报错更难查。节点的业务字段全部塞进 `data`（后端当 map 存），
 * 其中 `data.tn` 记住真实类型、`data.outputs` 记住 Toonflow 产物。
 */
export function fromFlow(
  nodes: FlowNode[],
  edges: Edge[],
  viewport: { x: number; y: number; zoom: number },
): Canvas {
  const byId = new Map(nodes.map((n) => [n.id, n]))

  const absolute = (n: FlowNode): { x: number; y: number } => {
    let x = n.position.x
    let y = n.position.y
    const guard = new Set<string>([n.id])
    let pid = n.parentNode as string | undefined
    while (pid) {
      if (guard.has(pid)) break
      guard.add(pid)
      const p = byId.get(pid)
      if (!p) break
      x += p.position.x
      y += p.position.y
      pid = p.parentNode as string | undefined
    }
    return { x: Math.round(x), y: Math.round(y) }
  }

  const outNodes: CanvasNode[] = nodes.map((n) => {
    const abs = absolute(n)
    const data = (n.data || {}) as FlowNodeData
    const style = (typeof n.style === 'object' && n.style ? n.style : {}) as Record<string, string>
    const w = parseInt(String(style.width || ''), 10)
    const h = parseInt(String(style.height || ''), 10)

    // data 里剔除运行时字段：emit 是函数会被 JSON.stringify 丢掉，
    // 但 runtime 会被存下来，重开画布时显示成「卡在运行中」。
    const { emit: _emit, runtime: _runtime, canvasReadonly: _canvasReadonly, legacyType, legacyText, legacyRef, ...persist } = data
    void _emit
    void _runtime
    void _canvasReadonly

    if (legacyType) {
      // 1 代卡片原样存回去，绝不擅自升级成 2 代（会丢掉 asset/shot 引用）。
      return {
        id: n.id,
        type: legacyType as 'note' | 'asset' | 'shot',
        x: abs.x,
        y: abs.y,
        title: data.label || '',
        ...(legacyType === 'note' ? { text: legacyText || '' } : { ref: legacyRef || '' }),
        ...(Number.isFinite(w) && w > 0 ? { width: w } : {}),
        ...(Number.isFinite(h) && h > 0 ? { height: h } : {}),
        ...(n.parentNode ? { groupId: String(n.parentNode) } : {}),
      } as CanvasNode
    }

    const type = String(n.type || 'remote-textNode')
    const shape = shapeOf(type)

    return {
      id: n.id,
      kind: shape.kind,
      x: abs.x,
      y: abs.y,
      title: data.label || defOf(type)?.label || '',
      data: {
        ...persist,
        [TN_KEY]: type,
        [READONLY_KEY]: shape.readonly,
        ...outputsToFields(data.outputs),
      } as Record<string, unknown>,
      ...(Number.isFinite(w) && w > 0 ? { width: w } : {}),
      ...(Number.isFinite(h) && h > 0 ? { height: h } : {}),
      ...(n.parentNode ? { groupId: String(n.parentNode) } : {}),
    } as CanvasNode
  })

  const outEdges: CanvasEdge[] = edges.map((e) => ({
    id: e.id,
    from: e.source,
    to: e.target,
    fromPort: e.sourceHandle ? `out-${e.sourceHandle}` : '',
    toPort: e.targetHandle ? `in-${e.targetHandle}` : '',
  }))

  return { nodes: outNodes, edges: outEdges, viewport }
}

/** 分组框尺寸（新建分组时用）。 */
export function groupDefaultSize(): { width: number; height: number } {
  return { width: defOf(GROUP_TYPE)?.width ?? 480, height: defOf(GROUP_TYPE)?.height ?? 320 }
}

/** 新建节点：给一份带 handles/outputs 的空 data。 */
export function emptyData(type: NodeType, label?: string): FlowNodeData {
  const def = defOf(type)
  const shape = shapeOf(type)
  return {
    label: label || def?.label || '节点',
    handles: def?.handles ?? [],
    outputs: defaultOutputs(type),
    readonly: shape.readonly,
  }
}

/** 各类节点的默认产物槽位（让节点一建出来就能显示「空」而不是报错）。 */
export function defaultOutputs(type: NodeType): NodeOutputs {
  switch (type) {
    case 'remote-textNode':
      return { text: { dataType: 'STRING', value: '' } }
    case 'remote-imageNode':
    case 'remote-imageGenerationNode':
      return { image: { dataType: 'IMAGE', value: { url: '', mimeType: '' } } }
    case 'remote-videoNode':
    case 'remote-videoGenerationNode':
      return { video: { dataType: 'VIDEO', value: { url: '', mimeType: '' } } }
    case 'remote-audioNode':
    case 'remote-audioGenerationNode':
      return { audio: { dataType: 'AUDIO', value: { url: '', mimeType: '' } } }
    default:
      return {}
  }
}

/** 是否分组（模板里判断用）。 */
export function isGroup(node: FlowNode | undefined): boolean {
  return isGroupType(node?.type)
}

/** 读节点真实类型（模板里已知 type，这个给「只有 node 对象」的地方用）。 */
export function tnOf(node: FlowNode | undefined): string {
  return String(node?.type || '')
}
