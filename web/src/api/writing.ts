import http from '@/api/http'
import type { Chapter, Template } from '@/utils/story-core'

/** 小说摘要（列表项） */
export interface BookSummary {
  id: string
  title: string
  sourceName: string
  revision: number
  archived: boolean
  updatedAt: string
  chapterCount: number
  characters: number
}

/** 完整小说 */
export interface Book {
  id: string
  title: string
  sourceName: string
  chapters: Chapter[]
  revision: number
  archived: boolean
  createdAt: string
  updatedAt: string
}

export interface HistoryRow {
  version: number
  created_at: string
}

// ---------- 小说库 ----------

export async function listBooks() {
  const { data } = await http.get<BookSummary[]>('/writing/books')
  return data
}

export async function createBook(body: Record<string, unknown>) {
  const { data } = await http.post<Book>('/writing/books', body)
  return data
}

export async function getBook(id: string) {
  const { data } = await http.get<Book>(`/writing/books/${id}`)
  return data
}

export async function patchBook(id: string, body: Record<string, unknown>) {
  const { data } = await http.patch<Book>(`/writing/books/${id}`, body)
  return data
}

export async function bookProject(id: string, body: Record<string, unknown>) {
  const { data } = await http.post<{ id: string }>(`/writing/books/${id}/project`, body)
  return data
}

// ---------- 创作模板 ----------

export async function listTemplates() {
  const { data } = await http.get<Template[]>('/writing/templates')
  return data
}

export async function createTemplate(body: Record<string, unknown>) {
  const { data } = await http.post<Template>('/writing/templates', body)
  return data
}

export async function getTemplate(id: string) {
  const { data } = await http.get<Template>(`/writing/templates/${id}`)
  return data
}

export async function patchTemplate(id: string, body: Record<string, unknown>) {
  const { data } = await http.patch<Template>(`/writing/templates/${id}`, body)
  return data
}

// ---------- 修订历史 ----------

export async function listHistory(kind: 'books' | 'templates', id: string) {
  const { data } = await http.get<HistoryRow[]>(`/writing/${kind}/${id}/history`)
  return data
}

export async function restoreResource(kind: 'books' | 'templates', id: string, body: Record<string, unknown>) {
  const { data } = await http.post<{ ok: boolean }>(`/writing/${kind}/${id}/restore`, body)
  return data
}
