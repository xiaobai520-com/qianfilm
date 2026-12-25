<script setup lang="ts">
import { computed, h, onBeforeUnmount, ref, watch } from 'vue'
import { X } from 'lucide-vue-next'
import { useRoute, useRouter } from 'vue-router'
import { billingApi, type BillingOverview, type BonnieWalletOverview } from '@/api/billing'
import { useAuthStore } from '@/stores/auth'
import { workspaceChanged } from '@/stores/workspace'
import { toast } from '@/composables/toast'
import { openDialog, closeDialog, dialogState } from '@/composables/dialog'
import { billingSection, openBilling, closeBilling } from '@/composables/billingSheet'
import { pricingOrderRevision } from '@/composables/pricingDialog'
import { createPurchaseFlow, type OrderRow } from '@/composables/purchase'
import ToastHost from '@/components/ToastHost.vue'
import { orderCanPay, orderIsPending, orderNeedsPaymentReconciliation, orderPaymentDeadline, orderPaymentCountdown, paymentClockOffset } from '@/utils/billing-core'
import { t, formatMoney, formatNumber, formatDate } from '@/i18n'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const isOpen = computed(() => billingSection.value !== null)
const scrollArea = ref<HTMLElement>()
const returnOrderId = ref('')
let resumingOrder = ''
let previousFocus: HTMLElement | null = null
const paymentNow = ref(Date.now())
/** 服务端时间 - 设备时间；每次收到新时间样本时校准。 */
let serverOffset = 0

const sections = [
  { id: 'ledger', label: '积分明细' },
  { id: 'orders', label: '我的订单' },
  { id: 'refunds', label: '退款记录' },
] as const
const title = computed(() => t(sections.find((s) => s.id === billingSection.value)?.label || '积分明细'))
const ledgerFilters = [
  { id: 'all', label: '全部' },
  { id: 'spent', label: '已消耗' },
  { id: 'purchase', label: '购买' },
  { id: 'earned', label: '获得' },
] as const
const ledgerFilter = ref<(typeof ledgerFilters)[number]['id']>('all')

function sampleServerTime(value?: string) {
  if (!Number.isFinite(Date.parse(value ?? ''))) return
  serverOffset = paymentClockOffset(value)
  paymentNow.value = Date.now() + serverOffset
}

const kindLabels: Record<string, string> = {
  pending: '待支付',
  paid: '已支付',
  closed: '订单已关闭',
  partially_refunded: '部分退款',
  refunded: '已退款',
  requested: '待审核',
  approved: '已批准',
  processing: '处理中',
  review: '待核对',
  completed: '已完成',
  failed: '失败',
  rejected: '已拒绝',
  settle: '已结算',
  reserved: '已扣费',
  dispatched: '生成中',
  released: '已退回',
  purchase: '充值',
  grant: '奖励积分',
  consume: '消费',
  hold: '扣费',
  release: '退回',
  expire: '到期',
  refund_hold: '退款锁定',
  refund_release: '退款解锁',
  refund: '退款',
  'wallet.freeze': '冻结积分',
  'wallet.settle': '已结算',
  'wallet.release': '释放积分',
  'wallet.consume': '消费',
  'wallet.refund': '任务退分',
  topup: '充值到账',
  recharge_refund_settle: '充值退款扣回',
  recharge_refund_force: '充值退款扣回',
}
const statusLabel = (value: string) => t(kindLabels[value] || value)

function orderStatusLabel(order: OrderRow) {
  if (order.status === 'paid' && order.data?.bonnieCreditStatus === 'pending') return t('已支付，积分待到账')
  if (orderIsPending(order) && orderPaymentDeadline(order) <= paymentNow.value) return t('支付已超时')
  return statusLabel(order.status)
}

function orderCountdownLabel(order: OrderRow) {
  const countdown = orderPaymentCountdown(order, paymentNow.value)
  return countdown ? t('剩余付款时间 {0}', countdown) : ''
}

