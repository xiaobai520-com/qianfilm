<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import type { ImageAnnotations } from '@/types'
import { promptDialog } from '@/composables/confirm'
import { t } from '@/i18n'
import { mediaFallback } from '@/utils/media'
import CnIcon from './CnIcon.vue'

type Mark = ImageAnnotations['points'][number]
type Point = { x: number; y: number }
type Tool = 'dot' | 'arrow'
const markerOptions: Array<{ value: Tool; label: string; glyph: string }> = [
  { value: 'dot', label: '圆点', glyph: '●' },
  { value: 'arrow', label: '拖画箭头', glyph: '↗' },
]
const arrowRotation = { up: 0, right: 90, down: 180, left: 270 }
const props = defineProps<{ modelValue?: ImageAnnotations; src: string; image?: HTMLImageElement; active: boolean; hidden?: boolean; saving?: boolean; inlineName?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [value: ImageAnnotations | undefined] }>()
const frame = ref<{ width: number; height: number }>()
const tool = ref<Tool>('arrow')
const drag = ref<{ pointer: number; tail: Point; tip: Point }>()
const nameDraft = ref<{ mark: Mark; existing: boolean; name: string }>()
const nameInput = ref<HTMLInputElement>()
const source = computed(() => mediaFallback(props.src).split('?', 1)[0] || '')
const marks = computed<Mark[]>(() => {
  const annotations = props.modelValue
  if (!annotations || mediaFallback(annotations.source).split('?', 1)[0] !== source.value || !Array.isArray(annotations.points)) return []
  return annotations.points.filter((point) => point && typeof point.name === 'string' &&
    point.x >= 0 && point.x <= 100 && point.y >= 0 && point.y <= 100)
})
watch([source, () => props.active], () => {
  tool.value = 'arrow'
  drag.value = undefined
  nameDraft.value = undefined
})
let mounted = true
let naming = false
onBeforeUnmount(() => { mounted = false })

watch(() => props.image, (image, _, onCleanup) => {
  frame.value = undefined
  if (!image) return
  const measure = () => {
    if (!image.naturalWidth || !image.naturalHeight || !image.clientWidth || !image.clientHeight) {
      frame.value = undefined
      return
    }
    const scale = Math.min(image.clientWidth / image.naturalWidth, image.clientHeight / image.naturalHeight)
    frame.value = { width: image.naturalWidth * scale, height: image.naturalHeight * scale }
  }
  const observer = new ResizeObserver(measure)
  observer.observe(image)
  image.addEventListener('load', measure)
  image.addEventListener('error', measure)
  measure()
  onCleanup(() => {
    observer.disconnect()
    image.removeEventListener('load', measure)
    image.removeEventListener('error', measure)
  })
}, { immediate: true, flush: 'post' })

function save(points: Mark[]) {
  if (!props.active || props.saving) return
  emit('update:modelValue', points.length ? { source: source.value, points } : undefined)
}

function legacyRotation(mark: Mark) {
  return !mark.tail && mark.marker && mark.marker !== 'dot' ? arrowRotation[mark.marker] : undefined
}

function removeMark(id: string) {
  save(marks.value.filter((mark) => mark.id !== id))
}

async function nameMark(mark: Mark, existing = false) {
  if (!props.active || props.saving || naming || nameDraft.value) return
  if (props.inlineName) {
    nameDraft.value = { mark, existing, name: mark.name }
    await nextTick()
    nameInput.value?.select()
    return
  }
  const imageSource = source.value
  naming = true
  try {
    const name = await promptDialog(t('标注名称'), mark.name, { title: t(existing ? '修改标注' : '新增标注'), confirmText: t('保存') })
    if (!name || !mounted || !props.active || source.value !== imageSource) return
    saveName(mark, existing, name)
  } finally {
    naming = false
  }
}

function saveName(mark: Mark, existing: boolean, name: string) {
  const point = { ...mark, name }
  save(existing ? marks.value.map((item) => item.id === point.id ? point : item) : [...marks.value, point])
}

function submitName() {
  const draft = nameDraft.value
  const name = draft?.name.trim()
  if (!draft || !name) return
  nameDraft.value = undefined
  saveName(draft.mark, draft.existing, name)
}

