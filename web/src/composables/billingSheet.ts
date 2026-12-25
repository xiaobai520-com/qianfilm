import { ref } from 'vue'

export type BillingSection = 'ledger' | 'orders' | 'refunds'

export const billingSection = ref<BillingSection | null>(null)

export function openBilling(section: BillingSection = 'ledger') {
  billingSection.value = section
}

export function closeBilling() {
  billingSection.value = null
}
