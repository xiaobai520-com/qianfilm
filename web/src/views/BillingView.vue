<script setup lang="ts">
/**
 * 积分与账单，1:1 对应原 billing-ui.js page() + billing-storefront.js storefrontView()。
 * 上半部分：店面（会员 hero / 个人·团队·积分三个 tab / 套餐卡片）；
 * 下半部分：会员账户（可用积分、会员权益、积分有效期、订单、退款、积分流水、待核对费用）。
 * 支付流程复用 composables/purchase.ts（原版由全局 data-billing-action 接管）。
 */
import { computed, h, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { billingApi, type BillingOverview, type BonnieWalletOverview } from '@/api/billing'
import { useAuthStore } from '@/stores/auth'
import { activeWorkspace, workspaceChanged } from '@/stores/workspace'
import { toast } from '@/composables/toast'
import { openDialog, closeDialog } from '@/composables/dialog'
import { createPurchaseFlow, type OrderRow } from '@/composables/purchase'
import { orderCanPay, orderIsPending, orderNeedsPaymentReconciliation, orderPaymentDeadline, orderPaymentCountdown, paymentClockOffset } from '@/utils/billing-core'
import { t, formatMoney, formatNumber, formatDate } from '@/i18n'
import { ADMIN_ENTRY_ENABLED } from '@/config/features'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const paymentNow = ref(Date.now())
/** 服务端时间 - 设备时间；每次收到新时间样本时校准。 */
let serverOffset = 0
let paymentClock: number | undefined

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

// const periods = ... // 套餐相关，已隐藏

const data = ref<BillingOverview | null>(null)
const bonnieWallet = ref<BonnieWalletOverview | null>(null)
const bonnieWalletError = ref('')
const loadingBonnieWallet = ref(false)
let loadVersion = 0
const loadingOrders = ref(false)

async function loadMoreOrders() {
  const current = data.value
  if (!current?.nextOrderCursor || loadingOrders.value) return
  const accountId = auth.user?.id
  loadingOrders.value = true
  try {
    const { data: page } = await billingApi.orders(current.nextOrderCursor)
    if (data.value !== current || auth.user?.id !== accountId) return
    sampleServerTime(page.serverNow)
    const seen = new Set(current.orders.map((order) => order.id))
    current.orders.push(...page.orders.filter((order) => !seen.has(order.id)))
    current.nextOrderCursor = page.nextOrderCursor
  } catch (error) {
    toast(error instanceof Error ? error.message : t('加载订单失败'), true)
  } finally {
    loadingOrders.value = false
  }
}
// 套餐相关 tab 已隐藏，页面只展示免费账户 + 积分超市
// const storeTab = ref<'personal' | 'team' | 'credits'>('personal')
// const storePeriod = ref<'monthly' | 'annual' | 'flexible'>('monthly')

async function load() {
  const accountId = auth.user?.id
  if (!accountId) return
  const version = ++loadVersion
  const { data: d } = await billingApi.overview()
  if (auth.user?.id !== accountId || version !== loadVersion) return
  data.value = d
  sampleServerTime(d.serverNow)
  if (d.bonnieWalletAvailable) await loadBonnieWallet()
  else {
    bonnieWallet.value = null
    bonnieWalletError.value = ''
  }
}

async function loadBonnieWallet(cursor?: string) {
  const accountId = auth.user?.id
  loadingBonnieWallet.value = true
  bonnieWalletError.value = ''
  try {
    const { data: next } = await billingApi.bonnieWallet(cursor)
    if (auth.user?.id !== accountId) return
    if (cursor) next.ledger = [...(bonnieWallet.value?.ledger ?? []), ...(next.ledger ?? [])]
    bonnieWallet.value = next
  } catch (error) {
    if (auth.user?.id === accountId) bonnieWalletError.value = error instanceof Error ? error.message : t('Bonnie 共享积分暂时不可用')
  } finally {
    loadingBonnieWallet.value = false
  }
}

const purchase = createPurchaseFlow(data, load, () => Date.now() + serverOffset, sampleServerTime)
const busyOrders = purchase.busyOrders

// An expired cashier may still have received a payment before its deadline.
// Check recently opened cashiers even when the local payment window has ended.
let reconciling = false
async function reconcilePendingOrders() {
  if (reconciling || !data.value) return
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
      try {
        const { data: fresh } = await billingApi.queryOrder(o.id)
        if (fresh && !orderNeedsPaymentReconciliation(fresh)) settled += 1
      } catch {
        // 单笔查单失败（渠道未配置/网络）不影响其它订单，也不打扰用户
      }
    }
    if (settled) {
      await load()
      toast(t('已同步支付结果'))
    }
  } finally {
    reconciling = false
  }
}

