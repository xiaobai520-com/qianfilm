<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { Check, MapPin, MousePointer2, Pause, Play, RotateCcw, Trash2 } from 'lucide-vue-next'
import type { Asset, Project, SceneCellSelection, Shot, StagingEntry, StagingPathPoint } from '@/types'
import { previewStagingPrompt, type StagingDraft, type StagingPrompt } from '@/api/workspace'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { fitStaging, inferredScene, resolvedAssetIds, round3 } from '@/utils/shot-core'
import { t } from '@/i18n'
import { SCENE_VIEW_LAYOUTS, savedSceneCell, sceneCellBackground } from '@/utils/scene-grid'
import ShotPromptMedia from './ShotPromptMedia.vue'

const props = defineProps<{
  project: Project
  episodeId: string
  shot: Shot
  relatedShots?: Shot[]
  busy?: boolean
  saving?: boolean
  saveResult?: { error?: string }
  overheadJob?: { id: string; status: string; progress: number } | null
}>()

const emit = defineEmits<{
  apply: [draft: StagingDraft, assetId: string, background: string]
  /** 生成/重新生成当前场景的俯视空镜。 */
  overhead: [assetId: string]
}>()

const COLORS = ['#4f8cff', '#ff952c', '#28db79', '#ea79f9', '#ffe052', '#40e1ed', '#ff7095', '#bd9aff']
const ARROWS = ['↑', '↗', '→', '↘', '↓', '↙', '←', '↖']

function assetOf(id: string): Asset | undefined {
  return props.project.assets.find((item) => item.id === id && !item.archived)
}

const entries = computed<StagingEntry[]>(() => props.shot.staging
  ? fitStaging(props.shot.staging, props.shot.duration).entries
  : [])

const referenceAssets = computed(() => [...new Set(resolvedAssetIds(props.project, props.shot))]
  .map((id) => assetOf(id))
  .filter((asset): asset is Asset => Boolean(asset && asset.kind !== 'voice')))

const sourceEntries = computed<StagingEntry[]>(() => {
  if (entries.value.length) return entries.value
  return referenceAssets.value
    .filter((asset) => asset.kind === 'character' || asset.kind === 'prop')
    .map((asset) => ({
      assetId: asset.id,
      start: 0,
      end: Number(props.shot.duration) || 0,
      position: '',
      action: '',
    }))
})

/** 拖动后的坐标，按 sourceEntries 下标存；props.shot 换数据时清空。 */
const overrides = ref<Record<number, { x: number; y: number }>>({})
const routeOverrides = ref<Record<number, StagingPathPoint[]>>({})
const placementNotes = ref<Record<number, string>>({})
const selectedActorIndex = ref(-1)
const interaction = ref<'move' | 'place' | 'route'>('move')
const routeMode = computed(() => interaction.value === 'route')
const placeMode = computed(() => interaction.value === 'place')
type ViewCount = SceneCellSelection['count']
const cameraView = ref(false)
const cameraOverrides = ref<Record<number, { x: number; y: number }>>({})
const cameraRouteOverrides = ref<Record<number, StagingPathPoint[]>>({})

const routeDraft = ref<{ pointerId: number; index: number; rect: DOMRect; camera: boolean; points: Array<{ x: number; y: number }> } | null>(null)
const routePreviewTime = ref(0)
const routePreviewPlaying = ref(false)
let routePreviewFrame = 0
let routePreviewTimestamp = 0

function clamp(value: number, min: number, max: number) {
  return Math.min(max, Math.max(min, value))
}

function inferPosition(text: string) {
  const source = text || ''
  let x = 50
  let y = 56
  const placed = /中央|中间|中心|正中|前景|后景|背景|近处|远处|[左右](?:侧|边|前|后|上|下)|偏[左右]|中[左右]/.test(source)
  if (/偏左|中左/.test(source)) x = 40
  else if (/偏右|中右/.test(source)) x = 60
  else if (/左侧|左边|左前|左后|左上|左下/.test(source)) x = 24
  else if (/右侧|右边|右前|右后|右上|右下/.test(source)) x = 76
  if (/前景|近处|[左右][前下]/.test(source)) y = 76
  else if (/后景|背景|远处|[左右][后上]/.test(source)) y = 27
  return { x, y, placed }
}

function resolvePosition(entry: StagingEntry, index: number) {
  const manual = overrides.value[index]
  if (manual) return { ...manual, placed: true, manual: true }
  const inferred = inferPosition(entry.position)
  const firstPathPoint = entry.path?.[0]
  if (firstPathPoint && Number.isFinite(firstPathPoint.x) && Number.isFinite(firstPathPoint.y)) {
    return { x: clamp(firstPathPoint.x, 0, 100), y: clamp(firstPathPoint.y, 0, 100), placed: true, manual: true }
  }
  const hasStored =
    typeof entry.x === 'number' &&
    Number.isFinite(entry.x) &&
    typeof entry.y === 'number' &&
    Number.isFinite(entry.y)
  if (hasStored) {
    return { x: clamp(Number(entry.x), 0, 100), y: clamp(Number(entry.y), 0, 100), placed: true, manual: true }
  }
  return { ...inferred, manual: false }
}

interface SketchItem {
  entry: StagingEntry
  entryIndex: number
  name: string
  x: number
  y: number
  placed: boolean
  manual: boolean
}

interface PlacedCharacter extends SketchItem {
  short: string
  letter: string
  shortAction: string
  color: string
  facing: number
}

function letterFor(index: number) {
  const base = String.fromCharCode(65 + (index % 26))
  return index < 26 ? base : `${base}${Math.floor(index / 26)}`
}

function shortAction(entry: StagingEntry) {
  const text = `${entry.action} ${entry.position}`
  if (/坐|沙发|椅|座位/.test(text)) return '坐'
  if (/躺|卧/.test(text)) return '躺'
  if (/跪/.test(text)) return '跪'
  if (/走|跑|冲|后退|离开/.test(text)) return '走'
  return /站|起身/.test(text) ? '站' : ''
}

function facingArrow(facing: number) {
  const angle = ((facing % 360) + 360) % 360
  return ARROWS[Math.round(angle / 45) % 8]!
}

function angleTo(from: { x: number; y: number }, to: { x: number; y: number }) {
  return (Math.atan2(to.x - from.x, -(to.y - from.y)) * 180) / Math.PI
}

const characters = computed<PlacedCharacter[]>(() => {
  const out: PlacedCharacter[] = []
  let manualPoints = 0
  sourceEntries.value.forEach((entry, index) => {
    const asset = assetOf(entry.assetId)
    if (!asset || asset.kind !== 'character') return
    const position = resolvePosition(entry, index)
    out.push({
      entry,
      entryIndex: index,
      name: asset.name,
      short: [...String(asset.name || '')].slice(0, 2).join(''),
      letter: letterFor(out.length),
      shortAction: shortAction(entry),
      color: position.manual ? COLORS[manualPoints++ % COLORS.length]! : '#9aa3b2',
      ...position,
      facing: 0,
    })
  })
  return out
})

const propsList = computed<SketchItem[]>(() => {
  const out: SketchItem[] = []
  sourceEntries.value.forEach((entry, index) => {
    const asset = assetOf(entry.assetId)
    if (asset?.kind !== 'prop') return
    const position = resolvePosition(entry, index)
    out.push({
      entry,
      entryIndex: index,
      name: String(asset.name || ''),
      ...position,
    })
  })
  return out
})

const sketchItems = computed(() => [...characters.value, ...propsList.value])
const unplacedItems = computed(() => sketchItems.value.filter((item) => !item.placed || (
  dragging.value?.index === item.entryIndex && !dragging.value.origin
)))
const placedProps = computed(() => propsList.value.filter((item) => item.placed))
const activeCharacter = computed(() =>
  characters.value.find((actor) => actor.entryIndex === selectedActorIndex.value) || characters.value[0],
)

watch(characters, (items) => {
  if (!items.some((actor) => actor.entryIndex === selectedActorIndex.value)) {
    selectedActorIndex.value = items[0]?.entryIndex ?? -1
  }
}, { immediate: true })

const sceneEntry = computed(() =>
  entries.value.find((entry) => assetOf(entry.assetId)?.kind === 'scene'),
)
/** 本镜对应的场景资产：staging 里显式带的优先，否则用描述推断。 */
const sceneAsset = computed<Asset | undefined>(() => {
  const savedScene = props.shot.sceneCell && assetOf(props.shot.sceneCell.assetId)
  if (savedScene) return savedScene
  const fromEntry = sceneEntry.value ? assetOf(sceneEntry.value.assetId) : undefined
  const currentScene = fromEntry || referenceAssets.value.find((asset) => asset.kind === 'scene') || inferredScene(props.project, props.shot)?.asset
  if (currentScene) return currentScene
  const savedFusionScene = props.shot.stagingFusion && assetOf(props.shot.stagingFusion.assetId)
  if (savedFusionScene?.kind === 'scene') return savedFusionScene

  for (const relatedShot of props.relatedShots || []) {
    if (relatedShot.id === props.shot.id) continue
    const stagedScene = relatedShot.staging?.entries?.find((entry) => assetOf(entry.assetId)?.kind === 'scene')
    const referencedScene = resolvedAssetIds(props.project, relatedShot)
      .map((id) => assetOf(id))
      .find((asset): asset is Asset => Boolean(asset && asset.kind === 'scene'))
    const scene = (stagedScene ? assetOf(stagedScene.assetId) : undefined) ||
      referencedScene ||
      inferredScene(props.project, relatedShot)?.asset
    if (scene) return scene
  }
  return undefined
})
/** 当前场景的俯视空镜；有它才允许摆人物和融合。 */
const sceneOverhead = computed(() => sceneAsset.value?.sceneOverhead?.url || '')
const sceneImage = computed(() => (sceneOverhead.value ? mediaUrl(sceneOverhead.value) : ''))
const overheadRunning = computed(() =>
  Boolean(props.overheadJob && ['queued', 'running'].includes(props.overheadJob.status)),
)
const overheadProgress = computed(() =>
  Math.min(100, Math.max(0, Math.round(Number(props.overheadJob?.progress) || 0))),
)
const overheadStale = computed(() => {
  const overhead = sceneAsset.value?.sceneOverhead
  return Boolean(overhead?.url && mediaKey(overhead.source) !== mediaKey(sceneAsset.value?.image))
})

