import {
  CapsuleGeometry,
  CylinderGeometry,
  Group,
  Mesh,
  MeshStandardMaterial,
  SphereGeometry,
  TorusGeometry,
  type Material,
  type Vector3Tuple,
} from 'three'
import type { CharacterRigState } from '../../schema/directorProject'
import type { DirectorCharacterLook } from '../../schema/modelShape'
import {
  getBodyPreset,
  type CharacterBodyType,
} from './bodyTypes'
import {
  degreesToRadians,
  getBodyTypePoseLimit,
  getRotationFromControls,
  getSingleAxisRotation,
} from './mannequinPose'

function humanoidMaterial(color: string) {
  return new MeshStandardMaterial({ color, metalness: 0.04, roughness: 0.74 })
}

function detailMaterial() {
  return new MeshStandardMaterial({ color: '#070A0F', metalness: 0.02, roughness: 0.82 })
}

function applyTransform(
  mesh: Mesh,
  position?: Vector3Tuple,
  rotation?: Vector3Tuple,
  scale?: Vector3Tuple,
) {
  if (position) mesh.position.set(position[0], position[1], position[2])
  if (rotation) mesh.rotation.set(rotation[0], rotation[1], rotation[2])
  if (scale) mesh.scale.set(scale[0], scale[1], scale[2])
  return mesh
}

function segment(
  color: string,
  length: number,
  position: Vector3Tuple,
  radius: number,
  rotation?: Vector3Tuple,
  scale: Vector3Tuple = [1, 1, 1],
) {
  const mesh = new Mesh(new CapsuleGeometry(radius, length, 12, 22), humanoidMaterial(color))
  return applyTransform(mesh, position, rotation, scale)
}

function joint(
  color: string,
  position: Vector3Tuple,
  radius: number,
  scale: Vector3Tuple = [1, 1, 1],
) {
  const mesh = new Mesh(new SphereGeometry(radius, 18, 18), humanoidMaterial(color))
  return applyTransform(mesh, position, undefined, scale)
}

function hand(
  color: string,
  position: Vector3Tuple,
  radius: number,
  scale: Vector3Tuple,
  side: 'left' | 'right',
) {
  const group = new Group()
  group.position.set(...position)
  group.scale.set(...scale)
  const sign = side === 'left' ? -1 : 1

  const palm = new Mesh(new SphereGeometry(radius, 18, 18), humanoidMaterial(color))
  group.add(palm)

  const thumb = new Mesh(
    new CapsuleGeometry(radius * 0.24, radius * 0.62, 8, 12),
    humanoidMaterial(color),
  )
  thumb.position.set(sign * radius * 0.76, -radius * 0.12, radius * 0.36)
  thumb.rotation.set(0.18, 0, sign * 0.72)
  thumb.scale.set(0.58, 0.85, 0.52)
  group.add(thumb)

  const fingers = new Mesh(
    new CapsuleGeometry(radius * 0.34, radius * 0.7, 8, 12),
    humanoidMaterial(color),
  )
  fingers.position.set(0, -radius * 0.44, radius * 0.22)
  fingers.rotation.set(0.18, 0, 0)
  fingers.scale.set(1.12, 0.56, 0.48)
  group.add(fingers)

  return group
}

function foot(
  color: string,
  length: number,
  position: Vector3Tuple,
  radius: number,
  scale: Vector3Tuple,
) {
  const group = new Group()
  group.position.set(...position)

  const footMesh = new Mesh(new CapsuleGeometry(radius, length, 12, 18), humanoidMaterial(color))
  footMesh.rotation.set(Math.PI / 2, 0, 0)
  footMesh.scale.set(...scale)
  group.add(footMesh)

  const toeCap = new Mesh(new SphereGeometry(radius, 16, 12), humanoidMaterial(color))
  toeCap.position.set(0, -radius * 0.04, length * 0.48)
  toeCap.scale.set(scale[0] * 0.92, scale[1] * 0.72, scale[2] * 0.48)
  group.add(toeCap)

  return group
}

