// 购买/支付流程 composable，对应原 billing-ui.js 的支付方式、下单和查单。
// 供账单弹窗、订阅弹窗和推广购买入口共用。
import { h, onBeforeUnmount, onUnmounted, ref, type VNode } from 'vue'
import { billingApi, type BillingOverview } from '@/api/billing'
import { ApiClientError } from '@/api/http'
import { openDialog, closeDialog, dialogState } from '@/composables/dialog'
import { toast } from '@/composables/toast'
import { t, formatMoney } from '@/i18n'
import {
  paymentModes,
  orderCanPay,
  orderNeedsPaymentReconciliation,
  orderIsPending,
  orderPaymentDeadline,
  orderPaymentCountdown,
  paymentNotice,
  checkoutModeLabels,
  type BillingChannel,
  type PaymentOption,
} from '@/utils/billing-core'

export interface OrderRow {
  id: string
  request_key?: string
  status: string
  channel: string
  total_fen: number
  refunded_fen: number
  provider_tx?: string | null
  expires_at: string
  /** 后端按订单 / 钱包 / 收银台取的最早付款截止时间。 */
  paymentExpiresAt?: string
  paymentRemainingSeconds?: number
  serverNow?: string
  created_at: string
  data: {
    product: ProductData
    bonnieCreditStatus?: string
    grantedCredits?: number
    expectedCredits?: number
    checkoutAttempted?: boolean
    channelCloseConfirmed?: boolean
    bonniePaymentExpiresAt?: number
    checkout?: CheckoutResult
    [k: string]: any
  }
}

export interface ProductData {
  id?: string
  kind: string
  name: string
  amountFen: number
  credits?: number
  refundPolicy?: string
  membershipDays?: number
  creditValidityDays?: number
  seats?: number
  teamId?: string
  [k: string]: any
}

export interface CheckoutResult {
  type?: string
  url?: string
  qr?: string
  parameters?: Record<string, any>
  [k: string]: any
}

const sectionNote = (text: string) => h('p', { class: 'section-note' }, t(text))
const money = (fen: number) => formatMoney(fen)

/** purchaseSummary 1:1 对应 billing-storefront.js */
export function purchaseSummary(product: ProductData, terms?: { credits?: number; bonusCredits?: number } | null, bonnie = false): VNode {
  const credits = terms?.credits ?? product.credits ?? 0
  const validity =
    product.creditValidityDays === 0
      ? t('{0} 积分 · 永不过期', credits)
      : t('{0} 积分 · {1} 天内有效', credits, product.creditValidityDays ?? 0)
  return h('div', { class: 'membership-purchase-summary' }, [
    h('span', { class: 'membership-eyebrow' }, 'QIANFILM'),
    h('h3', null, t(product.name)),
    h('strong', { class: 'billing-payment-amount' }, money(product.amountFen)),
    h('p', null, bonnie ? t('{0} 积分 · 千影支付，Bonnie 到账', credits) : validity),
    product.membershipDays ? h('p', null, t('{0} 天会员', product.membershipDays)) : null,
    terms?.bonusCredits ? h('p', null, t('含加赠 {0} 积分', terms.bonusCredits)) : null,
    h('p', null, t(product.membershipDays ? '一次购买，到期手动续费；不会自动扣款。' : '一次购买，不会自动扣款。')),
    h('details', null, [
      h('summary', null, t('购买与退款说明')),
      h('p', null, product.refundPolicy ? t(product.refundPolicy) : ''),
    ]),
  ])
}

function device() {
  return {
    mobile:
      /Android|iPhone|iPad|Mobile/i.test(navigator.userAgent) || window.matchMedia('(max-width:600px)').matches,
    wechat: /MicroMessenger/i.test(navigator.userAgent),
  }
}

