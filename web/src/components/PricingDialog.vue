<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { Flame, X } from 'lucide-vue-next'
import { billingApi, type BillingOverview } from '@/api/billing'
import { dialogState } from '@/composables/dialog'
import { closePricing, pricingOpen, pricingOrderRevision, pricingTab } from '@/composables/pricingDialog'
import { createPurchaseFlow } from '@/composables/purchase'
import { t, formatMoney, formatNumber } from '@/i18n'
import { useAuthStore } from '@/stores/auth'
import { workspaceChanged } from '@/stores/workspace'
import { paymentClockOffset } from '@/utils/billing-core'

type Cycle = 'monthly' | 'annual' | 'credits'
type Product = BillingOverview['products'][number]

const auth = useAuthStore()
const overview = ref<BillingOverview | null>(null)
const selectedCycle = ref<Cycle | null>(null)
const loading = ref(false)
const loadError = ref('')
const checkoutPending = ref(false)
const checkoutError = ref('')
const creditsInput = ref<number | ''>('')
let loadVersion = 0
let serverOffset = 0
let previousFocus: HTMLElement | null = null

function sampleServerTime(value?: string) {
  if (Number.isFinite(Date.parse(value ?? ''))) serverOffset = paymentClockOffset(value)
}

async function refresh() {
  const userId = auth.user?.id
  if (!pricingOpen.value || !userId) return
  const version = ++loadVersion
  loading.value = true
  loadError.value = ''
  try {
    const { data } = await billingApi.overview()
    if (version !== loadVersion || userId !== auth.user?.id) return
    overview.value = data
    sampleServerTime(data.serverNow)
  } catch (error) {
    if (version === loadVersion) loadError.value = error instanceof Error ? error.message : t('套餐加载失败')
  } finally {
    if (version === loadVersion) loading.value = false
  }
}

const purchase = createPurchaseFlow(overview, refresh, () => Date.now() + serverOffset, sampleServerTime, () => {
  pricingOrderRevision.value++
})

const products = computed(() => [...(overview.value?.products ?? [])].sort((a, b) =>
  (a.data.sortOrder || 0) - (b.data.sortOrder || 0) ||
  (a.data.tier || 0) - (b.data.tier || 0) ||
  a.data.amountFen - b.data.amountFen || a.id.localeCompare(b.id),
))
const plans = computed(() => products.value.filter((p) => p.data.kind === 'membership'))
const termDays = (p: Product) => Number(p.data.membershipDays) || 30
const annualPlans = computed(() => plans.value.filter((p) => termDays(p) >= 365))
const cycle = computed(() => selectedCycle.value ?? (plans.value.length && !annualPlans.value.length ? 'monthly' : 'annual'))
const visibleProducts = computed(() => {
  if (cycle.value === 'credits') return products.value.filter((p) => p.data.kind === 'credits')
  if (cycle.value === 'annual') return annualPlans.value
  return plans.value.filter((p) => termDays(p) < 365)
})
const annualDiscount = computed(() => Math.max(0, ...annualPlans.value.map((p) => {
  const reference = Number(p.data.compareAmountFen)
  return reference > p.data.amountFen ? Math.floor(100 * (reference - p.data.amountFen) / reference) : 0
})))

function isCurrentPlan(p: Product) {
  const membership = overview.value?.membership
  return Boolean(membership?.active && (membership.kind || 'membership') === p.data.kind &&
    Number(membership.tier) === (Number(p.data.tier) || 0) &&
    (membership.membershipDays ?? 30) === termDays(p))
}

function priceTerm(p: Product) {
  if (termDays(p) === 365) return t('/年')
  return t(termDays(p) === 30 ? '/月' : '/期')
}

function creditPeriod(p: Product) {
  if (termDays(p) === 365) return t('每年')
  return t(termDays(p) === 30 ? '每月' : '每期')
}

function validity(days: number, sharedWallet = false) {
  if (sharedWallet) return t('Bonnie 到账')
  if (days === 0) return t('已购积分永不过期')
  return t(days === 365 ? '一年内有效' : '{0} 天内有效', days)
}