onMounted(async () => {
  paymentClock = window.setInterval(() => { paymentNow.value = Date.now() + serverOffset }, 1000)
  await load()
  const orderID = route.query.paymentOrder
  if (typeof orderID === 'string' && /^[a-f0-9]{32}$/.test(orderID)) {
    purchase.setUserId(auth.user?.id || 'personal')
    try {
      await purchase.resumePayment(orderID)
      if (route.name === 'billing' && route.query.paymentOrder === orderID) {
        await router.replace({ query: { ...route.query, paymentOrder: undefined } })
      }
    } catch (error) {
      toast(error instanceof Error ? error.message : t('暂时无法查询，请点击查询支付结果重试。'), true)
    }
    return
  }
  await reconcilePendingOrders()
})
onBeforeUnmount(() => {
  if (paymentClock !== undefined) window.clearInterval(paymentClock)
})
watch([workspaceChanged], load)

const sortedOffers = computed(() =>
  [...(data.value?.products || [])].sort(
    (a: any, b: any) => (a.data.sortOrder || 0) - (b.data.sortOrder || 0) || a.data.amountFen - b.data.amountFen || a.id.localeCompare(b.id),
  ),
)
const creditOffers = computed(() => sortedOffers.value.filter((p: any) => p.data.kind === 'credits'))

// ── 按量购买 ──
const customCredits = ref(0)

const customUnitFen = computed(() => Number((data.value?.commercePolicy as any)?.creditUnitFen) || 0)
const customMinCredits = computed(() => Number((data.value?.commercePolicy as any)?.customMinCredits) || 100)
const customMaxCredits = computed(() => Number((data.value?.commercePolicy as any)?.customMaxCredits) || 100000)
const customValidityDays = computed(() => Number((data.value?.commercePolicy as any)?.customCreditValidityDays) || 365)
const customBuyEnabled = computed(() => offerAvailable() && customUnitFen.value > 0)
const customCreditsError = computed(() => {
  const v = customCredits.value
  if (!v) return ''
  if (v < customMinCredits.value) return t('最少购买 {0} 积分', customMinCredits.value)
  if (v > customMaxCredits.value) return t('最多购买 {0} 积分', customMaxCredits.value)
  return ''
})

async function onBuyCustom() {
  const v = customCredits.value
  if (!customBuyEnabled.value || !Number.isInteger(v) || v < customMinCredits.value || v > customMaxCredits.value) return
  purchase.setUserId(auth.user?.id || 'personal')
  await purchase.buyCustomCredits(v)
}

const points = (n: number) => formatNumber(n)
const money = (fen: number) => formatMoney(fen)

function offerName(p: any): string {
  const v = p.data
  return v.kind === 'credits' && String(p.id).startsWith('reference_') ? t('{0} 积分包', points(v.credits)) : t(v.name)
}

function offerPriceUnit(v: any): string {
  if (Number(v.membershipDays) === 30) return t('/月')
  if (Number(v.membershipDays) === 365) return t('/年')
  return t('/期')
}

/** 三个条件同时成立才允许下单：收款开通 + 计价已配 + 至少一个支付渠道。 */
function offerAvailable(): boolean {
  const d = data.value
  return !!d && d.enabled && !d.isGuest && (d.channels || []).length > 0
}

/**
 * 不可购买时直接说清差哪一步。
 * 原版这里只有一句笼统的「暂未开放购买」，线上根本看不出是收款没开、
 * 计价没配还是支付渠道没通，只能靠猜。
 */
function unavailableReason(): string {
  const d = data.value
  if (!d) return t('暂未开放购买')
  if (!(d.channels || []).length) return t('支付渠道尚未配置')
  if (!d.configured) return t('模型计价尚未配置')
  if (!d.billingEnabled) return t('收款尚未开通')
  if (d.isGuest) return t('访客账号不可购买')
  return t('暂未开放购买')
}

