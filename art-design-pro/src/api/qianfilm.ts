/**
 * 千影运营后台接口（后端 server/internal/router/router.go 对应的全部 admin 路由）
 *
 * 路径与创作端 web/src/api/billing.ts 一一对应，方便两边对照排查。
 */
import http from './http'
import type { AdminPricing, PricingHistoryEntry, PricingPreview, PricingRule, PricingScope, PricingSnapshot } from '@/types/pricing'

/** 登录态里的用户（后端 userPayload） */
export interface QfUser {
  id: string | number
  username: string
  displayName: string
  isAdmin: boolean
  isGuest?: boolean
}

export interface SessionResponse {
  enabled: boolean
  user: QfUser | null
  csrf: string
  guestEnabled?: boolean
  registrationEnabled?: boolean
}

export interface LoginResponse extends SessionResponse {
  user: QfUser
}

export interface GenerationRecord {
  id: number
  executionId?: number
  type: 'execution' | 'model'
  targetIndex: number
  targetId?: string
  method?: string
  endpoint?: string
  statusCode?: number
  request?: string
  response?: string
  error?: string
  createdAt: string
  finishedAt?: string
}

export type BannerPlatform = 'miniapp' | 'pc'

export interface CanvasPromptLimits {
  video: number
  image: number
  audio: number
  text: number
}

export interface SiteQuotaSettings {
  totalStorageMB: number
  quotas: {
    userProjectLimit: number
    userStorageMB: number
    userDailyAILimit: number
    totalDailyAILimit: number
    aiUsageLimitsEnabled: boolean
  }
}

export type CanvasTemplateKind = 'character' | 'shot' | 'movement' | 'style' | 'scene-rule'
export interface CanvasTemplate {
  id: string
  kind: CanvasTemplateKind
  name: string
  description: string
  image: string
  imageUrl?: string
  prompt: string
  sceneGridCount?: 1 | 6 | 9 | 12
  sort: number
  enabled: boolean
}
export type TimelineMediaKind = 'music' | 'subtitle-image'
export type TimelineMediaItem = Omit<CanvasTemplate, 'kind'> & { kind: TimelineMediaKind; cover?: string; coverUrl?: string }

export interface HomeBanner {
  id: string
  image: string
  imageUrl?: string
  badge: string
  title: string
  subtitle: string
  link?: string
  sort: number
  enabled: boolean
  createdAt?: string
  updatedAt?: string
}

export interface GenerationJobDetail {
  id: string
  projectId: string
  kind: string
  status: string
  error?: string
  input?: string
  historicalCanvasInput?: string
  records: GenerationRecord[]
  nextAfter: number
}

