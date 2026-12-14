/**
 * 太阳光方位角控件（对齐 Toonflow `lightDirection.vue`）。
 *
 * 参考实现用一个独立的 three.js 视口画「太阳绕场景转的圆环 + 高度弧」，
 * 为了让用户能直接把太阳拖到某个角度。这里保留同样的人机模型，
 * 但改用**纯 SVG 等比投影**画 —— 光源方位本身是二维球面量，
 * 不需要真的建一个 3D 场景，也省掉一个 WebGL 上下文。
 *
 * 三个可操作区：
 *   1. 俯视圆环：拖绿色圆点调水平方位；左右键 ±5°
 *   2. 侧视弧线：拖粉色圆点在 -90°..90° 之间调光线高度
 *   3. 底部滑杆：水平方位（相对镜头朝向的 0..360）
 *
 * `referenceAzimuth` 是「镜头正前方」的绝对方位角，
 * 面板上显示的是相对量（前方 / 右侧 / 后方 / 左侧），这样用户不用理解绝对方位。
 */
<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/i18n'

const props = defineProps<{
  azimuth: number
  elevation: number
  referenceAzimuth: number
}>()

const emit = defineEmits<{
  'update:azimuth': [value: number]
  'update:elevation': [value: number]
  change: []
}>()

const RING = { cx: 88, cy: 76, r: 56 }
const ARC = { cx: 208, cy: 76, r: 56 }

const relAngle = computed(() => (((props.azimuth - props.referenceAzimuth) % 360) + 360) % 360)

const headingLabel = computed(() => {
  const idx = Math.floor(((relAngle.value + 45) % 360) / 90)
  return [t('前方'), t('右侧'), t('后方'), t('左侧')][idx] || t('前方')
})

/** 水平方位：从正上方看，角度 0 指向观察者（屏幕下方）。 */
function azimuthPoint(angleDeg: number) {
  const rad = ((angleDeg - 90) * Math.PI) / 180
  return { x: RING.cx + RING.r * Math.cos(rad), y: RING.cy + RING.r * Math.sin(rad) }
}

/** 高度弧：从水平 0° 到天顶 90°，画在圆的右半边会更像「侧视图」，这里画在上半。 */
function elevationPoint(angleDeg: number) {
  const rad = (-angleDeg * Math.PI) / 180
  return { x: ARC.cx + ARC.r * Math.cos(rad), y: ARC.cy + ARC.r * Math.sin(rad) }
}

const azimuthDot = computed(() => azimuthPoint(relAngle.value))
const elevationDot = computed(() => elevationPoint(props.elevation))

function ringPath() {
  return `M ${RING.cx - RING.r} ${RING.cy} a ${RING.r} ${RING.r} 0 1 0 ${RING.r * 2} 0 a ${RING.r} ${RING.r} 0 1 0 ${-RING.r * 2} 0`
}

function arcPath() {
  const start = elevationPoint(0)
  const end = elevationPoint(90)
  return `M ${start.x} ${start.y} A ${ARC.r} ${ARC.r} 0 0 1 ${end.x} ${end.y}`
}

function commit() {
  emit('change')
}

function setRel(value: number) {
  const next = ((props.referenceAzimuth + value) % 360 + 360) % 360
  emit('update:azimuth', next)
}
function setElevation(value: number) {
  emit('update:elevation', Math.max(-90, Math.min(90, value)))
}

/** 拖圆点：把鼠标位置换算成相对角度，不做「跟随鼠标偏移」的巧思，简单可靠。 */
let dragKind: 'azimuth' | 'elevation' | null = null

function angleFromEvent(event: PointerEvent, el: SVGSVGElement) {
  const rect = el.getBoundingClientRect()
  const vx = ((event.clientX - rect.left) / rect.width) * 320
  const vy = ((event.clientY - rect.top) / rect.height) * 152
  return { vx, vy }
}

