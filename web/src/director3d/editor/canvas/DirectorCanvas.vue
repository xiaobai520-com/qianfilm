<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { Matrix4, Quaternion, Vector3, PerspectiveCamera } from 'three'
import { DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT } from '../schema/cameraGeometry'
import { useDirectorStore, type CameraShotSnapshot } from '../store/directorStore'
import { DirectorStage } from './DirectorStage'
import ViewportAspectOverlay from './ViewportAspectOverlay.vue'
import ViewportToolbar from './ViewportToolbar.vue'
import PathToolPanel from './PathToolPanel.vue'
import CameraPreviewWindow from './CameraPreviewWindow.vue'
import type { ViewportSafeAreaInsets } from './viewportAspectFrame'

const store = useDirectorStore()
const canvasEl = ref<HTMLCanvasElement | null>(null)
const labelLayerEl = ref<HTMLElement | null>(null)
const hostEl = ref<HTMLElement | null>(null)
const toolbarRef = ref<InstanceType<typeof ViewportToolbar> | null>(null)
// Three.js 对象绝不能被 Vue 深代理：scene/camera 里的矩阵是只读属性，
// 代理后 render 会报 “read-only and non-configurable data property”。
const stage = shallowRef<DirectorStage | null>(null)
const cameraSnapshot = ref<CameraShotSnapshot>({ ...DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT })
const toolbarHeight = ref(46)
const panoramaError = ref(false)
let toolbarObserver: ResizeObserver | null = null

const viewMode = computed(() => store.viewMode)
const transformMode = computed(() => store.transformMode)
const viewportAspectRatio = computed(() => store.viewportAspectRatio)
const viewportRuleOfThirdsEnabled = computed(() => store.viewportRuleOfThirdsEnabled)
const viewportPanelsCollapsed = computed(() => store.viewportPanelsCollapsed)

const safeAreaInsets = computed<ViewportSafeAreaInsets>(() =>
  viewportPanelsCollapsed.value
    ? { left: 0, right: 0, top: 0, bottom: 0 }
    : { left: 220, right: 300, top: 0, bottom: 0 },
)

const aspectOverlayBottomPadding = computed(() => 40 + 40 + toolbarHeight.value)
const gizmoRightOffset = computed(() => (viewportPanelsCollapsed.value ? 20 : 320))

const GIZMO_AXIS_HIT_TARGETS = [
  { label: '切换到 X 正向视图', className: 'is-x-positive', color: '#E56C5B', direction: [1, 0, 0] as [number, number, number] },
  { label: '切换到 Y 正向视图', className: 'is-y-positive', color: '#6CDB7A', direction: [0, 1, 0] as [number, number, number] },
  { label: '切换到 Z 正向视图', className: 'is-z-positive', color: '#7AA7FF', direction: [0, 0, 1] as [number, number, number] },
  { label: '切换到 X 反向视图', className: 'is-x-negative', color: '#7f4a43', direction: [-1, 0, 0] as [number, number, number] },
  { label: '切换到 Y 反向视图', className: 'is-y-negative', color: '#436f47', direction: [0, -1, 0] as [number, number, number] },
  { label: '切换到 Z 反向视图', className: 'is-z-negative', color: '#4a6288', direction: [0, 0, -1] as [number, number, number] },
]

const GIZMO_AXIS_SCREEN_RADIUS = 25
const GIZMO_AXIS_HIT_SIZE = 15
const GIZMO_HIT_LAYER_CENTER = 40

function toSnapshotTuple(vector: Vector3): [number, number, number] {
  return [vector.x, vector.y, vector.z].map((value) => Number(value.toFixed(6))) as [
    number,
    number,
    number,
  ]
}

function getViewportSnapshotFromGizmoDirection(
  snapshot: CameraShotSnapshot,
  direction: Vector3,
): CameraShotSnapshot {
  const target = new Vector3(...snapshot.target)
  const currentPosition = new Vector3(...snapshot.position)
  const radius = Math.max(currentPosition.distanceTo(target), 0.000001)
  const nextDirection = direction.lengthSq() === 0 ? new Vector3(0, 0, 1) : direction.clone().normalize()
  const nextPosition = target.clone().add(nextDirection.multiplyScalar(radius))
  return {
    fov: snapshot.fov,
    position: toSnapshotTuple(nextPosition),
    target: snapshot.target,
  }
}

function getGizmoButtonStyle(direction: [number, number, number]) {
  const snapshot = cameraSnapshot.value
  const relativeCamera = new Vector3(...snapshot.position).sub(new Vector3(...snapshot.target))
  const camera = new PerspectiveCamera(snapshot.fov, 1)
  const safeCameraPosition = relativeCamera.lengthSq() === 0 ? new Vector3(0, 0, 1) : relativeCamera
  camera.position.copy(safeCameraPosition)
  camera.lookAt(0, 0, 0)
  camera.updateMatrixWorld()
  const gizmoQuaternion = new Quaternion().setFromRotationMatrix(new Matrix4().copy(camera.matrix).invert())
  const projectedDirection = new Vector3(...direction).applyQuaternion(gizmoQuaternion)
  const left = GIZMO_HIT_LAYER_CENTER + projectedDirection.x * GIZMO_AXIS_SCREEN_RADIUS - GIZMO_AXIS_HIT_SIZE / 2
  const top = GIZMO_HIT_LAYER_CENTER - projectedDirection.y * GIZMO_AXIS_SCREEN_RADIUS - GIZMO_AXIS_HIT_SIZE / 2
  return {
    left: `${Number(left.toFixed(3))}px`,
    top: `${Number(top.toFixed(3))}px`,
    zIndex: String(Math.round((projectedDirection.z + 1) * 100)),
  }
}

