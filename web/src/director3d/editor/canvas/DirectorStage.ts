import {
  ACESFilmicToneMapping,
  AmbientLight,
  BackSide,
  Box3,
  BoxGeometry,
  BufferGeometry,
  ClampToEdgeWrapping,
  Color,
  DirectionalLight,
  EquirectangularReflectionMapping,
  Float32BufferAttribute,
  Group,
  LineBasicMaterial,
  LineSegments,
  LinearFilter,
  Mesh,
  MeshBasicMaterial,
  MeshStandardMaterial,
  PerspectiveCamera,
  Plane,
  PlaneGeometry,
  PMREMGenerator,
  PointLight,
  Raycaster,
  RingGeometry,
  Scene,
  SphereGeometry,
  SpotLight,
  Spherical,
  SRGBColorSpace,
  Texture,
  TextureLoader,
  Vector2,
  Vector3,
  WebGLRenderer,
  type Object3D,
} from 'three'
import { OrbitControls } from 'three/examples/jsm/controls/OrbitControls.js'
import { RoomEnvironment } from 'three/examples/jsm/environments/RoomEnvironment.js'
import { TransformControls } from 'three/examples/jsm/controls/TransformControls.js'
import type {
  DirectorAssetRef,
  DirectorCameraShot,
  DirectorObject,
  DirectorProject,
  DirectorSceneLight,
  DirectorTimeline,
  SceneSettings,
} from '../schema/directorProject'
import {
  DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT,
  getCameraViewSnapshotFromShot,
} from '../schema/cameraGeometry'
import { sampleCameraAtTime, sampleObjectAtTime } from '../schema/timeline'
import { isCameraFocusableObject } from '../schema/cameraTarget'
import {
  getCrowdAnchorTransform,
  useDirectorStore,
  type CameraShotSnapshot,
} from '../store/directorStore'
import { getGroundedLabelY } from '../runtime/mannequin/bodyTypes'
import { getUE4GroundedLabelY } from '../runtime/ue4Mannequin/ue4MannequinRig'
import { createUE4Mannequin, type UE4MannequinInstance } from '../runtime/ue4Mannequin/ue4ModelFactory'
import { sampleDirectorMotion } from '../runtime/ue4Mannequin/directorMotionPlayback'
import { createProceduralMannequin, disposeObject } from '../runtime/mannequin/characterFactory'
import { createGeometryPrimitive, createPartModel, loadImportedModel } from './modelFactory'
import { ModelSculpt } from './modelSculpt'
import { getEffectiveGroundOpacity, getPanoramaRotationRadians } from './panoramaMath'
import {
  getViewportCameraBodyWireframeLines,
  getViewportCameraFrustumLines,
  getViewportCameraHitArea,
  getViewportCameraLabelY,
  getViewportCameraQuaternion,
  polylinesToSegments,
  VIEWPORT_CAMERA_LINE,
  VIEWPORT_CAMERA_LINE_OPACITY,
} from './cameraRig'
import {
  fitFrameWithinViewport,
  getViewportAspectFrameRect,
  type ViewportSafeAreaInsets,
} from './viewportAspectFrame'
import { setViewportCaptureHandler, clearViewportCaptureHandler } from '../io/captureBridge'
import { setCameraPreviewHandler, clearCameraPreviewHandler } from '../io/cameraPreviewBridge'
import {
  clearViewportVideoRecordHandler,
  setViewportVideoRecordHandler,
  type ViewportVideoRecordRequest,
  type ViewportVideoRecordResult,
} from '../io/videoExportBridge'
import { buildScreenshotMeta, type ScreenshotResult } from '../io/screenshotExport'
import { createPrevisRecorder } from '../io/previsVideo'

const HIDE_FROM_VIEWPORT_CAPTURE_KEY = 'hideFromViewportCapture'
const VIEWPORT_GRID_ELEVATION = 0.002

interface CharacterState {
  instance?: UE4MannequinInstance
  procedural?: Group
  material?: MeshStandardMaterial
  stateKey?: string
}

interface ObjectNode {
  id: string
  key: string
  group: Group
  visual: Group
  labelEl: HTMLDivElement
  labelY: number
  token: number
  character?: CharacterState
  asset?: DirectorAssetRef
  sculpt?: ModelSculpt
  sculptKey?: string
}

interface CameraNode {
  id: string
  group: Group
  labelEl: HTMLDivElement
  labelY: number
  linkedObjectId: string | null
}

/**
 * 直接拖拽视口里的人物本体（不是拖 TransformControls 手柄）。
 *
 * 很多人第一反应是按住人物拖，而不是先找红绿蓝箭头。这里补上这条路径：
 * 移动模式按屏幕平面拖动，旋转模式左右拖，缩放模式上下拖。
 */
interface DirectObjectDrag {
  pointerId: number
  kind: 'object' | 'crowd'
  id: string
  mode: 'translate' | 'rotate' | 'scale'
  startX: number
  startY: number
  startPosition: [number, number, number]
  startRotation: [number, number, number]
  startScale: [number, number, number]
  startHit: Vector3
  plane: Plane
  moved: boolean
}

export interface DirectorStageOptions {
  canvas: HTMLCanvasElement
  labelLayer: HTMLElement
  hostElement: HTMLElement
  getBottomPadding: () => number
  getSafeAreaInsets: () => ViewportSafeAreaInsets
  onCameraSnapshot?: (snapshot: CameraShotSnapshot) => void
  onPanoramaError?: (error: boolean) => void
}

function snapshotFromCamera(camera: PerspectiveCamera, target: Vector3): CameraShotSnapshot {
  return {
    fov: camera.fov,
    position: [camera.position.x, camera.position.y, camera.position.z],
    target: [target.x, target.y, target.z],
  }
}

function areSnapshotsClose(a: CameraShotSnapshot, b: CameraShotSnapshot) {
  const tupleClose = (left: [number, number, number], right: [number, number, number]) =>
    left.every((value, index) => Math.abs(value - right[index]!) < 0.00001)
  return (
    Math.abs(a.fov - b.fov) < 0.00001 &&
    tupleClose(a.position, b.position) &&
    tupleClose(a.target, b.target)
  )
}

export class DirectorStage {
  readonly scene = new Scene()
  readonly camera: PerspectiveCamera
  readonly renderer: WebGLRenderer
  readonly orbit: OrbitControls
  private readonly transformControls: TransformControls
  private readonly transformHelper: Object3D
  private readonly stageRoot = new Group()
  private readonly objectRoot = new Group()
  private readonly cameraRoot = new Group()
  private readonly crowdProxy = new Group()
  private readonly sceneLightRoot = new Group()
  private readonly raycaster = new Raycaster()
  private readonly pointer = new Vector2()
  private readonly clock = { last: performance.now() }
  private readonly objectNodes = new Map<string, ObjectNode>()
  private readonly cameraNodes = new Map<string, CameraNode>()
  private readonly disposables: Array<() => void> = []
  private groundMesh: Mesh<PlaneGeometry, MeshBasicMaterial> | null = null
  private gridHelper: Object3D | null = null
  private ambientLight: AmbientLight | null = null
  private sunLight: DirectionalLight | null = null
  private sceneLightKey = ''
  private panoramaMesh: Mesh | null = null
  private panoramaRadius = 0
  private panoramaTexture: Texture | null = null
  private panoramaUrl = ''
  private panoramaLoadId = 0
  private panoramaProjection: 'equirectangular' | 'backdrop' = 'equirectangular'
  private rafId = 0
  private resizeObserver: ResizeObserver | null = null
  private dirty = true
  private structureKey = ''
  private directorSnapshot: CameraShotSnapshot = { ...DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT }
  private lastViewMode: 'director' | 'camera' = 'director'
  private drag: { x: number; y: number; button: number } | null = null
  private cameraDrag:
    | {
        pointerId: number
        startX: number
        startY: number
        cameraId: string
        position: [number, number, number]
        target: [number, number, number]
        fov: number
      }
    | null = null
  private gizmoPointerActive = false
  private directDrag: DirectObjectDrag | null = null
  private pathPreviewGroup: Group | null = null
  private pathPreviewKey = ''
  private recording = false
  private renderingPaused = false
  private attached:
    | { kind: 'object' | 'camera' | 'crowd'; id: string; group: Group }
    | null = null
  private disposed = false