function mediaKey(value?: string) {
  return mediaUrl(mediaFallback(value))
}
const fusion = computed(() => props.shot.stagingFusion)
const fusionURL = computed(() => (fusion.value?.url ? mediaUrl(fusion.value.url) : ''))
type CameraCell = SceneCellSelection & { url?: string }
const savedCameraCell = computed(() => fusion.value?.cameraCell ?? null)
const legacyCameraCell = savedSceneCell(props.shot.sceneCell, props.shot.sceneCell && assetOf(props.shot.sceneCell.assetId))
const viewCount = ref<ViewCount>(savedCameraCell.value?.count || legacyCameraCell?.count || props.project.sceneGridCount || 9)
const cameraCell = ref<CameraCell | null>(savedCameraCell.value)
function cameraCellKey(cell?: CameraCell | null) {
  return cell ? `${cell.assetId}:${cell.count}:${cell.index}:${mediaKey(cell.gridUrl)}` : ''
}
const cameraCellChanged = computed(() => cameraCellKey(cameraCell.value) !== cameraCellKey(savedCameraCell.value))
const viewGrid = computed(() => {
  const view = sceneAsset.value?.sceneViews?.[String(viewCount.value)]
  const url = typeof view === 'string' ? view : view?.url
  return url || sceneAsset.value?.image || ''
})
const viewCounts = computed<ViewCount[]>(() => {
  const views = sceneAsset.value?.sceneViews || {}
  const saved = Object.keys(views).map(Number).filter((count): count is ViewCount => [3, 6, 9, 12].includes(count))
  return saved.length ? saved : [viewCount.value]
})
function frontCellIndex(count: ViewCount) {
  return count === 6 ? 1 : count === 9 ? 7 : 1
}
function selectCameraCell(index: number) {
  if (props.busy || gestureActive.value || !sceneAsset.value || !viewGrid.value) return
  const picked = { assetId: sceneAsset.value.id, gridUrl: viewGrid.value, count: viewCount.value, index }
  cameraCell.value = cameraCellKey(picked) === cameraCellKey(savedCameraCell.value) ? savedCameraCell.value : picked
  stopRoutePreview()
  routePreviewTime.value = routePreviewStart.value
}
function toggleCameraView() {
  if (!cameraView.value && !cameraCell.value) {
    if (legacyCameraCell) cameraCell.value = legacyCameraCell
    else selectCameraCell(frontCellIndex(viewCount.value))
  }
  cameraView.value = !cameraView.value
  interaction.value = 'move'
  stopRoutePreview()
}
const cameraImageSize = shallowRef<{ url: string; width: number; height: number }>()
const cameraImageURL = computed(() => mediaUrl(cameraCell.value?.url || cameraCell.value?.gridUrl))
watch(cameraImageURL, (url, _, onCleanup) => {
  if (!url) return
  const image = new Image()
  image.onload = () => { cameraImageSize.value = { url, width: image.naturalWidth, height: image.naturalHeight } }
  image.src = url
  onCleanup(() => { image.onload = null })
}, { immediate: true })
const cameraBackground = computed(() => {
  const cell = cameraCell.value
  if (!cell) return undefined
  const url = cameraImageURL.value
  const size = cameraImageSize.value?.url === url ? cameraImageSize.value : undefined
  if (cell.url) {
    return { '--scene-image': `url("${url.replaceAll('"', '%22')}")`, '--scene-aspect': size ? String(size.width / size.height) : '16 / 9' }
  }
  if (!url) return undefined
  const crop = sceneCellBackground(url, cell.count, cell.index, size)
  return {
    '--scene-image': crop.backgroundImage,
    '--scene-aspect': crop.aspectRatio,
    '--scene-size': crop.backgroundSize,
    '--scene-position': crop.backgroundPosition,
  }
})
const cameraCharacters = computed(() => characters.value.map((actor, index) => {
  const manual = cameraOverrides.value[actor.entryIndex]
  const { cameraX, cameraY } = actor.entry
  const path = routeFor(actor, true)
  const start = path[0]
  const position = manual ?? start ?? { x: cameraX ?? actor.x, y: cameraY ?? actor.y }
  const preview = activeCharacter.value?.entryIndex === actor.entryIndex && path.length > 1
    ? routePositionAt(path, routePreviewTime.value)
    : position
  const placed = Boolean(manual || start || (cameraX != null && cameraY != null))
  return { ...actor, x: preview.x, y: preview.y, color: COLORS[index % COLORS.length]!, placed }
}))
const activePlacement = computed(() => cameraView.value
  ? cameraCharacters.value.find((actor) => actor.entryIndex === activeCharacter.value?.entryIndex)
  : activeCharacter.value)
const sceneLabel = computed(() => sceneAsset.value?.name || t('场景'))
const sceneText = computed(() => [
  sceneEntry.value?.position,
  sceneAsset.value?.visualDescription || sceneAsset.value?.description || props.shot.description,
].filter(Boolean).join(' · '))
const timeOfDay = computed(() => String(props.shot.staging?.timeOfDay || '').trim())
const lighting = computed(() => String(props.shot.staging?.lighting || '').trim())
const cameraLabel = computed(() => props.shot.camera?.trim() || t('未标注'))

function routeFor(item: SketchItem, camera = cameraView.value): StagingPathPoint[] {
  return camera
    ? cameraRouteOverrides.value[item.entryIndex] ?? item.entry.cameraPath ?? []
    : routeOverrides.value[item.entryIndex] ?? item.entry.path ?? []
}

function setRoute(index: number, path: StagingPathPoint[], camera = cameraView.value) {
  const target = camera ? cameraRouteOverrides : routeOverrides
  target.value = { ...target.value, [index]: path }
}

const activeRoute = computed(() => activeCharacter.value ? routeFor(activeCharacter.value) : [])
const routes = computed(() => (cameraView.value ? cameraCharacters.value : characters.value)
  .map((actor) => ({ ...actor, path: routeFor(actor) }))
  .filter((actor) => actor.path.length > 1))
const routeDraftPoints = computed(() => routeDraft.value?.points.map((point) => `${point.x},${point.y}`).join(' ') || '')
const activeRouteRange = computed(() => {
  const actor = activeCharacter.value
  if (!actor) return { start: 0, end: Number(props.shot.duration) || 0 }
  return {
    start: Number(actor.entry.start) || 0,
    end: Number(actor.entry.end) || Number(props.shot.duration) || 0,
  }
})
const routePreviewStart = computed(() => activeRoute.value[0]?.time ?? activeRouteRange.value.start)
const routePreviewEnd = computed(() => activeRoute.value.at(-1)?.time ?? activeRouteRange.value.end)
const routePreviewKey = computed(() =>
  `${cameraView.value}|${selectedActorIndex.value}|${JSON.stringify(activeRoute.value)}|${routePreviewStart.value}|${routePreviewEnd.value}`,
)

function routePositionAt(path: StagingPathPoint[], time: number) {
  if (!path.length) return { x: 50, y: 56 }
  if (time <= path[0]!.time) return { x: path[0]!.x, y: path[0]!.y }
  for (let index = 1; index < path.length; index++) {
    const from = path[index - 1]!
    const to = path[index]!
    if (time > to.time) continue
    const progress = (time - from.time) / (to.time - from.time)
    return {
      x: from.x + (to.x - from.x) * progress,
      y: from.y + (to.y - from.y) * progress,
    }
  }
  const last = path[path.length - 1]!
  return { x: last.x, y: last.y }
}

function stopRoutePreview() {
  if (routePreviewFrame) cancelAnimationFrame(routePreviewFrame)
  routePreviewFrame = 0
  routePreviewTimestamp = 0
  routePreviewPlaying.value = false
}

function advanceRoutePreview(timestamp: number) {
  if (!routePreviewPlaying.value) return
  if (!routePreviewTimestamp) routePreviewTimestamp = timestamp
  const elapsed = (timestamp - routePreviewTimestamp) / 1000
  routePreviewTimestamp = timestamp
  const next = routePreviewTime.value + elapsed
  if (next >= routePreviewEnd.value) {
    routePreviewTime.value = routePreviewEnd.value
    stopRoutePreview()
    return
  }
  routePreviewTime.value = next
  routePreviewFrame = requestAnimationFrame(advanceRoutePreview)
}

function toggleRoutePreview() {
  if (routePreviewPlaying.value) {
    stopRoutePreview()
    return
  }
  if (activeRoute.value.length < 2) return
  if (routePreviewTime.value >= routePreviewEnd.value) routePreviewTime.value = routePreviewStart.value
  routePreviewTimestamp = 0
  routePreviewPlaying.value = true
  routePreviewFrame = requestAnimationFrame(advanceRoutePreview)
}

function setRoutePreviewTime(value: string | number) {
  stopRoutePreview()
  const time = Number(value)
  if (Number.isFinite(time)) {
    routePreviewTime.value = clamp(time, routePreviewStart.value, routePreviewEnd.value)
  }
}

watch(routePreviewKey, () => {
  stopRoutePreview()
  routePreviewTime.value = routePreviewStart.value
}, { immediate: true })

function routeTimeLabel(seconds: number) {
  return `${round3(seconds)}s`
}

