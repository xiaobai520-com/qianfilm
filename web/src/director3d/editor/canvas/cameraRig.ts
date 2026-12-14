import {
  Matrix4,
  Quaternion,
  Vector3,
  type Camera,
  type Group,
  type Object3D,
} from 'three'
import type { DirectorCameraShot } from '../schema/directorProject'
import {
  VIEWPORT_CAMERA_ASPECT,
  VIEWPORT_CAMERA_FRUSTUM_DEPTH,
  VIEWPORT_CAMERA_FRUSTUM_FRAME_WIDTH,
  VIEWPORT_CAMERA_VISUAL_SCALE,
} from '../schema/cameraGeometry'
import { VIEWPORT_OBJECT_LABEL_VERTICAL_GAP } from '../schema/viewportLabels'

export const VIEWPORT_CAMERA_LINE = '#A9D8FF'
export const VIEWPORT_CAMERA_LINE_OPACITY = 0.92
const VIEWPORT_CAMERA_HIT_PADDING = 0.06
const VIEWPORT_CAMERA_WORLD_UP = new Vector3(0, 1, 0)

export type CameraWirePoint = [number, number, number]
export type CameraWirePointLine = CameraWirePoint[]
export type CameraWirePart = 'body' | 'lens' | 'reel'
export type CameraWireLine = { part: CameraWirePart; points: CameraWirePointLine }

const VIEWPORT_CAMERA_BODY_CENTER: CameraWirePoint = [0, 0, -0.52 * VIEWPORT_CAMERA_VISUAL_SCALE]
const VIEWPORT_CAMERA_BODY_SIZE: CameraWirePoint = [
  0.4 * VIEWPORT_CAMERA_VISUAL_SCALE,
  0.4 * VIEWPORT_CAMERA_VISUAL_SCALE,
  1 * VIEWPORT_CAMERA_VISUAL_SCALE,
]
const VIEWPORT_CAMERA_BODY_FRONT_Z =
  VIEWPORT_CAMERA_BODY_CENTER[2] + VIEWPORT_CAMERA_BODY_SIZE[2] / 2
export const VIEWPORT_CAMERA_LENS_TIP: CameraWirePoint = [0, 0, 0.2 * VIEWPORT_CAMERA_VISUAL_SCALE]

function createBoxWireframeLines({
  center,
  size,
}: {
  center: CameraWirePoint
  size: CameraWirePoint
}): CameraWirePointLine[] {
  const [cx, cy, cz] = center
  const [width, height, depth] = size
  const x0 = cx - width / 2
  const x1 = cx + width / 2
  const y0 = cy - height / 2
  const y1 = cy + height / 2
  const z0 = cz - depth / 2
  const z1 = cz + depth / 2
  const corners: Record<string, CameraWirePoint> = {
    bbl: [x0, y0, z0],
    bbr: [x1, y0, z0],
    btl: [x0, y1, z0],
    btr: [x1, y1, z0],
    fbl: [x0, y0, z1],
    fbr: [x1, y0, z1],
    ftl: [x0, y1, z1],
    ftr: [x1, y1, z1],
  }

  return [
    [corners.bbl!, corners.bbr!],
    [corners.bbr!, corners.btr!],
    [corners.btr!, corners.btl!],
    [corners.btl!, corners.bbl!],
    [corners.fbl!, corners.fbr!],
    [corners.fbr!, corners.ftr!],
    [corners.ftr!, corners.ftl!],
    [corners.ftl!, corners.fbl!],
    [corners.bbl!, corners.fbl!],
    [corners.bbr!, corners.fbr!],
    [corners.btr!, corners.ftr!],
    [corners.btl!, corners.ftl!],
  ]
}

function createCircleWireframeLine({
  center,
  radius,
  segments = 32,
  plane = 'xy',
}: {
  center: CameraWirePoint
  radius: number
  segments?: number
  plane?: 'xy' | 'xz' | 'yz'
}): CameraWirePointLine {
  const [cx, cy, cz] = center
  const points: CameraWirePointLine = []
  for (let index = 0; index <= segments; index += 1) {
    const angle = (Math.PI * 2 * index) / segments
    const a = Math.cos(angle) * radius
    const b = Math.sin(angle) * radius
    if (plane === 'xz') points.push([cx + a, cy, cz + b])
    else if (plane === 'yz') points.push([cx, cy + a, cz + b])
    else points.push([cx + a, cy + b, cz])
  }
  return points
}

