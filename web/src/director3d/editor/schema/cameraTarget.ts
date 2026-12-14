import { Box3, Euler, Vector3 } from "three";
import { getGroundedLabelY } from "../runtime/mannequin/bodyTypes";
import { getUE4GroundedLabelY } from "../runtime/ue4Mannequin/ue4MannequinRig";
import type { DirectorObject, GeometryPrimitiveType } from "./directorProject";

const IMPORTED_MODEL_FOCUS_OFFSET_Y = 1;

const GEOMETRY_FOCUS_OFFSET_Y: Record<GeometryPrimitiveType, number> = {
  box: 0.5,
  sphere: 0.55,
  cylinder: 0.6,
  torus: 0.14,
  cone: 0.55,
  pyramid: 0.55,
};

function roundTuple(vector: Vector3): [number, number, number] {
  return [vector.x, vector.y, vector.z].map((value) => Number(value.toFixed(6))) as [number, number, number];
}

export function isCameraFocusableObject(object: DirectorObject) {
  return object.visible && object.kind !== "camera" && object.kind !== "panorama";
}

export function getDirectorObjectFocusOffsetY(object: DirectorObject) {
  if (object.modelParts?.length) {
    return getModelPartsCenter(object).y;
  }
  if (object.characterLook) return 0.86;
  if (object.assetRefId) {
    return IMPORTED_MODEL_FOCUS_OFFSET_Y;
  }

  if (object.kind === "character") {
    const labelY =
      object.characterRig?.rigType === "ue4-mannequin"
        ? getUE4GroundedLabelY(object.bodyType)
        : getGroundedLabelY(object.bodyType);

    return labelY / 2;
  }

  if (object.geometryType) {
    return GEOMETRY_FOCUS_OFFSET_Y[object.geometryType];
  }

  return IMPORTED_MODEL_FOCUS_OFFSET_Y;
}

function getModelPartsCenter(object: DirectorObject) {
  const bounds = new Box3();
  for (const part of object.modelParts ?? []) {
    const half = new Vector3(...part.size).multiplyScalar(0.5);
    const center = new Vector3(...part.position);
    bounds.expandByPoint(center.clone().sub(half));
    bounds.expandByPoint(center.add(half));
  }
  return bounds.getCenter(new Vector3()).multiply(new Vector3(...(object.modelSize ?? [1, 1, 1])));
}

export function getDirectorObjectFocusTarget(object: DirectorObject): [number, number, number] {
  const center = object.modelParts?.length ? getModelPartsCenter(object) : new Vector3(0, getDirectorObjectFocusOffsetY(object), 0);
  const offset = center.multiply(new Vector3(...object.transform.scale))
    .applyEuler(new Euler(...object.transform.rotation));
  const target = new Vector3(...object.transform.position).add(offset);

  return roundTuple(target);
}