function pointAt(event: MouseEvent): Point {
  const bounds = (event.currentTarget as HTMLElement).getBoundingClientRect()
  const percent = (value: number) => Math.round(Math.max(0, Math.min(1, value)) * 10000) / 100
  return { x: percent((event.clientX - bounds.left) / bounds.width), y: percent((event.clientY - bounds.top) / bounds.height) }
}

function addMark(event: MouseEvent) {
  if (!props.active || tool.value !== 'dot' || marks.value.length >= 100) return
  void nameMark({ id: crypto.randomUUID(), ...pointAt(event), name: '' })
}

function startArrow(event: PointerEvent) {
  if (!props.active || props.saving || tool.value !== 'arrow' || event.button !== 0 || drag.value || naming || nameDraft.value || marks.value.length >= 100) return
  const tail = pointAt(event)
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
  drag.value = { pointer: event.pointerId, tail, tip: tail }
}

function moveArrow(event: PointerEvent) {
  if (drag.value?.pointer === event.pointerId) drag.value.tip = pointAt(event)
}

function cancelArrow(event: PointerEvent) {
  if (drag.value?.pointer === event.pointerId) drag.value = undefined
}

function finishArrow(event: PointerEvent) {
  const draft = drag.value
  if (!draft || draft.pointer !== event.pointerId) return
  drag.value = undefined
  const tip = pointAt(event)
  const bounds = (event.currentTarget as HTMLElement).getBoundingClientRect()
  const dx = (tip.x - draft.tail.x) * bounds.width / 100
  const dy = (tip.y - draft.tail.y) * bounds.height / 100
  if (Math.hypot(dx, dy) < 6) return
  void nameMark({ id: crypto.randomUUID(), ...tip, tail: draft.tail, name: '' })
}

function arrowPath(tail: Point, tip: Point) {
  if (!frame.value) return ''
  const { width, height } = frame.value
  const x = tip.x * width / 100
  const y = tip.y * height / 100
  const fromX = tail.x * width / 100
  const fromY = tail.y * height / 100
  const distance = Math.hypot(x - fromX, y - fromY)
  if (!distance) return ''
  const head = Math.min(12, distance * .35)
  const u = (x - fromX) / distance * head
  const v = (y - fromY) / distance * head
  return `M${fromX} ${fromY}L${x} ${y}M${x - u + v / 2} ${y - v - u / 2}L${x} ${y}L${x - u - v / 2} ${y - v + u / 2}`
}
</script>

<template>
  <div v-if="frame && !hidden && (active || marks.length)" class="img-annotation-frame nodrag nopan"
    :class="{ 'is-active': active }" :style="{ width: `${frame.width}px`, height: `${frame.height}px` }"
    @pointerdown.self.stop="startArrow" @pointermove="moveArrow" @pointerup="finishArrow"
    @pointercancel="cancelArrow" @lostpointercapture="cancelArrow" @click.self.stop="addMark">
    <svg class="img-drawn-arrows" :viewBox="`0 0 ${frame.width} ${frame.height}`" aria-hidden="true">
      <template v-for="mark in marks" :key="mark.id">
        <path v-if="mark.tail" :d="arrowPath(mark.tail, mark)" />
      </template>
      <path v-if="drag" :d="arrowPath(drag.tail, drag.tip)" />
    </svg>
    <div v-for="mark in marks" :key="mark.id" class="img-annotation-mark"
      :class="{ 'is-left': mark.x > 50, 'is-above': mark.y > 80 }" :style="{ left: `${mark.x}%`, top: `${mark.y}%` }">
      <svg v-if="legacyRotation(mark) !== undefined" class="img-annotation-arrow" viewBox="0 0 40 40"
        :style="{ rotate: `${legacyRotation(mark)}deg` }" aria-hidden="true">
        <path d="M20 36V20m-6 6 6-6 6 6" />
      </svg>
      <i v-else-if="!mark.tail" aria-hidden="true" />
      <div class="img-annotation-label">
        <span v-if="!active" :title="mark.name">{{ mark.name }}</span>
        <button v-else type="button" class="img-annotation-name" :title="mark.name" @click.stop="nameMark(mark, true)">{{ mark.name }}</button>
        <button v-if="active" type="button" :aria-label="t('删除标注：{0}', mark.name)"
          @click.stop="removeMark(mark.id)"><CnIcon name="x" :size="11" /></button>
      </div>
    </div>
  </div>
  <form v-if="nameDraft && active && !hidden" class="img-annotation-tools img-annotation-form nodrag nopan"
    @submit.prevent.stop="submitName" @keydown.esc.stop.prevent="nameDraft = undefined" @pointerdown.stop @click.stop>
    <input ref="nameInput" v-model="nameDraft.name" maxlength="120" required :placeholder="t('标注名称')" :aria-label="t('标注名称')" />
    <button type="submit" :disabled="!nameDraft.name.trim()">{{ t('保存') }}</button>
    <button type="button" :aria-label="t('取消')" @click="nameDraft = undefined"><CnIcon name="x" :size="12" /></button>
  </form>
  <div v-else-if="active && !hidden" class="img-annotation-tools nodrag nopan" @pointerdown.stop @click.stop>
    <div class="img-annotation-styles" role="group" :aria-label="t('标注样式')">
      <button v-for="option in markerOptions" :key="option.value" type="button" :aria-label="t(option.label)"
        :title="t(option.label)" :aria-pressed="tool === option.value" @click="tool = option.value">{{ option.glyph }}</button>
    </div>
    <span role="status">{{ t(marks.length >= 100 ? '已达到标注数量上限' : tool === 'arrow' ? '从箭尾拖到指向的位置' : '点击图片添加标注') }}</span>
  </div>
