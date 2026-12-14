<script setup lang="ts">
import {
  computed,
  onBeforeUnmount,
  onMounted,
  ref,
  watch,
  type Component,
  type CSSProperties,
} from 'vue'
import {
  Box,
  Boxes,
  Brush,
  Camera,
  ChevronRight,
  Clapperboard,
  Expand,
  Grid2X2,
  Grid3X3,
  Image,
  ImagePlus,
  Move3D,
  Plus,
  Ratio,
  Rotate3D,
  Scale3D,
  Trash2,
  UserPlus,
  Video,
  X,
} from 'lucide-vue-next'
import { requestViewportCapture } from '../io/captureBridge'
import { postDirectorDeskCapturesToHost, postDirectorDeskVideoToHost } from '../io/hostBridge'
import {
  requestViewportVideoRecord,
  type ViewportVideoProgress,
} from '../io/videoExportBridge'
import { readLocalModelFile } from '../loaders/localModelImport'
import { readPanoramaFile } from '../loaders/panoramaImport'
import {
  getModelLibraryItems,
  MODEL_LIBRARY_CATEGORIES,
  type ModelLibraryCategoryId,
  type ModelLibraryItem,
} from '../modelLibrary/modelLibraryCatalog'
import {
  VIEWPORT_ASPECT_RATIO_OPTIONS,
  type ViewportAspectRatio,
} from '../schema/viewportAspectRatio'
import { BODY_TYPE_OPTIONS, type CharacterBodyType } from '../runtime/mannequin/bodyTypes'
import { GEOMETRY_PRIMITIVE_OPTIONS, type GeometryPrimitiveType } from '../schema/directorProject'
import {
  useDirectorStore,
  type CameraShotSnapshot,
  type CrowdCharactersInput,
  type TransformMode,
} from '../store/directorStore'

type ToolbarAction = {
  label: string
  icon: Component
  mode?: TransformMode
  onClick: () => void
}

const props = defineProps<{
  getViewportCameraSnapshot?: () => CameraShotSnapshot
  toolbarContainer?: HTMLElement | null
}>()

const DEFAULT_VIEWPORT_TOOLBAR_HEIGHT = 46
const DEFAULT_CROWD_ROWS = 3
const DEFAULT_CROWD_COLUMNS = 3
const DEFAULT_CROWD_SPACING = 1.2
const MIN_CROWD_GRID_SIZE = 1
const MAX_CROWD_GRID_SIZE = 12
const MIN_CROWD_SPACING = 0.1
const MAX_CROWD_SPACING = 10

function clampCrowdGridSize(value: number) {
  if (!Number.isFinite(value)) return MIN_CROWD_GRID_SIZE
  return Math.min(MAX_CROWD_GRID_SIZE, Math.max(MIN_CROWD_GRID_SIZE, Math.round(value)))
}

function clampCrowdSpacing(value: number) {
  if (!Number.isFinite(value)) return DEFAULT_CROWD_SPACING
  return Math.min(MAX_CROWD_SPACING, Math.max(MIN_CROWD_SPACING, Number(value.toFixed(2))))
}

function waitForNextAnimationFrame() {
  return new Promise<void>((resolve) => {
    requestAnimationFrame(() => resolve())
  })
}

const store = useDirectorStore()
const viewportAspectRatio = computed(() => store.viewportAspectRatio)

const toolbarElement = ref<HTMLDivElement | null>(null)
const aspectRatioPanelElement = ref<HTMLDivElement | null>(null)
const characterTriggerElement = ref<HTMLButtonElement | null>(null)
const geometryTriggerElement = ref<HTMLButtonElement | null>(null)
const crowdTriggerElement = ref<HTMLButtonElement | null>(null)
const modelLibraryTriggerElement = ref<HTMLButtonElement | null>(null)
const characterMenuElement = ref<HTMLDivElement | null>(null)
const geometryMenuElement = ref<HTMLDivElement | null>(null)
const crowdPanelElement = ref<HTMLDivElement | null>(null)
const modelLibraryPanelElement = ref<HTMLDivElement | null>(null)
const sceneLocalModelInputElement = ref<HTMLInputElement | null>(null)
const libraryLocalModelInputElement = ref<HTMLInputElement | null>(null)
const panoramaInputElement = ref<HTMLInputElement | null>(null)

