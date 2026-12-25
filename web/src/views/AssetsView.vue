<script setup lang="ts">
/**
 * 资产中心，对应原项目 app.js:325 的 assets()。
 *
 * 结构逐项照抄：
 *   .tago-assets > .assets-page-heading
 *   .asset-center-layout > aside.folder-sidebar + section.asset-center-main
 *   section 内顺序：workflowTools.assetSearch()（.tm-management-toolbar）
 *                  → 归档切换按钮 → .asset-center-toolbar（tabs + actions）
 *                  → 分组或 empty()
 *
 * 数据全部走真实接口：GET /assets（全局库 + 各项目资产合并）、GET/POST/PATCH /folders、
 * POST /assets（新建）、PATCH /assets/:id（编辑/归档）、POST /assets/organize（批量整理）。
 */
import { computed, h, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import AssetCard from '@/components/AssetCard.vue'
import AssetManagerDialog from '@/components/AssetManagerDialog.vue'
import { assetKinds, kinds } from '@/utils/format'
import { toast } from '@/composables/toast'
import { billingApi, type QuoteResult } from '@/api/billing'
import { confirmQuote } from '@/composables/billingDialogs'
import { confirmDialog, promptDialog, formDialog } from '@/composables/confirm'
import { openDialog, closeDialog } from '@/composables/dialog'
import {
  uploadMedia,
  listLibraryAssets,
  createLibraryAsset,
  patchLibraryAsset,
  deleteLibraryAsset,
  organizeAssets,
  listFolders,
  addFolder,
  renameFolder,
  enqueueLibraryJob,
  getLibraryAsset,
  listJobsPage,
  getJob,
  getConfig,
  type LibraryEntry,
  type StudioConfig,
} from '@/api/workspace'
import { waitJob, onJobEvent, jobStream } from '@/composables/useJobEvents'
import type { Asset, AssetKind } from '@/types'
import { t } from '@/i18n'

const entries = ref<LibraryEntry[]>([])
const folders = ref<{ id: string; name: string }[]>([])
const loading = ref(false)
const working = ref(false)
const folderId = ref('')
const assetFilter = ref<string>('all')
const archiveView = ref(false)
const search = ref('')
/** 批量整理选中的资产 id */
const picked = ref<Set<string>>(new Set())
/** 正在删除的资产 id（按条锁定，不锁整页） */
const deleting = ref<Set<string>>(new Set())

// ---- 生成 / 重绘 ----
/** /config：运行模式与模型就绪状态（对齐原版 state.config.imageReady 的禁用条件） */
const config = ref<StudioConfig | null>(null)
/** 正在生图的资产 id：卡片按钮显示「生成中…」并置灰，避免重复提交 */
const generating = ref<Set<string>>(new Set())

const imageUnavailable = computed(
  () => config.value?.mode === 'live' && config.value?.imageReady === false,
)
const imageHint = computed(() => (imageUnavailable.value ? t('图片模型未配置，可先上传图片') : ''))
/** 资产中心生图模型：只列当前套餐开放的图片模型。 */
const assetImageModel = ref('')
const assetImageModelOptions = computed(() => {
  const list = config.value?.imageModels?.length
    ? config.value.imageModels
    : (config.value?.imageModel ? [config.value.imageModel] : [])
  return [...new Set(list.filter(Boolean))]
})
const assetImageModelValue = computed({
  get: () => assetImageModel.value || config.value?.imageModel || '',
  set: (value: string) => { assetImageModel.value = value },
})

/** 后台配了别名就显示别名，模型 ID 仍用 value 原值。 */
function imageModelLabel(model: string) {
  return config.value?.modelAliases?.[`image:${model}`] || model
}
watch([assetImageModelOptions, () => config.value?.imageModel], () => {
  const list = assetImageModelOptions.value
  if (!list.includes(assetImageModel.value)) {
    const preferred = config.value?.imageModel || ''
    assetImageModel.value = list.includes(preferred) ? preferred : (list[0] || '')
  }
}, { immediate: true })

async function loadConfig() {
  try {
    config.value = await getConfig()
  } catch {
    // 配置拿不到就不拦生成：真正的拦截在后端（缺哪个模型会由 provider 报出来）
  }
}

// ---- 分页/渐进加载 ----
const PAGE = 60
const hasMore = ref(false)
const loadingMore = ref(false)

/** 顶栏统计：按类型数一遍在用的资产（归档的不算），点击等于切 tab */
const tally = computed(() => {
  const map: Record<string, number> = {}
  for (const { asset } of entries.value) {
    if (asset.archived) continue
    map[asset.kind] = (map[asset.kind] || 0) + 1
  }
  return map
})

/**
 * 页签只列角色/场景/道具。
 *
 * 音色链路已下线（2026-11-20）：口音与音色统一由视频模型自带，
 * 再给「音色」页签等于把一个不生效的分类摆在最显眼处。
 * 历史 voice 资产不会消失 —— 它们归在「所有资产」里，仍可查看、归档、删除；
 * utils/format.ts::kinds 保留 voice 一项正是为了这些老卡片有名字可显示。
 */
const tabs = computed(() => [['all', '所有资产'] as const, ...Object.entries(assetKinds)])

async function load() {
  loading.value = true
  try {
    const [a, f] = await Promise.all([listLibraryAssets({ limit: PAGE, offset: 0 }), listFolders()])
    entries.value = a
    hasMore.value = a.length === PAGE
    folders.value = f
  } catch (err) {
    toast(err instanceof Error ? err.message : '加载资产失败', true)
  } finally {
    loading.value = false
  }
}

/** 继续取下一页；筛选/搜索后不够用时也会调用（见 ensureEnough） */
async function loadMore() {
  if (!hasMore.value || loadingMore.value) return
  loadingMore.value = true
  try {
    const next = await listLibraryAssets({ limit: PAGE, offset: entries.value.length })
    entries.value = [...entries.value, ...next]
    hasMore.value = next.length === PAGE
  } catch (err) {
    toast(err instanceof Error ? err.message : '加载更多失败', true)
  } finally {
    loadingMore.value = false
  }
}

/** 归档视图过滤 + 文件夹过滤 + tab 过滤 + 搜索（服务端返回全集，本地过滤与原版等价） */
const visible = computed(() => {
  const q = search.value.trim().toLowerCase()
  return entries.value.filter(({ asset }) => {
    if (Boolean(asset.archived) !== archiveView.value) return false
    if (assetFilter.value !== 'all' && asset.kind !== assetFilter.value) return false
    if (folderId.value) {
      const entry = entries.value.find((e) => e.asset.id === asset.id)
      if (!entry || entry.folderId !== folderId.value) return false
    }
    return !q || `${asset.name} ${asset.description || ''}`.toLowerCase().includes(q)
  })
})

/** 对应 Object.entries(kinds).filter(...).map(...)：有资产才渲染分组（保留 entry，projectId 要传给卡片） */
const groups = computed(() =>
  Object.entries(kinds)
    .filter(([key]) => assetFilter.value === 'all' || assetFilter.value === key)
    .map(([key, label]) => {
      const full = visible.value.filter((e) => e.asset.kind === key)
      const cap = groupCaps.value[key] ?? GROUP_PAGE
      return {
        key,
        label,
        list: full.slice(0, cap),
        total: full.length,
        hidden: Math.max(0, full.length - cap),
      }
    })
    .filter((g) => g.total > 0),
)

// ---- 分组内分页：角色/场景/道具各自展示前 GROUP_PAGE 张，其余折叠进「加载更多」 ----
// 数据仍走全局 limit/offset（服务端一次 60 条），分组只是展示层的折叠；
// 组内缓冲不够时 openMore 会自动续拉下一页。
const GROUP_PAGE = 12
const groupCaps = ref<Record<string, number>>({})

function openMoreGroup(key: string) {
  groupCaps.value = { ...groupCaps.value, [key]: (groupCaps.value[key] ?? GROUP_PAGE) + GROUP_PAGE }
  // 该组已加载的条数不足以填满新上限，且服务端还有下一页 → 续拉
  const full = visible.value.filter((e) => e.asset.kind === key).length
  if (full < (groupCaps.value[key] ?? GROUP_PAGE) && hasMore.value) void loadMore()
}

// 筛选/搜索变化后重置各组的展开数，避免「搜出 3 条却折叠着旧上限」
watch([search, assetFilter, folderId, archiveView], () => {
  groupCaps.value = {}
})

/**
 * 筛选条件变化后，如果当前已加载的数据没有命中，自动续拉下一页
 * （最多 5 页）。这样「搜索」不会因为分页只搜到第一页，
 * 同时仍然不会一次性下载全库。
 */
watch([search, assetFilter, folderId, archiveView], () => {
  let guard = 0
  const step = () => {
    if (!hasMore.value || loadingMore.value || visible.value.length > 0 || guard >= 5) return
    guard += 1
    void loadMore().then(step)
  }
  step()
})

function fail(err: unknown, fallback = '操作失败') {
  toast(err instanceof Error ? err.message : fallback, true)
}

// ---------- 文件夹 ----------

async function createFolder() {
  const name = await promptDialog(t('文件夹名称'), '')
  if (name === null || !name.trim()) return
  try {
    const f = await addFolder(name.trim())
    folders.value.push(f)
    toast(t('文件夹已创建'))
  } catch (err) {
    fail(err, '创建文件夹失败')
  }
}

async function doRenameFolder(f: { id: string; name: string }) {
  const name = await promptDialog(t('新的文件夹名称'), f.name)
  if (name === null || !name.trim() || name.trim() === f.name) return
  try {
    const updated = await renameFolder(f.id, name.trim())
    f.name = updated.name
    toast(t('文件夹已重命名'))
  } catch (err) {
    fail(err, '重命名失败')
  }
}

// ---------- 新建资产 ----------

async function createAsset(kind: AssetKind, label: string) {
  const values = await formDialog(
    t('新建资产'),
    [
      {
        name: 'kind',
        label: t('资产类型'),
        type: 'select',
        value: kind,
        // 新建只给角色/场景/道具：音色链路已关闭（见 utils/format.ts::assetKinds）。
        // 但历史音色资产仍要能显示 —— 那是 kinds 的事，和这里的下拉无关。
        options: Object.entries(assetKinds) as Array<[string, string]>,
      },
      { name: 'name', label: t('名称'), type: 'text', maxlength: 80, required: true },
      {
        name: 'description',
        label: t('描述与形象设定'),
        type: 'textarea',
        maxlength: 4000,
        placeholder: t('描述外观、服装、性格或场景结构…'),
      },
    ],
    { submitText: t('添加资产') },
  )
  if (!values) return
  try {
    const entry = await createLibraryAsset({
      kind: values.kind,
      name: values.name.trim(),
      description: values.description,
    })
    entries.value.push(entry)
    toast(`${label}已创建`)
  } catch (err) {
    fail(err, '创建资产失败')
  }
}

// ---------- 编辑 / 上传图片 ----------

/**
 * 资产弹窗：mode=detail 编辑（左右两栏详情），mode=manage 形象管理（单栏）。
 * 弹窗内部自己调 PATCH，改完后把最新资产回写进 entries 列表，保持卡片同步。
 */
/**
 * 弹窗内提交资产库生成任务（AssetManagerDialog 的 jobFn）。
 *
 * 与卡片上的「生成 / 重绘」同一条接口（POST /assets/:id/jobs），区别只在于
 * 这里由弹窗自己决定 kind 与 appearanceId：
 *   - image：单套造型；
 *   - batch：一次提交多个生成目标。
 *
 * 不在弹窗里等任务结束：生图要轮询到出图，占着 await 会把弹窗上的按钮锁成
 * 「点一下就没反应」——那正是之前那个 bug 的观感。这里只负责入队，把 job id 交给
 * 弹窗自己盯（AssetManagerDialog 的 followJob 会显示进度条、已用秒数和失败原因），
 * 出图由 SSE（onLibraryJob）把卡片和弹窗里的图一起刷新。
 */
async function runLibraryJob(kind: string, input: Record<string, unknown>, doneMsg: string,
  confirm?: (quote: QuoteResult) => Promise<boolean>): Promise<string | false> {
  if ((kind === 'image' || kind === 'batch') && imageUnavailable.value) {
    // 抛出去让弹窗的失败横幅显示原话（toast 会被用户正在看的弹窗挡住）
    throw new Error(imageHint.value)
  }
  // 批量生成的载荷只有 targets，没有顶层 assetId ——
  // 它是同一个资产的多套造型批量出图，归属仍是当前资产。
  // 之前这里硬取 input.assetId 直接抛「缺少资产 id」，用户点了按钮什么反应都没有。
  const targets = Array.isArray(input.targets)
    ? (input.targets as Array<Record<string, unknown>>)
    : []
  const assetId =
    String(input.assetId || '') ||
    String(targets[0]?.assetId || '')
  if (!assetId) throw new Error('缺少资产 id')
  const selectedModel = (kind === 'image' || kind === 'batch') && input.model === undefined && assetImageModelValue.value
    ? { model: assetImageModelValue.value }
    : {}
  const jobInput = {
    ...input,
    ...selectedModel,
    ...(targets.length ? { targets: targets.map((target) => ({ ...target, assetId })) } : {}),
  }
  const { data: quote } = await billingApi.libraryQuote(assetId, { ...jobInput, kind })
  if (quote.required && !(await (confirm || confirmQuote)(quote))) return false
  markGenerating(assetId, true)
  try {
    const job = await enqueueLibraryJob(assetId, {
      kind,
      input: jobInput,
      quoteHash: quote.hash,
      idempotencyKey: `${assetId}:${kind}:${Date.now()}`,
    })
    toast(doneMsg)
    return job.id
  } catch (err) {
    markGenerating(assetId, false)
    throw err
  }
}

function openManager(asset: Asset, mode: 'detail' | 'manage' = 'manage') {
  const voice = asset.kind === 'voice'
  // 对齐原版：单栏 legacyShow() 只服务音色资产，其它资产一律左右两栏 show()。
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
      // 资产中心也要能出图（尤其是「AI 识别子图」）：不注入 jobFn 的话
      // 弹窗里那些生成入口（含新加的识别按钮）根本不会渲染。
      jobFn: runLibraryJob,
      // 生图结果由 worker 写库，弹窗手里是打开时的快照 —— 任务结束后由弹窗
      // 调这里重新取一遍，否则「生成好了不回显，要刷新页面才看到」。
      reloadFn: () => getLibraryAsset(asset.id),
      // 弹窗底部的「删除这个资产」：弹窗内已有自己的内联二次确认，
      // 走 confirm:false，避免再弹全局 dialog 把资产弹窗顶掉。
      deleteFn: () => deleteAsset(asset, { confirm: false }),
      onUpdated: (a: Asset) => {
        const entry = entries.value.find((e) => e.asset.id === a.id)
        if (entry) Object.assign(entry.asset, a)
      },
    }),
  )
}