export function createPurchaseFlow(overview: { value: BillingOverview | null }, reload: () => Promise<void>,
  paymentNow: () => number, sampleServerTime: (value?: string) => void, onOrderUpdated?: () => void) {
  const intents = new Map<string, string>()
  const purchaseOptions = new Map<string, Record<string, any>>()
  const busyOrders = ref(new Set<string>())
  let watchTimer: ReturnType<typeof setTimeout> | null = null
  let checkingOut = false
  const userId = ref('personal')
  onBeforeUnmount(stopWatching)

  const intentName = (product: string, channel: string, options: Record<string, any>) => {
    const credits = product === 'custom' ? options.credits || 0 : 0
    return `qianfilm-payment-${userId.value}-${product}-${options.seats || 0}-${options.teamId || ''}-${credits}-${channel}`
  }

  function readIntent(name: string): string | undefined {
    try {
      const saved = JSON.parse(sessionStorage.getItem(name) || 'null')
      if (typeof saved?.key === 'string' && saved.key) return saved.key
    } catch {
      // Storage can be unavailable, so retain the key in memory as well.
    }
    return intents.get(name)
  }

  function intentKey(name: string) {
    const existing = readIntent(name)
    if (existing) return existing
    const key = crypto.randomUUID()
    intents.set(name, key)
    try {
      sessionStorage.setItem(name, JSON.stringify({ key }))
    } catch {
      /* ignore */
    }
    return key
  }

  function forgetIntent(name: string, key: string | undefined) {
    if (!key || readIntent(name) !== key) return
    intents.delete(name)
    try {
      sessionStorage.removeItem(name)
    } catch {
      /* ignore */
    }
  }

  function remember(order: OrderRow): OrderRow {
    sampleServerTime(order.serverNow)
    const orders = overview.value?.orders as OrderRow[] | undefined
    if (orders) {
      const index = orders.findIndex((o) => o.id === order.id)
      if (index < 0) orders.unshift(order)
      else orders[index] = order
    }
    if (order.status !== 'pending' && !orderNeedsPaymentReconciliation(order)) {
      const name = intentName(order.data.productId, order.channel, order.data.product)
      forgetIntent(name, order.request_key)
    }
    onOrderUpdated?.()
    return order
  }

  function stopWatching() {
    if (watchTimer) clearTimeout(watchTimer)
    watchTimer = null
  }

  async function queryOrder(id: string): Promise<OrderRow> {
    const { data } = await billingApi.queryOrder(id)
    return remember(data as OrderRow)
  }

  async function closeOrder(id: string): Promise<OrderRow> {
    const { data } = await billingApi.closeOrder(id)
    return remember(data as OrderRow)
  }

  async function showResult(order: OrderRow, dialogKey: number) {
    if (dialogState.key === dialogKey) closeDialog()
    toast(t(paymentNotice(order, paymentNow())))
    await reload().catch(() => {})
  }

  /** paymentChoice 1:1：选择支付方式弹窗。 */
  function paymentChoice(order: OrderRow | null, product?: { id: string; data: ProductData; purchase?: any }) {
    const ov = overview.value
    if (!ov) return
    if (!ov.enabled || ov.isGuest) throw new Error(t('正式收款尚未开放'))
    if (order && !orderCanPay(order, paymentNow())) return showPaymentStatus(order)
    const channels = (ov.channels as BillingChannel[]).filter((c) => !order || c.id === order.channel)
    const options = paymentModes(channels, device())
    const orderData = order?.data
    const purchaseProduct = product?.data ?? orderData?.product
    if (!purchaseProduct) return
    const creditsGoToBonnie = Boolean(orderData?.bonnieCreditStatus) || (
      Boolean(ov.bonnieRecharge) && !orderData?.checkoutAttempted &&
      (purchaseProduct.kind === 'credits' || (purchaseProduct.kind === 'membership' && (purchaseProduct.credits ?? 0) > 0))
    )
    const summary = purchaseSummary(
      purchaseProduct,
      product?.purchase ?? { credits: orderData?.grantedCredits ?? orderData?.expectedCredits ?? purchaseProduct.credits },
      creditsGoToBonnie,
    )
    const isMobile = device().mobile
    openDialog(
      t('选择支付方式'),
      h('div', { class: 'billing-payment' }, [
        summary,
        h(
          'div',
          { class: 'billing-payment-options' },
          options.map((c: PaymentOption) =>
            h(
              'button',
              {
                class: 'btn',
                type: 'button',
                'data-billing-action': 'checkout',
                'data-id': order?.id || '',
                'data-product': product?.id || '',
                'data-channel': c.channel,
                'data-mode': c.mode,
                onClick: async (e: Event) => {
                  const button = e.currentTarget as HTMLButtonElement
                  if (checkingOut) return
                  checkingOut = true
                  button.disabled = true
                  try {
                    await doCheckout(button)
                  } catch (error) {
                    toast(error instanceof Error ? error.message : t('订单创建失败'), true)
                  } finally {
                    checkingOut = false
                    button.disabled = false
                  }
                },
              },
              [t(c.channel === 'alipay' && c.mode === 'native' ? '支付宝扫码支付' : (checkoutModeLabels[c.mode] || c.mode)), c.sandbox ? ` · ${t('沙箱')}` : ''],
            ),
          ),
        ),
        isMobile && options.some((c) => c.mode === 'native')
          ? sectionNote('扫码支付请使用对应 App 扫一扫；二维码会显示在当前弹窗内。')
          : null,
        sectionNote('付款完成后点击查询支付结果，以支付渠道确认的结果为准。'),
      ]),
    )
  }

  async function doCheckout(el: HTMLButtonElement) {
    const ov = overview.value
    if (!ov) return
    const mode = el.dataset.mode!
    if (mode === 'jsapi' && !ov.wechatBound) {
      const { data } = await billingApi.wechatAuthorize()
      location.assign((data as any).url)
      return
    }
    if (!ov.enabled || ov.isGuest) throw new Error(t('正式收款尚未开放'))
    const dialogKey = dialogState.key
    const id = el.dataset.id
    const productId = el.dataset.product!
    const channel = el.dataset.channel!
    const options = purchaseOptions.get(productId) || {}
    const name = intentName(productId, channel, options)
    let key: string | undefined
    const create = async () => {
      key = intentKey(name)
      const { data } = await billingApi.createOrder({
        productId, channel, key, ...options,
      })
      return remember(data as OrderRow)
    }
    const checkoutOrder = async (order: OrderRow) => {
      if (!orderCanPay(order, paymentNow())) return { order }
      try {
        const { data } = await billingApi.checkout(order.id, mode)
        const updated = remember(data as OrderRow)
        return { order: updated, checkout: updated.status === 'pending' ? updated.data.checkout : undefined }
      } catch (error) {
        if (!(error instanceof ApiClientError) || error.code !== 'ORDER_NOT_PAYABLE') throw error
        return { order: await queryOrder(order.id) }
      }
    }
    const isCurrent = () => dialogState.open && dialogState.key === dialogKey
    const original = id ? (ov.orders as OrderRow[]).find((order) => order.id === id) : await create()
    if (!original || !isCurrent()) return
    let payment = await checkoutOrder(original)
    if (!id && !payment.checkout && ['closed', 'pending'].includes(payment.order.status) && isCurrent()) {
      // Reconcile before replacing the idempotent order. Closing a local order
      // alone cannot prove that its old cashier stopped accepting payment.
      const previous = orderNeedsPaymentReconciliation(payment.order) ? await closeOrder(payment.order.id) : payment.order
      if (previous.status === 'closed' && !orderNeedsPaymentReconciliation(previous) && isCurrent()) {
        forgetIntent(name, key)
        const replacement = await create()
        if (!isCurrent()) return
        payment = await checkoutOrder(replacement)
      } else payment = { order: previous }
    }
    if (!isCurrent()) return
    const { order, checkout } = payment
    if (!checkout) {
      if (orderNeedsPaymentReconciliation(order)) showPaymentStatus(order)
      else await showResult(order, dialogKey)
      return
    }
    if (checkout.type === 'redirect' && checkout.url) {
      // When the user comes back with the browser back button, the restored
      // page can still query the original payment, regardless of the callback.
      showPaymentStatus(order)
      location.assign(checkout.url)
      return
    }
    if (checkout.type === 'jsapi') {
      const bridge = (window as any).WeixinJSBridge
      if (!bridge) throw new Error(t('请在微信内打开此页面。'))
      const returned = await new Promise<{ err_msg?: string; errMsg?: string }>((resolve) => {
        bridge.invoke('getBrandWCPayRequest', checkout.parameters, resolve)
      })
      if (!isCurrent()) return
      const cancelled = (returned?.err_msg || returned?.errMsg || '').endsWith(':cancel')
      if (cancelled) {
        // Even on cancel, let the server check whether payment finished before
        // closing the old order.
        try {
          const fresh = await closeOrder(order.id)
          if (fresh.status !== 'closed') await showResult(fresh, dialogKey)
          else if (isCurrent()) {
            closeDialog()
            toast(t('已取消支付，可重新购买。'))
            await reload().catch(() => {})
          }
        } catch (error) {
          if (isCurrent()) showPaymentStatus(order)
          toast(error instanceof Error ? error.message : t('暂时无法查询，请点击查询支付结果重试。'), true)
        }
      } else showPaymentStatus(order)
      return
    }
    showPaymentStatus(order, checkout.qr)
  }

  function showPaymentStatus(order: OrderRow, qr?: string) {
    stopWatching()
    const status = ref(t('等待支付确认…'))
    const busy = ref(false)
    const currentOrder = ref(order)
    const expiresAt = orderPaymentDeadline(order)
    let dialogKey = 0
    let failures = 0
    const isCurrent = () => dialogState.open && dialogState.key === dialogKey

    async function refresh(close = false) {
      if (!isCurrent() || busy.value) return
      busy.value = true
      try {
        const fresh = await (close ? closeOrder(order.id) : queryOrder(order.id))
        if (!isCurrent()) return
        currentOrder.value = fresh
        failures = 0
        if (!orderNeedsPaymentReconciliation(fresh)) {
          stopWatching()
          await showResult(fresh, dialogKey)
          return
        }
        status.value = t(paymentNotice(fresh, paymentNow()))
      } catch (error) {
        failures += 1
        status.value = error instanceof Error ? error.message : t('暂时无法查询，请点击查询支付结果重试。')
      } finally {
        busy.value = false
      }
    }

    openDialog(
      t(qr ? (order.channel === 'alipay' ? '支付宝扫码支付' : '微信扫码支付') : '查询支付结果'),
      h({
        setup: () => {
          const now = ref(paymentNow())
          const countdownTimer = window.setInterval(() => { now.value = paymentNow() }, 1000)
          onUnmounted(() => window.clearInterval(countdownTimer))
          return () => {
            const active = currentOrder.value
            const remaining = orderPaymentCountdown(active, now.value)
            return h('div', { class: 'billing-payment billing-qr' }, [
              h('p', null, active.data.product.name),
              h('p', { class: 'billing-payment-amount' }, money(active.total_fen)),
              qr ? h('img', { src: qr, width: 256, height: 256, alt: t(order.channel === 'alipay' ? '支付宝支付二维码' : '微信支付二维码') }) : null,
              qr ? h('p', null, t('请在订单有效期内完成付款')) : null,
              remaining ? h('p', { class: 'payment-countdown', role: 'timer' }, t('剩余付款时间 {0}', remaining)) : null,
              !remaining && orderIsPending(active)
                ? h('p', { class: 'payment-countdown', role: 'timer' }, t('支付时间已结束，仍可查询原订单的付款结果。'))
                : null,
              h('p', { role: 'status', 'data-order-watch': order.id }, status.value),
              h('div', { class: 'actions' }, [
                h('button', { class: 'btn small', type: 'button', disabled: busy.value, onClick: () => refresh() }, t('查询支付结果')),
                active.status === 'pending'
                  ? h('button', { class: 'btn small', type: 'button', disabled: busy.value, onClick: () => refresh(true) }, t('关闭订单'))
                  : null,
              ]),
            ])
          }
        },
      }),
    )
    dialogKey = dialogState.key
    const stopAt = Math.max(paymentNow() + 30_000, Number.isFinite(expiresAt) ? expiresAt : 0)
    const poll = async () => {
      await refresh()
      if (isCurrent() && failures < 3 && paymentNow() < stopAt) {
        watchTimer = setTimeout(poll, 4000 + failures * 3000)
      }
    }
    watchTimer = setTimeout(poll, qr ? 4000 : 0)
  }

  async function resumePayment(id: string, isCurrent = () => true) {
    const dialogKey = dialogState.key
    const { data } = await billingApi.getOrder(id)
    if (!isCurrent() || dialogState.key !== dialogKey) return
    const order = remember(data as OrderRow)
    if (orderNeedsPaymentReconciliation(order)) showPaymentStatus(order)
    else await showResult(order, dialogKey)
  }

  async function buyCustomCredits(credits: number) {
    const ov = overview.value
    if (!ov) return
    const policy = (ov as any).commercePolicy || {}
    const unitFen = Number(policy.creditUnitFen) || 0
    const validityDays = Number(policy.customCreditValidityDays) || 365
    purchaseOptions.set('custom', { credits })
    return paymentChoice(null, {
      id: 'custom',
      data: {
        id: 'custom',
        kind: 'credits',
        name: `${credits} 积分（按量购买）`,
        amountFen: credits * unitFen,
        credits,
        creditValidityDays: validityDays,
        refundPolicy: '积分一经使用不予退款；未使用积分在有效期内支持退款。',
      },
      purchase: { credits },
    })
  }

  /** buy 1:1：团队商品先选席位，积分商品记录团队上下文，其余直接弹支付方式。 */
  async function buy(productId: string) {
    const ov = overview.value
    if (!ov) return
    const p = (ov.products as unknown as Array<{ id: string; data: ProductData; purchase?: any }>).find(
      (x) => x.id === productId,
    )
    if (!p) return
    if (p.data.kind === 'team') {
      const { data: teamsRaw } = await billingApi.teams()
      const teams = ((teamsRaw as any).teams || []) as Array<{ id: string; name: string; role: string }>
      openDialog(
        t('选择团队席位'),
        h('form', { class: 'form-stack', onSubmit: (e: Event) => onTeamBuy(e, productId) }, [
          h('p', null, `${p.data.name} · ${money(p.data.amountFen)} / ${t('席位')}`),
          h('label', null, [
            t('席位数（2–20）'),
            h('input', { name: 'seats', type: 'number', min: 2, max: 20, step: 1, value: 2, required: true }),
          ]),
          h('label', null, [
            t('团队空间'),
            h('select', { name: 'teamId' }, [
              h('option', { value: '' }, t('建立新团队')),
              ...teams
                .filter((x) => ['owner', 'manager'].includes(x.role))
                .map((x) => h('option', { value: x.id }, x.name)),
            ]),
          ]),
          h('label', null, [
            t('新团队名称'),
            h('input', { name: 'teamName', maxlength: 80, value: t('我的创作团队') }),
          ]),
          h('button', { class: 'btn primary', type: 'submit' }, t('下一步')),
        ]),
      )
      return
    }
    purchaseOptions.delete(productId)
    return paymentChoice(null, p)
  }

  async function onTeamBuy(e: Event, productId: string) {
    e.preventDefault()
    const ov = overview.value
    if (!ov) return
    const form = e.target as HTMLFormElement
    const values = Object.fromEntries(new FormData(form) as unknown as Array<[string, string]>)
    const p = (ov.products as unknown as Array<{ id: string; data: ProductData }>).find((x) => x.id === productId)!
    const seats = Number(values.seats)
    purchaseOptions.set(productId, { seats, teamId: values.teamId, teamName: values.teamName })
    paymentChoice(null, {
      id: productId,
      data: { ...p.data, seats, amountFen: p.data.amountFen * seats, credits: (p.data.credits || 0) * seats },
      purchase: { credits: (p.data.credits || 0) * seats },
    })
  }

  /** 订单行内操作：继续支付 / 查询支付结果 / 关闭订单 / 申请退款。 */
  async function orderAction(action: string, id: string) {
    if (action === 'pay') {
      const order = (overview.value!.orders as OrderRow[]).find((o) => o.id === id) || null
      if (order) return paymentChoice(order)
    }
    if (action === 'query' || action === 'close') {
      if (busyOrders.value.has(id)) return
      busyOrders.value = new Set([...busyOrders.value, id])
      try {
        const result = await (action === 'query' ? queryOrder(id) : closeOrder(id))
        toast(t(paymentNotice(result, paymentNow())))
        await reload().catch(() => {})
      } catch (error) {
        toast(error instanceof Error ? error.message : t('暂时无法查询，请点击查询支付结果重试。'), true)
      } finally {
        const next = new Set(busyOrders.value)
        next.delete(id)
        busyOrders.value = next
      }
      return
    }
    if (action === 'refund') {
      const order = (overview.value!.orders as OrderRow[]).find((o) => o.id === id)
      if (!order) return
      const refundIntents = new Map<string, string>()
      openDialog(
        t('申请退款'),
        h('form', { class: 'form-stack', onSubmit: (e: Event) => onRefund(e, id, refundIntents) }, [
          h('p', null, order.data.product.refundPolicy ? t(order.data.product.refundPolicy) : ''),
          h('label', null, [
            t('退款金额（元）'),
            h('input', {
              name: 'amount',
              type: 'number',
              min: 0.01,
              step: 0.01,
              max: (order.total_fen - order.refunded_fen) / 100,
              value: (order.total_fen - order.refunded_fen) / 100,
              required: true,
            }),
          ]),
          h('label', null, [
            t('退款原因'),
            h('textarea', { name: 'reason', maxlength: 1000, required: true }),
          ]),
          h('button', { class: 'btn primary', type: 'submit' }, t('提交')),
        ]),
      )
    }
  }

  async function onRefund(e: Event, id: string, refundIntents: Map<string, string>) {
    e.preventDefault()
    const form = e.currentTarget as HTMLFormElement
    const submit = form.querySelector<HTMLButtonElement>('button[type="submit"]')
    if (!submit || submit.disabled) return
    const values = new FormData(form)
    const amountFen = Math.round(Number(values.get('amount')) * 100)
    const reason = String(values.get('reason') ?? '').trim()
    const intent = JSON.stringify([amountFen, reason])
    const key = refundIntents.get(intent) ?? crypto.randomUUID()
    refundIntents.set(intent, key)
    const dialogKey = dialogState.key
    submit.disabled = true
    try {
      await billingApi.requestRefund(id, { key, amountFen, reason })
    } catch (err) {
      toast((err as Error).message, true)
      return
    } finally {
      submit.disabled = false
    }
    if (dialogState.key === dialogKey) closeDialog()
    await reload().catch(() => {})
    toast(t('已保存'))
  }

  function setUserId(id: string) {
    userId.value = id
  }

  return { buy, buyCustomCredits, orderAction, resumePayment, setUserId, busyOrders }
}