function routeArrowPoints(path: StagingPathPoint[]) {
  if (path.length < 2) return ''
  const last = path[path.length - 1]!
  const previous = path[path.length - 2]!
  const angle = Math.atan2(last.y - previous.y, last.x - previous.x)
  const size = 2.4
  const left = {
    x: last.x - size * Math.cos(angle - 0.55),
    y: last.y - size * Math.sin(angle - 0.55),
  }
  const right = {
    x: last.x - size * Math.cos(angle + 0.55),
    y: last.y - size * Math.sin(angle + 0.55),
  }
  return `${last.x},${last.y} ${left.x},${left.y} ${right.x},${right.y}`
}

function routePointPosition(point: StagingPathPoint) {
  return `${Math.round(point.x)}%, ${Math.round(point.y)}%`
}

function updateRouteTime(index: number, value: string | number) {
  const actor = activeCharacter.value
  if (!actor) return
  const current = routeFor(actor)
  const point = current[index]
  if (!point) return
  const raw = Number(value)
  if (!Number.isFinite(raw)) return
  const lower = index > 0 ? current[index - 1]!.time + 0.001 : activeRouteRange.value.start
  const upper = index + 1 < current.length ? current[index + 1]!.time - 0.001 : activeRouteRange.value.end
  if (lower > upper) return
  const next = current.map((item) => ({ ...item }))
  next[index] = { ...point, time: clamp(round3(raw), lower, upper) }
  setRoute(actor.entryIndex, next)
}

const planStyle = computed(() => {
  const url = sceneImage.value
  if (!url) return undefined
  return { '--scene-image': `url("${url.replaceAll('"', '%22')}")`, '--scene-aspect': '16 / 9' }
})

const placedCharacters = computed<PlacedCharacter[]>(() => {
  const positioned = characters.value.filter((item) => item.placed)
  // 手动摆过的位置不再做「避免重叠」的自动挪动，否则用户一拖就弹回去。
  const used: Array<{ x: number; y: number }> = positioned
    .filter((item) => item.manual)
    .map((item) => ({ x: item.x, y: item.y }))

  const placed = positioned.map((item) => {
    if (item.manual) return item
    let x = item.x
    let y = item.y
    let guard = 0
    while (
      guard < 12 &&
      used.some((other) => Math.abs(other.x - x) < 11 && Math.abs(other.y - y) < 10)
    ) {
      x = Math.min(90, x + 10)
      if (x > 88) {
        x = 12
        y = Math.min(84, y + 9)
      }
      guard += 1
    }
    used.push({ x, y })
    return { ...item, x, y }
  })

  // 朝向：先看「背对/面对镜头」，再看动作里是否点名了另一个角色或道具。
  const propTargets = placedProps.value
  return placed.map((base, index) => {
    const previewPosition = activeRoute.value.length > 1 && base.entryIndex === activeCharacter.value?.entryIndex
      ? routePositionAt(activeRoute.value, routePreviewTime.value)
      : null
    const item = previewPosition ? { ...base, ...previewPosition } : base
    const text = `${item.entry.position} ${item.entry.action}`
    if (/背对镜头|背对画面/.test(text)) return { ...item, facing: 0 }
    if (/面对镜头|看向镜头|直视镜头/.test(text)) return { ...item, facing: 180 }

    const namedCharacter = placed.find(
      (other, otherIndex) =>
        otherIndex !== index &&
        (text.includes(other.name) || (other.short.length >= 2 && text.includes(other.short))),
    )
    if (namedCharacter) return { ...item, facing: angleTo(item, namedCharacter) }

    const namedProp = propTargets.find((prop) => text.includes(prop.name))
    if (namedProp) return { ...item, facing: angleTo(item, namedProp) }

    if (placed.length > 1) {
      const other = placed[index === 0 ? 1 : 0]!
      return { ...item, facing: angleTo(item, other) }
    }
    return { ...item, facing: 180 }
  })
})

const hasSketch = computed(() => sketchItems.value.length > 0 || Boolean(sceneText.value || sceneImage.value))
const hasChanges = computed(() => [overrides.value, routeOverrides.value, placementNotes.value, cameraOverrides.value, cameraRouteOverrides.value].some(changes => Object.keys(changes).length > 0))
const canApply = computed(() => hasChanges.value || cameraCellChanged.value)
defineExpose({ canApply })

/** 拖拽状态：坐标换算成平面图百分比。 */
const stageEl = ref<HTMLElement | null>(null)
const dragging = ref<{
  pointerId: number
  index: number
  camera: boolean
  startX: number
  startY: number
  origin: { x: number; y: number } | undefined
  rect: DOMRect
} | null>(null)
const gestureActive = computed(() => Boolean(dragging.value || routeDraft.value))
const canEditStage = computed(() => !cameraView.value || Boolean(cameraBackground.value))

function stageBounds(stage: HTMLElement) {
  const rect = stage.getBoundingClientRect()
  const scaleX = rect.width / stage.offsetWidth || 1
  const scaleY = rect.height / stage.offsetHeight || 1
  return new DOMRect(rect.left + stage.clientLeft * scaleX, rect.top + stage.clientTop * scaleY,
    stage.clientWidth * scaleX, stage.clientHeight * scaleY)
}

function startDrag(item: SketchItem, event: PointerEvent) {
  if (props.busy || !canEditStage.value || interaction.value !== 'move' || gestureActive.value || event.button !== 0) return
  const stage = stageEl.value
  if (!stage) return
  const rect = stageBounds(stage)
  if (!rect.width || !rect.height) return
  event.preventDefault()
  event.stopPropagation()
  if ('letter' in item) selectedActorIndex.value = item.entryIndex
  stopRoutePreview()
  routePreviewTime.value = routePreviewStart.value
  const start = routeFor(item)[0]
  const origin = start ?? item
  dragging.value = {
    pointerId: event.pointerId,
    index: item.entryIndex,
    camera: cameraView.value,
    startX: event.clientX,
    startY: event.clientY,
    origin: item.placed || cameraView.value ? { x: origin.x, y: origin.y } : undefined,
    rect,
  }
  try {
    stage.setPointerCapture(event.pointerId)
  } catch {
    /* 某些浏览器在 pointerdown 外调用会抛错，窗口监听仍能兜住 */
  }
  window.addEventListener('pointermove', onPointerMove, { passive: false })
  window.addEventListener('pointerup', finishDrag)
  window.addEventListener('pointercancel', finishDrag)
}

function onPointerMove(event: PointerEvent) {
  const current = dragging.value
  if (!current || current.pointerId !== event.pointerId) return
  event.preventDefault()
  const { rect, origin } = current
  let x = ((event.clientX - rect.left) / rect.width) * 100
  let y = ((event.clientY - rect.top) / rect.height) * 100
  if (origin) {
    x = origin.x + ((event.clientX - current.startX) / rect.width) * 100
    y = origin.y + ((event.clientY - current.startY) / rect.height) * 100
  } else if (x < 0 || x > 100 || y < 0 || y > 100) {
    return
  }
  x = round3(clamp(x, 0, 100))
  y = round3(clamp(y, 0, 100))
  const previous = (current.camera ? cameraOverrides : overrides).value[current.index] ?? origin
  if (x === previous?.x && y === previous.y) return
  setItemPosition(current.index, x, y, current.camera)
}

function setItemPosition(index: number, x: number, y: number, camera = cameraView.value) {
  const target = camera ? cameraOverrides : overrides
  target.value = { ...target.value, [index]: { x, y } }
  const entry = sourceEntries.value[index]
  const path = camera ? cameraRouteOverrides.value[index] ?? entry?.cameraPath : routeOverrides.value[index] ?? entry?.path
  if (path?.length) setRoute(index, [{ ...path[0]!, x, y }, ...path.slice(1)], camera)
}

function finishDrag(event: PointerEvent) {
  if (dragging.value?.pointerId === event.pointerId) endDrag()
}

function endDrag() {
  dragging.value = null
  window.removeEventListener('pointermove', onPointerMove)
  window.removeEventListener('pointerup', finishDrag)
  window.removeEventListener('pointercancel', finishDrag)
}

function pointOnStage(event: PointerEvent, rect: DOMRect) {
  return {
    x: round3(clamp(((event.clientX - rect.left) / rect.width) * 100, 0, 100)),
    y: round3(clamp(((event.clientY - rect.top) / rect.height) * 100, 0, 100)),
  }
}

function onStagePointerDown(event: PointerEvent) {
  if (props.busy || !canEditStage.value || gestureActive.value || event.button !== 0) return
  if (routeMode.value) {
    startRouteDraw(event)
    return
  }
  const actor = activeCharacter.value
  const stage = stageEl.value
  if (!placeMode.value || !actor || !stage) return
  const rect = stageBounds(stage)
  if (!rect.width || !rect.height) return
  event.preventDefault()
  stopRoutePreview()
  const { x, y } = pointOnStage(event, rect)
  setItemPosition(actor.entryIndex, x, y)
  interaction.value = 'move'
}

function startRouteDraw(event: PointerEvent) {
  const actor = activeCharacter.value
  const stage = stageEl.value
  if (!actor || !stage) return
  const rect = stageBounds(stage)
  if (!rect.width || !rect.height) return
  stopRoutePreview()
  event.preventDefault()
  event.stopPropagation()
  routeDraft.value = { pointerId: event.pointerId, index: actor.entryIndex, rect, camera: cameraView.value, points: [pointOnStage(event, rect)] }
  try { stage.setPointerCapture(event.pointerId) } catch { /* Window listeners cover browsers without pointer capture. */ }
  window.addEventListener('pointermove', onRoutePointerMove, { passive: false })
  window.addEventListener('pointerup', finishRouteDraw)
  window.addEventListener('pointercancel', finishRouteDraw)
}

function onRoutePointerMove(event: PointerEvent) {
  const current = routeDraft.value
  if (!current || current.pointerId !== event.pointerId) return
  event.preventDefault()
  const point = pointOnStage(event, current.rect)
  const previous = current.points[current.points.length - 1]!
  if (Math.hypot(point.x - previous.x, point.y - previous.y) < 1.5) return
  routeDraft.value = { ...current, points: [...current.points, point] }
}

