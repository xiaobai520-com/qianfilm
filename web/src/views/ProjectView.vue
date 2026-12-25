<script setup lang="ts">
/**
 * 项目工作台，对应原项目 app.js:345 的 workspace()。
 *
 * 结构与类名照抄：
 *   .tago-workspace[.with-rail] > .episode-rail + .workspace-main
 *   .workspace-main > .workspace-bar(.stage-nav/.stage-btn/.workspace-actions)
 *                  > .work-content.stage-N > 各阶段视图
 *
 * 阶段顺序与原项目一致：0 故事大纲 / 1 剧本 / 2 角色场景道具 / 3 镜头视频 / 4 字幕与高清。
 * 原项目各阶段内容由 outlineView/scriptView/assetsView/shotsView/exportView 生成，
 * 这里按同样结构重写；AI 生成类动作已全部接入真实后端（runJob → SSE 等待结果）。
 */
import { computed, h, nextTick, onMounted, onScopeDispose, ref, watch } from 'vue'
import type { ManagedCanvasTemplate } from '@/canvas3/managedTemplates'
import CanvasTemplateDialog from '@/components/canvas3/CanvasTemplateDialog.vue'
import { useRoute, useRouter } from 'vue-router'
import AppIcon from '@/components/AppIcon.vue'
import AssetCard from '@/components/AssetCard.vue'
import AssetManagerDialog from '@/components/AssetManagerDialog.vue'
import LibraryPicker from '@/components/LibraryPicker.vue'
import ShotWorkspace from '@/components/ShotWorkspace.vue'
import DubWorkbench from '@/components/DubWorkbench.vue'
import SubtitleEditor from '@/components/SubtitleEditor.vue'
import { BATCH_LIMIT } from '@/utils/shot-core'
import { useProjectStore } from '@/stores/project'
import { assetKinds, creationModeNames, durationLabel, fmt, stageNames } from '@/utils/format'
import { mediaUrl } from '@/utils/media'
import { isCanvasProject } from '@/utils/projectRoute'
import { imageModel, imageModels, imageReady, isCloud, liveMode, modelLabel, storyTextModels, videoReady, voiceDesignEnabled, voiceReady } from '@/config/studio'

// 解包 studio 配置的响应式 ref，模板表达式里直接当布尔值用
const imageReadyOn = computed(() => imageReady.value)
const liveModeOn = computed(() => liveMode.value)
const videoReadyOn = computed(() => videoReady.value)
/** 独立配音是否就绪：false 时配音工作台多一行 .notice（原 state.config.voiceReady） */
const voiceReadyOn = computed(() => voiceReady.value)

/**
 * 是否显示配音工作台与相关入口。
 *
 * 【2026-11-20 用户要求】自定义音色先去掉，只用视频模型自带的声音，不要合成声音。
 * 关掉之后 stage 3 / stage 4 都不再挂 DubWorkbench：
 *   - 它整块就是「逐句 TTS 生成 + 试听 + 对齐 + 混音」的工作台，留着等于留着合成入口；
 *   - 「旁白配置 / 角色配音」两个工具条按钮也随之消失（在 ShotWorkspace 里按同一开关判断）。
 * 数据不删：历史 dubbing / speechVoice 原样留在项目里，恢复开关即可回来。
 */
const dubbingOn = computed(() => voiceDesignEnabled.value)
import { toast } from '@/composables/toast'
import { waitJob, onJobEvent, jobStream } from '@/composables/useJobEvents'
import {
  addAsset,
  addEpisode,
  deleteAsset,
  enqueueJob,
  episodeAction,
  exportUrl,
  fetchHistory,
  listJobsPage,
  getJob,
  cancelJob,
  listLibraryAssets,
  patchEpisode,
  patchAsset,
  restoreProject,
  uploadMedia,
  type JobInfo,
  type LibraryEntry,
} from '@/api/workspace'
import { jobNames, statusNames } from '@/utils/format'
import { executionLines } from '@/utils/jobExecution'
import type { Asset, Episode } from '@/types'
import { alertDialog, confirmDialog, promptDialog, formDialog } from '@/composables/confirm'
import { openDialog, openDialogAsync, closeDialog } from '@/composables/dialog'
import { billingApi } from '@/api/billing'
import { confirmQuote } from '@/composables/billingDialogs'
import { t } from '@/i18n'

const props = defineProps<{ id: string }>()
const route = useRoute()
const router = useRouter()
const store = useProjectStore()

const project = computed(() => store.current)
const stage = ref(0)
const episodeId = ref('')
const railCollapsed = ref(false)
const busy = ref(false)
const editingScript = ref(false)
const scriptDraft = ref('')
const outlineDraft = ref('')

const archived = computed(() => Boolean(project.value?.archived))

/** 原项目 outlineView 里 editor-footer 的提示文案，按 inputMode / config.mode 分支 */
const outlineHint = computed(() => {
  const p = project.value
  if (!p) return ''
  if (p.inputMode === 'script') return '故事概要可编辑后确认；原剧本独立保存，提炼不会改写原文。'
  return '当前为演示草稿，可编辑后确认。'
})

/** 与原项目一致：URL 是 /project/:id/:stage?episode=xxx */
function syncFromRoute() {
  const n = Number(route.params.stage ?? 0)
  stage.value = Number.isInteger(n) && n >= 0 && n <= 4 ? n : 0
  episodeId.value = typeof route.query.episode === 'string' ? route.query.episode : ''
}

const episode = computed<Episode | null>(() => {
  const p = project.value
  if (!p?.episodes?.length) return null
  return p.episodes.find((e) => e.id === episodeId.value) || p.episodes[0]
})

const railOpen = computed(() => stage.value > 0 && !railCollapsed.value)

/** 对应 state.editorShotId：当前选中的镜头，未指定时取第一个 */
const editorShotId = ref('')

const totalShots = computed(() => episode.value?.shots?.length || 0)

const episodeAssets = computed<Asset[]>(() => {
  const p = project.value
  const e = episode.value
  if (!p || !e) return []
  const ids = new Set(e.usedAssetIds ?? e.assetIds ?? [])
  return (p.assets || []).filter((a) => !a.archived && a.kind !== 'voice' && ids.has(a.id))
})

const scriptNeedsRecognition = computed(() => {
  const e = episode.value
  return !!e && (scriptDraft.value !== (e.script || '') || (e.recognizedAssetIds == null && !(e.assetsConfirmed && episodeAssets.value.length)))
})

const imageSettingsSaving = ref(false)
const imageTemplatePicker = ref<'character' | 'scene-rule'>()

async function saveImageTemplate(template: ManagedCanvasTemplate) {
  const picker = imageTemplatePicker.value
  imageTemplatePicker.value = undefined
  if (!picker) return
  if (!project.value || imageSettingsSaving.value) return
  imageSettingsSaving.value = true
  try {
    await store.save(picker === 'character' ? { characterTemplateId: template.id } : { sceneImageTemplateId: template.id })
    toast(t(picker === 'character' ? '形象模板已保存' : '场景生图规则已保存'))
  } catch (err) {
    toast(err instanceof Error ? err.message : t('保存失败'), true)
  } finally { imageSettingsSaving.value = false }
}
/** 本集资产生图模型：只列套餐开放的图片模型，默认第一项。 */
const assetImageModel = ref('')
const assetImageModelOptions = computed(() => {
  const list = imageModels.value.length ? imageModels.value : (imageModel.value ? [imageModel.value] : [])
  return [...new Set(list.filter(Boolean))]
})
const assetImageModelValue = computed({
  get: () => assetImageModel.value || imageModel.value,
  set: (value: string) => {
    assetImageModel.value = value
  },
})
watch(
  [assetImageModelOptions, imageModel, () => project.value?.imageModel],
  () => {
    const saved = project.value?.imageModel || ''
    const list = assetImageModelOptions.value
    if (saved && list.includes(saved)) {
      assetImageModel.value = saved
      return
    }
    if (!list.includes(assetImageModel.value)) {
      assetImageModel.value = list.includes(imageModel.value) ? imageModel.value : (list[0] || '')
    }
  },
  { immediate: true },
)

async function saveAssetImageModel() {
  if (!project.value || imageSettingsSaving.value) return
  const model = assetImageModelValue.value
  if (!model || model === project.value.imageModel) return
  imageSettingsSaving.value = true
  try {
    await store.save({ imageModel: model })
    toast(t('生图模型已保存'))
  } catch (err) {
    toast(err instanceof Error ? err.message : t('保存失败'), true)
  } finally {
    imageSettingsSaving.value = false
  }
}

async function load() {
  busy.value = true
  try {
    await store.fetchOne(props.id)
    // 画布项目的**前三个阶段**（大纲 / 剧本 / 资产）在画布模式里不存在，
    // 旧链接、书签、以及「项目配置」这类入口容易把人带到那里 —— 一律转去自由画布。
    //
    // 但第 3、4 阶段必须放行：画布项目的合成成片就落在这两个阶段
    // （镜头视频工作台 → 字幕与高清）。阶段导航里也是这么写的
    // ——「canvas 只隐藏 i < 3」。早先这里无条件 replace 回 canvas，
    // 结果画布项目永远进不去「字幕与高清」，等于做不成一集完整短剧。
    if (isCanvasProject(store.current) && stage.value < 3) {
      void router.replace({ name: 'canvas', params: { id: props.id } })
      return
    }
    outlineDraft.value = store.current?.outline || ''
  } catch {
    router.replace({ name: 'projects' })
  } finally {
    busy.value = false
  }
}

function linkStage(i: number, epId?: string) {
  return router.push({ name: 'project', params: { id: props.id, stage: String(i) }, query: epId ? { episode: epId } : {} })
}

function selectEpisode(id: string) {
  linkStage(stage.value, id)
}

async function saveOutline() {
  busy.value = true
  try {
    await store.save({ outline: outlineDraft.value })
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败，请稍后重试', true)
  } finally {
    busy.value = false
  }
}

async function confirmOutline() {
  const p = project.value
  if (!p) return
  // 对齐原版 confirm-outline：有未保存的大纲修改时先拦下，
  // 否则「确认」的是编辑框里的新内容、库里存的还是旧的。
  if (outlineDraft.value !== (p.outline || '')) {
    toast(t('请先保存大纲修改。'), true)
    return
  }
  busy.value = true
  try {
    await store.save({ outline: outlineDraft.value, outlineConfirmed: true })
    // 原版这里紧跟 location.hash = linkProject(p.id, 1, episode())，
    // 也就是「确认」本身就是进入下一阶段，漏掉这行就会出现「点下一步没反应」。
    linkStage(1, episode.value?.id)
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败，请稍后重试', true)
  } finally {
    busy.value = false
  }
}

