/**
 * 逐镜连续性，逐行移植自原项目 continuity-core.js。
 *
 * 这里全是纯函数：只比较「写下来的文字设定」，不做任何画面识别。
 * 原注释也说得很清楚：画面仍需人工预览，保存不调用模型、不改动已有成片。
 */
import type { Episode, Shot } from '@/types'

/** 6 个设定字段，顺序即弹窗里的渲染顺序（原 continuityFields 第二列是 label） */
export const continuityFields: [string, string][] = [
  ['scene', '场景标识'],
  ['lighting', '固定光线'],
  ['props', '固定道具'],
  ['start', '开场状态'],
  ['end', '结束状态'],
  ['change', '变化原因'],
]

/** 每个字段的长度上限：场景标识 80，其余 400（与原实现一致） */
export const continuityLimit = (key: string) => (key === 'scene' ? 80 : 400)

export type Continuity = Record<string, string>

/** 规范化：非对象报错，逐字段 trim，超长报错 */
export function continuitySettings(value: unknown): Continuity {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw new Error('连续性设置无效')
  }
  const src = value as Record<string, unknown>
  const out: Continuity = {}
  for (const [key] of continuityFields) {
    const text = src[key] ?? ''
    if (typeof text !== 'string' || text.length > continuityLimit(key)) {
      throw new Error('连续性内容过长或格式无效')
    }
    out[key] = text.trim()
  }
  return out
}

/** 只读视图：字段缺失时给空串，不抛错（渲染要用） */
export function continuityOf(shot?: Shot | null): Continuity {
  try {
    return continuitySettings(shot?.continuity)
  } catch {
    return {}
  }
}

export interface ContinuityRow {
  shotId: string
  index: number
  issues: string[]
}

/**
 * 全集审计：每个镜头一行，issues 是 missing/lighting/props/state 的子集。
 * 只有「同一场景 + 未填变化原因」时才比对光线/道具/状态，
 * 有意改变设定的人只要写了变化原因就不会被标黄。
 */
export function continuityAudit(episode: Episode): ContinuityRow[] {
  const shots = episode.shots || []
  return shots.map((shot, index) => {
    const current = continuityOf(shot)
    const previous = continuityOf(shots[index - 1])
    const issues: string[] = []
    if (!current.scene || !current.lighting || !current.props || !current.start || !current.end) {
      issues.push('missing')
    }
    const same = index > 0 && current.scene && current.scene === previous.scene
    if (same && !current.change) {
      if (previous.lighting && current.lighting && previous.lighting !== current.lighting) issues.push('lighting')
      if (previous.props && current.props && previous.props !== current.props) issues.push('props')
      if (previous.end && current.start && previous.end !== current.start) issues.push('state')
    }
    return { shotId: shot.id, index, issues }
  })
}

/** 继承上一镜：沿用其固定设定，把「结束状态」接到「开场状态」，清掉变化原因 */
export function inheritContinuity(previous?: Shot | null): Continuity {
  const c = continuityOf(previous)
  return { ...c, start: c.end || '', end: '', change: '' }
}

/**
 * 原 gen-continue：把上一镜的尾帧设为当前镜首帧，并强制切到首尾帧模式。
 * 单独设 image 在 reference 模式下不生效，所以必须同时改 mode。
 */
export function continueFromFrame(
  previous: Shot | undefined,
  generation: Record<string, unknown>,
): Record<string, unknown> {
  if (!previous?.generatedLastFrame) throw new Error('上一镜头还没有生成尾帧')
  return {
    image: previous.generatedLastFrame,
    lastFrame: '',
    generation: { ...generation, mode: 'frames' },
  }
}