/** 编辑/形象管理/设定版本/角色声音统一走完整资产弹窗（openManager，detail/manage 两种模式）。 */

/** 上传图片：POST /upload 后把返回地址写进资产（对齐 PATCH /assets/:id 的 image 字段） */
const imageInput = ref<HTMLInputElement | null>(null)
let imageTargetId = ''
function askUploadImage(asset: Asset) {
  imageTargetId = asset.id
  imageInput.value?.click()
}

async function onImagePicked(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file || !imageTargetId) return
  try {
    const upload = await uploadMedia('image', file)
    const target = entries.value.find((e) => e.asset.id === imageTargetId)?.asset
    if (!target) return
    const { asset: updated } = await patchLibraryAsset(target.id, { image: upload.url })
    Object.assign(target, updated)
    toast(t('图片已更新'))
  } catch (err) {
    fail(err, '上传图片失败')
  }
}

// ---------- 归档 / 删除 ----------

async function toggleArchive(asset: Asset) {
  try {
    const { asset: updated } = await patchLibraryAsset(asset.id, { archived: !asset.archived })
    Object.assign(asset, updated)
    toast(updated.archived ? '资产已归档' : '资产已恢复')
  } catch (err) {
    fail(err, '操作失败')
  }
}

/**
 * 彻底删除一个资产（DELETE /assets/:id）。
 *
 * 与「归档」的区别必须在确认框里说清楚，否则用户会以为还能从「已归档」里找回来：
 * 归档是软删除、随时可恢复；删除是真移除，只能靠项目修订历史（项目资产）找回。
 *
 * 删除后不能只是把条目从本地数组里过滤掉 —— 分页 offset 是按 entries.length 算的，
 * 少一条会让下一页错位漏数据。所以统一走一次 load() 重取首页。
 */
