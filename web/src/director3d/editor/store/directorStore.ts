import { create } from "./vueStore";
import { MANNEQUIN_POSE_PRESETS } from "../presets/mannequinPosePresets";
import { GEOMETRY_PRIMITIVE_OPTIONS } from "../schema/directorProject";
import type {
  DirectorAssetRef,
  DirectorAssetSource,
  CharacterBodyType,
  DirectorAssetKind,
  DirectorCameraCapture,
  DirectorCameraShot,
  DirectorObject,
  DirectorProject,
  DirectorTimeline,
  DirectorTimelineKeyframe,
  DirectorTimelineTrack,
  DirectorTransform,
  GeometryPrimitiveType,
  PanoramaProjectionMode,
  SceneSettings,
  ViewMode,
} from "../schema/directorProject";
import type { PosePresetId } from "../schema/poseSchema";
import { getDirectorObjectFocusTarget, isCameraFocusableObject } from "../schema/cameraTarget";
import { DEFAULT_CHARACTER_BODY_TYPE, normalizeBodyType } from "../runtime/mannequin/bodyTypes";
import { removeLocalModelFile } from "../loaders/localModelStorage";
import { sampleObjectAtTime, withCameraFollow } from "../schema/timeline";
import {
  DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT,
  getCameraRigPositionFromViewSnapshot,
} from "../schema/cameraGeometry";
import type { ViewportAspectRatio } from "../schema/viewportAspectRatio";

export type TransformMode = "translate" | "rotate" | "scale";
export type PathMotion = "walk" | "run" | "stand";

/** 「路径画笔」：在视口点一下地面，给角色生成一段走过去/跑过去的轨迹。 */
export interface DirectorPathDraft {
  objectId: string;
  from: [number, number, number];
  to: [number, number, number];
  duration: number;
  motion: PathMotion;
}

export interface ImportedAssetInput {
  kind: DirectorAssetKind;
  name: string;
  fileName: string;
  url: string;
  addToScene?: boolean;
  assetSource?: DirectorAssetSource;
  projectionMode?: PanoramaProjectionMode;
  fallbackUrl?: string;
  sourceNodeId?: string;
}

export interface CameraShotSnapshot {
  fov: number;
  position: [number, number, number];
  target: [number, number, number];
}

export interface CrowdCharactersInput {
  bodyType?: CharacterBodyType;
  rows: number;
  columns: number;
  spacing: number;
}

/** Agent/批量创建时可直接指定的落点与外观（不传则沿用工具栏的自动摆放）。 */
export interface ScenePlacement {
  name?: string;
  position?: [number, number, number];
  rotation?: [number, number, number];
  scale?: [number, number, number];
  color?: string;
  modelParts?: DirectorObject['modelParts'];
  modelSize?: DirectorObject['modelSize'];
  characterLook?: DirectorObject['characterLook'];
}

type ObjectShapePatch = Partial<Pick<DirectorObject, 'modelParts' | 'modelSize' | 'characterLook' | 'sculpt' | 'bodyType'>>;

export interface DirectorStateOptions {
  includePersistedLocalAssets?: boolean;
  includePersistedScene?: boolean;
  persistenceScopeId?: string | null;
}

export interface DirectorUiState {
  viewMode: ViewMode;
  selectedObjectId: string | null;
  selectedObjectIds: string[];
  selectedCrowdId: string | null;
  directorInspectorMode: "auto" | "scene";
  transformMode: TransformMode;
  viewportAspectRatio: ViewportAspectRatio;
  viewportRuleOfThirdsEnabled: boolean;
  viewportPanelsCollapsed: boolean;
  /** 播放模式：底部时间轴、当前秒数、是否正在播放。 */
  timelineOpen: boolean;
  timelineTime: number;
  timelinePlaying: boolean;
  /** 播放模式里的机位播放器是否折叠。 */
  timelinePreviewCollapsed: boolean;
  /** 角色右侧面板当前标签页：播放模式里点「姿势」直接翻到姿势调节。 */
  characterPanelTab: "properties" | "pose";
  /** 路径画笔：激活后左键点地面选终点。 */
  pathToolActive: boolean;
  pathDraft: DirectorPathDraft | null;
}

export interface DirectorState extends DirectorUiState {
  project: DirectorProject;
}

export interface DirectorClipboardEntry {
  object: DirectorObject;
  camera?: DirectorCameraShot;
}

interface DirectorInternalState {
  clipboard: DirectorClipboardEntry[];
  clipboardPasteCount: number;
  undoStack: DirectorState[];
  undoBatchDepth: number;
  undoBatchSnapshot: DirectorState | null;
  undoBatchHasTrackedChanges: boolean;
}

export interface DirectorActions {
  setViewMode: (mode: ViewMode) => void;
  setTransformMode: (mode: TransformMode) => void;
  setViewportAspectRatio: (ratio: ViewportAspectRatio) => void;
  setViewportRuleOfThirdsEnabled: (enabled: boolean) => void;
  toggleViewportPanelsCollapsed: () => void;
  setViewportPanelsCollapsed: (collapsed: boolean) => void;

  // ---- 播放模式 / 时间轴 ----
  setTimelineOpen: (open: boolean) => void;
  setTimelineTime: (time: number) => void;
  setTimelinePlaying: (playing: boolean) => void;
  setTimelineDuration: (duration: number) => void;
  setTimelinePreviewCollapsed: (collapsed: boolean) => void;
  setCharacterPanelTab: (tab: "properties" | "pose") => void;
  setPathToolActive: (active: boolean) => void;
  setPathDraft: (draft: DirectorPathDraft | null) => void;
  updatePathDraft: (patch: Partial<DirectorPathDraft>) => void;
  applyPathDraft: () => void;
  /** Agent 用：给物体生成一段位移轨迹。 */
  animateObjectPath: (
    id: string,
    to: [number, number, number],
    duration: number,
    startTime?: number,
    motion?: PathMotion
  ) => void;
  /** Agent 用：让机位在 duration 秒内跟着目标物体移动。 */
  animateCameraFollow: (
    cameraId: string,
    targetObjectId: string,
    duration: number,
    startTime?: number,
    offset?: [number, number, number]
  ) => void;
  addTimelineKeyframe: (kind: "object" | "camera", targetId: string) => void;
  removeTimelineKeyframe: (kind: "object" | "camera", targetId: string, keyframeId: string) => void;
  clearTimelineTrack: (kind: "object" | "camera", targetId: string) => void;
  selectObject: (id: string | null) => void;
  selectCrowd: (crowdId: string | null) => void;
  toggleObjectSelection: (id: string) => void;
  openSceneInspector: () => void;
  updateScene: (patch: Partial<SceneSettings>) => void;
  removePanoramaAsset: () => void;
  removeLinkedPanorama: () => void;
  removeImportedAsset: (assetId: string) => void;
  updateObjectTransform: (id: string, patch: Partial<DirectorTransform>) => void;
  updateCrowdTransform: (crowdId: string, patch: Partial<DirectorTransform>) => void;
  updateObjectName: (id: string, name: string) => void;
  updateCrowdLabel: (crowdId: string, label: string) => void;
  updateObjectColor: (id: string, color: string) => void;
  updateObjectShape: (id: string, patch: ObjectShapePatch) => void;
  updateCrowdColor: (crowdId: string, color: string) => void;
  updateCharacterBodyType: (id: string, bodyType: CharacterBodyType) => void;
  updateUniformScale: (id: string, scale: number) => void;
  updateCrowdUniformScale: (crowdId: string, scale: number) => void;
  addImportedAsset: (input: ImportedAssetInput) => void;
  addObjectFromAsset: (assetId: string) => string | null;
  addPresetCharacter: (bodyType?: CharacterBodyType, placement?: ScenePlacement) => string;
  addCrowdCharacters: (input: CrowdCharactersInput) => string[];
  addGeometryPrimitive: (geometryType: GeometryPrimitiveType, placement?: ScenePlacement) => string;
  addCameraShot: (snapshot?: CameraShotSnapshot) => string;
  deleteSelectedObject: () => void;
  toggleObjectVisible: (id: string) => void;
  toggleObjectLocked: (id: string) => void;
  applyPosePreset: (id: string, presetId: PosePresetId) => void;
  applyCrowdPosePreset: (crowdId: string, presetId: PosePresetId) => void;
  updatePoseControl: (id: string, key: string, value: number) => void;
  updateCrowdPoseControl: (crowdId: string, key: string, value: number) => void;
  /** 播放模式：把当前秒采样到的姿势同步到角色本体，右侧滑杆才会显示这一帧的姿势。 */
  applyPoseAtCurrentTime: (id: string) => void;
  setActiveCamera: (cameraId: string) => void;
  addCameraCaptures: (cameraId: string | null | undefined, dataUrls: string[]) => void;
  updateCamera: (
    cameraId: string,
    patch: Partial<DirectorCameraShot> & {
      transform?: DirectorTransform;
      target?: [number, number, number];
    }
  ) => void;
  beginUndoBatch: () => void;
  endUndoBatch: () => void;
  copySelectedObjects: () => void;
  pasteClipboardObjects: () => void;
  undo: () => void;
  openScopedScene: (scopeId: string | null | undefined) => void;
  replaceProject: (project: DirectorProject) => void;
  saveLatestSnapshot: () => void;
  restoreLatestSnapshot: () => void;
}

type DirectorRuntimeState = DirectorState & DirectorInternalState;

export type DirectorStore = DirectorRuntimeState & DirectorActions;

const DEFAULT_SCENE: SceneSettings = {
  scale: 1,
  position: [0, 0, 0],
  rotation: [0, 0, 0],
  backgroundColor: "#000000",
  panoramaYaw: 0,
  panoramaRadius: 60,
  showLabels: true,
  snapToGrid: false,
  showGround: true,
  groundOpacity: 0.4,
  groundHeight: 0,
  ambientIntensity: 1.15,
  sunIntensity: 1.2,
  exposure: 1,
  lights: [],
};

const CHARACTER_COLOR_PALETTE = [
  "#4F8EF7",
  "#E0524D",
  "#E91E63",
  "#F2A900",
  "#9C4DCC",
  "#12B886",
  "#00B8D9",
  "#FF7A45",
];
const GEOMETRY_PRIMITIVE_COLOR = "#d7e7ff";
const ADDED_MODEL_WORLD_SPACING = 1.25;
const COPY_PASTE_POSITION_OFFSET = 0.6;
const UNDO_STACK_LIMIT = 80;
const LOCAL_MODEL_LIBRARY_STORAGE_KEY = "storyai-3d-director-local-model-library";
const DIRECTOR_SCENE_STORAGE_KEY = "storyai-3d-director-desk-demo";
const DIRECTOR_SCENE_STORAGE_KEY_PREFIX = `${DIRECTOR_SCENE_STORAGE_KEY}:`;
const DEFAULT_UI_STATE: DirectorUiState = {
  viewMode: "director",
  selectedObjectId: null,
  selectedObjectIds: [],
  selectedCrowdId: null,
  directorInspectorMode: "auto",
  transformMode: "translate",
  viewportAspectRatio: "auto",
  viewportRuleOfThirdsEnabled: false,
  viewportPanelsCollapsed: false,
  timelineOpen: false,
  timelineTime: 0,
  timelinePlaying: false,
  timelinePreviewCollapsed: true,
  characterPanelTab: "properties",
  pathToolActive: false,
  pathDraft: null,
};

function normalizeDirectorScenePersistenceScopeId(scopeId: string | null | undefined) {
  return typeof scopeId === "string" ? scopeId.trim() : "";
}

function getInitialDirectorScenePersistenceScopeId() {
  if (typeof window === "undefined") return null;

  try {
    const params = new URLSearchParams(window.location.search);
    return normalizeDirectorScenePersistenceScopeId(params.get("instanceId")) || null;
  } catch {
    return null;
  }
}

let directorScenePersistenceScopeId: string | null = getInitialDirectorScenePersistenceScopeId();

