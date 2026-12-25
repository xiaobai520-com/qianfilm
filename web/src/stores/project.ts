import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import http, { ApiClientError } from '@/api/http'
import { copyCanvasWork } from '@/api/gallery'
import type {
  Project,
  ProjectSummary,
  ProjectListResponse,
  HistoryResponse,
  VersionEntry,
} from '@/types'

/** 新建项目入参，字段与后端 createProjectReq 对齐 */
export interface CreateProjectInput {
  title: string
  prompt?: string
  inputMode?: string
  style?: string
  creationMode?: string
  textModel?: string
  imageModel?: string
  videoModel?: string
  language?: string
  ratio?: string
  duration?: number
  episodeCount?: number
}

function summarize(p: Project | ProjectSummary): ProjectSummary {
  if ('episodeTotal' in p) return p
  return {
    id: p.id,
    title: p.title,
    style: p.style,
    ratio: p.ratio,
    duration: p.duration,
    creationMode: p.creationMode,
    episodeTotal: p.episodes?.length || p.episodeCount || 0,
    archived: !!p.archived,
    revision: p.revision,
    // image 既可能是 MediaRef 也可能是裸字符串路径，取封面要把两种形态都兜住
    cover: coverOf(p.episodes?.[0]?.shots),
    updatedAt: p.updatedAt,
    createdAt: p.createdAt,
  }
}

function coverOf(shots: Project['episodes'][number]['shots'] | undefined): string {
  for (const s of shots || []) {
    if (!s.image) continue
    const url = typeof s.image === 'string' ? s.image : s.image.url
    if (url) return url
  }
  return ''
}

