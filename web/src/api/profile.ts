import http from '@/api/http'

/** 个人中心 / 作者主页共用的一套展示数据 */
export interface ProfileUser {
  id: string
  username: string
  displayName: string
  avatar: string
  bio: string
  createdAt: string
  /** 脱敏手机号（138****8000），未绑定为空串 */
  phone?: string
  phoneBound?: boolean
  wechatBound?: boolean
}

export interface ProfileStats {
  works: number
  likes: number
  followers: number
  following: number
}

export interface ProfilePayload {
  user: ProfileUser
  stats: ProfileStats
  mine?: boolean
  following?: boolean
}

/** GET /profile —— 自己的资料 + 统计（含已撤下作品） */
export async function getProfile() {
  const { data } = await http.get<ProfilePayload>('/profile')
  return data
}

/** GET /users/:id —— 别人的公开主页 */
export async function getUser(id: string) {
  const { data } = await http.get<ProfilePayload>(`/users/${id}`)
  return data
}

/**
 * PATCH /auth/profile —— 三个字段都是可选的。
 * 传空串表示「清空头像/简介」，所以不能用 undefined 代表清空。
 */
export async function updateProfile(patch: { displayName?: string; bio?: string; avatar?: string }) {
  const { data } = await http.patch<{ id: string; username: string; displayName: string; avatar: string; bio: string }>(
    '/auth/profile',
    patch,
  )
  return data
}

/** POST /users/:id/follow —— 幂等切换 */
export async function toggleFollow(userId: string) {
  const { data } = await http.post<{ following: boolean; followers: number }>(`/users/${userId}/follow`)
  return data
}