const data = ref<BillingOverview | null>(null)
const loading = ref(false)
const loadError = ref('')
const bonnieWallet = ref<BonnieWalletOverview | null>(null)
const bonnieWalletError = ref('')
const loadingBonnieWallet = ref(false)
let loadVersion = 0
const loadingOrders = ref(false)

async function loadMoreOrders() {
  const current = data.value
  if (!current?.nextOrderCursor || loading.value || loadingOrders.value) return
  const accountId = auth.user?.id
  const version = loadVersion
  loadingOrders.value = true
  try {
    const { data: page } = await billingApi.orders(current.nextOrderCursor)
    if (version !== loadVersion || data.value !== current || auth.user?.id !== accountId) return
    sampleServerTime(page.serverNow)
    const seen = new Set(current.orders.map((order) => order.id))
    current.orders.push(...page.orders.filter((order) => !seen.has(order.id)))
    current.nextOrderCursor = page.nextOrderCursor
  } catch (error) {
    if (version === loadVersion) toast(error instanceof Error ? error.message : t('加载订单失败'), true)
  } finally {
    if (version === loadVersion) loadingOrders.value = false
  }
}

async function load() {
  const accountId = auth.user?.id
  if (!isOpen.value || !accountId) return
  const version = ++loadVersion
  loading.value = true
  loadError.value = ''
  loadingOrders.value = false
  loadingBonnieWallet.value = false
  try {
    const { data: d } = await billingApi.overview()
    if (!isOpen.value || auth.user?.id !== accountId || version !== loadVersion) return
    data.value = d
    sampleServerTime(d.serverNow)
    if (d.bonnieWalletAvailable) void loadBonnieWallet()
    else {
      bonnieWallet.value = null
      bonnieWalletError.value = ''
    }
  } catch (error) {
    if (version === loadVersion) loadError.value = error instanceof Error ? error.message : t('账单加载失败')
  } finally {
    if (version === loadVersion) loading.value = false
  }
}

async function loadBonnieWallet(cursor?: string) {
  const accountId = auth.user?.id
  if (!isOpen.value || !accountId || loadingBonnieWallet.value) return
  const version = loadVersion
  loadingBonnieWallet.value = true
  bonnieWalletError.value = ''
  try {
    const { data: next } = await billingApi.bonnieWallet(cursor)
    if (version !== loadVersion || auth.user?.id !== accountId) return
    if (cursor) next.ledger = [...(bonnieWallet.value?.ledger ?? []), ...(next.ledger ?? [])]
    bonnieWallet.value = next
  } catch (error) {
    if (version === loadVersion) bonnieWalletError.value = error instanceof Error ? error.message : t('Bonnie 共享积分暂时不可用')
  } finally {
    if (version === loadVersion) loadingBonnieWallet.value = false
  }
}

const purchase = createPurchaseFlow(data, load, () => Date.now() + serverOffset, sampleServerTime)
const busyOrders = purchase.busyOrders

// An expired cashier may still have received a payment before its deadline.
// Check recently opened cashiers even when the local payment window has ended.
let reconciling = false
async function reconcilePendingOrders() {
  const accountId = auth.user?.id
  if (reconciling || !data.value || !accountId) return
  const now = Date.now() + serverOffset
  const pending = (data.value.orders || [])
    .filter((o: any) => {
      if (!orderNeedsPaymentReconciliation(o) || !(o.data?.checkoutAttempted || o.data?.checkout)) return false
      const created = Date.parse(o.created_at)
      return Number.isFinite(created) && now - created <= 2 * 3600 * 1000
    })
    .slice(0, 3)
  if (!pending.length) return
  reconciling = true
  let settled = 0
  try {
    for (const o of pending) {
      if (!isOpen.value || auth.user?.id !== accountId) return
      try {
        const { data: fresh } = await billingApi.queryOrder(o.id)
        if (fresh && !orderNeedsPaymentReconciliation(fresh)) settled += 1
      } catch {
        // 单笔查单失败（渠道未配置/网络）不影响其它订单，也不打扰用户
      }
    }
    if (settled && isOpen.value && auth.user?.id === accountId) {
      await load()
      toast(t('已同步支付结果'))
    }
  } finally {
    reconciling = false
  }
}

