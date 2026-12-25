// 前端静态配置。
// 纯静态数据（风格目录/比例/版本号）内置；动态数据（mode / 各模型 ready 状态 / 视频模型）
// 从后端 GET /api/config 拉取并做成响应式 ref，替换早先的硬编码 false。
// 原项目这些值由 store.mjs 在启动时 fetch /config 写入 state.config，这里对齐。
import { ref, computed, type Ref } from 'vue'
import stylesJson from '@/assets/reference/styles.json'
import { getConfig, type GenerationCatalogRow, type ImageQualityOptions, type StudioConfig, type VideoCatalogRow, type VideoModelCapability, type VideoQualityOptions } from '@/api/workspace'
import type { CanvasPromptLimits, VideoPricingWorkspace } from '@/api/workspace'
import { setVideoCapabilityOverrides, videoModelName, videoRate, videoResolutions } from '@/utils/shot-core'

export interface StyleItem {
  name: string
  image: string
  category: string
}

/** 对应 store.mjs:38 STYLE_CATALOG */
export const STYLE_CATALOG: StyleItem[] = stylesJson as StyleItem[]

/** 对应 store.mjs:39 STYLES，顺序即接口返回顺序 */
export const STYLES: string[] = [
  ...new Set([...STYLE_CATALOG.map((s) => s.name), '2D 国漫', '2D 简笔画', '真人电影', '3D 动画', '水彩插画', '像素艺术']),
]

/** 对应 store.mjs:47 RATIOS */
export const RATIOS = ['16:9', '9:16', '1:1']

export const APP_VERSION = '0.33.6'

export const styleCategories = ['全部', '真人', '2D', '3D']

/**
 * 对应原项目 /config 的 imageReady：图片模型是否就绪，未就绪时「批量生成形象」按钮置灰。
 * 改为响应式，启动时由 loadStudioConfig() 从后端拉取。
 */
export const imageReady: Ref<boolean> = ref(false)

/**
 * 对应 shotsView() 里的两个独立开关，别混用：
 *   features.video = isCloud()                                —— 是否云端版，决定「生成类入口显不显示」
 *   features.ready = config.mode==='live' && config.videoReady —— 视频服务是否真能出片，决定按钮可不可点
 * 新工程按云端版建站（有真实账号体系），所以 isCloud() 恒真。
 */
export const isCloud = true
/** 对应 config.mode === 'live' */
export const liveMode: Ref<boolean> = ref(false)
/** 对应 config.videoReady */
export const videoReady: Ref<boolean> = ref(false)
/** 对应 config.textReady：文本模型是否就绪，决定「AI 识别此镜头资产」显示与否 */
export const textReady: Ref<boolean> = ref(false)

/**
 * 对应 /config 的 videoModels / videoModel / videoResolution / textModel。
 * 响应式，由 loadStudioConfig() 填充。
 */
export const videoModels: Ref<string[]> = ref([])
export const videoQualityOptions = ref<Record<string, VideoQualityOptions>>()
/** 后台配置的每个视频模型能力：分辨率 / 时长 / 参考素材开关 / 上限。 */
export const videoCapabilities = ref<Record<string, VideoModelCapability>>({})

/** 当前模型的能力；未配置时返回 undefined。 */
export function videoCapability(model: string): VideoModelCapability | undefined {
  return model ? videoCapabilities.value[model] : undefined
}

