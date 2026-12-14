<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import {
  Camera,
  Download,
  Eye,
  Images,
  Move3D,
  Rotate3D,
  Scale3D,
  Send,
  Trash2,
  X,
  ZoomIn,
  ZoomOut,
} from 'lucide-vue-next'
import { requestViewportCapture } from '../io/captureBridge'
import { downloadDataUrl } from '../io/screenshotExport'
import { postDirectorDeskCapturesToHost } from '../io/hostBridge'
import { getDirectorObjectFocusTarget, isCameraFocusableObject } from '../schema/cameraTarget'
import type { DirectorCameraCapture } from '../schema/directorProject'
import { useDirectorStore } from '../store/directorStore'
import InspectorPanel from '../ui/InspectorPanel.vue'
import InspectorTextField from '../ui/InspectorTextField.vue'
import InspectorSelectField from '../ui/InspectorSelectField.vue'
import InspectorAxisGroup from '../ui/InspectorAxisGroup.vue'
import InspectorRangeNumberField from '../ui/InspectorRangeNumberField.vue'
import InspectorSection from '../ui/InspectorSection.vue'

const VIEWER_ZOOM_MIN = 0.25
const VIEWER_ZOOM_MAX = 5
const VIEWER_ZOOM_STEP = 0.25

const store = useDirectorStore()
const activeTab = ref<'properties' | 'captures'>('properties')
const captureError = ref<string | null>(null)
const hoveredCaptureId = ref<string | null>(null)
const viewerCapture = ref<DirectorCameraCapture | null>(null)
const viewerScale = ref(1)
const viewerOffset = ref({ x: 0, y: 0 })
const viewerDragging = ref(false)

let viewerDragState: {
  startX: number
  startY: number
  originX: number
  originY: number
} | null = null
let removeViewerKeyListener: (() => void) | null = null
let removeViewerDragListeners: (() => void) | null = null

const camera = computed(() => store.project.cameras.find((item) => item.id === store.project.activeCameraId))
const cameras = computed(() => store.project.cameras)
const objects = computed(() => store.project.objects)
const transformMode = computed(() => store.transformMode)
const captures = computed(() => camera.value?.captures ?? [])
const cameraCaptureGroups = computed(() =>
  cameras.value.map((item) => ({
    camera: item,
    captures: item.captures ?? [],
  })),
)
const nonEmptyCaptureGroups = computed(() =>
  cameraCaptureGroups.value.filter((group) => group.captures.length > 0),
)
const hasAnyCameraCapture = computed(() => cameraCaptureGroups.value.some((group) => group.captures.length > 0))
const focusableObjects = computed(() => objects.value.filter(isCameraFocusableObject))
const targetSelectValue = computed(() => {
  const currentCamera = camera.value
  return currentCamera && currentCamera.targetMode === 'object' && currentCamera.targetObjectId
    ? `object:${currentCamera.targetObjectId}`
    : 'manual'
})
const cameraOptions = computed(() => cameras.value.map((item) => ({ value: item.id, label: item.name })))
const targetOptions = computed(() => [
  { value: 'manual', label: '手动坐标' },
  ...focusableObjects.value.map((item) => ({ value: `object:${item.id}`, label: item.name })),
])
const viewerImageClassName = computed(() =>
  [
    'camera-capture-viewer-image',
    viewerScale.value > 1 ? 'is-zoomed' : '',
    viewerDragging.value ? 'is-dragging' : '',
  ]
    .filter(Boolean)
    .join(' '),
)
const viewerImageStyle = computed(() => ({
  transform: `translate(${viewerOffset.value.x}px, ${viewerOffset.value.y}px) scale(${viewerScale.value})`,
}))

function replaceAxis(tuple: [number, number, number], axis: 0 | 1 | 2, value: number): [number, number, number] {
  return tuple.map((item, index) => (index === axis ? value : item)) as [number, number, number]
}

const positionAxes = computed(() => {
  const currentCamera = camera.value
  if (!currentCamera) return []

  return [
    {
      axis: 'X' as const,
      ariaLabel: '机位位置 X',
      value: currentCamera.transform.position[0],
      onChange: (value: string) => updateCameraPositionAxis(0, value),
    },
    {
      axis: 'Y' as const,
      ariaLabel: '机位位置 Y',
      value: currentCamera.transform.position[1],
      onChange: (value: string) => updateCameraPositionAxis(1, value),
    },
    {
      axis: 'Z' as const,
      ariaLabel: '机位位置 Z',
      value: currentCamera.transform.position[2],
      onChange: (value: string) => updateCameraPositionAxis(2, value),
    },
  ]
})

