<script setup lang="ts">
/**
 * 推广中心，1:1 对应原 promotion-ui.js createPromotionTools。
 * 结构：page-header（QIANFILM PARTNERS + 刷新）→ 4 个 tab（众创/平台/超级/贴牌）
 *       → 邀请有礼 → 当前 tab 内容 → 我的收益（指标 + 三个表格 + 分页）。
 * 购买按钮走共享购买流程 composables/purchase.ts（原版由全局 data-billing-action 接管）。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { billingApi, type PromotionSummary } from '@/api/billing'
import { useAuthStore } from '@/stores/auth'
import { toast } from '@/composables/toast'
import { createPurchaseFlow } from '@/composables/purchase'
import { paymentClockOffset } from '@/utils/billing-core'
import LanguagePicker from '@/components/LanguagePicker.vue'
import AppIcon from '@/components/AppIcon.vue'
import { t, formatMoney, formatDate } from '@/i18n'
import { PROMOTION_ENTRY_ENABLED, publicOrigin } from '@/config/features'
import type { BillingOverview } from '@/api/billing'

const auth = useAuthStore()

const names: Record<string, string> = {
  paid_order: '好友付费奖励',
  usage: '消费积分返奖',
  direct: '直接邀请返佣',
  indirect: '二级邀请返佣',
  partner_bonus: '合伙人邀请奖励',
  requested: '待审核',
  approved: '已批准',
  paid: '已结算',
  rejected: '已驳回',
  new: '待处理',
  contacted: '已联系',
  completed: '已完成',
  closed: '已关闭',
}

const tabs: Array<[string, string]> = [
  ['creator', '众创合伙人'],
  ['partner', '平台合伙人'],
  ['super', '超级合伙人'],
  ['agency', '贴牌代理'],
]

const data = ref<PromotionSummary | null>(null)
const overview = ref<BillingOverview | null>(null)
let serverOffset = 0
function sampleServerTime(value?: string) {
  if (Number.isFinite(Date.parse(value ?? ''))) serverOffset = paymentClockOffset(value)
}
const tab = ref('creator')
const page = ref(1)
const estimate = ref(10)

async function load() {
  if (!auth.user) return
  const { data: d } = await billingApi.promotion(page.value)
  data.value = d as unknown as PromotionSummary
}

async function refreshOverview() {
  const { data: d } = await billingApi.overview()
  sampleServerTime(d.serverNow)
  overview.value = d
}

async function reloadAll() {
  await Promise.all([load(), overview.value ? refreshOverview() : Promise.resolve()])
}

const purchase = createPurchaseFlow(overview, reloadAll, () => Date.now() + serverOffset, sampleServerTime)

async function onBuy(productId: string) {
  await refreshOverview()
  purchase.setUserId(auth.user?.id || 'personal')
  await purchase.buy(productId)
}

/**
 * 入口关闭后，直接敲 URL 也不该看到一个半残的推广页（数据还在请求、按钮点了没反应）。
 * 这里给出明确说明，并给一条回首页的路 —— 比白屏或 404 更清楚。
 */
const closed = computed(() => !PROMOTION_ENTRY_ENABLED)

// 关闭时不要发请求：省一次 /billing/promotion，也避免后台出现无意义的调用记录。
onMounted(() => {
  if (!closed.value) void load()
})
watch(page, () => {
  if (!closed.value) void load()
})

const money = (n: number) => formatMoney(n)
const nameOf = (key: string) => t(names[key] || key)

/**
 * 邀请链接：站点根地址 + inviteCode，锚点指向首页。
 *
 * 注意不要再用 window.location.href 拼 —— 本地/内网打开时复制出去会是
 * `http://127.0.0.1:8080/...#/home` 这种对方打不开的地址。
 * publicOrigin() 会在本机/内网环境下自动换成线上域名。
 */