/** 当前模型是否允许某类参考素材。未配置时按允许处理，保持旧行为。 */
export function videoAllowsReference(model: string, kind: 'image' | 'video' | 'audio' | 'firstFrame' | 'lastFrame'): boolean {
  const capability = videoCapability(model)
  if (!capability) return true
  const key = kind === 'image' ? 'referenceImages' : kind === 'video' ? 'referenceVideos' : kind === 'audio' ? 'referenceAudios' : kind
  return capability[key] !== false
}
export const videoModel: Ref<string> = ref('')
export const videoResolution: Ref<string> = ref('720p')
export const canvasVideoModel = ref('')
export const canvasVideoResolution = ref('720p')
export const videoPricingRequired = ref(false)
export const generationPricingRequired = ref(false)
export const generationPricedModels = ref<{ text: string[]; image: string[] }>({ text: [], image: [] })
const videoDefaultResolutions = ref<Record<string, string>>({})
const videoOptionsByWorkspace = ref<StudioConfig['videoOptionsByWorkspace']>()
const videoDefaultsByWorkspace = ref<StudioConfig['videoDefaultsByWorkspace']>()
const canvasVideoDefaultResolutions = ref<Record<string, string>>({})
/** 对应 /config 的 textModel（当前文本模型名）；demo 模式下不展示 */
export const textModel: Ref<string> = ref('')
export const storyTextModels = ref<string[]>([])
export const canvasTextModel = ref('')
export const promptOptimizationModel: Ref<string> = ref('')
/**
 * 对应 /config 的 textMaxTokens：文本模型单次输出上限。
 * 画布文本节点的积分预估按它估输出 token —— 后端 QuoteJob 用的就是同一个值，
 * 前端写死一个数必然和后端扣费口径分叉。
 */
export const textMaxTokens: Ref<number> = ref(8192)

/**
 * 对应 /config 的 imageModel / speechModel：站点默认的图片模型和当前配音模型。
 */
export const imageModel: Ref<string> = ref('')
export const canvasImageModel = ref('')
export const speechModel: Ref<string> = ref('')
export const canvasSpeechModel = ref('')
export const canvasSpeechModels = ref<string[]>()

export function isSeedAudioModel(id: string): boolean {
  return id.trim().toLowerCase().startsWith('doubao-seed-audio-1-5')
}
export const canvasAgentModels = ref<StudioConfig['canvasAgentModels']>()
/** 0 表示后台未另设限制，编辑器仍显示原有存储上限。 */
export const canvasPromptLimits = ref<Partial<CanvasPromptLimits>>({})
export const canvasPromptMaxChars = ref(8000)
export const canvasTextMaxChars = ref(20000)

/**
 * 画布节点「自选模型」的候选清单（/config 的 textModels / imageModels）。
 *
 * 为什么不让前端自己写死：模型清单属于站点能力，中转上新就要能选到；
 * 分类（图片 vs 文本 vs 视频）由后端按前缀判定，前端只负责渲染。
 * 空数组时节点卡片会退回「默认模型」一项，不会出现空下拉。
 */
export const textModels: Ref<string[]> = ref([])
export const imageModels: Ref<string[]> = ref([])
export const canvasImageModels: Ref<string[]> = ref([])
export const imageQualityOptions = ref<Record<string, ImageQualityOptions>>()

/**
 * 后台「模型与密钥」里配置的显示别名：`"video:model-id" -> "显示名"`。
 *
 * 只影响界面文案。下拉的 value、任务入参、套餐权限和计费都用原模型 ID，
 * 所以改别名不会改变积分，也不会让历史任务对不上模型。
 */
export const modelAliases: Ref<Record<string, string>> = ref({})

export type ModelKind = 'text' | 'image' | 'video' | 'speech'

/** 模型展示名：有别名用别名，否则回退原名（视频仍保留内置的中文名映射）。 */
export function modelLabel(kind: ModelKind, id: string): string {
  const model = String(id ?? '').trim()
  if (!model) return ''
  const alias = modelAliases.value[`${kind}:${model}`]?.trim()
  if (alias) return alias
  // 历史数据里的模型 ID 可能带大小写差异（例如 Muse-Video-CDN 与
  // muse-video-cdn）；列表用规范 ID 能查到别名，选中值却查不到，
  // 就会出现「列表显示别名、选中后又变回原名」。这里做一次大小写兜底。
  const lower = model.toLowerCase()
  for (const [key, value] of Object.entries(modelAliases.value)) {
    if (!key.startsWith(`${kind}:`)) continue
    if (key.slice(kind.length + 1).trim().toLowerCase() !== lower) continue
    const matched = String(value ?? '').trim()
    if (matched) return matched
  }
  return kind === 'video' ? videoModelName(model) : model
}

/**
 * 对应 /config 的 speechVoices / voiceReady：配音音色下拉数据源。
 * 原项目 state.config.speechVoices 由 store.mjs 启动时 fetch /config 写入，这里对齐。
 */
