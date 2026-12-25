/**
 * 节点提示词 —— 卡片内**一行摘要** + 点开从底部弹出的大编辑器。
 *
 * ## 为什么改成弹层
 *
 * 原版是在卡片下方常驻一个 320×92 的 textarea。实际用下来有两个毛病：
 *
 *   1. **太大**：每个节点下面都挂一块输入框，画布上几个节点并排就是一片文字墙，
 *      画面被挤满，看不出节点之间连了什么。用户原话「每个节点写提示词都显示出来了…太大了」。
 *   2. **太小**：真写起来 92px 只有三行，写一段分镜描述要一直滚，比弹层难用得多。
 *
 * 现在：卡片下只留一行（提示词首句 + 上游条数 + 积分 + 生成），点这一行从底部
 * 拉起一个大编辑器（宽 760、高 62vh）。写的时候够大，不写的时候不占地方。
 *
 * ## 上游数据
 *
 * 后端 `canvas.ResolveRun` 确实会把上游文本拼进提示词（`Upstream` +
 * `upstreamForPrompt`），但界面上**看不见** —— 用户连好线、点生成，不知道
 * 上游到底有没有生效，只能靠猜。这里补两块：
 *
 *   - 摘要条上的 `↑n`：这一格接了几个上游、都能提供什么。
 *   - 弹层里的「上游输入」区：逐条列出上游内容，并给一个「填入提示词」按钮。
 *
 * 那个按钮的语义要和后端对齐：填进去之后，`upstreamForPrompt` 会发现本节点
 * prompt 已包含这段文字而自动去重，不会拼两遍。
 */
<script setup lang="ts">
import { computed, nextTick, ref, useId, watch, type CSSProperties } from 'vue'
import { useVueFlow } from '@vue-flow/core'
import { LoaderCircle, WandSparkles } from 'lucide-vue-next'
import { t } from '@/i18n'
import { defOf, sourceHandles } from '@/canvas3/nodes'
import type { LiveKind } from '@/canvas3/backend'
import { connectedOutput } from '@/canvas3/upstream'
import type { FlowNodeData } from '@/canvas3/adapter'
import { toast } from '@/composables/toast'
import { alertDialog } from '@/composables/confirm'
import { promptOptimizationRequest, type PromptOptimizationKind } from '@/canvas3/promptOptimizer'
import { runBilledCanvasText, useCanvasTextQuote } from '@/canvas3/billedText'
import { uploadMedia } from '@/api/workspace'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { useProjectStore } from '@/stores/project'
import { assetUrl } from '@/assets'
import type { ManagedCanvasTemplate } from '@/canvas3/managedTemplates'
import CanvasTemplateDialog from './CanvasTemplateDialog.vue'
import { useAuthStore } from '@/stores/auth'
import CnIcon from './CnIcon.vue'
import PromptLibraryDialog from './PromptLibraryDialog.vue'
import CameraMovementDialog from './CameraMovementDialog.vue'
import type { PromptPreset } from './promptLibraryPresets'
import { formatMovementPrompt, type CameraMovementPreset } from './cameraMovements'
import { canvasCharacterCount, type VideoConfig } from './nodeShared'
import {
  availableVideoResolutions,
  canvasImageModel as imageModel,
  canvasPromptLimits,
  canvasPromptMaxChars,
  canvasTextModel as textModel,
  defaultVideoResolution,
  generationCatalog,
  generationPricedModels,
  generationPricingRequired,
  canvasImageModels as imageModels,
  isSeedAudioModel,
  loadStudioConfig,
  modelLabel,
  promptOptimizationModel,
  videoAllowsReference,
  videoCapability,
  canvasSpeechModel as speechModel,
  canvasSpeechModels,
  textMaxTokens,
  textModels,
  videoCatalog,
  canvasVideoModel as videoModel,
  videoModels,
} from '@/config/studio'
import {
  estimateCallCredits,
  estimateTextCredits,
  generationRate,
  resolveVideoResolution,
  videoRate,
} from '@/utils/shot-core'

const props = defineProps<{
  /** 提示词（v-model） */
  modelValue: string
  /** 节点选定的模型。 */
  model?: string
  kind: LiveKind
  /** 仅图片、视频和音频生成节点开放 DeepSeek 提示词优化。 */
  optimizeKind?: PromptOptimizationKind
  characterPresets?: boolean
  characterName?: string
  running: boolean
  /** 缺前端条件（没模型 / 没提示词）时的禁用原因 */
  disabledReason?: string
  /** 本节点 id —— 算上游要用它。不传就退化成「没有上游信息」。 */
  nodeId?: string
  /**
   * 节点自己上传的参考素材（`data.refs`）。
   *
   * 和后端 `canvas.nodeRefs()` 读同一个键，两边必须一致 ——
   * 前端改的是这份数据，后端靠它把 @ 到的素材排到最前。
   */
  refs?: unknown[]
  /** 底部参数栏展示用：比例 / 清晰度 / 时长（节点自己有值时传进来） */
  ratio?: string
  resolution?: string
  duration?: number
  /** 视频设置浮层用：可选清晰度、时长区间、生成音频 / 数量 / 合规校验 */
  resolutions?: string[]
  durationMin?: number
  durationMax?: number
  durationFromPrompt?: boolean
  audio?: boolean
  /** 图片设置浮层用：尺寸档位（比例复用上面的 ratio） */
  size?: string
  sizes?: ReadonlyArray<readonly [string, string]> | Array<{ value: string; label: string }>
  quality?: string
  qualities?: string[]
  /** 没有内置参数、但需要齿轮入口的节点（音频）：自定义设置放 #settings 插槽 */
  showSettings?: boolean
  settingsSummary?: string
  /** 视频生成节点的首尾帧与参考图设置。 */
  videoConfig?: VideoConfig
  /** 底部「文生视频 / 文生图」这类模式标签 */
  modeLabel?: string
  /** 视频节点已经追加的运镜（可多条，落节点 data，刷新后还在） */
  movements?: CameraMovementPreset[]
  /** 文本节点：当前是否为「提示词反推」模式。 */
  reverse?: boolean
  pricingFeature?: string
}>()

const emit = defineEmits<{
  'character-select': [preset?: ManagedCanvasTemplate]
  'update:modelValue': [value: string]
  'update:model': [value: string]
  'update:ratio': [value: string]
  'update:resolution': [value: string]
  'update:duration': [value: number]
  'update:audio': [value: boolean]
  'update:size': [value: string]
  'update:quality': [value: string]
  'update:videoConfig': [value: VideoConfig]
  /** 参考素材变了（上传/删除），由节点写回 data.refs 并标脏 */
  'update:refs': [value: unknown[]]
  /** 运镜列表变化（追加/移除） */
  'update:movements': [value: CameraMovementPreset[]]
  /** 文本节点：切换提示词反推模式 */
  'update:reverse': [value: boolean]
  generate: []
}>()

/** 展开态：同一块面板在画布上放大到 800×600，不另开弹窗。 */
const expanded = ref(false)
const auth = useAuthStore()
const optimizingPrompt = ref(false)
type PromptMenu = 'refs' | 'presets' | 'more' | 'model' | 'settings'
const pop = ref<PromptMenu | ''>('')
const panelEl = ref<HTMLElement | null>(null)
const mentionMenuEl = ref<HTMLElement | null>(null)
const moreButtonEl = ref<HTMLButtonElement | null>(null)
const moreMenuEl = ref<HTMLElement | null>(null)
const morePosition = ref<CSSProperties>({})
const settingsButtonEl = ref<HTMLButtonElement | null>(null)
const settingsMenuEl = ref<HTMLElement | null>(null)
const videoSettingsScroll = ref<HTMLElement | null>(null)
const settingsPosition = ref<CSSProperties>({})
const settingsMenuId = useId()
const promptCountId = useId()
const mentionPosition = ref<CSSProperties>({})
/** 预设提示词库弹窗（对齐参考工作台的三页签提示词库）。 */
const libraryOpen = ref(false)
const templateDialog = ref<'character' | 'shot'>()
const shotTemplateIcon = assetUrl('jt.png')
const characterTemplateIcon = assetUrl('xx.png')
const movementIcon = assetUrl('yj.png')
/** 运镜广场弹窗。 */
const movementOpen = ref(false)
/** 打开运镜广场那一刻的光标位置：选中的运镜要插回这里，而不是永远追加到末尾。 */
const movementAnchor = ref<{ start: number; end: number } | null>(null)

const defaultModels = { text: textModel, image: imageModel, video: videoModel, audio: speechModel }
const modelKindLabels = { text: '文本模型', image: '图片模型', video: '视频模型', audio: '配音模型' }
/** 提示词反推当前唯一开放的模型；其它模型先灰度。 */
const promptReverseModel = 'qwen4-max'
const effectiveModel = computed(() => {
  if (props.kind === 'text' && props.reverse) return promptReverseModel
  const defaultModel = defaultModels[props.kind].value
  return props.model?.trim() || defaultModel
})
const seedAudio = computed(() => props.kind === 'audio' && isSeedAudioModel(effectiveModel.value))
const supportsMediaMentions = computed(
  () => props.kind === 'image' || props.kind === 'video' || seedAudio.value || (props.kind === 'text' && Boolean(props.reverse)),
)

const options = computed<string[]>(() => {
  const kind = props.kind
  if (kind === 'audio') return canvasSpeechModels.value ?? (speechModel.value ? [speechModel.value] : [])
  if (kind === 'video') return videoModels.value.filter((name) => availableVideoResolutions(name, 'canvas').length > 0)
  let list =
    kind === 'text' ? textModels.value : imageModels.value
  if (kind === 'text' && props.reverse) {
    // 反推模式把所有文本模型都列出来，只开放 qwen4-max，其它置灰；
    // 不先按计价过滤，否则灰度中的模型会直接消失，用户看不到原因。
    const all = list.length ? list : [defaultModels.text.value].filter(Boolean)
    return [promptReverseModel, ...all.filter((name) => name !== promptReverseModel)]
  }
  if (generationPricingRequired.value) {
    list = list.filter((name) => generationPricedModels.value[kind].includes(name))
  }
  if (!list.length) list = [defaultModels[kind].value].filter(Boolean)
  return list
})

/** 下拉文案：有别名显示别名，value 仍是原模型 ID。 */
function optionLabel(id: string) {
  return modelLabel(props.kind === 'audio' ? 'speech' : props.kind, id)
}

/** 提示词反推模式下只开放 qwen4-max，其它模型显示但置灰。 */
function modelDisabled(name: string): boolean {
  return props.kind === 'text' && Boolean(props.reverse) && name !== promptReverseModel
}

function toggleReverse() {
  emit('update:reverse', !props.reverse)
  closePopovers()
}

const modelKindLabel = computed(() => t(modelKindLabels[props.kind]))

function pickModel(name: string) {
  if (!name || modelDisabled(name)) return
  emit('update:model', name)
  closePopovers()
}

const placeholder = computed(() => {
  if (seedAudio.value) return t('描述要生成的对白、环境声、音效或配乐，可用 @ 指定参考音色')
  if (props.kind === 'audio') return t('输入要朗读的台词或旁白')
  if (props.kind === 'text' && props.reverse) return t('描述你的反推想法，@ 引用左侧的视频或图片')
  if (props.kind === 'text') return t('描述你想生成的画面，@ 引用素材')
  return t('描述你想要生成的画面，@ 引用素材')
})

/**
 * libtv 的快捷卡：视频 5 组、图片 3 组；点开后是一组可追加到提示词的短语。
 * 这些短语只是拼进输入框，不会绕过用户自己再改，所以每条都能继续编辑。
 */
interface QuickGroup {
  key: string
  label: string
  icon: string
  items: string[]
}

const quickGroups = computed<QuickGroup[]>(() => {
  const all: QuickGroup[] = [
    {
      key: 'style',
      label: t('风格'),
      icon: 'sparkles',
      items: [
        '电影感写实，胶片颗粒，浅景深',
        '日系清新，柔和自然光',
        '国风写实，东方美学',
        '赛博朋克，霓虹反光',
      ],
    },
    {
      key: 'palette',
      label: t('配色'),
      icon: 'photo',
      items: ['冷色调，蓝青对比', '暖色调，琥珀色灯光', '低饱和，灰调', '高对比，强色彩'],
    },
    {
      key: 'composition',
      label: t('构图'),
      icon: 'layout-grid',
      items: ['中心构图', '三分法构图', '对称构图', '大面积留白'],
    },
    {
      key: 'rhythm',
      label: t('节奏'),
      icon: 'music',
      items: ['缓慢推轨', '快速切换', '长镜头跟拍', '静止固定镜头'],
    },
    {
      key: 'camera',
      label: t('相机'),
      icon: 'camera',
      items: ['35mm 手持，轻微呼吸感', '50mm 定焦，浅景深', '24mm 广角，空间纵深', '85mm 长焦，压缩背景'],
    },
  ]
  if (props.kind === 'video') return all
  if (props.kind === 'image') return all.slice(0, 3)
  return []
})

const modeText = computed(() => {
  if (props.kind === 'text' && props.reverse) return t('提示词反推')
  if (props.modeLabel) return props.modeLabel
  if (props.kind === 'text') return t('文本')
  if (props.kind === 'audio') return t('音频')
  if (props.kind === 'image') return t('文生图')
  return t('文生视频')
})

const ratioText = computed(() => {
  const value = String(props.ratio || '').trim()
  return value
})

/** LibTV 视频设置浮层里的比例档位。 */
const ratioOptions = [
  { value: '', label: 'Auto' },
  { value: '16:9', label: '16:9' },
  { value: '9:16', label: '9:16' },
  { value: '4:3', label: '4:3' },
  { value: '1:1', label: '1:1' },
  { value: '3:4', label: '3:4' },
  { value: '21:9', label: '21:9' },
]

const resolutionOptions = computed(() => props.resolutions ?? availableVideoResolutions(effectiveModel.value, 'canvas'))

const durationValue = computed(() => props.duration ?? 5)
const durationMin = computed(() => Math.max(1, Math.round(Number(props.durationMin) || 2)))
const durationMax = computed(() => Math.max(durationMin.value, Math.round(Number(props.durationMax) || 30)))
const durationError = computed(() => {
  if (props.durationMin === undefined || props.durationMax === undefined) return ''
  const value = durationValue.value
  const min = durationMin.value
  const max = durationMax.value
  if (Number.isInteger(value) && value >= min && value <= max) return ''
  if (props.durationFromPrompt) {
    if (!Number.isInteger(value)) return t('提示词中的视频时长为 {0} 秒，请改成整数秒。', String(value))
    return t('当前模型「{0}」不支持 {1} 秒（支持 {2}–{3} 秒）。请选择支持该时长的模型，或修改提示词中的时长。',
      modelLabel('video', effectiveModel.value), String(value), String(min), String(max))
  }
  return t('请将视频时长调到 {0}–{1} 秒的整数', String(min), String(max))
})
// generate_audio 只表示「模型返回的视频要不要带声音」，
// 与是否接入参考音频无关：参考音频是给人物做音色参考的。
const audioOn = computed(() => props.audio !== false)

/**
 * 原生带声音的视频模型。cdance2.5-0807 的 generate_audio 默认 true，
 * 弹层里给它一个「是否开启声音」开关；不支持的模型不展示这个开关，避免误导。
 */
const AUDIO_MODELS = [
  'cdance2.5-0807',
  'doubao-seedance-2-5-260628',
  'doubao-seedance-2-5-flash-261115',
]
const videoAudioSupported = computed(
  () => props.kind === 'video' && AUDIO_MODELS.includes(effectiveModel.value),
)

const sizeOptions = computed<Array<{ value: string; label: string }>>(() => {
  const list = (props.sizes || []) as Array<readonly [string, string] | { value: string; label: string }>
  return list
    .map((item) => {
      if ('value' in item) {
        return { value: String(item.value || ''), label: String(item.label || item.value || '') }
      }
      const pair = item as readonly [string, string]
      return { value: String(pair[0] || ''), label: String(pair[1] || pair[0] || '') }
    })
    .filter((item) => item.value || item.label)
})

const imageQualityLabels: Record<string, string> = {
  low: '低',
  medium: '中',
  high: '高',
  xhigh: '超高',
  max: '最高',
}

function imageQualityLabel(value: string) {
  if (!value) return t('自动')
  return imageQualityLabels[value] ? t(imageQualityLabels[value]) : value
}

const paramsSummary = computed(() => {
  if (props.kind === 'image') {
    const sizeLabel = sizeOptions.value.find((item) => item.value === String(props.size || ''))?.label || ''
    return [ratioText.value || 'Auto', props.quality ? imageQualityLabel(props.quality) : sizeLabel].filter(Boolean).join(' ')
  }
  if (props.kind !== 'video') return props.settingsSummary || ''
  return [
    ratioText.value || 'Auto',
    String(props.resolution || resolutionOptions.value[0] || '').toUpperCase(),
    `${durationValue.value}s`,
  ]
    .filter(Boolean)
    .join(' ')
})

// ---------------------------------------------------------------------------
// 视频生成模式
// ---------------------------------------------------------------------------

const videoConfig = computed<VideoConfig>(() => {
  const cfg = props.videoConfig
  return {
    mode: cfg?.mode || 'reference',
    firstFrame: String(cfg?.firstFrame || ''),
    lastFrame: String(cfg?.lastFrame || ''),
    referenceImages: Array.isArray(cfg?.referenceImages) ? cfg.referenceImages.filter(Boolean) : [],
    referenceVideos: Array.isArray(cfg?.referenceVideos) ? cfg.referenceVideos.filter(Boolean) : [],
    referenceAudios: Array.isArray(cfg?.referenceAudios) ? cfg.referenceAudios.filter(Boolean) : [],
  }
})

