<script setup lang="ts">
/**
 * 资产编辑弹窗（角色 / 场景 / 道具）。
 *
 * 布局按「形象选择 | 资料」两栏工作台组织，与原来的表单堆叠不同：
 *   左栏：形象选择（造型网格 / 单张场景图道具图）+ 新增子形象 + 图片历史
 *   右栏：角色资料（简介 + 五格资料 + 性格 + 标志）、形象描述、当前音色
 *
 * 两条硬约束：
 *  1. 资料、性格和标志用于常规生成。参考图生图由所选模式决定是否使用形象描述。
 *  2. **样式与结构对齐截图**：区块之间用细分隔线，动作按钮压在区块底部，
 *     没有值的字段用一行提示代替空白，用户一眼能看出缺什么。
 *
 * 所有写入统一走 doPatch：默认全局库 PATCH /assets/:id，项目工作台注入 patchFn。
 * 成功后 emit('updated', 最新资产)，视图把同一个对象就地合并，弹窗立刻看到新值。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { getAssetVoiceHistory, getJob, patchLibraryAsset, suggestAssetProfile, uploadMedia, useAssetVoiceHistory } from '@/api/workspace'
import type { QuoteResult } from '@/api/billing'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { waitJob } from '@/composables/useJobEvents'
import { toast } from '@/composables/toast'
import {
  speechVoicesForModel,
  speechModel,
  speechModelReady,
  storySpeechModels,
  isSeedAudioModel,
  seedAudioVoices,
  imageReferenceReady,
  liveMode,
  textReady,
  voiceReady,
  voiceDesignEnabled,
} from '@/config/studio'
import { voiceLabel } from '@/config/voices'
import type { Asset, AssetProfile, Appearance, ImageAnnotations as SceneAnnotations, VoiceHistoryEntry } from '@/types'
import ImageAnnotations from './canvas3/ImageAnnotations.vue'
import { t } from '@/i18n'

const props = withDefaults(
  defineProps<{
    asset: Asset
    /** detail=角色/场景/道具编辑；manage=声音素材（单栏） */
    mode?: 'detail' | 'manage'
    focusSound?: boolean
    /** 自定义 PATCH：默认走全局库；项目工作台注入走项目内资产接口 */
    patchFn?: (patch: Record<string, unknown>) => Promise<Asset>
    /**
     * 提交生图 / 试听任务；不注入则视为当前环境不能生成。
     *
     * 返回值约定（决定弹窗怎么显示进度）：
     *   - 返回任务 id：表示「已入队，还没跑完」，弹窗自己盯到终态并显示进度；
     *   - 返回空：调用方已等到生成成功；返回 false 表示取消或失败。
     */
    jobFn?: (kind: string, input: Record<string, unknown>, doneMsg: string,
      confirm?: (quote: QuoteResult) => Promise<boolean>) => Promise<string | void | false>
    referenceGeneration?: boolean
    /**
     * 重新取一遍资产最新内容（生图任务结束后调用）。
     *
     * 生图结果由 worker 直接写库，而弹窗手里是**打开那一刻**的 asset 快照。
     * 不重取的话：图已经出来了、弹窗里还是旧图，用户以为没生效，
     * 只能关掉重开或者刷新整页（2026-11-17 用户原话「生成好了没有回显，
     * 要刷新一下才显示」）。项目工作台的 jobFn 会等到终态并自己合并，
     * 资产中心走的是「入队 + 盯进度」，所以必须由弹窗自己补这一次重取。
     */
    reloadFn?: () => Promise<Asset | void>
    /**
     * 彻底删除这个资产。调用方负责真正的删除（项目内走项目接口、资产中心走资产库接口）。
     * 不注入则不渲染删除入口 —— 比如画布等只读场景。
     */
    deleteFn?: () => Promise<void> | void
  }>(),
  { mode: 'manage' },
)
const emit = defineEmits<{ (e: 'updated', asset: Asset): void }>()

const isCharacter = computed(() => props.asset.kind === 'character')
const isScene = computed(() => props.asset.kind === 'scene')
const sceneImageEl = ref<HTMLImageElement>()
const annotatingScene = ref(false)
watch(() => [props.asset.id, props.asset.image], () => { annotatingScene.value = false })
const isProp = computed(() => props.asset.kind === 'prop')
const imageNoun = computed(() => (isCharacter.value ? '形象图' : isScene.value ? '场景图' : '道具图'))

/** 按动作分别计数的操作锁：同动作防连点，不同动作互不阻塞（生成图很慢，不能锁全弹窗）。 */
const running = reactive<Record<string, number>>({})
function isRunning(action: string): boolean {
  return (running[action] || 0) > 0
}
async function run(action: string, fn: () => Promise<unknown>, ok?: string) {
  if (isRunning(action)) return
  running[action] = (running[action] || 0) + 1
  try {
    await fn()
    if (ok) toast(ok)
  } catch (err) {
    toast(err instanceof Error ? err.message : '操作失败', true)
  } finally {
    running[action] = Math.max(0, (running[action] || 0) - 1)
  }
}

async function doPatch(patch: Record<string, unknown>): Promise<Asset> {
  if (props.patchFn) return props.patchFn(patch)
  const { asset } = await patchLibraryAsset(props.asset.id, patch)
  return asset
}

/**
 * 合并后端资产快照时同步清掉被 `omitempty` 省略的可空字段。
 *
 * Go 返回 voiceSample:null / speechVoice:null 时会省略字段；只做
 * Object.assign 会把弹窗打开时的旧 URL 留在原对象上，直到整页刷新才消失。
 */
function apply(a: Asset, sync = true) {
  const raw = a as unknown as Record<string, unknown>
  const target = props.asset as unknown as Record<string, unknown>
  Object.assign(target, raw)
  for (const key of ['voiceSample', 'speechPreview', 'speechVoice', 'seedAudioVoice', 'seedAudioPreview', 'audio', 'audioName', 'visualDescription', 'imageAnnotations']) {
    if (!Object.prototype.hasOwnProperty.call(raw, key)) delete target[key]
  }
  emit('updated', props.asset)
  if (sync) syncDrafts()
}

function saveSceneAnnotations(value?: SceneAnnotations) {
  void run('annotations', async () => apply(await doPatch({ imageAnnotations: value ?? null }), false))
}

// ---------- 生成中反馈 ----------
/**
 * 生图不是同步返回的：入队成功只是「排上了」，出图要几十秒到几分钟。
 * 只把按钮置灰的话，用户盯着弹窗什么变化都看不到，不知道到底跑没跑。
 *
 * 这里维护一份弹窗内的生成状态，三处同时显示：
 *   1. 左栏顶部横幅：文案 + 进度 + 已用秒数（滚动到右栏时也看得见）；
 *   2. 正在重画的那张图上的遮罩：一眼看出是哪张图在生成；
 *   3. 生成按钮文字变成「生成中 12s」。
 * 失败时横幅留在原地显示上游原话，不靠 toast 一闪而过。
 */
const gen = reactive({
  active: false,
  label: '',
  /** 0~100；-1 表示还没拿到进度（排队中） */
  progress: -1,
  seconds: 0,
  error: '',
  notice: '',
})
let genTimer: ReturnType<typeof setInterval> | null = null
let noticeTimer: ReturnType<typeof setTimeout> | null = null
const pendingQuote = ref<QuoteResult>()
const quotePanel = ref<HTMLElement | null>(null)
let finishQuote: ((approved: boolean) => void) | undefined
let disposed = false

function confirmGenerationQuote(quote: QuoteResult): Promise<boolean> {
  if (disposed) return Promise.resolve(false)
  pendingQuote.value = quote
  void nextTick(() => quotePanel.value?.scrollIntoView({ block: 'nearest' }))
  return new Promise((resolve) => { finishQuote = resolve })
}

function resolveGenerationQuote(approved: boolean) {
  pendingQuote.value = undefined
  finishQuote?.(approved)
  finishQuote = undefined
}

function startGen(label: string) {
  if (noticeTimer) {
    clearTimeout(noticeTimer)
    noticeTimer = null
  }
  gen.active = true
  gen.label = label
  gen.progress = -1
  gen.seconds = 0
  gen.error = ''
  gen.notice = ''
  if (genTimer) clearInterval(genTimer)
  genTimer = setInterval(() => {
    gen.seconds += 1
  }, 1000)
}

function stopGen() {
  gen.active = false
  if (genTimer) {
    clearInterval(genTimer)
    genTimer = null
  }
}

function finishGen(message = `${imageNoun.value}已更新`) {
  stopGen()
  gen.notice = message
  if (noticeTimer) clearTimeout(noticeTimer)
  noticeTimer = setTimeout(() => {
    gen.notice = ''
    noticeTimer = null
  }, 6000)
}

function failGen(message: string) {
  stopGen()
  gen.error = message
}

/**
 * 任务成功后重新取一遍资产，把新图就地合并进弹窗正在渲染的那个对象。
 *
 * 必须 Object.assign 到 **props.asset 同一个引用**上，不能只替换父组件里的列表项：
 * 弹窗渲染的是打开那一刻拿到的对象，换了引用它依旧是旧快照 ——
 * 这就是「生成好了不回显，刷新一下才看到」的机制。
 */
async function refreshAsset() {
  if (!props.reloadFn) return
  try {
    const fresh = await props.reloadFn()
    if (!fresh) return
    Object.assign(props.asset, fresh)
    emit('updated', props.asset)
    syncDrafts()
  } catch {
    // 生成本身已经成功，这里只是没取到最新快照；不把它算成生成失败。
  }
}

/**
 * 跟进已入队的任务，直到终态。
 * jobId 为空 = 调用方已经等到结果（项目工作台的 runJob），这里直接收尾。
 *
 * 必须带上限时兜底：waitJob 只在「收到该任务的 SSE 推送」或「那一次补查」时结算，
 * 事件流断了（切网络、服务重启、代理吞掉长连接）就永远不会结算 —— gen.active
 * 一直是 true，生成/上传/删除按钮全部按 gen.active 置灰，用户看到的就是
 * 「点一下之后所有按钮都点不动，只能刷新页面」。宁可超时后放开按钮让用户重试，
 * 也不能把弹窗锁死。
 */
async function followJob(raw: string | void | false, successMessage?: string, timeoutMs = 5 * 60 * 1000) {
  if (raw === false) {
    stopGen()
    return false
  }
  const jobId = typeof raw === 'string' ? raw : ''
  if (!jobId) {
    if (disposed) return false
    syncDrafts()
    finishGen(successMessage)
    return true
  }
  // 生图实测 30~90 秒；给 5 分钟余量，超时就当作「已提交、后台继续跑」。
  let timedOut = false
  const result = await Promise.race([
    waitJob(
      jobId,
      (_status, progress) => {
        gen.progress = progress
      },
      async () => {
        const state = await getJob(jobId)
        return { status: state.status, error: state.error }
      },
      8_000,
      timeoutMs + 1_000,
    ),
    new Promise<{ status: string; error?: string }>((resolve) => {
      setTimeout(() => {
        timedOut = true
        resolve({ status: 'completed' })
      }, timeoutMs)
    }),
  ])
  if (timedOut) {
    // 任务可能仍在后台跑，不能报失败吓用户；放开按钮，提示去图片历史看结果。
    stopGen()
    gen.notice = '任务仍在后台生成，稍后可在任务中心查看结果'
    if (noticeTimer) clearTimeout(noticeTimer)
    noticeTimer = setTimeout(() => {
      gen.notice = ''
      noticeTimer = null
    }, 8000)
    return false
  }
  if (result.status === 'completed') {
    await refreshAsset()
    finishGen(successMessage)
    return !disposed
  }
  if (result.status === 'cancelled') {
    stopGen()
    return false
  }
  failGen(result.error || '生成失败，可重新提交')
  return false
}

onBeforeUnmount(() => {
  disposed = true
  resolveGenerationQuote(false)
  stopGen()
  if (noticeTimer) clearTimeout(noticeTimer)
})