export const speechVoices: Ref<string[]> = ref([])
export const speechVoiceLabels = ref<Record<string, string>>({})
export const seedAudioVoices = ref<string[]>([])
const speechVoicesByModel = ref<Record<string, string[]>>({})
export function speechVoicesForModel(model: string): string[] {
  return speechVoicesByModel.value[model] ?? (isSeedAudioModel(model) ? seedAudioVoices.value : speechVoices.value)
}
export const speechModelReady = ref<Record<string, boolean>>({})
export const storySpeechModels = ref<string[]>([])
/** 对应 /config 的 voiceReady：独立配音是否就绪，false 时配音入口置灰 */
export const voiceReady: Ref<boolean> = ref(false)
/** 对应 /config 的 imageReferenceReady：参考图编辑（imageEdit）是否可用 */
export const imageReferenceReady: Ref<boolean> = ref(false)

/**
 * 「角色/旁白音色」相关 UI 是否显示。
 *
 * 【2026-11-19 用户要求：口音统一用视频模型自带的声音，AI 生成口音先隐藏】
 * 【2026-11-20 用户加强：把自定义音色都先去掉，就先使用视频模型自己的声音，不要合成声音】
 *
 * 实测结论（cdance2.0-fast，G/H 两组）：把 TTS 音频当参考音频传上去，
 * 模型既不保证念这段音频的台词，也不保证克隆它的音色 —— 男声参考出来的成片仍是女声。
 * 「人物长相 + 指定音色 + 指定台词」三者当前网关同时做不到。
 *
 * 绑了音色的角色，链路是「模型演口型 + 我们后期 TTS 配音 + 原声 duck 混音」。
 * 用户现在不要这条链路，要**完全**用模型自己的声音，所以这个开关关掉之后：
 *   - 资产面板不再出现音色区（AI 生成 / 音色库 / 上传音色 / 音色历史）；
 *   - 配音工作台的「角色与旁白音色」「单句音色覆盖」入口收起；
 *   - 画布节点的音色下拉收起；
 *   - 保存音色 / 试听样音 / 生成配音这类「会调语音模型」的按钮不再出现。
 *
 * 后端侧由 provider.CustomVoiceEnabled（默认 false）同步兜底：即使历史数据里
 * 还绑着音色、镜头里还挂着 previewVideo 副本，也不会再走 TTS、不会再生成
 * 配音副本、导出也不再混入后期音轨，避免「界面没了、后台还在合成」。
 */
export const voiceDesignEnabled: Ref<boolean> = ref(false)

/**
 * 对应 /config 的 videoCatalog：视频单价表。
 * 原版 shot-workspace-ui.js:24 用它算 rate，再渲染「· N 积分/秒」和分段预计积分。
 * 管理员同样能看到单价（原版就是所有人可见），只是结算时不扣积分。
 */
export const videoCatalog: Ref<VideoCatalogRow[]> = ref([])

/**
 * 对应 /config 的 generationCatalog：文本 / 图片 / 配音的计价行。
 *
 * 用户口径：「积分消耗都是要计算的，文本、图片和视频的计算都是和整剧模式和
 * 逐集模式是一样的」。视频有 videoCatalog，其余三类就要有这一张，
 * 否则画布上的文本 / 图片节点压根不显示预估（用户以为这三类免费）。
 * 同一份数据在整剧 / 逐集里由后端报价直接产出，这里只是把单价提前暴露出来。
 */
export const generationCatalog: Ref<GenerationCatalogRow[]> = ref([])

/**
 * 对应 /config 的 dramaReady：短剧模块是否已接入。
 * 后端在 DRAMA_ENABLED=false 或未配数据源时不注册 /dramas 路由，
 * 前端据此隐藏导航入口，避免点进去 404。
 * 默认 true —— 后端默认启用；真拉不到 /config 时也只是多显示一个入口。
 */
export const dramaReady: Ref<boolean> = ref(true)

/**
 * 对应 /config 的 novelCatalogReady：小说库「选题书目」是否开放。
 *
 * 后台「功能开关」关掉后：前端不渲染页签，后端接口 404。
 * 默认 true —— 与后端默认一致；真拉不到 /config 时宁可多显示一个页签，
 * 也不要让本来有数据的站凭空少一个功能。
 */
