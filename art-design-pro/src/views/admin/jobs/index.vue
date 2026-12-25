<!-- 生成任务：全站任务队列（用户、类型、状态、进度） -->
<template>
  <div class="admin-page p-4">
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">生成任务</h2>
        <p class="text-sm text-gray-500">查看全站已提交的生成任务和失败原因</p>
      </div>
      <ElSpace wrap>
        <ElSelect v-model="category" aria-label="生成类型" style="width: 140px">
          <ElOption label="全部类型" value="" />
          <ElOption label="音频生成" value="audio" />
        </ElSelect>
        <ElInput v-model="keyword" placeholder="筛选用户 / 项目 / 任务编号" clearable style="width: 240px" />
        <ElButton :loading="loading" @click="load">刷新</ElButton>
      </ElSpace>
    </div>

    <ElCard shadow="never">
      <ElTable :data="jobs" v-loading="loading" size="small" border>
        <ElTableColumn label="用户与项目" min-width="220">
          <template #default="{ row }">
            <div class="font-medium">{{ row.username || '—' }}</div>
            <div class="text-xs text-gray-500">{{ row.projectTitle || '' }}</div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="生成类型" width="140">
          <template #default="{ row }">
            {{ jobKindLabel(row.kind, row.audioTask) }}
            <div v-if="row.audioTask && row.kind === 'batch'" class="text-xs text-gray-500">含音频生成</div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="状态" min-width="220">
          <template #default="{ row }">
            <ElTag :type="statusType(row.status)" size="small">{{ statusLabel(row.status) }}</ElTag>
            <span class="ml-2 text-xs text-gray-500">{{ row.progress ?? 0 }}%</span>
            <div v-if="row.error" class="text-xs text-red-500 mt-1 break-all">{{ row.error }}</div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="时间" width="170">
          <template #default="{ row }">{{ time(row.updated_at) }}</template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="84" fixed="right">
          <template #default="{ row }">
            <ElButton link type="primary" @click="openDetail(row.id)">详情</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>

      <div class="flex items-center justify-between mt-3">
        <span class="text-xs text-gray-500">
          共 {{ total }} 条 · 第 {{ page }} / {{ pages }} 页
        </span>
        <ElPagination
          v-model:current-page="page"
          :page-size="pageSize"
          :total="total"
          layout="prev, pager, next"
          background
          small
        />
      </div>
    </ElCard>

    <ElDrawer v-model="detailOpen" title="生成任务详情" size="min(900px, 100vw)">
      <div v-loading="detailLoading" class="min-h-32">
        <ElAlert v-if="detailError" :title="detailError" type="error" :closable="false" class="mb-3" />
        <div class="flex flex-wrap items-center gap-2 mb-3">
          <span class="font-mono text-xs break-all">{{ detailId }}</span>
          <ElTag v-if="detail" :type="statusType(detail.status)" size="small">
            {{ statusLabel(detail.status) }}
          </ElTag>
          <ElButton size="small" :loading="detailLoading" @click="loadDetail()">刷新详情</ElButton>
        </div>
        <template v-if="detail">
          <ElAlert v-if="detail.error" :title="detail.error" type="warning" :closable="false" />
          <ElTabs v-model="detailTab">
            <ElTabPane label="用户输入与素材" name="input">
              <p v-if="history?.revision" class="text-xs text-gray-500 mb-2">
                项目历史快照 · 版本 {{ history.revision }}
              </p>
              <section v-for="item in canvasInputs" :key="item.id" class="mb-4">
                <h3 class="font-medium mb-2">{{ item.input.title || item.input.nodeId }}</h3>
                <pre v-if="item.input.settings?.prompt" class="job-json">{{ item.input.settings.prompt }}</pre>
                <ul v-if="item.input.materials?.length" class="job-materials">
                  <li v-for="(media, index) in item.input.materials" :key="index">
                    <span>{{ mediaKind[media.kind] || media.kind }} · {{ media.name }}</span>
                    <a v-if="mediaLink(media.url)" :href="mediaLink(media.url)" target="_blank" rel="noopener noreferrer">查看素材</a>
                  </li>
                </ul>
                <details>
                  <summary>节点输入与解析参数</summary>
                  <pre class="job-json">{{ JSON.stringify(item.input, null, 2) }}</pre>
                </details>
              </section>
              <details :open="!canvasInputs.length">
                <summary>任务参数</summary>
                <pre v-if="detail.input" class="job-json">{{ pretty(detail.input) }}</pre>
              </details>
            </ElTabPane>
            <ElTabPane label="模型请求与返回" name="model">
              <ElEmpty v-if="!modelCalls.length" :description="detail.records.length ? '暂无模型调用' : '此任务暂无模型请求记录'" :image-size="56" />
              <details v-for="(record, index) in modelCalls" :key="record.id" class="job-record" :open="index === 0">
                <summary>
                  第 {{ record.targetIndex + 1 }} 项 · {{ record.method === 'GET' ? '查询模型任务' : record.method }}
                  <ElTag v-if="record.statusCode" :type="record.statusCode < 400 ? 'success' : 'danger'" size="small">
                    HTTP {{ record.statusCode }}
                  </ElTag>
                  <span v-else class="text-xs text-gray-500">{{ record.finishedAt ? '调用失败' : '等待返回' }}</span>
                </summary>
                <p class="text-xs text-gray-500 my-2 break-all">{{ record.method }} {{ record.endpoint }} · {{ time(record.finishedAt || record.createdAt) }}</p>
                <template v-if="record.request">
                  <h4 class="text-sm font-medium">请求体</h4>
                  <pre class="job-json">{{ pretty(record.request) }}</pre>
                </template>
                <template v-if="record.response">
                  <h4 class="text-sm font-medium">模型返回</h4>
                  <pre class="job-json">{{ pretty(record.response) }}</pre>
                </template>
                <ElAlert v-if="record.error" :title="record.error" type="error" :closable="false" />
              </details>
              <details v-for="record in executions.filter(row => row.response || row.error)" :key="record.id" class="job-record">
                <summary>第 {{ record.targetIndex + 1 }} 项 · 处理结果 {{ record.targetId }}</summary>
                <pre v-if="record.response" class="job-json">{{ pretty(record.response) }}</pre>
                <ElAlert v-if="record.error" :title="record.error" type="error" :closable="false" />
              </details>
            </ElTabPane>
          </ElTabs>
          <ElButton v-if="detail.nextAfter" :loading="detailLoading" size="small" @click="loadDetail(detail.nextAfter)">
            加载后续记录
          </ElButton>
        </template>
      </div>
    </ElDrawer>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf, { type GenerationJobDetail } from '@/api/qianfilm'
  import { kindLabel, statusLabel, statusType, time } from '@/utils/admin'

  defineOptions({ name: 'AdminJobs' })

  const loading = ref(false)
  type JobRow = Awaited<ReturnType<typeof qf.jobsPage>>['data']['items'][number]
  const jobs = ref<JobRow[]>([])
  const keyword = ref('')
  const category = ref('')
  const detailOpen = ref(false)
  const detailLoading = ref(false)
  const detailId = ref('')
  const detailTab = ref('input')
  const detailError = ref('')
  const detail = ref<GenerationJobDetail>()
  let detailRequest = 0

  interface CanvasInput {
    nodeId: string
    title?: string
    settings?: { prompt?: string }
    materials?: Array<{ kind: string; name: string; url: string }>
  }

  const mediaKind: Record<string, string> = { image: '图片', video: '视频', audio: '音频' }
  const executions = computed(() => detail.value?.records.filter(row => row.type === 'execution') || [])
  const modelCalls = computed(() => detail.value?.records.filter(row => row.type === 'model') || [])
  const history = computed(() => parse<{ revision: number; nodes: CanvasInput[] }>(detail.value?.historicalCanvasInput))
  const canvasInputs = computed(() => {
    if (history.value?.nodes) return history.value.nodes.map(input => ({ id: input.nodeId, input }))
    return executions.value.flatMap(record => {
      const input = parse<{ canvas?: CanvasInput }>(record.request)?.canvas
      return input ? [{ id: record.id, input }] : []
    })
  })

  function parse<T>(value?: string): T | undefined {
    if (!value) return undefined
    try {
      return JSON.parse(value) as T
    } catch {
      return undefined
    }
  }

  function pretty(value: string) {
    const parsed = parse<unknown>(value)
    return typeof parsed === 'string' ? parsed : parsed === undefined ? value : JSON.stringify(parsed, null, 2)
  }

  function mediaLink(value: string) {
    if (value.startsWith('/media/')) return value
    try {
      const url = new URL(value)
      return ['http:', 'https:'].includes(url.protocol) ? url.href : ''
    } catch {
      return ''
    }
  }

  function openDetail(id: string) {
    detailId.value = id
    detail.value = undefined
    detailTab.value = 'input'
    detailOpen.value = true
    void loadDetail()
  }

  async function loadDetail(after = 0) {
    const request = ++detailRequest
    detailLoading.value = true
    detailError.value = ''
    try {
      const { data } = await qf.jobDetail(detailId.value, after)
      if (request === detailRequest && detailOpen.value) {
        detail.value = after && detail.value
          ? { ...data, records: [...detail.value.records, ...data.records] }
          : data
      }
    } catch (e) {
      if (request === detailRequest) detailError.value = e instanceof Error ? e.message : '加载详情失败'
    } finally {
      if (request === detailRequest) detailLoading.value = false
    }
  }
  function jobKindLabel(kind: string, audioTask?: boolean) {
    if (kind === 'voice-design') return '角色音频生成'
    if (audioTask && kind === 'canvas-node') return '画布任务（含音频）'
    return kindLabel(kind)
  }
  const page = ref(1)
  const pageSize = 20
  const total = ref(0)
  const pages = computed(() => Math.max(1, Math.ceil(total.value / pageSize)))
  let activeRequest: AbortController | undefined
  let searchTimer: ReturnType<typeof setTimeout> | undefined

  watch([category, keyword], () => {
    activeRequest?.abort()
    clearTimeout(searchTimer)
    searchTimer = setTimeout(() => {
      searchTimer = undefined
      if (page.value === 1) void load()
      else page.value = 1
    }, 250)
  })
  watch(page, () => { void load() })
  onBeforeUnmount(() => {
    activeRequest?.abort()
    clearTimeout(searchTimer)
  })

  async function load() {
    clearTimeout(searchTimer)
    activeRequest?.abort()
    const request = new AbortController()
    activeRequest = request
    loading.value = true
    try {
      const search = keyword.value.trim()
      const audioSearch = search === '音频' || search === '音频生成'
      const { data } = await qf.jobsPage({ page: page.value, category: audioSearch ? 'audio' : category.value, keyword: audioSearch ? '' : search }, request.signal)
      if (request.signal.aborted) return
      jobs.value = data.items
      total.value = data.total
      if (page.value > pages.value) page.value = pages.value
    } catch (e: unknown) {
      if (!request.signal.aborted) ElMessage.error(e instanceof Error ? e.message : '加载失败')
    } finally {
      if (activeRequest === request) loading.value = false
    }
  }

  onMounted(load)
  onActivated(() => { if (!loading.value) void load() })
</script>

<style scoped>
  .job-json {
    max-height: 440px;
    margin: 8px 0 12px;
    padding: 12px;
    overflow: auto;
    overflow-wrap: anywhere;
    white-space: pre-wrap;
    background: var(--el-fill-color-light);
    border-radius: 6px;
    font-size: 12px;
  }

  .job-materials {
    margin: 8px 0 12px;
    font-size: 13px;
  }

  .job-materials li {
    display: flex;
    gap: 12px;
    justify-content: space-between;
    padding: 6px 0;
    overflow-wrap: anywhere;
  }

  .job-materials a {
    flex-shrink: 0;
    color: var(--el-color-primary);
  }

  .job-record {
    margin-bottom: 10px;
    padding: 10px;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: 6px;
  }

  summary {
    cursor: pointer;
  }
</style>