async function refresh() {
  await load()
  const id = returnOrderId.value
  const accountId = auth.user?.id
  if (!id || !accountId || !isOpen.value || resumingOrder === id) return
  const isCurrent = () => isOpen.value && auth.user?.id === accountId && returnOrderId.value === id
  resumingOrder = id
  openBilling('orders')
  purchase.setUserId(accountId)
  try {
    await purchase.resumePayment(id, isCurrent)
    if (isCurrent()) returnOrderId.value = ''
  } catch (error) {
    if (isCurrent()) toast(error instanceof Error ? error.message : t('暂时无法查询，请点击查询支付结果重试。'), true)
  } finally {
    if (resumingOrder === id) resumingOrder = ''
  }
}

watch([() => route.query.billing, () => route.query.paymentOrder], ([flag, id]) => {
  if (flag !== '1' || !auth.user) return
  const alreadyOpen = isOpen.value
  returnOrderId.value = typeof id === 'string' && /^[a-f0-9]{32}$/.test(id) ? id : ''
  openBilling(returnOrderId.value ? 'orders' : 'ledger')
  void router.replace({ query: { ...route.query, billing: undefined, paymentOrder: undefined } })
  if (alreadyOpen) void refresh()
}, { immediate: true })

watch(isOpen, (open, _, onCleanup) => {
  if (!open) {
    loadVersion++
    return
  }
  ledgerFilter.value = 'all'
  paymentNow.value = Date.now() + serverOffset
  const clock = window.setInterval(() => { paymentNow.value = Date.now() + serverOffset }, 1000)
  const returning = Boolean(returnOrderId.value)
  let current = true
  onCleanup(() => {
    current = false
    window.clearInterval(clock)
  })
  void refresh().then(() => {
    if (current && !returning && !loadError.value) void reconcilePendingOrders()
  })
}, { immediate: true })

watch(workspaceChanged, () => { if (isOpen.value) void load() })
watch(() => auth.user?.id, (_, previous) => {
  if (!previous) return
  loadVersion++
  data.value = null
  bonnieWallet.value = null
  returnOrderId.value = ''
  if (isOpen.value && dialogState.open) closeDialog()
  closeBilling()
})

// 在结账关闭后同步订单，避免扫码查单期间反复重载账单。
let seenPricingOrderRevision = pricingOrderRevision.value
watch([pricingOrderRevision, () => dialogState.open], ([revision, dialogOpen]) => {
  if (dialogOpen || revision === seenPricingOrderRevision) return
  seenPricingOrderRevision = revision
  if (isOpen.value) void load()
})

const money = (fen: number) => formatMoney(fen)
const reviewHolds = computed(() =>
  (data.value?.holds || []).filter((hold: any) => (hold.data?.items || []).some((i: any) => i.state === 'review')),
)

const wallet = computed(() => data.value?.wallet)
const sharedWallet = computed(() => data.value?.walletSource === 'bonnie')
const balance = computed(() => sharedWallet.value ? bonnieWallet.value?.wallet ?? wallet.value : wallet.value)
const membership = computed(() => data.value?.membership)
const currentPlanName = computed(() =>
  membership.value?.active ? membership.value.name || t('会员套餐') : t('免费基础账户'),
)
const points = (value?: number) => value == null ? '—' : formatNumber(value)
const walletPoints = (value?: number) => data.value?.administratorUnlimited ? t('不限') : points(value)