export const qf = {
  // ---------- 认证 ----------
  session: () => http.get<SessionResponse>('/auth/session'),
  login: (username: string, password: string) =>
    http.post<LoginResponse>('/auth/login', { username, password }),
  logout: () => http.post('/auth/logout', {}),
  password: (input: { currentPassword: string; newPassword: string }) =>
    http.post('/auth/password', input),

  // ---------- 控制台 ----------
  dashboard: () => http.get<Record<string, any>>('/admin'),
  users: (search: string, page: number) =>
    http.get<Record<string, any>>(
      `/admin/users?search=${encodeURIComponent(search)}&page=${page}`
    ),
  userPatch: (id: string, input: Record<string, any>) => http.patch(`/admin/users/${id}`, input),
  userReset: (id: string) => http.post(`/admin/users/${id}/reset`, {}),
  /** 用户详情：资料、只读余额与项目/任务/作品/关注数量 */
  userDetail: (id: string) => http.get<Record<string, any>>(`/admin/users/${encodeURIComponent(id)}`),
  userJobs: (id: string, page = 1) =>
    http.get<Record<string, any>>(`/admin/users/${encodeURIComponent(id)}/jobs?page=${page}`),
  userProjects: (id: string, page = 1) =>
    http.get<Record<string, any>>(`/admin/users/${encodeURIComponent(id)}/projects?page=${page}`),
  userWorks: (id: string, page = 1) =>
    http.get<Record<string, any>>(`/admin/users/${encodeURIComponent(id)}/works?page=${page}`),
  userFollowing: (id: string, page = 1) =>
    http.get<Record<string, any>>(`/admin/users/${encodeURIComponent(id)}/following?page=${page}`),
  userFollowers: (id: string, page = 1) =>
    http.get<Record<string, any>>(`/admin/users/${encodeURIComponent(id)}/followers?page=${page}`),
  jobs: () => http.get<any[]>('/admin/jobs'),

  jobsPage: (params: { page: number; category: string; keyword: string }, signal?: AbortSignal) =>
    http.get<{ items: Array<{
      id: string; kind: string; audioTask?: boolean; username?: string; projectTitle?: string
      status: string; progress: number; error: string; updated_at: string
    }>; total: number }>('/admin/jobs', { params, signal }),
  jobDetail: (id: string, after = 0) =>
    http.get<GenerationJobDetail>(`/admin/jobs/${encodeURIComponent(id)}?after=${after}`),
  // 总览图表聚合；老后端没有这个路由时前端会退化成用 jobs 自己算
  stats: (days = 14) => http.get<Record<string, any>>(`/admin/stats?days=${days}`),
  audit: () => http.get<any[]>('/admin/audit'),

  // ---------- 商品 / 订单 / 账务 ----------
  billingOverview: () => http.get<Record<string, any>>('/billing/admin'),
  saveProduct: (input: Record<string, any>) => http.post('/billing/admin/products', input),
  /** 删除单个商品（含历史版本）；有未支付订单时后端会拒绝。 */
  deleteProduct: (id: string) => http.post<Record<string, any>>('/billing/admin/products/delete', { id }),
  /** 支付配置：按 <kind>:<档位> 聚合的权益分组 + 内置模板 + 条数/字数上限 */
  adminBenefits: () => http.get<Record<string, any>>('/billing/admin/benefits'),
  /** 支付配置：整组覆盖写入，同档位所有周期（月付/年付）一起生效 */
  /**
   * 支付配置：逐商品改「金额 / 参考价 / 积分 / 展示渠道」+ 整组写权益文案。
   *
   * pricing 按商品编号来：同一档位的月付/年付金额本来就不同，只能逐个改。
   * 只改价格时不要传 items（传 undefined），后端会跳过文案写入；
   * 传空数组 items: [] 才是「清空这一组的权益文案」。
   */
  adminSaveBenefits: (
    groups: Array<{
      key: string
      items?: string[]
      entitlements?: Record<string, any>
      pricing?: Array<{
        id: string
        amountFen: number
        compareAmountFen: number
        credits: number
        showOnWeb: boolean
        showOnMini: boolean
      }>
    }>,
    free?: Record<string, any>
  ) => http.post<Record<string, any>>('/billing/admin/benefits', { groups, free }),
  /** 支付配置：删除一个套餐分组（同档位月付/年付一起删）。 */
  deletePlan: (key: string) =>
    http.post<Record<string, any>>('/billing/admin/benefits/delete', { key }),
  /**
   * 支付配置「生效权限」：模型白名单 / 功能开关 / 数量额度。
   * 与 adminBenefits 的 groups 一一对应（同 key），额外带一档 free（免费用户）。
   */
  adminEntitlements: () => http.get<Record<string, any>>('/billing/admin/entitlements'),
  adminSaveEntitlements: (input: {
    groups?: Array<{ key: string; entitlements: Record<string, any> }>
    free?: Record<string, any>
  }) => http.post<Record<string, any>>('/billing/admin/entitlements', input),
  referenceCatalog: () => http.post('/billing/admin/reference-catalog', {}),
  queryOrder: (id: string) => http.post(`/billing/admin/orders/${id}`, {}),
  refundAction: (id: string, input: Record<string, any>) =>
    http.post(`/billing/admin/refunds/${id}`, input),
  holdAction: (id: string, input: Record<string, any>) =>
    http.post(`/billing/admin/holds/${id}`, input),

  // ---------- 发票 ----------
  invoices: () => http.get<any[]>('/billing/admin/invoices'),
  invoiceAction: (id: string, input: Record<string, any>) =>
    http.post(`/billing/admin/invoices/${id}`, input),

  // ---------- 推广与提现 ----------
  promotion: () => http.get<Record<string, any>>('/billing/admin/promotion'),
  promotionAction: (action: string, input: Record<string, any>, subId?: string) =>
    http.post(`/billing/admin/promotion/${action}${subId ? '/' + encodeURIComponent(subId) : ''}`, input),

  // ---------- 积分赠送 ----------
  creditPolicy: () => http.get<Record<string, any>>('/billing/admin/credit-policy'),
  creditPolicySave: (input: Record<string, any>) =>
    http.post('/billing/admin/credit-policy', input),

  // ---------- 模型计价 ----------
  pricing: () => http.get<AdminPricing>('/billing/admin/pricing'),
  pricingSave: (input: { revision: number; workspace: PricingScope; rules: PricingRule[] }) =>
    http.post<PricingSnapshot>('/billing/admin/pricing', input),
  pricingHistory: () => http.get<PricingHistoryEntry[]>('/billing/admin/pricing/history'),
  pricingPreview: (input: { workspace: PricingScope; plan: string; feature: string; model: string; resolution: string; seconds: number }) =>
    http.post<PricingPreview>('/billing/admin/pricing/preview', input),
  referencePricing: (workspace: PricingScope) =>
    http.post<{ message?: string }>('/billing/admin/reference-pricing', {}, { params: { workspace } }),

  // ---------- 模型与密钥（存库，保存即生效） ----------
  providers: () => http.get<Record<string, any>>('/billing/admin/providers'),
  providersSave: (data: Record<string, any>, revision: number) =>
    http.post<Record<string, any>>('/billing/admin/providers', { data, revision }),
  providersTest: (data: Record<string, any>) =>
    http.post<Record<string, any>>('/billing/admin/providers/test', { data }),
  providersCatalog: (kind: string, data: { base: string; key: string; provider?: string; platform?: string }) =>
    http.post<{ models: ProviderModelChoice[]; upstreamCount: number }>('/billing/admin/providers/catalog', { kind, data }),

  // ---------- 全站功能开关 ----------
  /** 开关快照 + 题库数据集状态（条数 / 投放目录 / 目录里的文件 / 空列原因） */
  features: () => http.get<Record<string, any>>('/billing/admin/features'),
  siteStorage: () => http.get<SiteQuotaSettings>('/billing/admin/features/storage'),
  segmentEnhancePrices: () => http.get<{ prices: Record<number, number> }>('/billing/admin/subtitles/enhance-prices'),
  segmentEnhancePricesSave: (prices: Record<number, number>) =>
    http.post<{ prices: Record<number, number> }>('/billing/admin/subtitles/enhance-prices', { prices }),
  siteStorageSave: (settings: SiteQuotaSettings) =>
    http.post<SiteQuotaSettings>('/billing/admin/features/storage', settings),
  featuresSave: (features: {
    novelCatalog?: boolean
    canvasPromptLimits?: CanvasPromptLimits
    miniContentSecurity?: boolean
    miniContentEncodingAESKey?: string
  }) => http.post<Record<string, any>>('/billing/admin/features', { features }),
  /** 把投放目录里的 xlsx / ndjson / csv 导进库，不用重启 */
  featuresImport: () => http.post<Record<string, any>>('/billing/admin/features/import', {}),

  // ---------- 客户端版本管理 ----------
  /** 全部版本（含未发布）+ 支持的平台枚举 */
  appVersions: () => http.get<AppVersionResp>('/admin/app-versions'),
  /** 有 id 就改、没有就建；只覆盖请求里给了的字段 */
  saveAppVersion: (input: Record<string, any>) =>
    http.post<AppVersion>('/admin/app-versions', input),
  /**
   * 上传安装包（multipart，字段名 file，上限 512 MB）。
   * 返回的 stored / fileName / fileBytes 要原样带进 saveAppVersion。
   */
  uploadAppPackage(file: File, onProgress?: (percent: number) => void) {
    const form = new FormData()
    form.append('file', file)
    return http.post<{ stored: string; fileName: string; fileBytes: number }>(
      '/admin/app-versions/upload',
      form,
      {
        // 安装包可能几十 MB，默认 120s 不够，且不能自己设 Content-Type（要让浏览器带 boundary）
        timeout: 0,
        onUploadProgress: (e) => {
          if (!onProgress) return
          const total = e.total || 0
          if (total > 0) onProgress(Math.round((e.loaded / total) * 100))
        }
      }
    )
  },
  appVersionAction: (id: string, action: 'publish' | 'unpublish' | 'remove') =>
    http.post<Record<string, any>>('/admin/app-versions/action', { id, action }),

  // ---------- 首页轮播图 ----------
  homeBanners: (platform: BannerPlatform) => http.get<{ banners: HomeBanner[] }>(`/admin/${platform}-banners`),
  saveHomeBanner: (platform: BannerPlatform, input: HomeBanner) =>
    http.post<{ banner: HomeBanner }>(`/admin/${platform}-banners`, input),
  /** multipart 字段名 file，单张不超过 8 MB */
  uploadHomeBanner(platform: BannerPlatform, file: File) {
    const form = new FormData()
    form.append('file', file)
    return http.post<{ url: string; path: string }>(`/admin/${platform}-banners/upload`, form, {
      timeout: 0
    })
  },
  deleteHomeBanner: (platform: BannerPlatform, id: string) =>
    http.post<{ ok: boolean }>(`/admin/${platform}-banners/action`, { id, action: 'remove' }),

  canvasTemplates: (kind: CanvasTemplateKind) =>
    http.get<{ templates: CanvasTemplate[] }>('/admin/canvas-templates', { params: { kind } }),
  saveCanvasTemplate: (input: CanvasTemplate) =>
    http.post<{ template: CanvasTemplate }>('/admin/canvas-templates', input),
  deleteCanvasTemplate: (id: string, kind: CanvasTemplateKind) =>
    http.delete<{ ok: boolean }>(`/admin/canvas-templates/${encodeURIComponent(id)}`, { params: { kind } }),
  uploadCanvasTemplateImage(file: File) {
    const data = new FormData()
    data.append('file', file)
    return http.post<{ path: string; url: string }>('/admin/canvas-templates/upload', data)
  },
  timelineMedia: (kind: TimelineMediaKind) =>
    http.get<{ templates: TimelineMediaItem[] }>('/admin/canvas-templates', { params: { kind } }),
  saveTimelineMedia: (input: TimelineMediaItem) =>
    http.post<{ template: TimelineMediaItem }>('/admin/canvas-templates', input),
  deleteTimelineMedia: (id: string, kind: TimelineMediaKind) =>
    http.delete<{ ok: boolean }>(`/admin/canvas-templates/${encodeURIComponent(id)}`, { params: { kind } }),
  uploadTimelineMedia: (kind: 'image' | 'audio', base64: string) => http.post<{ url: string }>('/upload', { kind, base64 }),

  // ---------- 流水报表 ----------
  /**
   * 收款流水台账 + 趋势图数据。
   * kind：day（日报）/ month（月报）/ detail（明细，series 仍按日给）
   */
  cashflow: (params: {
    days?: number
    kind?: string
    channel?: string
    status?: string
    q?: string
    page?: number
  }) => http.get<Cashflow>('/admin/cashflow', { params }),

  // ---------- 用户协议 / 隐私协议 ----------
  legalDocs: () => http.get<{ docs: LegalDoc[] }>('/admin/legal'),
  saveLegalDoc: (input: { slug: string; title: string; content: string }) =>
    http.post<{ doc: LegalDoc }>('/admin/legal', input)
}

