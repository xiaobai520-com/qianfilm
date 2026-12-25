import {
  Box3,
  Color,
  Group,
  MathUtils,
  Matrix4,
  MeshStandardMaterial,
  Quaternion,
  Vector3,
  type Material,
  type Object3D,
  type SkinnedMesh,
} from 'three'
import { GLTFLoader, type GLTF } from 'three/examples/jsm/loaders/GLTFLoader.js'
import { clone as cloneSkeleton } from 'three/examples/jsm/utils/SkeletonUtils.js'
import type { CharacterRigState } from '../../schema/directorProject'
import { VIEWPORT_OBJECT_LABEL_VERTICAL_GAP } from '../../schema/viewportLabels'
import type { CharacterBodyType } from '../mannequin/bodyTypes'
import {
  UE4_MANNEQUIN_MODEL_URL,
  getUE4ModelScale,
} from './ue4MannequinRig'
import {
  applyUE4RestPoseAndRig,
  captureUE4RestPose,
  type UE4RestPose,
} from './ue4MannequinPoseApplication'
import { directorMotionLibrary, type DirectorMotionSample } from './directorMotionPlayback'

let gltfPromise: Promise<GLTF> | null = null

export function loadUE4Gltf(): Promise<GLTF> {
  gltfPromise ??= new GLTFLoader().loadAsync(UE4_MANNEQUIN_MODEL_URL)
  return gltfPromise
}

function isSkinnedMesh(object: Object3D): object is SkinnedMesh {
  return 'isSkinnedMesh' in object && object.isSkinnedMesh === true
}

function cloneMaterialInstance(material: Material | Material[]) {
  return Array.isArray(material) ? material.map((item) => item.clone()) : material.clone()
}

function tintMaterial(material: Material | Material[], color: string) {
  const materials = Array.isArray(material) ? material : [material]
  const nextColor = new Color(color)
  materials.forEach((item) => {
    if (item instanceof MeshStandardMaterial && item.name !== 'SK_Mannequin_M_UE4Man_ChestLogo') {
      item.color.copy(nextColor)
      item.roughness = 0.68
      item.metalness = 0.04
      item.needsUpdate = true
    }
  })
}

function tintScene(scene: Object3D, color: string) {
  scene.traverse((object) => {
    object.frustumCulled = false
    if (!isSkinnedMesh(object)) return
    object.castShadow = true
    object.receiveShadow = true
    if (!object.userData.storyAiIsolatedMaterial) {
      object.material = cloneMaterialInstance(object.material)
      object.userData.storyAiIsolatedMaterial = true
    }
    tintMaterial(object.material, color)
  })
}

function getBoundsInParentLocal(object: Object3D) {
  ;(object.parent ?? object).updateMatrixWorld(true)
  const worldBounds = new Box3().setFromObject(object, true)
  if (!object.parent || worldBounds.isEmpty()) return worldBounds

  const parentInverse = new Matrix4().copy(object.parent.matrixWorld).invert()
  const bounds = new Box3().makeEmpty()
  const vertex = new Vector3()
  const xs = [worldBounds.min.x, worldBounds.max.x]
  const ys = [worldBounds.min.y, worldBounds.max.y]
  const zs = [worldBounds.min.z, worldBounds.max.z]

  xs.forEach((x) => {
    ys.forEach((y) => {
      zs.forEach((z) => {
        vertex.set(x, y, z).applyMatrix4(parentInverse)
        bounds.expandByPoint(vertex)
      })
    })
  })
  return bounds
}

function alignToGround(scene: Object3D) {
  const rootX = scene.position.x
  const rootZ = scene.position.z
  scene.position.set(rootX, 0, rootZ)

  for (let attempt = 0; attempt < 5; attempt += 1) {
    const bounds = getBoundsInParentLocal(scene)
    const correctionY = bounds.isEmpty() || !Number.isFinite(bounds.min.y) ? 0 : -bounds.min.y
    if (Math.abs(correctionY) < 0.00001) break
    scene.position.set(rootX, scene.position.y + correctionY, rootZ)
  }

  scene.position.set(rootX, scene.position.y, rootZ)
  ;(scene.parent ?? scene).updateMatrixWorld(true)
}