function onRingDown(event: PointerEvent) {
  if (event.button !== 0) return
  dragKind = 'azimuth'
  ;(event.currentTarget as Element).setPointerCapture?.(event.pointerId)
  event.preventDefault()
}

function onArcDown(event: PointerEvent) {
  if (event.button !== 0) return
  dragKind = 'elevation'
  ;(event.currentTarget as Element).setPointerCapture?.(event.pointerId)
  event.preventDefault()
}

function onMove(event: PointerEvent) {
  if (!dragKind) return
  const svg = (event.currentTarget as SVGSVGElement)
  const { vx, vy } = angleFromEvent(event, svg)
  if (dragKind === 'azimuth') {
    const deg = (Math.atan2(vy - RING.cy, vx - RING.cx) * 180) / Math.PI + 90
    setRel(deg)
  } else {
    const deg = (-Math.atan2(vy - ARC.cy, vx - ARC.cx) * 180) / Math.PI
    setElevation(deg)
  }
}

function onUp(event: PointerEvent) {
  if (!dragKind) return
  dragKind = null
  ;(event.currentTarget as Element).releasePointerCapture?.(event.pointerId)
  commit()
}

function onKey(event: KeyboardEvent, kind: 'azimuth' | 'elevation') {
  const keys = ['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown']
  if (!keys.includes(event.key)) return
  event.preventDefault()
  event.stopPropagation()
  const step = (event.key === 'ArrowRight' || event.key === 'ArrowUp' ? 1 : -1) * (event.shiftKey ? 1 : 5)
  if (kind === 'azimuth') setRel(relAngle.value + step)
  else setElevation(props.elevation + step)
  commit()
}

const ticks = computed(() =>
  Array.from({ length: 8 }, (_, i) => {
    const a = i * 45
    const outer = azimuthPoint(a)
    const inner = {
      x: RING.cx + (RING.r - 7) * Math.cos(((a - 90) * Math.PI) / 180),
      y: RING.cy + (RING.r - 7) * Math.sin(((a - 90) * Math.PI) / 180),
    }
    return { x1: inner.x, y1: inner.y, x2: outer.x, y2: outer.y }
  }),
)
</script>