interface TorsoOptions {
  color: string
  bottomColor?: string
  abdomenPosition: Vector3Tuple
  abdomenScale: Vector3Tuple
  chestPosition: Vector3Tuple
  chestScale: Vector3Tuple
  pelvisPosition: Vector3Tuple
  pelvisRadius: number
  pelvisScale: Vector3Tuple
  torsoLowerHeight: number
  torsoLowerRadius: number
  torsoUpperHeight: number
  torsoUpperRadius: number
}

function torso(options: TorsoOptions) {
  const {
    color,
    abdomenPosition,
    abdomenScale,
    chestPosition,
    chestScale,
    pelvisPosition,
    pelvisRadius,
    pelvisScale,
    torsoLowerHeight,
    torsoLowerRadius,
    torsoUpperHeight,
    torsoUpperRadius,
  } = options
  const chestRingRadius = torsoUpperRadius * chestScale[0] * 0.78
  const waistRingRadius = torsoLowerRadius * abdomenScale[0] * 0.92
  const group = new Group()

  const chest = new Mesh(
    new CapsuleGeometry(torsoUpperRadius, torsoUpperHeight, 18, 28),
    humanoidMaterial(color),
  )
  applyTransform(chest, chestPosition, undefined, chestScale)
  group.add(chest)

  const chestSeam = new Mesh(
    new TorusGeometry(chestRingRadius, Math.max(torsoUpperRadius * 0.028, 0.006), 8, 40),
    detailMaterial(),
  )
  applyTransform(chestSeam, [
    chestPosition[0],
    chestPosition[1] - torsoUpperHeight * 0.38,
    chestPosition[2],
  ], [Math.PI / 2, 0, 0], [1, chestScale[2] / chestScale[0], 1])
  group.add(chestSeam)

  const abdomen = new Mesh(
    new CapsuleGeometry(torsoLowerRadius, torsoLowerHeight, 16, 24),
    humanoidMaterial(color),
  )
  applyTransform(abdomen, abdomenPosition, undefined, abdomenScale)
  group.add(abdomen)

  const waistSeam = new Mesh(
    new TorusGeometry(waistRingRadius, Math.max(torsoLowerRadius * 0.026, 0.005), 8, 40),
    detailMaterial(),
  )
  applyTransform(waistSeam, [
    abdomenPosition[0],
    abdomenPosition[1] - torsoLowerHeight * 0.46,
    abdomenPosition[2],
  ], [Math.PI / 2, 0, 0], [1, abdomenScale[2] / abdomenScale[0], 1])
  group.add(waistSeam)

  const pelvis = new Mesh(new SphereGeometry(pelvisRadius, 24, 20), humanoidMaterial(options.bottomColor || color))
  applyTransform(pelvis, pelvisPosition, undefined, pelvisScale)
  group.add(pelvis)

  return group
}

interface HeadOptions {
  color: string
  hair?: Pick<DirectorCharacterLook, 'hair' | 'hairColor'>
  eyeRadius: number
  faceOffsetZ: number
  headRadius: number
  headScale: Vector3Tuple
  mouthScale: Vector3Tuple
  neckHeight: number
  neckPosition: Vector3Tuple
  neckRadius: number
  noseScale: Vector3Tuple
  position: Vector3Tuple
  rotation: Vector3Tuple
}

