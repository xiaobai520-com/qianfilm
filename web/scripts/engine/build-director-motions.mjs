// Bake the CC0 animation clips used by DramaClaw's Previz onto QianFilm's mannequin.
// Usage: node scripts/engine/build-director-motions.mjs D:/dramaclaw-main
import { readFileSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { AnimationMixer, Box3, LoopOnce, Quaternion, Vector3 } from 'three'
import { GLTFLoader } from 'three/addons/loaders/GLTFLoader.js'

const sourceProject = process.argv[2]
if (!sourceProject) throw new Error('Specify the DramaClaw repository directory')
const sourceDirectory = resolve(sourceProject, 'frontend/public/viewer-kit/quaternius')
const targetUrl = new URL('../../public/models/ue-mannequin-retopology.glb', import.meta.url)
const output = new URL('../../src/director3d/editor/runtime/ue4Mannequin/directorMotions.json', import.meta.url)

// Source and destination bones, plus their anatomical child for aligning the
// two bind poses (the Quaternius arms start in T, the destination arms in A).
const bones = [
  ['pelvis', 'Bip001_Pelvis_03'],
  ['spine_01', 'Bip001_Spine_04'], ['spine_03', 'Bip001_Spine1_05'],
  ['neck_01', 'Bip001_Neck_06'], ['Head', 'Bip001_Head_055'],
  ['clavicle_l', 'Bip001_L_Clavicle_07'],
  ['upperarm_l', 'Bip001_L_UpperArm_08', 'lowerarm_l', 'Bip001_L_Forearm_09'],
  ['lowerarm_l', 'Bip001_L_Forearm_09', 'hand_l', 'Bip001_L_Hand_010'],
  ['hand_l', 'Bip001_L_Hand_010', 'index_01_l', 'Bones_L_Finger1_015'],
  ['clavicle_r', 'Bip001_R_Clavicle_031'],
  ['upperarm_r', 'Bip001_R_UpperArm_032', 'lowerarm_r', 'Bip001_R_Forearm_033'],
  ['lowerarm_r', 'Bip001_R_Forearm_033', 'hand_r', 'Bip001_R_Hand_034'],
  ['hand_r', 'Bip001_R_Hand_034', 'index_01_r', 'Bones_R_Finger1_039'],
  ['thigh_l', 'Bip001_L_Thigh_057', 'calf_l', 'Bip001_L_Calf_058'],
  ['calf_l', 'Bip001_L_Calf_058', 'foot_l', 'Bip001_L_Foot_059'],
  ['foot_l', 'Bip001_L_Foot_059', 'ball_l', 'Bip001_L_Toe0_00'],
  ['ball_l', 'Bip001_L_Toe0_00'],
  ['thigh_r', 'Bip001_R_Thigh_061', 'calf_r', 'Bip001_R_Calf_062'],
  ['calf_r', 'Bip001_R_Calf_062', 'foot_r', 'Bip001_R_Foot_063'],
  ['foot_r', 'Bip001_R_Foot_063', 'ball_r', 'Bip001_R_Toe0_064'],
  ['ball_r', 'Bip001_R_Toe0_064'],
]

const clipNames = [
  'Idle_Loop', 'Walk_Loop', 'Sprint_Loop', 'Sitting_Idle_Loop', 'Crouch_Idle_Loop', 'Fixing_Kneeling',
  'Idle_FoldArms_Loop', 'Punch_Cross', 'OverhandThrow', 'Push_Loop', 'Interact', 'Idle_TalkingPhone_Loop',
  'Idle_Talking_Loop', 'Consume', 'LayToIdle', 'Walk_Carry_Loop', 'Pistol_Aim_Neutral', 'Sword_Idle',
]

async function loadUntexturedRig(file) {
  const glb = readFileSync(file)
  const jsonLength = glb.readUInt32LE(12)
  const json = JSON.parse(glb.toString('utf8', 20, 20 + jsonLength))
  // The bake reads geometry, skins and clips only; skip browser image decoding.
  for (const mesh of json.meshes) for (const primitive of mesh.primitives) delete primitive.material
  delete json.materials
  delete json.textures
  delete json.images
  const encoded = Buffer.from(JSON.stringify(json))
  const padded = Buffer.alloc(Math.ceil(encoded.length / 4) * 4, 32)
  encoded.copy(padded)
  const buffer = Buffer.concat([glb.subarray(0, 20), padded, glb.subarray(20 + jsonLength)])
  buffer.writeUInt32LE(buffer.length, 8)
  buffer.writeUInt32LE(padded.length, 12)
  return new GLTFLoader().parseAsync(Uint8Array.from(buffer).buffer, '')
}

function requireBone(root, name) {
  const bone = root.getObjectByName(name)
  if (!bone?.isBone) throw new Error(`Missing bone: ${name}`)
  return bone
}

function direction(parent, child) {
  return child.getWorldPosition(new Vector3()).sub(parent.getWorldPosition(new Vector3())).normalize()
}

const ual1 = await loadUntexturedRig(resolve(sourceDirectory, 'ual1/UAL1_Standard.glb'))
const ual2 = await loadUntexturedRig(resolve(sourceDirectory, 'ual2/UAL2_Standard.glb'))
const target = (await loadUntexturedRig(targetUrl)).scene
target.updateMatrixWorld(true)
const rest = new Map(bones.map(([, name]) => {
  const bone = requireBone(target, name)
  return [name, { local: bone.quaternion.clone(), world: bone.getWorldQuaternion(new Quaternion()) }]
}))
const clips = {}
const framesPerSecond = 30
const rotation = new Quaternion()
const parentRotation = new Quaternion()
const bounds = new Box3()
const round = (value) => Number(value.toFixed(5))

for (const name of clipNames) {
  const source = ual2.animations.some((clip) => clip.name === name) ? ual2 : ual1
  const clip = source.animations.find((item) => item.name === name)
  if (!clip) throw new Error(`Missing DramaClaw clip: ${name}`)
  source.scene.updateMatrixWorld(true)
  const bindings = bones.map(([sourceName, targetName, sourceChild, targetChild]) => {
    const from = requireBone(source.scene, sourceName)
    const to = requireBone(target, targetName)
    const targetRest = rest.get(targetName).world.clone()
    if (sourceChild && targetChild) {
      targetRest.premultiply(new Quaternion().setFromUnitVectors(
        direction(to, requireBone(target, targetChild)),
        direction(from, requireBone(source.scene, sourceChild)),
      ))
    }
    return { from, to, basis: from.getWorldQuaternion(new Quaternion()).invert().multiply(targetRest) }
  })
  const mixer = new AnimationMixer(source.scene)
  const action = mixer.clipAction(clip)
  action.setLoop(LoopOnce, 1).play()
  action.clampWhenFinished = true
  const steps = Math.ceil(clip.duration * framesPerSecond)
  const frames = []
  for (let i = 0; i <= steps; i++) {
    mixer.setTime(Math.min(clip.duration - 0.00001, clip.duration * i / steps))
    source.scene.updateMatrixWorld(true)
    const values = []
    for (const { from, to, basis } of bindings) {
      from.getWorldQuaternion(rotation).multiply(basis)
      to.parent.getWorldQuaternion(parentRotation).invert()
      to.quaternion.copy(parentRotation.multiply(rotation)).normalize()
      to.updateWorldMatrix(false, false)
      values.push(...to.quaternion.toArray().map(round))
    }
    target.updateMatrixWorld(true)
    bounds.setFromObject(target, true)
    values.push(round(-bounds.min.y), round(bounds.max.y - bounds.min.y))
    frames.push(values)
  }
  mixer.stopAllAction()
  for (const { to } of bindings) to.quaternion.copy(rest.get(to.name).local)
  target.updateMatrixWorld(true)
  clips[name] = { duration: round(clip.duration), frames }
}

writeFileSync(output, JSON.stringify({ bones: bones.map(([, name]) => name), clips }) + '\n')
console.log(`Baked ${clipNames.length} original Quaternius clips from DramaClaw into ${output.pathname}`)
