// 1:1 对应原 billing-core.js：支付方式筛选、订单可支付判断、支付结果提示。
export interface BillingChannel {
  id: string
  modes: string[]
  sandbox: boolean
}

export interface PaymentOption {
  channel: string
  mode: string
  sandbox: boolean
}

export function paymentModes(
  channels: BillingChannel[],
  { mobile = false, wechat = false }: { mobile?: boolean; wechat?: boolean } = {},
): PaymentOption[] {
  return channels.flatMap((channel) =>
    channel.modes
      .filter((mode) => {
        if (channel.id === 'alipay') {
        // 桌面优先 native = 支付宝预下单二维码，不再整页跳转收银台。
        const preferred = channel.modes.includes('native') ? 'native' : (mobile ? 'wap' : 'page')
        return mode === preferred
      }
        if (wechat && channel.modes.includes('jsapi')) return mode === 'jsapi'
        if (mobile && !wechat && channel.modes.includes('h5')) return mode === 'h5'
        return mode === 'native'
      })
      .map((mode) => ({ channel: channel.id, mode, sandbox: channel.sandbox })),
  )
}

export interface PayableOrder {
  status: string
  expires_at: string
  /** 后端按订单 / 钱包 / 收银台取最早截止时间，客户端不再自己猜。 */
  paymentExpiresAt?: string
  provider_tx?: string | null
  data?: {
    bonniePaymentExpiresAt?: number
    channelCloseConfirmed?: boolean
    checkoutAttempted?: boolean
    checkout?: { type?: string; expiresAt?: string }
  }
}

export function orderPaymentDeadline(order: PayableOrder): number {
  const serverDeadline = Date.parse(order.paymentExpiresAt ?? '')
  if (Number.isFinite(serverDeadline)) return serverDeadline
  const deadlines = [
    Date.parse(order.expires_at),
    Date.parse(order.data?.checkout?.expiresAt ?? ''),
  ]
  const bonnieDeadline = order.data?.bonniePaymentExpiresAt
  if (typeof bonnieDeadline === 'number' && bonnieDeadline > 0) deadlines.push(bonnieDeadline)
  const validDeadlines = deadlines.filter(Number.isFinite)
  return validDeadlines.length ? Math.min(...validDeadlines) : NaN
}

export function paymentClockOffset(serverNow?: string) {
  const sample = Date.parse(serverNow ?? '')
  return Number.isFinite(sample) ? sample - Date.now() : 0
}

export const orderIsPending = (order: PayableOrder) => order.status === 'pending' && !order.provider_tx

export const orderCanPay = (order: PayableOrder, now = Date.now()) =>
  orderIsPending(order) && orderPaymentDeadline(order) > now

export function orderPaymentCountdown(order: PayableOrder, now: number): string | null {
  if (!orderIsPending(order)) return null
  const remaining = Math.ceil((orderPaymentDeadline(order) - now) / 1000)
  if (!Number.isFinite(remaining) || remaining <= 0) return null
  const minutes = String(Math.floor(remaining / 60)).padStart(2, '0')
  const seconds = String(remaining % 60).padStart(2, '0')
  return `${minutes}:${seconds}`
}

/** 已关闭的订单在渠道确认前仍需核对，避免重复下单或漏掉晚到的付款结果。 */
export function orderNeedsPaymentReconciliation(order: PayableOrder): boolean {
  return orderIsPending(order) || (
    order.status === 'closed' && !order.provider_tx && order.data?.channelCloseConfirmed !== true &&
    order.data?.checkout?.type !== 'xpay' && Boolean(order.data?.checkoutAttempted || order.data?.checkout)
  )
}

export function paymentNotice(order: PayableOrder & { data?: { bonnieCreditStatus?: string } }, now = Date.now()): string {
  if (order.status === 'paid' && order.data?.bonnieCreditStatus === 'pending') return '已支付，积分待到账'
  if (order.status === 'paid') return '支付已确认，积分与权益已更新。'
  if (order.status === 'refunded') return '已退款'
  if (order.status === 'partially_refunded') return '部分退款'
  if (order.status === 'closed') {
    return orderNeedsPaymentReconciliation(order) ? '订单已关闭，支付结果待核对。' : '订单已关闭，未确认收款。'
  }
  if (orderIsPending(order) && orderPaymentDeadline(order) <= now) {
    return '支付窗口已结束，仍可查询原订单的付款结果。'
  }
  return '尚未确认付款，请稍后查询。'
}

export const checkoutModeLabels: Record<string, string> = {
  native: '微信扫码支付',
  h5: '微信手机支付',
  jsapi: '微信内支付',
  page: '支付宝电脑支付',
  wap: '支付宝手机支付',
}