function inviteLink(): string {
  const code = data.value?.code || ''
  const url = new URL('/', publicOrigin())
  if (code) url.searchParams.set('inviteCode', code)
  url.hash = '/home'
  return url.href
}

/** 计算器：按 40% 付费转化估算（原版 document input 逻辑） */
const estimatePaid = computed(() => Math.floor(estimate.value * 0.4))
const estimateResult = computed(() => {
  const policy = data.value?.policy || {}
  return t(
    '{0} 位付费好友，固定奖励 {1} 积分，每月消费返奖约 {2} 积分',
    estimatePaid.value,
    estimatePaid.value * (policy.referralFixedCredits || 0),
    (estimatePaid.value * 10000 * (policy.referralUsagePercent || 0)) / 100,
  )
})

function offerProduct(tier: number) {
  return data.value?.offers.find((p: any) => p.data.partnerTier === tier)
}

const offerLabel = computed(() => {
  if (!data.value) return ''
  const tier = tab.value === 'partner' ? 1 : 2
  const p = data.value.partner
  return p.tier === tier ? t('续费合伙人') : tier === 2 && p.tier === 1 ? t('补差价升级') : t('开通合伙人')
})

const currentTierText = computed(() => {
  if (!data.value) return ''
  const tier = data.value.partner.tier
  return t(tier === 2 ? '当前：超级合伙人' : tier === 1 ? '当前：平台合伙人' : '全民推广 · 积分奖励')
})

async function copyLink() {
  await navigator.clipboard.writeText(inviteLink())
  toast(t('邀请链接已复制'))
}

async function upgrade() {
  await billingApi.upgrade()
  await load()
}

function gotoTab(id: string) {
  tab.value = id
}

function gotoPage(delta: number) {
  page.value += delta
}

/** 补填邀请人 / 收款账户 / 领取提现弹窗，对应原版 openDialog + form() */
type DialogKind = '' | 'bind' | 'payout' | 'cash' | 'points'
const dialogKind = ref<DialogKind>('')
const dialogEl = ref<HTMLDialogElement | null>(null)
const dialogTitle = computed(() => {
  const kind = dialogKind.value
  if (kind === 'bind') return t('补填邀请人')
  if (kind === 'payout') return t('设置收款账户')
  return t(kind === 'cash' ? '申请现金提现' : '领取推广积分')
})

watch(dialogKind, async (open) => {
  const d = dialogEl.value
  if (!d) return
  if (open && !d.open) {
    await Promise.resolve()
    d.showModal()
  } else if (!open && d.open) d.close()
})

function closeLocalDialog() {
  dialogKind.value = ''
}

const claimKey = () => crypto.randomUUID()
const claimMax = computed(() => {
  if (!data.value) return 0
  return dialogKind.value === 'cash' ? data.value.cash.available / 100 : data.value.points.available
})

function openBind() {
  dialogKind.value = 'bind'
}
function openPayout() {
  dialogKind.value = 'payout'
}
function openClaim(unit: 'cash' | 'points') {
  dialogKind.value = unit
}

async function submitBind(e: Event) {
  const form = e.target as HTMLFormElement
  const values = Object.fromEntries(new FormData(form) as unknown as Array<[string, string]>)
  await billingApi.bind(String(values.code || ''))
  closeLocalDialog()
  await load()
  toast(t('已保存'))
}

async function submitPayout(e: Event) {
  const form = e.target as HTMLFormElement
  const values = Object.fromEntries(new FormData(form) as unknown as Array<[string, string]>)
  await billingApi.payout(values)
  closeLocalDialog()
  await load()
  toast(t('已保存'))
}

async function submitClaim(e: Event) {
  const form = e.target as HTMLFormElement
  const values = Object.fromEntries(new FormData(form) as unknown as Array<[string, string]>)
  const unit = String(values.unit)
  const amount = Math.round(Number(values.amount) * (unit === 'cash' ? 100 : 1))
  await billingApi.claim({ unit, key: values.key, amount })
  closeLocalDialog()
  await load()
  toast(t('已保存'))
}