function endRouteDraw() {
  routeDraft.value = null
  window.removeEventListener('pointermove', onRoutePointerMove)
  window.removeEventListener('pointerup', finishRouteDraw)
  window.removeEventListener('pointercancel', finishRouteDraw)
}

function finishRouteDraw(event: PointerEvent) {
  const current = routeDraft.value
  if (!current || current.pointerId !== event.pointerId) return
  if (event.type === 'pointercancel') {
    endRouteDraw()
    return
  }
  const endPoint = pointOnStage(event, current.rect)
  const raw = [...current.points]
  const last = raw[raw.length - 1]!
  if (Math.hypot(endPoint.x - last.x, endPoint.y - last.y) > 0.4) raw.push(endPoint)

  const range = activeRouteRange.value
  const shotDuration = Number(props.shot.duration) || 0
  const startTime = Math.ceil(clamp(range.start, 0, shotDuration) * 1000 - 0.001) / 1000
  const endTime = Math.floor(clamp(range.end, 0, shotDuration) * 1000 + 0.001) / 1000
  const intervals = Math.round((endTime - startTime) * 1000)
  const movedEnough = raw.some((point) => Math.hypot(point.x - raw[0]!.x, point.y - raw[0]!.y) >= 1)
  if (intervals < 1 || raw.length < 2 || !movedEnough) {
    interaction.value = 'move'
    endRouteDraw()
    return
  }

  const pointCount = Math.min(40, Math.max(2, Math.floor(intervals / 100) + 1), raw.length)
  const path = Array.from({ length: pointCount }, (_, index) => {
    const progress = index / (pointCount - 1)
    const point = raw[Math.round(progress * (raw.length - 1))]!
    return { ...point, time: round3(startTime + (endTime - startTime) * progress) }
  })
  setRoute(current.index, path, current.camera)
  setItemPosition(current.index, path[0]!.x, path[0]!.y, current.camera)
  interaction.value = 'move'
  endRouteDraw()
}

function clearRoute() {
  const actor = activeCharacter.value
  if (!actor || props.busy) return
  stopRoutePreview()
  setRoute(actor.entryIndex, [])
  interaction.value = 'move'
}

function isDragging(index: number) {
  return dragging.value?.index === index
}

function positionLabel(x: number, y: number, previous: string) {
  const horizontal =
    x < 32 ? '左侧' : x > 68 ? '右侧' : x < 45 ? '中央偏左' : x > 55 ? '中央偏右' : '中央'
  const depth = y < 38 ? '后景' : y > 66 ? '前景' : '中景'
  const posture = previous.match(/站立|站姿|坐姿|就座|蹲姿|跪姿|躺卧/)?.[0]
  const facing = previous.match(/背对(?:镜头|画面)|面对镜头|看向镜头|直视镜头|(?:面朝|朝向)[^，,；;。\n]+/)?.[0]
  const detail = [posture, facing].filter(Boolean).map((part) => `，${part}`).join('')
  return `画面${horizontal}${depth}（从左 ${x}%，从上 ${y}%）${detail}`
}

function updatePlacementNote(note: string) {
  const actor = activePlacement.value
  if (!actor?.placed) return
  placementNotes.value = { ...placementNotes.value, [actor.entryIndex]: note }
  if (!cameraView.value && note.trim() && !actor.manual) {
    const marker = placedCharacters.value.find(item => item.entryIndex === actor.entryIndex)
    if (marker) setItemPosition(actor.entryIndex, marker.x, marker.y)
  }
}

function resetPositions() {
  stopRoutePreview()
  endDrag()
  endRouteDraw()
  overrides.value = {}
  routeOverrides.value = {}
  placementNotes.value = {}
  cameraOverrides.value = {}
  cameraRouteOverrides.value = {}
  cameraCell.value = savedCameraCell.value
  if (cameraCell.value) viewCount.value = cameraCell.value.count
  interaction.value = 'move'
}

const draftEntries = computed(() => sourceEntries.value.map((entry, index) => {
  const moved = overrides.value[index]
  const path = routeOverrides.value[index]
  const note = placementNotes.value[index]
  const camera = cameraOverrides.value[index]
  const cameraPath = cameraRouteOverrides.value[index]
  if (!moved && path === undefined && note === undefined && !camera && cameraPath === undefined) return entry
  return {
    ...entry,
    ...(moved ? { ...moved, position: positionLabel(moved.x, moved.y, entry.position) } : {}),
    ...(path !== undefined ? { path } : {}),
    ...(note !== undefined ? { placementNote: note.trim().replace(/\s+/g, ' ') } : {}),
    ...(camera ? { cameraX: camera.x, cameraY: camera.y } : {}),
    ...(cameraPath !== undefined ? { cameraPath } : {}),
  }
}))

const draft = computed<StagingDraft>(() => ({
  ...(canApply.value ? { entries: draftEntries.value } : {}),
  ...(cameraCell.value ? { cameraCell: cameraCell.value } : {}),
}))

function itemPosition(item: SketchItem) {
  const entry = draftEntries.value[item.entryIndex]
  return [entry?.position || t('位置未标注'), entry?.placementNote].filter(Boolean).join(' · ')
}

function tokenStyle(item: SketchItem) {
  return { left: `${item.x}%`, top: `${item.y}%`, '--label-anchor': `-${item.x}%` }
}

function requestOverhead() {
  if (props.busy || !sceneAsset.value) return
  emit('overhead', sceneAsset.value.id)
}

function fuseActors() {
  if (!canFuse.value || props.busy || gestureActive.value) return
  if (cameraView.value) {
    submitPositions({ ...draft.value, entries: draftEntries.value })
    return
  }
  const markers = new Map(placedCharacters.value.filter((actor) => !actor.manual).map((actor) => [actor.entryIndex, { x: actor.x, y: actor.y }]))
  submitPositions({ ...draft.value, entries: draftEntries.value.map((entry, index) => ({ ...entry, ...markers.get(index) })) })
}

const canFuse = computed(() => cameraView.value
  ? Boolean(cameraCell.value && cameraCharacters.value.some((actor) => actor.placed))
  : Boolean(sceneOverhead.value && !overheadStale.value && placedCharacters.value.length))

function applyPositions() {
  if (!canApply.value || props.busy || gestureActive.value) return
  submitPositions(draft.value)
}

function submitPositions(payload: StagingDraft) {
  emit('apply', payload, sceneAsset.value?.id ?? '', overheadStale.value ? '' : sceneOverhead.value)
}

/**
 * 镜头切换 / 外部保存后，本地拖动结果失效，回到 props 里的新坐标。
 * 只比较内容签名，避免父级每次重渲染都清空用户正在拖的坐标。
 */
const entrySignature = computed(() =>
  `${props.shot.id}|${sourceEntries.value
    .map((entry) => JSON.stringify([entry.assetId, entry.start, entry.end, entry.position, entry.x, entry.y, entry.placementNote, entry.path, entry.cameraX, entry.cameraY, entry.cameraPath]))
    .join('|')}`,
)

watch([entrySignature, () => cameraCellKey(savedCameraCell.value), fusionURL, () => fusion.value?.cameraUrl], resetPositions)

const promptResult = shallowRef<{ revision: number; draft: StagingDraft; preview: StagingPrompt }>()
const stagingPrompt = computed(() => {
  const result = promptResult.value
  if (result?.draft === draft.value && result.revision === props.project.revision) return result.preview
})
const fusionStale = computed(() =>
  Boolean((fusion.value?.url || fusion.value?.cameraUrl) && (canApply.value || stagingPrompt.value?.fusionActive === false)),
)
const imageRefs = computed(() =>
  (stagingPrompt.value?.reference || []).filter((ref) =>
    ref.mediaType !== 'video' && ref.mediaType !== 'audio' && !!ref.url,
  ),
)
function referenceTitle(ref: { index: number; name?: string; kind?: string }) {
  const suffix = ref.kind === 'staging-fusion' ? ` · ${t('俯视融合')}` : ''
  return `${t('参考图{0}', ref.index)}${ref.name ? ` · ${ref.name}` : ''}${suffix}`
}
const promptError = ref('')
const routeWarning = ref('')
const promptLoading = ref(true)
const previewDraft = computed(() => dragging.value || routeDraft.value ? null : draft.value)
watch([() => props.project.revision, previewDraft], ([revision, payload], _, onCleanup) => {
  if (!payload) {
    routeWarning.value = ''
    return
  }
  promptLoading.value = true
  promptError.value = ''
  routeWarning.value = ''
  const controller = new AbortController()
  const timer = window.setTimeout(async () => {
    try {
      const preview = await previewStagingPrompt(props.project.id, props.episodeId, props.shot.id, payload, controller.signal)
      if (!controller.signal.aborted) {
        promptResult.value = { revision, draft: payload, preview }
        const requestedRoute = payload.entries?.some((entry) => (entry.path?.length ?? 0) > 1 || (entry.cameraPath?.length ?? 0) > 1)
        const routeInstruction = '走位路线（按时间顺序连续移动，不要瞬间换位）'
        if (requestedRoute && !preview.prompt.includes(routeInstruction)) {
          routeWarning.value = t('后端返回的提示词没有走位指令，请更新并重启后端后再应用。')
        }
      }
    } catch (err) {
      if (!controller.signal.aborted) promptError.value = err instanceof Error ? err.message : t('提示词读取失败')
    } finally {
      if (!controller.signal.aborted) promptLoading.value = false
    }
  }, 120)
  onCleanup(() => {
    window.clearTimeout(timer)
    controller.abort()
  })
}, { immediate: true })

onBeforeUnmount(() => {
  endDrag()
  endRouteDraw()
  stopRoutePreview()
})
</script>