const targetAxes = computed(() => {
  const currentCamera = camera.value
  if (!currentCamera) return []

  return [
    {
      axis: 'X' as const,
      ariaLabel: '注视坐标 X',
      value: currentCamera.target[0],
      onChange: (value: string) => updateManualTarget(0, value),
    },
    {
      axis: 'Y' as const,
      ariaLabel: '注视坐标 Y',
      value: currentCamera.target[1],
      onChange: (value: string) => updateManualTarget(1, value),
    },
    {
      axis: 'Z' as const,
      ariaLabel: '注视坐标 Z',
      value: currentCamera.target[2],
      onChange: (value: string) => updateManualTarget(2, value),
    },
  ]
})

watch(viewerCapture, (capture) => {
  removeViewerKeyListener?.()
  removeViewerKeyListener = null

  if (!capture) {
    viewerScale.value = 1
    viewerOffset.value = { x: 0, y: 0 }
    viewerDragging.value = false
    viewerDragState = null
    return
  }

  const handleKeyDown = (event: KeyboardEvent) => {
    if (event.key === 'Escape') {
      viewerCapture.value = null
    }
  }

  window.addEventListener('keydown', handleKeyDown)
  removeViewerKeyListener = () => window.removeEventListener('keydown', handleKeyDown)
})

watch(viewerScale, (scale) => {
  if (scale <= 1) {
    viewerOffset.value = { x: 0, y: 0 }
    viewerDragging.value = false
    viewerDragState = null
  }
})

watch(viewerDragging, (dragging) => {
  removeViewerDragListeners?.()
  removeViewerDragListeners = null

  if (!dragging) return

  const handleMouseMove = (event: MouseEvent) => {
    const dragState = viewerDragState
    if (!dragState) return

    viewerOffset.value = {
      x: dragState.originX + event.clientX - dragState.startX,
      y: dragState.originY + event.clientY - dragState.startY,
    }
  }

  const handleMouseUp = () => {
    viewerDragging.value = false
    viewerDragState = null
  }

  window.addEventListener('mousemove', handleMouseMove)
  window.addEventListener('mouseup', handleMouseUp)

  removeViewerDragListeners = () => {
    window.removeEventListener('mousemove', handleMouseMove)
    window.removeEventListener('mouseup', handleMouseUp)
  }
})

onBeforeUnmount(() => {
  removeViewerKeyListener?.()
  removeViewerDragListeners?.()
})

function clampViewerScale(value: number) {
  return Math.min(VIEWER_ZOOM_MAX, Math.max(VIEWER_ZOOM_MIN, value))
}

function updateViewerScale(updater: (currentScale: number) => number) {
  viewerScale.value = clampViewerScale(Number(updater(viewerScale.value).toFixed(2)))
}

function sendCaptureToCanvas(capture: DirectorCameraCapture) {
  postDirectorDeskCapturesToHost([
    {
      dataUrl: capture.dataUrl,
      fileName: `${capture.name}.png`,
    },
  ])
}

function sendAllCapturesToCanvas() {
  postDirectorDeskCapturesToHost(
    cameraCaptureGroups.value.flatMap((group) =>
      group.captures.map((capture) => ({
        dataUrl: capture.dataUrl,
        fileName: `${capture.name}.png`,
      })),
    ),
  )
}

async function handleCameraCapture() {
  const currentCamera = camera.value
  if (!currentCamera) return

  try {
    captureError.value = null
    const results = await requestViewportCapture({
      preset: 'current',
      source: 'camera-panel',
      cameraId: currentCamera.id,
    })
    const preview = results[0]
    if (preview) {
      store.addCameraCaptures(currentCamera.id, [preview.dataUrl])
    }
  } catch (error) {
    captureError.value = error instanceof Error ? error.message : '机位截图失败'
  }
}

function handleDeleteCapture(captureId: string) {
  const captureCamera = cameras.value.find((item) =>
    (item.captures ?? []).some((capture) => capture.id === captureId),
  )
  if (!captureCamera) return

  const nextCaptures = (captureCamera.captures ?? []).filter((item) => item.id !== captureId)
  store.updateCamera(captureCamera.id, {
    captures: nextCaptures,
    lastCaptureUrl: nextCaptures[nextCaptures.length - 1]?.dataUrl ?? null,
  })
  if (hoveredCaptureId.value === captureId) {
    hoveredCaptureId.value = null
  }
  if (viewerCapture.value?.id === captureId) {
    viewerCapture.value = null
  }
}