  constructor(private readonly options: DirectorStageOptions) {
    this.renderer = new WebGLRenderer({
      canvas: options.canvas,
      antialias: true,
      preserveDrawingBuffer: true,
    })
    this.renderer.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2))
    this.renderer.outputColorSpace = SRGBColorSpace
    this.renderer.toneMapping = ACESFilmicToneMapping
    this.renderer.toneMappingExposure = 1

    this.camera = new PerspectiveCamera(
      DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT.fov,
      1,
      0.05,
      2000,
    )
    this.camera.position.set(...DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT.position)
    this.camera.lookAt(...DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT.target)

    this.scene.add(this.stageRoot)
    this.stageRoot.add(this.objectRoot)
    this.stageRoot.add(this.cameraRoot)
    this.stageRoot.add(this.crowdProxy)
    this.stageRoot.add(this.sceneLightRoot)
    this.crowdProxy.userData[HIDE_FROM_VIEWPORT_CAPTURE_KEY] = true

    // 金属和玻璃需要环境反射才不是一团黑。用中性室内环境做低强度 IBL，
    // 只补反射，不抢主光和环境光的亮度。
    const pmrem = new PMREMGenerator(this.renderer)
    this.scene.environment = pmrem.fromScene(new RoomEnvironment(), 0.04).texture
    this.scene.environmentIntensity = 0.3
    pmrem.dispose()

    this.ambientLight = new AmbientLight('#ffffff', 1.15)
    this.scene.add(this.ambientLight)
    this.sunLight = new DirectionalLight('#ffffff', 1.2)
    this.sunLight.position.set(8, 10, 6)
    this.scene.add(this.sunLight)

    this.scene.background = new Color('#000000')
    this.groundMesh = new Mesh(
      new PlaneGeometry(200, 200),
      new MeshBasicMaterial({
        color: '#303640',
        transparent: true,
        opacity: 0.4,
        polygonOffset: true,
        polygonOffsetFactor: 1,
        polygonOffsetUnits: 1,
      }),
    )
    this.groundMesh.rotation.x = -Math.PI / 2
    this.stageRoot.add(this.groundMesh)

    this.gridHelper = this.createGrid()
    this.scene.add(this.gridHelper)

    this.orbit = new OrbitControls(this.camera, options.canvas)
    this.orbit.enableDamping = true
    this.orbit.dampingFactor = 0.08
    this.orbit.target.set(...DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT.target)
    this.orbit.update()
    this.orbit.addEventListener('change', this.handleOrbitChange)
    this.orbit.addEventListener('start', () => this.options.onCameraSnapshot?.(this.getSnapshot()))

    this.transformControls = new TransformControls(this.camera, options.canvas)
    this.transformHelper = this.transformControls.getHelper()
    this.transformHelper.userData[HIDE_FROM_VIEWPORT_CAPTURE_KEY] = true
    this.scene.add(this.transformHelper)
    this.transformControls.addEventListener('dragging-changed', this.handleTransformDraggingChanged)
    this.transformControls.addEventListener('objectChange', this.handleTransformObjectChange)
    this.transformControls.addEventListener('mouseDown', () => useDirectorStore.getState().beginUndoBatch())
    this.transformControls.addEventListener('mouseUp', () => useDirectorStore.getState().endUndoBatch())

    this.installPointerEvents()
    this.installResizeObserver()
    setViewportCaptureHandler((request) => this.capture(request))
    setViewportVideoRecordHandler((request) => this.recordTimelineVideo(request))
    setCameraPreviewHandler((cameraId) => this.captureCameraPreview(cameraId))
    this.rafId = requestAnimationFrame(this.tick)
  }

  markDirty() {
    this.dirty = true
  }

  

  getSnapshot(): CameraShotSnapshot {
    const state = useDirectorStore.getState()
    if (state.viewMode === 'camera') {
      const active = state.project.cameras.find((camera) => camera.id === state.project.activeCameraId)
      if (active) {
        const sampled = sampleCameraAtTime(active, state.project.timeline, state.timelineTime)
        return getCameraViewSnapshotFromShot(sampled)
      }
    }
    return snapshotFromCamera(this.camera, this.orbit.target)
  }

  applyDirectorSnapshot(snapshot: CameraShotSnapshot) {
    this.camera.fov = snapshot.fov
    this.camera.position.set(...snapshot.position)
    this.camera.lookAt(...snapshot.target)
    this.camera.updateProjectionMatrix()
    this.orbit.target.set(...snapshot.target)
    this.orbit.update()
    this.directorSnapshot = { ...snapshot }
    this.options.onCameraSnapshot?.({ ...snapshot })
  }

  focusCamera(cameraId: string) {
    const state = useDirectorStore.getState()
    const camera = state.project.cameras.find((item) => item.id === cameraId)
    if (!camera) return
    const sampled = sampleCameraAtTime(camera, state.project.timeline, state.timelineTime)
    this.applyDirectorSnapshot(getCameraViewSnapshotFromShot(sampled))
  }

  focusModel(id: string) {
    if (this.recording) return
    useDirectorStore.getState().setViewMode('director')
    this.sync(performance.now(), 0)
    const node = this.objectNodes.get(id)
    if (!node?.group.visible) return
    const bounds = new Box3().setFromObject(node.visual)
    if (bounds.isEmpty()) return
    const target = bounds.getCenter(new Vector3())
    const size = bounds.getSize(new Vector3())
    const view = this.camera.position.clone().sub(this.orbit.target).normalize()
    const distance = size.length() / (2 * Math.tan(this.camera.fov * Math.PI / 360) * Math.min(1, this.camera.aspect)) * 1.38
    this.applyDirectorSnapshot({
      fov: this.camera.fov,
      position: target.clone().addScaledVector(view, Math.max(0.25, distance)).toArray(),
      target: target.toArray(),
    })
  }

  dispose() {
    if (this.disposed) return
    this.disposed = true
    cancelAnimationFrame(this.rafId)
    clearViewportCaptureHandler()
    clearViewportVideoRecordHandler()
    clearCameraPreviewHandler()
    this.resizeObserver?.disconnect()
    this.transformControls.detach()
    this.transformControls.dispose()
    this.clearPathPreview()
    this.orbit.dispose()
    this.disposables.forEach((dispose) => dispose())
    this.disposables.length = 0
    for (const node of this.objectNodes.values()) {
      this.removeObjectNode(node)
    }
    for (const node of this.cameraNodes.values()) node.labelEl.remove()
    this.objectNodes.clear()
    this.cameraNodes.clear()
    this.panoramaTexture?.dispose()
    this.groundMesh?.geometry.dispose()
    ;(this.groundMesh?.material as MeshBasicMaterial | undefined)?.dispose()
    if (this.gridHelper) {
      const grid = this.gridHelper as Mesh
      grid.geometry?.dispose()
      const material = grid.material as MeshBasicMaterial | MeshBasicMaterial[] | undefined
      if (Array.isArray(material)) material.forEach((item) => item.dispose())
      else material?.dispose()
    }
    if (this.panoramaMesh) {
      this.panoramaMesh.geometry.dispose()
      ;(this.panoramaMesh.material as MeshBasicMaterial).dispose()
    }
    this.scene.environment?.dispose()
    this.scene.environment = null
    this.renderer.dispose()
  }

  private tick = (now: number) => {
    if (this.disposed) return
    if (this.renderingPaused) {
      this.clock.last = now
      this.rafId = requestAnimationFrame(this.tick)
      return
    }
    const delta = Math.min(0.1, Math.max(0, (now - this.clock.last) / 1000))
    this.clock.last = now
    try {
      this.sync(now, delta)
      this.renderer.render(this.scene, this.camera)
    } catch (error) {
      console.error('[director3d] render failed', error)
    }
    this.rafId = requestAnimationFrame(this.tick)
  }

  private sync(now: number, _delta: number) {
    const state = useDirectorStore.getState()
    if (this.dirty) {
      this.dirty = false
      this.syncStructure(state)
    }
    this.updateEnvironment(state)
    this.updateCameraMode(state, now)
    this.updateObjects(state)
    this.updateCameraRigs(state)
    this.updateSelection(state)
    this.updatePathPreview(state)
    this.stageRoot.updateMatrixWorld(true)
    this.updateLabels(state)
    if (state.viewMode === 'director') this.orbit.update()
    if (state.viewMode === 'director' && state.timelinePlaying) {
      this.options.onCameraSnapshot?.(this.getSnapshot())
    }
  }

  private syncStructure(state: ReturnType<typeof useDirectorStore.getState>) {
    const project = state.project
    const structureKey = JSON.stringify({
      objects: project.objects
        .filter((item) => item.kind !== 'camera')
        .map((item) => [
          item.id,
          item.kind,
          item.assetRefId,
          item.assetRefId ? project.assets.find((asset) => asset.id === item.assetRefId)?.url : '',
          item.geometryType,
          item.modelParts,
          item.modelSize,
          item.characterLook,
          item.bodyType,
          item.characterRig?.rigType,
          item.crowdId,
        ]),
      cameras: project.cameras.map((item) => [item.id, item.targetObjectId, item.name]),
      panorama: [
        project.panoramaAssetId,
        project.assets.find((asset) => asset.id === project.panoramaAssetId)?.url,
        project.assets.find((asset) => asset.id === project.panoramaAssetId)?.projectionMode,
      ],
    })
    if (structureKey === this.structureKey) return
    this.structureKey = structureKey

    const wantedObjects = project.objects.filter((item) => item.kind !== 'camera')
    const keepObjectIds = new Set(wantedObjects.map((item) => item.id))

    for (const [id, node] of this.objectNodes) {
      if (keepObjectIds.has(id)) continue
      this.removeObjectNode(node)
      this.objectNodes.delete(id)
    }

    for (const object of wantedObjects) {
      const key = this.objectStructureKey(object, project.assets)
      const existing = this.objectNodes.get(object.id)
      if (existing && existing.key === key) continue
      if (existing) {
        this.removeObjectNode(existing)
      }
      this.objectNodes.set(object.id, this.createObjectNode(object, project.assets))
    }

    const wantedCameraIds = new Set(project.cameras.map((item) => item.id))
    for (const [id, node] of this.cameraNodes) {
      if (wantedCameraIds.has(id)) continue
      node.labelEl.remove()
      node.group.removeFromParent()
      this.cameraNodes.delete(id)
    }
    for (const camera of project.cameras) {
      if (this.cameraNodes.has(camera.id)) continue
      this.cameraNodes.set(camera.id, this.createCameraNode(camera, project))
    }
  }

  private removeObjectNode(node: ObjectNode) {
    node.token += 1
    node.labelEl.remove()
    node.sculpt?.restore()
    disposeObject(node.group)
    node.group.removeFromParent()
  }

  private objectStructureKey(object: DirectorObject, assets: DirectorAssetRef[]) {
    const asset = object.assetRefId ? assets.find((item) => item.id === object.assetRefId) : undefined
    return [
      object.kind,
      object.assetRefId,
      asset?.url,
      asset?.fileName,
      object.geometryType,
      JSON.stringify(object.modelParts ?? []),
      object.modelSize?.join(','),
      JSON.stringify(object.characterLook ?? null),
      object.bodyType,
      object.characterRig?.rigType,
      object.crowdId,
    ].join('|')
  }

  private createObjectNode(object: DirectorObject, assets: DirectorAssetRef[]): ObjectNode {
    const group = new Group()
    group.name = object.id
    group.userData.pickId = object.id
    const visual = new Group()
    group.add(visual)
    const labelEl = document.createElement('div')
    labelEl.className = 'role-label'
    labelEl.style.position = 'absolute'
    labelEl.style.left = '0'
    labelEl.style.top = '0'
    labelEl.style.pointerEvents = 'none'
    labelEl.style.willChange = 'transform'
    labelEl.style.display = 'none'
    this.options.labelLayer.append(labelEl)
    this.objectRoot.add(group)

    const node: ObjectNode = {
      id: object.id,
      key: this.objectStructureKey(object, assets),
      group,
      visual,
      labelEl,
      labelY: 1.25,
      token: 0,
      asset: object.assetRefId ? assets.find((item) => item.id === object.assetRefId) : undefined,
    }

    if (object.modelParts?.length) {
      const model = createPartModel(object.modelParts, object.modelSize)
      node.labelY = new Box3().setFromObject(model).max.y + 0.12
      visual.add(model)
      return node
    }

    if (node.asset?.sourceType === 'model' && !object.characterLook) {
      const token = ++node.token
      void loadImportedModel(node.asset.fileName, node.asset.url)
        .then((loaded) => {
          if (token !== node.token || this.disposed) {
            if (loaded) disposeObject(loaded)
            return
          }
          if (loaded) {
            visual.add(loaded)
            node.sculpt = undefined
            node.sculptKey = undefined
          }
        })
        .catch((error) => console.warn('[director3d] imported model load failed', error))
      return node
    }

    if (object.kind === 'character') {
      node.labelY = object.characterLook ? 1.86 :
        object.characterRig?.rigType === 'ue4-mannequin'
          ? getUE4GroundedLabelY(object.bodyType)
          : getGroundedLabelY(object.bodyType)
      this.loadCharacterVisual(node, object)
      return node
    }

    if (object.kind === 'prop' && object.geometryType) {
      const mesh = createGeometryPrimitive(object.geometryType, object.color ?? '#d7e7ff')
      visual.add(mesh)
    }

    return node
  }

  private loadCharacterVisual(node: ObjectNode, object: DirectorObject) {
    const token = ++node.token
    if (object.characterLook || object.characterRig?.rigType !== 'ue4-mannequin') {
      const procedural = createProceduralMannequin(
        object.bodyType,
        object.color ?? '#4F8EF7',
        object.characterRig,
        object.characterLook,
      )
      node.character = { procedural }
      node.visual.add(procedural)
      return
    }

    void createUE4Mannequin(object.bodyType, object.color ?? '#F3F5F7', object.characterRig)
      .then((instance) => {
        if (token !== node.token || this.disposed) {
          instance.dispose()
          return
        }
        node.visual.clear()
        node.visual.add(instance.group)
        node.character = { instance }
        node.labelY = instance.labelAnchorY
        node.sculpt = undefined
        node.sculptKey = undefined
      })
      .catch((error) => {
        console.warn('[director3d] UE4 mannequin load failed, fallback to primitives', error)
        if (token !== node.token || this.disposed) return
        node.visual.clear()
        const procedural = createProceduralMannequin(
          object.bodyType,
          object.color ?? '#4F8EF7',
          object.characterRig,
        )
        node.character = { procedural }
        node.visual.add(procedural)
        node.sculpt = undefined
        node.sculptKey = undefined
      })
  }

  private createCameraNode(camera: DirectorCameraShot, project: DirectorProject): CameraNode {
    const group = new Group()
    group.name = camera.id
    group.userData[HIDE_FROM_VIEWPORT_CAPTURE_KEY] = true
    const bodyLines = getViewportCameraBodyWireframeLines()
    const frustumLines = getViewportCameraFrustumLines(camera)
    const allPolylines = [...bodyLines.map((line) => line.points), ...frustumLines]
    const geometry = new BufferGeometry()
    geometry.setAttribute('position', new Float32BufferAttribute(polylinesToSegments(allPolylines), 3))
    const lines = new LineSegments(
      geometry,
      new LineBasicMaterial({
        color: VIEWPORT_CAMERA_LINE,
        transparent: true,
        opacity: VIEWPORT_CAMERA_LINE_OPACITY,
      }),
    )
    group.add(lines)

    const hitArea = getViewportCameraHitArea()
    const hitMesh = new Mesh(
      new BoxGeometry(...hitArea.args),
      new MeshBasicMaterial({ transparent: true, opacity: 0, depthWrite: false }),
    )
    hitMesh.position.set(...hitArea.position)
    hitMesh.userData.pickCameraId = camera.id
    group.add(hitMesh)

    const linkedObjectId =
      project.objects.find((item) => item.kind === 'camera' && item.linkedCameraId === camera.id)?.id ?? null
    const labelEl = document.createElement('div')
    labelEl.className = 'role-label'
    labelEl.style.position = 'absolute'
    labelEl.style.left = '0'
    labelEl.style.top = '0'
    labelEl.style.pointerEvents = 'none'
    labelEl.style.willChange = 'transform'
    labelEl.style.display = 'none'
    this.options.labelLayer.append(labelEl)
    this.cameraRoot.add(group)

    return {
      id: camera.id,
      group,
      labelEl,
      labelY: getViewportCameraLabelY(),
      linkedObjectId,
    }
  }

  private updateEnvironment(state: ReturnType<typeof useDirectorStore.getState>) {
    const sceneSettings = state.project.scene
    this.stageRoot.position.set(...sceneSettings.position)
    this.stageRoot.rotation.set(...sceneSettings.rotation)
    this.stageRoot.scale.setScalar(sceneSettings.scale)

    // 灯光强度可以按场景（尤其夜景）调低，灯光本身由 AI 识图或场景面板生成。
    this.renderer.toneMappingExposure = Math.min(3, Math.max(0.2, sceneSettings.exposure ?? 1))
    if (this.ambientLight) {
      this.ambientLight.intensity = Math.min(3, Math.max(0, sceneSettings.ambientIntensity ?? 1.15))
    }
    if (this.sunLight) {
      this.sunLight.intensity = Math.min(5, Math.max(0, sceneSettings.sunIntensity ?? 1.2))
    }
    this.applySceneLights(sceneSettings.lights ?? [])

    const panoramaAsset = state.project.assets.find((item) => item.id === state.project.panoramaAssetId)
    const panoramaUrl = panoramaAsset ? `${panoramaAsset.url}\n${panoramaAsset.fallbackUrl ?? ''}\n${panoramaAsset.projectionMode ?? ''}` : ''
    if (panoramaUrl !== this.panoramaUrl) {
      this.panoramaUrl = panoramaUrl
      const loadId = ++this.panoramaLoadId
      this.panoramaTexture?.dispose()
      this.panoramaTexture = null
      this.options.onPanoramaError?.(false)
      if (panoramaAsset?.url) {
        void this.loadPanorama(panoramaAsset, loadId)
      }
    }

    this.applyPanorama(sceneSettings, panoramaAsset)
    const hasPanorama = Boolean(panoramaAsset)
    if (this.groundMesh) {
      this.groundMesh.visible = sceneSettings.showGround
      this.groundMesh.position.y = sceneSettings.groundHeight
      this.groundMesh.material.opacity = getEffectiveGroundOpacity(
        sceneSettings.groundOpacity,
        hasPanorama,
      )
    }
    if (this.gridHelper) {
      this.gridHelper.visible = true
      this.gridHelper.position.y = sceneSettings.groundHeight + VIEWPORT_GRID_ELEVATION
    }
  }

  /**
 * 按场景数据重建自定义灯光。
 *
 * 灯光挂在 stageRoot 上，和物件共用场景坐标；重建按 JSON 做脏检查，
 * 避免每帧都销毁重加。
 */