function createInvertedTetrahedronLensWireframeLines(): CameraWirePointLine[] {
  const backTopLeft: CameraWirePoint = [
    -0.1 * VIEWPORT_CAMERA_VISUAL_SCALE,
    0.1 * VIEWPORT_CAMERA_VISUAL_SCALE,
    VIEWPORT_CAMERA_BODY_FRONT_Z,
  ]
  const backTopRight: CameraWirePoint = [
    0.1 * VIEWPORT_CAMERA_VISUAL_SCALE,
    0.1 * VIEWPORT_CAMERA_VISUAL_SCALE,
    VIEWPORT_CAMERA_BODY_FRONT_Z,
  ]
  const backBottomRight: CameraWirePoint = [
    0.1 * VIEWPORT_CAMERA_VISUAL_SCALE,
    -0.1 * VIEWPORT_CAMERA_VISUAL_SCALE,
    VIEWPORT_CAMERA_BODY_FRONT_Z,
  ]
  const backBottomLeft: CameraWirePoint = [
    -0.1 * VIEWPORT_CAMERA_VISUAL_SCALE,
    -0.1 * VIEWPORT_CAMERA_VISUAL_SCALE,
    VIEWPORT_CAMERA_BODY_FRONT_Z,
  ]
  const frontTopLeft: CameraWirePoint = [
    -0.25 * VIEWPORT_CAMERA_VISUAL_SCALE,
    0.2 * VIEWPORT_CAMERA_VISUAL_SCALE,
    VIEWPORT_CAMERA_LENS_TIP[2],
  ]
  const frontTopRight: CameraWirePoint = [
    0.25 * VIEWPORT_CAMERA_VISUAL_SCALE,
    0.2 * VIEWPORT_CAMERA_VISUAL_SCALE,
    VIEWPORT_CAMERA_LENS_TIP[2],
  ]
  const frontBottomRight: CameraWirePoint = [
    0.25 * VIEWPORT_CAMERA_VISUAL_SCALE,
    -0.2 * VIEWPORT_CAMERA_VISUAL_SCALE,
    VIEWPORT_CAMERA_LENS_TIP[2],
  ]
  const frontBottomLeft: CameraWirePoint = [
    -0.25 * VIEWPORT_CAMERA_VISUAL_SCALE,
    -0.2 * VIEWPORT_CAMERA_VISUAL_SCALE,
    VIEWPORT_CAMERA_LENS_TIP[2],
  ]

  return [
    [backTopLeft, backTopRight, backBottomRight, backBottomLeft, backTopLeft],
    [frontTopLeft, frontTopRight, frontBottomRight, frontBottomLeft, frontTopLeft],
    [backTopLeft, frontTopLeft],
    [backTopRight, frontTopRight],
    [backBottomRight, frontBottomRight],
    [backBottomLeft, frontBottomLeft],
  ]
}

function withCameraPart(part: CameraWirePart, lines: CameraWirePointLine[]): CameraWireLine[] {
  return lines.map((points) => ({ part, points }))
}

export function getViewportCameraBodyWireframeLines(): CameraWireLine[] {
  return [
    ...withCameraPart('body', [
      ...createBoxWireframeLines({ center: VIEWPORT_CAMERA_BODY_CENTER, size: VIEWPORT_CAMERA_BODY_SIZE }),
    ]),
    ...withCameraPart('lens', createInvertedTetrahedronLensWireframeLines()),
    ...withCameraPart('reel', [
      createCircleWireframeLine({
        center: [0, 0.44 * VIEWPORT_CAMERA_VISUAL_SCALE, -0.78 * VIEWPORT_CAMERA_VISUAL_SCALE],
        radius: 0.21 * VIEWPORT_CAMERA_VISUAL_SCALE,
        plane: 'yz',
      }),
      createCircleWireframeLine({
        center: [0, 0.44 * VIEWPORT_CAMERA_VISUAL_SCALE, -0.34 * VIEWPORT_CAMERA_VISUAL_SCALE],
        radius: 0.21 * VIEWPORT_CAMERA_VISUAL_SCALE,
        plane: 'yz',
      }),
    ]),
  ]
}