const characterMenuOpen = ref(false)
const geometryMenuOpen = ref(false)
const crowdPanelOpen = ref(false)
const modelLibraryOpen = ref(false)
const aspectRatioPanelOpen = ref(false)
const toolbarStatus = ref('')
const toolbarStatusError = ref(false)
const videoRecording = ref(false)
const videoProgress = ref<ViewportVideoProgress | null>(null)
let toolbarStatusTimer: number | undefined
let videoAbortController: AbortController | null = null
const toolbarHeight = ref(DEFAULT_VIEWPORT_TOOLBAR_HEIGHT)
const characterMenuStyle = ref<CSSProperties>({})
const geometryMenuStyle = ref<CSSProperties>({})
const crowdPanelStyle = ref<CSSProperties>({})
const modelLibraryPanelStyle = ref<CSSProperties>({})
const crowdBodyType = ref<CharacterBodyType>(BODY_TYPE_OPTIONS[0]?.bodyType ?? 'mannequin')
const crowdRows = ref(String(DEFAULT_CROWD_ROWS))
const crowdColumns = ref(String(DEFAULT_CROWD_COLUMNS))
const crowdSpacing = ref(String(DEFAULT_CROWD_SPACING))
const activeModelLibraryCategoryId = ref<ModelLibraryCategoryId>('convenience')

const aspectRatioPanelStyle = computed<CSSProperties>(() => ({
  '--viewport-toolbar-height': `${toolbarHeight.value}px`,
}))

const modelLibraryItems = getModelLibraryItems()

const myModelLibraryItems = computed<ModelLibraryItem[]>(() =>
  store.project.assets
    .filter((asset) => asset.sourceType === 'model' && asset.assetSource === 'local')
    .map(
      (asset): ModelLibraryItem => ({
        categoryId: 'my-models',
        fileName: asset.fileName,
        id: asset.id,
        name: asset.name ?? asset.fileName.replace(/\.(fbx|obj)$/i, ''),
        thumbUrl: undefined,
        url: asset.url,
      }),
    ),
)

const activeModelLibraryItems = computed<ModelLibraryItem[]>(() => {
  if (activeModelLibraryCategoryId.value === 'my-models') {
    return myModelLibraryItems.value
  }

  return modelLibraryItems.filter((item) => item.categoryId === activeModelLibraryCategoryId.value)
})

function getCrowdInputValue(): CrowdCharactersInput {
  return {
    bodyType: crowdBodyType.value,
    rows: clampCrowdGridSize(Number(crowdRows.value)),
    columns: clampCrowdGridSize(Number(crowdColumns.value)),
    spacing: clampCrowdSpacing(Number(crowdSpacing.value)),
  }
}

const crowdInputValue = computed(() => getCrowdInputValue())
const crowdTotalCount = computed(() => crowdInputValue.value.rows * crowdInputValue.value.columns)

async function handleLocalModelChange(event: Event, addToScene: boolean) {
  const input = event.currentTarget as HTMLInputElement | null
  if (!input) return

  const files = Array.from(input.files ?? [])
  if (!files.length) return

  let imported = 0
  try {
    for (const [index, file] of files.entries()) {
      showToolbarStatus(`正在读取模型 ${index + 1}/${files.length}：${file.name}`)
      const result = await readLocalModelFile(file)
      store.addImportedAsset({
        kind: 'prop',
        ...result,
        addToScene,
        assetSource: 'local',
      })
      imported += 1
    }
    showToolbarStatus(
      addToScene
        ? `已导入 ${imported} 个模型并放到场景中`
        : `已导入 ${imported} 个模型，可在「模型库 → 我的模型」里添加`,
    )
  } catch (error) {
    showToolbarStatus(
      error instanceof Error ? error.message : '本地模型导入失败',
      true,
    )
  } finally {
    input.value = ''
  }
}

async function handlePanoramaChange(event: Event) {
  const input = event.currentTarget as HTMLInputElement | null
  if (!input) return

  const file = input.files?.[0]
  if (!file) return

  try {
    const result = await readPanoramaFile(file)
    store.addImportedAsset({ kind: 'panorama', ...result })
  } catch {
    // The toolbar keeps file actions quiet; detailed import feedback lives in the side panel.
  } finally {
    input.value = ''
  }
}

function showToolbarStatus(message: string, error = false) {
  toolbarStatus.value = message
  toolbarStatusError.value = error
  if (toolbarStatusTimer) window.clearTimeout(toolbarStatusTimer)
  toolbarStatusTimer = window.setTimeout(() => {
    toolbarStatus.value = ''
    toolbarStatusError.value = false
  }, 3600)
}

const videoProgressPercent = computed(() => {
  const progress = videoProgress.value
  if (!progress || progress.frameCount <= 0) return 0
  return Math.max(0, Math.min(100, Math.round((progress.frame / progress.frameCount) * 100)))
})

const videoPhaseLabel = computed(() => {
  const phase = videoProgress.value?.phase
  if (phase === 'preparing') return '正在准备白模参考视频…'
  if (phase === 'finishing') return '正在封装 MP4…'
  return '正在逐帧渲染白模参考视频…'
})