async function submitEnquiry(e: Event) {
  const form = e.target as HTMLFormElement
  const values = Object.fromEntries(new FormData(form) as unknown as Array<[string, string]>)
  await billingApi.enquire(values)
  await load()
  toast(t('已保存'))
}
</script>

<template>
  <main v-if="closed" class="page promotion-page">
    <div class="page-header">
      <div>
        <span class="membership-eyebrow">QIANFILM PARTNERS</span>
        <h1>{{ t('推广中心') }}</h1>
      </div>
    </div>
    <section class="promo-invite">
      <div>
        <h2>{{ t('推广中心暂未开放') }}</h2>
        <p>{{ t('邀请奖励与合伙人计划正在调整，开放后会重新出现在顶部导航。') }}</p>
      </div>
      <div class="actions">
        <a class="btn primary" href="#/home">{{ t('回到首页') }}</a>
      </div>
    </section>
  </main>

  <main v-else-if="data" class="page promotion-page">
    <div class="page-header">
      <div>
        <span class="membership-eyebrow">QIANFILM PARTNERS</span>
        <h1>{{ t('推广中心') }}</h1>
      </div>
      <button class="btn" type="button" @click="load">{{ t('刷新') }}</button>
    </div>

    <nav class="promo-tabs" :aria-label="t('推广方式')">
      <button
        v-for="[id, name] in tabs"
        :key="id"
        :class="{ active: id === tab }"
        type="button"
        @click="gotoTab(id)"
      >
        {{ t(name) }}
      </button>
    </nav>

    <section class="promo-invite">
      <div>
        <h2>{{ t('邀请有礼') }}</h2>
        <p>
          {{ currentTierText }}<template v-if="data.partner.endsAt"> · {{ formatDate(data.partner.endsAt) }}</template>
        </p>
        <input readonly :aria-label="t('邀请链接')" :value="inviteLink()" />
      </div>
      <div class="actions">
        <button class="btn" type="button" @click="copyLink">{{ t('复制邀请链接') }}</button>
        <button v-if="!data.bound" class="btn" type="button" @click="openBind">{{ t('补填邀请人') }}</button>
      </div>
    </section>

    <!-- 贴牌代理 -->
    <section v-if="tab === 'agency'" class="promo-offer">
      <span class="membership-eyebrow">YOUR BRAND. YOUR STUDIO.</span>
      <h2>{{ t('以自己的品牌，打造创作平台') }}</h2>
      <p>{{ t('提交品牌、部署和服务需求，由管理员对接方案与报价。定制范围和交付时间以双方确认的方案为准。') }}</p>
      <form class="form-stack" @submit="submitEnquiry">
        <label
          >{{ t('品牌或公司') }}<input name="brand" required maxlength="100"
        /></label>
        <label
          >{{ t('联系渠道') }}<input name="contact" required maxlength="160"
        /></label>
        <label
          >{{ t('定制需求') }}<textarea name="request" required maxlength="3000"></textarea
        ></label>
        <button class="btn primary" type="submit">{{ t('提交') }}</button>
      </form>
      <article v-for="(e, i) in data.enquiries" :key="i" class="settings-card">
        <h3>{{ e.data.brand }}</h3>
        <p>{{ e.data.request }}</p>
        <strong>{{ nameOf(e.status) }}</strong>
        <p>{{ e.data.reply || '' }}</p>
      </article>
    </section>

    <!-- 众创合伙人 -->
    <div v-else-if="tab === 'creator'" class="promo-hero">
      <div>
        <span class="membership-eyebrow">CREATE. SHARE. GROW.</span>
        <h2>
          {{ t('邀请好友创作 AI 影片') }}<br /><em>{{ t('一起创作，共享成长') }}</em>
        </h2>
        <p>{{ t('好友付费获得固定奖励，消费付费积分后持续返奖。') }}</p>
        <div class="promo-metrics">
          <article>
            <strong>+{{ data.policy.referralFixedCredits }}</strong>
            <span>{{ t('好友付费奖励积分') }}</span>
          </article>
          <article>
            <strong>{{ data.policy.referralUsagePercent }}%</strong>
            <span>{{ t('消费积分返奖') }}</span>
          </article>
          <article>
            <strong>{{ data.policy.directCashPercent }}%</strong>
            <span>{{ t('合伙人专享直接返佣') }}</span>
          </article>
        </div>
      </div>
      <section class="promo-calculator">
        <h3>{{ t('收益估算') }}</h3>
        <label
          >{{ t('邀请好友数')
          }}<input
            v-model.number="estimate"
            type="range"
            min="0"
            max="1000"
            :aria-label="t('邀请好友数')"
        /></label>
        <output>{{ estimate }}</output>
        <p>{{ t('按 40% 付费转化、每人每月消费 ¥100 和 10,000 付费积分估算') }}</p>
        <!-- 原版这里是 div#promo-estimate-result，不是 <p> -->
        <div id="promo-estimate-result">{{ estimateResult }}</div>
        <small>{{ t('仅为规则演示，实际收益取决于有效付款、消费和退款情况。') }}</small>
      </section>
    </div>

    <!-- 平台 / 超级合伙人 -->
    <section v-else class="promo-offer">
      <template v-if="offerProduct(tab === 'partner' ? 1 : 2)">
        <span class="membership-eyebrow">QIANFILM PARTNER</span>
        <h2>{{ t(tab === t('partner') ? t('平台合伙人') : t('超级合伙人')) }}</h2>
        <div class="membership-price">
          <strong>{{ money(offerProduct(tab === 'partner' ? 1 : 2)!.data.amountFen) }}</strong>
          <span>{{ t('/年') }}</span>
        </div>
        <p>
          {{
            t(
              tab === t('super') && data.partner.tier === 1
                ? t('现有平台合伙人补差价升级，365 天超级权益')
                : t('365 天权益，到期手动续费；含基础套餐或等额积分'),
            )
          }}
        </p>
        <div class="promo-metrics">
          <article>
            <strong>{{ data.policy.directCashPercent }}%</strong>
            <span>{{ t('直接邀请返佣') }}</span>
          </article>
          <template v-if="tab === 'super'">
            <article>
              <strong>{{ data.policy.indirectCashPercent }}%</strong>
              <span>{{ t('二级邀请返佣') }}</span>
            </article>
          </template>
          <article>
            <strong>{{
              tab === 'super' ? data.policy.superReferralFixedCredits : data.policy.referralFixedCredits
            }}</strong>
            <span>{{ t('好友付费奖励积分') }}</span>
          </article>
          <article>
            <strong>{{
              tab === 'super' ? data.policy.superReferralUsagePercent : data.policy.referralUsagePercent
            }}%</strong>
            <span>{{ t('消费积分返奖') }}</span>
          </article>
        </div>
        <p>
          {{ t('邀请开通平台 / 超级合伙人另奖') }}
          {{ money(tab === 'super' ? data.policy.superPartnerBonusFen : data.policy.partnerBonusFen) }} /
          {{ money(tab === 'super' ? data.policy.superSuperBonusFen : data.policy.partnerSuperBonusFen) }}
        </p>
        <button
          class="membership-button primary"
          type="button"
          @click="onBuy(offerProduct(tab === 'partner' ? 1 : 2)!.id)"
        >
          {{ offerLabel }}
        </button>
        <div v-if="tab === 'super'" class="promo-free-upgrade">
          <p>{{ t('有效直接邀请合伙人') }} {{ data.qualified }} / {{ data.policy.freeSuperThreshold }}</p>
          <button
            class="btn"
            type="button"
            :disabled="data.qualified < data.policy.freeSuperThreshold || data.partner.tier === 2"
            @click="upgrade"
          >
            {{ t('达到人数后免费升级') }}
          </button>
        </div>
      </template>
      <p v-else>{{ t('当前未提供此方案') }}</p>
    </section>

    <!-- 我的收益 -->
    <section class="promo-section">
      <h2>{{ t('我的收益') }}</h2>
      <div class="promo-metrics">
        <article>
          <span>{{ t('邀请好友') }}</span>
          <strong>{{ data.totalInvited }}</strong>
        </article>
        <article>
          <span>{{ t('付费好友') }}</span>
          <strong>{{ data.totalPaid }}</strong>
        </article>
        <article>
          <span>{{ t('可领取积分') }}</span>
          <strong>{{ data.points.available }}</strong>
        </article>
        <article>
          <span>{{ t('待确认积分') }}</span>
          <strong>{{ data.points.pending }}</strong>
        </article>
        <article>
          <span>{{ t('可提现') }}</span>
          <strong>{{ money(data.cash.available) }}</strong>
        </article>
        <article>
          <span>{{ t('观察期金额') }}</span>
          <strong>{{ money(data.cash.pending) }}</strong>
        </article>
      </div>
      <p class="section-note">
        {{ t('每月 {0} 日可领取积分和申请提现；未领取自动保留。', data.policy.withdrawalDay) }}
        {{ t('现金奖励确认 {0} 天后可提现，退款会扣回相应收益。', data.policy.observationDays) }}
      </p>
      <p class="section-note">
        {{
          t(
            t('消费返奖仅计实际消耗的付费积分，赠送积分不参与；消费奖励在次月领取日结算。已领取后的退款扣回会抵扣后续收益。'),
          )
        }}
      </p>
      <div class="actions">
        <button
          class="btn"
          type="button"
          :disabled="!data.canClaim || data.points.available <= 0"
          @click="openClaim('points')"
        >
          {{ t('领取推广积分') }}
        </button>
        <button
          class="btn"
          type="button"
          :disabled="!data.canClaim || data.cash.available <= 0"
          @click="openClaim('cash')"
        >
          {{ t('申请现金提现') }}
        </button>
        <button class="btn" type="button" @click="openPayout">{{ t('设置收款账户') }}</button>
      </div>

      <h3>{{ t('邀请记录') }}</h3>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{{ t('好友昵称') }}</th>
              <th>{{ t('绑定时间') }}</th>
              <th>{{ t('付费状态') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!data.invites.length">
              <td colspan="3">{{ t('暂无记录') }}</td>
            </tr>
            <tr v-for="(x, i) in data.invites" :key="i">
              <td>{{ x.name }}</td>
              <td>{{ formatDate(x.bound_at) }}</td>
              <td>{{ t(x.paid ? t('已付费') : t('未付费')) }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <h3>{{ t('收益明细') }}</h3>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{{ t('来源') }}</th>
              <th>{{ t('数量') }}</th>
              <th>{{ t('可领取时间') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!data.rewards.length">
              <td colspan="3">{{ t('暂无记录') }}</td>
            </tr>
            <tr v-for="(x, i) in data.rewards" :key="i">
              <td>{{ nameOf(x.kind) }}</td>
              <td>
                <template v-if="x.unit === 'cash'">{{ money((x.amount - x.revoked) / 10000) }}</template>
                <template v-else>{{ ((x.amount - x.revoked) / 10000).toFixed(2) }} {{ t('积分') }}</template>
                <small v-if="x.revoked">{{ t('已按退款扣回') }}</small>
              </td>
              <td>{{ formatDate(x.ready_at) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div class="actions">
        <button class="btn" type="button" :disabled="page <= 1" @click="gotoPage(-1)">{{ t('上一页') }}</button>
        <span>{{ page }}</span>
        <button
          class="btn"
          type="button"
          :disabled="page * 20 >= Math.max(data.totalRewards, data.totalInvited)"
          @click="gotoPage(1)"
        >
          {{ t('下一页') }}
        </button>
      </div>

      <h3>{{ t('领取与提现记录') }}</h3>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{{ t('时间') }}</th>
              <th>{{ t('金额或积分') }}</th>
              <th>{{ t('状态') }}</th>
              <th>{{ t('处理说明') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!data.claims.length">
              <td colspan="4">{{ t('暂无记录') }}</td>
            </tr>
            <tr v-for="(c, i) in data.claims" :key="i">
              <td>{{ formatDate(c.created_at) }}</td>
              <td>
                <template v-if="c.unit === 'cash'">{{ money(c.amount) }}</template>
                <template v-else>{{ c.amount }} {{ t('积分') }}</template>
              </td>
              <td>{{ nameOf(c.status) }}</td>
              <td>{{ c.data.note || '—' }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <!-- 弹窗：补填邀请人 / 收款账户 / 领取提现（对应原版 openDialog，头部含语言切换） -->
    <dialog ref="dialogEl" @close="closeLocalDialog">
      <div class="dialog-head">
        <h2 style="font-size: 18px">{{ dialogTitle }}</h2>
        <LanguagePicker />
        <button class="icon-btn" type="button" :aria-label="t('关闭')" @click="closeLocalDialog">
          <AppIcon name="close" />
        </button>
      </div>
      <div class="dialog-body">
        <!-- 补填邀请人 -->
        <form v-if="dialogKind === 'bind'" class="form-stack" @submit.prevent="submitBind">
          <p>{{ t('首次付款前可补填一次，绑定后不可修改。') }}</p>
          <label
            >{{ t('邀请码') }}<input name="code" required maxlength="32"
          /></label>
          <button class="btn primary" type="submit">{{ t('提交') }}</button>
        </form>

        <!-- 设置收款账户 -->
        <form v-else-if="dialogKind === 'payout'" class="form-stack" @submit.prevent="submitPayout">
          <label
            >{{ t('收款方式') }}
            <select name="method">
              <option value="alipay">{{ t('支付宝') }}</option>
              <option value="wechat">{{ t('微信') }}</option>
              <option value="bank">{{ t('银行账户') }}</option>
            </select>
          </label>
          <label
            >{{ t('收款姓名') }}<input name="name" required maxlength="80"
          /></label>
          <label
            >{{ t('收款账号') }}<input name="account" required maxlength="160" autocomplete="off"
          /></label>
          <label
            >{{ t('开户银行（选填）') }}<input name="bank" maxlength="160"
          /></label>
          <button class="btn primary" type="submit">{{ t('提交') }}</button>
        </form>

        <!-- 领取推广积分 / 申请现金提现 -->
        <form
          v-else-if="dialogKind === 'cash' || dialogKind === 'points'"
          class="form-stack"
          @submit.prevent="submitClaim"
        >
          <input type="hidden" name="unit" :value="dialogKind" />
          <input type="hidden" name="key" :value="claimKey()" />
          <label
            >{{ t(dialogKind === t('cash') ? t('提现金额（元）') : t('领取积分')) }}
            <input
              name="amount"
              type="number"
              required
              :min="dialogKind === 'cash' ? '0.01' : '1'"
              :step="dialogKind === 'cash' ? '0.01' : '1'"
              :max="claimMax"
              :value="claimMax"
            />
          </label>
          <button class="btn primary" type="submit">{{ t('提交') }}</button>
        </form>
      </div>
    </dialog>
  </main>

  <main v-else class="page">{{ t('正在加载…') }}</main>
</template>

<style scoped>
/* 弹窗语言切换器位置（原版 dialog-head 含 languagePicker）在此页面用不到，保持简洁 */
dialog .dialog-head .icon-btn {
  margin-left: auto;
}
</style>