export function getViewportCameraHitArea() {
  const points = getViewportCameraBodyWireframeLines().flatMap((line) => line.points)
  const xs = points.map((point) => point[0])
  const ys = points.map((point) => point[1])
  const zs = points.map((point) => point[2])
  const minX = Math.min(...xs)
  const maxX = Math.max(...xs)
  const minY = Math.min(...ys)
  const maxY = Math.max(...ys)
  const minZ = Math.min(...zs)
  const maxZ = Math.max(...zs)

  return {
    args: [
      maxX - minX + VIEWPORT_CAMERA_HIT_PADDING * 2,
      maxY - minY + VIEWPORT_CAMERA_HIT_PADDING * 2,
      maxZ - minZ + VIEWPORT_CAMERA_HIT_PADDING * 2,
    ] as [number, number, number],
    position: [(minX + maxX) / 2, (minY + maxY) / 2, (minZ + maxZ) / 2] as [number, number, number],
  }
}

export function getViewportCameraLabelY(): number {
  const points = getViewportCameraBodyWireframeLines().flatMap((line) => line.points)
  return Math.max(...points.map((point) => point[1])) + VIEWPORT_OBJECT_LABEL_VERTICAL_GAP
}

export function getViewportCameraQuaternion(
  position: [number, number, number],
  target: [number, number, number],
) {
  const origin = new Vector3(...position)
  const direction = new Vector3(...target).sub(origin)
  if (direction.lengthSq() === 0) return new Quaternion()

  const forward = direction.normalize()
  const up =
    Math.abs(forward.dot(VIEWPORT_CAMERA_WORLD_UP)) > 0.999
      ? new Vector3(0, 0, 1)
      : VIEWPORT_CAMERA_WORLD_UP
  const matrix = new Matrix4().lookAt(origin, origin.clone().sub(forward), up)
  return new Quaternion().setFromRotationMatrix(matrix)
}

export function getViewportCameraFrustumLines(
  _camera: DirectorCameraShot,
): Array<[CameraWirePoint, CameraWirePoint]> {
  const frameDepth = VIEWPORT_CAMERA_FRUSTUM_DEPTH
  const halfWidth = VIEWPORT_CAMERA_FRUSTUM_FRAME_WIDTH / 2
  const halfHeight = VIEWPORT_CAMERA_FRUSTUM_FRAME_WIDTH / VIEWPORT_CAMERA_ASPECT / 2
  const topLeft: CameraWirePoint = [-halfWidth, halfHeight, frameDepth]
  const topRight: CameraWirePoint = [halfWidth, halfHeight, frameDepth]
  const bottomRight: CameraWirePoint = [halfWidth, -halfHeight, frameDepth]
  const bottomLeft: CameraWirePoint = [-halfWidth, -halfHeight, frameDepth]

  return [
    [VIEWPORT_CAMERA_LENS_TIP, topLeft],
    [VIEWPORT_CAMERA_LENS_TIP, topRight],
    [VIEWPORT_CAMERA_LENS_TIP, bottomRight],
    [VIEWPORT_CAMERA_LENS_TIP, bottomLeft],
    [topLeft, topRight],
    [topRight, bottomRight],
    [bottomRight, bottomLeft],
    [bottomLeft, topLeft],
  ]
}

/** 把连续折线展开成 LineSegments 需要的顶点对。 */
export function polylinesToSegments(lines: CameraWirePointLine[]): number[] {
  const positions: number[] = []
  lines.forEach((points) => {
    for (let index = 0; index < points.length - 1; index += 1) {
      const a = points[index]!
      const b = points[index + 1]!
      positions.push(a[0], a[1], a[2], b[0], b[1], b[2])
    }
  })
  return positions
}

/** 兼容旧调用：给相机机位组挂到任意父节点。 */
export function applyCameraRigOrientation(group: Group, camera: DirectorCameraShot) {
  group.quaternion.copy(getViewportCameraQuaternion(camera.transform.position, camera.target))
}

export function isObjectVisibleInCamera(object: Object3D, camera: Camera) {
  return object.visible && !camera.userData?.skip
}