import http from '@/api/http'
import type { Canvas, Cue, Project } from '@/types'

export interface EpisodeMergeDraft {
  id: string
  revision: number
  board: Canvas
  export?: { video: string }
}

function mergePath(project: string, merge?: string) {
  const path = `/projects/${encodeURIComponent(project)}/episode-merge`
  return merge ? `${path}/${encodeURIComponent(merge)}` : path
}

export async function openEpisodeMerge(project: string, episodeIds: string[]) {
  return (await http.post<EpisodeMergeDraft>(mergePath(project), { episodeIds })).data
}

export async function getEpisodeMerge(project: string, merge: string) {
  return (await http.get<EpisodeMergeDraft>(mergePath(project, merge))).data
}

export async function saveEpisodeMerge(project: string, draft: EpisodeMergeDraft, board: Canvas) {
  return (await http.put<EpisodeMergeDraft>(mergePath(project, draft.id), { revision: draft.revision, board })).data
}

/**
 * 工作台全套 API 封装，对齐后端新迁移的原版路由。
 * 所有写接口都要求 revision（乐观锁），与原项目 store.update 一致。
 */

function rev(p: Project): number {
  return p.revision
}

// ---------- 任务 ----------

export interface EnqueueInput {
  kind: string
  input?: Record<string, unknown>
  idempotencyKey?: string
  /** /billing/quote 返回的计价哈希；后端据此核对费用 */
  quoteHash?: string
}

export async function enqueueJob(projectId: string, body: EnqueueInput) {
  const { data } = await http.post<JobInfo>(`/projects/${projectId}/jobs`, {
    revision: undefined,
    ...body,
    input: { revision: undefined, ...(body.input || {}) },
  })
  return data
}

/**
 * 全局资产库的生成任务（图片 / 配音 / 多候选 batch）。
 *
 * 素材库条目不属于任何项目，后端走 POST /assets/:id/jobs：
 * 任务以资产 id 作为 projectId、input 里带 library/libraryId，
 * 完成后由 worker 的 finishLibrary 写回素材库（image + versions）。
 */
export async function enqueueLibraryJob(assetId: string, body: EnqueueInput) {
  const { data } = await http.post(`/assets/${assetId}/jobs`, body)
  return data as { id: string; status: string; progress: number }
}

// ---------- 分集 ----------

/**
 * 追加分集。
 * script 可空（先占位、后写剧本），count 用于一次补多集（分集管理里的批量添加）。
 */
export async function addEpisode(
  projectId: string,
  revision: number,
  body: { title?: string; script?: string; count?: number },
) {
  const { data } = await http.post<Project>(`/projects/${projectId}/episodes`, { revision, ...body })
  return data
}

export async function patchEpisode(projectId: string, episodeId: string, revision: number, patch: Record<string, unknown>) {
  const { data } = await http.patch<Project>(`/projects/${projectId}/episodes/${episodeId}`, { revision, ...patch })
  return data
}

export async function episodeAction(
  projectId: string,
  revision: number,
  body: { episodeId: string; action: 'duplicate' | 'move' | 'remove'; direction?: number },
) {
  const { data } = await http.post<Project>(`/projects/${projectId}/episode-actions`, { revision, ...body })
  return data
}

// ---------- 镜头 ----------

export async function addShot(projectId: string, episodeId: string, revision: number, body: Record<string, unknown>) {
  const { data } = await http.post<Project>(`/projects/${projectId}/episodes/${episodeId}/shots`, {
    revision,
    ...body,
  })
  return data
}

export async function patchShot(
  projectId: string,
  episodeId: string,
  shotId: string,
  revision: number,
  patch: Record<string, unknown>,
) {
  const { data } = await http.patch<Project>(
    `/projects/${projectId}/episodes/${episodeId}/shots/${shotId}`,
    { revision, ...patch },
  )
  return data
}

