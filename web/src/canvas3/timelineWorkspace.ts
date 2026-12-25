import type { InjectionKey, Ref } from 'vue'
import type { TimelineSubtitle } from './adapter'

export const timelineWorkspaceKey: InjectionKey<{
  request: Ref<string>
  chatTarget: Ref<HTMLElement | undefined>
  openChat: (nodeId?: string, label?: string) => void
}> = Symbol('timelineWorkspace')

export interface TimelineAsset {
  id: string
  kind: 'video' | 'audio' | 'image'
  label: string
  url: string
  nodeId?: string
  thumbnail?: string
  duration?: number
  tags?: string[]
  added?: boolean
}

export const timelineSubtitleStyle: Required<NonNullable<TimelineSubtitle['style']>> = {
  font: '宋体', size: 48, color: '#ffffff', bold: false, italic: false,
  spacing: 0, lineHeight: 1.2, stroke: '#000000', strokeWidth: 0, strokeOpacity: 100,
  position: 90, width: 90, align: 'center',
}

export const timelineFonts: Record<string, string> = {
  宋体: 'SimSun, Songti SC, Noto Serif CJK SC, serif',
  黑体: 'Microsoft YaHei, PingFang SC, Noto Sans CJK SC, sans-serif',
  Arial: 'Arial, sans-serif',
}
