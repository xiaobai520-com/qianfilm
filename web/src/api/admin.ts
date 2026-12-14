// 管理后台新增的两块：客户端版本管理 + 流水报表。
//
// 与 billing.ts 分开放：那个文件已经 130 行、全是账务/推广/团队，
// 版本发布和流水报表跟账务生命周期无关，单独一个文件更好找。
import http from '@/api/http'

/** 一个客户端版本（安卓 APK / 桌面端安装包 / 外部直链）。 */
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
  /** 是否有本地存储的安装包（false 表示走外部直链） */
  hasFile: boolean
  /** 相对下载路径，站内直接用 */
  downloadPath: string
  /** 绝对下载地址，后台「复制链接」用 */
  downloadUrl: string
  createdAt: string
  updatedAt: string
}

export interface AppVersionResp {
  versions: AppVersion[]
  platforms: string[]
}

export interface AppLatestResp {
  platform: string
  latest: AppVersion | null
  versions: AppVersion[]
  platforms: string[]
}

/** 一次上传的返回：把这三个字段原样回传给 saveAppVersion 即可挂到版本上。 */
export interface AppUploadResult {
  stored: string
  fileName: string
  fileBytes: number
}

/** 流水趋势的一行（一天或一个月）。 */
export interface CashflowSeries {
  date: string
  incomeFen: number
  refundFen: number
  netFen: number
  credits: number
  orders: number
  refundCount: number
}

export interface CashflowRow {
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
  kind: 'day' | 'month' | 'detail'
  series: CashflowSeries[]
  monthly: CashflowSeries[]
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
  rows: CashflowRow[]
  total: number
  page: number
  pageSize: number
}

export const PLATFORM_LABELS: Record<string, string> = {
  android: '安卓',
  ios: 'iOS',
  windows: 'Windows',
  macos: 'macOS',
  harmony: '鸿蒙',
}

export const CHANNEL_LABELS: Record<string, string> = {
  stable: '正式版',
  beta: '公测版',
}

/** 字节数转人读格式（安装包大小展示用）。 */
export function formatBytes(n: number): string {
  if (!n || n <= 0) return '—'
  const units = ['B', 'KB', 'MB', 'GB']
  let v = n
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(v >= 100 || i === 0 ? 0 : 1)} ${units[i]}`
}

export const adminApi = {
  // —— 客户端版本管理 ——
  appVersions: () => http.get<AppVersionResp>('/admin/app-versions'),
  saveAppVersion: (input: Record<string, any>) => http.post<AppVersion>('/admin/app-versions', input),
  appVersionAction: (id: string, action: 'publish' | 'unpublish' | 'remove') =>
    http.post<Record<string, any>>('/admin/app-versions/action', { id, action }),
  /**
   * 上传安装包（multipart）。
   *
   * 不复用全局 /upload：那个接口是 base64 JSON、限 16 MB、只收图片/视频/音频，
   * 安卓包必然超限。这里单独走 multipart，并且关掉 axios 的 120s 超时
   * （手机网络传 80 MB 很容易超）。
   */
  uploadAppPackage(file: File, onProgress?: (percent: number) => void) {
    const fd = new FormData()
    fd.append('file', file)
    return http.post<AppUploadResult>('/admin/app-versions/upload', fd, {
      timeout: 0,
      onUploadProgress: (e) => {
        if (!onProgress) return
        const total = e.total || file.size
        if (total > 0) onProgress(Math.min(100, Math.round((e.loaded / total) * 100)))
      },
    })
  },

  // —— 流水报表 ——
  cashflow: (params: {
    days?: number
    kind?: string
    channel?: string
    status?: string
    q?: string
    page?: number
  }) => http.get<Cashflow>('/admin/cashflow', { params }),

  // —— 客户端下载页（匿名可访问）——
  appLatest: (platform = 'android') => http.get<AppLatestResp>('/app/latest', { params: { platform } }),
}
