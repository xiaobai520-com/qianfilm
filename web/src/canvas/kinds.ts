/**
 * 2 代画布节点种类表。
 *
 * 这里的 out / in 必须与后端 `server/internal/canvas/canvas.go` 的 NodePorts
 * **完全一致**：前端据此决定「从这种口能建什么节点」「这条线能不能接」，
 * 后端据此解析上游素材。两边一旦不一致，用户能画出后端解析不出输入的线
 * （表现为「连上了、但生成时一张参考图都没有」）。
 *
 * 【2026-11-20 已移除 audio（配音）节点】
 * 用户要求「自定义音色都去掉、只用视频模型自带的声音、不要合成声音」，
 * 配音节点整块就是「写台词 → 调语音模型合成」，所以整类节点下线：
 * KIND_META 里不再有 audio，菜单/拖线建节点都不会再产出它。
 *
 * 老画布里的 audio 节点仍然存在数据库里（不删用户数据），
 * 由 CanvasNodeCard 的 legacy 分支渲染成「已停用的配音节点」提示卡 ——
 * 不能让它变成一张空白卡，那看起来像画布坏了。
 */
import type { CanvasNode, CanvasNodeData, CanvasNodeKind } from '@/types'

export type PortType = 'text' | 'image' | 'video' | 'audio'

/**
 * 上游描述文本的固定前缀，必须与后端 `canvas.descLabelImage` 等**逐字一致**。
 *
 * 用户点「用上游内容填充」之后，这段文字会整段写进本节点的 prompt；
 * 执行时后端靠「本节点 prompt 是否包含它」来去重。前缀只要差一个字，
 * 同一段描述就会被拼两遍 —— 模型会当成两个不同的场景要求，
 * 产出的人物/构图会来回跳。
 */
export const UPSTREAM_DESC_LABEL = {
  image: '上游图片的画面描述',
  video: '上游镜头的画面描述',
  audio: '上游配音台词',
  other: '上游节点的描述',
} as const

/** 某个 kind 的上游描述该用哪个前缀（与后端 upstreamDescribe 的 switch 对应）。 */
export function describeLabelOf(kind: string | undefined): string {
  switch (kind) {
    case 'image':
    case 'imageEdit':
    case 'cover':
    case 'storyboard':
      return UPSTREAM_DESC_LABEL.image
    case 'video':
      return UPSTREAM_DESC_LABEL.video
    case 'audio':
      return UPSTREAM_DESC_LABEL.audio
  }
  return UPSTREAM_DESC_LABEL.other
}

export interface KindMeta {
  /** 中文展示名 */
  label: string
  /** AppIcon 的图标名 */
  icon: string
  /** 节点头部的强调色（明暗主题下都可读的中间调） */
  color: string
  out: PortType[]
  in: PortType[]
  width: number
  height: number
  /** 空节点里的提示语 */
  hint: string
}

/**
 * 画布上还**存在**的节点种类。
 *
 * 从 CanvasNodeKind 里剔掉 audio（配音节点已下线）和 tool
 * （canvas3 的工具节点，旧画布没有这种卡片）。
 * 老画布里的 audio 节点仍会从接口读回来，但 KIND_META 查不到它，
 * CanvasNodeCard 会走 legacy/停用分支渲染，不会崩。
 */
export type ActiveKind = Exclude<CanvasNodeKind, 'audio' | 'tool' | 'script' | 'shot-breakdown' | 'clip' | 'style' | 'video-switch'>

export const KIND_META: Record<ActiveKind, KindMeta> = {
  text: {
    label: '文本',
    icon: 'code',
    color: '#7aa2f7',
    out: ['text'],
    in: ['text', 'image', 'video'],
    width: 280,
    height: 200,
    hint: '写一句让 AI 写什么，例如「给这段画面配一句旁白」',
  },
  image: {
    label: '图片',
    icon: 'prop',
    color: '#52cbb7',
    out: ['image'],
    in: ['text', 'image'],
    width: 260,
    height: 250,
    hint: '描述画面：谁、在哪、在做什么、什么光线',
  },
  imageEdit: {
    label: '图片编辑',
    icon: 'edit',
    color: '#bb9af7',
    out: ['image'],
    in: ['image'],
    width: 260,
    height: 235,
    hint: '写清楚只改哪里，例如「把背景换成雪夜，人物不变」',
  },
  video: {
    label: '视频',
    icon: 'film',
    color: '#e2b76c',
    out: ['video'],
    // 不再收 audio：配音节点已下线，画布上不会再有 audio 输出口。
    // 老连线（audio → video）由 canvas 的连线校验当作无效边丢弃。
    in: ['text', 'image', 'video'],
    width: 280,
    height: 250,
    hint: '描述动作与运镜，例如「镜头缓慢推进，人物抬头」',
  },
  storyboard: {
    label: '分镜图',
    icon: 'scene',
    color: '#7bd88f',
    out: ['image'],
    in: ['text', 'image'],
    width: 300,
    height: 265,
    hint: '一段剧情，生成多格分镜',
  },
  /**
   * 封面节点（2026-11-18 用户口径）。
   *
   * 原来画布里的「分镜图」被理解成「一整集的分镜总览」，用户要的是
   * **整集封面图**：一张主视觉，用来做列表封面 / 详情页头图。
   * 所以改成独立 kind，标题写「封面」，产物同样走 image 能力，只是文案与默认提示词不同。
   * 保留 storyboard 的 kind 名是为了老画布还能加载（旧节点的 kind 不变，只换展示名）。
   */
  cover: {
    label: '封面图',
    icon: 'gallery',
    color: '#7bd88f',
    out: ['image'],
    in: ['text', 'image'],
    width: 280,
    height: 260,
    hint: '描述整集主视觉：谁、在哪、什么气氛，例如「雨夜后山，少年跪地抬头，金光破云」',
  },
  /**
   * 合成节点（2026-11-18 用户口径）。
   *
   * 用户描述的流程是：A→B、C→D、B→合成、D→合成，点「合成」就出一集。
   * 所以这是一个**多输入**节点：左侧有多个 video 输入口，把接进来的所有片段
   * 按连线顺序拼成一条成片，结果写回自己的 data.videoUrl。
   * 它不产生新素材，只是把已有片段合成 —— 所以 out 为空（不能再往下游接）。
   */
  merge: {
    label: '合成',
    icon: 'bundle',
    color: '#c678dd',
    out: [],
    // 只吃视频：拼片子不需要提示词，音频（配音）属于镜头自己的 dubbing，
    // 混进合成节点会与成片音轨打架。与后端 canvas.NodePorts["merge"] 一致。
    in: ['video'],
    width: 300,
    height: 270,
    hint: '把左边接进来的视频按顺序拼成一条成片',
  },
  group: {
    label: '分组',
    icon: 'folder',
    color: '#7c8ba1',
    out: [],
    in: [],
    width: 420,
    height: 300,
    hint: '',
  },
}