async function handleCapture(preset: 'current' | 'four' | 'twelve') {
  const previousViewMode = store.viewMode
  const previousCameraId = store.project.activeCameraId
  const previousSelectedObjectId = store.selectedObjectId
  const previousSelectedCrowdId = store.selectedCrowdId
  let targetCameraId = previousCameraId
  try {
    targetCameraId =
      previousViewMode === 'director'
        ? store.addCameraShot(props.getViewportCameraSnapshot?.())
        : previousCameraId

    store.setViewMode('camera')
    await waitForNextAnimationFrame()

    const results = await requestViewportCapture({
      preset,
      source: 'camera-panel',
      cameraId: targetCameraId,
    })
    store.addCameraCaptures(
      targetCameraId,
      results.map((result) => result.dataUrl),
    )
    // 工具栏截图必须真的落到画布：只塞进机位截图列表时，用户看不到任何结果，
    // 会以为按钮没实现。这里同时交给宿主铺成图片节点。
    postDirectorDeskCapturesToHost(
      results.map((result, index) => ({
        dataUrl: result.dataUrl,
        fileName: `${result.label || `导演台截图-${index + 1}`}.png`,
      })),
    )
    showToolbarStatus(`已生成 ${results.length} 张截图，正在铺到画布`)
  } catch (error) {
    showToolbarStatus(error instanceof Error ? error.message : '截图失败', true)
  } finally {
    // 截图只是借用一下相机构图，不能把用户正在用的机位换掉。
    if (previousCameraId && previousCameraId !== targetCameraId) {
      store.setActiveCamera(previousCameraId)
    }
    store.setViewMode(previousViewMode)
    if (previousSelectedCrowdId) {
      store.selectCrowd(previousSelectedCrowdId)
    } else if (previousSelectedObjectId) {
      store.selectObject(previousSelectedObjectId)
    }
  }
}

async function exportReferenceVideo(fps = 30) {
  if (videoRecording.value) return
  if (store.viewMode === 'camera' && !store.project.cameras.length) {
    showToolbarStatus('请先添加一个机位，再导出参考视频', true)
    return
  }
  if (!(store.project.timeline?.tracks?.length ?? 0)) {
    showToolbarStatus('时间轴还没有关键帧：先打开播放模式，给角色或机位拖出轨迹', true)
    return
  }

  videoRecording.value = true
  videoAbortController = new AbortController()
  const duration = Math.max(1, Number(store.project.timeline?.duration) || 10)
  videoProgress.value = {
    phase: 'preparing',
    time: 0,
    duration,
    frame: 0,
    frameCount: Math.max(1, Math.round(duration * fps)),
    width: 0,
    height: 0,
  }

  try {
    const result = await requestViewportVideoRecord({
      fps,
      signal: videoAbortController.signal,
      onProgress: (progress) => {
        videoProgress.value = progress
      },
    })
    if (videoAbortController.signal.aborted) return
    const cameraName =
      store.viewMode === 'camera'
        ? store.project.cameras.find((camera) => camera.id === store.project.activeCameraId)?.name
        : '当前视角'
    const delivered = postDirectorDeskVideoToHost(
      result.file,
      `导演台参考视频-${cameraName || '当前视角'}`,
    )
    showToolbarStatus(
      delivered
        ? `参考视频 ${result.width}×${result.height} 已生成，正在铺到画布`
        : '参考视频已生成并开始下载',
    )
  } catch (error) {
    if ((error as DOMException | undefined)?.name === 'AbortError') {
      showToolbarStatus('已取消视频导出')
    } else {
      showToolbarStatus(error instanceof Error ? error.message : '视频导出失败', true)
    }
  } finally {
    videoRecording.value = false
    videoAbortController = null
    videoProgress.value = null
  }
}

function cancelVideoExport() {
  videoAbortController?.abort()
}

function selectTransformMode(mode: TransformMode) {
  store.setTransformMode(mode)
}

function toggleCharacterMenu() {
  characterMenuOpen.value = !characterMenuOpen.value
  geometryMenuOpen.value = false
  crowdPanelOpen.value = false
  modelLibraryOpen.value = false
  aspectRatioPanelOpen.value = false
}

function addCharacterWithBodyType(bodyType: CharacterBodyType) {
  store.addPresetCharacter(bodyType)
  const label = BODY_TYPE_OPTIONS.find((item) => item.bodyType === bodyType)?.label
  showToolbarStatus(`已新建角色${label ? `：${label}` : ''}`)
  characterMenuOpen.value = false
  geometryMenuOpen.value = false
  crowdPanelOpen.value = false
}

function addGeometryWithType(geometryType: GeometryPrimitiveType) {
  store.addGeometryPrimitive(geometryType)
  const label = GEOMETRY_PRIMITIVE_OPTIONS.find((item) => item.type === geometryType)?.label
  showToolbarStatus(`已新建几何体${label ? `：${label}` : ''}（不是替换当前角色）`)
  characterMenuOpen.value = false
  geometryMenuOpen.value = false
  crowdPanelOpen.value = false
}

function openCrowdPanel() {
  crowdPanelOpen.value = true
  geometryMenuOpen.value = false
}

function closeCrowdPanel() {
  crowdPanelOpen.value = false
}

