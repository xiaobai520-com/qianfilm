<script setup lang="ts">
/**
 * 任务中心，1:1 还原原 app.js jobs()：
 * - page-header（eyebrow TASK QUEUE + 标题 + 刷新按钮）
 * - info-grid 三张 stat-card（运行与排队 / 已完成 / 失败或取消）
 * - table-wrap 表格：任务 / 项目（job-title + 逐项进度 + executionLines +
 *   用量 + 所属项目 + job-error）、状态 badge、创建时间、操作
 * - 空态 empty()（任务记录会留在这里…）
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useProjectStore } from '@/stores/project'
import AppIcon from '@/components/AppIcon.vue'
import { toast } from '@/composables/toast'
import { billingApi } from '@/api/billing'
import { confirmQuote } from '@/composables/billingDialogs'
import { onJobEvent, jobStream } from '@/composables/useJobEvents'
import { listJobsPage, listLibraryAssets, cancelJob, retryJob, type JobInfo, type LibraryEntry } from '@/api/workspace'
import { executionLines } from '@/utils/jobExecution'
import { dateHtml, jobNames, statusNames } from '@/utils/format'
import { useChunkedRender } from '@/composables/useChunkedRender'
import { t } from '@/i18n'

const router = useRouter()
const projects = useProjectStore()
const library = ref<LibraryEntry[]>([])
const jobs = ref<JobInfo[]>([])
const loading = ref(false)
const working = ref('')

// ---- 分页：服务端 limit/offset 真分页（页码 + 每页条数），不再一直往下追加 ----
const total = ref(0)
const pageSize = ref(20)
const page = ref(1)
const pages = computed(() => Math.max(1, Math.ceil(total.value / pageSize.value)))
const loadingMore = ref(false)
/** 全量口径的状态统计（服务端 GROUP BY，不受分页影响） */
const counts = ref<Record<string, number>>({})

// 每帧只插入 15 行表格，剩余行在后续帧补齐。
const { shown: shownJobs, pending: pendingRows } = useChunkedRender(jobs, 15)

const numActive = computed(() => (counts.value.queued || 0) + (counts.value.running || 0))
const completedCount = computed(() => counts.value.completed || 0)
const failedCount = computed(() => (counts.value.failed || 0) + (counts.value.cancelled || 0))

const stats = computed(() => [
  ['运行与排队', numActive.value],
  ['已完成', completedCount.value],
  ['失败或取消', failedCount.value],
] as [string, number][])

/** 实时推送状态文案：让「到底有没有在推」一眼可见，而不是靠猜。 */
const streamLabel = computed(() => {
  if (jobStream.status === 'open') {
    return jobStream.received > 0 ? t('实时推送 · 已连接') : t('实时推送 · 等待中')
  }
  if (jobStream.status === 'connecting') return t('实时推送 · 连接中')
  if (jobStream.status === 'error') return t('实时推送 · 连接中断，自动重连中')
  return t('实时推送 · 未连接')
})

/** 任务归属名：资产库任务找资产，其余找项目标题（原版小字）。 */
function ownerName(j: JobInfo): string {
  if (j.kind === 'canvas-text-stream') return '画布 AI 对话'
  if (j.library) {
    const entry = library.value.find((e) => e.asset.id === j.projectId)
    return entry?.asset.name || '资产'
  }
  return projects.list.find((p) => p.id === j.projectId)?.title || '项目'
}

/** 操作链接：资产库 → #/assets，画布 → #/canvas/:id，项目 → 项目链接。 */
function openTarget(j: JobInfo): string {
  if (j.library) return '/assets'
  const p = projects.list.find((item) => item.id === j.projectId)
  if (p?.creationMode === 'canvas') return `/canvas/${j.projectId}`
  return `/project/${j.projectId}`
}

/** 已续作：存在以本任务为 retryOf 的后续任务。 */
function hasRetry(j: JobInfo): boolean {
  return jobs.value.some((next) => next.retryOf === j.id)
}

/** 服务商返回用量合计（tokens）。 */
function totalTokens(j: JobInfo): number {
  return (j.generationResults || []).reduce((n, r) => n + Number(r.usage?.total_tokens || 0), 0)
}

function hasUsage(j: JobInfo): boolean {
  return (j.generationResults || []).some((r) => Number(r.usage?.total_tokens || 0) > 0)
}

