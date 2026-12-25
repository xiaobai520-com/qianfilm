<script setup lang="ts">
/**
 * 镜头视频工作台，对应原项目 shot-workspace-ui.js:11 的 shotWorkspace()。
 *
 * 这是全项目最复杂的页面，结构必须逐个节点对上，因为验收是按下标对齐 DOM 的：
 *
 *   section.sv-workspace[data-pane]
 *     > header.sv-toolbar      (div > h2 + .sv-counts) | (div.sv-tools)
 *     > div.sv-notes           (p.sv-model-note + [timingNote] + [generationNotice])
 *     > nav.sv-mobile-tabs     (三个按钮，窄屏才显示)
 *     > div.sv-columns         (aside.sv-assets + section.sv-editor + aside.sv-preview)
 *     > section.sv-timeline    (.sv-track-header + .sv-clips + input.sv-scrub)
 *
 * 两个开关必须分清，混用会直接导致整页纵向错位：
 *   features.video = isCloud()                                —— 云端版才有生成入口，决定「显不显示」
 *   features.ready = mode==='live' && config.videoReady       —— 视频服务真能出片，决定「点不点得动」
 *
 * 全部动作已接真实 API：
 *   - 写操作（镜头增删改/分段/上传/截帧/配音入口）在本组件内直接调用 api/workspace；
 *   - 生成类任务统一 emit('job', kind, input, msg) 交给父级（ProjectView.runJob）
 *     入队并轮询，完成后由父级刷新项目；本组件 emit('updated') 同步普通写回。
 */