async function deleteAsset(asset: Asset, opts: { confirm?: boolean } = {}) {
  if (opts.confirm !== false) {
    const ok = await confirmDialog(
      t('将永久删除「{0}」，删除后不可恢复。资产在项目里的引用（镜头参考、换装、配音说话人）会一并清理。', asset.name),
      { title: t('删除资产'), confirmText: t('删除'), danger: true },
    )
    if (!ok) return
  }
  if (deleting.value.has(asset.id)) return
  // 只锁这一条，不锁整页：删除是一条一条点的，锁全页会让别的卡片一起灰掉
  deleting.value = new Set(deleting.value).add(asset.id)
  try {
    await deleteLibraryAsset(asset.id)
    // 已打开的弹窗还拿着这个对象，删完再点任何按钮都会 404，直接关掉
    closeDialog()
    // 不能只从 entries 里 filter 掉：分页 offset 是按 entries.length 算的，
    // 少一条会让下一页整体前移、漏掉一条数据。统一重取首页。
    await load()
    toast(t('资产已删除'))
  } catch (err) {
    fail(err, '删除失败')
  } finally {
    const next = new Set(deleting.value)
    next.delete(asset.id)
    deleting.value = next
  }
}

// ---------- 批量整理 ----------

/** 对应 state.organizing：勾选框只在整理模式出现 */
const organizing = ref(false)
/** 对应 #move-folder 的当前选中文件夹 */
const moveFolder = ref('')

