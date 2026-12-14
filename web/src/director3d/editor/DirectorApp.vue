<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { Clapperboard, ScanLine, X } from 'lucide-vue-next'
import { useDirectorStore } from './store/directorStore'
import DirectorDeskShell from './DirectorDeskShell.vue'
import DirectorCanvas from './canvas/DirectorCanvas.vue'
import DirectorAgentPanel from './agent/DirectorAgentPanel.vue'
import TimelinePanel from './timeline/TimelinePanel.vue'
import DirectorImageImport from './panels/DirectorImageImport.vue'
import type { DirectorImageSource } from './io/imageAnalysis'
import type { DirectorObject } from './schema/directorProject'

defineProps<{
  instanceId: string
  projectId: string
  sourceImage?: DirectorImageSource
}>()
const emit = defineEmits<{ close: []; snapshot: [dataUrl: string] }>()
const store = useDirectorStore()
const canvasRef = ref<InstanceType<typeof DirectorCanvas> | null>(null)
const imageImportOpen = ref(false)
const imageImportButton = ref<HTMLButtonElement | null>(null)
const imageTarget = shallowRef<DirectorObject>()
const shapeOpen = ref(false)
let imageTrigger: HTMLElement | null = null

function openImageImport(target?: DirectorObject) {
  imageTarget.value = target
  const host = imageImportButton.value?.getRootNode()
  imageTrigger = host instanceof ShadowRoot && host.activeElement instanceof HTMLElement
    ? host.activeElement
    : imageImportButton.value
  imageImportOpen.value = true
}

async function closeImageImport() {
  imageImportOpen.value = false
  await nextTick()
  if (imageTrigger?.isConnected) imageTrigger.focus()
  else imageImportButton.value?.focus()
}

function showShapedModel(id: string, isTargeted: boolean) {
  store.setViewportPanelsCollapsed(false)
  shapeOpen.value = true
  if (isTargeted) canvasRef.value?.focusModel(id)
}

async function handleClose() {
  const preview = await canvasRef.value?.capturePreview?.()
  if (preview) emit('snapshot', preview)
  emit('close')
}
const viewMode = computed(() => store.viewMode)
const timelineOpen = computed(() => store.timelineOpen)

// 导演台渲染在 Shadow DOM 里，window 上收到的 event.target 会被重定向成 host，
// 不能只看 target，否则在 Agent 输入框里按 Ctrl+C / Ctrl+V 也会被当成画布快捷键。
function shortcutPath(event: KeyboardEvent): EventTarget[] {
  return typeof event.composedPath === 'function' ? event.composedPath() : []
}

function isEditableShortcutTarget(event: KeyboardEvent) {
  return shortcutPath(event).some((node) => {
    if (!(node instanceof HTMLElement)) return false
    return node.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(node.tagName)
  })
}

function isAgentPanelTarget(event: KeyboardEvent) {
  return shortcutPath(event).some(
    (node) => node instanceof HTMLElement && node.classList.contains('director-agent-panel'),
  )
}

function hasTextSelection() {
  const selection = window.getSelection()
  return !!selection && selection.toString().trim() !== ''
}

function handleKeyDown(event: KeyboardEvent) {
  if (imageImportOpen.value || event.defaultPrevented || isEditableShortcutTarget(event)) return
  if (!event.metaKey && !event.ctrlKey) return

  const key = event.key.toLowerCase()
  // Agent 面板里优先让浏览器处理复制、粘贴和输入框撤销。
  if (isAgentPanelTarget(event)) return

  if (key === 'c') {
    const state = useDirectorStore.getState()
    if (hasTextSelection()) return
    if (!state.selectedObjectId && state.selectedObjectIds.length === 0 && !state.selectedCrowdId) return
    event.preventDefault()
    useDirectorStore.getState().copySelectedObjects()
    return
  }
  if (key === 'v') {
    if (!useDirectorStore.getState().clipboard.length) return
    event.preventDefault()
    useDirectorStore.getState().pasteClipboardObjects()
    return
  }
  if (key === 'z' && !event.shiftKey) {
    event.preventDefault()
    useDirectorStore.getState().undo()
  }
}

onMounted(() => window.addEventListener('keydown', handleKeyDown))
onBeforeUnmount(() => window.removeEventListener('keydown', handleKeyDown))
</script>

<template>
  <div class="app-shell" :class="{ 'has-timeline': timelineOpen }">
    <header class="top-bar" :inert="imageImportOpen">
      <div class="top-bar-left">
        <h1 class="top-bar-title">3D导演台</h1>
      </div>
      <div class="top-bar-center">
        <div class="mode-toggle ui-segmented" role="group" aria-label="视角切换">
          <button
            class="mode-toggle-button ui-segmented-item"
            :class="{ 'ui-segmented-item-active': viewMode === 'director' }"
            :aria-pressed="viewMode === 'director'"
            type="button"
            @click="store.setViewMode('director')"
          >
            导演视角
          </button>
          <button
            class="mode-toggle-button ui-segmented-item"
            :class="{ 'ui-segmented-item-active': viewMode === 'camera' }"
            :aria-pressed="viewMode === 'camera'"
            type="button"
            @click="store.setViewMode('camera')"
          >
            机位视角
          </button>
        </div>
        <button
          class="timeline-toggle-button"
          :class="{ 'is-open': timelineOpen }"
          type="button"
          :aria-pressed="timelineOpen"
          title="播放模式：用关键帧排动作与机位"
          @click="store.setTimelineOpen(!timelineOpen)"
        >
          <Clapperboard aria-hidden="true" :size="14" :stroke-width="1.9" />
          <span>播放模式</span>
        </button>
      </div>
      <div class="top-bar-actions">
        <button ref="imageImportButton" class="timeline-toggle-button" type="button" @click="openImageImport()">
          <ScanLine aria-hidden="true" :size="15" />
          <span>AI 识图</span>
        </button>
        <button
          class="top-bar-action-button"
          type="button"
          aria-label="关闭"
          title="关闭"
          @click="handleClose"
        >
          <X aria-hidden="true" :size="16" :stroke-width="1.8" />
        </button>
      </div>
    </header>

    <DirectorDeskShell
      v-model:shape-open="shapeOpen" :inert="imageImportOpen"
      @shape-from-image="openImageImport($event)" @focus-model="canvasRef?.focusModel($event)"
    >
      <DirectorCanvas ref="canvasRef" />
      <template #tools><DirectorAgentPanel /></template>
    </DirectorDeskShell>

    <TimelinePanel
      v-if="timelineOpen"
      v-model:shape-open="shapeOpen"
      :inert="imageImportOpen"
      :exporting="canvasRef?.exportingVideo"
      @export-video="canvasRef?.exportVideo($event)"
    />
    <DirectorImageImport
      :open="imageImportOpen"
      :project-id="projectId"
      :instance-id="instanceId"
      :upstream="sourceImage"
      :target="imageTarget"
      @applied="showShapedModel"
      @close="closeImageImport"
    />
  </div>
</template>