const videoMode = computed(() => videoConfig.value.mode)
const videoFrameMode = computed(() => props.kind === 'video' && videoMode.value === 'frames')
const videoAudioMentions = computed(() => promptParts.value.filter((part) => part.mention?.kind === 'audio'))
const videoSupportsAudioReferences = computed(() => videoAllowsReference(effectiveModel.value, 'audio'))
const videoCanAddAudioReference = computed(() => !videoFrameMode.value && videoSupportsAudioReferences.value)
const videoSupportsFrames = computed(() => videoAllowsReference(effectiveModel.value, 'firstFrame'))
const videoFramesError = computed(() => {
  if (!videoFrameMode.value) return ''
  if (!videoSupportsFrames.value) return t('当前视频通道不支持首尾帧，请切换到参考素材模式。')
  return videoAudioMentions.value.length > 0
    ? t('首尾帧模式不支持参考音频，请移除提示词中的 @音频引用。')
    : ''
})
const videoAudioReferenceError = computed(() => props.kind === 'video' && !videoSupportsAudioReferences.value &&
  videoAudioMentions.value.length > 0 ? t('当前视频通道不支持参考音频，请移除提示词中的 @音频引用。') : '')

function patchVideoConfig(patch: Partial<VideoConfig>) {
  emit('update:videoConfig', { ...videoConfig.value, ...patch })
}

function setVideoMode(mode: VideoConfig['mode']) {
  if (mode === videoMode.value) return
  patchVideoConfig({ mode })
}

function setFrame(kind: 'firstFrame' | 'lastFrame', value: string) {
  patchVideoConfig({ [kind]: value } as Partial<VideoConfig>)
}

type RefKind = 'referenceImages' | 'referenceVideos' | 'referenceAudios'

function toggleReference(kind: RefKind, url: string) {
  const current = videoConfig.value[kind]
  const next = referenceOn(kind, url) ? current.filter((item) => canvasMediaKey(item) !== canvasMediaKey(url)) : [...current, url]
  patchVideoConfig({ [kind]: next } as Partial<VideoConfig>)
}

function referenceOn(kind: RefKind, url: string) {
  return videoConfig.value[kind].some((item) => canvasMediaKey(item) === canvasMediaKey(url))
}