function openGeometryPanel() {
  geometryMenuOpen.value = true
  crowdPanelOpen.value = false
}

function closeCharacterSubmenus() {
  geometryMenuOpen.value = false
  crowdPanelOpen.value = false
}

function applyCrowdValueDrafts(input: CrowdCharactersInput) {
  crowdRows.value = String(input.rows)
  crowdColumns.value = String(input.columns)
  crowdSpacing.value = String(input.spacing)
}

function addCrowd() {
  const nextInput = getCrowdInputValue()
  applyCrowdValueDrafts(nextInput)
  store.addCrowdCharacters(nextInput)
  showToolbarStatus(
    `已新建群众：${nextInput.rows}×${nextInput.columns}，共${nextInput.rows * nextInput.columns}人`,
  )
  characterMenuOpen.value = false
  geometryMenuOpen.value = false
  crowdPanelOpen.value = false
}

function toggleModelLibrary() {
  modelLibraryOpen.value = !modelLibraryOpen.value
  characterMenuOpen.value = false
  geometryMenuOpen.value = false
  crowdPanelOpen.value = false
  aspectRatioPanelOpen.value = false
}

function addModelLibraryItem(item: ModelLibraryItem) {
  store.addImportedAsset({
    kind: 'prop',
    assetSource: 'library',
    fileName: item.fileName,
    name: item.name,
    url: item.url,
  })
  modelLibraryOpen.value = false
}

function handleMyModelsImport() {
  libraryLocalModelInputElement.value?.click()
}

function addMyModelToScene(item: ModelLibraryItem) {
  store.addObjectFromAsset(item.id)
  modelLibraryOpen.value = false
}

function removeMyModel(item: ModelLibraryItem) {
  store.removeImportedAsset(item.id)
}

function addCameraFromViewport() {
  const snapshot = props.getViewportCameraSnapshot?.()
  store.addCameraShot(snapshot)
  showToolbarStatus('已新建机位')
}

function toggleAspectRatioPanel() {
  aspectRatioPanelOpen.value = !aspectRatioPanelOpen.value
  characterMenuOpen.value = false
  geometryMenuOpen.value = false
  crowdPanelOpen.value = false
  modelLibraryOpen.value = false
}

function selectAspectRatio(ratio: ViewportAspectRatio) {
  store.setViewportAspectRatio(ratio)
  aspectRatioPanelOpen.value = false
}

const leadingActions: ToolbarAction[] = [
  { label: '移动', icon: Move3D, mode: 'translate', onClick: () => selectTransformMode('translate') },
  { label: '旋转', icon: Rotate3D, mode: 'rotate', onClick: () => selectTransformMode('rotate') },
  { label: '缩放', icon: Scale3D, mode: 'scale', onClick: () => selectTransformMode('scale') },
  { label: '路径画笔', icon: Brush, onClick: () => store.setPathToolActive(!store.pathToolActive) },
]

const importActions: ToolbarAction[] = [
  { label: '导入全景图', icon: ImagePlus, onClick: () => panoramaInputElement.value?.click() },
  {
    label: '导入本地模型',
    icon: Box,
    onClick: () => {
      sceneLocalModelInputElement.value?.click()
    },
  },
]

const modelLibraryAction: ToolbarAction = {
  label: '模型库',
  icon: Boxes,
  onClick: toggleModelLibrary,
}

const trailingActions: ToolbarAction[] = [
  { label: '添加机位', icon: Video, onClick: addCameraFromViewport },
  { label: '选择画幅比例', icon: Ratio, onClick: toggleAspectRatioPanel },
  { label: '当前视角截图', icon: Camera, onClick: () => { void handleCapture('current') } },
  { label: '四方位截图', icon: Grid2X2, onClick: () => { void handleCapture('four') } },
  { label: '十二方位截图', icon: Grid3X3, onClick: () => { void handleCapture('twelve') } },
  { label: '导出参考视频（MP4）', icon: Clapperboard, onClick: () => { void exportReferenceVideo() } },
  { label: '全屏', icon: Expand, onClick: () => store.toggleViewportPanelsCollapsed() },
]

function isActionActive(action: ToolbarAction) {
  if (action.label === '路径画笔') return store.pathToolActive
  return action.mode ? store.transformMode === action.mode : false
}

function getActionButtonClass(action: ToolbarAction) {
  return `ui-icon-button viewport-toolbar-button${isActionActive(action) ? ' is-active' : ''}`
}

function isAspectRatioActive(id: ViewportAspectRatio) {
  return id === viewportAspectRatio.value
}

function getAspectRatioButtonClass(id: ViewportAspectRatio) {
  return `viewport-aspect-option${isAspectRatioActive(id) ? ' is-active' : ''}`
}

function getAspectRatioFrameClass(id: ViewportAspectRatio) {
  return `viewport-aspect-option-frame viewport-aspect-option-frame-${id.replace(':', '-')}`
}