import { computed, h, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import ShotMonitor from '@/components/ShotMonitor.vue'
import ShotAssetReplaceForm from '@/components/ShotAssetReplaceForm.vue'
import ShotPromptMedia from '@/components/ShotPromptMedia.vue'
import StagingSummary from '@/components/StagingSummary.vue'
import { fmt, timestamp } from '@/utils/format'
import { mediaFallback, mediaUrl } from '@/utils/media'
import {
  availableVideoResolutions, defaultVideoModel, defaultVideoResolution, liveMode, modelLabel, speechVoices, textReady,
  videoAllowsReference, videoCatalog, videoModels, videoPricingRequired, voiceDesignEnabled,
} from '@/config/studio'
import { useAuthStore } from '@/stores/auth'
import { toast } from '@/composables/toast'
import {
  appearanceAsset,
  appearances,
  assetMentions,
  effectiveLookId,
  fitStaging,
  inferredScene,
  resolvedAssetIds,
  retimeStagingEntry,
  segmentGroups,
  syncStagingWithReferences,
  timeline,
  videoDurationBounds,
  videoRate,
} from '@/utils/shot-core'
import { openAssetPickerDialog, openGenSettingsDialog } from '@/composables/genDialogs'
import { openNarrationDialog } from '@/composables/narrationDialog'
import { openShotPlanDialog } from '@/composables/shotPlan'
import { openDialogAsync } from '@/composables/dialog'
import {
  addShot,
  editorAction,
  fetchShotPrompts,
  fetchShotAssetUsage,
  patchEpisode,
  patchSegmentPrompts,
  patchSegments,
  patchShot,
  reorderShots,
  replaceShotAssets,
  replacePromptText,
  type PromptTextReplacement,
  undoShotAssetReplacement,
  uploadMedia,
  exportUrl,
  type PromptRef,
  type SegmentPrompt,
  type ShotPrompt,
  type ShotAssetReplacement,
} from '@/api/workspace'
import type { Asset, Episode, Project, Shot, StagingEntry } from '@/types'
import { alertDialog, confirmDialog, formDialog, promptDialog, type FormFieldSpec } from '@/composables/confirm'
import { voiceLabel } from '@/config/voices'
import { t as tr } from '@/i18n'

const props = defineProps<{
  project: Project
  episode: Episode
  /** state.editorShotId：当前选中的镜头，空则取第一镜 */
  selectedId: string
  busy: boolean
  /** features.video = isCloud() */
  cloud?: boolean
  /** features.ready = liveMode && videoReady */
  ready?: boolean
  /** features.imageReady */
  imageReady?: boolean
  /** features.pane：script | preview | assets，窄屏 tab 用 */
  pane?: string
  /** 是否处于单镜头编辑态（原 features.editing，由 state.editorEdit 决定） */
  editing?: boolean
}>()

const emit = defineEmits<{
  (e: 'select', id: string): void
  (e: 'stage', stage: number): void
  (e: 'job', kind: string, input?: Record<string, unknown>, msg?: string, done?: (ok: boolean) => void): void
  (e: 'updated', p: Project): void
  (e: 'dub'): void
  /** 原版工具条「旁白配置」走 dub-profiles，直接拉音色面板，不是滚到工作台 */
  (e: 'profiles'): void
}>()

const cloud = computed(() => props.cloud !== false)
const ready = computed(() => Boolean(props.ready))
const imageReady = computed(() => Boolean(props.imageReady))
/**
 * 配音相关入口（旁白配置 / 角色配音）是否显示。
 *
 * 【2026-11-20 用户要求】自定义音色全部去掉，只用视频模型自带的声音、不做合成。
 * 这两个按钮都是配音台的入口，留着点进去也只剩一个空面板，
 * 所以跟着 config/studio.ts::voiceDesignEnabled 一起收起。
 */
const dubbingOn = computed(() => voiceDesignEnabled.value)
/** 移动端 tab 改为组件内状态（原 state.pane） */
const paneRef = ref(props.pane || 'script')
const pane = computed(() => paneRef.value)

/** 单镜头编辑态（原 state.editorEdit） */
const editingShotId = ref('')
/**
 * 编辑表单里的时长实时预览。
 *
 * 用户改「时长」时，不只是表单里的数字变：本镜的时间区间、后面镜头的起点、
 * 分段总时长、出场安排里的段内时间都要跟着走。否则他看到的是
 * 「表单写 2 秒，卡片还是 0–7 秒，下一镜也还从 7 秒开始」——
 * 就是 2026-11-26 反馈的「数字根本没有同步」。
 */
const previewShotId = ref('')
const previewDuration = ref<number | null>(null)
/** 分段提示词里「片段内X–Y秒」解析出的时长，用于卡片时间轴实时预览。 */
const promptDurationById = ref<Record<string, number>>({})

const disabled = computed(() => Boolean(props.busy || props.project.archived))
const locked = computed(() => (disabled.value ? 'disabled' : ''))

/** 本组件内直接写回时的防抖 */
const working = ref(false)

/** 后端某集缺 shots 字段时直接 .length 会抛错，统一走这里兜底 */
const shots = computed<Shot[]>(() => props.episode.shots || [])

/**
 * 只把「正在编辑的那一镜」的 duration 换成表单里的预览值。
 *
 * 其它字段保持原对象引用，编辑/删除/拖拽这些按 id 走的功能不受影响。
 * 图片、视频、入队等仍读原始 episode，只有展示层用这份预览。
 */
const displayShots = computed<Shot[]>(() => {
  return shots.value.map((shot) => {
    const editingThis = previewDuration.value !== null && shot.id === previewShotId.value
    const promptDuration = promptDurationById.value[shot.id]
    const duration = Math.max(
      0.1,
      editingThis ? Number(previewDuration.value) || 0.1 : Number(promptDuration) || Number(shot.duration) || 0.1,
    )
    return Math.abs(duration - Number(shot.duration || 0)) < 0.0001 ? shot : { ...shot, duration }
  })
})

const selected = computed<Shot | undefined>(
  () => shots.value.find((s) => s.id === props.selectedId) || shots.value[0],
)

const groups = computed(() => segmentGroups({ ...props.episode, shots: displayShots.value }))

const currentGroup = computed(() => groups.value.find((g) => g.shots.some((s) => s.id === selected.value?.id)))

/**
 * 分镜脚本面板当前只看哪一段（空串 = 全部）。
 *
 * 原版把本集所有分段一股脑铺在列表里：点「分段 2」只是把选中镜头换到段内第一镜，
 * 列表本身纹丝不动，用户根本分不清自己正在改哪一段，滚到后面还会以为改错了段。
 * 现在点分段就收窄到那一段，面板顶部另给一排页签可以切回来。
 */
const activeSegId = ref('')

const visibleGroups = computed(() => {
  if (!activeSegId.value) return groups.value
  const hit = groups.value.filter((g) => g.id === activeSegId.value)
  // 分段被拆掉/镜头被删后过滤条件可能失效，回落成「全部」而不是给一片空白
  return hit.length ? hit : groups.value
})

/** 只看某一段并选中它的第一镜（时间轴片段、段标题都走这里） */
function openSegment(groupId: string, firstShotId?: string) {
  activeSegId.value = groupId
  if (firstShotId) emit('select', firstShotId)
}

/**
 * 时间轴「镜头片段」：点某个片段 = 收窄到它所在的分段 + 选中这一镜。
 *
 * 这里原来直接 `openSegment(seg.shot.id)`，只传了一个参数：
 * 好处是 group.id 恰好就是段内第一镜的 id（story-core.segmentGroups 里 `id: ids[0]`），
 * 所以列表确实会收窄到那一段；但 firstShotId 没传，等于没有 emit('select')——
 * 右侧视频预览、分镜脚本卡片的选中高亮全都停在原来那一镜，
 * 表现就是「点了分段 2，只有分镜脚本跳了，视频和选中样式没跟着过来」。
 * 现在按「镜头 → 所属分段」反查，两个动作一起做。
 */
function focusShotSegment(shotId: string) {
  const g = groups.value.find((it) => it.shots.some((s) => s.id === shotId))
  if (g) activeSegId.value = g.id
  emit('select', shotId)
}

/**
 * 选中镜头后把它滚进可视区。
 *
 * 点时间轴片段/分段页签时列表会重排，选中卡片如果正好在视口外，
 * 用户看到的还是老位置，就以为「跳转失败」。这里只滚最小距离（block:'nearest'），
 * 已经在视野里就不动，避免整页乱跳。
 */
const scriptListEl = ref<HTMLElement | null>(null)

watch(
  () => props.selectedId,
  async (id) => {
    if (!id) return
    await nextTick()
    const card = scriptListEl.value?.querySelector<HTMLElement>(`[data-shot-card="${CSS.escape(id)}"]`)
    card?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  },
)

/** 页签：再点一次当前分段 = 回到「全部」 */
function pickSegment(group: { id: string; shots: Shot[] }) {
  if (activeSegId.value === group.id) {
    activeSegId.value = ''
    return
  }
  openSegment(group.id, group.shots[0]?.id)
}

const frames = computed(() => timeline(displayShots.value))
const totalTime = computed(() => frames.value.at(-1)?.end || 0)

/** 每个镜头在其所属分段内的起点，出场安排用它换算段内时间 */
const offsets = computed(() => {
  const map = new Map<string, number>()
  for (const g of groups.value) {
    let at = 0
    for (const s of g.shots) {
      map.set(s.id, at)
      at += s.duration
    }
  }
  return map
})

/**
 * 这一段是否已经有视频。
 *
 * **任意**一个镜头有视频就算有 —— 分段视频是整段一条（生成时会写回段内每个镜头），
 * 但用户手动「上传视频」只挂在被选中的那一个镜头上。用 every() 判断的话，
 * 上传过的分段会被当成「还没有」，批量生成再从头跑一遍，直接把上传的片子覆盖掉。
 */
function hasSegmentVideo(g: { shots: Shot[] }): boolean {
  return g.shots.some((s) => Boolean(s.video) || Boolean(s.videoVersions?.length))
}

/** 这个镜头是否已经有分镜图（含历史版本：生成过就不再重复花钱） */
function hasShotImage(s: Shot): boolean {
  return Boolean(s.image) || Boolean(s.versions?.length) || Boolean(s.imageVersions?.length)
}

const segmentFrames = computed(() =>
  groups.value.map((g) => {
    // 时间轴/段尾用「段内第一个有视频的镜头」当代表：上传的分段视频可能只挂在某一只镜头上，
    // 用 shots[0] 会出现「这段明明有视频，卡片上却是空的」。
    const lead = g.shots.find((s) => s.video) || g.shots[0]
    return {
      id: g.id,
      shot: { ...lead, duration: g.duration },
      index: g.index,
      count: g.shots.length,
      active: g.shots.some((s) => s.id === selected.value?.id),
    }
  }),
)

/**
 * 时间轴片段的多选合并。
 *
 * 「镜头片段」实际是分段级片段；合并就是把所选相邻分段的起点去掉，
 * 让它们成为同一段。镜头、视频、字幕都按镜头保存，不会因为合并丢失；
 * 合并后 emit('updated')，字幕与高清页会按新的 videoSegments 重新分段。
 */
const clipMergeMode = ref(false)
const clipSelection = ref<string[]>([])
const mergingClips = ref(false)

const selectedClipGroups = computed(() =>
  groups.value.filter((group) => clipSelection.value.includes(group.id)),
)

const canMergeClips = computed(() => {
  const picked = selectedClipGroups.value
  if (picked.length < 2) return false
  const indexes = picked.map((group) => group.index).sort((a, b) => a - b)
  return indexes.every((value, index) => index === 0 || value === indexes[index - 1] + 1)
})

watch(
  () => groups.value.map((group) => group.id).join('|'),
  () => {
    const valid = new Set(groups.value.map((group) => group.id))
    clipSelection.value = clipSelection.value.filter((id) => valid.has(id))
    if (clipMergeMode.value && groups.value.length <= 1) clipMergeMode.value = false
  },
)

function toggleClipMergeMode() {
  if (disabled.value || mergingClips.value) return
  clipMergeMode.value = !clipMergeMode.value
  if (!clipMergeMode.value) clipSelection.value = []
}

function toggleClipSelection(groupId: string) {
  if (disabled.value || mergingClips.value) return
  const index = clipSelection.value.indexOf(groupId)
  if (index >= 0) clipSelection.value.splice(index, 1)
  else clipSelection.value.push(groupId)
}

function onClipClick(segmentId: string, shotId: string) {
  if (clipMergeMode.value) toggleClipSelection(segmentId)
  else focusShotSegment(shotId)
}

async function mergeSelectedSegments() {
  if (disabled.value || mergingClips.value) return
  const picked = selectedClipGroups.value
  if (picked.length < 2) {
    toast(tr('至少选择两个片段才能合并'), true)
    return
  }
  const indexes = picked.map((group) => group.index).sort((a, b) => a - b)
  if (!indexes.every((value, index) => index === 0 || value === indexes[index - 1] + 1)) {
    toast(tr('只能合并相邻的片段'), true)
    return
  }
  const ordered = [...picked].sort((a, b) => a.index - b.index)
  const total = ordered.reduce((sum, group) => sum + group.duration, 0)
  const bounds = segmentBounds(ordered[0]?.shots || [])
  if (total > bounds.max) {
    toast(
      tr(
        '合并后分段为 {0} 秒，超过该模型的上限 {1} 秒；请先缩短镜头或删掉段内部分镜头。',
        Math.round(total * 10) / 10,
        bounds.max,
      ),
      true,
    )
    return
  }
  const keep = ordered[0]
  if (!(await confirmDialog(tr(
    '合并所选 {0} 个片段？共 {1} 秒。镜头、视频和字幕都会保留，字幕与高清会按合并后的分段同步。',
    ordered.length,
    Math.round(total * 10) / 10,
  )))) return
  const remove = new Set(ordered.slice(1).map((group) => group.id))
  const startIds = groups.value.filter((group) => !remove.has(group.id)).map((group) => group.id)
  mergingClips.value = true
  try {
    const updated = await mutate(
      (project) => patchSegments(project.id, props.episode.id, project.revision, { startIds }),
      tr('已合并所选片段，字幕与高清已同步'),
    )
    if (!updated) return
    clipMergeMode.value = false
    clipSelection.value = []
    activeSegId.value = keep.id
    const updatedEpisode = updated.episodes.find((episode) => episode.id === props.episode.id)
    const merged = updatedEpisode ? segmentGroups(updatedEpisode).find((group) => group.id === keep.id) : undefined
    if (merged?.shots[0]) emit('select', merged.shots[0].id)
  } finally {
    mergingClips.value = false
  }
}

/** 资产栏只放角色/场景/道具，音色不参与镜头 */
const shotAssets = computed<Asset[]>(() => {
  const ids = props.episode.assetIds || []
  return (props.project.assets || []).filter((a) => !a.archived && ids.includes(a.id) && a.kind !== 'voice')
})

const generationLocked = computed(
  () => disabled.value || (props.project.creationMode !== 'canvas' && !props.episode.assetsConfirmed),
)

/**
 * 工具条上的「模型 / 清晰度」是**工作台级默认值**，不是某一个分段的私有设置。
 *
 * 旧实现只做了一件事：把选中的值写进 *当前分段首镜* 的 `generation`，展示时又回落到
 * 服务端 `/config` 的默认模型。于是「设好模型 → 点别的分段」立刻变回默认 ——
 * 那一段的首镜根本还没有 `generation.model`，回落值就是服务端默认。
 *
 * 现在三件事一起做：
 *   1. 选择同时记进 localStorage，切分段 / 刷新页面都保持（`workbench*`）；
 *   2. 展示的回落值用记忆值，而不是服务端默认（`defaultModel` / `defaultResolution`）；
 *   3. 真正生成视频前，把缺的 model/resolution 补写进该段首镜 ——
 *      后端 workerSegmentTarget 只认段首镜的 generation，不补就会出现
 *      「界面显示 cdance2.5、实际按默认模型出片」这种静默不一致。
 */
const auth = useAuthStore()
const defaultsKey = computed(() => auth.user ? `qianfilm.videoDefaults.${auth.user.id}` : '')
const rateWorkspace = computed(() => props.project.creationMode || 'whole')

function readWorkbenchDefaults(): { model?: string; resolution?: string } {
  try {
    const raw = defaultsKey.value && localStorage.getItem(defaultsKey.value)
    const parsed = raw ? (JSON.parse(raw) as { model?: string; resolution?: string }) : {}
    return parsed && typeof parsed === 'object' ? parsed : {}
  } catch {
    return {}
  }
}

const workbenchInitial = readWorkbenchDefaults()
/** 只在候选列表里（或列表还没拉回来）时才采用，避免留着别处环境的模型名把下拉撑成空白 */
const workbenchModel = ref(typeof workbenchInitial.model === 'string' ? workbenchInitial.model : '')
const workbenchResolution = ref(typeof workbenchInitial.resolution === 'string' ? workbenchInitial.resolution : '')

function persistWorkbenchDefaults() {
  if (!defaultsKey.value) return
  try {
    localStorage.setItem(
      defaultsKey.value,
      JSON.stringify({ model: workbenchModel.value, resolution: workbenchResolution.value }),
    )
  } catch {
    /* 隐私模式下 localStorage 可能不可写，记忆失效但不影响本次会话 */
  }
}

const selectableModels = computed(() =>
  videoModels.value.filter((model) => availableVideoResolutions(model, rateWorkspace.value).length),
)

const defaultModel = computed(() => {
  const configured = String(props.episode.generation?.model || props.project.videoModel || '')
  if (configured && (selectableModels.value.includes(configured) || !videoModels.value.length)) return configured
  const remembered = workbenchModel.value
  if (selectableModels.value.includes(remembered)) return remembered
  return defaultVideoModel(rateWorkspace.value)
})

const currentModel = computed(
  () => (currentGroup.value?.shots[0]?.generation?.model as string) || defaultModel.value || '',
)

const resolutionOptions = computed(() => availableVideoResolutions(currentModel.value, rateWorkspace.value))

/**
 * 已保存在镜头上的清晰度会原样显示。未指定时使用工作台偏好或服务端默认档位。
 */
function resolutionFor(model: string, stored?: string): string {
  if (stored?.trim()) return stored.trim().toLowerCase()
  const options = availableVideoResolutions(model, rateWorkspace.value)
  if (model === workbenchModel.value && options.includes(workbenchResolution.value)) return workbenchResolution.value
  const configured = defaultVideoResolution(model, rateWorkspace.value)
  return options.includes(configured) ? configured : options[0] || ''
}

const currentResolution = computed(() =>
  resolutionFor(currentModel.value, currentGroup.value?.shots[0]?.generation?.resolution as string),
)

/** 当前模型 + 当前清晰度对应的计价行；没有配置时为 null（不显示积分） */
const currentRate = computed(() =>
  videoRate(videoCatalog.value, currentModel.value, currentResolution.value, rateWorkspace.value),
)

/** 清晰度下拉里的「· N 积分/秒」后缀 */
function resolutionRate(resolution: string): string {
  const rate = videoRate(videoCatalog.value, currentModel.value, resolution, rateWorkspace.value)
  if (!rate) return ''
  if (rate.creditsPerSecond) return ` · ${rate.creditsPerSecond} ${tr('积分/秒')}`
  return ` · ${tr('{0} 积分/次', rate.creditsPerCall || 0)}`
}

/**
 * 原版 .sv-model-note 里追加的那句：当前分段预计 N 积分。
 * 每次积分 + 向上取整的段时长 × 每秒积分。
 */
const segmentEstimate = computed(() => {
  const rate = currentRate.value
  const shot = selected.value
  if (!rate || !shot) return ''
  const seconds = currentGroup.value?.duration || shot.duration
  const head = currentGroup.value?.shots[0] || shot
  const reference = head.generation?.mode === 'video-reference' && typeof head.referenceVideo === 'object'
    ? Math.floor(head.referenceVideo?.duration || 0) : 0
  const credits = (rate.creditsPerCall || 0) + Math.ceil(seconds) * (rate.creditsPerSecond || 0) +
    reference * (rate.creditsPerInputSecond || 0)
  return tr('当前分段预计 {0} 积分', credits)
})

/**
 * 生成不可用的原因。分支顺序：
 * 归档 → busy → 剧本未确认 → 资产未确认 → 模型停用 → 服务未就绪。
 * 返回空串表示「可以生成」，此时不出 .sv-generation-notice。
 *
 * 【r53】必须把「剧本未确认」和「资产未确认」分开报。
 * 以前两种都报「本集资产有修改，尚未确认。请先核对资产」，
 * 但资产其实早就识别好了 —— 用户被指去资产页，资产页的
 * 「下一步 · 镜头视频」又因为剧本未确认而灰着，于是彻底找不到入口。
 */
const generationReason = computed(() => {
  if (props.project.archived) return '项目已归档，恢复后才能生成视频。'
  if (props.busy) return '当前项目有任务排队或执行，完成后可继续生成。'
  const isStory = props.project.creationMode !== 'canvas'
  if (isStory && !props.episode.scriptConfirmed)
    return '本集剧本尚未确认。请先回到「剧本」步骤确认本集剧本，再生成分镜与视频。'
  if (isStory && !props.episode.assetsConfirmed)
    return '本集剧本已确认，但资产尚未确认。请核对资产后点「确认当前资产」。'
  if (!ready.value) return '视频服务暂不可用，请检查模型配置后刷新。'
  if (videoPricingRequired.value && !selectableModels.value.length) return tr('当前工作区暂无已计价的视频模型')
  if (videoPricingRequired.value && currentGroup.value && !resolutionOptions.value.includes(currentResolution.value)) {
    return tr('当前模型或清晰度未配置积分计价，请修改生成设置')
  }
  return ''
})

/** 分镜/视频被卡在哪一步：none=可以生成，script=剧本未确认，assets=资产未确认 */
const lockStage = computed<'none' | 'script' | 'assets'>(() => {
  if (props.project.archived) return 'none'
  if (props.project.creationMode === 'canvas') return 'none'
  if (!props.episode.scriptConfirmed) return 'script'
  if (!props.episode.assetsConfirmed) return 'assets'
  return 'none'
})

const reasonId = computed(() => `sv-generation-reason-${props.episode.id}`)

/** 原项目 videoAction：生成类按钮统一带上 aria-describedby/title，禁用条件是三合一 */
const videoDisabled = computed(() => generationLocked.value || !ready.value || (videoPricingRequired.value && !selectableModels.value.length))

/** 「视频就绪」与批量生成的判定必须一致，否则会出现「待生成 0 但批量还列了 3 项」 */
const readyCount = computed(() => groups.value.filter((g) => hasSegmentVideo(g)).length)

/** .sv-model-note 里那段「AI 按内容自动识别段内镜头」只在 shotTiming 存在时出现 */
const timingNote = computed(() => {
  const t = props.episode.shotTiming
  if (!t) return ''
  return fmt('AI 按内容自动识别段内镜头并分配时长；每个视频分段 {0}–{1} 秒。', t.minSeconds, t.maxSeconds)
})

const panes = [
  ['script', '分镜脚本'],
  ['preview', '视频预览'],
  ['assets', '本集资产'],
] as const

/** 原 chips()：镜头参考形象。角色按造型展开，多造型时名字带「· 造型名」 */
function chips(shot: Shot) {
  return resolvedAssetIds(props.project, shot)
    .map((id) => props.project.assets.find((a) => a.id === id && !a.archived && a.kind !== 'voice'))
    .filter(Boolean)
    .map((a) => {
      const asset = a as Asset
      // 造型按场次自动匹配（咖啡馆戏用相亲装，而不是默认退婚装）；
      // 与后端生成视频时 EffectiveLookID 同口径，界面和实际参考图一致。
      const lookId = effectiveLookId(props.project, shot, asset.id)
      const shown = appearanceAsset(asset, lookId)
      const looks = appearances(asset)
      const display =
        looks.length > 1
          ? `${asset.name} · ${
              looks.find((v) => v.id === (lookId || asset.activeAppearanceId || 'initial'))?.name || ''
            }`
          : asset.name
      return { id: asset.id, image: shown.image, name: display }
    })
}

/** 视频地址，兼容字符串与 MediaRef 两种形态 */
function videoUrl(s?: Shot): string {
  // previewVideo 是「原声 + 后期 TTS 配音」的混音副本，只在自定义音色启用时用。
  // 2026-11-20 起默认关闭 —— 老镜头里还挂着副本，照旧优先取会让人听到那把
  // 后期嗓子（与「只用模型自带声音」矛盾），所以回到 shot.video 原片。
  const src = voiceDesignEnabled.value ? s?.previewVideo || s?.video : s?.video
  if (!src) return ''
  return mediaUrl(typeof src === 'string' ? src : src.url)
}

const previewShot = computed(() => currentGroup.value?.shots.find((shot) => videoUrl(shot)) || selected.value)

/**
 * 取帧用的视频地址：带 `#t=` 定位到**本镜头**在素材里的起点。
 *
 * 分段合成是「一条视频多个镜头共用」，第 2、3 镜的 sourceStart 分别是
 * 上一镜的累计时长。缩略图原来一律用 `#t=0.1`，于是同一段里三个镜头
 * 显示的是同一张第 1 镜的画面 —— 用户没法确认每一格实际长什么样。
 */
function thumbUrl(s?: Shot): string {
  const base = videoUrl(s)
  if (!base) return ''
  const start = Number(s?.sourceStart) || 0
  return `${base}#t=${(start > 0.02 ? start : 0) + 0.1}`
}

function imageUrl(s?: Shot): string {
  if (!s?.image) return ''
  return mediaUrl(typeof s.image === 'string' ? s.image : s.image.url)
}

function kindGlyph(kind: string): string {
  return kind === 'character' ? '♙' : kind === 'scene' ? '▧' : '◇'
}

/** 资产栏格子：角色按造型铺开，其他资产一格一个 */
function assetTiles(kind: string) {
  return shotAssets.value
    .filter((a) => a.kind === kind)
    .flatMap((a) =>
      a.kind === 'character'
        ? appearances(a).map((look) => ({
            ...appearanceAsset(a, look.id),
            id: a.id,
            lookId: look.id,
            displayName: appearances(a).length > 1 ? `${a.name} · ${look.name}` : a.name,
          }))
        : [{ ...a, lookId: '', displayName: a.name }],
    )
    .map((tile) => ({
      ...tile,
      // 点格子原地放大，不跳页（见 assetPreviewAttrs 的注释）。
      preview: tile.image ? mediaUrl(tile.image) : '',
    }))
}

const assetKinds = [
  ['character', '角色'],
  ['scene', '场景'],
  ['prop', '道具'],
] as const

/** 卡片里描述文本的资产高亮，原 assetMentions() */
function mentions(shot: Shot) {
  return assetMentions(props.project, shot, shot.description || '')
}

/* ---------------- 镜头卡片：结构化摘要 ---------------- */

/**
 * 卡片第一行：「3s ｜ 平视 ｜ 大特写」。
 *
 * 以前把它拆成一排小胶囊（时长一个、景别一个），用户的原话是「看不懂、
 * 不知道哪里能改」。剧本里本来就是一行字，照着写最省事。
 */
function leadText(shot: Shot): string {
  const cam = String(shot.camera || '')
    .replace(/\s*\n\s*/g, ' ')
    .trim()
  return `${shot.duration}s` + (cam ? ` ｜ ${cam}` : '')
}

/** 从提示词里取「键：值」行，口径与后端 syncStagingFromPrompt 一致。 */
function promptFieldFromText(text: string, keys: string[]): string {
  for (const raw of String(text || '').split('\n')) {
    const line = raw.trim().replace(/^[-*•\s\u3000]+/u, '')
    for (const key of keys) {
      for (const sep of ['：', ':']) {
        const prefix = key + sep
        if (line.startsWith(prefix)) {
          const v = line.slice(prefix.length).trim().replace(/[。.；;，,]+$/u, '')
          if (v) return v
        }
      }
    }
  }
  return ''
}

/** 这一镜当前编辑中的分段提示词草稿（没有草稿返回 undefined）。 */
function promptDraftOf(shot: Shot): string | undefined {
  const seg = segmentOf(shot.id)
  return seg ? promptDrafts.value[seg.id] : promptDrafts.value[shot.id]
}

/**
 * 只有用户在草稿里**真的改过「片段内X–Y秒」**时才让草稿时长驱动时间轴。
 *
 * 不能只看「有没有草稿」：打开分段提示词面板会把服务端那整段文本灌进草稿，
 * 于是每一镜都算「有草稿」。旧版保存下来的提示词可能是 0–5 秒，而镜头实际
 * 4 秒；用户改一个灯光字，时间轴就会重新变成 5 秒，正是要修的病。
 * 比较草稿与原稿里解析出的时长，只有两者不同才采用。
 */
function promptDraftDurationOf(shot: Shot): number {
  const seg = segmentOf(shot.id)
  const key = seg ? seg.id : shot.id
  const draft = promptDrafts.value[key]
  if (draft === undefined) return 0
  const pick = (text: string) => {
    const sections = splitPromptStagingSections(text)
    return sections[Math.max(shotIndexOfSegment(shot), 0)]?.duration || 0
  }
  const next = pick(draft)
  return next > 0 && next !== pick(promptOrig.value[key] ?? '') ? next : 0
}

interface PromptStagingSection {
  timeOfDay: string
  lighting: string
  camera: string
  duration: number
  scene: string
  description: string
  dialogue: string
}

/** 从「子镜头N」段落里解析可以直接回显到镜头卡片的字段。 */
function promptDialogueFromSection(body: string): string {
  const lines: string[] = []
  for (const raw of String(body || '').split('\n')) {
    const line = raw.trim()
    if (!line || /^本镜台词全文/u.test(line)) continue
    const quoted = line.match(/[“"](.+?)[”"]/u)
    if (!quoted) continue
    const before = line
      .slice(0, line.indexOf(quoted[0]))
      .replace(/^\s*\d+(?:\.\d+)?\s*[–\-~]\s*\d+(?:\.\d+)?\s*秒[，,]\s*/u, '')
    let speaker = ''
    if (/旁白/u.test(before)) {
      speaker = '旁白'
    } else {
      const hadColon = /[：:]\s*$/u.test(before)
      const cleaned = before
        .replace(/（[^）]*）/gu, '')
        .replace(/画内说话.*$/u, '')
        .replace(/[：:]\s*$/u, '')
        .trim()
      if (cleaned) speaker = cleaned.split(/[·・]/u)[0].trim()
      else if (!hadColon) continue
    }
    lines.push(speaker ? `${speaker}：${quoted[1]}` : quoted[1])
  }
  if (!lines.length) {
    const full = String(body || '').match(/本镜台词全文[：:]\s*[「“](.+?)[」”]/su)
    if (full?.[1]) lines.push(full[1].trim())
  }
  return lines.join('\n')
}

function promptSectionOf(body: string): PromptStagingSection {
  let timeOfDay = promptFieldFromText(body, ['剧情时段'])
  if (!timeOfDay) {
    timeOfDay = promptFieldFromText(body, ['时间'])
    if (timeOfDay.includes('，') || timeOfDay.includes(',')) {
      timeOfDay = timeOfDay.split(/[，,]/u)[0].trim()
    }
  }
  const heading = String(body || '')
    .split('\n')
    .find((line) => /^\s*子镜头\s*\d+/u.test(line))
  const camera = heading?.match(/景别与运镜[：:]\s*([^。\n]+)/u)?.[1]?.trim() || ''
  const span = heading?.match(/片段内\s*(\d+(?:\.\d+)?)\s*[–\-~]\s*(\d+(?:\.\d+)?)\s*秒/u)
  const duration = span ? Math.max(0, Number(span[2]) - Number(span[1])) : 0
  const scene = promptFieldFromText(body, ['场景']).split(/[（(；;]/u)[0].trim()
  return {
    timeOfDay,
    lighting: promptFieldFromText(body, ['灯光', '光线']),
    camera,
    duration,
    scene,
    description: promptFieldFromText(body, ['画面']),
    dialogue: promptDialogueFromSection(body),
  }
}

/** 按「子镜头N」切分提示词草稿；与后端 splitPromptStagingSections 同口径。 */
function splitPromptStagingSections(text: string): PromptStagingSection[] {
  const sections: PromptStagingSection[] = []
  let buf: string[] = []
  let started = false
  const flush = () => {
    if (buf.length) {
      sections.push(promptSectionOf(buf.join('\n')))
      buf = []
    }
  }
  for (const line of String(text || '').split('\n')) {
    if (/^\s*子镜头\s*\d+/u.test(line)) {
      flush()
      started = true
      buf = [line]
      continue
    }
    if (started) buf.push(line)
  }
  flush()
  if (!sections.length) sections.push(promptSectionOf(text))
  return sections
}

/** 当前镜头在所属分段里的序号；单镜/找不到时返回 -1。 */
function shotIndexOfSegment(shot: Shot): number {
  const seg = segmentOf(shot.id)
  if (seg) return (seg.shotIds || []).indexOf(shot.id)
  // 提示词接口还没加载时，仍然要能从当前分段的镜头顺序算出「第几个子镜头」。
  // 否则每张卡片都会拿同一条已保存的整段提示词去解析，三张卡全显示第一镜。
  const group = groups.value.find((item) => item.shots.some((candidate) => candidate.id === shot.id))
  return group ? group.shots.findIndex((candidate) => candidate.id === shot.id) : -1
}

/** 已经保存过的分段提示词（包括 direction.promptOverride 返回的那份）。 */
function savedPromptOf(shot: Shot): string {
  const seg = segmentOf(shot.id)
  return seg?.prompt || prompts.value.shotById[shot.id]?.prompt || ''
}

/** 有草稿用草稿，否则用已保存的提示词（接口返回或 shot.direction.promptOverride）。 */
function promptTextFor(shot: Shot): string {
  const draft = promptDraftOf(shot)
  if (draft !== undefined) return draft
  const saved = savedPromptOf(shot)
  if (saved) return saved
  const override = (shot.direction as Record<string, unknown> | undefined)?.promptOverride
  return typeof override === 'string' ? override : ''
}

function promptSectionFor(shot: Shot): PromptStagingSection | null {
  const text = promptTextFor(shot)
  if (!text) return null
  const sections = splitPromptStagingSections(text)
  const index = shotIndexOfSegment(shot)
  const pick = sections[Math.max(index, 0)]
  if (!pick) return null
  return {
    ...pick,
    // 已保存的提示词可能是旧版本写下的 0–5 秒（本镜实际 4 秒），
    // 拿它覆盖 shot.duration 会把 4 秒镜头重新显示成 5 秒。
    duration: promptDraftDurationOf(shot),
    timeOfDay: pick.timeOfDay || sections[0].timeOfDay,
    lighting: pick.lighting || sections[0].lighting,
  }
}

/**
 * 时间行：剧情时段 + 灯光。
 *
 * 分段提示词草稿里改了「剧情时段：… / 灯光：…」时，镜头摘要和出场安排
 * 都要立刻跟着变 —— 不能等保存后才更新。按草稿里的「子镜头N」对应到段内
 * 第 N 个镜头，不能拿第一段的时段覆盖所有镜头。
 * 保存时后端再把同样的值写回 staging。
 */
function effectiveTimeOfDay(shot: Shot): string {
  const section = promptSectionFor(shot)
  if (section?.timeOfDay) return section.timeOfDay
  return (shot.staging?.timeOfDay || '').trim()
}

function effectiveLighting(shot: Shot): string {
  const section = promptSectionFor(shot)
  if (section?.lighting) return section.lighting
  return (shot.staging?.lighting || '').trim()
}

/**
 * 镜头卡片的显示数据：分段提示词 + 正在编辑的表单，谁有值谁覆盖。
 *
 * 用户原话「是这里面全部都要同步啊」：改分段提示词里的画面/台词/景别，
 * 卡片不能只变时间。这里把可直接解析的字段全部覆盖到一份临时 shot 上，
 * 只用于展示，不改库；保存时后端再把同样的值写回。
 */
function effectiveShot(shot: Shot): Shot {
  const section = promptSectionFor(shot)
  let next: Shot = shot
  if (section) {
    next = {
      ...next,
      ...(section.camera ? { camera: section.camera } : {}),
      ...(section.description ? { description: section.description } : {}),
      ...(section.dialogue ? { dialogue: section.dialogue } : {}),
      ...(section.duration > 0 ? { duration: section.duration } : {}),
      staging: {
        ...(next.staging || { timeOfDay: '', lighting: '', entries: [], speech: [] }),
        ...(section.timeOfDay ? { timeOfDay: section.timeOfDay } : {}),
        ...(section.lighting ? { lighting: section.lighting } : {}),
      },
    }
  }
  if (editingShotId.value === shot.id) {
    next = {
      ...next,
      duration: Number(draft.value.duration) || next.duration,
      camera: draft.value.camera,
      description: draft.value.description,
      dialogue: draft.value.dialogue,
      staging: {
        ...(next.staging || { timeOfDay: '', lighting: '', entries: [], speech: [] }),
        timeOfDay: draft.value.timeOfDay,
        lighting: draft.value.lighting,
        entries: editEntries.value,
        speech: shot.staging ? fitStaging(shot.staging, editDuration.value, shot.duration).speech : [],
      },
      direction: { ...(next.direction || {}), sound: draft.value.sound },
    }
  }
  return next
}

/** 提示词里「场景：高级餐厅包间（照参考图4）」的场景名与匹配到的资产。 */
function promptSceneOf(shot: Shot): { name: string; asset?: Asset } | null {
  const name = promptSectionFor(shot)?.scene || ''
  if (!name) return null
  const asset = props.project.assets.find(
    (item) =>
      item.kind === 'scene' &&
      !item.archived &&
      (item.name === name || name.includes(item.name) || item.name.includes(name)),
  )
  return { name, asset }
}

/**
 * 模板里同一张卡片会读十几次字段，不能每次都重新解析整段提示词。
 * 这里一次算好所有镜头的显示态；依赖（表单/提示词草稿/项目 revision）变化时自动重算。
 */
const effectiveShotsById = computed(() => {
  const map = new Map<string, Shot>()
  for (const shot of shots.value) map.set(shot.id, effectiveShot(shot))
  return map
})

const promptScenesById = computed(() => {
  const map = new Map<string, { name: string; asset?: Asset }>()
  for (const shot of shots.value) {
    const scene = promptSceneOf(shot)
    if (scene) map.set(shot.id, scene)
  }
  return map
})

function cardShot(shot: Shot): Shot {
  return effectiveShotsById.value.get(shot.id) || shot
}

function cardPromptScene(shot: Shot) {
  return promptScenesById.value.get(shot.id) || null
}

function timeText(shot: Shot): string {
  const effective = cardShot(shot)
  const parts = [effectiveTimeOfDay(effective), effectiveLighting(effective)].filter(Boolean)
  return parts.length ? parts.join('，') : tr('未设置')
}

/** 场景行：本镜引用的场景资产（带简介）。分段提示词里写了场景时以提示词为准。 */
function scenesOf(shot: Shot): Asset[] {
  const fromPrompt = promptSceneOf(shot)?.asset
  if (fromPrompt) return [fromPrompt]
  return resolvedAssetIds(props.project, shot)
    .map((id) => props.project.assets.find((a) => a.id === id && !a.archived && a.kind === 'scene'))
    .filter((a): a is Asset => Boolean(a))
}

/**
 * 没显式挂场景资产时，按描述推断出来的那一个（只用于显示，标「推断」）。
 *
 * 用户 2026-11-19 问「分段脚本里面的镜头为什么场景识别不到」：
 * 生成视频时后端 selectedReferences() 会补场景参考图，模型其实拿到了图；
 * 但 shot.assetIds 里没有它（text.go::shot-links 的提示词是「不确定时不选」，
 * 背景类资产最容易被放弃），而卡片只读 assetIds，于是显示「未挂场景资产」。
 * 这里补上推断结果，让界面和实际生成用的参考图对得上。
 */
function inferredSceneOf(shot: Shot): Asset | null {
  if (scenesOf(shot).length) return null
  const direct = inferredScene(props.project, shot)
  if (direct) return direct.asset
  // 【同段回退 · 2026-11-24】
  // 分段内第 2、3 镜常常是「接上一镜」的短镜头（「特写他的手」「他抬头看向门口」），
  // 描述里根本没有地点名，单看描述自然认不出场景 —— 用户看到的就是
  // 「镜头 1 有场景，镜头 2、3 显示未挂场景资产」。
  // 但一段本来共用一条视频、同一个地点，沿用同段其它镜头已挂/已推断出的场景
  // 才是对的；后端 selectedReferences() 生成时也会从相邻镜头补场景参考图，
  // 界面必须和实际生成用的一致。
  const g = groups.value.find((it) => it.shots.some((s) => s.id === shot.id))
  if (!g) return null
  for (const sib of g.shots) {
    if (sib.id === shot.id) continue
    const explicit = scenesOf(sib)
    if (explicit.length) return explicit[0]
  }
  for (const sib of g.shots) {
    if (sib.id === shot.id) continue
    const inf = inferredScene(props.project, sib)
    if (inf) return inf.asset
  }
  return null
}

/**
 * 卡片里高亮的资产名被点击时，原地放大它当前的图。
 *
 * 【为什么不再跳页】用户原话：「这里面的这些高亮的点击是可以直接放大的，
 * 不是跳转到其他页面」。以前点「林晚」会 emit('stage', 2) 把整页切到资产页，
 * 只想看一眼长什么样，结果正在编辑的分镜被切走了。
 *
 * 现在把图地址挂到 data-preview-image 上，交给全局 <ImageViewer> 的委托监听：
 * 原地弹出大图、可缩放、Esc 关闭，路由和当前编辑状态都不动。
 * 角色要按镜头选中的那套造型取图（appearanceSelections），否则点开的是初始形象。
 * 资产还没出图时 url 传空串 —— 委托会直接忽略这次点击，不会打开空白层。
 */
function assetPreviewAttrs(asset: Asset, shot: Shot): Record<string, string> {
  const lookId = asset.kind === 'character' ? effectiveLookId(props.project, shot, asset.id) : ''
  const shown = asset.kind === 'character' ? appearanceAsset(asset, lookId) : asset
  const img = shown?.image || asset.image || ''
  return {
    'data-preview-image': img ? mediaUrl(img) : '',
    'data-preview-title': asset.name,
  }
}

/** 复制/新增镜头时继承参考资产，造型按实际生效的那套一起继承。 */
function effectiveAppearanceSelections(shot?: Shot): Record<string, string> {
  if (!shot) return {}
  const out: Record<string, string> = {}
  for (const id of resolvedAssetIds(props.project, shot)) {
    const look = effectiveLookId(props.project, shot, id)
    if (look) out[id] = look
  }
  return out
}

/** 声音行：环境声（direction.sound，模型不一定给） */
function soundOf(shot: Shot): string {
  const v = (shot.direction as Record<string, unknown> | undefined)?.sound
  return typeof v === 'string' ? v.trim() : ''
}

/**
 * 台词拆行。
 *
 * 【2026-11-20 起不再标音色名】自定义音色整套入口已收起（只用视频模型自带的声音），
 * 名字后面再挂一个「少女音色」只会让人以为这句是那把后期嗓子合成的。
 * 返回结构仍保留 voice 字段（模板里按需判断），当前恒为空串。
 */
function dialogueLines(shot: Shot): { speaker: string; text: string; voice: string }[] {
  return String(shot.dialogue || '')
    .split('\n')
    .map((l) => l.trim())
    .filter(Boolean)
    .map((line) => {
      const m = line.match(/^([^：:]{1,16})[：:]\s*(.+)$/)
      if (!m) return { speaker: '', text: line, voice: '' }
      const name = m[1].trim()
      const voiceId = voiceDesignEnabled.value
        ? props.project.assets.find((a) => a.kind === 'character' && !a.archived && a.name === name)
            ?.speechVoice?.voiceId || ''
        : ''
      return { speaker: name, text: m[2].trim(), voice: voiceId ? voiceLabel(voiceId) : '' }
    })
}

/* ---------------- 整卡编辑：所有字段在一处改完 ---------------- */

/**
 * 一张卡片 = 一份草稿。
 *
 * 【为什么这么改】用户是小白，原话是「时间不要单独修改，可以直接编辑镜头里面
 * 一起修改，然后出场顺序也可以修改」「我是用户都不知道怎么改这个镜头里面的东西」。
 * 旧版把「时长/景别/画面/对白」放在编辑表单里，却把「剧情时段/灯光」藏在
 * 浏览态的一个小「修改」按钮后面，出场安排更是只读 —— 同一镜的信息散在三处，
 * 用户要先知道「哪个字段归哪个入口」才能改，这本身就说明设计失败了。
 *
 * 现在：卡片头上一个「编辑」，点开就是一份完整表单（时长、景别、时间、画面、
 * 环境声、台词、出场顺序），保存时一次 PATCH 提交。
 */
const draft = ref({
  duration: 0,
  entryDuration: 0,
  camera: '',
  description: '',
  dialogue: '',
  timeOfDay: '',
  lighting: '',
  sound: '',
  sourceStart: 0,
  entries: [] as StagingEntry[],
})

/**
 * 编辑中的镜头允许的计划时长上限。
 *
 * 旧版写死 30 秒，后台把 HappyWan 调到 45 秒后，用户在这里仍然只能填
 * 1–30 秒。镜头时长是计划值，上限按「该镜头实际使用的模型」取，并保留
 * 30 秒下限，避免对原先可用的其它模型更严。
 */
const editDurationMax = computed(() => {
  const shot = shots.value.find((item) => item.id === editingShotId.value)
  const model = String(shot?.generation?.model || defaultModel.value || '')
  return Math.max(30, videoDurationBounds(model).max)
})
const editDuration = computed(() =>
  Math.max(0.1, Math.min(editDurationMax.value, Number(draft.value.duration) || draft.value.entryDuration)),
)
const editEntries = computed(() => fitStaging({
  timeOfDay: '', lighting: '', speech: [], entries: draft.value.entries,
}, editDuration.value, draft.value.entryDuration).entries)

watch([editingShotId, editDuration], ([id, duration]) => {
  previewShotId.value = id
  previewDuration.value = id ? duration : null
})

function commitEntryDuration() {
  if (draft.value.entryDuration === editDuration.value) return
  draft.value.entries = editEntries.value
  draft.value.entryDuration = editDuration.value
}

function updateEntryTime(index: number, field: 'start' | 'end', event: Event) {
  commitEntryDuration()
  const entry = draft.value.entries[index]
  const input = event.target as HTMLInputElement
  if (!entry) return
  const changed = { ...entry, [field]: Number.isFinite(input.valueAsNumber) ? input.valueAsNumber : entry[field] }
  const next = retimeStagingEntry(entry, changed.start, changed.end, editDuration.value)
  draft.value.entries[index] = next
  input.value = String(next[field])
}

async function beginEdit(shotId: string) {
  if (disabled.value) return
  const shot = shots.value.find((item) => item.id === shotId)
  if (!shot) return
  if (editingShotId.value !== shotId) {
    const duration = Number(shot.duration) || 0
    draft.value = {
      duration,
      entryDuration: duration,
      camera: shot.camera || '',
      description: shot.description || '',
      dialogue: shot.dialogue || '',
      timeOfDay: shot.staging?.timeOfDay || '',
      lighting: shot.staging?.lighting || '',
      sound: soundOf(shot),
      sourceStart: Number(shot.sourceStart) || 0,
      entries: shot.staging ? fitStaging(shot.staging, duration).entries : [],
    }
    editingShotId.value = shotId
    emit('select', shotId)
  }
  await nextTick()
  if (editingShotId.value === shotId) {
    scriptListEl.value?.querySelector<HTMLInputElement>('#shot-form input[name="duration"]')?.focus()
  }
}

function cancelEdit() {
  editingShotId.value = ''
}

/** 出场安排里可选的人/物：优先本镜参考资产，一个都没有时才铺全项目 */
function entryOptions(shot: Shot) {
  const ids = new Set(resolvedAssetIds(props.project, shot))
  const pick = (a: Asset) => !a.archived && a.kind !== 'voice'
  const own = props.project.assets.filter((a) => ids.has(a.id) && pick(a))
  const list = own.length ? own : props.project.assets.filter(pick)
  return list.map((a) => ({ id: a.id, name: a.name }))
}

function moveEntry(index: number, dir: number) {
  const list = draft.value.entries
  const to = index + dir
  if (to < 0 || to >= list.length) return
  const tmp = list[index]
  list[index] = list[to]
  list[to] = tmp
}

function addEntry(shot: Shot) {
  const first = entryOptions(shot)[0]
  if (!first) return
  commitEntryDuration()
  draft.value.entries.push({
    assetId: first.id,
    start: 0,
    end: editDuration.value,
    position: '',
    action: '',
  })
}

function removeEntry(index: number) {
  draft.value.entries.splice(index, 1)
}

/**
 * 保存整张卡片。
 *
 * 一次 PATCH 带齐所有字段：后端先按新时长缩放旧时间轴，再用我们这份 entries
 * 覆盖（用户看到的条目就是他要的结果，不能被缩放后的旧值盖回去）。
 * staging 只带 timeOfDay / lighting / entries：**不带 speech**，
 * 台词时间轴由后端按最新 dialogue 重建（见 provider/staging.go::speechCuesForShot）。
 */
async function saveEdit() {
  const shot = shots.value.find((item) => item.id === editingShotId.value)
  if (!shot || locked.value) return
  const d = draft.value
  const duration = Number(d.duration)
  if (!Number.isFinite(duration) || duration <= 0) {
    toast(tr('时长要填一个大于 0 的数字'), true)
    return
  }
  if (duration > editDurationMax.value) {
    toast(fmt('镜头时长不能超过当前模型上限 {0} 秒', editDurationMax.value), true)
    return
  }
  if (!d.description.trim()) {
    toast(tr('画面描述不能为空'), true)
    return
  }
  const entries = editEntries.value
    .filter((e) => e.assetId)
    .map((e) => ({ ...e, position: String(e.position || '').trim(), action: String(e.action || '').trim() }))
  // 只提交**真正改过**的字段。
  //
  // 这不只是省带宽：后端的 noInvalidateKeys 白名单只认 staging，一旦请求里带上
  // description / duration / camera，分集就会被判成「镜头变了」而清掉成片和确认状态。
  // 用户只想把「白天」改成「夜晚」时，不该被迫重导一遍成片。
  const cur = shot.staging
  const staging: Record<string, unknown> = {}
  if (d.timeOfDay.trim() !== (cur?.timeOfDay || '').trim()) staging.timeOfDay = d.timeOfDay.trim()
  if (d.lighting.trim() !== (cur?.lighting || '').trim()) staging.lighting = d.lighting.trim()
  const entriesChanged =
    JSON.stringify(entries) !==
    JSON.stringify(
      (cur?.entries || []).map((e) => ({
        assetId: e.assetId,
        start: Number(e.start) || 0,
        end: Number(e.end) || 0,
        position: e.position || '',
        action: e.action || '',
        x: typeof e.x === 'number' ? e.x : undefined,
        y: typeof e.y === 'number' ? e.y : undefined,
        path: e.path,
      })),
    )
  if (entriesChanged) staging.entries = entries

  const body: Record<string, unknown> = {}
  if (duration !== Number(shot.duration)) body.duration = duration
  if (d.camera.trim() !== (shot.camera || '').trim()) body.camera = d.camera.trim()
  if (d.description.trim() !== (shot.description || '').trim()) body.description = d.description.trim()
  if (d.dialogue !== (shot.dialogue || '')) body.dialogue = d.dialogue
  if ((Number(d.sourceStart) || 0) !== (Number(shot.sourceStart) || 0)) {
    body.sourceStart = Number(d.sourceStart) || 0
  }
  if (Object.keys(staging).length) body.staging = staging

  const prevDirection = (shot.direction as Record<string, unknown> | undefined) || {}
  const sound = d.sound.trim()
  if (sound !== String(prevDirection.sound || '').trim()) {
    // direction 是整体覆盖，必须带上原有字段（imagePrompt/videoPrompt/avoid…）
    body.direction = { ...prevDirection, sound }
  }
  if (!Object.keys(body).length) {
    toast(tr('没有改动'))
    cancelEdit()
    return
  }
  try {
    await patchShotBody(shot.id, body, '镜头已保存')
    if (editingShotId.value === shot.id) cancelEdit()
  } catch (err) {
    fail(err)
  }
}

/** 换镜头/数据回流时收起编辑态，避免表单里留着上一镜的文本 */
watch(
  () => props.selectedId,
  (id) => {
    // 从卡片上点「编辑」时，beginEdit 会先 emit('select') 再等父级回传 id。
    // 父级刚把 selectedId 改成本镜时不能把编辑态取消掉，否则用户要再点一次。
    if (id === editingShotId.value) return
    cancelEdit()
  },
)

// ---------- 写操作统一封装 ----------

function fail(err: unknown) {
  toast(err instanceof Error ? err.message : '操作失败，请稍后重试', true)
}

async function replaceAssets() {
  if (working.value || disabled.value || !shots.value.length) return
  working.value = true
  const projectId = props.project.id
  const episodeId = props.episode.id
  try {
    const { revision, usage } = await fetchShotAssetUsage(projectId, episodeId)
    if (props.project.id !== projectId || props.episode.id !== episodeId) return
    const replacement = await openDialogAsync<ShotAssetReplacement | PromptTextReplacement>(tr('一键替换'), (finish) => h(ShotAssetReplaceForm, {
      assets: props.project.assets,
      usage,
      projectId,
      episodeId,
      episodes: props.project.episodes.map((episode) => ({ id: episode.id, title: episode.title, hasShots: episode.shots.length > 0 })),
      onSubmit: (value) => finish(value),
      onCancel: () => finish(null),
    }))
    if (!replacement || disabled.value || props.project.id !== projectId || props.episode.id !== episodeId) return
    if ('find' in replacement) {
      const result = await replacePromptText(projectId, revision, episodeId, replacement)
      if (props.project.id !== projectId) return
      emit('updated', result.project)
      toast(tr('已替换 {0} 处文字，涉及 {1} 条提示词', result.matches, result.prompts))
      return
    }
    const updated = await replaceShotAssets(projectId, episodeId, revision, replacement)
    if (props.project.id !== projectId) return
    emit('updated', updated)
    const count = updated.episodes.find((episode) => episode.id === episodeId)?.lastAssetReplacement?.affectedShots ?? 0
    toast(tr('已替换 {0} 个镜头的资产', count))
  } catch (err) {
    fail(err)
  } finally {
    working.value = false
  }
}

async function undoAssetReplacement() {
  const replacement = props.episode.lastAssetReplacement
  if (!replacement || working.value || disabled.value) return
  const { id: projectId, revision } = props.project
  const episodeId = props.episode.id
  const from = props.project.assets.find((asset) => asset.id === replacement.fromAssetId)?.name
  const to = props.project.assets.find((asset) => asset.id === replacement.toAssetId)?.name
  const message = from && to
    ? tr('将 {0} 个镜头中的「{1} → {2}」恢复到替换前。', replacement.affectedShots, from, to)
    : tr('恢复 {0} 个镜头在上次替换前的资产关联。', replacement.affectedShots)
  if (!(await confirmDialog(message, { title: tr('撤回替换'), confirmText: tr('撤回') }))) return
  if (disabled.value || working.value || props.project.id !== projectId || props.episode.id !== episodeId) return
  await mutate(() => undoShotAssetReplacement(projectId, episodeId, revision, replacement.revision), tr('已撤回本次替换'))
}

/** 普通写回：请求 → emit('updated') 让父级同步 store */
async function mutate(fn: (p: Project) => Promise<Project>, done?: string) {
  if (working.value) return undefined
  working.value = true
  try {
    const updated = await fn(props.project)
    emit('updated', updated)
    if (done) toast(done)
    return updated
  } catch (err) {
    fail(err)
    return undefined
  } finally {
    working.value = false
  }
}

/**
 * 生成类任务：交给父级 runJob（入队 + 轮询 + 刷新）。
 *
 * done(ok) 是父级在任务结束（且已重新拉取项目）后回调的，
 * 用来做「生成完把视角带到结果那里」这类后续动作 —— 父级不回调也不会影响任务本身。
 *
 * 视频任务多一步「先把模型补进镜头」：后端只读段首镜的 generation，
 * 不补的话界面显示 A、实际按服务端默认 B 出片。
 */
function job(kind: string, input: Record<string, unknown> = {}, msg = '任务已完成', done?: (ok: boolean) => void) {
  if (kind === 'video') {
    void enqueueVideo(input, msg, done)
    return
  }
  emit('job', kind, { episodeId: props.episode.id, ...input }, msg, done)
}

async function enqueueVideo(input: Record<string, unknown>, msg: string, done?: (ok: boolean) => void) {
  const targetId = String(input.segmentId || input.shotId || '')
  try {
    // 补写失败（revision 冲突等）就中止：宁可报错，也不要用错的模型静默出片
    if (targetId) await prepareVideoGeneration(targetId)
  } catch (err) {
    fail(err)
    return
  }
  emit('job', 'video', { episodeId: props.episode.id, ...input }, msg, done)
}

/**
 * 保证「界面显示的模型/清晰度」真的落到目标镜头（分段任务 = 段首镜）。
 * 已有显式值就不动它 —— 单镜在「参考图与生成设置」里单独设过的模型不能被覆盖。
 */
async function prepareVideoGeneration(targetId: string, revision = props.project.revision) {
  const shot = shots.value.find((s) => s.id === targetId)
  if (!shot) return revision
  const group = groups.value.find((it) => it.shots.some((s) => s.id === targetId))
  const lead = group?.shots[0]
  const gen: Record<string, unknown> = { ...(shot.generation || {}) }
  let dirty = false
  if (!gen.model) {
    gen.model = (lead?.generation?.model as string) || defaultModel.value
    dirty = true
  }
  const resolution = resolutionFor(String(gen.model || ''), String(gen.resolution || ''))
  if (videoPricingRequired.value && !availableVideoResolutions(String(gen.model), rateWorkspace.value).includes(resolution)) {
    throw new Error(tr('当前模型或清晰度未配置积分计价，请修改生成设置'))
  }
  if (resolution && resolution !== gen.resolution) {
    gen.resolution = resolution
    dirty = true
  }
  if (!dirty) return revision
  const updated = await patchShot(props.project.id, props.episode.id, targetId, revision, { generation: gen })
  emit('updated', updated)
  return updated.revision
}

/** AI 重新识别镜头：整集重新编排（原 AI 重新识别镜头按钮） */
async function regenShots() {
  const choice = await openShotPlanDialog({ project: props.project, episode: props.episode, kind: 'shots', videoModel: defaultModel.value })
  if (!choice) return
  if (
    props.episode.shots.length &&
    !(await confirmDialog(tr('重新编排会替换本集分镜，原镜头、视频和成片可从项目修订与成片历史查看。继续吗？')))
  ) {
    return
  }
  job('shots', choice, '镜头脚本已生成')
}

/**
 * 只重新识别某一段内的镜头。
 *
 * 这是用户明确要的粒度：整集重排会把别的段已经调好的分法、已生成的视频全打乱，
 * 改一段却付整集的代价。这里只把这一段的镜头 id 列表交给后端，
 * 由 provider.GenerateStoryboardSegment 收窄剧本与镜头范围、只重排这一段，
 * 再原位置合并回整集 —— 其余镜头一个字节都不动。
 */
async function relayoutSegment(g: { id: string; shots: Shot[]; index: number; duration: number }) {
  if (!g.shots.length) return
  const shotIds = g.shots.map((s) => s.id)
  const choice = await openShotPlanDialog({
    project: props.project,
    episode: props.episode,
    kind: 'shot-layout',
    videoModel: defaultModel.value,
    segment: { index: g.index, shotIds, seconds: g.duration },
  })
  if (!choice) return
  if (
    !(await confirmDialog(
      tr('将只重新识别这一段的分镜，原视频会保留在「重识别前的视频」，其它分段不受影响。继续吗？'),
    ))
  )
    return
  job('shot-layout', { ...choice, segmentShotIds: shotIds }, '本段镜头已重新识别')
}

/**
 * 生成镜头脚本：先弹「自动时长与分镜编排」，让用户确认模型支持的分段区间。
 * 原项目 app.js 的 generate-shots / shot-plan 都走 shot-plan-ui.js 的同一个面板，
 * v2 之前是点了直接 job('shots', {})，区间和预览都看不到。
 */
async function generateShots() {
  const choice = await openShotPlanDialog({ project: props.project, episode: props.episode, kind: 'shots', videoModel: defaultModel.value })
  if (!choice) return
  if (
    props.episode.shots.length &&
    !(await confirmDialog(tr('重新编排会替换本集分镜，原镜头、视频和成片可从项目修订与成片历史查看。继续吗？')))
  ) {
    return
  }
  job('shots', choice, '镜头脚本已生成')
}

// ---------- 镜头增删改 ----------

/**
 * 一集的模型分段时长区间（段首镜显式模型优先，回落到工作台默认）。
 *
 * 只看**段首镜**的 generation：后端 workerSegmentTarget 也只读段首镜，
 * 用段内别镜的模型会算出一个和实际出片不一致的区间上限。
 */
function segmentBounds(group: Shot[] = []) {
  const model = (group[0]?.generation?.model as string) || defaultModel.value || ''
  return videoDurationBounds(model)
}

/**
 * 「添加镜头 / 添加分段」共用的字段表单。
 *
 * 以前只弹一行「画面描述」，对话/运镜/时长全走后端默认值（空对白 + 固定镜头 + 5 秒），
 * 参考资产也是空的。于是「添加镜头 → 生成分段视频」出来的人不开口、长相与场景
 * 跟同段其它镜头完全不连戏 —— 用户看到的就是「成片里根本没有我加的内容」。
 * 现在把对白/运镜/时长一起收，并继承参照镜头的角色与造型参考。
 */
async function askShotDraft(
  title: string,
  intro: string,
  defaultDuration: number,
  leading: FormFieldSpec[] = [],
  maxDuration = 30,
): Promise<{ draft: { description: string; dialogue: string; camera: string; duration: number }; values: Record<string, string> } | null> {
  // 表单上限跟随模型能力；下限保留旧版的 30 秒，短时长模型不受影响。
  const durationMax = Math.max(30, maxDuration)
  const values = await formDialog(
    title,
    [
      ...leading,
      {
        name: 'description',
        label: tr('画面描述'),
        type: 'textarea',
        rows: 5,
        required: true,
        maxlength: 4000,
        placeholder: tr('这一镜发生什么：人物、动作、环境、光线'),
      },
      {
        name: 'dialogue',
        label: tr('镜头对白'),
        type: 'textarea',
        rows: 2,
        maxlength: 1000,
        placeholder: tr('想让人物开口就写在这里，例如：林越：这枚铜钱不简单。'),
      },
      { name: 'camera', label: tr('景别与运镜'), type: 'text', value: '固定镜头', maxlength: 100, required: true },
      {
        name: 'duration',
        label: tr('计划时长（秒）'),
        type: 'number',
        value: defaultDuration,
        min: 1,
        max: durationMax,
        step: '1',
        required: true,
      },
    ],
    { submitText: tr('添加'), intro },
  )
  if (!values) return null
  const description = (values.description || '').trim()
  if (!description) return null
  return {
    values,
    draft: {
      description,
      dialogue: (values.dialogue || '').trim(),
      camera: (values.camera || '').trim() || '固定镜头',
      duration: Math.min(durationMax, Math.max(1, Number(values.duration) || defaultDuration)),
    },
  }
}

/**
 * 提交一次「加镜头」并返回新镜头 id。
 *
 * 后端 addShot 支持 afterShotId / beforeShotId / newSegment：一次请求就把镜头放到
 * 正确位置并同步好分段结构，不必「先追加到底部、再挪位置、再改分段」三连请求
 * （那三连里任何一步 revision 冲突都会留下半截数据）。
 */
async function submitNewShot(body: Record<string, unknown>, doneMsg: string): Promise<string> {
  const before = new Set(shots.value.map((s) => s.id))
  await mutate((p) => addShot(p.id, props.episode.id, p.revision, body), doneMsg)
  await nextTick()
  return shots.value.find((s) => !before.has(s.id))?.id || ''
}

/**
 * 添加分段：在本集指定位置插入一个**独占一段**的新镜头（= 新分段）。
 *
 * 【为什么要把这个动作拆出来】旧版「添加镜头」只能追加到末尾，而一个不在
 * videoSegments 里的镜头会自成一段 —— 它实际就是「在最后加一段」。
 * 想插到中间只能先加再挪，而且新镜头和相邻段同屏时很容易被当成「前面的段变长了」，
 * 时长对不上、生成也按错区间走。现在位置可以明确选：最前面 / 第 N 段之后 / 最后面。
 */
async function addSegmentAction() {
  if (generationLocked.value) return

  const options: Array<[string, string]> = [['0', tr('最前面（第 1 段之前）')]]
  groups.value.forEach((g, i) => {
    options.push([String(i + 1), fmt('第 {0} 段之后（{1} 秒）', i + 1, g.duration)])
  })
  options.push([String(groups.value.length + 1), tr('最后面')])

  const result = await askShotDraft(
    tr('添加分段'),
    tr('先选插入位置，再填这一段的内容。新分段会沿用相邻镜头的角色与造型参考。'),
    5,
    [
      {
        name: 'position',
        label: tr('插入位置'),
        type: 'select',
        value: String(groups.value.length + 1),
        options,
        required: true,
      },
    ],
    videoDurationBounds(defaultModel.value || '').max,
  )
  if (!result) return
  const draft = result.draft
  const chosen = Number(result.values.position)

  let afterShotId = ''
  let beforeShotId = ''
  if (chosen === 0 && shots.value.length) {
    beforeShotId = shots.value[0].id
  } else if (chosen >= 1 && chosen <= groups.value.length) {
    afterShotId = groups.value[chosen - 1].shots.at(-1)?.id || ''
  }
  // 参照镜头：插到中间时取相邻那一镜，末尾则取最后一镜
  const anchor = afterShotId
    ? shots.value.find((s) => s.id === afterShotId)
    : beforeShotId
      ? shots.value.find((s) => s.id === beforeShotId)
      : shots.value.at(-1)

  const newId = await submitNewShot(
    {
      ...draft,
      referenceAssetIds: anchor ? resolvedAssetIds(props.project, anchor) : props.episode.assetIds || [],
      appearanceSelections: effectiveAppearanceSelections(anchor),
      afterShotId,
      beforeShotId,
      newSegment: true,
    },
    '已添加分段',
  )
  if (!newId) return
  await nextTick()
  const g = groups.value.find((it) => it.shots.some((s) => s.id === newId))
  if (g) openSegment(g.id, newId)
  warnIfSegmentTooLong(g)
}

/**
 * 添加镜头：追加到**指定分段**末尾（不新起一段）。
 *
 * 这是用户明确要的粒度：加的是「分段里面的镜头」，分段的划分不应该因为加一个镜头
 * 就被改掉。新镜头继承段内最后一镜的参考资产与造型 —— 同段本来就要连戏，
 * 顺带也把「同段第 2、3 镜场景识别不到」的根因一起解决（场景参考跟着继承）。
 */
async function addShotToSegment(g: { id: string; shots: Shot[]; duration: number }) {
  if (generationLocked.value) return
  const bounds = segmentBounds(g.shots)
  // 默认时长按「还能放几秒」给，避免一加就超上限；用户仍可自己改。
  const room = Math.floor(bounds.max - g.duration)
  const defaultDuration = room >= 1 ? Math.min(5, room) : 1
  const anchor = g.shots.at(-1)

  const result = await askShotDraft(
    tr('添加镜头'),
    fmt('本段当前 {0} 秒（该模型上限 {1} 秒），新镜头会追加到本段末尾并沿用上一镜的参考。', g.duration, bounds.max),
    defaultDuration,
    [],
    bounds.max,
  )
  if (!result) return
  const draft = result.draft

  const newId = await submitNewShot(
    {
      ...draft,
      referenceAssetIds: anchor ? resolvedAssetIds(props.project, anchor) : props.episode.assetIds || [],
      appearanceSelections: effectiveAppearanceSelections(anchor),
      afterShotId: anchor?.id || '',
      newSegment: false,
    },
    '已添加镜头',
  )
  if (!newId) return
  await nextTick()
  emit('select', newId)
  openSegment(g.id, newId)
  warnIfSegmentTooLong(groups.value.find((it) => it.shots.some((s) => s.id === newId)))
}

/**
 * 段总时长超过模型上限时提醒一句。
 *
 * 这是「时间混乱」的另一半：往一段里加镜头会让段时长变长，超过上限时
 * 生成会被服务商按别的时长打回或出片。这里只在加完之后提示，不擅自改用户填的时长
 * —— 时长是他定的，砍不砍、拆不拆由他决定。
 */
function warnIfSegmentTooLong(g?: { shots: Shot[]; duration: number }) {
  if (!g) return
  const bounds = segmentBounds(g.shots)
  if (g.duration > bounds.max) {
    toast(
      fmt('本段已 {0} 秒，超过该模型的生成上限 {1} 秒，请缩短镜头时长或拆分分段。', g.duration, bounds.max),
      true,
    )
  }
}

/* ---------- 段内镜头拖动排序 ---------- */

const dragShotId = ref('')
const dragOverShotId = ref('')

function segmentOfShot(shotId: string) {
  return groups.value.find((g) => g.shots.some((s) => s.id === shotId))
}

/** 只有同一段里的多个镜头才谈得上排序（单镜段拖动没有意义）。 */
function canDragShot(shot: Shot): boolean {
  if (disabled.value) return false
  const g = segmentOfShot(shot.id)
  return Boolean(g && g.shots.length > 1)
}

function onShotDragStart(shot: Shot, e: DragEvent) {
  if (!canDragShot(shot)) {
    e.preventDefault()
    return
  }
  dragShotId.value = shot.id
  if (e.dataTransfer) {
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', shot.id)
  }
}

/**
 * 只接收**同段内**的拖动。
 *
 * 跨段拖动会改变镜头所属分段；这里仅处理同一段内的镜头排序。
 * 这里静默不接收，避免用户拖一下就把两段合成一段、时长和生成区间全乱。
 */
function onShotDragOver(shot: Shot, e: DragEvent) {
  if (!dragShotId.value) return
  const from = segmentOfShot(dragShotId.value)
  const to = segmentOfShot(shot.id)
  if (!from || !to || from.id !== to.id) return
  e.preventDefault()
  dragOverShotId.value = shot.id
  if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
}

function onShotDrop(shot: Shot, e: DragEvent) {
  e.preventDefault()
  const sourceId = dragShotId.value || e.dataTransfer?.getData('text/plain') || ''
  dragShotId.value = ''
  dragOverShotId.value = ''
  if (!sourceId || sourceId === shot.id) return
  const g = segmentOfShot(sourceId)
  const targetGroup = segmentOfShot(shot.id)
  if (!g || !targetGroup || g.id !== targetGroup.id) return

  const segIds = g.shots.map((s) => s.id)
  const from = segIds.indexOf(sourceId)
  const to = segIds.indexOf(shot.id)
  if (from < 0 || to < 0) return
  segIds.splice(from, 1)
  segIds.splice(to, 0, sourceId)

  // 段内镜头在整集数组里是连续的，替换这一段再拼回去即可（必须提交全量 id：
  // 后端 reorder 要求 id 数量与全集一致，少一个就整单拒绝）。
  const all = shots.value.map((s) => s.id)
  const startAt = all.indexOf(g.shots[0].id)
  const ordered = [...all.slice(0, startAt), ...segIds, ...all.slice(startAt + g.shots.length)]
  void mutate((p) => reorderShots(p.id, props.episode.id, p.revision, ordered), '镜头顺序已保存')
}

function onShotDragEnd() {
  dragShotId.value = ''
  dragOverShotId.value = ''
}

async function deleteShot(id: string) {
  if (!(await confirmDialog(tr('确定删除该镜头吗？原视频与成片可从修订历史恢复。')))) return
  void mutate(
    (p) => editorAction(p.id, props.episode.id, p.revision, { operation: 'delete', shotId: id }),
    '镜头已删除',
  )
}

function duplicateShot(id: string) {
  void mutate(
    (p) => editorAction(p.id, props.episode.id, p.revision, { operation: 'duplicate', shotId: id }),
    '已复制镜头',
  )
}

/**
 * 卡片头上的 ↑↓：按 id 移动，不依赖「当前选中镜头」。
 *
 * 旧版只有右侧面板的「上移/下移」，且读的是 selected —— 卡片上点第 5 镜的箭头
 * 时选中的还是第 1 镜，用户会看到「动的不是我点的那一镜」。这里先选中再按 id 调序。
 *
 * 只允许在**本段内**移动：跨段移动等于改分段归属，会让后端重算分段结构，
 * 一不小心就把两段拆散（用户反馈的「时间混乱」）。要跨段就明确用「添加镜头」。
 */
function shotMoveAllowed(shotId: string, direction: number) {
  const g = segmentOfShot(shotId)
  if (!g) return false
  const index = shots.value.findIndex((s) => s.id === shotId)
  const next = index + direction
  if (index < 0 || next < 0 || next >= shots.value.length) return false
  return g.shots.some((s) => s.id === shots.value[next].id)
}

function selectAndMove(shotId: string, direction: number) {
  emit('select', shotId)
  if (!shotMoveAllowed(shotId, direction)) return
  const ids = shots.value.map((s) => s.id)
  const index = ids.indexOf(shotId)
  const next = index + direction
  ;[ids[index], ids[next]] = [ids[next], ids[index]]
  void mutate(
    (p) => reorderShots(p.id, props.episode.id, p.revision, ids),
    '镜头顺序已保存',
  )
}

function moveShot(direction: number) {
  if (!selected.value) return
  const ids = shots.value.map((s) => s.id)
  const index = ids.indexOf(selected.value.id)
  const next = index + direction
  if (index < 0 || next < 0 || next >= ids.length) return
  ;[ids[index], ids[next]] = [ids[next], ids[index]]
  void mutate(
    (p) => reorderShots(p.id, props.episode.id, p.revision, ids),
    '镜头顺序已保存',
  )
}

// ---------- 生成设置 / 参考形象 / 版本 ----------

/**
 * 工具条模型/清晰度下拉。
 *
 * 两步：先记住成工作台默认（localStorage，切分段不掉回默认），
 * 再写进当前分段首镜的 generation（分段生成只认首镜这一份）。
 * 其它分段没显式设过时，展示走 defaultModel/defaultResolution，
 * 真要生成时再由 prepareVideoGeneration 补写到该段首镜。
 */
function saveGeneration(field: 'model' | 'resolution', value: string) {
  /**
   * ⚠ 模型和清晰度必须**原子**写入，这是 2026-11-16 用户报
   * 「默认 480p，点 720p 提示模型不支持，重新选一次模型再点又能行」的根因。
   *
   * 旧实现的坑：只把用户动的那一项写进 `generation`，另一项靠回落。
   * 界面上「模型」回落到 defaultModel、「清晰度」回落到 localStorage 记忆值，
   * 但镜头 `generation.model` 可能是空的、也可能是一个旧模型。
   * 用户只点清晰度时，落库的 gen 里依然没有当前显示的模型 ⇒
   * 后端 normalizeVideoSettings / billing.CheckJobModels 按
   * `generation.model → cfg.VideoModel` 依次回落取模型，
   * 只要那两份和界面显示的不是同一个，就会拿 A 模型的白名单去校验 B 清晰度，
   * 直接报「当前模型不支持所选生成分辨率」。用户再点一次模型（把它真的写进
   * generation）就自愈了 —— 所以表现为「点了没反应，重选一下又好了」。
   *
   * 现在：一次选择同时决定 model + resolution 两个值，都写进 gen，也写进
   * localStorage 的工作台默认值，界面/落库/后端校验三处永远同源。
   */
  const storedRes = String(currentGroup.value?.shots[0]?.generation?.resolution || '')
  // 第一步：定模型（改清晰度时就是界面上正显示的那个，不能留空）
  const nextModel =
    field === 'model' ? value : currentModel.value || defaultModel.value || ''
  // 第二步：用**这个模型**的能力表收敛清晰度（换模型后旧档位可能已不合法）
  const nextResolutions = availableVideoResolutions(nextModel, rateWorkspace.value)
  let wanted = value
  if (field === 'model') wanted = nextResolutions.includes(storedRes) ? storedRes : ''
  const nextResolution = resolutionFor(nextModel, wanted)

  // 先记工作台默认值：切分段、下次进页面都保持同一组模型/清晰度
  workbenchModel.value = nextModel
  workbenchResolution.value = nextResolution
  persistWorkbenchDefaults()

  const group = currentGroup.value
  if (!group) {
    // 还没选分段：只记住默认值，等真正落到镜头上再说
    return
  }
  const first = group.shots[0]
  const gen: Record<string, unknown> = {
    ...(first.generation || {}),
    model: nextModel,
    resolution: nextResolution,
  }
  void mutate(
    (p) => patchShot(p.id, props.episode.id, first.id, p.revision, { generation: gen }),
    '模型和清晰度已保存',
  )
}

/** 写入单镜设置并同步父级；失败时抛出，给调用方的循环用来中断 */
async function patchShotBody(shotId: string, body: Record<string, unknown>, done?: string) {
  const updated = await patchShot(props.project.id, props.episode.id, shotId, props.project.revision, body)
  emit('updated', updated)
  if (done) toast(done)
}

/** 原版 pickFile(accept)：起一个临时 file input，选完即弃（取消时返回 null） */
function pickLocalFile(accept: string): Promise<File | null> {
  return new Promise((resolve) => {
    const input = document.createElement('input')
    input.type = 'file'
    input.accept = accept
    input.style.display = 'none'
    document.body.appendChild(input)
    const done = (file: File | null) => {
      input.remove()
      resolve(file)
    }
    input.addEventListener('change', () => done(input.files?.[0] || null), { once: true })
    // 用户点「取消」时不会触发 change，靠 cancel 事件结算，
    // 否则这个 Promise 永远悬着、弹窗也回不来。
    input.addEventListener('cancel', () => done(null), { once: true })
    input.click()
  })
}

/**
 * 「参考图与生成设置」：完全走原版 gen-settings 表单。
 *
 * 原版把「保存设置 / 上传参考视频 / 上传首尾帧 / 沿用上一镜尾帧」都放在同一个弹窗里，
 * 动作做完再 show() 原地重开。这里用同样的循环：拿结果 → 落库 → 重开。
 * 工作台的「选择参考形象」按钮也是同一个 action（shot-workspace-ui.js:29），所以共用。
 */
async function genSettings(input?: Shot) {
  const shotId = (input || selected.value)?.id
  if (!shotId) return
  const current = () => shots.value.find((s) => s.id === shotId)
  try {
    for (;;) {
      const shot = current()
      if (!shot) return
      const gen = (shot.generation || {}) as Record<string, unknown>
      const effectiveModel = String(gen.model || defaultModel.value || '')
      const result = await openGenSettingsDialog({
        project: props.project,
        episode: props.episode,
        shot,
        videoModels: selectableModels.value,
        defaultModel: defaultModel.value,
        // 参考视频是否开放由后台模型能力决定；已上传过的镜头仍然显示入口。
        videoReferenceReady: videoAllowsReference(effectiveModel, 'video'),
        canAI: liveMode.value && textReady.value,
        workspace: props.project.creationMode === 'canvas' ? 'canvas' : 'story',
        onAIReferences: () => job('shot-links', { shotId }, '镜头资产已识别'),
      })
      if (!result) return

      if (result.kind === 'save') {
        /**
         * 参考图变了，出场安排必须跟着变（2026-11-18 用户口径）：
         * 「我修改里面的参考图，比如林晚这种参考图，那么上面的出场安排里面的
         *   参考图也是跟着变化，提示词也是跟着我修改的变化」。
         *
         * 出场安排 staging 是 AI 生成剧本那一刻的快照，`referenceAssetIds` 改了
         * 它不会自己动 —— 于是上方卡片还挂着已经被移出本镜的角色（并顶一条
         * 「镜头已修改，以下为旧的出场安排」的警告），完整提示词里的逐秒出场
         * 也还是旧人。这里在同一次 PATCH 里把两者一起写下去：
         * 用户点一次「保存生成设置」，界面显示与最终提示词同时对齐。
         *
         * 提示词侧不用另写：`/shot-prompts` 是按当前镜头数据实时拼的，
         * 出场安排落库后重新展开「完整提示词」就是新内容。
         */
        const before = current()
        const sync = before
          ? syncStagingWithReferences(
              props.project,
              before,
              result.settings.referenceAssetIds,
              result.settings.appearanceSelections,
            )
          : null
        const body: Record<string, unknown> = { ...result.settings }
        if (sync) body.staging = sync.staging
        await patchShotBody(shotId, body, '生成设置已保存')
        // 展开着的「完整提示词」缓存按 revision 失效，会自己重取；
        // 这里额外广播一句，让用户明确知道出场安排也动了 ——
        // 否则他只会看到卡片上少了一个人，不知道是不是被自己误删了。
        if (sync && (sync.added.length || sync.removed.length)) {
          const parts: string[] = []
          if (sync.added.length) parts.push(tr('补充出场：{0}', sync.added.join('、')))
          if (sync.removed.length) parts.push(tr('移出出场：{0}', sync.removed.join('、')))
          toast(tr('出场安排已按新的参考图更新（{0}）', parts.join('；')))
        }
        return
      }

      if (result.kind === 'upload-reference-video') {
        const file = await pickLocalFile('video/mp4')
        if (!file) continue
        if (file.size > 16 * 1024 * 1024) {
          toast(tr('文件不能超过 16 MB'), true)
          continue
        }
        const media = await uploadMedia('video', file)
        // 后端 shot.referenceVideo 存的是 URL 字符串（domain.Shot.ReferenceVideo 为 any）
        await patchShotBody(shotId, { referenceVideo: media.url })
        continue
      }

      if (result.kind === 'clear-reference-video') {
        await patchShotBody(shotId, { referenceVideo: null })
        continue
      }

      if (result.kind === 'upload-frame') {
        const file = await pickLocalFile('image/png,image/jpeg,image/webp')
        if (!file) continue
        const media = await uploadMedia('image', file)
        await patchShotBody(shotId, { [result.field]: media.url })
        continue
      }

      if (result.kind === 'clear-frame') {
        await patchShotBody(shotId, { [result.field]: '' })
        continue
      }

      if (result.kind === 'pick-frame') {
        const picked = await pickAssetImage()
        if (!picked) continue
        await patchShotBody(shotId, {
          [result.field]: picked,
          generation: { ...(current()?.generation || {}), mode: 'frames' },
        })
        toast(tr('生成设置已保存'))
        continue
      }

      // 沿用上一镜头尾帧：原版 continueFromFrame 同时把模式切成 frames
      if (result.kind === 'continue-from-frame') {
        const index = shots.value.findIndex((s) => s.id === shotId)
        const prev = shots.value[index - 1]
        if (!prev?.generatedLastFrame) {
          toast(tr('上一镜头还没有生成尾帧'), true)
          continue
        }
        await patchShotBody(shotId, {
          image: prev.generatedLastFrame,
          lastFrame: '',
          generation: { ...(current()?.generation || {}), mode: 'frames' },
        })
        toast(tr('上一镜头尾帧已设为当前首帧'))
        continue
      }
    }
  } catch (err) {
    fail(err)
  }
}

/** 原版 gen-asset-pick：从本剧资产里挑一张图（不调用模型） */
function pickAssetImage(): Promise<string | null> {
  const choices = (props.project.assets || [])
    .filter((a) => !a.archived && a.kind !== 'voice')
    .flatMap((a) =>
      a.kind === 'character'
        ? appearances(a)
            .filter((l) => l.image)
            .map((l) => ({ name: `${a.name} · ${l.name}`, image: l.image }))
        : a.image
          ? [{ name: a.name, image: a.image as string }]
          : [],
    )
  return openAssetPickerDialog(choices)
}

/** 版本历史已按用户要求移除界面入口（镜头版本 / 生成版本两个按钮）。
 *  保留说明：这里不再提供切换历史版本的入口，需要时从「项目修订历史」整体回退。 */

// ---------- 上传 / 截帧 ----------

const fileInput = ref<HTMLInputElement | null>(null)
let uploadTarget: Shot | null = null

function pickVideo(shot: Shot) {
  uploadTarget = shot
  fileInput.value?.click()
}

async function onVideoPicked(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  const shot = uploadTarget
  uploadTarget = null
  if (!file || !shot) return
  if (file.size > 16 * 1024 * 1024) {
    toast(tr('文件不能超过 16 MB'), true)
    return
  }
  await mutate(async (p) => {
    const result = await uploadMedia('video', file)
    return patchShot(p.id, props.episode.id, shot.id, p.revision, { video: result.url })
  }, '视频已上传')
}

// ---------- 分段 ----------

/**
 * 删除分段 = 去掉一条分段起点，让这一段并入相邻段。
 *
 * 镜头本身不删：删第一段时把第二段起点去掉（第一镜仍必须是起点），
 * 删其它段时去掉本段起点，段内镜头自然归到上一段。视频、图片都跟着镜头保留。
 */
async function deleteSegment(targetGroup: { id: string; index: number; duration: number; shots: Shot[] }) {
  const target = targetGroup
  if (groups.value.length <= 1) {
    toast(tr('至少保留一个分段'), true)
    return
  }
  const index = groups.value.findIndex((g) => g.id === target.id)
  if (index < 0) return
  // 第一段没有上一段：去掉第二段起点，把第一段并进第二段。
  // 其它段：去掉本段起点，并进上一段。
  const removeId = index === 0 ? groups.value[1]?.id : target.id
  if (!removeId) return
  const keepId = index === 0 ? target.id : groups.value[index - 1]!.id
  const wasFocused = Boolean(activeSegId.value)
  const mergeWith = index === 0 ? groups.value[1] : groups.value[index - 1]
  // 删第一段时，合并后的段首仍是 target 的第一镜；删其它段时，段首是上一段的第一镜。
  const bounds = segmentBounds(index === 0 ? target.shots : (mergeWith?.shots || target.shots))
  if (mergeWith && target.duration + mergeWith.duration > bounds.max) {
    toast(
      fmt(
        '合并后分段为 {0} 秒，超过该模型的上限 {1} 秒；请先缩短镜头或删掉段内部分镜头。',
        Math.round((target.duration + mergeWith.duration) * 10) / 10,
        bounds.max,
      ),
      true,
    )
    return
  }
  const ok = await confirmDialog(
    fmt(
      '删除分段 {0}？这一段的 {1} 个镜头会并入{2}，镜头、图片和视频都不会删除。',
      target.index + 1,
      target.shots.length,
      index === 0 ? '下一段' : '上一段',
    ),
  )
  if (!ok) return

  // 分段起点就是该段第一镜的 id（story-core.segmentGroups 的 group.id）。
  const startIds = groups.value.filter((g) => g.id !== removeId).map((g) => g.id)
  // 防御：第一镜必须保留为起点，否则后端会拒绝这次分段修改。
  if (shots.value[0] && !startIds.includes(shots.value[0].id)) {
    startIds.unshift(shots.value[0].id)
  }

  void mutate(
    (p) => patchSegments(p.id, props.episode.id, p.revision, { startIds }),
    '分段已删除',
  )

  // 原本只看某一段：删完仍停在合并后的那一段；原本看「全部」就继续看全部。
  if (wasFocused) {
    activeSegId.value = keepId
    const merged = groups.value.find((g) => g.id === keepId)
    if (merged?.shots[0]) emit('select', merged.shots[0].id)
  }
}

function moveSegment(groupId: string, direction: number) {
  const ids = groups.value.map((g) => g.id)
  const index = ids.indexOf(groupId)
  const next = index + direction
  if (index < 0 || next < 0 || next >= ids.length) return
  ;[ids[index], ids[next]] = [ids[next], ids[index]]
  void mutate(
    (p) => patchSegments(p.id, props.episode.id, p.revision, { order: ids }),
    '分段顺序已保存',
  )
}

/** AI 自动识别段内镜头 / 时长规划：shot-layout 任务（同一个编排面板） */
async function shotLayoutAction() {
  const choice = await openShotPlanDialog({ project: props.project, episode: props.episode, kind: 'shot-layout', videoModel: defaultModel.value })
  if (!choice) return
  if (shots.value.length && !(await confirmDialog(tr('重新编排会替换本集分镜，原镜头、视频和成片可从项目修订与成片历史查看。继续吗？'))))
    return
  job('shot-layout', choice, '分段编排已完成')
}

async function generateSegment(group: { id: string; duration: number; shots: Shot[] }) {
  // 区间必须按模型取，不能写死：cdance2.5 是 4–30 秒，cdance2.0 / minimax-h3 是
  // 2/4–15 秒。写死 4–30 会出现两种相反的错误 ——
  //   1) 20 秒的段前端放行、后端 409「AI 视频时长须为 2–15 秒」；
  //   2) 用户看到的上限和自己选的模型无关，无从判断该怎么拆段。
  // 分段上限始终由所选模型能力决定。
  const model = (group.shots[0]?.generation?.model as string) || defaultModel.value || ''
  const bounds = videoDurationBounds(model)
  if (!Number.isInteger(group.duration) || group.duration < bounds.min || group.duration > bounds.max) {
    toast(fmt('当前模型的分段总时长须为 {0}–{1} 秒整数', bounds.min, bounds.max), true)
    return
  }
  if (
    !(await confirmDialog(
      `本段 ${group.shots.length} 个镜头，共 ${group.duration} 秒，使用 ${
        modelLabel('video', model) || '默认模型'
      }。生成结果保存为分段版本，原视频版本保留。开始生成吗？`,
    ))
  )
    return
  // 生成结果会写回这一段里的**每**个镜头，但「当前选中镜头」不会自己跟过去。
  // 用户点的是段标题上的按钮（不是某个镜头卡片），右侧视频预览还停在上一个镜头，
  // 而那个镜头往往根本没有视频 → 看起来就是「任务成功了但视频没有」。
  // 所以任务成功、父级刷新完项目之后，直接把视角带到这一段（收窄列表 + 选中第一镜）。
  job('video', { shotId: group.id, segmentId: group.id }, '分段视频已生成', (ok) => {
    if (!ok) return
    openSegment(group.id, group.shots[0]?.id)
  })
}

// ---------- 连续性 / 提示词 ----------

/**
 * 「分段提示词」按钮：打开弹窗（用户 2026-11-26 明确要求「改成弹窗」）。
 *
 * 弹窗显示每一个分段的完整提示词和引用素材，按段进入编辑：
 *  1. 打开时强制重取一次（缓存键只到 revision，光点按钮不刷新会看到旧稿）；
 *  2. 内容就是真正会发给视频模型的那段话；
 *  3. 编辑中的文本立刻覆盖分镜脚本里对应分段/镜头的显示（见 promptTextOf），
 *     保存后写进后端 direction.promptOverride，生成时原样发送。
 */
async function promptsAction() {
  if (promptDesk.value) {
    await closePromptDesk()
    return
  }
  promptDesk.value = true
  try {
    await ensurePrompts(true)
  } catch {
    /* ensurePrompts 内部已 toast */
  }
  resetPromptDrafts()
  await nextTick()
  autosizePromptTextareas()
}

/**
 * 关弹窗必须丢草稿：草稿会覆盖分镜脚本里的提示词显示，
 * 留着的话用户关了弹窗还以为改动已经生效（实际没保存）。
 * 有未保存改动时先确认，避免误点遮罩/ESC 丢掉一整段手改文本。
 */
async function closePromptDesk(force = false) {
  if (!force && promptSaving.value) return
  if (!force && promptDirty.value) {
    const ok = await confirmDialog(tr('提示词还没保存，确定关闭吗？'))
    if (!ok) return
  }
  promptDesk.value = false
  editingPromptId.value = ''
  promptDrafts.value = {}
  promptOrig.value = {}
}

/**
 * 弹窗打开时监听 Esc。全局确认框是原生 <dialog>，Esc 归它自己处理，
 * 这里判断一下，避免「确认框关掉的同时又把下层弹窗关掉」。
 */
function onPromptKeydown(e: KeyboardEvent) {
  if (e.key !== 'Escape') return
  if (document.querySelector('dialog[open]')) return
  e.preventDefault()
  void closePromptDesk()
}

/**
 * 完整提示词：**必须**来自后端拼装结果，不能在前端另拼一份。
 *
 * 之前这里是把 shot.description 拼成「镜头1（0–3秒），中景：…」给用户看，
 * 而真正发给视频模型的是一整段：子镜头时间轴、场景锚定、灯光、逐秒出场、
 * 逐句对白、参考图约束、禁止新增发型的约束……
 * 用户照着简化版核对，永远看不出「提示词里为什么把咖啡厅写成了客厅」。
 */
const prompts = ref<{
  loading: boolean
  error: string
  segmentList: SegmentPrompt[]
  shotList: ShotPrompt[]
  segById: Record<string, SegmentPrompt>
  shotById: Record<string, ShotPrompt>
  warnings: string[]
}>({ loading: false, error: '', segmentList: [], shotList: [], segById: {}, shotById: {}, warnings: [] })

/**
 * 「分段提示词」编辑弹窗的状态。
 *
 * promptDrafts 是**正在编辑的文本**：只要某个分段有草稿，分镜脚本里的
 * 「分段提示词」和镜头卡片的「完整提示词」就显示草稿（见 promptTextOf）——
 * 用户一边改、后面一边变，不用先保存才能看到。
 * promptOrig 记打开弹窗时的原文，用来判「有没有真改过」，避免空保存。
 */
const promptDesk = ref(false)
const expandedPrompts = ref<string[]>([])
function togglePromptEntry(id: string) {
  if (expandedPrompts.value.includes(id)) {
    expandedPrompts.value = expandedPrompts.value.filter((value) => value !== id)
    if (editingPromptId.value === id) editingPromptId.value = ''
    return
  }
  expandedPrompts.value = [...expandedPrompts.value, id]
}
function collapsePrompts() {
  expandedPrompts.value = []
  editingPromptId.value = ''
}
const promptDrafts = ref<Record<string, string>>({})
const promptOrig = ref<Record<string, string>>({})
const promptSaving = ref(false)
const promptBodyEl = ref<HTMLElement | null>(null)
const editingPromptId = ref('')

watch(promptDesk, (open) => {
  if (!open) collapsePrompts()
  if (open) {
    window.addEventListener('keydown', onPromptKeydown)
    void nextTick(() => autosizePromptTextareas())
  } else window.removeEventListener('keydown', onPromptKeydown)
})

/** 提示词加载完成后重新量一次高度（首次打开时 textarea 还是空的）。 */
watch(
  () => prompts.value.loading,
  (loading) => {
    if (!loading && promptDesk.value) void nextTick(() => autosizePromptTextareas())
  },
)

onBeforeUnmount(() => window.removeEventListener('keydown', onPromptKeydown))

/**
 * 按内容自动长高，避免「一段提示词只露两行、里面还要再滚一次」的拥挤感。
 * 单段最高 55vh，超过后在 textarea 内部滚动，弹窗本身不会失控。
 */
function autosizePromptTextarea(el: HTMLTextAreaElement | null) {
  if (!el) return
  el.style.height = 'auto'
  const max = Math.max(240, Math.floor(window.innerHeight * 0.55))
  el.style.height = `${Math.min(el.scrollHeight + 2, max)}px`
}

function autosizePromptTextareas() {
  const body = promptBodyEl.value
  if (!body) return
  body.querySelectorAll<HTMLTextAreaElement>('textarea.sv-pd-text').forEach((el) => autosizePromptTextarea(el))
}

function onPromptInput(id: string, ev: Event) {
  const el = ev.target as HTMLTextAreaElement
  promptDrafts.value[id] = el.value
  autosizePromptTextarea(el)
}

/**
 * 弹窗里可编辑的条目：分段优先；没进任何分段的镜头（单镜生成）跟在后面。
 * 顺序与「分镜脚本」列表一致，用户核对时不用来回找。
 */
interface PromptEntry {
  id: string
  title: string
  meta: string
  error: string
  overridden: boolean
  stale: boolean
  prompt: string
  references?: PromptRef[]
  kind: 'segment' | 'shot'
  shotIds: string[]
  segmentIndex?: number
}

const promptEntries = computed<PromptEntry[]>(() => {
  const rows: PromptEntry[] = prompts.value.segmentList.map((seg, index) => ({
    id: seg.id,
    title: seg.label || tr('分段'),
    meta: `${seg.duration}s`,
    error: seg.error || '',
    overridden: seg.overridden === true,
    stale: seg.stale === true,
    // 草稿还没灌进来时（例如面板刚打开、请求还在路上）用它兜底，
    // 否则 textarea 会闪一下空白，看起来像「这一段没有提示词」。
    prompt: seg.prompt || '',
    references: seg.reference,
    kind: 'segment' as const,
    shotIds: seg.shotIds || [],
    segmentIndex: index,
  }))
  for (const sp of prompts.value.shotList.filter((s) => s.scope === 'shot')) {
    rows.push({
      id: sp.id,
      title: fmt('镜头 {0}', sp.index),
      meta: `${sp.duration}s`,
      error: '',
      overridden: false,
      stale: false,
      prompt: sp.prompt || '',
      references: sp.reference,
      kind: 'shot',
      shotIds: [sp.id],
    })
  }
  return rows
})

const promptDirty = computed(() =>
  Object.entries(promptDrafts.value).some(([id, text]) => text !== (promptOrig.value[id] ?? '')),
)

/** 打开面板时把后端算好的提示词灌进草稿（原文也一起记下）。 */
function resetPromptDrafts() {
  const drafts: Record<string, string> = {}
  const orig: Record<string, string> = {}
  for (const seg of prompts.value.segmentList) {
    drafts[seg.id] = seg.prompt || ''
    orig[seg.id] = seg.prompt || ''
  }
  for (const sp of prompts.value.shotList.filter((s) => s.scope === 'shot')) {
    drafts[sp.id] = sp.prompt || ''
    orig[sp.id] = sp.prompt || ''
  }
  promptDrafts.value = drafts
  promptOrig.value = orig
}

/**
 * 保存改动。改了几段就只提交几段（没动的不提交，避免无谓的 revision 增长）。
 *
 * 保存后必须**清空草稿并强制重取**：草稿清了，卡片才会回到「以服务端为准」；
 * 重取之后服务端返回的就是他改的那份（promptOverride 原样返回），
 * 两边的文字仍然一模一样，不会出现「改了但保存后又变回去」的错觉。
 */
async function persistPrompts(showToast = true): Promise<boolean> {
  const changed = Object.entries(promptDrafts.value)
    .filter(([id, text]) => text !== (promptOrig.value[id] ?? ''))
    .map(([id, prompt]) => ({ id, prompt }))
  // 没有改动也要返回成功：后面的「按提示词重识别」用的就是目前屏幕上的文本，
  // 没改过说明服务端那份已经是同一份。
  if (!changed.length) return true
  promptSaving.value = true
  try {
    const updated = await patchSegmentPrompts(
      props.project.id,
      props.episode.id,
      props.project.revision,
      changed,
    )
    emit('updated', updated)
    promptKeyOf = ''
    await ensurePrompts(true)
    // resetPromptDrafts 会把草稿和原文一起换成服务端刚返回的那份；
    // 不提前清空，重取失败时用户的手改文本还在，可以直接重试。
    resetPromptDrafts()
    if (showToast) toast(tr('提示词已保存'))
    return true
  } catch (err) {
    fail(err)
    return false
  } finally {
    promptSaving.value = false
  }
}

async function savePrompts() {
  if (!(await persistPrompts(true))) return
  // 保存后关弹窗，用户能立刻在「分镜脚本」里看到对应分段同步后的文本。
  await closePromptDesk(true)
}

/**
 * 用当前屏幕上的全部分段提示词重新识别整集所有镜头。
 *
 * 用户口径：「提示词修改后，全部镜头都要重新识别，不能只识别指定区域；
 * 以提示词内容为准」。所以这里不再走「重识别本段」，而是把 promptEntries
 * 里每一段的文本按顺序拼成一份 source 提交，后端用它覆盖 episode.script
 * 作为分镜生成的唯一依据；整集镜头会被重新拆分，而不是只动当前段。
 *
 * 先保存再提交：即使后端快照先于任务落库生成，direction.promptOverride
 * 也已经是最新内容，不会出现「界面上改了、任务里还是旧提示词」。
 */
async function regenerateAllFromPrompts() {
  const source = promptEntries.value
    .map((entry) => {
      const text = String(promptDrafts.value[entry.id] ?? entry.prompt ?? '').trim()
      return text ? `【${entry.title}】\n${text}` : ''
    })
    .filter(Boolean)
    .join('\n\n')
  if (!source.trim()) {
    toast(tr('还没有可用的分段提示词'), true)
    return
  }
  const choice = await openShotPlanDialog({ project: props.project, episode: props.episode, kind: 'shots', videoModel: defaultModel.value })
  if (!choice) return
  const ok = await confirmDialog(
    tr('将以这 {0} 段提示词重新识别整集分镜。已生成的分段视频会保留在「重识别前的视频」。继续吗？').replace(
      '{0}',
      String(promptEntries.value.length),
    ),
  )
  if (!ok) return
  if (!(await persistPrompts(false))) return
  // 任务开始后弹窗里的草稿已经写进 direction，关掉避免它继续遮住进度。
  promptDesk.value = false
  job('shots', { ...choice, promptSource: source }, '已按提示词重新识别全部镜头')
}

/**
 * 只重新识别「分段提示词」里的这一段。
 *
 * 与整集重识别的区别：
 *   - 范围只传 segmentShotIds，后端 GenerateStoryboardSegment 只替换这一段；
 *   - promptSource 只带这一段当前提示词，模型以这段文本为准重排；
 *   - 其它分段的镜头、视频和成片一个都不动。
 */
async function regeneratePromptSegment(entry: PromptEntry) {
  if (entry.kind !== 'segment') return
  const seg = prompts.value.segById[entry.id]
  if (!seg?.shotIds?.length) {
    toast(tr('这一段还没有可重识别的镜头'), true)
    return
  }
  const text = String(promptDrafts.value[entry.id] ?? entry.prompt ?? '').trim()
  if (!text) {
    toast(tr('这一段提示词为空，先填写提示词再重识别'), true)
    return
  }
  const choice = await openShotPlanDialog({
    project: props.project,
    episode: props.episode,
    kind: 'shot-layout',
    videoModel: defaultModel.value,
    segment: {
      index: entry.segmentIndex ?? 0,
      shotIds: seg.shotIds,
      seconds: seg.duration || 0,
    },
  })
  if (!choice) return
  const ok = await confirmDialog(
    tr('将只重新识别「{0}」，其它分段不受影响。本段已生成的视频会保留在「重识别前的视频」。继续吗？').replace(
      '{0}',
      entry.title,
    ),
  )
  if (!ok) return
  if (!(await persistPrompts(false))) return
  promptDesk.value = false
  job(
    'shot-layout',
    {
      ...choice,
      segmentShotIds: seg.shotIds,
      promptSource: `【${entry.title}】\n${text}`,
    },
    '本段镜头已按提示词重新识别',
  )
}

/** 还原为自动：把这段的覆盖删掉，后端重新按模板拼。 */
async function resetPrompt(id: string) {
  // 弹窗里可能还有别的段没保存的手改文本。还原只影响这一段，
  // 重取后要把其它草稿原样盖回去，不能顺手把它们清掉。
  const keepDrafts = { ...promptDrafts.value }
  delete keepDrafts[id]
  promptSaving.value = true
  try {
    const updated = await patchSegmentPrompts(props.project.id, props.episode.id, props.project.revision, [
      { id, prompt: '' },
    ])
    emit('updated', updated)
    promptKeyOf = ''
    await ensurePrompts(true)
    resetPromptDrafts()
    promptDrafts.value = { ...promptDrafts.value, ...keepDrafts }
    await nextTick()
    autosizePromptTextareas()
    toast(tr('已还原为自动拼接'))
  } catch (err) {
    fail(err)
  } finally {
    promptSaving.value = false
  }
}

/** 缓存键：集 + 修订号。镜头一改 revision 就变，下一次展开自然重取。 */
const promptKey = computed(() => `${props.project.id}/${props.episode.id}@${props.project.revision || 0}`)
let promptKeyOf = ''
let promptRequest: { key: string; promise: Promise<boolean> } | undefined

function ensurePrompts(force = false): Promise<boolean> {
  const key = promptKey.value
  if (promptRequest?.key === key) return promptRequest.promise
  if (!force && promptKeyOf === key) return Promise.resolve(true)
  prompts.value = { ...prompts.value, loading: true, error: '' }
  const promise = fetchShotPrompts(props.project.id, props.episode.id)
    .then((res) => {
      if (key !== promptKey.value) return false
      const segmentList = res.segments || []
      const shotList = res.shots || []
      prompts.value = {
        loading: false,
        error: '',
        segmentList,
        shotList,
        segById: Object.fromEntries(segmentList.map((seg) => [seg.id, seg])),
        shotById: Object.fromEntries(shotList.map((shot) => [shot.id, shot])),
        warnings: res.warnings || [],
      }
      promptKeyOf = key
      return true
    })
    .catch((err: unknown) => {
      if (key !== promptKey.value) return false
      const error = err instanceof Error ? err.message : tr('完整提示词读取失败')
      prompts.value = { ...prompts.value, loading: false, error }
      toast(error, true)
      return false
    })
    .finally(() => {
      if (promptRequest?.promise !== promise) return
      promptRequest = undefined
      if (prompts.value.loading) prompts.value = { ...prompts.value, loading: false }
    })
  promptRequest = { key, promise }
  return promise
}

/**
 * 镜头保存后 revision 变了，已经加载过的分段提示词必须重取。
 *
 * 否则用户改完台词/时长，卡片下面的「分段提示词」还是旧稿 ——
 * 2026-11-26 反馈的「中国人能飞后面 111222 根本没同步」就是这条缓存。
 * 弹窗编辑中不自动重取，避免把未保存的草稿冲掉。
 */
watch(promptKey, () => {
  if ((!promptKeyOf && !promptRequest) || promptDesk.value) return
  void ensurePrompts().then((ok) => {
    if (ok && !promptDesk.value) resetPromptDrafts()
  })
})

/**
 * 「片段内 0–7 秒」也要实时同步到卡片头的时间轴。
 *
 * 只解析提示词里的时长，不在这里改库；保存时后端 syncShotFromPrompt 会
 * 把 duration 写回 shot。依赖草稿和已保存提示词，输入时时间轴立刻跟着变。
 */
watch(
  [
    () => props.project.revision,
    () => props.episode.id,
    promptDrafts,
    () => prompts.value.segmentList,
    () => shots.value,
  ],
  () => {
    const next: Record<string, number> = {}
    for (const shot of shots.value) {
      const duration = promptSectionFor(shot)?.duration || 0
      if (duration > 0) next[shot.id] = duration
    }
    promptDurationById.value = next
  },
  { deep: true, immediate: true },
)

/** 展开「完整提示词」时才请求：不展开就不打扰后端，也不拖慢列表渲染。 */
function onPromptToggle(ev: Event) {
  if ((ev.target as HTMLDetailsElement).open) void ensurePrompts()
}

/** 这一镜所属分段（分段视频：同段共用一条提示词）。 */
function segmentOf(shotId: string): SegmentPrompt | undefined {
  const sp = prompts.value.shotById[shotId]
  if (sp?.segmentId) return prompts.value.segById[sp.segmentId]
  return undefined
}

/** 这一镜单独生成时的提示词（scope=shot）。 */
function shotPromptOf(shotId: string): ShotPrompt | undefined {
  const sp = prompts.value.shotById[shotId]
  return sp?.scope === 'shot' ? sp : undefined
}

/**
 * 「分镜脚本」里分段级的提示词正文。
 *
 * 一个分段只生成一条视频、只发一份提示词，所以这里按**分段 id** 取；
 * 弹窗里正在编辑的草稿优先 —— 用户改一个字，这一段下面立刻跟着变。
 * 保存后 promptDrafts 清空，服务端会把 promptOverride 原样返回，
 * 展开看到的仍然是同一份文本，不会「保存后又变回去」。
 */
function segmentPromptText(segmentId: string): string {
  const draft = promptDrafts.value[segmentId]
  if (draft !== undefined) return draft
  return prompts.value.segById[segmentId]?.prompt || ''
}

function segmentPromptErrorOf(segmentId: string): string {
  return prompts.value.segById[segmentId]?.error || ''
}

function segmentPromptRefsOf(segmentId: string): PromptRef[] {
  return prompts.value.segById[segmentId]?.reference || []
}

/** 卡片里要展示的提示词正文：分段优先，否则单镜。
 *
 * 弹窗里有草稿时优先显示草稿 —— 用户在「分段提示词」里改一个字，
 * 下面这段（同一段的所有镜头卡片）立刻跟着变。没草稿时一律以服务端为准。 */
function promptTextOf(shotId: string): string {
  const seg = segmentOf(shotId)
  if (seg) return segmentPromptText(seg.id)
  const draft = promptDrafts.value[shotId]
  if (draft !== undefined) return draft
  return prompts.value.shotById[shotId]?.prompt || ''
}

function promptErrorOf(shotId: string): string {
  return segmentOf(shotId)?.error || ''
}

function promptRefsOf(shotId: string): PromptRef[] {
  const seg = segmentOf(shotId)
  if (seg) return seg.reference || []
  return prompts.value.shotById[shotId]?.reference || []
}

function promptScopeLabel(shotId: string): string {
  const seg = segmentOf(shotId)
  if (!seg) return tr('单镜头')
  const base = seg.label ? `${seg.label}　${seg.duration}s` : tr('分段 {0} 秒', seg.duration)
  return seg.overridden ? `${base} · ${tr('已手改')}` : base
}

/** 复制提示词到剪贴板（用户拿去别处比对/改词时最常用）。 */
async function copyText(text: string) {
  if (!text) {
    toast(tr('提示词为空'), true)
    return
  }
  try {
    await navigator.clipboard.writeText(text)
    toast(tr('提示词已复制'))
  } catch {
    toast(tr('复制失败，请手动选择文本'), true)
  }
}

async function copyPrompt(shotId: string) {
  await copyText(promptTextOf(shotId))
}

async function copySegmentPrompt(segmentId: string) {
  await copyText(segmentPromptText(segmentId))
}

/**
 * 从「分镜脚本」的分段直接进编辑：打开弹窗 → 定位到这一段 → 光标放进 textarea。
 *
 * 弹窗里列表很长时用户点完「编辑」找不到对应段，这里把该段滚到视口内并聚焦。
 * 弹窗已经开着时**不重置草稿**：用户可能刚改了另一段还没保存。
 */
async function editSegmentPrompt(segmentId: string) {
  if (!promptDesk.value) {
    promptDesk.value = true
    try {
      await ensurePrompts(true)
    } catch {
      /* ensurePrompts 内部已 toast */
    }
    resetPromptDrafts()
  } else if (!prompts.value.loading && !prompts.value.segById[segmentId]) {
    // 弹窗开着但这一段还没读到（例如刚打开时请求失败/分段刚变化），补拉一次。
    try {
      await ensurePrompts(true)
      resetPromptDrafts()
    } catch {
      /* ignore */
    }
  }
  await openPromptEditor(segmentId)
}

async function openPromptEditor(id: string) {
  if (!expandedPrompts.value.includes(id)) expandedPrompts.value = [...expandedPrompts.value, id]
  editingPromptId.value = id
  await nextTick()
  autosizePromptTextareas()
  const item = promptBodyEl.value?.querySelector<HTMLElement>(`[data-prompt-entry="${CSS.escape(id)}"]`)
  item?.scrollIntoView({ block: 'center', behavior: 'smooth' })
  item?.querySelector<HTMLTextAreaElement>('textarea')?.focus({ preventScroll: true })
}

async function helpAction() {
  await alertDialog(tr('视频生成说明：\\n\\n1. 先确认本集剧本与资产，再生成镜头脚本与分镜图。\\n2. 每个分段一次生成同一段视频，段内镜头按计划时间切镜。\\n3. 可为每个镜头上传 MP4 替代 AI 生成。\\n4. 服务商按用量计费，成片结果直接写回当前镜头。'),
  )
}

async function directorAction() {
  const s = selected.value
  if (!s) return
  const old = (s.direction || {}) as Record<string, unknown>
  const imagePrompt = await promptDialog(tr('分镜补充要求（可留空）'), String(old.imagePrompt || ''))
  if (imagePrompt === null) return
  const videoPrompt = await promptDialog(tr('视频补充要求（可留空）'), String(old.videoPrompt || ''))
  if (videoPrompt === null) return
  void mutate(
    (p) =>
      patchShot(p.id, props.episode.id, s.id, p.revision, {
        direction: { ...old, imagePrompt, videoPrompt },
      }),
    '导演设置已保存',
  )
}

async function trimAction() {
  const s = selected.value
  if (!s) return
  const input = await promptDialog(tr('片段入点,出点（秒，至少保留 0.1 秒）'), `0,${s.duration}`)
  if (!input) return
  const [from, to] = input.split(/[,，]/).map((x) => Number(x.trim()))
  if (!Number.isFinite(from) || !Number.isFinite(to) || from < 0 || to > s.duration || to - from < 0.1) {
    toast(tr('裁剪范围须在当前片段内，至少保留 0.1 秒'), true)
    return
  }
  void mutate(
    (p) =>
      editorAction(p.id, props.episode.id, p.revision, {
        operation: 'trim-shot', shotId: s.id, from, to,
      }),
    '片段编辑已保存',
  )
}

async function transitionAction() {
  const s = selected.value
  if (!s) return
  const type = await promptDialog(tr('转场效果：cut（硬切）/ fade（叠化）/ wipeleft（左擦除）'), 'fade')
  if (!type) return
  if (!['cut', 'fade', 'wipeleft'].includes(type)) {
    toast(tr('转场效果无效'), true)
    return
  }
  const duration = Number(await promptDialog(tr('转场时长（秒，0.1–2）'), '0.5'))
  if (!Number.isFinite(duration) || duration < 0.1 || duration > 2) {
    toast(tr('转场时长无效'), true)
    return
  }
  void mutate(
    (p) =>
      editorAction(p.id, props.episode.id, p.revision, {
        operation: 'transition', shotId: s.id, transition: { type, duration },
      }),
    '片段编辑已保存',
  )
}

// ---------- 出场安排（StagingSummary 转发） ----------

function onStagingTodo(what: string) {
  if (what === '查看资产') {
    emit('stage', 2)
    return
  }
  // 只剩「AI 补齐出场安排」一个入口（missing 时才出现）。
  // 「调整出场安排」按钮已按用户要求去掉：它以前只是重跑整段 shot-layout，
  // 名字叫「调整」实际会把整段分镜重排，行为与名称不符。
  job('shot-layout', {}, '出场安排已更新')
}

/**
 * 改剧情的时段 / 灯光（v43，用户原话「分镜脚本里面的镜头下面的剧情时段我也可以自定义改」）。
 *
 * **只发这两个键，绝不要带 entries / speech。**
 * 后端 PATCH 对 staging 是按「显式带了哪个键就覆盖哪个键」合并的（见
 * handler/shot.go 的 stagingKeys），漏传的键保留库里原值。这里如果顺手把整份
 * staging 传过去，就得先把 entries 从当前镜头读出来再拼 —— 一旦读的是旧快照
 * （上一轮 PATCH 还没回流）就会把刚排好的时间轴写回去，等于回滚别人的修改。
 *
 * 另一个坑：`staging` 在 noInvalidateKeys 白名单里，改它不会把分集打回
 * 「未确认」、也不会清成片 —— 用户改的是文字描述，不是镜头本身。
 */
function onStagingEdit(payload: { shotId: string; timeOfDay?: string; lighting?: string }) {
  const { shotId, ...patch } = payload
  if (!shotId || !Object.keys(patch).length) return
  void patchShotBody(shotId, { staging: patch }, '剧情时段已保存')
}

/**
 * 批量生成视频前，把工作台模型补进每个目标分段的**段首镜**。
 *
 * 批量走的是 kind='batch'，后端对每个 target 再调一次 executeVideo →
 * workerSegmentTarget，而它只读段首镜的 generation。所以不在入队前落库，
 * 界面选的是 cdance，实际按服务端 VIDEO_MODEL（可能是 minimax）出片 —— 静默不一致。
 *
 * revision 不能每轮都读 props（emit 之后 props 要到下一帧才更新，连着写必然 409），
 * 这里用 patchShot 返回的新 revision 串起来，最后一次 emit 同步父级。
 */
async function applyWorkbenchGeneration(targets: Record<string, unknown>[]) {
  let rev = props.project.revision
  let last: Project | null = null
  for (const t of targets) {
    const shotId = String(t.shotId || '')
    const shot = shots.value.find((s) => s.id === shotId)
    if (!shot) continue
    const gen: Record<string, unknown> = { ...(shot.generation || {}) }
    let dirty = false
    if (!gen.model) {
      gen.model = defaultModel.value
      dirty = true
    }
    const resolution = resolutionFor(String(gen.model || ''), String(gen.resolution || ''))
    if (videoPricingRequired.value && !availableVideoResolutions(String(gen.model), rateWorkspace.value).includes(resolution)) {
      throw new Error(tr('批次中有模型或清晰度未配置积分计价，请修改生成设置'))
    }
    if (resolution && resolution !== gen.resolution) {
      gen.resolution = resolution
      dirty = true
    }
    if (!dirty) continue
    const updated = await patchShot(props.project.id, props.episode.id, shotId, rev, { generation: gen })
    rev = updated.revision
    last = updated
  }
  if (last) emit('updated', last)
}

/**
 * 批量目标：只挑**还没有结果**的镜头/分段。
 *
 * 以前视频用的是 `g.shots.some(s => !s.video)` —— 段内只要有一个镜头缺视频就整段重跑，
 * 于是「手动上传过分段视频」（只挂在某一只镜头上）的分段会被当成没生成，
 * 批量时从头再出一遍，把用户上传的片子覆盖掉。
 * 现在统一成 hasSegmentVideo / hasShotImage 两个判定，且与工具条的「视频就绪」计数同源。
 */
async function batchAction(kind: 'shot-image' | 'video') {
  const targets: Record<string, unknown>[] = []
  let total = 0
  if (kind === 'shot-image') {
    total = shots.value.length
    for (const s of shots.value) {
      if (!hasShotImage(s)) targets.push({ kind, episodeId: props.episode.id, shotId: s.id })
    }
  } else {
    total = groups.value.length
    for (const g of groups.value) {
      // 分段的 id 就是段内首镜 id；镜头没有 id 时（老数据）会拼出空 id，
      // 后端只能回「分镜不存在」。这里提前拦下并给出可执行的提示。
      if (!g.id) {
        toast(tr('分镜编号缺失，请重新生成分镜后再试'), true)
        return
      }
      // 段内任一镜头有视频就算这一段已经有片子（分段视频是整段一条）
      if (!hasSegmentVideo(g))
        targets.push({ kind, episodeId: props.episode.id, shotId: g.id, segmentId: g.id })
    }
  }
  if (!targets.length) {
    toast(
      kind === 'shot-image'
        ? tr('所有镜头都已有分镜图，无需重复生成')
        : tr('所有分段都已有视频，无需重复生成'),
    )
    return
  }
  const skipped = total - targets.length
  // 确认框里写清「用哪个模型」和「跳过了多少」，避免再出现「我明明选了 cdance、出来却是 minimax」
  const useModel = kind === 'video' ? modelLabel('video', defaultModel.value) || '默认模型' : ''
  // 单独设过模型的分段会沿用自己那份，这里提前说明，别让人以为是「换了模型没生效」
  const custom = kind === 'video'
    ? targets.filter((t) => {
        const s = shots.value.find((x) => x.id === String(t.shotId || ''))
        const m = s?.generation?.model as string | undefined
        return Boolean(m) && m !== defaultModel.value
      }).length
    : 0
  const skipNote = skipped
    ? `已跳过 ${skipped} 个${kind === 'video' ? '已有视频的分段' : '已有分镜图的镜头'}。`
    : ''
  const ask = kind === 'video'
    ? `将使用 ${useModel}（${resolutionFor(defaultModel.value)}），按选中数量调用模型并记录用量，共 ${targets.length} 项，全部 ${targets.length} 段同时开始生成（不排队）。${skipNote}${
        custom ? `其中 ${custom} 个分段已单独设过模型，会沿用它们自己的设置。` : ''
      }开始生成吗？`
    : `将按选中数量调用模型并记录用量，共 ${targets.length} 项，全部 ${targets.length} 张同时开始生成（不排队）。${skipNote}开始生成吗？`
  if (!(await confirmDialog(ask))) return

  if (kind === 'video') {
    try {
      await applyWorkbenchGeneration(targets)
    } catch (err) {
      // 补写失败就别入队：宁可报错，也不要按错的模型静默烧钱
      fail(err)
      return
    }
  }
  // parallel：后端用协程并发跑，**有多少项就同时起多少**（2026-11-24 用户要求去掉限量）。
  // 只有 1 项目标时后端会自动退回串行，这里不用再判断。
  job('batch', { targets, parallel: true }, '批量任务已完成')
}

/** 确认当前资产 */
function confirmAssets() {
  void mutate(
    (p) => patchEpisode(p.id, props.episode.id, p.revision, { assetsConfirmed: true }),
    '本集资产已确认',
  )
}

/** 打开配音工作台（旁白配置 / 角色配音入口） */
function openDub() {
  emit('dub')
}

/**
 * 当前分段的旁白配置。
 *
 * 旁白是**分段属性**：观众听到的是整段一条旁白，生成视频时也按整段发一次。
 * 所以读的时候段首镜优先、其次段内任意一镜（用户换过镜头后配置可能留在
 * 中间某镜上），写的时候统一写段首镜 —— 与模型/清晰度同一套规则。
 */
const currentNarration = computed(() => {
  const group = currentGroup.value
  if (!group) return null
  const head = group.shots[0]?.narration
  if (head) return head
  for (const s of group.shots) {
    if (s.narration) return s.narration
  }
  return null
})

/** 按钮后缀：已有音色样音 / 只选了音色，两种状态必须让用户一眼看出来 */
const narrationBadge = computed(() => {
  const n = currentNarration.value
  if (!n) return ''
  if (n.enabled === false) return tr(' · 已关闭')
  if (n.url) return tr(' · 音色已备')
  return n.voiceId ? tr(' · 待生成') : ''
})

/** 有可用音频才显示试听条（关掉旁白时不放出来，免得以为还在用） */
const narrationPlayable = computed(() => {
  const n = currentNarration.value
  return !!(n && n.enabled !== false && n.url)
})

/** 旁白音色：选音色 → 生成/上传样音（音频作为音色参考随视频请求发给模型） */
async function narrationConfig() {
  const group = currentGroup.value
  const head = group?.shots[0]
  if (!group || !head) return
  const index = groups.value.indexOf(group) + 1
  const result = await openNarrationDialog({
    label: tr('分段 {0}', String(index)),
    current: currentNarration.value,
    voices: speechVoices.value,
    defaultVoice: props.episode.narrationVoice?.voiceId || '',
  })
  if (!result) return

  try {
    if (result.kind === 'upload') {
      // 上传走通用素材接口（audio 会过 ffprobe 时长/可播校验），拿到 /media/xxx.mp3
      // 再写进配置 —— 顺序反了的话，上传失败也会先存一个空 url 的配置。
      const up = await uploadMedia('audio', result.file)
      await patchShotBody(
        head.id,
        { narration: { ...result.narration, enabled: true, url: up.url, name: tr('旁白音色 · 上传音频') } },
        '旁白音色音频已上传',
      )
      return
    }
    await patchShotBody(head.id, { narration: result.narration }, '旁白音色已保存')
  } catch (err) {
    // 版本冲突 / 校验失败：不继续入队，否则会在「配置没存上」的情况下白跑一次合成
    fail(err)
    return
  }

  // 生成动作要等配置真的落库之后再入队：worker 合成完要往
  // shot.narration 里写 url，先入队再保存会被随后那次 PATCH 覆盖掉。
  if (result.kind !== 'generate') return
  job(
    'speech',
    {
      shotId: head.id,
      narration: true,
      // 不传 speechText：后端会用固定样音台词（NarrationSampleText）合成，
      // 用户只选音色，不写旁白稿。
      voiceId: result.narration.voiceId,
      speed: result.narration.speed ?? 1,
    },
    '旁白音色样音已生成',
  )
}

defineExpose({ currentGroup, selected })
</script>

<template>
  <section class="sv-workspace" :data-pane="pane">
    <!-- ① 工具条 -->
    <header class="sv-toolbar">
      <div>
        <h2>{{ tr(tr('镜头视频工作台')) }}</h2>
        <div class="sv-counts">
          <span>{{ tr(tr('分段')) }} <b>{{ groups.length }}</b></span>
          <span class="is-ready">{{ tr(tr('视频就绪')) }} <b>{{ readyCount }}</b></span>
          <span>{{ tr(tr('待生成')) }} <b>{{ groups.length - readyCount }}</b></span>
        </div>
      </div>
      <div class="sv-tools">
        <template v-if="cloud && dubbingOn">
          <button class="btn small" type="button" :disabled="disabled || !shots.length" @click="emit('profiles')">
            {{ tr(tr('旁白配置')) }}
          </button>
          <button class="btn small" type="button" :disabled="disabled || !shots.length" @click="emit('dub')">
            {{ tr(tr('角色配音')) }}
          </button>
        </template>

        <template v-if="selected && cloud">
          <!-- 原项目 selection：
               模型下拉的候选是 availableVideoModels(features.videoModels || [model])。
               本机没配视频模型，候选只有一个空串，modelLabel('video', '') 也返回空串，
               于是 select 里没有任何可见文本、宽度收缩到最小值 —— 这里保持同样的结果，
               不要塞「请选择视频模型」进去，那会把整个工具条推宽 8px。 -->
          <label class="sv-model-field">
            <span>{{ tr('模型') }}</span>
            <select
              :aria-label="tr('视频模型')" data-video-default="model" :disabled="disabled"
              :value="currentModel"
              @change="saveGeneration('model', ($event.target as HTMLSelectElement).value)"
            >
              <option v-if="!selectableModels.includes(currentModel)" :value="currentModel" disabled>
                {{ currentModel ? `${modelLabel('video', currentModel)} · ${tr('未开放')}` : tr('未配置模型') }}
              </option>
              <option v-for="m in selectableModels" :key="m" :value="m">
                {{ modelLabel('video', m) }}
              </option>
            </select>
          </label>
          <label class="sv-model-field">
            <span>{{ tr('清晰度') }}</span>
            <select
              :aria-label="tr('生成清晰度')" data-video-default="resolution" :disabled="disabled"
              :value="currentResolution"
              @change="saveGeneration('resolution', ($event.target as HTMLSelectElement).value)"
            >
              <option v-if="!resolutionOptions.includes(currentResolution)" :value="currentResolution" disabled>
                {{ currentResolution ? `${currentResolution.toUpperCase()} · ${tr('未开放')}` : '—' }}
              </option>
              <option v-for="v in resolutionOptions" :key="v" :value="v">
                {{ v.toUpperCase() }}{{ resolutionRate(v) }}
              </option>
            </select>
          </label>
          <button class="btn small" type="button" :disabled="disabled" @click="genSettings()">
            {{ tr('参考图与生成设置') }}
          </button>
          <!-- 旁白音色：选音色 → 生成/上传一小段样音。这段音频作为
               reference_audio 随视频请求发给模型（见 provider/videogen.go），
               模型用这个嗓子演绎分镜台词；所以放在视频工具条里、和模型/清晰度同一排。 -->
          <button
            v-if="videoAllowsReference(currentModel, 'audio')"
            class="btn small"
            type="button"
            data-action="narration"
            :disabled="disabled || !selected"
            :title="tr('配置旁白音色，生成随视频一起发给模型的音色参考音频')"
            @click="narrationConfig()"
          >
            {{ tr('旁白音色') }}{{ narrationBadge }}
          </button>
          <!-- 试听条：生成/上传完就能直接听，不用再点开弹窗找播放器。
               用户原话「生成旁白音我不能听」，就是关掉弹窗之后没入口了。 -->
          <audio
            v-if="narrationPlayable && videoAllowsReference(currentModel, 'audio')"
            class="sv-narration-audio"
            :src="mediaUrl(currentNarration?.url)"
            controls
            preload="metadata"
            :title="tr('音色样音试听：发给视频模型的就是这段音频')"
          ></audio>
        </template>

        <details class="sv-more">
          <summary class="btn small">{{ tr('下载视频 ▾') }}</summary>
          <div>
            <a v-if="selected && videoUrl(selected)" class="btn small" :href="videoUrl(selected)" download>{{ tr('下载当前镜头') }}</a>
            <a class="btn small" :href="`/qianapi/projects/${project.id}/export?format=media-zip&episode=${episode.id}`" download
              >{{ tr('下载本集素材 ZIP') }}</a
            >
            <!-- 成片下载走同源导出端点：render 写回的 video 可能是跨域 COS 直链，
                 download 属性会被浏览器忽略；也可能是 /media/xxx.mp4，Vite dev
                 没代理该前缀时请求会落回 index.html，存下来是个 .htm。
                 地址判定同时认 url / video 两种历史形态。 -->
            <a
              v-if="episode.export?.url || episode.export?.video"
              class="btn small"
              :href="exportUrl(project.id, 'video', episode.id)"
              download
              >{{ tr('下载成片') }}</a
            >
          </div>
        </details>

        <button class="btn small" type="button" data-action="prompt-desk" @click="promptsAction">
          {{ tr('分段提示词') }}
        </button>
        <details v-if="episode.previousSegmentVideos?.length" class="sv-more">
          <summary class="btn small">{{ tr('重识别前的视频') }} · {{ episode.previousSegmentVideos.length }}</summary>
          <div class="sv-video-archive">
            <a v-for="video in [...episode.previousSegmentVideos].reverse()" :key="video.url" class="btn small"
              :href="mediaUrl(video.url)" target="_blank" rel="noopener" :title="video.archivedAt">
              {{ tr('原分段 {0} · 播放视频', video.segment) }}
            </a>
          </div>
        </details>
        <button class="btn small" type="button" data-action="replace-shot-assets" aria-haspopup="dialog"
          :disabled="disabled || working || !shots.length" @click="replaceAssets">
          {{ tr('一键替换') }}
        </button>
        <button class="btn small" type="button" data-action="undo-shot-asset-replacement" aria-haspopup="dialog"
          :title="episode.lastAssetReplacement ? undefined : tr('暂无可撤回的替换')"
          :disabled="disabled || working || !episode.lastAssetReplacement" @click="undoAssetReplacement">
          {{ tr('撤回替换') }}
        </button>

        <details class="sv-more">
          <summary class="btn small">{{ tr('更多操作') }}</summary>
          <div>
            <template v-if="cloud">
              <button
                class="btn small"
                data-action="gen-batch"
                data-kind="shot-image"
                :disabled="generationLocked || !imageReady"
                @click="batchAction('shot-image')"
              >
                {{ tr('批量分镜图') }}
              </button>
              <button
                class="btn small"
                data-action="gen-batch"
                data-kind="video"
                :disabled="generationLocked || !ready"
                @click="batchAction('video')"
              >
                {{ tr('批量视频') }}
              </button>
            </template>
            <button
              class="btn small"
              type="button"
              :disabled="disabled || !episode.assetsConfirmed"
              :title="tr('按剧本重新生成整集分镜，会替换本集全部分镜')"
              @click="regenShots"
            >
              {{ tr('AI 重新识别镜头（整集）') }}
            </button>
            <button
              class="btn small"
              type="button"
              :disabled="disabled || !shots.length"
              :title="tr('按现有分镜重新排版整集分段与时长，不改剧情')"
              @click="shotLayoutAction"
            >
              {{ tr('AI 重排整集分段') }}
            </button>
          </div>
        </details>

        <a class="btn small" href="#" @click.prevent="emit('stage', 4)">{{ tr('字幕与高清 →') }}</a>
      </div>
    </header>

    <!-- ② 说明区：三段，缺一段就整页错位 -->
    <div class="sv-notes">
      <p class="sv-model-note" role="status">
        {{ tr('模型和清晰度自动保存，后续本集镜头使用最新配置。') }}<template v-if="segmentEstimate"> {{ segmentEstimate }}</template>
      </p>
      <p v-if="timingNote" class="sv-model-note">{{ timingNote }}</p>
      <div v-if="cloud && generationReason" :id="reasonId" class="sv-generation-notice" role="status">
        <span>{{ generationReason }}</span>
        <!-- 剧本未确认：只能回剧本步骤确认，这里不给「确认资产」（会点了没反应） -->
        <template v-if="!disabled && lockStage === 'script'">
          <a class="btn small" href="#" @click.prevent="emit('stage', 1)">{{ tr('去确认剧本') }}</a>
        </template>
        <!-- 资产未确认：能就地确认；剧本没确认时不给按钮，只给跳转 -->
        <template v-else-if="!disabled && lockStage === 'assets'">
          <button
            v-if="(episode.assetIds || []).length"
            class="btn small"
            data-action="workbench-confirm-assets"
            @click="confirmAssets"
          >
            {{ tr('确认当前资产') }}
          </button>
          <a class="btn small" href="#" @click.prevent="emit('stage', 2)">{{ tr('查看资产') }}</a>
        </template>
        <template v-else-if="busy">
          <a class="btn small" href="#" @click.prevent="emit('stage', 0)">{{ tr('查看任务') }}</a>
        </template>
        <template v-else-if="!project.archived">
          <button class="btn small" data-action="video-help" @click="helpAction">{{ tr('查看说明') }}</button>
        </template>
      </div>
    </div>

    <!-- ③ 窄屏 tab -->
    <nav class="sv-mobile-tabs" :aria-label="tr('工作台视图')">      <button
        v-for="[key, name] in panes"
        :key="key"
        type="button"
        data-action="shot-panel"
        :data-pane="key"
        :aria-pressed="pane === key"
        @click="paneRef = key"
      >
        {{ name }}
      </button>
    </nav>

    <!-- ④ 三栏 -->
    <div class="sv-columns">
      <aside class="sv-assets" :aria-label="tr('本集资产')">
        <div class="sv-panel-heading">
          <strong>{{ tr('本集资产') }}</strong>
          <a href="#" @click.prevent="emit('stage', 2)">{{ tr('管理') }}</a>
        </div>
        <div class="sv-asset-scroll">
          <section v-for="[kind, label] in assetKinds" :key="kind" class="sv-asset-group">
            <h3>{{ label }}<span>{{ shotAssets.filter((a) => a.kind === kind).length }}</span></h3>
            <div class="sv-asset-grid">
              <button
                v-for="tile in assetTiles(kind)"
                :key="`${tile.id}-${tile.lookId}`"
                type="button"
                class="sv-asset"
                data-action="shot-asset-preview"
                :data-id="tile.id"
                :data-look="tile.lookId"
                :title="tile.description || tile.name"
                :data-preview-image="tile.preview"
                :data-preview-title="tile.displayName || tile.name"
              >
                <div>
                  <img v-if="tile.image" :src="mediaUrl(tile.image)" :alt="tile.name" loading="lazy" />
                  <span v-else class="sv-asset-placeholder">{{ kindGlyph(kind) }}</span>
                </div>
                <span>{{ tile.displayName }}</span>
              </button>
              <p v-if="!assetTiles(kind).length" class="sv-empty">{{ tr('暂无资产') }}</p>
            </div>
          </section>
        </div>
      </aside>

      <section class="sv-editor" :aria-label="tr('分镜脚本')">
        <div class="sv-panel-heading">
          <div>
            <strong>{{ tr('分镜脚本') }}</strong>
            <span>{{ fmt('{0} 个镜头', shots.length) }}</span>
          </div>
          <button
            class="btn small"
            type="button"
            data-action="add-segment"
            :disabled="disabled || (project.creationMode !== 'canvas' && !episode.assetsConfirmed)"
            @click="addSegmentAction"
          >
            {{ tr('＋ 添加分段') }}
          </button>
        </div>

        <!-- 分段页签：点哪一段就只看哪一段，避免整集所有分段铺在一起 -->
        <nav v-if="groups.length > 1" class="sv-seg-tabs" :aria-label="tr('分段')">
          <button
            type="button"
            class="sv-seg-tab"
            :class="{ 'is-active': !activeSegId }"
            data-action="segment-tab"
            data-id=""
            @click="activeSegId = ''"
          >
            {{ tr('全部') }}<span>{{ shots.length }}</span>
          </button>
          <button
            v-for="g in groups"
            :key="g.id"
            type="button"
            class="sv-seg-tab"
            :class="{ 'is-active': g.id === activeSegId }"
            data-action="segment-tab"
            :data-id="g.id"
            @click="pickSegment(g)"
          >
            {{ fmt('分段 {0}', g.index + 1) }}<span>{{ g.shots.length }}</span>
          </button>
        </nav>

        <div ref="scriptListEl" class="sv-script-list">
          <section v-for="g in visibleGroups" :key="g.id" class="sv-segment">
            <header class="sv-segment-heading">
              <strong
                class="sv-segment-title"
                data-action="segment-focus"
                :data-id="g.id"
                :title="tr('只看这一段')"
                @click="openSegment(g.id, g.shots[0]?.id)"
                >{{ fmt('分段 {0}', g.index + 1) }}</strong
              >
              <span>{{ g.duration }}s · {{ fmt('{0} 个镜头', g.shots.length) }}</span>
              <div class="actions">
                <button
                  class="btn small"
                  type="button"
                  data-action="add-shot-to-segment"
                  :data-id="g.id"
                  :disabled="disabled || (project.creationMode !== 'canvas' && !episode.assetsConfirmed)"
                  :title="tr('往本分段末尾追加一个镜头（不改动分段划分）')"
                  @click="addShotToSegment(g)"
                >
                  {{ tr('＋ 添加镜头') }}
                </button>
                <button
                  class="btn small"
                  type="button"
                  :disabled="disabled || g.index === 0"
                  @click="moveSegment(g.id, -1)"
                >
                  {{ tr('上移分段') }}
                </button>
                <button
                  class="btn small"
                  type="button"
                  :disabled="disabled || g.index === groups.length - 1"
                  @click="moveSegment(g.id, 1)"
                >
                  {{ tr('下移分段') }}
                </button>
                <button
                  class="btn small"
                  type="button"
                  data-action="segment-relayout"
                  :data-id="g.id"
                  :disabled="disabled"
                  :title="tr('只重排这一段的分镜，其它分段不受影响')"
                  @click="relayoutSegment(g)"
                >
                  {{ tr('重识别本段') }}
                </button>
                <button
                  class="btn small danger"
                  type="button"
                  data-action="delete-segment"
                  :data-id="g.id"
                  :disabled="disabled || groups.length <= 1"
                  :title="tr('删除本段：段内镜头并入相邻段，镜头和视频不删除')"
                  @click="deleteSegment(g)"
                >
                  {{ tr('删除本段') }}
                </button>
                <button
                  v-if="cloud"
                  class="btn small"
                  type="button"
                  :disabled="videoDisabled"
                  :aria-describedby="generationReason ? reasonId : undefined"
                  :title="generationReason || undefined"
                  @click="generateSegment(g)"
                >
                  {{ tr('生成分段视频') }}
                </button>
              </div>
            </header>

            <!-- 分段提示词：一段只生成一条视频、只发一份提示词，所以在段上显示一次。
                 与上方「分段提示词」面板共用 promptDrafts：面板里改一个字，
                 这里立刻跟着变；保存后服务端返回 promptOverride，文本仍一致。 -->
            <details
              class="sv-prompt-fold sv-segment-prompt"
              data-segment-prompt
              :data-id="g.id"
              @toggle="onPromptToggle"
            >
              <summary>
                <span class="sv-prompt-title">{{ tr('分段提示词') }}</span>
                <small v-if="prompts.loading">{{ tr('读取中…') }}</small>
                <small v-else>
                  {{ tr('{0} 秒', g.duration) }}<template v-if="prompts.segById[g.id]?.overridden"> · {{ tr('已手改') }}</template>
                </small>
              </summary>
              <div v-if="segmentPromptErrorOf(g.id)" class="sv-prompt-error">
                {{ segmentPromptErrorOf(g.id) }}
              </div>
              <ShotPromptMedia
                v-else-if="segmentPromptText(g.id) || segmentPromptRefsOf(g.id).length"
                :text="segmentPromptText(g.id)" text-class="sv-prompt-body" :references="segmentPromptRefsOf(g.id)"
              />
              <div v-else class="sv-prompt-empty">
                {{ prompts.loading ? tr('正在读取提示词…') : tr('暂无提示词，确认资产并生成分镜后可用。') }}
              </div>
              <div class="sv-prompt-actions">
                <button
                  class="btn small"
                  type="button"
                  :disabled="!segmentPromptText(g.id)"
                  @click="copySegmentPrompt(g.id)"
                >
                  {{ tr('复制提示词') }}
                </button>
                <button class="btn small" type="button" @click="editSegmentPrompt(g.id)">
                  {{ tr('编辑这段提示词') }}
                </button>
                <small class="sv-prompt-note">{{ tr('与「生成视频」实际发送的提示词完全一致') }}</small>
              </div>
            </details>

            <article
              v-for="frame in frames.filter((f) => g.shots.some((s) => s.id === f.shot.id))"
              :key="frame.shot.id"
              class="sv-shot-card"
              :class="{
                'is-active': frame.shot.id === selected?.id,
                'is-draggable': canDragShot(frame.shot),
                'is-dragging': dragShotId === frame.shot.id,
                'is-drag-over': dragOverShotId === frame.shot.id,
              }"
              :data-shot-card="frame.shot.id"
              :draggable="canDragShot(frame.shot)"
              @dragstart="onShotDragStart(frame.shot, $event)"
              @dragover="onShotDragOver(frame.shot, $event)"
              @drop="onShotDrop(frame.shot, $event)"
              @dragend="onShotDragEnd"
            >
              <header>
                <button
                  type="button"
                  class="sv-shot-select"
                  data-action="select-editor-shot"
                  :data-id="frame.shot.id"
                  @click="emit('select', frame.shot.id)"
                >
                  <strong>{{ fmt('镜头 {0}', frame.index + 1) }}</strong>
                  <span>{{ timestamp(frame.start).slice(0, 8) }} – {{ timestamp(frame.end).slice(0, 8) }}</span>
                </button>
                <span class="sv-state" :class="{ 'is-ready': frame.shot.video }">{{
                  frame.shot.video ? tr('视频就绪') : tr('待生成 / 上传')
                }}</span>
                <span class="sv-shot-tools">
                  <button
                    class="sv-icon-btn"
                    type="button"
                    :data-id="frame.shot.id"
                    data-action="move-shot-up"
                    :title="tr('上移镜头（仅限本分段内）')"
                    :aria-label="tr('上移镜头')"
                    :disabled="disabled || !shotMoveAllowed(frame.shot.id, -1)"
                    @click="selectAndMove(frame.shot.id, -1)"
                  >
                    ↑
                  </button>
                  <button
                    class="sv-icon-btn"
                    type="button"
                    :data-id="frame.shot.id"
                    data-action="move-shot-down"
                    :title="tr('下移镜头（仅限本分段内）')"
                    :aria-label="tr('下移镜头')"
                    :disabled="disabled || !shotMoveAllowed(frame.shot.id, 1)"
                    @click="selectAndMove(frame.shot.id, 1)"
                  >
                    ↓
                  </button>
                  <button
                    class="btn small sv-edit"
                    type="button"
                    data-action="edit-shot"
                    :data-id="frame.shot.id"
                    :disabled="disabled"
                    :aria-expanded="editingShotId === frame.shot.id"
                    @click.stop="beginEdit(frame.shot.id)"
                  >
                    {{ tr('编辑') }}
                  </button>
                  <button
                    class="sv-icon-btn is-danger"
                    type="button"
                    data-action="delete-shot"
                    :data-id="frame.shot.id"
                    :title="tr('删除镜头')"
                    :aria-label="tr('删除镜头')"
                    :disabled="disabled"
                    @click="deleteShot(frame.shot.id)"
                  >
                    ✕
                  </button>
                </span>
              </header>

              <!-- 出场安排收进折叠：卡片默认只露「时间/场景/画面/声音」四行，
                   逐条出入场是核对用的细节，展开才看。编辑态保留这块只读摘要，
                   并用 draft.entries / draft.duration 实时覆盖 —— 用户在下面改秒数，
                   上面的出场时间同步变化。 -->
              <details class="sv-card-fold" data-shot-staging>
                <summary>
                  <span>{{ tr('出场安排') }}</span>
                  <small>{{ timeText(frame.shot) }}</small>
                </summary>
                <StagingSummary
                  :project="project"
                  :shot="cardShot(frame.shot)"
                  :offset="offsets.get(frame.shot.id) || 0"
                  :disabled="disabled"
                  @todo="onStagingTodo"
                  @edit-staging="onStagingEdit"
                />
              </details>

              <form
                v-if="frame.shot.id === editingShotId"
                id="shot-form"
                :data-id="frame.shot.id"
                class="sv-shot-form"
                @submit.prevent="saveEdit"
              >
                <!-- 一张表单改完这一镜：时长/景别/时间/画面/声音/出场顺序 -->
                <div class="sv-inline-fields">
                  <label class="is-narrow">
                    {{ tr('时长（秒）') }}
                    <input
                      v-model.number="draft.duration"
                      name="duration"
                      :aria-label="tr('时长（秒）')"
                      type="number"
                      min="0.1"
                      :max="editDurationMax"
                      step="any"
                      required
                      :disabled="Boolean(locked)"
                      @change="commitEntryDuration"
                    />
                  </label>
                  <label>
                    {{ tr('景别与运镜') }}
                    <input
                      v-model="draft.camera"
                      name="camera"
                      :aria-label="tr('景别与运镜')"
                      maxlength="100"
                      placeholder="例如：平视｜大特写"
                      required
                      :disabled="Boolean(locked)"
                    />
                  </label>
                </div>

                <div class="sv-inline-fields">
                  <label class="is-narrow">
                    {{ tr('剧情时段') }}
                    <input
                      v-model="draft.timeOfDay"
                      name="stagingTimeOfDay"
                      :aria-label="tr('剧情时段')"
                      maxlength="60"
                      placeholder="例如：夜晚"
                      list="shot-time-options"
                      :disabled="Boolean(locked)"
                    />
                  </label>
                  <label>
                    {{ tr('灯光') }}
                    <input
                      v-model="draft.lighting"
                      name="stagingLighting"
                      :aria-label="tr('灯光')"
                      maxlength="200"
                      placeholder="例如：包间水晶吊灯，暖光偏黄"
                      :disabled="Boolean(locked)"
                    />
                  </label>
                </div>

                <div class="sv-reference-row">
                  <template v-if="chips(frame.shot).length">
                    <span
                      v-for="c in chips(frame.shot)"
                      :key="c.id"
                      class="sv-reference"
                      :class="{ 'is-previewable': c.image }"
                      v-bind="c.image ? { 'data-preview-image': mediaUrl(c.image), 'data-preview-title': c.name } : {}"
                      :title="c.image ? tr('点击查看参考图') : ''"
                    >
                      <img v-if="c.image" :src="mediaUrl(c.image)" alt="" />{{ c.name }}
                    </span>
                  </template>
                  <span v-else>{{ tr('参考形象') }}</span>
                  <button
                    v-if="cloud"
                    class="btn small"
                    type="button"
                    data-action="gen-settings"
                    :data-id="frame.shot.id"
                    :disabled="disabled"
                    @click="genSettings(frame.shot)"
                  >
                    {{ tr('选择角色与场景') }}
                  </button>
                </div>

                <label>
                  {{ tr('画面') }}
                  <textarea
                    v-model="draft.description"
                    name="description"
                    :aria-label="tr('画面')"
                    rows="4"
                    maxlength="4000"
                    required
                    :disabled="Boolean(locked)"
                  />
                </label>

                <label>
                  {{ tr('台词（一行一句，写成「角色：内容」）') }}
                  <textarea
                    v-model="draft.dialogue"
                    name="dialogue"
                    :aria-label="tr('台词')"
                    rows="2"
                    maxlength="1000"
                    placeholder="林晚：戒指还你。"
                    :disabled="Boolean(locked)"
                  />
                </label>

                <label>
                  {{ tr('环境声（没有可以不填）') }}
                  <input
                    v-model="draft.sound"
                    name="sound"
                    :aria-label="tr('环境声')"
                    maxlength="200"
                    placeholder="例如：餐具轻碰、远处钢琴声"
                    :disabled="Boolean(locked)"
                  />
                </label>

                <!-- 出场安排：谁、第几秒到第几秒、站哪、做什么。顺序就是出场先后 -->
                <fieldset class="sv-entry-edit" data-staging-edit>
                  <legend>{{ tr('出场安排（顺序即出场先后）') }}</legend>
                  <p v-if="!draft.entries.length" class="sv-entry-empty">
                    {{ tr('还没有出场安排。加上人物或道具，才能控制谁在第几秒入镜。') }}
                  </p>
                  <div v-for="(e, i) in draft.entries" :key="`entry-${i}`" class="sv-entry-row">
                    <select
                      v-model="e.assetId"
                      class="sv-entry-asset"
                      :aria-label="tr('出场角色或道具')"
                      :disabled="Boolean(locked)"
                    >
                      <option v-for="o in entryOptions(frame.shot)" :key="o.id" :value="o.id">{{ o.name }}</option>
                    </select>
                    <input
                      :value="editEntries[i]?.start"
                      class="sv-entry-time"
                      type="number"
                      min="0"
                      :max="editDuration"
                      step="any"
                      :aria-label="tr('入场秒')"
                      :disabled="Boolean(locked)"
                      @change="updateEntryTime(i, 'start', $event)"
                    />
                    <span class="sv-entry-dash">–</span>
                    <input
                      :value="editEntries[i]?.end"
                      class="sv-entry-time"
                      type="number"
                      min="0"
                      :max="editDuration"
                      step="any"
                      :aria-label="tr('出场秒')"
                      :disabled="Boolean(locked)"
                      @change="updateEntryTime(i, 'end', $event)"
                    />
                    <input
                      v-model="e.position"
                      class="sv-entry-text"
                      maxlength="60"
                      :placeholder="tr('位置：画面左侧')"
                      :aria-label="tr('位置')"
                      :disabled="Boolean(locked)"
                    />
                    <input
                      v-model="e.action"
                      class="sv-entry-text is-wide"
                      maxlength="200"
                      :placeholder="tr('动作：起身、冷笑、递戒指')"
                      :aria-label="tr('动作')"
                      :disabled="Boolean(locked)"
                    />
                    <span class="sv-entry-tools">
                      <button type="button" :disabled="i === 0" :title="tr('上移')" @click="moveEntry(i, -1)">↑</button>
                      <button
                        type="button"
                        :disabled="i === draft.entries.length - 1"
                        :title="tr('下移')"
                        @click="moveEntry(i, 1)"
                      >
                        ↓
                      </button>
                      <button type="button" class="is-danger" :title="tr('移除')" @click="removeEntry(i)">✕</button>
                    </span>
                  </div>
                  <button class="btn small" type="button" :disabled="disabled" @click="addEntry(frame.shot)">
                    {{ tr('＋ 加一条出场') }}
                  </button>
                </fieldset>

                <div class="sv-card-footer">
                  <details>
                    <summary>{{ tr('更多镜头设置') }}</summary>
                    <label>
                      {{ tr('视频素材起点（秒）') }}
                      <input
                        v-model.number="draft.sourceStart"
                        name="sourceStart"
                        type="number"
                        min="0"
                        max="600"
                        step="0.001"
                        :disabled="Boolean(locked)"
                      />
                    </label>
                    <div class="actions">
                      <button
                        class="btn small"
                        type="button"
                        :disabled="disabled"
                        @click="directorAction"
                      >
                        {{ tr('导演提示词') }}
                      </button>
                      <button class="btn small" type="button" :disabled="disabled" @click="trimAction">
                        {{ tr('裁剪片段') }}
                      </button>
                      <button
                        class="btn small"
                        type="button"
                        :disabled="disabled || frame.index === shots.length - 1"
                        @click="transitionAction"
                      >
                        {{ tr('镜头转场') }}
                      </button>
                    </div>
                  </details>
                  <div class="sv-save-actions">
                    <button class="btn small" type="button" @click="cancelEdit">{{ tr('取消') }}</button>
                    <button class="btn primary" type="submit" :disabled="Boolean(locked)">{{ tr('保存镜头') }}</button>
                  </div>
                </div>
                <datalist id="shot-time-options">
                  <option v-for="o in ['清晨', '上午', '中午', '午后', '黄昏', '夜晚', '深夜']" :key="o" :value="o" />
                </datalist>
              </form>

              <div v-else class="sv-shot-summary">
                <!-- 浏览态：照剧本的分行写法，一眼看清「多长、几点、在哪、谁说什么」。
                     旧版是一排小胶囊 + 四段带标签的网格，用户原话「好难看懂，我是小白」。
                     现在固定五行，行首两个字标签，其余是正文，跟导演稿一模一样。 -->
                <p class="sv-lead">{{ leadText(cardShot(frame.shot)) }}</p>

                <p class="sv-line">
                  <b>{{ tr('时间') }}</b>
                  <span class="sv-line-text">{{ timeText(frame.shot) }}</span>
                </p>

                <p class="sv-line">
                  <b>{{ tr('场景') }}</b>
                  <template v-if="scenesOf(cardShot(frame.shot)).length">
                    <button
                      v-for="sc in scenesOf(cardShot(frame.shot))"
                      :key="sc.id"
                      type="button"
                      class="sv-scene-inline"
                      v-bind="assetPreviewAttrs(sc, cardShot(frame.shot))"
                      :title="sc.image ? tr('点击放大这张场景图') : tr('这个场景还没有生成图')"
                    >
                      <img v-if="sc.image" :src="mediaUrl(sc.image)" alt="" />{{ sc.name }}
                    </button>
                    <span v-if="scenesOf(cardShot(frame.shot))[0].description" class="sv-line-text is-soft">
                      {{ scenesOf(cardShot(frame.shot))[0].description }}
                    </span>
                  </template>
                  <!-- 分段提示词里写了「场景：…」时，以提示词为准显示；
                       能匹配到项目场景资产就直接用资产图，不显示「推断」。 -->
                  <template v-else-if="cardPromptScene(frame.shot)">
                    <button
                      v-if="cardPromptScene(frame.shot)!.asset"
                      type="button"
                      class="sv-scene-inline"
                      v-bind="assetPreviewAttrs(cardPromptScene(frame.shot)!.asset!, cardShot(frame.shot))"
                      :title="tr('提示词里指定的场景')"
                    >
                      <img
                        v-if="cardPromptScene(frame.shot)!.asset!.image"
                        :src="mediaUrl(cardPromptScene(frame.shot)!.asset!.image)"
                        alt=""
                      />{{ cardPromptScene(frame.shot)!.asset!.name }}
                    </button>
                    <span v-else class="sv-scene-inline is-guessed">{{ cardPromptScene(frame.shot)!.name }}</span>
                    <span class="sv-line-text is-soft">{{ tr('提示词') }}</span>
                  </template>
                  <!-- 没显式关联时给出推断结果：生成视频时后端会补这张场景图，
                       界面必须看到同一张，否则用户以为「场景没识别到」。 -->
                  <template v-else-if="inferredSceneOf(cardShot(frame.shot))">
                    <button
                      type="button"
                      class="sv-scene-inline is-guessed"
                      v-bind="assetPreviewAttrs(inferredSceneOf(cardShot(frame.shot))!, cardShot(frame.shot))"
                      :title="tr('由镜头描述或同段其它镜头推断出的场景（生成视频时会用它作参考图）')"
                    >
                      <img
                        v-if="inferredSceneOf(cardShot(frame.shot))!.image"
                        :src="mediaUrl(inferredSceneOf(cardShot(frame.shot))!.image)"
                        alt=""
                      />{{ inferredSceneOf(cardShot(frame.shot))!.name }}
                    </button>
                    <span class="sv-line-text is-soft">{{ tr('推断') }}</span>
                  </template>
                  <span v-else class="sv-line-text is-muted">{{ tr('未挂场景资产') }}</span>
                </p>

                <p class="sv-line">
                  <b>{{ tr('画面') }}</b>
                  <span class="sv-line-text staging-description">
                    <template v-for="(m, i) in mentions(cardShot(frame.shot))" :key="`m-${i}`">
                      <button
                        v-if="m.asset"
                        type="button"
                        class="staging-asset-tag"
                        data-action="shot-asset-preview"
                        :data-id="m.asset.id"
                        :data-look="effectiveLookId(project, cardShot(frame.shot), m.asset.id)"
                        v-bind="assetPreviewAttrs(m.asset, cardShot(frame.shot))"
                        :title="m.asset.image ? tr('点击放大这张图') : tr('这个资产还没有生成图')"
                        >{{ m.asset.name }}</button
                      >
                      <template v-else>{{ m.text }}</template>
                    </template>
                  </span>
                </p>

                <p class="sv-line">
                  <b>{{ tr('声音') }}</b>
                  <span class="sv-line-text">
                    <template v-if="dialogueLines(cardShot(frame.shot)).length">
                      <span v-for="(line, i) in dialogueLines(cardShot(frame.shot))" :key="`l-${i}`" class="sv-say">
                        <b v-if="line.speaker">{{ line.speaker }}</b>
                        <em v-if="line.voice" class="sv-voice" :title="tr('这一句会用角色绑定的音色合成')">{{
                          line.voice
                        }}</em>
                        <span v-if="line.speaker">：</span>{{ line.text }}
                      </span>
                    </template>
                    <template v-else-if="soundOf(cardShot(frame.shot))">{{ soundOf(cardShot(frame.shot)) }}</template>
                    <span v-else class="is-muted">{{ tr('无对白') }}</span>
                  </span>
                </p>
              </div>
            </article>
          </section>

          <div v-if="!groups.length" class="reference-empty">
            <h3>{{ tr('还没有镜头脚本') }}</h3>
            <!-- 【r53】空状态必须说清「真正缺哪一步」，不能一律写「确认资产后」：
                 剧本没确认时，用户照提示去确认资产也点不动，只会更困惑。 -->
            <p v-if="lockStage === 'script'">{{ tr('本集剧本尚未确认，无法生成镜头脚本。') }}</p>
            <p v-else-if="lockStage === 'assets'">{{ tr('本集资产尚未确认，确认后可生成镜头脚本或手动添加镜头。') }}</p>
            <p v-else>{{ tr('可生成镜头脚本或手动添加镜头。') }}</p>
            <a
              v-if="lockStage === 'script' && !disabled"
              class="btn small"
              href="#"
              @click.prevent="emit('stage', 1)"
            >{{ tr('去确认剧本') }}</a>
            <button
              v-else-if="lockStage === 'assets' && !disabled"
              class="btn small"
              data-action="workbench-confirm-assets"
              @click="confirmAssets"
            >{{ tr('确认当前资产') }}</button>
            <button
              v-else
              class="btn small"
              type="button"
              data-action="generate-shots"
              :disabled="disabled || !episode.assetsConfirmed"
              @click="generateShots"
            >
              {{ tr('生成镜头脚本') }}
            </button>
          </div>
        </div>

        <div class="sv-editor-footer">
          <span>{{ tr('修改可通过项目修订历史恢复。') }}</span>
          <button
            v-if="selected && cloud"
            class="btn small sv-generate"
            type="button"
            :data-action="(currentGroup?.shots.length || 0) > 1 ? 'segments-generate' : 'generate-video'"
            :data-id="(currentGroup?.shots.length || 0) > 1 ? currentGroup!.id : selected.id"
            :disabled="videoDisabled"
            :aria-describedby="generationReason ? reasonId : undefined"
            :title="generationReason || undefined"
            @click="(currentGroup?.shots.length || 0) > 1 ? generateSegment(currentGroup!) : job('video', { shotId: selected.id }, '镜头视频已生成')"
          >
            {{ (currentGroup?.shots.length || 0) > 1 ? tr('生成分段视频') : tr('AI 生成视频') }}
          </button>
        </div>
      </section>

      <aside class="sv-preview" :aria-label="tr('视频预览')">
        <div class="sv-panel-heading">
          <div>
            <strong>{{ tr('视频预览') }}</strong>
            <span>{{ selected ? fmt('镜头 {0}', shots.indexOf(selected) + 1) : '还没有镜头脚本' }}</span>
          </div>
        </div>

        <!-- 对应原项目 editor-ui.js:15 preview()，抽成 ShotMonitor 供 stage-3 / stage-4 共用 -->
        <ShotMonitor v-if="previewShot" :project="project" :episode="episode" :shot="previewShot" segment-preview />
        <div v-else class="sv-empty-monitor">{{ tr('先添加分段') }}</div>

        <div class="sv-preview-actions">
          <template v-if="selected">
            <button
              class="btn small"
              type="button"
              data-action="upload-video"
              :data-id="selected.id"
              :disabled="disabled"
              @click="pickVideo(selected)"
            >
              {{ selected.video ? tr('替换视频') : tr('上传 MP4') }}
            </button>
            <template v-if="selected.video">
              <a class="btn small" :href="videoUrl(selected)" download>{{ tr('下载视频') }}</a>
            </template>
          </template>
        </div>

        <template v-if="selected">
          <div class="sv-preview-info">
            <span>{{ tr('计划时长（秒）') }}<strong>{{ selected.duration }}s</strong></span>
            <span>{{ tr('画面比例') }}<strong>{{ project.ratio }}</strong></span>
          </div>
          <div class="sv-secondary-actions">
            <button
              class="btn small"
              type="button"
              data-action="move-shot"
              data-direction="-1"
              :data-id="selected.id"
              :disabled="disabled || shots.indexOf(selected) === 0"
              @click="moveShot(-1)"
            >
              {{ tr('↑ 上移') }}
            </button>
            <button
              class="btn small"
              type="button"
              data-action="move-shot"
              data-direction="1"
              :data-id="selected.id"
              :disabled="disabled || shots.indexOf(selected) === shots.length - 1"
              @click="moveShot(1)"
            >
              {{ tr('↓ 下移') }}
            </button>
            <button
              class="btn small"
              type="button"
              data-action="duplicate-shot"
              :data-id="selected.id"
              :disabled="disabled || shots.length >= 120"
              @click="duplicateShot(selected.id)"
            >
              {{ tr('复制镜头') }}
            </button>
          </div>
        </template>
      </aside>
    </div>

    <!-- ⑤ 时间轴 -->
    <section class="sv-timeline" :aria-label="tr('镜头时间轴')">
      <div class="sv-track-header">
        <strong>{{ tr('镜头片段') }}</strong>
        <span>{{ fmt('{0} 个镜头 · {1}', shots.length, timestamp(totalTime)) }}</span>
        <span id="tm-clock">{{ timestamp(0) }}</span>
        <div class="sv-clip-actions">
          <span v-if="clipMergeMode">{{ tr('已选 {0} 个片段', clipSelection.length) }}</span>
          <button
            v-if="clipMergeMode"
            class="btn small"
            type="button"
            :disabled="!canMergeClips || mergingClips || disabled"
            @click="mergeSelectedSegments"
          >
            {{ mergingClips ? tr('合并中…') : tr('合并所选') }}
          </button>
          <button
            class="btn small"
            type="button"
            :aria-pressed="clipMergeMode"
            :disabled="disabled || mergingClips || groups.length <= 1"
            @click="toggleClipMergeMode"
          >
            {{ clipMergeMode ? tr('取消选择') : tr('选择合并') }}
          </button>
        </div>
      </div>
      <div class="sv-clips">
        <button
          v-for="seg in segmentFrames"
          :key="seg.shot.id"
          type="button"
          class="sv-clip"
          :class="{
            'is-active': seg.active && !clipMergeMode,
            'is-picked': clipMergeMode && clipSelection.includes(seg.id),
          }"
          data-action="select-editor-shot"
          :data-id="seg.shot.id"
          :aria-label="clipMergeMode ? tr('选择合并分段{0}', seg.index + 1) : fmt('选择分段{0}', seg.index + 1)"
          :aria-pressed="clipMergeMode ? clipSelection.includes(seg.id) : undefined"
          @click="onClipClick(seg.id, seg.shot.id)"
        >
          <div>
            <!-- 封面优先用**成片视频的第一帧**：用户看时间轴是为了确认「这一格实际长什么样」，
                 分镜图是计划稿，和成片经常不是一个东西。视频没就绪时才退回分镜图。 -->
            <video
              v-if="videoUrl(seg.shot)"
              :src="thumbUrl(seg.shot)"
              muted
              playsinline
              preload="metadata"
            />
            <img v-else-if="imageUrl(seg.shot)" :src="imageUrl(seg.shot)" alt="" loading="lazy" />
            <span v-else class="sv-clip-placeholder">{{ String(seg.index + 1).padStart(2, '0') }}</span>
            <span class="sv-clip-number">{{ fmt('分段 {0}', seg.index + 1) }} · {{ seg.count }}镜头</span>
            <span class="sv-clip-duration">{{ seg.shot.duration }}s</span>
            <span v-if="clipMergeMode" class="sv-clip-pick" aria-hidden="true">
              <template v-if="clipSelection.includes(seg.id)">✓</template>
            </span>
            <span class="sv-clip-status" :class="{ 'is-ready': seg.shot.video }" />
          </div>
          <p>{{ seg.shot.description || fmt('镜头 {0}', seg.index + 1) }}</p>
        </button>
      </div>
      <input
        id="tm-scrub"
        class="sv-scrub"
        type="range"
        min="0"
        :max="totalTime"
        value="0"
        step="0.01"
        :aria-label="tr('预览时间轴')"
      />
    </section>

    <!-- 隐藏的 MP4 上传入口 -->
    <input
      ref="fileInput"
      type="file"
      accept="video/mp4"
      hidden
      @change="onVideoPicked"
    />

    <!-- 分段提示词弹窗。Teleport 到 body：工作台三栏和 sv-notes 都有 overflow，
         留在组件内会被裁掉。这里编辑的是真正发给视频模型的那段话（后端同一个
         拼装出口算出来的），保存后写进这一段的 direction.promptOverride。 -->
    <Teleport to="body">
      <Transition name="sv-pd">
        <div v-if="promptDesk" class="sv-pd-mask" data-prompt-desk @click.self="closePromptDesk()">
          <section class="sv-pd-dialog" role="dialog" aria-modal="true" :aria-label="tr('分段提示词')">
            <header class="sv-pd-head">
              <div>
                <strong>{{ tr('分段提示词') }}</strong>
                <span>{{ tr('改完点保存，分镜脚本里对应的分段会跟着更新') }}</span>
              </div>
              <button v-if="expandedPrompts.length < promptEntries.length" class="btn small" type="button"
                @click="expandedPrompts = promptEntries.map((entry) => entry.id)">{{ tr('全部展开') }}</button>
              <button v-if="expandedPrompts.length" class="btn small" type="button" @click="collapsePrompts">{{ tr('全部折叠') }}</button>
              <button
                class="sv-pd-x"
                type="button"
                :aria-label="tr('关闭')"
                :title="tr('关闭')"
                @click="closePromptDesk()"
              >
                ✕
              </button>
            </header>

            <div ref="promptBodyEl" class="sv-pd-body">
              <p v-if="prompts.loading" class="sv-pd-note">{{ tr('正在读取提示词…') }}</p>
              <p v-else-if="prompts.error" class="sv-pd-error">{{ prompts.error }}</p>
              <p v-else-if="!promptEntries.length" class="sv-pd-note">
                {{ tr('还没有可编辑的提示词，确认资产并生成分镜后可用。') }}
              </p>

              <article
                v-for="entry in promptEntries"
                :key="entry.id"
                class="sv-pd-item"
                :data-prompt-entry="entry.id"
              >
                <header>
                  <strong>{{ entry.title }}</strong>
                  <span>{{ entry.meta }}</span>
                  <span v-if="entry.overridden" class="sv-pd-edited">{{ tr('已手改') }}</span>
                  <button class="btn small" type="button" :aria-expanded="expandedPrompts.includes(entry.id)" @click="togglePromptEntry(entry.id)">
                    {{ tr(expandedPrompts.includes(entry.id) ? '折叠' : '展开') }}
                  </button>
                  <button
                    v-if="!entry.error && editingPromptId !== entry.id"
                    class="btn small" type="button" :disabled="promptSaving" @click="openPromptEditor(entry.id)"
                  >{{ tr('编辑提示词') }}</button>
                  <button
                    v-else-if="editingPromptId === entry.id"
                    class="btn small" type="button" @click="editingPromptId = ''"
                  >{{ tr('预览正文') }}</button>
                  <button
                    v-if="entry.kind === 'segment'"
                    class="btn small"
                    type="button"
                    :disabled="promptSaving || disabled"
                    :title="tr('只用这一段提示词重新识别本段镜头，其它分段不动')"
                    @click="regeneratePromptSegment(entry)"
                  >
                    {{ tr('重识别本段') }}
                  </button>
                  <button class="btn small" type="button" :disabled="promptSaving" @click="resetPrompt(entry.id)">
                    {{ tr('还原为自动') }}
                  </button>
                </header>
                <template v-if="expandedPrompts.includes(entry.id)">
                  <p v-if="entry.stale" class="sv-pd-stale">
                    {{ tr('手改稿已过期：分段镜头数量或参考图顺序已经变了。生成时会自动按当前镜头重算；点「还原为自动」可以清掉旧稿。') }}
                  </p>
                  <p v-if="entry.error" class="sv-pd-error">{{ entry.error }}</p>
                  <template v-else>
                    <textarea
                      v-if="editingPromptId === entry.id"
                      class="sv-pd-text"
                      spellcheck="false"
                      maxlength="5000"
                      :aria-label="entry.title"
                      :value="promptDrafts[entry.id] ?? entry.prompt"
                      @input="onPromptInput(entry.id, $event)"
                    ></textarea>
                    <ShotPromptMedia
                      :text="editingPromptId === entry.id ? undefined : promptDrafts[entry.id] ?? entry.prompt"
                      text-class="sv-prompt-body" :references="entry.references"
                    />
                  </template>
                </template>
              </article>
            </div>

            <footer class="sv-pd-foot">
              <small>{{ tr('把某一段的文本清空再保存 = 这一段恢复自动拼接；「按提示词重识别全部镜头」会以当前所有段文本为准重排整集。') }}</small>
              <div class="sv-pd-actions">
                <button class="btn small" type="button" :disabled="promptSaving" @click="closePromptDesk()">
                  {{ tr('关闭') }}
                </button>
                <button
                  class="btn small sv-pd-regen"
                  type="button"
                  :disabled="promptSaving || disabled || !promptEntries.length"
                  :title="tr('以当前全部分段提示词为准，重新识别整集所有镜头')"
                  @click="regenerateAllFromPrompts"
                >
                  {{ tr('按提示词重识别全部镜头') }}
                </button>
                <button class="btn primary" type="button" :disabled="promptSaving || !promptDirty" @click="savePrompts">
                  {{ promptSaving ? tr('保存中…') : tr('保存修改') }}
                </button>
              </div>
            </footer>
          </section>
        </div>
      </Transition>
    </Teleport>

  </section>
</template>
