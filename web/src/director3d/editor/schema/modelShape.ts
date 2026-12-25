import { z } from 'zod'

export const MODEL_PART_LABELS = {
  box: '方体', sphere: '球体', cylinder: '圆柱', cone: '圆锥',
  torus: '圆环', capsule: '胶囊', lathe: '旋转轮廓',
} as const

const finite = z.number().finite()
const color = z.string().regex(/^#[\da-f]{6}$/i)

export const modelPartSchema = z.object({
  name: z.string().trim().min(1).max(32),
  shape: z.enum(['box', 'sphere', 'cylinder', 'cone', 'torus', 'capsule', 'lathe']),
  position: z.tuple([finite.min(-2).max(2), finite.min(-2).max(2), finite.min(-2).max(2)]),
  size: z.tuple([finite.min(0.01).max(2), finite.min(0.01).max(2), finite.min(0.01).max(2)]),
  rotation: z.tuple([finite.min(-360).max(360), finite.min(-360).max(360), finite.min(-360).max(360)]),
  color,
  /** 表面粗糙度 0（镜面）~1（完全漫反射），缺省按 0.72 渲染。 */
  roughness: z.number().min(0).max(1).optional(),
  /** 金属度 0（非金属）~1（纯金属），缺省按 0.05 渲染。 */
  metalness: z.number().min(0).max(1).optional(),
  /** 自发光颜色，灯罩、屏幕、霓虹用。 */
  emissive: color.optional(),
  /** 自发光强度 0~4。 */
  emissiveIntensity: z.number().min(0).max(4).optional(),
  /** 不透明度 0.05~1，玻璃、水面用。 */
  opacity: z.number().min(0.05).max(1).optional(),
  profile: z.array(z.tuple([finite.min(0).max(0.5), finite.min(0).max(1)])).min(3).max(16).optional(),
}).refine((part) => part.shape !== 'lathe' || (
  part.profile?.some(([radius]) => radius > 0) &&
  part.profile.every((point, index, profile) => index === 0 || point[1] >= profile[index - 1]![1]) &&
  part.profile[part.profile.length - 1]![1] > part.profile[0]![1]
))

export type DirectorModelPart = z.output<typeof modelPartSchema>

export const DEFAULT_LATHE_PROFILE: NonNullable<DirectorModelPart['profile']> = [
  [0, 0], [0.3, 0], [0.47, 0.35], [0.38, 0.69], [0.24, 1],
]

export const HAIR_STYLES = { bald: '光头', short: '短发', long: '长发', bun: '发髻' } as const
export type DirectorHairStyle = keyof typeof HAIR_STYLES

export interface DirectorCharacterLook {
  skin: string
  top: string
  bottom: string
  hair: DirectorHairStyle
  hairColor: string
  head: number
  shoulders: number
  waist: number
  legs: number
}

export const DEFAULT_CHARACTER_LOOK: DirectorCharacterLook = {
  skin: '#c89676', top: '#4f8ef7', bottom: '#30343e', hair: 'short', hairColor: '#30241e',
  head: 1, shoulders: 1, waist: 1, legs: 1,
}

export const CHARACTER_PROPORTIONS = {
  head: '头部大小', shoulders: '肩宽', waist: '腰宽', legs: '腿长',
} as const
export const CHARACTER_LOOK_COLORS = { skin: '肤色', top: '上衣', bottom: '下装', hairColor: '发色' } as const

export const SCULPT_CONTROLS = [
  { key: 'taper', label: '收放上下轮廓', min: -0.8, max: 0.8, step: 0.01 },
  { key: 'bulge', label: '鼓起或收紧中段', min: -0.75, max: 0.75, step: 0.01 },
  { key: 'bend', label: '弯曲', min: -0.8, max: 0.8, step: 0.01 },
  { key: 'twist', label: '扭转（度）', min: -90, max: 90, step: 1 },
] as const

export type DirectorSculpt = Partial<Record<typeof SCULPT_CONTROLS[number]['key'], number>>
