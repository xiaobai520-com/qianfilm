import http from '@/api/http'
import type { Project } from '@/types'

/** 广场作品：项目某一集的成片被公开后的一条记录 */
export interface GalleryWork {
  id: string
  ownerId: string
  ownerName: string
  /** 作者头像，空串表示用昵称首字 */
  ownerAvatar?: string
  projectId: string
  creationMode?: 'whole' | 'episodic' | 'canvas'
  canvasNodeCount?: number
  episodeId: string
  title: string
  description: string
  script?: string
  scriptPublished?: boolean
  cover: string
  video: string
  duration: number
  ratio: string
  visibility: 'public' | 'private'
  likeCount: number
  commentCount: number
  liked: boolean
  mine: boolean
  /** 当前用户是否关注了作者（自己恒为 false） */
  authorFollowed?: boolean
  createdAt: string
  updatedAt: string
}

export interface GalleryComment {
  id: string
  workId: string
  ownerId: string
  ownerName: string
  content: string
  mine: boolean
  createdAt: string
}

export interface PublishInput {
  projectId: string
  episodeId: string
  title: string
  description?: string
  shareScript?: boolean
  cover?: string
  video: string
  duration?: number
  ratio?: string
  visibility: 'public' | 'private'
}

export async function listGallery(
  params: { scope?: 'all' | 'mine' | 'following'; page?: number; limit?: number; sort?: 'popular'; q?: string; includeCreationMode?: 1; includeCanvases?: 1 } = {},
  signal?: AbortSignal,
) {
  const { data } = await http.get<{ items: GalleryWork[]; total: number; page: number; limit: number }>(
    '/gallery',
    { params, signal },
  )
  return data
}

/** 导出面板用：查这一集有没有公开过（没有返回 null，不是错误） */
export async function lookupWork(projectId: string, episodeId: string) {
  const { data } = await http.get<{ work: GalleryWork | null }>('/gallery/lookup', {
    params: { projectId, episodeId },
  })
  return data.work
}

export async function getWork(id: string) {
  const { data } = await http.get<{ work: GalleryWork }>(`/gallery/works/${id}`)
  return data.work
}

export async function publishWork(body: PublishInput) {
  const { data } = await http.post<{ work: GalleryWork }>('/gallery/works', body)
  return data.work
}

export async function lookupCanvasPublication(projectId: string) {
  const { data } = await http.get<{ work: GalleryWork | null }>('/gallery/lookup', { params: { projectId, kind: 'canvas' } })
  return data.work
}

export async function publishCanvas(projectId: string, revision: number, media: { cover: string; video: string }) {
  const { data } = await http.post<{ work: GalleryWork }>(`/projects/${encodeURIComponent(projectId)}/publish-canvas`, { revision, ...media })
  return data.work
}

export async function copyCanvasWork(workId: string) {
  const { data } = await http.post<Project>(`/gallery/works/${encodeURIComponent(workId)}/copy-canvas`)
  return data
}

export async function setVisibility(id: string, visibility: 'public' | 'private') {
  const { data } = await http.post<{ work: GalleryWork }>(`/gallery/works/${id}/visibility`, { visibility })
  return data.work
}

export async function removeWork(id: string) {
  await http.post(`/gallery/works/${id}/remove`)
}

export async function listComments(workId: string) {
  const { data } = await http.get<{ items: GalleryComment[] }>(`/gallery/works/${workId}/comments`)
  return data.items
}

export async function addComment(workId: string, content: string) {
  const { data } = await http.post<{ comment: GalleryComment }>(`/gallery/works/${workId}/comments`, { content })
  return data.comment
}

export async function removeComment(commentId: string) {
  await http.post(`/gallery/comments/${commentId}/remove`)
}

export async function toggleLike(workId: string) {
  const { data } = await http.post<{ liked: boolean; likeCount: number }>(`/gallery/works/${workId}/like`)
  return data
}