export const useProjectStore = defineStore('project', () => {
  const list = ref<ProjectSummary[]>([])
  const current = ref<Project | null>(null)
  const history = ref<VersionEntry[]>([])
  const loading = ref(false)
  const saving = ref(false)
  const search = ref('')
  const lastError = ref('')
  /** 乐观锁冲突置位，由界面提示用户刷新 */
  const conflict = ref(false)

  const filtered = computed(() => {
    const key = search.value.trim().toLowerCase()
    if (!key) return list.value
    return list.value.filter(
      (p) => p.title.toLowerCase().includes(key) || p.id.toLowerCase().includes(key),
    )
  })

  // ---- 分页状态（对应「禁止一次性加载全部内容」）----
  /** 每页条数；滚动/按钮触底再取下一页 */
  const pageSize = ref(24)
  /** 过滤后的总条数（服务端返回） */
  const total = ref(0)
  /** 是否还有下一页 */
  const hasMore = ref(false)
  /**
   * 'all' | 'false' | 'true'
   * 默认只取「创作中」，避免首页/任务中心把已归档项目也带出来；
   * 项目中心显式传 'all' 时，请求里不带 archived 参数（后端不传即全部）。
   */
  const archivedFilter = ref<'all' | 'false' | 'true'>('false')
  const sort = ref<'updated' | 'created' | 'title'>('updated')
  /** 正在加载下一页（与首屏 loading 区分，避免整页骨架闪烁） */
  const loadingMore = ref(false)

  interface ListOptions {
    /** 追加到现有列表末尾（加载更多） */
    append?: boolean
    archived?: 'all' | 'false' | 'true'
    sort?: 'updated' | 'created' | 'title'
  }

  async function fetchList(opts: ListOptions = {}) {
    if (opts.archived !== undefined) archivedFilter.value = opts.archived
    if (opts.sort !== undefined) sort.value = opts.sort

    const append = !!opts.append
    if (append) {
      if (!hasMore.value || loadingMore.value) return
      loadingMore.value = true
    } else {
      loading.value = true
    }
    lastError.value = ''
    try {
      const { data } = await http.get<ProjectListResponse>('/projects', {
        params: {
          view: 'summary',
          q: search.value.trim() || undefined,
          limit: pageSize.value,
          offset: append ? list.value.length : 0,
          archived: archivedFilter.value === 'all' ? undefined : archivedFilter.value,
          sort: sort.value,
        },
      })
      const items = data.projects || []
      list.value = append ? [...list.value, ...items] : items
      total.value = data.total ?? list.value.length
      hasMore.value = data.hasMore ?? false
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '加载项目失败'
      throw err
    } finally {
      loading.value = false
      loadingMore.value = false
    }
  }

  /** 加载下一页 */
  async function fetchMore() {
    await fetchList({ append: true })
  }

  async function fetchOne(id: string) {
    loading.value = true
    lastError.value = ''
    conflict.value = false
    try {
      const { data } = await http.get<Project>(`/projects/${encodeURIComponent(id)}`)
      current.value = data
      return data
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '加载项目失败'
      throw err
    } finally {
      loading.value = false
    }
  }

  async function create(input: CreateProjectInput) {
    saving.value = true
    lastError.value = ''
    try {
      const { data } = await http.post<Project>('/projects', input)
      list.value.unshift(summarize(data))
      total.value += 1
      return data
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '创建失败'
      throw err
    } finally {
      saving.value = false
    }
  }

  /**
   * 保存项目。后端 PATCH /projects/:id 需要 { revision, patch }。
   * - 成功：revision 递增，current 同步
   * - 409：别处已改过，conflict 置位
   */
  async function save(patch: Partial<Project> = {}) {
    if (!current.value) throw new Error('没有打开的项目')
    const id = current.value.id
    // 去掉不可由客户端改写的字段
    const { id: _id, revision: _rev, createdAt: _ca, updatedAt: _ua, ...rest } = patch
    saving.value = true
    lastError.value = ''
    try {
      const { data } = await http.patch<Project>(`/projects/${encodeURIComponent(id)}`, {
        revision: current.value.revision,
        patch: rest,
      })
      current.value = data
      const idx = list.value.findIndex((p) => p.id === id)
      if (idx >= 0) list.value[idx] = summarize(data)
      conflict.value = false
      return data
    } catch (err) {
      if (err instanceof ApiClientError && err.status === 409) conflict.value = true
      lastError.value = err instanceof ApiClientError ? err.message : '保存失败'
      throw err
    } finally {
      saving.value = false
    }
  }

  /**
   * 项目中心列表直接带 revision 后，重命名 / 改封面 / 归档都能带对乐观锁。
   * 旧接口或旧缓存没有 revision 时，回退拉一次完整项目。
   */
  async function projectRevision(id: string): Promise<number> {
    const item = list.value.find((p) => p.id === id)
    if (item && item.revision > 0) return item.revision
    const { data } = await http.get<Project>(`/projects/${encodeURIComponent(id)}`)
    if (current.value?.id === id) current.value = data
    return data.revision
  }

  /** 项目中心「编辑信息」：只改标题和封面，不会覆盖项目正文。 */
  async function updateMeta(id: string, patch: { title?: string; coverImage?: string }) {
    const revision = await projectRevision(id)
    const { data } = await http.patch<Project>(`/projects/${encodeURIComponent(id)}`, {
      revision,
      patch,
    })
    const idx = list.value.findIndex((p) => p.id === id)
    if (idx >= 0) list.value[idx] = summarize(data)
    if (current.value?.id === id) current.value = data
    return data
  }

  /** 重命名：对应原项目 wf-project-rename。 */
  async function rename(id: string, title: string) {
    return updateMeta(id, { title })
  }

  /** 复制：对应原项目 wf-project-copy 的 `POST /projects/:id/copy {revision, title}` */
  async function copy(id: string, title: string) {
    const revision = await projectRevision(id)
    const { data } = await http.post<Project>(`/projects/${encodeURIComponent(id)}/copy`, {
      revision,
      title,
    })
    await fetchList()
    return data
  }

  async function copyGalleryCanvas(workId: string) {
    const project = await copyCanvasWork(workId)
    list.value.unshift(summarize(project))
    total.value += 1
    return project
  }

  async function archive(id: string, archived: boolean) {
    const revision = await projectRevision(id)
    const { data } = await http.post<Project>(`/projects/${encodeURIComponent(id)}/archive`, {
      archived,
      revision,
    })
    const idx = list.value.findIndex((p) => p.id === id)
    if (idx >= 0) list.value[idx] = summarize(data)
    if (current.value?.id === id) current.value = data
    await fetchList()
    return data
  }

  /** 项目中心「删除项目」：物理删除。 */
  async function remove(id: string) {
    await http.delete(`/projects/${encodeURIComponent(id)}`)
    list.value = list.value.filter((p) => p.id !== id)
    total.value = Math.max(0, total.value - 1)
    if (current.value?.id === id) reset()
  }

  async function fetchHistory(id: string) {
    const { data } = await http.get<HistoryResponse>(`/projects/${encodeURIComponent(id)}/history`)
    history.value = data.versions || []
    return history.value
  }

  /**
   * 静默刷新：只更新 current，不切 loading 骨架、不碰 conflict。
   *
   * 默认流程用不到（分镜是原子入库，全部批次成功才写回）。
   * 只有后端开了 STORYBOARD_STREAM_PERSIST=true（每批完成即落库）时，
   * 生成页才需要定时调这个把最新分镜取回来——不能用 fetchOne，
   * 它会把 loading 置真，每几秒闪一次骨架屏。
   */
  async function refreshQuiet(id: string) {
    const { data } = await http.get<Project>(`/projects/${encodeURIComponent(id)}`)
    if (current.value?.id === id) current.value = data
    return data
  }

  /** 只改本地草稿，不落库；配合 save() 做手动保存 */
  function patchLocal(patch: Partial<Project>) {
    if (!current.value) return
    current.value = { ...current.value, ...patch }
  }

  function reset() {
    current.value = null
    history.value = []
    conflict.value = false
    lastError.value = ''
  }

  return {
    list,
    current,
    history,
    loading,
    saving,
    search,
    filtered,
    lastError,
    conflict,
    pageSize,
    total,
    hasMore,
    loadingMore,
    archivedFilter,
    sort,
    fetchMore,
    fetchList,
    fetchOne,
    refreshQuiet,
    create,
    save,
    updateMeta,
    rename,
    copy,
    copyGalleryCanvas,
    archive,
    remove,
    fetchHistory,
    patchLocal,
    reset,
  }
})