function getDirectorSceneStorageKey(scopeId: string | null | undefined = directorScenePersistenceScopeId) {
  const normalizedScopeId = normalizeDirectorScenePersistenceScopeId(scopeId);
  return normalizedScopeId ? `${DIRECTOR_SCENE_STORAGE_KEY_PREFIX}${normalizedScopeId}` : DIRECTOR_SCENE_STORAGE_KEY;
}

function setDirectorScenePersistenceScopeId(scopeId: string | null | undefined) {
  const normalizedScopeId = normalizeDirectorScenePersistenceScopeId(scopeId);
  directorScenePersistenceScopeId = normalizedScopeId || null;
}

function createTransform(
  position: [number, number, number],
  rotation: [number, number, number] = [0, 0, 0],
  scale: [number, number, number] = [1, 1, 1]
): DirectorTransform {
  return { position, rotation, scale };
}

/**
 * 路径朝向：角色模型默认面朝 +Z（脸、脚尖都在 +Z）。
 * 从 from 走到 to 时，Y 轴旋转取 atan2(dx, dz)，这样角色才会转身朝向终点。
 * 返回 null 表示两点重合，保持原朝向。
 */
function getPathFacingRotation(
  from: [number, number, number],
  to: [number, number, number],
  baseRotation: [number, number, number]
): [number, number, number] | null {
  const dx = to[0] - from[0];
  const dz = to[2] - from[2];
  if (Math.hypot(dx, dz) < 1e-6) return null;
  return [baseRotation[0], Math.atan2(dx, dz), baseRotation[2]];
}

function roundTransformValue(value: number) {
  return Number(value.toFixed(6));
}

function roundTransformTuple(values: [number, number, number]): [number, number, number] {
  return values.map((value) => roundTransformValue(value)) as [number, number, number];
}

function formatSceneItemName(prefix: "角色" | "机位", index: number) {
  return `${prefix}${String(index).padStart(2, "0")}`;
}

function getNextSequentialId(existingIds: string[], prefix: string, minimumIndex = 1) {
  let maxIndex = minimumIndex - 1;

  for (const id of existingIds) {
    if (!id.startsWith(prefix)) continue;

    const suffix = id.slice(prefix.length);
    if (!/^\d+$/.test(suffix)) continue;

    maxIndex = Math.max(maxIndex, Number.parseInt(suffix, 10));
  }

  return `${prefix}${maxIndex + 1}`;
}

function isLocalModelLibraryAsset(asset: DirectorAssetRef) {
  return asset.sourceType === "model" && asset.kind !== "panorama" && asset.assetSource === "local";
}

function getLocalStorageSafe() {
  if (typeof localStorage === "undefined") return null;

  return localStorage;
}

function cloneJsonValue<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function readPersistedLocalModelAssets() {
  const storage = getLocalStorageSafe();
  if (!storage) return [];

  try {
    const snapshot = storage.getItem(LOCAL_MODEL_LIBRARY_STORAGE_KEY);
    if (!snapshot) return [];

    const parsed = JSON.parse(snapshot);
    if (!Array.isArray(parsed)) return [];

    return parsed.filter(
      (asset): asset is DirectorAssetRef =>
        asset &&
        typeof asset.id === "string" &&
        typeof asset.fileName === "string" &&
        typeof asset.url === "string" &&
        isLocalModelLibraryAsset(asset)
    );
  } catch {
    return [];
  }
}

function writePersistedLocalModelAssets(assets: DirectorAssetRef[]) {
  const storage = getLocalStorageSafe();
  if (!storage) return;

  try {
    storage.setItem(LOCAL_MODEL_LIBRARY_STORAGE_KEY, JSON.stringify(assets.filter(isLocalModelLibraryAsset)));
  } catch {
    // Local model files can exceed browser storage limits; keep the current scene usable if persistence fails.
  }
}

function persistLocalModelAsset(asset: DirectorAssetRef) {
  if (!isLocalModelLibraryAsset(asset)) return;

  const persistedAssets = readPersistedLocalModelAssets().filter((item) => item.id !== asset.id);
  writePersistedLocalModelAssets([...persistedAssets, asset]);
}

function removePersistedLocalModelAsset(assetId: string) {
  writePersistedLocalModelAssets(readPersistedLocalModelAssets().filter((asset) => asset.id !== assetId));
}

/**
 * 把当前角色姿势写回「当前秒」的关键帧。
 *
 * 时间轴有角色轨道时，SceneRoot 每帧都用关键帧采样覆盖基础姿势；
 * 如果只改 `object.characterRig`，右侧点预设、拖关节滑杆看起来都毫无反应。
 * 这里和拖动变换一样：当前秒没有帧就补一帧，有就在原帧上改。
 */
function syncCharacterPoseToTimeline(
  state: DirectorRuntimeState,
  object: DirectorObject
): DirectorTimeline | undefined {
  const timeline = state.project.timeline;
  if (!timeline || object.kind !== "character") return timeline;

  const trackIndex = timeline.tracks.findIndex(
    (track) => track.kind === "object" && track.targetId === object.id
  );
  if (trackIndex < 0) return timeline;

  const track = timeline.tracks[trackIndex]!;
  const duration = Math.max(1, Number(timeline.duration) || 10);
  const time = Number(
    Math.min(duration, Math.max(0, state.timelineTime)).toFixed(3)
  );
  const existing = track.keyframes.find(
    (keyframe) => Math.abs(keyframe.time - time) <= 0.001
  );
  const keyframe: DirectorTimelineKeyframe = {
    id: existing?.id ?? `kf_pose_${object.id}_${Date.now().toString(36)}`,
    time,
    transform: cloneJsonValue(object.transform),
    posePresetId: object.characterRig?.posePresetId ?? "stand",
    poseControls: cloneJsonValue(object.characterRig?.controls ?? {}),
  };
  const keyframes = [
    ...track.keyframes.filter((item) => Math.abs(item.time - time) > 0.001),
    keyframe,
  ].sort((a, b) => a.time - b.time);

  return {
    ...timeline,
    tracks: timeline.tracks.map((item, index) =>
      index === trackIndex ? { ...track, keyframes } : item
    ),
  };
}

function syncPosesForObjects(
  state: DirectorRuntimeState,
  objects: DirectorObject[],
  targetIds: string[]
): DirectorTimeline | undefined {
  let timeline = state.project.timeline;
  for (const id of targetIds) {
    const object = objects.find((item) => item.id === id);
    if (!object) continue;
    timeline = syncCharacterPoseToTimeline(
      { ...state, project: { ...state.project, objects, timeline } },
      object
    );
  }
  return timeline;
}

function isDirectorProjectShape(value: unknown): value is DirectorProject {
  if (!value || typeof value !== "object") return false;

  const project = value as Partial<DirectorProject>;
  return (
    project.version === 1 &&
    Array.isArray(project.assets) &&
    Array.isArray(project.objects) &&
    Array.isArray(project.cameras) &&
    Boolean(project.scene) &&
    typeof project.scene?.backgroundColor === "string"
  );
}

function withPersistedLocalAssets(project: DirectorProject, includePersistedLocalAssets = false): DirectorProject {
  if (!includePersistedLocalAssets) return project;

  const persistedAssets = readPersistedLocalModelAssets();
  if (!persistedAssets.length) return project;

  const existingAssetIds = new Set(project.assets.map((asset) => asset.id));

  return {
    ...project,
    assets: [...project.assets, ...persistedAssets.filter((asset) => !existingAssetIds.has(asset.id))],
  };
}

function migrateDirectorProject(project: DirectorProject): DirectorProject {
  return {
    ...project,
    objects: project.objects.map((object) => {
      if (object.kind !== "character") return object;

      const rig = object.characterRig;
      if (rig?.rigType === "ue4-mannequin") return object;

      return {
        ...object,
        characterRig: {
          rigType: "ue4-mannequin",
          posePresetId: rig?.posePresetId ?? "stand",
          controls: rig?.controls ?? {},
        },
      };
    }),
  };
}

function extractPersistedDirectorState(state: DirectorRuntimeState): DirectorState {
  return cloneJsonValue({
    viewMode: state.viewMode,
    selectedObjectId: state.selectedObjectId,
    selectedObjectIds: state.selectedObjectIds,
    selectedCrowdId: state.selectedCrowdId,
    directorInspectorMode: state.directorInspectorMode,
    transformMode: state.transformMode,
    viewportAspectRatio: state.viewportAspectRatio,
    viewportRuleOfThirdsEnabled: state.viewportRuleOfThirdsEnabled,
    viewportPanelsCollapsed: state.viewportPanelsCollapsed,
    timelineOpen: state.timelineOpen,
    timelineTime: state.timelineTime,
    timelinePlaying: false,
    timelinePreviewCollapsed: state.timelinePreviewCollapsed,
    characterPanelTab: state.characterPanelTab,
    pathToolActive: false,
    pathDraft: null,
    project: state.project,
  });
}

function writePersistedDirectorState(state: DirectorState) {
  const storage = getLocalStorageSafe();
  if (!storage) return;

  try {
    storage.setItem(getDirectorSceneStorageKey(), JSON.stringify(state));
  } catch {
    // Keep the editor usable if the browser storage quota is exceeded.
  }
}

function createStateFromPersistedProject(project: DirectorProject, options: DirectorStateOptions = {}): DirectorState {
  return {
    ...DEFAULT_UI_STATE,
    project: withPersistedLocalAssets(migrateDirectorProject(cloneJsonValue(project)), options.includePersistedLocalAssets),
  };
}

function readPersistedDirectorState(options: DirectorStateOptions = {}): DirectorState | null {
  const storage = getLocalStorageSafe();
  if (!storage) return null;

  try {
    const snapshot = storage.getItem(getDirectorSceneStorageKey(options.persistenceScopeId));
    if (!snapshot) return null;

    const parsed = JSON.parse(snapshot) as unknown;

    if (isDirectorProjectShape(parsed)) {
      return createStateFromPersistedProject(parsed, options);
    }

    if (!parsed || typeof parsed !== "object") return null;

    const state = parsed as Partial<DirectorState>;
    if (!isDirectorProjectShape(state.project)) return null;

    return {
      viewMode: state.viewMode === "camera" ? "camera" : "director",
      selectedObjectId: typeof state.selectedObjectId === "string" ? state.selectedObjectId : null,
      selectedObjectIds: Array.isArray(state.selectedObjectIds)
        ? state.selectedObjectIds.filter((item): item is string => typeof item === "string")
        : [],
      selectedCrowdId: typeof state.selectedCrowdId === "string" ? state.selectedCrowdId : null,
      directorInspectorMode: state.directorInspectorMode === "scene" ? "scene" : "auto",
      transformMode:
        state.transformMode === "rotate" || state.transformMode === "scale" ? state.transformMode : "translate",
      viewportAspectRatio: state.viewportAspectRatio ?? "auto",
      viewportRuleOfThirdsEnabled: Boolean(state.viewportRuleOfThirdsEnabled),
      viewportPanelsCollapsed: Boolean(state.viewportPanelsCollapsed),
      timelineOpen: Boolean(state.timelineOpen),
      timelineTime: Math.max(0, Number(state.timelineTime) || 0),
      timelinePlaying: false,
      timelinePreviewCollapsed: state.timelinePreviewCollapsed ?? DEFAULT_UI_STATE.timelinePreviewCollapsed,
      characterPanelTab: state.characterPanelTab === "pose" ? "pose" : "properties",
      pathToolActive: false,
      pathDraft: null,
      project: withPersistedLocalAssets(
        migrateDirectorProject(cloneJsonValue(state.project)),
        options.includePersistedLocalAssets
      ),
    };
  } catch {
    return null;
  }
}

function createRuntimeStateFromPersistedState(state: DirectorState): DirectorRuntimeState {
  const snapshot = cloneJsonValue(state);

  return {
    ...snapshot,
    clipboard: [],
    clipboardPasteCount: 0,
    undoStack: [],
    undoBatchDepth: 0,
    undoBatchSnapshot: null,
    undoBatchHasTrackedChanges: false,
  };
}

