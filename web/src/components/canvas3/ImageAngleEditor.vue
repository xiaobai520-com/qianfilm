<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { ArrowUp, ChevronDown, ChevronLeft, ChevronRight, ChevronUp, RotateCcw, X, Zap } from 'lucide-vue-next'
import { DEFAULT_IMAGE_ANGLE, IMAGE_ANGLE_PRESETS, type ImageAngleSettings, type ImageAngleRequest } from '@/canvas3/imageAngles'
import { mediaFallback } from '@/utils/media'

const props = defineProps<{
  src: string
  anchor?: HTMLElement
  disabled?: boolean
  generate: (request: ImageAngleRequest) => Promise<boolean>
}>()
const emit = defineEmits<{ close: [] }>()
const panel = ref<HTMLElement>()
const scene = ref<HTMLElement>()
const settings = reactive<ImageAngleSettings>({ ...DEFAULT_IMAGE_ANGLE })
const preset = ref('自定义')
const busy = ref(false)
const error = ref('')
const location = ref({ left: 16, top: 16 })
const canSubmit = computed(() => !props.disabled && !busy.value && !!props.src)
const cameraOrbit = computed(() => ({ transform: `rotateY(${settings.azimuth}deg) rotateX(${settings.elevation}deg)` }))
const cameraPosition = computed(() => {
  const distance = [116, 88, 60][settings.zoom / 5]
  return { transform: `translateZ(${distance}px) rotateZ(${settings.roll}deg)` }
})
const cubeView = computed(() => ({ transform: `rotateX(${settings.elevation * .22}deg) rotateY(${-settings.azimuth * .25}deg)` }))
const faces = [
  { cls: 'front', text: '' },
  { cls: 'back', text: 'B' },
  { cls: 'right', text: 'R' },
  { cls: 'left', text: 'L' },
  { cls: 'top', text: 'T' },
  { cls: 'bottom', text: 'B' },
]
const latitude = [-60, -30, 0, 30, 60].map((degrees) => {
  const radians = degrees * Math.PI / 180
  return { degrees, size: 184 * Math.cos(radians), y: 92 * Math.sin(radians) }
})
const fields = [
  { key: 'azimuth', label: '水平环绕', min: 0, max: 345, step: 15 },
  { key: 'elevation', label: '垂直俯仰', min: -90, max: 90, step: 15 },
  { key: 'zoom', label: '景别缩放', min: 0, max: 10, step: 5 },
] as const

function valueLabel(key: 'azimuth' | 'elevation' | 'zoom') {
  return key === 'zoom' ? ['全景', '中景', '近景'][settings.zoom / 5] : `${settings[key]}°`
}

function trackStyle(min: number, max: number, value: number) {
  const percent = (value - min) / (max - min) * 100
  const neutral = min < 0 ? 50 : 0
  const from = Math.min(neutral, percent)
  const to = Math.max(neutral, percent)
  return { background: `linear-gradient(to right, #3d4149 ${from}%, #a78bfa ${from}% ${to}%, #3d4149 ${to}%)` }
}

function setPreset(label: string, values: Partial<ImageAngleSettings>) {
  preset.value = label
  if (label !== '自定义') Object.assign(settings, DEFAULT_IMAGE_ANGLE, values)
}

function reset() {
  Object.assign(settings, DEFAULT_IMAGE_ANGLE)
  preset.value = '自定义'
  error.value = ''
}

function changeAngle(axis: 'azimuth' | 'elevation', value: number) {
  preset.value = '自定义'
  const snapped = Math.round(value / 15) * 15
  settings[axis] = axis === 'azimuth'
    ? ((snapped % 360) + 360) % 360
    : Math.max(-90, Math.min(90, snapped))
}

const drag = ref<{ pointerId: number; x: number; y: number; azimuth: number; elevation: number }>()
function startDrag(event: PointerEvent) {
  if (!event.isPrimary || event.button !== 0 || busy.value || (event.target as Element).closest('button')) return
  scene.value?.setPointerCapture(event.pointerId)
  scene.value?.focus({ preventScroll: true })
  drag.value = { pointerId: event.pointerId, x: event.clientX, y: event.clientY, azimuth: settings.azimuth, elevation: settings.elevation }
  event.preventDefault()
}
function moveDrag(event: PointerEvent) {
  const origin = drag.value
  if (!origin || origin.pointerId !== event.pointerId) return
  changeAngle('azimuth', origin.azimuth + (event.clientX - origin.x) * .75)
  changeAngle('elevation', origin.elevation - (event.clientY - origin.y) * .75)
}
function stopDrag() { drag.value = undefined }
function imageError(event: Event) {
  const image = event.target as HTMLImageElement
  const fallback = mediaFallback(props.src)
  if (fallback && image.getAttribute('src') !== fallback) image.src = fallback
}
function sceneKeys(event: KeyboardEvent) {
  const directions: Record<string, () => void> = {
    ArrowLeft: () => changeAngle('azimuth', settings.azimuth - 15),
    ArrowRight: () => changeAngle('azimuth', settings.azimuth + 15),
    ArrowUp: () => changeAngle('elevation', settings.elevation + 15),
    ArrowDown: () => changeAngle('elevation', settings.elevation - 15),
  }
  if (!directions[event.key] || busy.value) return
  event.preventDefault()
  directions[event.key]()
}