const gizmoButtons = computed(() =>
  GIZMO_AXIS_HIT_TARGETS.map((target) => {
    const style = getGizmoButtonStyle(target.direction)
    return {
      ...target,
      style,
      x: Number.parseFloat(style.left) + GIZMO_AXIS_HIT_SIZE / 2,
      y: Number.parseFloat(style.top) + GIZMO_AXIS_HIT_SIZE / 2,
    }
  }),
)

const gizmoAxes = computed(() =>
  gizmoButtons.value.filter((target) => target.direction.some((value) => value > 0)),
)

function selectGizmoDirection(direction: [number, number, number]) {
  if (viewMode.value !== 'director') store.setViewMode('director')
  const next = getViewportSnapshotFromGizmoDirection(cameraSnapshot.value, new Vector3(...direction))
  stage.value?.applyDirectorSnapshot(next)
}

function getViewportCameraSnapshot() {
  return stage.value?.getSnapshot() ?? cameraSnapshot.value
}

async function capturePreview() {
  if (!stage.value) return ''
  try {
    const results = await stage.value.capture({ preset: 'current', source: 'camera-panel' })
    return results[0]?.dataUrl ?? ''
  } catch {
    return ''
  }
}

const exportingVideo = computed(() => toolbarRef.value?.videoRecording ?? false)
function exportVideo(fps: number) {
  void toolbarRef.value?.exportReferenceVideo(fps)
}

function focusModel(id: string) {
  stage.value?.focusModel(id)
}

defineExpose({ capturePreview, exportVideo, exportingVideo, focusModel })

function onCameraSnapshot(snapshot: CameraShotSnapshot) {
  cameraSnapshot.value = snapshot
}

function updateToolbarHeight() {
  const element = toolbarRef.value?.toolbarElement
  if (!element) return
  toolbarHeight.value = Math.max(element.offsetHeight, 46)
}

onMounted(() => {
  if (!canvasEl.value || !labelLayerEl.value || !hostEl.value) return
  stage.value = new DirectorStage({
    canvas: canvasEl.value,
    labelLayer: labelLayerEl.value,
    hostElement: hostEl.value,
    getBottomPadding: () => aspectOverlayBottomPadding.value,
    getSafeAreaInsets: () => safeAreaInsets.value,
    onCameraSnapshot,
    onPanoramaError: (error) => {
      panoramaError.value = error
    },
  })
  stage.value.markDirty()
  updateToolbarHeight()
  const toolbarElement = toolbarRef.value?.toolbarElement
  if (toolbarElement && typeof ResizeObserver !== 'undefined') {
    toolbarObserver = new ResizeObserver(updateToolbarHeight)
    toolbarObserver.observe(toolbarElement)
  }
})

watch(
  () => store.project,
  () => stage.value?.markDirty(),
  { deep: true },
)

watch(
  () => store.viewportAspectRatio,
  () => stage.value?.markDirty(),
)

onBeforeUnmount(() => {
  toolbarObserver?.disconnect()
  toolbarObserver = null
  stage.value?.dispose()
  stage.value = null
})
</script>

<template>
  <div class="canvas-frame">
    <div ref="hostEl" class="director-canvas" data-testid="director-canvas">
      <canvas ref="canvasEl" aria-label="3D导演台画布" />
      <div ref="labelLayerEl" class="viewport-label-layer" />
      <div v-if="panoramaError" class="viewport-error-card" role="status">
        <strong>全景图加载失败</strong>
        <span>请重新导入 JPG / PNG / WEBP 图片</span>
      </div>
    </div>
    <div v-if="viewMode === 'camera'" class="camera-nav-hint">
      {{
        transformMode === 'translate'
          ? '移动机位：左键拖拽平移'
          : transformMode === 'rotate'
            ? '旋转机位：左键拖拽环视'
            : '机位变焦：左键上下拖拽'
      }}
    </div>
    <ViewportAspectOverlay
      :ratio="viewportAspectRatio"
      :bottom-padding="aspectOverlayBottomPadding"
      :safe-area-insets="safeAreaInsets"
      :show-rule-of-thirds="viewportRuleOfThirdsEnabled"
      :on-toggle-rule-of-thirds="store.setViewportRuleOfThirdsEnabled"
    />
    <div class="viewport-gizmo-overlay" aria-label="3D视口原生坐标控件" :style="{ right: `${gizmoRightOffset}px` }">
      <svg class="viewport-gizmo-canvas" viewBox="0 0 80 80" aria-hidden="true">
        <circle cx="40" cy="40" r="26" fill="none" stroke="rgba(138,180,255,0.35)" stroke-width="1" />
        <line
          v-for="axis in gizmoAxes"
          :key="`line-${axis.className}`"
          x1="40"
          y1="40"
          :x2="axis.x"
          :y2="axis.y"
          :stroke="axis.color"
          stroke-width="2"
          stroke-linecap="round"
        />
        <circle cx="40" cy="40" r="3.5" fill="#8AB4FF" />
      </svg>
      <div class="viewport-gizmo-hit-layer" aria-label="3D视口坐标切换按钮">
        <button
          v-for="target in gizmoButtons"
          :key="target.label"
          :aria-label="target.label"
          class="viewport-gizmo-hit-button"
          :class="target.className"
          :style="{ ...target.style, background: target.color }"
          type="button"
          @click="selectGizmoDirection(target.direction)"
        />
      </div>
    </div>
    <ViewportToolbar ref="toolbarRef" :get-viewport-camera-snapshot="getViewportCameraSnapshot" />
    <CameraPreviewWindow />
    <PathToolPanel />
  </div>
</template>
