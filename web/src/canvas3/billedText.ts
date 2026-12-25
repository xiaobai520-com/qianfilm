import { computed, shallowRef, watch, type Ref } from 'vue'
import { billingApi, type QuoteResult } from '@/api/billing'
import { enqueueJob, getJob } from '@/api/workspace'
import { confirmQuote } from '@/composables/billingDialogs'
import { waitJob } from '@/composables/useJobEvents'
import { formatNumber, t } from '@/i18n'

export interface CanvasTextRequest {
  projectId: string
  kind: 'canvas-structure' | 'canvas-prompt-optimize' | 'canvas-subtitle-translate'
  model?: string
  skillId?: string
  skillRevision?: number
  messages: Array<{ role: 'system' | 'user' | 'assistant'; content: string }>
}

async function quoteCanvasText({ projectId, ...input }: CanvasTextRequest, signal?: AbortSignal) {
  const { data: quote } = await billingApi.quote(projectId, input, signal)
  if (
    typeof quote?.required !== 'boolean' ||
    !Number.isInteger(quote.total) ||
    quote.total < 0 ||
    (quote.required && !quote.hash)
  ) {
    throw new Error(t('未收到有效的生成报价，请重试'))
  }
  return quote
}

type QuotePreview = 'loading' | { quote: QuoteResult } | { error: string }

/** 输入停顿后显示服务端报价，输入改变时取消旧查询。 */
export function useCanvasTextQuote(request: Ref<CanvasTextRequest | null>) {
  const preview = shallowRef<QuotePreview | null>(null)

  watch(request, (input, _, onCleanup) => {
    preview.value = input ? 'loading' : null
    if (!input) return

    const controller = new AbortController()
    const timer = window.setTimeout(async () => {
      try {
        const quote = await quoteCanvasText(input, controller.signal)
        if (!controller.signal.aborted) preview.value = { quote }
      } catch (err) {
        if (!controller.signal.aborted) {
          preview.value = { error: err instanceof Error ? err.message : t('报价暂不可用') }
        }
      }
    }, 350)

    onCleanup(() => {
      window.clearTimeout(timer)
      controller.abort()
    })
  }, { immediate: true })

  const label = computed(() => {
    const current = preview.value
    if (!current) return ''
    if (current === 'loading') return t('计价中…')
    if ('error' in current) return ''
    const { total, items } = current.quote
    const estimated = total > 0 && items?.some((item) => item.tokenPricing)
    return t(estimated ? '约 {0} 积分' : '{0} 积分', formatNumber(total))
  })

  const error = computed(() => {
    const current = preview.value
    return current && current !== 'loading' && 'error' in current ? current.error : ''
  })

  return { label, error }
}

/** 先确认本次文本调用的价格，再提交可结算的任务。取消报价返回 null。 */
export async function runBilledCanvasText(request: CanvasTextRequest) {
  const { projectId, kind, ...input } = request
  const quote = await quoteCanvasText(request)
  let quoteHash: string | undefined
  if (quote.required) {
    if (quote.wallet?.available !== undefined && quote.wallet.available < quote.total) {
      throw new Error(t('可用积分不足'))
    }
    if (!(await confirmQuote(quote))) return null
    quoteHash = quote.hash
  }

  const job = await enqueueJob(projectId, {
    kind,
    input,
    quoteHash,
    idempotencyKey: crypto.randomUUID(),
  })
  if (!job.id) throw new Error(t('服务器未返回任务编号，请到任务中心查看'))
  const terminal = await waitJob(job.id, undefined, () => getJob(job.id), 12_000)
  if (terminal.status !== 'completed') throw new Error(terminal.error || t('任务未完成'))

  const result = await getJob(job.id)
  const text = result.resultText?.trim()
  if (!text) throw new Error(t('模型没有返回内容'))
  return text
}
