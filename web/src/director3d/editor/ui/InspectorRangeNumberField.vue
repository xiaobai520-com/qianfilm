<script setup lang="ts">
import { onBeforeUnmount } from 'vue'
import { useUndoBatchInteraction } from './useUndoBatchInteraction'

const props = defineProps<{
  label: string
  rangeAriaLabel: string
  numberAriaLabel: string
  value: string | number
  onValueChange: (value: string) => void
  onRangeChange?: (value: string) => void
  onNumberChange?: (value: string) => void
  onNumberBlur?: (value: string) => void
  min: string | number
  max: string | number
  step: string | number
}>()

const { beginInteraction, endInteraction } = useUndoBatchInteraction()

function stopRangeDrag() {
  window.removeEventListener('pointerup', stopRangeDrag)
  window.removeEventListener('pointercancel', stopRangeDrag)
  endInteraction()
}

function beginRangeDrag() {
  beginInteraction()
  window.addEventListener('pointerup', stopRangeDrag)
  window.addEventListener('pointercancel', stopRangeDrag)
}

onBeforeUnmount(() => {
  window.removeEventListener('pointerup', stopRangeDrag)
  window.removeEventListener('pointercancel', stopRangeDrag)
})
</script>

<template>
  <div class="inspector-field inspector-range-field">
    <span class="inspector-field-label">{{ props.label }}</span>
    <div class="inspector-range-row">
      <input
        :aria-label="props.rangeAriaLabel"
        class="inspector-range"
        :max="props.max"
        :min="props.min"
        :step="props.step"
        type="range"
        :value="props.value"
        @input="(props.onRangeChange ?? props.onValueChange)(($event.target as HTMLInputElement).value)"
        @pointercancel="stopRangeDrag"
        @pointerdown="beginRangeDrag"
        @pointerup="stopRangeDrag"
      />
      <input
        :aria-label="props.numberAriaLabel"
        class="inspector-text-input inspector-range-value"
        :max="props.max"
        :min="props.min"
        :step="props.step"
        type="number"
        :value="props.value"
        @blur="(event: FocusEvent) => { props.onNumberBlur?.((event.target as HTMLInputElement).value); endInteraction() }"
        @input="(props.onNumberChange ?? props.onValueChange)(($event.target as HTMLInputElement).value)"
        @focus="beginInteraction"
      />
    </div>
  </div>
</template>