function toggleOrganizing() {
  organizing.value = !organizing.value
  if (!organizing.value) picked.value = new Set()
}

function clearPicked() {
  picked.value = new Set()
}

function togglePicked(id: string, checked: boolean) {
  if (checked) picked.value.add(id)
  else picked.value.delete(id)
  picked.value = new Set(picked.value)
}

async function organize() {
  if (!picked.value.size) {
    toast(t('请先勾选要整理的资产'), true)
    return
  }
  try {
    await organizeAssets([...picked.value], moveFolder.value)
    picked.value = new Set()
    organizing.value = false
    await load()
    toast(t('资产已整理'))
  } catch (err) {
    fail(err, '整理失败')
  }
}

/** 「设定版本」：原版打开文字设定版本列表（textVersions）。当前版本先复用形象管理弹窗（内含图片版本网格）。 */
const versionsAction = (asset: Asset) => openManager(asset)

/** 重设 generating：ref 里装的是 Set，原地 add/delete 不会触发视图更新 */
function markGenerating(id: string, on: boolean) {
  const next = new Set(generating.value)
  if (on) next.add(id)
  else next.delete(id)
  generating.value = next
}

/** 单条资产重新拉一遍最新内容（生成任务写回了 image / versions）。 */
async function refreshAsset(id: string) {
  try {
    const fresh = await getLibraryAsset(id)
    const entry = entries.value.find((e) => e.asset.id === id)
    // 必须原地合并，不能 entry.asset = fresh：
    // 已经打开的资产弹窗拿的是**旧对象引用**，换引用它永远看不到新图
    // （用户点了「AI 识别子图」，任务完成、卡片更新了，弹窗里还是旧图）。
    if (entry) Object.assign(entry.asset, fresh)
  } catch {
    // 静默：卡片稍后重新进页面还会拿到最新内容
  }
}

