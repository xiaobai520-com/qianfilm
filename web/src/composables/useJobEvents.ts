import { reactive, ref, watch } from 'vue'
import { EventSourceParserStream } from 'eventsource-parser/stream'
import { notifyUnauthorized } from '@/api/http'
import type { JobInfo } from '@/api/workspace'
import { t } from '@/i18n'

// 共用一条随登录会话开启的任务事件连接。用 fetch 读取 HTTP 状态，401 时停止重连。
type Listener = (job: JobInfo) => void

const sessionUserId = ref<string>()
let connection: AbortController | undefined
const listeners = new Set<Listener>()

/** 连接状态，供界面显示「实时推送是否真的在跑」。 */
export const jobStream = reactive({
  status: 'idle' as 'idle' | 'connecting' | 'open' | 'error',
  lastEventAt: 0,
  received: 0,
})

/** 心跳间隔 15s，40s 没收到任何东西（含 ping）就判定连接已死。 */
const STALE_MS = 40000
const WATCHDOG_MS = 5000
/** 重连退避：连续失败时 1s→2s→4s→8s，最长 15s，避免断网时的重连风暴。 */
const RECONNECT_MIN_MS = 1000
const RECONNECT_MAX_MS = 15000

let lastSeenAt = 0
let reconnectDelay = RECONNECT_MIN_MS
let reconnectTimer: ReturnType<typeof setTimeout> | null = null
let watchdogTimer: ReturnType<typeof setInterval> | null = null

function markAlive() {
  lastSeenAt = Date.now()
  jobStream.lastEventAt = lastSeenAt
  if (jobStream.status !== 'open') jobStream.status = 'open'
}

function teardown() {
  connection?.abort()
  connection = undefined
  if (watchdogTimer) {
    clearInterval(watchdogTimer)
    watchdogTimer = null
  }
  if (reconnectTimer) {
    clearTimeout(reconnectTimer)
    reconnectTimer = null
  }
}

function scheduleReconnect() {
  if (reconnectTimer || !sessionUserId.value || !listeners.size) return
  const delay = reconnectDelay
  reconnectDelay = Math.min(RECONNECT_MAX_MS, reconnectDelay * 2)
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null
    connect()
  }, delay)
}

function connect() {
  if (connection || reconnectTimer || !sessionUserId.value || !listeners.size) return
  const controller = new AbortController()
  connection = controller
  jobStream.status = 'connecting'
  lastSeenAt = Date.now()
  watchdogTimer = setInterval(() => {
    if (Date.now() - lastSeenAt > STALE_MS) controller.abort()
  }, WATCHDOG_MS)
  void readJobStream(controller)
}

async function readJobStream(controller: AbortController) {
  try {
    const response = await fetch('/qianapi/jobs/events', {
      credentials: 'same-origin',
      headers: { Accept: 'text/event-stream' },
      cache: 'no-store',
      signal: controller.signal,
    })
    if (connection !== controller) return
    if (response.status === 401) {
      setJobStreamUser(undefined)
      notifyUnauthorized()
      return
    }
    if (!response.ok || !response.body || !response.headers.get('content-type')?.startsWith('text/event-stream')) return
    reconnectDelay = RECONNECT_MIN_MS
    markAlive()
    const reader = response.body.pipeThrough(new TextDecoderStream()).pipeThrough(new EventSourceParserStream()).getReader()
    try {
      for (;;) {
        const { done, value } = await reader.read()
        if (done || connection !== controller) break
        markAlive()
        if (!value.event || value.event === 'message') dispatchJob(value.data)
      }
    } finally {
      reader.releaseLock()
    }
  } catch {
    // 断网或心跳超时后按退避间隔重连。
  } finally {
    if (connection === controller) {
      teardown()
      jobStream.status = 'error'
      scheduleReconnect()
    }
  }
}

function dispatchJob(data: string) {
  let job: JobInfo
  try {
    job = JSON.parse(data) as JobInfo
  } catch {
    return
  }
  if (!job || typeof job.id !== 'string') return
  jobStream.received += 1
  for (const listener of listeners) {
    try {
      listener(job)
    } catch {
      // 一个订阅者失败时继续通知其他订阅者。
    }
  }
}