function createUndoStackEntry(state: DirectorRuntimeState) {
  return extractPersistedDirectorState(state);
}

export function createDefaultDirectorProject({
  includePersistedLocalAssets = false,
}: {
  includePersistedLocalAssets?: boolean;
} = {}): DirectorProject {
  const camera: DirectorCameraShot = {
    id: "cam_1",
    name: formatSceneItemName("机位", 1),
    fov: DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT.fov,
    // 默认机位放在导演视角可见的位置，否则机位线框在视口后面，
    // 用户点对象树里的「机位01」后看不到手柄，会以为机位不能移动。
    transform: createTransform([2.2, 1.6, 2.2]),
    targetMode: "manual",
    target: [0, 1.05, 0],
    lastCaptureUrl: null,
    captures: [],
  };

  const role: DirectorObject = {
    id: "char_default_a",
    name: formatSceneItemName("角色", 1),
    kind: "character",
    visible: true,
    locked: false,
    bodyType: DEFAULT_CHARACTER_BODY_TYPE,
    color: "#4F8EF7",
    transform: createTransform([0, 0, 0]),
    characterRig: {
      rigType: "ue4-mannequin",
      posePresetId: "stand",
      controls: {},
    },
  };

  const cameraObject: DirectorObject = {
    id: "cam_object_1",
    name: camera.name,
    kind: "camera",
    visible: true,
    locked: false,
    linkedCameraId: camera.id,
    transform: camera.transform,
  };

  return {
    version: 1,
    scene: DEFAULT_SCENE,
    assets: includePersistedLocalAssets ? readPersistedLocalModelAssets() : [],
    objects: [role, cameraObject],
    cameras: [camera],
    activeCameraId: camera.id,
    panoramaAssetId: null,
  };
}

export function createInitialDirectorState(options: DirectorStateOptions = {}): DirectorState {
  const persistedState = options.includePersistedScene ? readPersistedDirectorState(options) : null;

  if (persistedState) {
    return persistedState;
  }

  return {
    ...DEFAULT_UI_STATE,
    project: createDefaultDirectorProject({ includePersistedLocalAssets: options.includePersistedLocalAssets }),
  };
}

function updateObjectById(
  objects: DirectorObject[],
  id: string,
  updater: (item: DirectorObject) => DirectorObject
) {
  return objects.map((item) => (item.id === id ? updater(item) : item));
}

function createCameraPair(project: DirectorProject, snapshot?: CameraShotSnapshot) {
  const index = project.cameras.length + 1;
  const cameraId = getNextSequentialId(project.cameras.map((item) => item.id), "cam_", index);
  const objectId = getNextSequentialId(project.objects.map((item) => item.id), "cam_object_", index);
  const transform = createTransform(snapshot ? getCameraRigPositionFromViewSnapshot(snapshot) : [index * 1.2, 2.2, 9]);
  const camera: DirectorCameraShot = {
    id: cameraId, name: formatSceneItemName("机位", index), fov: snapshot?.fov ?? 50,
    transform, targetMode: "manual", target: snapshot?.target ?? [0, 1.2, 0], lastCaptureUrl: null, captures: [],
  };
  const object: DirectorObject = {
    id: objectId, name: camera.name, kind: "camera", visible: true, locked: false, linkedCameraId: cameraId, transform,
  };
  return { camera, object };
}

function getNextCharacterColor(objects: DirectorObject[]) {
  const usedColors = new Set(objects.filter((item) => item.kind === "character").map((item) => item.color));
  const unusedColor = CHARACTER_COLOR_PALETTE.find((color) => !usedColors.has(color));

  if (unusedColor) return unusedColor;

  const characterCount = objects.filter((item) => item.kind === "character").length;
  return CHARACTER_COLOR_PALETTE[characterCount % CHARACTER_COLOR_PALETTE.length];
}

function getGeometryPrimitiveLabel(geometryType: GeometryPrimitiveType) {
  return GEOMETRY_PRIMITIVE_OPTIONS.find((option) => option.type === geometryType)?.label ?? "几何模型";
}

function getAddedModelColumnOffset(index: number) {
  const side = index % 2 === 1 ? -1 : 1;
  const step = Math.ceil(index / 2);

  return side * step * ADDED_MODEL_WORLD_SPACING;
}

function getCrowdCharacterPositions(rows: number, columns: number, spacing: number) {
  const safeRows = Math.max(1, rows);
  const safeColumns = Math.max(1, columns);
  const safeSpacing = Math.max(0.1, spacing);
  const xOffset = ((safeColumns - 1) * safeSpacing) / 2;
  const zOffset = ((safeRows - 1) * safeSpacing) / 2;
  const positions: Array<[number, number, number]> = [];

  for (let rowIndex = 0; rowIndex < safeRows; rowIndex += 1) {
    for (let columnIndex = 0; columnIndex < safeColumns; columnIndex += 1) {
      positions.push([
        Number((columnIndex * safeSpacing - xOffset).toFixed(4)),
        0,
        Number((rowIndex * safeSpacing - zOffset).toFixed(4)),
      ]);
    }
  }

  return positions;
}

function getCrowdCharacterOffset(objects: DirectorObject[], spacing: number): [number, number, number] {
  const safeSpacing = Math.max(0.1, spacing);
  const characterPositions = objects
    .filter((item) => item.kind === "character")
    .map((item) => item.transform.position);
  const maxZ = characterPositions.length ? Math.max(...characterPositions.map((position) => position[2])) : 0;

  return [0, 0, Number((maxZ + safeSpacing * 2).toFixed(4))];
}

function formatCrowdLabel(rows: number, columns: number) {
  return `群众（${rows}x${columns}）`;
}

function buildPresetCharacterObject(
  state: DirectorRuntimeState,
  bodyType: CharacterBodyType,
  position: [number, number, number],
  crowdMetadata?: {
    crowdId: string;
    crowdLabel: string;
  }
) {
  const characterCount = state.project.objects.filter((item) => item.kind === "character").length;
  const characterIndex = characterCount + 1;
  const objectId = getNextSequentialId(
    state.project.objects.map((item) => item.id),
    "char_preset_",
    characterIndex
  );
  const normalizedBodyType = normalizeBodyType(bodyType);

  return {
    id: objectId,
    name: formatSceneItemName("角色", characterIndex),
    kind: "character" as const,
    visible: true,
    locked: false,
    bodyType: normalizedBodyType,
    color: getNextCharacterColor(state.project.objects),
    crowdId: crowdMetadata?.crowdId,
    crowdLabel: crowdMetadata?.crowdLabel,
    transform: createTransform(position),
    characterRig: {
      rigType: "ue4-mannequin" as const,
      posePresetId: "stand",
      controls: {},
    },
  } satisfies DirectorObject;
}

function formatCameraCaptureName(cameraName: string, captureIndex: number) {
  return `${cameraName}-截图${String(captureIndex).padStart(2, "0")}`;
}

function buildCameraCaptures(camera: DirectorCameraShot, dataUrls: string[]) {
  const existingCaptures = camera.captures ?? [];

  return dataUrls.map((dataUrl, indexOffset): DirectorCameraCapture => {
    const captureIndex = existingCaptures.length + indexOffset + 1;

    return {
      id: `${camera.id}-capture-${String(captureIndex).padStart(2, "0")}`,
      index: captureIndex,
      name: formatCameraCaptureName(camera.name, captureIndex),
      dataUrl,
    };
  });
}

function createDisplayNameFromFileName(fileName: string) {
  return fileName.replace(/\.(fbx|obj|jpe?g|png|webp)$/i, "");
}

function createSceneObjectFromAsset(asset: DirectorAssetRef, existingObjects: DirectorObject[]) {
  const nextObjectId = getNextSequentialId(
    existingObjects.map((item) => item.id),
    "obj_",
    existingObjects.length + 1
  );

  return {
    id: nextObjectId,
    name: asset.name ?? createDisplayNameFromFileName(asset.fileName),
    kind: asset.kind,
    visible: true,
    locked: false,
    assetRefId: asset.id,
    transform: createTransform([0, 0, 0]),
  } satisfies DirectorObject;
}

function refreshCamerasFocusedOnObject(cameras: DirectorCameraShot[], object: DirectorObject) {
  return cameras.map((camera) =>
    camera.targetMode === "object" && camera.targetObjectId === object.id
      ? {
          ...camera,
          target: getDirectorObjectFocusTarget(object),
        }
      : camera
  );
}

function refreshCamerasFocusedOnObjects(
  cameras: DirectorCameraShot[],
  objects: DirectorObject[],
  focusedObjectIds: Iterable<string>
) {
  const focusedIdSet = new Set(focusedObjectIds);
  if (focusedIdSet.size === 0) return cameras;

  const objectsById = new Map(objects.map((item) => [item.id, item]));

  return cameras.map((camera) => {
    if (camera.targetMode !== "object" || !camera.targetObjectId || !focusedIdSet.has(camera.targetObjectId)) {
      return camera;
    }

    const targetObject = objectsById.get(camera.targetObjectId);
    if (!targetObject) {
      return {
        ...camera,
        targetMode: "manual" as const,
        targetObjectId: null,
      };
    }

    return {
      ...camera,
      target: getDirectorObjectFocusTarget(targetObject),
    };
  });
}

function getCrowdMemberObjects(objects: DirectorObject[], crowdId: string) {
  return objects.filter((item) => item.kind === "character" && item.crowdId === crowdId);
}

function getCrowdMemberIds(objects: DirectorObject[], crowdId: string) {
  return getCrowdMemberObjects(objects, crowdId).map((item) => item.id);
}

export function getCrowdAnchorTransform(objects: DirectorObject[], crowdId: string): DirectorTransform | null {
  const crowdMembers = getCrowdMemberObjects(objects, crowdId);
  if (!crowdMembers.length) return null;

  const position = crowdMembers.reduce(
    (accumulator, item) => {
      accumulator[0] += item.transform.position[0];
      accumulator[1] += item.transform.position[1];
      accumulator[2] += item.transform.position[2];
      return accumulator;
    },
    [0, 0, 0] as [number, number, number]
  );
  const memberCount = crowdMembers.length;
  const anchorPosition = roundTransformTuple([
    position[0] / memberCount,
    position[1] / memberCount,
    position[2] / memberCount,
  ]);
  const referenceMember = crowdMembers[0];

  return createTransform(
    anchorPosition,
    [...referenceMember.transform.rotation] as [number, number, number],
    [...referenceMember.transform.scale] as [number, number, number]
  );
}

function getNextCrowdId(objects: DirectorObject[]) {
  return getNextSequentialId(
    objects.map((item) => item.crowdId).filter((item): item is string => typeof item === "string"),
    "crowd_",
    1
  );
}

