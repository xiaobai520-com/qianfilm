// 匿名访问客户端安装包的公开接口。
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
  /** 绝对下载地址 */
  downloadUrl: string
  createdAt: string
  updatedAt: string
}

export interface AppLatestResp {
  platform: string
  latest: AppVersion | null
  versions: AppVersion[]
  platforms: string[]
}

export const PLATFORM_LABELS: Record<string, string> = {
  android: '安卓',
  ios: 'iOS',
  windows: 'Windows',
  macos: 'macOS',
  harmony: '鸿蒙',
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

export function getLatestApp(platform: string) {
  return http.get<AppLatestResp>('/app/latest', { params: { platform } })
}