// ---------- 造型 ----------

/** 造型列表：角色至少兜底一档「初始形象」。 */
function appearances(a: Asset): Appearance[] {
  if (a.kind !== 'character') return []
  if (a.appearances?.length) return a.appearances
  return [
    {
      id: 'initial',
      name: '初始形象',
      description: '',
      image: a.image || '',
      versions: a.versions || [],
      imageLayout: a.imageLayout || 'portrait',
      imagePrompt: a.imagePrompt || '',
      source: a.source || 'manual',
    },
  ]
}

function activeAppearance(a: Asset): Appearance | undefined {
  const list = appearances(a)
  return list.find((x) => x.id === (a.activeAppearanceId || 'initial')) || list[0]
}

const looks = computed(() => appearances(props.asset))
const currentLook = computed(() => activeAppearance(props.asset))
/** 主形象：initial 优先，没有就是第一套（与后端 mainLookIDOf 同一口径）。主形象不可删。 */
const mainLook = computed(() => looks.value.find((l) => l.id === 'initial') || looks.value[0])

/** 当前展示的图：角色看选中造型，场景/道具看顶层。 */
const shownImage = computed(() => (isCharacter.value ? currentLook.value?.image || '' : props.asset.image || ''))

async function selectLook(id: string) {
  if (gen.active || isRunning('image') || id === currentLook.value?.id) return
  await run('selectLook', async () => apply(await doPatch({ appearanceAction: 'select', appearanceId: id })))
}

// 删除子形象：卡片上原地二次确认，不借用全局 confirmDialog ——
// 那个弹窗走的是同一个 <dialog>，会把整个资产弹窗顶掉（点一下就不知自己点哪了）。
const pendingDelete = ref('')

function askDeleteLook(id: string) {
  pendingDelete.value = pendingDelete.value === id ? '' : id
}

async function deleteLook(look: Appearance) {
  await run(
    'deleteLook',
    async () => {
      apply(await doPatch({ appearanceAction: 'delete', appearanceId: look.id }))
      pendingDelete.value = ''
    },
    `已删除子形象「${look.name}」`,
  )
}

// 新增子形象
const showCreate = ref(false)
const createForm = reactive({ name: '', description: '' })

// 删除整个资产：与「删除子形象」一样用弹窗内联确认，
// 借全局 confirmDialog 会把资产弹窗整个替换掉（点一下不知道自己点的是哪个弹窗）。
const pendingDeleteAsset = ref(false)

async function deleteWholeAsset() {
  if (!props.deleteFn) return
  // 不传成功文案：真正删完还要关弹窗、刷新列表（分页 offset 也得重算），
  // 这些只有父级做得到，提示统一由父级给；这里再 toast 一次就是「资产已删除」弹两条。
  // 父级的失败分支同样自己提示且不 rethrow，所以 run 的 catch 不会重复报错。
  await run('deleteAsset', async () => {
    await props.deleteFn?.()
  })
}

async function createLook() {
  const name = createForm.name.trim()
  if (!name) return toast('子形象名称不能为空', true)
  await run(
    'createLook',
    async () => {
      apply(
        await doPatch({
          appearanceAction: 'create',
          appearanceName: name,
          appearanceDescription: createForm.description,
        }),
      )
      createForm.name = ''
      createForm.description = ''
      showCreate.value = false
    },
    '子形象已创建',
  )
}

// ---------- 资料（简介 + 五格 + 性格 + 标志） ----------

const profileDraft = reactive({
  name: '',
  description: '',
  usageContext: '',
  gender: '',
  age: '',
  era: '',
  class: '',
  occupation: '',
  personality: [] as string[],
  traits: [] as string[],
})
const tagInput = reactive({ personality: '', traits: '' })
const editingProfile = ref(false)
const collapsedProfile = ref(false)

function syncDrafts() {
  const p = props.asset.profile || {}
  profileDraft.name = props.asset.name
  profileDraft.description = props.asset.description || ''
  profileDraft.usageContext = props.asset.usageContext || ''
  profileDraft.gender = p.gender || ''
  profileDraft.age = p.age || ''
  profileDraft.era = p.era || ''
  profileDraft.class = p.class || ''
  profileDraft.occupation = p.occupation || ''
  profileDraft.personality = [...(props.asset.personality || [])]
  profileDraft.traits = [...(props.asset.traits || [])]
  visualDraft.value = savedVisual.value
  voiceDraft.value = (props.asset.speechVoice as { voiceId?: string } | null)?.voiceId || ''
}

/**
 * 形象描述的值：角色读当前造型的说明；「初始形象」还没有自己的说明时
 * 回落到资产的 visualDescription（老数据/接口写入的那份），避免明明写过却显示空白。
 */
const savedVisual = computed(() => {
  if (!isCharacter.value) return props.asset.visualDescription || ''
  const look = currentLook.value
  if (!look) return ''
  if (look.description?.trim()) return look.description
  return look.id === 'initial' ? props.asset.visualDescription || '' : ''
})

function addTag(key: 'personality' | 'traits') {
  const v = tagInput[key].trim()
  if (!v) return
  if (!profileDraft[key].includes(v)) profileDraft[key].push(v)
  tagInput[key] = ''
}

function removeTag(key: 'personality' | 'traits', i: number) {
  profileDraft[key].splice(i, 1)
}

async function saveProfile() {
  const name = profileDraft.name.trim()
  if (!name) return toast('名称不能为空', true)
  const profile: AssetProfile = {
    gender: profileDraft.gender.trim(),
    age: profileDraft.age.trim(),
    era: profileDraft.era.trim(),
    class: profileDraft.class.trim(),
    occupation: profileDraft.occupation.trim(),
  }
  const body: Record<string, unknown> = {
    name,
    description: profileDraft.description,
    profile,
    personality: profileDraft.personality,
    traits: profileDraft.traits,
  }
  if (isProp.value) body.usageContext = profileDraft.usageContext
  await run(
    'profile',
    async () => {
      apply(await doPatch(body))
      editingProfile.value = false
      suggestNote.value = ''
    },
    '资料已保存，下次生成即生效',
  )
}

const profileFields = computed(() =>
  [
    { key: 'gender', label: '性别', value: props.asset.profile?.gender || '' },
    { key: 'age', label: '年龄', value: props.asset.profile?.age || '' },
    { key: 'era', label: '时代', value: props.asset.profile?.era || '' },
    { key: 'class', label: '阶层', value: props.asset.profile?.class || '' },
    { key: 'occupation', label: '职业', value: props.asset.profile?.occupation || '' },
  ].filter((f) => f.value),
)

/** 还没识别出来的几项：只读态显示成可点击的「未识别 · 点击填写」。 */
const missingFields = computed(() =>
  [
    { key: 'gender' as const, label: '性别' },
    { key: 'age' as const, label: '年龄' },
    { key: 'era' as const, label: '时代' },
    { key: 'class' as const, label: '阶层' },
    { key: 'occupation' as const, label: '职业' },
  ].filter((f) => !props.asset.profile?.[f.key]),
)

// ---------- 从简介识别资料 ----------
//
// 用户口径：这几项应该是「从角色资料里自动识别」出来的，识别不到的才让人填。
// 所以进编辑页时若五项和标签全空，就自动跑一次；结果只填进表单**草稿**，
// 必须点保存才落库 —— 模型猜错（线上出现过「阶层：长沙」）时用户能当场改掉，
// 而不是被静默写进提示词。
const suggesting = ref(false)
const suggestNote = ref('')
/** 本次页面会话里已经识别过的资产：用户没保存就关掉，再打开不重复烧模型。 */
const suggestedOnce = new Set<string>()

function fillFromSuggestion(s: {
  gender: string
  age: string
  era: string
  class: string
  occupation: string
  personality: string[]
  traits: string[]
}): { fields: number; tags: number } {
  // 只覆盖「识别到了」的项：用户手填过的、模型这次没读出来的都不动。
  if (s.gender) profileDraft.gender = s.gender
  if (s.age) profileDraft.age = s.age
  if (s.era) profileDraft.era = s.era
  if (s.class) profileDraft.class = s.class
  if (s.occupation) profileDraft.occupation = s.occupation
  let tags = 0
  for (const t of s.personality || []) {
    if (!profileDraft.personality.includes(t)) {
      profileDraft.personality.push(t)
      tags += 1
    }
  }
  for (const t of s.traits || []) {
    if (!profileDraft.traits.includes(t)) {
      profileDraft.traits.push(t)
      tags += 1
    }
  }
  const fields = [s.gender, s.age, s.era, s.class, s.occupation].filter(Boolean).length
  return { fields, tags }
}

async function runSuggest(auto = false) {
  if (suggesting.value) return
  const desc = (editingProfile.value ? profileDraft.description : props.asset.description || '').trim()
  if (desc.length < 8) {
    if (!auto) toast('简介太短了，先写几句身份、经历，再让 AI 识别', true)
    return
  }
  suggesting.value = true
  suggestNote.value = ''
  suggestedOnce.add(props.asset.id)
  try {
    const { fields, tags } = fillFromSuggestion(await suggestAssetProfile(props.asset.id))
    if (!fields && !tags) {
      // 一个字段都没读出来：不要硬开表单，摊开给用户自己填。
      suggestNote.value = '简介里没读出可用的资料，下面几项请手动填写'
      editingProfile.value = true
      return
    }
    editingProfile.value = true
    collapsedProfile.value = false
    suggestNote.value =
      `已从简介识别出 ${fields} 项资料` + (tags ? `、${tags} 个标签` : '') + '，核对无误后点保存生效'
  } catch (err) {
    // 自动识别失败不打扰用户（可能只是没配模型），手动点按钮时才报错。
    if (!auto) toast(err instanceof Error ? err.message : '识别失败', true)
  } finally {
    suggesting.value = false
  }
}

/** 只读态点「未识别 · 点击填写」：直接打开表单，让用户补。 */
function startEditProfile() {
  editingProfile.value = true
  collapsedProfile.value = false
  suggestNote.value = ''
}

// ---------- 形象描述 ----------

const visualDraft = ref('')
const editingVisual = ref(false)

async function saveVisual() {
  if (isCharacter.value) {
    // 角色至少有一档「初始形象」（appearances() 兜底），这里不会是 undefined。
    const look = currentLook.value!
    const description = visualDraft.value.trim()
    const clearLegacyDescription = props.referenceGeneration && look.id === 'initial' &&
      !description && Boolean(props.asset.visualDescription)
    await run(
      'visual',
      async () => {
        apply(
          await doPatch({
            appearanceAction: 'update',
            appearanceId: look.id,
            appearanceName: look.name,
            appearanceDescription: description,
            ...(clearLegacyDescription ? { visualDescription: '' } : {}),
          }),
        )
        editingVisual.value = false
      },
      '形象描述已保存',
    )
    return
  }
  await run(
    'visual',
    async () => {
      apply(await doPatch({ visualDescription: visualDraft.value }))
      editingVisual.value = false
    },
    '形象描述已保存',
  )
}

watch(
  () => currentLook.value?.id,
  () => {
    visualDraft.value = savedVisual.value
    editingVisual.value = false
  },
)

// ---------- 形象图 ----------

const imageInput = ref<HTMLInputElement | null>(null)
const voiceInput = ref<HTMLInputElement | null>(null)
const referenceMode = ref<'reference-only' | 'reference-with-prompt'>('reference-only')
const referenceImage = computed(() => shownImage.value || mainLook.value?.image || props.asset.image || '')
const useImageReference = computed(() => Boolean(props.referenceGeneration && props.jobFn && referenceImage.value))
const createsSubLook = computed(() => useImageReference.value && isCharacter.value &&
  referenceMode.value === 'reference-with-prompt' && currentLook.value?.id === mainLook.value?.id)
const tooManyLooks = computed(() => createsSubLook.value && looks.value.length >= 20)
const insufficientCredits = computed(() =>
  (pendingQuote.value?.wallet?.available ?? Infinity) < (pendingQuote.value?.total ?? 0))

