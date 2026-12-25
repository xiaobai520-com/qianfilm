import { MANNEQUIN_POSE_PRESETS } from "../presets/mannequinPosePresets";
import { getDirectorObjectFocusTarget } from "./cameraTarget";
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

function nearestPoseKeyframe(
  keyframes: DirectorTimelineKeyframe[],
  time: number
): DirectorTimelineKeyframe | undefined {
  let previous: DirectorTimelineKeyframe | undefined;
  for (const keyframe of keyframes) {
    if (keyframe.time > time) break;
    if (keyframe.posePresetId !== undefined || keyframe.poseControls !== undefined) previous = keyframe;
  }
  return previous ?? keyframes.find((keyframe) => keyframe.posePresetId !== undefined || keyframe.poseControls !== undefined);
}

function sameTuple(a: readonly number[], b: readonly number[]) {
  return a.every((value, index) => Math.abs(value - (b[index] ?? 0)) < 0.002);
}

/**
 * 行走/跑步时给静态姿势加一个循环摆动。
 *
 * 预设里的 walk/run 只是一个定格姿势，直接沿轨迹平移会像滑冰。
 * 这里按时间叠加髋、膝、肩的正弦摆动；角色不移动时保持静止姿势。
 */
function addLocomotionCycle(
  controls: Record<string, number>,
  posePresetId: string | null | undefined,
  time: number
) {
  if (posePresetId !== "walk" && posePresetId !== "run") return controls;
  const running = posePresetId === "run";
  const cycle = running ? 0.72 : 1.1;
  const phase = ((time % cycle) / cycle) * Math.PI * 2;
  const swing = Math.sin(phase);
  const hipAmplitude = running ? 38 : 24;
  const kneeAmplitude = running ? 58 : 34;
  const armAmplitude = running ? 30 : 18;
  const next = { ...controls };

  next["leftHip.pitch"] = (next["leftHip.pitch"] ?? 0) + swing * hipAmplitude;
  next["rightHip.pitch"] = (next["rightHip.pitch"] ?? 0) - swing * hipAmplitude;
  next["leftKnee.bend"] = Math.max(
    0,
    (next["leftKnee.bend"] ?? 0) + (swing < 0 ? -swing * kneeAmplitude : 0)
  );
  next["rightKnee.bend"] = Math.max(
    0,
    (next["rightKnee.bend"] ?? 0) + (swing > 0 ? swing * kneeAmplitude : 0)
  );
  next["leftShoulder.pitch"] =
    (next["leftShoulder.pitch"] ?? 0) - swing * armAmplitude;
  next["rightShoulder.pitch"] =
    (next["rightShoulder.pitch"] ?? 0) + swing * armAmplitude;
  next["torso.yaw"] = (next["torso.yaw"] ?? 0) + swing * (running ? 7 : 4);
  next["body.offsetY"] =
    (next["body.offsetY"] ?? 0) + Math.abs(swing) * (running ? 0.07 : 0.035);
  next["leftFoot.pitch"] =
    (next["leftFoot.pitch"] ?? 0) + (swing < 0 ? -swing * 14 : 0);
  next["rightFoot.pitch"] =
    (next["rightFoot.pitch"] ?? 0) + (swing > 0 ? swing * 14 : 0);
  if (running) {
    next["body.pitch"] = (next["body.pitch"] ?? 0) + 8;
    next["torso.pitch"] = (next["torso.pitch"] ?? 0) - 6;
  }
  return next;
}

function applyPose(
  object: DirectorObject,
  keyframe: DirectorTimelineKeyframe | undefined,
  time: number,
  moving: boolean
): DirectorObject {
  if (object.kind !== "character" || !keyframe) return object;

  let posePresetId: string | null | undefined = keyframe.posePresetId;
  let controls: Record<string, number> | undefined =
    keyframe.poseControls !== undefined ? { ...keyframe.poseControls } : undefined;

  if (controls === undefined) {
    if (posePresetId === undefined) return object;
    const preset = MANNEQUIN_POSE_PRESETS.find((item) => item.id === posePresetId);
    if (!preset) return object;
    controls = { ...preset.controls };
    posePresetId = preset.id;
  }

  return {
    ...object,
    characterRig: {
      rigType: object.characterRig?.rigType ?? "mannequin",
      posePresetId:
        posePresetId ?? object.characterRig?.posePresetId ?? "stand",
      controls: moving && (object.characterLook || object.characterRig?.rigType !== 'ue4-mannequin')
        ? addLocomotionCycle(controls, posePresetId, time)
        : controls,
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

  const moving = !sameTuple(first.transform.position, last.transform.position);
  return applyPose(
    { ...object, transform },
    nearestPoseKeyframe(keyframes, time),
    time,
    moving
  );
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

/** Use the subject's own keyframe times so camera and subject take every turn together. */
export function withCameraFollow(
  timeline: DirectorTimeline,
  camera: DirectorCameraShot,
  subject: DirectorObject,
  start: number,
  end: number,
  offset?: [number, number, number],
): DirectorTimeline {
  const startingCamera = sampleCameraAtTime(camera, timeline, start);
  const startingSubject = sampleObjectAtTime(subject, timeline, start).transform.position;
  const distance = offset ?? startingCamera.transform.position.map((value, i) => value - startingSubject[i]);
  const framing = Math.hypot(distance[0], distance[2]) > 0.1 ? distance : [2.2, 1.6, 2.2];
  const existing = findTimelineTrack(timeline, "camera", camera.id);
  const subjectTrack = findTimelineTrack(timeline, "object", subject.id);
  const times = new Set([start, end]);
  for (const frame of subjectTrack?.keyframes ?? []) {
    if (frame.time > start && frame.time < end) times.add(frame.time);
  }
  const follow = [...times].map<DirectorTimelineKeyframe>((time) => {
    const sampled = sampleObjectAtTime(subject, timeline, time);
    const [x, y, z] = sampled.transform.position;
    return {
      id: `kf_follow_${camera.id}_${time}`,
      time,
      transform: {
        ...startingCamera.transform,
        position: [x + framing[0], y + framing[1], z + framing[2]],
      },
      target: getDirectorObjectFocusTarget(sampled),
      fov: startingCamera.fov,
    };
  });
  const track: DirectorTimelineTrack = {
    id: timelineTrackId("camera", camera.id),
    kind: "camera",
    targetId: camera.id,
    name: camera.name,
    keyframes: [
      ...(existing?.keyframes ?? []).filter((frame) => frame.time < start - 0.001 || frame.time > end + 0.001),
      ...follow,
    ].sort((a, b) => a.time - b.time),
  };
  return {
    ...timeline,
    duration: Math.max(timeline.duration, end),
    tracks: existing ? timeline.tracks.map((item) => item === existing ? track : item) : [...timeline.tracks, track],
  };
}

export function formatTimelineTime(value: number) {
  const seconds = Math.max(0, Number(value) || 0);
  const whole = Math.floor(seconds);
  const tenth = Math.floor((seconds - whole) * 10);
  return `${whole}.${tenth}s`;
}
