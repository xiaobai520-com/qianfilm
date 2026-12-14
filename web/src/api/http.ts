import axios, { AxiosError, type AxiosInstance } from 'axios'
import type { ApiError } from '@/types'
import { useAuthStore } from '@/stores/auth'

// CSRF token 保存在这里，由 auth store 在登录/恢复会话时写入。
// 后端对除 GET/HEAD/OPTIONS 外的所有请求校验 X-CSRF-Token，
// 与原项目的 assertWrite 行为一致。
let csrfToken = ''

export function setCsrfToken(token: string) {
  csrfToken = token
}

export function getCsrfToken() {
  return csrfToken
}

const http: AxiosInstance = axios.create({
  baseURL: '/qianapi',
  timeout: 120_000,
  // 会话基于 HttpOnly Cookie，必须允许携带凭据
  withCredentials: true,
})

http.interceptors.request.use((config) => {
  const method = (config.method || 'get').toUpperCase()
  if (csrfToken && !['GET', 'HEAD', 'OPTIONS'].includes(method)) {
    config.headers.set('X-CSRF-Token', csrfToken)
  }
  // 工作空间上下文（对应原 cloud-session.js 的 x-qianfilm-workspace 请求头）：
  // 切换到团队工作区后，钱包/订单/积分归属团队用户。
  try {
    const auth = useAuthStore()
    const space = sessionStorage.getItem('qianfilm-space-' + (auth.user?.id || ''))
    if (space) config.headers.set('X-Qianfilm-Workspace', space)
  } catch {
    /* ignore */
  }
  return config
})

// 统一错误处理：后端所有错误体都是 { error: "中文提示" }，
// 这里转成可直接展示的字符串，避免每个调用点都写一遍 if (!res.ok)。
//
// 后端没给 error 字段时（典型：rs/cors 拒绝来源，返回 403 + **空 body**），
// 必须按状态码回落一句能定位的话。历史上这里一律回落「网络异常，请检查连接」，
// 于是「站点域名不在 ALLOWED_ORIGINS 白名单」这种配置问题会被显示成网络故障，
// 排查方向直接跑偏（2026-11-16 资产弹窗保存失败就是这么被误判的）。
function fallbackMessage(status?: number, code?: string): string {
  if (status === 403) {
    return '请求被服务器拒绝（403）。若刚改过域名，请确认该站点来源已加入 ALLOWED_ORIGINS 白名单'
  }
  if (status === 404) {
    return '接口不存在（404），请确认前后端版本一致'
  }
  if (status && status >= 500) {
    return `服务器异常（HTTP ${status}），请稍后重试`
  }
  if (status) {
    return `请求失败（HTTP ${status}），请稍后重试`
  }
  return code === 'ECONNABORTED' ? '请求超时，请稍后重试' : '网络异常，请检查连接'
}

let onUnauthorized: (() => void) | null = null
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn
}

export function notifyUnauthorized() {
  onUnauthorized?.()
}

http.interceptors.response.use(
  (res) => res,
  (err: AxiosError<ApiError>) => {
    const status = err.response?.status
    const message = err.response?.data?.error || fallbackMessage(status, err.code)
    // 后端（包含参考项目节点插件依赖的接口）会在 data.code 里放 POSIX 风格错误码，
    // 例如 ENOENT / EEXIST。节点靠它区分「文件不存在」和真故障，必须原样带到 Error 上，
    // 否则调用方只能靠 HTTP 状态猜，409 和 404 的语义会被拉平。
    const code = err.response?.data?.data?.code

    if (status === 401) notifyUnauthorized()
    return Promise.reject(new ApiClientError(message, status, code, err.response?.data))
  },
)

export class ApiClientError extends Error {
  status?: number
  /** 后端 data.code（ENOENT / EEXIST / ENOTDIR …）。 */
  code?: string
  /** 后端错误信封本体。节点插件按 error.response.data.data.code 判定，这里补齐这两层。 */
  data?: ApiError
  /**
   * 兼容参考项目节点插件的读法：
   * error.response.data.data.code / error.response.status。
   * 节点里大量 `.catch(error => { if (error.response?.data?.data?.code !== "EEXIST") throw error })`
   * 就是靠这个形状，缺了它 mkdir 幂等、会话文件缺省都会变成真错误弹窗。
   */
  response?: { status?: number; data?: ApiError }
  constructor(message: string, status?: number, code?: string, data?: ApiError) {
    super(message)
    this.name = 'ApiClientError'
    this.status = status
    this.code = code
    this.data = data
    if (data) this.response = { status, data }
  }
}

export default http
