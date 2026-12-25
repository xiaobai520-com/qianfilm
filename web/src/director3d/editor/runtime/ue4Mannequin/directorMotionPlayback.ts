import { MathUtils } from 'three'
import { MANNEQUIN_POSE_PRESETS } from '../../presets/mannequinPosePresets'
import type { DirectorObject, DirectorTimeline, DirectorTimelineKeyframe } from '../../schema/directorProject'
import { findTimelineTrack } from '../../schema/timeline'
import library from './directorMotions.json'

type ClipName = keyof typeof library.clips
type ClipSample = { clip: ClipName; time: number }
export type DirectorMotionSample = { primary: ClipSample; previous?: ClipSample; weight: number }

// Selections and static sample times follow DramaClaw Previz for the shared poses.
const motionPoses: Partial<Record<string, { clip: ClipName; poseTime: number; loop?: boolean; fixed?: boolean }>> = {
  stand: { clip: 'Idle_Loop', poseTime: 0.25, loop: true },
  walk: { clip: 'Walk_Loop', poseTime: 0.35, loop: true },
  run: { clip: 'Sprint_Loop', poseTime: 0.25, loop: true },
  sit: { clip: 'Sitting_Idle_Loop', poseTime: 0.45, loop: true },
  crouch: { clip: 'Crouch_Idle_Loop', poseTime: 0.25, loop: true },
  'kneel-one': { clip: 'Fixing_Kneeling', poseTime: 0.35 },
  'cross-arms': { clip: 'Idle_FoldArms_Loop', poseTime: 0.25, loop: true },
  fight: { clip: 'Punch_Cross', poseTime: 0.28 },
  throw: { clip: 'OverhandThrow', poseTime: 0.35 },
  push: { clip: 'Push_Loop', poseTime: 0.65, loop: true },
  reach: { clip: 'Interact', poseTime: 0.55 },
  phone: { clip: 'Idle_TalkingPhone_Loop', poseTime: 0.3, loop: true },
  talk: { clip: 'Idle_Talking_Loop', poseTime: 0.3, loop: true },
  eat: { clip: 'Consume', poseTime: 0.75 },
  lie: { clip: 'LayToIdle', poseTime: 0.02, fixed: true },
  hold: { clip: 'Walk_Carry_Loop', poseTime: 0.18, fixed: true },
  point: { clip: 'Pistol_Aim_Neutral', poseTime: 0.35, fixed: true },
  sword: { clip: 'Sword_Idle', poseTime: 0.25, loop: true },
}

function uneditedPose(controls: Record<string, number>, pose: string) {
  const preset = MANNEQUIN_POSE_PRESETS.find((entry) => entry.id === pose)
  return !!preset && [...new Set([...Object.keys(controls), ...Object.keys(preset.controls)])]
    .every((key) => (controls[key] ?? 0) === (preset.controls[key] ?? 0))
}

function distanceBetween(a: DirectorTimelineKeyframe, b: DirectorTimelineKeyframe) {
  return Math.hypot(b.transform.position[0] - a.transform.position[0], b.transform.position[2] - a.transform.position[2])
}

export function sampleDirectorMotion(object: DirectorObject, timeline: DirectorTimeline | undefined, time: number): DirectorMotionSample | undefined {
  if (object.characterRig?.rigType !== 'ue4-mannequin' || object.characterLook) return undefined
  const base = object.characterRig
  const frames = [...(findTimelineTrack(timeline, 'object', object.id)?.keyframes ?? [])].sort((a, b) => a.time - b.time)
  const poses = frames.filter((frame) => frame.posePresetId !== undefined || frame.poseControls !== undefined)
  const hasTravel = frames.some((frame, index) => index > 0 && distanceBetween(frames[index - 1]!, frame) > 0.002)

  function indexAt<T extends DirectorTimelineKeyframe>(entries: T[], at: number) {
    let index = entries.length - 1
    while (index >= 0 && entries[index]!.time > at) index--
    return index
  }

  function cue(at: number) {
    const poseFrame = poses[indexAt(poses, at)] ?? poses[0]
    const pose = poseFrame?.posePresetId ?? base.posePresetId ?? 'stand'
    const preset = MANNEQUIN_POSE_PRESETS.find((entry) => entry.id === pose)
    const controls = poseFrame ? poseFrame.poseControls ?? preset?.controls ?? {} : base.controls
    if (!uneditedPose(controls, pose)) return undefined
    const segment = indexAt(frames, at)
    const distance = segment >= 0 && segment + 1 < frames.length ? distanceBetween(frames[segment]!, frames[segment + 1]!) : 0
    const moving = distance > 0.002
    const gaitPose = pose === 'walk' || pose === 'run'
    const gait = moving && (gaitPose || pose === 'stand' || pose === 'hold')
    const motion = motionPoses[pose === 'stand' && moving ? 'walk' : gaitPose && hasTravel && !moving ? 'stand' : pose]
    if (!motion) return undefined
    const duration = library.clips[motion.clip].duration
    let seconds = motion.poseTime
    const started = poseFrame !== undefined && at >= poseFrame.time
    if (gait) {
      let traveled = 0
      const start = poseFrame?.time ?? frames[0]!.time
      for (let i = 0; i <= segment; i++) {
        const a = frames[i]!
        const b = frames[i + 1]!
        const span = b.time - a.time
        if (span <= 0) continue
        const covered = Math.max(0, Math.min(at, b.time) - Math.max(start, a.time))
        traveled += distanceBetween(a, b) * covered / span
      }
      const stride = pose === 'run' ? 2.6 : 1.4
      seconds = MathUtils.euclideanModulo(motion.poseTime + traveled * duration / stride, duration)
    } else if (started && pose !== 'stand' && !motion.fixed && !(gaitPose && hasTravel)) {
      const elapsed = at - poseFrame.time
      seconds = motion.loop ? (motion.poseTime + elapsed) % duration : Math.min(elapsed, duration)
    }
    return { sample: { clip: motion.clip, time: seconds }, moving: gait }
  }

  const current = cue(time)
  if (!current) return undefined
  const index = indexAt(frames, time)
  const boundary = frames[index]?.time
  if (boundary !== undefined) {
    const window = Math.min(0.2, ((frames[index + 1]?.time ?? boundary + 0.4) - boundary) / 2)
    const elapsed = time - boundary
    if (elapsed < window) {
      const previous = cue(boundary - 0.00001)
      if (previous && (previous.sample.clip !== current.sample.clip || previous.moving !== current.moving)) {
        return { primary: current.sample, previous: previous.sample, weight: MathUtils.smoothstep(elapsed, 0, window) }
      }
    }
  }
  return { primary: current.sample, weight: 1 }
}

export const directorMotionLibrary = library