export async function reorderShots(projectId: string, episodeId: string, revision: number, ids: string[]) {
  const { data } = await http.post<Project>(`/projects/${projectId}/episodes/${episodeId}/shots/reorder`, {
    revision,
    ids,
  })
  return data
}

export type ShotAssetUsage = Record<string, { id: string; index: number; shotCount: number }[]>

export async function fetchShotAssetUsage(projectId: string, episodeId: string) {
  const { data } = await http.get<{ revision: number; usage: ShotAssetUsage }>(
    `/projects/${projectId}/episodes/${episodeId}/shot-asset-usage`,
    { headers: { 'Cache-Control': 'no-cache' } },
  )
  return data
}

export interface ShotAssetReplacement {
  fromAssetId: string
  toAssetId: string
  segmentIds: string[]
}

export async function replaceShotAssets(projectId: string, episodeId: string, revision: number, replacement: ShotAssetReplacement) {
  const { data } = await http.post<Project>(
    `/projects/${projectId}/episodes/${episodeId}/shot-asset-replacement`,
    { revision, ...replacement },
  )
  return data
}

export async function undoShotAssetReplacement(projectId: string, episodeId: string, revision: number, replacementRevision: number) {
  const { data } = await http.post<Project>(
    `/projects/${projectId}/episodes/${episodeId}/shot-asset-replacement/undo`,
    { revision, replacementRevision },
  )
  return data
}

// ---------- 分段提示词预览 ----------

/** 素材按类型分别编号，编号只在同一段或单镜内有效。 */
export interface PromptRef {
  index: number
  mediaType?: 'image' | 'video' | 'audio'
  assetId?: string
  name?: string
  kind?: string
  url?: string
  previewOnly?: boolean
  footings?: import('@/types').SceneFooting[]
}

/** 分段预览：同一段里所有镜头共用这一份提示词、生成一条视频。 */
export interface SegmentPrompt {
  id: string
  shotIds: string[]
  duration: number
  label?: string
  prompt: string
  /** 这一段是否手改过（direction.promptOverride） */
  overridden?: boolean
  /** 手改稿已和当前子镜头数量 / 参考图顺序脱节，生成时会回退自动稿 */
  stale?: boolean
  reference?: PromptRef[]
  error?: string
}

/** 单镜头预览（scope='shot'）：这一镜单独生成视频时用的提示词。 */
export interface ShotPrompt {
  id: string
  segmentId: string
  index: number
  duration: number
  prompt: string
  scope: 'shot' | 'segment'
  segmentLabel?: string
  reference?: PromptRef[]
}

export interface ShotPromptsResult {
  shots: ShotPrompt[]
  segments: SegmentPrompt[]
  warnings?: string[]
}

/**
 * GET /projects/:id/episodes/:eid/shot-prompts
 *
 * 返回本集每个镜头/分段**真正发给视频模型**的提示词（后端用与生成时
 * 完全相同的拼装路径算出来），只读、不计费、不落库。
 *
 * 镜头卡片上的「完整提示词」必须用它 —— 前端自己拼一份简化版
 * （「镜头1（0–3秒），中景：描述」）只会看到 description，
 * 看不到子镜头时间轴、场景锚定、逐秒出场、参考图约束这些真正决定画面的话。
 */
export async function fetchShotPrompts(projectId: string, episodeId: string, signal?: AbortSignal) {
  const { data } = await http.get<ShotPromptsResult>(
    `/projects/${projectId}/episodes/${episodeId}/shot-prompts`,
    { signal },
  )
  return data
}

export interface PromptTextReplacement {
  find: string
  replace: string
  scope: 'episode' | 'project'
}

export async function replacePromptText(projectId: string, revision: number, episodeId: string, replacement: PromptTextReplacement) {
  const { data } = await http.post<{ project: Project; matches: number; prompts: number }>(
    `/projects/${projectId}/segment-prompts/replace`,
    { revision, find: replacement.find, replace: replacement.replace, episodeId: replacement.scope === 'episode' ? episodeId : '' },
  )
  return data
}