<template>
  <section class="ssk" :aria-label="t('本镜站位草图')">
    <div class="ssk-workspace">
      <div class="ssk-board">
        <div class="ssk-scene-row">
          <strong>【{{ sceneLabel }}】</strong>
          <span v-if="timeOfDay || lighting">
            {{ timeOfDay }}<template v-if="timeOfDay && lighting"> · </template>{{ lighting }}
          </span>
        </div>
        <p v-if="sceneText" class="ssk-scene-text">{{ sceneText }}</p>

        <section v-if="sceneAsset" class="ssk-overhead">
          <header>
            <span>{{ t('场景俯视图') }}</span>
            <span v-if="!sceneOverhead && !overheadRunning">{{ t('先按当前场景生成一张俯视空镜，再摆人物和路线。') }}</span>
            <span v-else-if="overheadRunning">{{ t('正在生成场景俯视图，完成后会自动替换底图。') }}</span>
            <span v-else-if="overheadStale" class="ssk-route-warning">{{ t('场景图已更新，请重新生成俯视图。') }}</span>
            <span v-else>{{ t('已按当前场景生成；场景图更新后请重新生成。') }}</span>
          </header>
          <div class="ssk-route-tools">
            <button
              type="button" class="ssk-route-button" :disabled="busy || overheadRunning || !sceneAsset"
              @click="requestOverhead"
            >{{ overheadRunning ? t('俯视图生成中 {0}%', overheadProgress) : sceneOverhead ? t('重新生成俯视图') : t('生成当前场景俯视图') }}</button>
            <div v-if="overheadRunning" class="ssk-overhead-progress" role="status" :aria-label="t('场景俯视图生成进度')">
              <span>{{ t('正在生成场景俯视图') }} · {{ overheadProgress }}%</span>
              <i><b :style="{ width: `${overheadProgress}%` }" /></i>
            </div>
            <img v-if="fusionURL" :src="fusionURL" class="ssk-fusion-preview" :alt="t('俯视走位参考')" />
            <span v-if="fusionStale" class="ssk-route-warning">{{ t('站位或路线已修改，需重新融合') }}</span>
          </div>
        </section>

        <div v-if="characters.length" class="ssk-route-tools">
          <label class="ssk-route-select">
            <span>{{ t('选择人物') }}</span>
            <select v-model="selectedActorIndex" :disabled="busy || gestureActive">
              <option v-for="actor in characters" :key="actor.entryIndex" :value="actor.entryIndex">
                {{ actor.letter }} · {{ actor.name }}
              </option>
            </select>
          </label>
          <button
            type="button" class="ssk-route-button" :class="{ 'is-active': cameraView }"
            :disabled="busy || gestureActive || (!cameraView && !viewGrid)" @click="toggleCameraView"
          >{{ cameraView ? t('回到俯视摆位') : t('相机视角摆位') }}</button>
          <button
            type="button" class="ssk-route-button is-fusion"
            :disabled="busy || gestureActive || !canFuse"
            @click="fuseActors"
          ><Check :size="13" />{{ t('融合人物和走向') }}</button>
          <button
            type="button" class="ssk-route-button" :class="{ 'is-active': placeMode }"
            :disabled="busy || gestureActive || !canEditStage" :aria-pressed="placeMode"
            @click="interaction = placeMode ? 'move' : 'place'"
          ><MapPin :size="13" />{{ placeMode ? t('取消放置') : t('放置人物') }}</button>
          <button
            type="button"
            class="ssk-route-button"
            :class="{ 'is-active': routeMode }"
            :disabled="busy || gestureActive || !canEditStage || !activeCharacter"
            :aria-pressed="routeMode"
            @click="interaction = routeMode ? 'move' : 'route'"
          >
            <MousePointer2 :size="13" />{{ routeMode ? t('取消绘制') : t('画走位') }}
          </button>
          <button
            type="button"
            class="ssk-route-button is-clear"
            :disabled="busy || gestureActive || activeRoute.length < 2"
            @click="clearRoute"
          ><Trash2 :size="13" />{{ t('清除路线') }}</button>
          <span class="ssk-route-help">{{ placeMode ? t('点击人物双脚要踩的位置') : routeMode ? t('在场景图上按住鼠标并沿人物路线拖动') : t('可拖动人物，也可以选中人物后点击图上落位。') }}</span>
        </div>

        <label v-if="activePlacement && (sceneOverhead || cameraView)" class="ssk-placement-note">
          <span>{{ t('落脚点说明') }}</span>
          <input
            type="text"
            maxlength="100"
            :placeholder="t(activePlacement.placed ? '例如吧台里面、柜台内侧、右岸草地上' : '先在图上放置人物')"
            :value="placementNotes[activePlacement.entryIndex] ?? activePlacement.entry.placementNote ?? ''"
            :disabled="busy || gestureActive || !activePlacement.placed"
            @input="updatePlacementNote(($event.currentTarget as HTMLInputElement).value)"
          />
        </label>

        <section v-if="cameraView" class="ssk-camera-picker">
          <header>
            <strong>{{ t('当前机位摆位') }}</strong>
            <span>{{ t('选一格作为视频的机位背景，再把人物拖到画面里正确的位置。') }}</span>
          </header>
          <div class="ssk-view-tools">
            <button
              v-for="count in viewCounts" :key="count" type="button" class="ssk-view-tab"
              :class="{ 'is-on': viewCount === count }" :disabled="busy || gestureActive"
              @click="viewCount = count"
            >{{ count }}{{ t('宫格') }}</button>
          </div>
          <p v-if="!viewGrid" class="ssk-route-help" role="status">{{ t('暂无机位图，请先在阶段 2 生成场景宫格。') }}</p>
          <div v-else class="ssk-view-grid" :style="{ gridTemplateColumns: `repeat(${SCENE_VIEW_LAYOUTS[viewCount].cols}, minmax(0, 1fr))` }">
            <button
              v-for="(label, index) in SCENE_VIEW_LAYOUTS[viewCount].labels" :key="`${viewCount}-${index}`"
              type="button" class="ssk-view-cell" :aria-label="t('选择{0}机位', label)"
              :aria-pressed="cameraCell?.count === viewCount && cameraCell?.index === index"
              :disabled="busy || gestureActive" :style="sceneCellBackground(viewGrid, viewCount, index)"
              @click="selectCameraCell(index)"
            ><span>{{ t(label) }}</span></button>
          </div>
        </section>

        <div
          v-if="hasSketch" ref="stageEl" class="ssk-plan"
          :class="{ 'is-route-mode': routeMode || placeMode, 'has-scene-image': cameraView ? cameraBackground : sceneImage, 'is-camera-view': cameraView }"
          :style="cameraView ? cameraBackground : planStyle"
          :aria-label="cameraView ? t('当前机位摆位') : t('场景俯视图')"
          @pointerdown="onStagePointerDown"
        >
          <div v-if="cameraView" class="ssk-plan-caption">{{ t('当前机位 · 拖动人物到正确位置') }}</div>
          <template v-else>
          <div v-if="sceneImage" class="ssk-plan-caption">{{ t('俯视调度图 · 坐标按当前机位画面') }}</div>
          <span v-if="sceneImage" class="ssk-plan-axis is-back">{{ t('后景') }}</span>
          <span v-if="sceneImage" class="ssk-plan-axis is-front">{{ t('前景 · 机位') }}</span>
          </template>
          <svg v-if="routes.length || routeDraft" class="ssk-routes" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
            <g v-for="route in routes" :key="route.entryIndex">
              <polyline :points="route.path.map((point) => `${point.x},${point.y}`).join(' ')" :stroke="route.color" />
              <polygon v-if="route.path.length > 1" :points="routeArrowPoints(route.path)" :fill="route.color" />
              <g v-for="(point, index) in route.path" :key="`${route.entry.assetId}-${index}`">
                <circle
                  :cx="point.x"
                  :cy="point.y"
                  :r="index === 0 || index === route.path.length - 1 ? 1.65 : 1.1"
                  :class="{ 'is-start': index === 0, 'is-end': index === route.path.length - 1 }"
                  :fill="route.color"
                />
                <text :x="point.x" :y="point.y - 2">{{ routeTimeLabel(point.time) }}</text>
              </g>
              <text v-if="route.path.length" class="is-endpoint" :x="route.path[0].x" :y="route.path[0].y - 4.2">起点</text>
              <text v-if="route.path.length > 1" class="is-endpoint" :x="route.path[route.path.length - 1].x" :y="route.path[route.path.length - 1].y + 5.2">终点</text>
            </g>
            <polyline v-if="routeDraftPoints" class="is-draft" :points="routeDraftPoints" />
          </svg>
          <template v-if="!cameraView">
            <div
              v-for="prop in placedProps"
              :key="prop.entryIndex"
              class="ssk-token is-prop"
              :class="{ 'is-dragging': isDragging(prop.entryIndex) }"
              :style="tokenStyle(prop)"
              :title="`${prop.name} · ${itemPosition(prop)} · ${prop.entry.action}`"
              @pointerdown="startDrag(prop, $event)"
            ><span>{{ prop.name }}</span></div>

            <template v-for="actor in placedCharacters" :key="actor.entryIndex">
              <div
                class="ssk-foot-point"
                :class="{ 'is-inferred': !actor.manual }"
                :style="{ left: `${actor.x}%`, top: `${actor.y}%`, '--foot-color': actor.color }"
                :title="`${actor.name} · ${t('落脚点')} · ${itemPosition(actor)}`"
                @pointerdown="startDrag(actor, $event)"
              />
              <div
                class="ssk-token is-character"
                :class="{ 'is-dragging': isDragging(actor.entryIndex), 'is-selected': actor.entryIndex === selectedActorIndex, 'is-near-top': actor.y < 12 }"
                :style="tokenStyle(actor)"
                :title="`${actor.name} · ${itemPosition(actor)} · ${actor.entry.action}`"
                @pointerdown="startDrag(actor, $event)"
              >
                <span><b :style="{ color: actor.color }">{{ actor.letter }}</b> {{ actor.name }}<template v-if="actor.shortAction"> · {{ actor.shortAction }}</template></span>
                <i>{{ facingArrow(actor.facing) }}</i>
              </div>
            </template>
          </template>

          <template v-else-if="cameraBackground">
            <template v-for="actor in cameraCharacters" :key="actor.entryIndex">
            <div
              class="ssk-foot-point is-camera-foot"
              :class="{ 'is-inferred': !actor.placed }"
              :style="{ left: `${actor.x}%`, top: `${actor.y}%`, '--foot-color': actor.color }"
              :title="`${actor.name} · ${t('落脚点')}`"
              @pointerdown="startDrag(actor, $event)"
            />
            <div
              class="ssk-token is-character is-camera-token"
              :class="{ 'is-dragging': isDragging(actor.entryIndex), 'is-selected': actor.entryIndex === selectedActorIndex, 'is-near-top': actor.y < 12 }"
              :style="tokenStyle(actor)"
              :title="`${actor.name} · ${t('相机视角位置')}`"
              @pointerdown="startDrag(actor, $event)"
            >
              <span><b :style="{ color: actor.color }">{{ actor.letter }}</b> {{ actor.name }}</span>
            </div>
            </template>
          </template>

          <div v-if="!cameraView" class="ssk-compass" aria-hidden="true">
            <span class="is-back">{{ t('后方') }}</span>
            <span class="is-left">{{ t('左侧') }}</span>
            <span class="is-right">{{ t('右侧') }}</span>
            <span class="is-front">{{ t('前沿 · 机位侧') }}</span>
          </div>
        </div>
        <div v-else class="ssk-empty"><strong>{{ t('还没有站位草图') }}</strong></div>

        <figure v-if="fusionURL" class="ssk-fusion-result">
          <img :src="fusionURL" :alt="t('融合后的俯视站位与走向')" />
          <figcaption>
            {{ fusion?.animated ? t('动态俯视融合') : t('静态俯视融合') }}
            <span v-if="fusionStale"> · {{ t('站位或路线已修改，需重新融合') }}</span>
          </figcaption>
        </figure>

        <figure v-if="fusion?.cameraUrl" class="ssk-fusion-result is-camera-result">
          <img :src="mediaUrl(fusion.cameraUrl)" :alt="t('当前机位站位合成图')" />
          <figcaption>{{ fusion.cameraAnimated ? t('当前机位动态走位参考') : t('当前机位站位合成图') }}</figcaption>
        </figure>

        <div v-if="activeCharacter" class="ssk-route-panel">
          <header>
            <strong>{{ activeCharacter.name }} · {{ t('镜头内走位') }}</strong>
            <span>{{ routeTimeLabel(activeRouteRange.start) }} – {{ routeTimeLabel(activeRouteRange.end) }}</span>
          </header>
          <div v-if="activeRoute.length > 1" class="ssk-route-preview">
            <button
              type="button"
              class="ssk-route-play"
              :aria-label="routePreviewPlaying ? t('暂停走位预览') : t('播放走位预览')"
              :title="routePreviewPlaying ? t('暂停走位预览') : t('播放走位预览')"
              @click="toggleRoutePreview"
            >
              <Pause v-if="routePreviewPlaying" :size="13" />
              <Play v-else :size="13" />
            </button>
            <span class="ssk-route-preview-time">{{ routeTimeLabel(routePreviewTime) }}</span>
            <input
              type="range"
              :min="routePreviewStart"
              :max="routePreviewEnd"
              step="0.01"
              :value="routePreviewTime"
              :aria-label="t('走位预览时间')"
              @input="setRoutePreviewTime(($event.target as HTMLInputElement).value)"
            />
            <span class="ssk-route-preview-time">{{ routeTimeLabel(routePreviewEnd) }}</span>
          </div>
          <div v-if="activeRoute.length > 1" class="ssk-route-points">
            <label v-for="(point, index) in activeRoute" :key="`${activeCharacter.entry.assetId}-${index}`" class="ssk-route-point">
              <span class="ssk-route-point-index">{{ index === 0 ? t('起点') : index === activeRoute.length - 1 ? t('终点') : `P${index}` }}</span>
              <input
                type="number"
                :min="activeRouteRange.start"
                :max="activeRouteRange.end"
                step="0.001"
                :value="point.time"
                :aria-label="`${activeCharacter.name} ${t('路径时间点')} ${index + 1}`"
                :disabled="busy"
                @change="updateRouteTime(index, ($event.target as HTMLInputElement).value)"
              />
              <span class="ssk-route-coordinate">{{ routePointPosition(point) }}</span>
            </label>
          </div>
          <p v-else class="ssk-route-empty">{{ t('尚无路径。选择人物后点击「画走位」，沿场景图拖出行动路线。') }}</p>
        </div>

        <div v-if="!cameraView && unplacedItems.length" class="ssk-unplaced">
          <strong>{{ t('未定位资产') }}</strong>
          <div
            v-for="item in unplacedItems"
            :key="item.entryIndex"
            class="ssk-unplaced-item"
            :title="t('拖动到平面图')"
            @pointerdown="startDrag(item, $event)"
          >{{ item.name }} · {{ itemPosition(item) }}</div>
        </div>
        <div class="ssk-camera-line"><span>{{ t('机位与运镜') }}：</span>{{ cameraLabel }}</div>
      </div>

      <aside class="ssk-prompt" :aria-label="t('当前镜头提示词')" :aria-busy="promptLoading || !!dragging || !!routeDraft">
        <header>
          <strong>{{ t('当前镜头提示词') }}</strong>
          <span v-if="canApply" class="ssk-dirty">{{ t('未应用') }}</span>
        </header>
        <p v-if="routeWarning" class="ssk-route-warning" role="alert">{{ routeWarning }}</p>
        <dl v-if="sketchItems.length" class="ssk-position-list">
          <div v-for="item in sketchItems" :key="item.entryIndex" :class="{ 'is-changed': overrides[item.entryIndex] || placementNotes[item.entryIndex] !== undefined }">
            <dt>{{ item.name }}</dt>
            <dd>{{ itemPosition(item) }}</dd>
          </div>
        </dl>
        <p v-if="promptError" class="ssk-prompt-status" role="alert">{{ promptError }}</p>
        <template v-else>
          <p v-if="!stagingPrompt?.prompt && (promptLoading || dragging || routeDraft)" class="ssk-prompt-status" role="status">{{ t('正在更新提示词…') }}</p>
          <p v-else-if="!stagingPrompt?.prompt" class="ssk-prompt-status">{{ t('当前分段提示词未划分子镜头') }}</p>
          <ShotPromptMedia
            :text="stagingPrompt?.prompt" text-class="ssk-prompt-text"
            :references="stagingPrompt?.reference" :draft-scene-cell="stagingPrompt?.draftSceneCell"
          />
          <section class="ssk-payload" :aria-label="t('实际发送给视频模型')">
            <header>
              <strong>{{ t('实际发送给视频模型') }}</strong>
              <span v-if="cameraCellChanged || fusionStale" class="is-warn">{{ t('应用后更新站位参考') }}</span>
              <span v-else-if="imageRefs.some((ref) => ref.kind === 'staging-camera')" class="is-ok">{{ t('已包含当前机位站位参考') }}</span>
              <span v-else-if="stagingPrompt?.fusionActive" class="is-ok">{{ t('已包含俯视融合图') }}</span>
              <span v-else-if="sceneOverhead && characters.length" class="is-warn">{{ t('未融合，不会发送人物占位/走向图') }}</span>
            </header>
            <div v-if="imageRefs.length" class="ssk-payload-refs">
              <figure v-for="ref in imageRefs" :key="`${ref.index}-${ref.url}`">
                <img :src="mediaUrl(ref.url)" :alt="referenceTitle(ref)" loading="lazy" />
                <figcaption>{{ referenceTitle(ref) }}</figcaption>
              </figure>
            </div>
            <p v-else-if="!promptLoading" class="ssk-route-help">{{ t('这次请求没有参考图片。') }}</p>
          </section>
        </template>
      </aside>
    </div>

    <footer class="ssk-actions">
      <span v-if="!saving && saveResult?.error" class="ssk-save-message ssk-route-warning" role="alert">{{ saveResult.error }}</span>
      <span v-else-if="!saving && saveResult && !canApply" class="ssk-save-message" role="status">{{ t('已应用到当前分镜') }}</span>
      <button
        type="button"
        class="ssk-btn ghost"
        :disabled="!canApply || busy || gestureActive"
        @click="resetPositions"
      ><RotateCcw :size="13" />{{ t('重置') }}</button>
      <button
        type="button"
        class="ssk-btn primary"
        :disabled="!canApply || busy || gestureActive"
        @click="applyPositions"
      ><Check :size="14" />{{ saving ? t('应用中…') : t('应用到当前分镜') }}</button>
    </footer>
  </section>
