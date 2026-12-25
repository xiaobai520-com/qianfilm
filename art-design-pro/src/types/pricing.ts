export type PricingScope = 'whole' | 'episodic' | 'canvas' | 'story'
export type PricingModelKind = 'text' | 'image' | 'speech' | 'video'

export interface PricingFeature {
  kind: string
  label: string
  modelKind: PricingModelKind
  workspace?: 'story' | 'canvas'
  legacyKind?: string
}

export interface PricingRule {
  kind: string
  model: string
  workspace: PricingScope
  basePrice?: boolean
  resolution?: string
  freeUntil?: string
  flatRate?: boolean
  exactModel?: boolean
  creditsPerCall: number
  creditsPerSecond: number
  creditsPerInputSecond?: number
  inputPerThousand?: number
  outputPerThousand?: number
}

export interface PricingSnapshot {
  pricing: { rules: PricingRule[]; version?: string }
  pricingRevision: number
}

export interface AdminPricing extends PricingSnapshot {
  features: PricingFeature[]
  models: Record<PricingModelKind, string[]>
  featureModels: Record<string, string[]>
}

export interface PricingHistoryEntry {
  id: number
  created_at: string
  data: { rules: PricingRule[] }
}

export interface PricingPreview {
  models: Array<{ model: string; reason?: string; resolutions?: string[] }>
  defaultModel: string
  model?: string
  resolution?: string
  duration?: [number, number]
  credits?: number
  rule?: PricingRule
  pricedAs?: string
  reason?: string
}