/**
 * PATCH /projects/:id/episodes/:eid/segment-prompts
 *
 * 保存用户手改的分段提示词。`prompt` 为空字符串表示「还原为自动」——
 * 后端会把这一段的 direction.promptOverride 删掉，回到自动拼接。
 *
 * id 可以是分段 id，也可以是单镜生成的镜头 id（那一镜不在任何分段里时）。
 */
export async function patchSegmentPrompts(
  projectId: string,
  episodeId: string,
  revision: number,
  segments: Array<{ id: string; prompt: string }>,
  /** 只同步站位行：后端跳过 syncShotFromPrompt，保留 staging 的 x/y 坐标 */
  positionsOnly = false,
) {
  const { data } = await http.patch<Project>(`/projects/${projectId}/episodes/${episodeId}/segment-prompts`, {
    revision,
    segments,
    ...(positionsOnly ? { positionsOnly: true } : {}),
  })
  return data
}

export async function editorAction(projectId: string, episodeId: string, revision: number, body: Record<string, unknown>) {
  const { data } = await http.post<Project>(`/projects/${projectId}/episodes/${episodeId}/editor`, {
    revision,
    ...body,
  })
  return data
}

// ---------- 分段 ----------

/** PATCH /episodes/:eid/segments：{startIds} 保存划分，{order} 调整顺序 */
export async function patchSegments(
  projectId: string,
  episodeId: string,
  revision: number,
  body: { startIds?: string[]; order?: string[] },
) {
  const { data } = await http.patch<Project>(`/projects/${projectId}/episodes/${episodeId}/segments`, {
    revision,
    ...body,
  })
  return data
}

// ---------- 配音 ----------

/** PATCH /episodes/:eid/dubbing：editDubbing 全操作 */
export async function patchDubbing(
  projectId: string,
  episodeId: string,
  revision: number,
  body: Record<string, unknown>,
) {
  const { data } = await http.patch<Project>(`/projects/${projectId}/episodes/${episodeId}/dubbing`, {
    revision,
    ...body,
  })
  return data
}

// ---------- 截帧 ----------

/** POST /episodes/:eid/shots/:sid/capture：截帧保存为资产 */
export async function captureShot(
  projectId: string,
  episodeId: string,
  shotId: string,
  revision: number,
  body: { at: number; name: string; kind: string },
) {
  const { data } = await http.post<Project>(
    `/projects/${projectId}/episodes/${episodeId}/shots/${shotId}/capture`,
    { revision, ...body },
  )
  return data
}

// ---------- 资产 ----------

export async function addAsset(projectId: string, revision: number, body: Record<string, unknown>) {
  const { data } = await http.post<Project>(`/projects/${projectId}/assets`, { revision, ...body })
  return data
}

export async function patchAsset(projectId: string, assetId: string, revision: number, patch: Record<string, unknown>) {
  const { data } = await http.patch<Project>(`/projects/${projectId}/assets/${assetId}`, { revision, ...patch })
  return data
}

/**
 * DELETE /projects/:id/assets/:aid —— 彻底删除项目内资产。
 *
 * 与 `POST .../remove` 不同：remove 只把资产从「当前这一集」移出（资产还在、可恢复），
 * delete 是把资产从整个项目里拿掉。后端会顺手清掉镜头参考、换装选择、配音说话人、
 * 出场安排和画布卡片，避免删除后提示词/导出里还挂着悬空 id。
 * 资产本身可从「项目修订历史」恢复，媒体文件不删。
 */
export async function deleteAsset(projectId: string, assetId: string, revision = 0) {
  const { data } = await http.delete<Project>(`/projects/${projectId}/assets/${assetId}`, {
    data: { revision },
  })
  return data
}

// ---------- 上传 ----------