function head(options: HeadOptions) {
  const {
    color,
    eyeRadius,
    faceOffsetZ,
    headRadius,
    headScale,
    mouthScale,
    neckHeight,
    neckPosition,
    neckRadius,
    noseScale,
    position,
    rotation,
  } = options
  const group = new Group()
  const eyeY = headRadius * 0.16
  const eyeX = headRadius * 0.26
  const faceZ = faceOffsetZ + headRadius * 0.08

  const neck = new Mesh(
    new CylinderGeometry(neckRadius * 0.9, neckRadius, neckHeight, 18),
    humanoidMaterial(color),
  )
  neck.position.set(...neckPosition)
  group.add(neck)

  const headGroup = new Group()
  headGroup.position.set(...position)
  headGroup.rotation.set(...rotation)

  const headMesh = new Mesh(new SphereGeometry(headRadius, 28, 24), humanoidMaterial(color))
  headMesh.scale.set(...headScale)
  headGroup.add(headMesh)

  const muzzle = new Mesh(new SphereGeometry(headRadius * 0.38, 16, 12), humanoidMaterial(color))
  muzzle.position.set(0, -headRadius * 0.08, faceOffsetZ)
  muzzle.scale.set(0.7, 0.52, 0.25)
  headGroup.add(muzzle)

  for (const sign of [-1, 1]) {
    const eye = new Mesh(new SphereGeometry(eyeRadius, 10, 8), detailMaterial())
    eye.position.set(sign * eyeX, eyeY, faceZ)
    eye.scale.set(1, 0.58, 0.32)
    headGroup.add(eye)
  }

  const nose = new Mesh(new SphereGeometry(headRadius * 0.11, 12, 10), humanoidMaterial(color))
  nose.position.set(0, -headRadius * 0.04, faceZ + headRadius * 0.05)
  nose.scale.set(...noseScale)
  headGroup.add(nose)

  const mouth = new Mesh(new SphereGeometry(headRadius * 0.12, 12, 8), detailMaterial())
  mouth.position.set(0, -headRadius * 0.24, faceZ + headRadius * 0.025)
  mouth.scale.set(...mouthScale)
  headGroup.add(mouth)

  if (options.hair && options.hair.hair !== 'bald') {
    const material = humanoidMaterial(options.hair.hairColor)
    const cap = new Mesh(new SphereGeometry(headRadius * 1.05, 24, 16, 0, Math.PI * 2, 0, Math.PI * 0.54), material)
    cap.scale.set(headScale[0], headScale[1], headScale[2])
    headGroup.add(cap)
    if (options.hair.hair === 'long' || options.hair.hair === 'bun') {
      const long = options.hair.hair === 'long'
      const hair = new Mesh(new SphereGeometry(headRadius, 20, 16), material)
      hair.position.set(0, headRadius * (long ? -0.55 : 0.64), -headRadius * 0.51)
      hair.scale.set(long ? headScale[0] : 0.45, long ? 1.52 : 0.44, long ? 0.55 : 0.49)
      headGroup.add(hair)
    }
  }

  group.add(headGroup)
  return group
}

function clampDegrees(value: number, bodyType?: CharacterBodyType) {
  const limit = getBodyTypePoseLimit(bodyType)
  return Math.min(limit, Math.max(-limit, value))
}

function limbRotation(controls: Record<string, number>, prefix: string, bodyType?: CharacterBodyType) {
  return [
    degreesToRadians(clampDegrees(controls[`${prefix}.pitch`] ?? 0, bodyType)),
    degreesToRadians(clampDegrees(controls[`${prefix}.twist`] ?? 0, bodyType)),
    degreesToRadians(clampDegrees(controls[`${prefix}.spread`] ?? 0, bodyType)),
  ] as Vector3Tuple
}

