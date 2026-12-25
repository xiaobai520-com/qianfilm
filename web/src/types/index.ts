// 与后端 domain 包逐字段对应的类型定义。
// 修改这里时务必同步修改 server/internal/domain/project.go，
// 两边字段名必须完全一致，否则 JSON 反序列化会静默丢字段。

export type InputMode = 'idea' | 'novel' | 'adapt' | 'script'
export type CreationMode = 'whole' | 'episodic' | 'canvas'
export type AssetKind = 'character' | 'scene' | 'prop' | 'voice'

export interface MediaRef {
  url: string
  name?: string
  label?: string
  source?: string
  model?: string
  createdAt?: string
  meta?: unknown
}

/**
 * 镜头。字段名与原项目 source/public 下的 shot 对象一一对应，
 * 改这里务必同步 server/internal/domain/project.go 的 Shot。
 */
export interface Shot {
  id: string
  index: number
  description: string
  dialogue?: string
  camera?: string
  /** 秒，原项目允许 0.001 精度 */
  duration: number
  /** 兼容字段，原项目已改用 referenceAssetIds */
  assetIds?: string[]
  /** 有值时优先于 assetIds（原 resolvedAssetIds：`shot.referenceAssetIds!==undefined ? [...it] : recognize(...)`） */
  referenceAssetIds?: string[]
  references?: string[]
  /** 场景多视角参考图（应用后由 selectedReferences 作为额外参考图带上） */
  sceneViews?: string[]
  sceneCell?: ShotSceneCell
  /** 融合后的俯视站位/走位参考（静态 WebP 或动态 WebP）。 */
  stagingFusion?: ShotStagingFusion
  segment?: string
  video?: MediaRef | string
  /**
   * 带配音的预览副本（后端 autoDubbing 产出）。
   *
   * 绑了音色的角色台词不会交给视频模型（模型没有指定音色的能力），生成完由
   * 后端自动补 TTS 并混出一条副本。播放一律优先它，否则用户听到的是没有
   * 那句台词的原始片。导出成片不受影响：导出仍拿 video + dubbing 重新混。
   */
  previewVideo?: string
  /** live | upload */
  videoSource?: string
  /** 分段视频里本镜头的起点秒数 */
  sourceStart?: number
  lastFrame?: string
  generatedLastFrame?: string
  image?: MediaRef | string
  versions?: MediaRef[]
  /** 分镜图版本列表（后端 shot.imageVersions；批量生成靠它判断「这张图已经出过了」） */
  imageVersions?: MediaRef[]
  videoVersions?: MediaRef[]
  subtitle?: Cue | string
  /** 镜头自己的字幕条数组（原 subtitles；无值时回落到 subtitle/对白） */
  subtitles?: Cue[]
  /** 原声人声识别结果（subtitle-align 任务写回，挂在 shot 级）{cues,source,model,language,createdAt} */
  subtitleAnalysis?: unknown
  /** 每镜配音台词（DubWorkbench 用）；生成结果形态见 DubLine */
  dubbing?: ShotDubbing
  status?: string
  segmentStatus?: string
  /** 出场安排，渲染 .staging-summary */
  staging?: Staging
  /** 资产 id → 造型 id，同一角色换装后要指定当前造型 */
  appearanceSelections?: Record<string, string>
  /**
   * AI 识别出的入镜资产关联（原 assetAssociations）。
   * text 是识别时的脚本快照，脚本改动后自动失效、回落到本地脚本匹配。
   */
  assetAssociations?: { version?: number; source?: 'ai' | 'script'; text?: string; ids?: string[] }
  /** 参考视频（仅 video-reference 模式使用）：后端存 URL 字符串，旧数据里出现过 {url} 对象 */
  referenceVideo?: string | { url?: string; duration?: number; width?: number; height?: number }
  direction?: Record<string, unknown>
  continuity?: Record<string, unknown>
  /** 本镜头的生成参数（模型/清晰度等），工作台模型下拉取它 */
  generation?: { model?: string; resolution?: string; [k: string]: unknown }
  /**
   * 旁白配置。url 是已经合成好的旁白音频，生成视频时会作为参考音频
   * （reference_audio）一起发给模型：模型用这个嗓子把旁白念进成片。
   *
   * 只填 text/voiceId 不点「生成音频」也允许保存 —— 那种状态下视频请求
   * 会跳过它，所以界面上要标「还没合成」。
   */
  narration?: NarrationConfig | null
  /** 与上一镜的转场；cut 表示硬切，其余类型按 duration 计算时间轴重叠 */
  transition?: string | { type: string; duration?: number }
}