async function load(silent = false) {
  if (!silent) loading.value = true
  try {
    // 项目/资产名解析需要两份列表；并发拉取，失败不阻塞任务列表本身
    const [jobPage, , libraryList] = await Promise.allSettled([
      listJobsPage(undefined, { limit: pageSize.value, offset: (page.value - 1) * pageSize.value }),
      projects.fetchList({ archived: 'false' }),
      listLibraryAssets({ limit: 200 }),
    ])
    if (jobPage.status === 'fulfilled') {
      // 进行中任务置顶 + 当前页历史。active 不分页，保证正在跑的永远在视野里。
      jobs.value = [...jobPage.value.active, ...jobPage.value.jobs]
      total.value = jobPage.value.total
      counts.value = jobPage.value.counts
    } else {
      throw jobPage.reason
    }
    if (libraryList.status === 'fulfilled') library.value = libraryList.value
  } catch (err) {
    if (!silent) toast(err instanceof Error ? err.message : '加载任务失败', true)
  } finally {
    loading.value = false
  }
}

/** 跳到第 n 页（越界自动夹住）；进行中任务每页都置顶，不参与分页 */
async function gotoPage(target: number) {
  if (loadingMore.value) return
  const last = Math.max(1, Math.ceil(total.value / pageSize.value))
  const p = Math.max(1, Math.min(Math.floor(target) || 1, last))
  loadingMore.value = true
  try {
    const res = await listJobsPage(undefined, {
      limit: pageSize.value,
      offset: (p - 1) * pageSize.value,
    })
    jobs.value = [...res.active, ...res.jobs]
    total.value = res.total
    counts.value = res.counts
    page.value = p
  } catch (err) {
    toast(err instanceof Error ? err.message : '翻页失败', true)
  } finally {
    loadingMore.value = false
  }
}

/** 改每页条数：回到第一页重新取 */
function setPageSize(size: number) {
  if (!Number.isFinite(size) || size === pageSize.value) return
  pageSize.value = size
  void gotoPage(1)
}

/**
 * 静默刷新：**只重拉当前页**。
 *
 * 以前是「按已加载条数一次拉回前 N 条」，翻得越深请求越大；
 * 现在固定 limit/offset，SSE 重连或取消/重试后对齐一次即可，
 * 既不会把用户拉回第一页，也不会因为几千条任务拖慢请求。
 */
async function refreshSilent() {
  if (loading.value || loadingMore.value) return
  try {
    const res = await listJobsPage(undefined, {
      limit: pageSize.value,
      offset: (page.value - 1) * pageSize.value,
    })
    jobs.value = [...res.active, ...res.jobs]
    total.value = res.total
    counts.value = res.counts
    // 任务变少导致当前页越界（比如停在第 9 页，结果只剩 3 页）→ 回到最后一页
    const last = Math.max(1, Math.ceil(res.total / pageSize.value))
    if (res.jobs.length === 0 && page.value > last) await gotoPage(last)
  } catch {
    // 兜底轮询失败保持安静，不打断用户看列表
  }
}

/**
 * SSE 推送的增量更新。
 *
 * 已存在 → 原地替换（进度、状态都靠它刷新）；
 * 不存在 → **只有进行中的任务才插入**。历史任务不往当前页里塞，
 * 否则任务一多就会被推送"灌"回几百条，分页形同虚设。
 */
function upsert(job: JobInfo) {
  const idx = jobs.value.findIndex((j) => j.id === job.id)
  if (idx !== -1) {
    jobs.value[idx] = job
    return
  }
  if (job.status === 'queued' || job.status === 'running') {
    jobs.value.unshift(job)
  }
}

async function cancel(j: JobInfo) {
  working.value = j.id
  try {
    // 直接把服务端返回的任务落到列表里：SSE 会慢半拍，refreshSilent 也可能因为
    // 正在翻页/加载而被跳过，不落这一笔的话行会停在「排队中/执行中」，
    // 看起来就像「取消没反应、过一会儿又冒出来」。
    upsert(await cancelJob(j.id))
    // 取消/重试后保留已翻出的分页深度，避免列表被打回第一页
    await refreshSilent()
    toast(t('任务已取消'))
  } catch (err) {
    const message = err instanceof Error ? err.message : ''
    // 点击与请求之间任务已经自己结束了（409「任务已结束」）：不算失败，对齐一次列表即可
    if (message.includes('已结束')) {
      await refreshSilent()
      return
    }
    toast(message || '取消失败', true)
  } finally {
    working.value = ''
  }
}