export function setJobStreamUser(userId?: string) {
  if (sessionUserId.value === userId) return
  teardown()
  jobStream.status = 'idle'
  jobStream.lastEventAt = 0
  jobStream.received = 0
  reconnectDelay = RECONNECT_MIN_MS
  sessionUserId.value = userId
  connect()
}

/** 注册任务变更监听，最后一个订阅取消时关闭连接。 */
export function onJobEvent(fn: Listener): () => void {
  listeners.add(fn)
  connect()
  return () => {
    listeners.delete(fn)
    if (listeners.size === 0) {
      teardown()
      jobStream.status = 'idle'
    }
  }
}

// 移动端/笔记本休眠唤醒、切回标签页时，连接往往是半开的：立刻做一次存活检查。
if (typeof document !== 'undefined') {
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState !== 'visible') return
    if (Date.now() - lastSeenAt > STALE_MS / 2) {
      connection?.abort()
    }
  })
}

const TERMINAL = ['completed', 'failed', 'cancelled']

/**
 * 等待某个任务进入终态。onTick 每次回调进度。
 *
 * 纯 SSE：订阅 onJobEvent，收到该任务的推送即回调进度；进入终态即结算。
 * 后端 progressHeartbeat 每 2 秒推进度并推送，所以进度是实时更新的。
 * 重连后后端会重发「进行中任务」快照，probe 同时补查可能漏掉的终态。
 *
 * probe：订阅之后和重连时查一次任务状态。
 *
 * 为什么必须有：入队接口返回 job id 之后才轮到前端挂监听，而 worker 是 300ms
 * 一跳——demo 模式下生图几十毫秒就跑完了，那一次「completed」推送发生在监听
 * 挂上之前，直接丢掉。丢了以后 Promise 永不结算，卡片就永远停在「生成中…」。
 * 传了 probe 的实现（GET /jobs/:id）能把这个时间窗补回来。
 * 设置 idleProbeMs 后，任务推送停更时继续补查，并对等待设置上限。
 */
export function waitJob(
  jobId: string,
  onTick?: (status: string, progress: number) => void,
  probe?: () => Promise<{ status: string; error?: string } | null>,
  idleProbeMs?: number,
  maxWaitMs = 300_000,
): Promise<{ status: string; error?: string }> {
  if (!sessionUserId.value) return Promise.resolve({ status: 'unknown', error: t('请先登录') })
  return new Promise((resolve) => {
    let settled = false
    let checking = false
    let probeTimer: ReturnType<typeof setTimeout> | undefined
    let timeout: ReturnType<typeof setTimeout> | undefined

    const finish = (result: { status: string; error?: string }) => {
      if (settled) return
      settled = true
      off()
      stopSessionWatch()
      stopStreamWatch()
      clearTimeout(probeTimer)
      clearTimeout(timeout)
      resolve(result)
    }

    const scheduleProbe = () => {
      if (!idleProbeMs || !probe || settled || checking) return
      clearTimeout(probeTimer)
      probeTimer = setTimeout(checkStatus, idleProbeMs)
    }

    async function checkStatus() {
      if (!probe || settled || checking) return
      checking = true
      try {
        const state = await probe()
        if (!state || settled) return
        onTick?.(state.status, 0)
        if (TERMINAL.includes(state.status)) finish(state)
      } catch {
        // 查询失败期间继续接收 SSE。
      } finally {
        checking = false
        scheduleProbe()
      }
    }

    const off = onJobEvent((job) => {
      if (job.id !== jobId) return
      onTick?.(job.status, job.progress)
      if (TERMINAL.includes(job.status)) {
        finish({ status: job.status, error: job.error })
      } else {
        scheduleProbe()
      }
    })
    const stopSessionWatch = watch(sessionUserId, () => {
      finish({ status: 'unknown', error: t('请先登录') })
    }, { flush: 'sync' })
    const stopStreamWatch = watch(() => jobStream.status, (status) => {
      if (status === 'open') void checkStatus()
    })

    if (probe && idleProbeMs) {
      timeout = setTimeout(() => finish({ status: 'unknown', error: t('任务可能仍在运行，请到任务中心查看') }), maxWaitMs)
    }
    // 先订阅再补查，避免遗漏两者之间的终态通知。
    void checkStatus()
  })
}