export function createProceduralMannequin(
  bodyType: CharacterBodyType | undefined,
  color: string,
  rigState: CharacterRigState | undefined,
  look?: DirectorCharacterLook,
) {
  const preset = getBodyPreset(bodyType)
  const controls = rigState?.controls ?? {}
  const p = { ...preset.proportions }
  if (look) {
    p.hipY += (p.thighLength + p.calfLength) * (look.legs - 1)
    p.thighLength *= look.legs
    p.calfLength *= look.legs
    p.headRadius *= look.head
    p.eyeRadius *= look.head
    p.faceOffsetZ *= look.head
    p.shoulderWidth *= look.shoulders
    p.torsoUpperScale = [p.torsoUpperScale[0] * look.shoulders, p.torsoUpperScale[1], p.torsoUpperScale[2]]
    p.torsoLowerScale = [p.torsoLowerScale[0] * look.waist, p.torsoLowerScale[1], p.torsoLowerScale[2]]
  }
  const upper = look?.top || color
  const lower = look?.bottom || color
  const skin = look?.skin || color

  const bodyRotation = getRotationFromControls(controls, 'body', preset.bodyType) as Vector3Tuple
  const torsoRotation = getRotationFromControls(controls, 'torso', preset.bodyType) as Vector3Tuple
  const headRotation = getRotationFromControls(controls, 'head', preset.bodyType) as Vector3Tuple
  const leftShoulderRotation = limbRotation(controls, 'leftShoulder', preset.bodyType)
  const rightShoulderRotation = limbRotation(controls, 'rightShoulder', preset.bodyType)
  const leftElbowRotation = getSingleAxisRotation(controls, 'leftElbow.bend', preset.bodyType)
  const rightElbowRotation = getSingleAxisRotation(controls, 'rightElbow.bend', preset.bodyType)
  const leftHipRotation = limbRotation(controls, 'leftHip', preset.bodyType)
  const rightHipRotation = limbRotation(controls, 'rightHip', preset.bodyType)
  const leftKneeRotation = getSingleAxisRotation(controls, 'leftKnee.bend', preset.bodyType)
  const rightKneeRotation = getSingleAxisRotation(controls, 'rightKnee.bend', preset.bodyType)

  const abdomenY = p.hipY + p.pelvisRadius * 0.6 + p.torsoLowerHeight * 0.5
  const chestY = abdomenY + p.torsoLowerHeight * 0.5 + p.torsoUpperHeight * 0.5 + p.torsoUpperRadius * 0.1
  const neckY = chestY + p.torsoUpperHeight * 0.5 + p.neckHeight * 0.5 + p.torsoUpperRadius * 0.2
  const headY = neckY + p.neckHeight * 0.5 + p.headRadius * 0.75

  const shoulderY = chestY + p.torsoUpperHeight * 0.16 + p.shoulderRadius * 0.4
  const armOriginY = shoulderY - p.shoulderRadius * 0.55
  const elbowY = -(p.upperArmLength + p.upperArmRadius + p.elbowRadius)
  const wristY = -(p.forearmLength + p.forearmRadius + p.wristRadius)
  const handY = wristY - p.handRadius - 0.05

  const hipJointY = p.hipY - p.pelvisRadius * 0.15
  const legOriginY = p.hipY - p.pelvisRadius * 0.35
  const kneeY = -(p.thighLength + p.thighRadius + p.kneeRadius)
  const ankleY = -(p.calfLength + p.calfRadius + p.ankleRadius)
  const footY = ankleY - p.footRadius - 0.045
  const jointScale: Vector3Tuple = [p.jointRadiusScale, p.jointRadiusScale, p.jointRadiusScale]

  const root = new Group()
  root.name = `procedural-${preset.bodyType}`
  root.rotation.set(...bodyRotation)
  root.scale.set(...preset.defaultScale)

  const torsoGroup = new Group()
  torsoGroup.rotation.set(...torsoRotation)
  torsoGroup.add(
    torso({
      color: upper,
      bottomColor: lower,
      abdomenPosition: [0, abdomenY, 0],
      abdomenScale: p.torsoLowerScale,
      chestPosition: [0, chestY, 0],
      chestScale: p.torsoUpperScale,
      pelvisPosition: [0, p.hipY, 0],
      pelvisRadius: p.pelvisRadius,
      pelvisScale: p.pelvisScale,
      torsoLowerHeight: p.torsoLowerHeight,
      torsoLowerRadius: p.torsoLowerRadius,
      torsoUpperHeight: p.torsoUpperHeight,
      torsoUpperRadius: p.torsoUpperRadius,
    }),
  )
  torsoGroup.add(
    head({
      color: skin,
      hair: look,
      eyeRadius: p.eyeRadius,
      faceOffsetZ: p.faceOffsetZ,
      headRadius: p.headRadius,
      headScale: p.headScale,
      mouthScale: p.mouthScale,
      neckHeight: p.neckHeight,
      neckPosition: [0, neckY, 0],
      neckRadius: p.neckRadius,
      noseScale: p.noseScale,
      position: [0, headY, 0],
      rotation: headRotation,
    }),
  )

  torsoGroup.add(joint(upper, [-p.shoulderWidth * 0.86, shoulderY, 0], p.shoulderRadius, jointScale))
  torsoGroup.add(joint(upper, [p.shoulderWidth * 0.86, shoulderY, 0], p.shoulderRadius, jointScale))

  for (const side of ['left', 'right'] as const) {
    const sign = side === 'left' ? -1 : 1
    const shoulderGroup = new Group()
    shoulderGroup.position.set(sign * p.shoulderWidth, armOriginY, 0)
    shoulderGroup.rotation.set(...(side === 'left' ? leftShoulderRotation : rightShoulderRotation))
    shoulderGroup.add(
      segment(
        upper,
        p.upperArmLength,
        [0, -(p.upperArmLength * 0.5 + p.upperArmRadius), 0],
        p.upperArmRadius,
      ),
    )

    const elbowGroup = new Group()
    elbowGroup.position.set(0, elbowY, 0)
    elbowGroup.rotation.set(...(side === 'left' ? leftElbowRotation : rightElbowRotation))
    elbowGroup.add(joint(upper, [0, 0, 0], p.elbowRadius, jointScale))
    elbowGroup.add(
      segment(
        upper,
        p.forearmLength,
        [0, -(p.forearmLength * 0.5 + p.forearmRadius), 0],
        p.forearmRadius,
      ),
    )
    elbowGroup.add(joint(skin, [0, wristY, 0], p.wristRadius, jointScale))
    elbowGroup.add(hand(skin, [0, handY, 0.02], p.handRadius, p.handScale, side))
    shoulderGroup.add(elbowGroup)
    torsoGroup.add(shoulderGroup)
  }

  root.add(torsoGroup)

  root.add(joint(lower, [-p.legSpread, hipJointY, 0], p.thighRadius * 1.08, jointScale))
  root.add(joint(lower, [p.legSpread, hipJointY, 0], p.thighRadius * 1.08, jointScale))

  for (const side of ['left', 'right'] as const) {
    const sign = side === 'left' ? -1 : 1
    const hipGroup = new Group()
    hipGroup.position.set(sign * p.legSpread, legOriginY, 0)
    hipGroup.rotation.set(...(side === 'left' ? leftHipRotation : rightHipRotation))
    hipGroup.add(
      segment(lower, p.thighLength, [0, -(p.thighLength * 0.5 + p.thighRadius), 0], p.thighRadius),
    )

    const kneeGroup = new Group()
    kneeGroup.position.set(0, kneeY, 0)
    kneeGroup.rotation.set(...(side === 'left' ? leftKneeRotation : rightKneeRotation))
    kneeGroup.add(joint(lower, [0, 0, 0], p.kneeRadius, jointScale))
    kneeGroup.add(
      segment(lower, p.calfLength, [0, -(p.calfLength * 0.5 + p.calfRadius), 0], p.calfRadius),
    )
    kneeGroup.add(joint(lower, [0, ankleY, 0], p.ankleRadius, jointScale))
    kneeGroup.add(foot(lower, p.footLength, [0, footY, p.footRadius * 0.74], p.footRadius, p.footScale))
    hipGroup.add(kneeGroup)
    root.add(hipGroup)
  }

  if (look) {
    const sole = legOriginY + kneeY + footY - p.footRadius * p.footScale[1]
    const top = headY + p.headRadius * p.headScale[1]
    const scale = 1.72 / (top - sole)
    root.scale.setScalar(scale)
    root.position.y = -sole * scale
  }

  return root
}

export function disposeObject(root: import('three').Object3D) {
  root.traverse((object) => {
    const mesh = object as Mesh
    if (mesh.geometry) mesh.geometry.dispose()
    const material = mesh.material as Material | Material[] | undefined
    if (Array.isArray(material)) material.forEach((item) => item.dispose())
    else material?.dispose()
  })
}