/** 旁白配置（shot.narration） */
export interface NarrationConfig {
  enabled: boolean
  voiceId: string
  speed?: number
  pitch?: number
  text: string
  /** 合成好的音频地址；空串表示只存了词还没生成 */
  url?: string
  /** 「旁白 · 模型名」，列表里显示用 */
  name?: string
  model?: string
  updatedAt?: string
}

/** 字幕条：原 subtitle-core.js 的 cue 形状 */
export interface Cue {
  text: string
  start: number
  end: number
  hidden?: boolean
}

/** 单镜配音（dubbing.mjs 的 version 形状） */
export interface ShotDubbing {
  url: string
  model: string
  duration?: number
  text?: string
  voiceId?: string
  speed?: number
  speakerId?: string
  fingerprint?: string
  createdAt?: string
}

/** 镜头试听（speechPreview） */
export interface SpeechPreview {
  url: string
  model: string
  voiceId?: string
  speed?: number
  pitch?: number
}

/**
 * 镜头内的出场安排。`entries[].start/end` 与 `speech[].start/end`
 * 都是**相对本镜头 0 秒**的时间，不是分段内时间。
 *
 * 卡片上显示的是换算后的段内时间（本镜 offset + 相对时间），见 StagingSummary。
 */
export interface SceneCellSelection {
  assetId: string
  gridUrl: string
  count: 3 | 6 | 9 | 12
  index: number
}

export interface ShotSceneCell extends SceneCellSelection {
  url: string
}

export interface Staging {
  timeOfDay: string
  lighting: string
  duration?: number
  /** 生成方式 */
  source?: 'ai' | 'manual'
  /**
   * 写入时的快照文本。
   *
   * ⚠ 后端的生成链路（wire.go / text.go）**从不写这个字段**，实测线上
   * 48 个带 staging 的镜头全都缺它；且前后端算快照的公式互不兼容。
   * 所以它目前不参与过期判定，见 utils/shot-core.ts::stagingStatus。
   */
  text?: string
  entries?: StagingEntry[]
  speech?: StagingCue[]
}

export interface StagingEntry {
  assetId: string
  start: number
  end: number
  position: string
  action: string
  /** 从草图左上角计算的落脚点百分比坐标（0–100）。 */
  x?: number
  y?: number
  placementNote?: string
  /** 按镜头内时间排序的走位轨迹；坐标为场景平面百分比。 */
  path?: StagingPathPoint[]
  /** 同一人物在当前机位画面上的落脚点（百分比）。 */
  cameraX?: number
  cameraY?: number
  /** 当前机位画面上的走位轨迹（可选）。 */
  cameraPath?: StagingPathPoint[]
}

export interface ShotStagingFusion {
  assetId: string
  /** 本次融合使用的场景俯视图。 */
  background: string
  url: string
  animated?: boolean
  /** 当前机位合成参考图（人物直接合在相机视角里）。 */
  cameraUrl?: string
  cameraAnimated?: boolean
  cameraCell?: ShotSceneCell
  /** 后端保存时的 staging/duration 指纹；与当前值不一致时提示重新融合。 */
  signature: string
}

export interface SceneFooting {
  name: string
  x: number
  y: number
  color: string
  note?: string
}

export interface StagingPathPoint {
  x: number
  y: number
  /** 相对本镜头 0 秒的时间点。 */
  time: number
}

export interface StagingCue {
  speakerId: string
  speaker: string
  /** onscreen 画内对白 | offscreen 画外音 | narration 旁白 */
  mode: 'onscreen' | 'offscreen' | 'narration'
  start: number
  end: number
  text: string
}

/** 自动编排分段的时长区间，存在时工作台 .sv-notes 多一行提示 */
export interface ShotTiming {
  mode: 'auto' | 'legacy'
  minSeconds: number
  maxSeconds: number
  model?: string
}

export interface ImageAnnotations {
  source: string
  points: Array<{
    id: string; x: number; y: number; name: string
    tail?: { x: number; y: number }
    marker?: 'dot' | 'up' | 'right' | 'down' | 'left'
  }>
}