async function saveScript() {
  const p = project.value
  const e = episode.value
  if (!p || !e || busy.value || archived.value) return
  if (scriptDraft.value === (e.script || '')) {
    editingScript.value = false
    return
  }
  busy.value = true
  let savedScript: string | undefined
  try {
    const updated = await patchEpisode(p.id, e.id, p.revision, { script: scriptDraft.value })
    if (props.id !== p.id) return
    store.current = updated
    savedScript = updated.episodes.find((item) => item.id === e.id)?.script
    editingScript.value = false
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败，请稍后重试', true)
  } finally {
    busy.value = false
  }
  if (!savedScript?.trim() || savedScript === e.script || !p.outlineConfirmed || stage.value !== 1 || episode.value?.id !== e.id) return
  const recognize = await confirmDialog(t('剧本已保存。现在按新剧本重新识别本集资产吗？'), {
    title: t('重新识别本集资产'),
    confirmText: t('识别资产'),
    cancelText: t('稍后'),
  })
  if (recognize && props.id === p.id && stage.value === 1 && episode.value?.id === e.id && scriptDraft.value === savedScript) {
    await confirmScript()
  }
}

async function confirmScript() {
  const p = project.value
  const e = episode.value
  if (!p || !e || busy.value || archived.value || !p.outlineConfirmed || !scriptDraft.value.trim()) return
  const changed = scriptDraft.value !== (e.script || '')
  let shouldRecognize = scriptNeedsRecognition.value
  busy.value = true
  try {
    if (!e.scriptConfirmed || changed) {
      const updated = await patchEpisode(p.id, e.id, p.revision, {
        scriptConfirmed: true,
        ...(changed ? { script: scriptDraft.value } : {}),
      })
      if (props.id !== p.id) return
      store.current = updated
      editingScript.value = false
      const saved = updated.episodes.find((item) => item.id === e.id)
      if (saved?.recognizedAssetIds != null || (saved?.assetsConfirmed && (saved.usedAssetIds ?? saved.assetIds)?.length)) {
        shouldRecognize = false
      }
    }
    if (stage.value !== 1 || episode.value?.id !== e.id) return
    await linkStage(2, e.id)
    if (!shouldRecognize || props.id !== p.id || route.params.stage !== '2' || episode.value?.id !== e.id) return
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败，请稍后重试', true)
    return
  } finally {
    busy.value = false
  }
  await recognizeAssets()
}

/** 对齐原版 confirm-assets：先设 assetsConfirmed，再进镜头视频阶段。 */
async function confirmAssets() {
  const p = project.value
  const e = episode.value
  if (!p || !e) return
  busy.value = true
  try {
    const updated = await patchEpisode(p.id, e.id, p.revision, { assetsConfirmed: true })
    store.current = updated
    linkStage(3, e.id)
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败，请稍后重试', true)
  } finally {
    busy.value = false
  }
}

// ---------- 配音工作台入口 ----------

const dubOpen = ref(false)
/** 配音工作台实例：工具条「旁白配置」要直接调它的音色面板（原版 dub-profiles） */
const dubBench = ref<InstanceType<typeof DubWorkbench> | null>(null)

/** 打开配音工作台并滚动到位 */
function openDub() {
  dubOpen.value = true
  void nextTick(() => {
    const workbench = document.getElementById('dub-workbench')
    const details = workbench?.querySelector('details')
    if (details) details.open = true
    workbench?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  })
}

/** 旁白配置：不滚页面，直接弹出「角色与旁白音色」面板 */
function openDubProfiles() {
  void dubBench.value?.openProfiles()
}

// ---------- 任务发起 + 轮询（对齐原 useJobPolling） ----------

const jobRunning = ref(false)
/** 当前场景俯视图任务的进度。只在本次页面内发起时可精确对应到任务。 */

// ---------- jobBanner（原 app.js jobBanner(p)）：本项目排队/执行中的任务 ----------

const activeJob = ref<JobInfo | null>(null)

// 横幅进度完全由 SSE 驱动（onJobEvent 订阅，见 onMounted）。后端 progressHeartbeat
// 每 2 秒推进度并推送，横幅/进度条实时更新，不再轮询。
//
// 不再显示「已用时」：任务耗时主要由排队+模型决定，秒级的计时既不准也不解决焦虑，
// 真正有用的是下面 jobHint 里的「通常需要多久」。

/** 该类型任务的典型耗时提示，缓解「没动静」的焦虑。 */
const jobHint = computed(() => {
  const j = activeJob.value
  if (!j) return ''
  if (j.status === 'queued') return t('排队中，即将开始')
  switch (j.kind) {
    case 'outline':
    case 'script':
      return t('模型生成中，通常需要 1~6 分钟，完成前请勿关闭页面')
    case 'video':
      return t('服务商渲染中，通常需要 1~5 分钟')
    case 'speech':
      return t('配音合成中，通常需要 10~40 秒')
    default:
      return t('正在处理，请稍候')
  }
})

/** 横幅执行明细：仅 shots/shot-layout 类任务展示（原版同规则） */
const bannerLines = computed(() => {
  const j = activeJob.value
  if (!j || (j.kind !== 'shots' && j.kind !== 'shot-layout')) return []
  return executionLines(j)
})

async function refreshActiveJob() {
  const p = project.value
  if (!p) return
  try {
    // 只取进行中的任务（服务端 active 不分页，历史条数再多也不影响）
    const page = await listJobsPage(p.id, { limit: 1 })
    activeJob.value = page.active[0] || null
  } catch {
    /* 静默：横幅是辅助信息 */
  }
}

// 任务终态后的静默回拉（事件驱动）。批量任务会连着推多条终态，用 250ms 去抖合并成一次请求。
let silentRefreshTimer: ReturnType<typeof setTimeout> | null = null
function scheduleSilentRefresh() {
  if (silentRefreshTimer) clearTimeout(silentRefreshTimer)
  silentRefreshTimer = setTimeout(() => {
    silentRefreshTimer = null
    void (async () => {
      try {
        await store.fetchOne(props.id)
        outlineDraft.value = store.current?.outline || ''
      } catch {
        /* 静默：下一次进入页面 load() 还会兜底 */
      }
    })()
  }, 250)
}