/** 图片落点：角色写当前造型，场景/道具写顶层。 */
function mediaTarget(): Record<string, string> {
  const id = isCharacter.value ? currentLook.value?.id || '' : ''
  return id ? { imageAppearanceId: id } : {}
}

async function onImagePicked(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  const target = mediaTarget()
  await run(
    'image',
    async () => {
      const upload = await uploadMedia('image', file)
      apply(await doPatch({ image: upload.url, ...target }))
    },
    isCharacter.value && currentLook.value?.id !== 'initial' ? `已更新「${currentLook.value?.name}」的图` : '形象图已更新',
  )
}

async function clearImage() {
  await run('clearImage', async () => apply(await doPatch({ image: '', ...mediaTarget() })), '已清空当前形象图')
}

/** 生成当前造型 / 当前资产的形象图。 */
async function generateImage() {
  if (!props.jobFn) return toast('当前环境不支持在此生成图片', true)
  const lookId = isCharacter.value ? currentLook.value?.id || '' : ''
  const input: Record<string, unknown> = { assetId: props.asset.id, ...(lookId ? { appearanceId: lookId } : {}) }
  if (useImageReference.value) {
    input.imageReferenceMode = referenceMode.value
  }
  await run('generateImage', async () => {
    startGen(`正在生成${createsSubLook.value ? '子形象' : imageNoun.value}`)
    try {
      const jobId = await props.jobFn!('image', input, `${imageNoun.value}已生成`,
        confirmGenerationQuote)
      await followJob(jobId)
    } catch (err) {
      failGen(err instanceof Error ? err.message : '提交生成任务失败')
    }
  })
}

/** 从图片历史里挑一张当当前形象图。 */
async function useVersion(i: number) {
  await run('version', async () => apply(await doPatch({ selectImage: i })), '已设为当前形象图')
}

const versions = computed(() => props.asset.versions || [])

// ---------- 音色 ----------

const voiceDraft = ref('')
const roleSpeechModel = ref('')
const voiceDirection = ref('')
watch(() => props.asset.id, () => {
  roleSpeechModel.value = ''
  voiceDirection.value = ''
})
const roleSpeechModels = computed(() => [...new Set([speechModel.value, ...storySpeechModels.value].filter(Boolean))])
const selectedRoleSpeechModel = computed(() => roleSpeechModel.value ||
  (props.asset.seedAudioVoice || props.asset.seedAudioPreview ? roleSpeechModels.value.find(isSeedAudioModel) : '') || speechModel.value)
const voiceOptions = computed(() => speechVoicesForModel(selectedRoleSpeechModel.value)
  .filter((id) => !/^(speaker|file):\/\//.test(id)).map((id) => ({ id, label: voiceLabel(id) })))
const roleUsesSeedAudio = computed(() => isSeedAudioModel(selectedRoleSpeechModel.value))
const boundRoleVoice = computed(() =>
  String((roleUsesSeedAudio.value ? props.asset.seedAudioVoice : props.asset.speechVoice?.voiceId) || '').trim())
const roleVoiceReady = computed(() => speechModelReady.value[selectedRoleSpeechModel.value] ?? voiceReady.value)
type SeedReferenceKind = 'audio' | 'image' | 'video'
const seedPrompt = ref('')
const seedRefs = ref<Array<{ kind: SeedReferenceKind; url: string; name: string }>>([])
const seedVideoAddress = ref('')
const seedReferenceTypes = [
  { kind: 'audio', label: '添加音频', accept: '.wav,.mp3' },
  { kind: 'image', label: '添加图片', accept: 'image/png,image/jpeg,image/webp' },
  { kind: 'video', label: '添加视频', accept: '.mp4' },
] as const
const seedAudioInputError = computed(() => {
  const images = seedRefs.value.filter((ref) => ref.kind === 'image').length
  const videos = seedRefs.value.filter((ref) => ref.kind === 'video').length
  const audios = seedRefs.value.filter((ref) => ref.kind === 'audio').length + Number(!!props.asset.seedAudioVoice)
  if (images > 1 || videos > 1 || audios > 6 || (images > 0 && videos + audios > 0)) {
    return t('最多 6 段音频（含固定音色）和 1 段视频；图片最多 1 张，不能和音频或视频混用。')
  }
  return ''
})

async function uploadSeedReference(kind: SeedReferenceKind, event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file || isRunning('seedReference')) return
  await run('seedReference', async () => {
    const { url } = await uploadMedia(kind, file)
    seedRefs.value = [...seedRefs.value, { kind, url, name: file.name }]
  })
}

function addSeedVideoAddress() {
  try {
    const url = new URL(seedVideoAddress.value.trim())
    if (!['https:', 'http:', 'tos:'].includes(url.protocol) || !url.host || url.username || url.password) throw new Error()
    seedRefs.value = [...seedRefs.value, { kind: 'video', url: url.toString(), name: t('参考视频地址') }]
    seedVideoAddress.value = ''
  } catch {
    toast(t('请填写有效的 HTTP、HTTPS 或 TOS 视频地址'), true)
  }
}

function voiceGenerationInputs() {
  if (boundRoleVoice.value) return {}
  if (!roleUsesSeedAudio.value) return { voiceDirection: voiceDirection.value.trim() }
  return {
    seedAudioPrompt: seedPrompt.value.trim(),
    seedAudioRefs: Object.fromEntries(seedReferenceTypes.map(({ kind }) => [kind, seedRefs.value.filter((ref) => ref.kind === kind).map((ref) => ref.url)])),
  }
}
const requestedRoleSpeech = computed(() => selectedRoleSpeechModel.value
  ? { requestedModels: { speech: selectedRoleSpeechModel.value } } : {})

async function saveSeedAudioVoice(event: Event) {
  const select = event.target as HTMLSelectElement
  const id = select.value
  await run('seedAudioVoice', async () => apply(await doPatch({ seedAudioVoice: id })), t('音色已保存'))
  select.value = props.asset.seedAudioVoice || ''
}

const voicePickerOpen = ref(false)
const voiceSearch = ref('')
const pickedVoice = ref('')
const voiceSampleEl = ref<HTMLAudioElement | null>(null)
const soundBlockEl = ref<HTMLElement | null>(null)
const generatedVoiceName = 'AI 生成音色样本'

const voiceSampleUrl = computed(() => {
  return props.asset.voiceSample?.url || (isCharacter.value ? props.asset.audio || '' : '')
})
const hasRoleAudio = computed(() => Boolean(voiceSampleUrl.value ||
  (isCharacter.value && (props.asset.seedAudioPreview?.url || props.asset.speechPreview?.url))))
const changingRoleAudio = computed(() => gen.active ||
  ['voice', 'seedAudioVoice', 'voiceRollback', 'uploadVoice', 'clearVoice', 'segmentVoice', 'designVoice'].some(isRunning))
/** 音色样本的原始文件名，给「参考音色」块显示，用户能确认传的是哪一段。 */
const voiceSampleName = computed(() => {
  return props.asset.voiceSample?.name || (isCharacter.value ? props.asset.audioName || '' : '')
})
const displayedAudio = computed(() => {
  const sample = { url: voiceSampleUrl.value, name: voiceSampleName.value, design: '' }
  if (!isCharacter.value) return sample

  const samplePath = mediaFallback(sample.url)
  const generatedSample = sample.name === generatedVoiceName ||
    samplePath === mediaFallback(props.asset.seedAudioPreview?.url) || samplePath === mediaFallback(props.asset.speechPreview?.url)
  const selected = roleUsesSeedAudio.value ? props.asset.seedAudioPreview : props.asset.speechPreview
  const matchesVoice = (selected?.voiceId || '') === boundRoleVoice.value &&
    (roleUsesSeedAudio.value || (
      (selected?.speed || 1) === (savedVoice.value?.speed || 1) &&
      (selected?.pitch || 0) === (savedVoice.value?.pitch || 0)
    ))
  const matchesResult = selected?.url && matchesVoice && (!selected.model || selected.model === selectedRoleSpeechModel.value)
  if (matchesResult && (boundRoleVoice.value || !sample.url || generatedSample)) {
    return {
      url: selected.url,
      name: t('当前模型生成的音频'),
      design: roleUsesSeedAudio.value ? props.asset.seedAudioPreview?.design || '' : voiceSetting.value,
    }
  }
  if (sample.url && !generatedSample) return sample

  const legacySample = !roleUsesSeedAudio.value && !props.asset.seedAudioPreview && !props.asset.speechPreview
  return generatedSample && !legacySample ? { url: '', name: '', design: '' } : sample
})
const seedSegmentAudio = computed(() => {
  const result = props.asset.seedAudioPreview
  return isCharacter.value && roleUsesSeedAudio.value && result?.url === displayedAudio.value.url ? result?.url || '' : ''
})
const seedSegmentAudioBound = computed(() => !!seedSegmentAudio.value && (
  props.asset.voiceSample?.url === seedSegmentAudio.value ||
  (!!props.asset.seedAudioVoice && props.asset.seedAudioVoice === props.asset.seedAudioPreview?.voiceId &&
    (!props.asset.voiceSample?.url || props.asset.voiceSample.name === generatedVoiceName))
))

async function bindSeedSegmentAudio() {
  const url = seedSegmentAudio.value
  if (!url || changingRoleAudio.value || seedSegmentAudioBound.value) return
  await run('segmentVoice', async () => {
    apply(await doPatch({ voiceSample: { url, name: 'Seed-Audio 分段音色' } }))
  }, t('已绑定为分段音色'))
}
const filteredVoices = computed(() => {
  const q = voiceSearch.value.trim().toLowerCase()
  if (!q) return voiceOptions.value
  return voiceOptions.value.filter((v) => v.label.toLowerCase().includes(q) || v.id.toLowerCase().includes(q))
})

type SpeechVoice = {
  voiceId: string
  speed?: number
  pitch?: number
  style?: string
  reason?: string
  /** AI 写出的声音设定原文；手动换基底时要一起清掉，它是上一个嗓子的判断依据 */
  voice?: string
}

const savedVoice = computed(() => (props.asset.speechVoice as SpeechVoice | null) || null)

/** 手选预设时使用原音色，不继承之前按描述设计的音调和语速。 */
async function saveVoice(voiceId: string) {
  const next: SpeechVoice | null = voiceId ? { voiceId, speed: 1 } : null
  let saved = false
  await run(
    'voice',
    async () => {
      apply(await doPatch({ speechVoice: next }))
      saved = true
    },
    voiceId ? '音色已保存' : '已解除音色绑定',
  )
  voiceDraft.value = savedVoice.value?.voiceId || ''
  return saved
}

// ---------- 音色历史 ----------
const voiceHistoryList = ref<VoiceHistoryEntry[]>([])
const voiceHistoryLoading = ref(false)
const voiceHistoryLoaded = ref(false)

async function loadVoiceHistory() {
  if (voiceHistoryLoading.value) return
  voiceHistoryLoading.value = true
  try {
    voiceHistoryList.value = await getAssetVoiceHistory(props.asset.id)
    voiceHistoryLoaded.value = true
  } catch {
    // 加载失败静默处理，不影响主流程
  } finally {
    voiceHistoryLoading.value = false
  }
}

async function rollbackVoice(entry: VoiceHistoryEntry) {
  await run(
    'voiceRollback',
    async () => {
      const updated = await useAssetVoiceHistory(props.asset.id, entry.id)
      apply(updated)
      // 回滚后刷新历史列表
      voiceHistoryList.value = updated.voiceHistory ?? []
    },
    '已回滚到历史音色',
  )
}

/** 当前音色是不是带「设计参数」的（AI 生成过，或用户手调过音调）。 */
const voicePitch = computed(() => Number(savedVoice.value?.pitch) || 0)
const voiceStyle = computed(() => String(savedVoice.value?.style || ''))
const voiceReason = computed(() => String(savedVoice.value?.reason || ''))
/** AI 写出的声音设定原文（「沙哑、气声重的中年男声，语速慢」这种）。 */
const voiceSetting = computed(() => String(savedVoice.value?.voice || ''))
const canGenerateVoice = computed(() => Boolean(props.jobFn && liveMode.value && roleVoiceReady.value &&
  (boundRoleVoice.value || roleUsesSeedAudio.value || textReady.value)))
const voiceGenerationHint = computed(() => t(roleUsesSeedAudio.value
  ? 'Seed-Audio 尚未就绪，请检查后台模型配置'
  : boundRoleVoice.value ? '语音服务尚未就绪，请检查后台模型配置' : 'AI 生成音色需要启用文本和语音服务'))

async function designVoice() {
  if (!props.jobFn || !canGenerateVoice.value || changingRoleAudio.value) return
  const useBoundVoice = Boolean(boundRoleVoice.value)
  if (!useBoundVoice && editingProfile.value) return toast('请先保存人物简介和资料，再生成音色', true)
  if (!useBoundVoice && roleUsesSeedAudio.value && seedAudioInputError.value) return toast(seedAudioInputError.value, true)
  const jobFn = props.jobFn
  voiceGenerationError.value = ''
  await run('designVoice', async () => {
    startGen(t(useBoundVoice ? '正在使用所选音色生成样音' : roleUsesSeedAudio.value ? '正在生成角色音频' : '正在按角色资料生成音色'))
    try {
      const job = await jobFn('voice-design', { assetId: props.asset.id, ...requestedRoleSpeech.value, ...voiceGenerationInputs() }, t('音频任务已提交'), confirmGenerationQuote)
      if (!(await followJob(job, t('角色音频已生成'), roleUsesSeedAudio.value ? 13 * 60 * 1000 : undefined))) return
      await nextTick()
      await voiceSampleEl.value?.play().catch(() => {})
    } catch (err) {
      voiceGenerationError.value = err instanceof Error ? err.message : t('音色生成失败')
      failGen(voiceGenerationError.value)
    }
  })
}

const voiceGenerationError = ref('')

function onVoiceChange() {
  void saveVoice(voiceDraft.value)
}

function openVoicePicker() {
  if (!voiceOptions.value.length) return toast('后台还没有配置音色，请先到「模型与密钥」里添加', true)
  pickedVoice.value = voiceDraft.value
  voiceSearch.value = ''
  voicePickerOpen.value = true
}

async function confirmVoice() {
  if (!pickedVoice.value) return toast('请选择一个音色', true)
  if (await saveVoice(pickedVoice.value)) voicePickerOpen.value = false
}


async function onVoicePicked(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file || changingRoleAudio.value) return
  const replacement = hasRoleAudio.value
  await run(
    'uploadVoice',
    async () => {
      const upload = await uploadMedia('audio', file)
      apply(await doPatch({ voiceSample: { url: upload.url, name: file.name.slice(0, 120) } }))
    },
    t(replacement ? '音频已替换，分段将引用新音频' : '已绑定参考声音'),
  )
}

