/**
 * 镜头相关的纯计算逻辑，逐个移植自原项目：
 *   segmentGroups   ← segment-core.js
 *   timeline        ← timeline-core.js compositionTimeline()
 *   resolvedAssetIds← shot-assets-core.js
 *   stagingStatus   ← staging-core.js（判据已改，见函数注释）
 *
 * 这些函数直接决定渲染出来的结构和文本，默认要与原实现逐行等价，
 * 任何「顺手优化」都会表现为页面 diff。
 *
 * **唯一一处有意偏离**：stagingStatus 不再比对 staging.text ——
 * 后端从来没写过 text，且两端快照公式不兼容，照原判据线上 100% 误报。
 * 改动的理由与实测数据都写在函数注释里，别照原版改回去。
 */
import type { Asset, Appearance, Cue, Episode, Project, Shot, Staging, StagingEntry } from '@/types'

/** 浮点保留三位，对应原项目的 round() */
const round = (n: number) => Math.round(n * 1000) / 1000

/** round 的具名导出（出场安排换算时间用） */
export const round3 = round

function fitInterval(start: number, end: number, duration: number, scale = 1) {
  const scaled = (value: number) => scale === 1 ? Number(value) || 0 : round3((Number(value) || 0) * scale)
  start = Math.max(0, Math.min(duration, scaled(start)))
  end = Math.max(0, Math.min(duration, scaled(end)))
  if (end <= start) {
    end = Math.min(duration, start + 0.1)
    if (end === start) start = Math.max(0, end - 0.1)
  }
  return { start, end }
}

/** Move route points with the appearance interval, preserving their order and coordinates. */
export function retimeStagingEntry(entry: StagingEntry, start: number, end: number, duration: number): StagingEntry {
  const interval = fitInterval(start, end, duration)
  const span = entry.end - entry.start
  const unchanged = entry.start === interval.start && entry.end === interval.end
  function retimePath(points: StagingEntry['path']) {
    const path: NonNullable<StagingEntry['path']> = []
    for (const point of points ?? []) {
      if (!Number.isFinite(point.time)) continue
      const progress = Math.max(0, Math.min(1, (point.time - entry.start) / span))
      const time = span > 0 && !unchanged
        ? Math.min(interval.end, interval.start + progress * (interval.end - interval.start))
        : Math.max(interval.start, Math.min(interval.end, point.time))
      if (time > (path.at(-1)?.time ?? -1)) path.push({ ...point, time })
    }
    return path.length >= 2 ? path : undefined
  }
  return { ...entry, ...interval, path: retimePath(entry.path), cameraPath: retimePath(entry.cameraPath) }
}

export function fitStaging(staging: Staging, duration: number, from = duration) {
  const entries = staging.entries || []
  const speech = staging.speech || []
  if (!(duration > 0 && from > 0)) return { ...staging, entries, speech }
  let span = from
  for (const row of [...entries, ...speech]) span = Math.max(span, Number(row.start) || 0, Number(row.end) || 0)
  const scale = duration / span
  return {
    ...staging,
    duration,
    entries: entries.map((entry) => {
      const { start, end } = fitInterval(entry.start, entry.end, duration, scale)
      return retimeStagingEntry(entry, start, end, duration)
    }),
    speech: speech.map((cue) => ({ ...cue, ...fitInterval(cue.start, cue.end, duration, scale) })),
  }
}

export interface SegmentGroup {
  id: string
  shots: Shot[]
  duration: number
  index: number
}

/**
 * 按 episode.videoSegments 把镜头切成分段。
 * 原实现对非法分段做了三重校验：id 必须存在、不能重复、必须连续。
 * 任何一条不满足就忽略该分段，回落到「一镜一段」。
 *
 * 「不能重复」是 2026-11-16 补的第四条：早先后端 timedDialogueShots 拆子镜头时
 * 漏了换 id，会写出 [a,a,a,a] 这种同 id 分组。连续性校验 shots[start+i]?.id === id
 * 在重复时**反而成立**，于是 4 次 find(id) 全命中第 1 镜，算出 3s×4=12s 的假时长；
 * 而后端按 id 去重后该段直接作废、只提交第 1 镜（3 秒），被服务商按「4–15 秒」打回。
 * 现在前后端用同一条判据：段内 id 有重复就整段作废，宁可回落成「一镜一段」。
 */
export function segmentGroups(episode: Episode): SegmentGroup[] {
  const shots = episode.shots || []
  const valid = new Map<string, string[]>()
  const used = new Set<string>()

  for (const saved of episode.videoSegments || []) {
    if (!Array.isArray(saved)) continue
    const ids = saved
      .filter((id) => shots.some((s) => s.id === id))
      .sort((a, b) => shots.findIndex((s) => s.id === a) - shots.findIndex((s) => s.id === b))
    if (!ids.length || new Set(ids).size !== ids.length) continue
    if (ids.some((id) => used.has(id))) continue
    const start = shots.findIndex((s) => s.id === ids[0])
    if (!ids.every((id, i) => shots[start + i]?.id === id)) continue
    valid.set(ids[0], ids)
    ids.forEach((id) => used.add(id))
  }

  const groups: SegmentGroup[] = []
  for (let i = 0; i < shots.length; ) {
    const ids = valid.get(shots[i].id) || [shots[i].id]
    const items = ids.map((id) => shots.find((s) => s.id === id)!)
    groups.push({
      id: ids[0],
      shots: items,
      duration: round(items.reduce((n, s) => n + s.duration, 0)),
      index: groups.length,
    })
    i += ids.length
  }
  return groups
}

export interface Frame {
  shot: Shot
  index: number
  start: number
  end: number
  overlap: number
  transition: string
}

const TRANSITION_DEFAULT_DURATION = 0.5

/**
 * 时间轴：把镜头按顺序排成带转场重叠的帧序列。
 * 原项目的 transitionSettings 目前只用到 type 和 duration，
 * 非 cut 转场的重叠量取 min(转场时长, 前一镜一半, 本镜一半)。
 */
export function timeline(shots: Shot[]): Frame[] {
  let end = 0
  return shots.map((shot, index) => {
    const previous = shots[index - 1]
    const spec = previous?.transition
    const type = typeof spec === 'string' ? spec : spec?.type
    const duration = typeof spec === 'object' && spec ? spec.duration ?? TRANSITION_DEFAULT_DURATION : TRANSITION_DEFAULT_DURATION
    const overlap =
      previous && (type === 'fade' || type === 'wipeleft') && duration >= 0.1 && duration <= 2
        ? round(Math.min(duration, previous.duration / 2, shot.duration / 2))
        : 0
    const start = round(end - overlap)
    end = round(start + shot.duration)
    return { shot, index, start, end, overlap, transition: overlap && type ? type : 'cut' }
  })
}

/**
 * 资产名在文本里出现的位置替换成 .staging-asset-tag，原 assetMentions() 的返回值结构
 *
 * project 参数只为兼容既有调用点保留（本函数实际只读 shot）；
 * stagingStatus 之类拿不到 project 的地方可以省略。
 */