const creditsOf = (p: Product) => Number(p.purchase?.credits ?? p.data.credits ?? 0)
const creditTicks = 21
const maxCredits = computed(() => Math.max(0, ...visibleProducts.value.map(creditsOf)))
function filledTicks(p: Product) {
  const credits = creditsOf(p)
  return credits > 0 && maxCredits.value ? Math.max(1, Math.round(creditTicks * credits / maxCredits.value)) : 0
}

const unavailableReason = computed(() => {
  const data = overview.value
  if (!data || (data.enabled && !data.isGuest && data.channels?.length)) return ''
  if (data.isGuest) return t('访客账号不可购买')
  if (!data.channels?.length) return t('支付渠道尚未配置')
  if (!data.configured) return t('模型计价尚未配置')
  if (!data.billingEnabled) return t('收款尚未开通')
  return t('暂未开放购买')
})
const canBuy = computed(() => Boolean(overview.value && !loading.value && !unavailableReason.value && !checkoutPending.value))

function buyLabel(p: Product) {
  if (p.purchase?.eligible === false) return t('先升级套餐')
  return t(p.data.kind === 'credits' ? '购买积分' : '订阅套餐')
}

const customUnitFen = computed(() => Number(overview.value?.commercePolicy?.creditUnitFen) || 0)
const customMin = computed(() => Number(overview.value?.commercePolicy?.customMinCredits) || 100)
const customMax = computed(() => Number(overview.value?.commercePolicy?.customMaxCredits) || 100000)
const customValidityDays = computed(() => Number(overview.value?.commercePolicy?.customCreditValidityDays) || 365)
const showCustom = computed(() => cycle.value === 'credits' && customUnitFen.value > 0)
const customError = computed(() => {
  const credits = creditsInput.value
  if (credits === '') return ''
  if (!Number.isInteger(credits)) return t('请输入整数积分')
  if (credits < customMin.value) return t('最少购买 {0} 积分', formatNumber(customMin.value))
  if (credits > customMax.value) return t('最多购买 {0} 积分', formatNumber(customMax.value))
  return ''
})
const customTotal = computed(() => Number(creditsInput.value) * customUnitFen.value)

async function checkout(product?: Product) {
  const userId = auth.user?.id
  if (!userId || !canBuy.value) return
  if (product?.purchase?.eligible === false) {
    if (product.data.kind === 'credits') selectedCycle.value = null
    return
  }
  const credits = creditsInput.value
  if (!product && (!showCustom.value || credits === '' || customError.value)) return

  const version = loadVersion
  const canOpen = () => pricingOpen.value && loadVersion === version && auth.user?.id === userId
  const dialogKey = dialogState.key
  checkoutPending.value = true
  checkoutError.value = ''
  purchase.setUserId(userId)
  try {
    if (product) await purchase.buy(product.id)
    else await purchase.buyCustomCredits(Number(credits))
    if (canOpen() && dialogState.key !== dialogKey) closePricing()
  } catch (error) {
    if (canOpen()) checkoutError.value = error instanceof Error ? error.message : t('订单创建失败')
  } finally {
    checkoutPending.value = false
  }
}

function showDialog(el: Element) {
  const dialog = el as HTMLDialogElement
  previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  dialog.showModal()
}

function restoreFocus() {
  if (!dialogState.open) previousFocus?.focus({ preventScroll: true })
  previousFocus = null
}

watch(pricingOpen, (open) => {
  if (!open) return
  selectedCycle.value = pricingTab.value === 'credits' ? 'credits' : null
  creditsInput.value = ''
  checkoutError.value = ''
  void refresh()
}, { immediate: true })

watch([() => auth.user?.id, workspaceChanged], () => {
  loadVersion++
  overview.value = null
  serverOffset = 0
  closePricing()
})
onBeforeUnmount(restoreFocus)
</script>

