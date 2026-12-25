import http from '@/api/http'
import { mediaUrl } from '@/utils/media'

export interface ManagedCanvasTemplate {
  id: string
  name: string
  description: string
  image: string
  imageUrl?: string
  prompt: string
  sceneGridCount?: 1 | 6 | 9 | 12
}

export async function loadManagedTemplates(kind: 'character' | 'shot' | 'movement' | 'scene-rule') {
  const { data } = await http.get<{ templates: ManagedCanvasTemplate[] }>('/canvas/templates', { params: { kind } })
  if (!Array.isArray(data?.templates)) throw new Error('后台返回的模板列表格式不正确')
  return data.templates.map((item) => ({ ...item, image: mediaUrl(item.imageUrl || item.image) }))
}