/** 运营后台可编辑的站内法律文本 */
export interface ProviderModelChoice {
  id: string
  resolutions?: string[]
  duration?: number[]
  sizes?: string[]
  qualities?: string[]
  reasoning?: string[]
  maxOutputTokens?: number
  parameterSource?: 'upstream' | 'adapter'
  unsupported?: boolean
  unverified?: boolean
}

export interface LegalDoc {
  slug: string
  title: string
  content: string
  updatedAt: string
  saved: boolean
}

/** 后台「版本管理」的一条版本记录 */
export interface AppVersion {
  id: string
  platform: string
  version: string
  buildNo: number
  channel: string
  fileName: string
  fileBytes: number
  changelog: string
  forceUpdate: boolean
  published: boolean
  downloads: number
  hasFile: boolean
  /** 相对路径（/qianapi/app/download/xxx 或外部直链） */
  downloadPath: string
  /** 绝对地址，后台「复制下载链接」用 */
  downloadUrl: string
  createdAt: string
  updatedAt: string
}

export interface AppVersionResp {
  versions: AppVersion[]
  platforms: string[]
}

/** 流水报表里的一天（或一个月） */
export interface CashflowSeriesRow {
  date: string
  incomeFen: number
  refundFen: number
  netFen: number
  credits: number
  orders: number
  refundCount: number
}

/** 流水台账明细的一行（对应一张订单） */
export interface CashflowLedgerRow {
  id: string
  channel: string
  status: string
  totalFen: number
  refundFen: number
  providerTx: string
  paidAt: string
  createdAt: string
  userId: string
  username: string
  product: string
}

export interface Cashflow {
  days: number
  kind: string
  series: CashflowSeriesRow[]
  monthly: CashflowSeriesRow[]
  totals: {
    incomeFen: number
    refundFen: number
    netFen: number
    credits: number
    orders: number
    avgOrderFen: number
    days: number
  }
  channels: Array<{ channel: string; orders: number; amount: number }>
  rows: CashflowLedgerRow[]
  total: number
  page: number
  pageSize: number
}

export default qf
