/**
 * 支付配置 —— 生效权限的数据形状。
 *
 * 与后端 `internal/billing/entitlements.go` 的 Entitlements 一一对应：
 *   models   各类模型的可用清单
 *   features 画布模式开关 + 视频清晰度上限
 *   limits   项目数 / 存储MB / 每日AI次数，0 = 沿用全局配置
 *
 * 空字符串 / 空数组 / 0 一律表示「不限」，和后端 ParseEntitlements 的语义保持一致。
 */
export interface EntModels {
  text: string[]
  image: string[]
  speech: string[]
  video: string[]
}

export interface EntFeatures {
  canvas: boolean
  maxResolution: string
}

export interface EntLimits {
  projects: number
  storageMB: number
  dailyAI: number
  /** 一键批量出图并发，0 = 不限 / 跟随全局 */
  imageParallel: number
  /** 一键批量出视频并发，0 = 不限 / 跟随全局 */
  videoParallel: number
  /** 画布一次运行的最大节点数，0 = 不限 / 跟随全局 */
  canvasParallel: number
}

export interface Entitlements {
  models: EntModels
  features: EntFeatures
  limits: EntLimits
}

/** GET /billing/admin/entitlements 返回的可选模型清单 */
export interface ModelCatalog {
  text: string[]
  image: string[]
  speech: string[]
  video: string[]
}

function modelList(value: unknown): string[] {
  const list = Array.isArray(value) ? value : typeof value === 'string' ? [value] : []
  return [...new Set(list.filter((item): item is string => typeof item === 'string').map((item) => item.trim()).filter(Boolean))]
}

/** 后端字段可能缺项（老商品没有 entitlements），一律补全成「不限」 */
export function normalizeEnt(raw: any): Entitlements {
  const m = raw?.models || {}
  const f = raw?.features || {}
  const l = raw?.limits || {}
  return {
    models: {
      text: modelList(m.text),
      image: modelList(m.image),
      speech: modelList(m.speech),
      video: modelList(m.video)
    },
    // 缺省为 true：只有后端明确写 false 才算关掉
    features: {
      canvas: f.canvas !== false,
      maxResolution: String(f.maxResolution ?? '')
    },
    limits: {
      projects: Number(l.projects) || 0,
      storageMB: Number(l.storageMB) || 0,
      dailyAI: Number(l.dailyAI) || 0,
      imageParallel: Number(l.imageParallel) || 0,
      videoParallel: Number(l.videoParallel) || 0,
      canvasParallel: Number(l.canvasParallel) || 0
    }
  }
}

export function cloneEnt(e: Entitlements): Entitlements {
  return {
    models: { text: [...e.models.text], image: [...e.models.image], speech: [...e.models.speech], video: [...e.models.video] },
    features: { ...e.features },
    limits: { ...e.limits }
  }
}

/** 归一后序列化，用于脏标记比对（字段顺序固定，不会假报脏） */
export function entKey(e: Entitlements | null | undefined): string {
  return JSON.stringify(normalizeEnt(e))
}
