import { ref } from 'vue'

/** 订阅/购买弹层：导航和账单页共用同一个实例，点击直接打开。 */
export const pricingOpen = ref(false)
export const pricingTab = ref<'plans' | 'credits'>('plans')
export const pricingOrderRevision = ref(0)

export function openPricing(tab: 'plans' | 'credits' = 'plans') {
  pricingTab.value = tab
  pricingOpen.value = true
}

export function closePricing() {
  pricingOpen.value = false
}