async function retry(j: JobInfo) {
  working.value = j.id
  try {
    const { data: quote } = await billingApi.retryQuote(j.id)
    if (quote.required && !(await confirmQuote(quote))) return
    upsert(await retryJob(j.id, quote.hash))
    await refreshSilent()
    toast(t('任务已重新排队'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '重试失败', true)
  } finally {
    working.value = ''
  }
}

let offJob: (() => void) | undefined
let offStream: (() => void) | undefined

onMounted(() => {
  void load()
  // SSE 实时推送任务状态，替代轮询。连接断开由 EventSource 自身重连，
  // 重连后后端会重发「进行中任务」快照，无需轮询兜底。
  offJob = onJobEvent((job) => upsert(job))
  // 断线期间进入终态的任务不会出现在「进行中」快照里，重连成功后对齐一次列表，
  // 否则表格会停在上次的状态上。只在重连那一刻拉一次，不是轮询。
  offStream = watch(
    () => jobStream.status,
    (s, prev) => {
      if (s === 'open' && prev && prev !== 'open') void refreshSilent()
    },
  )
})

onBeforeUnmount(() => {
  offJob?.()
  offStream?.()
})
</script>

<template>
  <main class="page">
    <div class="page-header">
      <div>
        <div class="eyebrow">TASK QUEUE</div>
        <h1>{{ t('任务中心') }}</h1>
        <p>{{ t('每次生成都有记录，失败后由你决定是否重试。') }}</p>
      </div>
      <div class="jobs-head-actions">
        <span class="stream-badge" :class="jobStream.status" :title="t('任务状态实时推送连接状态')">{{ streamLabel }}</span>
        <button class="btn" type="button" :disabled="loading" @click="load()"><AppIcon name="refresh" />{{ t('刷新') }}</button>
      </div>
    </div>

    <div class="info-grid">
      <div v-for="[n, c] in stats" :key="n" class="stat-card">
        <small>{{ n }}</small>
        <strong>{{ c }}</strong>
      </div>
    </div>

    <div v-if="jobs.length" class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>{{ t('任务 / 项目') }}</th>
            <th>{{ t('状态') }}</th>
            <th>{{ t('创建时间') }}</th>
            <th>{{ t('操作') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="j in shownJobs" :key="j.id">
            <td>
              <div class="job-title">{{ j.canvas ? t('画布自动执行') : jobNames[j.kind] || j.kind }}</div>
              <details v-if="j.canvasSteps?.length">
                <summary>{{ t('逐项进度') }}</summary>
                <ol>
                  <li v-for="(step, i) in j.canvasSteps" :key="i">
                    {{ step.label }} · {{ jobNames[step.kind] || step.kind }} ·
                    {{ statusNames[step.status] || step.status }}
                  </li>
                </ol>
              </details>
              <small v-if="j.totalTargets">已完成 {{ j.completedTargets ?? 0 }}/{{ j.totalTargets }} 项</small>
              <small v-for="(line, i) in executionLines(j)" :key="`l${i}`" class="job-detail">{{ line }}</small>
              <small v-if="hasUsage(j)">
                服务商返回用量 {{ totalTokens(j) }} tokens（费用以账单为准）
              </small>
              <small>{{ ownerName(j) }}</small>
              <div v-if="j.error" class="job-error">{{ j.error }}</div>
            </td>
            <td>
              <span
                class="badge"
                :class="j.status === 'completed' ? 'success' : j.status === 'running' || j.status === 'queued' ? 'warn' : ''"
              >
                {{ statusNames[j.status] || j.status }}<template v-if="j.status === 'running'">
                  · {{ j.progress }}%</template
                >
              </span>
            </td>
            <!-- 原版 i18n/index.js 的 dateHtml() 吐的是 <time data-q-date="...">，
                 裸文本会少一个节点，表格结构比对会在这里报差异 -->
            <td><time :data-q-date="j.createdAt">{{ dateHtml(j.createdAt) }}</time></td>
            <td>
              <div class="actions">
                <a v-if="j.projectId || j.library" class="btn small ghost" :href="openTarget(j)" @click.prevent="router.push(openTarget(j))">
                  {{ j.library ? t('打开资产库') : t('打开项目') }}
                </a>
                <button
                  v-if="j.kind !== 'canvas-text-stream' && (j.status === 'queued' || j.status === 'running')"
                  class="btn small"
                  type="button"
                  :disabled="working === j.id"
                  @click="cancel(j)"
                >
                  {{ t('取消') }}
                </button>
                <span v-else-if="(j.status === 'failed' || j.status === 'cancelled') && hasRetry(j)" class="badge">
                  {{ t('已续作') }}
                </span>
                <button
                  v-else-if="j.kind !== 'canvas-text-stream' && (j.status === 'failed' || j.status === 'cancelled')"
                  class="btn small"
                  type="button"
                  :disabled="working === j.id"
                  @click="retry(j)"
                >
                  {{ t('重试') }}
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="jobs.length && pendingRows > 0" class="list-more">
      <span class="list-more-hint">{{ t('正在渲染 {0} 项…', pendingRows) }}</span>
    </div>

    <!-- 分页条：服务端 limit/offset，页码/每页条数都可调 -->
    <div v-if="jobs.length" class="job-pager">
      <span class="job-pager-info">
        {{ t('共 {0} 条 · 第 {1} / {2} 页', total, page, pages) }}
        <small v-if="jobs.length > total">{{ t('（含进行中的任务）') }}</small>
      </span>
      <div class="job-pager-btns">
        <button
          class="btn small ghost"
          type="button"
          :disabled="page <= 1 || loadingMore"
          @click="gotoPage(1)"
        >
          {{ t('首页') }}
        </button>
        <button
          class="btn small ghost"
          type="button"
          :disabled="page <= 1 || loadingMore"
          @click="gotoPage(page - 1)"
        >
          {{ t('上一页') }}
        </button>
        <button
          class="btn small ghost"
          type="button"
          :disabled="page >= pages || loadingMore"
          @click="gotoPage(page + 1)"
        >
          {{ t('下一页') }}
        </button>
        <button
          class="btn small ghost"
          type="button"
          :disabled="page >= pages || loadingMore"
          @click="gotoPage(pages)"
        >
          {{ t('末页') }}
        </button>
        <label class="job-pager-size">
          {{ t('每页') }}
          <select
            :value="pageSize"
            :disabled="loadingMore"
            @change="setPageSize(Number(($event.target as HTMLSelectElement).value))"
          >
            <option :value="20">20</option>
            <option :value="50">50</option>
            <option :value="100">100</option>
          </select>
        </label>
      </div>
    </div>

    <div v-if="!jobs.length" class="empty">
      <AppIcon name="jobs" />
      <h3>{{ t('任务记录会留在这里') }}</h3>
      <p>{{ t('开始生成大纲、识别资产或合成视频后，可以在这里查看执行结果。') }}</p>
      <a class="btn" href="/home" @click.prevent="router.push('/home')">{{ t('开始创作') }}</a>
    </div>
  </main>
</template>

<style scoped>
.jobs-head-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
/* 分页条：左边「共 N 条 · 第 x/y 页」，右边按钮组 + 每页条数 */
.job-pager {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-top: 14px;
}
.job-pager-info {
  font-size: 12px;
  color: var(--muted, #6b7280);
}
.job-pager-info small {
  margin-left: 4px;
  opacity: 0.8;
}
.job-pager-btns {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.job-pager-btns .btn[disabled] {
  opacity: 0.45;
  cursor: not-allowed;
}
.job-pager-size {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--muted, #6b7280);
}
.job-pager-size select {
  height: 28px;
  padding: 0 6px;
  font-size: 12px;
  color: inherit;
  background: transparent;
  border: 1px solid var(--line, rgba(15, 23, 42, 0.14));
  border-radius: 6px;
}
/* 实时推送状态：绿=已连上，黄=连接中，红=断开走轮询兜底 */
.stream-badge {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  line-height: 1;
  padding: 6px 9px;
  border-radius: 999px;
  border: 1px solid #3a4753;
  background: #161d24;
  color: #9fb0c0;
  white-space: nowrap;
}
.stream-badge::before {
  content: '';
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}
.stream-badge.open {
  border-color: #2c796a;
  background: #10312b;
  color: #6fe0c6;
}
.stream-badge.connecting {
  border-color: #8a7434;
  background: #2b2513;
  color: #e3c377;
}
.stream-badge.error {
  border-color: #7a3a3a;
  background: #2c1616;
  color: #f08a8a;
}
</style>
