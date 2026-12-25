<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { AlignCenter, AlignLeft, AlignRight, ChevronDown } from 'lucide-vue-next'
import type { TimelineClip, TimelineSubtitle } from '@/canvas3/adapter'
import { timelineFonts, timelineSubtitleStyle } from '@/canvas3/timelineWorkspace'

type SubtitleStyle = typeof timelineSubtitleStyle
type NumericStyle = { [Key in keyof SubtitleStyle]: SubtitleStyle[Key] extends number ? Key : never }[keyof SubtitleStyle]
type ClipField = 'start' | 'end' | 'speed' | 'volume' | 'at'
const props = defineProps<{
  cue?: TimelineSubtitle
  cueIndex: number
  clip?: TimelineClip
  clipLabel?: string
  audio: boolean
  locked: boolean
  duration: number
}>()
const emit = defineEmits<{
  cueChange: [changes: Partial<TimelineSubtitle>]
  styleChange: [changes: Partial<SubtitleStyle>, all: boolean]
  clipChange: [field: ClipField, event: Event]
}>()
const applyAll = ref(true)
const text = ref('')
watch(() => [props.cueIndex, props.cue?.text] as const, ([, value]) => { text.value = value ?? '' }, { immediate: true })
const style = computed(() => ({ ...timelineSubtitleStyle, ...props.cue?.style }))
const clipFields = [
  { key: 'at', label: '位置', min: 0, max: 599, step: 0.1, unit: '秒' },
  { key: 'start', label: '入点', min: 0, step: 0.01, unit: '秒' },
  { key: 'end', label: '出点（0 为结尾）', min: 0, step: 0.01, unit: '秒' },
  { key: 'speed', label: '倍速', min: 0.5, max: 2, step: 0.1, unit: '×' },
  { key: 'volume', label: '音量', min: 0, max: 1, step: 0.05, unit: '' },
] as const
const sections: { title: string; fields: { key: NumericStyle; label: string; min: number; max: number; step: number; unit: string }[] }[] = [
  { title: '文字样式', fields: [
    { key: 'size', label: '字号', min: 8, max: 200, step: 1, unit: 'px' },
    { key: 'spacing', label: '字间距', min: -10, max: 50, step: 0.5, unit: 'px' },
    { key: 'lineHeight', label: '行高倍数', min: 0.1, max: 3, step: 0.1, unit: '' },
  ] },
  { title: '描边', fields: [
    { key: 'strokeWidth', label: '描边粗细', min: 0, max: 12, step: 0.5, unit: 'px' },
    { key: 'strokeOpacity', label: '描边不透明度', min: 0, max: 100, step: 1, unit: '%' },
  ] },
  { title: '位置与对齐', fields: [
    { key: 'position', label: '垂直位置', min: 0, max: 100, step: 1, unit: '%' },
    { key: 'width', label: '文本框宽度', min: 5, max: 100, step: 1, unit: '%' },
  ] },
]
const alignments = [{ key: 'left', label: '左对齐', icon: AlignLeft }, { key: 'center', label: '居中', icon: AlignCenter }, { key: 'right', label: '右对齐', icon: AlignRight }] as const

