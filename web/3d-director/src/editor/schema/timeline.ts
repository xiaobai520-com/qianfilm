import { MANNEQUIN_POSE_PRESETS } from "../presets/mannequinPosePresets";
import type {
  DirectorCameraShot,
  DirectorObject,
  DirectorTimeline,
  DirectorTimelineKeyframe,
  DirectorTimelineTrack,
  DirectorTransform,
} from "./directorProject";

export function timelineTrackId(kind: "object" | "camera", targetId: string) {
  return `${kind}:${targetId}`;
}

export function findTimelineTrack(
  timeline: DirectorTimeline | undefined,
  kind: "object" | "camera",
  targetId: string
): DirectorTimelineTrack | undefined {
  return timeline?.tracks.find((track) => track.kind === kind && track.targetId === targetId);
}

function sortedKeyframes(track: DirectorTimelineTrack | undefined) {
  return [...(track?.keyframes ?? [])].sort((a, b) => a.time - b.time);
}

function lerp(a: number, b: number, t: number) {
  return a + (b - a) * t;
}

function lerpTuple(a: readonly number[], b: readonly number[], t: number): [number, number, number] {
  return [
    lerp(Number(a[0]) || 0, Number(b[0]) || 0, t),
    lerp(Number(a[1]) || 0, Number(b[1]) || 0, t),
    lerp(Number(a[2]) || 0, Number(b[2]) || 0, t),
  ];
}

function interpolateTransform(a: DirectorTransform, b: DirectorTransform, t: number): DirectorTransform {
  return {
    position: lerpTuple(a.position, b.position, t),
    rotation: lerpTuple(a.rotation, b.rotation, t),
    scale: lerpTuple(a.scale, b.scale, t),
  };
}

function nearestPose(
  keyframes: DirectorTimelineKeyframe[],
  time: number
): string | null | undefined {
  let previous: DirectorTimelineKeyframe | undefined;
  for (const keyframe of keyframes) {
    if (keyframe.time <= time) previous = keyframe;
    else break;
  }
  if (previous?.posePresetId !== undefined) return previous.posePresetId;
  return keyframes.find((keyframe) => keyframe.posePresetId !== undefined)?.posePresetId;
}

function applyPose(object: DirectorObject, posePresetId: string | null | undefined): DirectorObject {
  if (object.kind !== "character" || posePresetId === undefined) return object;
  const preset = MANNEQUIN_POSE_PRESETS.find((item) => item.id === posePresetId);
  if (!preset) return object;
  return {
    ...object,
    characterRig: {
      rigType: object.characterRig?.rigType ?? "mannequin",
      posePresetId: preset.id,
      controls: { ...preset.controls },
    },
  };
}

/** 在 time 秒采样某个物件的变换/姿势；没有轨或没有关键帧时原样返回。 */
export function sampleObjectAtTime(
  object: DirectorObject,
  timeline: DirectorTimeline | undefined,
  time: number
): DirectorObject {
  const track = findTimelineTrack(timeline, "object", object.id);
  const keyframes = sortedKeyframes(track);
  if (!keyframes.length) return object;

  const first = keyframes[0];
  const last = keyframes[keyframes.length - 1];
  let transform = object.transform;
  if (time <= first.time) {
    transform = first.transform;
  } else if (time >= last.time) {
    transform = last.transform;
  } else {
    for (let i = 0; i < keyframes.length - 1; i++) {
      const a = keyframes[i];
      const b = keyframes[i + 1];
      if (time >= a.time && time <= b.time) {
        const span = Math.max(0.0001, b.time - a.time);
        transform = interpolateTransform(a.transform, b.transform, (time - a.time) / span);
        break;
      }
    }
  }

  return applyPose({ ...object, transform }, nearestPose(keyframes, time));
}

/** 在 time 秒采样机位（位置、注视点、FOV）。 */
export function sampleCameraAtTime(
  camera: DirectorCameraShot,
  timeline: DirectorTimeline | undefined,
  time: number
): DirectorCameraShot {
  const track = findTimelineTrack(timeline, "camera", camera.id);
  const keyframes = sortedKeyframes(track);
  if (!keyframes.length) return camera;

  const first = keyframes[0];
  const last = keyframes[keyframes.length - 1];
  let transform = first.transform;
  let target = first.target ?? camera.target;
  let fov = Number.isFinite(Number(first.fov)) ? Number(first.fov) : camera.fov;

  if (time >= last.time) {
    transform = last.transform;
    target = last.target ?? camera.target;
    fov = Number.isFinite(Number(last.fov)) ? Number(last.fov) : camera.fov;
  } else if (time > first.time) {
    for (let i = 0; i < keyframes.length - 1; i++) {
      const a = keyframes[i];
      const b = keyframes[i + 1];
      if (time < a.time || time > b.time) continue;
      const span = Math.max(0.0001, b.time - a.time);
      const t = (time - a.time) / span;
      transform = interpolateTransform(a.transform, b.transform, t);
      target = lerpTuple(a.target ?? camera.target, b.target ?? camera.target, t);
      const fovA = Number.isFinite(Number(a.fov)) ? Number(a.fov) : camera.fov;
      const fovB = Number.isFinite(Number(b.fov)) ? Number(b.fov) : camera.fov;
      fov = lerp(fovA, fovB, t);
      break;
    }
  }

  return {
    ...camera,
    transform,
    target,
    fov,
    targetMode: "manual",
    targetObjectId: null,
  };
}

export function formatTimelineTime(value: number) {
  const seconds = Math.max(0, Number(value) || 0);
  const whole = Math.floor(seconds);
  const tenth = Math.floor((seconds - whole) * 10);
  return `${whole}.${tenth}s`;
}