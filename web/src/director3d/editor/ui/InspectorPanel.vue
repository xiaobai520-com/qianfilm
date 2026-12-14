<script setup lang="ts">
export interface InspectorTab {
  label: string
  active: boolean
  onClick: () => void
}

const props = defineProps<{
  title: string
  ariaLabel: string
  tabs?: InspectorTab[]
  className?: string
}>()
</script>

<template>
  <section class="panel-card right-inspector" :class="props.className" :aria-label="props.ariaLabel">
    <header class="right-inspector-header">
      <h2 class="right-inspector-title">{{ props.title }}</h2>
    </header>
    <div
      v-if="props.tabs"
      class="tab-row right-inspector-tabs"
      role="tablist"
      :aria-label="`${props.title}面板标签`"
    >
      <button
        v-for="tab in props.tabs"
        :key="tab.label"
        class="right-inspector-tab-button"
        type="button"
        :aria-pressed="tab.active"
        @click="tab.onClick"
      >
        {{ tab.label }}
      </button>
    </div>
    <div class="right-inspector-content" :class="{ 'right-inspector-content-no-tabs': !props.tabs }">
      <slot />
    </div>
    <slot name="footer" />
  </section>
</template>