const purchases = new Set(['purchase', 'topup', 'recharge'])
const nonUsageDebits = new Set(['expire', 'hold', 'refund', 'refund_hold', 'wallet.freeze', 'recharge_refund_settle', 'recharge_refund_force'])
const ledgerRows = computed(() => {
  const rows = sharedWallet.value ? [] : (data.value?.ledger ?? []).map((row) => ({
    id: `local-${row.id}`, kind: row.kind, delta: row.credit_delta, date: Date.parse(row.created_at), note: row.note,
  }))
  for (const row of bonnieWallet.value?.ledger ?? []) {
    rows.push({ id: `bonnie-${row.id}`, kind: row.kind, delta: row.deltaPoints, date: row.createdAt, note: row.note })
  }
  return rows.sort((a, b) => b.date - a.date)
})
const filteredLedger = computed(() => ledgerRows.value.filter((row) => {
  switch (ledgerFilter.value) {
    case 'purchase': return purchases.has(row.kind)
    case 'spent': return row.delta < 0 && !nonUsageDebits.has(row.kind)
    case 'earned': return row.delta > 0 && !purchases.has(row.kind)
    default: return true
  }
}))

function ledgerDate(timestamp: number) {
  const date = new Date(timestamp)
  return Number.isFinite(date.getTime()) ? formatDate(date.toISOString()) : '—'
}

watch(billingSection, () => { if (scrollArea.value) scrollArea.value.scrollTop = 0 })

function showSheet(el: Element) {
  const dialog = el as HTMLDialogElement
  previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  dialog.showModal()
}

function restoreFocus() {
  if (!dialogState.open) previousFocus?.focus({ preventScroll: true })
  previousFocus = null
}

onBeforeUnmount(restoreFocus)

async function submitInvoice(e: Event) {
  e.preventDefault()
  const form = e.currentTarget as HTMLFormElement
  const submit = form.querySelector<HTMLButtonElement>('button[type="submit"]')
  if (!submit || submit.disabled) return
  const values = Object.fromEntries(new FormData(form) as unknown as Array<[string, string]>)
  const orderId = form.dataset.orderId || ''
  const key = dialogState.key
  submit.disabled = true
  try {
    await billingApi.teamsInvoice({ ...values, orderId })
    if (dialogState.key === key) closeDialog()
    toast(t('发票申请已提交'))
    await load()
  } catch (error) {
    toast(error instanceof Error ? error.message : t('操作失败'), true)
  } finally {
    submit.disabled = false
  }
}

/** 申请发票，对应原版订单行的 data-team="invoice" → invoiceForm(orderId) */
function openInvoice(o: OrderRow) {
  const fields: Array<[string, string, string]> = [
    ['title', '发票抬头', '组织或个人名称'],
    ['taxId', '税号', '统一社会信用代码'],
    ['email', '接收邮箱', 'name@example.com'],
  ]
  openDialog(
    t('申请发票'),
    h('form', { class: 'form-stack', 'data-order-id': o.id, onSubmit: submitInvoice }, [
      ...fields.map(([name, label, placeholder]) =>
        h('label', null, [
          t(label),
          h('input', { name, placeholder, required: name !== 'taxId', maxlength: 128 }),
        ]),
      ),
      h('p', { class: 'section-note' }, t('发票将按订单实付金额开具，审核通过后发送到邮箱。')),
      h('button', { class: 'btn primary', type: 'submit' }, t('提交')),
    ]),
  )
}

async function actOnOrder(action: 'refund' | 'pay' | 'query' | 'close', o: OrderRow) {
  purchase.setUserId(auth.user?.id || 'personal')
  await purchase.orderAction(action, o.id).catch((error: unknown) => {
    toast(error instanceof Error ? error.message : t('操作失败'), true)
  })
}

const enabledNotice = computed(() =>
  !data.value?.enabled
    ? t(data.value?.billingEnabled ? '收费功能已启用，套餐与计价配置完成后开放购买。' : '收款尚未开放，正式商品与价格确认后开放购买。')
    : '',
)
</script>