export function resolvedAssetIds(_project: Project | undefined, shot: Shot): string[] {
  // 与后端 resolvedAssetIDs 的三级回退链保持一致：
  // referenceAssetIds（手动）→ assetAssociations.ids（AI 关联快照）→ assetIds。
  // 之前漏了中间一级：AI 识别把场景写进 assetAssociations.ids 的镜头，
  // 卡片却只读 assetIds → 明明识别到了场景仍显示「未挂场景资产」。
  const refs = shot.referenceAssetIds
  if (refs != null) return [...refs]
  const assocIds = shot.assetAssociations?.ids
  if (Array.isArray(assocIds)) return [...assocIds]
  return shot.assetIds ? [...shot.assetIds] : []
}

/**
 * missing | stale | ready。
 *
 * 【2026-11-17 用户投诉「每一个镜头都显示『镜头或参考造型已修改，出场安排需要更新』」
 *   ——线上 100% 命中】
 *
 * 旧判据是原版语义：`staging.text !== stagingSource(shot)` 就 stale。两个致命问题：
 *
 * 1. **线上没有一份 staging 带 text**。48 个带 staging 的镜头，48 个 Field 缺失
 *    （后端 wire.go / text.go 只写 timeOfDay/lighting/entries/speech）。按原判据
 *    这批数据全部 stale —— 每张镜头卡片都挂一条永远消不掉的警告。
 *
 * 2. **前后端的快照公式根本不兼容**，补写 text 也救不了：
 *      后端 jsonText([shotAssetText(shot), duration, ids, appearancePairs])
 *           shotAssetText = jsonText([description, dialogue, camera])   ← 嵌套了一层
 *      前端 JSON.stringify([duration, description, dialogue, camera, ids, selections])
 *    层级、顺序、数字序列化都不同，两边算出来永远不相等。
 *
 * 现在按警告文案本身的意思判：**出场安排里引用的资产还在不在本镜的参考资产里**。
 * 「镜头或参考造型已修改」真正会毁掉出场安排的就是这一件事 —— 换了角色、换了造型、
 * 删了场景，原来的 entries 就指向一个不再入镜的人。实测线上 48 镜：45 ready /
 * 3 missing / **0 误报**，只有真的换过参考资产才会 stale。
 *
 * 时间越界（镜 3 秒却写出场 0–4）**不**判 stale：那是 48 镜里 35 条的普遍现象，
 * 拿来报警只会刷屏。它在渲染时按本镜时长裁剪（见 StagingSummary.band），
 * 提示词侧也有对应的 clampStaging 兜底。
 */
export function stagingStatus(shot: Shot): 'missing' | 'stale' | 'ready' {
  const st = shot.staging
  if (!st) return 'missing'
  const rows = [...(st.entries || []), ...(st.speech || [])]
  if (!rows.length) return 'missing'

  const refs = resolvedAssetIds(undefined, shot)
  // 本镜压根没有参考资产列表时无从比对，按有效处理 —— 不能凭空报「造型已修改」
  if (!refs.length) return 'ready'

  const used = new Set(
    rows.map((r) => String((r as { assetId?: string; speakerId?: string }).assetId || (r as { speakerId?: string }).speakerId || '')),
  )
  used.delete('')
  for (const id of used) if (!refs.includes(id)) return 'stale'
  return 'ready'
}

/**
 * 出场安排的快照文本。原 staging-source 的规则是
 * 「镜头 id + 时长 + 描述 + 对白 + 参考资产列表」的稳定串。
 *
 * ⚠ 当前**没有**被 stagingStatus 使用（见上面的函数注释：后端从来没写过 text，
 * 且前端/后端的快照公式本身就不一致，比对必然失败）。
 * 保留它只为了「将来真要启用快照」时有个对齐目标 —— 真启用之前，
 * 必须先把 server/internal/provider/staging.go::stagingSource 改成同一套序列化，
 * 否则会退回「每个镜头都提示过期」的老问题。
 */
export function stagingSource(shot: Shot): string {
  return JSON.stringify([
    shot.duration,
    shot.description || '',
    shot.dialogue || '',
    shot.camera || '',
    (shot.referenceAssetIds || shot.assetIds || []).slice().sort(),
    shot.appearanceSelections || {},
  ])
}

/** 算出来的资产列表，用于渲染出场安排里的名字 */
export function stagingAssetName(project: Project, assetId: string): string {
  return project.assets.find((a) => a.id === assetId)?.name || ''
}

/* ---------- 造型选择（与后端 provider/looks.go 同口径） ---------- */

/** 取造型说明里「适用于/适合」后面的场次短语；没有标记时退回整段说明。 */
function lookCueText(desc: string): string {
  const text = String(desc || '').trim()
  for (const marker of ['适用于', '适合']) {
    const i = text.indexOf(marker)
    if (i >= 0) {
      let cue = text.slice(i + marker.length)
      const j = cue.indexOf('图片')
      if (j >= 0) cue = cue.slice(0, j)
      return cue.trim()
    }
  }
  return text
}