<template>
  <Teleport to="body">
    <Transition name="pricing" appear @enter="showDialog" @after-leave="restoreFocus">
      <dialog v-if="pricingOpen" class="pricing-screen" aria-labelledby="pricing-title" @cancel.prevent="closePricing">
        <button type="button" class="pricing-close" :aria-label="t('关闭')" autofocus @click="closePricing">
          <X :size="21" aria-hidden="true" />
        </button>

        <div class="pricing-content">
          <header class="pricing-heading">
            <h1 id="pricing-title">{{ t('订阅千影，开启更多创作') }}</h1>
            <p class="pricing-edition">{{ t('个人版') }}</p>
          </header>

          <div class="pricing-cycles" role="group" :aria-label="t('套餐周期')">
            <button type="button" :aria-pressed="cycle === 'monthly'" :disabled="checkoutPending" @click="selectedCycle = 'monthly'">
              {{ t('连续包月') }}
            </button>
            <button type="button" :aria-pressed="cycle === 'annual'" :disabled="checkoutPending" @click="selectedCycle = 'annual'">
              {{ t('连续包年') }}<span v-if="annualDiscount">{{ t('最高省 {0}%', annualDiscount) }}</span>
            </button>
            <button type="button" :aria-pressed="cycle === 'credits'" :disabled="checkoutPending" @click="selectedCycle = 'credits'">
              {{ t('购买积分') }}
            </button>
          </div>

          <div v-if="loadError" class="pricing-state" role="alert">
            {{ loadError }}
            <button type="button" class="pricing-retry" @click="refresh">{{ t('重试') }}</button>
          </div>
          <p v-else-if="!overview" class="pricing-state" role="status">{{ t('正在加载套餐…') }}</p>
          <div v-else :key="cycle" class="pricing-offers" :class="{ 'pricing-offers-credits': cycle === 'credits' }">
            <div v-if="visibleProducts.length || showCustom" class="pricing-grid">
              <article v-for="p in visibleProducts" :key="p.id" class="pricing-card" :class="{ 'is-featured': p.data.featured }">
                <span v-if="p.data.featured" class="pricing-featured"><Flame :size="13" aria-hidden="true" />{{ t('推荐') }}</span>
                <div class="pricing-card-main">
                  <div class="pricing-card-title">
                    <h2>{{ t(cycle === 'credits' ? p.data.name : p.data.tierName || p.data.name) }}</h2>
                    <span v-if="cycle !== 'credits' && isCurrentPlan(p)">{{ t('当前套餐') }}</span>
                  </div>
                  <p class="pricing-description" :title="t(p.data.description)">{{ t(p.data.description) }}</p>

                  <div class="pricing-price">
                    <strong><small>¥</small>{{ formatNumber(p.data.amountFen / 100) }}</strong>
                    <div class="pricing-price-detail">
                      <s v-if="p.data.compareAmountFen > p.data.amountFen">¥{{ formatNumber(p.data.compareAmountFen / 100) }}</s>
                      <span v-if="cycle !== 'credits'">{{ priceTerm(p) }}</span>
                    </div>
                  </div>
                  <p v-if="cycle !== 'credits'" class="pricing-price-note">
                    <template v-if="termDays(p) === 365">
                      {{ t('{0} 元/月', formatNumber(Math.round(p.data.amountFen / 12) / 100)) }}
                    </template>
                    <template v-else>{{ t('{0} 天会员', termDays(p)) }}</template>
                  </p>
                  <button
                    class="pricing-buy"
                    type="button"
                    :disabled="!canBuy || (p.purchase?.eligible === false && p.data.kind !== 'credits')"
                    @click="checkout(p)"
                  >{{ buyLabel(p) }}</button>
                </div>

                <div class="pricing-card-credits">
                  <div>
                    <span v-if="cycle !== 'credits'">{{ creditPeriod(p) }}</span>
                    <strong>{{ formatNumber(creditsOf(p)) }} {{ t('积分') }}</strong>
                    <span class="pricing-validity">
                      {{ validity(Number(p.data.creditValidityDays ?? 0), overview.bonnieRecharge) }}
                    </span>
                  </div>
                  <div class="pricing-credit-meter" aria-hidden="true">
                    <i v-for="tick in filledTicks(p)" :key="tick" class="is-filled" />
                    <i v-for="tick in creditTicks - filledTicks(p)" :key="tick + creditTicks" />
                  </div>
                </div>
              </article>

              <article v-if="showCustom" class="pricing-card">
                <form class="pricing-card-main" @submit.prevent="checkout()">
                  <h2>{{ t('自定义积分') }}</h2>
                  <p class="pricing-description">{{ t('输入数量，系统按单价计算总金额') }}</p>
                  <div class="pricing-price">
                    <strong><small>¥</small>{{ formatNumber(customUnitFen / 100) }}</strong>
                    <span class="pricing-price-detail">{{ t('/ 积分') }}</span>
                  </div>
                  <input
                    v-model.number="creditsInput"
                    class="pricing-credit-input"
                    type="number"
                    :min="customMin"
                    :max="customMax"
                    step="1"
                    :placeholder="`${customMin}–${customMax}`"
                    :aria-label="t('购买积分数量')"
                    :aria-invalid="Boolean(customError)"
                  />
                  <p v-if="customError" class="pricing-input-error" role="alert">{{ customError }}</p>
                  <button type="submit" class="pricing-buy" :disabled="!canBuy || creditsInput === '' || Boolean(customError)">
                    {{ t('立即购买') }}
                  </button>
                </form>
                <div class="pricing-card-credits">
                  <div><span>{{ t('合计') }}</span><strong>{{ customTotal > 0 && !customError ? formatMoney(customTotal) : '—' }}</strong></div>
                  <p class="pricing-validity">{{ validity(customValidityDays, overview.bonnieRecharge) }}</p>
                </div>
              </article>
            </div>
            <p v-else class="pricing-state">
              {{ t(cycle === 'credits' ? '暂无已上架的积分套餐' : '暂无此周期套餐') }}
            </p>

            <div class="pricing-footnote">
              <p v-if="checkoutError || unavailableReason" role="status">{{ checkoutError || unavailableReason }}</p>
              <p>{{ t(cycle === 'credits' ? '一次购买，不会自动扣款。' : '一次购买，到期手动续费；不会自动扣款。') }}</p>
            </div>
          </div>
        </div>
      </dialog>
    </Transition>
  </Teleport>