function handleClearAllCaptures() {
  cameras.value.forEach((item) => {
    if ((item.captures ?? []).length === 0 && !item.lastCaptureUrl) return

    store.updateCamera(item.id, {
      captures: [],
      lastCaptureUrl: null,
    })
  })
  hoveredCaptureId.value = null
  viewerCapture.value = null
}

function handleViewerZoom(direction: 'in' | 'out') {
  updateViewerScale(
    (current) => current + (direction === 'in' ? VIEWER_ZOOM_STEP : -VIEWER_ZOOM_STEP),
  )
}

function handleViewerWheel(event: WheelEvent) {
  event.preventDefault()
  event.stopPropagation()
  updateViewerScale(
    (current) => current + (event.deltaY < 0 ? VIEWER_ZOOM_STEP : -VIEWER_ZOOM_STEP),
  )
}

function handleViewerMouseDown(event: MouseEvent) {
  event.preventDefault()
  event.stopPropagation()

  if (viewerScale.value <= 1) {
    return
  }

  viewerDragState = {
    startX: event.clientX,
    startY: event.clientY,
    originX: viewerOffset.value.x,
    originY: viewerOffset.value.y,
  }
  viewerDragging.value = true
}

function closeViewer() {
  viewerCapture.value = null
}

function downloadViewerCapture() {
  const capture = viewerCapture.value
  if (!capture) return
  downloadDataUrl(capture.dataUrl, `${capture.name}.png`)
}

function handleTargetSelection(value: string) {
  const currentCamera = camera.value
  if (!currentCamera) return

  if (value === 'manual') {
    store.updateCamera(currentCamera.id, {
      targetMode: 'manual',
      targetObjectId: null,
    })
    return
  }

  const objectId = value.replace(/^object:/, '')
  const targetObject = focusableObjects.value.find((item) => item.id === objectId)

  if (!targetObject) {
    store.updateCamera(currentCamera.id, {
      targetMode: 'manual',
      targetObjectId: null,
    })
    return
  }

  store.updateCamera(currentCamera.id, {
    targetMode: 'object',
    targetObjectId: targetObject.id,
    target: getDirectorObjectFocusTarget(targetObject),
  })
}

function updateManualTarget(axis: 0 | 1 | 2, value: string) {
  const currentCamera = camera.value
  if (!currentCamera) return

  store.updateCamera(currentCamera.id, {
    targetMode: 'manual',
    targetObjectId: null,
    target: replaceAxis(currentCamera.target, axis, Number(value)),
  })
}

function updateCameraName(value: string) {
  const currentCamera = camera.value
  if (!currentCamera) return
  store.updateCamera(currentCamera.id, { name: value })
}

function updateCameraPositionAxis(axis: 0 | 1 | 2, value: string) {
  const currentCamera = camera.value
  if (!currentCamera) return

  store.updateCamera(currentCamera.id, {
    transform: {
      ...currentCamera.transform,
      position: replaceAxis(currentCamera.transform.position, axis, Number(value)),
    },
  })
}

function updateCameraFov(value: string) {
  const currentCamera = camera.value
  if (!currentCamera) return
  store.updateCamera(currentCamera.id, { fov: Number(value) })
}

function clearHoveredCapture(captureId: string) {
  if (hoveredCaptureId.value === captureId) {
    hoveredCaptureId.value = null
  }
}
</script>

