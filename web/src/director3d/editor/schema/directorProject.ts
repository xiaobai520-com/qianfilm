import type { DirectorCharacterLook, DirectorModelPart, DirectorSculpt } from './modelShape';

export type ViewMode = "director" | "camera";
export type RightPanelKind = "scene" | "character" | "prop" | "camera";
export type DirectorObjectKind = "character" | "scene" | "prop" | "camera" | "panorama";
export const GEOMETRY_PRIMITIVE_OPTIONS = [
  { type: "box", label: "立方体" },
  { type: "sphere", label: "球体" },
  { type: "cylinder", label: "圆柱体" },
  { type: "torus", label: "环状体" },
  { type: "cone", label: "圆锥" },
  { type: "pyramid", label: "棱锥" },
] as const;
export type GeometryPrimitiveType = (typeof GEOMETRY_PRIMITIVE_OPTIONS)[number]["type"];
export type CharacterRigType = "mannequin" | "ue4-mannequin" | "mixamo" | "vrm" | "custom-humanoid";
export type CharacterBodyType =
  | "mannequin"
  | "female"
  | "broad"
  | "muscular"
  | "slim"
  | "teen"
  | "child"
  | "chibi";
export type DirectorAssetKind = "character" | "scene" | "prop" | "panorama";
export type DirectorAssetSource = "local" | "library";
export type PanoramaProjectionMode = "equirectangular" | "backdrop" | "auto";

export interface DirectorTransform {
  position: [number, number, number];
  rotation: [number, number, number];
  scale: [number, number, number];
}

export interface SceneSettings {
  scale: number;
  position: [number, number, number];
  rotation: [number, number, number];
  backgroundColor: string;
  panoramaYaw: number;
  panoramaRadius: number;
  showLabels: boolean;
  snapToGrid: boolean;
  showGround: boolean;
  groundOpacity: number;
  groundHeight: number;
}

export interface CharacterRigState {
  rigType: CharacterRigType;
  posePresetId: string | null;
  controls: Record<string, number>;
}

export interface DirectorAssetRef {
  id: string;
  kind: DirectorAssetKind;
  sourceType: "model" | "image";
  fileName: string;
  name?: string;
  url: string;
  assetSource?: DirectorAssetSource;
  projectionMode?: PanoramaProjectionMode;
  fallbackUrl?: string;
  sourceNodeId?: string;
}

export interface DirectorObject {
  id: string;
  name: string;
  kind: DirectorObjectKind;
  visible: boolean;
  locked: boolean;
  transform: DirectorTransform;
  bodyType?: CharacterBodyType;
  color?: string;
  assetRefId?: string;
  geometryType?: GeometryPrimitiveType;
  modelParts?: DirectorModelPart[];
  modelSize?: DirectorTransform['scale'];
  sculpt?: DirectorSculpt;
  characterLook?: DirectorCharacterLook;
  crowdId?: string;
  crowdLabel?: string;
  linkedCameraId?: string | null;
  characterRig?: CharacterRigState;
}

export interface DirectorCameraCapture {
  id: string;
  index: number;
  name: string;
  dataUrl: string;
}

export interface DirectorCameraShot {
  id: string;
  name: string;
  fov: number;
  transform: DirectorTransform;
  targetMode: "manual" | "object";
  targetObjectId?: string | null;
  target: [number, number, number];
  lastCaptureUrl?: string | null;
  captures?: DirectorCameraCapture[];
}

/**
 * 时间轴关键帧：某一秒某个角色/道具/机位在哪、朝哪、什么姿势。
 *
 * object 轨只用 transform + posePresetId；camera 轨额外用 target / fov。
 * 用可选字段而不是拆两套结构：播放采样时同一个函数能处理两类轨。
 */
export interface DirectorTimelineKeyframe {
  id: string;
  time: number;
  transform: DirectorTransform;
  target?: [number, number, number];
  fov?: number;
  /** 角色动作（站立/行走/奔跑/挥手…）：到这一秒切成这个姿势 */
  posePresetId?: string | null;
  /**
   * 该关键帧的完整关节角度。
   *
   * 只存 `posePresetId` 时，右侧「姿势调节」里手动拖出来的角度在播放时会被
   * 预设角度覆盖，滑动条看起来完全没反应。这里把当前 controls 一起存下来。
   */
  poseControls?: Record<string, number>;
}

export interface DirectorTimelineTrack {
  /** `${kind}:${targetId}` */
  id: string;
  kind: "object" | "camera";
  targetId: string;
  name: string;
  keyframes: DirectorTimelineKeyframe[];
}

export interface DirectorTimeline {
  duration: number;
  tracks: DirectorTimelineTrack[];
}

export interface DirectorProject {
  version: 1;
  scene: SceneSettings;
  assets: DirectorAssetRef[];
  objects: DirectorObject[];
  cameras: DirectorCameraShot[];
  activeCameraId: string | null;
  panoramaAssetId: string | null;
  /** 播放模式时间轴。旧数据没有这个字段时按空时间轴处理。 */
  timeline?: DirectorTimeline;
}
