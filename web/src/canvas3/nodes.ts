/**
 * 画布节点注册表 —— 按 Toonflow 的 10 类节点 1:1 复刻。
 *
 * 关键差别：**不再有「节点种类 → 端口」的硬编码表**。
 * 每个节点自己声明 handles（左右口 + 数据类型），连线合法性只看 dataType。
 * 旧画布那套 text/image/video/merge 的 kind 白名单连同它的业务字段一起废弃。
 *
 * 唯一的例外是 group：它是个框，不参与连线也不产出数据，所以没有 handles。
 */
import type { NodeHandle } from './dataType'

/** 节点类型 id。带 `remote-` 前缀是为了和 Toonflow 的远程节点命名对齐。 */
export type NodeType =
  | 'remote-textNode'
  | 'remote-imageNode'
  | 'remote-videoNode'
  | 'remote-audioNode'
  | 'remote-imageGenerationNode'
  | 'remote-videoGenerationNode'
  | 'remote-audioGenerationNode'
  | 'remote-frameAnalysisNode'
  | 'remote-director3dNode'
  | 'remote-scriptNode'
  | 'remote-shotBreakdownNode'
  | 'remote-styleNode'
  | 'remote-videoSwitchNode'
  | 'remote-videoClipNode'
  | 'remote-videoMergeNode'
  /**
   * 老类型，已从添加菜单下线（能力全部并入 `remote-director3dNode`）。
   * 保留在联合类型里只为兼容**存量画布**：老项目里存着的这个节点还能正常渲染，
   * 否则一打开老画布就报「未知节点类型」。
   */
  | 'remote-trumanMap'
  | 'canvasGroup'

export interface NodeDef {
  type: NodeType
  /** 菜单与标题栏显示名 */
  label: string
  /** 标题栏图标（用 SVG path，避免引图标库） */
  icon: string
  /** 新建时的默认尺寸 */
  width: number
  height: number
  /** 端口声明 */
  handles: NodeHandle[]
  /** 菜单分组 */
  group: '素材' | '生成' | '分析' | '预演' | '剧本与分镜' | '剪辑与合成'
  /** 一句话说明（菜单副标题 + 空态卡片） */
  hint?: string
}

/** 图标 path（24×24 viewBox），取自 tabler/icons 的常用形状。 */
const ICONS = {
  text: 'M4 7h16M4 12h10M4 17h13',
  image:
    'M4 5h16v14H4zM4 15l4-4 4 4 3-3 5 5M9 9a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3z',
  video: 'M4 6h11v12H4zM15 10l5-3v10l-5-3z',
  audio: 'M9 18V6l10-2v12M9 18a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0zM19 16a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0z',
  sparkle: 'M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8z',
  sparklePlay: 'M12 3l1.6 4.4L18 9l-4.4 1.6L12 15l-1.6-4.4L6 9l4.4-1.6zM9 17l7 4-7 4z',
  wave: 'M3 12h2l2-6 3 12 3-9 2 6h3l2-3',
  film: 'M4 5h16v14H4zM4 9h16M4 15h16M8 5v14M16 5v14',
  cube: 'M12 3l8 4.5v9L12 21l-8-4.5v-9zM12 12l8-4.5M12 12v9M12 12L4 7.5',
  map: 'M4 6l5-2 6 2 5-2v14l-5 2-6-2-5 2zM9 4v14M15 6v14',
  group: 'M4 4h7v7H4zM13 4h7v7h-7zM4 13h7v7H4zM13 13h7v7h-7z',
  scissors: 'M9 7l11 11M9 17L20 6M9 7a3 3 0 1 0-6 0 3 3 0 0 0 6 0m0 10a3 3 0 1 0-6 0 3 3 0 0 0 6 0',
  switchVideo: 'M4 7h15m-4-4 4 4-4 4M20 17H5m4-4-4 4 4 4',
  merge: 'M4 5h6l4 7h6M4 19h6l4-7m3-3 3 3-3 3',
  upload: 'M12 16V4m0 0 4 4m-4-4L8 8M4 16v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2',
}

export interface CanvasMenuItem {
  key: string
  label: string
  icon: string
  type?: NodeType
  action?: 'upload'
}

/** The canvas add menu, matching LibTV's six entries. */
export const CANVAS_MENU: CanvasMenuItem[] = [
  { key: 'video', label: '视频', icon: ICONS.video, type: 'remote-videoNode' },
  { key: 'image', label: '图片', icon: ICONS.image, type: 'remote-imageNode' },
  { key: 'audio', label: '音频', icon: ICONS.audio, type: 'remote-audioNode' },
  { key: 'text', label: '文本', icon: ICONS.text, type: 'remote-textNode' },
  { key: 'merge', label: '视频合成', icon: ICONS.merge, type: 'remote-videoMergeNode' },
  { key: 'upload', label: '上传素材', icon: ICONS.upload, action: 'upload' },
]