<template>
  <Teleport to="body">
    <Transition name="billing-sheet" @enter="showSheet" @after-leave="restoreFocus">
      <dialog v-if="isOpen" class="billing-sheet" aria-labelledby="billing-sheet-title" @cancel.prevent="closeBilling">
        <header class="billing-sheet-header">
          <div class="billing-sheet-title">
            <h2 id="billing-sheet-title">{{ title }}</h2>
            <button type="button" class="billing-sheet-close" :aria-label="t('关闭')" autofocus @click="closeBilling">
              <X :size="19" aria-hidden="true" />
            </button>
          </div>
          <dl v-if="data" class="billing-sheet-balance">
            <div><dt>{{ t('可用积分') }}</dt><dd>{{ walletPoints(balance?.available) }}</dd></div>
            <div><dt>{{ t('冻结积分') }}</dt><dd>{{ points(balance?.held) }}</dd></div>
            <div><dt>{{ t('积分合计') }}</dt><dd>{{ walletPoints(balance?.total) }}</dd></div>
            <div><dt>{{ t('当前套餐') }}</dt><dd>{{ currentPlanName }}</dd></div>
          </dl>
          <div class="billing-sheet-sections" role="group" :aria-label="t('积分与订单')">
            <button
              v-for="section in sections"
              :key="section.id"
              type="button"
              :aria-pressed="billingSection === section.id"
              @click="openBilling(section.id)"
            >{{ t(section.label) }}</button>
          </div>
        </header>

        <div ref="scrollArea" class="billing-sheet-scroll" tabindex="0" :aria-busy="loading">
          <p v-if="loadError" class="billing-sheet-message">
            <span role="alert">{{ loadError }}</span>
            <button class="btn small" type="button" @click="refresh">{{ t('重试') }}</button>
          </p>
          <p v-else-if="!data" class="billing-sheet-message" role="status">{{ t('正在加载…') }}</p>
          <template v-if="data">
            <template v-if="billingSection === 'ledger'">
              <div class="billing-sheet-filters" role="group" :aria-label="t('积分明细')">
                <button
                  v-for="filter in ledgerFilters"
                  :key="filter.id"
                  type="button"
                  :aria-pressed="ledgerFilter === filter.id"
                  @click="ledgerFilter = filter.id"
                >{{ t(filter.label) }}</button>
              </div>
              <p v-if="data.walletError && !balance" class="billing-sheet-message" role="alert">{{ t(data.walletError) }}</p>
              <p v-if="bonnieWalletError" class="billing-sheet-message">
                <span role="alert">{{ bonnieWalletError }}</span>
                <button v-if="!bonnieWallet?.nextCursor" class="btn small" type="button" @click="loadBonnieWallet()">{{ t('重试') }}</button>
              </p>
              <div class="billing-sheet-table" v-if="filteredLedger.length">
                <table :aria-label="t('积分明细')">
                  <thead><tr><th>{{ t('时间') }}</th><th>{{ t('任务详情') }}</th><th>{{ t('积分变动') }}</th></tr></thead>
                  <tbody>
                    <tr v-for="row in filteredLedger" :key="row.id">
                      <td class="billing-sheet-time">{{ ledgerDate(row.date) }}</td>
                      <td>
                        {{ statusLabel(row.kind) }}
                        <small v-if="row.note && row.note !== statusLabel(row.kind)">{{ row.note }}</small>
                        <small v-if="!sharedWallet && row.id.startsWith('bonnie-')">{{ t('Bonnie 共享积分') }}</small>
                      </td>
                      <td class="billing-sheet-delta" :class="{ 'is-credit': row.delta > 0 }">{{ row.delta > 0 ? '+' : '' }}{{ points(row.delta) }}</td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <p v-else-if="!bonnieWalletError" class="billing-sheet-message" role="status">
                {{ t(loadingBonnieWallet ? '加载中…' : ledgerFilter === 'all' ? '暂无积分流水' : '暂无符合条件的积分明细') }}
              </p>
              <button v-if="bonnieWallet?.nextCursor" class="btn small billing-sheet-more" type="button" :disabled="loadingBonnieWallet" @click="loadBonnieWallet(bonnieWallet.nextCursor)">{{ t(loadingBonnieWallet ? '加载中…' : '加载更多') }}</button>
              <details class="billing-sheet-details">
                <summary>{{ t('会员与积分有效期') }}</summary>
                <div v-for="(term, i) in wallet?.memberships" :key="i">
                  {{ term.name }} <small>{{ formatDate(term.starts_at) }} → {{ formatDate(term.ends_at) }}</small>
                </div>
                <p v-if="!wallet?.memberships?.length">
                  {{ membership?.active && membership.endsAt ? t('有效期至 {0}', formatDate(membership.endsAt)) : t('暂无会员权益') }}
                </p>
                <p v-for="lot in wallet?.expiring" :key="lot.expires_at">{{ points(lot.credits) }} {{ t('积分') }} · {{ formatDate(lot.expires_at) }}</p>
                <p v-if="!wallet?.expiring?.length && !sharedWallet">{{ t('暂无即将到期积分') }}</p>
                <p v-if="sharedWallet">{{ t('生成统一使用 Bonnie 积分。未完成的费用退回共享钱包。') }}</p>
                <p v-if="bonnieWallet && !bonnieWallet.active">
                  {{ t('Bonnie 共享积分') }} · {{ t('可用 {0} 积分 · 冻结 {1} 积分', bonnieWallet.wallet.available, bonnieWallet.wallet.held) }}
                </p>
              </details>
              <p v-if="bonnieWallet?.reviewJobs?.length" class="billing-sheet-message">{{ t('{0} 个任务的积分结算待核对', bonnieWallet.reviewJobs.length) }}</p>
              <details v-if="reviewHolds.length" class="billing-sheet-details">
                <summary>{{ t('待核对任务费用') }}</summary>
                <p v-for="hold in reviewHolds" :key="hold.id">
                  {{ hold.job_id }} · {{ (hold.data.items || []).filter((i: any) => i.state === 'review').reduce((n: number, i: any) => n + i.credits, 0) }} {{ t('积分待核对') }}
                </p>
              </details>
            </template>

            <template v-else-if="billingSection === 'orders'">
              <p v-if="enabledNotice" class="billing-sheet-message">{{ enabledNotice }}</p>
              <div v-if="data.orders?.length" class="billing-sheet-table">
                <table :aria-label="t('我的订单')">
                  <thead><tr><th>{{ t('商品与订单') }}</th><th>{{ t('金额') }}</th><th>{{ t('状态') }}</th><th>{{ t('操作') }}</th></tr></thead>
                  <tbody>
                    <tr v-for="o in data.orders" :key="o.id">
                      <td>{{ o.data?.product?.name }}<small>{{ o.id }}</small><small>{{ formatDate(o.created_at) }}</small></td>
                      <td>{{ money(o.total_fen) }}<small v-if="o.refunded_fen">{{ t('已退 {0}', money(o.refunded_fen)) }}</small></td>
                      <td>{{ orderStatusLabel(o) }}<small v-if="orderCanPay(o, paymentNow)" role="timer">{{ orderCountdownLabel(o) }}</small></td>
                      <td>
                        <div class="billing-sheet-order-actions">
                          <button v-if="orderIsPending(o) && orderCanPay(o, paymentNow)" class="btn small" type="button" :disabled="!data.enabled || busyOrders.has(o.id)" @click="actOnOrder('pay', o)">{{ t('继续支付') }}</button>
                          <button v-if="orderIsPending(o) || orderNeedsPaymentReconciliation(o)" class="btn small" type="button" :disabled="busyOrders.has(o.id)" @click="actOnOrder('query', o)">{{ t('查询支付结果') }}</button>
                          <button v-if="orderIsPending(o)" class="btn small" type="button" :disabled="busyOrders.has(o.id)" @click="actOnOrder('close', o)">{{ t('关闭订单') }}</button>
                          <template v-if="o.provider_tx && o.total_fen > o.refunded_fen">
                            <button v-if="o.data?.bonnieCreditStatus !== 'pending'" class="btn small" type="button" :disabled="busyOrders.has(o.id)" @click="actOnOrder('refund', o)">{{ t('申请退款') }}</button>
                            <button class="btn small" type="button" @click="openInvoice(o)">{{ t('申请发票') }}</button>
                          </template>
                        </div>
                      </td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <p v-else class="billing-sheet-message">{{ t('暂无订单') }}</p>
              <button v-if="data.nextOrderCursor" class="btn small billing-sheet-more" type="button" :disabled="loadingOrders" @click="loadMoreOrders">{{ t(loadingOrders ? '加载中…' : '加载更多') }}</button>
            </template>

            <template v-else>
              <div v-if="data.refunds?.length" class="billing-sheet-table">
                <table :aria-label="t('退款记录')">
                  <thead><tr><th>{{ t('退款申请') }}</th><th>{{ t('金额') }}</th><th>{{ t('状态') }}</th></tr></thead>
                  <tbody>
                    <tr v-for="r in data.refunds" :key="r.id">
                      <td>{{ r.data?.reason || r.id }}<small>{{ r.id }} · {{ r.order_id }}</small><small v-if="r.data?.note">{{ r.data.note }}</small></td>
                      <td>{{ money(r.amount_fen) }}</td>
                      <td>{{ statusLabel(r.status) }}</td>
                    </tr>
                  </tbody>
                </table>
              </div>
              <p v-else class="billing-sheet-message">{{ t('暂无退款申请') }}</p>
            </template>
          </template>
        </div>

        <ToastHost within-dialog />
      </dialog>
    </Transition>
  </Teleport>