async function clearVoiceSample() {
  if (changingRoleAudio.value || !hasRoleAudio.value) return
  await run('clearVoice', async () => {
    apply(await doPatch({ voiceSample: null }))
  }, t('音频已移除'))
}

// ---------- 状态摘要 ----------

const statusChips = computed(() => {
  const chips: Array<{ text: string; warn?: boolean }> = []
  if (isCharacter.value) chips.push({ text: `${looks.value.length} 个形象` })
  if (!shownImage.value) chips.push({ text: isCharacter.value ? '缺形象图' : isScene.value ? '缺场景图' : '缺道具图', warn: true })
  // 未绑定音色不是错误：视频模型会自行为角色配音，这是合法选择。
  if (voiceSampleUrl.value) chips.push({ text: t('已绑定参考声音') })
  else if (isCharacter.value && !voiceDraft.value) chips.push({ text: '模型配音' })
  if (!props.asset.description.trim()) chips.push({ text: '缺资料', warn: true })
  return chips
})

const uploadLabel = computed(() =>
  isCharacter.value ? '上传形象图' : isScene.value ? '上传场景图' : '上传道具图',
)
const generateLabel = computed(() =>
  isCharacter.value ? '生成形象图' : isScene.value ? '生成场景图' : '生成道具图',
)

// 所有 ref 声明完之后再灌一次初值。
syncDrafts()

// 进编辑页自动识别一次：只看「五项资料」是否全空。
//
// 为什么不把「性格 / 标志是否为空」也算进去：真实数据里存在「简介有、五项空、
// 但标志已经有值」的半成品（老版本手填过标志），如果要求标签也空才识别，
// 这五格会永远停在「未识别」，用户以为功能没生效。
// 回填本身只覆盖空字段（fillFromSuggestion），所以多跑一次不会冲掉已有值。
onMounted(() => {
  if (props.focusSound) void nextTick(() => soundBlockEl.value?.scrollIntoView({ block: 'nearest' }))
  if (props.mode !== 'detail' || !isCharacter.value) return
  if (suggestedOnce.has(props.asset.id)) return
  const p = props.asset.profile || {}
  const noProfile = !(p.gender || p.age || p.era || p.class || p.occupation)
  if (noProfile && (props.asset.description || '').trim().length >= 8) void runSuggest(true)
})
</script>