export const NODE_DEFS: Record<NodeType, NodeDef> = {
  'remote-textNode': {
    type: 'remote-textNode',
    label: '文本',
    icon: ICONS.text,
    width: 350,
    height: 350,
    group: '素材',
    hint: '写提示词，出正文',
    handles: [
      { id: 'in', type: 'target', dataType: ['VIDEO', 'IMAGE', 'STRING', 'FILE'], label: '视频、图片、文本、文件输入' },
      { id: 'text', type: 'source', dataType: 'STRING', label: '文本输出' },
    ],
  },
  'remote-imageNode': {
    type: 'remote-imageNode',
    label: '图片',
    icon: ICONS.image,
    width: 400,
    height: 300,
    group: '素材',
    hint: '上传或接一张图',
    handles: [
      { id: 'in', type: 'target', dataType: 'IMAGE', label: '来源图片' },
      { id: 'image', type: 'source', dataType: 'IMAGE', label: '图片输出' },
    ],
  },
  'remote-videoNode': {
    type: 'remote-videoNode',
    label: '视频',
    icon: ICONS.video,
    width: 320,
    height: 180,
    group: '素材',
    hint: '上传或接一条片子',
    handles: [
      { id: 'in', type: 'target', dataType: 'VIDEO', label: '视频输入' },
      { id: 'video', type: 'source', dataType: 'VIDEO', label: '视频输出' },
    ],
  },
  'remote-audioNode': {
    type: 'remote-audioNode',
    label: '音频',
    icon: ICONS.audio,
    width: 320,
    height: 112,
    group: '素材',
    hint: '上传或接一段音频',
    handles: [{ id: 'audio', type: 'source', dataType: 'AUDIO', label: '音频输出' }],
  },
  'remote-imageGenerationNode': {
    type: 'remote-imageGenerationNode',
    label: '图片生成',
    icon: ICONS.sparkle,
    width: 400,
    height: 300,
    group: '生成',
    hint: '文本/图片 → 新图',
    handles: [
      { id: 'in', type: 'target', dataType: ['IMAGE', 'STRING'], label: '图片、文本输入' },
      { id: 'image', type: 'source', dataType: 'IMAGE', label: '图片输出' },
    ],
  },
  'remote-videoGenerationNode': {
    type: 'remote-videoGenerationNode',
    label: '视频生成',
    icon: ICONS.sparklePlay,
    width: 320,
    height: 180,
    group: '生成',
    hint: '图/视频/音频/文本 → 视频',
    handles: [
      {
        id: 'in',
        type: 'target',
        dataType: ['IMAGE', 'VIDEO', 'AUDIO', 'STRING'],
        label: '图片、视频、音频、文本输入',
      },
      { id: 'video', type: 'source', dataType: 'VIDEO', label: '视频输出' },
    ],
  },
  'remote-audioGenerationNode': {
    type: 'remote-audioGenerationNode',
    label: '音频生成',
    icon: ICONS.wave,
    width: 320,
    height: 128,
    group: '生成',
    hint: '文本 → 配音',
    handles: [
      { id: 'in', type: 'target', dataType: ['IMAGE', 'AUDIO', 'STRING'], label: '图片或音频限 1 个，文本不限' },
      { id: 'audio', type: 'source', dataType: 'AUDIO', label: '音频输出' },
    ],
  },
  'remote-frameAnalysisNode': {
    type: 'remote-frameAnalysisNode',
    label: '逐帧拉片',
    icon: ICONS.film,
    width: 622,
    height: 350,
    group: '分析',
    hint: '视频 → 场景切分 + 描述',
    handles: [{ id: 'in', type: 'target', dataType: 'VIDEO', label: '视频素材' }],
  },
  'remote-director3dNode': {
    type: 'remote-director3dNode',
    label: '3D 导演台',
    icon: ICONS.cube,
    width: 622,
    height: 350,
    group: '预演',
    // 这个节点就是**唯一**的三维工作台：白模预演的全部能力都并进来了
    // （81,326 素材 / 13 层天气 / 13 种地形笔刷 / 机位分镜 / 全景导出）。
    // 原来的「白模预演 TrumanMap」节点已下线，不再出现在添加菜单里。
    hint: '白模 · 素材 · 地形天气 · 分镜 · 全量导出',
    handles: [
      { id: 'in', type: 'target', dataType: ['STRING', 'IMAGE', 'VIDEO'], label: '剧本、参考图、参考视频' },
    ],
  },
  /**
   * 老类型：已从添加菜单下线，能力并入 `remote-director3dNode`。
   * 定义保留在这里，只为让**存量画布**里的这个节点还能正常渲染。
   * （NODE_ORDER 里已经没有它，新建菜单看不到。）
   */
  'remote-trumanMap': {
    type: 'remote-trumanMap',
    label: '白模预演（旧）',
    icon: ICONS.map,
    width: 400,
    height: 300,
    group: '预演',
    hint: '已并入「3D 导演台」',
    handles: [{ id: 'in', type: 'target', dataType: 'STRING', label: '剧本、说明文字' }],
  },
  'remote-scriptNode': {
    type: 'remote-scriptNode', label: '脚本', icon: ICONS.text, width: 370, height: 210, group: '剧本与分镜',
    hint: '按场次编辑动作和对白',
    handles: [
      { id: 'in', type: 'target', dataType: 'STRING', label: '可导入的文本' },
      { id: 'text', type: 'source', dataType: 'STRING', label: '脚本正文' },
    ],
  },
  'remote-shotBreakdownNode': {
    type: 'remote-shotBreakdownNode', label: '分镜拆解', icon: ICONS.film, width: 420, height: 340, group: '剧本与分镜',
    hint: '脚本 → 分镜清单 → 分镜组',
    handles: [
      { id: 'in', type: 'target', dataType: 'STRING', label: '脚本正文' },
      { id: 'text', type: 'source', dataType: 'STRING', label: '分镜清单' },
    ],
  },
  'remote-styleNode': {
    type: 'remote-styleNode', label: '风格', icon: ICONS.sparkle, width: 335, height: 300, group: '素材',
    hint: '风格图和文字可供多个生成节点复用',
    handles: [
      { id: 'in', type: 'target', dataType: 'IMAGE', label: '上游风格图' },
      { id: 'image', type: 'source', dataType: 'IMAGE', label: '风格参考图' },
      { id: 'text', type: 'source', dataType: 'STRING', label: '风格说明' },
    ],
  },
  'remote-videoSwitchNode': {
    type: 'remote-videoSwitchNode', label: '视频切换', icon: ICONS.switchVideo, width: 338, height: 260, group: '剪辑与合成',
    hint: '预览多个上游视频，选一路输出',
    handles: [
      { id: 'in', type: 'target', dataType: 'VIDEO', label: '候选视频' },
      { id: 'video', type: 'source', dataType: 'VIDEO', label: '选中的视频' },
    ],
  },
  'remote-videoClipNode': {
    type: 'remote-videoClipNode', label: '视频剪辑', icon: ICONS.scissors, width: 380, height: 370, group: '剪辑与合成',
    hint: '按入点、出点裁剪，或从播放位置拆分',
    handles: [
      { id: 'in', type: 'target', dataType: 'VIDEO', label: '源视频' },
      { id: 'video', type: 'source', dataType: 'VIDEO', label: '剪辑结果' },
    ],
  },
  'remote-videoMergeNode': {
    type: 'remote-videoMergeNode', label: '视频合成', icon: ICONS.merge, width: 622, height: 350, group: '剪辑与合成',
    hint: '时间线合成：裁剪、变速、音量与转场',
    handles: [
      { id: 'in', type: 'target', dataType: 'VIDEO', label: '按顺序拼接的视频' },
      { id: 'video', type: 'source', dataType: 'VIDEO', label: '成片' },
    ],
  },
  canvasGroup: {
    type: 'canvasGroup',
    label: '分组',
    icon: ICONS.group,
    width: 480,
    height: 320,
    group: '素材',
    handles: [],
  },
}