</template>

<style scoped>
.billing-sheet {
  --sheet-fill: rgb(26 27 30 / 88%);
  --sheet-ink: #f3f4f6;
  --sheet-muted: #b2b4bc;
  --sheet-line: rgb(255 255 255 / 12%);
  --sheet-surface: rgb(255 255 255 / 6%);
  --sheet-selected: #e8e9ee;
  --sheet-selected-ink: #17191f;
  --sheet-credit: #74b8ff;
  --sheet-padding: 24px;
  width: min(680px, calc(100% - 24px));
  height: min(720px, calc(100dvh - 24px));
  max-width: none;
  max-height: none;
  padding: 0;
  overflow: hidden;
  border: 1px solid var(--sheet-line);
  border-radius: 20px;
  background: var(--sheet-fill);
  color: var(--sheet-ink);
  box-shadow: 0 24px 80px #0006;
  -webkit-backdrop-filter: blur(24px) saturate(125%);
  backdrop-filter: blur(24px) saturate(125%);
}

:global(html[data-theme='light']) .billing-sheet {
  --sheet-fill: rgb(247 249 254 / 90%);
  --sheet-ink: #182232;
  --sheet-muted: #545e70;
  --sheet-line: rgb(21 34 52 / 14%);
  --sheet-surface: rgb(21 34 52 / 6%);
  --sheet-selected: #243d62;
  --sheet-selected-ink: #fff;
  --sheet-credit: #1d5aa9;
}