/** 镜头级编辑操作，对应 POST /projects/:id/episodes/:eid/editor（原版 shot-editor 的 data-action） */
export interface ShotOperation {
  revision: number
  operation: string
  shotId?: string
  segmentId?: string
  shotOrder?: string[]
  audioTracks?: Partial<Record<'voice' | 'music', DeliveryAudioTrack | null>>
  captions?: { shotId: string; cues: Cue[] }[]
  text?: string
  start?: number
  end?: number
  hidden?: boolean
  cues?: unknown[]
  from?: number
  to?: number
  at?: number
  transition?: unknown
  offset?: number
}

export interface DeliveryAudioTrack {
  name?: string
  url: string
  start?: number
  sourceStart?: number
  duration?: number
  fadeIn?: number
  fadeOut?: number
  volume?: number
  loop?: boolean
}

export interface TimelineMediaItem {
  id: string
  name: string
  image: string
  imageUrl?: string
  cover?: string
  coverUrl?: string
}

export async function listTimelineMedia(kind: 'music' | 'subtitle-image') {
  const { data } = await http.get<{ templates: TimelineMediaItem[] }>('/timeline-media', { params: { kind } })
  return data.templates
}

export async function shotOperation(projectId: string, episodeId: string, body: ShotOperation) {
  const { data } = await http.post<Project>(
    `/projects/${projectId}/episodes/${episodeId}/editor`,
    body,
  )
  return data
}

/** PATCH /projects/:id/episodes/:eid/delivery：声音与成片设置（原版 delivery-ui 的 update） */
export async function patchDelivery(
  projectId: string,
  episodeId: string,
  revision: number,
  settings: Record<string, unknown>,
) {
  const { data } = await http.patch<Project>(
    `/projects/${projectId}/episodes/${episodeId}/delivery`,
    { revision, settings },
  )
  return data
}

export async function patchSubtitleStyle(projectId: string, episodeId: string, revision: number, subtitleStyle: Record<string, unknown>) {
  const { data } = await http.patch<Project>(`/projects/${projectId}/episodes/${episodeId}/delivery`, { revision, subtitleStyle })
  return data
}

export async function exportSegmentVideo(
  projectId: string, episodeId: string, segmentId: string, revision: number, resolution: number, signal: AbortSignal,
): Promise<Blob> {
  try {
    const { data } = await http.post<Blob>(
      `/projects/${projectId}/episodes/${episodeId}/segments/${segmentId}/export`,
      { revision, resolution },
      { responseType: 'blob', timeout: 190_000, signal },
    )
    return data
  } catch (error) {
    const payload = (error as { data?: Blob }).data
    if (payload instanceof Blob && payload.type.includes('json')) {
      const body = await payload.text().then((text) => JSON.parse(text) as { error?: string }).catch(() => null)
      if (body?.error) throw new Error(body.error)
    }
    throw error
  }
}

export async function uploadMedia(kind: 'image' | 'video' | 'audio', file: File, signal?: AbortSignal) {
  const base64 = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result).split(',')[1] || '')
    reader.onerror = () => reject(new Error('读取文件失败'))
    reader.readAsDataURL(file)
  })
  const { data } = await http.post<{ url: string; kind: string; duration?: number }>('/upload', { kind, base64 }, { signal })
  return data
}

// ---------- 导出 ----------

export function exportUrl(projectId: string, format: string, episodeId?: string): string {
  const q = new URLSearchParams({ format })
  if (episodeId) q.set('episode', episodeId)
  return `/qianapi/projects/${projectId}/export?${q.toString()}`
}

export function segmentEnhanceVideoUrl(jobId: string): string {
  return `/qianapi/jobs/${encodeURIComponent(jobId)}/segment-video`
}

// ---------- 修订历史 ----------

/** GET /projects/:id/history：版本号与时间列表 */
export async function fetchHistory(projectId: string) {
  const { data } = await http.get<{ versions: { version: number; createdAt: string }[] }>(
    `/projects/${projectId}/history`,
  )
  return data.versions
}