export interface Asset {
  imageAnnotations?: ImageAnnotations
  id: string
  kind: AssetKind
  name: string
  description: string
  visualDescription?: string
  usageContext?: string
  /** 结构化资料（性别/年龄/时代/阶层/职业），逐项写进图片与视频提示词 */
  profile?: AssetProfile
  /** 性格标签，写进提示词影响表演 */
  personality?: string[]
  /** 固定辨识特征（标志），出图时作为一致性锚点 */
  traits?: string[]
  image: string
  imageLayout: 'turnaround' | 'portrait'
  versions: MediaRef[]
  audio?: string
  audioName?: string
  createdAt: string
  source: string
  /** 软删除标记，镜头工作台的资产栏会过滤掉已归档资产 */
  archived?: boolean
  /** 全局资产库列表才会带的所属项目名，用来渲染卡片底部的 .section-note */
  projectTitle?: string
  /** 角色造型。非角色资产为空；角色至少有一档「初始造型」（由 appearances() 兜底生成） */
  appearances?: Appearance[]
  activeAppearanceId?: string
  /** 生图画面风格（原版 imageSettings.imageStyle） */
  imageStyle?: string
  /** 生图补充要求（原版 imageSettings.imagePrompt） */
  imagePrompt?: string
  /** 场景多视角参考图，按格数保存。旧数据也可直接存 URL。 */
  sceneViews?: Record<string, { url: string; model?: string; createdAt?: string } | string>
  /** 场景的俯视空镜，站位草图直接以它为底图。 */
  sceneOverhead?: { url: string; source?: string } | null
  /**
   * 角色音色。配音按 {voiceId, speed, pitch} 合成。
   *
   * pitch 是半音移调（-12~12），由「AI 按人物资料生成音色」写进来：
   * 同一个基底音色，pitch 拉低就是另一个年龄段的嗓子。style/reason
   * 分别是这个嗓子的听感描述与选它的理由，只用于界面展示。
   */
  /**
   * 配音音色。voiceId 为空串/整个对象为 null = 不绑定，由视频模型自动配音。
   * voice 是 AI 按人物简介写出的「声音设定」原文（沙哑/气声/语速/口音…），
   * voiceId 只是当前 TTS 通道能合成出的最接近的基底。
   */
  speechVoice?: {
    voiceId: string
    speed: number
    pitch?: number
    style?: string
    reason?: string
    voice?: string
  } | null
  /** 角色口音（「非洲口音」「东北口音」…）。留空则后端从 description 自动识别；
   *  填了会提升成视频提示词里「必须照此念台词」的发音指令 */
  accent?: string
  /** 角色音色、场景环境声或道具音效的参考样本 */
  voiceSample?: { url: string; name: string } | null
  /** 音色历史快照，每次保存音色时追加，最多 12 条。对齐后端 VoiceHistoryEntry。 */
  voiceHistory?: VoiceHistoryEntry[]
  /** 「生成角色试听」的产物，profiles 弹窗里直接给 audio 播放 */
  speechPreview?: SpeechPreview | null
  seedAudioVoice?: string
  seedAudioPreview?: (SpeechPreview & { design?: string }) | null
}

/** 单条音色历史快照，对应后端 domain.VoiceHistoryEntry。 */
export interface VoiceHistoryEntry {
  id: string
  voice: {
    voiceId: string
    speed: number
    pitch?: number
    style?: string
    reason?: string
    voice?: string
  }
  savedAt: string
  source?: 'ai' | 'manual' | 'rollback'
}

/** 角色结构化资料：五格都是直接进提示词的短标签，不是备注 */
export interface AssetProfile {
  gender?: string
  age?: string
  era?: string
  class?: string
  occupation?: string
}

/** 角色造型，对应原项目 appearance-core.js 的 look 结构 */
export interface Appearance {
  id: string
  name: string
  description: string
  image: string
  versions: MediaRef[]
  imageLayout: 'turnaround' | 'portrait'
  imagePrompt?: string
  source: string
}

export interface Export {
  /** 历史形态：{url, format} */
  url: string
  /** render 任务实际写回的是 {video, subtitle, duration}（见 worker/finish.go） */
  video?: string
  subtitle?: string
  duration?: number
  format: string
  createdAt: string
  versions?: MediaRef[]
}

export interface Dubbing {
  enabled: boolean
  voiceId?: string
  speed?: number
  language?: string
  tracks?: MediaRef[]
  originalVolume?: number
  /** 镜头被裁剪或拆分后置位，配音工作台会提示需要复核 */
  needsReview?: boolean
  lines?: DubLine[]
}