/**
 * 左侧「添加节点」里的顺序：先内容节点，再结构节点。
 *
 * 类型标成 ActiveKind —— audio 已下线，写进来会直接编译报错
 * （比运行期 metaOf 返回 null 更早暴露）。
 */
export const KIND_ORDER: ActiveKind[] = [
  'text',
  'image',
  'imageEdit',
  'video',
  'cover',
  'merge',
  'group',
]

/**
 * 菜单里真正可新建的节点类型。
 *
 * 【2026-11-20】audio（配音）节点整类下线，不再出现在菜单里。
 * 之所以留这个函数而不是直接把 KIND_ORDER 当菜单用，是为了让 CanvasView
 * 的两处菜单装配保持同一入口 —— 将来若要按别的开关裁节点，只改这一处。
 */
export function menuKinds(): ActiveKind[] {
  return KIND_ORDER
}

export function metaOf(kind: string | undefined): KindMeta | null {
  if (!kind) return null
  return (KIND_META as Record<string, KindMeta>)[kind] ?? null
}

/** 节点的默认输出端口类型（groupId 之类的结构节点为空）。 */
export function outPortType(kind: string | undefined): PortType | '' {
  const m = metaOf(kind)
  return m && m.out.length > 0 ? m.out[0] : ''
}

/**
 * 从某个类型的输出口拖出来，允许新建哪些节点（分组和旧卡片不在其中）。
 *
 * 走 KIND_ORDER 这个「还活着的种类」白名单，所以 audio 不会出现在
 * 拖线菜单里 —— 这是上一轮漏掉的入口：之前只过滤了左侧「添加节点」菜单，
 * 从文本节点往右拖出来依然能建出配音节点。
 */
export function targetsFor(port: PortType): ActiveKind[] {
  return KIND_ORDER.filter((k) => k !== 'group' && KIND_META[k].in.includes(port))
}

/** 这条连线是否合法：目标节点的输入口必须接受这个类型。 */
export function canConnectKind(port: PortType, toKind: string | undefined): boolean {
  const m = metaOf(toKind)
  return !!m && m.in.includes(port)
}

/** 节点之间的连线 id：与后端 normalize 生成的形态一致，便于幂等比对。 */
export function edgeId(from: string, to: string, fromPort: string): string {
  return fromPort ? `e_${from}_${to}_${fromPort}` : `e_${from}_${to}`
}

export function defaultData(kind: CanvasNodeKind, ratio = '16:9'): CanvasNodeData {
  switch (kind) {
    case 'text':
      return { prompt: '', text: '', model: '' }
    case 'image':
      return { prompt: '', imageUrl: '', aspect: ratio, model: '' }
    case 'imageEdit':
      return { prompt: '', imageUrl: '', aspect: ratio, model: '' }
    case 'video':
      return { prompt: '', videoUrl: '', duration: 5, aspect: ratio, model: '' }
    case 'storyboard':
    case 'cover':
      return { prompt: '', grid: 1, cells: [], imageUrl: '', aspect: ratio, model: '' }
    // 合成节点没有生成能力：只有产物与一个可选的封面（首帧）。
    // 状态位不预填 —— 空串会被 CanvasNodeData.status 的联合类型拒掉，
    // 而且「没有状态」本来就该是 undefined。
    case 'merge':
      return { videoUrl: '', imageUrl: '' }
    default:
      return {}
  }
}

/** 建一个 2 代节点（坐标已吸附到网格）。 */
export function newNode(
  kind: ActiveKind,
  x: number,
  y: number,
  ratio = '16:9',
  extra: Partial<CanvasNode> = {},
): CanvasNode {
  const m = KIND_META[kind]
  return {
    id: crypto.randomUUID(),
    kind,
    // 坐标不钳到 >= 0：画布是无限平面，允许往左 / 往上摆到原点之外。
    // 以前 Math.max(0,…) 会让节点贴到 (0,0) 后就再也拖不动，用户看到的是「画布卡住了」。
    x: Math.round(x),
    y: Math.round(y),
    title: m.label,
    data: { ...defaultData(kind, ratio), ...(extra.data || {}) },
    width: m.width,
    height: m.height,
    ...extra,
  }
}
