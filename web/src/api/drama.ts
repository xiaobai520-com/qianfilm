import http from './http'

/**
 * 短剧模块（红果短剧数据源）。
 *
 * 后端做了一层代理（/qianapi/dramas/*），前端不直连第三方：
 *   - play 返回的直链带 2 小时限时令牌，交给后端每次现取更稳；
 *   - 上游换域名/加签名只改后端 env，不用重发前端包。
 *
 * 字段是后端 camelCase 化之前的**上游原名**（snake_case），
 * 因为后端就是把上游 JSON 结构体原样转发，没有再做一层 DTO。
 * 改字段名要连同 server/internal/drama/client.go 一起改。
 */

/** 分类节点。children 只有顶级节点才有（子级是空数组）。 */
export interface DramaCategory {
  slug: string
  name: string
  url: string
  children: DramaCategory[]
}

/** 扁平分类项，后端顺手拍平好给筛选栏用。 */
export interface DramaCategoryFlat {
  slug: string
  name: string
  level: 1 | 2
  parent?: string
}

/** 列表项 / 排行项。排行榜独有字段在列表接口里恒为 null。 */
export interface DramaSeries {
  series_id: string
  name: string
  cover: string
  url: string
  tags: string[]
  intro: string
  /** 仅排行榜有值 */
  rank: number | null
  heat: string | null
  score: string | null
  favorite: string | null
  like: string | null
}

export interface DramaPagination {
  current: number
  total: number
}

export interface DramaListPage {
  category: string
  keyword: string
  page: number
  results: DramaSeries[]
  pagination: DramaPagination
}

export interface DramaRankPage {
  type: string
  page: number
  total_page: number
  results: DramaSeries[]
}

/** source: origin = 上游直链（多为 360p）；stream = 网页直出（可 1080p）。 */
export interface DramaEpisode {
  ep: number
  episode_id: string
  playable: boolean
  source: string
}

export interface DramaDetail {
  series_id: string
  name: string
  cover: string
  intro: string
  tags: string[]
  episode_cnt: number
  playable_cnt: number
  listed_cnt: number
  episodes: DramaEpisode[]
}

export interface DramaPlayInfo {
  series_id: string
  ep: number
  playable: boolean
  source: string
  /** 限时直链（默认 2 小时有效），不要长期缓存 */
  url: string
  url_type?: string
  quality?: number
  codec?: string
  ready?: boolean
  stream_mode?: string
  episode_id?: string
  duration?: number
  width?: number
  height?: number
  poster?: string
}

/** 排行榜类型。值是上游认的短名，后端再转成 hot-drama 这类完整枚举。 */
export type DramaRankType = 'hot' | 'real' | 'ai' | 'comic'

/**
 * 排行榜入口。label 一律带「榜」字 —— 下方分类区有同名的「真人剧 / 漫剧」，
 * 两处只差一个后缀时用户分不清点哪个。
 */
export const RANK_TABS: { key: DramaRankType; label: string }[] = [
  { key: 'hot', label: '全站热榜' },
  { key: 'real', label: '真人剧榜' },
  { key: 'ai', label: 'AI 短剧榜' },
  { key: 'comic', label: '漫剧榜' },
]

export const dramaApi = {
  async categories(): Promise<{ categories: DramaCategory[]; flat: DramaCategoryFlat[] }> {
    const { data } = await http.get('/dramas/categories')
    return data
  },

  async rank(type: DramaRankType, page = 1): Promise<DramaRankPage> {
    const { data } = await http.get('/dramas/rank', { params: { type, page } })
    return data
  },

  async list(category: string, page = 1): Promise<DramaListPage> {
    const { data } = await http.get('/dramas/list', { params: { category, page } })
    return data
  },

  async search(keyword: string, page = 1): Promise<DramaListPage> {
    const { data } = await http.get('/dramas/search', { params: { keyword, page } })
    return data
  },

  async detail(seriesId: string): Promise<DramaDetail> {
    const { data } = await http.get(`/dramas/detail/${encodeURIComponent(seriesId)}`)
    return data
  },

  /**
   * 取某一集的播放直链。
   *
   * **默认不传 q / codec / mode** —— 这是实测结论，不是省事：
   * 上游一旦收到这些参数就会改走「先转码成文件再出流」路径，返回 ready:false，
   * 且那个文件迟迟不就绪；完全不传时上游直接回 ready:true 的 1080p 直链（秒开）。
   * 只有在明确需要限制画质或换编码时才传。
   */
  async play(
    seriesId: string,
    ep: number,
    opts: { q?: number; codec?: 'h264' | 'hevc'; mode?: 'file' | 'pipe' } = {},
  ): Promise<DramaPlayInfo> {
    const params: Record<string, string | number> = { series_id: seriesId, ep }
    if (opts.q) params.q = opts.q
    if (opts.codec) params.codec = opts.codec
    if (opts.mode) params.mode = opts.mode
    const { data } = await http.get('/dramas/play', { params })
    return data
  },
}