function placePanel() {
  const element = panel.value
  if (!element) return
  const rect = props.anchor?.getBoundingClientRect()
  const bounds = element.getBoundingClientRect()
  const center = rect ? rect.left + rect.width / 2 : innerWidth / 2
  const above = rect ? rect.top - bounds.height - 12 : (innerHeight - bounds.height) / 2
  const top = rect && above < 12 ? rect.bottom + 12 : above
  location.value = {
    left: Math.max(12, Math.min(center - bounds.width / 2, innerWidth - bounds.width - 12)),
    top: Math.max(12, Math.min(top, innerHeight - bounds.height - 12)),
  }
}

function outside(event: PointerEvent) {
  const target = event.target as Element
  if (busy.value || panel.value?.contains(target) || props.anchor?.contains(target) || target.closest('dialog')) return
  emit('close')
}
function escape(event: KeyboardEvent) {
  if (event.key !== 'Escape' || document.querySelector('dialog[open]')) return
  event.preventDefault()
  event.stopImmediatePropagation()
  if (!busy.value) emit('close')
}
async function submit() {
  if (!canSubmit.value) return
  busy.value = true
  error.value = ''
  try {
    const accepted = await props.generate({ source: props.src, settings: { ...settings } })
    if (accepted) emit('close')
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : '提交失败'
  } finally { busy.value = false }
}

let resizeObserver: ResizeObserver | undefined
onMounted(() => {
  placePanel()
  panel.value?.focus({ preventScroll: true })
  resizeObserver = new ResizeObserver(placePanel)
  if (panel.value) resizeObserver.observe(panel.value)
  window.addEventListener('resize', placePanel)
  window.addEventListener('pointerdown', outside, true)
  window.addEventListener('keydown', escape, true)
})
onBeforeUnmount(() => {
  resizeObserver?.disconnect()
  window.removeEventListener('resize', placePanel)
  window.removeEventListener('pointerdown', outside, true)
  window.removeEventListener('keydown', escape, true)
  props.anchor?.focus({ preventScroll: true })
})
</script>

<template>
  <Teleport to="body">
    <section ref="panel" class="angle-editor nodrag nopan nowheel" role="dialog" aria-modal="false" aria-label="多角度编辑器"
      tabindex="-1" data-image-angle-editor :style="{ left: `${location.left}px`, top: `${location.top}px` }"
      @pointerdown.stop @wheel.stop @keydown.stop>
      <header class="angle-header">
        <h2>多角度编辑器</h2>
        <button type="button" aria-label="关闭多角度编辑器" :disabled="busy" @click="emit('close')"><X /></button>
      </header>
      <fieldset :disabled="busy" class="angle-content">
        <nav class="angle-presets" aria-label="视角预设">
          <button v-for="item in IMAGE_ANGLE_PRESETS" :key="item.label" type="button"
            :aria-pressed="preset === item.label" @click="setPreset(item.label, item.values)">
            {{ item.label }}
          </button>
        </nav>
        <div class="angle-body">
          <div ref="scene" class="angle-scene" :class="{ dragging: drag, fisheye: settings.lens === 'fisheye' }" tabindex="0" role="group" aria-label="拖动相机调整视角"
            @pointerdown="startDrag" @pointermove="moveDrag" @pointerup="stopDrag" @pointercancel="stopDrag"
            @lostpointercapture="stopDrag" @keydown="sceneKeys">
            <div class="scene-world">
              <div class="scene-sphere" aria-hidden="true">
                <i v-for="index in 12" :key="index" class="sphere-ring" :style="{ transform: `rotateY(${(index - 1) * 15}deg)` }" />
                <i v-for="ring in latitude" :key="ring.degrees" class="sphere-latitude"
                  :style="{ width: `${ring.size}px`, height: `${ring.size}px`, transform: `translate(-50%, -50%) translateY(${ring.y}px) rotateX(90deg)` }" />
              </div>
              <div class="scene-cube" :style="cubeView" aria-hidden="true">
                <div v-for="face in faces" :key="face.cls" class="cube-face" :class="face.cls">
                  <img v-if="face.cls === 'front'" :src="src" alt="" draggable="false" @error="imageError" />
                  <span v-else>{{ face.text }}</span>
                </div>
              </div>
              <div class="camera-orbit" :style="cameraOrbit" aria-hidden="true">
                <div class="camera-position" :style="cameraPosition">
                  <div class="camera-face camera-front"><i class="camera-lens" /></div>
                  <div class="camera-face camera-back"><img :src="src" alt="" draggable="false" @error="imageError" /></div>
                  <div class="camera-face camera-top" />
                  <div class="camera-face camera-bottom" />
                  <div class="camera-face camera-left" />
                  <div class="camera-face camera-right" />
                  <div class="camera-guide" />
                </div>
              </div>
            </div>
            <button type="button" class="direction up" aria-label="提高相机" @click="changeAngle('elevation', settings.elevation + 15)"><ChevronUp /></button>
            <button type="button" class="direction down" aria-label="降低相机" @click="changeAngle('elevation', settings.elevation - 15)"><ChevronDown /></button>
            <button type="button" class="direction left" aria-label="相机向左环绕" @click="changeAngle('azimuth', settings.azimuth - 15)"><ChevronLeft /></button>
            <button type="button" class="direction right" aria-label="相机向右环绕" @click="changeAngle('azimuth', settings.azimuth + 15)"><ChevronRight /></button>
          </div>
          <div class="angle-controls">
            <label v-for="field in fields" :key="field.key" class="angle-field">
              <span>{{ field.label }}</span>
              <input v-model.number="settings[field.key]" type="range" :min="field.min" :max="field.max" :step="field.step"
                :aria-label="field.label" :aria-valuetext="valueLabel(field.key)"
                :style="trackStyle(field.min, field.max, settings[field.key])" @input="preset = '自定义'" />
              <output>{{ valueLabel(field.key) }}</output>
            </label>
          </div>
        </div>
      </fieldset>
      <footer class="angle-footer">
        <button type="button" class="angle-reset" :disabled="busy" @click="reset"><RotateCcw />重置参数</button>
        <span class="angle-submit-state" role="status" title="提交前按多角度默认模型计价"><Zap />{{ busy ? '正在提交…' : '1 张' }}</span>
        <button type="button" class="angle-submit" aria-label="生成当前视角" title="生成当前视角" :disabled="!canSubmit" @click="submit"><ArrowUp /></button>
      </footer>
      <p v-if="error" class="angle-error" role="alert">{{ error }}</p>
    </section>
  </Teleport>
