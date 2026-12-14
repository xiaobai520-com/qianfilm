import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import http, { setCsrfToken, ApiClientError } from '@/api/http'
import type { CurrentUser, SessionResponse, LoginResponse } from '@/types'

export interface SmsChallengeAnswer {
  id: string
  offset: number
}

export const useAuthStore = defineStore('auth', () => {
  const user = ref<CurrentUser | null>(null)
  const csrfToken = ref<string>('')
  const loading = ref(false)
  const initialized = ref(false)
  const lastError = ref<string>('')
  // 对应原版 cloud-session.js 的 flags：guestEnabled/registrationEnabled
  const guestEnabled = ref(false)
  const registrationEnabled = ref(true)
  const bonnieApiEnabled = ref(false)

  const isLoggedIn = computed(() => user.value !== null)
  const isAdmin = computed(() => !!user.value?.isAdmin)

  function applySession(session: SessionResponse) {
    user.value = session.user ?? null
    if (session.csrf) {
      csrfToken.value = session.csrf
      setCsrfToken(session.csrf)
    }
    // 原版 acceptSession：guestEnabled===true 才开，registrationEnabled!==false 才开
    guestEnabled.value = session.guestEnabled === true
    registrationEnabled.value = session.registrationEnabled !== false
    bonnieApiEnabled.value = session.bonnieApiEnabled === true
  }

  async function sendBonniePhoneCode(phone: string, challenge: SmsChallengeAnswer) {
    lastError.value = ''
    try {
      const { data } = await http.post<{ ok: boolean; retryAfter: number; legacyLinkRequired?: boolean }>('/auth/bonnie/phone/code', { phone, challenge })
      return { retryAfter: data.retryAfter || 60, legacyLinkRequired: data.legacyLinkRequired === true }
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : 'Bonnie 验证码发送失败'
      throw err
    }
  }

  async function loginWithBonnie(input: { phone: string; code?: string; password?: string; operationId?: string }) {
    loading.value = true
    lastError.value = ''
    try {
      const { data } = await http.post<LoginResponse>('/auth/bonnie/login', input)
      applySession(data)
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : 'Bonnie 登录失败'
      throw err
    } finally {
      loading.value = false
    }
  }

  /** 建立/刷新会话。后端即使未登录也会返回 200 + user:null。 */
  async function loadSession() {
    loading.value = true
    lastError.value = ''
    try {
      // 后端路由挂在 /api/auth/session 下（router.go:74），
      // 这里少写一段会拿到 404，被当成"连接失败"，表现就是永远停在登录页。
      const { data } = await http.get<SessionResponse>('/auth/session')
      applySession(data)
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '无法连接服务端'
      throw err
    } finally {
      loading.value = false
      initialized.value = true
    }
  }

  async function login(username: string, password: string) {
    loading.value = true
    lastError.value = ''
    try {
      const { data } = await http.post<LoginResponse>('/auth/login', { username, password })
      // 原版统一 acceptSession：csrf + user + flags 一次接管
      applySession(data)
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '登录失败'
      throw err
    } finally {
      loading.value = false
    }
  }

  async function register(username: string, password: string, displayName?: string, inviteCode?: string) {
    loading.value = true
    lastError.value = ''
    try {
      // 后端 register 已签发会话并回传 csrf + user，这里直接接管，不再二次 login
      const { data } = await http.post<LoginResponse>('/auth/register', {
        username,
        password,
        displayName: displayName || undefined,
        inviteCode: inviteCode || undefined,
      })
      applySession(data)
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '注册失败'
      throw err
    } finally {
      loading.value = false
    }
  }

  async function logout() {
    loading.value = true
    try {
      await http.post('/auth/logout')
    } catch {
      // 登出失败也要清本地状态
    } finally {
      user.value = null
      csrfToken.value = ''
      setCsrfToken('')
      loading.value = false
    }
    await loadSession().catch(() => undefined)
  }

  /** guest 一键体验，对应原版 POST /auth/guest（已登录时后端原样返回当前会话）。 */
  async function guest() {
    loading.value = true
    lastError.value = ''
    try {
      const { data } = await http.post<LoginResponse>('/auth/guest', {})
      applySession(data)
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '进入体验空间失败'
      throw err
    } finally {
      loading.value = false
    }
  }

  /** 激活码激活新账号，对应原版 POST /auth/activate。登录页已不展示入口，保留方法供后台/脚本用。 */
  async function activate(username: string, token: string, password: string, displayName?: string) {
    loading.value = true
    lastError.value = ''
    try {
      const { data } = await http.post<LoginResponse>('/auth/activate', {
        username,
        token,
        password,
        displayName: displayName || undefined,
      })
      applySession(data)
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '账号无法激活，请联系管理员'
      throw err
    } finally {
      loading.value = false
    }
  }

  /** 一次性授权码重置密码，对应原版 POST /auth/reset-password。 */
  async function resetPassword(username: string, token: string, password: string) {
    loading.value = true
    lastError.value = ''
    try {
      const { data } = await http.post<LoginResponse>('/auth/reset-password', {
        username,
        token,
        password,
      })
      applySession(data)
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '账号不可用'
      throw err
    } finally {
      loading.value = false
    }
  }

  // ---- 手机号登录体系 ----
  //
  // 普通登录由后端决定验证码用途；显式注册和补绑手机号分别传入用途。

  /** 发送短信验证码。返回冷却秒数与服务端算出的用途（register / login / bind）。 */
  async function sendPhoneCode(phone: string, purpose: 'register' | 'bind', challenge: SmsChallengeAnswer) {
    lastError.value = ''
    try {
      const { data } = await http.post<{ ok: boolean; retryAfter: number; purpose: 'register' | 'login' | 'bind' }>(
        '/auth/phone/code',
        { phone, purpose, challenge },
      )
      return data
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '验证码发送失败'
      throw err
    }
  }

  /** 手机号 + 验证码 + 密码注册（注册即登录）。 */
  async function registerWithPhone(phone: string, code: string, password: string, displayName?: string, inviteCode?: string, operationId?: string) {
    loading.value = true
    lastError.value = ''
    try {
      const { data } = await http.post<LoginResponse>('/auth/register-phone', {
        phone,
        code,
        password,
        displayName: displayName || undefined,
        inviteCode: inviteCode || undefined,
        operationId,
      })
      applySession(data)
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '注册失败'
      throw err
    } finally {
      loading.value = false
    }
  }

  /** 手机号 + 验证码登录（免密码）。 */
  async function loginWithPhone(phone: string, code: string) {
    loading.value = true
    lastError.value = ''
    try {
      const { data } = await http.post<LoginResponse>('/auth/login-phone', { phone, code })
      applySession(data)
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '登录失败'
      throw err
    } finally {
      loading.value = false
    }
  }

  /** 已登录账号绑定/换绑手机号，成功后刷新会话（导航栏要显示新号）。 */
  async function bindPhone(phone: string, code: string) {
    lastError.value = ''
    try {
      const { data } = await http.post<{ user: CurrentUser }>('/auth/bind-phone', { phone, code })
      if (user.value) user.value = { ...user.value, ...data.user }
      return data.user
    } catch (err) {
      lastError.value = err instanceof ApiClientError ? err.message : '绑定失败'
      throw err
    }
  }

  function clear() {
    user.value = null
    csrfToken.value = ''
    setCsrfToken('')
  }

  return {
    user,
    csrfToken,
    loading,
    initialized,
    lastError,
    guestEnabled,
    registrationEnabled,
    bonnieApiEnabled,
    sendBonniePhoneCode,
    loginWithBonnie,
    isLoggedIn,
    isAdmin,
    loadSession,
    login,
    register,
    guest,
    activate,
    resetPassword,
    sendPhoneCode,
    registerWithPhone,
    loginWithPhone,
    bindPhone,
    logout,
    clear,
  }
})