/**
 * 资产库任务的实时同步。
 *
 * 「生成 / 重绘」不只是点按钮那一下：任务还可能在别的标签页发起、或者页面刷新过。
 * 这里按 SSE 推送维护 generating 集合，终态时把卡片内容刷成最新，
 * 避免出现「任务中心里已经完成，资产卡片还是旧的空图」。
 */
function onLibraryJob(job: { library?: boolean; projectId: string; status: string }) {
  if (!job.library) return
  const id = job.projectId
  if (job.status === 'queued' || job.status === 'running') {
    markGenerating(id, true)
    return
  }
  markGenerating(id, false)
  if (job.status === 'completed') void refreshAsset(id)
}

/** 进页面 / SSE 重连时，把「进行中的资产库任务」补进 generating（刷新页面后按钮不能变回「生成」）。 */
async function syncActiveJobs() {
  try {
    const page = await listJobsPage(undefined, { limit: 1 })
    const running = page.active.filter((j) => j.library).map((j) => j.projectId)
    generating.value = new Set(running)
  } catch {
    // 静默：拿不到就等 SSE 推送
  }
}

/**
 * 「生成 / 重绘」：走资产库图片任务（POST /assets/:id/jobs）。
 *
 * 对齐原版 confirmGeneration('image', {assetId}, Boolean(a.image))：
 *   - 重绘要二次确认（会替换当前形象，旧图仍在「图片版本」里）；
 *   - live 模式提示可能产生费用；
 *   - 图片模型没配好时直接拦下，不白排一个注定失败的任务。
 */