/** 一条配音台词，对应原项目 shot.dubbing.lines 的元素 */
export interface DubLine {
  id: string
  text: string
  /** 说话人，指向 asset.id；空表示旁白 */
  speakerId?: string
  start?: number
  duration?: number
  playbackRate?: number
  enabled?: boolean
  /** 已生成音频的地址 */
  audio?: string
  audioName?: string
  volume?: number
  autoStart?: boolean
  /** 该句由视频模型配音（说话人没绑音色），默认不进配音轨 */
  modelVoiced?: boolean
  voiceOverride?: { voiceId: string; speed: number } | null
  activeVersion?: string
  versions?: DubVersion[]
}

/** 台词的历史配音版本（saveDubResult 追加） */
export interface DubVersion {
  id: string
  url: string
  duration?: number
  voiceId?: string
  speed?: number
  speakerId?: string
  text?: string
  createdAt?: string
  /** speechFingerprint(line,voice)：与当前台词+音色不一致即为过期版本 */
  fingerprint?: string
}

export interface Episode {
  id: string
  title: string
  script: string
  scriptConfirmed: boolean
  assetsConfirmed: boolean
  recognizedAssetIds?: string[]
  assetIds: string[]
  usedAssetIds?: string[]
  shots: Shot[]
  /** 分段起点划分，每个元素是一段里连续镜头的 id 列表；缺省则一镜一段 */
  videoSegments?: string[][]
  previousSegmentVideos?: Array<{ url: string; segment: number; archivedAt: string }>
  lastAssetReplacement?: {
    revision: number
    fromAssetId: string
    toAssetId: string
    shotIds: string[]
    affectedShots: number
  }
  shotTiming?: ShotTiming
  generation?: Record<string, unknown>
  export: Export | null
  dubbing?: Dubbing
  /** 旁白音色 {voiceId,speed}（dubbing narration 操作写回） */
  narrationVoice?: { voiceId: string; speed: number; pitch?: number; style?: string; reason?: string } | null
  /** 分集级字幕样式（ShotMonitor 读取，原 delivery-ui） */
  delivery?: {
    subtitleStyle?: Record<string, unknown>
    [k: string]: unknown
  }
  /** 字幕分析结果（subtitle-align 任务写回） */
  subtitleAnalysis?: unknown
  summary?: string
}

/** 2 代画布的节点种类。老卡片（note/asset/shot）没有 kind，靠 type 区分。 */
export type CanvasNodeKind =
  | 'text'
  | 'image'
  | 'imageEdit'
  | 'video'
  | 'audio'
  | 'storyboard'
  /** 整集封面图（2026-11-18 起替代原「分镜图」的用途） */
  | 'cover'
  /** 多轨时间线节点：把多个上游视频按轨道顺序剪辑并导出成片 */
  | 'timeline'
  | 'script'
  | 'shot-breakdown'
  | 'clip'
  | 'style'
  | 'video-switch'
  | 'group'
  /**
   * 工具节点（逐帧拉片 / 3D 导演台 / 白模预演）。
   * 只存数据、不产生生成任务：TaskKindOf 不认它，所以不会扣费、不会被 RunTargets 执行。
   * 真实类型写在 data.tn（remote-xxx），见 canvas3/backend.ts。
   */
  | 'tool'

/** 节点自带的运行态与产出。全部落在节点上，不进项目资产/镜头。 */
export interface CanvasNodeData {
  prompt?: string
  text?: string
  imageUrl?: string
  videoUrl?: string
  audioUrl?: string
  lastFrame?: string
  /** 分镜节点的格子：[{url}] */
  cells?: Array<{ url: string }>
  model?: string
  resolution?: string
  aspect?: string
  duration?: number
  voiceId?: string
  speed?: number
  /** 任务中心里显示的名字，缺省用 kind */
  label?: string
  /** queued | running | completed | failed */
  status?: 'queued' | 'running' | 'completed' | 'failed'
  error?: string
  taskId?: string
  /** 最近 20 次产出，供「再跑一次」回溯 */
  versions?: Array<Record<string, unknown>>
  [k: string]: unknown
}

export interface CanvasNode {
  id: string
  /** 1 代卡片类型；2 代节点为空 */
  type?: 'note' | 'asset' | 'shot'
  x: number
  y: number
  title: string
  text?: string
  ref?: string

