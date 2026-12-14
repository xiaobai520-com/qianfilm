import { Vector3 } from "three";
import type { DirectorCameraShot } from "./directorProject";

export interface CameraViewSnapshot {
  fov: number;
  position: [number, number, number];
  target: [number, number, number];
}

export const VIEWPORT_CAMERA_ASPECT = 16 / 9;
export const VIEWPORT_CAMERA_VISUAL_SCALE = 0.35;
export const VIEWPORT_CAMERA_FRUSTUM_DEPTH = 5.2 * VIEWPORT_CAMERA_VISUAL_SCALE;
export const VIEWPORT_CAMERA_FRUSTUM_FRAME_WIDTH = 3.2 * VIEWPORT_CAMERA_VISUAL_SCALE;

export const DEFAULT_DIRECTOR_CAMERA_VIEW_SNAPSHOT: CameraViewSnapshot = {
  fov: 50,
  position: [0, 1.55, 5.4],
  target: [0, 1.05, 0],
};

function getForwardDirection(position: [number, number, number], target: [number, number, number]) {
  const direction = new Vector3(...target).sub(new Vector3(...position));
  return direction.lengthSq() === 0 ? new Vector3(0, 0, -1) : direction.normalize();
}

function toTuple(vector: Vector3): [number, number, number] {
  return [vector.x, vector.y, vector.z].map((value) => Number(value.toFixed(6))) as [number, number, number];
}

export function getCameraViewSnapshotFromShot(camera: DirectorCameraShot): CameraViewSnapshot {
  const rigPosition = new Vector3(...camera.transform.position);
  const toTarget = new Vector3(...camera.target).sub(rigPosition);
  const targetDistance = toTarget.length();
  const forward =
    targetDistance > 1e-6
      ? toTarget.divideScalar(targetDistance)
      : new Vector3(0, 0, -1);

  /**
   * 机位取景框在机身前方 VIEWPORT_CAMERA_FRUSTUM_DEPTH 处。
   *
   * 但注视点可能离机身更近（用户把机位贴近目标、或者已经把机位转向别处）。
   * 如果仍固定往前推满 1.82m，视点会越过注视点，镜头就会「回头看」，
   * 表现为：机位明明反了，机位视角里却还能看到身后的角色/物品。
   * 这里把前进距离限制在到注视点距离的一半以内，保证视点永远在注视点前方。
   */
  const viewOffset = Math.min(VIEWPORT_CAMERA_FRUSTUM_DEPTH, targetDistance * 0.45);
  const viewPosition = rigPosition.add(forward.multiplyScalar(viewOffset));

  return {
    fov: camera.fov,
    position: toTuple(viewPosition),
    target: camera.target,
  };
}

export function getCameraRigPositionFromViewSnapshot(snapshot: CameraViewSnapshot): [number, number, number] {
  const viewPosition = new Vector3(...snapshot.position);
  const forward = getForwardDirection(snapshot.position, snapshot.target);
  const rigPosition = viewPosition.sub(forward.multiplyScalar(VIEWPORT_CAMERA_FRUSTUM_DEPTH));

  return toTuple(rigPosition);
}