</template>

<style scoped>
.ssk {
  display: flex;
  min-height: 0;
  flex-direction: column;
  color: #e7e9ee;
}

.ssk-workspace {
  display: grid;
  min-height: 0;
  grid-template-columns: minmax(0, 1.1fr) minmax(0, 1fr);
  align-items: start;
  gap: 16px;
  overflow-y: auto;
  padding: 14px 18px 18px;
  scrollbar-width: thin;
  scrollbar-color: #343943 transparent;
}

.ssk-board {
  display: grid;
  min-width: 0;
  gap: 8px;
}

.ssk-scene-row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 4px 12px;
}

.ssk-scene-row strong {
  color: #eef1f6;
  font-size: 14px;
  font-weight: 600;
}

.ssk-scene-row span {
  color: #8f98a8;
  font-size: 10.5px;
  overflow-wrap: anywhere;
}

.ssk-scene-text {
  margin: 0;
  color: #aeb6c4;
  font-size: 12px;
  line-height: 1.55;
  overflow-wrap: anywhere;
}

.ssk-route-tools {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.ssk-route-select {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: #9aa3b2;
  font-size: 11px;
}

.ssk-route-select select {
  max-width: 150px;
  height: 28px;
  padding: 0 8px;
  border: 1px solid #3a3f48;
  border-radius: 5px;
  background: #171a20;
  color: #dce3ee;
  font: inherit;
  font-size: 11px;
}

.ssk-route-button {
  display: inline-flex;
  min-height: 28px;
  align-items: center;
  gap: 5px;
  padding: 0 8px;
  border: 1px solid #3a3f48;
  border-radius: 5px;
  background: #1a1e25;
  color: #cbd4e2;
  font: inherit;
  font-size: 10px;
  cursor: pointer;
}

.ssk-route-button.is-active {
  border-color: #4f8cff;
  background: #203657;
  color: #e8f1ff;
}

.ssk-route-button.is-clear {
  color: #aeb6c4;
}

.ssk-route-button:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.ssk-route-help {
  flex-basis: 100%;
  color: #8993a3;
  font-size: 10px;
  line-height: 1.45;
}

.ssk-placement-note {
  display: flex;
  align-items: center;
  gap: 8px;
  color: #b7c2d2;
  font-size: 12px;
}

.ssk-placement-note input {
  flex: 1;
  min-width: 0;
  padding: 6px 8px;
  border: 1px solid #3a3f48;
  border-radius: 5px;
  background: #171a20;
  color: #dce3ee;
  font: inherit;
}

.ssk-unplaced {
  display: grid;
  gap: 4px;
  color: #9aa3b2;
  font-size: 11px;
}

.ssk-unplaced-item {
  padding: 4px 6px;
  border-left: 2px solid #576071;
  background: #202328;
  color: #c8d0dc;
  cursor: grab;
  overflow-wrap: anywhere;
  touch-action: none;
  user-select: none;
}

.ssk-plan {
  position: relative;
  overflow: hidden;
  width: 100%;
  height: clamp(190px, 30vh, 270px);
  border: 1px solid #4a5160;
  border-radius: 6px;
  background-color: #181b21;
  background-image:
    linear-gradient(rgb(255 255 255 / 0.08) 1px, transparent 1px),
    linear-gradient(90deg, rgb(255 255 255 / 0.08) 1px, transparent 1px),
    linear-gradient(rgb(9 12 18 / 0.35), rgb(9 12 18 / 0.35)),
    var(--scene-image, linear-gradient(145deg, #343c49, #181b21));
  background-size: 20% calc(100% / 3), 20% calc(100% / 3), cover, var(--scene-size, 100% 100%);
  background-position: center, center, center, var(--scene-position, center);
  background-repeat: repeat, repeat, no-repeat, no-repeat;
  box-shadow: inset 0 0 0 1px rgb(255 255 255 / 0.03);
  font-family: ui-monospace, SFMono-Regular, Consolas, 'Liberation Mono', monospace;
  user-select: none;
}

.ssk-plan.has-scene-image {
  width: min(100%, calc(var(--scene-aspect) * min(52dvh, 420px)));
  height: auto;
  aspect-ratio: var(--scene-aspect);
  justify-self: center;
  box-sizing: content-box;
}

.ssk-plan.is-blocking {
  width: 100%;
  height: clamp(220px, 34vh, 320px);
  aspect-ratio: auto;
  background-image:
    linear-gradient(rgb(255 255 255 / 0.1) 1px, transparent 1px),
    linear-gradient(90deg, rgb(255 255 255 / 0.1) 1px, transparent 1px),
    linear-gradient(145deg, #1a2230, #0e1219);
  background-size: 10% 10%, 10% 10%, cover;
  background-position: center, center, center;
}

.ssk-plan-caption {
  position: absolute;
  z-index: 3;
  top: 8px;
  left: 10px;
  padding: 3px 7px;
  border-radius: 4px;
  background: rgb(8 12 18 / 72%);
  color: #dce7f7;
  font-size: 10px;
  pointer-events: none;
}

.ssk-plan-axis {
  position: absolute;
  z-index: 3;
  left: 50%;
  padding: 2px 6px;
  border-radius: 4px;
  background: rgb(8 12 18 / 65%);
  color: #aab8cb;
  font-size: 10px;
  pointer-events: none;
  transform: translateX(-50%);
}

.ssk-plan-axis.is-back { top: 8px; }
.ssk-plan-axis.is-front { bottom: 8px; }

.ssk-plan.is-route-mode {
  outline: 1px solid #4f8cff;
  cursor: crosshair;
  touch-action: none;
}

.ssk-routes {
  position: absolute;
  z-index: 1;
  inset: 0;
  width: 100%;
  height: 100%;
  overflow: visible;
  pointer-events: none;
}

.ssk-routes polyline {
  fill: none;
  stroke-width: 0.8;
  stroke-linecap: round;
  stroke-linejoin: round;
  stroke-dasharray: 1.8 1.1;
  vector-effect: non-scaling-stroke;
}

.ssk-routes polyline.is-draft {
  stroke: #ffffff;
  stroke-width: 1.2;
  stroke-dasharray: 2 1;
}

.ssk-routes circle {
  stroke: #101216;
  stroke-width: 0.45;
  vector-effect: non-scaling-stroke;
}

.ssk-routes text {
  fill: #f1f5fb;
  stroke: #101216;
  stroke-width: 0.8px;
  paint-order: stroke;
  font-size: 2.8px;
  text-anchor: middle;
}

.ssk-routes circle.is-start,
.ssk-routes circle.is-end {
  stroke: #fff;
  stroke-width: 0.7;
}

.ssk-routes text.is-endpoint {
  fill: #fff;
  font-size: 3.4px;
  font-weight: 700;
  letter-spacing: 0.1px;
}

.ssk-routes polygon {
  stroke: #101216;
  stroke-width: 0.4;
}

.ssk-token {
  position: absolute;
  z-index: 2;
  display: inline-flex;
  align-items: center;
  max-width: min(180px, 48%);
  gap: 4px;
  transform: translate(var(--label-anchor), -50%);
  padding: 2px 6px;
  border-radius: 4px;
  font-size: 11px;
  line-height: 1.5;
  white-space: nowrap;
  cursor: grab;
  touch-action: none;
  user-select: none;
}

.ssk-token > span {
  overflow: hidden;
  text-overflow: ellipsis;
}

.ssk-token.is-character {
  transform: translate(var(--label-anchor), calc(-100% - 8px));
  border: 1px solid rgb(79 140 255 / 0.34);
  background: rgb(20 28 43 / 0.88);
  color: #dfe8ff;
}

.ssk-token.is-character.is-near-top {
  transform: translate(var(--label-anchor), 8px);
}

.ssk-foot-point {
  position: absolute;
  z-index: 3;
  width: 10px;
  height: 10px;
  transform: translate(-50%, -50%);
  border: 2px solid #fff;
  border-radius: 50%;
  background: var(--foot-color);
  box-shadow: 0 0 0 1px #16191f;
  cursor: grab;
  touch-action: none;
}

.ssk-foot-point.is-inferred {
  border-color: var(--foot-color);
  background: transparent;
}

.ssk-token.is-prop {
  border: 1px dashed rgb(255 255 255 / 0.22);
  background: rgb(255 255 255 / 0.05);
  color: #b8c2d2;
}

.ssk-token.is-character:hover,
.ssk-token.is-character.is-selected,
.ssk-token.is-prop:hover {
  z-index: 6;
  border-color: rgb(79 140 255 / 0.72);
  background: rgb(79 140 255 / 0.18);
}

.ssk-token.is-dragging {
  z-index: 10;
  border-color: #4f8cff;
  background: rgb(79 140 255 / 0.28);
  box-shadow: 0 0 0 3px rgb(79 140 255 / 0.18), 0 6px 18px rgb(0 0 0 / 0.35);
  cursor: grabbing;
  transition: none;
}

.ssk-token b {
  font-weight: 700;
}

.ssk-token i {
  color: #7fb0ff;
  font-style: normal;
}

.ssk-compass span {
  position: absolute;
  z-index: 1;
  color: #5f6878;
  font-size: 9px;
  line-height: 1;
  pointer-events: none;
}

.ssk-compass .is-back {
  top: 4px;
  left: 50%;
  transform: translateX(-50%);
}

.ssk-compass .is-front {
  bottom: 4px;
  left: 50%;
  transform: translateX(-50%);
}

.ssk-compass .is-left {
  top: 50%;
  left: 4px;
  transform: translateY(-50%);
}

.ssk-compass .is-right {
  top: 50%;
  right: 4px;
  transform: translateY(-50%);
}

.ssk-overhead {
  display: grid;
  gap: 6px;
  padding-top: 8px;
  border-top: 1px solid #2a2e37;
}

.ssk-overhead > header {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 4px 10px;
  color: #cbd4e2;
  font-size: 12px;
}

.ssk-overhead > header span:last-child {
  color: #8993a3;
  font-size: 10px;
}

.ssk-camera-picker {
  display: grid;
  gap: 6px;
  padding: 8px;
  border: 1px solid #303641;
  border-radius: 6px;
  background: #12151a;
}

.ssk-camera-picker > header {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 4px 10px;
  color: #cbd4e2;
  font-size: 11px;
}

.ssk-camera-picker > header span {
  color: #8993a3;
  font-size: 10px;
}

.ssk-plan.is-camera-view {
  border-color: #58769a;
}

.ssk-token.is-camera-token {
  border-color: rgba(130, 181, 255, 0.7);
  background: rgba(21, 36, 58, 0.92);
  cursor: grab;
}

.ssk-foot-point.is-camera-foot {
  z-index: 4;
}

.ssk-fusion-result.is-camera-result {
  border-color: #3c6fb0;
}

.ssk-overhead-progress {
  display: grid;
  gap: 4px;
  color: #b7c6dd;
  font-size: 10px;
}

.ssk-overhead-progress i {
  display: block;
  width: 100%;
  height: 5px;
  overflow: hidden;
  border-radius: 999px;
  background: #232a35;
}

.ssk-overhead-progress b {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: linear-gradient(90deg, #4f8cff, #82b5ff);
  transition: width 240ms ease;
}

.ssk-fusion-preview {
  width: 52px;
  height: 30px;
  border: 1px solid #3a4352;
  border-radius: 4px;
  object-fit: cover;
}

.ssk-fusion-result {
  margin: 0;
  padding: 8px;
  border: 1px solid #303641;
  border-radius: 6px;
  background: #12151a;
}

.ssk-fusion-result img {
  display: block;
  width: 100%;
  max-height: 220px;
  border-radius: 4px;
  object-fit: contain;
  background: #0b0d11;
}

.ssk-fusion-result figcaption {
  margin-top: 5px;
  color: #8993a3;
  font-size: 10px;
}

.ssk-fusion-result figcaption span {
  color: #d9b56b;
}

.ssk-route-button.is-fusion {
  border-color: #3c6fb0;
  background: #1b2f4b;
  color: #dcebff;
}

.ssk-views {
  padding-top: 8px;
  border-top: 1px solid #2a2e37;
}

.ssk-views-heading {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  color: #cbd4e2;
  font-size: 12px;
}

.ssk-views-head {
  margin: 8px 0;
}

.ssk-view-tools {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
}

.ssk-view-tab {
  height: 24px;
  padding: 0 8px;
  border: 1px solid #3a3f48;
  border-radius: 5px;
  background: transparent;
  color: #9aa3b2;
  font: inherit;
  font-size: 10px;
  cursor: pointer;
}

.ssk-view-tab:hover:not(:disabled) {
  border-color: #4a6fa5;
  color: #d6e6ff;
}

.ssk-view-tab.is-on {
  border-color: #4a6fa5;
  background: #24344e;
  color: #d6e6ff;
}

.ssk-view-tab:disabled,
.ssk-view-select:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.ssk-view-select {
  flex: none;
  min-height: 25px;
  padding: 2px 8px;
  border: 1px solid #414955;
  border-radius: 5px;
  background: transparent;
  color: #bac4d2;
  font: inherit;
  font-size: 10px;
  cursor: pointer;
}

.ssk-legacy-remove {
  margin-top: 6px;
}

.ssk-view-grid {
  display: grid;
  width: 100%;
  gap: 5px;
}

.ssk-view-cell {
  position: relative;
  min-height: 0;
  overflow: hidden;
  border: 1px solid #3a3f48;
  border-radius: 5px;
  background-color: #0f1115;
  background-repeat: no-repeat;
  cursor: pointer;
}

.ssk-view-cell:hover:not(:disabled),
.ssk-view-cell[aria-pressed='true'] {
  border-color: #82b5ff;
}

.ssk-view-cell[aria-pressed='true'] {
  box-shadow: inset 0 0 0 2px #82b5ff;
}

.ssk-view-cell span {
  position: absolute;
  bottom: 4px;
  left: 4px;
  padding: 1px 5px;
  border-radius: 3px;
  background: rgb(0 0 0 / 0.62);
  color: #dfe6f2;
  font-size: 9px;
  line-height: 1.4;
}

.ssk-camera-line {
  color: #aeb6c4;
  font-family: ui-monospace, SFMono-Regular, Consolas, 'Liberation Mono', monospace;
  font-size: 11px;
  line-height: 1.5;
}

.ssk-camera-line span {
  color: #8f98a8;
}

.ssk-route-panel {
  display: grid;
  gap: 7px;
  padding: 9px;
  border: 1px solid #303641;
  border-radius: 6px;
  background: #15181d;
}

.ssk-route-panel > header {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  color: #dce3ee;
  font-size: 11px;
}

.ssk-route-panel > header span {
  flex: none;
  color: #8993a3;
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}

.ssk-route-preview {
  display: grid;
  grid-template-columns: 28px auto minmax(0, 1fr) auto;
  align-items: center;
  gap: 7px;
  min-width: 0;
}

.ssk-route-play {
  display: grid;
  width: 28px;
  height: 28px;
  place-items: center;
  padding: 0;
  border: 1px solid #376fd5;
  border-radius: 5px;
  background: #203657;
  color: #e8f1ff;
  cursor: pointer;
}

.ssk-route-play:hover {
  background: #2a4b79;
}

.ssk-route-preview-time {
  color: #9aa3b2;
  font-size: 10px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.ssk-route-preview input[type='range'] {
  width: 100%;
  min-width: 0;
  height: 18px;
  margin: 0;
  accent-color: #4f8cff;
  cursor: pointer;
}

.ssk-route-points {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(145px, 1fr));
  gap: 5px;
}

.ssk-route-point {
  display: grid;
  grid-template-columns: auto 66px 1fr;
  align-items: center;
  gap: 6px;
  min-width: 0;
  color: #aeb6c4;
  font-size: 10px;
}

.ssk-route-point-index {
  color: #9aa3b2;
  white-space: nowrap;
}

.ssk-route-point input {
  width: 66px;
  height: 26px;
  box-sizing: border-box;
  padding: 0 5px;
  border: 1px solid #3a3f48;
  border-radius: 4px;
  background: #101216;
  color: #e2e8f0;
  font: inherit;
  font-variant-numeric: tabular-nums;
}

.ssk-route-coordinate {
  overflow: hidden;
  color: #7f8999;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ssk-route-empty {
  margin: 0;
  color: #818b9b;
  font-size: 10px;
  line-height: 1.5;
}

.ssk-prompt {
  min-width: 0;
  display: grid;
  gap: 8px;
  padding: 10px;
  border: 1px solid #343842;
  border-radius: 6px;
  background: #131518;
}

.ssk-prompt > header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 13px;
}

.ssk-payload {
  display: grid;
  gap: 6px;
  padding-top: 8px;
  border-top: 1px solid #2a2e37;
}

.ssk-payload > header {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 4px 8px;
  color: #dce3ee;
  font-size: 11px;
}

.ssk-payload > header .is-ok {
  color: #7fd6a5;
  font-size: 10px;
}

.ssk-payload > header .is-warn {
  color: #e2b96b;
  font-size: 10px;
}

.ssk-payload-refs {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(96px, 1fr));
  gap: 6px;
}

.ssk-payload-refs figure {
  margin: 0;
  overflow: hidden;
  border: 1px solid #303641;
  border-radius: 5px;
  background: #111419;
}

.ssk-payload-refs img {
  display: block;
  width: 100%;
  height: 64px;
  object-fit: cover;
  background: #0b0d11;
}

.ssk-payload-refs figcaption {
  padding: 3px 5px;
  overflow: hidden;
  color: #9aa3b2;
  font-size: 9px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ssk-route-warning {
  margin: 0;
  padding: 7px 8px;
  border-left: 2px solid #c28d35;
  border-radius: 3px;
  background: #252016;
  color: #e7c77f;
  font-size: 11px;
  line-height: 1.45;
  overflow-wrap: anywhere;
}

.ssk-position-list {
  display: grid;
  gap: 3px;
  max-height: 125px;
  overflow: auto;
  margin: 0;
  font-size: 12px;
  line-height: 1.5;
}

.ssk-position-list > div {
  display: grid;
  grid-template-columns: minmax(0, 26%) 1fr;
  gap: 6px;
  padding: 3px 5px;
  border-radius: 3px;
  color: #aeb6c4;
  overflow-wrap: anywhere;
}

.ssk-position-list .is-changed {
  background: #24344b;
  color: #e1ecff;
}

.ssk-position-list dt {
  font-weight: 600;
}

.ssk-position-list dd {
  margin: 0;
}

.ssk-prompt :deep(.ssk-prompt-text),
.ssk-prompt-status {
  height: clamp(120px, 27vh, 275px);
  overflow: auto;
  margin: 0;
  padding: 8px 2px 0;
  border-top: 1px solid #30343b;
  color: #cbd4df;
  font: inherit;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.ssk-actions {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: flex-end;
  gap: 6px;
  padding: 8px 18px;
  border-top: 1px solid #2a2e37;
  background: #17191e;
}

.ssk-save-message {
  margin-right: auto;
  color: #a9dbc1;
  font-size: 11px;
  overflow-wrap: anywhere;
}

.ssk-save-message[role='alert'] {
  color: #ffb47b;
}

.ssk-actions .ssk-btn {
  flex-shrink: 0;
}

.ssk-dirty {
  padding: 1px 6px;
  border-radius: 999px;
  background: #3a2e18;
  color: #ffd166;
  font-size: 9px;
}

.ssk-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-height: 30px;
  padding: 0 10px;
  border-radius: 5px;
  font: inherit;
  font-size: 10px;
  cursor: pointer;
}

.ssk-btn.ghost {
  border: 1px solid #3a3f48;
  background: transparent;
  color: #9aa3b2;
}

.ssk-btn.ghost:hover:not(:disabled) {
  background: #22262e;
  color: #d5d8df;
}

.ssk-btn.primary {
  border: 1px solid #2f6fed;
  background: #2f6fed;
  color: #fff;
}

.ssk-btn.primary:hover:not(:disabled) {
  background: #2761d8;
}

.ssk-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.ssk-empty {
  display: flex;
  min-height: 160px;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 5px;
  border: 1px dashed #343943;
  border-radius: 6px;
  background: #181b21;
  color: #7d8490;
  text-align: center;
}

.ssk-empty strong {
  color: #b9bec9;
  font-size: 12px;
}

@media (max-width: 720px) {
  .ssk-workspace {
    grid-template-columns: minmax(0, 1fr);
  }

  .ssk-workspace,
  .ssk-actions {
    padding-inline: 12px;
  }

  .ssk-plan {
    height: 180px;
  }

  .ssk-actions {
    flex-wrap: wrap;
  }
}
</style>