/** 添加节点菜单里的顺序（与 Toonflow 截图一致）。 */
export const NODE_ORDER: NodeType[] = [
  'remote-textNode',
  'remote-imageNode',
  'remote-videoNode',
  'remote-audioNode',
  'remote-audioGenerationNode',
  'remote-director3dNode',
  'remote-frameAnalysisNode',
  'remote-imageGenerationNode',
  'remote-videoGenerationNode',
  'remote-videoMergeNode',
]

export function defOf(type: string | undefined): NodeDef | null {
  if (!type) return null
  return NODE_DEFS[type as NodeType] ?? null
}

export function isGroupType(type: string | undefined): boolean {
  return type === 'canvasGroup'
}

/** 这个节点在左侧有哪些输入口。 */
export function targetHandles(type: string | undefined): NodeHandle[] {
  return (defOf(type)?.handles ?? []).filter((h) => h.type === 'target')
}

/** 这个节点在右侧有哪些输出口。 */
export function sourceHandles(type: string | undefined): NodeHandle[] {
  return (defOf(type)?.handles ?? []).filter((h) => h.type === 'source')
}

/** 这个节点有没有可生成的产物（决定工具栏是否显示「运行」）。 */
export function isGenerative(type: string | undefined): boolean {
  return (
    type === 'remote-textNode' ||
    type === 'remote-shotBreakdownNode' ||
    type === 'remote-videoClipNode' ||
    type === 'remote-videoMergeNode' ||
    type === 'remote-imageGenerationNode' ||
    type === 'remote-videoGenerationNode' ||
    type === 'remote-audioGenerationNode'
  )
}

/** 图标 path。 */
export function iconOf(type: string | undefined): string {
  return defOf(type)?.icon ?? ICONS.sparkle
}