<template>
  <!-- ================= 角色 / 场景 / 道具编辑 ================= -->
  <div v-if="mode === 'detail'" class="asset-editor">
    <!-- ---------- 左：形象 ---------- -->
    <aside class="ae-visual">
      <header class="ae-head">
        <h3>{{ isCharacter ? '形象选择' : isScene ? '场景图' : '道具图' }}</h3>
      </header>

      <!-- 生成中横幅：左栏顶部常驻，用户在哪一栏都看得到 -->
       <div v-if="pendingQuote" ref="quotePanel" class="ae-gen" role="group" aria-label="确认生成费用">
        <div class="ae-gen-body">
          <strong>本次生成扣除 {{ pendingQuote.total }} Bonnie 积分</strong>
          <small v-if="insufficientCredits">可用积分不足</small>
          <div class="ae-actions">
            <button class="btn small primary" type="button" :disabled="insufficientCredits" @click="resolveGenerationQuote(true)">确认并开始</button>
            <button class="btn small" type="button" @click="resolveGenerationQuote(false)">取消</button>
          </div>
        </div>
      </div>
      <div v-else-if="gen.active" class="ae-gen">
        <span class="ae-spin" aria-hidden="true" />
        <div class="ae-gen-body">
          <strong>{{ gen.label }}</strong>
          <small>
            已用 {{ gen.seconds }} 秒 · 可以关掉弹窗去做别的，出图后这里会自动更新
          </small>
          <div class="ae-gen-bar"><i :style="{ width: `${gen.progress < 0 ? 8 : gen.progress}%` }" /></div>
        </div>
        <span class="ae-gen-pct">{{ gen.progress < 0 ? '排队中' : `${gen.progress}%` }}</span>
      </div>
      <div v-else-if="gen.error" class="ae-gen failed">
        <div class="ae-gen-body">
          <strong>生成失败</strong>
          <small>{{ gen.error }}</small>
        </div>
        <button class="ae-link" type="button" @click="gen.error = ''">关闭</button>
      </div>
      <div v-else-if="gen.notice" class="ae-gen done">
        <div class="ae-gen-body"><strong>{{ gen.notice }}</strong></div>
      </div>

      <div v-if="isCharacter" class="ae-looks">
        <div
          v-for="look in looks"
          :key="look.id"
          class="ae-look"
          :class="{ selected: look.id === currentLook?.id }"
          role="button"
          tabindex="0"
          @click="selectLook(look.id)"
          @keydown.enter.prevent="selectLook(look.id)"
        >
          <div class="ae-look-frame">
            <img v-if="look.image" :src="mediaUrl(look.image)" :alt="look.name" />
            <span v-else class="ae-look-empty">暂无图片</span>
            <div v-if="gen.active && look.id === currentLook?.id" class="ae-cover">
              <span class="ae-spin" aria-hidden="true" />
              <span class="ae-cover-text">{{ gen.progress < 0 ? '生成中' : `${gen.progress}%` }}</span>
            </div>
            <button
              v-if="look.id !== mainLook?.id"
              class="ae-look-del"
              type="button"
              :aria-label="`删除${look.name}`"
              :title="`删除子形象「${look.name}」`"
              :disabled="gen.active || isRunning('deleteLook')"
              @click.stop="askDeleteLook(look.id)"
            >
              删
            </button>
            <div v-if="pendingDelete === look.id" class="ae-look-ask" @click.stop>
              <span>删除「{{ look.name }}」？</span>
              <div class="ae-look-ask-actions">
                <button class="btn small danger" type="button" :disabled="isRunning('deleteLook')" @click.stop="deleteLook(look)">
                  删除
                </button>
                <button class="btn small" type="button" @click.stop="pendingDelete = ''">取消</button>
              </div>
            </div>
            <button
              v-if="look.image"
              class="ae-look-zoom"
              type="button"
              :aria-label="`预览${look.name}`"
              :data-preview-image="mediaUrl(look.image)"
              :data-preview-title="`${asset.name} · ${look.name}`"
              @click.stop
            >
              ⤢
            </button>
          </div>
          <span class="ae-look-name">{{ look.name }}</span>
        </div>

        <button
          class="ae-look ae-look-add"
          type="button"
          :disabled="looks.length >= 20"
          @click="showCreate = !showCreate"
        >
          <div class="ae-look-frame">＋ 添加子形象</div>
        </button>
      </div>

      <div v-else class="ae-looks single">
        <div class="ae-look selected">
          <!-- 场景/道具只有一个主体，点图就是看大图（角色那边的缩略图点下去是「选形象」，语义不同） -->
          <div
            class="ae-look-frame"
            :class="{ 'is-scene-frame': isScene && asset.image }"
            :data-preview-image="asset.image && !annotatingScene ? mediaUrl(asset.image) : undefined"
            :data-preview-title="asset.name"
          >
            <img v-if="asset.image" ref="sceneImageEl" :src="mediaUrl(asset.image)" :alt="asset.name" />
            <span v-else class="ae-look-empty">{{ isScene ? '暂无场景图' : '暂无道具图' }}</span>
            <ImageAnnotations v-if="isScene && asset.image" :model-value="asset.imageAnnotations" :src="mediaUrl(asset.image)"
              :image="sceneImageEl" :active="annotatingScene && !gen.active" :hidden="gen.active" :saving="isRunning('annotations')"
              inline-name
              @update:model-value="saveSceneAnnotations" />
            <div v-if="gen.active" class="ae-cover">
              <span class="ae-spin" aria-hidden="true" />
              <span class="ae-cover-text">{{ gen.progress < 0 ? '生成中' : `${gen.progress}%` }}</span>
            </div>
          </div>
          <span class="ae-look-name">{{ asset.name }}</span>
          <button v-if="isScene && asset.image" type="button" class="btn small" :aria-pressed="annotatingScene"
            :disabled="gen.active || isRunning('annotations')" @click="annotatingScene = !annotatingScene">
            {{ t(annotatingScene ? '完成标注' : '标注') }}
          </button>
        </div>
      </div>

      <form v-if="showCreate" class="ae-create" @submit.prevent="createLook">
        <input v-model="createForm.name" maxlength="60" required placeholder="子形象名称，例如：雨天外套" />
        <textarea v-model="createForm.description" maxlength="4000" rows="2" placeholder="这套形象换了什么：服装、发型、配饰" />
        <div class="ae-actions">
          <button class="btn small primary" type="submit" :disabled="isRunning('createLook')">创建</button>
          <button class="btn small" type="button" @click="showCreate = false">取消</button>
        </div>
      </form>

      <!-- 图片历史 -->
      <details v-if="versions.length" class="ae-history">
        <summary>图片历史（{{ versions.length }}）</summary>
        <div class="ae-history-grid">
          <div v-for="(v, i) in versions" :key="i" class="ae-history-item">
            <img
              :src="mediaUrl(v.url)"
              :alt="v.label || '历史图'"
              :data-preview-image="mediaUrl(v.url)"
              :data-preview-title="`${asset.name} · ${v.label || '历史图'}`"
            />
            <button
              class="btn small"
              type="button"
               :disabled="gen.active || shownImage === v.url || isRunning('version')"
              @click="useVersion(i)"
            >
              {{ shownImage === v.url ? '当前' : '设为当前' }}
            </button>
          </div>
        </div>
      </details>
    </aside>

    <!-- ---------- 右：资料 ---------- -->
    <section class="ae-info">
      <div class="ae-status">
        <strong>{{ asset.name }}</strong>
        <span v-for="c in statusChips" :key="c.text" class="ae-chip" :class="{ warn: c.warn }">{{ c.text }}</span>
      </div>

      <!-- 资料 -->
      <article class="ae-block">
        <header class="ae-block-head">
          <h3>{{ isCharacter ? '角色资料' : isScene ? '场景资料' : '道具资料' }}</h3>
          <div v-if="!editingProfile" class="ae-head-tools">
            <button
              v-if="isCharacter"
              class="ae-link"
              type="button"
              :disabled="suggesting"
              title="读「人物简介」，自动填出性别/年龄/时代/阶层/职业与性格、标志；只填进表单，保存才生效"
              @click="runSuggest(false)"
            >
              {{ suggesting ? '识别中…' : '◈ 从简介识别' }}
            </button>
            <button class="ae-edit" type="button" @click="startEditProfile">✎ 编辑资料</button>
          </div>
        </header>

        <form v-if="editingProfile" class="ae-form" @submit.prevent="saveProfile">
          <label class="ae-field">
            <span>名称</span>
            <input v-model="profileDraft.name" maxlength="80" required />
          </label>
          <label class="ae-field">
            <span>{{ isCharacter ? '人物简介（写身份、经历、性格底色，不写长相）' : '描述' }}</span>
            <textarea v-model="profileDraft.description" maxlength="4000" rows="4" />
          </label>
          <label v-if="isProp" class="ae-field">
            <span>剧情用途（不进入道具图）</span>
            <textarea v-model="profileDraft.usageContext" maxlength="4000" rows="2" />
          </label>

          <template v-if="isCharacter">
            <div class="ae-grid2">
              <label class="ae-field"><span>性别</span><input v-model="profileDraft.gender" maxlength="20" placeholder="男 / 女" /></label>
              <label class="ae-field"><span>年龄</span><input v-model="profileDraft.age" maxlength="40" placeholder="儿童（8岁）" /></label>
              <label class="ae-field"><span>时代</span><input v-model="profileDraft.era" maxlength="40" placeholder="20世纪90年代" /></label>
              <label class="ae-field"><span>阶层</span><input v-model="profileDraft.class" maxlength="40" placeholder="城市工薪/底层家庭" /></label>
              <label class="ae-field"><span>职业</span><input v-model="profileDraft.occupation" maxlength="40" placeholder="学生" /></label>
            </div>

            <div class="ae-field">
              <span>性格</span>
              <div class="ae-tags">
                <span v-for="(t, i) in profileDraft.personality" :key="t" class="ae-tag">
                  {{ t }}<button type="button" :aria-label="`删除${t}`" @click="removeTag('personality', i)">×</button>
                </span>
                <input
                  v-model="tagInput.personality"
                  class="ae-tag-input"
                  maxlength="40"
                  :placeholder="profileDraft.personality.length ? '+ 添加' : '贪玩、率真、贪吃…'"
                  @keydown.enter.prevent="addTag('personality')"
                  @blur="addTag('personality')"
                />
              </div>
            </div>

            <div class="ae-field">
              <span>标志（固定辨识特征）</span>
              <div class="ae-tags">
                <span v-for="(t, i) in profileDraft.traits" :key="t" class="ae-tag">
                  {{ t }}<button type="button" :aria-label="`删除${t}`" @click="removeTag('traits', i)">×</button>
                </span>
                <input
                  v-model="tagInput.traits"
                  class="ae-tag-input"
                  maxlength="40"
                  :placeholder="profileDraft.traits.length ? '+ 添加' : '小肚腩、塑料凉鞋…'"
                  @keydown.enter.prevent="addTag('traits')"
                  @blur="addTag('traits')"
                />
              </div>
            </div>
          </template>

          <p class="ae-hint">资料、性格、标志会一起写进形象图、分镜图和视频提示词；改完保存即生效。</p>
          <p v-if="suggestNote" class="ae-hint accent">{{ suggestNote }}</p>
          <div class="ae-actions">
            <button class="btn small primary" type="submit" :disabled="isRunning('profile')">保存</button>
            <button class="btn small" type="button" @click="editingProfile = false; syncDrafts()">取消</button>
          </div>
        </form>

        <template v-else>
          <p v-if="asset.description" class="ae-desc" :class="{ clipped: collapsedProfile }">{{ asset.description }}</p>
          <p v-else class="ae-empty">还没有人物简介。这一段决定模型怎么理解这个人物，写清身份与性格底色即可。</p>
          <p v-if="isProp && asset.usageContext" class="ae-desc muted">剧情用途：{{ asset.usageContext }}</p>

          <template v-if="isCharacter">
            <div v-if="profileFields.length" class="ae-grid2 ae-facts">
              <div v-for="f in profileFields" :key="f.key" class="ae-fact">
                <small>{{ f.label }}</small><span>{{ f.value }}</span>
              </div>
            </div>
            <p v-else class="ae-empty">
              简介里还没读出性别/年龄/时代/阶层/职业。这五项会逐条写进提示词，点「从简介识别」或直接手填。
            </p>

            <!-- 没识别出来的项：点一下就进编辑表单自己补 -->
            <div v-if="missingFields.length" class="ae-missing">
              <span class="ae-tagrow-label">待填写</span>
              <button
                v-for="f in missingFields"
                :key="f.key"
                class="ae-fill"
                type="button"
                @click="startEditProfile"
              >
                {{ f.label }} · 未识别，点此填写
              </button>
            </div>

            <div class="ae-tagrow">
              <span class="ae-tagrow-label">性格</span>
              <span v-for="t in asset.personality || []" :key="t" class="ae-tag readonly">{{ t }}</span>
              <button v-if="!(asset.personality || []).length" class="ae-fill inline" type="button" @click="startEditProfile">
                未识别，点此填写
              </button>
            </div>
            <div class="ae-tagrow">
              <span class="ae-tagrow-label">标志（固定辨识特征）</span>
              <span v-for="t in asset.traits || []" :key="t" class="ae-tag readonly">{{ t }}</span>
              <button v-if="!(asset.traits || []).length" class="ae-fill inline" type="button" @click="startEditProfile">
                未识别，点此填写
              </button>
            </div>
          </template>

          <button v-if="asset.description" class="ae-collapse" type="button" @click="collapsedProfile = !collapsedProfile">
            {{ collapsedProfile ? '展开 ⌄' : '收起 ⌃' }}
          </button>
        </template>
      </article>

      <!-- 形象描述 -->
      <article class="ae-block">
        <header class="ae-block-head">
          <h3>形象描述</h3>
          <button v-if="!editingVisual" class="ae-edit" type="button" @click="editingVisual = true">
            ✎ 编辑
          </button>
        </header>

        <form v-if="editingVisual" class="ae-form" @submit.prevent="saveVisual">
          <textarea
            v-model="visualDraft"
            class="ae-textarea"
            maxlength="4000"
            rows="5"
            :placeholder="
              isCharacter
                ? '这套形象长什么样：年龄感、体型、发型、肤色、标志性穿着。'
                : isScene
                  ? '这个场景长什么样：空间结构、陈设、光线；不写剧情用途。'
                  : '这个道具长什么样：形状、材质、颜色、结构；不写人物、手和场景。'
            "
          />
          <p class="ae-hint">
            {{ referenceGeneration ? '选择「参考图 + 形象描述」时会使用这段已保存的形象描述。' : '这段直接进生成提示词。' }}
          </p>
          <div class="ae-actions">
            <button class="btn small primary" type="submit" :disabled="isRunning('visual')">保存</button>
            <button class="btn small" type="button" @click="editingVisual = false">取消</button>
          </div>
        </form>

        <template v-else>
          <p v-if="savedVisual" class="ae-desc">
            {{ savedVisual }}
          </p>
          <p v-else class="ae-empty">还没有形象描述</p>

          <p v-if="!shownImage" class="ae-warn">
            {{ isCharacter ? '缺少形象图' : isScene ? '缺少场景图' : '缺少道具图' }}，点击下方按钮去生成或上传
          </p>

          <fieldset v-if="useImageReference" class="ae-reference" :disabled="gen.active || !imageReferenceReady">
            <legend>生成依据</legend>
            <div class="ae-reference-content">
              <div class="ae-reference-source">
                <img :src="mediaUrl(referenceImage)" alt="本次生成的参考图" />
                <span>{{ isCharacter && !shownImage ? '参考主形象图' : `参考当前${imageNoun}` }}</span>
              </div>
              <div class="ae-reference-options">
                <label class="ae-reference-option">
                  <input v-model="referenceMode" type="radio" name="asset-reference-mode" value="reference-only" />
                  <span class="ae-reference-option-copy">
                    <strong>参考图模式</strong>
                    <small>按参考图还原主体、造型和画风。</small>
                  </span>
                </label>
                <label class="ae-reference-option">
                  <input v-model="referenceMode" type="radio" name="asset-reference-mode" value="reference-with-prompt" />
                  <span class="ae-reference-option-copy">
                    <strong>参考图 + 形象描述</strong>
                    <small>{{ savedVisual.trim() ? '以参考图为主，用已保存的形象描述补充细节。' : '形象描述为空，本次只使用参考图。' }}</small>
                  </span>
                </label>
              </div>
              <p v-if="createsSubLook" class="ae-reference-note">
                {{ tooManyLooks ? '已达 20 套形象上限，可选一套子形象继续生成。' : '生成成功后会新增一套子形象。' }}
              </p>
              <p v-if="!imageReferenceReady" class="ae-reference-note">当前图片模型需要开启参考图支持。</p>
            </div>
          </fieldset>

          <div class="ae-actions">
            <button
              v-if="jobFn"
              class="btn small primary"
              type="button"
              :disabled="isRunning('generateImage') || isRunning('image') || gen.active || tooManyLooks || (useImageReference && !imageReferenceReady)"
              @click="generateImage"
            >
              <template v-if="gen.active">◈ 生成中 {{ gen.seconds }}s</template>
              <template v-else>◈ {{ createsSubLook ? '生成子形象' : generateLabel }}</template>
            </button>
            <button class="btn small" type="button" :disabled="isRunning('image') || gen.active" @click="imageInput?.click()">
              ⤒ {{ uploadLabel }}
            </button>
            <button v-if="shownImage" class="ae-link danger" type="button" :disabled="gen.active || isRunning('clearImage')" @click="clearImage">
              清空图片
            </button>
          </div>
          <p v-if="!referenceGeneration && isCharacter && jobFn && !imageReferenceReady" class="ae-hint">
            当前图片服务不支持参考图，子形象重画会退化成纯文字生成。
          </p>
        </template>
      </article>

      <article ref="soundBlockEl" class="ae-block">
        <header class="ae-block-head">
          <h3>{{ t(isCharacter ? '角色音色' : isScene ? '场景环境声' : '道具音效') }}</h3>
        </header>
        <div v-if="isCharacter" class="ae-voice-fields">
          <div v-if="roleSpeechModels.length" class="ae-voice-field">
            <label for="ae-role-speech-model">{{ t('生成模型') }}</label>
            <select id="ae-role-speech-model" :value="selectedRoleSpeechModel" :disabled="gen.active || isRunning('voice') || isRunning('seedAudioVoice')"
              @change="roleSpeechModel = ($event.target as HTMLSelectElement).value">
              <option v-for="id in roleSpeechModels" :key="id" :value="id">{{ id }}</option>
            </select>
          </div>
          <div class="ae-voice-field">
            <label for="ae-role-speaker">{{ t(roleUsesSeedAudio ? '参考音色' : '配音音色') }}</label>
            <div class="ae-voice-row">
              <template v-if="roleUsesSeedAudio">
                <select id="ae-role-speaker" :value="asset.seedAudioVoice || ''"
                  :disabled="gen.active || isRunning('seedAudioVoice')" @change="saveSeedAudioVoice">
                  <option value="">{{ t('自动生成 / 使用已上传样音') }}</option>
                  <option v-for="id in seedAudioVoices" :key="id" :value="id">{{ voiceLabel(id) }}</option>
                </select>
              </template>
              <template v-else>
                <select id="ae-role-speaker" v-model="voiceDraft" :disabled="gen.active || isRunning('voice')" @change="onVoiceChange">
                  <option value="">{{ t('未绑定音色') }}</option>
                  <option v-for="v in voiceOptions" :key="v.id" :value="v.id">{{ v.label }}</option>
                </select>
              </template>
            </div>
          </div>
        </div>
        <p v-if="isCharacter && boundRoleVoice" class="ae-hint">
          {{ t('生成时使用所选音色「{0}」。取消绑定后可按文字描述生成。', voiceLabel(boundRoleVoice)) }}
        </p>
        <div v-else-if="isCharacter && roleUsesSeedAudio" class="ae-seed-inputs">
          <label class="ae-voice-field">
            <span>{{ t('生成提示词') }}</span>
            <textarea v-model="seedPrompt" class="ae-textarea" rows="3" maxlength="10000" :disabled="gen.active"
              :placeholder="t('描述对白、配乐、环境声或音效；留空则按角色资料生成样音')" />
          </label>
          <div class="ae-actions">
            <label v-for="type in seedReferenceTypes" :key="type.kind" class="btn small ae-upload-reference" :class="{ 'is-disabled': gen.active || isRunning('seedReference') }">
              {{ t(type.label) }}
              <input type="file" :accept="type.accept" :disabled="gen.active || isRunning('seedReference')" @change="uploadSeedReference(type.kind, $event)" />
            </label>
          </div>
          <div class="ae-voice-row">
            <input v-model="seedVideoAddress" class="ae-reference-address" type="text" :aria-label="t('参考视频地址')" :placeholder="t('可填写公网或 TOS 视频地址')" />
            <button class="btn small" type="button" :disabled="gen.active || !seedVideoAddress.trim()" @click="addSeedVideoAddress">{{ t('添加地址') }}</button>
          </div>
          <div v-for="(reference, index) in seedRefs" :key="`${reference.url}:${index}`" class="ae-seed-reference-row">
            <span>{{ reference.kind === 'audio' ? `@音频${seedRefs.slice(0, index + 1).filter((item) => item.kind === 'audio').length}` : t(reference.kind === 'image' ? '图片' : '视频') }} · {{ reference.name }}</span>
            <button class="btn small" type="button" :disabled="gen.active" @click="seedRefs = seedRefs.filter((_, i) => i !== index)">{{ t('移除') }}</button>
          </div>
          <p v-if="seedAudioInputError" class="ae-warn">{{ seedAudioInputError }}</p>
          <p v-else class="ae-hint">{{ t('支持纯文本、音频、图片、视频和音视频参考。图片不能与音频（含音色）或视频混用。') }}</p>
        </div>
        <div v-else-if="isCharacter" class="ae-seed-inputs">
          <label class="ae-voice-field">
            <span>{{ t('本次音色要求') }}</span>
            <textarea v-model="voiceDirection" class="ae-textarea" rows="2" maxlength="1500" :disabled="gen.active"
              :placeholder="t('例如：20岁女生，声音粗糙，豪爽。留空则按角色资料设计。')" />
          </label>
        </div>
        <div class="ae-actions ae-voice-actions">
          <button
            v-if="isCharacter"
            class="btn small primary"
            type="button"
            :disabled="!canGenerateVoice || changingRoleAudio || (!boundRoleVoice && roleUsesSeedAudio && (isRunning('seedReference') || !!seedAudioInputError))"
            :title="canGenerateVoice ? undefined : voiceGenerationHint"
            @click="designVoice"
          >{{ isRunning('designVoice') ? t('生成音色中…') : t(boundRoleVoice ? '按所选音色生成' : roleUsesSeedAudio ? '生成角色音频' : 'AI 生成音色') }}</button>
          <button class="btn small" type="button" :disabled="changingRoleAudio" @click="voiceInput?.click()">
            {{ isRunning('uploadVoice') ? t('上传中…') : t(hasRoleAudio ? '替换音频' : '上传参考声音') }}
          </button>
          <button
            v-if="hasRoleAudio"
            class="btn small ghost"
            type="button"
            :disabled="changingRoleAudio"
            @click="clearVoiceSample"
          >
            {{ t('移除音频') }}
          </button>
          <button v-if="isCharacter && !roleUsesSeedAudio" class="btn small" type="button" :disabled="gen.active" @click="openVoicePicker">▤ {{ t('从音色库选择') }}</button>
        </div>

        <p v-if="isCharacter && !canGenerateVoice" class="ae-hint">{{ voiceGenerationHint }}</p>
        <p v-if="isCharacter && voiceGenerationError" class="ae-warn" role="alert">{{ voiceGenerationError }}</p>
        <audio v-if="displayedAudio.url" :key="`${selectedRoleSpeechModel}:${displayedAudio.url}`" ref="voiceSampleEl"
          class="ae-audio" controls preload="metadata" :src="mediaUrl(displayedAudio.url)" />
        <p v-if="displayedAudio.name" class="ae-hint">{{ displayedAudio.name }}</p>
        <p v-if="displayedAudio.design" class="ae-voice-design">{{ displayedAudio.design }}</p>
        <div v-if="seedSegmentAudio" class="ae-actions">
          <span v-if="seedSegmentAudioBound" class="ae-hint">{{ t('已用作分段音色') }}</span>
          <button v-else type="button" class="btn small" :disabled="changingRoleAudio" @click="bindSeedSegmentAudio">
            {{ t('用作分段音色') }}
          </button>
        </div>
        <p v-else-if="isCharacter && roleUsesSeedAudio && asset.seedAudioVoice && !displayedAudio.url" class="ae-hint">
          {{ t('已选 Seed-Audio 音色；需要先生成一段角色声音，分段视频才能引用音频文件。') }}
        </p>
      </article>

      <!-- 音色：自定义音色整套入口。
           2026-11-20 用户要求「把自定义音色都先去掉，就用视频模型自己的声音，不要合成声音」，
           所以整块只在 voiceDesignEnabled 为真时出现；关掉时下面那个只读说明块顶上。 -->
      <article v-if="isCharacter && !roleUsesSeedAudio && voiceDesignEnabled" class="ae-block">
        <header class="ae-block-head">
          <h3>当前音色</h3>
        </header>


        <p v-if="!voiceDraft" class="ae-hint">
          当前未绑定声音，视频模型会自行为角色配音。
          如需指定声音，可从音色库选择。
        </p>
        <p v-else class="ae-hint">角色台词使用这个音色合成。</p>
        <!-- 口音统一交给视频模型自带：这是当前生成链路的实际行为，必须写清楚，
             否则用户会在配音工作台里翻半天找不到「口音」开关。 -->
        <p v-if="!voiceDesignEnabled" class="ae-hint">
          口音与音色当前统一由视频模型自带，不做后期替换。
        </p>

        <!-- AI 设计的音色：把「为什么是这把嗓子」写出来。
             只显示一个音色名的话，用户没法判断该不该信它。 -->
        <p v-if="voiceStyle || voiceReason || voicePitch" class="ae-voice-design">
          <span v-if="voiceStyle" class="ae-voice-style">{{ voiceStyle }}</span>
          <span v-if="voicePitch" class="ae-voice-pitch">
            音调 {{ voicePitch > 0 ? '+' : '' }}{{ voicePitch }} 半音
          </span>
          <!-- AI 写出的声音设定原文。它是判断依据，也是将来接真声音模型的输入；
               放在最后、字号更小，免得盖过音色名。 -->
          <span v-if="voiceSetting" class="ae-voice-setting">“{{ voiceSetting }}”</span>
          <span v-if="voiceReason" class="ae-voice-reason">{{ voiceReason }}</span>
        </p>

        <div class="ae-actions">
          <button
            v-if="voiceDraft"
            class="btn small"
            type="button"
            title="移除声音绑定，让视频模型自行为角色配音"
            :disabled="isRunning('voice')"
            @click="saveVoice('')"
          >
            ✕ 移除声音绑定
          </button>
          <button
            class="btn small"
            type="button"
            :disabled="voiceHistoryLoading"
            @click="loadVoiceHistory"
          >
            {{ voiceHistoryLoaded ? '↺ 刷新历史' : '⟳ 音色历史' }}
          </button>
        </div>

        <!-- 音色历史列表：加载后展示，每条可一键回滚。对齐 Tago voice-history。 -->
        <div v-if="voiceHistoryLoaded && voiceHistoryList.length" class="ae-voice-history">
          <p class="ae-history-label">音色历史（点击回滚）</p>
          <ul class="ae-history-list">
            <li
              v-for="entry in voiceHistoryList"
              :key="entry.id"
              class="ae-history-item"
              :class="{ current: (props.asset.speechVoice as any)?.voiceId === entry.voice.voiceId }"
            >
              <span class="ae-history-voice">{{ voiceLabel(entry.voice.voiceId) }}</span>
              <span v-if="entry.voice.pitch" class="ae-history-pitch">{{ entry.voice.pitch > 0 ? '+' : '' }}{{ entry.voice.pitch }} 半音</span>
              <span class="ae-history-src">{{ entry.source === 'ai' ? 'AI' : entry.source === 'rollback' ? '回滚' : '手动' }}</span>
              <span class="ae-history-time">{{ new Date(entry.savedAt).toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' }) }}</span>
              <button
                class="ae-link"
                type="button"
                :disabled="isRunning('voiceRollback')"
                @click="rollbackVoice(entry)"
              >
                用这个
              </button>
            </li>
          </ul>
        </div>
      </article>

      <!-- 删除整个资产：放在最底部，与上面的「编辑类」动作分开。
           二次确认做成内联条，不走全局 dialog —— 否则资产弹窗会被顶掉。 -->
      <article v-if="deleteFn" class="ae-block ae-danger-zone">
        <div v-if="!pendingDeleteAsset" class="ae-actions">
          <button
            class="ae-link danger"
            type="button"
            :disabled="isRunning('deleteAsset') || gen.active"
            @click="pendingDeleteAsset = true"
          >
            删除这个资产
          </button>
        </div>
        <div v-else class="ae-confirm-bar">
          <span>确定删除「{{ asset.name }}」？删除后不可恢复。</span>
          <div class="ae-actions">
            <button class="btn small danger" type="button" :disabled="isRunning('deleteAsset')" @click="deleteWholeAsset">
              {{ isRunning('deleteAsset') ? '删除中…' : '删除' }}
            </button>
            <button class="btn small" type="button" @click="pendingDeleteAsset = false">取消</button>
          </div>
        </div>
      </article>
    </section>

    <!-- 音色库：浮在弹窗内的选择面板（不再借用全局 dialog，避免把资产弹窗顶掉）。
         音色入口收起时整个浮层也不挂载 —— 否则残留的 openVoicePicker 调用会露出半屏面板。 -->
    <div v-if="voicePickerOpen && !roleUsesSeedAudio" class="ae-picker-mask" @click.self="voicePickerOpen = false">
      <section class="ae-picker">
        <header class="ae-picker-head">
          <div>
            <h3>从音色库选择</h3>
            <p>{{ asset.name }} · <a href="https://platform.minimax.cn/docs/faq/system-voice-id" target="_blank" rel="noopener noreferrer">MiniMax 官方系统音色表</a></p>
          </div>
          <button class="icon-btn" type="button" aria-label="关闭" @click="voicePickerOpen = false">×</button>
        </header>
        <input v-model="voiceSearch" class="ae-picker-search" type="search" placeholder="搜索音色名称" />
        <div class="ae-picker-grid">
          <article
            v-for="v in filteredVoices"
            :key="v.id"
            class="ae-voice-card"
            :class="{ picked: pickedVoice === v.id }"
            role="button"
            tabindex="0"
            @click="pickedVoice = v.id"
            @keydown.enter.prevent="pickedVoice = v.id"
          >
            <div class="ae-voice-card-top">
              <span class="ae-voice-icon">♫</span>
              <strong>{{ v.label }}</strong>
            </div>
            <small>{{ v.id }}</small>
          </article>
          <p v-if="!filteredVoices.length" class="ae-empty">没有匹配的音色</p>
        </div>
        <footer class="ae-picker-foot">
          <button class="btn" type="button" @click="voicePickerOpen = false">取消</button>
          <button class="btn primary" type="button" :disabled="isRunning('voice')" @click="confirmVoice">确认选择</button>
        </footer>
      </section>
    </div>

    <input ref="imageInput" type="file" accept="image/*" hidden @change="onImagePicked" />
    <input ref="voiceInput" type="file" accept=".mp3,.wav,audio/mpeg,audio/wav,audio/x-wav" hidden @change="onVoicePicked" />
  </div>

  <!-- ================= 声音素材（单栏） ================= -->
  <div v-else class="asset-manager">
    <p>{{ asset.description || '尚未填写描述' }}</p>
    <audio v-if="asset.audio" class="ae-audio" controls preload="none" :src="mediaUrl(asset.audio)" />
    <p v-else class="ae-empty">这段素材还没有生成音频。在配音工作台里用它生成后会出现。</p>
  </div>
</template>

<style scoped>
/* 两栏工作台：左形象、右资料。整块高度固定，两栏各自滚动。 */
.asset-editor {
  --ae-bg: #14171c;
  --ae-panel: #181c22;
  --ae-line: #262c35;
  --ae-text: #e6eaf1;
  --ae-muted: #8d96a6;
  --ae-accent: #6aa9ff;
  height: 100%;
  display: grid;
  grid-template-columns: minmax(300px, 40%) minmax(0, 1fr);
  color: var(--ae-text);
  overflow: hidden;
}

/* ---------- 左栏 ---------- */
.ae-visual {
  min-width: 0;
  padding: 18px 18px 24px;
  border-right: 1px solid var(--ae-line);
  background: var(--ae-bg);
  overflow: auto;
}
.ae-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  margin-bottom: 14px;
}
.ae-head h3 {
  margin: 0;
  font-size: 13px;
  font-weight: 500;
  color: var(--ae-muted);
  letter-spacing: 0.04em;
}
.ae-head-tools {
  display: flex;
  align-items: center;
  gap: 12px;
}
.ae-link {
  padding: 0;
  border: 0;
  background: none;
  color: var(--ae-muted);
  font-size: 12px;
  cursor: pointer;
}
.ae-link:hover:not(:disabled) {
  color: var(--ae-accent);
}
.ae-link.danger { color: #b52d36; }
:global(html:not([data-theme='light']) .asset-editor .ae-link.danger) { color: #ff9da3; }
:global(html:not([data-theme='light']) .asset-editor .ae-link.danger:hover:not(:disabled)) { color: #ffd0d3; }
.ae-link:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

/* ---------- 生成中反馈 ---------- */
.ae-gen {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 12px;
  padding: 9px 10px;
  border: 1px solid #2f3d4f;
  border-radius: 9px;
  background: #17202c;
  color: var(--ae-text);
}
.ae-gen.failed {
  border-color: #5a2b2b;
  background: #2a181a;
}
.ae-gen.done {
  border-color: #2b4a35;
  background: #16241b;
}
.ae-gen-body {
  display: grid;
  gap: 3px;
  min-width: 0;
  flex: 1;
}
.ae-gen-body strong {
  font-size: 12.5px;
  font-weight: 600;
}
.ae-gen-body small {
  color: var(--ae-muted);
  font-size: 11.5px;
  line-height: 1.45;
}
.ae-gen-bar {
  height: 4px;
  margin-top: 3px;
  border-radius: 2px;
  background: #0b0f14;
  overflow: hidden;
}
.ae-gen-bar i {
  display: block;
  height: 100%;
  background: linear-gradient(90deg, #3f7fd6, #6aa9ff);
  transition: width 0.4s ease;
}
.ae-gen-pct {
  flex: 0 0 auto;
  color: var(--ae-accent);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.ae-spin {
  flex: 0 0 auto;
  width: 14px;
  height: 14px;
  border: 2px solid #ffffff2e;
  border-top-color: var(--ae-accent);
  border-radius: 50%;
  animation: ae-spin 0.9s linear infinite;
}
@keyframes ae-spin {
  to {
    transform: rotate(360deg);
  }
}
/* 图上的遮罩：一眼看出是哪张图在重画 */
.ae-cover {
  position: absolute;
  inset: 0;
  display: grid;
  place-content: center;
  justify-items: center;
  gap: 6px;
  background: #0b0e12b8;
  backdrop-filter: blur(1px);
}
.ae-cover-text {
  color: var(--ae-text);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}

.ae-looks {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.ae-looks.single {
  grid-template-columns: minmax(0, 1fr);
}
.ae-look {
  width: 100%;
  padding: 6px 6px 10px;
  border: 1px solid var(--ae-line);
  border-radius: 10px;
  background: var(--ae-panel);
  color: inherit;
  text-align: left;
  cursor: pointer;
  transition: border-color 0.15s, background 0.15s;
}
.ae-look:hover {
  border-color: #3b4654;
}
.ae-look.selected {
  border-color: var(--ae-accent);
  background: #1b2330;
  box-shadow: 0 0 0 1px var(--ae-accent) inset;
}
.ae-look-frame {
  position: relative;
  display: grid;
  place-items: center;
  height: 132px;
  border-radius: 7px;
  background: #0f1217;
  overflow: hidden;
}
.ae-look-frame img {
  width: 100%;
  height: 100%;
  object-fit: contain;
}
.ae-look-frame.is-scene-frame {
  height: auto;
  aspect-ratio: 16 / 9;
  min-height: 132px;
  max-height: 50dvh;
}
.ae-look-frame.is-scene-frame > img {
  position: absolute;
  inset: 0;
  display: block;
}
.ae-look-empty {
  color: var(--ae-muted);
  font-size: 12px;
}
.ae-look-zoom {
  position: absolute;
  top: 4px;
  right: 4px;
  width: 22px;
  height: 22px;
  border: 1px solid var(--ae-line);
  border-radius: 6px;
  background: #0b0e12cc;
  color: var(--ae-muted);
  font-size: 12px;
  line-height: 1;
  cursor: zoom-in;
  opacity: 0;
  transition: opacity 0.12s;
}
.ae-look:hover .ae-look-zoom {
  opacity: 1;
}
/* 删除子形象：卡片左上角。
   默认就显示（半透明）——只在 hover 时出现的话，用户根本不知道有这功能；
   颜色做成暗红，和「预览 / 选形象」这类中性操作用色区分开。 */
.ae-look-del {
  position: absolute;
  top: 4px;
  left: 4px;
  width: 22px;
  height: 22px;
  border: 1px solid #4a2b2b;
  border-radius: 6px;
  background: #2a181acc;
  color: #d98a8a;
  font-size: 11px;
  line-height: 1;
  cursor: pointer;
  opacity: 0.8;
  transition: opacity 0.12s, color 0.12s, border-color 0.12s;
}
.ae-look:hover .ae-look-del {
  opacity: 1;
}
.ae-look-del:hover:not(:disabled) {
  color: #ffb3b3;
  border-color: #7d3a3a;
}
.ae-look-del:disabled {
  opacity: 0.35;
  cursor: not-allowed;
}
/* 卡片内二次确认：不打开全局弹窗，避免把资产弹窗顶掉 */
.ae-look-ask {
  position: absolute;
  inset: 0;
  z-index: 3;
  display: grid;
  place-content: center;
  justify-items: center;
  gap: 8px;
  padding: 6px;
  background: #0b0e12e6;
  text-align: center;
}
.ae-look-ask > span {
  color: var(--ae-text);
  font-size: 12px;
  line-height: 1.4;
  word-break: break-all;
}
.ae-look-ask-actions {
  display: flex;
  gap: 6px;
}
.ae-look-name {
  display: block;
  margin-top: 8px;
  padding: 0 4px;
  font-size: 12px;
  color: var(--ae-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ae-look-add {
  border-style: dashed;
  color: var(--ae-muted);
  font-size: 12px;
  text-align: center;
}
.ae-look-add .ae-look-frame {
  background: #12151a;
  border: 1px dashed var(--ae-line);
}
.ae-look-add:hover:not(:disabled) {
  color: var(--ae-accent);
  border-color: var(--ae-accent);
}

.ae-create {
  display: grid;
  gap: 10px;
  margin-top: 14px;
  padding: 12px;
  border: 1px solid var(--ae-line);
  border-radius: 10px;
  background: var(--ae-panel);
}
.ae-create input,
.ae-create textarea,
.ae-create select {
  width: 100%;
  box-sizing: border-box;
  padding: 8px 10px;
  border: 1px solid var(--ae-line);
  border-radius: 7px;
  background: #10141a;
  color: var(--ae-text);
  font-size: 12px;
}
.ae-field {
  display: grid;
  gap: 6px;
  font-size: 12px;
  color: var(--ae-muted);
}
.ae-count {
  width: auto !important;
}

.ae-hint {
  margin: 10px 0 0;
  font-size: 11px;
  line-height: 1.7;
  color: var(--ae-muted);
}
.ae-empty {
  margin: 8px 0 0;
  font-size: 12px;
  line-height: 1.8;
  color: var(--ae-muted);
}
.ae-empty.inline {
  display: inline;
  margin: 0;
}

.ae-history {
  margin-top: 16px;
  border: 1px solid var(--ae-line);
  border-radius: 10px;
  padding: 10px 12px;
  background: var(--ae-panel);
}
.ae-history summary {
  cursor: pointer;
  font-size: 12px;
  color: var(--ae-muted);
}
.ae-history-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
  margin-top: 10px;
}
.ae-history-item img {
  width: 100%;
  height: 96px;
  object-fit: contain;
  border-radius: 7px;
  background: #0f1217;
  cursor: zoom-in;
}
.ae-history-item .btn {
  width: 100%;
  margin-top: 6px;
}

/* ---------- 右栏 ---------- */
.ae-info {
  min-width: 0;
  padding: 18px 26px 30px;
  overflow: auto;
}
.ae-status {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 14px;
}
.ae-status strong {
  font-size: 15px;
  font-weight: 600;
}
.ae-chip {
  padding: 2px 8px;
  border: 1px solid var(--ae-line);
  border-radius: 999px;
  font-size: 11px;
  color: var(--ae-muted);
}
.ae-chip.warn {
  border-color: #6a5a2c;
  color: #e3c56b;
}

.ae-block {
  padding: 18px 0;
  border-top: 1px solid var(--ae-line);
}
.ae-block:first-of-type {
  border-top: 0;
  padding-top: 0;
}
.ae-block-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 10px;
}
.ae-block-head h3 {
  margin: 0;
  font-size: 13px;
  font-weight: 500;
  color: var(--ae-muted);
}
.ae-edit {
  padding: 5px 10px;
  border: 1px solid var(--ae-line);
  border-radius: 7px;
  background: var(--ae-panel);
  color: var(--ae-text);
  font-size: 12px;
  cursor: pointer;
}
.ae-edit:hover {
  border-color: #3b4654;
}

.ae-desc {
  margin: 0 0 12px;
  font-size: 13px;
  line-height: 1.9;
  color: var(--ae-text);
  white-space: pre-wrap;
}
.ae-desc.muted {
  color: var(--ae-muted);
}
.ae-desc.clipped {
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.ae-collapse {
  display: block;
  margin-left: auto;
  padding: 3px 10px;
  border: 1px solid var(--ae-line);
  border-radius: 7px;
  background: none;
  color: var(--ae-muted);
  font-size: 11px;
  cursor: pointer;
}

.ae-grid2 {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px 18px;
}
.ae-facts {
  margin: 12px 0;
  padding: 12px 14px;
  border: 1px solid var(--ae-line);
  border-radius: 10px;
  background: var(--ae-panel);
}
.ae-fact {
  display: flex;
  gap: 10px;
  font-size: 12px;
}
.ae-fact small {
  flex: 0 0 40px;
  color: var(--ae-muted);
}
.ae-fact span {
  color: var(--ae-text);
}

.ae-tagrow {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
}
/* 未识别字段：虚线小按钮，点一下进编辑表单自己填 */
.ae-missing {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
}
.ae-fill {
  padding: 4px 9px;
  border: 1px dashed #3b4654;
  border-radius: 7px;
  background: transparent;
  color: var(--ae-muted);
  font-size: 11.5px;
  cursor: pointer;
}
.ae-fill:hover {
  border-color: var(--ae-accent);
  color: var(--ae-accent);
}
.ae-fill.inline {
  margin-left: 2px;
}
.ae-hint.accent {
  color: var(--ae-accent);
}
.ae-tagrow-label {
  flex: 0 0 150px;
  font-size: 12px;
  color: var(--ae-muted);
  white-space: nowrap;
}
.ae-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 6px;
}
.ae-tag {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 3px 9px;
  border: 1px solid var(--ae-line);
  border-radius: 6px;
  background: var(--ae-panel);
  font-size: 12px;
  color: var(--ae-text);
}
.ae-tag button {
  border: 0;
  background: none;
  color: var(--ae-muted);
  font-size: 13px;
  line-height: 1;
  cursor: pointer;
}
.ae-tag button:hover {
  color: #ff8a8a;
}
.ae-tag-input {
  min-width: 120px;
  padding: 4px 8px;
  border: 1px dashed var(--ae-line);
  border-radius: 6px;
  background: none;
  color: var(--ae-text);
  font-size: 12px;
}

.ae-warn {
  margin: 10px 0 0;
  font-size: 12px;
  line-height: 1.8;
  color: #e3c56b;
}
.ae-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
}

/* 危险区：删除整个资产。单独放在弹窗最底部，用一道细线把它和编辑类动作分开 ——
   删除是不可逆操作，不能让它在视觉上和「保存名称」混在同一组里。
   配色跟随弹窗自身（.asset-editor 是一块固定的深色面板，不随站点主题变），
   所以这里直接用深色底 + 暖红字，不引 light/dark 两套。 */
.ae-danger-zone {
  margin-top: 18px;
  padding-top: 14px;
  border-top: 1px solid var(--ae-line);
}
.ae-confirm-bar {
  display: grid;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid #5d2a2e;
  border-radius: 8px;
  background: #2a1719;
  color: #f2a9a4;
  font-size: 12px;
  line-height: 1.7;
}
.ae-danger-zone .ae-actions {
  margin-top: 0;
}

.ae-form {
  display: grid;
  gap: 12px;
}

.ae-reference {
  min-width: 0;
  margin: 16px 0 0;
  padding: 12px 14px 14px;
  border: 1px solid var(--ae-line);
  border-radius: 10px;
  background: var(--ae-panel);
}

.ae-reference legend {
  padding: 0 6px;
  font-size: 13px;
  font-weight: 600;
  line-height: 1.5;
}

.ae-reference-content {
  display: grid;
  gap: 12px;
}

.ae-reference-source {
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 13px;
  line-height: 1.5;
}

.ae-reference-source img {
  flex: none;
  width: 76px;
  height: 52px;
  margin: 0;
  border-radius: 6px;
  background: #10141a;
  object-fit: contain;
}

.ae-reference-options {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 13rem), 1fr));
  gap: 10px;
}

.ae-reference-option {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  align-items: start;
  gap: 10px;
  min-width: 0;
  margin: 0;
  padding: 10px 12px;
  border: 1px solid var(--ae-line);
  border-radius: 8px;
  background: var(--ae-bg);
  cursor: pointer;
}

.ae-reference-option:has(input:checked) {
  border-color: var(--ae-accent);
  background: #1b2330;
}

.ae-reference-option:has(input:focus-visible) {
  outline: 2px solid var(--ae-accent);
  outline-offset: 2px;
}

.ae-reference:disabled .ae-reference-option {
  cursor: default;
  opacity: 0.7;
}

.ae-reference-option input {
  width: 16px;
  height: 16px;
  margin: 2px 0 0;
  padding: 0;
  accent-color: var(--ae-accent);
}

.ae-reference-option-copy {
  display: grid;
  gap: 4px;
  min-width: 0;
  line-height: 1.5;
}

.ae-reference-option-copy strong {
  font-size: 13px;
  font-weight: 600;
}

.ae-reference-option-copy small,
.ae-reference-note {
  margin: 0;
  color: var(--ae-muted);
  font-size: 12px;
  line-height: 1.6;
  white-space: normal;
  overflow-wrap: anywhere;
}
.ae-form input,
.ae-form textarea,
.ae-form select,
.ae-textarea {
  width: 100%;
  box-sizing: border-box;
  padding: 9px 11px;
  border: 1px solid var(--ae-line);
  border-radius: 8px;
  background: #10141a;
  color: var(--ae-text);
  font-size: 13px;
  line-height: 1.7;
}
.ae-form input:focus,
.ae-form textarea:focus,
.ae-textarea:focus {
  outline: none;
  border-color: var(--ae-accent);
}
.ae-textarea {
  resize: vertical;
}

/* ---------- 音色 ---------- */
.ae-voice-fields {
  display: grid;
  gap: 10px;
  margin-bottom: 12px;
}
.ae-voice-field {
  display: grid;
  gap: 5px;
  min-width: 0;
}
.ae-voice-field label {
  font-size: 12px;
  color: var(--ae-muted, #8491a2);
}
.ae-voice-row {
  display: flex;
  align-items: center;
  gap: 10px;
}
.ae-voice-field select {
  width: 100%;
  min-height: 38px;
  flex: 1 1 auto;
  min-width: 0;
  padding: 9px 11px;
  border: 1px solid var(--ae-line);
  border-radius: 8px;
  background: #10141a;
  color: var(--ae-text);
  font-size: 13px;
}
.ae-voice-row .btn { flex-shrink: 0; }
.ae-voice-actions { margin-top: 12px; }
.ae-seed-inputs { display: grid; gap: 9px; }
.ae-seed-inputs textarea, .ae-reference-address { background: #10141a; color: var(--ae-text); border: 1px solid var(--ae-line); border-radius: 7px; padding: 8px 10px; }
.ae-reference-address { flex: 1; min-width: 0; }
.ae-seed-reference-row { display: flex; justify-content: space-between; gap: 8px; align-items: center; font-size: 12px; overflow-wrap: anywhere; }
.ae-upload-reference { position: relative; }
.ae-upload-reference input { position: absolute; width: 100%; height: 100%; inset: 0; opacity: 0; cursor: pointer; }
.ae-upload-reference:focus-within { outline: 2px solid currentColor; }
.ae-upload-reference.is-disabled { opacity: .6; }
.ae-audio {
  width: 100%;
  margin-top: 12px;
  height: 34px;
}

.ae-voice-design {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 6px 10px;
  margin: 6px 0 0;
}
.ae-voice-style {
  font-size: 12px;
  color: #9fd8c4;
}
.ae-voice-pitch {
  font-size: 11px;
  color: #a8b6c8;
  border: 1px solid #33404e;
  border-radius: 4px;
  padding: 0 6px;
  line-height: 1.7;
  font-variant-numeric: tabular-nums;
}
.ae-voice-setting {
  flex: 1 1 100%;
  font-size: 11px;
  color: #8fb0c9;
  line-height: 1.7;
  font-style: italic;
}
.ae-voice-reason {
  flex: 1 1 100%;
  font-size: 11px;
  color: #7f8b9b;
  line-height: 1.7;
}

/* ---------- 音色历史 ---------- */
.ae-voice-history {
  margin-top: 12px;
  border: 1px solid var(--ae-line);
  border-radius: 8px;
  overflow: hidden;
}
.ae-history-label {
  font-size: 11px;
  color: var(--ae-muted);
  padding: 6px 12px;
  background: var(--ae-panel);
  border-bottom: 1px solid var(--ae-line);
  margin: 0;
}
.ae-history-list {
  list-style: none;
  margin: 0;
  padding: 0;
}
.ae-history-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 12px;
  font-size: 12px;
  border-bottom: 1px solid var(--ae-line);
}
.ae-history-item:last-child {
  border-bottom: none;
}
.ae-history-item.current {
  background: #1b2330;
}
.ae-history-voice {
  flex: 0 0 auto;
  font-weight: 500;
  color: var(--ae-fg);
}
.ae-history-pitch {
  flex: 0 0 auto;
  font-size: 11px;
  color: #a8b6c8;
  border: 1px solid #33404e;
  border-radius: 4px;
  padding: 0 5px;
  line-height: 1.6;
  font-variant-numeric: tabular-nums;
}
.ae-history-src {
  flex: 0 0 auto;
  font-size: 10px;
  color: var(--ae-muted);
  background: #1f2a38;
  border-radius: 3px;
  padding: 1px 5px;
}
.ae-history-time {
  flex: 1 1 auto;
  font-size: 11px;
  color: var(--ae-muted);
  text-align: right;
}
.ae-history-item .ae-link {
  flex: 0 0 auto;
  font-size: 11px;
}

/* ---------- 音色库浮层 ---------- */
.ae-picker-mask {
  position: fixed;
  inset: 0;
  z-index: 20;
  display: grid;
  place-items: center;
  padding: 24px;
  background: #05080ccc;
}
.ae-picker {
  display: flex;
  flex-direction: column;
  width: min(760px, 92vw);
  max-height: min(78vh, 720px);
  padding: 18px 20px;
  border: 1px solid var(--ae-line);
  border-radius: 14px;
  background: #161a20;
  box-shadow: 0 30px 80px #0009;
}
.ae-picker-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}
.ae-picker-head h3 {
  margin: 0;
  font-size: 15px;
}
.ae-picker-head p {
  margin: 4px 0 0;
  font-size: 12px;
  color: var(--ae-muted);
}
.ae-picker-search {
  margin: 14px 0 12px;
  padding: 9px 12px;
  border: 1px solid var(--ae-line);
  border-radius: 8px;
  background: #10141a;
  color: var(--ae-text);
  font-size: 13px;
}
.ae-picker-grid {
  flex: 1 1 auto;
  min-height: 0;
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
  overflow: auto;
  padding-right: 4px;
}
.ae-voice-card {
  display: grid;
  gap: 6px;
  padding: 10px 12px;
  border: 1px solid var(--ae-line);
  border-radius: 9px;
  background: var(--ae-panel);
  color: inherit;
  cursor: pointer;
}
.ae-voice-card:hover {
  border-color: #3b4654;
}
.ae-voice-card.picked {
  border-color: var(--ae-accent);
  background: #1b2330;
}
.ae-voice-card-top {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
}
.ae-voice-icon {
  color: var(--ae-accent);
}
.ae-voice-card small {
  color: var(--ae-muted);
  font-size: 11px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ae-picker-foot {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  padding-top: 14px;
  margin-top: 12px;
  border-top: 1px solid var(--ae-line);
}

.asset-manager {
  padding: 4px 0;
}

@media (max-width: 720px) {
  .asset-editor {
    grid-template-columns: minmax(0, 1fr);
    align-content: start;
    overflow: auto;
  }

  .ae-visual,
  .ae-info {
    padding: 16px;
    overflow: visible;
  }

  .ae-visual {
    border-right: 0;
    border-bottom: 1px solid var(--ae-line);
  }
}
</style>
