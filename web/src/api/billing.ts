// 创作端的账务、推广和团队 API。
import http from '@/api/http'

export interface BillingOverview {
  billingEnabled: boolean
  enabled: boolean
  configured: boolean
  isAdmin: boolean
  isGuest?: boolean
  administratorUnlimited: boolean
  readiness: Array<{ id: string; configured: boolean; connection: string; modes: string[] }>
  channels: Array<{ id: string; modes: string[]; sandbox: boolean }>
  commercePolicy?: Record<string, any>
  products: Array<{ id: string; version: number; published: boolean; data: Record<string, any>; purchase?: Record<string, any> }>
  /** name/endsAt：当前生效中等级最高、到期最晚的那条会员（无会员时为空） */
  membership: { active: boolean; annual: boolean; tier: number; name?: string; endsAt?: string; kind?: string; membershipDays?: number }
  wallet: {
    available: number
    held: number
    total: number
    currency: string
    memberships?: Array<{ name: string; starts_at: string; ends_at: string }> | null
    expiring?: Array<{ credits: number; expires_at: string }> | null
  } | null
  walletSource?: 'local' | 'bonnie'
  walletError?: string
  bonnieWalletAvailable?: boolean
  bonnieRecharge?: boolean
  workspace: string | null
  /** 服务端当前时间；支付倒计时用它校准设备时钟。 */
  serverNow?: string
  orders: any[]
  nextOrderCursor?: string
  refunds: any[]
  ledger: Array<{ id: string; kind: string; credit_delta: number; created_at: string; note: string | null }> | null
  holds: any[]
  wechatBound: boolean
}

export interface BonnieWalletOverview {
  active: boolean
  wallet: NonNullable<BillingOverview['wallet']>
  ledger: Array<{ id: string; kind: string; deltaPoints: number; note: string | null; createdAt: number }> | null
  nextCursor: string
  reviewJobs: string[] | null
}

export interface PromotionSummary {
  offers: any[]
  code: string
  bound: boolean
  partner: { tier: number; endsAt: string }
  qualified: number
  policy: Record<string, number>
  canClaim: boolean
  payout: any
  cash: { total: number; pending: number; available: number; claimed: number }
  points: { total: number; pending: number; available: number; claimed: number }
  page: number
  totalInvited: number
  totalPaid: number
  invites: any[]
  rewards: any[]
  totalRewards: number
  claims: any[]
  enquiries: any[]
}

/** 计价结果（原 /billing/quote 返回体）。required=false 时不需要确认弹窗。 */
export interface QuoteItem {
  index?: number
  kind?: string
  model?: string
  resolution?: string
  seconds?: number
  inputSeconds?: number
  credits: number
  label?: string
  featureLabel?: string
  tokenPricing?: Record<string, number>
}

export interface QuoteResult {
  required: boolean
  hash: string
  total: number
  items: QuoteItem[]
  currency?: string
  walletSource?: 'bonnie'
  /** 恢复已有任务时不会重复扣费 */
  resume?: boolean
  wallet?: { available?: number; held?: number; total?: number; currency?: string }
}

export const billingApi = {
  overview: () => http.get<BillingOverview>('/billing'),
  orders: (cursor: string) => http.get<{ orders: any[]; nextOrderCursor: string; serverNow: string }>('/billing/orders', { params: { cursor } }),
  bonnieWallet: (cursor?: string) => http.get<BonnieWalletOverview>('/billing/bonnie-wallet', { params: { cursor } }),
  quote: (projectId: string, input: Record<string, any>, signal?: AbortSignal) =>
    http.post<QuoteResult>('/billing/quote', { projectId, ...input }, { signal }),
  libraryQuote: (assetId: string, input: Record<string, unknown>) =>
    http.post<QuoteResult>(`/assets/${assetId}/jobs/quote`, input),
  createOrder: (input: Record<string, any>) => http.post('/billing/orders', input),
  getOrder: (id: string) => http.get(`/billing/orders/${id}`),
  checkout: (id: string, mode: string) => http.post(`/billing/orders/${id}/checkout`, { mode }),
  queryOrder: (id: string) => http.post(`/billing/orders/${id}/query`, {}),
  closeOrder: (id: string) => http.post(`/billing/orders/${id}/close`, {}),
  requestRefund: (id: string, input: Record<string, any>) => http.post(`/billing/orders/${id}/refund`, input),
  changePassword: (input: Record<string, any>) => http.post('/auth/password', input),
  wechatAuthorize: () => http.post('/billing/wechat-authorize', {}),

  promotion: (page = 1) => http.get<PromotionSummary>(`/billing/promotion?page=${page}`),
  bind: (code: string) => http.post('/billing/promotion/bind', { code }),
  payout: (input: Record<string, any>) => http.post('/billing/promotion/payout', input),
  claim: (input: Record<string, any>) => http.post('/billing/promotion/claim', input),
  upgrade: () => http.post('/billing/promotion/upgrade', {}),
  enquire: (input: Record<string, any>) => http.post('/billing/promotion/enquiries', input),

  teams: () => http.get('/teams'),
  teamsJoin: (token: string) => http.post('/teams/join', { token }),
  teamsInvoice: (input: Record<string, any>) => http.post('/teams/invoices', input),
  teamsDetails: (id: string) => http.get(`/teams/${id}`),
  teamsInvite: (id: string, input: Record<string, any>) => http.post(`/teams/${id}/invite`, input),
  teamsMember: (id: string, input: Record<string, any>) => http.post(`/teams/${id}/member`, input),
  teamsAction: (id: string, action: string, input: Record<string, any>) =>
    http.post(`/teams/${id}/${action}`, input),
}