<template>
  <InspectorPanel
    v-if="camera"
    title="摄像机"
    ariaLabel="摄像机右侧属性面板"
    :class-name="activeTab === 'captures' ? 'camera-inspector-captures' : undefined"
    :tabs="[
      { label: '属性', active: activeTab === 'properties', onClick: () => (activeTab = 'properties') },
      { label: '摄像机截图', active: activeTab === 'captures', onClick: () => (activeTab = 'captures') },
    ]"
  >
    <template v-if="activeTab === 'properties'">
      <InspectorTextField
        label="名称"
        ariaLabel="机位名称"
        :value="camera.name"
        @change="updateCameraName"
      />
      <InspectorSelectField
        label="切换机位"
        ariaLabel="切换机位"
        :value="camera.id"
        :options="cameraOptions"
        @change="store.setActiveCamera"
      />
      <InspectorSection title="机位操作">
        <div class="camera-nav-modes" role="group" aria-label="机位操作模式">
          <button
            type="button"
            :class="transformMode === 'translate' ? 'is-on' : ''"
            title="移动机位：机位视角下左键拖拽平移"
            @click="store.setTransformMode('translate')"
          >
            <Move3D aria-hidden="true" :size="14" :stroke-width="1.9" />
            <span>移动</span>
          </button>
          <button
            type="button"
            :class="transformMode === 'rotate' ? 'is-on' : ''"
            title="旋转机位：机位视角下左键拖拽环视"
            @click="store.setTransformMode('rotate')"
          >
            <Rotate3D aria-hidden="true" :size="14" :stroke-width="1.9" />
            <span>旋转</span>
          </button>
          <button
            type="button"
            :class="transformMode === 'scale' ? 'is-on' : ''"
            title="机位变焦：机位视角下左键上下拖拽"
            @click="store.setTransformMode('scale')"
          >
            <Scale3D aria-hidden="true" :size="14" :stroke-width="1.9" />
            <span>变焦</span>
          </button>
        </div>
        <p class="camera-nav-modes-hint">切到「机位视角」后，左键拖拽即可按当前模式移动 / 旋转 / 变焦。</p>
      </InspectorSection>
      <InspectorAxisGroup label="位置" :axes="positionAxes" />
      <InspectorSelectField
        label="注视目标"
        ariaLabel="注视目标模式"
        :value="targetSelectValue"
        :options="targetOptions"
        @change="handleTargetSelection"
      />
      <InspectorAxisGroup label="注视坐标" :axes="targetAxes" />
      <InspectorRangeNumberField
        label="视野角度 (FOV)"
        range-aria-label="机位 FOV 滑杆"
        number-aria-label="机位 FOV"
        max="120"
        min="10"
        step="0.1"
        :value="camera.fov"
        :on-value-change="updateCameraFov"
      />
      <InspectorSection title="相机截图" class-name="camera-capture-section">
        <button class="camera-capture-current-button" type="button" @click="void handleCameraCapture()">
          <Camera aria-hidden="true" data-testid="camera-current-capture-icon" :size="14" :stroke-width="1.9" />
          <span>当前机位截图</span>
        </button>
        <p v-if="captureError">{{ captureError }}</p>
        <div v-if="captures.length === 0" class="capture-list-placeholder">
          当前还没有机位截图，可先从当前机位生成一张预览。
        </div>
        <div v-else class="camera-capture-grid" aria-label="相机截图列表">
          <div v-for="capture in captures" :key="capture.id" class="camera-capture-card">
            <div
              class="camera-capture-thumb-wrap"
              @click="viewerCapture = capture"
              @mouseenter="hoveredCaptureId = capture.id"
              @mouseleave="clearHoveredCapture(capture.id)"
            >
              <img class="camera-capture-thumb" :alt="`${capture.name} 缩略图`" :src="capture.dataUrl" />
              <div
                :aria-label="`${capture.name} 缩略图操作`"
                class="camera-capture-actions"
                :class="{ 'is-visible': hoveredCaptureId === capture.id }"
                role="group"
              >
                <button
                  :aria-label="`删除截图 ${capture.name}`"
                  class="camera-capture-action"
                  type="button"
                  @click.stop="handleDeleteCapture(capture.id)"
                >
                  <Trash2 aria-hidden="true" :size="14" :stroke-width="1.9" />
                </button>
                <button
                  :aria-label="`发送到画布 ${capture.name}`"
                  class="camera-capture-action"
                  type="button"
                  @click.stop="sendCaptureToCanvas(capture)"
                >
                  <Send aria-hidden="true" :size="14" :stroke-width="1.9" />
                </button>
                <button
                  :aria-label="`查看截图 ${capture.name}`"
                  class="camera-capture-action"
                  type="button"
                  @click.stop="viewerCapture = capture"
                >
                  <Eye aria-hidden="true" :size="14" :stroke-width="1.9" />
                </button>
              </div>
            </div>
            <span class="camera-capture-name">{{ capture.name }}</span>
          </div>
        </div>
      </InspectorSection>
    </template>
    <div v-else class="camera-capture-tab">
      <p v-if="captureError">{{ captureError }}</p>
      <div class="camera-capture-overview">
        <div class="camera-capture-overview-scroll">
          <template v-if="hasAnyCameraCapture">
            <section
              v-for="group in nonEmptyCaptureGroups"
              :key="group.camera.id"
              :aria-label="`${group.camera.name}截图`"
              class="camera-capture-group"
            >
              <h3>{{ group.camera.name }}截图</h3>
              <div class="camera-capture-grid" aria-label="相机截图列表">
                <div v-for="capture in group.captures" :key="capture.id" class="camera-capture-card">
                  <div
                    class="camera-capture-thumb-wrap"
                    @click="viewerCapture = capture"
                    @mouseenter="hoveredCaptureId = capture.id"
                    @mouseleave="clearHoveredCapture(capture.id)"
                  >
                    <img class="camera-capture-thumb" :alt="`${capture.name} 缩略图`" :src="capture.dataUrl" />
                    <div
                      :aria-label="`${capture.name} 缩略图操作`"
                      class="camera-capture-actions"
                      :class="{ 'is-visible': hoveredCaptureId === capture.id }"
                      role="group"
                    >
                      <button
                        :aria-label="`删除截图 ${capture.name}`"
                        class="camera-capture-action"
                        type="button"
                        @click.stop="handleDeleteCapture(capture.id)"
                      >
                        <Trash2 aria-hidden="true" :size="14" :stroke-width="1.9" />
                      </button>
                      <button
                        :aria-label="`发送到画布 ${capture.name}`"
                        class="camera-capture-action"
                        type="button"
                        @click.stop="sendCaptureToCanvas(capture)"
                      >
                        <Send aria-hidden="true" :size="14" :stroke-width="1.9" />
                      </button>
                      <button
                        :aria-label="`查看截图 ${capture.name}`"
                        class="camera-capture-action"
                        type="button"
                        @click.stop="viewerCapture = capture"
                      >
                        <Eye aria-hidden="true" :size="14" :stroke-width="1.9" />
                      </button>
                    </div>
                  </div>
                  <span class="camera-capture-name">{{ capture.name }}</span>
                </div>
              </div>
            </section>
          </template>
          <div
            v-else
            class="camera-capture-empty object-search-empty-state"
            role="status"
            aria-label="暂无摄像机截图"
          >
            <span class="object-search-empty-icon" data-testid="camera-capture-empty-icon">
              <Images aria-hidden="true" :size="16" :stroke-width="1.8" />
            </span>
            <span>暂无摄像机截图</span>
          </div>
        </div>
      </div>
    </div>
    <div v-if="viewerCapture" aria-label="相机截图查看器" class="camera-capture-viewer" role="dialog" @click="closeViewer">
      <div
        aria-label="相机截图查看器工具栏"
        class="camera-capture-viewer-toolbar"
        role="toolbar"
        @click.stop
      >
        <button
          aria-label="放大图片"
          class="camera-capture-viewer-tool"
          type="button"
          @click="handleViewerZoom('in')"
        >
          <ZoomIn aria-hidden="true" :size="18" :stroke-width="2" />
        </button>
        <button
          aria-label="缩小图片"
          class="camera-capture-viewer-tool"
          type="button"
          @click="handleViewerZoom('out')"
        >
          <ZoomOut aria-hidden="true" :size="18" :stroke-width="2" />
        </button>
        <button
          aria-label="下载图片"
          class="camera-capture-viewer-tool"
          type="button"
          @click="downloadViewerCapture"
        >
          <Download aria-hidden="true" :size="18" :stroke-width="2" />
        </button>
        <button
          aria-label="关闭相机截图查看器"
          class="camera-capture-viewer-tool camera-capture-viewer-close"
          type="button"
          @click="closeViewer"
        >
          <X aria-hidden="true" :size="18" :stroke-width="2" />
        </button>
      </div>
      <div class="camera-capture-viewer-stage">
        <img
          :class="viewerImageClassName"
          :alt="`${viewerCapture.name} 查看大图`"
          :src="viewerCapture.dataUrl"
          :style="viewerImageStyle"
          :draggable="false"
          @click.stop
          @wheel="handleViewerWheel"
          @mousedown="handleViewerMouseDown"
        />
      </div>
    </div>

    <template #footer>
      <div v-if="activeTab === 'captures'" class="camera-capture-overview-footer">
        <button class="camera-capture-clear-all" type="button" @click="handleClearAllCaptures">
          <Trash2 aria-hidden="true" data-testid="camera-capture-clear-icon" :size="14" :stroke-width="1.9" />
          <span>清空全部</span>
        </button>
        <button
          class="camera-capture-send-all viewport-toolbar-crowd-confirm"
          type="button"
          @click="sendAllCapturesToCanvas"
        >
          <Send aria-hidden="true" data-testid="camera-capture-send-icon" :size="14" :stroke-width="1.9" />
          <span>发送到画布</span>
        </button>
      </div>
    </template>
  </InspectorPanel>
</template>