</template>

<style scoped>
.angle-editor { position: fixed; z-index: 3100; width: min(720px, calc(100vw - 24px)); max-height: calc(100dvh - 24px); overflow: auto; padding: 18px 20px 14px; border: 1px solid #3b3d45; border-radius: 14px; background: #23242a; color: #efeff3; box-shadow: 0 16px 55px #0007; font: 12px/1.5 system-ui, sans-serif; color-scheme: dark; box-sizing: border-box; }
.angle-editor *, .angle-editor *::before, .angle-editor *::after { box-sizing: border-box; }
.angle-editor:focus { outline: none; }
.angle-editor button { display: inline-flex; align-items: center; justify-content: center; gap: 7px; color: inherit; border: 0; background: transparent; border-radius: 7px; cursor: pointer; font: inherit; }
.angle-editor button:enabled:hover { background-color: #ffffff10; }
.angle-editor button:disabled { opacity: .45; cursor: default; }
.angle-editor button:focus-visible, .angle-scene:focus-visible { outline: 2px solid #b69aff; outline-offset: 2px; }
.angle-editor svg { width: 17px; height: 17px; }
.angle-header { display: flex; align-items: center; justify-content: space-between; margin-bottom: 15px; }
.angle-header h2 { margin: 0; font-size: 15px; font-weight: 600; }
.angle-header button { width: 27px; height: 27px; color: #a7a9b5; }
.angle-content { min-width: 0; padding: 0; margin: 0; border: 0; }
.angle-presets { display: flex; flex-wrap: wrap; gap: 5px; margin-bottom: 16px; }
.angle-presets button { height: 29px; padding: 0 10px; white-space: nowrap; background: #2e3037; color: #b7b9c5; }
.angle-presets button[aria-pressed=true] { color: #d7c7ff; background: #a78bfa24; box-shadow: inset 0 0 0 1px #b69aff7a; }
.angle-body { display: grid; grid-template-columns: minmax(0, 1fr) minmax(260px, 1fr); gap: 20px; }
.angle-scene { position: relative; min-height: 250px; height: 260px; overflow: hidden; border-radius: 10px; background: radial-gradient(ellipse at center, #34363f, #1d1e24 75%); cursor: grab; touch-action: none; user-select: none; perspective: 1000px; }
.angle-scene.dragging { cursor: grabbing; }
.angle-scene.fisheye { perspective: 360px; }
.scene-world { position: absolute; top: 50%; left: 50%; width: 0; height: 0; transform-style: preserve-3d; transform: rotateX(-14deg) rotateY(-22deg); pointer-events: none; }
.scene-sphere { width: 184px; height: 184px; position: absolute; left: -92px; top: -92px; transform-style: preserve-3d; }
.sphere-ring, .sphere-latitude { position: absolute; border: 1px solid #959caf38; border-radius: 50%; }
.sphere-ring { inset: 0; }
.sphere-latitude { top: 50%; left: 50%; }
.scene-cube { position: absolute; transform-style: preserve-3d; width: 70px; height: 70px; left: -35px; top: -35px; }
.cube-face { position: absolute; inset: 0; display: grid; place-items: center; border: 1px solid #9fa7b84d; background: #53586599; color: #c9cdd7; backface-visibility: hidden; font-size: 21px; }
.cube-face img { width: 100%; height: 100%; object-fit: cover; }
.cube-face.front { transform: translateZ(35px); }
.cube-face.back { transform: rotateY(180deg) translateZ(35px); }
.cube-face.right { transform: rotateY(90deg) translateZ(35px); }
.cube-face.left { transform: rotateY(-90deg) translateZ(35px); }
.cube-face.top { transform: rotateX(90deg) translateZ(35px); }
.cube-face.bottom { transform: rotateX(-90deg) translateZ(35px); }
.camera-orbit, .camera-position { position: absolute; width: 0; height: 0; transform-style: preserve-3d; }
.camera-face { position: absolute; background: #aaa6bd; border: 1px solid #d5c6ff; box-shadow: inset 0 0 3px #0008; }
.camera-front, .camera-back { width: 34px; height: 24px; left: -17px; top: -12px; }
.camera-front { transform: rotateY(180deg) translateZ(9px); display: grid; place-items: center; }
.camera-back { transform: translateZ(9px); padding: 3px; }
.camera-back img { width: 100%; height: 100%; object-fit: cover; }
.camera-lens { width: 15px; height: 15px; border: 3px solid #676373; border-radius: 50%; background: #18171f; box-shadow: 0 0 0 2px #c5bed7; }
.camera-top, .camera-bottom { width: 34px; height: 18px; left: -17px; top: -9px; }
.camera-top { transform: rotateX(90deg) translateZ(12px); }
.camera-bottom { transform: rotateX(-90deg) translateZ(12px); }
.camera-left, .camera-right { width: 18px; height: 24px; left: -9px; top: -12px; }
.camera-left { transform: rotateY(-90deg) translateZ(17px); }
.camera-right { transform: rotateY(90deg) translateZ(17px); }
.camera-guide { position: absolute; height: 85px; width: 1px; border-left: 1px dashed #b49bffaa; transform-origin: top; transform: rotateX(-90deg); }
.angle-scene .direction { position: absolute; width: 28px; height: 28px; color: #b7bac8; background: #ffffff08; }
.direction.up { left: calc(50% - 14px); top: 10px; }.direction.down { left: calc(50% - 14px); bottom: 10px; }.direction.left { left: 10px; top: calc(50% - 14px); }.direction.right { right: 10px; top: calc(50% - 14px); }
.angle-controls { min-width: 0; padding-top: 21px; }
.angle-field { display: grid; grid-template-columns: 63px minmax(50px, 1fr) 40px; align-items: center; gap: 12px; margin-bottom: 27px; color: #c7c9d3; }
.angle-field output { font-size: 12px; color: #ededf3; text-align: right; white-space: nowrap; }
.angle-field input { appearance: none; width: 100%; height: 4px; padding: 0; border: 0; border-radius: 8px; cursor: pointer; touch-action: none; }
.angle-field input::-webkit-slider-thumb { appearance: none; width: 11px; height: 11px; border: 2px solid #c6b3ff; border-radius: 50%; background: #a78bfa; box-shadow: 0 0 0 3px #a78bfa12; }
.angle-field input::-moz-range-thumb { width: 8px; height: 8px; border: 2px solid #c6b3ff; border-radius: 50%; background: #a78bfa; }
.angle-footer { display: flex; align-items: center; gap: 10px; margin-top: 18px; }
.angle-reset { padding: 4px 0; color: #b5b7c3 !important; }
.angle-submit-state { display: flex; align-items: center; gap: 3px; margin-left: auto; color: #9fa2b1; font-size: 11px; }
.angle-submit-state svg { width: 13px; height: 13px; }
.angle-editor .angle-submit { width: 34px; height: 34px; background: #e8e5f0; color: #27232f; }
.angle-editor .angle-submit:enabled:hover { background: #fff; }
.angle-error { color: #ffb1b1; margin: 8px 0 0; }
@media(max-width: 580px) { .angle-editor { padding: 14px; }.angle-body { grid-template-columns: 1fr; gap: 4px; }.angle-scene { height: 225px; min-height: 225px; }.angle-controls { padding-top: 10px; }.angle-field { margin-bottom: 20px; } }
</style>