</template>

<style scoped>
.pricing-screen {
  --pricing-accent: var(--primary-action-start);
  --pricing-enter-duration: 440ms;
  --pricing-muted: #a1a1a4;
  position: fixed;
  inset: 0;
  width: 100%;
  height: 100%;
  max-width: none;
  max-height: none;
  margin: 0;
  padding: 0;
  overflow: auto;
  overscroll-behavior: contain;
  scrollbar-width: none;
  border: 0;
  border-radius: 0;
  background: #0e0e0f;
  color: #fafafa;
  color-scheme: dark;
  box-shadow: none;
}

.pricing-screen::-webkit-scrollbar {
  display: none;
}

.pricing-screen::backdrop {
  background: transparent;
  backdrop-filter: none;
}

.pricing-screen button {
  font-family: inherit;
}

.pricing-screen button:focus-visible,
.pricing-credit-input:focus-visible {
  outline: 2px solid var(--pricing-accent);
  outline-offset: 3px;
}

.pricing-close {
  position: fixed;
  top: max(20px, env(safe-area-inset-top));
  right: max(24px, env(safe-area-inset-right));
  z-index: 1;
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  border: 1px solid #333;
  border-radius: 50%;
  background: #1b1b1c;
  color: #eee;
  cursor: pointer;
}

.pricing-close:hover {
  background: #2b2b2c;
}

.pricing-content {
  padding-bottom: max(40px, env(safe-area-inset-bottom));
}