function normalizeLookText(value: string): string {
  return String(value || '')
    .normalize('NFKC')
    .toLowerCase()
    .replace(/[\s，。；;、,：:（）()【】\[\]“”"'·\-—…/\\]/gu, '')
}

/** 最长公共子串长度（按 Unicode 字符，O(n*m)；造型说明很短，开销可忽略）。 */
function longestCommonSubstringLen(a: string, b: string): number {
  const A = [...a]
  const B = [...b]
  if (!A.length || !B.length) return 0
  let prev = new Array<number>(B.length + 1).fill(0)
  let best = 0
  for (let i = 1; i <= A.length; i++) {
    const cur = new Array<number>(B.length + 1).fill(0)
    for (let j = 1; j <= B.length; j++) {
      if (A[i - 1] === B[j - 1]) {
        cur[j] = prev[j - 1] + 1
        if (cur[j] > best) best = cur[j]
      }
    }
    prev = cur
  }
  return best
}

function lookCueScore(desc: string, context: string): number {
  const cue = normalizeLookText(lookCueText(desc))
  const ctx = normalizeLookText(context)
  if (cue.length < 2 || ctx.length < 2) return 0
  const n = longestCommonSubstringLen(cue, ctx)
  return n >= 2 ? n * n : 0
}

/** 造型匹配用的镜头上下文：画面 + staging 的时段/灯光。 */
function shotLookContext(shot: Shot): string {
  const parts = [String(shot.description || '')]
  if (shot.staging) {
    parts.push(String(shot.staging.timeOfDay || ''), String(shot.staging.lighting || ''))
  }
  return parts.join('\n')
}

/**
 * 这个镜头实际应该用哪套造型。
 *
 * 与后端 EffectiveLookID 同口径：
 *  - 手动选过参考资产（referenceAssetIds 非 null）→ 完全尊重用户；
 *  - 自动镜头 → 按画面/时段/灯光匹配造型说明里的「适用于…」；
 *  - 当前造型也有明确匹配且不弱于最佳的一半 → 保持不动。
 */
export function effectiveLookId(project: Project, shot: Shot | undefined, assetId: string): string {
  if (!shot) return ''
  const asset = project.assets?.find((a) => a.id === assetId)
  if (!asset || asset.kind !== 'character') return ''
  const looks = appearances(asset)
  if (!looks.length) return ''
  const current = shot.appearanceSelections?.[assetId] || ''
  const refs = shot.referenceAssetIds
  // 手动选过参考资产且明确选了造型：完全尊重用户；补充人物没选造型时继续走匹配。
  if (refs != null && current) return current
  const ctx = shotLookContext(shot)
  let bestId = ''
  let bestScore = 0
  let currentScore = 0
  for (const look of looks) {
    const id = String(look.id || '')
    if (!id) continue
    // 与后端 BestLook 同口径：没有图的造型不能当自动选择，
    // 否则参考图列表会把这个角色整条丢掉，脸和衣服都锁不住。
    const hasImage = Boolean(String(look.image || '').trim())
    if (!hasImage && id !== current) continue
    const score = hasImage ? lookCueScore(String(look.description || ''), ctx) : 0
    if (id === current) currentScore = score
    if (score > bestScore) {
      bestScore = score
      bestId = id
    }
  }
  if (!bestScore) return current
  if (current && currentScore * 2 >= bestScore) return current
  return bestId
}

/**
 * 出场安排里显示的名字，**带造型后缀**。
 *
 * 用户 2026-11-18 的原话是「我修改里面的参考图，比如林晚这种参考图，那么上面的
 * 出场安排里面的参考图也是跟着变化，提示词也是跟着我修改的变化」——
 * 换造型同样属于「参考图变了」：参考图从「便装」换成「晚礼服」，
 * 出场安排里还只写「林晚」，用户没法确认换的那一套到底生效了没有。
 *
 * 后缀规则与 chips()（镜头参考图 chip）保持一致：只有多套造型才加，
 * 且「初始造型」不写（默认那一套写出来纯属噪音）。这与后端的
 * stagingAssetName 略有出入（后端只要查得到造型名就加），
 * 但差异只在这个装饰性后缀上，不影响「谁在第几秒入镜」这件事。
 */
export function stagingAssetLabel(project: Project, shot: Shot | undefined, assetId: string): string {
  const asset = project.assets?.find((a) => a.id === assetId)
  if (!asset) return ''
  if (asset.kind !== 'character') return asset.name
  const looks = appearances(asset)
  if (looks.length <= 1) return asset.name
  const lookId = effectiveLookId(project, shot, assetId) || asset.activeAppearanceId || 'initial'
  const look = looks.find((l) => l.id === lookId)
  if (!look?.name || look.name === '初始造型') return asset.name
  return `${asset.name} · ${look.name}`
}

/**
 * 出场安排里新补一行时的「位置」写法。
 *
 * 这是给用户一个可读的占位，不是让模型照抄的导演提示 —— AI 生成的正经出场安排
 * 会写「画面左侧，坐在长餐桌一端」这种，这里只区分三类资产最基本的空间关系。
 */
function defaultStagingPosition(kind: string): string {
  if (kind === 'scene') return '场景环境'
  if (kind === 'prop') return '画面内'
  return '画面内'
}

/**
 * 从描述里取一句提到该资产的原文，当新一行的「动作/用途」。
 *
 * 为什么用描述原句：用户改参考图时，剧本段落（description）是他已经写好的事实
 * （「周明轩与林晚相对而坐」）。让 AI 风格的动作描述来填空，等于替用户编剧情；
 * 而正文明明写着，照抄最准，而且他能在界面上当场看到「补进去的是哪一句」。
 */
function stagingActionFromDescription(description: string, name: string): string {
  const text = (description || '').trim()
  if (!text || !name) return ''
  const sentences = text.split(/[。！？；\n]/).map((s) => s.trim()).filter(Boolean)
  const hit = sentences.find((s) => s.includes(name))
  if (!hit) return ''
  return hit.length > 60 ? hit.slice(0, 60) + '…' : hit
}

export interface StagingSync {
  /** 修补后的出场安排（新对象，不改入参） */
  staging: Staging
  /** 被移出出场安排的资产名（给提示文案用） */
  removed: string[]
  /** 新补进出场安排的资产名 */
  added: string[]
}

/**
 * 把出场安排对齐到「当前这一镜真正带哪些参考资产」。
 *
 * 【为什么必须有这一步】
 * 用户改完参考图，`shot.referenceAssetIds` 变了，但 `shot.staging` 是 AI 在
 * 生成剧本那一刻写下的快照 —— 它不会自己变。结果三个地方同时失真：
 *   1. 上方「出场安排」还写着已经被移出的角色，甚至挂着一句
 *      「镜头已修改，以下为旧的出场安排」（stagingStatus 判 stale 的那一条）；
 *   2. 完整提示词里 `逐秒出场` 那几行还是旧角色，新加的角色只会被写成
 *      「本子镜头出场资产：…（文字设定）」，没有任何时间与动作；
 *   3. 用户核对提示词时看到的和界面上看到的不是一回事。
 *
 * 【边界】只做「外科手术」，不重排时间轴：
 * - 被移出的资产：从 entries 与 speech 里删掉（留着就是点名一个不在镜里的人）；
 * - 新加入的资产：补一行 0–本镜时长（整镜在场），动作取描述里提到它的那句原文；
 * - 已经存在的时间轴、位置、动作**一个字都不改** —— 用户/AI 之前排好的
 *   「第 2 秒进来、第 4 秒离开」不能被一次勾选抹平。
 *
 * 返回 null 表示「不需要写库」：没有 staging（还没生成过出场安排）、
 * 或者增减都是零。这样调用方可以只在真正有变化时才发起 PATCH。
 */
export function syncStagingWithReferences(
  project: Project,
  shot: Shot,
  nextRefIds: string[],
  nextSelections?: Record<string, string>,
): StagingSync | null {
  const current = shot.staging
  if (!current) return null

  const refs = [...new Set((nextRefIds || []).filter(Boolean))]
  const refSet = new Set(refs)
  const labels = new Map<string, string>()
  for (const id of refs) labels.set(id, stagingAssetLabel(project, { ...shot, appearanceSelections: nextSelections ?? shot.appearanceSelections }, id))

  const entries = (current.entries || []).filter((e) => refSet.has(e.assetId))
  // speech 里 speakerId 为空的行是旁白/画外旁白，不属于任何一个资产，一律保留。
  const speech = (current.speech || []).filter((c) => !c.speakerId || refSet.has(c.speakerId))

  const had = new Set<string>([
    ...(current.entries || []).map((e) => e.assetId),
    ...(current.speech || []).map((c) => c.speakerId).filter(Boolean) as string[],
  ])

  const removed: string[] = []
  for (const e of current.entries || []) {
    if (!refSet.has(e.assetId)) removed.push(stagingAssetName(project, e.assetId) || e.assetId)
  }
  for (const c of current.speech || []) {
    if (c.speakerId && !refSet.has(c.speakerId) && !removed.includes(stagingAssetName(project, c.speakerId) || c.speakerId)) {
      removed.push(stagingAssetName(project, c.speakerId) || c.speakerId)
    }
  }

  const added: string[] = []
  const duration = shot.duration > 0 ? shot.duration : 5
  for (const id of refs) {
    if (had.has(id)) continue
    const asset = project.assets?.find((a) => a.id === id && !a.archived)
    // 语音资产不会出现在画面里，别给它补一行「画面内」。
    if (!asset || asset.kind === 'voice') continue
    added.push(labels.get(id) || asset.name)
    entries.push({
      assetId: id,
      start: 0,
      end: round(duration),
      position: defaultStagingPosition(asset.kind),
      action: stagingActionFromDescription(shot.description || '', asset.name),
    })
  }

  if (!removed.length && !added.length) return null

  return {
    staging: {
      ...current,
      // 顺序按「参考资产顺序」重排，让卡片上的出场顺序和镜头参考图 chip 的顺序对得上。
      entries: sortStagingEntries(entries, refs),
      speech,
    },
    removed,
    added,
  }
}

/** 出场安排按参考资产顺序排列；不在列表里的（异常数据）留到末尾 */
function sortStagingEntries(entries: StagingEntry[], refs: string[]): StagingEntry[] {
  const rank = new Map(refs.map((id, i) => [id, i]))
  return entries.slice().sort((a, b) => {
    const ra = rank.has(a.assetId) ? rank.get(a.assetId)! : Number.MAX_SAFE_INTEGER
    const rb = rank.has(b.assetId) ? rank.get(b.assetId)! : Number.MAX_SAFE_INTEGER
    if (ra !== rb) return ra - rb
    return (a.start || 0) - (b.start || 0)
  })
}

export interface AssetMention {
  text: string
  asset?: Asset
}

/**
 * 资产在描述文本里的可用写法：全名 + 剧本常用的简称。
 *
 * 线上现象（2026-11-14，用户带截图投诉「人物没有像紫禁城宫墙那样注入到提示词里」）：
 * 描述写「Umuwewele和Otumwewe身穿…朝白光狂奔」「总管被这句怪话噎住」，
 * 而资产卡上是「Umuwewele Kwembe」「御膳房总管」。只按全名匹配时，
 * 场景资产「紫禁城宫墙」能被识别成标签、人物一个都不亮 —— 看起来就像
 * 「人物没被注入」，实际是简称没被认出来。这里把简称一并当作可匹配写法。
 *
 * 生成规则与后端 speakerAliasMap 保持一致（对话提取和界面高亮必须认同一套简称，
 * 否则「高亮对了但对白漏了」这种更隐蔽的不一致会再次出现）：
 * - 拉丁名取首词（「Umuwewele Kwembe」→「Umuwewele」）；
 * - 中文名取后缀 2..n-1 字（「御膳房总管」→「膳房总管」「房总管」「总管」）；
 * - 同一简称被多个资产命中时（「宫女甲」「宫女乙」→「宫女」）该简称全部丢弃，
 *   宁可不高亮，也不能把人物标到错的人身上。
 */
export function assetAliases(assets: Asset[]): Map<string, Asset> {
  const count = new Map<string, number>()
  const owner = new Map<string, Asset>()
  const add = (alias: string, asset: Asset) => {
    if (!alias || alias === asset.name) return
    count.set(alias, (count.get(alias) || 0) + 1)
    owner.set(alias, asset)
  }
  for (const asset of assets) {
    const name = (asset.name || '').trim()
    if (!name) continue
    if (/[ ·・_-]/.test(name)) {
      const head = name.split(/[ ·・_-]/)[0].trim()
      if ([...head].length >= 3) add(head, asset)
      continue
    }
    const runes = [...name]
    if (runes.length >= 3) {
      for (let n = 2; n < runes.length; n++) add(runes.slice(runes.length - n).join(''), asset)
    }
  }
  const out = new Map<string, Asset>()
  for (const [alias, asset] of owner) {
    if ((count.get(alias) || 0) === 1) out.set(alias, asset)
  }
  return out
}

/**
 * 文本里是否提到某个入镜资产（全名或唯一简称）。
 * 用于「描述提到人物但没关联资产」的兜底检测。
 *
 * 必须按「最长写法优先」逐段消歧，不能直接 includes：真实数据里资产卡
 * 同时有「太监甲」和「老太监」，而「太监」是「老太监」的唯一简称，
 * 描述「宫女甲和太监甲被香气吸引」直接 includes「太监」会命中「太监甲」前两字，
 * 把根本没入镜的老太监也算成提到过。与后端 mentionsInFrameAmong 同源。
 */
export function assetMentionedIn(asset: Asset, aliases: Map<string, Asset>, value: string): boolean {
  if (!value) return false
  const table = new Map<string, Asset>()
  for (const [alias, owner] of aliases) {
    if (alias) table.set(alias, owner)
    if (owner.name) table.set(owner.name, owner)
  }
  if (asset.name) table.set(asset.name, asset)
  const keys = [...table.keys()].filter(Boolean).sort((a, b) => b.length - a.length)
  if (!keys.length) return false

  let at = 0
  while (at < value.length) {
    let hitIndex = -1
    let hitKey = ''
    let hitAsset: Asset | undefined
    for (const key of keys) {
      const index = value.indexOf(key, at)
      // 取最靠前的一次出现；同一位置因 keys 已按长度降序，长写法先占位、短写法不覆盖
      if (index >= 0 && (hitIndex < 0 || index < hitIndex)) {
        hitIndex = index
        hitKey = key
        hitAsset = table.get(key)
      }
    }
    if (!hitAsset) return false
    if (hitAsset.id === asset.id) return true
    at = hitIndex + hitKey.length
  }
  return false
}

/**
 * 把描述文本按资产名切成片段，命中的资产单独成段。
 * 长名优先（原实现按 name.length 降序），保证「小明妈妈」不会被「小明」抢走。
 */
export function assetMentions(project: Project, shot: Shot, value: string): AssetMention[] {
  const ids = resolvedAssetIds(project, shot)
  const inShot = (project.assets || []).filter((a) => ids.includes(a.id) && !a.archived)
  // 参与匹配的写法：全名 + 唯一简称。按长度降序，长写法优先命中，
  // 否则「Umuwewele Kwembe」会被「Umuwewele」先吃掉一半，标签只剩英文首词。
  const candidates: { key: string; asset: Asset }[] = []
  const aliasOwners = assetAliases(inShot)
  for (const asset of inShot) {
    if (asset.name) candidates.push({ key: asset.name, asset })
  }
  for (const [alias, asset] of aliasOwners) candidates.push({ key: alias, asset })
  candidates.sort((a, b) => b.key.length - a.key.length)

  const result: AssetMention[] = []
  let at = 0
  while (at < value.length) {
    let next: { index: number; key: string; asset: Asset } | null = null
    for (const c of candidates) {
      const index = value.indexOf(c.key, at)
      if (index >= 0 && (!next || index < next.index)) next = { index, key: c.key, asset: c.asset }
    }
    if (!next) {
      result.push({ text: value.slice(at) })
      break
    }
    if (next.index > at) result.push({ text: value.slice(at, next.index) })
    result.push({ text: '', asset: next.asset })
    at = next.index + next.key.length
  }
  return result
}

/** 出场安排里显示的秒数：保留三位、去掉多余的零，原 seconds() 行为 */
export function seconds(v: number): string {
  return String(Math.round(v * 1000) / 1000)
}

/**
 * 角色的全部造型。非角色返回空；角色没配造型时兜底出一个「初始造型」，
 * 这样镜头参考图、资产栏、造型选择三处都能无条件按 list 渲染。
 */
export function appearances(asset: Asset): Appearance[] {
  if (asset.kind !== 'character') return []
  return asset.appearances?.length
    ? asset.appearances
    : [
        {
          id: 'initial',
          name: '初始造型',
          description: '',
          image: asset.image || '',
          versions: asset.versions || [],
          imageLayout: asset.imageLayout || 'portrait',
          imagePrompt: '',
          source: asset.source || 'manual',
        },
      ]
}

/** 当前造型。id 不存在时回落到第一个，不抛错 */
export function activeAppearance(asset: Asset): Appearance | undefined {
  const list = appearances(asset)
  return list.find((a) => a.id === (asset.activeAppearanceId || 'initial')) || list[0]
}

/**
 * 取「某资产以某造型出现」时的展开对象：造型的图/版本覆盖资产本身的。
 * 镜头参考图 chips、资产栏格子都用这个结果取图和名字。
 */
export function appearanceAsset(asset: Asset, id?: string): Asset {
  if (asset.kind !== 'character') return asset
  const list = appearances(asset)
  const look = id ? list.find((a) => a.id === id) : list[0]
  if (!look) return asset
  return {
    ...asset,
    image: look.image,
    versions: look.versions,
    imageLayout: look.imageLayout,
    description: [asset.description, look.description ? `造型「${look.name}」：${look.description}` : '']
      .filter(Boolean)
      .join('\n'),
  }
}

/**
 * 模型可选的清晰度，原 video-model-core.js:11 逐行照搬。
 * minimax-h3 只有 768p/2k；cdance-mini / cdance-fast 只到 720p；
 * 其余（含空模型）都是 720p/1080p。
 */
/**
 * 火山方舟原生 Seedance 模型 ID（doubao-seedance-*）。
 *
 * 与 cdance* 是两套 ID：cdance2.5-0807 是网关内部逻辑名，
 * doubao-seedance-2-5-260628 是方舟官方 ID。请求体格式也不同
 * （方舟原生支持参考音频），所以能力判定和展示名都要单独给。
 *
 * 形状与后端 arkSeedanceRe 完全一致，改一处必须两处同改。
 */
export const ARK_SEEDANCE_RE = /^doubao-seedance-2-(?:0|5)(?:-(?:fast|mini|flash))?-\d{6}$/

export function isArkSeedance(id = ''): boolean {
  return ARK_SEEDANCE_RE.test(id)
}

/**
 * 单个批次最多提交多少项。
 *
 * 与后端 handler.validateBatch 的 batchTargetLimit 必须一致，
 * 否则会先在计价或校验那一层被打回（「批量计价项目无效」）。
 *
 * 这只是防御性上限（防止前端算错塞进上万项），**不是并发限量** ——
 * 提交多少项，后端就同时起多少协程，不再固定 3/4/6 路。
 */
export const BATCH_LIMIT = 200

/**
 * /config 下发的能力覆盖。
 *
 * 这些函数被几十个组件直接调用，如果每个都改成「先取 config 再判断」，
 * 很容易漏掉一处又回到硬编码。这里由 config/studio.ts 在配置加载后
 * 一次性写入，所有调用点自动拿到后台配置。
 */
let capabilityResolutions: Record<string, string[]> = {}
let capabilityDurations: Record<string, [number, number]> = {}

export function setVideoCapabilityOverrides(
  resolutions: Record<string, string[]>,
  durations: Record<string, [number, number]>,
) {
  capabilityResolutions = resolutions || {}
  capabilityDurations = durations || {}
}

export function videoResolutions(id = ''): string[] {
  const configured = capabilityResolutions[id]
  if (configured?.length) return [...configured]
  if (id === 'minimax-h3') return ['768p', '2k']
  // 方舟原生：2.5 flash / 2.0 fast / 2.0 mini 官方只到 720p；
  // 2.5 与 2.0 标准版支持 4K。
  if (isArkSeedance(id)) {
    return /flash|fast|mini/.test(id) ? ['480p', '720p'] : ['480p', '720p', '1080p', '4k']
  }
  if (/^cdance/.test(id)) return /mini|fast/.test(id) ? ['480p', '720p'] : ['480p', '720p', '1080p']
  // HappyWan / Muse 与后端 DefaultVideoCapability 保持一致。
  if (/^happywan(?:-|$)/.test(id)) return ['480p', '720p', '1080p']
  if (/^(?:muse-video(?:-cdn)?|magi-2)$/.test(id)) return ['1080p']
  return ['720p', '1080p']
}

export function resolveVideoResolution(model: string, resolution = '', configured = ''): string {
  const selected = resolution.trim().toLowerCase()
  if (selected) return selected
  const options = videoResolutions(model)
  const fallback = configured.trim().toLowerCase()
  return options.includes(fallback) ? fallback : options[0]
}

/** 模型展示名。原项目查表，表里没有就原样返回；空 id 返回空串（下拉就不出文本） */
const MODEL_NAMES: Record<string, string> = {
  'minimax-h3': 'MiniMax Hailuo 03',
  'cdance2.5-pro': '即梦 2.5 Pro',
  'cdance2.5-fast': '即梦 2.5 Fast',
  'cdance-mini': '即梦 Mini',
  // 方舟原生 ID：精确匹配，不要用前缀糊在一起（2.6/2.7 将来会撞）。
  'doubao-seedance-2-5-flash-261115': 'Seedance 2.5 Flash',
  'doubao-seedance-2-5-260628': 'Seedance 2.5',
  'doubao-seedance-2-0-260128': 'Seedance 2.0',
}

export function videoModelName(id = ''): string {
  return MODEL_NAMES[id] || id
}

/**
 * 单个视频分段支持的时长区间（秒），逐行对应原 video-model-core.js videoDurationBounds。
 *
 * 一个分段 = 一次视频生成请求，所以这是**模型的上限**，不是按总时长算的：
 * Seedance 2.5 支持 4–30 秒，MiniMax H3 只有 4–15 秒。分镜窗口里的两个输入框
 * 就是按这个区间限定的。
 */
export function videoDurationBounds(id = ''): { min: number; max: number } {
  const configured = capabilityDurations[id]
  if (configured) return { min: configured[0], max: configured[1] }
  if (id === 'minimax-h3') return { min: 4, max: 15 }
  // 方舟原生 Seedance：2.5 系列（含 flash）4–30 秒，2.0 系列 4–15 秒。
  if (isArkSeedance(id)) {
    return /^doubao-seedance-2-5-/.test(id) ? { min: 4, max: 30 } : { min: 4, max: 15 }
  }
  // cdance 全线最短 4 秒，不分网关，
  // 于是 2–3 秒的段前端放行、后端发出去、被服务商按 4–15 秒打回。
  if (/^cdance/.test(id)) return /^cdance2\.5-/.test(id) ? { min: 4, max: 30 } : { min: 4, max: 15 }
  // HappyWan 官方 2–45；网关更严时由后台模型能力覆盖。Muse 4–10。
  if (/^happywan(?:-|$)/.test(id)) return { min: 2, max: 45 }
  if (/^(?:muse-video(?:-cdn)?|magi-2)$/.test(id)) return { min: 4, max: 30 }
  return { min: 2, max: 15 }
}

/* ---------- 视频计价（原 video-model-core.js:30 videoRate） ---------- */

export interface VideoRateRow {
  model: string
  resolution?: string
  workspace?: string
  basePrice?: boolean
  freeUntil?: string
  creditsPerCall?: number
  creditsPerSecond?: number
  creditsPerInputSecond?: number
  flatRate?: boolean
}

function rateScope(rule: VideoRateRow, workspace: string): number {
  if (!rule.workspace) return -1
  if (rule.workspace === workspace) return rule.basePrice ? 0 : 2
  if (rule.workspace === 'story' && (workspace === 'whole' || workspace === 'episodic')) return rule.basePrice ? 0 : 1
  return -1
}

function matchRate<T extends VideoRateRow>(rows: T[], model: string, resolution: string, workspace: string): T | null {
  let best: T | null = null
  let bestScore = -1
  for (const row of rows) {
    if (row.model !== model && row.model !== '*') continue
    if (row.resolution && row.resolution !== resolution) continue
    const scope = rateScope(row, workspace)
    if (scope < 0) continue
    const score = scope * 4 + (row.model === '*' ? 2 : 0) + (row.resolution ? 1 : 0)
    if (score > bestScore) {
      best = row
      bestScore = score
    }
  }
  return best
}

export function videoRate(
  catalog: VideoRateRow[] | undefined,
  model: string,
  resolution: string,
  workspace = 'story',
): VideoRateRow | null {
  const best = matchRate(catalog || [], model.trim(), resolution.trim().toLowerCase(), workspace)
  return best?.freeUntil && best.freeUntil <= new Date().toISOString() ? null : best
}

/* ---------- 文本 / 图片 / 配音计价（与后端 QuoteJob 同口径） ---------- */

export interface GenerationRateRow extends VideoRateRow {
  kind: string
  exactModel?: boolean
  inputPerThousand?: number
  outputPerThousand?: number
}

/** 优先使用功能专价，旧功能仍可沿用原类目和兼容模型价。 */
export function generationRate(
  catalog: GenerationRateRow[] | undefined,
  kind: string,
  model: string,
  workspace = 'canvas',
  resolution = '',
  legacyKind = kind,
): GenerationRateRow | null {
  const rows = catalog || []
  const legacy = rows.filter((row) => row.kind === legacyKind)
  const direct = matchRate(rows.filter((row) => row.kind === kind), model, resolution, workspace) ||
    (legacyKind !== kind ? matchRate(legacy, model, resolution, workspace) : null)
  const now = new Date().toISOString()
  if (direct) return direct.freeUntil && direct.freeUntil <= now ? null : direct
  let fallback: GenerationRateRow | null = null
  let bestScope = -1
  for (const row of legacy) {
    if (row.exactModel || row.resolution || (row.freeUntil && row.freeUntil <= now)) continue
    const scope = rateScope(row, workspace)
    if (scope <= bestScope) continue
    fallback = row
    bestScope = scope
  }
  return fallback
}

/**
 * 一个文本任务大概多少积分。
 *
 * 后端 `QuoteJob` 的算法：
 *   credits = creditsPerCall + 秒×每秒
 *           + ceil((输入token×输入千token价 + 输出token×输出千token价) / 1000)
 *
 * 输入 token 用的是 `len(json(messages)) + 2048`（中文近似 1 字 1 token）。
 * 前端没法完整拼一遍 TextMessages（那要项目全量数据 + provider 提示词模板），
 * 所以按「prompt 字数 + 固定开销」估算 —— 这里刻意偏保守（宁可高一点），
 * 因为预估偏低会让用户以为很便宜，结算时却发现扣更多。
 */
export function estimateTextCredits(
  rate: GenerationRateRow | null,
  promptChars: number,
  maxTokens = 8192,
): number | null {
  if (!rate) return null
  const call = Number(rate.creditsPerCall || 0)
  const inPer = Number(rate.inputPerThousand || 0)
  const outPer = Number(rate.outputPerThousand || 0)
  const inputTokens = Math.max(0, promptChars) + 2048
  // 与后端一致：输出按模型 maxTokens 估（画布文本节点就是一次整段生成）。
  const outputTokens = Math.max(256, Number(maxTokens || 0) || 8192)
  // 注意是 **向下取整**，不是 round：后端是 Go 的整数除法
  // `(input*inPrice + output*outPrice + 999) / 1000`，999/1000 直接被截成 0；
  // 这里若用 Math.round 会多算 1 积分，画布显示 51、实际扣 50，
  // 用户核对账单时会当成「画布乱算」。
  const tokenPart = Math.floor((inputTokens * inPer + outputTokens * outPer + 999) / 1000)
  return Math.round(call + tokenPart)
}

/** 一次调用的预估积分：按次 + 按秒（视频才有秒）。 */
export function estimateCallCredits(
  rate: Pick<GenerationRateRow, 'creditsPerCall' | 'creditsPerSecond'> | null,
  seconds = 0,
): number | null {
  if (!rate) return null
  const call = Number(rate.creditsPerCall || 0)
  const per = Number(rate.creditsPerSecond || 0)
  const total = call + per * Math.max(0, seconds)
  return Math.round(total)
}

/* ---------- 镜头资产识别（原 shot-assets-core.js） ---------- */

/* ---------- 场景推断（与后端 prompt.go::guessedSceneAsset 同口径） ---------- */

/** 场景名里太泛的主名词，命中也不代表「镜头在这个地方拍」 */
const GENERIC_SCENE_TAIL = new Set(['房间', '屋子', '室内', '室外', '场景', '地方', '环境', '背景'])

/**
 * 把角色/道具的资产名从描述里抹掉，再去找地点。
 *
 * 后端实测过的误判（2026-11-18，第二集第 4/12/19 段）：
 * 「御膳房总管端着粥」里的「御膳房」是人名的一部分，不是地点。
 * 不屏蔽就会把总管出场的镜头全都当成在御膳房拍。长名优先替换，
 * 避免「御膳房总管」被拆成「御膳房」+「总管」。
 */
function maskNonSceneNames(project: Project, desc: string): string {
  const names = (project.assets || [])
    .filter((a) => a.kind !== 'scene' && a.kind !== 'voice' && !a.archived)
    .map((a) => String(a.name || '').trim())
    .filter((n) => [...n].length >= 2)
    .sort((a, b) => [...b].length - [...a].length)
  let out = desc
  for (const n of names) {
    if (out.includes(n)) out = out.split(n).join('·'.repeat([...n].length))
  }
  return out
}

export interface SceneGuess {
  asset: Asset
  /** 命中依据：全名 / 主名词 / 整段文字 */
  reason: 'name' | 'tail'
}

/**
 * 从镜头描述里认出地点，返回对应的场景资产。
 *
 * 【为什么前端也要有】后端 selectedReferences() 在生成视频时会补场景图
 * （prompt.go::guessedSceneAsset：描述里认出地点、或从相邻分段推），
 * 所以模型拿到的参考图是对的；但界面「场景」那一行只读
 * shot.referenceAssetIds ?? shot.assetIds —— 而分镜生成时模型经常不选背景类
 * 场景资产（text.go 的 shot-links 提示词是「不确定时不选」），
 * 于是用户看到的是「未挂场景资产」，跟实际生成用的参考图完全不一致。
 *
 * 所以这里复刻后端的匹配口径，结果**只用于显示**（标成「推断」），
 * 不写库、不参与提示词 —— 提示词那边后端自己算，两边不能各算一套。
 *
 * 与后端对齐的四条：
 *  1. 只认未归档、有图的场景资产；
 *  2. 先屏蔽角色/道具名，避免人名里的地名被当成地点；
 *  3. 全名没命中时退回名字后两字（「医院病房」→「病房」），泛词不认；
 *  4. 父子场景（「御膳房」与「御膳房角落小灶」）：只命中一个子场景时取子场景，
 *     同时命中同一父级下多个子场景时取父级，其余取描述里最先出现的那个。
 */
export function inferredScene(project: Project, shot: Shot): SceneGuess | null {
  // 地点不总在 description 里：AI 编排常把「咖啡馆自然窗光」写进
  // staging.lighting，description 只剩动作。不并入 staging 就会把咖啡馆戏
  // 判成「未挂场景资产」，和实际生成用的场景参考图对不上。
  const desc = [
    String(shot.description || ''),
    String(shot.staging?.timeOfDay || ''),
    String(shot.staging?.lighting || ''),
  ]
    .map((s) => s.trim())
    .filter(Boolean)
    .join('\n')
  if (!desc.trim()) return null
  const masked = maskNonSceneNames(project, desc)
  const scenes = (project.assets || []).filter(
    (a) => a.kind === 'scene' && !a.archived && a.image,
  )
  interface Hit {
    asset: Asset
    name: string
    pos: number
    reason: 'name' | 'tail'
  }
  const hits: Hit[] = []
  for (const a of scenes) {
    const name = String(a.name || '').trim()
    if (!name) continue
    let pos = masked.indexOf(name)
    let reason: 'name' | 'tail' = 'name'
    if (pos < 0) {
      const runes = [...name]
      if (runes.length >= 4) {
        const tail = runes.slice(-2).join('')
        if (!GENERIC_SCENE_TAIL.has(tail)) {
          pos = masked.indexOf(tail)
          reason = 'tail'
        }
      }
    }
    if (pos < 0) continue
    hits.push({ asset: a, name, pos, reason })
  }
  if (!hits.length) return null

  const keep: Hit[] = []
  for (const h of hits) {
    const children = hits.filter((o) => o.name !== h.name && o.name.startsWith(h.name)).length
    if (children === 1) continue
    if (children >= 2) {
      keep.push(h)
      continue
    }
    // 自己是子场景：若某个父级也命中且该父级下命中多个子场景，让位给父级。
    let shadowed = false
    for (const o of hits) {
      if (o.name === h.name || !h.name.startsWith(o.name)) continue
      const siblings = hits.filter((q) => q.name !== o.name && q.name.startsWith(o.name)).length
      if (siblings >= 2) {
        shadowed = true
        break
      }
    }
    if (!shadowed) keep.push(h)
  }
  const finalists = keep.length ? keep : hits
  let best = finalists[0]
  for (const h of finalists.slice(1)) if (h.pos < best.pos) best = h
  return { asset: best.asset, reason: best.reason }
}

/** 原 shotAssetText：判断 AI 关联是否随脚本变化而失效 */
export const shotAssetText = (shot: Shot) =>
  JSON.stringify([shot.description || '', shot.dialogue || '', shot.camera || ''])

const fold = (value: unknown) =>
  String(value || '')
    .normalize('NFKC')
    .toLowerCase()
    .replace(/\s+/gu, '')

/** 参与识别的资产：未归档、非音色 */
export const eligibleAssets = (project: Project): Asset[] =>
  (project.assets || []).filter((a) => !a.archived && a.kind !== 'voice')

/** 可被镜头引用的资产：画布模式放开全部，其他模式限定本集 assetIds */
export const shotAssetCatalog = (project: Project, episode?: Episode): Asset[] =>
  eligibleAssets(project).filter(
    (a) =>
      project.creationMode === 'canvas' || !episode?.assetIds || episode.assetIds.includes(a.id),
  )

const SCENE_SUFFIX =
  /(?:接待室|审讯室|会议室|办公室|卧室|客厅|厨房|中庭|走廊|门口|广场|庭院|花园|车库|展厅|店内|教室|操场|街道|天台)/gu

/** 资产的可匹配名字：全名 + 去掉括号注释的基础名 + 场景后缀 */
function assetNames(asset: Asset): string[] {
  const name = String(asset.name || '').trim()
  const base = name.replace(/[（(【\[].*?[）)】\]]/gu, '').trim()
  const list = [name, base]
  if (asset.kind === 'scene') {
    const suffix = base.match(SCENE_SUFFIX)
    if (suffix && suffix.length === 1) list.push(suffix[0])
  }
  return [...new Set(list.map(fold).filter((n) => n.length >= 2))]
}

/**
 * 文本里是否真的「出现」了这个名字。
 * 排除三类误命中：被更长的资产名包含、英文名紧贴其他字母数字、否定语境
 * （「没有小明」「小明的画外音」）。
 */
function appears(term: string, text: string, longer: string[] = []): boolean {
  let from = 0
  for (;;) {
    const at = text.indexOf(term, from)
    if (at < 0) return false
    from = at + term.length
    if (
      longer.some((name) => {
        let offset = name.indexOf(term)
        while (offset >= 0) {
          if (at >= offset && text.slice(at - offset, at - offset + name.length) === name) return true
          offset = name.indexOf(term, offset + 1)
        }
        return false
      })
    )
      continue
    if (
      /^[a-z0-9_-]+$/i.test(term) &&
      (/[a-z0-9_]/i.test(text[at - 1] || '') || /[a-z0-9_]/i.test(text[from] || ''))
    )
      continue
    const before = text.slice(Math.max(0, at - 16), at)
    const after = text.slice(from, from + 16)
    if (
      /(?:没有|未见|不见|不出现|未出现|无需|不要出现|不包括|不包含|除去)[^。！？；，\n]{0,4}$/u.test(before) ||
      /^(?:不在场|未出场|未入镜|没有出场|并未出现|不出现|在画外|的画外音)/u.test(after)
    )
      continue
    return true
  }
}

/**
 * 按脚本推断本镜头会入镜的资产（纯本地、零模型调用）。
 * 原实现优先复用 AI 关联（source==='ai' 且文本未变），否则走脚本匹配。
 */
export function recognizeShotAssets(
  project: Project,
  shot: Shot,
  options: { forceScript?: boolean } = {},
): { ids: string[]; source: 'ai' | 'script' } {
  const episode = (project.episodes || []).find((e) => (e.shots || []).some((s) => s.id && s.id === shot.id))
  const available = shotAssetCatalog(project, episode)
  const allowed = new Set(available.map((a) => a.id))

  const saved = shot.assetAssociations
  if (saved && !options.forceScript && saved.source === 'ai' && saved.text === shotAssetText(shot)) {
    return { ids: (saved.ids || []).filter((id) => allowed.has(id)), source: 'ai' }
  }

  // 只认画面脚本 + 明确标注的在场说话人；对白里提到的人不一定入镜。
  const visual = fold(String(shot.description || '').replace(/[“「『][^”」』]*[”」』]|"[^"\n]*"/gu, ''))
  const dialogue = String(shot.dialogue || '')
  const speakers = fold(
    [...dialogue.matchAll(/(?:^|[\n；;])\s*([^：:\n；;]{1,30})\s*[：:]/gu)]
      .map((m) => m[1])
      .filter((n) => !/(?:旁白|画外|解说|电话|广播)/u.test(n))
      .join('；'),
  )
  const aliases = new Map<string, Set<string>>()
  for (const a of available) {
    for (const name of assetNames(a)) {
      const ids = aliases.get(name) || new Set<string>()
      ids.add(a.id)
      aliases.set(name, ids)
    }
  }
  const ids = available
    .filter((a) =>
      assetNames(a).some((name) => {
        const longer = [...aliases.keys()].filter(
          (n) => n.length > name.length && n.includes(name) && !aliases.get(n)!.has(a.id),
        )
        return (
          aliases.get(name)!.size === 1 &&
          (appears(name, visual, longer) || (a.kind === 'character' && appears(name, speakers, longer)))
        )
      }),
    )
    .map((a) => a.id)
  return { ids, source: 'script' }
}

/* ---------- 字幕（原 dialogue-text-core.js / subtitle-core.js） ---------- */

/** 说话人标签：`角色名：` 或 `角色名（补充）：`，见 dialogue-text-core.js:3 */
const LABEL = /^\s*([\p{L}][\p{L}\p{Zs}·_-]{0,29}?)(?:[（(][^）)\n]{0,20}[）)])?\s*[：:]\s*/u
const isSpeakerName = (name: string) => !['http', 'https', 'ftp', 'mailto'].includes(name.toLowerCase())

/** 字幕条类型统一从 @/types 导出（shot-core 保留重导出以兼容既有引用） */
export type { Cue } from '@/types'

/** dialogue-text-core.js:5 —— 先取分段配音里的说话人，再回落到对白文本里的 `名：` 前缀 */
export function dialogueSpeakers(shot: Shot): string[] {
  const timed = (shot.staging?.speech || []).map((c) => c.speaker).filter(Boolean) as string[]
  if (timed.length) return [...new Set(timed)]
  return [
    ...new Set(
      String(shot.dialogue || '')
        .split(/[\n；;。！？!?]+/u)
        .map((line) => line.match(LABEL)?.[1].trim())
        .filter((name): name is string => Boolean(name) && isSpeakerName(name!)),
    ),
  ]
}

/** dialogue-text-core.js:10 —— 去掉本镜头已知说话人的行首标签，供字幕显示 */
export function captionText(text: string, shot: Shot): string {
  const known = String(shot.dialogue || '')
    .split(/\r?\n/u)
    .map((line) => line.match(LABEL)?.[1].trim())
    .filter((name): name is string => Boolean(name) && isSpeakerName(name!))
  const names = new Set([...dialogueSpeakers(shot), ...known])
  return String(text || '')
    .split(/(?<=[\n；;。！？!?])/u)
    .map((line) => {
      const match = line.match(LABEL)
      return match && names.has(match[1].trim()) ? line.slice(match[0].length) : line
    })
    .join('')
    .trim()
}

export const captionDialogue = (shot: Shot) => captionText(shot.dialogue || '', shot)

/**
 * subtitle-core.js:15 —— 镜头自己的字幕条；没有显式 subtitles 时
 * 用第一条字幕 `shot.subtitle`，再没有就把整段对白当成 0→duration 的一条。
 * 时间统一裁到镜头时长内，并丢掉空区间。
 */
export function cuesFor(shot: Shot): Cue[] {
  const own = shot.subtitles as Cue[] | undefined
  const fallback = shot.subtitle ? [shot.subtitle as Cue] : [{ text: captionDialogue(shot), start: 0, end: shot.duration, hidden: false }]
  return (own ?? fallback)
    .map((c) => ({
      ...c,
      start: Math.min(c.start, shot.duration),
      end: Math.min(c.end, shot.duration),
    }))
    .filter((c) => c.end > c.start)
}

/** 播放头在 local 秒时应显示的字幕文本；原 bindEditor() 的 update(local) */
export function captionAt(shot: Shot | undefined, local = 0): string {
  if (!shot) return ''
  const cue = cuesFor(shot).find((c) => !c.hidden && local >= c.start && local < c.end)
  return cue && !cue.hidden ? cue.text : ''
}

/** editor-core.js:10 —— 只看首条字幕（字幕页表单编辑的就是它） */
export function cueFor(shot: Shot): Cue {
  const cue = cuesFor(shot)[0] || { text: '', start: 0, end: shot.duration, hidden: false }
  return { ...cue, start: Math.min(cue.start, shot.duration), end: Math.min(cue.end, shot.duration) }
}

/* ---------- 片长进度（原 shot-plan-core.js:16 durationSummary） ---------- */

export interface DurationSummary {
  target: number
  planned: number
  composed: number
  overlap: number
  readySeconds: number
  readyCount: number
  count: number
  shortfall: number
  excess: number
  complete: boolean
}

export function durationSummary(project: Project, episode: Episode): DurationSummary {
  const shots = episode.shots || []
  const frames = timeline(shots)
  const planned = Math.round(shots.reduce((n, s) => n + s.duration, 0) * 1000) / 1000
  const composed = frames.at(-1)?.end || 0
  const ready = shots.filter((s) => Boolean(s.video))
  const round = (n: number) => Math.round(n * 1000) / 1000
  const target = project.duration || 0
  return {
    target,
    planned,
    composed,
    overlap: round(planned - composed),
    readySeconds: round(ready.reduce((n, s) => n + s.duration, 0)),
    readyCount: ready.length,
    count: shots.length,
    shortfall: round(Math.max(0, target - composed)),
    excess: round(Math.max(0, composed - target)),
    complete: shots.length > 0 && ready.length === shots.length,
  }
}

export type { Staging }