<template>
  <div class="ld3">
    <svg
      class="ld3-canvas"
      viewBox="0 0 320 152"
      @pointermove="onMove"
      @pointerup="onUp"
      @pointercancel="onUp"
    >
      <defs>
        <radialGradient id="ld3Floor" cx="50%" cy="50%" r="50%">
          <stop offset="0%" stop-color="currentColor" stop-opacity="0.14" />
          <stop offset="100%" stop-color="currentColor" stop-opacity="0.02" />
        </radialGradient>
      </defs>

      <!-- 俯视圆环 -->
      <circle :cx="RING.cx" :cy="RING.cy" :r="RING.r" fill="url(#ld3Floor)" />
      <path
        :d="ringPath()"
        fill="none"
        stroke="currentColor"
        stroke-opacity="0.28"
        stroke-width="1.2"
      />
      <line
        v-for="(tick, i) in ticks"
        :key="'tk' + i"
        :x1="tick.x1"
        :y1="tick.y1"
        :x2="tick.x2"
        :y2="tick.y2"
        stroke="currentColor"
        stroke-opacity="0.35"
        stroke-width="1"
      />
      <text :x="RING.cx" :y="RING.cy - RING.r - 4" text-anchor="middle" class="ld3-axis">前</text>
      <text :x="RING.cx" :y="RING.cy + RING.r + 11" text-anchor="middle" class="ld3-axis">后</text>
      <text :x="RING.cx - RING.r - 8" :y="RING.cy + 4" text-anchor="middle" class="ld3-axis">左</text>
      <text :x="RING.cx + RING.r + 8" :y="RING.cy + 4" text-anchor="middle" class="ld3-axis">右</text>

      <!-- 光源到中心的连线 -->
      <line
        :x1="RING.cx"
        :y1="RING.cy"
        :x2="azimuthDot.x"
        :y2="azimuthDot.y"
        stroke="#e0a63c"
        stroke-opacity="0.65"
        stroke-width="1.4"
        stroke-dasharray="3 3"
      />
      <circle :cx="RING.cx" :cy="RING.cy" r="2.5" fill="currentColor" fill-opacity="0.55" />

      <!-- 方位拖点 -->
      <g
        class="ld3-handle"
        tabindex="0"
        role="slider"
        :aria-label="t('水平方位')"
        :aria-valuenow="Math.round(relAngle)"
        @pointerdown="onRingDown"
        @keydown="onKey($event, 'azimuth')"
      >
        <circle :cx="azimuthDot.x" :cy="azimuthDot.y" r="9" fill="transparent" />
        <circle :cx="azimuthDot.x" :cy="azimuthDot.y" r="6" fill="#38bd83" stroke="#fff" stroke-width="2" />
      </g>

      <!-- 高度弧 -->
      <path
        :d="arcPath()"
        fill="none"
        stroke="#ed79b0"
        stroke-opacity="0.55"
        stroke-width="1.6"
      />
      <line
        :x1="ARC.cx"
        :y1="ARC.cy"
        :x2="elevationDot.x"
        :y2="elevationDot.y"
        stroke="#ed79b0"
        stroke-opacity="0.4"
        stroke-width="1"
      />
      <text :x="ARC.cx - 4" :y="ARC.cy - ARC.r - 6" text-anchor="end" class="ld3-axis">90°</text>
      <text :x="ARC.cx + ARC.r + 6" :y="ARC.cy + 4" class="ld3-axis">0°</text>

      <g
        class="ld3-handle"
        tabindex="0"
        role="slider"
        :aria-label="t('光线高度')"
        :aria-valuenow="Math.round(elevation)"
        @pointerdown="onArcDown"
        @keydown="onKey($event, 'elevation')"
      >
        <circle :cx="elevationDot.x" :cy="elevationDot.y" r="9" fill="transparent" />
        <circle :cx="elevationDot.x" :cy="elevationDot.y" r="6" fill="#ed79b0" stroke="#fff" stroke-width="2" />
      </g>
    </svg>

    <div class="ld3-slider">
      <input
        type="range"
        min="0"
        max="360"
        step="1"
        :value="Math.round(relAngle)"
        :aria-label="t('水平方位')"
        @input="setRel(Number(($event.target as HTMLInputElement).value))"
        @change="commit()"
      />
      <div class="ld3-meter">
        <span class="ld3-meter-label">水平方位 · {{ headingLabel }}</span>
        <span class="ld3-meter-value">{{ Math.round(relAngle) }}° / {{ Math.round(elevation) }}°</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.ld3 {
  display: flex;
  flex-direction: column;
  gap: 6px;
  color: var(--cn-muted);
}

.ld3-canvas {
  display: block;
  width: 100%;
  height: 152px;
  border-radius: 8px;
  background: color-mix(in srgb, var(--cn-text) 4%, transparent);
  touch-action: none;
  user-select: none;
}

.ld3-axis {
  fill: currentColor;
  fill-opacity: 0.55;
  font-size: 9px;
}

.ld3-handle {
  cursor: grab;
  outline: none;
}

.ld3-handle:active {
  cursor: grabbing;
}

.ld3-handle:focus-visible circle:nth-child(2) {
  stroke: var(--cn-accent);
  stroke-width: 3;
}

.ld3-slider {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.ld3-slider input[type='range'] {
  width: 100%;
  accent-color: #38bd83;
}

.ld3-meter {
  display: flex;
  justify-content: space-between;
  font-size: 11px;
}

.ld3-meter-label {
  color: #26996a;
}

.ld3-meter-value {
  color: var(--cn-dim);
  font-variant-numeric: tabular-nums;
}
</style>