function applyCrowdTransformPatch(
  objects: DirectorObject[],
  crowdId: string,
  patch: Partial<DirectorTransform>
) {
  const anchor = getCrowdAnchorTransform(objects, crowdId);
  if (!anchor) {
    return {
      objects,
      changedObjectIds: [],
    };
  }

  const nextPosition = patch.position ?? anchor.position;
  const nextRotation = patch.rotation ?? anchor.rotation;
  const nextScale = patch.scale ?? anchor.scale;
  const deltaRotation: [number, number, number] = [
    nextRotation[0] - anchor.rotation[0],
    nextRotation[1] - anchor.rotation[1],
    nextRotation[2] - anchor.rotation[2],
  ];
  const scaleRatio: [number, number, number] = [
    anchor.scale[0] === 0 ? 1 : nextScale[0] / anchor.scale[0],
    anchor.scale[1] === 0 ? 1 : nextScale[1] / anchor.scale[1],
    anchor.scale[2] === 0 ? 1 : nextScale[2] / anchor.scale[2],
  ];
  const anchorPosition = anchor.position;
  const changedObjectIds = getCrowdMemberIds(objects, crowdId);
  const changedIdSet = new Set(changedObjectIds);

  return {
    changedObjectIds,
    objects: objects.map((item) => {
      if (!changedIdSet.has(item.id)) return item;

      const offsetX = (item.transform.position[0] - anchorPosition[0]) * scaleRatio[0];
      const offsetY = (item.transform.position[1] - anchorPosition[1]) * scaleRatio[1];
      const offsetZ = (item.transform.position[2] - anchorPosition[2]) * scaleRatio[2];
      const cosX = Math.cos(deltaRotation[0]);
      const sinX = Math.sin(deltaRotation[0]);
      const cosY = Math.cos(deltaRotation[1]);
      const sinY = Math.sin(deltaRotation[1]);
      const cosZ = Math.cos(deltaRotation[2]);
      const sinZ = Math.sin(deltaRotation[2]);

      const x1 = offsetX;
      const y1 = offsetY * cosX - offsetZ * sinX;
      const z1 = offsetY * sinX + offsetZ * cosX;

      const x2 = x1 * cosY + z1 * sinY;
      const y2 = y1;
      const z2 = -x1 * sinY + z1 * cosY;

      const x3 = x2 * cosZ - y2 * sinZ;
      const y3 = x2 * sinZ + y2 * cosZ;
      const z3 = z2;

      return {
        ...item,
        transform: {
          position: roundTransformTuple([
            nextPosition[0] + x3,
            nextPosition[1] + y3,
            nextPosition[2] + z3,
          ]),
          rotation: roundTransformTuple([
            item.transform.rotation[0] + deltaRotation[0],
            item.transform.rotation[1] + deltaRotation[1],
            item.transform.rotation[2] + deltaRotation[2],
          ]),
          scale: roundTransformTuple([
            item.transform.scale[0] * scaleRatio[0],
            item.transform.scale[1] * scaleRatio[1],
            item.transform.scale[2] * scaleRatio[2],
          ]),
        },
      };
    }),
  };
}

function getOrderedSelectedObjectIds(state: DirectorState) {
  if (state.selectedObjectIds.length) return state.selectedObjectIds;
  return state.selectedObjectId ? [state.selectedObjectId] : [];
}

function createObjectIdForDuplicate(existingObjects: DirectorObject[], source: DirectorObject) {
  if (source.kind === "camera") {
    return getNextSequentialId(
      existingObjects.map((item) => item.id),
      "cam_object_",
      existingObjects.filter((item) => item.kind === "camera").length + 1
    );
  }

  if (source.kind === "character") {
    return getNextSequentialId(
      existingObjects.map((item) => item.id),
      "char_paste_",
      existingObjects.filter((item) => item.kind === "character").length + 1
    );
  }

  if (source.geometryType) {
    return getNextSequentialId(
      existingObjects.map((item) => item.id),
      `geo_${source.geometryType}_copy_`,
      existingObjects.length + 1
    );
  }

  return getNextSequentialId(existingObjects.map((item) => item.id), "obj_", existingObjects.length + 1);
}

function applyPositionOffset(position: [number, number, number], offset: number): [number, number, number] {
  return [position[0] + offset, position[1], position[2] + offset];
}

function applyOffsetToTransform(transform: DirectorTransform, offset: number): DirectorTransform {
  return {
    ...transform,
    position: applyPositionOffset(transform.position, offset),
  };
}

function buildClipboardEntries(state: DirectorState): DirectorClipboardEntry[] {
  const selectedObjectIds = getOrderedSelectedObjectIds(state);
  if (!selectedObjectIds.length) return [];

  return selectedObjectIds.flatMap((objectId) => {
    const object = state.project.objects.find((item) => item.id === objectId);
    if (!object) return [];

    const camera =
      object.kind === "camera" && object.linkedCameraId
        ? state.project.cameras.find((item) => item.id === object.linkedCameraId)
        : undefined;

    return [
      {
        object: cloneJsonValue(object),
        camera: camera ? cloneJsonValue(camera) : undefined,
      },
    ];
  });
}

function pasteClipboardEntries(state: DirectorRuntimeState): DirectorRuntimeState {
  if (state.clipboard.length === 0) return state;

  const pasteIteration = state.clipboardPasteCount + 1;
  const offset = COPY_PASTE_POSITION_OFFSET * pasteIteration;
  const nextObjects = [...state.project.objects];
  const nextCameras = [...state.project.cameras];
  const idMap = new Map<string, string>();
  const crowdIdMap = new Map<string, string>();
  const pastedObjectIds: string[] = [];

  function getPastedCrowdId(sourceCrowdId: string) {
    const existing = crowdIdMap.get(sourceCrowdId);
    if (existing) return existing;

    const nextCrowdId = getNextCrowdId(nextObjects);
    crowdIdMap.set(sourceCrowdId, nextCrowdId);
    return nextCrowdId;
  }

  state.clipboard.forEach((entry) => {
    if (entry.object.kind === "camera" && entry.camera) {
      const cameraIndex = nextCameras.length + 1;
      const nextCameraId = getNextSequentialId(
        nextCameras.map((item) => item.id),
        "cam_",
        cameraIndex
      );
      const nextObjectId = createObjectIdForDuplicate(nextObjects, entry.object);
      idMap.set(entry.object.id, nextObjectId);
      if (entry.object.linkedCameraId) {
        idMap.set(entry.object.linkedCameraId, nextCameraId);
      }

      const targetObjectId = entry.camera.targetObjectId ? idMap.get(entry.camera.targetObjectId) : null;
      const nextCamera: DirectorCameraShot = {
        ...entry.camera,
        id: nextCameraId,
        name: formatSceneItemName("机位", cameraIndex),
        transform: applyOffsetToTransform(entry.camera.transform, offset),
        target:
          entry.camera.targetMode === "manual" ? applyPositionOffset(entry.camera.target, offset) : entry.camera.target,
        targetObjectId: targetObjectId ?? entry.camera.targetObjectId ?? null,
        captures: [],
        lastCaptureUrl: null,
      };
      const nextCameraObject: DirectorObject = {
        ...entry.object,
        id: nextObjectId,
        name: nextCamera.name,
        linkedCameraId: nextCamera.id,
        transform: nextCamera.transform,
      };

      nextCameras.push(nextCamera);
      nextObjects.push(nextCameraObject);
      pastedObjectIds.push(nextObjectId);
      return;
    }

    const nextObjectId = createObjectIdForDuplicate(nextObjects, entry.object);
    idMap.set(entry.object.id, nextObjectId);
    const nextCharacterCount =
      entry.object.kind === "character" ? nextObjects.filter((item) => item.kind === "character").length + 1 : null;
    const duplicatedObject: DirectorObject = {
      ...entry.object,
      id: nextObjectId,
      name:
        entry.object.kind === "character" && nextCharacterCount
          ? formatSceneItemName("角色", nextCharacterCount)
          : entry.object.name,
      crowdId: entry.object.crowdId ? getPastedCrowdId(entry.object.crowdId) : entry.object.crowdId,
      transform: applyOffsetToTransform(entry.object.transform, offset),
    };

    nextObjects.push(duplicatedObject);
    pastedObjectIds.push(nextObjectId);
  });

  const nextObjectsById = new Map(nextObjects.map((item) => [item.id, item]));
  const normalizedCameras = nextCameras.map((camera) => {
    if (camera.targetMode !== "object" || !camera.targetObjectId) return camera;

    const mappedTargetObjectId = idMap.get(camera.targetObjectId) ?? camera.targetObjectId;
    const targetObject = nextObjectsById.get(mappedTargetObjectId);
    if (!targetObject) {
      return {
        ...camera,
        targetMode: "manual" as const,
        targetObjectId: null,
      };
    }

    return {
      ...camera,
      targetObjectId: mappedTargetObjectId,
      target: getDirectorObjectFocusTarget(targetObject),
    };
  });
  const lastPastedObject = pastedObjectIds.length
    ? nextObjects.find((item) => item.id === pastedObjectIds[pastedObjectIds.length - 1])
    : null;
  const pastedCrowdIds = Array.from(
    new Set(
      pastedObjectIds
        .map((objectId) => nextObjects.find((item) => item.id === objectId)?.crowdId)
        .filter((crowdId): crowdId is string => typeof crowdId === "string")
    )
  );

  return {
    ...state,
    selectedObjectId: pastedObjectIds[pastedObjectIds.length - 1] ?? null,
    selectedObjectIds: pastedObjectIds,
    selectedCrowdId: pastedCrowdIds.length === 1 ? pastedCrowdIds[0] : null,
    directorInspectorMode: "auto",
    clipboardPasteCount: pasteIteration,
    project: {
      ...state.project,
      objects: nextObjects,
      cameras: normalizedCameras,
      activeCameraId:
        lastPastedObject?.kind === "camera"
          ? lastPastedObject.linkedCameraId ?? state.project.activeCameraId
          : state.project.activeCameraId,
    },
  };
}

function isSameDirectorState(a: DirectorState, b: DirectorState) {
  return JSON.stringify(a) === JSON.stringify(b);
}

function trimUndoStack(stack: DirectorState[]) {
  return stack.length > UNDO_STACK_LIMIT ? stack.slice(stack.length - UNDO_STACK_LIMIT) : stack;
}

