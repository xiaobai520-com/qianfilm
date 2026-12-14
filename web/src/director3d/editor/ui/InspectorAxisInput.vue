<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { useUndoBatchInteraction } from './useUndoBatchInteraction'

type FieldValue = string | number

export interface AxisControl {
  axis: 'X' | 'Y' | 'Z'
  ariaLabel: string
  value: FieldValue
  onChange: (value: string) => void
  step?: string
  min?: string
  max?: string
}

const props = defineProps<{ control: AxisControl }>()
const isDragging = ref(false)
const { beginInteraction, endInteraction } = useUndoBatchInteraction()
let cleanupDrag: (() => void) | null = null

const AXIS_DRAG_PIXELS_PER_STEP = 10

function parseFiniteNumber(value: FieldValue | undefined) {
  const parsed = Number(value)
  return Number.isFinite(parsed) ? parsed : null
}

function parseStep(step: string | undefined) {
  const parsed = parseFiniteNumber(step)
  return parsed && parsed > 0 ? parsed : 1
}

function decimalPlaces(value: FieldValue | undefined) {
  const stringValue = String(value ?? '')
  const decimal = stringValue.match(/\.(\d+)/)
  return decimal ? decimal[1]!.length : 0
}

function clampValue(value: number, min?: string, max?: string) {
  const parsedMin = parseFiniteNumber(min)
  const parsedMax = parseFiniteNumber(max)
  const lowerBounded = parsedMin === null ? value : Math.max(parsedMin, value)
  return parsedMax === null ? lowerBounded : Math.min(parsedMax, lowerBounded)
}

function formatDraggedValue(value: number, precision: number) {
  return Number(value.toFixed(Math.min(precision, 6))).toString()
}

function applyDeltaFromValue(deltaSteps: number, value: FieldValue) {
  const step = parseStep(props.control.step)
  const startValue = parseFiniteNumber(value) ?? 0
  const precision = Math.max(decimalPlaces(props.control.step), decimalPlaces(value))
  const nextValue = clampValue(startValue + deltaSteps * step, props.control.min, props.control.max)
  props.control.onChange(formatDraggedValue(nextValue, precision))
}

function handlePrefixMouseDown(event: MouseEvent) {
  if (event.button !== 0) return
  const target = event.currentTarget as HTMLButtonElement
  target.focus()
  event.preventDefault()
  event.stopPropagation()
  cleanupDrag?.()
  beginInteraction()
  isDragging.value = true

  const startX = event.clientX
  const startValue = parseFiniteNumber(props.control.value) ?? 0
  const step = parseStep(props.control.step)
  const precision = Math.max(decimalPlaces(props.control.step), decimalPlaces(props.control.value))
  let previousValue = formatDraggedValue(startValue, precision)

  const handleMouseMove = (moveEvent: MouseEvent) => {
    moveEvent.preventDefault()
    const deltaSteps = Math.round((moveEvent.clientX - startX) / AXIS_DRAG_PIXELS_PER_STEP)
    const nextValue = clampValue(startValue + deltaSteps * step, props.control.min, props.control.max)
    const formattedValue = formatDraggedValue(nextValue, precision)
    if (formattedValue !== previousValue) {
      previousValue = formattedValue
      props.control.onChange(formattedValue)
    }
  }

  const stopDrag = () => {
    window.removeEventListener('mousemove', handleMouseMove)
    window.removeEventListener('mouseup', stopDrag)
    cleanupDrag = null
    isDragging.value = false
    endInteraction()
  }

  window.addEventListener('mousemove', handleMouseMove)
  window.addEventListener('mouseup', stopDrag)
  cleanupDrag = stopDrag
}

function handlePrefixKeyDown(event: KeyboardEvent) {
  if (event.key === 'ArrowUp') {
    event.preventDefault()
    applyDeltaFromValue(1, props.control.value)
  }
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    applyDeltaFromValue(-1, props.control.value)
  }
}

onBeforeUnmount(() => cleanupDrag?.())
</script>

<template>
  <div class="inspector-axis-input" :class="{ 'is-dragging': isDragging }">
    <button
      :aria-label="`${props.control.ariaLabel} 拖动调整`"
      class="inspector-axis-prefix"
      type="button"
      @keydown="handlePrefixKeyDown"
      @mousedown="handlePrefixMouseDown"
    >
      {{ props.control.axis }}
    </button>
    <input
      :aria-label="props.control.ariaLabel"
      class="inspector-axis-value"
      :max="props.control.max"
      :min="props.control.min"
      :step="props.control.step"
      type="number"
      :value="props.control.value"
      @input="props.control.onChange(($event.target as HTMLInputElement).value)"
      @blur="endInteraction"
      @focus="beginInteraction"
    />
  </div>
</template>