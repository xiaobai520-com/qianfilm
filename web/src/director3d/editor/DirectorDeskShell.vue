<script setup lang="ts">
import { computed } from 'vue'
import { useDirectorStore } from './store/directorStore'
import ObjectTreePanel from './panels/ObjectTreePanel.vue'
import RightPanel from './panels/RightPanel.vue'
import type { DirectorObject } from './schema/directorProject'

const store = useDirectorStore()
const collapsed = computed(() => store.viewportPanelsCollapsed)
const shapeOpen = defineModel<boolean>('shapeOpen', { required: true })
const emit = defineEmits<{ shapeFromImage: [object: DirectorObject]; focusModel: [id: string] }>()
</script>

<template>
  <div class="director-shell director-shell-fullbleed" :class="{ 'is-sidebars-collapsed': collapsed }">
    <section class="viewport-column" aria-label="3D视口">
      <slot />
    </section>
    <aside
      class="left-sidebar director-sidebar"
      :aria-hidden="collapsed ? 'true' : undefined"
      aria-label="场景"
    >
      <ObjectTreePanel />
    </aside>
    <aside
      class="right-sidebar director-sidebar"
      :aria-hidden="collapsed ? 'true' : undefined"
      aria-label="属性"
    >
      <RightPanel
        v-model:shape-open="shapeOpen"
        @shape-from-image="emit('shapeFromImage', $event)" @focus-model="emit('focusModel', $event)"
      />
    </aside>
    <slot name="tools" />
  </div>
</template>
