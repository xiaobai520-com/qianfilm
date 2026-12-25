import {
  Box3,
  BoxGeometry,
  CapsuleGeometry,
  ConeGeometry,
  CylinderGeometry,
  Group,
  LatheGeometry,
  Mesh,
  MeshStandardMaterial,
  SphereGeometry,
  TorusGeometry,
  Vector2,
  Vector3,
  type BufferGeometry,
  type Object3D,
} from 'three'
import { FBXLoader } from 'three/examples/jsm/loaders/FBXLoader.js'
import { GLTFLoader } from 'three/examples/jsm/loaders/GLTFLoader.js'
import { OBJLoader } from 'three/examples/jsm/loaders/OBJLoader.js'
import { clone as cloneSkeleton } from 'three/examples/jsm/utils/SkeletonUtils.js'
import type { GeometryPrimitiveType } from '../schema/directorProject'
import { DEFAULT_LATHE_PROFILE, type DirectorModelPart } from '../schema/modelShape'
import { getLocalModelObjectUrl } from '../loaders/localModelStorage'

const IMPORTED_MODEL_TARGET_MAX_SIZE = 2

export function createGeometryPrimitive(type: GeometryPrimitiveType, color = '#d7e7ff') {
  const material = new MeshStandardMaterial({ color, metalness: 0.02, roughness: 0.68 })
  let geometry: BoxGeometry | SphereGeometry | CylinderGeometry | TorusGeometry | ConeGeometry
  let position: [number, number, number] = [0, 0.5, 0]
  let rotation: [number, number, number] = [0, 0, 0]

  switch (type) {
    case 'sphere':
      geometry = new SphereGeometry(0.55, 32, 16)
      position = [0, 0.55, 0]
      break
    case 'cylinder':
      geometry = new CylinderGeometry(0.45, 0.45, 1.2, 32, 12)
      position = [0, 0.6, 0]
      break
    case 'torus':
      geometry = new TorusGeometry(0.45, 0.14, 16, 48)
      position = [0, 0.14, 0]
      rotation = [Math.PI / 2, 0, 0]
      break
    case 'cone':
      geometry = new ConeGeometry(0.5, 1.1, 32, 12)
      position = [0, 0.55, 0]
      break
    case 'pyramid':
      geometry = new ConeGeometry(0.55, 1.1, 4, 12)
      position = [0, 0.55, 0]
      break
    default:
      geometry = new BoxGeometry(1, 1, 1, 8, 12, 8)
  }

  const mesh = new Mesh(geometry, material)
  mesh.position.set(...position)
  mesh.rotation.set(...rotation)
  mesh.name = `geometry-${type}`
  return mesh
}

export function createPartModel(parts: DirectorModelPart[], size?: [number, number, number]) {
  const group = new Group()
  if (size) group.scale.set(...size)
  for (const part of parts) {
    const geometry = createPartGeometry(part)
    const opacity = part.opacity ?? 1
    const mesh = new Mesh(geometry, new MeshStandardMaterial({
      color: part.color,
      roughness: part.roughness ?? 0.72,
      metalness: part.metalness ?? 0.05,
      emissive: part.emissive ?? '#000000',
      emissiveIntensity: part.emissive ? (part.emissiveIntensity ?? 1) : 0,
      transparent: opacity < 1,
      opacity,
    }))
    mesh.name = part.name
    mesh.position.set(...part.position)
    const [x, y, z] = part.rotation
    mesh.rotation.set(x * Math.PI / 180, y * Math.PI / 180, z * Math.PI / 180)
    group.add(mesh)
  }
  return group
}

function createPartGeometry(part: DirectorModelPart): BufferGeometry {
  let geometry: BufferGeometry
  switch (part.shape) {
    case 'sphere': geometry = new SphereGeometry(0.5, 24, 16); break
    case 'cylinder': geometry = new CylinderGeometry(0.5, 0.5, 1, 24, 10); break
    case 'cone': geometry = new ConeGeometry(0.5, 1, 24, 10); break
    case 'torus': geometry = new TorusGeometry(0.35, 0.15, 12, 32); break
    case 'capsule': geometry = new CapsuleGeometry(0.25, 0.5, 8, 20, 8); break
    case 'lathe':
      geometry = new LatheGeometry((part.profile || DEFAULT_LATHE_PROFILE).map(([radius, height]) => new Vector2(radius, height)), 32)
      break
    default: geometry = new BoxGeometry(1, 1, 1, 6, 10, 6)
  }
  geometry.computeBoundingBox()
  const dimensions = geometry.boundingBox!.getSize(new Vector3())
  geometry.center()
  geometry.scale(...part.size.map((size, axis) => size / Math.max(dimensions.getComponent(axis), 0.001)) as [number, number, number])
  return geometry
}

export function getImportedModelNormalization(bounds: Box3, targetMaxSize = IMPORTED_MODEL_TARGET_MAX_SIZE) {
  if (bounds.isEmpty()) {
    return {
      position: [0, 0, 0] as [number, number, number],
      scale: 1,
    }
  }

  const size = new Vector3()
  const center = new Vector3()
  bounds.getSize(size)
  bounds.getCenter(center)
  const maxSize = Math.max(size.x, size.y, size.z)
  const scale = Number.isFinite(maxSize) && maxSize > 0 ? targetMaxSize / maxSize : 1

  return {
    position: [-center.x * scale, -bounds.min.y * scale, -center.z * scale] as [number, number, number],
    scale,
  }
}

async function resolveImportedModelUrl(url: string) {
  if (!url.startsWith('idb://')) return url
  const objectUrl = await getLocalModelObjectUrl(url.slice('idb://'.length))
  if (!objectUrl) {
    throw new Error('本地模型缓存已丢失，请重新导入这个模型')
  }
  return objectUrl
}

export async function loadImportedModel(fileName: string, url: string): Promise<Group | null> {
  const resolvedUrl = await resolveImportedModelUrl(url)
  let object: Object3D | null = null
  if (/\.fbx$/i.test(fileName)) {
    object = await new FBXLoader().loadAsync(resolvedUrl)
  } else if (/\.obj$/i.test(fileName)) {
    object = await new OBJLoader().loadAsync(resolvedUrl)
  } else if (/\.(glb|gltf)$/i.test(fileName)) {
    object = (await new GLTFLoader().loadAsync(resolvedUrl)).scene
  }
  if (!object) return null

  // 带骨骼的 FBX 不能直接 Object3D.clone：蒙皮网格会丢失 skeleton 引用，
  // 渲染成被拉爆的巨大布片。SkeletonUtils.clone 会一起克隆骨骼绑定。
  const cloned = cloneSkeleton(object)
  cloned.updateMatrixWorld(true)
  const normalization = getImportedModelNormalization(new Box3().setFromObject(cloned))
  const wrapper = new Group()
  wrapper.position.set(...normalization.position)
  wrapper.scale.setScalar(normalization.scale)
  wrapper.add(cloned)
  return wrapper
}