  /** 2 代节点种类 */
  kind?: CanvasNodeKind
  data?: CanvasNodeData
  width?: number
  height?: number
  groupId?: string
  /** 子流程（把一个子图折叠进节点） */
  subflow?: { nodes: CanvasNode[]; edges: CanvasEdge[] }
}

export interface CanvasEdge {
  from: string
  to: string
  label?: string
  /** 端口标识：out-text / out-image / out-video / out-audio */
  fromPort?: string
  /** 端口标识：in-text / in-image / in-video / in-audio */
  toPort?: string
  id?: string
}

export interface CanvasViewport {
  x: number
  y: number
  zoom: number
}

export interface Canvas {
  nodes: CanvasNode[]
  edges: CanvasEdge[]
  viewport?: CanvasViewport
}

export interface Project {
  id: string
  title: string
  prompt: string
  inputMode: InputMode
  style: string
  /** 阶段 2 场景设定图的机位宫格数；旧项目缺省按 9 处理 */
  sceneGridCount?: 1 | 6 | 9 | 12
  characterTemplateId?: string
  characterTemplateName?: string
  sceneImageTemplateId?: string
  sceneImageTemplateName?: string
  creationMode: CreationMode
  textModel?: string
  imageModel?: string
  videoModel?: string
  language: string
  ratio: string
  duration: number
  episodeCount: number
  outline: string
  outlineConfirmed: boolean
  outlineAnalysis?: { source: string; model?: string; createdAt?: string }
  episodes: Episode[]
  canvas?: Canvas
  assets: Asset[]
  revision: number
  archived: boolean
  createdAt: string
  updatedAt: string
}

// 列表页专用轻量结构，对应后端 repo.Summary
export interface ProjectSummary {
  id: string
  title: string
  style: string
  ratio: string
  duration: number
  creationMode: CreationMode
  episodeTotal: number
  archived: boolean
  revision: number
  cover: string
  updatedAt: string
  createdAt: string
}

/** 列表接口 GET /projects?view=summary 的响应：{ projects: [...] } */
export interface ProjectListResponse {
  projects: ProjectSummary[]
  /** 过滤后的总数（分页用） */
  total?: number
  /** 是否还有下一页 */
  hasMore?: boolean
}

/** 版本历史接口 GET /projects/:id/history 的响应 */
export interface HistoryResponse {
  versions: VersionEntry[]
}

export interface CurrentUser {
  id: string
  username: string
  displayName: string
  /** 头像地址，空串表示用昵称首字 */
  avatar?: string
  /** 个人简介（个人中心可编辑） */
  bio?: string
  isAdmin?: boolean
  /** 是否为公共体验账号（原版 safeUser().isGuest） */
  isGuest?: boolean
  /** 已绑定的手机号（后端脱敏成 138****8000，未绑定为空串） */
  phone?: string
  /** 是否已绑定手机号 */
  phoneBound?: boolean
  /** 是否已绑定微信（登录页暂未接微信，先留字段） */
  wechatBound?: boolean
  /** 是否已关联 Bonnie 账号（网页端唯一登录体系） */
  bonnieBound?: boolean
  bonnieWallet?: boolean
}

/** 后端 GET /auth/session：未登录也返回 200，user 为 null */
export interface SessionResponse {
  enabled: boolean
  user: CurrentUser | null
  /** 刷新页面后靠这里补回 CSRF token */
  csrf?: string
  /** 是否开放 guest 一键体验（原版 flags.guestEnabled） */
  guestEnabled?: boolean
  /** 是否开放注册（原版 flags.registrationEnabled） */
  registrationEnabled?: boolean
  /** 是否配置了 Bonnie IAM 手机号 API 接口登录 */
  bonnieApiEnabled?: boolean
}

/** 后端 POST /auth/* 签发会话的响应：返回 csrf token，会话本身走 HttpOnly Cookie */
export interface LoginResponse {
  enabled: boolean
  csrf: string
  user: CurrentUser
  guestEnabled?: boolean
  registrationEnabled?: boolean
  bonnieApiEnabled?: boolean
}

/** 版本历史条目，对应 repo.History 的 map 输出 */
export interface VersionEntry {
  version: number
  createdAt: string
}

export interface ApiError {
  error: string
  // 节点插件（白模预演等）依赖的错误信封：后端在 data.code 里放 POSIX 风格错误码
  // （ENOENT / EEXIST / ENOTDIR …），用来区分「文件不存在」和真故障。
  message?: string
  code?: number
  data?: { code?: string; message?: string } | null
}