.billing-sheet[open] {
  display: flex;
  flex-direction: column;
}

.billing-sheet::backdrop {
  background: rgb(5 8 15 / 52%);
  -webkit-backdrop-filter: blur(12px);
  backdrop-filter: blur(12px);
}

.billing-sheet-header {
  flex: none;
  padding: 16px var(--sheet-padding) 10px;
}

.billing-sheet-title {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.billing-sheet-title h2 {
  margin: 0;
  font-size: 19px;
  line-height: 1.4;
}

.billing-sheet-close {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: inherit;
}

.billing-sheet-close:hover {
  background: var(--sheet-surface);
}

.billing-sheet-balance {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px 14px;
  margin: 14px 0 18px;
}

.billing-sheet-balance dt {
  color: var(--sheet-muted);
  font-size: 12px;
}

.billing-sheet-balance dd {
  margin: 2px 0 0;
  font-size: 16px;
  font-weight: 600;
  overflow-wrap: anywhere;
}

.billing-sheet-sections,
.billing-sheet-filters {
  display: flex;
  padding: 3px;
  gap: 3px;
  border-radius: 999px;
  background: var(--sheet-surface);
}

.billing-sheet-sections button,
.billing-sheet-filters button {
  flex: 1 1 0;
  min-width: 0;
  min-height: 32px;
  padding: 3px 6px;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--sheet-muted);
  font-size: 13px;
}