function offerBuyLabel(p: any): string {
  const eligible = p.purchase?.eligible !== false
  if (!eligible) return t('先升级套餐')
  if (!offerAvailable()) return unavailableReason()
  const member = ['membership', 'team'].includes(p.data.kind)
  return t(member ? '立即开通' : '购买积分')
}

function offerBuyDisabled(p: any): boolean {
  const eligible = p.purchase?.eligible !== false
  // 只有「条件不满足且本来可以买」才禁用；不满足资格（需先开会员）保持可点，
  // 点了会引导到会员 tab，与原版一致。
  return !offerAvailable() && eligible
}

async function onBuy(p: any) {
  purchase.setUserId(auth.user?.id || 'personal')
  await purchase.buy(p.id)
}

async function refresh() {
  await load()
}

const reviewHolds = computed(() =>
  (data.value?.holds || []).filter((hold: any) => (hold.data?.items || []).some((i: any) => i.state === 'review')),
)

/** 会员权益 / 到期积分为空时的占位（对应原 note()） */
const wallet = computed(() => (data.value?.wallet || {}) as any)

/**
 * 当前套餐。
 *
 * 原版只在「权益」列表里列人名，用户买完还是看到「基础账户 ¥0 当前已可使用」那张卡，
 * 分不清自己到底有没有套餐。这里把状态说死：有生效会员就显示会员名 + 到期日，
 * 没有就明确写「免费基础账户」，并在对应卡片上打「当前套餐」角标。
 */
const membership = computed(() => (data.value?.membership || {}) as any)
const hasMembership = computed(() => membership.value.active === true)
const currentPlanName = computed(() =>
  hasMembership.value ? membership.value.name || t('会员套餐') : t('免费基础账户'),
)

/** 当前套餐同时匹配档位和周期，避免月付与年付都标为当前。 */
const isCurrentPlan = (p: any) =>
  hasMembership.value &&
  String(membership.value.kind || 'membership') === String(p?.data?.kind || 'membership') &&
  Number(membership.value.tier || 0) === Number(p?.data?.tier || 0) &&
  Number(membership.value.membershipDays ?? 30) === Number(p?.data?.membershipDays)

// 会员套餐完全由后台商品驱动：后台新增什么档位，这里就展示什么档位。
// 先按档位、再按周期排，避免新增的旗舰档被排到月付/年付两段里。
const planOffers = computed(() => sortedOffers.value
  .filter(p => p.data.kind === 'membership')
  .sort(
    (a, b) =>
      (Number(a.data.tier) || 1) - (Number(b.data.tier) || 1) ||
      Number(a.data.membershipDays) - Number(b.data.membershipDays) ||
      (a.data.sortOrder || 0) - (b.data.sortOrder || 0),
  ),
)

/** 套餐权益是一整段换行文本（后台按行编辑），这里按行拆成勾选列表 */
function benefitsOf(p: any): string[] {
  return String(p?.data?.benefits || '')
    .split(/\r?\n/)
    .map((s) => s.trim())
    .filter(Boolean)
    .slice(0, 10)
}

