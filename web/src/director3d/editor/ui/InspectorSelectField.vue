<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ChevronDown } from 'lucide-vue-next'

export interface InspectorSelectOption {
  value: string
  label: string
  disabled?: boolean
}

const props = defineProps<{
  label: string
  ariaLabel: string
  value: string
  options: InspectorSelectOption[]
}>()

const emit = defineEmits<{ change: [value: string] }>()
const isOpen = ref(false)
const dropdownRef = ref<HTMLElement | null>(null)

const selectedOption = computed(
  () => props.options.find((option) => option.value === props.value) ?? props.options[0],
)

function handlePointerDown(event: MouseEvent) {
  const target = event.target as Node
  if (!dropdownRef.value?.contains(target)) isOpen.value = false
}

function handleKeyDown(event: KeyboardEvent) {
  if (event.key === 'Escape') isOpen.value = false
}

watch(isOpen, (open) => {
  if (open) {
    document.addEventListener('mousedown', handlePointerDown)
    document.addEventListener('keydown', handleKeyDown)
  } else {
    document.removeEventListener('mousedown', handlePointerDown)
    document.removeEventListener('keydown', handleKeyDown)
  }
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', handlePointerDown)
  document.removeEventListener('keydown', handleKeyDown)
})

function selectOption(option: InspectorSelectOption) {
  if (option.disabled) return
  emit('change', option.value)
  isOpen.value = false
}

function handleTriggerKeyDown(event: KeyboardEvent) {
  if (event.key === 'ArrowDown' || event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    isOpen.value = true
  }
}
</script>

<template>
  <div class="inspector-field inspector-select-field">
    <span class="inspector-field-label">{{ props.label }}</span>
    <div ref="dropdownRef" class="inspector-dropdown">
      <button
        :aria-expanded="isOpen"
        aria-haspopup="listbox"
        :aria-label="props.ariaLabel"
        class="inspector-dropdown-trigger"
        type="button"
        @click="isOpen = !isOpen"
        @keydown="handleTriggerKeyDown"
      >
        <span class="inspector-dropdown-value">{{ selectedOption?.label ?? '请选择' }}</span>
        <ChevronDown aria-hidden="true" class="inspector-dropdown-chevron" :stroke-width="1.8" />
      </button>
      <div v-if="isOpen" :aria-label="props.ariaLabel" class="inspector-dropdown-menu" role="listbox">
        <button
          v-for="option in props.options"
          :key="option.value"
          :aria-selected="option.value === props.value"
          class="inspector-dropdown-option"
          :class="{ 'is-selected': option.value === props.value }"
          :disabled="option.disabled"
          role="option"
          type="button"
          @click="selectOption(option)"
        >
          <span>{{ option.label }}</span>
        </button>
      </div>
    </div>
  </div>
</template>