function canvasMediaKey(url: string) {
  return mediaFallback(mediaUrl(url)).replace(/^(\/media\/[^?#]+)[?#].*$/, '$1')
}

const selectedMediaLabel = computed(() => {
  const map = new Map<string, string>()
  for (const item of mentionables.value) map.set(item.url, item.name)
  for (const item of audioCandidates.value) map.set(item.url, item.name)
  return map
})

function mediaName(url: string) {
  return selectedMediaLabel.value.get(url) || t('已选素材')
}

const videoModeOptions = computed(() => [
  {
    value: 'frames' as const,
    label: t('首尾帧'),
  },
  {
    value: 'reference' as const,
    label: t('参考素材'),
  },
])

function pickRatio(value: string) {
  emit('update:ratio', value)
}

function pickResolution(value: string) {
  emit('update:resolution', value)
}

function setDuration(event: Event) {
  const value = Math.round(Number((event.target as HTMLInputElement).value))
  if (Number.isFinite(value)) emit('update:duration', value)
}

function setAudio(value: boolean) {
  emit('update:audio', value)
}

function showAudioHelp() {
  void alertDialog(
    t('这个开关控制模型输出的音轨。参考音频用于引导声音，支持的素材组合由所选视频通道决定。'),
    { title: t('生成音频说明'), confirmText: t('知道了') },
  )
}

function closePopovers() {
  pop.value = ''
}

function dismissSettings() {
  closePopovers()
  settingsButtonEl.value?.focus({ preventScroll: true })
}

function togglePop(name: PromptMenu) {
  closeAt()
  pop.value = pop.value === name ? '' : name
  if (pop.value === 'model') void loadStudioConfig(auth.user?.id, { refresh: true })
  if (pop.value === 'settings' && props.kind === 'video') {
    void nextTick(() => videoSettingsScroll.value?.focus({ preventScroll: true }))
  }
}

function onOutsidePointerDown(event: PointerEvent) {
  const target = event.target
  if (!(target instanceof Element)) return
  if (pop.value) {
    const menu = target.closest(`[data-prompt-menu="${pop.value}"], [data-prompt-toggle="${pop.value}"]`)
    if (!moreMenuEl.value?.contains(target) && !settingsMenuEl.value?.contains(target) &&
      (!menu || !panelEl.value?.contains(menu))) closePopovers()
  }
  if (atOpen.value && target !== textareaEl.value && !mentionMenuEl.value?.contains(target)) closeAt()
}

function focusPromptAtEnd() {
  requestAnimationFrame(() => {
    const el = textareaEl.value
    if (!el) return
    const position = el.value.length
    el.focus()
    el.setSelectionRange(position, position)
  })
}

/** 等 v-model 把新文本写回 textarea 后，再把光标放到指定字符位置。 */
function focusPromptAt(position: number) {
  nextTick(() => {
    requestAnimationFrame(() => {
      const el = textareaEl.value
      if (!el) return
      const pos = Math.max(0, Math.min(position, el.value.length))
      el.focus()
      el.setSelectionRange(pos, pos)
    })
  })
}

function appendPrompt(text: string) {
  const current = props.modelValue.trimEnd()
  const sep = current && !/[，,。；;、\s]$/.test(current) ? '，' : ''
  emit('update:modelValue', `${current}${sep}${text}`)
  closePopovers()
  focusPromptAtEnd()
}

function selectCharacter(preset?: ManagedCanvasTemplate) {
  emit('character-select', preset)
  closePopovers()
  focusPromptAtEnd()
}

/** 打开提示词库；原来的小弹层不再使用。 */
function openPromptLibrary() {
  closePopovers()
  libraryOpen.value = true
}

/** 从提示词库选一条：整段追加到当前提示词后面，并保留用户已经写的内容。 */
function fillLibraryPrompt(preset: PromptPreset) {
  const text = String(preset.text || '').trim()
  if (!text) return
  const current = props.modelValue.trimEnd()
  emit('update:modelValue', current ? `${current}\n${text}` : text)
  closePopovers()
  focusPromptAtEnd()
}

/**
 * 从提示词里去掉运镜的整句。
 *
 * 插入时如果前面没有标点会自动补一个逗号；删除时把这个「搭便车」的逗号
 * 一并收走，否则提示词会留下 `参考，` 后面直接接下一句的孤零零逗号。
 */
function removeMovementPhrase(text: string, movement: CameraMovementPreset) {
  const phrase = formatMovementPrompt(movement)
  const at = text.indexOf(phrase)
  if (at < 0) return text
  let before = text.slice(0, at)
  const after = text.slice(at + phrase.length)
  if (/[，,]$/.test(before) && (!after || /^[，,。；;、\s]/.test(after))) {
    before = before.slice(0, -1)
  }
  return `${before}${after}`.replace(/\n{3,}/g, '\n\n').trimEnd()
}

/**
 * 选运镜：把整句「追加」到打开广场时的光标位置。
 *
 * 不再替换上一条：同一个镜头可以同时写「镜头前推」+「镜头上摇」，
 * 两条都保留在提示词里，镜像层按条高亮。chip 也按条显示，点哪条的 ✕
 * 只删那一条。
 */
function applyMovement(movement: CameraMovementPreset) {
  const el = textareaEl.value
  const value = el?.value ?? props.modelValue
  const anchor = movementAnchor.value
  let start = anchor?.start ?? el?.selectionStart ?? value.length
  let end = anchor?.end ?? el?.selectionEnd ?? start
  start = Math.max(0, Math.min(start, value.length))
  end = Math.max(start, Math.min(end, value.length))

  const phrase = formatMovementPrompt(movement)
  const before = value.slice(0, start)
  // 整句本身以句号收尾；如果光标后面正好是逗号/分号，吃掉它，
  // 否则会出现 `…。，镜头…` 这种两个标点连在一起的结果。
  const after = value.slice(end).replace(/^[，,。；;、]\s*/, '')
  // 光标夹在文字中间时补一个逗号，避免 `参考运镜：…` 粘成一个词。
  const lead = before && !/[\s，,。；;、：:\n]$/.test(before) ? '，' : ''
  const inserted = `${lead}${phrase}`
  emit('update:modelValue', `${before}${inserted}${after}`)
  emit('update:movements', [...(props.movements || []), movement])
  movementOpen.value = false
  movementAnchor.value = null
  closePopovers()
  closeAt()
  focusPromptAt(before.length + inserted.length)
}

/** 移除某一条运镜 chip 时，把对应的整句一起删掉。 */
function clearMovement(index: number) {
  const movement = (props.movements || [])[index]
  if (!movement) return
  const value = textareaEl.value?.value ?? props.modelValue
  const at = value.indexOf(formatMovementPrompt(movement))
  const next = removeMovementPhrase(value, movement)
  emit('update:modelValue', next)
  emit(
    'update:movements',
    (props.movements || []).filter((_, i) => i !== index),
  )
  if (at >= 0) focusPromptAt(at)
  else focusPromptAtEnd()
}

function openMovementPicker() {
  const el = textareaEl.value
  const length = el?.value.length ?? props.modelValue.length
  const start = el?.selectionStart ?? length
  const end = el?.selectionEnd ?? start
  movementAnchor.value = { start, end }
  closePopovers()
  movementOpen.value = true
}

function clearPrompt() {
  emit('update:modelValue', '')
  closePopovers()
}

async function copyPrompt() {
  const text = props.modelValue.trim()
  if (!text) {
    toast(t('提示词为空'), true)
    return
  }
  try {
    await navigator.clipboard.writeText(text)
    toast(t('提示词已复制'))
    closePopovers()
  } catch {
    toast(t('复制失败，请手动选择文本'), true)
  }
}

/** 「角色库」/「@」入口：在光标处补一个 @，让现有 @ 菜单弹出来。 */
function beginMention() {
  const el = textareaEl.value
  const value = el?.value ?? props.modelValue
  const caret = el?.selectionStart ?? value.length
  const head = value.slice(0, caret)
  const tail = value.slice(el?.selectionEnd ?? caret)
  const needSpace = head.length > 0 && !/\s$/.test(head)
  const inserted = `${needSpace ? ' ' : ''}@`
  emit('update:modelValue', head + inserted + tail)
  atAnchor = head.length + inserted.length - 1
  atQuery.value = ''
  atIndex.value = 0
  atOpen.value = mentionChoices.value.length > 0
  closePopovers()
  focusPromptAt(head.length + inserted.length)
}

/**
 * 积分预估。
 *
 * 拿不到计价行时显示「未配置」而不是 0 —— 显示 0 会让用户以为免费，
 * 而实际点下去后端会按 409 拦下来（或者按默认价扣）。
 */
const cost = computed(() => {
  if (durationError.value) return null
  const m = effectiveModel.value
  if (!m) return null
  if (props.kind === 'text') {
    const feature = props.reverse ? 'canvas-prompt-reverse' : 'text'
    const rate = generationRate(generationCatalog.value, feature, m, 'canvas', '', 'rewrite')
    return estimateTextCredits(rate, props.modelValue.length, textMaxTokens.value)
  }
  if (props.kind === 'image') {
    return estimateCallCredits(generationRate(generationCatalog.value, props.pricingFeature || 'image', m, 'canvas', '', 'image'))
  }
  if (props.kind === 'audio') {
    return estimateCallCredits(generationRate(generationCatalog.value, props.pricingFeature || 'speech', m, 'canvas', '', 'speech'))
  }
  const resolution = resolveVideoResolution(m, props.resolution, defaultVideoResolution(m, 'canvas'))
  const rate = videoRate(videoCatalog.value, m, resolution, 'canvas')
  return estimateCallCredits(rate, Math.ceil(durationValue.value || 5))
})

const costText = computed(() => {
  if (cost.value === null) return ''
  return t('约 {0} 积分', String(cost.value))
})

/** libtv 底栏只露一个「⚡ 5 / ⚡ 140」的小数字，完整说明放 title。 */
const costShort = computed(() => {
  if (cost.value === null) return ''
  return String(cost.value)
})

const pricingReason = computed(() => {
  if (props.kind === 'audio' && canvasSpeechModels.value === undefined) return ''
  if (!options.value.length) return t('画布暂未开放此类模型')
  if (!options.value.includes(effectiveModel.value)) return t('当前工作区无法使用这个模型，请重新选择')
  if (props.kind === 'video' && !resolutionOptions.value.includes(props.resolution || '')) {
    return t('当前清晰度未配置画布积分计价，请改选清晰度')
  }
  return ''
})

// ---------------------------------------------------------------------------
// 上游输入
// ---------------------------------------------------------------------------

const flow = useVueFlow()
const inputNode = computed(() => props.nodeId ? flow.findNode(props.nodeId) : undefined)
// textarea 将旧提示词中的 CRLF 转成 LF，引用与光标须使用相同的字符位置。
const editorPrompt = computed(() => props.modelValue.replace(/\r\n?/g, '\n'))
const promptCount = computed(() => canvasCharacterCount(props.modelValue))
const promptLimit = computed(() => {
  const configured = canvasPromptLimits.value[props.kind] || canvasPromptMaxChars.value
  const template = props.characterName ? inputNode.value?.data.characterTemplate?.prompt : ''
  // 形象模板不计入手写字数，但保存时仍须为模板与分隔换行留出空间。
  const storageLimit = canvasPromptMaxChars.value - (template ? canvasCharacterCount(template) + 1 : 0)
  return Math.max(0, Math.min(configured, storageLimit))
})
const promptOverLimit = computed(() => promptCount.value > promptLimit.value)
const promptLimitError = computed(() => promptOverLimit.value ? t('超出字数限制，请缩短至 {0} 字以内', promptLimit.value) : '')
const canGenerate = computed(() =>
  !props.running && !optimizingPrompt.value && !promptOverLimit.value &&
  ((props.kind === 'text' && props.reverse) || !!props.modelValue.trim() || !!props.characterName ||
    (props.kind === 'audio' && Boolean(upstreamText.value || inputNode.value?.data.voiceCharacter))) &&
  !pricingReason.value && !durationError.value && !videoFramesError.value && !videoAudioReferenceError.value &&
  (props.kind !== 'video' || resolutionOptions.value.length > 0) &&
  (!props.disabledReason || !!props.model),
)
const canDisconnectInputs = computed(() => !props.running && !inputNode.value?.data.canvasReadonly && !!inputNode.value?.data.emit?.disconnectInputs)
const inlinePanelStyle = computed<CSSProperties | undefined>(() => {
  const canvasWidth = flow.dimensions.value.width
  const { x, zoom } = flow.viewport.value
  const margin = 12
  const availableWidth = canvasWidth - 2 * margin
  if (expanded.value || availableWidth <= 0 || zoom <= 0) return

  const width = Math.min(props.kind === 'video' ? 880 : 660, availableWidth / zoom)
  const node = props.nodeId ? flow.findNode(props.nodeId) : undefined
  if (!node) return { width: `${width}px` }

  const center = x + (node.computedPosition.x + node.dimensions.width / 2) * zoom
  const edgeInset = margin + (width * zoom) / 2
  const clampedCenter = Math.max(edgeInset, Math.min(center, canvasWidth - edgeInset))
  return { width: `${width}px`, maxWidth: 'none', left: `${(clampedCenter - center) / zoom}px` }
})

/**
 * 点输入框时把画布缩放到当前节点。
 *
 * 画布经常停在 60%~80% 看全局，点进提示词后文字很小。这里用 fitView
 * 把当前节点框到视口里，最大 1.15 倍，避免一下怼到脸上；已经在 1.15
 * 以上就不再动，免得每次点输入框都重新对焦。
 */
let lastNodeFocusAt = 0
function focusNodeOnCanvas() {
  if (expanded.value || !props.nodeId) return
  const now = Date.now()
  if (now - lastNodeFocusAt < 600) return
  lastNodeFocusAt = now
  const node = flow.findNode(props.nodeId)
  if (!node) return
  const zoom = flow.viewport.value?.zoom || 1
  if (zoom >= 1.15) return
  void flow.fitView({
    nodes: [props.nodeId],
    padding: 0.18,
    maxZoom: 1.15,
    duration: 260,
  })
}

interface UpstreamItem {
  edgeId: string
  /** text / image / video / audio / file */
  kind: string
  /** 上游节点名，用于「这行字是从哪个节点来的」 */
  from: string
  /** 文本内容（只有文本类才有） */
  text: string
  /** 媒体地址（只有媒体类才有） */
  url: string
  voiceCharacter?: string
}

/**
 * 一条可被 `@` 引用的媒体素材。
 *
 * 名字就是节点标题（用户给节点起的名字），或者自己上传时填的名字。
 * 提示词里写 `@这个名字`，后端 `byMention()` 就会把这张图提到最前。
 */
interface Mentionable {
  /** 引用名 —— 提示词里 @ 的那个词 */
  name: string
  /** 可直接预览的地址（已过 mediaUrl） */
  url: string
  /** image | video | audio */
  kind: 'image' | 'video' | 'audio'
  /** 来源说明：上游节点名、「自己上传」或「资产库」 */
  from: string
  /** 缩略图（视频取首帧不行，直接给个标记） */
  thumb: string
  /** 资产库里的条目：选中时要同时写进 node.refs，后端才认这个 @ */
  source?: 'upstream' | 'upload' | 'asset'
  edgeId?: string
  /** 资产 id（只用于展示 / 去重，不发给后端） */
  assetId?: string
}

/**
 * 收集本节点左侧接进来的内容。
 *
 * 只读 vue-flow 里现成的边和节点产物，不查后端 —— 用户连完线、上游还没跑时，
 * 这里立刻就能告诉他「接到了，但上游还没产出」，而不是等点了生成才报错。
 */
const upstream = computed<UpstreamItem[]>(() => {
  const id = props.nodeId
  if (!id) return []
  const out: UpstreamItem[] = []
  for (const edge of flow.edges.value) {
    if (edge.target !== id) continue
    const source = flow.findNode(edge.source)
    if (!source) continue
    const data = source.data as FlowNodeData & Record<string, unknown>
    const nodeType = String(source.type || '')
    // 兼容没有端口名或仍带 out- 前缀的旧边，以及只保存媒体字段的节点。
    const port = edge.sourceHandle?.replace(/^out-/, '') || sourceHandles(nodeType)[0]?.id || ''
    const item = connectedOutput(flow.edges.value, flow.findNode, source, port)
    // 名字必须和后端 `upstreamNamed()` 取的一致：那边取 node.Title，
    // 而 title 由 adapter.fromFlow 写成 `data.label || 节点定义默认名`。
    // 这里若退化成 source.id（`node-abc123`），菜单里能看到、点了也插进去了，
    // 但存盘后 title 是「图片生成」，后端按名字一条都匹配不上 —— 静默失效。
    const label = String(data.label || defOf(nodeType)?.label || source.id).trim() || source.id
    if (!item) {
      out.push({ edgeId: edge.id, kind: guessKind(port), from: label, text: '', url: '' })
      continue
    }
    const type = String(item.dataType || '')
    if (type === 'STRING') {
      out.push({ edgeId: edge.id, kind: 'text', from: label, text: String(item.value ?? ''), url: '' })
    } else {
      const value = (item.value || {}) as { url?: string }
      out.push({
        edgeId: edge.id,
        kind: type === 'IMAGE' ? 'image' : type === 'VIDEO' ? 'video' : type === 'AUDIO' ? 'audio' : guessKind(port),
        from: label,
        text: '',
        url: String(value.url || ''),
        voiceCharacter: data.voiceCharacter?.trim(),
      })
    }
  }
  return out
})

function guessKind(port: string): string {
  if (port.includes('image')) return 'image'
  if (port.includes('video')) return 'video'
  if (port.includes('audio')) return 'audio'
  return 'text'
}

/** 能当提示词用的上游文本（文本节点的正文；媒体节点的描述没有产物，不算）。 */
const upstreamText = computed(() =>
  upstream.value
    .filter((u) => u.kind === 'text' && u.text.trim())
    .map((u) => u.text.trim())
    .join('\n\n'),
)

const upstreamReady = computed(() => upstream.value.filter((u) => u.text.trim() || u.url).length)
const upstreamMedia = computed(() => upstream.value.filter((item) => item.url && ['image', 'video', 'audio'].includes(item.kind)))

function kindLabel(kind: string): string {
  if (kind === 'image') return t('图片')
  if (kind === 'video') return t('视频')
  if (kind === 'audio') return t('音频')
  return t('文本')
}

/** 音频没有缩略图，用「♫」；视频「▶」；图片「图」。 */
function mediaGlyph(kind: string): string {
  if (kind === 'video') return '▶'
  if (kind === 'audio') return '♫'
  return '图'
}

function shortText(text: string, max = 46): string {
  const one = text.replace(/\s+/g, ' ').trim()
  return one.length > max ? one.slice(0, max) + '…' : one
}

/**
 * 把上游文本追加进提示词。
 *
 * 用追加而不是覆盖：用户可能已经在里面写了镜头要求，覆盖会把它删掉。
 * 追加后由后端 `upstreamForPrompt` 去重（它按整段包含判定）。
 */
function fillUpstream() {
  const text = upstreamText.value
  if (!text) return
  const current = props.modelValue.trim()
  if (current && current.includes(text)) return
  emit('update:modelValue', current ? `${current}\n\n${text}` : text)
  closePopovers()
}

// ---------------------------------------------------------------------------
// @ 引用素材
// ---------------------------------------------------------------------------
//
// 用户原话：「它这个不仅可以引用图片，还能引用视频，你在视频生成的时候，
// 那里面是可以上传图片的，然后艾特符就是引用你上传的那些」。
//
// 所以要能 @ 到两类东西：
//   1. 左侧连着的上游图片/视频节点（名字取节点标题）
//   2. 他自己点「上传」临时加进来的图/视频（存在 data.refs）
//
// 选中后往提示词里插 `@名字`，后端按名称找到素材并按出现顺序排列。

/** 节点自己上传的参考素材（存在 data.refs，后端 nodeRefs() 读同一份）。 */
interface NodeRef {
  name: string
  url: string
  kind: 'image' | 'video' | 'audio'
}

const nodeRefs = computed<NodeRef[]>(() => {
  const list = (props.refs || []) as NodeRef[]
  return list.filter((r) => r && r.name && r.url)
})

const projectStore = useProjectStore()
const editableProjectId = computed(() => {
  const project = projectStore.current
  return project && !project.archived ? project.id : ''
})
const optimizationRequest = computed(() => {
  const projectId = editableProjectId.value
  const kind = props.optimizeKind
  const prompt = props.modelValue.trim()
  if (!projectId || !kind || !prompt || !promptOptimizationModel.value) return null
  return promptOptimizationRequest(projectId, prompt, kind)
})
const { label: optimizationQuoteLabel, error: optimizationQuoteError } = useCanvasTextQuote(optimizationRequest)
const optimizationLabel = computed(() => {
  const action = t('使用 DeepSeek 优化提示词')
  return optimizationQuoteLabel.value ? `${action} · ${optimizationQuoteLabel.value}` : action
})

/**
 * 项目资产库里可以直接 @ 的图。
 *
 * 以前 @ 只能引用「左侧连进来的图」和「本节点刚上传的图」，用户看到
 * 资产库里明明有角色造型，却在画布提示词里 @ 不到。现在把它们合进
 * 同一份清单；选中资产时同时写进 node.refs，后端 `nodeRefs()` 才能
 * 按名字把这张图排到参考图第一位。
 *
 * 造型名和角色名拼在一起（`林野·相亲疲惫装`），因为同一角色在剧情里
 * 会换装，只用角色名 @ 无法指定是哪一套。
 */
const assetMentionables = computed<Mentionable[]>(() => {
  const project = projectStore.current
  if (!project?.assets?.length) return []
  const out: Mentionable[] = []
  for (const asset of project.assets) {
    if (asset.archived) continue
    if (asset.kind === 'character') {
      for (const look of asset.appearances || []) {
        const url = look.image || asset.image
        if (!url) continue
        const name = `${asset.name}·${look.name}`.trim()
        if (!name) continue
        out.push({
          name,
          url,
          kind: 'image',
          from: t('资产库'),
          thumb: mediaUrl(url),
          source: 'asset',
          assetId: asset.id,
        })
      }
      // 老项目没有 appearances：主图仍然要能 @。
      if (!(asset.appearances || []).some((look) => look.image || asset.image) && asset.image) {
        out.push({
          name: asset.name,
          url: asset.image,
          kind: 'image',
          from: t('资产库'),
          thumb: mediaUrl(asset.image),
          source: 'asset',
          assetId: asset.id,
        })
      }
      continue
    }
    if (!asset.image) continue
    out.push({
      name: asset.name,
      url: asset.image,
      kind: 'image',
      from: t('资产库'),
      thumb: mediaUrl(asset.image),
      source: 'asset',
      assetId: asset.id,
    })
  }
  return out
})

function upstreamMentions(media: readonly UpstreamItem[], seen: Set<string>) {
  const candidates = seedAudio.value ? media.filter((item) => item.kind === 'audio') : media
  const out: Array<Mentionable & { edgeId: string }> = []
  const reserved = new Set(candidates.map((u) => u.from))
  const sources = new Set<string>()
  for (const u of candidates) {
    const key = JSON.stringify([u.from, u.url])
    if (sources.has(key)) continue
    sources.add(key)
    // 同名上游也可以逐张选，编号与后端 upstreamNamed 一致。
    let name = u.from
    if (seen.has(name)) {
      for (let suffix = 2; ; suffix++) {
        name = `${u.from} (${suffix})`
        if (!seen.has(name) && !reserved.has(name)) break
      }
    }
    seen.add(name)
    if (u.kind === 'audio' && props.kind !== 'video' && !seedAudio.value) continue
    out.push({
      name,
      url: u.url,
      kind: u.kind as Mentionable['kind'],
      from: t('上游'),
      thumb: u.kind === 'image' ? mediaUrl(u.url) : '',
      source: 'upstream',
      edgeId: u.edgeId,
    })
  }
  return out
}

function openTemplates(kind: 'character' | 'shot') {
  closePopovers()
  closeAt()
  templateDialog.value = kind
}

function applyTemplate(template: ManagedCanvasTemplate) {
  const kind = templateDialog.value
  templateDialog.value = undefined
  if (kind === 'character') {
    selectCharacter(template)
    return
  }
  const current = props.modelValue.trimEnd()
  const prompt = template.prompt.trim()
  if (prompt && !`\n\n${current}\n\n`.includes(`\n\n${prompt}\n\n`)) {
    emit('update:modelValue', current ? `${current}\n\n${prompt}` : prompt)
  }
  focusPromptAtEnd()
}

/** 上游 + 自己上传 + 项目资产，合成一份可直接 @ 的清单。 */
const mentionables = computed<Mentionable[]>(() => {
  if (!supportsMediaMentions.value) return []
  const seen = new Set<string>()
  const out: Mentionable[] = upstreamMentions(upstreamMedia.value, seen)
  for (const r of nodeRefs.value) {
    if (seen.has(r.name)) continue
    if (seedAudio.value ? r.kind !== 'audio' : r.kind === 'audio' && props.kind !== 'video') continue
    seen.add(r.name)
    out.push({
      name: r.name,
      url: r.url,
      kind: r.kind,
      from: t('自己上传'),
      thumb: r.kind === 'image' ? mediaUrl(r.url) : '',
      source: 'upload',
    })
  }
  for (const m of seedAudio.value ? [] : assetMentionables.value) {
    if (seen.has(m.name)) continue
    seen.add(m.name)
    out.push(m)
  }
  return out
})

/** 可作为视频参考音频的素材：上游音频 + 自己上传的音频。 */
const audioCandidates = computed(() => {
  const out: Array<{ name: string; url: string; roleSample?: boolean }> = []
  const seen = new Set<string>()
  for (const item of upstream.value) {
    if (item.kind !== 'audio' || !item.url) continue
    const name = item.from.trim() || t('上游音频')
    const key = canvasMediaKey(item.url)
    if (seen.has(key)) continue
    seen.add(key)
    out.push({ name: item.voiceCharacter || name, url: item.url, roleSample: !!item.voiceCharacter })
  }
  for (const ref of nodeRefs.value) {
    const key = canvasMediaKey(ref.url)
    if (ref.kind !== 'audio' || seen.has(key)) continue
    seen.add(key)
    out.push({ name: ref.name, url: ref.url })
  }
  return out
})

const imageCandidates = computed(() => mentionables.value.filter((item) => item.kind === 'image'))
const videoCandidates = computed(() => mentionables.value.filter((item) => item.kind === 'video'))

/** 菜单开着的状态 + 过滤词 + 光标位置。 */
const atOpen = ref(false)
const atQuery = ref('')
const atIndex = ref(0)
/** 触发 @ 时光标停在提示词的哪个字符位置（插入要回到这里）。 */
let atAnchor = -1
const textareaEl = ref<HTMLTextAreaElement | null>(null)

const mentionChoices = computed(() => props.kind === 'video' && !videoCanAddAudioReference.value
  ? mentionables.value.filter((item) => item.kind !== 'audio')
  : mentionables.value)

const atFiltered = computed(() => {
  const q = atQuery.value.trim().toLowerCase()
  if (!q) return mentionChoices.value
  return mentionChoices.value.filter((m) => m.name.toLowerCase().includes(q))
})

/**
 * 输入时判断要不要开菜单。
 *
 * 判据：光标前紧邻的那段文字里，**最后一个 @ 之后没有空白**。
 * 这样 `写邮件@qq.com` 这类普通文本不会误触发，而 `@人物` 会。
 *
 * 【必须读 el.value 而不是 props.modelValue】`update:modelValue` 走的是
 * 事件 → 父组件 → prop 的单向流，在当前这个同步调用栈里 prop 还是**旧值**。
 * 用旧值去找 @，刚打的那个 @ 根本不在里面 —— 表现就是「打了 @ 菜单不弹，
 * 再多打两个字才弹，而且筛选用的是上一次的内容」（实测 v103 就是这个现象）。
 */
function syncAtMenu() {
  const el = textareaEl.value
  if (!el) return
  const value = el.value
  const caret = el.selectionStart ?? value.length
  if (caret !== el.selectionEnd) return closeAt()
  const before = value.slice(0, caret)
  const at = Math.max(before.lastIndexOf('@'), before.lastIndexOf('＠'))
  if (at < 0) return closeAt()
  const between = before.slice(at + 1)
  if (!mentionChoices.value.length) return closeAt()
  // 有空白 / 换行时，默认认为这个 @ 已经写完了（`写邮件@qq.com` 这类不该弹）。
  // 但节点标题或文件名里带空格是常事（「红衣 少女」），所以再给一次机会：
  // 只要这段文字仍然是某个已知名字的**前缀**，就继续当成在选素材。
  // 这条必须和后端 mentionedNames(prompt, known...) 的最长匹配对齐，
  // 否则后端能认的名字，前端却半路把菜单关了，用户根本选不到。
  if (/[\s，。、；：！？]/.test(between)) {
    const q = between.toLowerCase()
    const stillTyping = mentionChoices.value.some((m) => m.name.toLowerCase().startsWith(q))
    if (!stillTyping) return closeAt()
  }
  // 筛选条件变化后重新从第一项开始，避免选中项超出新列表。
  if (!atOpen.value || between !== atQuery.value || at !== atAnchor) atIndex.value = 0
  atAnchor = at
  atQuery.value = between
  atOpen.value = true
  closePopovers()
}

function closeAt() {
  atOpen.value = false
  atQuery.value = ''
  atAnchor = -1
}

/**
 * 选中一条素材：把 `@名字` 插进提示词。
 *
 * 替换的是「从 @ 到光标」那一截 —— 用户可能已经打了半个名字（`@人`），
 * 直接接在后面会变成 `@人人物形象图`。
 */
function pickMention(item: Mentionable) {
  if (atAnchor < 0) return
  // 资产库的图不在节点 refs 里，光写 @名字 后端匹配不到 URL。
  // 选中时顺手写进 data.refs，生成请求的参考图顺序才会真的用这张。
  if (item.source === 'asset' && !nodeRefs.value.some((ref) => ref.name === item.name)) {
    emit('update:refs', [
      ...nodeRefs.value,
      { name: item.name, url: item.url, kind: item.kind === 'video' ? 'video' : 'image' },
    ])
  }
  const el = textareaEl.value
  // 同样必须读 el.value：父组件的 prop 在这一帧还没更新，
  // 用它拼出来的文本会丢掉刚打的最后几个字。
  const value = el?.value ?? props.modelValue
  const caret = el?.selectionStart ?? value.length
  const head = value.slice(0, atAnchor)
  const tail = value.slice(el?.selectionEnd ?? caret)
  // 后面紧跟文字时补一个空格，避免 `@人物形象图站在门口` 粘成一个词
  const needSpace = tail.length > 0 && !/^[\s，。、；：！？]/.test(tail)
  const inserted = `@${item.name}${needSpace ? ' ' : ''}`
  emit('update:modelValue', head + inserted + tail)
  closeAt()
  // 光标落到插入内容之后，用户可以接着写
  focusPromptAt(head.length + inserted.length)
}

/**
 * 提示词里的 @ 资产高亮。
 *
 * textarea 只能显示纯文本，做不到「资产名变色 + 点击预览」。这里保留
 * textarea 负责输入/光标/输入法，在它底下放一层同样的文本镜像，把命中的
 * @名字渲染成可点击的 chip；textarea 的字设为透明，用户看到的就是镜像。
 * 镜像默认 `pointer-events: none`，只有 chip 自己接收点击，所以点击别处
 * 仍然会落到 textarea，光标和选区不会被抢走。
 */
const previewItem = ref<Mentionable | null>(null)
const mentionByName = computed(() => new Map(mentionables.value.map((m) => [m.name, m])))
const mentionNames = computed(() =>
  [...mentionByName.value.keys()].filter(Boolean).sort((a, b) => b.length - a.length),
)
/** 当前节点记录的所有运镜整句。插入时写的就是这些字符串，优先精确高亮。 */
const movementPhrases = computed(() =>
  (props.movements || [])
    .map((movement) => formatMovementPrompt(movement))
    .filter(Boolean)
    .sort((a, b) => b.length - a.length),
)

interface PromptPart {
  text: string
  mention?: Mentionable
  start: number
  /** 「运镜：名称。描述」整句高亮，和 @ 素材一样只改颜色不改字符宽度。 */
  movement?: boolean
}

const promptParts = computed<PromptPart[]>(() => {
  const text = editorPrompt.value
  const names = mentionNames.value
  if (!text) return [{ text, start: 0 }]
  const out: PromptPart[] = []
  let buffer = ''
  let i = 0
  const flush = () => {
    if (!buffer) return
    out.push({ text: buffer, start: i - buffer.length })
    buffer = ''
  }
  while (i < text.length) {
    if ((text[i] === '@' || text[i] === '＠') && names.length) {
      const name = names.find((candidate) => text.startsWith(candidate, i + 1))
      const item = name ? mentionByName.value.get(name) : undefined
      if (name && item) {
        flush()
        out.push({ text: text.slice(i, i + name.length + 1), mention: item, start: i })
        i += name.length + 1
        continue
      }
    }
    // 当前节点的运镜整句：格式是「运镜：名称。描述。」，中间那个句号
    // 只是名称和描述的分隔，不能把它当成整句结束，否则只高亮到名称。
    const exact = movementPhrases.value.find((phrase) => text.startsWith(phrase, i))
    if (exact) {
      flush()
      out.push({ text: exact, movement: true, start: i })
      i += exact.length
      continue
    }
    // 手动写的、或节点没记录运镜的旧数据：按整行高亮兜底。
    if (text.startsWith('运镜：', i)) {
      const lineEnd = text.indexOf('\n', i)
      const end = lineEnd < 0 ? text.length : lineEnd
      const phrase = text.slice(i, end)
      if (phrase.length > 3) {
        flush()
        out.push({ text: phrase, movement: true, start: i })
        i = end
        continue
      }
    }
    buffer += text[i]
    i++
  }
  flush()
  return out
})

function audioReferenceOn(item: { url: string; roleSample?: boolean }) {
  if (videoAudioMentions.value.length > 0) {
    return videoAudioMentions.value.some((part) => canvasMediaKey(part.mention?.url || '') === canvasMediaKey(item.url))
  }
  return item.roleSample || referenceOn('referenceAudios', item.url)
}

function deletePromptRange(start: number, end: number) {
  const text = editorPrompt.value
  emit('update:modelValue', text.slice(0, start) + text.slice(end))
  closeAt()
  focusPromptAt(start)
}

function disconnectUpstream(item: UpstreamItem) {
  const node = inputNode.value
  if (!node || !canDisconnectInputs.value) return
  const remaining = upstreamMedia.value.filter((input) => input.edgeId !== item.edgeId)
  const names = new Map(upstreamMentions(remaining, new Set()).map((item) => [item.edgeId, item.name]))
  const nextPrompt = promptParts.value.map((part) => {
    const edgeId = part.mention?.edgeId
    if (!edgeId) return part.text
    const name = names.get(edgeId)
    return name ? `@${name}` : ''
  }).join('')

  const disconnected = node.data.emit?.disconnectInputs(node.id, new Set([item.edgeId]), () => {
    if (nextPrompt !== editorPrompt.value) emit('update:modelValue', nextPrompt)
    if (props.videoConfig) {
      const removedKey = canvasMediaKey(item.url)
      if ([...remaining, ...nodeRefs.value].some((ref) => canvasMediaKey(ref.url) === removedKey)) return
      const keep = (url: string) => canvasMediaKey(url) !== removedKey
      const cfg = videoConfig.value
      patchVideoConfig({
        firstFrame: keep(cfg.firstFrame) ? cfg.firstFrame : '',
        lastFrame: keep(cfg.lastFrame) ? cfg.lastFrame : '',
        referenceImages: cfg.referenceImages.filter(keep),
        referenceVideos: cfg.referenceVideos.filter(keep),
        referenceAudios: cfg.referenceAudios.filter(keep),
      })
    }
  })
  if (!disconnected) return
  if (previewItem.value?.edgeId === item.edgeId) previewItem.value = null
  closeAt()
}

function removeMention(part: PromptPart) {
  const end = part.start + part.text.length
  if (textareaEl.value?.value.slice(part.start, end) !== part.text) return
  deletePromptRange(part.start, end)
}

function deleteMentionRange(start: number, end: number): boolean {
  let cutStart = start
  let cutEnd = end
  for (const part of promptParts.value) {
    const partEnd = part.start + part.text.length
    if (!part.mention || part.start >= end || partEnd <= start) continue
    cutStart = Math.min(cutStart, part.start)
    cutEnd = Math.max(cutEnd, partEnd)
  }
  if (cutStart === start && cutEnd === end) return false
  deletePromptRange(cutStart, cutEnd)
  return true
}

function onBeforePromptInput(event: InputEvent) {
  const input = textareaEl.value
  if (!input || event.isComposing || !event.cancelable || !event.inputType.startsWith('delete') || input.value !== editorPrompt.value) return
  let start = input.selectionStart
  let end = input.selectionEnd
  if (start === end) {
    if (event.inputType === 'deleteContentBackward') start--
    else if (event.inputType === 'deleteContentForward') end++
    else return
  }
  if (deleteMentionRange(start, end)) event.preventDefault()
}

/** textarea 滚动时镜像跟着滚，否则长提示词会上下错位。 */
function syncEditorScroll(event: Event) {
  const input = event.target as HTMLTextAreaElement
  const mirror = input.previousElementSibling as HTMLElement | null
  if (mirror) mirror.scrollTop = input.scrollTop
}

function previewMention(item: Mentionable) {
  previewItem.value = item
}

function anchoredMenuStyle(anchor: HTMLElement | null, width: number, height: number, preferAbove: boolean): CSSProperties {
  if (!anchor) return {}
  const bounds = anchor.getBoundingClientRect()
  const margin = 8
  const viewportHeight = window.innerHeight
  const above = Math.max(margin, Math.min(viewportHeight - margin, bounds.top - margin))
  const below = Math.max(margin, Math.min(viewportHeight - margin, bounds.bottom + margin))
  const aboveSpace = above - margin
  const belowSpace = viewportHeight - margin - below
  const openAbove = preferAbove
    ? aboveSpace >= height || aboveSpace >= belowSpace
    : belowSpace < height && aboveSpace > belowSpace
  const menuWidth = Math.min(width, window.innerWidth - margin * 2)
  return {
    left: `${Math.max(margin, Math.min(bounds.left, window.innerWidth - menuWidth - margin))}px`,
    width: `${menuWidth}px`,
    maxHeight: `${Math.min(height, openAbove ? aboveSpace : belowSpace)}px`,
    ...(openAbove ? { bottom: `${viewportHeight - above}px` } : { top: `${below}px` }),
  }
}

function placeMenus() {
  if (pop.value === 'more') {
    morePosition.value = anchoredMenuStyle(moreButtonEl.value, 190, 116, false)
  }
  if (pop.value === 'settings' && props.kind === 'video') {
    settingsPosition.value = anchoredMenuStyle(settingsButtonEl.value, 404, 500, true)
  }
  if (atOpen.value) mentionPosition.value = anchoredMenuStyle(textareaEl.value, 320, 280, true)
}

watch(
  [pop, atOpen, expanded, () => flow.viewport.value.x, () => flow.viewport.value.y, () => flow.viewport.value.zoom],
  placeMenus,
  { flush: 'post' },
)
watch(() => Boolean(pop.value) || atOpen.value, (open, _, onCleanup) => {
  if (!open) return
  document.addEventListener('pointerdown', onOutsidePointerDown, true)
  window.addEventListener('resize', placeMenus)
  onCleanup(() => {
    document.removeEventListener('pointerdown', onOutsidePointerDown, true)
    window.removeEventListener('resize', placeMenus)
  })
})

/** 输入：先把值写回去，再判断要不要开 @ 菜单。 */
function onInput(event: Event) {
  const el = event.target as HTMLTextAreaElement
  const input = event as InputEvent
  if (!input.isComposing && input.inputType?.startsWith('delete')) {
    // 删词/删行的实际范围由浏览器决定；beforeinput 有时也不可取消。
    const previous = editorPrompt.value
    const start = el.selectionStart
    const end = start + previous.length - el.value.length
    if (end > start && el.value === previous.slice(0, start) + previous.slice(end) && deleteMentionRange(start, end)) return
  }
  emit('update:modelValue', el.value)
  if (!input.isComposing) syncAtMenu()
}

/**
 * 键盘：菜单开着时上下选、回车确认、Esc 关菜单而**不是**关整个弹层。
 *
 * 这一点必须拦下来 —— 弹层的 Esc 是「关掉编辑器」，用户只是想取消一次
 * @ 选择却把写了一半的提示词弹层关掉，会很恼火。
 */
function onInputKey(event: KeyboardEvent) {
  if (event.isComposing || !atOpen.value || !atFiltered.value.length) return
  if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') return
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    atIndex.value = (atIndex.value + 1) % atFiltered.value.length
    return
  }
  if (event.key === 'ArrowUp') {
    event.preventDefault()
    atIndex.value = (atIndex.value - 1 + atFiltered.value.length) % atFiltered.value.length
    return
  }
  if (event.key === 'Enter' || event.key === 'Tab') {
    event.preventDefault()
    const item = atFiltered.value[atIndex.value]
    if (item) pickMention(item)
    return
  }
  if (event.key === 'Escape') {
    event.preventDefault()
    // stopPropagation 拦不住父层的 @keydown（那是捕获不到的冒泡），
    // 所以弹层的 onKeydown 里还要再看一眼 atOpen。
    event.stopPropagation()
    closeAt()
  }
}

const uploadingRef = ref(false)

/**
 * 从本地上传参考素材。
 *
 * 存进 data.refs（和后端 nodeRefs() 读的同一个键），并立刻插进提示词 ——
 * 用户点上传的意图就是「这条我要用」，还得让他再打一遍名字是多余的。
 */
async function uploadRef(file: File | undefined | null) {
  if (!file || uploadingRef.value) return
  const kind: 'image' | 'video' | 'audio' = file.type.startsWith('audio/') || /\.(wav|mp3)$/i.test(file.name)
    ? 'audio'
    : file.type.startsWith('video/') || /\.(mp4|mov)$/i.test(file.name)
      ? 'video'
      : 'image'
  if (kind === 'audio' && props.kind === 'video' && !videoCanAddAudioReference.value) {
    toast(videoFrameMode.value ? t('首尾帧模式不使用参考音频，已连接的音频素材会保留。') : t('当前视频通道不支持参考音频。'), true)
    return
  }
  uploadingRef.value = true
  try {
    const { url } = await uploadMedia(kind, file)
    // 名字去掉扩展名：`hero.png` → `hero`，打 @hero 比 @hero.png 顺手
    const raw =
      file.name.replace(/\.[^.]+$/, '').trim() ||
      (kind === 'audio' ? '参考音频' : kind === 'video' ? '参考视频' : '参考图')
    const next: NodeRef[] = [...nodeRefs.value, { name: raw, url, kind }]
    emit('update:refs', next)
    if (kind === 'audio' && props.kind === 'video' && !videoCanAddAudioReference.value) return
    // Seed-Audio reads the image/video content parts directly; only audio is named in the prompt.
    if (seedAudio.value && kind !== 'audio') return
    // 直接插进提示词，光标处没有 @ 就补一个
    const el = textareaEl.value
    const caret = el?.selectionStart ?? props.modelValue.length
    const before = props.modelValue.slice(0, caret)
    const at = before.lastIndexOf('@')
    const hasOpenAt = at >= 0 && !/\s/.test(before.slice(at + 1))
    if (hasOpenAt) {
      atAnchor = at
      pickMention({ name: raw, url, kind, from: t('自己上传'), thumb: mediaUrl(url) })
    } else {
      const head = props.modelValue.slice(0, caret)
      const tail = props.modelValue.slice(caret)
      const inserted = `@${raw}`
      emit('update:modelValue', head + inserted + tail)
      closeAt()
      requestAnimationFrame(() => {
        const node = textareaEl.value
        if (!node) return
        const pos = head.length + inserted.length
        node.focus()
        node.setSelectionRange(pos, pos)
      })
    }
  } catch (err) {
    toast(err instanceof Error ? err.message : t('上传失败'), true)
  } finally {
    uploadingRef.value = false
  }
}

const refInput = ref<HTMLInputElement | null>(null)
const seedVideoURL = ref('')

function addSeedVideoURL() {
  const value = seedVideoURL.value.trim()
  try {
    const url = new URL(value)
    if (!['http:', 'https:', 'tos:'].includes(url.protocol) || !url.host || url.username || url.password) throw new Error()
    if (nodeRefs.value.some((ref) => ref.url === value)) return
    if (nodeRefs.value.some((ref) => ref.kind === 'video') || upstreamMedia.value.some((item) => item.kind === 'video')) {
      toast(t('Seed-Audio 只支持一段参考视频，请先移除现有视频'), true)
      return
    }
    emit('update:refs', [...nodeRefs.value, { name: t('参考视频地址'), url: value, kind: 'video' }])
    seedVideoURL.value = ''
  } catch {
    toast(t('请输入有效的 HTTP、HTTPS 或 TOS 视频地址'), true)
  }
}

function onPromptFocus() {
  focusNodeOnCanvas()
  void loadStudioConfig(auth.user?.id, { refresh: true })
}

function pickRef(accept = props.kind === 'video' && !videoCanAddAudioReference.value ? 'image/*,video/*' : 'image/*,video/*,audio/*') {
  if (!refInput.value) return
  refInput.value.accept = accept
  refInput.value.click()
}

function onRefChange(event: Event) {
  const el = event.target as HTMLInputElement
  const file = el.files?.[0]
  el.value = ''
  void uploadRef(file)
}

/** 删掉一条自己上传的参考（上游连的不归这里管）。 */
function removeRef(name: string) {
  emit(
    'update:refs',
    nodeRefs.value.filter((r) => r.name !== name),
  )
}

// ---------------------------------------------------------------------------
// 面板交互
// ---------------------------------------------------------------------------

function toggleExpanded() {
  if (props.running) return
  expanded.value = !expanded.value
  closePopovers()
}

function onPanelKeydown(event: KeyboardEvent) {
  if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') {
    event.preventDefault()
    if (canGenerate.value) emit('generate')
    return
  }
  if (event.key === 'Escape') {
    // @ 菜单 / 浮层开着时，Esc 只关它们；展开态再按一次才收回画布。
    if (atOpen.value) {
      event.preventDefault()
      event.stopPropagation()
      closeAt()
      return
    }
    if (pop.value) {
      event.preventDefault()
      event.stopPropagation()
      closePopovers()
      return
    }
    if (expanded.value) {
      event.preventDefault()
      expanded.value = false
    }
  }
}

function generate() {
  if (!canGenerate.value) return
  emit('generate')
}

async function optimizeCurrentPrompt() {
  const request = optimizationRequest.value
  const source = props.modelValue
  if (!request || optimizingPrompt.value || props.running) return

  optimizingPrompt.value = true
  try {
    const optimized = await runBilledCanvasText(request)
    if (optimized === null || editableProjectId.value !== request.projectId) return
    if (props.modelValue !== source) {
      toast(t('提示词已修改，未覆盖最新内容，请重新优化'), true)
      return
    }
    emit('update:modelValue', optimized)
    focusPromptAtEnd()
    toast(t('已用 DeepSeek 优化提示词'))
  } catch (error) {
    toast((error as Error)?.message || t('DeepSeek 提示词优化失败'), true)
  } finally {
    optimizingPrompt.value = false
  }
}
</script>

<template>
  <Teleport to="body" :disabled="!expanded">
    <!-- 展开态：透明兜底层，点面板外收起；同时避免点画布把节点取消选中、把面板整块卸载 -->
    <div
      v-if="expanded"
      class="cnp-expanded-backdrop"
      @pointerdown.stop
      @wheel.prevent.stop
      @click="expanded = false"
    />
    <div
      ref="panelEl"
      class="cnp-lib nodrag nopan"
      :class="{ 'is-expanded': expanded, 'is-video': kind === 'video' }"
      :style="inlinePanelStyle"
      @pointerdown.stop
      @dblclick.stop
      @contextmenu.stop
      @keydown="onPanelKeydown"
    >
      <section class="cnp-panel">
        <div class="cnp-panel-surface cn-glass" aria-hidden="true" />
        <div v-if="kind === 'video' || characterPresets" class="cnp-shot-template-bar">
          <button type="button" :disabled="running || inputNode?.data.canvasReadonly" aria-haspopup="dialog" @click="openTemplates(kind === 'video' ? 'shot' : 'character')">
            <img :src="kind === 'video' ? shotTemplateIcon : characterTemplateIcon" alt="" draggable="false" />
            <span>{{ t(kind === 'video' ? '镜头模板' : '新增形象') }}</span>
          </button>
          <button v-if="kind === 'video'" type="button" class="cnp-movement-entry"
            :class="{ 'is-on': movementOpen || Boolean((movements || []).length) }"
            :disabled="running || inputNode?.data.canvasReadonly" aria-haspopup="dialog" @click="openMovementPicker">
            <img :src="movementIcon" alt="" draggable="false" />
            <span>{{ t('运镜') }}</span>
          </button>
        </div>
        <header class="cnp-tools">
          <div class="cnp-tools-left">
            <button type="button" class="cnp-tool" :disabled="uploadingRef" @click="pickRef()">
              <CnIcon name="upload" :size="14" />
              <span>{{ uploadingRef ? t('上传中…') : t('上传') }}</span>
            </button>
            <button
              type="button"
              class="cnp-tool"
              data-prompt-toggle="refs"
              :class="{ 'is-on': pop === 'refs' }"
              @click="togglePop('refs')"
            >
              <CnIcon name="photo" :size="14" />
              <span>{{ t('画布参考') }}</span>
              <em v-if="upstream.length">{{ upstream.length }}</em>
            </button>
            <button v-if="supportsMediaMentions" type="button" class="cnp-tool" @click="beginMention">
              <CnIcon name="user-plus" :size="14" />
              <span>{{ kind === 'text' && reverse ? t('引用资源') : t('角色库') }}</span>
            </button>
            <button
              v-if="kind === 'text'"
              type="button"
              class="cnp-tool"
              :class="{ 'is-on': reverse }"
              :aria-pressed="Boolean(reverse)"
              :title="t('把左侧视频/图片反推成视频提示词；当前仅支持 qwen4-max')"
              @click="toggleReverse"
            >
              <CnIcon name="sparkles" :size="14" />
              <span>{{ t('提示词反推') }}</span>
            </button>
            <button
              type="button"
              class="cnp-tool"
              :class="{ 'is-on': libraryOpen }"
              @click="openPromptLibrary"
            >
              <CnIcon name="layout-grid" :size="14" />
              <span>{{ t('预设提示词') }}</span>
            </button>
            <button
              ref="moreButtonEl"
              type="button"
              class="cnp-tool is-icon"
              data-prompt-toggle="more"
              :class="{ 'is-on': pop === 'more' }"
              :title="t('更多')"
              :aria-label="t('更多')"
              :aria-expanded="pop === 'more'"
              @click="togglePop('more')"
            >
              <CnIcon name="dots" :size="14" />
            </button>
          </div>
          <button
            type="button"
            class="cnp-expand"
            :title="expanded ? t('收起提示词面板') : t('展开编辑提示词')"
            :aria-expanded="expanded"
            @click="toggleExpanded"
          >
            <CnIcon :name="expanded ? 'minimize' : 'maximize'" :size="15" />
          </button>
        </header>

        <div v-if="kind === 'video' || seedAudio || upstreamMedia.length" class="cnp-input-row">
          <button
            v-if="kind === 'video' || seedAudio"
            type="button"
            class="cnp-add-ref nodrag"
            :class="{ 'is-labeled': seedAudio }"
            data-prompt-toggle="refs"
            :title="t('添加参考素材')"
            :aria-label="t('添加参考素材')"
            @click="togglePop('refs')"
          ><template v-if="seedAudio">{{ t('添加参考') }}</template><template v-else>+</template></button>
          <div class="cnp-input-chips nodrag">
            <div
              v-for="(item, index) in upstreamMedia"
              :key="item.edgeId"
              class="cnp-input-chip"
              :title="`${item.from} · ${kindLabel(item.kind)}`"
            >
              <img v-if="item.kind === 'image'" :src="mediaUrl(item.url)" alt="" draggable="false" />
              <span v-else class="cnp-chip-glyph">{{ mediaGlyph(item.kind) }}</span>
              <span class="cnp-chip-index">{{ index + 1 }}</span>
              <button
                v-if="canDisconnectInputs"
                type="button"
                class="cnp-chip-remove"
                :title="t('断开 {0} 的连线', item.from)"
                :aria-label="t('断开 {0} 的连线', item.from)"
                @pointerdown.stop
                @click.stop="disconnectUpstream(item)"
              ><CnIcon name="x" :size="12" /></button>
            </div>
            <div
              v-for="(item, index) in kind === 'video' || seedAudio ? nodeRefs : []"
              :key="`ref-chip-${item.name}-${index}`"
              class="cnp-input-chip"
              :title="`${item.name} · ${kindLabel(item.kind)}`"
            >
              <img v-if="item.kind === 'image'" :src="mediaUrl(item.url)" alt="" draggable="false" />
              <span v-else class="cnp-chip-glyph">{{ mediaGlyph(item.kind) }}</span>
              <span class="cnp-chip-index">{{ upstreamMedia.length + index + 1 }}</span>
              <button v-if="seedAudio && !running" type="button" class="cnp-chip-remove" :title="t('移出参考')"
                :aria-label="t('移出参考')" @pointerdown.stop @click.stop="removeRef(item.name)"><CnIcon name="x" :size="12" /></button>
            </div>
          </div>
        </div>
        <p v-if="seedAudio && !modelValue.trim() && !upstreamText && !inputNode?.data.voiceCharacter" class="cnp-ref-empty">
          {{ t('写下要生成的声音，或接入有正文的文本节点。参考素材不能代替提示词。') }}
        </p>

        <div v-if="(movements || []).length" class="cnp-movement-row">
          <span
            v-for="(movement, index) in movements"
            :key="`${movement.id}-${index}`"
            class="cnp-movement-chip"
            :title="movement.prompt"
          >
            <CnIcon name="camera" :size="12" />
            <span>{{ movement.name }}</span>
            <button
              type="button"
              :aria-label="t('移除运镜')"
              :title="t('移除运镜')"
              @click.stop="clearMovement(index)"
            >✕</button>
          </span>
        </div>

        <div class="cnp-editor" :class="{ 'has-character': characterName }">
          <span v-if="characterName" class="cnp-character-tag">
            {{ t(characterName) }}
            <button type="button" :aria-label="t('移除形象模板')" :disabled="running || inputNode?.data.canvasReadonly"
              @click="selectCharacter()"><CnIcon name="x" :size="11" /></button>
          </span>
          <div class="qps-editor">
            <!-- 文本镜像：高亮 @ 资产 + 点击预览。textarea 在它上面负责输入。 -->
            <div class="qps-mirror" aria-hidden="true">
              <span v-if="!modelValue.trim() && !characterName" class="qps-placeholder">{{ placeholder }}</span>
              <template v-for="(part, i) in promptParts" :key="i">
                <span
                  v-if="part.mention"
                  class="qps-mention"
                  :class="`is-${part.mention.kind}`"
                  :title="`${part.mention.name} · ${part.mention.from}（点击预览）`"
                  @mousedown.prevent
                  @click.stop="previewMention(part.mention)"
                >{{ part.text }}<button
                    v-if="!inputNode?.data.canvasReadonly"
                    type="button"
                    class="qps-mention-remove"
                    :title="t('移除引用')"
                    :aria-label="t('移除引用')"
                    tabindex="-1"
                    @click.stop="removeMention(part)"
                  >×</button>
                </span>
                <span
                  v-else-if="part.movement"
                  class="qps-movement"
                  :title="t('运镜提示')"
                >{{ part.text }}</span>
                <template v-else>{{ part.text }}</template>
              </template>
              <br v-if="!modelValue || modelValue.endsWith('\n')" />
            </div>
            <textarea
              ref="textareaEl"
              class="qps-input nodrag nopan nowheel"
              :value="editorPrompt"
              :aria-label="t('提示词')"
              :aria-describedby="promptCountId"
              :aria-invalid="promptOverLimit"
              spellcheck="false"
              @beforeinput="onBeforePromptInput"
              @input="onInput"
              @compositionend="syncAtMenu"
              @keydown="onInputKey"
              @click="focusNodeOnCanvas(); syncAtMenu()"
              @focus="onPromptFocus"
              @scroll="syncEditorScroll"
              @blur="closeAt"
            />
          </div>
          <div :id="promptCountId" class="cnp-char-count" :class="{ 'is-over': promptOverLimit }">
            <span v-if="promptOverLimit">{{ t('超出 {0} 字', promptCount - promptLimit) }}</span>
            <span>{{ t('{0} / {1} 字', promptCount, promptLimit) }}</span>
          </div>
        </div>

        <p v-if="optimizationQuoteError" class="cnp-quote-error" role="status">{{ optimizationQuoteError }}</p>
        <footer class="cnp-foot">
          <div v-if="kind === 'video' && props.videoConfig" class="cnp-video-modes nodrag" role="group" :aria-label="t('生成模式')">
            <button
              v-for="option in videoModeOptions"
              :key="option.value"
              type="button"
              :aria-pressed="videoMode === option.value"
              :disabled="running || (option.value === 'frames' && !videoSupportsFrames)"
              @click="setVideoMode(option.value)"
            >{{ option.label }}</button>
          </div>
          <span v-else-if="kind === 'video'" class="cnp-mode">{{ modeText }}</span>
          <button
            type="button"
            class="cnp-model cnp-model-btn nodrag"
            data-prompt-toggle="model"
            :class="{ 'is-on': pop === 'model' }"
            :aria-expanded="pop === 'model'"
            :title="effectiveModel ? optionLabel(effectiveModel) : t('未配置模型')"
            @click="togglePop('model')"
          >
            <span class="cnp-model-name">{{ effectiveModel ? optionLabel(effectiveModel) : t('未配置模型') }}</span>
            <CnIcon name="chevron-down" :size="11" />
          </button>
          <span v-if="kind !== 'video'" class="cnp-mode">{{ modeText }}</span>
          <button
            v-if="kind === 'video' || kind === 'image' || showSettings"
            ref="settingsButtonEl"
            type="button"
            class="cnp-params nodrag"
            data-prompt-toggle="settings"
            :class="{ 'is-on': pop === 'settings' }"
            :title="t('生成参数')"
            :aria-expanded="pop === 'settings'"
            :aria-controls="pop === 'settings' ? settingsMenuId : undefined"
            @click="togglePop('settings')"
          >
            <span>{{ paramsSummary }}</span>
            <CnIcon v-if="kind === 'video' && audioOn" name="volume" :size="12" />
            <CnIcon name="chevron-down" :size="11" />
          </button>
          <span class="cnp-foot-spacer" />
          <span
            v-if="upstream.length"
            class="cnp-upcount"
            :class="{ 'is-ready': upstreamReady > 0 }"
            :title="t('左侧接了 {0} 个上游节点', String(upstream.length))"
          >↑{{ upstream.length }}</span>
          <span v-if="kind === 'video' && costShort" class="cnp-video-credits">{{ costShort }}</span>
          <button
            v-if="optimizeKind"
            type="button"
            class="cnp-prompt-optimize nodrag"
            :disabled="running || optimizingPrompt || !optimizationRequest"
            :title="optimizationQuoteError || (promptOptimizationModel ? optimizationLabel : t('DeepSeek 模型不可用'))"
            :aria-label="optimizationLabel"
            :aria-busy="optimizingPrompt"
            @pointerdown.stop
            @click.stop="optimizeCurrentPrompt"
          >
            <LoaderCircle v-if="optimizingPrompt" class="cnp-prompt-optimize-spin" :size="14" />
            <WandSparkles v-else aria-hidden="true" :size="14" />
            <span v-if="optimizationQuoteLabel" class="cnp-prompt-optimize-price">{{ t('优化 · {0}', optimizationQuoteLabel) }}</span>
          </button>
          <button
            type="button"
            class="cnp-gen nodrag"
            :class="{ 'is-video-send': kind === 'video' }"
            :disabled="!canGenerate"
            :title="promptLimitError || durationError || videoFramesError || videoAudioReferenceError || pricingReason || disabledReason || costText || t('生成（Ctrl+Enter）')"
            @click="generate"
          >
            <CnIcon name="sparkles" :size="14" />
            <span v-if="kind !== 'video'">{{ running ? t('生成中…') : costShort || t('生成') }}</span>
          </button>
        </footer>
        <p v-if="videoFramesError || videoAudioReferenceError || (kind === 'video' && durationFromPrompt && durationError)" class="cnp-duration-warning" role="status">
          {{ videoFramesError || videoAudioReferenceError || durationError }}
        </p>
      </section>

      <Transition name="cnp-model-pop">
        <div v-if="pop === 'model'" class="cnp-pop cnp-model-pop cn-glass nowheel" data-prompt-menu="model" @pointerdown.stop @wheel.stop>
          <header>
            <strong>{{ t('选择模型') }}</strong>
            <span>{{ modelKindLabel }}</span>
          </header>
          <div class="cnp-model-list">
            <button
              v-for="m in options"
              :key="m"
              type="button"
              class="cnp-model-option"
              :class="{ 'is-on': m === effectiveModel }"
              :disabled="modelDisabled(m)"
              :title="modelDisabled(m) ? t('提示词反推仅支持 qwen4-max，其它模型灰度中') : m"
              @click="pickModel(m)"
            >
              <span class="cnp-model-option-name">{{ optionLabel(m) }}</span>
              <span v-if="m === effectiveModel" class="cnp-model-check">✓</span>
            </button>
            <p v-if="kind === 'text' && reverse" class="cnp-model-empty">
              {{ t('提示词反推当前只开放 qwen4-max，其它模型灰度中。') }}
            </p>
            <p v-if="pricingReason || !options.length" class="cnp-model-empty">
              {{ pricingReason || t('站点还没有配置对应模型') }}
            </p>
          </div>
          <footer class="cnp-model-foot">
            {{ t('只显示当前节点可用的{0}', modelKindLabel) }}
          </footer>
        </div>
      </Transition>

      <!-- 画布参考：上游 + 自己上传的素材 -->
      <div v-if="pop === 'refs'" class="cnp-pop cnp-refs-pop cn-glass nowheel" data-prompt-menu="refs" @pointerdown.stop @wheel.stop>
        <header>
          <strong>{{ t('画布参考') }}</strong>
          <span>{{ t('{0} 个上游 / {1} 个参考', String(upstream.length), String(nodeRefs.length)) }}</span>
        </header>
        <div class="cnp-refs-scroll">
          <div v-if="upstream.length" class="cnp-refs-block">
            <p>{{ t('上游输入') }}</p>
            <button
              v-for="u in upstream"
              :key="u.edgeId"
              type="button"
              class="cnp-ref-row"
              :class="{ 'is-empty': !u.text && !u.url }"
              @click="u.url && (u.kind === 'image' || u.kind === 'video') && previewMention({ name: u.from, url: u.url, kind: u.kind, from: t('上游'), thumb: u.kind === 'image' ? mediaUrl(u.url) : '', source: 'upstream', edgeId: u.edgeId })"
            >
              <span class="cnp-ref-kind">{{ kindLabel(u.kind) }}</span>
              <span class="cnp-ref-name">{{ u.from }}</span>
              <span class="cnp-ref-value">{{ u.text ? shortText(u.text, 28) : u.url ? t('已就绪') : t('未生成') }}</span>
            </button>
          </div>
          <p v-else class="cnp-ref-empty">{{ t('左侧还没有接任何节点。') }}</p>

          <div v-if="mentionables.length" class="cnp-refs-block">
            <p>{{ t('可用参考') }}</p>
            <button
              v-for="m in mentionables"
              :key="m.name"
              type="button"
              class="cnp-ref-row"
              @click="previewMention(m)"
            >
              <span class="cnp-ref-thumb" :class="{ 'is-video': m.kind === 'video', 'is-audio': m.kind === 'audio' }">
                <img v-if="m.kind === 'image' && m.thumb" :src="m.thumb" alt="" />
                <em v-else>{{ mediaGlyph(m.kind) }}</em>
              </span>
              <span class="cnp-ref-name">@{{ m.name }}</span>
              <span class="cnp-ref-value">{{ m.from }}</span>
              <span
                v-if="m.source === 'upload'"
                class="cnp-ref-del"
                role="button"
                tabindex="-1"
                :title="t('移出参考')"
                @click.stop="removeRef(m.name)"
              >✕</span>
            </button>
          </div>
          <p v-else class="cnp-ref-empty">{{ t('还没有可引用的素材。') }}</p>
          <p v-if="seedAudio" class="cnp-ref-empty">{{ t('可使用纯文本、文本＋音频、文本＋图片、文本＋视频、文本＋音频＋视频。最多 6 段音频（含音色）、1 段视频，或单独 1 张图片。用 @ 点名音频；图片和视频直接作为参考。') }}</p>
          <form v-if="seedAudio" class="cnp-seed-video-url" @submit.prevent="addSeedVideoURL" @keydown.stop>
            <input v-model="seedVideoURL" type="text" :placeholder="t('粘贴公网或 TOS 视频地址')" :aria-label="t('参考视频地址')" />
            <button type="submit" class="cnp-pop-action" :disabled="!seedVideoURL.trim()">{{ t('添加') }}</button>
          </form>
        </div>
        <footer>
          <template v-if="seedAudio">
            <button type="button" class="cnp-pop-action" :disabled="uploadingRef" @click="pickRef('.wav,.mp3')">{{ t('上传参考音频') }}</button>
            <button type="button" class="cnp-pop-action" :disabled="uploadingRef" @click="pickRef('image/png,image/jpeg,image/webp')">{{ t('上传参考图') }}</button>
            <button type="button" class="cnp-pop-action" :disabled="uploadingRef" @click="pickRef('video/mp4,.mp4')">{{ t('上传参考视频') }}</button>
          </template>
          <button v-else type="button" class="cnp-pop-action" :disabled="uploadingRef" @click="pickRef()">
            <CnIcon name="upload" :size="13" />{{ uploadingRef ? t('上传中…') : t('上传参考') }}
          </button>
          <button v-if="upstreamText" type="button" class="cnp-pop-action" @click="fillUpstream">
            {{ t('填入上游文本') }}
          </button>
        </footer>
      </div>

      <!-- 预设提示词：所有快捷组 -->
      <div v-if="pop === 'presets'" class="cnp-pop cnp-presets-pop cn-glass nowheel" data-prompt-menu="presets" @pointerdown.stop @wheel.stop>
        <header><strong>{{ t('预设提示词') }}</strong><span>{{ t('点一条追加到当前提示词') }}</span></header>
        <div class="cnp-preset-groups">
          <section v-for="group in quickGroups.length ? quickGroups : [{ key: 'text', label: t('文本'), icon: 'layout-grid', items: [t('写一个 30 秒三幕短剧：主角在深夜便利店遇到故人'), t('把这段剧本拆成分镜，逐镜写清画面、台词和时长')] }]" :key="group.key">
            <p>{{ group.label }}</p>
            <button v-for="item in group.items" :key="item" type="button" @click="appendPrompt(item)">{{ item }}</button>
          </section>
        </div>
      </div>

      <!-- 帧与素材选择、画质、比例等细项放在参数弹层。 -->
      <Teleport to="body" :disabled="kind !== 'video'">
      <div
        v-if="pop === 'settings' && (kind === 'video' || kind === 'image' || showSettings)"
        :id="settingsMenuId"
        ref="settingsMenuEl"
        class="cnp-pop cnp-settings-pop cn-glass nowheel"
        :class="{ 'is-floating': kind === 'video' }"
        :style="kind === 'video' ? settingsPosition : undefined"
        :aria-label="t('生成参数')"
        role="region"
        data-prompt-menu="settings"
        @pointerdown.stop
        @dblclick.stop
        @wheel.stop
        @keydown.esc.stop.prevent="dismissSettings"
      >
        <header v-if="kind === 'video'" class="cnp-settings-header">
          <strong>{{ t('生成参数') }}</strong>
          <button type="button" :aria-label="t('关闭')" @click="dismissSettings"><CnIcon name="x" :size="15" /></button>
        </header>
        <div ref="videoSettingsScroll" class="cnp-settings-scroll" :tabindex="kind === 'video' ? 0 : undefined">
        <template v-if="kind === 'video'">
          <section v-if="props.videoConfig && videoMode === 'frames'">
            <h4>{{ t('首尾帧') }}</h4>
            <label class="cnp-media-field">
              <span>{{ t('首帧') }}</span>
              <select
                class="cnp-media-select"
                :value="videoConfig.firstFrame"
                @change="setFrame('firstFrame', ($event.target as HTMLSelectElement).value)"
              >
                <option value="">{{ t('用第一张输入图') }}</option>
                <option
                  v-if="videoConfig.firstFrame && !imageCandidates.some((item) => item.url === videoConfig.firstFrame)"
                  :value="videoConfig.firstFrame"
                >{{ mediaName(videoConfig.firstFrame) }}（{{ t('已选') }}）</option>
                <option v-for="item in imageCandidates" :key="`first-${item.url}`" :value="item.url">
                  {{ item.name }}
                </option>
              </select>
            </label>
            <label class="cnp-media-field">
              <span>{{ t('尾帧') }}</span>
              <select
                class="cnp-media-select"
                :value="videoConfig.lastFrame"
                @change="setFrame('lastFrame', ($event.target as HTMLSelectElement).value)"
              >
                <option value="">{{ t('不设置') }}</option>
                <option
                  v-if="videoConfig.lastFrame && !imageCandidates.some((item) => item.url === videoConfig.lastFrame)"
                  :value="videoConfig.lastFrame"
                >{{ mediaName(videoConfig.lastFrame) }}（{{ t('已选') }}）</option>
                <option v-for="item in imageCandidates" :key="`last-${item.url}`" :value="item.url">
                  {{ item.name }}
                </option>
              </select>
            </label>
            <p class="cnp-setting-note">{{ t('首帧卡死视频开头，尾帧卡死结尾。首尾帧模式不能与参考图混用。') }}</p>
            <p v-if="upstream.some((item) => item.kind === 'audio') || audioCandidates.length || videoConfig.referenceAudios.length" class="cnp-setting-note">
              {{ t('首尾帧模式不使用参考音频，已连接的音频素材会保留。') }}
            </p>
          </section>

          <section v-if="props.videoConfig && videoMode === 'reference'">
            <h4>{{ t('参考素材') }}</h4>
            <p v-if="videoConfig.referenceVideos.length || videoCandidates.length" class="cnp-setting-note">
              {{ t('使用参考视频时，输出比例随输入视频，时长按下方设置。') }}
            </p>

            <div v-if="videoConfig.referenceImages.length" class="cnp-picked-row">
              <button
                v-for="url in videoConfig.referenceImages"
                :key="`ri-${url}`"
                type="button"
                class="cnp-picked-chip"
                :title="t('点击移除')"
                @click="toggleReference('referenceImages', url)"
              >{{ mediaName(url) }} ✕</button>
            </div>
            <template v-if="videoAllowsReference(effectiveModel, 'image')">
              <p class="cnp-setting-sub">{{ t('参考图（风格 / 形象）') }}</p>
            <div v-if="imageCandidates.length" class="cnp-ref-pick-grid">
              <button
                v-for="item in imageCandidates"
                :key="`img-${item.url}`"
                type="button"
                class="cnp-ref-pick"
                :class="{ 'is-on': referenceOn('referenceImages', item.url) }"
                @click="toggleReference('referenceImages', item.url)"
              >
                <img v-if="item.thumb" :src="item.thumb" alt="" />
                <span>{{ item.name }}</span>
              </button>
            </div>
            <p v-else class="cnp-setting-note">{{ t('没有可选图片：先在左侧接入图片，或在「画布参考」里上传。') }}</p>
            </template>

            <template v-if="videoAllowsReference(effectiveModel, 'video')">
            <p class="cnp-setting-sub">{{ t('参考视频（动作 / 运镜）') }}</p>
            <div v-if="videoCandidates.length" class="cnp-ref-pick-grid is-wide">
              <button
                v-for="item in videoCandidates"
                :key="`vid-${item.url}`"
                type="button"
                class="cnp-ref-pick"
                :class="{ 'is-on': referenceOn('referenceVideos', item.url) }"
                @click="toggleReference('referenceVideos', item.url)"
              >
                <span class="cnp-ref-pick-icon">▶</span>
                <span>{{ item.name }}</span>
              </button>
            </div>
            <p v-else class="cnp-setting-note">{{ t('没有可选视频：把视频节点接到本节点左侧。') }}</p>
            </template>

            <template v-if="videoSupportsAudioReferences">
            <p class="cnp-setting-sub">{{ t('参考音频（音色）') }}</p>
            <p v-if="videoCapability(effectiveModel)?.audioNeedsVisual" class="cnp-setting-note">
              {{ t('当前视频通道要求参考音频搭配至少一张参考图或一段参考视频。') }}
            </p>
            <div v-if="audioCandidates.length" class="cnp-ref-pick-grid is-wide">
              <button
                v-for="item in audioCandidates"
                :key="`aud-${item.url}`"
                type="button"
                class="cnp-ref-pick"
                :class="{ 'is-on': audioReferenceOn(item) }"
                :disabled="item.roleSample || videoAudioMentions.length > 0"
                :title="item.roleSample && !videoAudioMentions.length ? t('已连线的角色音色会自动作为参考。') : undefined"
                @click="toggleReference('referenceAudios', item.url)"
              >
                <span class="cnp-ref-pick-icon">♫</span>
                <span>{{ item.name }}</span>
              </button>
            </div>
            <p v-else class="cnp-setting-note">{{ t('没有可选音频：把音频节点接到本节点左侧。') }}</p>
            <p v-if="audioCandidates.length" class="cnp-setting-note">
              {{ t('勾选音频可作为模型参考。连线的角色音色自动使用；提示词明确 @ 音频时，只使用指定的音频。') }}
            </p>
            </template>
          </section>

          <section>
            <h4>{{ t('比例') }}</h4>
            <div class="cnp-ratio-grid">
              <button
                v-for="option in ratioOptions"
                :key="option.value || 'auto'"
                type="button"
                class="cnp-ratio"
                :class="{ 'is-on': String(ratio || '') === option.value }"
                :aria-pressed="String(ratio || '') === option.value"
                @click="pickRatio(option.value)"
              >
                <i :class="`is-${option.value ? option.value.replace(':', '-') : 'auto'}`" aria-hidden="true" />
                <span>{{ option.label }}</span>
              </button>
            </div>
          </section>

          <section>
            <h4>{{ t('画质') }}</h4>
            <div v-if="resolutionOptions.length" class="cnp-segment">
              <button
                v-for="value in resolutionOptions"
                :key="value"
                type="button"
                :class="{ 'is-on': String(resolution || resolutionOptions[0]).toLowerCase() === value.toLowerCase() }"
                :aria-pressed="String(resolution || resolutionOptions[0]).toLowerCase() === value.toLowerCase()"
                @click="pickResolution(value)"
              >{{ value.toUpperCase() }}</button>
            </div>
            <p v-else class="cnp-setting-note">{{ t('当前模型没有可选画质') }}</p>
          </section>

          <section>
            <div class="cnp-setting-label">
              <h4>{{ t('视频时长') }}</h4>
              <span>{{ durationValue }}s</span>
            </div>
            <input
              class="cnp-range"
              type="range"
              :min="durationMin"
              :max="durationMax"
              :aria-label="t('视频时长')"
              :disabled="durationFromPrompt"
              step="1"
              :value="durationValue"
              @input="setDuration"
            />
            <p v-if="durationError" class="cnp-setting-note">{{ durationError }}</p>
            <p v-else-if="durationFromPrompt" class="cnp-setting-note">{{ t('时长已从提示词自动匹配；修改提示词即可调整。') }}</p>
          </section>

          <section v-if="videoAudioSupported">
            <h4>
              {{ t('是否开启声音') }}
              <button type="button" class="cnp-info" :aria-label="t('生成音频说明')" @click="showAudioHelp">!</button>
            </h4>
            <div class="cnp-segment">
              <button type="button" :aria-pressed="audioOn" :class="{ 'is-on': audioOn }" @click="setAudio(true)">{{ t('开启') }}</button>
              <button type="button" :aria-pressed="!audioOn" :class="{ 'is-on': !audioOn }" @click="setAudio(false)">{{ t('关闭') }}</button>
            </div>
            <p class="cnp-setting-note">{{ t('开启后由模型直接生成对白与环境声；关闭则只出画面。参考音频只影响音色参考。') }}</p>
          </section>
        </template>

        <template v-if="kind === 'image'">
          <section>
            <h4>{{ t('比例') }}</h4>
            <div class="cnp-ratio-grid">
              <button
                v-for="option in ratioOptions"
                :key="`image-${option.value || 'auto'}`"
                type="button"
                class="cnp-ratio"
                :class="{ 'is-on': String(ratio || '') === option.value }"
                :aria-pressed="String(ratio || '') === option.value"
                @click="pickRatio(option.value)"
              >
                <i :class="`is-${option.value ? option.value.replace(':', '-') : 'auto'}`" aria-hidden="true" />
                <span>{{ option.label }}</span>
              </button>
            </div>
          </section>

          <section v-if="qualities?.length">
            <h4>{{ t('画质') }}</h4>
            <div class="cnp-segment is-wrap">
              <button
                v-for="value in ['', ...qualities]"
                :key="value"
                type="button"
                :class="{ 'is-on': (quality || '') === value }"
                :aria-pressed="(quality || '') === value"
                @click="emit('update:quality', value)"
              >{{ imageQualityLabel(value) }}</button>
            </div>
          </section>

          <section v-if="sizeOptions.length">
            <h4>{{ t('尺寸') }}</h4>
            <div class="cnp-segment is-wrap">
              <button
                v-for="item in sizeOptions"
                :key="`size-${item.value || 'auto'}`"
                type="button"
                :class="{ 'is-on': String(size || '') === item.value }"
                :aria-pressed="String(size || '') === item.value"
                @click="emit('update:size', item.value)"
              >{{ item.label }}</button>
            </div>
          </section>
        </template>

        <slot name="settings" />
        </div>
      </div>
      </Teleport>
    </div>
  </Teleport>

  <!-- 菜单使用视口坐标，跟随缩放后的触发按钮与提示词框。 -->
  <Teleport to="body">
    <div
      v-if="pop === 'more'"
      ref="moreMenuEl"
      class="cnp-pop cnp-more-pop cn-glass"
      :style="morePosition"
      @pointerdown.stop
      @keydown.esc.stop.prevent="closePopovers"
    >
      <button type="button" :disabled="!upstreamText" @click="fillUpstream">
        <CnIcon name="arrow-down" :size="14" />{{ t('填入上游文本') }}
      </button>
      <button type="button" :disabled="!modelValue.trim()" @click="copyPrompt">
        <CnIcon name="copy" :size="14" />{{ t('复制提示词') }}
      </button>
      <button type="button" :disabled="!modelValue.trim()" @click="clearPrompt">
        <CnIcon name="trash" :size="14" />{{ t('清空提示词') }}
      </button>
    </div>
    <ul v-if="atOpen && atFiltered.length" ref="mentionMenuEl" class="qps-at cn-glass" :style="mentionPosition" @pointerdown.stop>
      <li v-for="(m, i) in atFiltered" :key="m.name">
        <button
          type="button"
          :class="{ 'is-on': i === atIndex }"
          @pointerdown.prevent
          @click="pickMention(m)"
        >
          <span class="qps-at-thumb" :class="{ 'is-video': m.kind === 'video', 'is-audio': m.kind === 'audio' }">
            <img v-if="m.kind === 'image' && m.thumb" :src="m.thumb" alt="" />
            <em v-else>{{ mediaGlyph(m.kind) }}</em>
          </span>
          <span class="qps-at-name">{{ m.name }}</span>
          <span class="qps-at-from">{{ m.from }}</span>
        </button>
      </li>
    </ul>
  </Teleport>

  <!-- @ 资产预览：提示词里的 chip / 可用参考列表都能点开 -->
  <Teleport to="body">
    <div v-if="previewItem" class="qps-preview" @click.self="previewItem = null">
      <figure class="cn-glass" @click.stop>
        <header>
          <strong>@{{ previewItem.name }}</strong>
          <span>{{ previewItem.from }}</span>
          <button type="button" :aria-label="t('关闭')" @click="previewItem = null">✕</button>
        </header>
        <img
          v-if="previewItem.kind === 'image'"
          :src="mediaUrl(previewItem.url)"
          :alt="previewItem.name"
          draggable="false"
        />
        <video
          v-else-if="previewItem.kind === 'video'"
          :src="mediaUrl(previewItem.url)"
          controls
          autoplay
          playsinline
          @click.stop
        />
        <audio
          v-else
          :src="mediaUrl(previewItem.url)"
          controls
          autoplay
          @click.stop
        />
      </figure>
    </div>
  </Teleport>

  <CameraMovementDialog
    :open="movementOpen"
    @close="movementOpen = false"
    @select="applyMovement"
  />

  <PromptLibraryDialog
    :open="libraryOpen"
    :current-prompt="modelValue"
    @close="libraryOpen = false"
    @select="fillLibraryPrompt"
  />

  <CanvasTemplateDialog v-if="templateDialog" :kind="templateDialog" @close="templateDialog = undefined" @select="applyTemplate" />

  <input ref="refInput" type="file" accept="image/*,video/*,audio/*" hidden @change="onRefChange" />
</template>

<style scoped>
.cnp-duration-warning { margin: 0; padding: 4px 12px 9px; color: #ffbb91; font-size: 12px; line-height: 1.45; overflow-wrap: anywhere; }
/* ==========================================================================
   提示词浮层 —— 按 libtv 选中节点下方那块 panel 复刻：
     快捷卡 48 高 / 间距 6 / 圆角 16
     主面板 660 宽，部分视频节点用 880 宽
     工具栏 36 / 输入区 90 / 底栏 50
     展开态 800×600，居中浮在画布上
   ========================================================================== */

.cnp-lib {
  position: relative;
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
  width: 660px;
  max-width: calc(100vw - 32px);
  container: canvas-prompt / inline-size;
  color: var(--cn-text);
  font-size: 13px;
  pointer-events: auto;
}

.cnp-quick {
  display: flex;
  flex: none;
  align-items: stretch;
  gap: 6px;
  width: 660px;
  height: 48px;
  padding: 0 4px;
  box-sizing: border-box;
}

.cnp-lib.is-video .cnp-quick {
  width: 880px;
  max-width: 100%;
}

.cnp-quick-card {
  display: flex;
  flex: 1;
  align-items: center;
  gap: 8px;
  min-width: 0;
  height: 48px;
  padding: 0 12px 0 8px;
  border: 0;
  border-radius: 16px;
  background: rgba(255, 255, 255, 0.05);
  color: var(--cn-text);
  font: inherit;
  font-size: 13px;
  text-align: left;
  cursor: pointer;
  transition: background 120ms ease;
}

.cnp-quick-card:hover,
.cnp-quick-card.is-on {
  background: rgba(255, 255, 255, 0.09);
}

.cnp-quick-icon {
  display: grid;
  flex: none;
  place-items: center;
  width: 30px;
  height: 30px;
  overflow: hidden;
  border-radius: 8px;
  color: #fff;
  background: linear-gradient(135deg, #40564f, #9ba69a);
}

.cnp-quick-card:nth-child(2) .cnp-quick-icon {
  background: linear-gradient(135deg, #573039, #c06d66);
}

.cnp-quick-card:nth-child(3) .cnp-quick-icon {
  background: linear-gradient(135deg, #2d2d5b, #7270b9);
}

.cnp-quick-card:nth-child(4) .cnp-quick-icon {
  background: linear-gradient(135deg, #5a5220, #c1b24e);
}

.cnp-quick-card:nth-child(5) .cnp-quick-icon {
  background: linear-gradient(135deg, #294159, #6e9dc6);
}

.cnp-quick-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ---------- 主面板 ---------- */

.cnp-shot-template-bar {
  display: flex;
  flex: none;
  flex-wrap: wrap;
  gap: 8px;
  padding: 7px 10px;
  border-bottom: 1px solid var(--cn-card-border);
  border-radius: 22px 22px 0 0;
  background: color-mix(in srgb, var(--cn-text) 4%, transparent);
}

.cnp-shot-template-bar button.is-on {
  border-color: var(--cn-card-border-hover);
  background: color-mix(in srgb, var(--cn-text) 16%, transparent);
}

.cnp-shot-template-bar button {
  display: inline-flex;
  align-items: center;
  min-height: 35px;
  gap: 8px;
  padding: 4px 12px 4px 5px;
  border: 1px solid var(--cn-card-border);
  border-radius: 11px;
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
  color: var(--cn-text);
  font: inherit;
  font-size: 12px;
  font-weight: 600;
  cursor: pointer;
}

.cnp-shot-template-bar button:hover:not(:disabled) {
  border-color: var(--cn-card-border-hover);
  background: color-mix(in srgb, var(--cn-text) 14%, transparent);
}

.cnp-shot-template-bar button:disabled { opacity: .5; cursor: default; }
.cnp-shot-template-bar img { width: 26px; height: 26px; object-fit: contain; border-radius: 6px; }

.cnp-panel {
  position: relative;
  isolation: isolate;
  display: flex;
  flex: none;
  flex-direction: column;
  box-sizing: border-box;
  width: 100%;
  overflow: visible;
  border: 1px solid transparent;
}

/* Keep the blur behind the editor so its popovers can sample the canvas. */
.cnp-panel-surface {
  --cn-glass-radius: 24px;
  --cn-glass-fill: .83;
  position: absolute;
  z-index: -1;
  inset: -1px;
  pointer-events: none;
}

.cnp-panel :is(button, input, textarea):focus-visible {
  outline: 2px solid var(--cn-accent);
  outline-offset: -1px;
}

.cnp-editor:focus-within {
  box-shadow: inset 0 0 0 1px var(--cn-accent-soft);
}

/* 视频节点的提示词面板按参考节点使用 880px 工作区：节点本体仍是
   320px，提示词与素材芯片从节点下方展开，不挤压画布上的视频画面。 */
.cnp-lib.is-video {
  width: 888px;
  max-width: min(888px, calc(100vw - 32px));
}

.cnp-lib.is-video .cnp-tools {
  height: 42px;
  padding: 12px 14px 0;
}

.cnp-lib.is-video:not(.is-expanded) .cnp-editor {
  height: 174px;
  min-height: 174px;
  max-height: 300px;
}

.cnp-lib.is-video .cnp-foot {
  height: 52px;
  padding: 8px 14px 10px;
}

.cnp-input-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 54px;
  padding: 8px 14px 4px;
  border-top: 1px solid rgba(255, 255, 255, 0.06);
}

.cnp-add-ref {
  display: grid;
  flex: none;
  place-items: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 1px solid rgba(255, 255, 255, 0.16);
  border-radius: 8px;
  background: rgba(255, 255, 255, 0.04);
  color: rgba(255, 255, 255, 0.72);
  font-size: 20px;
  font-weight: 300;
  line-height: 1;
  cursor: pointer;
}

.cnp-add-ref:hover {
  border-color: var(--cn-accent);
  color: #fff;
}
.cnp-add-ref.is-labeled { width: auto; padding: 0 8px; font-size: 11px; font-weight: 500; white-space: nowrap; }
.cnp-seed-video-url { display: flex; gap: 6px; padding: 8px; }
.cnp-seed-video-url input { min-width: 0; flex: 1; color: var(--cn-text); border: 1px solid var(--cn-border); border-radius: 6px; padding: 4px 7px; background: transparent; }

.cnp-input-chips {
  display: flex;
  flex: 1;
  align-items: center;
  gap: 7px;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: thin;
}

.cnp-input-chip {
  position: relative;
  display: grid;
  flex: none;
  place-items: center;
  width: 42px;
  height: 42px;
  overflow: hidden;
  border: 1px solid rgba(107, 196, 224, 0.48);
  border-radius: 7px;
  background: #24495a;
}

.cnp-input-chip img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.cnp-chip-remove {
  position: absolute;
  top: 2px;
  right: 2px;
  display: grid;
  place-items: center;
  width: 18px;
  height: 18px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: #171d26db;
  color: #fff;
  opacity: 0;
  pointer-events: none;
  cursor: pointer;
}

.cnp-input-chip:hover .cnp-chip-remove,
.cnp-chip-remove:focus-visible {
  opacity: 1;
  pointer-events: auto;
}

.cnp-chip-remove:hover { background: #943d45; }

.cnp-chip-glyph {
  color: #d9f1ff;
  font-size: 17px;
}

.cnp-chip-index {
  position: absolute;
  right: 2px;
  bottom: 1px;
  min-width: 14px;
  padding: 0 3px;
  border-radius: 4px;
  background: rgba(0, 0, 0, 0.62);
  color: #fff;
  font-size: 10px;
  line-height: 14px;
  text-align: center;
}

.cnp-tools {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 36px;
  padding: 12px 12px 0;
  box-sizing: border-box;
}

.cnp-tools-left {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  overflow: hidden;
}

.cnp-tool {
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: 999px;
  background: color-mix(in srgb, var(--cn-text) 6%, transparent);
  color: var(--cn-muted);
  font: inherit;
  font-size: 12px;
  line-height: 24px;
  white-space: nowrap;
  cursor: pointer;
  transition: background 120ms ease, color 120ms ease;
}

.cnp-tool:hover:not(:disabled),
.cnp-tool.is-on {
  background: color-mix(in srgb, var(--cn-text) 12%, transparent);
  color: var(--cn-text);
}

.cnp-tool:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.cnp-tool.is-icon {
  width: 24px;
  padding: 0;
  justify-content: center;
}

.cnp-tool em {
  display: grid;
  place-items: center;
  min-width: 14px;
  height: 14px;
  padding: 0 4px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.12);
  color: #dcdcdc;
  font-style: normal;
  font-size: 9px;
  line-height: 14px;
}

.cnp-expand {
  display: grid;
  flex: none;
  place-items: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: rgba(255, 255, 255, 0.6);
  cursor: pointer;
}

.cnp-expand:hover {
  background: rgba(255, 255, 255, 0.1);
  color: #fff;
}

/* ---------- 输入区（textarea + 高亮镜像） ---------- */

.cnp-movement-row {
  display: flex;
  flex: none;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  padding: 0 16px 5px;
}

.cnp-movement-chip {
  display: inline-flex;
  height: 24px;
  align-items: center;
  gap: 5px;
  padding: 0 4px 0 8px;
  border: 1px solid color-mix(in srgb, var(--cn-accent) 35%, #3a3f48);
  border-radius: 6px;
  background: color-mix(in srgb, var(--cn-accent) 14%, #22262e);
  color: #cdd8ff;
  font-size: 11px;
  line-height: 22px;
}

.cnp-movement-chip > button {
  display: grid;
  width: 16px;
  height: 16px;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: #8f95a2;
  font: inherit;
  font-size: 9px;
  cursor: pointer;
}

.cnp-movement-chip > button:hover {
  background: rgb(255 255 255 / 0.1);
  color: #fff;
}

.cnp-editor {
  display: flex;
  flex-direction: column;
  gap: 4px;
  flex: none;
  height: 108px;
  min-height: 0;
  padding: 12px 16px 8px;
  box-sizing: border-box;
}

.qps-editor {
  position: relative;
  flex: 1 1 0;
  width: 100%;
  min-height: 0;
  box-sizing: border-box;
}

.qps-mirror,
.qps-input {
  box-sizing: border-box;
  width: 100%;
  height: 100%;
  min-height: 0;
  padding: 0;
  font: inherit;
  font-size: 14px;
  line-height: 22px;
  letter-spacing: normal;
  white-space: pre-wrap;
  overflow-wrap: break-word;
  word-break: break-word;
  tab-size: 4;
}

.qps-mirror {
  position: absolute;
  inset: 0;
  z-index: 2;
  overflow: hidden;
  color: #f7f7f7;
  pointer-events: none;
}

.qps-placeholder {
  color: rgba(255, 255, 255, 0.3);
}

.qps-input {
  position: relative;
  z-index: 1;
  display: block;
  border: 0;
  outline: none;
  background: transparent;
  color: transparent;
  caret-color: #f7f7f7;
  resize: none;
  scrollbar-width: none;
}

.qps-input::-webkit-scrollbar {
  width: 0;
  height: 0;
}

.qps-input::selection {
  background: color-mix(in srgb, var(--cn-accent) 42%, transparent);
}

.qps-mention {
  /* 镜像必须和 textarea 的字符宽度完全一致，否则光标会错位。
     不能用 padding / font-weight / 后缀小圆点改变排版。 */
  position: relative;
  padding: 0;
  border-radius: 3px;
  background: color-mix(in srgb, var(--cn-accent) 20%, transparent);
  color: #a9c2ff;
  font-weight: inherit;
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--cn-accent) 20%, transparent);
  pointer-events: auto;
  cursor: pointer;
}

.qps-mention:hover {
  background: color-mix(in srgb, var(--cn-accent) 34%, transparent);
  color: #d6e2ff;
}

.qps-mention.is-video {
  background: color-mix(in srgb, #a855f7 22%, transparent);
  color: #d8b4fe;
}

.qps-mention.is-audio {
  background: color-mix(in srgb, #22c55e 20%, transparent);
  color: #bbf7d0;
}

.cnp-editor.has-character { gap: 5px; }
.cnp-char-count { display: flex; flex: none; justify-content: flex-end; gap: 8px; color: var(--cn-muted); font-size: 11px; line-height: 14px; font-variant-numeric: tabular-nums; }
.cnp-char-count.is-over { color: var(--cn-danger, #f0716b); }
.cnp-character-tag { display: inline-flex; align-items: center; align-self: flex-start; gap: 6px; padding: 3px 6px 3px 8px; border: 1px solid #ffffff20; border-radius: 6px; background: #ffffff15; color: #f1f1f1; font-size: 12px; }
.cnp-character-tag button { display: inline-flex; padding: 1px; border: 0; border-radius: 3px; background: transparent; color: #ddd; cursor: pointer; }
.cnp-character-tag button:hover:not(:disabled) { background: #ffffff20; color: #fff; }

.qps-mention-remove {
  position: absolute;
  z-index: 1;
  top: -3px;
  right: -12px;
  display: grid;
  place-items: center;
  width: 16px;
  height: 16px;
  padding: 0;
  border: 1px solid var(--cn-accent);
  border-radius: 50%;
  background: #252e43;
  color: #fff;
  font: inherit;
  font-size: 12px;
  line-height: 1;
  opacity: 0;
  pointer-events: none;
  cursor: pointer;
}

.qps-mention:hover .qps-mention-remove {
  opacity: 1;
  pointer-events: auto;
}

/* 运镜整句高亮：和 @ 素材一样只改颜色，不加 padding / 字重，避免光标错位。 */
.qps-movement {
  padding: 0;
  border-radius: 3px;
  background: color-mix(in srgb, #f59e0b 18%, transparent);
  box-shadow: 0 0 0 2px color-mix(in srgb, #f59e0b 18%, transparent);
  color: #ffd89b;
  font-weight: inherit;
  -webkit-box-decoration-break: clone;
  box-decoration-break: clone;
}

.qps-mention-dot {
  display: inline-block;
  width: 4px;
  height: 4px;
  margin: 0 0 2px 2px;
  border-radius: 50%;
  background: currentColor;
  vertical-align: middle;
}

/* ---------- 底栏 ---------- */

.cnp-foot {
  display: flex;
  flex: none;
  align-items: center;
  gap: 8px;
  height: 50px;
  padding: 8px 10px 10px;
  box-sizing: border-box;
}

.cnp-lib.is-video .cnp-foot {
  gap: 10px;
}

.cnp-video-modes {
  display: inline-flex;
  flex: none;
  gap: 2px;
  padding: 2px;
  border: 1px solid rgba(255, 255, 255, 0.1);
  border-radius: 7px;
  background: rgba(0, 0, 0, 0.18);
}

.cnp-video-modes button {
  padding: 3px 7px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: rgba(255, 255, 255, 0.67);
  font: inherit;
  font-size: 12px;
  line-height: 16px;
  white-space: nowrap;
  cursor: pointer;
}

.cnp-video-modes button:hover:not(:disabled),
.cnp-video-modes button[aria-pressed='true'] {
  background: rgba(255, 255, 255, 0.14);
  color: #fff;
}

.cnp-video-modes button:disabled {
  cursor: default;
}

.cnp-lib.is-video .cnp-model {
  max-width: 210px;
}

.cnp-video-credits {
  flex: none;
  color: rgba(255, 255, 255, 0.7);
  font-size: 12px;
  white-space: nowrap;
}

.cnp-gen.is-video-send {
  display: grid;
  flex: none;
  place-items: center;
  width: 34px;
  height: 30px;
  padding: 0;
  border-radius: 8px;
}

.cnp-model {
  flex: none;
  max-width: 190px;
  height: 26px;
  padding: 0 7px;
  border: 1px solid transparent;
  border-radius: 6px;
  outline: none;
  background: transparent;
  color: #fff;
  font: inherit;
  font-size: 12.5px;
  font-weight: 500;
  cursor: pointer;
}

.cnp-model-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.cnp-model-btn:hover,
.cnp-model-btn.is-on {
  border-color: rgba(255, 255, 255, 0.1);
  background: rgba(255, 255, 255, 0.08);
}

.cnp-model-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cnp-model-pop {
  left: 8px;
  bottom: 58px;
  width: 280px;
  max-height: 360px;
  padding: 0;
  border-radius: 14px;
  overflow: hidden;
}

.cnp-model-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  max-height: 260px;
  overflow-y: auto;
  padding: 0 4px 4px;
  scrollbar-width: thin;
  scrollbar-color: #3a3f48 transparent;
}

.cnp-model-option {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  width: 100%;
  height: 34px;
  flex: none;
  padding: 0 10px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: #fff;
  font: inherit;
  font-size: 12.5px;
  text-align: left;
  cursor: pointer;
}

.cnp-model-option:hover {
  background: rgba(255, 255, 255, 0.07);
}

.cnp-model-option:disabled {
  opacity: 0.38;
  cursor: not-allowed;
}

.cnp-model-option:disabled:hover {
  background: transparent;
}

.cnp-model-option.is-on {
  background: rgba(79, 140, 255, 0.16);
  color: #d6e6ff;
}

.cnp-model-option-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cnp-model-check {
  flex: none;
  color: #8db6ff;
  font-size: 12px;
}

.cnp-model-empty {
  margin: 8px 10px 12px;
  color: rgba(255, 255, 255, 0.4);
  font-size: 12px;
  line-height: 1.5;
  text-align: center;
}

.cnp-model-foot {
  padding: 9px 12px;
  border-top: 1px solid rgba(255, 255, 255, 0.06);
  color: rgba(255, 255, 255, 0.36);
  font-size: 10.5px;
}

/* 模型下拉弹出动画 */
.cnp-model-pop-enter-active,
.cnp-model-pop-leave-active {
  transition: opacity 0.16s ease, transform 0.18s cubic-bezier(0.16, 1, 0.3, 1);
}

.cnp-model-pop-enter-from,
.cnp-model-pop-leave-to {
  opacity: 0;
  transform: translateY(8px) scale(0.98);
}

.cnp-mode,
.cnp-param {
  flex: none;
  color: rgba(255, 255, 255, 0.6);
  font-size: 12px;
  white-space: nowrap;
}

.cnp-params {
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 5px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: rgba(255, 255, 255, 0.6);
  font: inherit;
  font-size: 12px;
  white-space: nowrap;
  cursor: pointer;
}

.cnp-params:hover,
.cnp-params.is-on {
  background: rgba(255, 255, 255, 0.08);
  color: #fff;
}

.cnp-foot-spacer {
  flex: 1;
  min-width: 0;
}

.cnp-prompt-optimize {
  display: inline-flex;
  flex: none;
  align-items: center;
  justify-content: center;
  gap: 5px;
  min-width: 30px;
  height: 30px;
  padding: 0 7px;
  border: 1px solid rgba(255, 255, 255, 0.1);
  border-radius: 7px;
  background: #282828;
  color: rgba(255, 255, 255, 0.76);
  cursor: pointer;
  transition: background 120ms ease, color 120ms ease, border-color 120ms ease;
}

.cnp-prompt-optimize-price {
  font-size: 11px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.cnp-quote-error {
  margin: 0;
  padding: 0 12px 8px;
  color: var(--cn-danger, #f0716b);
  font-size: 11px;
  overflow-wrap: anywhere;
}

.cnp-prompt-optimize:hover:not(:disabled) {
  border-color: rgba(255, 255, 255, 0.22);
  background: #383838;
  color: #fff;
}

.cnp-prompt-optimize:disabled {
  opacity: 0.42;
  cursor: not-allowed;
}

.cnp-prompt-optimize-spin {
  animation: cnp-optimize-spin 900ms linear infinite;
}

@keyframes cnp-optimize-spin {
  to { transform: rotate(360deg); }
}

.cnp-upcount {
  display: inline-flex;
  flex: none;
  align-items: center;
  height: 20px;
  padding: 0 6px;
  border-radius: 6px;
  background: rgba(255, 255, 255, 0.06);
  color: rgba(255, 255, 255, 0.45);
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}

.cnp-upcount.is-ready {
  background: color-mix(in srgb, var(--cn-ok) 18%, transparent);
  color: var(--cn-ok);
}

.cnp-gen {
  display: inline-flex;
  flex: none;
  align-items: center;
  gap: 5px;
  height: 30px;
  padding: 0 12px;
  border: 1px solid rgba(255, 255, 255, 0.1);
  border-radius: 999px;
  background: #2f2f2f;
  color: #fff;
  font: inherit;
  font-size: 12px;
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: background 120ms ease, border-color 120ms ease;
}

.cnp-gen:hover:not(:disabled) {
  border-color: rgba(255, 255, 255, 0.2);
  background: #3a3a3a;
}

.cnp-gen:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

/* ---------- 浮层 ---------- */

.cnp-pop {
  --cn-glass-fill: .88;
  position: absolute;
  z-index: 30;
  display: flex;
  flex-direction: column;
  gap: 2px;
  box-sizing: border-box;
  max-width: calc(100% - 16px);
  padding: 6px;
}

.cnp-pop header {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 28px;
  padding: 0 8px;
  color: var(--cn-muted);
  font-size: 12px;
  font-weight: 500;
}

.cnp-pop header strong {
  color: var(--cn-text);
  font-size: 13px;
  font-weight: 500;
}

.cnp-pop header span {
  overflow: hidden;
  color: var(--cn-dim);
  font-size: 11px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cnp-pop > button,
.cnp-preset-groups button,
.cnp-quick-pop > button {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  height: 32px;
  padding: 0 8px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: #fff;
  font: inherit;
  font-size: 13px;
  text-align: left;
  cursor: pointer;
}

.cnp-pop > button:hover:not(:disabled),
.cnp-preset-groups button:hover,
.cnp-quick-pop > button:hover {
  background: rgba(255, 255, 255, 0.07);
}

.cnp-pop > button:disabled {
  color: rgba(255, 255, 255, 0.3);
  cursor: not-allowed;
}

.cnp-quick-pop {
  top: 60px;
  left: 4px;
  width: 300px;
}

.cnp-refs-pop {
  top: 60px;
  left: 4px;
  width: 360px;
  max-height: 360px;
}

.cnp-presets-pop {
  top: 60px;
  left: 4px;
  width: 370px;
  max-height: 420px;
}

.cnp-more-pop {
  position: fixed;
  z-index: 6200;
  overflow-y: auto;
}

.cnp-more-pop > button {
  flex: none;
}


.cnp-refs-scroll {
  min-height: 0;
  overflow: auto;
  padding: 2px 2px 4px;
  overscroll-behavior: contain;
}

.cnp-refs-block > p {
  margin: 6px 6px 4px;
  color: rgba(255, 255, 255, 0.3);
  font-size: 11px;
}

.cnp-ref-row {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  min-height: 30px;
  padding: 3px 6px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: #fff;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.cnp-ref-row:hover {
  background: rgba(255, 255, 255, 0.07);
}

.cnp-ref-row.is-empty {
  opacity: 0.45;
}

.cnp-ref-kind {
  flex: none;
  min-width: 30px;
  color: rgba(255, 255, 255, 0.4);
  font-size: 10px;
}

.cnp-ref-name {
  flex: 1;
  overflow: hidden;
  min-width: 0;
  font-size: 12px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cnp-ref-value {
  flex: none;
  max-width: 96px;
  overflow: hidden;
  color: rgba(255, 255, 255, 0.35);
  font-size: 10.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cnp-ref-thumb {
  display: grid;
  flex: none;
  place-items: center;
  width: 24px;
  height: 24px;
  overflow: hidden;
  border-radius: 6px;
  background: rgba(255, 255, 255, 0.08);
  color: rgba(255, 255, 255, 0.5);
  font-size: 9px;
}

.cnp-ref-thumb > img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.cnp-ref-thumb.is-video {
  background: color-mix(in srgb, #a855f7 22%, transparent);
  color: #e9d5ff;
}

.cnp-ref-thumb.is-audio {
  background: color-mix(in srgb, #22c55e 20%, transparent);
  color: #bbf7d0;
}

.cnp-ref-del {
  display: grid;
  flex: none;
  place-items: center;
  width: 18px;
  height: 18px;
  border-radius: 5px;
  color: rgba(255, 255, 255, 0.35);
  font-size: 9px;
  cursor: pointer;
}

.cnp-ref-del:hover {
  background: rgba(242, 85, 90, 0.18);
  color: #f2555a;
}

.cnp-ref-empty {
  margin: 4px 8px 8px;
  color: rgba(255, 255, 255, 0.3);
  font-size: 11px;
  line-height: 1.5;
}

.cnp-refs-pop footer {
  display: flex;
  flex: none;
  gap: 4px;
  padding: 4px;
  border-top: 1px solid rgba(255, 255, 255, 0.07);
}

.cnp-pop-action {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex: 1;
  justify-content: center;
  height: 28px;
  padding: 0 8px;
  border: 1px solid rgba(255, 255, 255, 0.1);
  border-radius: 8px;
  background: rgba(255, 255, 255, 0.04);
  color: #fff;
  font: inherit;
  font-size: 11.5px;
  cursor: pointer;
}

.cnp-pop-action:hover:not(:disabled) {
  background: rgba(255, 255, 255, 0.08);
}

.cnp-preset-groups {
  min-height: 0;
  overflow: auto;
  padding: 2px 2px 4px;
}

.cnp-preset-groups section + section {
  margin-top: 4px;
  padding-top: 4px;
  border-top: 1px solid rgba(255, 255, 255, 0.06);
}

.cnp-preset-groups section > p {
  margin: 4px 8px 2px;
  color: rgba(255, 255, 255, 0.3);
  font-size: 11px;
}

/* ---------- 视频生成参数浮层 ---------- */

.cnp-settings-pop {
  left: 8px;
  bottom: 58px;
  width: 404px;
  max-height: min(500px, calc(100dvh - 210px));
  overflow-y: auto;
  padding: 0;
  border-radius: 16px;
  overscroll-behavior: contain;
}

.cnp-settings-pop.is-floating {
  --cn-glass-fill: .98;
  --cn-glass-blur: 22px;
  --cn-glass-radius: 16px;
  position: fixed;
  inset: auto;
  z-index: 6200;
  max-width: calc(100vw - 16px);
  overflow: hidden;
}

.cnp-settings-pop .cnp-settings-header {
  height: auto;
  min-height: 42px;
  padding: 6px 12px 6px 16px;
  border-bottom: 1px solid var(--cn-card-border);
  background: color-mix(in srgb, var(--cn-text) 4%, transparent);
}

.cnp-settings-header button {
  display: grid;
  place-items: center;
  width: 27px;
  height: 27px;
  padding: 0;
  border: 1px solid var(--cn-card-border);
  border-radius: 8px;
  background: color-mix(in srgb, var(--cn-text) 6%, transparent);
  color: var(--cn-text);
  cursor: pointer;
}

.cnp-settings-header button:hover {
  background: color-mix(in srgb, var(--cn-text) 15%, transparent);
}

.cnp-settings-pop.is-floating .cnp-settings-scroll {
  min-height: 0;
  overflow: auto;
  overscroll-behavior: contain;
  scrollbar-gutter: stable;
  scrollbar-width: thin;
  scrollbar-color: color-mix(in srgb, var(--cn-text) 35%, transparent) transparent;
}

.cnp-settings-scroll:focus-visible {
  outline: 1px solid var(--cn-accent-soft);
  outline-offset: -1px;
}

@supports selector(::-webkit-scrollbar) {
  .cnp-settings-pop.is-floating .cnp-settings-scroll {
    scrollbar-width: auto;
    scrollbar-color: auto;
  }
  .cnp-settings-pop.is-floating .cnp-settings-scroll::-webkit-scrollbar {
    display: block;
    width: 10px;
  }
  .cnp-settings-pop.is-floating .cnp-settings-scroll::-webkit-scrollbar-track {
    margin: 5px 0;
    border-radius: 999px;
    background: color-mix(in srgb, var(--cn-text) 6%, transparent);
  }
  .cnp-settings-pop.is-floating .cnp-settings-scroll::-webkit-scrollbar-thumb {
    border: 2px solid transparent;
    border-radius: 999px;
    background: linear-gradient(90deg, color-mix(in srgb, var(--cn-text) 17%, transparent), color-mix(in srgb, var(--cn-text) 49%, transparent)) padding-box;
    box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--cn-text) 26%, transparent);
  }
  .cnp-settings-pop.is-floating .cnp-settings-scroll::-webkit-scrollbar-thumb:hover {
    background: color-mix(in srgb, var(--cn-accent) 60%, var(--cn-text)) padding-box;
  }
}

.cnp-settings-pop section {
  padding: 14px 16px;
  border-bottom: 1px solid rgba(255, 255, 255, 0.06);
}

.cnp-settings-pop section:last-child {
  border-bottom: 0;
}

.cnp-settings-pop h4 {
  display: flex;
  align-items: center;
  gap: 5px;
  margin: 0 0 10px;
  color: #fff;
  font-size: 13px;
  font-weight: 600;
}

.cnp-setting-note,
.cnp-setting-sub {
  margin: 10px 0 0;
  color: rgba(255, 255, 255, 0.45);
  font-size: 10.5px;
  line-height: 1.5;
}

.cnp-setting-sub {
  margin: 12px 0 6px;
  color: rgba(255, 255, 255, 0.68);
}

.cnp-media-field {
  display: flex;
  align-items: center;
  gap: 10px;
  min-height: 34px;
}

.cnp-media-field + .cnp-media-field {
  margin-top: 6px;
}

.cnp-media-field > span {
  flex: none;
  width: 48px;
  color: rgba(255, 255, 255, 0.55);
  font-size: 11px;
}

.cnp-media-select {
  flex: 1;
  min-width: 0;
  height: 30px;
  padding: 0 8px;
  border: 1px solid rgba(255, 255, 255, 0.12);
  border-radius: 7px;
  background: rgba(255, 255, 255, 0.04);
  color: #fff;
  font: inherit;
  font-size: 11.5px;
  outline: none;
}

.cnp-media-select option {
  background: #1c1c1e;
  color: #fff;
}

.cnp-picked-row {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
}

.cnp-picked-chip {
  height: 24px;
  padding: 0 8px;
  border: 1px solid rgba(255, 255, 255, 0.16);
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.07);
  color: #fff;
  font: inherit;
  font-size: 10.5px;
  cursor: pointer;
}

.cnp-ref-pick-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 6px;
}

.cnp-ref-pick-grid.is-wide {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}

.cnp-ref-pick {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 4px;
  min-width: 0;
  padding: 4px;
  border: 1px solid rgba(255, 255, 255, 0.08);
  border-radius: 8px;
  background: rgba(255, 255, 255, 0.035);
  color: rgba(255, 255, 255, 0.72);
  font: inherit;
  font-size: 10px;
  cursor: pointer;
}

.cnp-ref-pick:hover {
  background: rgba(255, 255, 255, 0.07);
}

.cnp-ref-pick.is-on {
  border-color: rgba(255, 255, 255, 0.85);
  color: #fff;
  background: rgba(255, 255, 255, 0.11);
}

.cnp-ref-pick > img {
  width: 100%;
  height: 52px;
  border-radius: 5px;
  object-fit: cover;
}

.cnp-ref-pick > span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cnp-ref-pick-icon {
  display: grid;
  place-items: center;
  height: 28px;
  color: rgba(255, 255, 255, 0.7);
  font-size: 13px;
}

.cnp-segment.is-wrap {
  flex-wrap: wrap;
}

.cnp-ratio-grid {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 8px;
}

.cnp-ratio {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  height: 56px;
  padding: 0;
  border: 1px solid transparent;
  border-radius: 8px;
  background: rgba(255, 255, 255, 0.04);
  color: #fff;
  font: inherit;
  font-size: 12px;
  cursor: pointer;
}

.cnp-ratio:hover {
  background: rgba(255, 255, 255, 0.08);
}

.cnp-ratio.is-on {
  border-color: rgba(255, 255, 255, 0.9);
  background: #2b2b2b;
}

.cnp-ratio > i {
  display: block;
  width: 20px;
  height: 14px;
  border: 1px solid rgba(255, 255, 255, 0.75);
  border-radius: 2px;
}

.cnp-ratio > i.is-auto {
  height: 17px;
  border-radius: 4px;
}

.cnp-ratio > i.is-16-9,
.cnp-ratio > i.is-21-9 {
  height: 11px;
}

.cnp-ratio > i.is-21-9 {
  width: 24px;
}

.cnp-ratio > i.is-9-16 {
  width: 11px;
  height: 18px;
}

.cnp-ratio > i.is-4-3 {
  width: 19px;
  height: 14px;
}

.cnp-ratio > i.is-1-1 {
  width: 16px;
  height: 16px;
}

.cnp-ratio > i.is-3-4 {
  width: 13px;
  height: 18px;
}

.cnp-segment {
  display: flex;
  gap: 8px;
}

.cnp-segment > button {
  flex: 1;
  height: 40px;
  padding: 0 10px;
  border: 1px solid transparent;
  border-radius: 8px;
  background: rgba(255, 255, 255, 0.04);
  color: #fff;
  font: inherit;
  font-size: 12.5px;
  cursor: pointer;
}

.cnp-segment > button:hover {
  background: rgba(255, 255, 255, 0.08);
}

.cnp-segment > button.is-on {
  border-color: rgba(255, 255, 255, 0.9);
  background: #2b2b2b;
}

.cnp-setting-label {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 10px;
}

.cnp-setting-label h4 {
  margin: 0;
}

.cnp-setting-label span {
  color: rgba(255, 255, 255, 0.45);
  font-size: 12px;
}

.cnp-range {
  display: block;
  width: 100%;
  height: 4px;
  margin: 6px 0 4px;
  border-radius: 999px;
  outline: none;
  background: rgba(255, 255, 255, 0.15);
  appearance: none;
  cursor: pointer;
}

.cnp-range::-webkit-slider-thumb {
  width: 12px;
  height: 18px;
  border: 0;
  border-radius: 3px;
  background: #d9d9d9;
  appearance: none;
  cursor: grab;
}

.cnp-range::-moz-range-thumb {
  width: 12px;
  height: 18px;
  border: 0;
  border-radius: 3px;
  background: #d9d9d9;
  cursor: grab;
}

.cnp-info {
  display: inline-grid;
  place-items: center;
  width: 18px;
  height: 18px;
  padding: 0;
  border: 1px solid rgba(255, 255, 255, 0.3);
  border-radius: 50%;
  background: transparent;
  color: rgba(255, 255, 255, 0.7);
  font: inherit;
  font-size: 11px;
  line-height: 1;
  cursor: pointer;
}

.cnp-info:hover {
  color: #fff;
}
/* ---------- 展开态：同一块面板放大到 800×600 ---------- */

.cnp-expanded-backdrop {
  position: fixed;
  inset: 0;
  z-index: 5199;
  background: transparent;
}

.cnp-lib.is-expanded {
  position: fixed;
  top: 50%;
  left: 50%;
  z-index: 5200;
  width: 800px;
  height: 600px;
  max-width: calc(100vw - 32px);
  max-height: calc(100dvh - 32px);
  padding: 8px 4px 4px;
  gap: 8px;
  transform: translate(-50%, -50%);
}

.cnp-lib.is-expanded .cnp-quick {
  width: 100%;
}

.cnp-lib.is-expanded .cnp-quick-icon {
  width: 34px;
  height: 34px;
  border-radius: 9px;
}

.cnp-lib.is-expanded .cnp-panel {
  width: 100%;
  flex: 1;
  min-height: 0;
}

.cnp-lib.is-expanded .cnp-editor {
  flex: 1 1 0;
  height: auto;
  min-height: 0;
  padding: 12px 16px 16px;
}

.cnp-lib.is-expanded .qps-mirror,
.cnp-lib.is-expanded .qps-input {
  height: 100%;
}

.cnp-lib.is-expanded .cnp-tools-left {
  overflow: visible;
}

/* ---------- @ 下拉菜单 ---------- */

.qps-at {
  --cn-glass-fill: .88;
  position: fixed;
  z-index: 6200;
  display: flex;
  box-sizing: border-box;
  flex-direction: column;
  gap: 2px;
  max-height: 280px;
  margin: 0;
  padding: 4px;
  overflow-y: auto;
  list-style: none;
}

.qps-at > li {
  flex: none;
}

.qps-at > li > button {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  min-height: 32px;
  padding: 3px 8px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 13px;
  text-align: left;
  cursor: pointer;
}

.qps-at > li > button:hover,
.qps-at > li > button.is-on {
  background: rgba(255, 255, 255, 0.07);
}

.qps-at-thumb {
  display: grid;
  flex: none;
  place-items: center;
  width: 26px;
  height: 26px;
  overflow: hidden;
  border-radius: 6px;
  background: rgba(255, 255, 255, 0.08);
  color: var(--cn-muted);
  font-size: 9px;
  font-style: normal;
}

.qps-at-thumb > img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.qps-at-thumb.is-video {
  background: color-mix(in srgb, #a855f7 22%, transparent);
  color: #e9d5ff;
}

.qps-at-thumb.is-audio {
  background: color-mix(in srgb, #22c55e 20%, transparent);
  color: #bbf7d0;
}

.qps-at-name {
  flex: 1;
  overflow: hidden;
  font-size: 13px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.qps-at-from {
  flex: none;
  color: var(--cn-dim);
  font-size: 10px;
}

/* ---------- @ 资产大图预览 ---------- */

.qps-preview {
  position: fixed;
  inset: 0;
  z-index: 7000;
  display: grid;
  place-items: center;
  padding: 28px;
  background: rgba(4, 6, 13, 0.78);
  backdrop-filter: blur(6px);
}

.qps-preview figure {
  --cn-glass-radius: 24px;
  display: flex;
  flex-direction: column;
  max-width: min(1080px, 92vw);
  max-height: 88vh;
  margin: 0;
  overflow: hidden;
}

.qps-preview header {
  display: flex;
  flex: none;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-bottom: 1px solid rgba(255, 255, 255, 0.08);
  color: #f7f7f7;
  font-size: 12px;
}

.qps-preview header strong {
  overflow: hidden;
  max-width: 60vw;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.qps-preview header span {
  flex: 1;
  color: rgba(255, 255, 255, 0.35);
  font-size: 10.5px;
}

.qps-preview header button {
  display: grid;
  flex: none;
  place-items: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: rgba(255, 255, 255, 0.6);
  font: inherit;
  cursor: pointer;
}

.qps-preview header button:hover {
  background: rgba(255, 255, 255, 0.1);
  color: #fff;
}

.qps-preview img,
.qps-preview video {
  display: block;
  max-width: 100%;
  max-height: calc(88vh - 46px);
  object-fit: contain;
}

/* ---------- 窄屏 ---------- */

@container canvas-prompt (max-width: 560px) {
  .cnp-tool span {
    display: none;
  }

  .cnp-tool {
    width: 24px;
    padding: 0;
    justify-content: center;
  }

  .cnp-lib .cnp-foot,
  .cnp-lib.is-video .cnp-foot {
    flex-wrap: wrap;
    height: auto;
    min-height: 50px;
  }

  .cnp-foot .cnp-model {
    flex-shrink: 1;
    min-width: 0;
  }
}

@media (max-width: 760px) {
  .cnp-lib.is-expanded {
    width: calc(100vw - 24px);
    height: calc(100dvh - 24px);
    max-width: none;
    max-height: none;
  }
}
</style>