async function generateImage(asset: Asset) {
  if (generating.value.has(asset.id)) return
  if (asset.kind === 'voice') return
  if (imageUnavailable.value) {
    toast(imageHint.value, true)
    return
  }
  const overwrite = Boolean(asset.image)
  if (overwrite || config.value?.mode === 'live') {
    const message =
      (overwrite ? t('此操作会替换对应生成内容，旧内容可在图片版本中恢复。') : '') +
      (config.value?.mode === 'live'
        ? t('将调用已配置的模型服务，可能产生费用。')
        : t('当前为本地演示，不产生模型调用费用。'))
    const ok = await confirmDialog(message, { title: t('确认生成'), confirmText: t('开始生成') })
    if (!ok) return
  }

  markGenerating(asset.id, true)
  const selectedModel = assetImageModelValue.value ? { model: assetImageModelValue.value } : {}
  try {
    const { data: quote } = await billingApi.libraryQuote(asset.id, { kind: 'image', ...selectedModel })
    if (quote.required && !(await confirmQuote(quote))) return
    const job = await enqueueLibraryJob(asset.id, {
      kind: 'image',
      input: { revision: 0, assetId: asset.id, ...selectedModel },
      quoteHash: quote.hash,
      idempotencyKey: `${asset.id}:image:${Date.now()}`,
    })
    const result = await waitJob(job.id, undefined, async () => {
      const state = await getJob(job.id)
      return { status: state.status, error: state.error }
    })
    if (result.status === 'completed') {
      await refreshAsset(asset.id)
      toast(overwrite ? t('形象已重绘') : t('形象已生成'))
    } else if (result.status === 'cancelled') {
      toast(t('任务已取消'))
    } else {
      toast(result.error || t('任务未完成'), true)
    }
  } catch (err) {
    fail(err, '任务发起失败')
  } finally {
    markGenerating(asset.id, false)
  }
}

let offJob: (() => void) | undefined
let offStream: (() => void) | undefined

onMounted(() => {
  void load()
  void loadConfig()
  void syncActiveJobs()
  // SSE 增量同步：生成中状态与卡片内容都靠它跟着任务走
  offJob = onJobEvent(onLibraryJob)
  // 断线期间结束的任务收不到终态推送，重连时对齐一次
  offStream = watch(
    () => jobStream.status,
    (s, prev) => {
      if (s === 'open' && prev && prev !== 'open') {
        void syncActiveJobs()
        void load()
      }
    },
  )
})

onBeforeUnmount(() => {
  offJob?.()
  offStream?.()
})
</script>