export class UE4MannequinInstance {
  readonly group = new Group()
  readonly scene: Group
  readonly restPose: UE4RestPose
  labelAnchorY = 2.04
  private tintedColor = ''
  private poseKey = ''
  private motionKey = ''
  private bodyType: CharacterBodyType = 'mannequin'
  private readonly motionBones: (Object3D | undefined)[]
  private readonly motionRotation = new Quaternion()
  private readonly previousRotation = new Quaternion()
  private readonly nextRotation = new Quaternion()

  constructor(gltfScene: Group) {
    this.scene = cloneSkeleton(gltfScene) as Group
    this.restPose = captureUE4RestPose(this.scene)
    this.motionBones = directorMotionLibrary.bones.map((name) => this.scene.getObjectByName(name))
    this.group.name = 'ue-retopology-mannequin'
    this.group.add(this.scene)
  }

  update(bodyType: CharacterBodyType | undefined, color: string, rigState: CharacterRigState | undefined, motion?: DirectorMotionSample) {
    const nextBodyType = bodyType ?? 'mannequin'
    this.group.scale.set(...getUE4ModelScale(nextBodyType))

    if (this.tintedColor !== color) {
      tintScene(this.scene, color)
      this.tintedColor = color
    }

    const controls = rigState?.controls ?? {}
    const nextPoseKey = JSON.stringify(controls)
    const nextMotionKey = motion ? JSON.stringify(motion) : ''
    if (
      this.poseKey !== nextPoseKey ||
      this.bodyType !== nextBodyType ||
      !!this.motionKey !== !!nextMotionKey
    ) {
      applyUE4RestPoseAndRig(this.scene, {
        bodyType: nextBodyType,
        controls,
        restPose: this.restPose,
      })
      this.poseKey = nextPoseKey
      this.bodyType = nextBodyType
      if (!motion) {
        alignToGround(this.scene)
        const bounds = getBoundsInParentLocal(this.scene)
        if (!bounds.isEmpty() && Number.isFinite(bounds.max.y)) {
          this.labelAnchorY = Number((bounds.max.y + VIEWPORT_OBJECT_LABEL_VERTICAL_GAP).toFixed(4))
        }
      }
      this.motionKey = ''
    }
    if (motion && nextMotionKey !== this.motionKey) {
      this.applyMotion(motion)
      this.motionKey = nextMotionKey
    }
  }

  private applyMotion(motion: DirectorMotionSample) {
    const bracket = (sample: DirectorMotionSample['primary']) => {
      const clip = directorMotionLibrary.clips[sample.clip]
      const frame = MathUtils.clamp(sample.time / clip.duration, 0, 1) * (clip.frames.length - 1)
      const index = Math.floor(frame)
      return { a: clip.frames[index]!, b: clip.frames[Math.min(index + 1, clip.frames.length - 1)]!, t: frame - index }
    }
    const current = bracket(motion.primary)
    const previous = motion.previous ? bracket(motion.previous) : undefined
    this.motionBones.forEach((bone, index) => {
      if (!bone) return
      const start = index * 4
      const sample = (frames: typeof current, rotation: Quaternion) => rotation.fromArray(frames.a, start)
        .slerp(this.nextRotation.fromArray(frames.b, start), frames.t)
      const rotation = sample(current, this.motionRotation)
      if (previous) rotation.slerp(sample(previous, this.previousRotation), 1 - motion.weight)
      bone.quaternion.copy(rotation).normalize()
    })
    const scalar = (index: number) => {
      const value = MathUtils.lerp(current.a[index]!, current.b[index]!, current.t)
      return previous ? MathUtils.lerp(MathUtils.lerp(previous.a[index]!, previous.b[index]!, previous.t), value, motion.weight) : value
    }
    const groundIndex = this.motionBones.length * 4
    this.scene.position.y = scalar(groundIndex)
    this.labelAnchorY = (scalar(groundIndex + 1) + VIEWPORT_OBJECT_LABEL_VERTICAL_GAP) * this.group.scale.y
  }

  dispose() {
    this.group.removeFromParent()
    this.scene.traverse((object) => {
      const mesh = object as SkinnedMesh
      mesh.geometry?.dispose()
      const material = mesh.material as Material | Material[] | undefined
      if (Array.isArray(material)) material.forEach((item) => item.dispose())
      else material?.dispose()
    })
  }
}

export async function createUE4Mannequin(
  bodyType: CharacterBodyType | undefined,
  color: string,
  rigState: CharacterRigState | undefined,
) {
  const gltf = await loadUE4Gltf()
  const instance = new UE4MannequinInstance(gltf.scene)
  instance.update(bodyType, color, rigState)
  return instance
}