</template>

<style scoped>
.img-annotation-frame { position: absolute; z-index: 3; top: 50%; left: 50%; transform: translate(-50%, -50%); pointer-events: none; }
.img-annotation-frame.is-active { cursor: crosshair; pointer-events: auto; touch-action: none; }
.img-annotation-mark { position: absolute; width: 0; height: 0; }
.img-annotation-mark i { position: absolute; width: 10px; height: 10px; box-sizing: border-box; transform: translate(-50%, -50%); background: #76deff; border: 2px solid #172732; border-radius: 50%; box-shadow: 0 0 0 1px #fff9; }
.img-annotation-arrow { position: absolute; top: -20px; left: -20px; width: 40px; height: 40px; fill: none; stroke: #76deff; stroke-width: 2.8; stroke-linecap: round; stroke-linejoin: round; filter: drop-shadow(0 1px 2px #000); }
.img-drawn-arrows { position: absolute; inset: 0; width: 100%; height: 100%; overflow: visible; pointer-events: none; fill: none; stroke: #76deff; stroke-width: 2.8; stroke-linecap: round; stroke-linejoin: round; filter: drop-shadow(0 1px 2px #000); }
.img-annotation-label { position: absolute; top: 6px; left: 6px; display: flex; align-items: center; max-width: 150px; width: max-content; padding: 3px 5px; border: 1px solid #fff3; border-radius: 5px; color: #fff; background: #171b20e8; font: 11px/1.35 system-ui, sans-serif; }
.img-annotation-mark.is-left .img-annotation-label { left: auto; right: 6px; }
.img-annotation-mark.is-above .img-annotation-label { top: auto; bottom: 6px; }
.img-annotation-label span, .img-annotation-name { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.img-annotation-label button { padding: 0 2px; background: transparent; color: inherit; border: 0; font: inherit; cursor: pointer; }
.img-annotation-label button:hover { color: #76deff; }
.img-annotation-tools { position: absolute; z-index: 5; bottom: 7px; left: 50%; transform: translateX(-50%); display: grid; justify-items: center; gap: 2px; max-width: calc(100% - 10px); padding: 4px; border-radius: 7px; color: #eee; background: #171b20ed; font-size: 10px; }
.img-annotation-tools [role='status'] { max-width: 115px; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.img-annotation-styles { display: flex; gap: 2px; }
.img-annotation-styles button { width: 21px; height: 21px; padding: 0; border: 0; border-radius: 4px; background: transparent; color: #eee; font: 14px system-ui, sans-serif; cursor: pointer; }
.img-annotation-styles button:hover, .img-annotation-styles button[aria-pressed='true'] { background: #36525f; color: #a3e9ff; }
.img-annotation-form { display: flex; width: max-content; align-items: center; gap: 4px; }
.img-annotation-form input { width: 100px; min-width: 0; padding: 4px; border: 1px solid #666; border-radius: 4px; color: #eee; background: #24282e; }
.img-annotation-form button { flex: none; padding: 4px; color: #eee; background: #36525f; border: 0; border-radius: 4px; cursor: pointer; }
</style>
