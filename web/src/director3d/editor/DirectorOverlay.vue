<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import directorCss from '../styles/index.css?inline'
import DirectorApp from './DirectorApp.vue'
import type { DirectorImageSource } from './io/imageAnalysis'
import { useDirectorStore } from './store/directorStore'
import {
  clearDirectorDeskHostBridge,
  initDirectorDeskHostBridge,
  notifyDirectorDeskReady,
  openDirectorDeskPanorama,
  openDirectorDeskSession,
  setDirectorDeskDirectHost,
} from './io/hostBridge'

const props = defineProps<{
  instanceId: string
  projectId: string
  panorama?: DirectorImageSource
}>()
const emit = defineEmits<{
  close: []
  captures: [items: Array<{ dataUrl: string; fileName: string }>]
  video: [item: { file: File; label: string }]
  snapshot: [dataUrl: string]
}>()

const hostEl = ref<HTMLDivElement | null>(null)
const shadowMount = shallowRef<HTMLElement | null>(null)
let shadowRoot: ShadowRoot | null = null

const SHADOW_PATCH = `
:host(.director3d-theme) {
  display: block;
  width: 100%;
  height: 100%;
  overflow: hidden;
  color-scheme: dark;
  background: #090909;
  font-family: "Inter", system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  -webkit-font-smoothing: antialiased;
  -moz-osx-font-smoothing: grayscale;
}
.director3d-root,
.director3d-root > .app-shell {
  width: 100%;
  max-width: 100vw;
  height: 100%;
  min-height: 100%;
  overflow: hidden;
}
.director-shell,
.viewport-column,
.canvas-frame,
.director-canvas {
  width: 100%;
  max-width: 100vw;
  min-width: 0;
  overflow: hidden;
}
.director-canvas canvas {
  max-width: 100% !important;
  max-height: 100% !important;
}
.right-sidebar {
  display: flex !important;
  min-width: 0;
}
.viewport-label-layer {
  position: absolute;
  inset: 0;
  z-index: 12;
  overflow: hidden;
  pointer-events: none;
}
.director-canvas > canvas {
  position: absolute;
  inset: 0;
}
`

const SHADOW_DARK_THEME = `
:host(.director3d-theme) {
  color-scheme: dark;
  --bg-rgb: 9 9 9;
  --surface-rgb: 26 26 26;
  --surface-hover-rgb: 34 34 34;
  --panel-rgb: 26 26 26;
  --field-rgb: 10 10 12;
  --border-rgb: 42 42 42;
  --text-rgb: 255 255 255;
  --text-muted-rgb: 136 136 136;
  --text-dim-rgb: 95 95 95;
  --accent-rgb: 3 150 255;
  --accent-hover-rgb: 96 165 250;
  --overlay-rgb: 0 0 0;
  --ui-shadow-panel: 0 14px 34px rgba(0, 0, 0, 0.38);
}
`

onMounted(() => {
  const host = hostEl.value
  if (!host) return
  host.classList.add('director3d-theme', 'dark')
  shadowRoot = host.attachShadow({ mode: 'open' })
  const style = document.createElement('style')
  style.textContent = `${SHADOW_PATCH}\n${directorCss.replace(/:root/g, ':host(.director3d-theme)')}\n${SHADOW_DARK_THEME}`
  shadowRoot.append(style)
  const mount = document.createElement('div')
  mount.className = 'director3d-root'
  shadowRoot.append(mount)
  shadowMount.value = mount

  setDirectorDeskDirectHost({
    onClose: () => emit('close'),
    onCaptures: (items) => emit('captures', items),
    onVideo: (item) => emit('video', item),
  })
  initDirectorDeskHostBridge()
  openDirectorDeskSession({ instanceId: props.instanceId, theme: 'dark' })
  syncPanorama(props.panorama)
  notifyDirectorDeskReady()
})

watch(() => props.panorama, (image) => {
  if (shadowMount.value) syncPanorama(image)
})

function syncPanorama(image?: DirectorImageSource) {
  if (image) openDirectorDeskPanorama(image)
  else useDirectorStore.getState().removeLinkedPanorama()
}

onBeforeUnmount(() => {
  setDirectorDeskDirectHost(null)
  clearDirectorDeskHostBridge()
  shadowMount.value = null
  shadowRoot = null
})
</script>

<template>
  <!--
    必须 Teleport 到 body：画布节点在 vue-flow 的 transform 祖先里，
    直接写 position: fixed 会退化成相对节点定位，弹窗被塞进卡片。
  -->
  <Teleport to="body">
    <div
      ref="hostEl"
      class="director3d-overlay-host"
      data-director-overlay="true"
      style="position: fixed; inset: 0; z-index: 5200; display: block; width: 100vw; max-width: 100vw; height: 100vh; max-height: 100vh; overflow: hidden; background: #090909"
    >
      <Teleport v-if="shadowMount" :to="shadowMount">
        <DirectorApp
          :instance-id="instanceId"
          :project-id="projectId"
          :source-image="panorama"
          @close="emit('close')"
          @snapshot="emit('snapshot', $event)"
        />
      </Teleport>
    </div>
  </Teleport>
</template>
