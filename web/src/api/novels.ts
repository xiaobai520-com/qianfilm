import http from '@/api/http'

/**
 * 外部书目（追书神器 10 万本）。
 *
 * 与「我的小说库」(`/writing/books`) 的区别：
 *   - 这里是**只读书目**，没有正文，用于找选题；
 *   - 选中后要改编，得先拿到原文 TXT 再走小说库的「导入」流程。
 */
export interface CatalogBook {
  id: string
  title: string
  author: string
  protagonist: string
  category: string
  catSlug: string
  wordCountWan: number
  status: string
  intro: string
  lastChapter: string
  updated: string
  cover: string
  sourceUrl: string
}

export interface CatalogList {
  books: CatalogBook[]
  total: number
  page: number
  limit: number
  pages: number
}

export interface CatalogCategory {
  slug: string
  name: string
  count: number
  sortOrder: number
}

export interface CatalogStats {
  total: number
  finished: number
  ongoing: number
  totalWordWan: number
  authors: number
}

/**
 * 章节正文（后端解析源站 /read/<id>/pN.html 的 HTML 得到，不透传 HTML）。
 *
 * 导航只给 index：源站没有完整目录页，章节页尾只带「下一章」，
 * 所以翻页统一用「当前 index ± 1」，后端负责把 URL 补全。
 */
export interface CatalogChapter {
  bookId: string
  index: number
  title: string
  bookTitle: string
  author: string
  category: string
  role: string
  paras: string[]
  wordCount: number
  hasPrev: boolean
  hasNext: boolean
  prevIndex: number
  nextIndex: number
  prevUrl: string
  nextUrl: string
  nextTitle: string
  sourceUrl: string
}

export interface CatalogQuery {
  page?: number
  limit?: number
  cat?: string
  status?: string
  sort?: string
  q?: string
}

export async function listCatalog(params: CatalogQuery = {}) {
  const { data } = await http.get<CatalogList>('/novels/catalog', { params })
  return data
}

export async function getCatalogBook(id: string) {
  const { data } = await http.get<CatalogBook>(`/novels/catalog/${id}`)
  return data
}

export async function catalogCategories() {
  const { data } = await http.get<{ categories: CatalogCategory[] }>('/novels/catalog/meta/categories')
  return data.categories
}

export async function catalogStats() {
  const { data } = await http.get<CatalogStats>('/novels/catalog/meta/stats')
  return data
}

/**
 * 拉取一章正文。
 *
 * 后端是「现抓现解析」：源站正常 1~3 秒，第一次点开某一章会有这个延迟，
 * 所以前端一定要显示加载态，不能当成即时接口。
 */
export async function getCatalogChapter(id: string, n = 1) {
  const { data } = await http.get<CatalogChapter>(`/novels/catalog/${id}/chapter`, {
    params: { n },
    // 章节内容不会变（已完结的书）或只在更新后变，短缓存即可，
    // 但翻页要能立刻看到新内容，所以不设 timeout 之外的额外处理。
  })
  return data
}

/**
 * 书目封面的兜底代理地址。
 *
 * 为什么不是「一律走代理」：代理和 API 在同一个 host 上，浏览器对 HTTP/1.1
 * 单 host 只开 6 个连接，24 张封面同时回源会把列表/搜索/翻页请求堵在队列里
 * （实测点「翻页」后 2 秒还停在「加载中…」）。所以正常情况直连源站图床
 * （独立 host，独立连接池），只有直连失败时才来兜底。
 *
 * 源站图床（img22.ixdzs.com）会间歇性回「200 + 0 字节」，实测 24 张里掉 4 张；
 * 代理负责回源一次、校验确实是图片后落盘缓存，失败再 302 回源站。
 */
export function coverProxySrc(cover: string): string {
  if (!cover) return ''
  return `/qianapi/novels/catalog/cover?u=${encodeURIComponent(cover)}`
}