<template>
  <main class="tago-assets">
    <!-- 标题区：标题 + 一行实时统计。统计项可点，等于 tab 的第二种入口 ——
         比把类型塞进小 tab 更有主次，也让「资产中心」这一页有明确的开场。 -->
    <header class="assets-page-heading">
      <div class="assets-heading-title">
        <h1>{{ t('资产中心') }}</h1>
        <p>{{ t('管理您的全局角色和场景资产') }}</p>
      </div>
      <div class="assets-stats">
        <button
          v-for="[key, label] in tabs"
          :key="key"
          type="button"
          class="assets-stat"
          :class="{ active: assetFilter === key }"
          @click="assetFilter = key"
        >
          <em>{{ key === 'all' ? entries.filter((e) => !e.asset.archived).length : tally[key] || 0 }}</em>
          <span>{{ label }}</span>
        </button>
      </div>
    </header>

    <div class="asset-center-layout">
      <aside class="folder-sidebar">
        <div>
          <strong>{{ t('文件夹') }}</strong>
          <button class="icon-btn" type="button" :aria-label="t('添加文件夹')" @click="createFolder">＋</button>
        </div>
        <button
          class="folder-item"
          :class="{ active: !folderId }"
          type="button"
          @click="folderId = ''"
        >
          <AppIcon name="folder" />{{ t('所有资产') }}
        </button>
        <template v-for="f in folders" :key="f.id">
          <div class="folder-row">
            <button
              class="folder-item"
              :class="{ active: folderId === f.id }"
              type="button"
              @click="folderId = f.id"
            >
              <AppIcon name="folder" />{{ f.name }}
            </button>
            <!-- 重命名原来是跟文件夹并排的一个「重命名」按钮，把侧栏挤得又长又乱；
                 改成悬停时才出现的小铅笔，图标本身说明一切。 -->
            <button
              class="folder-rename"
              type="button"
              :title="t('重命名')"
              :aria-label="`${t('重命名')}：${f.name}`"
              @click="doRenameFolder(f)"
            >
              <AppIcon name="edit" />
            </button>
          </div>
        </template>
        <p v-if="!folders.length">{{ t('暂无文件夹') }}</p>
      </aside>

      <section class="asset-center-main">
        <!-- 工具栏：搜索独占一行，类型 tab 与动作分列两侧。
             原来搜索框 + 「搜索资产」按钮 + 「查看已归档」挤成三行，很散。 -->
        <div class="assets-toolbar">
          <label class="assets-search">
            <AppIcon name="search" />
            <input
              id="wf-asset-search"
              v-model="search"
              type="search"
              :aria-label="t('搜索资产文字')"
              :placeholder="t('搜索名称或描述')"
              @keyup.enter="load"
            />
            <button
              v-if="search"
              type="button"
              class="assets-search-clear"
              :aria-label="t('清空搜索')"
              @click="search = ''"
            >
              <AppIcon name="close" />
            </button>
          </label>
          <button
            class="assets-archive-toggle"
            :class="{ on: archiveView }"
            type="button"
            @click="archiveView = !archiveView"
          >
            <AppIcon name="archive" />
            {{ archiveView ? t('返回在用资产') : t('查看已归档资产') }}
          </button>
        </div>

        <div class="asset-center-toolbar">
          <div class="asset-tabs">
            <button
              v-for="[key, label] in tabs"
              :key="key"
              type="button"
              :class="{ active: assetFilter === key }"
              @click="assetFilter = key"
            >
              {{ label }}
            </button>
          </div>
          <div class="actions">
            <label v-if="assetImageModelOptions.length" class="asset-model-picker">
              <span>{{ t('生图模型') }}</span>
              <select v-model="assetImageModelValue" :aria-label="t('生图模型')" :disabled="working || generating.size > 0">
                <option v-for="model in assetImageModelOptions" :key="model" :value="model">{{ imageModelLabel(model) }}</option>
              </select>
            </label>
            <button
              v-for="[key, label] in Object.entries(assetKinds)"
              :key="key"
              class="btn small"
              type="button"
              @click="createAsset(key as AssetKind, label)"
            >
              + 新建{{ label }}
            </button>
            <i />
            <button class="btn small" type="button" :disabled="working" @click="toggleOrganizing">
              {{ organizing ? t('取消整理') : t('批量整理') }}
            </button>
          </div>
        </div>

        <!-- 对应 state.organizing 下的 .organize-toolbar -->
        <div v-if="organizing" class="organize-toolbar">
          <span>{{ `已选择 ${picked.size} 项资产` }}</span>
          <select id="move-folder" v-model="moveFolder" :aria-label="t('目标文件夹')">
            <option value="">{{ t('所有资产（不归类）') }}</option>
            <option v-for="f in folders" :key="f.id" :value="f.id">{{ f.name }}</option>
          </select>
          <button class="btn small" type="button" :disabled="!picked.size || working" @click="organize">
            {{ t('整理所选') }}
          </button>
          <button class="btn small" type="button" @click="clearPicked">{{ t('清空选择') }}</button>
        </div>

        <template v-if="groups.length">
          <section v-for="g in groups" :key="g.key" class="asset-group">
            <h3>{{ g.label }}<span>{{ g.total }}</span></h3>
            <div class="asset-grid">
              <div v-for="entry in g.list" :key="entry.asset.id" class="asset-select-wrap">
                <!-- 原版勾选框只在整理模式下出现，且类名是 asset-checkbox -->
                <label v-if="organizing" class="asset-checkbox">
                  <input
                    type="checkbox"
                    :aria-label="`选择${entry.asset.name}`"
                    :checked="picked.has(entry.asset.id)"
                    @change="togglePicked(entry.asset.id, ($event.target as HTMLInputElement).checked)"
                  />
                </label>
                <AssetCard
                  :asset="entry.asset"
                  :project-id="entry.projectId || ''"
                  :project-title="entry.projectTitle"
                  demo
                  :generatable="!entry.projectId"
                  :generating="generating.has(entry.asset.id)"
                  :generate-disabled="imageUnavailable"
                  :generate-hint="imageHint"
                  :deletable="!deleting.has(entry.asset.id)"
                  @edit="openManager(entry.asset, 'detail')"
                  @upload="askUploadImage(entry.asset)"
                  @manage="openManager(entry.asset, 'manage')"
                  @versions="versionsAction(entry.asset)"
                  @generate="generateImage(entry.asset)"
                  @voice="openManager(entry.asset, 'manage')"
                  @delete="deleteAsset(entry.asset)"
                />
              </div>
            </div>
            <!-- 分组内分页：每组默认展示 12 张，其余折叠 -->
            <div v-if="g.hidden > 0" class="list-more">
              <button type="button" class="btn" :disabled="loadingMore" @click="openMoreGroup(g.key)">
                {{ loadingMore ? t('加载中…') : t('加载更多（还有 {0} 项）', g.hidden) }}
              </button>
            </div>
          </section>
        </template>

        <!-- empty('暂无资产', '新建角色、场景、道具或音色，或从项目中识别资产。', '', 'assets')
             注意第 4 个参数是 'assets' 图标，不是默认的 film -->
        <div v-else-if="!visible.length" class="empty">
          <AppIcon name="assets" />
          <h3>{{ archiveView ? t('还没有已归档的资产') : t('暂无资产') }}</h3>
          <p>
            {{
              archiveView
                ? t('归档的资产会出现在这里，随时可以恢复。')
                : t('新建角色、场景、道具或音色，或从项目中识别资产。')
            }}
          </p>
          <!-- 空状态给一条出路：直接建第一个角色，比只写一句说明有用 -->
          <button
            v-if="!archiveView"
            class="btn primary"
            type="button"
            @click="createAsset('character', kinds.character)"
          >
            {{ t('新建第一个角色') }}
          </button>
          <button v-else class="btn" type="button" @click="archiveView = false">
            {{ t('返回在用资产') }}
          </button>
        </div>
        <div v-if="hasMore" class="list-more">
          <button type="button" class="btn" :disabled="loadingMore" @click="loadMore">
            {{ loadingMore ? t('加载中…') : t('加载更多资产') }}
          </button>
        </div>
      </section>
    </div>

    <input ref="imageInput" type="file" accept="image/*" hidden @change="onImagePicked" />
  </main>
</template>