.billing-sheet-sections button[aria-pressed='true'],
.billing-sheet-filters button[aria-pressed='true'] {
  background: var(--sheet-selected);
  color: var(--sheet-selected-ink);
}

.billing-sheet-filters {
  margin: 0 0 10px;
}

.billing-sheet-filters button {
  min-height: 28px;
  font-size: 12px;
}

.billing-sheet-scroll {
  flex: 1 1 auto;
  min-height: 0;
  padding: 0 var(--sheet-padding) 10px;
  overflow: auto;
  overscroll-behavior: contain;
  scrollbar-width: thin;
  scrollbar-color: var(--sheet-line) transparent;
}

.billing-sheet-table {
  width: 100%;
  overflow-x: auto;
  border: 1px solid var(--sheet-line);
  border-radius: 12px;
}

.billing-sheet-table table {
  width: 100%;
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}

.billing-sheet-table th,
.billing-sheet-table td {
  padding: 8px 12px;
  border-bottom: 1px solid var(--sheet-line);
  text-align: left;
  color: inherit;
  overflow-wrap: anywhere;
}

.billing-sheet-table th {
  background: var(--sheet-surface);
  color: var(--sheet-muted);
  font-size: 12px;
}

.billing-sheet-table tr:last-child td {
  border-bottom: 0;
}

.billing-sheet-table small {
  display: block;
  color: var(--sheet-muted);
}

.billing-sheet-time {
  width: 24%;
  color: var(--sheet-muted);
  white-space: nowrap;
}

.billing-sheet-delta {
  width: 22%;
  white-space: nowrap;
}

.billing-sheet-table .is-credit {
  color: var(--sheet-credit);
}

.billing-sheet-order-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}

.billing-sheet-order-actions button {
  white-space: nowrap;
}

.billing-sheet-details,
.billing-sheet-message {
  margin: 8px 0;
  padding: 8px 10px;
  color: var(--sheet-muted);
  font-size: 12px;
  overflow-wrap: anywhere;
}

.billing-sheet-details {
  border: 1px solid var(--sheet-line);
  border-radius: 10px;
}

.billing-sheet-details p {
  margin: 6px 0 0;
}

.billing-sheet-details summary {
  cursor: pointer;
}

.billing-sheet-more {
  display: block;
  margin: 8px auto;
}

.billing-sheet-message .btn {
  margin-inline-start: 8px;
}

.billing-sheet-enter-active,
.billing-sheet-leave-active {
  transition: opacity 280ms ease, transform 280ms ease;
}

.billing-sheet-enter-from,
.billing-sheet-leave-to {
  opacity: 0;
  transform: translateY(12px) scale(.985);
}

@media (prefers-reduced-motion: reduce) {
  .billing-sheet-enter-from,
  .billing-sheet-leave-to { transform: none; }
}

@media (max-width: 520px) {
  .billing-sheet { --sheet-padding: 14px; }
  .billing-sheet-balance { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px 10px; }
  .billing-sheet-table th, .billing-sheet-table td { padding: 6px 8px; }
  .billing-sheet-time { white-space: normal; }
}
</style>
