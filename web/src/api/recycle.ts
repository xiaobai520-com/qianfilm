import http from './http'

/** 回收站条目类型：分段 / 镜头 / 视频 / 分镜图 */
export type RecycleKind = 'segment' | 'shot' | 'video' | 'image'
export type CanvasRecycleKind = 'canvas_video' | 'canvas_image'

/**
 * 回收站条目。后端在 worker 写回生成结果时自动产生：
 * 「重新识别」把旧镜头整批换掉、或者新的视频/分镜图覆盖旧的，都会先把旧的存一份。
 */
export interface RecycleItem<Kind = RecycleKind> {
  id: string
  projectId: string
  projectTitle: string
  episodeId: string
  episodeTitle: string
  kind: Kind
  /** 展示名：分段 1 / 分段 2 的镜头 / 镜头视频 / 分镜图 */
  label: string
  /** 条目里的镜头个数 */
  size: number
  shotId: string
  mediaUrl: string
  createdAt: string
  expiresAt: string
  /** 剩余天数（后端按 60 天保留期算好，前端不重复算时区） */
  daysLeft: number
}

export interface RecycleList<Kind = RecycleKind> {
  items: RecycleItem<Kind>[]
  total: number
  /** 保留期（天），正常是 60；由后端下发，避免前后端写死两份 */
  retentionDays: number
}

export async function listRecycle(params: { projectId?: string; kind?: string } = {}): Promise<RecycleList> {
  const { data } = await http.get<RecycleList>('/recycle', { params })
  return data
}

/**
 * 恢复。支持一次恢复多条：同一段被拆成多条记录时，分两次请求会把镜头插到错误位置。
 */
export async function restoreRecycle(ids: string[]): Promise<{ ok: boolean; restored: number }> {
  const { data } = await http.post(`/recycle/${encodeURIComponent(ids[0])}/restore`, { ids })
  return data
}

export async function deleteRecycle(id: string): Promise<void> {
  await http.delete(`/recycle/${encodeURIComponent(id)}`)
}

export async function clearRecycle(): Promise<{ ok: boolean; deleted: number }> {
  const { data } = await http.delete('/recycle')
  return data
}