async function cancelActiveJob() {
  const j = activeJob.value
  if (!j) return
  if (j.cancelable === false) {
    toast(t('任务已提交到上游服务商，无法取消'), true)
    return
  }
  const mediaLabel = j.kind === 'video'
    ? t('视频')
    : (j.kind === 'image' || j.kind === 'shot-image' || j.kind === 'batch' ? t('图片') : '')
  if (mediaLabel) {
    const ok = await confirmDialog(
      t('{0}正在生成，取消后本次生成会立即停止，已产生的进度不会保留。确定取消吗？', mediaLabel),
      {
        title: t('取消生成任务'),
        confirmText: t('取消任务'),
        cancelText: t('继续生成'),
        danger: true,
      },
    )
    if (!ok) return
  }
  try {
    await cancelJob(j.id)
    activeJob.value = null
    toast(t('任务已取消'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '取消失败', true)
  }
}

/**
 * 入队 + 等结果 + 刷新。返回是否真的成功（completed），
 * 让调用方（比如分段视频生成）能在「数据已经刷新」之后再做后续动作。
 */
async function runJob(
  kind: string, input: Record<string, unknown> = {}, doneMsg = '任务已完成', confirm = confirmQuote,
): Promise<boolean> {
  const p = project.value
  if (!p) return false
  const voiceGeneration = kind === 'voice-design'
  if (jobRunning.value) {
    if (voiceGeneration) throw new Error(t('已有任务在执行中，请等待完成'))
    toast(t('已有任务在执行中，请等待完成'), true)
    return false
  }
  jobRunning.value = true
  busy.value = true
  try {
    // 入队前先计价：原版 app.js:184 在 enqueue 之前调 /billing/quote，
    // required 为真才弹「确认生成费用」，确认后把 hash 一并提交。
    // 管理员 / demo / 未开通收款时后端直接返回 required:false，这里什么都不发生
    // —— 也就是「管理员是无限积分的」。
    let quoteHash: string | undefined
    try {
      const { data: quote } = await billingApi.quote(p.id, { kind, revision: p.revision, ...input })
      if (quote?.required) {
        const ok = await confirm(quote)
        if (!ok) {
          toast(t('已取消生成'))
          return false
        }
        quoteHash = quote.hash
      }
    } catch (err) {
      if (voiceGeneration) throw err
      const message = err instanceof Error ? err.message : ''
      // 计价未配置（409「此模型尚未配置积分计价」）必须拦下，否则用户以为免费；
      // 纯网络抖动则放行，避免计价接口偶发失败就阻断创作。
      if (input.imageReferenceMode || /积分|计价|收费|冻结|场景生图规则/.test(message)) {
        toast(message, true)
        return false
      }
    }
    const job = await enqueueJob(p.id, {
      kind,
      input: { revision: p.revision, ...input },
      ...(quoteHash ? { quoteHash } : {}),
      idempotencyKey: `${p.id}:${kind}:${Date.now()}`,
    })
    const result = await waitJob(
      job.id,
      (status) => {
        if (status === 'running') busy.value = true
      },
      // 订阅后补查一次：任务可能在「入队返回」与「挂上监听」之间就跑完了
      // （demo 模式几十毫秒），漏掉那次终态推送就会永远卡在「执行中」，
      // 按钮一直灰着，只能刷新页面才恢复。
      async () => {
        const state = await getJob(job.id)
        return { status: state.status, error: state.error }
      },
      input.imageReferenceMode || voiceGeneration ? 8_000 : undefined,
      voiceGeneration ? 13 * 60 * 1000 : undefined,
    )
    if (result.status === 'completed') {
      toast(doneMsg)
      await store.fetchOne(p.id)
      outlineDraft.value = store.current?.outline || ''
      return true
    }
    if (voiceGeneration) throw new Error(result.error || t('音频生成未完成'))
    toast(result.error || '任务未完成', true)
    return false
  } catch (err) {
    if (voiceGeneration) throw err
    toast(err instanceof Error ? err.message : '任务发起失败', true)
    return false
  } finally {
    jobRunning.value = false
    busy.value = false
  }
}

/**
 * ShotWorkspace 的生成任务入口。
 *
 * 比直接绑 runJob 多一步：把「成功与否」回传给子组件，让它在项目数据刷新之后
 * 做后续动作（例如分段视频生成完，把视角带到那一段，右侧预览才能看到新视频）。
 */
async function runEditorJob(
  kind: string,
  input: Record<string, unknown> = {},
  msg = '任务已完成',
  done?: (ok: boolean) => void,
) {
  const ok = await runJob(kind, input, msg)
  done?.(ok)
}

async function generateOutline() {
  if (!(await commitOutlineCount())) return
  // 大纲生成会整批替换 episodes（AI 按集数重写每集剧本），
  // 已经写过剧本的项目先确认一次，避免一次误点把正文冲掉。
  const p = project.value
  const written = p?.episodes?.filter((e) => (e.script || '').trim()).length || 0
  if (written > 0) {
    const ok = await confirmDialog(
      fmt('重新生成会按创作输入重写全部 {0} 集剧本，当前 {1} 集已有正文将被覆盖。继续吗？', outlineCount.value || 1, written),
    )
    if (!ok) return
  }
  await runJob('outline', {}, '故事大纲已生成')
}

/**
 * 「计划集数」：故事大纲按这个集数规划，每一集都取 project.duration 作为片长。
 *
 * 原来集数只能在首页选、且逐集模式被写死 1 集 —— 用户进了工作台就没法改，
 * 只能先随便生成一版大纲再谈集数，于是出来「10 集却只有 1-2 分钟」的结果。
 * 现在大纲页直接能改，点「生成故事大纲」先落库再入队。
 */
const outlineCount = ref(1)
watch(
  () => project.value?.episodeCount,
  (v) => {
    outlineCount.value = Number(v) || 1
  },
  { immediate: true },
)

/**
 * 是否显示「计划集数」输入。
 *
 * 只有逐集模式需要：用户先定「这次规划几集」，后面还能一集一集往下加。
 * 整剧模式是一整部作品，集数由故事长度决定，让用户填集数等于把分集的活儿
 * 又推回给人（用户原话：「整剧里面为什么也有集数设置啊，他不是一整部嘛」）。
 * 画布模式不分集，同样不显示。
 */
const canSetEpisodeCount = computed(() => project.value?.creationMode === 'episodic')

/**
 * 把输入框里的集数落库；返回是否成功（失败/取消时调用方不要继续生成）。
 *
 * 输入框的 @change 和「生成故事大纲」的点击会连着触发两次（点按钮先失焦），
 * 两次 PATCH 带的是同一个 revision，后一次必然 409。这里用同一个 Promise 去重，
 * 第二次调用直接等第一次的结果。
 */
let countSaveTask: Promise<boolean> | null = null

async function commitOutlineCount(): Promise<boolean> {
  if (countSaveTask) return countSaveTask
  const p = project.value
  if (!p) return false
  // 非逐集模式没有集数输入，直接放行（整剧按故事长度分集）。
  if (p.creationMode !== 'episodic') return true
  const n = Math.round(Number(outlineCount.value))
  if (!Number.isInteger(n) || n < 1 || n > 120) {
    outlineCount.value = p.episodeCount || 1
    toast(t('集数请填写 1–120 的整数。'), true)
    return false
  }
  // 已经有实际分集时不接受更小的集数：大纲会按「计划集数 ∪ 实际分集数」规划，
  // 这里改成 3 却还留着 10 集，生成完还是 10 集，用户会以为设置没生效。
  if (n < p.episodes.length) {
    outlineCount.value = p.episodeCount || p.episodes.length
    toast(fmt('已有 {0} 集分集，集数不能少于它；请先在分集管理里删除多余的集。', p.episodes.length), true)
    return false
  }
  if (n === p.episodeCount) return true
  countSaveTask = (async () => {
    busy.value = true
    try {
      await store.save({ episodeCount: n })
      return true
    } catch (err) {
      outlineCount.value = p.episodeCount || 1
      toast(err instanceof Error ? err.message : t('保存失败，请稍后重试'), true)
      return false
    } finally {
      busy.value = false
    }
  })()
  try {
    return await countSaveTask
  } finally {
    countSaveTask = null
  }
}

/** 提炼故事概要：summary 任务（inputMode=script 时单独提炼，不改原文）。 */
async function analyzeSummary() {
  await runJob('summary', {}, '故事概要已提炼')
}

/** 剧本已修改、需要重新提炼（p.outlineAnalysis.source !== 各集 script 拼接）。 */
const outlineStale = computed(() => {
  const p = project.value
  if (!p || !p.outlineAnalysis) return false
  const joined = p.episodes.map((e) => e.script).join('\n\n')
  return p.outlineAnalysis.source !== joined
})

async function recognizeAssets() {
  const e = episode.value
  if (!e?.scriptConfirmed || busy.value || archived.value) return
  await runJob('assets', { episodeId: e.id }, '资产识别完成')
}

/** AI 剧本助手：rewrite 任务，mode 取 polish/expand/shorten/adapt */
async function rewriteAction() {
  const e = episode.value
  const p = project.value
  if (!e || !p) return
  if (p.inputMode === 'script') {
    toast(t('原版剧本不进入 AI 改编或优化，请使用剧本改编模式创建项目'), true)
    return
  }
  const modeNames: Record<string, string> = {
    polish: '润色',
    expand: '扩写',
    shorten: '缩写',
    adapt: '改编',
  }
  const pick = await promptDialog(t('创作方式（polish 润色 / expand 扩写 / shorten 缩写 / adapt 改编）'), 'polish')
  if (pick === null) return
  const mode = pick.trim()
  if (!modeNames[mode]) {
    toast(t('创作方式无效'), true)
    return
  }
  const instruction = await promptDialog(`给「${modeNames[mode]}」补充要求（可留空）`, '') || ''
  await runJob(
    'rewrite',
    { episodeId: e.id, mode, instruction, original: e.script },
    '剧本建议已生成',
  )
}

/**
 * 批量生成缺少的形象：对齐原版 generation-ui.js::batch('image') +
 * image-target-core.js::missingImageTargets(project, episode)。
 *
 * 关键差别：角色要按「造型」展开，不是按资产展开。
 *   角色 → appearances(a).filter(look => !look.image) → {assetId, appearanceId}
 *   场景/道具 → 没图才出 {assetId}
 * 之前只判断 a.image，等于「主图有了就整套跳过」，识别出来的子形象永远补不上图。
 * 每批上限 40 项（与 validateBatch 一致）。
 */
function batchMissingImages() {
  const e = episode.value
  if (!e) return
  const targets: Record<string, unknown>[] = []
  for (const a of episodeAssets.value) {
    if (a.kind === 'character') {
      for (const look of assetLooks(a)) {
        if (look.image) continue
        targets.push({ kind: 'image', episodeId: e.id, assetId: a.id, appearanceId: look.id })
      }
      continue
    }
    if (!a.image) targets.push({ kind: 'image', episodeId: e.id, assetId: a.id })
  }
  if (!targets.length) {
    toast(t('本集资产都有形象了'))
    return
  }
  // 【2026-11-24 用户要求：有多少就生成多少】原来这里 slice(0,40)，
  // 资产一多就被静默截断、要反复点。现在整批提交，上限由后端
  // batchTargetLimit(200) 兜底，超出才提示分批。
  const batch = targets.slice(0, BATCH_LIMIT)
  const extra = targets.length - batch.length
  void runJob(
    'batch',
    // parallel：后端用协程同时出图，有多少张就同时起多少（不再固定 4/6 路）。
    // 以前漏了这个开关，20 张资产图要串行跑十几分钟，用户体感等同卡死。
    // 只有 1 项目标时后端会自动退回串行，这里不用判断。
    { targets: batch, parallel: true, ...(assetImageModelValue.value ? { model: assetImageModelValue.value } : {}) },
    extra > 0
      ? t('本批已生成 {0} 项，还剩 {1} 项，可再点一次继续', batch.length, extra)
      : t('批量形象生成完成'),
  )
}

/**
 * 角色造型列表，对齐原版 appearance-core.js::appearances(a)：
 * 没有 appearances 数组时兜底一档「初始造型」（用资产顶层字段合成）。
 */
function assetLooks(a: Asset): Array<{ id: string; name: string; image: string }> {
  if (a.appearances?.length) {
    return a.appearances.map((l) => ({ id: l.id, name: l.name, image: l.image || '' }))
  }
  return [{ id: 'initial', name: '初始造型', image: a.image || '' }]
}

/** 本集资产卡上的操作，对应 assetCard(a, p.id) 的 data-action ---------- */

/** 更新项目内资产字段并同步 store（后端返回整份项目，revision 一起前进） */
async function patchProjectAsset(asset: Asset, patch: Record<string, unknown>) {
  const p = project.value
  if (!p) return
  try {
    store.current = await patchAsset(p.id, asset.id, p.revision, patch)
    toast(t('资产已保存'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败', true)
  }
}

/** 资产卡的 emit 只带 id，这里统一回查项目里的资产对象 */
function assetById(id: string): Asset | undefined {
  return (project.value?.assets as Asset[] | undefined)?.find((a) => a.id === id)
}

/**
 * 从全局素材库拉资产加入本集。
 *
 * 背景：资产中心新建的角色/场景/道具只存在 library 表；项目内这一页原先只有
 * 「管理资产」（跳到资产中心）和「从剧本识别资产」，没有任何「把库里已有的拿进来」
 * 的入口，用户在别的剧本里就永远加不进去（2026-11-19 反馈）。
 *
 * 复制语义：POST /projects/:id/assets {copyId} 会在项目里新建一份（新 id），
 * 库里的原件不动 —— 同一个角色可以进多个剧本，各自改各自的。
 */
async function addAssetsFromLibrary() {
  const p = project.value
  const e = episode.value
  if (!p || !e) return
  let entries: LibraryEntry[] = []
  try {
    // 全局库与项目资产混在同一个列表里（全局库在前），分页拉到底再筛
    for (let offset = 0; offset < 2000; offset += 200) {
      const page = await listLibraryAssets({ limit: 200, offset })
      entries = entries.concat(page)
      if (page.length < 200) break
    }
  } catch (err) {
    toast(err instanceof Error ? err.message : t('读取素材库失败'), true)
    return
  }
  const library = entries.filter((e) => !e.projectId && !e.asset.archived)
  if (!library.length) {
    await alertDialog(t('素材库里还没有资产。先去「管理资产」新建角色、场景或道具，再回来添加。'))
    return
  }
  const picked = await openDialogAsync<string[]>(t('从素材库添加'), (finish) =>
    h(LibraryPicker, {
      entries: library,
      onDone: (ids: string[]) => finish(ids),
      onCancel: () => finish(null),
    }),
  )
  if (!picked?.length) return
  if (busy.value || project.value?.id !== p.id || episode.value?.id !== e.id) return
  busy.value = true
  try {
    let latest = project.value
    if (!latest) throw new Error(t('项目已关闭'))
    let rev = latest.revision
    for (const copyId of picked) {
      // 每次都用上一次返回的 revision：后端按 revision 做乐观锁，连加会被拒
      latest = await addAsset(latest.id, rev, { copyId, episodeId: e.id })
      rev = latest.revision
    }
    store.current = latest
    toast(fmt('已加入 {0} 项资产', picked.length))
  } catch (err) {
    toast(err instanceof Error ? err.message : t('添加资产失败'), true)
  } finally {
    busy.value = false
  }
}

/**
 * 删除项目内资产（DELETE /projects/:id/assets/:aid）。
 *
 * 与封面左上角那颗「×」不是一件事：
 *   - 「×」走 POST .../remove，只把资产移出**当前这一集**，资产还在项目里、可恢复；
 *   - 这颗是把资产从整个项目拿掉，后端会连带清掉所有镜头参考、换装选择、
 *     配音说话人、出场安排和画布卡片。
 *
 * 确认框必须把「会影响哪些地方」讲明白：用户往往是在某一集里看到这个角色
 * 才点删除的，不知道别的分集也在用。
 *
 * confirm=false 只给资产弹窗内部用：那里已经有自己的内联二次确认，
 * 再弹一次全局 dialog 会把用户正开着的资产弹窗整个顶掉。
 */
async function deleteProjectAsset(id: string, opts: { confirm?: boolean } = {}) {
  const p = project.value
  const asset = assetById(id)
  if (!p || !asset) return
  if (opts.confirm !== false) {
    // 统计有多少集在用它 —— 这个数字是用户判断「要不要删」的唯一依据
    const usedEpisodes = p.episodes.filter((e) => (e.assetIds || []).includes(asset.id)).length
    const where = usedEpisodes > 1 ? t('（本剧共 {0} 集在用）', usedEpisodes) : ''
    const ok = await confirmDialog(
      t(
        '将永久删除「{0}」{1}，并从整个项目移除，删除后不可恢复（可从项目修订历史找回）。引用它的镜头参考、换装选择、配音说话人会一并清理。',
        asset.name,
        where,
      ),
      { title: t('删除资产'), confirmText: t('删除'), danger: true },
    )
    if (!ok) return
  }
  if (busy.value) return
  busy.value = true
  try {
    // revision 现取：弹窗是长生命周期快照，用它捕获的那份会 409
    const cur = project.value
    if (!cur) throw new Error(t('项目已关闭'))
    const updated = await deleteAsset(cur.id, asset.id, cur.revision)
    store.current = updated
    // 资产已经不在项目里了，弹窗还挂着它的话，里面每个按钮都会 404
    closeDialog()
    toast(t('资产已删除'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '删除失败', true)
  } finally {
    busy.value = false
  }
}

/** am-manage / am-edit / am-versions / am-character-voice：统一走完整形象管理弹窗（openManager）。 */

/** generate-image：单个资产「生成」/「重绘」 */
async function generateAssetImage(id: string) {
  const asset = assetById(id)
  const e = episode.value
  if (!asset || !e) return
  if (jobRunning.value) return
  await runJob('image', {
    episodeId: e.id,
    assetId: asset.id,
    ...(assetImageModelValue.value ? { model: assetImageModelValue.value } : {}),
  }, asset.image ? '形象已重绘' : '形象已生成')
}

/** upload-asset：上传图片后写回 image。
 *  输入框用 JS 临时创建而不是写进模板——模板里多一个 <input> 就会让
 *  main.stage-2.work-content 多一个兄弟节点，结构比对会直接报错位。 */
function askAssetImage(id: string) {
  const asset = assetById(id)
  if (!asset) return
  const input = document.createElement('input')
  input.type = 'file'
  input.accept = 'image/*'
  input.addEventListener('change', () => {
    const file = input.files?.[0]
    if (file) void uploadAssetImage(asset, file)
  })
  input.click()
}

async function uploadAssetImage(asset: Asset, file: File) {
  try {
    const upload = await uploadMedia('image', file)
    await patchProjectAsset(asset, { image: upload.url })
    toast(t('图片已更新'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '上传图片失败', true)
  }
}

/** 资产弹窗：mode=detail 编辑（左右两栏详情），mode=manage 形象管理（单栏）。 */
function openAssetDialog(id: string, mode: 'detail' | 'manage', focusSound = false) {
  const asset = assetById(id)
  if (!asset) return
  const p = project.value
  if (!p) return
  const voice = asset.kind === 'voice'
  // 对齐原版 am-manage：只有音色资产才走单栏 legacyShow()。
  // 角色/场景/道具的「形象管理」和卡片编辑一样打开左右两栏 show()。
  // 之前 manage 固定走单栏，才出现「形象管理和原项目布局都不一样」。
  if (voice) mode = 'manage'
  else if (mode === 'manage') mode = 'detail'
  const title =
    mode === 'detail'
      ? `${asset.kind === 'character' ? '角色 · ' : asset.kind === 'scene' ? '场景 · ' : '道具 · '}${asset.name}`
      : `${asset.name} · ${voice ? t('声音素材') : t('形象管理')}`
  openDialog(
    title,
    h(AssetManagerDialog, {
      asset,
      mode,
      focusSound,
      referenceGeneration: true,
      // 项目内资产走 PATCH /projects/:id/assets/:aid（返回整个 project），
      // 从返回的 project 里取回更新后的 asset。
      //
      // ⚠ revision 必须每次现取 store.current.revision，不能用上面那个 `p` 快照。
      // 2026-11-16 用户报的「编辑弹窗里点一次子形象，之后就点不动了」就是这个：
      // openAssetDialog 捕获了打开那一刻的 p，它的 revision 在第一笔 PATCH 成功、
      // 后端把 revision+1 之后就过期了。弹窗是长生命周期的，里面每个操作
      // （切造型 / 上传图 / 改描述 / 设为当前图）都复用同一份 patchFn ⇒
      // 第二笔起全部撞 409「项目已被修改」，run() 把错误 toast 出来、
      // busy 复位，用户看到的就是「点了没反应，得关掉重开」。
      patchFn: async (patch: Record<string, unknown>) => {
        const cur = project.value
        if (!cur) throw new Error(t('项目已关闭'))
        const updated = await patchAsset(cur.id, asset.id, cur.revision, patch)
        const next = updated.assets.find((a) => a.id === asset.id)
        if (!next) throw new Error('资产不存在')
        // 就地合并：弹窗拿的是打开时的 asset 引用，只替换 store.current 的话
        // 弹窗会继续渲染旧快照——表现为「改了不生效，关掉重开才看到」。
        Object.assign(asset, next)
        store.current = updated
        const after = store.current.assets.find((a) => a.id === asset.id)
        if (after && after !== asset) Object.assign(after, next)
        return next
      },
      // 弹窗内直接提交生图/编辑图任务（原版 queueImage）
      // runJob 现在返回 boolean（成功与否），这里只关心副作用，显式丢掉返回值
      jobFn: async (kind, input, doneMsg, confirm) => {
        const model = (kind === 'image' || kind === 'batch') && input.model === undefined && assetImageModelValue.value
          ? { model: assetImageModelValue.value }
          : {}
        const ok = await runJob(kind, { assetId: asset.id, ...input, ...model }, doneMsg, confirm)
        // 任务成功后 store 已经重新拉过项目，但弹窗拿的是**打开时那个 asset 引用**。
        // 不合并回去，「AI 识别子图」跑完、卡片换新图了，弹窗里仍旧是旧图，
        // 用户会以为按钮没生效又连点。合并时按 id 找回同一份数据。
        if (!ok) return false as const
        const fresh = project.value?.assets?.find((a) => a.id === asset.id)
        if (fresh && fresh !== asset) Object.assign(asset, fresh)
      },
      onUpdated: (a: Asset) => {
        // 双保险：弹窗内部若先做了本地写回，这里把最新值合并回同一个引用。
        Object.assign(asset, a)
      },
      // 弹窗底部的「删除这个资产」。弹窗内部已有自己的内联二次确认，
      // 所以这里走 confirm:false，避免再弹一次全局 dialog 把资产弹窗顶掉。
      deleteFn: () => deleteProjectAsset(asset.id, { confirm: false }),
    }),
  )
}

/** 合成视频：render 任务（后端校验每镜都须有视频） */
async function renderAction() {
  const e = episode.value
  if (!e) return
  await runJob('render', { episodeId: e.id }, '视频已合成')
}

/**
 * 逐集模式：AI 续写下一集。
 *
 * 手动「添加下一集」要求用户自己粘贴整集正文，逐集长剧写到第 5 集往后基本就卡住了：
 * 人得先想清楚上一集留了什么钩子、这一集怎么接，比直接写小说还累。
 * 这里把「承接已有剧情 + 写出下一集」交给模型，用户只需要给一句创作方向
 * （可以留空，留空就由模型按上文自己找落点）。
 *
 * 与「重新生成大纲」的关键区别：**不动已有分集**。大纲是整批重写，
 * 续写只在末尾补一集，前面已定稿的正文一个字都不会变。
 */
async function aiNextEpisode() {
  const p = project.value
  if (!p) return
  if (p.creationMode === 'whole') {
    toast(t('整剧模式不支持追加分集，请使用逐集模式'), true)
    return
  }
  // 续写必须有上文：一集都没有，模型只能凭空编人物关系。
  const written = p.episodes.filter((e) => (e.script || '').trim())
  if (written.length === 0) {
    toast(t('请先写好一集的剧本，AI 才能接着写下一集'), true)
    return
  }
  const values = await formDialog(
    t('AI 续写下一集'),
    [
      {
        name: 'direction',
        label: t('本集创作方向（可留空）'),
        type: 'textarea',
        rows: 6,
        maxlength: 2000,
        placeholder: t('例如：让主角发现账簿被人改过，结尾停在太监来传旨。留空则由 AI 按上文自行推进'),
      },
    ],
    {
      intro: t('AI 会读取已写好的 {0} 集剧情，接着最后留下的事写第 {1} 集；不会改动已有分集。', written.length, p.episodes.length + 1),
      submitText: t('开始续写'),
    },
  )
  if (!values) return
  const before = new Set(p.episodes.map((e) => e.id))
  const ok = await runJob(
    'next-episode',
    {
      episodeId: p.episodes[p.episodes.length - 1]?.id || '',
      totalEpisodes: Math.max(p.episodeCount || 0, p.episodes.length + 1),
      direction: (values.direction || '').trim(),
    },
    t('下一集已生成'),
  )
  if (!ok) return
  // 落到新集上：AI 可能补的是末尾的空占位，也可能是新增的一条，两种都要能选中。
  const fresh = store.current
  if (!fresh) return
  const added = fresh.episodes.find((e) => !before.has(e.id)) ||
    fresh.episodes[fresh.episodes.length - 1]
  if (added) {
    episodeId.value = added.id
    linkStage(1, added.id)
  }
}

/**
 * 逐集模式：追加下一集（手动填写）。
 *
 * 原来只弹一个「分集名称」，script 写死传空串，结果两头都错：
 *   1. 后端 AddEpisode 对非原版剧本走 apperr.Text(script,"剧本",50000,true)，
 *      空串必然报「剧本不能为空，且不能超过 50000 个字符」——点了就报错；
 *   2. 就算放行，加出来的分集只有标题，正文没有入口，用户不知道去哪写。
 * 现在把正文一起收（必填、上限 5 万字，和后端校验对齐），
 * 加完自动切到新分集并停在「剧本」阶段，接着就能往下写。
 */
async function addNextEpisode() {
  const p = project.value
  if (!p) return
  // 整剧模式不允许追加分集：整部剧是一次性规划出来的，加一集会打乱
  // AI 已经写好的集间因果，资产识别也是按整部剧算的（加集就要整体重识别）。
  // 按钮在模板里已经隐藏，这里是函数级兜底（防止别处调用绕过去）。
  if (p.creationMode === 'whole') {
    toast(t('整剧模式不支持追加分集，请使用逐集模式'), true)
    return
  }
  const isOriginal = p.inputMode === 'script'
  const values = await formDialog(
    t('添加下一集'),
    [
      {
        name: 'title',
        label: t('分集名称'),
        type: 'text',
        value: t('第 {0} 集', p.episodes.length + 1),
        maxlength: 80,
        required: true,
      },
      {
        name: 'script',
        label: isOriginal ? t('原文') : t('本集剧本'),
        type: 'textarea',
        maxlength: 50000,
        required: true,
        rows: 14,
        placeholder: t('粘贴下一集剧本，可参考已有角色与场景保持故事连贯'),
      },
    ],
    { submitText: t('添加下一集') },
  )
  if (!values) return
  const title = (values.title || '').trim()
  const script = (values.script || '').trim()
  if (!script) {
    toast(t('剧本不能为空，且不能超过 50000 个字符'), true)
    return
  }
  busy.value = true
  try {
    const updated = await addEpisode(p.id, p.revision, { title, script })
    store.current = updated
    const created = updated.episodes[updated.episodes.length - 1]
    toast(t('已添加分集'))
    if (created) {
      // 新分集是空的，直接带过去写剧本；不跳的话人还停在上一集，会以为没加成功
      episodeId.value = created.id
      linkStage(1, created.id)
    }
  } catch (err) {
    toast(err instanceof Error ? err.message : '添加分集失败', true)
  } finally {
    busy.value = false
  }
}

async function renameEpisode(ep: Episode) {
  const p = project.value
  if (!p) return
  const title = await promptDialog(t('分集名称'), ep.title)
  if (!title || title === ep.title) return
  busy.value = true
  try {
    const updated = await patchEpisode(p.id, ep.id, p.revision, { title })
    store.current = updated
  } catch (err) {
    toast(err instanceof Error ? err.message : '重命名失败', true)
  } finally {
    busy.value = false
  }
}

// ---------- 工作台工具（对应 workflowTools.workspace()）----------

/**
 * 分集管理：对齐原 workflow-ui.js episodeManager()。
 *
 * 原版点「分集管理」是弹出一个管理面板（重命名 / 复制 / 上移 / 下移 / 删除 +
 * 修订历史），不是把左侧分集栏展开。之前的实现只做了 railCollapsed=false，
 * 而左侧栏又要求 stage>0 才渲染，所以在故事大纲页点它完全没反应。
 */
function manageEpisodes() {
  // 整剧模式不提供分集管理：集数由整剧规划决定，随手删一集/挪一集会
  // 让后面所有分集的镜头与资产对不上（详见 canManageEpisodes 的说明）。
  if (project.value?.creationMode === 'whole') {
    toast(t('整剧模式不支持分集管理，请使用逐集模式'), true)
    return
  }
  renderEpisodeManager()
}

/**
 * 是否显示/允许「分集管理」。
 *
 * 整剧模式藏起来，逐集模式与画布模式保留：
 *   - 整剧模式：AI 一次规划 N 集，集数与集间因果是整体的，增删改分集会破坏它；
 *     资产识别也是按整部剧做的，集数一变就得整体重来；
 *   - 逐集模式：本来就是用户一集一集往下加，重命名/排序/删除都是正常操作；
 *   - 画布模式：用户自己搭节点，分集顺序也要能调。
 */
const canManageEpisodes = computed(() => project.value?.creationMode !== 'whole')

function managerButton(label: string, onClick: () => void, disabled = false, variant = 'btn small') {
  return h('button', { class: variant, type: 'button', disabled, onClick }, label)
}

/** openDialog 接的是静态 VNode，所以每次操作完都重建一遍弹窗，列表才会刷新。 */
function renderEpisodeManager() {
  const p = project.value
  if (!p) return
  const rows = p.episodes.map((e, i) =>
    h('section', { class: 'tm-episode-row', key: e.id }, [
      h('div', { class: 'spacer' }, [
        h('strong', {}, fmt('第 {0} 集 · {1}', i + 1, e.title)),
        h('small', {}, fmt('{0} 个镜头 · {1} 字', e.shots?.length || 0, (e.script || '').length)),
      ]),
      h('div', { class: 'actions' }, [
        managerButton(t('重命名'), () => void managerRename(e)),
        managerButton(t('复制'), () => void managerAct(e, 'duplicate')),
        managerButton(t('上移'), () => void managerAct(e, 'move', -1), i === 0),
        managerButton(t('下移'), () => void managerAct(e, 'move', 1), i === p.episodes.length - 1),
        managerButton(t('删除'), () => void managerAct(e, 'remove'), p.episodes.length === 1),
      ]),
    ]),
  )
  // 一集都没有时不渲染空容器：那时候只留「添加分集」和说明，
  // 否则弹窗里是一片空白，看起来像加载失败。
  if (!rows.length) {
    rows.push(h('p', { class: 'dialog-message' }, t('还没有分集：先按需要的集数添加分集位，再生成故事大纲。')))
  }
  openDialog(
    t('分集管理'),
    h('div', {}, [
      h('p', { class: 'dialog-message' }, t('可先添加分集位，再生成故事大纲（每集按单集时长规划）；也可复制、调整顺序或删除。删除后可从项目修订历史恢复，至少保留一集。')),
      h('div', { class: 'tm-episode-manager' }, rows),
      h('div', { class: 'dialog-footer' }, [
        managerButton(t('＋ 添加分集'), () => void managerAddEpisodes(), p.episodes.length >= 120),
        managerButton(t('修订历史'), () => {
          closeDialog()
          void revisionHistory()
        }),
        managerButton(t('完成'), () => closeDialog(), false, 'btn primary'),
      ]),
    ]),
  )
}

/**
 * 分集管理里补分集位。
 *
 * 之前唯一的入口是左侧栏「＋ 添加下一集」，它要求先确认大纲、还必须当场填
 * 完整剧本 —— 用户想「先定 10 集，再生成大纲」这条路是断的。这里只补集数，
 * 标题按序号顺延，剧本留到剧本阶段写。
 */
async function managerAddEpisodes() {
  const p = project.value
  if (!p) return
  if (p.creationMode === 'whole') {
    toast(t('整剧模式不支持追加分集，请使用逐集模式'), true)
    return
  }
  const room = 120 - p.episodes.length
  if (room <= 0) {
    toast(t('每个项目最多 120 集'), true)
    return
  }
  const values = await formDialog(
    t('添加分集'),
    [
      {
        name: 'count',
        label: t('添加数量'),
        type: 'number',
        value: 1,
        min: 1,
        max: room,
        required: true,
      },
    ],
    {
      intro: fmt(
        '当前 {0} 集，计划集数 {1} 集。新分集按「第 N 集」顺延命名，剧本可以稍后再写；生成故事大纲时会按集数规划，每集 {2}。',
        p.episodes.length,
        p.episodeCount,
        durationLabel(p.duration),
      ),
      submitText: t('添加'),
    },
  )
  if (!values) return
  const n = Math.round(Number(values.count))
  if (!Number.isInteger(n) || n < 1 || n > room) {
    toast(fmt('添加数量请填写 1–{0} 的整数。', room), true)
    renderEpisodeManager()
    return
  }
  busy.value = true
  try {
    const updated = await addEpisode(p.id, p.revision, { count: n })
    store.current = updated
    toast(fmt('已添加 {0} 集', n))
  } catch (err) {
    toast(err instanceof Error ? err.message : '添加分集失败', true)
  } finally {
    busy.value = false
    renderEpisodeManager()
  }
}

async function managerRename(ep: Episode) {
  await renameEpisode(ep)
  renderEpisodeManager()
}

async function managerAct(ep: Episode, action: 'duplicate' | 'move' | 'remove', direction = 0) {
  const p = project.value
  if (!p) return
  if (action === 'remove' && !(await confirmDialog(fmt('确定删除「{0}」吗？', ep.title)))) {
    renderEpisodeManager()
    return
  }
  busy.value = true
  try {
    const updated = await episodeAction(p.id, p.revision, {
      episodeId: ep.id,
      action,
      ...(action === 'move' ? { direction } : {}),
    })
    store.current = updated
    if (action === 'remove' && episodeId.value === ep.id) {
      // 删掉的正是当前集：把选中集顺延到第一集，避免 URL 里挂着已不存在的 id
      episodeId.value = updated.episodes[0]?.id || ''
      if (stage.value > 0) linkStage(stage.value, episodeId.value)
    }
    if (action === 'duplicate') toast(t('已复制分集'))
    if (action === 'remove') toast(t('已删除分集'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '操作失败', true)
  } finally {
    busy.value = false
    renderEpisodeManager()
  }
}

/**
 * 项目配置。
 *
 * 以前这里只问「项目名称 + 画面比例」两项，用户的原话是「就改个名字，一点用都没有」——
 * 因为这两项里只有比例会进提示词，名称纯粹是列表标题。
 * 现在把**真正会写进提示词 / 影响出片**的字段都放出来：
 *   - 画风 style     → 每次出图/出视频都拼成「画风：X。」（provider/prompt.go:836、1165、2033）
 *   - 画面比例 ratio → 「画面比例 16:9。」，直接改输出尺寸
 *   - 单集时长 duration → 大纲按它规划分集节奏
 *   - 语言 language  → 剧本/台词/字幕的语言口径
 * 名称仍然保留（列表里要认得出是哪个项目），但它不是重点，放在最后。
 */
async function projectSettings() {
  const p = project.value
  if (!p) return
  const styles: Array<[string, string]> = [
    ['2D 精致国漫', '2D 精致国漫'],
    ['2D 国漫', '2D 国漫'],
    ['3D 写实', '3D 写实'],
    ['真人实拍质感', '真人实拍质感'],
    ['水墨国风', '水墨国风'],
    ['赛博朋克', '赛博朋克'],
  ]
  // 库里可能有不在候选里的自定义画风，补一项进去，别把用户已有值悄悄改掉。
  if (p.style && !styles.some(([v]) => v === p.style)) styles.unshift([p.style, p.style])
  const ratios: Array<[string, string]> = [
    ['16:9', '16:9 · 横屏（抖音/快手以外的主流平台）'],
    ['9:16', '9:16 · 竖屏（抖音/快手/视频号）'],
    ['1:1', '1:1 · 方形'],
  ]
  const langs: Array<[string, string]> = [
    ['自动', '自动（按剧本判断）'],
    ['中文', '中文'],
    ['英文', '英文'],
  ]
  const textModels: Array<[string, string]> = [
    ['', t('跟随套餐默认模型')],
    ...storyTextModels.value.map((model): [string, string] => [model, modelLabel('text', model)]),
  ]
  if (p.textModel && !textModels.some(([model]) => model === p.textModel)) {
    textModels.push([p.textModel, t('{0}（当前不可用）', modelLabel('text', p.textModel))])
  }
  const values = await formDialog(
    t('项目配置'),
    [
      {
        name: 'textModel',
        label: t('文本模型（用于大纲、剧本、资产识别和分镜）'),
        type: 'select',
        value: p.textModel || '',
        options: textModels,
      },
      {
        name: 'style',
        label: t('画风（每次出图 / 出视频都会写进提示词）'),
        type: 'select',
        value: p.style || '2D 精致国漫',
        options: styles,
      },
      {
        name: 'ratio',
        label: t('画面比例（决定输出尺寸，改完要重新生成才生效）'),
        type: 'select',
        value: p.ratio || '16:9',
        options: ratios,
      },
      {
        name: 'duration',
        label: t('单集时长（秒，大纲按它规划节奏）'),
        type: 'number',
        value: String(p.duration || 60),
        min: 15,
        max: 600,
      },
      {
        name: 'language',
        label: t('语言（剧本 / 台词 / 字幕）'),
        type: 'select',
        value: p.language || '自动',
        options: langs,
      },
      { name: 'title', label: t('项目名称（只影响列表显示）'), type: 'text', value: p.title },
    ],
    { submitText: t('保存') },
  )
  if (!values) return
  busy.value = true
  try {
    await store.save({
      style: values.style,
      ratio: values.ratio,
      duration: Number(values.duration) || p.duration,
      language: values.language,
      ...(values.textModel !== (p.textModel || '') ? { textModel: values.textModel } : {}),
      ...(values.title.trim() ? { title: values.title.trim() } : {}),
    })
    const changedVisual = values.style !== p.style || values.ratio !== p.ratio
    toast(
      changedVisual
        ? t('项目配置已保存。画风/比例只影响之后新生成的内容，已出的图与视频不会自动重做')
        : t('项目配置已保存'),
    )
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败，请稍后重试', true)
  } finally {
    busy.value = false
  }
}

/** 修订历史：对齐原 app.js project-history —— version-item 列表 + 每条「恢复」。 */
async function revisionHistory() {
  const p = project.value
  if (!p) return
  let versions: { version: number; createdAt: string }[] = []
  try {
    versions = await fetchHistory(p.id)
  } catch (err) {
    toast(err instanceof Error ? err.message : '获取修订历史失败', true)
    return
  }
  openDialog(
    t('项目修订历史'),
    h('div', {}, [
      h('p', { class: 'dialog-message' }, t('恢复会把项目整体切换到对应版本，当前内容也会记录为新修订。素材文件保留。')),
      ...(versions.length
        ? versions.map((v) =>
            h('div', { class: 'version-item', key: v.version }, [
              h('div', { class: 'spacer' }, [
                t('修订 {0}', v.version),
                h('br'),
                h('small', {}, new Date(v.createdAt).toLocaleString()),
              ]),
              h(
                'button',
                {
                  class: 'btn small',
                  type: 'button',
                  onClick: async () => {
                    if (
                      !(await confirmDialog(t('恢复到修订 {0}？当前项目会先保存为历史修订。', v.version), {
                        title: t('恢复项目版本'),
                      }))
                    )
                      return
                    try {
                      const updated = await restoreProject(p.id, { revision: p.revision, version: v.version })
                      store.current = updated
                      closeDialog()
                      toast(t('项目版本已恢复'))
                    } catch (err2) {
                      toast(err2 instanceof Error ? err2.message : '恢复失败', true)
                    }
                  },
                },
                t('恢复'),
              ),
            ]),
          )
        : [h('p', { class: 'dialog-message' }, t('还没有历史修订。'))]),
    ]),
  )
}

/** 导出资料：下载 JSON 备份（text-backup 可再导入）。 */
function downloadExport(format: string) {
  const p = project.value
  if (!p) return
  window.location.href = exportUrl(p.id, format, stage.value >= 1 ? episode.value?.id : undefined)
}

onMounted(() => {
  syncFromRoute()
  void load()
  void refreshActiveJob()
  // SSE 重连成功时对齐一次横幅：后端重启/代理断开会清空 active 快照，
  // 空快照不会触发 onJobEvent，旧横幅（甚至已中断的任务）会一直挂着。
  watch(
    () => jobStream.status,
    (s, prev) => {
      if (s === 'open' && prev && prev !== 'open') {
        void refreshActiveJob().then(() => {
          // 断线期间任务已结束，终态事件永远收不到：waitJob 会一直挂着，
          // 界面表现为「生成中」卡死。这里以「快照里没有进行中任务」为准收尾。
          if (jobRunning.value && !activeJob.value) {
            jobRunning.value = false
            busy.value = false
            scheduleSilentRefresh()
          }
        })
      }
    },
  )
  // SSE 增量同步横幅：只关注本项目的任务（对应原 activeJob(p.id)）。
  offJobEvent = onJobEvent((job) => {
    if (job.projectId !== props.id) return
    if (job.status === 'queued' || job.status === 'running') {
      activeJob.value = job
      return
    }
    if (activeJob.value?.id === job.id) activeJob.value = null
    // SSE 只推「任务状态」，不推项目内容。用户切走页面再回来时，runJob 里的
    // waitJob 已随组件销毁而丢失，分镜/资产虽然已落库，界面却还是旧快照，
    // 只能手动刷新才看得到。这里在任务进入终态时静默回拉一次（事件驱动，不是轮询）。
    if (job.status === 'completed' || job.status === 'failed' || job.status === 'cancelled') {
      scheduleSilentRefresh()
    }
  })
})

watch(
  () => props.id,
  () => {
    syncFromRoute()
    void load()
  },
)

watch(
  () => [route.params.stage, route.query.episode],
  () => {
    syncFromRoute()
    // 画布项目的第 0/1/2 阶段在画布模式里不存在。首屏由 load() 拦，
    // 但同一组件内直接改 URL（手改地址栏、外链跳转）不会重新 mount，
    // load() 不会跑 —— 这里补一道，否则会渲染出空的大纲/剧本/资产页。
    if (isCanvasProject(store.current) && stage.value < 3) {
      void router.replace({ name: 'canvas', params: { id: props.id } })
    }
  },
)

watch(
  [() => episode.value?.id, () => episode.value?.script],
  ([id, script], [previousId]) => {
    scriptDraft.value = script || ''
    if (id !== previousId) editingScript.value = false
  },
  { immediate: true },
)

// 横幅 SSE 订阅的退订句柄（对应原组件卸载即停轮询）
let offJobEvent: (() => void) | undefined
onScopeDispose(() => {
  offJobEvent?.()
  if (silentRefreshTimer) {
    clearTimeout(silentRefreshTimer)
    silentRefreshTimer = null
  }
})
</script>

<template>
  <div class="tago-workspace" :class="{ 'with-rail': railOpen }">
    <aside v-if="railOpen" class="episode-rail">
      <div class="rail-project">
        <h1 :title="project?.title">{{ project?.title }}</h1>
        <button class="icon-btn" :aria-label="t('收起分集列表')" @click="railCollapsed = true">
          <AppIcon name="back" />
        </button>
        <small>{{ project?.style }} · {{ project?.episodes?.length || 0 }} 集</small>
      </div>

      <div
        v-for="(ep, i) in project?.episodes || []"
        :key="ep.id"
        class="episode-row"
        :class="{ active: ep.id === episode?.id }"
      >
        <a href="#" @click.prevent="selectEpisode(ep.id)">{{ i + 1 }}. {{ ep.title }}</a>
        <button class="icon-btn" :aria-label="`重命名第${i + 1}集`" @click="renameEpisode(ep)">
          <AppIcon name="edit" />
        </button>
      </div>

      <template v-if="project?.creationMode === 'episodic'">
        <button
          class="add-episode is-ai"
          type="button"
          :disabled="busy || jobRunning"
          @click="aiNextEpisode"
        >
          {{ t('✦ AI 续写下一集') }}
        </button>
        <button
          class="add-episode"
          type="button"
          :disabled="busy || jobRunning"
          @click="addNextEpisode"
        >
          {{ t('＋ 添加下一集') }}
        </button>
      </template>
    </aside>

    <section class="workspace-main">
      <header class="workspace-bar">
        <button
          v-if="stage > 0 && !railOpen"
          class="icon-btn"
          :aria-label="t('展开分集列表')"
          @click="railCollapsed = false"
        >
          <AppIcon name="folder" />
        </button>

        <nav class="stage-nav" :aria-label="t('创作阶段')">
          <template v-for="(name, i) in stageNames" :key="name">
            <template v-if="!(project?.creationMode === 'canvas' && i < 3)">
              <a
                class="stage-btn"
                :class="{ active: stage === i }"
                href="#"
                @click.prevent="linkStage(i, episode?.id)"
              >
                <span class="number">{{ i + 1 }}</span>{{ name }}
              </a>
              <span v-if="i < 4" class="stage-separator">›››</span>
            </template>
          </template>
        </nav>

        <div class="workspace-actions">
          <!-- 画布只属于画布模式的项目：整剧 / 逐集项目的数据模型是 大纲→剧本→资产→镜头，
               后端创建时根本没有 canvas 图（project.go 只在 creationMode=canvas 时初始化
               p.Canvas），点进去只会是一张永远空白的画布，还会把用户带离工作台。
               曾经这个按钮不分模式一律渲染，等于「整剧/逐集也能进画布」的入口。 -->
          <button
            v-if="project?.creationMode === 'canvas'"
            class="btn small"
            type="button"
            @click="router.push(`/canvas/${project?.id}`)"
          >{{ t('返回画布') }}</button>
          <!-- 对应 workflowTools.workspace()：分集管理 + 导出资料，两个 .btn.small，顺序不能反。
               整剧模式没有「分集管理」：集数由整剧规划决定，不提供增删改入口。 -->
          <button
            v-if="canManageEpisodes"
            class="btn small"
            type="button"
            :disabled="archived"
            @click="manageEpisodes"
          >{{ t('分集管理') }}</button>
          <button class="btn small" type="button" @click="downloadExport('text-backup')">{{ t('导出资料') }}</button>
          <!-- 原项目是 `{0}管理资产` 这个翻译串里塞了 icon('assets')，排版上图标在文字【前面】：
               svg 左边距 1223 = 按钮内容盒左边界（按钮 1212 + padding 10 + border 1），
               所以写成「图标 + 管理资产」，不要写成图标在后。-->
          <button class="btn small" type="button" @click="router.push('/assets')"><AppIcon name="assets" />{{ t('管理资产') }}</button>
          <button class="icon-btn" type="button" :aria-label="t('项目配置')" :title="t('项目配置')" @click="projectSettings">
            <AppIcon name="settings" />
          </button>
          <button class="icon-btn" type="button" :aria-label="t('刷新')" :title="t('刷新')" @click="load">
            <AppIcon name="refresh" />
          </button>
        </div>
      </header>

      <!-- 原版 jobBanner(p)：本项目进行中任务的进度横幅 -->
      <div v-if="activeJob" class="job-banner" id="job-banner">
        <AppIcon name="refresh" class="spin" />
        <span>
          {{ jobNames[activeJob.kind] || activeJob.kind }} · {{ statusNames[activeJob.status] || activeJob.status }}
          <template v-if="activeJob.status === 'running'"> · {{ activeJob.progress }}%</template>
          <small v-for="(line, i) in bannerLines" :key="i" class="job-analysis-detail">{{ line }}</small>
          <!-- 典型耗时提示：让「等待中」有可感知的参照，不再像卡死 -->
          <small class="job-elapsed" data-job-elapsed>{{ jobHint }}</small>
        </span>
        <div class="progress-track">
          <span :style="{ width: `${activeJob.progress}%` }" />
        </div>
        <a href="/jobs" @click.prevent="router.push('/jobs')">{{ t('查看任务') }}</a>
        <button v-if="activeJob.cancelable !== false" class="btn ghost small" type="button" @click="cancelActiveJob">{{ t('取消') }}</button>
      </div>

      <main class="work-content" :class="`stage-${stage}`">
        <div v-if="project?.archived" class="notice">{{ t('项目已归档，请先恢复后编辑。') }}</div>

        <!-- ============ 0 故事大纲：对应 outlineView() ============ -->
        <template v-if="stage === 0">
          <section class="idea-summary">
            <details>
              <summary><strong>{{ t('你的创作想法') }}</strong><span>{{ t('展开') }}</span></summary>
              <p>{{ project?.prompt }}</p>
            </details>
            <p class="idea-preview">{{ project?.prompt }}</p>
          </section>

          <div v-if="project?.outlineConfirmed" class="notice success">
            {{ t('故事大纲与分集剧本已确认，可前往「剧本」阶段继续创作。') }}
          </div>

          <!-- 原项目 inputMode==='script' 时：剧本原文保持不变，可单独提炼故事概要。-->
          <div v-if="project?.inputMode === 'script'" class="notice">
            <p>{{ t('剧本原文保持不变；可单独提炼故事概要，供后续识别资产和生成分镜参考。') }}</p>
            <button
              class="btn primary"
              type="button"
              :disabled="busy || jobRunning || archived"
              @click="analyzeSummary"
            >
              {{ project?.outlineAnalysis ? t('重新提炼故事概要') : t('提炼故事概要') }}
            </button>
            <p v-if="outlineStale">{{ t('剧本已修改，请重新提炼故事概要。') }}</p>
          </div>

          <div class="work-section-title">
            <div>
              <h2>{{ t('故事概要') }}</h2>
              <p>{{ t('整体故事的核心走向') }}</p>
            </div>
            <div class="actions">
              <!-- 计划集数：生成大纲前就能定，不必「先生成一版再改」。
                   每集片长取项目单集时长，所以这里一起显示，避免再被当成总时长。
                   只在逐集模式出现：整剧模式是一整部作品，集数由故事长度决定。 -->
              <label
                v-if="!project?.outline && canSetEpisodeCount"
                class="episode-count-inline"
                :title="t('生成大纲时按这个集数规划，每集按单集时长生成')"
              >
                <span>{{ t('集数') }}</span>
                <input
                  v-model.number="outlineCount"
                  :aria-label="t('集数')"
                  type="number"
                  min="1"
                  max="120"
                  :disabled="busy || jobRunning || archived"
                  @change="commitOutlineCount"
                />
              </label>
              <button class="btn small" type="button" :disabled="busy || jobRunning || archived" @click="generateOutline">
                {{ project?.outline ? t('重新生成') : t('生成故事大纲') }}
              </button>
              <button class="btn small" type="button" :title="t('修订历史')" @click="revisionHistory">
                <AppIcon name="clock" />
              </button>
            </div>
          </div>

          <!-- 原项目是：`${p.outline ? 表单+分集剧本 : empty(开始生成故事大纲) → 生成故事大纲按钮, 'edit')}`
               没有大纲时整块编辑器都不渲染，只出一个 .empty 占位。-->
          <form v-if="project?.outline" id="save-outline" @submit.prevent="saveOutline">
            <textarea
              v-model="outlineDraft"
              class="editor outline-editor"
              :aria-label="t('故事概要')"
              :disabled="busy || project.archived"
            />
            <div class="editor-footer">
              <small>{{ outlineHint }}</small>
              <button class="btn small" type="submit" :disabled="busy || project.archived">{{ t('保存修改') }}</button>
            </div>
          </form>

          <template v-if="project?.outline">
            <div class="work-section-title episode-summaries-title">
              <div>
                <h2>{{ t('分集剧本') }}</h2>
                <p>{{ project.inputMode === 'script' ? t('仅按原文顺序分集，未做 AI 改编') : t('根据创作输入规划的每集剧本') }}</p>
              </div>
            </div>
            <div class="episode-summaries">
              <section v-for="(e, i) in project.episodes" :key="e.id">
                <span>{{ fmt('第 {0} 集', i + 1) }}</span>
                <h3>{{ e.title }}</h3>
                <label>{{ t('本集剧本') }}</label>
                <textarea readonly :aria-label="`第 ${i + 1}集剧本预览`">{{ e.script }}</textarea>
              </section>
            </div>
          </template>

          <div v-else class="empty">
            <AppIcon name="edit" />
            <h3>{{ t('开始生成故事大纲') }}</h3>
            <p>{{ t('根据创作输入，规划故事概要与分集剧本。') }}</p>
            <p class="dock-hint">
              <template v-if="canSetEpisodeCount">
                {{ fmt('将规划 {0} 集，每集 {1}；集数可在上方修改。', outlineCount || 1, durationLabel(project?.duration || 90)) }}
              </template>
              <template v-else>
                {{ fmt('整部作品一次规划完成：每集 {0}，按故事长度自动分集。', durationLabel(project?.duration || 90)) }}
              </template>
            </p>
            <button class="btn primary" type="button" :disabled="busy || jobRunning || archived" @click="generateOutline">
              {{ t('生成故事大纲') }}
            </button>
          </div>

          <div class="workflow-dock">
            <span>{{ project?.outlineConfirmed ? t('故事大纲与分集剧本已确认') : t('确认故事概要与分集剧本后继续') }}</span>
            <button
              class="btn dock-button"
              type="button"
              :disabled="!project?.outline || busy || project?.archived"
              @click="confirmOutline"
            >
              {{ t('下一步 · 剧本') }}
            </button>
          </div>
        </template>

        <!-- ============ 1 剧本：对应 scriptView() ============ -->
        <template v-else-if="stage === 1">
          <!-- 原项目返回的是平铺的三个兄弟节点（script-heading / script-tools / form），
               没有再包一层 div——多一层会改变 .work-content 的子节点下标和后续对齐。-->
          <template v-if="episode">
            <div class="script-heading">
              <h2>{{ t('剧本') }}</h2>
              <span>{{ fmt('共 {0} 字', (episode.script || '').length) }}</span>
            </div>
            <!-- .script-tools 的顺序照抄：workflowTools.script()（AI 剧本助手）→ 提示，
                 → 编辑剧本 → 导出剧本(.ghost，margin-left:auto 顶到右边）-->
            <div class="script-tools">
              <button class="btn small" type="button" :disabled="busy || jobRunning || archived" @click="rewriteAction">
                {{ t('AI 剧本助手') }}
              </button>
              <!-- workflowTools.script() 后面紧跟一个空的 .tm-text-drafts（AI 建议按钮容器），
                   没有建议时它就是个空 div，但位置要留着，否则 .script-tools 里后续节点的下标全错。-->
              <div class="tm-text-drafts" />
              <span>{{
                episode.scriptConfirmed ? t('当前集剧本已确认，编辑后需重新确认。') : t('请核对当前集剧本，然后进入角色、场景与道具。')
              }}</span>
              <button
                class="btn small"
                type="button"
                :disabled="busy || archived"
                @click="editingScript = !editingScript"
              >
                {{ editingScript ? t('收起编辑') : t('编辑剧本') }}
              </button>
              <!-- 原项目是 <a class="btn small ghost" href="?export?format=script" download> -->
              <a class="btn small ghost" :href="project ? exportUrl(project.id, 'script', episode.id) : '#'" download>{{ t('导出剧本') }}</a>
            </div>
            <form id="save-script" @submit.prevent="saveScript">
              <textarea
                v-model="scriptDraft"
                class="editor script"
                :aria-label="t('本集剧本')"
                :readonly="!editingScript"
                :disabled="busy || archived"
              />
              <div v-if="editingScript" class="editor-footer">
                <small>{{ t('修改后下游内容需要重新核对') }}</small>
                <button type="submit" class="btn small">{{ t('保存剧本') }}</button>
              </div>
            </form>
          </template>
          <div v-else class="empty">
            <AppIcon name="film" />
            <h3>{{ t('请先生成故事大纲') }}</h3>
            <p>{{ t('确认大纲后，开始逐集创作。') }}</p>
            <a class="btn" href="#" @click.prevent="linkStage(0)">{{ t('返回故事大纲') }}</a>
          </div>

          <div class="workflow-dock">
            <a class="btn dock-button" href="#" @click.prevent="linkStage(0, episode?.id)">{{ t('上一步') }}</a>
            <span>{{ t(scriptNeedsRecognition ? '进入下一步并开始识别角色、场景与道具' : '查看本集角色、场景与道具') }}</span>
            <button
              class="btn dock-button"
              type="button"
              :disabled="!project?.outlineConfirmed || !scriptDraft.trim() || busy || archived"
              @click="confirmScript"
            >
              {{ t(scriptNeedsRecognition ? '下一步 · 识别资产' : '下一步 · 本集资产') }}
            </button>
          </div>
        </template>

        <!-- ============ 2 角色、场景与道具：对应 assetsView() ============ -->
        <template v-else-if="stage === 2">
          <div class="work-section-title">
            <h2>{{ t('本集资产') }}</h2>
            <!-- 顺序：批量生成缺少的形象（云端版才有）→ 管理资产 → 从剧本识别资产 -->
            <div class="actions">
              <button
                class="btn small"
                type="button"
                :disabled="busy || jobRunning || archived || !imageReadyOn"
                @click="batchMissingImages"
              >
                {{ t('批量生成缺少的形象') }}
              </button>
              <button class="btn small" type="button" @click="router.push('/assets')">{{ t('管理资产') }}</button>
              <button
                class="btn small"
                type="button"
                :disabled="busy || archived"
                :title="t('从素材库把已经建好的角色、场景、道具复制进本集')"
                @click="addAssetsFromLibrary"
              >
                {{ t('从素材库添加') }}
              </button>
              <button
                class="btn small"
                type="button"
                :disabled="!episode?.scriptConfirmed || busy || jobRunning || archived"
                :title="!episode?.scriptConfirmed ? t('请先回到「剧本」步骤确认本集剧本') : undefined"
                @click="recognizeAssets"
              >
                {{ t('从剧本识别资产') }}
              </button>
            </div>
          </div>

          <section class="asset-image-settings" :aria-label="t('图片设置')">
            <div class="asset-image-settings-head">
              <div>
                <h3>{{ t('图片设置') }}</h3>
              </div>
              <span v-if="imageSettingsSaving" class="settings-saving">{{ t('保存中…') }}</span>
            </div>
            <div class="asset-image-settings-grid">
              <div class="asset-image-setting-group">
                <strong>{{ t('形象模板') }}</strong>
                <button class="btn small image-template-button" type="button" :disabled="busy || archived || imageSettingsSaving" @click="imageTemplatePicker = 'character'">
                  <span>{{ project?.characterTemplateName || t('选择形象模板') }}</span><span aria-hidden="true">›</span>
                </button>
              </div>
              <div class="asset-image-setting-group">
                <strong>{{ t('场景生图规则') }}</strong>
                <button class="btn small image-template-button" type="button" :disabled="busy || archived || imageSettingsSaving" @click="imageTemplatePicker = 'scene-rule'">
                  <span>{{ project?.sceneImageTemplateName || t('选择场景生图规则') }}</span><span aria-hidden="true">›</span>
                </button>
              </div>
              <label v-if="assetImageModelOptions.length" class="asset-image-setting-group">
                <strong>{{ t('生图模型') }}</strong>
                <select v-model="assetImageModelValue" :disabled="busy || archived || imageSettingsSaving" @change="saveAssetImageModel">
                  <option v-for="model in assetImageModelOptions" :key="model" :value="model">{{ modelLabel('image', model) }}</option>
                </select>
              </label>
            </div>
          </section>
          <CanvasTemplateDialog v-if="imageTemplatePicker" :key="imageTemplatePicker" :kind="imageTemplatePicker"
            :heading="imageTemplatePicker === 'character' ? '形象模板' : '场景生图规则'"
            :selected-id="imageTemplatePicker === 'character' ? project?.characterTemplateId : project?.sceneImageTemplateId"
            @close="imageTemplatePicker = undefined" @select="saveImageTemplate" />

          <div v-if="!episodeAssets.length" class="reference-empty">
            <h3>{{ t('从剧本识别资产') }}</h3>
            <p>{{ t('系统会基于当前集剧本识别出场角色、场景和关键道具，完成后可编辑和补充本集资产。') }}</p>
            <p v-if="!episode?.scriptConfirmed" class="dock-hint">{{ t('本集剧本尚未确认，请先回到「剧本」步骤确认。') }}</p>
            <button
              class="btn"
              type="button"
              :disabled="!episode?.scriptConfirmed || busy || jobRunning || archived"
              @click="recognizeAssets"
            >
              {{ t('从剧本识别资产') }}
            </button>
          </div>
          <template v-else>
            <!-- 原版用 Object.entries(kinds).map(...) 的 `group.length ? section : ''`，
                 空分组不渲染 —— 所以 v-for 必须放在 template 上，v-if 留在 section 上。
                 2026-11-20 改用 assetKinds：音色资产整条链路已下线，旧项目里残留的
                 voice 资产在镜头侧没有任何能做的事（卡片上连「声音素材」按钮都隐藏了），
                 再给它一个分组等于放一张点不动的空卡。历史音色仍可在「资产中心」看到并删除。 -->
            <template v-for="[key, label] in Object.entries(assetKinds)" :key="key">
              <section v-if="episodeAssets.filter((a) => a.kind === key).length" class="asset-group">
                <h3>{{ label }}资产 <span>{{ episodeAssets.filter((a) => a.kind === key).length }}</span></h3>
                <div class="asset-grid">
                  <AssetCard
                    v-for="a in episodeAssets.filter((x) => x.kind === key)"
                    :key="a.id"
                    :asset="a"
                    :project-id="project?.id || ''"
                    :current-project-id="project?.id || ''"
                    :deletable="!archived"
                    :sound-binding="!archived"
                    @edit="openAssetDialog($event, 'detail')"
                    @generate="generateAssetImage"
                    @upload="askAssetImage"
                    @versions="openAssetDialog($event, 'manage')"
                    @manage="openAssetDialog($event, 'manage')"
                    @voice="openAssetDialog($event, 'detail', true)"
                    @look="openAssetDialog($event, 'detail')"
                    @delete="deleteProjectAsset($event)"
                  />
                </div>
              </section>
            </template>
          </template>

          <!-- 原项目 workflowDock 的三个参数随「本集是否已识别资产」切换：
               message = 有资产 ? '确认本集资产后，前往镜头视频工作台。' : '当前需要从剧本识别资产，完成后可生成图片或上传素材。'
               next    = 有资产 ? '下一步 · 镜头视频' : '从剧本识别资产' -->
          <div class="workflow-dock">
            <a class="btn dock-button" href="#" @click.prevent="linkStage(1, episode?.id)">{{ t('上一步') }}</a>
            <span>{{
              !episode?.scriptConfirmed
                ? t('本集剧本尚未确认，请先点「上一步」确认剧本。')
                : episodeAssets.length
                  ? t('确认本集资产后，前往镜头视频工作台。')
                  : t('当前需要从剧本识别资产，完成后可生成图片或上传素材。')
            }}</span>
            <button
              class="btn dock-button"
              type="button"
              :disabled="!episode?.scriptConfirmed || busy || archived"
              @click="episodeAssets.length ? confirmAssets() : recognizeAssets()"
            >
              {{ episodeAssets.length ? t('下一步 · 镜头视频') : t('从剧本识别资产') }}
            </button>
          </div>
        </template>

        <!-- ============ 3 镜头视频：对应 shotsView() ============ -->
        <!-- shotsView() = dialogueCoverageNotice + shotEditor + dubbingTools.panel()，三者是平级兄弟。
             dialogueCoverageNotice 只在「对白覆盖率不足」时才出内容，当前数据下为空串；
             dubbingTools.panel() 在本集有镜头时**一定**渲染 section.dub-workbench（details 默认收起，
             但节点本身存在，缺了它 stage-3 就少一个兄弟节点）。 -->
        <template v-else-if="stage === 3">
          <template v-if="episode">
            <ShotWorkspace
              :project="project!"
              :episode="episode"
              :selected-id="editorShotId"
              :busy="busy"
              :cloud="isCloud"
              :ready="liveModeOn && videoReadyOn"
              :image-ready="imageReadyOn"
              @select="editorShotId = $event"
              @stage="linkStage($event, episode?.id)"
              @updated="store.current = $event"
              @job="runEditorJob"
              @dub="openDub"
              @profiles="openDubProfiles"
            />
            <DubWorkbench
              v-if="dubbingOn"
              ref="dubBench"
              :project="project!"
              :episode="episode"
              :busy="busy"
              :voice-ready="voiceReadyOn"
              :open="dubOpen"
              @updated="store.current = $event"
              @job="(kind, input, msg) => runJob(kind, input, msg)"
              @refresh="load"
            />
          </template>
          <div v-else class="empty">
            <AppIcon name="film" />
            <h3>{{ t('请先生成故事大纲') }}</h3>
            <p>{{ t('确认大纲后，开始逐集创作。') }}</p>
            <a class="btn" href="#" @click.prevent="linkStage(0)">{{ t('返回故事大纲') }}</a>
          </div>
        </template>

        <!-- ============ 4 字幕与高清 ============ -->
        <template v-else>
          <SubtitleEditor
            v-if="episode"
            :key="`${project!.id}:${episode.id}`"
            :project="project!"
            :episode="episode"
            :selected-id="editorShotId"
            :busy="busy"
            @select="editorShotId = $event"
            @updated="store.current = $event"
            @render="renderAction"
            @shots="linkStage(3, episode?.id)"
            @job="(kind, input, msg) => runJob(kind, input, msg)"
          />

          <div v-else class="empty">
            <AppIcon name="film" />
            <h3>{{ t('请先生成故事大纲') }}</h3>
            <p>{{ t('确认大纲后，开始逐集创作。') }}</p>
            <a class="btn" href="#" @click.prevent="linkStage(0)">{{ t('返回故事大纲') }}</a>
          </div>
        </template>
      </main>
    </section>
  </div>
</template>

<style scoped>
.work-content.stage-4 {
  max-width: none !important;
  width: 100%;
  min-width: 0;
  padding: 8px clamp(6px, 0.7vw, 12px) 32px;
}

.asset-image-settings {
  margin: 0 0 12px;
  padding: 8px 10px;
  border: 1px solid var(--border, #2d333c);
  border-radius: 10px;
  background: var(--panel, #17191f);
}
.asset-image-settings-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 6px;
}
.asset-image-settings h3 { margin: 0; font-size: 13px; }
.settings-saving { color: var(--accent, #8db9f5); font-size: 12px; white-space: nowrap; }
.asset-image-settings-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 185px), 1fr));
  gap: 6px 12px;
}
.asset-image-setting-group {
  display: grid;
  gap: 4px;
  min-width: 0;
  align-content: start;
}
.asset-image-setting-group strong { color: var(--text, #eef0f6); font-size: 12px; }
.asset-image-setting-group select { width: 100%; min-width: 0; min-height: 28px; padding: 3px 7px; font-size: 12px; }
.asset-image-setting-group .image-template-button { width: 100%; min-width: 0; min-height: 28px; justify-content: space-between; }
.image-template-button span:first-child { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }

/* 横幅进度条加宽：原版 100px 时 1% 只有 1px，进度在动也几乎看不出来，
   配合百分比数字一起才够直观。窄屏仍维持原尺寸。 */
.job-banner .progress-track {
  width: 180px;
}

@media (max-width: 720px) {
  .job-banner .progress-track {
    width: 80px;
  }
}

/* 进度条平滑过渡：后端进度心跳每 2s 推一次，直接跳变显得突兀，
   补一个比推送间隔略长的缓动，视觉上连续。 */
.job-banner .progress-track span {
  transition: width 1.8s cubic-bezier(0.22, 0.61, 0.36, 1);
}

/* 典型耗时提示：弱化显示，补足「等待中」的参照信息 */
.job-banner .job-elapsed {
  display: block;
  margin-top: 2px;
  font-size: 12px;
  opacity: 0.62;
}

/* 计划集数：和大纲按钮并排，高度对齐 .btn.small，不抢主按钮的视线 */
.episode-count-inline {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  color: var(--muted, rgba(0, 0, 0, 0.6));
}

.episode-count-inline input {
  width: 60px;
  height: 30px;
  padding: 0 6px;
  border: 1px solid var(--border, rgba(0, 0, 0, 0.16));
  border-radius: 8px;
  background: var(--panel, transparent);
  color: var(--text, inherit);
  font: inherit;
  text-align: center;
}
</style>