/** POST /projects/:id/restore：恢复到指定修订，当前内容自动记为新修订（原版同语义）。 */
export async function restoreProject(projectId: string, body: { revision: number; version: number }) {
  const { data } = await http.post<Project>(`/projects/${projectId}/restore`, body)
  return data
}

// ---------- 全局资产库（对应原 /api/assets 全套路由） ----------

/** 库资产条目：资产本体 + 所属文件夹 + 来源项目 */
export interface LibraryEntry {
  asset: import('@/types').Asset
  folderId: string
  projectId: string | null
  projectTitle: string
}

export async function listLibraryAssets(page: { limit?: number; offset?: number } = {}) {
  const { data } = await http.get<LibraryEntry[]>('/assets', { params: page })
  return data
}

export async function createLibraryAsset(body: Record<string, unknown>) {
  const { data } = await http.post<LibraryEntry>('/assets', body)
  return data
}

/** GET /assets/:id：取单条素材库资产的**最新**内容（生成任务写回后用它刷新卡片）。 */
export async function getLibraryAsset(assetId: string) {
  const { data } = await http.get<import('@/types').Asset>(`/assets/${assetId}`)
  return data
}

export async function patchLibraryAsset(assetId: string, patch: Record<string, unknown>) {
  const { data } = await http.patch<{ asset: import('@/types').Asset }>(`/assets/${assetId}`, patch)
  return data
}

/**
 * DELETE /assets/:id —— 彻底删除资产（不是归档）。
 *
 * 资产中心的列表是「全局库 + 各项目资产」合并出来的，所以同一个按钮点下去
 * 命中的可能是全局库条目，也可能是某个项目里的资产 —— 后端自己判断。
 * 项目资产的引用清理见后端 removeAssetFromProject。
 */
export async function deleteLibraryAsset(assetId: string) {
  const { data } = await http.delete<{ ok: boolean; projectId: string | null }>(`/assets/${assetId}`)
  return data
}

/** 从「人物简介」识别出来的结构化资料；识别不到的项是空串，等用户自己填。 */
export interface ProfileSuggestion {
  gender: string
  age: string
  era: string
  class: string
  occupation: string
  personality: string[]
  traits: string[]
}

/**
 * POST /assets/:id/profile-suggest：让模型从简介里读资料。
 * 只读不写 —— 结果填进编辑表单，用户确认后走 patchLibraryAsset 落库。
 * 项目内的资产也用这个接口（后端会去项目里找）。
 */
export async function suggestAssetProfile(assetId: string) {
  const { data } = await http.post<{ suggestion: ProfileSuggestion }>(`/assets/${assetId}/profile-suggest`)
  return data.suggestion
}

/**
 * GET /assets/:id/voice-history：取该角色最近 12 次保存过的音色快照。
 * 对齐 Tago 的 voice-history，让用户能回滚之前试过的嗓子。
 */
export async function getAssetVoiceHistory(assetId: string) {
  const { data } = await http.get<{ history: import('@/types').VoiceHistoryEntry[] }>(`/assets/${assetId}/voice-history`)
  return data.history
}

/**
 * POST /assets/:id/voice-history/:hid：把历史快照设为当前音色（回滚）。
 * 返回更新后的 asset。
 */
export async function useAssetVoiceHistory(assetId: string, historyId: string) {
  const { data } = await http.post<{ asset: import('@/types').Asset }>(`/assets/${assetId}/voice-history/${historyId}`)
  return data.asset
}

export async function organizeAssets(ids: string[], folderId: string) {
  const { data } = await http.post<{ ok: boolean }>('/assets/organize', { ids, folderId })
  return data
}

export async function saveAssetFromProject(projectId: string, revision: number, assetId: string) {
  const { data } = await http.post<{ asset: import('@/types').Asset; librarySaveReused: boolean }>(
    '/assets/from-project',
    { projectId, revision, assetId },
  )
  return data
}

