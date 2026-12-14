<script setup lang="ts">
import { useUndoBatchInteraction } from './useUndoBatchInteraction'

const props = defineProps<{
  label: string
  colorAriaLabel: string
  hexAriaLabel: string
  value: string
  onColorChange: (value: string) => void
  onHexChange: (value: string) => void
}>()

const { beginInteraction, endInteraction } = useUndoBatchInteraction()
</script>

<template>
  <label class="inspector-field">
    <span class="inspector-field-label">{{ props.label }}</span>
    <div class="inspector-color-row">
      <input
        :aria-label="props.colorAriaLabel"
        class="inspector-color-swatch"
        type="color"
        :value="props.value"
        @input="props.onColorChange(($event.target as HTMLInputElement).value)"
        @blur="endInteraction"
        @focus="beginInteraction"
      />
      <input
        :aria-label="props.hexAriaLabel"
        class="inspector-text-input inspector-color-hex"
        :value="props.value"
        @input="props.onHexChange(($event.target as HTMLInputElement).value)"
        @blur="endInteraction"
        @focus="beginInteraction"
      />
    </div>
  </label>
</template>