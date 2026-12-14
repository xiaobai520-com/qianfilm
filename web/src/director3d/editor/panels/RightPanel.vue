<script setup lang="ts">
import { computed } from 'vue'
import { selectRightPanelKind } from '../store/directorSelectors'
import { useDirectorStore } from '../store/directorStore'
import CameraPanel from './CameraPanel.vue'
import CharacterPanel from './CharacterPanel.vue'
import PropPanel from './PropPanel.vue'
import ScenePanel from './ScenePanel.vue'
import ModelShapeEditor from './ModelShapeEditor.vue'
import type { DirectorObject } from '../schema/directorProject'

const store = useDirectorStore()
const shapeOpen = defineModel<boolean>('shapeOpen', { required: true })
const emit = defineEmits<{ shapeFromImage: [object: DirectorObject]; focusModel: [id: string] }>()
const panelKind = computed(() => selectRightPanelKind(store))
const model = computed(() => {
  if (store.selectedCrowdId || store.selectedObjectIds.length > 1) return undefined
  return store.project.objects.find(item => item.id === store.selectedObjectId && item.kind !== 'panorama')
})
</script>

<template>
  <component
    :is="panelKind === 'character' ? CharacterPanel : PropPanel"
    v-if="panelKind === 'character' || panelKind === 'prop'"
    v-model:shape-open="shapeOpen"
  >
    <template v-if="model" #shape>
      <ModelShapeEditor
        :key="model.id" :object="model"
        @shape-from-image="emit('shapeFromImage', $event)" @focus-model="emit('focusModel', $event)"
      />
    </template>
  </component>
  <CameraPanel v-else-if="panelKind === 'camera'" />
  <ScenePanel v-else />
</template>