export const useDirectorStore = create<DirectorStore>((set, get) => {
  const initialRuntimeState = createRuntimeStateFromPersistedState(
    createInitialDirectorState({ includePersistedLocalAssets: true, includePersistedScene: true })
  );

  function commitMutation(
    updater: (state: DirectorRuntimeState) => DirectorRuntimeState,
    options: { trackUndo?: boolean; persist?: boolean } = {}
  ) {
    const { trackUndo = true, persist = true } = options;

    set((state) => {
      const currentState = state as DirectorRuntimeState;
      const previousSnapshot = createUndoStackEntry(currentState);
      const nextState = updater(currentState);
      const nextSnapshot = extractPersistedDirectorState(nextState);
      const didChange = !isSameDirectorState(previousSnapshot, nextSnapshot);

      if (!didChange) {
        return {
          ...nextState,
          undoStack: trackUndo ? currentState.undoStack : nextState.undoStack,
          undoBatchDepth: nextState.undoBatchDepth,
          undoBatchSnapshot: nextState.undoBatchSnapshot,
          undoBatchHasTrackedChanges: nextState.undoBatchHasTrackedChanges,
        };
      }

      const shouldCaptureUndoBatchSnapshot =
        trackUndo && currentState.undoBatchDepth > 0 && currentState.undoBatchSnapshot === null;
      const nextUndoStack =
        trackUndo && currentState.undoBatchDepth === 0
          ? trimUndoStack([...currentState.undoStack, previousSnapshot])
          : nextState.undoStack;
      const runtimeState: DirectorRuntimeState = {
        ...nextState,
        undoStack: nextUndoStack,
        undoBatchSnapshot: shouldCaptureUndoBatchSnapshot ? previousSnapshot : nextState.undoBatchSnapshot,
        undoBatchHasTrackedChanges:
          trackUndo && currentState.undoBatchDepth > 0 ? true : nextState.undoBatchHasTrackedChanges,
      };

      if (persist) {
        writePersistedDirectorState(extractPersistedDirectorState(runtimeState));
      }

      return runtimeState;
    });
  }

  function commitUiMutation(
    updater: (state: DirectorRuntimeState) => DirectorRuntimeState,
    persist = true
  ) {
    commitMutation(updater, { trackUndo: false, persist });
  }

  return {
    ...initialRuntimeState,
    beginUndoBatch: () => {
      set((state) => {
        const currentState = state as DirectorRuntimeState;

        return {
          ...currentState,
          undoBatchDepth: currentState.undoBatchDepth + 1,
          undoBatchSnapshot: currentState.undoBatchDepth === 0 ? createUndoStackEntry(currentState) : currentState.undoBatchSnapshot,
          undoBatchHasTrackedChanges: currentState.undoBatchDepth === 0 ? false : currentState.undoBatchHasTrackedChanges,
        };
      });
    },
    endUndoBatch: () => {
      set((state) => {
        const currentState = state as DirectorRuntimeState;
        if (currentState.undoBatchDepth === 0) return currentState;

        const nextUndoBatchDepth = currentState.undoBatchDepth - 1;
        if (nextUndoBatchDepth > 0) {
          return {
            ...currentState,
            undoBatchDepth: nextUndoBatchDepth,
          };
        }

        const currentSnapshot = extractPersistedDirectorState(currentState);
        const shouldPushUndoEntry =
          currentState.undoBatchHasTrackedChanges &&
          currentState.undoBatchSnapshot !== null &&
          !isSameDirectorState(currentState.undoBatchSnapshot, currentSnapshot);

        return {
          ...currentState,
          undoStack: shouldPushUndoEntry
            ? trimUndoStack([...currentState.undoStack, currentState.undoBatchSnapshot!])
            : currentState.undoStack,
          undoBatchDepth: 0,
          undoBatchSnapshot: null,
          undoBatchHasTrackedChanges: false,
        };
      });
    },
    setTransformMode: (mode) =>
      commitUiMutation((state) => ({
        ...state,
        transformMode: mode,
      })),
    setViewportAspectRatio: (ratio) =>
      commitUiMutation((state) => ({
        ...state,
        viewportAspectRatio: ratio,
      })),
    setViewportRuleOfThirdsEnabled: (enabled) =>
      commitUiMutation((state) => ({
        ...state,
        viewportRuleOfThirdsEnabled: enabled,
      })),
    toggleViewportPanelsCollapsed: () =>
      commitUiMutation((state) => ({
        ...state,
        viewportPanelsCollapsed: !state.viewportPanelsCollapsed,
      })),
    setViewportPanelsCollapsed: (collapsed) =>
      commitUiMutation((state) => ({
        ...state,
        viewportPanelsCollapsed: collapsed,
      })),
    setTimelineOpen: (open) =>
      commitUiMutation((state) => ({
        ...state,
        timelineOpen: open,
        timelinePlaying: open ? state.timelinePlaying : false,
      })),
    setTimelinePreviewCollapsed: (collapsed) =>
      commitUiMutation((state) => ({
        ...state,
        timelinePreviewCollapsed: collapsed,
      })),
    setTimelineTime: (time) =>
      // 播放时每帧都会调用：不落 localStorage，否则 30fps 写整份工程会拖慢拖拽。
      commitUiMutation((state) => {
        const duration = Math.max(1, Number(state.project.timeline?.duration) || 10);
        return {
          ...state,
          timelineTime: Math.min(duration, Math.max(0, Number(time) || 0)),
        };
      }, false),
    setTimelinePlaying: (playing) =>
      commitUiMutation((state) => ({
        ...state,
        timelinePlaying: playing,
      }), false),
    setCharacterPanelTab: (tab) =>
      commitUiMutation((state) => ({
        ...state,
        characterPanelTab: tab,
      })),
    setTimelineDuration: (duration) =>
      commitMutation((state) => {
        const nextDuration = Math.min(120, Math.max(1, Number(duration) || 10));
        const timeline = state.project.timeline ?? { duration: nextDuration, tracks: [] };
        return {
          ...state,
          timelineTime: Math.min(state.timelineTime, nextDuration),
          project: {
            ...state.project,
            timeline: { ...timeline, duration: nextDuration },
          },
        };
      }),
    setPathToolActive: (active) =>
      commitUiMutation((state) => ({
        ...state,
        viewMode: active ? "director" : state.viewMode,
        pathToolActive: active,
        pathDraft: active ? state.pathDraft : null,
      }), false),
    setPathDraft: (draft) =>
      commitUiMutation((state) => ({
        ...state,
        pathDraft: draft,
      }), false),
    updatePathDraft: (patch) =>
      commitUiMutation((state) =>
        state.pathDraft
          ? {
              ...state,
              pathDraft: { ...state.pathDraft, ...patch },
            }
          : state, false),
    applyPathDraft: () =>
      commitMutation((state) => {
        const draft = state.pathDraft;
        if (!draft) return state;
        const object = state.project.objects.find(
          (item) => item.id === draft.objectId && isCameraFocusableObject(item) && !item.locked
        );
        if (!object) return state;

        const preset =
          MANNEQUIN_POSE_PRESETS.find((item) => item.id === draft.motion) ??
          MANNEQUIN_POSE_PRESETS[0]!;
        const timeline = state.project.timeline ?? { duration: 10, tracks: [] };
        const duration = Math.min(60, Math.max(1, Number(draft.duration) || 5));
        const startTime = Number(
          Math.min(Math.max(1, timeline.duration), Math.max(0, state.timelineTime)).toFixed(3)
        );
        const endTime = Number((startTime + duration).toFixed(3));
        const trackId = `object:${object.id}`;
        const existingTrack = timeline.tracks.find((track) => track.id === trackId);
        const startTransform: DirectorTransform = {
          ...cloneJsonValue(object.transform),
          position: [...draft.from],
        };
        const endTransform: DirectorTransform = {
          ...cloneJsonValue(object.transform),
          position: [...draft.to],
        };
        // 让角色面朝行进方向；否则路径只平移，身体还是原来的朝向。
        const facingRotation = object.kind === "character" ? getPathFacingRotation(
          draft.from,
          draft.to,
          startTransform.rotation
        ) : null;
        if (facingRotation) {
          startTransform.rotation = facingRotation;
          endTransform.rotation = [...facingRotation] as [number, number, number];
        }
        const stamp = Date.now().toString(36);
        const startKeyframe: DirectorTimelineKeyframe = {
          id: `kf_path_start_${object.id}_${stamp}`,
          time: startTime,
          transform: startTransform,
          ...(object.kind === "character" && { posePresetId: draft.motion, poseControls: { ...preset.controls } }),
        };
        const endKeyframe: DirectorTimelineKeyframe = {
          id: `kf_path_end_${object.id}_${stamp}`,
          time: endTime,
          transform: endTransform,
          ...(object.kind === "character" && { posePresetId: draft.motion, poseControls: { ...preset.controls } }),
        };
        const keptKeyframes = (existingTrack?.keyframes ?? []).filter(
          (keyframe) =>
            keyframe.time < startTime - 0.001 || keyframe.time > endTime + 0.001
        );
        const keyframes = [...keptKeyframes, startKeyframe, endKeyframe].sort(
          (a, b) => a.time - b.time
        );
        const track: DirectorTimelineTrack = {
          id: trackId,
          kind: "object",
          targetId: object.id,
          name: object.name,
          keyframes,
        };
        const tracks = existingTrack
          ? timeline.tracks.map((item) => (item.id === trackId ? track : item))
          : [...timeline.tracks, track];
        const onlyCharacterTrack = timeline.tracks.every(
          (item) => item.targetId === object.id
        );
        const nextDuration =
          startTime === 0 && onlyCharacterTrack
            ? Math.max(1, endTime)
            : Math.max(timeline.duration, endTime);
        const nextObjects = updateObjectById(state.project.objects, object.id, (item) => ({
          ...item,
          transform: {
            ...item.transform,
            position: [...draft.from],
            rotation: facingRotation
              ? ([...facingRotation] as [number, number, number])
              : item.transform.rotation,
          },
          characterRig: item.characterRig
            ? {
                ...item.characterRig,
                posePresetId: draft.motion,
                controls: { ...preset.controls },
              }
            : item.characterRig,
        }));

        const selectedCamera = state.project.cameras.find((item) => item.id === state.project.activeCameraId) ?? state.project.cameras[0];
        const [x, y, z] = draft.from;
        const fallback = selectedCamera ? null : createCameraPair(state.project, {
          position: [x + 2.2, y + 1.6, z + 2.2], target: getDirectorObjectFocusTarget({ ...object, transform: startTransform }), fov: 50,
        });
        const camera = selectedCamera ?? fallback?.camera;
        if (!camera) return state;
        const followedTimeline = withCameraFollow({ ...timeline, duration: nextDuration, tracks }, camera, object, startTime, endTime);

        return {
          ...state,
          pathToolActive: false,
          pathDraft: null,
          selectedObjectId: object.id,
          selectedObjectIds: [object.id],
          selectedCrowdId: null,
          viewMode: "camera",
          timelineOpen: true,
          timelineTime: startTime,
          timelinePlaying: true,
          project: {
            ...state.project,
            objects: fallback ? [...nextObjects, fallback.object] : nextObjects,
            cameras: fallback ? [...state.project.cameras, camera] : state.project.cameras,
            activeCameraId: camera.id,
            timeline: followedTimeline,
          },
        };
      }),
    animateObjectPath: (id, to, duration, startTime, motion) =>
      commitMutation((state) => {
        const object = state.project.objects.find((item) => item.id === id);
        if (!object) return state;
        const timeline = state.project.timeline ?? { duration: 10, tracks: [] };
        const durationValue = Math.min(60, Math.max(1, Number(duration) || 5));
        const start = Number(
          Math.min(
            Math.max(1, timeline.duration),
            Math.max(0, Number.isFinite(Number(startTime)) ? Number(startTime) : state.timelineTime)
          ).toFixed(3)
        );
        const end = Number((start + durationValue).toFixed(3));
        const trackId = `object:${object.id}`;
        const existingTrack = timeline.tracks.find((track) => track.id === trackId);
        const sampled = sampleObjectAtTime(object, timeline, start);
        const startTransform = cloneJsonValue(sampled.transform);
        const endTransform: DirectorTransform = {
          ...cloneJsonValue(startTransform),
          position: [...to],
        };
        const facingRotation = getPathFacingRotation(
          startTransform.position,
          to,
          startTransform.rotation
        );
        if (facingRotation) {
          startTransform.rotation = facingRotation;
          endTransform.rotation = [...facingRotation] as [number, number, number];
        }
        const presetId =
          motion ?? (object.kind === "character" ? "walk" : undefined);
        const preset = presetId
          ? MANNEQUIN_POSE_PRESETS.find((item) => item.id === presetId)
          : undefined;
        const poseFields =
          object.kind === "character" && presetId
            ? {
                posePresetId: presetId,
                poseControls: { ...(preset?.controls ?? {}) },
              }
            : {};
        const stamp = Date.now().toString(36);
        const keyframes: DirectorTimelineKeyframe[] = [
          ...(existingTrack?.keyframes ?? []).filter(
            (keyframe) => keyframe.time < start - 0.001 || keyframe.time > end + 0.001
          ),
          {
            id: `kf_move_start_${object.id}_${stamp}`,
            time: start,
            transform: startTransform,
            ...poseFields,
          },
          {
            id: `kf_move_end_${object.id}_${stamp}`,
            time: end,
            transform: endTransform,
            ...poseFields,
          },
        ].sort((a, b) => a.time - b.time);
        const track: DirectorTimelineTrack = {
          id: trackId,
          kind: "object",
          targetId: object.id,
          name: object.name,
          keyframes,
        };
        const tracks = existingTrack
          ? timeline.tracks.map((item) => (item.id === trackId ? track : item))
          : [...timeline.tracks, track];
        const onlyCharacterTrack = timeline.tracks.every(
          (item) => item.targetId === object.id
        );
        const nextDuration =
          start === 0 && onlyCharacterTrack
            ? Math.max(1, end)
            : Math.max(timeline.duration, end);

        return {
          ...state,
          timelineOpen: true,
          timelineTime: start,
          project: {
            ...state.project,
            objects: updateObjectById(state.project.objects, object.id, (item) => ({
              ...item,
              transform: startTransform,
              characterRig:
                item.characterRig && presetId
                  ? {
                      ...item.characterRig,
                      posePresetId: presetId,
                      controls: { ...(preset?.controls ?? {}) },
                    }
                  : item.characterRig,
            })),
            timeline: { ...timeline, duration: nextDuration, tracks },
          },
        };
      }),
    animateCameraFollow: (cameraId, targetObjectId, duration, startTime, offset) =>
      commitMutation((state) => {
        const camera = state.project.cameras.find((item) => item.id === cameraId);
        const target = state.project.objects.find((item) => item.id === targetObjectId);
        if (!camera || !target) return state;
        const timeline = state.project.timeline ?? { duration: 10, tracks: [] };
        const durationValue = Math.min(60, Math.max(1, Number(duration) || 5));
        const start = Number(
          Math.min(
            Math.max(1, timeline.duration),
            Math.max(0, Number.isFinite(Number(startTime)) ? Number(startTime) : state.timelineTime)
          ).toFixed(3)
        );
        const end = Number((start + durationValue).toFixed(3));
        return {
          ...state,
          viewMode: "camera",
          timelineOpen: true,
          timelineTime: start,
          timelinePlaying: true,
          project: {
            ...state.project,
            activeCameraId: camera.id,
            timeline: withCameraFollow(timeline, camera, target, start, end, offset),
          },
        };
      }),
    addTimelineKeyframe: (kind, targetId) =>
      commitMutation((state) => {
        const timeline = state.project.timeline ?? { duration: 10, tracks: [] };
        const duration = Math.max(1, Number(timeline.duration) || 10);
        const time = Number(Math.min(duration, Math.max(0, state.timelineTime)).toFixed(3));
        const target =
          kind === "object"
            ? state.project.objects.find((item) => item.id === targetId)
            : state.project.cameras.find((item) => item.id === targetId);
        if (!target) return state;

        const trackId = `${kind}:${targetId}`;
        const track = timeline.tracks.find((item) => item.id === trackId);
        const name = target.name || (kind === "camera" ? "机位" : "物体");
        const keyframe: DirectorTimelineKeyframe = {
          id: `kf_${kind}_${targetId}_${Date.now().toString(36)}`,
          time,
          transform: cloneJsonValue(target.transform),
          ...(kind === "camera"
            ? {
                target: [...((target as (typeof state.project.cameras)[number]).target)] as [number, number, number],
                fov: (target as (typeof state.project.cameras)[number]).fov,
              }
            : {
                posePresetId:
                  (target as DirectorObject).kind === "character"
                    ? (target as DirectorObject).characterRig?.posePresetId ?? "stand"
                    : null,
                poseControls:
                  (target as DirectorObject).kind === "character"
                    ? cloneJsonValue(
                        (target as DirectorObject).characterRig?.controls ?? {}
                      )
                    : undefined,
              }),
        };
        const keyframes = [
          ...(track?.keyframes ?? []).filter((item) => Math.abs(item.time - time) > 0.001),
          keyframe,
        ].sort((a, b) => a.time - b.time);
        const nextTrack: DirectorTimelineTrack = {
          id: trackId,
          kind,
          targetId,
          name,
          keyframes,
        };
        const tracks = track
          ? timeline.tracks.map((item) => (item.id === trackId ? nextTrack : item))
          : [...timeline.tracks, nextTrack];
        return {
          ...state,
          project: {
            ...state.project,
            timeline: { ...timeline, tracks },
          },
        };
      }),
    removeTimelineKeyframe: (kind, targetId, keyframeId) =>
      commitMutation((state) => {
        const timeline = state.project.timeline;
        if (!timeline) return state;
        const trackId = `${kind}:${targetId}`;
        const tracks = timeline.tracks
          .map((track) =>
            track.id === trackId
              ? { ...track, keyframes: track.keyframes.filter((item) => item.id !== keyframeId) }
              : track
          )
          .filter((track) => track.keyframes.length > 0);
        return {
          ...state,
          project: {
            ...state.project,
            timeline: { ...timeline, tracks },
          },
        };
      }),
    clearTimelineTrack: (kind, targetId) =>
      commitMutation((state) => {
        const timeline = state.project.timeline;
        if (!timeline) return state;
        const trackId = `${kind}:${targetId}`;
        return {
          ...state,
          project: {
            ...state.project,
            timeline: { ...timeline, tracks: timeline.tracks.filter((track) => track.id !== trackId) },
          },
        };
      }),
    setViewMode: (mode) =>
      commitUiMutation((state) => {
        const activeCameraId =
          mode === "camera"
            ? state.project.activeCameraId ?? state.project.cameras[0]?.id ?? null
            : state.project.activeCameraId;
        // 进机位视角时把当前机位选中：右侧属性面板才会显示「机位位置/注视点/FOV」，
        // 而不是停在上一件被选中的家具上。移动/旋转按钮也就作用在这个机位上。
        const cameraObject =
          mode === "camera"
            ? state.project.objects.find(
                (item) => item.kind === "camera" && item.linkedCameraId === activeCameraId
              )
            : undefined;

        return {
          ...state,
          viewMode: mode,
          selectedObjectId: cameraObject?.id ?? state.selectedObjectId,
          selectedObjectIds: cameraObject ? [cameraObject.id] : state.selectedObjectIds,
          selectedCrowdId: cameraObject ? null : state.selectedCrowdId,
          directorInspectorMode: cameraObject ? "auto" : state.directorInspectorMode,
          project: {
            ...state.project,
            activeCameraId,
          },
        };
      }),
    selectObject: (id) =>
      commitUiMutation((state) => {
        const selectedObject = state.project.objects.find((item) => item.id === id);

        return {
          ...state,
          selectedObjectId: id,
          selectedObjectIds: id ? [id] : [],
          selectedCrowdId: null,
          directorInspectorMode: "auto",
          project: {
            ...state.project,
            activeCameraId:
              selectedObject?.kind === "camera" && selectedObject.linkedCameraId
                ? selectedObject.linkedCameraId
                : state.project.activeCameraId,
          },
        };
      }),
    selectCrowd: (crowdId) =>
      commitUiMutation((state) => {
        if (!crowdId) {
          return {
            ...state,
            selectedCrowdId: null,
            selectedObjectId: null,
            selectedObjectIds: [],
          };
        }

        const crowdMemberIds = getCrowdMemberIds(state.project.objects, crowdId);
        if (!crowdMemberIds.length) return state;

        return {
          ...state,
          selectedCrowdId: crowdId,
          selectedObjectId: crowdMemberIds[crowdMemberIds.length - 1] ?? null,
          selectedObjectIds: crowdMemberIds,
          directorInspectorMode: "auto",
        };
      }),
    toggleObjectSelection: (id) =>
      commitUiMutation((state) => {
        const selectedObject = state.project.objects.find((item) => item.id === id);
        if (!selectedObject) return state;

        const selectedObjectIds = getOrderedSelectedObjectIds(state);
        const nextSelectedObjectIds = selectedObjectIds.includes(id)
          ? selectedObjectIds.filter((itemId) => itemId !== id)
          : [...selectedObjectIds, id];
        const nextSelectedObjectId = nextSelectedObjectIds[nextSelectedObjectIds.length - 1] ?? null;

        return {
          ...state,
          selectedObjectId: nextSelectedObjectId,
          selectedObjectIds: nextSelectedObjectIds,
          selectedCrowdId: null,
          directorInspectorMode: "auto",
          project: {
            ...state.project,
            activeCameraId:
              selectedObject.kind === "camera" && selectedObject.linkedCameraId
                ? selectedObject.linkedCameraId
                : state.project.activeCameraId,
          },
        };
      }),
    openSceneInspector: () =>
      commitUiMutation((state) => ({
        ...state,
        directorInspectorMode: "scene",
        selectedObjectId: null,
        selectedObjectIds: [],
        selectedCrowdId: null,
      })),
    updateScene: (patch) =>
      commitMutation((state) => ({
        ...state,
        project: {
          ...state.project,
          scene: {
            ...state.project.scene,
            ...patch,
          },
        },
      })),
    removePanoramaAsset: () =>
      commitMutation((state) => {
        const panoramaAssetId = state.project.panoramaAssetId;
        if (!panoramaAssetId) return state;

        return {
          ...state,
          project: {
            ...state.project,
            assets: state.project.assets.filter((item) => item.id !== panoramaAssetId),
            panoramaAssetId: null,
          },
        };
      }),
    removeLinkedPanorama: () =>
      commitUiMutation((state) => {
        const { assets, panoramaAssetId } = state.project;
        const linked = assets.find((asset) => asset.kind === "panorama" && asset.sourceNodeId);
        if (!linked) return state;
        return {
          ...state,
          project: {
            ...state.project,
            assets: assets.filter((asset) => asset.id !== linked.id),
            panoramaAssetId: panoramaAssetId === linked.id ? null : panoramaAssetId,
          },
        };
      }),
    removeImportedAsset: (assetId) =>
      commitMutation((state) => {
        const targetAsset = state.project.assets.find((item) => item.id === assetId);
        if (!targetAsset || targetAsset.sourceType !== "model") return state;

        removePersistedLocalModelAsset(assetId);
        if (targetAsset.url.startsWith("idb://")) {
          void removeLocalModelFile(targetAsset.url.slice("idb://".length));
        }

        const removedObjectIds = new Set(
          state.project.objects.filter((item) => item.assetRefId === assetId).map((item) => item.id)
        );
        const nextObjects = state.project.objects.filter((item) => item.assetRefId !== assetId);
        const nextCameras = state.project.cameras.map((camera) =>
          camera.targetObjectId && removedObjectIds.has(camera.targetObjectId)
            ? {
                ...camera,
                targetMode: "manual" as const,
                targetObjectId: null,
              }
            : camera
        );
        const selectedObjectIds = state.selectedObjectIds.filter((id) => !removedObjectIds.has(id));
        const selectedObjectId =
          state.selectedObjectId && removedObjectIds.has(state.selectedObjectId)
            ? selectedObjectIds[selectedObjectIds.length - 1] ?? null
            : state.selectedObjectId;

        return {
          ...state,
          selectedObjectId,
          selectedObjectIds,
          selectedCrowdId: null,
          project: {
            ...state.project,
            assets: state.project.assets.filter((item) => item.id !== assetId),
            objects: nextObjects,
            cameras: nextCameras,
          },
        };
      }),
    updateObjectTransform: (id, patch) =>
      commitMutation((state) => {
        const currentObject = state.project.objects.find((item) => item.id === id);
        const nextTransform = currentObject
          ? {
              position: patch.position ?? currentObject.transform.position,
              rotation: patch.rotation ?? currentObject.transform.rotation,
              scale: patch.scale ?? currentObject.transform.scale,
            }
          : null;
        const nextObject = currentObject && nextTransform ? { ...currentObject, transform: nextTransform } : null;

        return {
          ...state,
          project: {
            ...state.project,
            objects: updateObjectById(state.project.objects, id, (item) => ({
              ...item,
              transform: {
                position: patch.position ?? item.transform.position,
                rotation: patch.rotation ?? item.transform.rotation,
                scale: patch.scale ?? item.transform.scale,
              },
            })),
            cameras:
              currentObject?.kind === "camera" && currentObject.linkedCameraId && nextTransform
                ? state.project.cameras.map((camera) =>
                    camera.id === currentObject.linkedCameraId
                      ? {
                          ...camera,
                          transform: nextTransform,
                        }
                      : camera
                  )
                : nextObject
                  ? refreshCamerasFocusedOnObject(state.project.cameras, nextObject)
                  : state.project.cameras,
          },
        };
      }),
    updateCrowdTransform: (crowdId, patch) =>
      commitMutation((state) => {
        const nextTransformState = applyCrowdTransformPatch(state.project.objects, crowdId, patch);
        if (nextTransformState.changedObjectIds.length === 0) return state;

        return {
          ...state,
          project: {
            ...state.project,
            objects: nextTransformState.objects,
            cameras: refreshCamerasFocusedOnObjects(
              state.project.cameras,
              nextTransformState.objects,
              nextTransformState.changedObjectIds
            ),
          },
        };
      }),
    updateObjectName: (id, name) =>
      commitMutation((state) => ({
        ...state,
        project: {
          ...state.project,
          objects: updateObjectById(state.project.objects, id, (item) => ({
            ...item,
            name,
          })),
        },
      })),
    updateCrowdLabel: (crowdId, label) =>
      commitMutation((state) => ({
        ...state,
        project: {
          ...state.project,
          objects: state.project.objects.map((item) =>
            item.kind === "character" && item.crowdId === crowdId
              ? {
                  ...item,
                  crowdLabel: label,
                }
              : item
          ),
        },
      })),
    updateObjectColor: (id, color) =>
      commitMutation((state) => ({
        ...state,
        project: {
          ...state.project,
          objects: updateObjectById(state.project.objects, id, (item) => ({
            ...item,
            color,
            characterLook: item.characterLook ? { ...item.characterLook, top: color } : undefined,
          })),
        },
      })),
    updateObjectShape: (id, patch) =>
      commitMutation((state) => {
        const current = state.project.objects.find((item) => item.id === id);
        if (!current || current.locked || current.kind === 'camera' || current.kind === 'panorama') return state;
        const next = { ...current, ...patch };
        if (next.kind === 'character' && next.characterLook && !next.characterRig) {
          next.characterRig = { rigType: 'mannequin', posePresetId: 'stand', controls: {} };
        }
        return {
          ...state,
          project: {
            ...state.project,
            objects: updateObjectById(state.project.objects, id, () => next),
            cameras: refreshCamerasFocusedOnObject(state.project.cameras, next),
          },
        };
      }),
    updateCrowdColor: (crowdId, color) =>
      commitMutation((state) => ({
        ...state,
        project: {
          ...state.project,
          objects: state.project.objects.map((item) =>
            item.kind === "character" && item.crowdId === crowdId
              ? {
                  ...item,
                  color,
                  characterLook: item.characterLook ? { ...item.characterLook, top: color } : undefined,
                }
              : item
          ),
        },
      })),
    updateCharacterBodyType: (id, bodyType) =>
      commitMutation((state) => {
        const normalizedBodyType = normalizeBodyType(bodyType);
        const currentObject = state.project.objects.find((item) => item.id === id);
        const nextObject =
          currentObject?.kind === "character"
            ? {
                ...currentObject,
                bodyType: normalizedBodyType,
              }
            : null;

        return {
          ...state,
          project: {
            ...state.project,
            objects: updateObjectById(state.project.objects, id, (item) =>
              item.kind === "character"
                ? {
                    ...item,
                    bodyType: normalizedBodyType,
                  }
                : item
            ),
            cameras: nextObject ? refreshCamerasFocusedOnObject(state.project.cameras, nextObject) : state.project.cameras,
          },
        };
      }),
    updateUniformScale: (id, scale) =>
      commitMutation((state) => {
        const currentObject = state.project.objects.find((item) => item.id === id);
        const nextObject = currentObject
          ? {
              ...currentObject,
              transform: {
                ...currentObject.transform,
                scale: [scale, scale, scale] as [number, number, number],
              },
            }
          : null;

        return {
          ...state,
          project: {
            ...state.project,
            objects: updateObjectById(state.project.objects, id, (item) => ({
              ...item,
              transform: {
                ...item.transform,
                scale: [scale, scale, scale],
              },
            })),
            cameras: nextObject ? refreshCamerasFocusedOnObject(state.project.cameras, nextObject) : state.project.cameras,
          },
        };
      }),
    updateCrowdUniformScale: (crowdId, scale) =>
      commitMutation((state) => {
        const nextTransformState = applyCrowdTransformPatch(state.project.objects, crowdId, {
          scale: [scale, scale, scale],
        });
        if (nextTransformState.changedObjectIds.length === 0) return state;

        return {
          ...state,
          project: {
            ...state.project,
            objects: nextTransformState.objects,
            cameras: refreshCamerasFocusedOnObjects(
              state.project.cameras,
              nextTransformState.objects,
              nextTransformState.changedObjectIds
            ),
          },
        };
      }),
    addImportedAsset: (input) =>
      commitMutation((state) => {
        const linked = input.kind === "panorama" && input.sourceNodeId
          ? state.project.assets.find((asset) => asset.kind === "panorama" && asset.sourceNodeId)
          : undefined;
        if (linked && linked.sourceNodeId === input.sourceNodeId && linked.url === input.url &&
            linked.fallbackUrl === input.fallbackUrl && linked.projectionMode === input.projectionMode) {
          return state;
        }
        const assetId = linked?.id ?? getNextSequentialId(
          state.project.assets.map((item) => item.id),
          "asset_",
          state.project.assets.length + 1
        );
        const nextAsset = {
          id: assetId,
          kind: input.kind,
          sourceType: input.kind === "panorama" ? "image" : "model",
          fileName: input.fileName,
          name: input.name,
          url: input.url,
          assetSource: input.kind === "panorama" ? undefined : (input.assetSource ?? "local"),
          projectionMode: input.projectionMode,
          fallbackUrl: input.fallbackUrl,
          sourceNodeId: input.sourceNodeId,
        } satisfies DirectorAssetRef;

        if (input.kind === "panorama") {
          return {
            ...state,
            directorInspectorMode: "scene",
            selectedObjectId: null,
            selectedObjectIds: [],
            selectedCrowdId: null,
            project: {
              ...state.project,
              assets: [...state.project.assets.filter((item) => item.id !== assetId), nextAsset],
              panoramaAssetId: assetId,
            },
          };
        }

        if (input.addToScene === false) {
          persistLocalModelAsset(nextAsset);

          return {
            ...state,
            project: {
              ...state.project,
              assets: [...state.project.assets, nextAsset],
            },
          };
        }

        const nextObject = createSceneObjectFromAsset(nextAsset, state.project.objects);

        return {
          ...state,
          selectedObjectId: nextObject.id,
          selectedObjectIds: [nextObject.id],
          selectedCrowdId: null,
          directorInspectorMode: "auto",
          project: {
            ...state.project,
            assets: [...state.project.assets, nextAsset],
            objects: [...state.project.objects, nextObject],
          },
        };
      }),
    addObjectFromAsset: (assetId) => {
      let nextObjectId: string | null = null;

      commitMutation((state) => {
        const asset = state.project.assets.find((item) => item.id === assetId);
        if (!asset || asset.sourceType !== "model" || asset.kind === "panorama") return state;

        const nextObject = createSceneObjectFromAsset(asset, state.project.objects);
        nextObjectId = nextObject.id;

        return {
          ...state,
          selectedObjectId: nextObject.id,
          selectedObjectIds: [nextObject.id],
          selectedCrowdId: null,
          directorInspectorMode: "auto",
          project: {
            ...state.project,
            objects: [...state.project.objects, nextObject],
          },
        };
      });

      return nextObjectId;
    },
    addPresetCharacter: (bodyType = DEFAULT_CHARACTER_BODY_TYPE, placement) => {
      let nextObjectId = "";

      commitMutation((state) => {
        const presetCharacterCount = state.project.objects.filter(
          (item) => item.kind === "character" && item.id.startsWith("char_preset_")
        ).length;
        const presetCharacterIndex = presetCharacterCount + 1;
        const row = Math.floor((presetCharacterIndex - 1) / 4);
        const x = getAddedModelColumnOffset(presetCharacterIndex - row * 4);
        const z = row * 0.8;
        const created = buildPresetCharacterObject(state, bodyType, placement?.position ?? [x, 0, z]);
        const nextObject: DirectorObject = {
          ...created,
          name: placement?.name?.trim() || created.name,
          color: placement?.color ?? created.color,
          characterLook: placement?.characterLook,
          transform: {
            position: placement?.position ?? created.transform.position,
            rotation: placement?.rotation ?? created.transform.rotation,
            scale: placement?.scale ?? created.transform.scale,
          },
        };
        nextObjectId = nextObject.id;

        return {
          ...state,
          selectedObjectId: nextObject.id,
          selectedObjectIds: [nextObject.id],
          selectedCrowdId: null,
          directorInspectorMode: "auto",
          project: {
            ...state.project,
            objects: [...state.project.objects, nextObject],
          },
        };
      });

      return nextObjectId;
    },
    addCrowdCharacters: ({ bodyType = DEFAULT_CHARACTER_BODY_TYPE, rows, columns, spacing }) => {
      const createdIds: string[] = [];

      commitMutation((state) => {
        const positions = getCrowdCharacterPositions(rows, columns, spacing);
        const offset = getCrowdCharacterOffset(state.project.objects, spacing);
        const nextObjects = [...state.project.objects];
        const crowdLabel = formatCrowdLabel(rows, columns);
        const crowdId = getNextCrowdId(state.project.objects);

        positions.forEach((position) => {
          const nextState = {
            ...state,
            project: {
              ...state.project,
              objects: nextObjects,
            },
          } as DirectorRuntimeState;
          const nextObject = buildPresetCharacterObject(nextState, bodyType, [
            Number((position[0] + offset[0]).toFixed(4)),
            Number((position[1] + offset[1]).toFixed(4)),
            Number((position[2] + offset[2]).toFixed(4)),
          ], {
            crowdId,
            crowdLabel,
          });
          nextObjects.push(nextObject);
          createdIds.push(nextObject.id);
        });

        if (!createdIds.length) return state;

        return {
          ...state,
          selectedObjectId: createdIds[createdIds.length - 1] ?? null,
          selectedObjectIds: createdIds,
          selectedCrowdId: crowdId,
          directorInspectorMode: "auto",
          project: {
            ...state.project,
            objects: nextObjects,
          },
        };
      });

      return createdIds;
    },
    addGeometryPrimitive: (geometryType, placement) => {
      let nextObjectId = "";

      commitMutation((state) => {
        const geometryObjects = state.project.objects.filter((item) => item.kind === "prop" && item.geometryType);
        const geometryIndex = geometryObjects.length + 1;
        const sameTypeCount = geometryObjects.filter((item) => item.geometryType === geometryType).length;
        const row = Math.floor((geometryIndex - 1) / 4);
        const column = (geometryIndex - 1) % 4;
        const x = column * 1.15 - 1.725;
        const z = row * 0.75 + 1.15;
        const label = getGeometryPrimitiveLabel(geometryType);
        const objectId = getNextSequentialId(
          state.project.objects.map((item) => item.id),
          `geo_${geometryType}_`,
          geometryIndex
        );
        const nextObject: DirectorObject = {
          id: objectId,
          name: placement?.name?.trim() || (sameTypeCount === 0 ? label : `${label}${String(sameTypeCount + 1).padStart(2, "0")}`),
          kind: "prop",
          visible: true,
          locked: false,
          geometryType,
          modelParts: placement?.modelParts,
          modelSize: placement?.modelSize,
          color: placement?.color || GEOMETRY_PRIMITIVE_COLOR,
          transform: createTransform(
            placement?.position ?? [x, 0, z],
            placement?.rotation ?? [0, 0, 0],
            placement?.scale ?? [1, 1, 1]
          ),
        };
        nextObjectId = objectId;

        return {
          ...state,
          selectedObjectId: objectId,
          selectedObjectIds: [objectId],
          selectedCrowdId: null,
          directorInspectorMode: "auto",
          project: {
            ...state.project,
            objects: [...state.project.objects, nextObject],
          },
        };
      });

      return nextObjectId;
    },
    addCameraShot: (snapshot) => {
      let nextCameraId = "";

      commitMutation((state) => {
        const { camera: nextCamera, object: nextCameraObject } = createCameraPair(state.project, snapshot);
        nextCameraId = nextCamera.id;

        return {
          ...state,
          selectedObjectId: nextCameraObject.id,
          selectedObjectIds: [nextCameraObject.id],
          selectedCrowdId: null,
          directorInspectorMode: "auto",
          project: {
            ...state.project,
            cameras: [...state.project.cameras, nextCamera],
            activeCameraId: nextCamera.id,
            objects: [...state.project.objects, nextCameraObject],
          },
        };
      });

      return nextCameraId;
    },
    deleteSelectedObject: () =>
      commitMutation((state) => {
        const selectedObjectIds = getOrderedSelectedObjectIds(state);
        if (!selectedObjectIds.length) return state;

        const selectedObjects = state.project.objects.filter((item) => selectedObjectIds.includes(item.id));
        if (!selectedObjects.length) {
          return {
            ...state,
            selectedObjectId: null,
            selectedObjectIds: [],
          };
        }

        const linkedCameraIds = new Set(
          selectedObjects
            .filter((item) => item.kind === "camera" && item.linkedCameraId)
            .map((item) => item.linkedCameraId)
        );
        const nextCameras = linkedCameraIds.size
          ? state.project.cameras.filter((camera) => !linkedCameraIds.has(camera.id))
          : state.project.cameras;
        const selectedObjectIdSet = new Set(selectedObjectIds);
        const nextFocusedCameras = nextCameras.map((camera) =>
          camera.targetObjectId && selectedObjectIdSet.has(camera.targetObjectId)
            ? {
                ...camera,
                targetMode: "manual" as const,
                targetObjectId: null,
              }
            : camera
        );
        const nextActiveCameraId =
          state.project.activeCameraId && linkedCameraIds.has(state.project.activeCameraId)
            ? nextFocusedCameras[0]?.id ?? null
            : state.project.activeCameraId;
        const nextObjects = state.project.objects.filter((item) => !selectedObjectIds.includes(item.id));
        const assetsById = new Map(state.project.assets.map((item) => [item.id, item]));
        const remainingAssetRefIds = new Set(
          nextObjects.map((item) => item.assetRefId).filter((assetRefId): assetRefId is string => Boolean(assetRefId))
        );
        const removedAssetRefIds = new Set(
          selectedObjects
            .map((item) => item.assetRefId)
            .filter(
              (assetRefId): assetRefId is string => {
                if (typeof assetRefId !== "string" || remainingAssetRefIds.has(assetRefId)) return false;
                return assetsById.get(assetRefId)?.assetSource !== "local";
              }
            )
        );

        return {
          ...state,
          selectedObjectId: null,
          selectedObjectIds: [],
          selectedCrowdId: null,
          directorInspectorMode: "auto",
          project: {
            ...state.project,
            assets: state.project.assets.filter((item) => !removedAssetRefIds.has(item.id)),
            objects: nextObjects,
            cameras: nextFocusedCameras,
            activeCameraId: nextActiveCameraId,
          },
        };
      }),
    toggleObjectVisible: (id) =>
      commitMutation((state) => ({
        ...state,
        project: {
          ...state.project,
          objects: updateObjectById(state.project.objects, id, (item) => ({
            ...item,
            visible: !item.visible,
          })),
        },
      })),
    toggleObjectLocked: (id) =>
      commitMutation((state) => ({
        ...state,
        project: {
          ...state.project,
          objects: updateObjectById(state.project.objects, id, (item) => ({
            ...item,
            locked: !item.locked,
          })),
        },
      })),
    applyPosePreset: (id, presetId) =>
      commitMutation((state) => {
        const preset = MANNEQUIN_POSE_PRESETS.find((item) => item.id === presetId);
        const objects = updateObjectById(state.project.objects, id, (item) => ({
          ...item,
          characterRig: item.characterRig
            ? {
                ...item.characterRig,
                posePresetId: presetId,
                controls: preset ? { ...preset.controls } : item.characterRig.controls,
              }
            : item.characterRig,
        }));
        const timeline = syncPosesForObjects(state, objects, [id]);

        return {
          ...state,
          project: {
            ...state.project,
            objects,
            timeline,
          },
        };
      }),
    applyCrowdPosePreset: (crowdId, presetId) =>
      commitMutation((state) => {
        const preset = MANNEQUIN_POSE_PRESETS.find((item) => item.id === presetId);
        const objects = state.project.objects.map((item) =>
          item.kind === "character" && item.crowdId === crowdId
            ? {
                ...item,
                characterRig: item.characterRig
                  ? {
                      ...item.characterRig,
                      posePresetId: presetId,
                      controls: preset ? { ...preset.controls } : item.characterRig.controls,
                    }
                  : item.characterRig,
              }
            : item
        );
        const memberIds = objects
          .filter((item) => item.kind === "character" && item.crowdId === crowdId)
          .map((item) => item.id);
        const timeline = syncPosesForObjects(state, objects, memberIds);

        return {
          ...state,
          project: {
            ...state.project,
            objects,
            timeline,
          },
        };
      }),
    applyPoseAtCurrentTime: (id) =>
      // 只同步到 UI 本体，不落盘：真正的姿势仍然以关键帧为准。
      // 这里读关键帧里的原始 poseControls，不能读 sampleObjectAtTime：
      // 行走/跑步采样会叠加循环摆动，把摆动角度写回关键帧后播放时会叠加两遍。
      commitUiMutation((state) => {
        const object = state.project.objects.find((item) => item.id === id);
        if (!object || object.kind !== "character") return state;
        const track = state.project.timeline?.tracks.find(
          (item) => item.kind === "object" && item.targetId === id
        );
        const keyframes = [...(track?.keyframes ?? [])].sort((a, b) => a.time - b.time);
        if (!keyframes.length) return state;

        let active = keyframes[0];
        for (const keyframe of keyframes) {
          if (keyframe.time <= state.timelineTime + 0.001) active = keyframe;
          else break;
        }
        if (active.posePresetId === undefined && active.poseControls === undefined) {
          active =
            keyframes.find(
              (keyframe) =>
                keyframe.posePresetId !== undefined || keyframe.poseControls !== undefined
            ) ?? active;
        }
        if (active.posePresetId === undefined && active.poseControls === undefined) {
          return state;
        }

        const preset = MANNEQUIN_POSE_PRESETS.find(
          (item) => item.id === active.posePresetId
        );
        const controls =
          active.poseControls !== undefined
            ? cloneJsonValue(active.poseControls)
            : preset
              ? { ...preset.controls }
              : { ...(object.characterRig?.controls ?? {}) };

        return {
          ...state,
          project: {
            ...state.project,
            objects: updateObjectById(state.project.objects, id, (item) => ({
              ...item,
              characterRig: {
                ...item.characterRig,
                rigType: item.characterRig?.rigType ?? "ue4-mannequin",
                posePresetId:
                  active.posePresetId ?? item.characterRig?.posePresetId ?? "stand",
                controls,
              },
            })),
          },
        };
      }, false),
    updatePoseControl: (id, key, value) =>
      commitMutation((state) => {
        const objects = updateObjectById(state.project.objects, id, (item) => ({
          ...item,
          characterRig: item.characterRig
            ? {
                ...item.characterRig,
                controls: {
                  ...item.characterRig.controls,
                  [key]: value,
                },
              }
            : item.characterRig,
        }));
        const timeline = syncPosesForObjects(state, objects, [id]);

        return {
          ...state,
          project: {
            ...state.project,
            objects,
            timeline,
          },
        };
      }),
    updateCrowdPoseControl: (crowdId, key, value) =>
      commitMutation((state) => {
        const objects = state.project.objects.map((item) =>
          item.kind === "character" && item.crowdId === crowdId
            ? {
                ...item,
                characterRig: item.characterRig
                  ? {
                      ...item.characterRig,
                      controls: {
                        ...item.characterRig.controls,
                        [key]: value,
                      },
                    }
                  : item.characterRig,
              }
            : item
        );
        const memberIds = objects
          .filter((item) => item.kind === "character" && item.crowdId === crowdId)
          .map((item) => item.id);
        const timeline = syncPosesForObjects(state, objects, memberIds);

        return {
          ...state,
          project: {
            ...state.project,
            objects,
            timeline,
          },
        };
      }),
    setActiveCamera: (cameraId) =>
      commitUiMutation((state) => {
        const selectedObjectId =
          state.project.objects.find((item) => item.kind === "camera" && item.linkedCameraId === cameraId)?.id ??
          null;

        return {
          ...state,
          project: {
            ...state.project,
            activeCameraId: cameraId,
          },
          selectedObjectId,
          selectedObjectIds: selectedObjectId ? [selectedObjectId] : [],
          selectedCrowdId: null,
        };
      }),
    addCameraCaptures: (cameraId, dataUrls) =>
      commitMutation((state) => {
        if (dataUrls.length === 0) return state;

        const targetCameraId = cameraId ?? state.project.activeCameraId ?? state.project.cameras[0]?.id ?? null;
        if (!targetCameraId) return state;

        let updated = false;
        const cameras = state.project.cameras.map((camera) => {
          if (camera.id !== targetCameraId) return camera;

          updated = true;
          const nextCaptures = buildCameraCaptures(camera, dataUrls);

          return {
            ...camera,
            lastCaptureUrl: nextCaptures[nextCaptures.length - 1]?.dataUrl ?? camera.lastCaptureUrl ?? null,
            captures: [...(camera.captures ?? []), ...nextCaptures],
          };
        });

        if (!updated) return state;

        return {
          ...state,
          project: {
            ...state.project,
            cameras,
          },
        };
      }),
    updateCamera: (cameraId, patch) =>
      commitMutation((state) => ({
        ...state,
        project: {
          ...state.project,
          cameras: state.project.cameras.map((item) =>
            item.id === cameraId
              ? {
                  ...item,
                  ...patch,
                  transform: patch.transform ?? item.transform,
                  target: patch.target ?? item.target,
                }
              : item
          ),
          objects: state.project.objects.map((item) =>
            item.kind === "camera" && item.linkedCameraId === cameraId && patch.transform
              ? { ...item, transform: patch.transform }
              : item
          ),
        },
      })),
    copySelectedObjects: () => {
      const currentState = get() as DirectorRuntimeState;
      const clipboard = buildClipboardEntries(currentState);
      set({
        ...currentState,
        clipboard,
        clipboardPasteCount: 0,
      });
    },
    pasteClipboardObjects: () => commitMutation((state) => pasteClipboardEntries(state)),
    undo: () => {
      const currentState = get() as DirectorRuntimeState;
      const previousState = currentState.undoStack[currentState.undoStack.length - 1];
      if (!previousState) return;

      const runtimeState = createRuntimeStateFromPersistedState(previousState);
      set({
        ...runtimeState,
        clipboard: currentState.clipboard,
        clipboardPasteCount: currentState.clipboardPasteCount,
        undoStack: currentState.undoStack.slice(0, -1),
      });
      writePersistedDirectorState(previousState);
    },
    openScopedScene: (scopeId) => {
      const currentState = get() as DirectorRuntimeState;
      setDirectorScenePersistenceScopeId(scopeId);
      const snapshot = createInitialDirectorState({
        includePersistedLocalAssets: true,
        includePersistedScene: true,
        persistenceScopeId: directorScenePersistenceScopeId,
      });
      const runtimeState = createRuntimeStateFromPersistedState(snapshot);

      set({
        ...runtimeState,
        clipboard: currentState.clipboard,
        clipboardPasteCount: currentState.clipboardPasteCount,
        undoStack: [],
      });
      writePersistedDirectorState(snapshot);
    },
    replaceProject: (project) =>
      commitMutation((state) => ({
        ...state,
        project: cloneJsonValue(project),
        selectedObjectId: null,
        selectedObjectIds: [],
        selectedCrowdId: null,
        directorInspectorMode: "auto",
      })),
    saveLatestSnapshot: () => {
      writePersistedDirectorState(extractPersistedDirectorState(get() as DirectorRuntimeState));
    },
    restoreLatestSnapshot: () => {
      const snapshot = readPersistedDirectorState({ includePersistedLocalAssets: true, includePersistedScene: true });
      if (!snapshot) return;

      set({
        ...createRuntimeStateFromPersistedState(snapshot),
        clipboard: (get() as DirectorRuntimeState).clipboard,
        clipboardPasteCount: (get() as DirectorRuntimeState).clipboardPasteCount,
        undoStack: [],
      });
      writePersistedDirectorState(snapshot);
    },
  };
});