// ---------- 文件夹 ----------

export async function listFolders() {
  const { data } = await http.get<{ id: string; name: string }[]>('/folders')
  return data
}

export async function addFolder(name: string) {
  const { data } = await http.post<{ id: string; name: string }>('/folders', { name })
  return data
}

export async function renameFolder(folderId: string, name: string) {
  const { data } = await http.patch<{ id: string; name: string }>(`/folders/${folderId}`, { name })
  return data
}

// ---------- 任务中心（对应原 /api/jobs 全套路由） ----------

/** 后端 worker.PublicJob 的前端形态 */
/** 对应后端 JobExecution（原 job-execution-core.js 派生字段） */
export interface JobExecutionInfo {
  kind: string
  targetIndex: number
  targetTotal?: number
  targetName?: string
  phase: string
  startedAt: string
  phaseStartedAt: string
  targetElapsedSeconds: number
  phaseElapsedSeconds?: number
  totalElapsedSeconds: number
}

/** 对应原 canvasRun.targets 的逐项进度 */
export interface CanvasStepInfo {
  nodeId: string
  label: string
  kind: string
  status: string
  progress?: number
  /** 该节点失败的原因（2 代画布才有）；整单错误看 JobInfo.error */
  error?: string
}

/** 对应原 generationResults 条目：仅 kind/model/usage */
export interface GenResultInfo {
  kind: string
  model: string
  usage?: Record<string, unknown>
}

export interface JobInfo {
  id: string
  projectId: string
  kind: string
  status: 'queued' | 'running' | 'completed' | 'failed' | 'cancelled'
  progress: number
  /** 未提交到上游前可取消；false 时前端隐藏取消入口 */
  cancelable?: boolean
  input?: Record<string, unknown>
  error?: string
  createdAt: string
  updatedAt: string
  retryOf?: string
  /** 图片类任务的执行明细（原 publicExecution） */
  execution?: JobExecutionInfo
  /** 画布自动执行任务 */
  canvas?: boolean
  canvasSteps?: CanvasStepInfo[]
  /** 是否为资产库任务（打开资产库而非项目） */
  library?: boolean
  completedTargets?: number
  totalTargets?: number
  generationResults?: GenResultInfo[]
  /** 单条画布文字任务完成后返回的文本。 */
  resultText?: string
}

/**
 * 任务分页查询。
 *
 * 返回两段：
 *   jobs   —— 已结束任务的本页数据（limit/offset 只作用于它）
 *   active —— 全部排队/执行中的任务，不分页，保证正在跑的任务不会被挤出视野
 */
export async function listJobsPage(projectId?: string, page: { limit?: number; offset?: number } = {}) {
  const { data } = await http.get<{
    jobs: JobInfo[]
    active?: JobInfo[]
    total?: number
    hasMore?: boolean
    counts?: Record<string, number>
  }>('/jobs', {
    params: { project: projectId || undefined, ...page },
  })
  return {
    jobs: data.jobs || [],
    active: data.active || [],
    total: data.total ?? 0,
    hasMore: !!data.hasMore,
    counts: data.counts || {},
  }
}

export async function cancelJob(jobId: string) {
  const { data } = await http.post<JobInfo>(`/jobs/${jobId}/cancel`)
  return data
}

/** GET /jobs/:id：单条任务状态（给 waitJob 做「订阅后补一次」的兜底查询）。 */
export async function getJob(jobId: string) {
  const { data } = await http.get<JobInfo>(`/jobs/${jobId}`)
  return data
}

// ---------- 备份导入 / 偏好 ----------

/** POST /projects/import：导入文字备份 JSON，返回新项目 */
export async function importBackup(backup: unknown) {
  const { data } = await http.post<import('@/types').Project>('/projects/import', { backup })
  return data
}