private applySceneLights(lights: DirectorSceneLight[]) {
    const capped = lights.slice(0, 8)
    const key = JSON.stringify(capped)
    if (key === this.sceneLightKey) return
    this.sceneLightKey = key

    for (const child of [...this.sceneLightRoot.children]) {
      child.removeFromParent()
      const disposable = child as Object3D & { dispose?: () => void }
      disposable.dispose?.()
    }

    for (const item of capped) {
      if (!item || typeof item !== 'object') continue
      const color = /^#[\da-f]{6}$/i.test(item.color ?? '') ? item.color : '#ffffff'
      const intensity = Number.isFinite(item.intensity) ? Math.max(0, item.intensity) : 1
      const position: [number, number, number] = Array.isArray(item.position) && item.position.length === 3
        ? [Number(item.position[0]) || 0, Number(item.position[1]) || 0, Number(item.position[2]) || 0]
        : [0, 2, 0]
      let light: AmbientLight | DirectionalLight | PointLight | SpotLight

      if (item.type === 'ambient') {
        light = new AmbientLight(color, intensity)
      } else if (item.type === 'directional') {
        const directional = new DirectionalLight(color, intensity)
        directional.position.set(...position)
        const target = item.target ?? [0, 1, 0]
        directional.target.position.set(target[0], target[1], target[2])
        this.sceneLightRoot.add(directional.target)
        light = directional
      } else if (item.type === 'spot') {
        const angle = Math.min(90, Math.max(1, item.angle ?? 45)) * Math.PI / 180
        const spot = new SpotLight(
          color,
          intensity,
          Math.max(0, item.distance ?? 0),
          angle,
          Math.min(1, Math.max(0, item.penumbra ?? 0.3)),
        )
        spot.position.set(...position)
        const target = item.target ?? [0, 1, 0]
        spot.target.position.set(target[0], target[1], target[2])
        this.sceneLightRoot.add(spot.target)
        light = spot
      } else {
        light = new PointLight(color, intensity, Math.max(0, item.distance ?? 0))
        light.position.set(...position)
      }

      light.name = item.name || item.id || 'scene-light'
      this.sceneLightRoot.add(light)
    }
  }

  private async loadPanorama(asset: DirectorAssetRef, loadId: number) {
    try {
      const loader = new TextureLoader()
      const texture = await loader.loadAsync(asset.url).catch((error) => {
        if (!asset.fallbackUrl || asset.fallbackUrl === asset.url || loadId !== this.panoramaLoadId) throw error
        return loader.loadAsync(asset.fallbackUrl)
      })
      if (this.disposed || loadId !== this.panoramaLoadId) {
        texture.dispose()
        return
      }
      const ratio = Number(texture.image?.width) / Math.max(1, Number(texture.image?.height))
      this.panoramaProjection = asset.projectionMode === 'auto'
        ? (Math.abs(ratio - 2) < 0.05 ? 'equirectangular' : 'backdrop')
        : asset.projectionMode ?? 'equirectangular'
      this.panoramaTexture = texture
      this.configurePanoramaTexture(texture, this.panoramaProjection)
    } catch {
      if (!this.disposed && loadId === this.panoramaLoadId) this.options.onPanoramaError?.(true)
    }
  }

  private configurePanoramaTexture(texture: Texture, projectionMode = 'equirectangular') {
    texture.colorSpace = SRGBColorSpace
    if (projectionMode === 'equirectangular') {
      texture.mapping = EquirectangularReflectionMapping
      texture.repeat.set(1, 1)
      texture.offset.set(0, 0)
    } else {
      texture.wrapS = ClampToEdgeWrapping
      texture.wrapT = ClampToEdgeWrapping
      texture.minFilter = LinearFilter
      texture.magFilter = LinearFilter
      texture.repeat.set(-1, 1)
      texture.offset.set(1, 0)
    }
    texture.needsUpdate = true
  }

  private applyPanorama(sceneSettings: SceneSettings, panoramaAsset?: DirectorAssetRef) {
    const rotationY = getPanoramaRotationRadians(sceneSettings.panoramaYaw)
    if (panoramaAsset && this.panoramaTexture && this.panoramaProjection !== 'backdrop') {
      this.scene.background = this.panoramaTexture
      this.scene.backgroundRotation.set(0, rotationY, 0)
      this.scene.backgroundBlurriness = 0
      this.scene.backgroundIntensity = 1
    } else {
      if (this.scene.background instanceof Color) this.scene.background.set(sceneSettings.backgroundColor)
      else this.scene.background = new Color(sceneSettings.backgroundColor)
      this.scene.backgroundRotation.set(0, 0, 0)
    }

    if (panoramaAsset && this.panoramaTexture && this.panoramaProjection === 'backdrop') {
      const radius = Math.max(10, sceneSettings.panoramaRadius)
      if (!this.panoramaMesh) {
        this.panoramaMesh = new Mesh(
          new SphereGeometry(radius, 96, 64),
          new MeshBasicMaterial({
            map: this.panoramaTexture,
            side: BackSide,
            depthWrite: false,
            toneMapped: false,
          }),
        )
        this.panoramaMesh.renderOrder = -1000
        this.panoramaRadius = radius
        this.scene.add(this.panoramaMesh)
      } else if (this.panoramaRadius !== radius) {
        this.panoramaMesh.geometry.dispose()
        this.panoramaMesh.geometry = new SphereGeometry(radius, 96, 64)
        this.panoramaRadius = radius
      }
      this.panoramaMesh.visible = true
      this.panoramaMesh.rotation.y = rotationY
      const material = this.panoramaMesh.material as MeshBasicMaterial
      if (material.map !== this.panoramaTexture) {
        material.map = this.panoramaTexture
        material.needsUpdate = true
      }
    } else if (this.panoramaMesh) {
      this.panoramaMesh.visible = false
    }
  }

  private updateCameraMode(state: ReturnType<typeof useDirectorStore.getState>, _now: number) {
    if (this.lastViewMode !== state.viewMode) {
      this.lastViewMode = state.viewMode
      if (state.viewMode === 'director') {
        this.applyDirectorSnapshot(this.directorSnapshot)
      }
    }

    if (state.viewMode === 'camera') {
      this.orbit.enabled = false
      const active = state.project.cameras.find((camera) => camera.id === state.project.activeCameraId)
      if (active) {
        const sampled = sampleCameraAtTime(active, state.project.timeline, state.timelineTime)
        const view = getCameraViewSnapshotFromShot(sampled)
        this.camera.fov = view.fov
        this.camera.position.set(...view.position)
        this.camera.lookAt(...view.target)
        this.camera.updateProjectionMatrix()
      }
    } else {
      this.orbit.enabled =
        !this.transformControls.dragging &&
        !this.gizmoPointerActive &&
        !state.pathToolActive
      this.camera.fov = this.directorSnapshot.fov
      this.camera.updateProjectionMatrix()
    }
  }

  private updateObjects(
    state: ReturnType<typeof useDirectorStore.getState>,
    time = state.timelineTime,
  ) {
    const timeline = state.project.timeline
    for (const object of state.project.objects) {
      if (object.kind === 'camera') continue
      const node = this.objectNodes.get(object.id)
      if (!node) continue
      const sampled = sampleObjectAtTime(object, timeline, time)
      node.group.position.set(...sampled.transform.position)
      node.group.rotation.set(...sampled.transform.rotation)
      node.group.scale.set(...sampled.transform.scale)
      node.group.visible = sampled.visible

      if (sampled.kind === 'character' && node.character) {
        const nextKey = `${sampled.bodyType ?? ''}|${sampled.color ?? ''}|${JSON.stringify(sampled.characterRig?.controls ?? {})}`
        if (node.character.instance || node.character.stateKey !== nextKey) {
          node.character.stateKey = nextKey
          if (node.character.instance) {
            node.character.instance.update(
              sampled.bodyType,
              sampled.color ?? '#F3F5F7',
              sampled.characterRig,
              sampleDirectorMotion(object, timeline, time),
            )
            node.labelY = node.character.instance.labelAnchorY
          } else if (node.character.procedural) {
            node.sculpt?.restore()
            node.sculpt = undefined
            node.sculptKey = undefined
            node.visual.remove(node.character.procedural)
            disposeObject(node.character.procedural)
            node.character.procedural = createProceduralMannequin(
              sampled.bodyType,
              sampled.color ?? '#4F8EF7',
              sampled.characterRig,
              sampled.characterLook,
            )
            node.visual.add(node.character.procedural)
            node.labelY = sampled.characterLook ? 1.86 :
              sampled.characterRig?.rigType === 'ue4-mannequin'
                ? getUE4GroundedLabelY(sampled.bodyType)
                : getGroundedLabelY(sampled.bodyType)
          }
        }
      } else if (sampled.kind === 'prop' && sampled.geometryType && !sampled.assetRefId && !sampled.modelParts?.length) {
        node.visual.traverse((child) => {
          const mesh = child as Mesh
          if (mesh.isMesh && mesh.material instanceof MeshStandardMaterial) {
            mesh.material.color.set(sampled.color ?? '#d7e7ff')
          }
        })
      }
      if (sampled.sculpt && Object.values(sampled.sculpt).some(value => value !== 0)) {
        const key = JSON.stringify(sampled.sculpt)
        if (node.sculptKey !== key && node.visual.children.length) {
          node.sculpt ??= new ModelSculpt(node.visual)
          node.sculpt.apply(sampled.sculpt)
          node.sculptKey = key
        }
      } else if (node.sculpt) {
        node.sculpt.restore()
        node.sculpt = undefined
        node.sculptKey = undefined
      }
    }
  }

  private updateCameraRigs(
    state: ReturnType<typeof useDirectorStore.getState>,
    time = state.timelineTime,
  ) {
    const timeline = state.project.timeline
    for (const camera of state.project.cameras) {
      const node = this.cameraNodes.get(camera.id)
      if (!node) continue
      const sampled = sampleCameraAtTime(camera, timeline, time)
      const linked = node.linkedObjectId
        ? state.project.objects.find((item) => item.id === node.linkedObjectId)
        : undefined
      node.group.position.set(...sampled.transform.position)
      node.group.quaternion.copy(
        getViewportCameraQuaternion(sampled.transform.position, sampled.target),
      )
      node.group.scale.set(...(linked?.transform.scale ?? [1, 1, 1]))
      node.group.visible = state.viewMode === 'director' && (linked?.visible ?? true)
    }
  }

  private updateSelection(state: ReturnType<typeof useDirectorStore.getState>) {
    let next: { kind: 'object' | 'camera' | 'crowd'; id: string; group: Group } | null = null
    let locked = false

    if (state.selectedCrowdId) {
      const anchor = getCrowdAnchorTransform(state.project.objects, state.selectedCrowdId)
      if (anchor) {
        this.crowdProxy.position.set(...anchor.position)
        this.crowdProxy.rotation.set(...anchor.rotation)
        this.crowdProxy.scale.set(...anchor.scale)
        const members = state.project.objects.filter((item) => item.crowdId === state.selectedCrowdId)
        locked = members.some((item) => item.locked)
        next = { kind: 'crowd', id: state.selectedCrowdId, group: this.crowdProxy }
      }
    } else if (state.selectedObjectId) {
      const object = state.project.objects.find((item) => item.id === state.selectedObjectId)
      if (object) {
        locked = object.locked
        if (object.kind === 'camera' && object.linkedCameraId) {
          const cameraNode = this.cameraNodes.get(object.linkedCameraId)
          if (cameraNode) next = { kind: 'camera', id: object.linkedCameraId, group: cameraNode.group }
        } else {
          const node = this.objectNodes.get(object.id)
          if (node) next = { kind: 'object', id: object.id, group: node.group }
        }
      }
    }

    if (
      !next ||
      this.recording ||
      state.pathToolActive ||
      state.timelinePlaying ||
      locked ||
      state.viewMode === 'camera'
    ) {
      if (this.attached) {
        this.transformControls.detach()
        this.attached = null
      }
      this.transformHelper.visible = false
      return
    }

    const changed =
      !this.attached ||
      this.attached.kind !== next.kind ||
      this.attached.id !== next.id ||
      this.attached.group !== next.group
    if (changed) {
      this.transformControls.attach(next.group)
      this.attached = next
    }
    this.transformControls.setMode(state.transformMode)
    this.transformControls.translationSnap = state.project.scene.snapToGrid ? 1 : null
    this.transformHelper.visible = true
  }

  private updateLabels(state: ReturnType<typeof useDirectorStore.getState>) {
    const show = state.project.scene.showLabels
    const canvasRect = this.options.canvas.getBoundingClientRect()
    const width = canvasRect.width
    const height = canvasRect.height
    const project = (world: Vector3, labelEl: HTMLDivElement, text: string) => {
      if (!show || !width || !height) {
        labelEl.style.display = 'none'
        return
      }
      const projected = world.clone().project(this.camera)
      if (projected.z < -1 || projected.z > 1) {
        labelEl.style.display = 'none'
        return
      }
      const x = (projected.x * 0.5 + 0.5) * width
      const y = (-projected.y * 0.5 + 0.5) * height
      if (x < -100 || y < -50 || x > width + 100 || y > height + 50) {
        labelEl.style.display = 'none'
        return
      }
      if (labelEl.textContent !== text) labelEl.textContent = text
      labelEl.style.display = 'block'
      labelEl.style.transform = `translate(-50%, -50%) translate(${x}px, ${y}px)`
    }

    for (const object of state.project.objects) {
      if (object.kind !== 'character') continue
      const node = this.objectNodes.get(object.id)
      if (!node) continue
      const world = new Vector3(0, node.labelY, 0).applyMatrix4(node.group.matrixWorld)
      project(world, node.labelEl, object.name)
    }

    for (const camera of state.project.cameras) {
      const node = this.cameraNodes.get(camera.id)
      if (!node) continue
      // 机位视角里机位线框本来就会隐藏，名称标签也不该飘在画面上，
      // 否则会让人误以为画面里多了一个物体。
      if (state.viewMode !== 'director') {
        node.labelEl.style.display = 'none'
        continue
      }
      const world = new Vector3(0, node.labelY, 0).applyMatrix4(node.group.matrixWorld)
      project(world, node.labelEl, camera.name)
    }
  }

  private handleOrbitChange = () => {
    const state = useDirectorStore.getState()
    if (state.viewMode !== 'director') return
    const snapshot = snapshotFromCamera(this.camera, this.orbit.target)
    if (!areSnapshotsClose(this.directorSnapshot, snapshot)) {
      this.directorSnapshot = snapshot
      this.options.onCameraSnapshot?.(snapshot)
    }
  }

  private handleTransformDraggingChanged = (event: { value?: unknown }) => {
    const dragging = Boolean(event.value)
    const state = useDirectorStore.getState()
    if (!dragging) this.gizmoPointerActive = false
    this.orbit.enabled = !dragging && !this.gizmoPointerActive && state.viewMode === 'director'
    if (!dragging) this.dirty = true
  }

  /**
   * 播放模式打开，或者这个目标已经有时间轴轨道时，拖拽必须写到「当前秒的关键帧」。
   *
   * 否则 SceneRoot 每帧都会用旧关键帧覆盖拖拽结果，表现就是「人物怎么拖都不动」。
   */
  private shouldWriteTimelineKeyframe(kind: 'object' | 'camera', targetId: string) {
    const state = useDirectorStore.getState()
    if (state.timelineOpen) return true
    return Boolean(
      state.project.timeline?.tracks.some(
        (track) => track.kind === kind && track.targetId === targetId,
      ),
    )
  }

  private handleTransformObjectChange = () => {
    if (!this.attached) return
    const state = useDirectorStore.getState()
    const group = this.attached.group
    const position: [number, number, number] = [group.position.x, group.position.y, group.position.z]
    const rotation: [number, number, number] = [group.rotation.x, group.rotation.y, group.rotation.z]
    const scale: [number, number, number] = [group.scale.x, group.scale.y, group.scale.z]

    if (this.attached.kind === 'crowd') {
      const crowdId = this.attached.id
      const memberIds = state.project.objects
        .filter((item) => item.crowdId === crowdId)
        .map((item) => item.id)
      state.updateCrowdTransform(crowdId, { position, rotation, scale })
      if (memberIds.some((id) => this.shouldWriteTimelineKeyframe('object', id))) {
        memberIds.forEach((id) => useDirectorStore.getState().addTimelineKeyframe('object', id))
      }
      return
    }

    if (this.attached.kind === 'camera') {
      const camera = state.project.cameras.find((item) => item.id === this.attached?.id)
      if (!camera) return
      const forward = new Vector3(0, 0, 1).applyQuaternion(group.quaternion).normalize()
      const currentDistance = new Vector3(...camera.target).distanceTo(group.position)
      const nextTarget = group.position.clone().add(forward.multiplyScalar(Math.max(currentDistance, 0.1)))
      state.updateCamera(camera.id, {
        transform: {
          position,
          rotation,
          scale,
        },
        target: [nextTarget.x, nextTarget.y, nextTarget.z],
      })
      if (this.shouldWriteTimelineKeyframe('camera', camera.id)) {
        useDirectorStore.getState().addTimelineKeyframe('camera', camera.id)
      }
      return
    }

    state.updateObjectTransform(this.attached.id, { position, rotation, scale })
    if (this.shouldWriteTimelineKeyframe('object', this.attached.id)) {
      useDirectorStore.getState().addTimelineKeyframe('object', this.attached.id)
    }
  }

  private setPointerFromEvent(event: PointerEvent) {
    const rect = this.options.canvas.getBoundingClientRect()
    if (!rect.width || !rect.height) return false
    this.pointer.x = ((event.clientX - rect.left) / rect.width) * 2 - 1
    this.pointer.y = -((event.clientY - rect.top) / rect.height) * 2 + 1
    return true
  }

  /** 射线拾取：只返回命中的对象/机位，不改变当前选择。 */
  private findPickAt(event: PointerEvent) {
    if (!this.setPointerFromEvent(event)) return null
    this.raycaster.setFromCamera(this.pointer, this.camera)
    const hits = this.raycaster.intersectObjects(
      [...this.objectRoot.children, ...this.cameraRoot.children],
      true,
    )
    const state = useDirectorStore.getState()
    for (const hit of hits) {
      let cursor: Object3D | null = hit.object
      while (cursor) {
        const pickId = cursor.userData.pickId as string | undefined
        if (pickId) {
          const object = state.project.objects.find((item) => item.id === pickId)
          if (object) return { object, camera: undefined }
        }
        const pickCameraId = cursor.userData.pickCameraId as string | undefined
        if (pickCameraId) {
          const camera = state.project.cameras.find((item) => item.id === pickCameraId)
          const linked = state.project.objects.find(
            (item) => item.kind === 'camera' && item.linkedCameraId === pickCameraId,
          )
          return { object: linked, camera }
        }
        cursor = cursor.parent
      }
    }
    return null
  }

  private intersectPointerPlane(event: PointerEvent, plane: Plane) {
    if (!this.setPointerFromEvent(event)) return null
    this.raycaster.setFromCamera(this.pointer, this.camera)
    const hit = new Vector3()
    return this.raycaster.ray.intersectPlane(plane, hit) ? hit : null
  }

  /**
   * 按下人物本体时直接进入拖拽。
   *
   * 这条路径和 TransformControls 手柄互斥：先判断有没有点中箭头，没点中
   * 才看人物本体。否则拖箭头会被当成拖人物。
   */
  private beginDirectDrag(event: PointerEvent) {
    const state = useDirectorStore.getState()
    if (state.viewMode !== 'director' || state.timelinePlaying || this.recording) return false
    const pick = this.findPickAt(event)
    const object = pick?.object
    if (!object || object.kind === 'camera' || object.locked) return false

    const crowdId = object.kind === 'character' ? object.crowdId : undefined
    if (crowdId) state.selectCrowd(crowdId)
    else state.selectObject(object.id)

    const anchor = crowdId
      ? getCrowdAnchorTransform(state.project.objects, crowdId)
      : object.transform
    if (!anchor) return false
    const planePoint = new Vector3(...anchor.position)
    const normal = this.camera.getWorldDirection(new Vector3()).normalize()
    const plane = new Plane().setFromNormalAndCoplanarPoint(normal, planePoint)
    const hit = this.intersectPointerPlane(event, plane)
    if (!hit) return false

    this.directDrag = {
      pointerId: event.pointerId,
      kind: crowdId ? 'crowd' : 'object',
      id: crowdId ?? object.id,
      mode: state.transformMode,
      startX: event.clientX,
      startY: event.clientY,
      startPosition: [...anchor.position],
      startRotation: [...anchor.rotation],
      startScale: [...anchor.scale],
      startHit: hit,
      plane,
      moved: false,
    }
    this.gizmoPointerActive = true
    this.orbit.enabled = false
    return true
  }

  private moveDirectDrag(event: PointerEvent) {
    const drag = this.directDrag
    if (!drag || event.pointerId !== drag.pointerId) return
    const dx = event.clientX - drag.startX
    const dy = event.clientY - drag.startY
    if (!drag.moved && Math.hypot(dx, dy) < 3) return
    drag.moved = true
    event.preventDefault()

    if (drag.mode === 'translate') {
      const hit = this.intersectPointerPlane(event, drag.plane)
      if (!hit) return
      const delta = hit.sub(drag.startHit)
      this.applyDirectTransform(drag, {
        position: [
          drag.startPosition[0] + delta.x,
          drag.startPosition[1] + delta.y,
          drag.startPosition[2] + delta.z,
        ],
      })
      return
    }

    if (drag.mode === 'rotate') {
      const rotation: [number, number, number] = [...drag.startRotation]
      rotation[1] = drag.startRotation[1] - dx * 0.01
      this.applyDirectTransform(drag, { rotation })
      return
    }

    const factor = Math.min(20, Math.max(0.1, 1 - dy * 0.01))
    this.applyDirectTransform(drag, {
      scale: [
        drag.startScale[0] * factor,
        drag.startScale[1] * factor,
        drag.startScale[2] * factor,
      ],
    })
  }

  private applyDirectTransform(
    drag: DirectObjectDrag,
    transform: {
      position?: [number, number, number]
      rotation?: [number, number, number]
      scale?: [number, number, number]
    },
  ) {
    const state = useDirectorStore.getState()
    if (drag.kind === 'crowd') {
      const memberIds = state.project.objects
        .filter((item) => item.crowdId === drag.id)
        .map((item) => item.id)
      state.updateCrowdTransform(drag.id, transform)
      if (memberIds.some((id) => this.shouldWriteTimelineKeyframe('object', id))) {
        memberIds.forEach((id) => useDirectorStore.getState().addTimelineKeyframe('object', id))
      }
      return
    }

    state.updateObjectTransform(drag.id, transform)
    if (this.shouldWriteTimelineKeyframe('object', drag.id)) {
      useDirectorStore.getState().addTimelineKeyframe('object', drag.id)
    }
  }

  private endDirectDrag() {
    const drag = this.directDrag
    this.directDrag = null
    this.gizmoPointerActive = false
    if (!drag) return false
    if (useDirectorStore.getState().viewMode === 'director') this.orbit.enabled = true
    this.dirty = true
    return drag.moved
  }

  private clearPathPreview() {
    if (!this.pathPreviewGroup) return
    this.pathPreviewGroup.removeFromParent()
    disposeObject(this.pathPreviewGroup)
    this.pathPreviewGroup = null
    this.pathPreviewKey = ''
  }

  private updatePathPreview(state: ReturnType<typeof useDirectorStore.getState>) {
    const draft = state.pathToolActive ? state.pathDraft : null
    if (!draft) {
      this.clearPathPreview()
      return
    }

    const key = `${draft.from.join(',')}|${draft.to.join(',')}`
    if (this.pathPreviewGroup && this.pathPreviewKey === key) return
    this.clearPathPreview()

    const group = new Group()
    group.userData[HIDE_FROM_VIEWPORT_CAPTURE_KEY] = true
    const y = Number(state.project.scene.groundHeight || 0) + 0.012
    const geometry = new BufferGeometry()
    geometry.setAttribute(
      'position',
      new Float32BufferAttribute(
        [
          draft.from[0],
          y,
          draft.from[2],
          draft.to[0],
          y,
          draft.to[2],
        ],
        3,
      ),
    )
    const line = new LineSegments(
      geometry,
      new LineBasicMaterial({
        color: '#0396ff',
        transparent: true,
        opacity: 0.95,
        depthWrite: false,
      }),
    )
    group.add(line)

    const ring = new Mesh(
      new RingGeometry(0.22, 0.32, 40),
      new MeshBasicMaterial({
        color: '#0396ff',
        transparent: true,
        opacity: 0.9,
        depthWrite: false,
      }),
    )
    ring.rotation.x = -Math.PI / 2
    ring.position.set(draft.to[0], y, draft.to[2])
    group.add(ring)

    const dot = new Mesh(
      new SphereGeometry(0.075, 16, 12),
      new MeshBasicMaterial({ color: '#0396ff' }),
    )
    dot.position.set(draft.to[0], y + 0.04, draft.to[2])
    group.add(dot)

    this.stageRoot.add(group)
    this.pathPreviewGroup = group
    this.pathPreviewKey = key
  }

  private pickGroundPoint(event: PointerEvent) {
    if (!this.setPointerFromEvent(event)) return null
    const state = useDirectorStore.getState()
    const plane = new Plane(
      new Vector3(0, 1, 0),
      -Number(state.project.scene.groundHeight || 0),
    )
    this.raycaster.setFromCamera(this.pointer, this.camera)
    const hit = new Vector3()
    return this.raycaster.ray.intersectPlane(plane, hit) ? hit : null
  }

  private handlePathClick(event: PointerEvent) {
    const state = useDirectorStore.getState()
    const pick = this.findPickAt(event)

    // 先选中主体，下一次点地面设置终点。
    if (pick?.object && isCameraFocusableObject(pick.object) && !pick.object.locked) {
      state.selectObject(pick.object.id)
      state.setPathDraft(null)
      return
    }

    const object = state.project.objects.find(
      (item) => item.id === state.selectedObjectId && isCameraFocusableObject(item) && !item.locked,
    )
    if (!object) return
    const point = this.pickGroundPoint(event)
    if (!point) return
    const destination: [number, number, number] = [
      Number(point.x.toFixed(4)),
      Number(object.transform.position[1]),
      Number(point.z.toFixed(4)),
    ]

    if (state.pathDraft?.objectId === object.id) {
      state.updatePathDraft({ to: destination })
      return
    }

    state.setPathDraft({
      objectId: object.id,
      from: [...object.transform.position],
      to: destination,
      duration: 5,
      motion: 'walk',
    })
  }

  private installPointerEvents() {
    const canvas = this.options.canvas

    /**
     * 关键：TransformControls 和 OrbitControls 都监听 canvas 的 pointerdown。
     * 如果 OrbitControls 先拿到事件，它会开始转镜头，右侧变换手柄看起来就“拖不动”。
     * 这里在捕获阶段先让 TransformControls 判断鼠标是否落在手柄上，命中就禁用 Orbit。
     */
    const onPointerDownCapture = (event: PointerEvent) => {
      if (event.button !== 0) return
      const state = useDirectorStore.getState()
      if (state.viewMode !== 'director') return
      if (state.pathToolActive) {
        this.gizmoPointerActive = false
        return
      }

      // 先问 TransformControls：鼠标是不是落在红绿蓝手柄上。
      if (this.transformControls.object && this.setPointerFromEvent(event)) {
        this.transformControls.pointerHover(this.pointer as unknown as PointerEvent)
        this.gizmoPointerActive = this.transformControls.axis !== null
      } else {
        this.gizmoPointerActive = false
      }
      if (this.gizmoPointerActive) {
        this.orbit.enabled = false
        return
      }

      // 没点中手柄，再看是不是按在人物/道具本体上：直接拖本体也能移动。
      this.beginDirectDrag(event)
    }

    const onPointerUpCapture = () => {
      if (this.transformControls.dragging) return
      if (this.directDrag) return
      this.gizmoPointerActive = false
      if (useDirectorStore.getState().viewMode === 'director') {
        this.orbit.enabled = true
      }
    }

    const onPointerDown = (event: PointerEvent) => {
      if (event.button !== 0) return
      this.drag = { x: event.clientX, y: event.clientY, button: event.button }
      const state = useDirectorStore.getState()
      if (state.viewMode !== 'camera') return
      const active = state.project.cameras.find((camera) => camera.id === state.project.activeCameraId)
      if (!active) return
      this.cameraDrag = {
        pointerId: event.pointerId,
        startX: event.clientX,
        startY: event.clientY,
        cameraId: active.id,
        position: [...active.transform.position],
        target: [...active.target],
        fov: active.fov,
      }
      // 不主动 setPointerCapture：合成事件或某些窗口环境下会抛 NotFoundError，
      // 抛在 OrbitControls 的监听器里会把后续拖拽整个中断。window 上的 pointermove
      // 已经足够覆盖拖出画布的情况。
    }

    const onPointerMove = (event: PointerEvent) => {
      if (this.directDrag) {
        this.moveDirectDrag(event)
        return
      }
      const drag = this.cameraDrag
      if (!drag || event.pointerId !== drag.pointerId) return
      const state = useDirectorStore.getState()
      const camera = state.project.cameras.find((item) => item.id === drag.cameraId)
      if (!camera) return
      const dx = event.clientX - drag.startX
      const dy = event.clientY - drag.startY
      if (!dx && !dy) return
      event.preventDefault()
      const rect = canvas.getBoundingClientRect()
      const mode = state.transformMode

      if (mode === 'translate') {
        const position = new Vector3(...drag.position)
        const target = new Vector3(...drag.target)
        const forward = target.clone().sub(position)
        const distance = Math.max(0.1, forward.length())
        if (forward.lengthSq() === 0) forward.set(0, 0, -1)
        forward.normalize()
        const right = forward.clone().cross(new Vector3(0, 1, 0))
        if (right.lengthSq() < 1e-6) right.set(1, 0, 0)
        right.normalize()
        const up = right.clone().cross(forward).normalize()
        const worldHeight = 2 * Math.tan((drag.fov * Math.PI) / 360) * distance
        const perPixel = worldHeight / Math.max(1, rect.height)
        const delta = right.multiplyScalar(-dx * perPixel).add(up.multiplyScalar(dy * perPixel))
        const nextPosition = position.clone().add(delta)
        const nextTarget = target.clone().add(delta)
        state.updateCamera(drag.cameraId, {
          transform: {
            ...camera.transform,
            position: [nextPosition.x, nextPosition.y, nextPosition.z],
          },
          target: [nextTarget.x, nextTarget.y, nextTarget.z],
        })
        return
      }

      if (mode === 'rotate') {
        const target = new Vector3(...drag.target)
        const offset = new Vector3(...drag.position).sub(target)
        const length = Math.max(0.1, offset.length())
        offset.applyAxisAngle(new Vector3(0, 1, 0), -dx * 0.005)
        const forward = offset.clone().normalize().multiplyScalar(-1)
        const right = forward.clone().cross(new Vector3(0, 1, 0))
        if (right.lengthSq() < 1e-6) right.set(1, 0, 0)
        right.normalize()
        offset.applyAxisAngle(right, -dy * 0.005)
        if (Math.abs(offset.y) > length * 0.98) {
          offset.y = Math.sign(offset.y) * length * 0.98
          const horizontal = Math.sqrt(Math.max(0, length * length - offset.y * offset.y))
          const flat = new Vector3(offset.x, 0, offset.z)
          if (flat.lengthSq() < 1e-6) flat.set(0, 0, horizontal)
          flat.setLength(horizontal)
          offset.x = flat.x
          offset.z = flat.z
        }
        const nextPosition = target.clone().add(offset)
        state.updateCamera(drag.cameraId, {
          transform: {
            ...camera.transform,
            position: [nextPosition.x, nextPosition.y, nextPosition.z],
          },
        })
        return
      }

      const nextFov = Math.min(120, Math.max(10, drag.fov + dy * 0.12))
      state.updateCamera(drag.cameraId, { fov: nextFov })
    }

    const onPointerUp = (event: PointerEvent) => {
      if (this.directDrag && event.pointerId === this.directDrag.pointerId) {
        const moved = this.endDirectDrag()
        // 拖动过就不再把它当成一次点击，否则松手会重新拾取并跳选。
        if (moved) {
          this.drag = null
          return
        }
      }
      if (this.cameraDrag && event.pointerId === this.cameraDrag.pointerId) {
        this.cameraDrag = null
        try {
          if (canvas.hasPointerCapture(event.pointerId)) canvas.releasePointerCapture(event.pointerId)
        } catch {
          /* ignore */
        }
      }
      const drag = this.drag
      this.drag = null
      if (!drag || drag.button !== 0) return
      const dx = event.clientX - drag.x
      const dy = event.clientY - drag.y
      if (Math.hypot(dx, dy) > 5) return
      const state = useDirectorStore.getState()
      if (state.viewMode !== 'director' || this.transformControls.dragging) return
      if (state.pathToolActive) {
        this.handlePathClick(event)
        return
      }
      this.pickAt(event)
    }

    canvas.addEventListener('pointerdown', onPointerDownCapture, true)
    canvas.addEventListener('pointerdown', onPointerDown)
    window.addEventListener('pointerup', onPointerUpCapture, true)
    window.addEventListener('pointermove', onPointerMove)
    window.addEventListener('pointerup', onPointerUp)
    window.addEventListener('pointercancel', onPointerUp)
    this.disposables.push(() => {
      canvas.removeEventListener('pointerdown', onPointerDownCapture, true)
      canvas.removeEventListener('pointerdown', onPointerDown)
      window.removeEventListener('pointerup', onPointerUpCapture, true)
      window.removeEventListener('pointermove', onPointerMove)
      window.removeEventListener('pointerup', onPointerUp)
      window.removeEventListener('pointercancel', onPointerUp)
    })
  }

  private pickAt(event: PointerEvent) {
    const state = useDirectorStore.getState()
    const pick = this.findPickAt(event)
    if (pick?.object) {
      if (pick.object.kind === 'character' && pick.object.crowdId) {
        state.selectCrowd(pick.object.crowdId)
      } else {
        state.selectObject(pick.object.id)
      }
      return
    }
    if (pick?.camera) {
      state.selectObject(null)
      return
    }
    state.openSceneInspector()
  }

  private installResizeObserver() {
    const canvas = this.options.canvas
    const resize = () => {
      const rect = canvas.getBoundingClientRect()
      const width = Math.max(1, Math.floor(rect.width))
      const height = Math.max(1, Math.floor(rect.height))
      this.renderer.setSize(width, height, false)
      this.camera.aspect = width / height
      this.camera.updateProjectionMatrix()
    }
    resize()
    if (typeof ResizeObserver !== 'undefined') {
      this.resizeObserver = new ResizeObserver(resize)
      this.resizeObserver.observe(canvas)
    }
    window.addEventListener('resize', resize)
    this.disposables.push(() => {
      window.removeEventListener('resize', resize)
      this.resizeObserver?.disconnect()
      this.resizeObserver = null
    })
  }

  private createGrid() {
    // 与 React 版 Grid 的深蓝色网格一致：200×200 场景、分格 1m。
    const geometry = new BufferGeometry()
    const positions: number[] = []
    const extent = 100
    const step = 1
    for (let i = -extent; i <= extent; i += step) {
      positions.push(-extent, 0, i, extent, 0, i)
      positions.push(i, 0, -extent, i, 0, extent)
    }
    geometry.setAttribute('position', new Float32BufferAttribute(positions, 3))
    const material = new LineBasicMaterial({
      color: new Color('#2A4065'),
      transparent: true,
      opacity: 0.85,
    })
    const grid = new LineSegments(geometry, material)
    grid.userData[HIDE_FROM_VIEWPORT_CAPTURE_KEY] = true
    return grid as Object3D
  }

  /**
   * 按当前机位逐帧离线渲染时间轴，导出 MP4 参考视频。
   *
   * 不用 MediaRecorder 实时录屏：逐帧渲染 + WebCodecs 编码能保证
   * 帧时间戳精确，导出时窗口被挡、机器卡顿都不会让动作变成慢动作。
   */
  async recordTimelineVideo(
    request: ViewportVideoRecordRequest,
  ): Promise<ViewportVideoRecordResult> {
    if (this.recording) throw new Error('正在导出视频，请稍候')
    const state = useDirectorStore.getState()
    const camera =
      state.project.cameras.find((item) => item.id === state.project.activeCameraId) ??
      state.project.cameras[0]
    // 导演视角导出「当前看到的构图」；机位视角导出当前机位。
    // 这样用户不需要先想清楚用哪个机位，摆好画面直接录即可。
    const fixedView = state.viewMode === 'camera' ? null : this.getSnapshot()
    if (!fixedView && !camera) throw new Error('请先添加一个机位，再导出参考视频')
    const duration = Math.max(0.5, Math.min(120, Number(state.project.timeline?.duration) || 10))
    const fps = Math.max(1, Math.min(60, Math.round(Number(request.fps) || 30)))
    // 参考视频按「白膜」输出：动作参考需要看清关节和轮廓，角色颜色统一成
    // 中性灰白；录完下一帧 sync 会按原场景颜色恢复，不改用户工程。
    const renderState = {
      ...state,
      project: {
        ...state.project,
        objects: state.project.objects.map((object) =>
          object.kind === 'character' ? { ...object, color: '#E6E6E6' } : object,
        ),
      },
    }
    const frameCount = Math.max(1, Math.round(duration * fps))
    const canvas = this.renderer.domElement
    const viewportWidth = canvas.clientWidth || canvas.width
    const viewportHeight = canvas.clientHeight || canvas.height
    if (!viewportWidth || !viewportHeight) throw new Error('3D 视口还没有准备好')

    // 参考视频固定按 16:9 输出：即使画幅选择是「自动」，也不把左右侧栏背后的
    // 画布一起录进去。取景范围与视口里的画幅安全区保持一致。
    const frame = fitFrameWithinViewport(
      viewportWidth,
      viewportHeight,
      16 / 9,
      this.options.getBottomPadding(),
      this.options.getSafeAreaInsets(),
    )
    if (frame.width < 2 || frame.height < 2) throw new Error('视口尺寸太小，无法导出视频')
    const targetHeight = 720
    const targetWidth = Math.max(2, Math.round((targetHeight * (frame.width / frame.height)) / 2) * 2)
    const cropCanvas = document.createElement('canvas')
    cropCanvas.width = targetWidth
    cropCanvas.height = targetHeight
    const context = cropCanvas.getContext('2d')
    if (!context) throw new Error('无法创建视频画布')

    request.onProgress?.({
      phase: 'preparing',
      time: 0,
      duration,
      frame: 0,
      frameCount,
      width: targetWidth,
      height: targetHeight,
    })

    // 参考视频不需要高码率：720p 约 1.2 Mbps，10 秒只有 1~2 MB，
    // 不会撞上服务端 16 MB 的素材上传上限。
    const recorder = await createPrevisRecorder(
      targetWidth,
      targetHeight,
      fps,
      Math.round(targetWidth * targetHeight * fps * 0.04),
    )
    const savedCameraPosition = this.camera.position.clone()
    const savedCameraQuaternion = this.camera.quaternion.clone()
    const savedCameraFov = this.camera.fov
    const savedLabelDisplay = this.options.labelLayer.style.display
    const savedOrbitEnabled = this.orbit.enabled
    const savedTransformEnabled = this.transformControls.enabled
    let finished = false

    this.recording = true
    this.renderingPaused = true
    this.orbit.enabled = false
    this.transformControls.enabled = false
    this.transformControls.detach()
    this.attached = null
    this.transformHelper.visible = false
    this.options.labelLayer.style.display = 'none'

    try {
      const scaleX = canvas.width / Math.max(viewportWidth, 1)
      const scaleY = canvas.height / Math.max(viewportHeight, 1)
      const sourceX = Math.max(0, Math.round(frame.left * scaleX))
      const sourceY = Math.max(0, Math.round(frame.top * scaleY))
      const sourceWidth = Math.max(1, Math.round(frame.width * scaleX))
      const sourceHeight = Math.max(1, Math.round(frame.height * scaleY))

      for (let index = 0; index < frameCount; index += 1) {
        if (this.disposed) throw new DOMException('导演台已关闭，视频导出已取消', 'AbortError')
        if (request.signal?.aborted) throw new DOMException('已取消视频导出', 'AbortError')
        const time = Math.min(duration, index / fps)
        this.renderSceneAt(renderState, time, fixedView ?? undefined)
        context.drawImage(
          canvas,
          sourceX,
          sourceY,
          sourceWidth,
          sourceHeight,
          0,
          0,
          targetWidth,
          targetHeight,
        )
        await recorder.add(cropCanvas, index)
        if (index % 3 === 0 || index === frameCount - 1) {
          request.onProgress?.({
            phase: 'recording',
            time,
            duration,
            frame: index + 1,
            frameCount,
            width: targetWidth,
            height: targetHeight,
          })
          // 让浏览器有机会重绘进度条；否则 300 帧会一口气跑完，界面像卡死。
          await new Promise<void>((resolve) => setTimeout(resolve, 0))
        }
      }

      request.onProgress?.({
        phase: 'finishing',
        time: duration,
        duration,
        frame: frameCount,
        frameCount,
        width: targetWidth,
        height: targetHeight,
      })
      const video = await recorder.finish()
      finished = true
      if (video.extension !== 'mp4') {
        throw new Error('当前环境没有 H.264 编码器，无法生成 MP4 参考视频')
      }
      if (video.blob.size > 15 * 1024 * 1024) {
        throw new Error('参考视频超过 15 MB，请把时间轴时长缩短到 60 秒内再导出')
      }
      const stamp = new Date().toISOString().slice(0, 19).replace(/[:T]/g, '-')
      const file = new File([video.blob], `导演台参考视频-${stamp}.mp4`, {
        type: 'video/mp4',
      })
      return {
        file,
        mimeType: video.mimeType,
        extension: video.extension,
        duration,
        width: targetWidth,
        height: targetHeight,
      }
    } finally {
      if (!finished) recorder.close()
      this.recording = false
      this.renderingPaused = false
      this.orbit.enabled = savedOrbitEnabled
      this.transformControls.enabled = savedTransformEnabled
      this.options.labelLayer.style.display = savedLabelDisplay
      this.camera.position.copy(savedCameraPosition)
      this.camera.quaternion.copy(savedCameraQuaternion)
      this.camera.fov = savedCameraFov
      this.camera.updateProjectionMatrix()
      this.transformHelper.visible = true
      this.dirty = true
      this.clock.last = performance.now()
    }
  }

  /** 离线渲染指定秒：不写 store、不播放，只更新 Three.js 场景。 */
  private renderSceneAt(
    state: ReturnType<typeof useDirectorStore.getState>,
    time: number,
    fixedView?: CameraShotSnapshot,
  ) {
    this.updateEnvironment(state)
    if (fixedView) {
      this.camera.fov = fixedView.fov
      this.camera.position.set(...fixedView.position)
      this.camera.lookAt(...fixedView.target)
      this.camera.updateProjectionMatrix()
    } else {
      const active = state.project.cameras.find(
        (camera) => camera.id === state.project.activeCameraId,
      )
      if (active) {
        const view = getCameraViewSnapshotFromShot(
          sampleCameraAtTime(active, state.project.timeline, time),
        )
        this.camera.fov = view.fov
        this.camera.position.set(...view.position)
        this.camera.lookAt(...view.target)
        this.camera.updateProjectionMatrix()
      }
    }
    this.updateObjects(state, time)
    this.updateCameraRigs(state, time)
    this.stageRoot.updateMatrixWorld(true)
    this.withCaptureHelpersHidden(() => this.renderer.render(this.scene, this.camera))
  }

  /** 用指定机位在当前秒渲染一张小预览图，随后立刻恢复主视口。 */
  captureCameraPreview(cameraId: string, width = 320, height = 180): string {
    const state = useDirectorStore.getState()
    const camera = state.project.cameras.find((item) => item.id === cameraId)
    if (!camera) return ''
    const view = getCameraViewSnapshotFromShot(
      sampleCameraAtTime(camera, state.project.timeline, state.timelineTime),
    )
    const canvas = this.renderer.domElement
    if (!canvas.width || !canvas.height) return ''

    const savedPosition = this.camera.position.clone()
    const savedQuaternion = this.camera.quaternion.clone()
    const savedFov = this.camera.fov
    const savedPaused = this.renderingPaused
    this.renderingPaused = true
    try {
      this.renderSceneAt(state, state.timelineTime, view)
      const thumb = document.createElement('canvas')
      thumb.width = Math.max(2, Math.round(width))
      thumb.height = Math.max(2, Math.round(height))
      const context = thumb.getContext('2d')
      if (!context) return ''
      // 从主画布中心裁一块与预览窗同比例的画面，不能直接拉伸。
      const sourceAspect = canvas.width / Math.max(1, canvas.height)
      const targetAspect = thumb.width / Math.max(1, thumb.height)
      let sourceX = 0
      let sourceY = 0
      let sourceWidth = canvas.width
      let sourceHeight = canvas.height
      if (sourceAspect > targetAspect) {
        sourceWidth = Math.round(canvas.height * targetAspect)
        sourceX = Math.round((canvas.width - sourceWidth) / 2)
      } else if (sourceAspect < targetAspect) {
        sourceHeight = Math.round(canvas.width / targetAspect)
        sourceY = Math.round((canvas.height - sourceHeight) / 2)
      }
      context.drawImage(
        canvas,
        sourceX,
        sourceY,
        sourceWidth,
        sourceHeight,
        0,
        0,
        thumb.width,
        thumb.height,
      )
      return thumb.toDataURL('image/jpeg', 0.76)
    } catch {
      return ''
    } finally {
      this.camera.position.copy(savedPosition)
      this.camera.quaternion.copy(savedQuaternion)
      this.camera.fov = savedFov
      this.camera.updateProjectionMatrix()
      this.renderingPaused = savedPaused
      // 立刻把主视口画回来，避免缩略图刷新时主画面闪到别的机位。
      try {
        this.renderer.render(this.scene, this.camera)
      } catch {
        /* ignore */
      }
    }
  }

  async capture(request: {
    preset: 'current' | 'four' | 'twelve'
    source: 'capture-panel' | 'camera-panel'
    cameraId?: string | null
  }): Promise<ScreenshotResult[]> {
    const state = useDirectorStore.getState()
    const target = new Vector3(0, 1.2, 0)
    if (state.viewMode === 'camera') {
      const active = state.project.cameras.find((camera) => camera.id === state.project.activeCameraId)
      if (active) target.fromArray(sampleCameraAtTime(active, state.project.timeline, state.timelineTime).target)
    } else {
      target.copy(this.orbit.target)
    }

    const originalPosition = this.camera.position.clone()
    const originalQuaternion = this.camera.quaternion.clone()
    const originalFov = this.camera.fov
    const labelLayer = this.options.labelLayer
    const previousDisplay = labelLayer.style.display

    const snapshot = (label: string): ScreenshotResult => {
      labelLayer.style.display = 'none'
      this.withCaptureHelpersHidden(() => this.renderer.render(this.scene, this.camera))
      const dataUrl = this.captureViewportCanvas(target)
      labelLayer.style.display = previousDisplay
      return {
        label,
        dataUrl,
        meta: buildScreenshotMeta({
          mode: state.viewMode,
          cameraId:
            request.cameraId ??
            (state.viewMode === 'camera' ? state.project.activeCameraId : null),
          fov: this.camera.fov,
          position: [this.camera.position.x, this.camera.position.y, this.camera.position.z],
          target: [target.x, target.y, target.z],
        }),
      }
    }

    if (request.preset === 'current') {
      return [snapshot(request.source === 'camera-panel' ? '当前机位' : '当前视角')]
    }

    const count = request.preset === 'four' ? 4 : 12
    const labelPrefix = request.preset === 'four' ? '四方位' : '十二方位'
    const offset = originalPosition.clone().sub(target)
    const spherical = new Spherical().setFromVector3(offset.lengthSq() === 0 ? new Vector3(0, 0, 6) : offset)
    const phi = Math.min(Math.max(spherical.phi, 0.35), Math.PI - 0.35)
    const radius = spherical.radius || 6

    try {
      const results: ScreenshotResult[] = []
      for (let index = 0; index < count; index += 1) {
        const orbit = new Spherical(radius, phi, spherical.theta + (Math.PI * 2 * index) / count)
        const nextPosition = target.clone().add(new Vector3().setFromSpherical(orbit))
        this.camera.position.copy(nextPosition)
        this.camera.lookAt(target)
        this.camera.updateProjectionMatrix()
        results.push(snapshot(`${labelPrefix} ${index + 1}`))
      }
      return results
    } finally {
      this.camera.position.copy(originalPosition)
      this.camera.quaternion.copy(originalQuaternion)
      this.camera.fov = originalFov
      this.camera.updateProjectionMatrix()
      this.renderer.render(this.scene, this.camera)
      labelLayer.style.display = previousDisplay
    }
  }

  private withCaptureHelpersHidden(render: () => void) {
    const hidden: Array<{ object: Object3D; visible: boolean }> = []
    this.scene.traverse((object) => {
      if (object.userData?.[HIDE_FROM_VIEWPORT_CAPTURE_KEY]) {
        hidden.push({ object, visible: object.visible })
        object.visible = false
      }
    })
    try {
      render()
    } finally {
      hidden.forEach(({ object, visible }) => {
        object.visible = visible
      })
    }
  }

  private captureViewportCanvas(target: Vector3): string {
    const canvas = this.renderer.domElement
    const viewportWidth = canvas.clientWidth || canvas.width
    const viewportHeight = canvas.clientHeight || canvas.height
    const frameRect = getViewportAspectFrameRect(
      useDirectorStore.getState().viewportAspectRatio,
      viewportWidth,
      viewportHeight,
      this.options.getBottomPadding(),
      this.options.getSafeAreaInsets(),
    )
    

    if (!frameRect) {
      return canvas.toDataURL('image/png')
    }

    const widthScale = canvas.width / Math.max(viewportWidth, 1)
    const heightScale = canvas.height / Math.max(viewportHeight, 1)
    const sourceX = Math.round(frameRect.left * widthScale)
    const sourceY = Math.round(frameRect.top * heightScale)
    const sourceWidth = Math.max(Math.round(frameRect.width * widthScale), 1)
    const sourceHeight = Math.max(Math.round(frameRect.height * heightScale), 1)
    const cropCanvas = document.createElement('canvas')
    cropCanvas.width = sourceWidth
    cropCanvas.height = sourceHeight
    const context = cropCanvas.getContext('2d')
    if (!context) return canvas.toDataURL('image/png')
    context.drawImage(canvas, sourceX, sourceY, sourceWidth, sourceHeight, 0, 0, sourceWidth, sourceHeight)
    this.drawCaptureLabels(context, frameRect, widthScale, heightScale, viewportWidth, viewportHeight)
    void target
    return cropCanvas.toDataURL('image/png')
  }

  private drawCaptureLabels(
    context: CanvasRenderingContext2D,
    frameRect: { left: number; top: number; width: number; height: number },
    widthScale: number,
    heightScale: number,
    viewportWidth: number,
    viewportHeight: number,
  ) {
    const state = useDirectorStore.getState()
    if (!state.project.scene.showLabels) return
    const labels: Array<{ text: string; world: Vector3 }> = []
    for (const object of state.project.objects) {
      if (object.kind !== 'character' || !object.visible) continue
      const node = this.objectNodes.get(object.id)
      if (!node) continue
      labels.push({
        text: object.name,
        world: new Vector3(0, node.labelY, 0).applyMatrix4(node.group.matrixWorld),
      })
    }
    if (!labels.length) return

    const pixelScale = Math.max((widthScale + heightScale) / 2, 0.0001)
    const fontSize = 12 * pixelScale
    const horizontalPadding = 10 * pixelScale
    const verticalPadding = 6 * pixelScale
    const labelHeight = fontSize + verticalPadding * 2
    context.font = `${fontSize}px sans-serif`
    context.textAlign = 'center'
    context.textBaseline = 'middle'

    labels.forEach((label) => {
      const projected = label.world.clone().project(this.camera)
      if (projected.z < -1 || projected.z > 1) return
      const viewportX = (projected.x * 0.5 + 0.5) * viewportWidth
      const viewportY = (-projected.y * 0.5 + 0.5) * viewportHeight
      const x = (viewportX - frameRect.left) * widthScale
      const y = (viewportY - frameRect.top) * heightScale
      const textWidth = context.measureText(label.text).width
      const labelWidth = textWidth + horizontalPadding * 2
      const labelX = x - labelWidth / 2
      const labelY = y - labelHeight / 2
      if (labelX > frameRect.width * widthScale || labelY > frameRect.height * heightScale) return
      if (labelX + labelWidth < 0 || labelY + labelHeight < 0) return

      context.fillStyle = 'rgba(26, 26, 26, 0.92)'
      context.beginPath()
      const radius = Math.min(999 * pixelScale, labelWidth / 2, labelHeight / 2)
      context.roundRect(labelX, labelY, labelWidth, labelHeight, radius)
      context.fill()
      context.fillStyle = 'rgba(255, 255, 255, 1)'
      context.fillText(label.text, x, y)
    })
  }
}