.pricing-heading {
  padding: 60px 16px 0;
  border-bottom: 1px solid #262626;
  text-align: center;
}

.pricing-heading h1 {
  margin: 0;
  font-size: clamp(24px, 4vw, 34px);
  line-height: 44px;
  font-weight: 600;
}

.pricing-edition {
  position: relative;
  margin: 12px 0 0;
  padding: 15px 0;
  font-size: 18px;
  line-height: 26px;
}

.pricing-edition::after {
  position: absolute;
  bottom: 0;
  left: 50%;
  width: 32px;
  height: 2px;
  border-radius: 2px;
  background: var(--primary-action-gradient);
  transform: translateX(-50%);
  content: '';
}

.pricing-cycles {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  width: fit-content;
  max-width: calc(100% - 32px);
  margin: 20px auto 0;
  padding: 4px;
  border: 1px solid #262626;
  border-radius: 24px;
  background: #19191a;
}

.pricing-cycles button {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 36px;
  padding: 0 12px;
  border: 0;
  border-radius: 20px;
  background: transparent;
  color: #d4d4d4;
  font-size: 13px;
  cursor: pointer;
}

.pricing-cycles button:hover,
.pricing-cycles button[aria-pressed='true'] {
  background: #2f2f30;
  color: #fff;
}

.pricing-cycles span {
  color: var(--pricing-accent);
  font-size: 11px;
  white-space: nowrap;
}

.pricing-grid {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 12px;
  width: min(924px, calc(100% - 32px));
  margin: 48px auto 0;
}

.pricing-card {
  position: relative;
  display: flex;
  flex-direction: column;
  width: calc((100% - 24px) / 3);
  overflow: hidden;
  border: 1px solid #333334;
  border-radius: 16px;
  background: #1b1b1c;
}

.pricing-card.is-featured {
  border-color: var(--pricing-accent);
}

.pricing-featured {
  position: absolute;
  top: 0;
  right: 0;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 4px 10px;
  border-bottom-left-radius: 12px;
  background: var(--primary-action-gradient);
  color: var(--primary-action-foreground);
  font-size: 12px;
  font-weight: 600;
}

.pricing-card-main {
  flex: 1;
  display: flex;
  flex-direction: column;
  padding: 24px 20px 44px;
}

.pricing-card-title {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 2px 8px;
}

.pricing-card h2 {
  margin: 0;
  font-size: 18px;
  line-height: 24px;
  font-weight: 550;
  overflow-wrap: anywhere;
}

.pricing-card-title > span {
  color: var(--pricing-accent);
  font-size: 11px;
}

.pricing-description,
.pricing-price-note,
.pricing-validity {
  margin: 0;
  color: var(--pricing-muted);
  font-size: 12px;
  line-height: 18px;
}

.pricing-description {
  display: -webkit-box;
  min-height: 18px;
  margin-top: 2px;
  overflow: hidden;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  overflow-wrap: anywhere;
}

.pricing-price {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 7px;
  margin: 20px 0 8px;
}

.pricing-price strong {
  display: inline-flex;
  align-items: flex-start;
  gap: 2px;
  font-size: clamp(32px, 5vw, 44px);
  line-height: 1;
  font-weight: 650;
  letter-spacing: -1.5px;
  font-variant-numeric: tabular-nums;
}

.pricing-price small {
  margin-top: 4px;
  font-size: 18px;
  letter-spacing: normal;
}

.pricing-price-detail {
  display: inline-flex;
  align-items: baseline;
  gap: 3px;
  color: var(--pricing-muted);
  font-size: 13px;
}

.pricing-price-detail s {
  font-weight: 600;
}

.pricing-price-note {
  margin: 0 0 14px;
}

.pricing-buy {
  width: 100%;
  min-height: 36px;
  margin-top: auto;
  padding: 6px 10px;
  border: 0;
  border-radius: 10px;
  background: #fafafa;
  color: #141414;
  font-size: 13px;
  cursor: pointer;
  transition: filter 150ms ease;
}