function getFloatingFrameElement() {
  return props.toolbarContainer ?? toolbarElement.value?.parentElement ?? null
}

function updateToolbarHeight() {
  const element = toolbarElement.value
  if (!element) return

  const nextHeight = Math.max(element.offsetHeight, DEFAULT_VIEWPORT_TOOLBAR_HEIGHT)
  if (toolbarHeight.value !== nextHeight) {
    toolbarHeight.value = nextHeight
  }
}

function updateFloatingPositions() {
  const toolbarElementValue = toolbarElement.value
  const frameElement = getFloatingFrameElement()
  if (!toolbarElementValue || !frameElement) return

  const frameRect = frameElement.getBoundingClientRect()

  if (characterMenuOpen.value && characterTriggerElement.value) {
    const triggerRect = characterTriggerElement.value.getBoundingClientRect()
    characterMenuStyle.value = {
      left: `${triggerRect.left - frameRect.left + triggerRect.width / 2}px`,
      bottom: `${frameRect.bottom - triggerRect.top + 8}px`,
    }
  }

  if (geometryMenuOpen.value && geometryTriggerElement.value) {
    const triggerRect = geometryTriggerElement.value.getBoundingClientRect()
    geometryMenuStyle.value = {
      left: `${triggerRect.right - frameRect.left + 8}px`,
      bottom: `${frameRect.bottom - triggerRect.bottom}px`,
    }
  }

  if (crowdPanelOpen.value && crowdTriggerElement.value) {
    const triggerRect = crowdTriggerElement.value.getBoundingClientRect()
    crowdPanelStyle.value = {
      left: `${triggerRect.right - frameRect.left + 8}px`,
      bottom: `${frameRect.bottom - triggerRect.bottom}px`,
    }
  }

  if (modelLibraryOpen.value) {
    const toolbarRect = toolbarElementValue.getBoundingClientRect()
    modelLibraryPanelStyle.value = {
      left: `${toolbarRect.left - frameRect.left + toolbarRect.width / 2}px`,
      bottom: `${frameRect.bottom - toolbarRect.top + 10}px`,
    }
  }
}

let toolbarResizeObserver: ResizeObserver | null = null
let floatingResizeObserver: ResizeObserver | null = null

function connectToolbarResizeObserver() {
  toolbarResizeObserver?.disconnect()
  toolbarResizeObserver = null

  if (typeof ResizeObserver === 'undefined') return
  const element = toolbarElement.value
  if (!element) return

  toolbarResizeObserver = new ResizeObserver(updateToolbarHeight)
  toolbarResizeObserver.observe(element)
}

function connectFloatingResizeObserver() {
  floatingResizeObserver?.disconnect()
  floatingResizeObserver = null

  if (typeof ResizeObserver === 'undefined') return
  const frameElement = getFloatingFrameElement()
  const toolbarElementValue = toolbarElement.value
  if (!frameElement || !toolbarElementValue) return

  const observer = new ResizeObserver(updateFloatingPositions)
  observer.observe(frameElement)
  observer.observe(toolbarElementValue)

  const triggerElements = [
    characterTriggerElement.value,
    geometryTriggerElement.value,
    crowdTriggerElement.value,
    modelLibraryTriggerElement.value,
  ]

  for (const element of triggerElements) {
    if (element) observer.observe(element)
  }

  floatingResizeObserver = observer
}

const isAnyMenuOpen = computed(
  () =>
    characterMenuOpen.value ||
    geometryMenuOpen.value ||
    crowdPanelOpen.value ||
    modelLibraryOpen.value ||
    aspectRatioPanelOpen.value,
)

function isNodeInsideOpenSurface(target: Node) {
  const surfaces = [
    toolbarElement.value,
    characterMenuElement.value,
    geometryMenuElement.value,
    crowdPanelElement.value,
    modelLibraryPanelElement.value,
    aspectRatioPanelElement.value,
    sceneLocalModelInputElement.value,
    libraryLocalModelInputElement.value,
    panoramaInputElement.value,
  ]

  return surfaces.some((element) => element?.contains(target))
}

function closeAllMenus() {
  characterMenuOpen.value = false
  geometryMenuOpen.value = false
  crowdPanelOpen.value = false
  modelLibraryOpen.value = false
  aspectRatioPanelOpen.value = false
}

function handleOutsidePointerDown(event: PointerEvent) {
  // 组件在 ShadowRoot 里，document 上拿到的 event.target 会被重定向成
  // 宿主 div，而不是菜单里的按钮。只看 target 会把「点菜单项」误判成
  // 「点外面」，pointerdown 就把菜单关掉，后面的 click 永远到不了按钮。
  // composedPath() 能看到 ShadowRoot 内部的真实路径。
  const path =
    typeof event.composedPath === "function" ? event.composedPath() : [event.target]
  const inside = path.some(
    (node) => node instanceof Node && isNodeInsideOpenSurface(node)
  )
  if (!inside) closeAllMenus()
}