/** GET /config：运行模式、模型就绪状态、用量与配额。设置页与工作台都用它。 */
/** 一条视频计价行：某模型某清晰度每秒多少积分（原 billing videoCatalog）。 */
export interface VideoCatalogRow {
  model: string
  resolution?: string
  workspace?: string
  freeUntil?: string
  flatRate?: boolean
  creditsPerCall?: number
  creditsPerSecond?: number
  creditsPerInputSecond?: number
}

export interface VideoQualityOptions {
  resolutions: string[]
  /** 单次视频请求可生成的时长区间（秒），由后端模型能力表决定。 */
  duration?: [number, number]
}

/** 后台「模型与密钥 → 视频」里配置的单个模型能力。 */
export interface VideoModelCapability {
  resolutions: string[]
  minDuration: number
  maxDuration: number
  referenceImages?: boolean
  referenceVideos?: boolean
  referenceAudios?: boolean
  audioNeedsVisual?: boolean
  firstFrame?: boolean
  lastFrame?: boolean
  maxImages?: number
  maxVideos?: number
  maxAudios?: number
}

/**
 * 一条非视频类计价行：文本按千 token、图片/配音按次。
 *
 * 与 VideoCatalogRow 分开是因为字段形状不同 —— 视频要 resolution，
 * 文本要 inputPerThousand / outputPerThousand。混在一张表里前端每处都要判断。
 */
export interface GenerationCatalogRow {
  /** 计价类目：rewrite/outline/assets/shots/image/shot-image/speech */
  kind: string
  model: string
  workspace?: string
  basePrice?: boolean
  resolution?: string
  freeUntil?: string
  exactModel?: boolean
  flatRate?: boolean
  creditsPerCall?: number
  creditsPerSecond?: number
  inputPerThousand?: number
  outputPerThousand?: number
}

export interface ImageQualityOptions {
  parameter: 'size' | 'quality'
  values: string[]
}

export type VideoPricingWorkspace = 'story' | 'whole' | 'episodic' | 'canvas'

export type CanvasPromptLimits = Record<'video' | 'image' | 'audio' | 'text', number>