.pricing-card.is-featured .pricing-buy,
.pricing-offers-credits .pricing-buy {
  background: var(--primary-action-gradient);
  color: var(--primary-action-foreground);
}

.pricing-buy:hover:not(:disabled) {
  filter: brightness(0.88);
}

.pricing-buy:disabled {
  opacity: 0.56;
  cursor: default;
}

.pricing-card-credits {
  padding: 12px 20px 20px;
  border-top: 1px solid #282829;
  font-size: 12px;
}

.pricing-card-credits > div:first-child {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 2px 5px;
}

.pricing-card-credits strong {
  color: var(--pricing-accent);
  font-size: 14px;
  font-weight: 600;
}

.pricing-credit-meter {
  display: flex;
  justify-content: space-between;
  align-items: center;
  height: 32px;
  margin-top: 12px;
  padding: 0 12px;
  border-radius: 8px;
  background: #262627;
}

.pricing-credit-meter i {
  width: 3px;
  height: 12px;
  border-radius: 3px;
  background: #525253;
}

.pricing-credit-meter i.is-filled {
  background: var(--pricing-accent);
}

.pricing-credit-input {
  width: 100%;
  margin: 4px 0 12px;
  padding: 6px 9px;
  border: 1px solid #4a4a4b;
  border-radius: 8px;
  background: #151516;
  color: inherit;
  font: inherit;
}

.pricing-input-error {
  margin: 0 0 10px;
  color: #ffadb0;
  font-size: 12px;
}

.pricing-state,
.pricing-footnote {
  width: min(924px, calc(100% - 32px));
  color: var(--pricing-muted);
  text-align: center;
}

.pricing-state {
  margin: 48px auto 0;
  padding: 30px 0;
  font-size: 14px;
}

.pricing-retry {
  margin-inline-start: 8px;
  padding: 5px 10px;
  border: 1px solid #424242;
  border-radius: 8px;
  background: #242424;
  color: #eee;
  cursor: pointer;
}

.pricing-footnote {
  margin: 20px auto 0;
  font-size: 12px;
  line-height: 1.6;
}

.pricing-footnote p {
  margin: 0 0 4px;
}

.pricing-enter-active {
  animation: pricing-fade var(--pricing-enter-duration) ease-out both;
}

.pricing-enter-active .pricing-content {
  animation: pricing-rise var(--pricing-enter-duration) cubic-bezier(0.22, 0.61, 0.36, 1) both;
}

/* 商品可能在弹窗打开后才加载，切到积分页时也单独播放卡片入场。 */
.pricing-offers {
  --pricing-offers-offset: 12px;
  animation: pricing-offers-in 320ms ease-out both;
}

.pricing-leave-active {
  transition: opacity 200ms ease-in;
}

.pricing-leave-to {
  opacity: 0;
}

@keyframes pricing-fade {
  from { opacity: 0; }
  to { opacity: 1; }
}

@keyframes pricing-rise {
  from { transform: translateY(36px); }
  to { transform: none; }
}

@keyframes pricing-offers-in {
  from { opacity: 0; transform: translateY(var(--pricing-offers-offset)); }
  to { opacity: 1; transform: none; }
}

@media (max-width: 650px) {
  .pricing-heading { padding-top: 52px; }
  .pricing-edition { margin-top: 6px; padding: 9px 0; font-size: 16px; }
  .pricing-close { top: max(10px, env(safe-area-inset-top)); right: max(12px, env(safe-area-inset-right)); }
  .pricing-grid { margin-top: 30px; }
  .pricing-card { width: calc((100% - 12px) / 2); }
  .pricing-card-main { padding-bottom: 24px; }
}

@media (max-width: 510px) {
  .pricing-card { width: min(340px, 100%); }
}

@media (prefers-reduced-motion: reduce) {
  /* 保留打开、关闭和切换时的淡入淡出，只取消内容位移。 */
  .pricing-enter-active .pricing-content { animation: none; }
  .pricing-offers { --pricing-offers-offset: 0px; }
}
</style>
