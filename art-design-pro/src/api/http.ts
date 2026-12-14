/**
 * 千影后端 HTTP 客户端
 *
 * 与创作端 web/src/api/http.ts 完全同一套协议：
 *   - baseURL 固定 /qianapi（生产由 nginx 反代，开发由 vite proxy 转发）
 *   - 会话用 HttpOnly Cookie，必须 withCredentials
 *   - 写请求要带 X-CSRF-Token（登录/会话接口下发的 csrf）
 *   - 错误体统一是 { error: "中文提示" }
 */
import axios, { AxiosError, type AxiosInstance } from 'axios'

/** 生产挂到 /admin-pro/ 时也必须打到同源的 /qianapi，所以写死绝对路径 */
export const API_BASE = '/qianapi'

let csrfToken = ''

export function setCsrfToken(token: string) {
  csrfToken = token
}

export function getCsrfToken() {
  return csrfToken
}

let onUnauthorized: (() => void) | null = null

/** 401 时由 main.ts 注册的回调踢回登录页 */
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn
}

export class ApiError extends Error {
  status?: number
  constructor(message: string, status?: number) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

const http: AxiosInstance = axios.create({
  baseURL: API_BASE,
  timeout: 120_000,
  withCredentials: true
})

http.interceptors.request.use((config) => {
  const method = (config.method || 'get').toUpperCase()
  if (csrfToken && !['GET', 'HEAD', 'OPTIONS'].includes(method)) {
    config.headers.set('X-CSRF-Token', csrfToken)
  }
  return config
})

http.interceptors.response.use(
  (res) => res,
  (err: AxiosError<{ error?: string }>) => {
    const status = err.response?.status
    const fallback =
      status === 403
        ? '请求被拒绝：当前页面来源未被后端放行（CORS）'
        : status === 404
          ? '后台接口不存在（HTTP 404），请确认前后端已更新到同一版本'
          : status && status >= 500
            ? `后台服务返回 HTTP ${status}，请检查后端和代理`
            : status
              ? `后台请求失败（HTTP ${status}）`
              : err.code === 'ECONNABORTED'
                ? '请求超时，请稍后重试'
                : '无法连接后台服务，请检查网络或代理'
    const message = err.response?.data?.error || fallback

    if (status === 401 && onUnauthorized) onUnauthorized()
    return Promise.reject(new ApiError(message, status))
  }
)

export default http