export const novelCatalogReady: Ref<boolean> = ref(true)

/**
 * 对应 /config 的 entitlements：当前账号生效套餐的权限摘要。
 *
 * 这一层只做体验（隐藏入口 / 收窄下拉），真正的门在服务端 ——
 * 报价、入队、worker 执行三处都会校验，绕过前端直调接口照样 403。
 * 字段缺失一律当「不限」，与后端「空 = 不限」的语义保持一致。
 */
export const entSource: Ref<string> = ref('free')
export const entCanvasAllowed: Ref<boolean> = ref(true)
export const entMaxResolution: Ref<string> = ref('')
export const entLimited: Ref<boolean> = ref(false)

/** 清晰度档位权重，与后端 resolutionRanks 同序：768p 是网关给的中间档，2k 按 1440 算 */
const RESOLUTION_RANK: Record<string, number> = {
  '480p': 480,
  '720p': 720,
  '768p': 768,
  '1080p': 1080,
  '2k': 1440,
  '4k': 2160,
}

/**
 * 按套餐上限裁剪清晰度候选。
 * 没配上限、或候选里认不出的档位一律放行 —— 悄悄删掉用户原本能选的档才是坑。
 */
export function capResolutions(list: string[]): string[] {
  const cap = RESOLUTION_RANK[entMaxResolution.value]
  if (!cap) return list
  const kept = list.filter((r) => {
    const n = RESOLUTION_RANK[r]
    return n === undefined || n <= cap
  })
  return kept
}

export function availableVideoResolutions(model: string, workspace: VideoPricingWorkspace): string[] {
  const tables = videoOptionsByWorkspace.value
  const options = tables?.[workspace] ?? (workspace !== 'canvas' ? tables?.story : undefined)
  if (options) return options[model] || []
  const supported = videoQualityOptions.value
  const allowed = capResolutions(supported ? supported[model]?.resolutions ?? [] : videoResolutions(model))
  if (!videoPricingRequired.value) return allowed
  if (!videoModels.value.includes(model)) return []
  return allowed.filter((resolution) => videoRate(videoCatalog.value, model, resolution, workspace))
}

export function defaultVideoModel(workspace: VideoPricingWorkspace): string {
  return videoDefaultsByWorkspace.value?.[workspace]?.model ??
    (workspace === 'canvas' ? canvasVideoModel.value : videoModel.value)
}

export function defaultVideoResolution(model: string, workspace: VideoPricingWorkspace): string {
  const scoped = videoDefaultsByWorkspace.value?.[workspace]
  if (scoped) return scoped.resolutions?.[model] || scoped.resolution
  const defaults = workspace === 'canvas' ? canvasVideoDefaultResolutions.value : videoDefaultResolutions.value
  const configured = workspace === 'canvas' ? canvasVideoResolution.value : videoResolution.value
  return defaults[model] || configured
}