function scrollToAccount() {
  document.getElementById('membership-account')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

async function submitInvoice(e: Event) {
  const form = e.target as HTMLFormElement
  const values = Object.fromEntries(new FormData(form) as unknown as Array<[string, string]>)
  const orderId = form.dataset.orderId || ''
  await billingApi.teamsInvoice({ ...values, orderId })
  closeDialog()
  toast(t('发票申请已提交'))
  await load()
}

/** 申请发票，对应原版订单行的 data-team="invoice" → invoiceForm(orderId) */
function openInvoice(o: any) {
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

async function refundOrder(o: any) {
  purchase.setUserId(auth.user?.id || 'personal')
  await purchase.orderAction('refund', o.id)
}

async function payOrder(o: any) {
  purchase.setUserId(auth.user?.id || 'personal')
  await purchase.orderAction('pay', o.id)
}

async function queryOrder(o: any) {
  purchase.setUserId(auth.user?.id || 'personal')
  await purchase.orderAction('query', o.id)
}

async function closeOrder(o: any) {
  purchase.setUserId(auth.user?.id || 'personal')
  await purchase.orderAction('close', o.id)
}

const workspaceNote = computed(() =>
  data.value?.walletSource === 'bonnie'
    ? t('此账号的可用积分与 Bonnie 共享。')
    : data.value?.workspace
    ? t('当前为团队共享积分，付款订单归付款账号保存')
    : t('人民币支付 · 订单、积分和会员权益按个人账号保存'),
)
const enabledNotice = computed(() =>
  !data.value?.enabled
    ? t(data.value?.billingEnabled ? '收费功能已启用，套餐与计价配置完成后开放购买。' : '收款尚未开放，正式商品与价格确认后开放购买。')
    : '',
)
</script>

<template>
  <main v-if="data" class="page billing-page">
    <!-- ── 店面（storefrontView） ── -->
    <section class="billing-storefront">
      <div class="membership-hero">
        <div>
          <span class="membership-eyebrow">QIANFILM MEMBERSHIP</span>
          <h1>{{ t('让好故事，持续发生') }}</h1>
          <p>{{ t('选择适合自己的创作方案，把灵感变成下一部作品。') }}</p>
          <div class="membership-trust">
            <span>{{ t('按需购买') }}</span>
            <span>{{ t('手动续费') }}</span>
            <span>{{ t('订单与积分随时可查') }}</span>
          </div>
        </div>
        <div class="membership-wallet">
          <span>{{ t(data.walletSource === 'bonnie' ? 'Bonnie 可用积分' : '千影本地积分') }}</span>
          <strong>{{ data.administratorUnlimited ? t('不限') : data.wallet ? points(data.wallet.available) : '—' }}</strong>
          <button class="membership-button" type="button" @click="scrollToAccount">
            {{ t('查看订单与积分') }}
          </button>
        </div>
      </div>

      <!-- 会员套餐：后台商品目录里所有已上架会员档位 -->
      <div id="membership-plans" v-if="planOffers.length" class="membership-plans">
        <div class="membership-section-heading">
          <div>
            <h2>{{ t('购买套餐') }}</h2>
            <p>{{ t('一次购买，到期手动续费；不会自动扣款。') }}</p>
          </div>
        </div>
        <div class="membership-grid">
          <article
            v-for="p in planOffers"
            :key="p.id"
            class="membership-card"
            :class="{ 'is-featured': p.data.featured === true }"
            :data-plan="p.id"
          >
            <div v-if="isCurrentPlan(p)" class="membership-ribbon">{{ t('当前套餐') }}</div>
            <div v-else-if="p.data.featured === true" class="membership-ribbon">{{ t('推荐') }}</div>
            <div class="membership-card-content">
              <h3>{{ t(p.data.name) }}</h3>
              <div class="membership-price">
                <strong>{{ money(p.data.amountFen) }}</strong>
                <span>{{ offerPriceUnit(p.data) }}</span>
                <s v-if="p.data.compareAmountFen > p.data.amountFen" class="membership-compare">{{
                  money(p.data.compareAmountFen)
                }}</s>
              </div>
              <p class="membership-description">{{ t(p.data.description) }}</p>
              <div class="membership-points">
                <strong>{{ points(p.purchase?.credits ?? p.data.credits) }}</strong>
                <span>{{ t('积分 / 期') }}</span>
              </div>
              <p class="membership-validity">
                {{ data.bonnieRecharge
                  ? t('{0} 天会员', p.data.membershipDays)
                  : t('{0} 天会员，积分 {1} 天内有效', p.data.membershipDays, p.data.creditValidityDays || 30) }}
              </p>
              <button
                class="membership-button primary"
                type="button"
                :disabled="offerBuyDisabled(p)"
                @click="onBuy(p)"
              >
                {{ offerBuyLabel(p) }}
              </button>
              <ul v-if="benefitsOf(p).length" class="membership-features">
                <li v-for="(line, i) in benefitsOf(p)" :key="i">
                  <span aria-hidden="true">✓</span>{{ t(line) }}
                </li>
              </ul>
              <details v-if="p.data.refundPolicy" class="membership-policy">
                <summary>{{ t('退款说明') }}</summary>
                <p>{{ t(p.data.refundPolicy) }}</p>
              </details>
            </div>
          </article>
        </div>
      </div>

      <!-- 购买积分：免费账户 + 按量购买 -->
      <div id="membership-panel">
        <div class="membership-section-heading">
          <div>
            <h2>{{ t('购买积分') }}</h2>
            <p v-if="data.bonnieRecharge">{{ t('千影支付 · Bonnie 到账') }}</p>
            <p v-else>{{ t('输入想要购买的积分数量，按量计价，一次性付款。') }}</p>
          </div>
        </div>
        <div class="membership-grid credit-offers">
          <!-- 免费账户卡 -->
          <article v-if="data.walletSource !== 'bonnie'" class="membership-card base-account">
            <div v-if="!hasMembership" class="membership-ribbon">{{ t('当前账户') }}</div>
            <div class="membership-card-content">
              <h3>{{ t('免费账户') }}</h3>
              <div class="membership-price"><strong>¥0</strong></div>
              <p class="membership-description">{{ t('注册即可使用，无需付费') }}</p>
              <button class="membership-button" type="button" disabled>
                {{ t(data.administratorUnlimited ? '管理员免应用额度' : '当前已可使用') }}
              </button>
              <ul class="membership-features">
                <li v-for="key in ['创建项目与空白画布', '上传和管理自己的素材', '编辑字幕与合成已有片段']" :key="key">
                  <span aria-hidden="true">✓</span>{{ t(key) }}
                </li>
              </ul>
            </div>
          </article>

          <article v-for="p in creditOffers" :key="p.id" class="membership-card">
            <div class="membership-card-content">
              <h3>{{ offerName(p) }}</h3>
              <div class="membership-price"><strong>{{ money(p.data.amountFen) }}</strong></div>
              <div class="membership-points">
                <strong>{{ points(p.purchase?.credits ?? p.data.credits) }}</strong>
                <span>{{ t('积分') }}</span>
              </div>
              <button class="membership-button primary" type="button" :disabled="offerBuyDisabled(p)" @click="onBuy(p)">
                {{ offerBuyLabel(p) }}
              </button>
            </div>
          </article>

          <!-- 按量购买卡 -->
          <article
            class="membership-card is-featured"
            :class="{ 'custom-buy-unavailable': !customBuyEnabled }"
          >
            <div class="membership-ribbon">{{ t('按量购买') }}</div>
            <div class="membership-card-content">
              <h3>{{ t('自定义积分') }}</h3>
              <div class="membership-price">
                <strong v-if="customUnitFen > 0">{{ money(customUnitFen) }}</strong>
                <strong v-else>–</strong>
                <span>{{ t('/ 积分') }}</span>
              </div>
              <p class="membership-description">{{ t('输入数量，系统按单价计算总金额') }}</p>

              <div class="custom-credits-input">
                <label>
                  {{ t('购买积分数量') }}
                  <input
                    v-model.number="customCredits"
                    type="number"
                    :min="customMinCredits"
                    :max="customMaxCredits"
                    :step="100"
                    :placeholder="`${customMinCredits} ~ ${customMaxCredits}`"
                  />
                </label>
                <p v-if="customCreditsError" class="field-error">{{ customCreditsError }}</p>
              </div>

              <div class="membership-points">
                <strong>{{ customCredits > 0 ? points(customCredits) : '–' }}</strong>
                <span>{{ t('积分') }}</span>
              </div>
              <p v-if="!data.bonnieRecharge" class="membership-validity">
                {{
                  customValidityDays === 0
                    ? t('已购积分永不过期')
                    : t('支付后 {0} 天内有效', customValidityDays)
                }}
              </p>

              <div class="membership-price custom-total" style="margin-top:8px">
                <span>{{ t('合计') }}</span>
                <strong>{{ customCredits > 0 && customUnitFen > 0 ? money(customCredits * customUnitFen) : '–' }}</strong>
              </div>

              <button
                class="membership-button primary"
                type="button"
                :disabled="!customBuyEnabled || customCreditsError !== '' || customCredits < customMinCredits"
                @click="onBuyCustom"
              >
                {{ customBuyEnabled ? t('立即购买') : customUnitFen <= 0 ? t('按量购买未开通') : unavailableReason() }}
              </button>

              <details class="membership-policy">
                <summary>{{ t('购买与退款说明') }}</summary>
                <p>{{ t('积分一经使用不予退款；未使用积分在有效期内支持退款。') }}</p>
              </details>
            </div>
          </article>
        </div>
        <p v-if="data.walletSource === 'bonnie' && !creditOffers.length && customUnitFen <= 0" class="section-note">
          {{ t('暂无已上架的积分套餐') }}
        </p>
      </div>

      <div class="membership-footnote">
        <p>{{ t('实际支付金额、积分和有效期，以确认订单时展示的套餐内容为准。') }}</p>
        <a
          v-if="ADMIN_ENTRY_ENABLED && (data.isAdmin || auth.user?.isAdmin)"
          href="/admin-pro/"
          target="_blank"
          rel="noopener"
          >{{ t('管理套餐与上架') }}</a
        >
      </div>
    </section>

    <!-- ── 会员账户（membership-account） ── -->
    <section id="membership-account" class="membership-account" tabindex="-1">
      <div class="page-header">
        <div>
          <h2>{{ t('积分与订单') }}</h2>
          <p>{{ workspaceNote }}</p>
        </div>
        <button class="btn small" type="button" @click="refresh">{{ t('刷新') }}</button>
      </div>
      <div v-if="enabledNotice" class="notice">{{ enabledNotice }}</div>

      <div class="settings-grid billing-summary">
        <section class="settings-card">
          <h3>{{ t('当前套餐') }}</h3>
          <strong class="billing-plan">{{ currentPlanName }}</strong>
          <p v-if="hasMembership && membership.endsAt">
            {{ t('有效期至 {0}', formatDate(membership.endsAt)) }}
          </p>
          <p v-else class="section-note">
            {{ t('按需购买积分，用完再充。') }}
          </p>
        </section>
        <section class="settings-card">
          <h3>{{ t(data.walletSource === 'bonnie' ? 'Bonnie 可用积分' : '千影本地积分') }}</h3>
          <strong class="billing-number">{{ data.administratorUnlimited ? t('不限') : data.wallet?.available ?? '—' }}</strong>
          <p v-if="data.walletError" class="section-note">{{ t(data.walletError) }}</p>
          <template v-else-if="data.wallet">
            <p>{{ t('已冻结 {0} 积分', data.wallet.held) }}</p>
            <small v-if="data.walletSource === 'bonnie'">{{ t('生成统一使用 Bonnie 积分。未完成的费用退回共享钱包。') }}</small>
          </template>
        </section>
        <section class="settings-card">
          <h3>{{ t('会员权益') }}</h3>
          <template v-if="(wallet.memberships || []).length">
            <template v-for="(m, i) in wallet.memberships" :key="i">
              <p>{{ m.name }}</p>
              <small>{{ formatDate(m.starts_at) }} → {{ formatDate(m.ends_at) }}</small>
            </template>
          </template>
          <p v-else class="section-note">{{ t('暂无会员权益') }}</p>
        </section>
        <section class="settings-card">
          <h3>{{ t('积分有效期') }}</h3>
          <template v-if="(wallet.expiring || []).length">
            <p v-for="(l, i) in wallet.expiring" :key="i">
              {{ l.credits }} {{ t('积分') }} · {{ formatDate(l.expires_at) }}
            </p>
          </template>
          <p v-else class="section-note">{{ t('暂无即将到期积分') }}</p>
        </section>
      </div>

      <section v-if="data.bonnieWalletAvailable" class="settings-card">
        <h3>{{ t('Bonnie 共享积分') }}</h3>
        <p v-if="bonnieWallet && !bonnieWallet.active">{{ t('可用 {0} 积分 · 冻结 {1} 积分', bonnieWallet.wallet.available, bonnieWallet.wallet.held) }}</p>
        <p v-if="bonnieWalletError" role="alert">{{ bonnieWalletError }}</p>
        <p v-if="bonnieWallet?.reviewJobs?.length">{{ t('{0} 个任务的积分结算待核对', bonnieWallet.reviewJobs.length) }}</p>
        <div v-if="bonnieWallet?.ledger?.length" class="table-wrap">
          <table>
            <thead><tr><th>{{ t('时间') }}</th><th>{{ t('类型') }}</th><th>{{ t('积分变动') }}</th></tr></thead>
            <tbody>
              <tr v-for="row in bonnieWallet.ledger" :key="row.id">
                <td>{{ formatDate(new Date(row.createdAt).toISOString()) }}</td>
                <td>{{ statusLabel(row.kind) }}</td>
                <td>{{ row.deltaPoints > 0 ? '+' : '' }}{{ row.deltaPoints }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <p v-else-if="bonnieWallet">{{ t('暂无积分流水') }}</p>
        <button v-if="bonnieWallet?.nextCursor" class="btn small" type="button" :disabled="loadingBonnieWallet" @click="loadBonnieWallet(bonnieWallet.nextCursor)">{{ t('加载更多') }}</button>
      </section>

      <h2>{{ t('我的订单') }}</h2>
      <div v-if="(data.orders || []).length" class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{{ t('商品与订单') }}</th>
              <th>{{ t('金额') }}</th>
              <th>{{ t('状态') }}</th>
              <th>{{ t('操作') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="o in data.orders" :key="o.id">
              <td>
                {{ o.data?.product?.name }}<small>{{ o.id }}</small>{{ formatDate(o.created_at) }}
              </td>
              <td>
                {{ money(o.total_fen) }}
                <small v-if="o.refunded_fen">{{ t('已退 {0}', money(o.refunded_fen)) }}</small>
              </td>
              <td>
                <span>{{ orderStatusLabel(o) }}</span>
                <small v-if="orderCanPay(o, paymentNow)" role="timer">{{ orderCountdownLabel(o) }}</small>
              </td>
              <td>
                <div class="actions">
                  <template v-if="orderIsPending(o)">
                    <button v-if="orderCanPay(o, paymentNow)" class="btn small" type="button" :disabled="!data.enabled || busyOrders.has(o.id)" @click="payOrder(o)">
                      {{ t('继续支付') }}
                    </button>
                    <button class="btn small" type="button" :disabled="busyOrders.has(o.id)" @click="queryOrder(o)">
                      {{ t('查询支付结果') }}
                    </button>
                    <button class="btn small" type="button" :disabled="busyOrders.has(o.id)" @click="closeOrder(o)">{{ t('关闭订单') }}</button>
                  </template>
                  <button v-else-if="orderNeedsPaymentReconciliation(o)" class="btn small" type="button" :disabled="busyOrders.has(o.id)" @click="queryOrder(o)">
                    {{ t('查询支付结果') }}
                  </button>
                  <template v-if="o.provider_tx && o.total_fen > o.refunded_fen">
                    <button v-if="o.data?.bonnieCreditStatus !== 'pending'" class="btn small" type="button" :disabled="busyOrders.has(o.id)" @click="refundOrder(o)">{{ t('申请退款') }}</button>
                    <button class="btn small" type="button" @click="openInvoice(o)">{{ t('申请发票') }}</button>
                  </template>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="section-note">{{ t('暂无订单') }}</p>
      <button v-if="data.nextOrderCursor" class="btn small" type="button" :disabled="loadingOrders" @click="loadMoreOrders">{{ t('加载更多') }}</button>

      <h2>{{ t('退款记录') }}</h2>
      <div v-if="(data.refunds || []).length" class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{{ t('退款申请') }}</th>
              <th>{{ t('金额') }}</th>
              <th>{{ t('状态') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in data.refunds" :key="r.id">
              <td>
                {{ r.id }}<small>{{ r.order_id }}</small>
                <p>{{ r.data?.reason }}</p>
                <small v-if="r.data?.note">{{ r.data.note }}</small>
              </td>
              <td>{{ money(r.amount_fen) }}</td>
              <td>{{ statusLabel(r.status) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="section-note">{{ t('暂无退款申请') }}</p>

      <template v-if="data.walletSource !== 'bonnie'">
      <h2>{{ t('积分流水') }}</h2>
      <div v-if="(data.ledger || []).length" class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{{ t('时间') }}</th>
              <th>{{ t('类型') }}</th>
              <th>{{ t('积分变动') }}</th>
              <th>{{ t('说明') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(row, i) in data.ledger" :key="i">
              <td>{{ formatDate(row.created_at) }}</td>
              <td>{{ statusLabel(row.kind) }}</td>
              <td>{{ row.credit_delta > 0 ? '+' : '' }}{{ row.credit_delta }}</td>
              <td>{{ row.note }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <p v-else class="section-note">{{ t('暂无积分流水') }}</p>
      </template>

      <template v-if="reviewHolds.length">
        <h2>{{ t('待核对任务费用') }}</h2>
        <div v-for="hold in reviewHolds" :key="hold.id" class="settings-card">
          {{ hold.job_id }}
          <p>
            {{ (hold.data.items || []).filter((i: any) => i.state === 'review').reduce((n: number, i: any) => n + i.credits, 0) }}
            {{ t('积分待核对') }}
          </p>
        </div>
      </template>
    </section>
  </main>

  <main v-else class="page">{{ t('正在加载…') }}</main>
</template>