function handleWindowResize() {
  updateToolbarHeight()
  updateFloatingPositions()
}

watch(isAnyMenuOpen, (open) => {
  if (open) {
    document.addEventListener('pointerdown', handleOutsidePointerDown)
    return
  }

  document.removeEventListener('pointerdown', handleOutsidePointerDown)
})

watch(
  [characterMenuOpen, geometryMenuOpen, crowdPanelOpen, modelLibraryOpen],
  () => {
    updateFloatingPositions()
    connectFloatingResizeObserver()
  },
  { flush: 'post' },
)

onMounted(() => {
  updateToolbarHeight()
  updateFloatingPositions()
  connectToolbarResizeObserver()
  connectFloatingResizeObserver()
  window.addEventListener('resize', handleWindowResize)
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', handleOutsidePointerDown)
  window.removeEventListener('resize', handleWindowResize)
  toolbarResizeObserver?.disconnect()
  floatingResizeObserver?.disconnect()
  if (toolbarStatusTimer) window.clearTimeout(toolbarStatusTimer)
  videoAbortController?.abort()
})

defineExpose({ toolbarElement, exportReferenceVideo, videoRecording })
</script>

<template>
  <div ref="toolbarElement" class="viewport-toolbar" role="group" aria-label="3D视口快捷工具">
    <button
      v-for="action in leadingActions"
      :key="action.label"
      :aria-label="action.label"
      :aria-pressed="action.mode ? isActionActive(action) : undefined"
      :class="getActionButtonClass(action)"
      type="button"
      @click="action.onClick()"
    >
      <component :is="action.icon" aria-hidden="true" :size="17" :stroke-width="1.9" />
      <span class="viewport-toolbar-label">{{ action.label }}</span>
    </button>
    <div class="viewport-toolbar-menu-wrap">
      <button
        ref="characterTriggerElement"
        :aria-expanded="characterMenuOpen"
        aria-label="添加角色"
        class="ui-icon-button viewport-toolbar-button"
        type="button"
        @click="toggleCharacterMenu"
      >
        <UserPlus aria-hidden="true" :size="17" :stroke-width="1.9" />
        <span class="viewport-toolbar-label">添加角色</span>
      </button>
    </div>
    <button
      v-for="action in importActions"
      :key="action.label"
      :aria-label="action.label"
      :class="getActionButtonClass(action)"
      type="button"
      @click="action.onClick()"
    >
      <component :is="action.icon" aria-hidden="true" :size="17" :stroke-width="1.9" />
      <span class="viewport-toolbar-label">{{ action.label }}</span>
    </button>
    <button
      ref="modelLibraryTriggerElement"
      :aria-label="modelLibraryAction.label"
      :class="getActionButtonClass(modelLibraryAction)"
      type="button"
      @click="modelLibraryAction.onClick()"
    >
      <component :is="modelLibraryAction.icon" aria-hidden="true" :size="17" :stroke-width="1.9" />
      <span class="viewport-toolbar-label">{{ modelLibraryAction.label }}</span>
    </button>
    <button
      v-for="action in trailingActions"
      :key="action.label"
      :aria-label="action.label"
      :aria-pressed="action.mode ? isActionActive(action) : undefined"
      :class="getActionButtonClass(action)"
      type="button"
      @click="action.onClick()"
    >
      <component :is="action.icon" aria-hidden="true" :size="17" :stroke-width="1.9" />
      <span class="viewport-toolbar-label">{{ action.label }}</span>
    </button>
  </div>
  <div
    v-if="toolbarStatus"
    class="viewport-toolbar-status"
    :class="{ 'is-error': toolbarStatusError }"
    role="status"
  >
    {{ toolbarStatus }}
  </div>
  <div v-if="videoRecording" class="video-export-hud" role="status" aria-live="polite">
    <div class="video-export-hud-head">
      <span class="video-export-hud-title">{{ videoPhaseLabel }}</span>
      <span class="video-export-hud-percent">{{ videoProgressPercent }}%</span>
    </div>
    <div class="video-export-hud-progress" aria-hidden="true">
      <span :style="{ width: `${videoProgressPercent}%` }" />
    </div>
    <div class="video-export-hud-meta">
      <span>
        {{ (videoProgress?.time ?? 0).toFixed(1) }}s /
        {{ (videoProgress?.duration ?? 0).toFixed(1) }}s
      </span>
      <span v-if="videoProgress?.width">
        {{ videoProgress.width }}×{{ videoProgress.height }}
      </span>
    </div>
    <button class="video-export-hud-cancel" type="button" @click="cancelVideoExport">
      取消导出
    </button>
  </div>
  <div
    v-if="characterMenuOpen"
    ref="characterMenuElement"
    class="viewport-toolbar-menu"
    role="menu"
    aria-label="选择角色体型"
    :style="characterMenuStyle"
  >
    <button
      v-for="option in BODY_TYPE_OPTIONS"
      :key="option.bodyType"
      role="menuitem"
      type="button"
      @click="addCharacterWithBodyType(option.bodyType)"
      @mouseenter="closeCharacterSubmenus"
    >
      {{ option.label }}
    </button>
    <div class="viewport-toolbar-submenu-wrap" @mouseenter="openCrowdPanel">
      <button
        ref="crowdTriggerElement"
        :aria-expanded="crowdPanelOpen"
        aria-haspopup="dialog"
        class="viewport-toolbar-menu-subtrigger"
        role="menuitem"
        type="button"
        @focus="openCrowdPanel"
        @click="openCrowdPanel"
        @mouseenter="openCrowdPanel"
      >
        <span>群众 (3x3)</span>
        <ChevronRight aria-hidden="true" :size="14" :stroke-width="1.8" />
      </button>
    </div>
    <div class="viewport-toolbar-submenu-wrap" @mouseenter="openGeometryPanel">
      <button
        ref="geometryTriggerElement"
        :aria-expanded="geometryMenuOpen"
        aria-haspopup="menu"
        class="viewport-toolbar-menu-subtrigger"
        role="menuitem"
        type="button"
        @click="openGeometryPanel"
        @mouseenter="openGeometryPanel"
      >
        <span>几何模型</span>
        <ChevronRight aria-hidden="true" :size="14" :stroke-width="1.8" />
      </button>
    </div>
  </div>
  <div
    v-if="crowdPanelOpen"
    ref="crowdPanelElement"
    class="viewport-toolbar-crowd-panel"
    role="dialog"
    aria-label="添加群众阵列"
    :style="crowdPanelStyle"
  >
    <div class="viewport-toolbar-crowd-panel-header">
      <h2 class="viewport-toolbar-crowd-panel-title">添加群众阵列</h2>
      <span class="viewport-toolbar-crowd-panel-count">共{{ crowdTotalCount }}人</span>
    </div>
    <div class="viewport-toolbar-crowd-grid">
      <label class="viewport-toolbar-crowd-field">
        <span>行数</span>
        <input
          v-model="crowdRows"
          class="ui-field"
          aria-label="群众行数"
          inputmode="numeric"
          type="number"
          :min="MIN_CROWD_GRID_SIZE"
          :max="MAX_CROWD_GRID_SIZE"
        />
      </label>
      <span class="viewport-toolbar-crowd-separator" aria-hidden="true">×</span>
      <label class="viewport-toolbar-crowd-field">
        <span>列数</span>
        <input
          v-model="crowdColumns"
          class="ui-field"
          aria-label="群众列数"
          inputmode="numeric"
          type="number"
          :min="MIN_CROWD_GRID_SIZE"
          :max="MAX_CROWD_GRID_SIZE"
        />
      </label>
      <label class="viewport-toolbar-crowd-field viewport-toolbar-crowd-field-spacing">
        <span>间距</span>
        <input
          v-model="crowdSpacing"
          class="ui-field"
          aria-label="群众间距"
          inputmode="decimal"
          type="number"
          :min="MIN_CROWD_SPACING"
          :max="MAX_CROWD_SPACING"
          step="0.1"
        />
      </label>
    </div>
    <div class="viewport-toolbar-crowd-actions">
      <button class="viewport-toolbar-crowd-cancel camera-capture-clear-all" type="button" @click="closeCrowdPanel">
        取消
      </button>
      <button
        aria-label="添加群众"
        class="viewport-toolbar-crowd-confirm camera-capture-send-all"
        type="button"
        @click="addCrowd"
      >
        添加
      </button>
    </div>
  </div>
  <div
    v-if="geometryMenuOpen"
    ref="geometryMenuElement"
    class="viewport-toolbar-submenu"
    role="menu"
    aria-label="选择几何模型"
    :style="geometryMenuStyle"
  >
    <button
      v-for="option in GEOMETRY_PRIMITIVE_OPTIONS"
      :key="option.type"
      role="menuitem"
      type="button"
      @click="addGeometryWithType(option.type)"
    >
      {{ option.label }}
    </button>
  </div>
  <div
    v-if="modelLibraryOpen"
    ref="modelLibraryPanelElement"
    class="model-library-panel"
    role="dialog"
    aria-label="模型库"
    :style="modelLibraryPanelStyle"
  >
    <div class="model-library-header">
      <h2 class="model-library-title">模型库</h2>
      <button
        aria-label="关闭模型库"
        class="top-bar-action-button model-library-close-button"
        type="button"
        @click="modelLibraryOpen = false"
      >
        <X aria-hidden="true" :size="16" :stroke-width="1.8" />
      </button>
    </div>
    <div class="model-library-tabs" role="tablist" aria-label="模型分类">
      <button
        v-for="category in MODEL_LIBRARY_CATEGORIES"
        :key="category.id"
        :aria-selected="category.id === activeModelLibraryCategoryId"
        :class="`model-library-tab${category.id === activeModelLibraryCategoryId ? ' is-active' : ''}`"
        role="tab"
        type="button"
        @click="activeModelLibraryCategoryId = category.id"
      >
        {{ category.label }}
      </button>
    </div>
    <div
      v-if="activeModelLibraryCategoryId === 'my-models' && activeModelLibraryItems.length === 0"
      class="model-library-empty-state object-search-empty-state"
      role="status"
      aria-label="暂无任何模型"
    >
      <span class="object-search-empty-icon" data-testid="my-models-empty-icon">
        <Boxes aria-hidden="true" :size="16" :stroke-width="1.8" />
      </span>
      <span>暂无任何模型</span>
      <button class="top-bar-action-button model-library-empty-action" type="button" @click="handleMyModelsImport">
        本地导入
      </button>
    </div>
    <div v-else class="model-library-grid" role="list" aria-label="模型列表">
      <template v-for="item in activeModelLibraryItems" :key="item.id">
        <div v-if="activeModelLibraryCategoryId === 'my-models'" class="model-library-card-wrap">
          <button
            :aria-label="`添加模型 ${item.name}`"
            class="model-library-card"
            type="button"
            @click="addMyModelToScene(item)"
          >
            <span class="model-library-thumb" aria-hidden="true">
              <img
                v-if="item.thumbUrl"
                alt=""
                aria-hidden="true"
                class="model-library-thumb-image"
                loading="lazy"
                :src="item.thumbUrl"
              />
              <Boxes v-else :size="24" :stroke-width="1.6" />
            </span>
            <span class="model-library-name">{{ item.name }}</span>
          </button>
          <button
            :aria-label="`删除模型 ${item.name}`"
            class="model-library-card-delete"
            type="button"
            @click="removeMyModel(item)"
          >
            <Trash2 aria-hidden="true" :size="14" :stroke-width="1.9" />
          </button>
        </div>
        <button
          v-else
          :aria-label="`添加模型 ${item.name}`"
          class="model-library-card"
          type="button"
          @click="addModelLibraryItem(item)"
        >
          <span class="model-library-thumb" aria-hidden="true">
            <img
              v-if="item.thumbUrl"
              alt=""
              aria-hidden="true"
              class="model-library-thumb-image"
              loading="lazy"
              :src="item.thumbUrl"
            />
            <Boxes v-else :size="24" :stroke-width="1.6" />
          </span>
          <span class="model-library-name">{{ item.name }}</span>
        </button>
      </template>
      <button
        v-if="activeModelLibraryCategoryId === 'my-models'"
        aria-label="本地导入"
        class="model-library-card model-library-import-card"
        type="button"
        @click="handleMyModelsImport"
      >
        <span class="model-library-thumb model-library-thumb-import" aria-hidden="true">
          <Plus :size="28" :stroke-width="1.8" />
        </span>
        <span class="model-library-name">本地导入</span>
      </button>
    </div>
  </div>
  <div
    v-if="aspectRatioPanelOpen"
    ref="aspectRatioPanelElement"
    class="viewport-aspect-panel"
    role="dialog"
    aria-label="比例"
    :style="aspectRatioPanelStyle"
  >
    <h2 class="viewport-aspect-panel-title">比例</h2>
    <div class="viewport-aspect-panel-grid" role="group" aria-label="画幅比例选项">
      <button
        v-for="option in VIEWPORT_ASPECT_RATIO_OPTIONS"
        :key="option.id"
        :aria-pressed="isAspectRatioActive(option.id)"
        :class="getAspectRatioButtonClass(option.id)"
        type="button"
        @click="selectAspectRatio(option.id)"
      >
        <span :class="getAspectRatioFrameClass(option.id)" aria-hidden="true" />
        <span class="viewport-aspect-option-label">{{ option.label }}</span>
      </button>
    </div>
  </div>
  <input
    ref="panoramaInputElement"
    aria-hidden="true"
    class="hidden-file-input"
    :tabindex="-1"
    accept=".jpg,.jpeg,.png,.webp"
    type="file"
    @change="handlePanoramaChange"
  />
  <input
    ref="sceneLocalModelInputElement"
    aria-hidden="true"
    class="hidden-file-input"
    data-testid="scene-local-model-input"
    :tabindex="-1"
    accept=".fbx,.obj,.glb,.gltf"
    type="file"
    @change="handleLocalModelChange($event, true)"
  />
  <input
    ref="libraryLocalModelInputElement"
    aria-hidden="true"
    class="hidden-file-input"
    data-testid="library-local-model-input"
    :tabindex="-1"
    accept=".fbx,.obj,.glb,.gltf"
    multiple
    type="file"
    @change="handleLocalModelChange($event, false)"
  />
</template>