function changeStyle(changes: Partial<SubtitleStyle>) { emit('styleChange', changes, applyAll.value) }
function colorChange(key: 'color' | 'stroke', event: Event) {
  const field = event.target as HTMLInputElement
  const value = '#' + field.value.trim().replace(/^#/, '')
  if (/^#[\da-f]{6}$/i.test(value)) changeStyle({ [key]: value })
  else field.value = style.value[key].slice(1).toUpperCase()
}
function numberChange(key: NumericStyle, min: number, max: number, event: Event) {
  const field = event.target as HTMLInputElement
  const limit = key === 'strokeWidth' ? Math.min(max, style.value.size / 2) : max
  if (!Number.isFinite(field.valueAsNumber)) { field.value = String(style.value[key]); return }
  const value = Math.max(min, Math.min(limit, field.valueAsNumber))
  field.value = String(value)
  changeStyle({ [key]: value, ...(key === 'size' && style.value.strokeWidth > value / 2 ? { strokeWidth: value / 2 } : {}) })
}
function changeText() {
  if (text.value.trim()) emit('cueChange', { text: text.value.trim() })
  else text.value = props.cue?.text || ''
}
function changeTime(key: 'start' | 'end', event: Event) {
  const field = event.target as HTMLInputElement
  const cue = props.cue
  if (!cue) return
  const value = field.valueAsNumber
  const start = key === 'start' ? value : cue.start
  const end = key === 'end' ? value : cue.end
  if (!Number.isFinite(value) || start < 0 || end > props.duration + 0.001 || end - start < 0.04) {
    field.value = String(cue[key])
    return
  }
  emit('cueChange', { [key]: value })
}
</script>

<template>
  <aside class="clip-settings" aria-label="片段设置">
    <h2>片段设置</h2>
    <div v-if="cue" class="settings-scroll" :key="`subtitle:${cueIndex}`">
      <section class="settings-section">
        <div class="settings-heading"><h3>字幕内容</h3><button type="button" class="subtitle-switch" role="switch" aria-label="显示字幕" :aria-checked="!cue.hidden" :disabled="locked" @click="emit('cueChange', { hidden: !cue.hidden })" /></div>
        <label class="settings-vertical">字幕文本
          <span class="subtitle-textbox"><textarea v-model="text" aria-label="字幕文本" maxlength="100" :disabled="locked" @change="changeText" /><small>{{ text.length }}/100</small></span>
        </label>
      </section>
      <details v-for="(section, index) in sections" :key="section.title" class="settings-section" open>
        <summary>{{ section.title }}<ChevronDown /></summary>
        <label v-if="index === 0" class="settings-vertical">字体
          <select :value="style.font" :disabled="locked" @change="changeStyle({ font: ($event.target as HTMLSelectElement).value })">
            <option v-for="(_, name) in timelineFonts" :key="name" :value="name">{{ name }}</option>
          </select>
        </label>
        <div v-if="index === 1" class="settings-field">
          <span>描边颜色</span><input type="color" aria-label="描边颜色" :value="style.stroke" :disabled="locked" @change="colorChange('stroke', $event)" />
          <input type="text" aria-label="描边颜色十六进制" maxlength="7" :value="style.stroke.slice(1).toUpperCase()" :disabled="locked" @change="colorChange('stroke', $event)" />
        </div>
        <template v-for="field in section.fields" :key="field.key">
          <div class="settings-field">
            <span>{{ field.label }}</span>
            <input type="range" :aria-label="field.label" :min="field.min" :max="field.max" :step="field.step" :value="style[field.key]" :disabled="locked" @change="numberChange(field.key, field.min, field.max, $event)" />
            <label class="settings-number"><input type="number" :aria-label="`${field.label}数值`" :min="field.min" :max="field.max" :step="field.step" :value="style[field.key]" :disabled="locked" @change="numberChange(field.key, field.min, field.max, $event)" /><small>{{ field.unit }}</small></label>
          </div>
          <template v-if="field.key === 'size'">
            <div class="settings-field">
              <span>字体颜色</span><input type="color" aria-label="字体颜色" :value="style.color" :disabled="locked" @change="colorChange('color', $event)" />
              <input type="text" aria-label="字体颜色十六进制" maxlength="7" :value="style.color.slice(1).toUpperCase()" :disabled="locked" @change="colorChange('color', $event)" />
            </div>
            <label class="settings-toggle">粗体<input type="checkbox" :checked="style.bold" :disabled="locked" @change="changeStyle({ bold: ($event.target as HTMLInputElement).checked })" /></label>
            <label class="settings-toggle">斜体<input type="checkbox" :checked="style.italic" :disabled="locked" @change="changeStyle({ italic: ($event.target as HTMLInputElement).checked })" /></label>
          </template>
        </template>
        <div v-if="index === 2" class="settings-toggle">对齐方式
          <span class="alignments" role="group" aria-label="对齐方式">
            <button v-for="item in alignments" :key="item.key" type="button" :aria-label="item.label" :aria-pressed="style.align === item.key" :disabled="locked" @click="changeStyle({ align: item.key })"><component :is="item.icon" /><span v-if="style.align === item.key">{{ item.label }}</span></button>
          </span>
        </div>
      </details>
      <details class="settings-section" open>
        <summary>应用范围<ChevronDown /></summary>
        <label class="settings-apply"><input v-model="applyAll" type="checkbox" />应用到全部字幕</label>
      </details>
      <details class="settings-section">
        <summary>字幕时间<ChevronDown /></summary>
        <div v-for="key in (['start', 'end'] as const)" :key="key" class="settings-toggle">
          <label>{{ key === 'start' ? '开始时间' : '结束时间' }}<input type="number" min="0" :max="duration" step="0.01" :value="cue[key]" :disabled="locked" @change="changeTime(key, $event)" /></label>
        </div>
      </details>
    </div>
    <div v-else-if="clip" class="settings-scroll">
      <section class="settings-section">
        <div class="settings-heading"><h3>{{ audio ? '音频片段' : '视频片段' }}</h3></div>
        <p class="settings-media-name">{{ clipLabel }}</p>
        <label v-for="field in clipFields.filter((item) => item.key !== 'at' || audio)" :key="field.key" class="settings-toggle">
          {{ field.label }}<span class="settings-number"><input type="number" :min="field.min" :max="'max' in field ? field.max : undefined" :step="field.step" :value="clip[field.key] ?? 0" :disabled="locked" @change="emit('clipChange', field.key, $event)" /><small>{{ field.unit }}</small></span>
        </label>
      </section>
    </div>
    <p v-else class="settings-empty">选择时间线中的片段进行编辑</p>
  </aside>
</template>

<style scoped>
.clip-settings { height: 100%; min-width: 0; min-height: 0; display: flex; flex-direction: column; }
.clip-settings h2 { margin: 0; padding: 21px 24px 14px; font-size: 14px; font-weight: 520; }
.settings-scroll { flex: 1; min-height: 0; overflow: auto; padding: 0 17px 16px; scrollbar-width: thin; scrollbar-color: #393939 transparent; }
.settings-section { padding: 12px 7px 24px; margin: 0; border-bottom: 1px solid #262626; }
.settings-section + .settings-section { padding-top: 15px; }
.settings-heading, .settings-section summary { display: flex; align-items: center; justify-content: space-between; color: #f0f0f0; font-size: 13px; }
.settings-heading h3 { font-size: inherit; font-weight: 520; margin: 0; }
.settings-section summary { cursor: pointer; list-style: none; height: 27px; margin-bottom: 7px; }
.settings-section summary svg { width: 13px; height: 13px; }
.settings-section[open] summary svg { rotate: 180deg; }
.settings-vertical { display: flex; flex-direction: column; gap: 6px; margin: 11px 4px 0; color: #c6c6c6; }
.subtitle-textbox { position: relative; min-width: 0; display: block; }
.subtitle-textbox textarea { display: block; width: 100%; height: 136px; resize: vertical; border: 1px solid #333; border-radius: 8px; padding: 13px 12px 22px; background: #292929; color: #f5f5f5; font: inherit; }
.subtitle-textbox small { position: absolute; right: 10px; bottom: 9px; pointer-events: none; color: #858585; }
.subtitle-switch { position: relative; width: 24px; height: 15px; display: block; border: 0; border-radius: 100px; cursor: pointer; background: #484848; }
.subtitle-switch[aria-checked=true] { background: #009efa; }
.subtitle-switch::after { content: ''; position: absolute; width: 11px; height: 11px; border-radius: 50%; background: #fff; top: 2px; left: 2px; }
.subtitle-switch[aria-checked=true]::after { left: 11px; }
.settings-vertical select, .settings-field input[type=text], .settings-toggle input[type=number], .settings-number { height: 36px; min-width: 0; padding: 0 10px; color: #f0f0f0; border: 1px solid #363636; border-radius: 8px; background: #292929; font: inherit; }
.settings-vertical select { width: 100%; border-color: #606060; background: #252525; }
.settings-field { display: grid; grid-template-columns: minmax(0, 1fr) minmax(24px, .98fr) minmax(56px, 90px); gap: 12px; align-items: center; margin-top: 12px; color: #c6c6c6; }
.settings-field:has(input[type=color]) { grid-template-columns: minmax(0, 1fr) 28px minmax(0, 1.6fr); }
.settings-field input[type=range] { width: 100%; min-width: 0; }
.settings-field input[type=color] { width: 28px; height: 28px; padding: 0; border: 0; border-radius: 5px; cursor: pointer; }
.settings-field input[type=color]::-webkit-color-swatch-wrapper { padding: 0; }
.settings-field input[type=color]::-webkit-color-swatch { border-radius: 5px; border-color: #444; }
.settings-number { display: flex; align-items: center; gap: 4px; }
.settings-number input { min-width: 0; width: 100%; color: inherit; background: transparent; border: 0; padding: 0; font: inherit; appearance: textfield; }
.settings-number input::-webkit-inner-spin-button { appearance: none; }
.settings-number small { font-size: 12px; color: #8b8b8b; }
.settings-toggle, .settings-toggle > label, .settings-apply { display: flex; justify-content: space-between; align-items: center; gap: 8px; color: #c6c6c6; margin-top: 12px; }
.settings-toggle > label { width: 100%; margin-top: 0; }
.settings-toggle input[type=number], .settings-toggle .settings-number { width: 94px; }
.settings-toggle .settings-number input { width: 100%; height: auto; padding: 0; background: transparent; border: 0; }
.alignments { display: flex; gap: 3px; }
.alignments button { display: flex; align-items: center; gap: 4px; color: inherit; background: transparent; border: 0; border-radius: 5px; padding: 4px; white-space: nowrap; cursor: pointer; font: inherit; }
.alignments button[aria-pressed=true] { background: #313131; color: #fff; }
.alignments svg { width: 14px; height: 14px; }
.settings-apply { justify-content: flex-start; }
.settings-empty, .settings-media-name { color: #959595; overflow-wrap: anywhere; }
.settings-empty { padding: 0 24px; }
@media(max-width: 920px) { .clip-settings h2 { padding: 14px 12px 3px; } .settings-scroll { padding-inline: 7px; } .settings-field { gap: 5px; grid-template-columns: minmax(0, 1fr) minmax(24px, .65fr) 47px; } .settings-number { padding-inline: 5px; } }
</style>