function applyConfig(c: Partial<StudioConfig>) {
  liveMode.value = c.mode === 'live'
  imageReady.value = Boolean(c.imageReady)
  videoReady.value = Boolean(c.videoReady)
  videoModels.value = c.videoModels || []
  videoQualityOptions.value = c.videoQualityOptions
  videoCapabilities.value = c.videoCapabilities || {}
  // 把后台能力写进 shot-core 的覆盖表，所有直接调用
  // videoResolutions / videoDurationBounds 的旧组件自动生效。
  const resolutionOverrides: Record<string, string[]> = {}
  const durationOverrides: Record<string, [number, number]> = {}
  for (const [model, options] of Object.entries(c.videoQualityOptions || {})) {
    if (options?.resolutions?.length) resolutionOverrides[model] = options.resolutions
    if (options?.duration?.length === 2) durationOverrides[model] = options.duration
  }
  for (const [model, capability] of Object.entries(videoCapabilities.value)) {
    if (capability.resolutions?.length) resolutionOverrides[model] = capability.resolutions
    if (capability.minDuration > 0 && capability.maxDuration >= capability.minDuration) {
      durationOverrides[model] = [capability.minDuration, capability.maxDuration]
    }
  }
  setVideoCapabilityOverrides(resolutionOverrides, durationOverrides)
  videoOptionsByWorkspace.value = c.videoOptionsByWorkspace
  videoDefaultsByWorkspace.value = c.videoDefaultsByWorkspace
  videoModel.value = c.videoModel || ''
  videoResolution.value = c.videoResolution?.trim().toLowerCase() || '720p'
  canvasVideoModel.value = c.canvasVideoModel ?? videoModel.value
  canvasVideoResolution.value = c.canvasVideoResolution?.trim().toLowerCase() || videoResolution.value
  videoDefaultResolutions.value = c.videoDefaultResolutions || {}
  canvasVideoDefaultResolutions.value = c.canvasVideoDefaultResolutions || {}
  videoPricingRequired.value = c.videoPricingRequired === true
  generationPricingRequired.value = c.generationPricingRequired === true
  generationPricedModels.value = {
    text: c.canvasTextModels || [],
    image: c.canvasImageModels || [],
  }
  textModel.value = c.textModel || ''
  storyTextModels.value = c.storyTextModels ?? (textModel.value ? [textModel.value] : [])
  canvasTextModel.value = c.canvasTextModel ?? textModel.value
  promptOptimizationModel.value = c.promptOptimizationModel || ''
  textMaxTokens.value = Number(c.textMaxTokens || 0) || 8192
  imageModel.value = c.imageModel || ''
  canvasImageModel.value = c.canvasImageModel ?? imageModel.value
  speechModel.value = c.speechModel || ''
  canvasSpeechModel.value = c.canvasSpeechModel ?? speechModel.value
  canvasSpeechModels.value = c.canvasSpeechModels
  canvasAgentModels.value = c.canvasAgentModels
  canvasPromptLimits.value = c.canvasPromptLimits ?? {}
  canvasPromptMaxChars.value = c.canvasPromptMaxChars || 8000
  canvasTextMaxChars.value = c.canvasTextMaxChars || 20000
  textReady.value = Boolean(c.textReady)
  textModels.value = c.textModels || []
  imageModels.value = c.imageModels || []
  canvasImageModels.value = c.canvasImageModels ?? imageModels.value
  modelAliases.value = c.modelAliases || {}
  imageQualityOptions.value = c.imageQualityOptions
  speechVoices.value = c.speechVoices || []
  speechVoiceLabels.value = c.speechVoiceLabels || {}
  seedAudioVoices.value = c.seedAudioVoices || []
  speechVoicesByModel.value = c.speechVoicesByModel || {}
  speechModelReady.value = c.speechModelReady || {}
  storySpeechModels.value = c.storySpeechModels ?? c.canvasSpeechModels ?? []
  voiceReady.value = Boolean(c.voiceReady)
  imageReferenceReady.value = Boolean(c.imageReferenceReady)
  videoCatalog.value = c.videoCatalog || []
  generationCatalog.value = c.generationCatalog || []
  const ent = c.entitlements
  entSource.value = ent?.source || 'free'
  entCanvasAllowed.value = ent?.canvas !== false
  entMaxResolution.value = ent?.maxResolution || ''
  entLimited.value = Boolean(ent?.limitations)
  if (ent?.videoModels?.length) {
    const allowed = new Set(ent.videoModels)
    videoModels.value = videoModels.value.filter((m) => allowed.has(m))
  }
  dramaReady.value = c.dramaReady !== false
  novelCatalogReady.value = c.novelCatalogReady !== false
}

let configSession: { userId: string; expiresAt: number; inflight?: Promise<void> } | undefined

/** 价目与套餐权限随账号变化；旧请求完成时不能覆盖新账号的配置。 */
export async function loadStudioConfig(userId?: string, options?: { refresh?: boolean }): Promise<void> {
  if (configSession?.userId !== userId) {
    configSession = userId ? { userId, expiresAt: 0 } : undefined
    applyConfig({})
  }
  const session = configSession
  if (!session || (!options?.refresh && Date.now() < session.expiresAt)) return
  if (session.inflight) return session.inflight

  session.inflight = getConfig()
    .then((config) => {
      if (configSession !== session) return
      applyConfig(config)
      session.expiresAt = Date.now() + 30_000
    })
    .catch(() => { /* 下次进入页面时重试 */ })
    .finally(() => { session.inflight = undefined })
  return session.inflight
}
