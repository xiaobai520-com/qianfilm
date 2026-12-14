import { Box3, Matrix4, Mesh, SkinnedMesh, Vector3, type BufferGeometry, type Object3D } from 'three'
import { SCULPT_CONTROLS, type DirectorSculpt } from '../schema/modelShape'

interface SculptMesh {
  mesh: Mesh
  original: BufferGeometry
  toModel: Matrix4
  toMesh: Matrix4
  geometry?: BufferGeometry
}

export class ModelSculpt {
  private readonly bounds = new Box3()
  private readonly meshes: SculptMesh[] = []

  constructor(root: Object3D) {
    root.updateWorldMatrix(true, true)
    root.traverse((object) => {
      if (!(object instanceof Mesh) || !object.geometry.getAttribute('position')?.count) return
      const original: BufferGeometry = object.geometry
      original.computeBoundingBox()
      if (!original.boundingBox || original.boundingBox.isEmpty()) return
      const toModel = object.matrix.clone()
      for (let parent = object.parent; parent && parent !== root; parent = parent.parent) {
        toModel.premultiply(parent.matrix)
      }
      if (toModel.determinant() === 0) return
      this.bounds.union(original.boundingBox.clone().applyMatrix4(toModel))
      this.meshes.push({ mesh: object, original, toModel, toMesh: toModel.clone().invert() })
    })
  }

  apply(shape: DirectorSculpt) {
    const [taper, bulge, bend, twist] = SCULPT_CONTROLS.map(({ key, min, max }) => {
      const value = shape[key]
      return Math.min(max, Math.max(min, typeof value === 'number' && Number.isFinite(value) ? value : 0))
    }) as [number, number, number, number]
    if (this.bounds.isEmpty()) return
    const center = this.bounds.getCenter(new Vector3())
    const size = this.bounds.getSize(new Vector3())
    const height = Math.max(size.y, 0.001)
    const curvature = Math.max(size.x, size.z, size.y * 0.3)
    const vertex = new Vector3()
    for (const item of this.meshes) {
      if (!item.geometry) {
        item.geometry = item.original.clone()
        item.mesh.geometry = item.geometry
      }
      const original = item.original.getAttribute('position')
      const positions = item.geometry.getAttribute('position')
      for (let index = 0; index < positions.count; index += 1) {
        vertex.fromBufferAttribute(original, index).applyMatrix4(item.toModel)
        const level = (vertex.y - this.bounds.min.y) / height
        const width = Math.max(0.12, 1 + taper * (2 * level - 1) + bulge * Math.sin(Math.PI * level))
        const angle = (twist * Math.PI / 180) * level
        const x = (vertex.x - center.x) * width
        const z = (vertex.z - center.z) * width
        vertex.x = center.x + x * Math.cos(angle) - z * Math.sin(angle) + bend * curvature * level * level
        vertex.z = center.z + x * Math.sin(angle) + z * Math.cos(angle)
        vertex.applyMatrix4(item.toMesh)
        positions.setXYZ(index, vertex.x, vertex.y, vertex.z)
      }
      positions.needsUpdate = true
      item.geometry.computeVertexNormals()
      item.geometry.computeBoundingBox()
      item.geometry.computeBoundingSphere()
      if (item.mesh instanceof SkinnedMesh) {
        item.mesh.computeBoundingBox()
        item.mesh.computeBoundingSphere()
      }
    }
  }

  restore() {
    for (const item of this.meshes) {
      if (!item.geometry) continue
      item.mesh.geometry = item.original
      item.geometry.dispose()
      item.geometry = undefined
      if (item.mesh instanceof SkinnedMesh) {
        item.mesh.computeBoundingBox()
        item.mesh.computeBoundingSphere()
      }
    }
  }
}