export interface StudioConfig {
  version: string
  mode: string
  styles: string[]
  ratios: string[]
  videoModels: string[]
  videoQualityOptions?: Record<string, VideoQualityOptions>
  /** 每个视频模型最终生效的能力（后台可覆盖，后端校验同源）。 */
  videoCapabilities?: Record<string, VideoModelCapability>
  videoOptionsByWorkspace?: Partial<Record<VideoPricingWorkspace, Record<string, string[]>>>
  videoDefaultsByWorkspace?: Partial<Record<VideoPricingWorkspace, {
    model: string
    resolution: string
    resolutions?: Record<string, string> | null
  }>>
  videoSupportedResolutions?: Record<string, string[]>
  videoModel: string
  videoResolution: string
  videoDefaultResolutions?: Record<string, string> | null
  canvasVideoModel?: string
  canvasVideoResolution?: string
  canvasVideoDefaultResolutions?: Record<string, string> | null
  videoPricingRequired?: boolean
  generationPricingRequired?: boolean
  textProvider?: string
  textProviderLabel?: string
  promptOptimizationModel?: string
  textModel?: string
  storyTextModels?: string[]
  canvasTextModel?: string
  canvasTextModels?: string[]
  /** 文本模型单次输出上限（token）。画布文本节点的积分预估按它估输出量 */
  textMaxTokens?: number
  imageModel?: string
  canvasImageModel?: string
  canvasImageModels?: string[]
  speechModel?: string
  canvasSpeechModel?: string
  canvasSpeechModels?: string[]
  canvasAgentModels?: Record<'text' | 'image' | 'video' | 'speech', string[]>
  /** 画布节点「自选模型」的候选清单（后端按能力分类，见 handler.ModelCandidates） */
  textModels?: string[]
  imageModels?: string[]
  /**
   * 后台配置的模型显示别名，key 形如 "video:wan2.7-t2v"。
   * 只用于界面文案；模型 ID、套餐权限和计费仍按原名。
   */
  modelAliases?: Record<string, string>
  imageQualityOptions?: Record<string, ImageQualityOptions>
  textReady: boolean
  imageReady: boolean
  videoReady: boolean
  speechReady: boolean
  asrReady: boolean
  imageReferenceReady?: boolean
  voiceReady?: boolean
  speechVoices?: string[]
  speechVoiceLabels?: Record<string, string>
  seedAudioVoices?: string[]
  speechModelReady?: Record<string, boolean>
  speechVoicesByModel?: Record<string, string[]>
  storySpeechModels?: string[]
  /**
   * 视频单价表（原 /config 的 videoCatalog，服务端由计价规则生成）。
   * 清晰度下拉的「· N 积分/秒」和「当前分段预计 N 积分」都从这里算。
   */
  videoCatalog?: VideoCatalogRow[]
  /**
   * 文本 / 图片 / 配音的计价行（后端由计价规则生成）。
   * 画布节点卡片靠它显示「约 N 积分」，与后台价目表同源，
   * 避免画布上看到的预估和实际扣费不是一回事。
   */
  generationCatalog?: GenerationCatalogRow[]
  /**
   * 当前账号生效套餐的权限摘要（后端 buildConfig 下发）。
   * 只用于体验层（隐藏画布入口 / 收窄清晰度候选），真正的拦截在服务端。
   * 字段缺失 = 未配置权限 = 不限。
   */
  entitlements?: {
    source?: string
    canvas?: boolean
    maxResolution?: string
    videoModels?: string[]
    limitations?: boolean
  }
  /**
   * 短剧模块是否已接入。后端未启用时不注册 /dramas 路由，
   * 导航据此隐藏「短剧」入口，避免点进去 404。
   */
  dramaReady?: boolean
  /**
   * 小说库「选题书目」是否开放（后台「功能开关」）。
   * false 时前端连页签都不渲染，后端 /novels/catalog/* 同时 404。
   */
  novelCatalogReady?: boolean
  canvasPromptLimits?: CanvasPromptLimits
  canvasPromptMaxChars?: number
  canvasTextMaxChars?: number
  cloud: boolean
  usage?: {
    unlimited?: boolean
    usedBytes?: number
    maxBytes?: number | null
    projects?: number
    maxProjects?: number | null
    aiUsed?: number
    aiLimitsEnabled?: boolean
    aiLimit?: number | null
    aiRemaining?: number | null
    siteAiLimit?: number | null
    siteAiRemaining?: number | null
  }
}

export async function getConfig() {
  const { data } = await http.get<StudioConfig>('/config')
  return data
}

/** PATCH /auth/profile：修改昵称（原版 cloud-profile 表单）。 */
export async function updateProfile(displayName: string) {
  const { data } = await http.patch<{ id: string; username: string; displayName: string }>(
    '/auth/profile',
    { displayName },
  )
  return data
}

/** GET /preferences：服务端偏好（自定义风格等） */
export interface PCHomeBanner {
  id: string
  image: string
  badge: string
  title: string
  subtitle: string
  link?: string
}

export async function getHomeStyles() {
  const { data } = await http.get<{ templates: Array<{ name: string; description: string; imageUrl: string }> }>('/home/styles')
  return data.templates
}

export async function getPCHomeBanners() {
  const { data } = await http.get<{ configured: boolean; banners: PCHomeBanner[] }>('/pc/banners')
  return data
}

export async function getPreferences() {
  const { data } = await http.get<{ styles?: string[]; [k: string]: unknown }>('/preferences')
  return data
}

/** POST /preferences/styles：新增（action 缺省）或移除（action='remove'）自定义风格 */
export async function postStyle(style: string, action?: 'remove') {
  const { data } = await http.post<{ styles?: string[]; [k: string]: unknown }>('/preferences/styles', {
    style,
    ...(action ? { action } : {}),
  })
  return data
}

export { rev }
