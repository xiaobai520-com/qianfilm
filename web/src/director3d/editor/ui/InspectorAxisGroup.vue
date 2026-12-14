<script setup lang="ts">
import InspectorAxisInput, { type AxisControl } from './InspectorAxisInput.vue'

const props = defineProps<{
  label: string
  axes: AxisControl[]
}>()
</script>

<template>
  <div class="inspector-field inspector-axis-group" role="group" :aria-label="props.label">
    <span class="inspector-field-label">{{ props.label }}</span>
    <div class="inspector-axis-row">
      <InspectorAxisInput v-for="control in props.axes" :key="control.ariaLabel" :control="control" />
    </div>
  </div>
</template>