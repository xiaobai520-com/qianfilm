<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Camera, X } from 'lucide-vue-next'
import { requestCameraPreview } from '../io/cameraPreviewBridge'
import { useDirectorStore } from '../store/directorStore'

const store = useDirectorStore()
const rootEl = ref<HTMLElement | null>(null)
const previewSrc = ref('')
const left = ref(236)
const top = ref(64)
const hasDragged = ref(false)

const cameras = computed(() => store.project.cameras)
const activeCamera = computed(
  () =>
    cameras.value.find((camera) => camera.id === store.project.activeCameraId) ??
    cameras.value[0],
)
const duration = computed(() => Math.max(1, Number(store.project.timeline?.duration) || 10))
const visible = computed(
  () => store.timelineOpen && !store.timelinePreviewCollapsed && cameras.value.length > 0,
)
const activeCameraSignature = computed(() => {
  const camera = activeCamera.value
  if (!camera) return ""
  return JSON.stringify({
    id: camera.id,
    position: camera.transform.position,
    rotation: camera.transform.rotation,
    target: camera.target,
    fov: camera.fov,
  })
})

let previewTimer: number | undefined
let dragStart:
  | {
      pointerId: number
      startX: number
      startY: number
      left: number
      top: number
    }
  | null = null

function refreshPreview() {
  const camera = activeCamera.value
  if (!camera) return
  const data = requestCameraPreview(camera.id, 320, 180)
  if (data) previewSrc.value = data
}

function schedulePreview() {
  if (!visible.value) return
  if (previewTimer !== undefined) return
  previewTimer = window.setTimeout(() => {
    previewTimer = undefined
    refreshPreview()
    if (store.timelinePlaying) schedulePreview()
  }, store.timelinePlaying ? 120 : 40)
}

function onCameraChange(event: Event) {
  const cameraId = (event.target as HTMLSelectElement).value
  if (cameraId) store.setActiveCamera(cameraId)
}

function startDrag(event: PointerEvent) {
  if (event.button !== 0) return
  const element = rootEl.value
  if (!element) return
  event.preventDefault()
  hasDragged.value = true
  dragStart = {
    pointerId: event.pointerId,
    startX: event.clientX,
    startY: event.clientY,
    left: left.value,
    top: top.value,
  }
  window.addEventListener('pointermove', onDragMove)
  window.addEventListener('pointerup', onDragEnd)
  window.addEventListener('pointercancel', onDragEnd)
}

function onDragMove(event: PointerEvent) {
  if (!dragStart || event.pointerId !== dragStart.pointerId) return
  const element = rootEl.value
  const parent = element?.parentElement
  if (!element || !parent) return
  const maxLeft = Math.max(8, parent.clientWidth - element.offsetWidth - 8)
  const maxTop = Math.max(8, parent.clientHeight - element.offsetHeight - 8)
  left.value = Math.min(maxLeft, Math.max(8, dragStart.left + event.clientX - dragStart.startX))
  top.value = Math.min(maxTop, Math.max(8, dragStart.top + event.clientY - dragStart.startY))
}

function onDragEnd(event: PointerEvent) {
  if (dragStart && event.pointerId !== dragStart.pointerId) return
  dragStart = null
  window.removeEventListener('pointermove', onDragMove)
  window.removeEventListener('pointerup', onDragEnd)
  window.removeEventListener('pointercancel', onDragEnd)
}

function resetPosition() {
  const element = rootEl.value
  const parent = element?.parentElement
  const baseLeft = store.viewportPanelsCollapsed ? 16 : 236
  if (!parent || !element) {
    left.value = baseLeft
    top.value = 64
    return
  }
  left.value = Math.min(
    Math.max(8, parent.clientWidth - element.offsetWidth - 8),
    baseLeft,
  )
  top.value = Math.min(Math.max(8, parent.clientHeight - element.offsetHeight - 8), 64)
}

watch(
  () => [
    store.timelineOpen,
    store.timelinePreviewCollapsed,
    store.timelineTime,
    store.timelinePlaying,
    activeCameraSignature.value,
    cameras.value.length,
  ],
  () => {
    schedulePreview()
  },
  { immediate: true },
)

watch(
  () => store.viewportPanelsCollapsed,
  () => {
    if (!hasDragged.value) resetPosition()
  },
)

onMounted(() => {
  resetPosition()
  schedulePreview()
})

onBeforeUnmount(() => {
  if (previewTimer !== undefined) {
    window.clearTimeout(previewTimer)
    previewTimer = undefined
  }
  onDragEnd({ pointerId: dragStart?.pointerId ?? -1 } as PointerEvent)
})
</script>

<template>
  <section
    v-if="visible"
    ref="rootEl"
    class="camera-preview-window"
    :style="{ left: `${left}px`, top: `${top}px` }"
    aria-label="机位视角预览"
  >
    <header class="camera-preview-head" @pointerdown="startDrag">
      <span class="camera-preview-title">
        <Camera aria-hidden="true" :size="13" :stroke-width="2" />
        机位视角
      </span>
      <select
        class="camera-preview-select"
        :value="activeCamera?.id"
        aria-label="预览机位"
        @change="onCameraChange"
        @pointerdown.stop
      >
        <option v-for="camera in cameras" :key="camera.id" :value="camera.id">
          {{ camera.name }}
        </option>
      </select>
      <button
        class="camera-preview-close"
        type="button"
        aria-label="关闭机位预览"
        @pointerdown.stop
        @click="store.setTimelinePreviewCollapsed(true)"
      >
        <X aria-hidden="true" :size="13" :stroke-width="2" />
      </button>
    </header>
    <div class="camera-preview-body">
      <img v-if="previewSrc" :src="previewSrc" alt="" draggable="false" />
      <span v-else class="camera-preview-placeholder">
        <Camera aria-hidden="true" :size="26" :stroke-width="1.5" />
      </span>
      <span class="camera-preview-time">
        {{ store.timelineTime.toFixed(1) }}s / {{ duration.toFixed(0) }}s
      </span>
    </div>
  </section>
</template>
