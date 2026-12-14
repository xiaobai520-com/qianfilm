/**
 * 节点数据类型体系（照搬 Toonflow 的 nodeScaffold/connection.ts）。
 *
 * 为什么不用「一个节点一个端口名」的旧做法：
 * 旧画布是 out-text / out-image 这种「按节点种类定死端口」，
 * 结果同样是 image 输出，图片节点和生成节点却要各写一套；
 * 而连线是否合法靠硬编码的 kind 表判断，加一种节点就要改三处。
 *
 * Toonflow 的做法是给端口标**数据类型**（STRING / IMAGE / VIDEO / AUDIO / FILE），
 * 连线的合法性只比类型，与节点种类无关。于是「图片→视频」这条规则
 * 对任何能出图的节点都成立，新节点接进来零改动。
 */

/** 端口数据类型。末尾的 `string & {}` 保留扩展位（自定义 MIME 类）。 */
export type NodeDataType =
  | 'STRING'
  | 'INT'
  | 'FLOAT'
  | 'BOOLEAN'
  | 'IMAGE'
  | 'MASK'
  | 'LATENT'
  | 'AUDIO'
  | 'VIDEO'
  | 'FILE'
  | 'MODEL'
  | 'CLIP'
  | 'VAE'
  | 'CONDITIONING'
  | '*'
  | (string & {})

/** 端口声明：id 是 handle id，type 决定左右侧，dataType 决定能接什么。 */
export interface NodeHandle {
  id: string
  type: 'source' | 'target'
  dataType: NodeDataType | NodeDataType[]
  label?: string
}

/** 产物值：媒体类带 url + mimeType，标量类直接是原值。 */
export type NodeMediaValue = { url: string; mimeType: string }

export type NodeValueMap = {
  STRING: string
  INT: number
  FLOAT: number
  BOOLEAN: boolean
  IMAGE: NodeMediaValue
  MASK: NodeMediaValue
  VIDEO: NodeMediaValue
  AUDIO: NodeMediaValue
  FILE: NodeMediaValue
}

export type NodeOutput = {
  [T in keyof NodeValueMap]: { dataType: T; value: NodeValueMap[T] }
}[keyof NodeValueMap]

export type NodeOutputs = Record<string, NodeOutput | undefined>

/** 节点的 data 形状（与 Toonflow 一致）。 */
export interface NodeData {
  label?: string
  handles?: NodeHandle[]
  outputs?: NodeOutputs
}

/** dataType 可能写成 "IMAGE,VIDEO" 这种逗号串，统一拆成数组。 */
function getDataTypes(dataType: NodeHandle['dataType']): string[] {
  const types = Array.isArray(dataType) ? dataType : [dataType]
  if (!types.every((type) => typeof type === 'string')) return []
  return types
    .flatMap((type) => type.split(','))
    .map((type) => type.trim())
    .filter(Boolean)
}

/** 两个端口能不能连：任一侧是 `*`，或存在交集。 */
export function isTypeCompatible(sourceType: NodeHandle['dataType'], targetType: NodeHandle['dataType']): boolean {
  const sourceTypes = getDataTypes(sourceType)
  const targetTypes = getDataTypes(targetType)
  return (
    sourceTypes.length > 0 &&
    targetTypes.length > 0 &&
    (sourceTypes.includes('*') ||
      targetTypes.includes('*') ||
      sourceTypes.some((type) => targetTypes.includes(type)))
  )
}

/**
 * 校验一个产物值是否合乎它声明的类型。
 *
 * 为什么要在保存前验：结构体的 value 如果格式歪掉（比如 IMAGE 给了空 url），
 * 下游「运行」会拿到一个空串去请求模型，报错信息完全指不到根因。
 * 这里提前丢成 undefined，节点就显示「没有产物」而不是「产物是坏的」。
 */
export function isNodeOutput(output: unknown): output is NodeOutput {
  if (!output || typeof output !== 'object' || !('dataType' in output) || !('value' in output)) return false
  const { dataType, value } = output as { dataType: string; value: unknown }
  switch (dataType) {
    case 'STRING':
      return typeof value === 'string'
    case 'BOOLEAN':
      return typeof value === 'boolean'
    case 'INT':
      return typeof value === 'number' && Number.isSafeInteger(value)
    case 'FLOAT':
      return typeof value === 'number' && Number.isFinite(value)
    case 'IMAGE':
    case 'MASK':
    case 'VIDEO':
    case 'AUDIO':
    case 'FILE': {
      const mediaType = dataType === 'MASK' ? 'image' : dataType.toLowerCase()
      return (
        !!value &&
        typeof value === 'object' &&
        'url' in value &&
        typeof (value as NodeMediaValue).url === 'string' &&
        !!(value as NodeMediaValue).url.trim() &&
        'mimeType' in value &&
        typeof (value as NodeMediaValue).mimeType === 'string' &&
        (dataType === 'FILE'
          ? /^[^/\s]+\/[^/\s]+$/.test((value as NodeMediaValue).mimeType)
          : (value as NodeMediaValue).mimeType.startsWith(`${mediaType}/`) &&
            (value as NodeMediaValue).mimeType.length > mediaType.length + 1)
      )
    }
    default:
      return false
  }
}

/** 端口类型的中文名（菜单、连线提示用）。 */
export const DATA_TYPE_LABEL: Record<string, string> = {
  STRING: '文本',
  INT: '整数',
  FLOAT: '小数',
  BOOLEAN: '布尔',
  IMAGE: '图片',
  MASK: '蒙版',
  LATENT: '潜空间',
  AUDIO: '音频',
  VIDEO: '视频',
  FILE: '文件',
  MODEL: '模型',
  CLIP: 'CLIP',
  VAE: 'VAE',
  CONDITIONING: '条件',
  '*': '任意',
}

/** 端口着色：连线时一眼看出「这条线能传什么」。 */
export const DATA_TYPE_COLOR: Record<string, string> = {
  STRING: '#7aa2f7',
  IMAGE: '#52cbb7',
  VIDEO: '#e2b76c',
  AUDIO: '#c678dd',
  FILE: '#8b9199',
  MASK: '#52cbb7',
}

export function dataTypeColor(dataType: NodeHandle['dataType']): string {
  const first = getDataTypes(dataType)[0] || '*'
  return DATA_TYPE_COLOR[first] || 'var(--cn-line-strong)'
}

export function dataTypeText(dataType: NodeHandle['dataType']): string {
  return getDataTypes(dataType)
    .map((type) => DATA_TYPE_LABEL[type] || type)
    .join(' / ')
}
