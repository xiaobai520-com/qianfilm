<script setup lang="ts">
import { useUndoBatchInteraction } from './useUndoBatchInteraction'

const props = withDefaults(
  defineProps<{
    label: string
    ariaLabel: string
    value: string | number
    type?: 'text' | 'number'
    step?: string
    min?: string
    max?: string
  }>(),
  { type: 'text' },
)

const emit = defineEmits<{ change: [value: string] }>()
const { beginInteraction, endInteraction } = useUndoBatchInteraction()
</script>

<template>
  <label class="inspector-field">
    <span class="inspector-field-label">{{ props.label }}</span>
    <input
      :aria-label="props.ariaLabel"
      class="inspector-text-input"
      :max="props.max"
      :min="props.min"
      :step="props.step"
      :type="props.type"
      :value="props.value"
      @input="emit('change', ($event.target as HTMLInputElement).value)"
      @blur="endInteraction"
      @focus="beginInteraction"
    />
  </label>
</template>