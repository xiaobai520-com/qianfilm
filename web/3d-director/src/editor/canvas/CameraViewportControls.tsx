import { useThree } from "@react-three/fiber";
import { useEffect, useRef } from "react";
import { Vector3 } from "three";
import { useDirectorStore } from "../store/directorStore";

/**
 * 机位视角下的拖拽操作（用户 2026-11-26 要求）：
 *
 *   工具栏选「移动」→ 左键拖拽平移机位（位置和注视点一起走）
 *   工具栏选「旋转」→ 左键拖拽环视（绕注视点转）
 *   工具栏选「缩放」→ 左键上下拖拽改 FOV
 *
 * 导演视角仍由 OrbitControls 负责；这套只在 viewMode === "camera" 时挂上，
 * 否则会和 OrbitControls 抢鼠标。
 */
export function CameraViewportControls() {
  const { gl, size } = useThree();
  const viewMode = useDirectorStore((state) => state.viewMode);
  const transformMode = useDirectorStore((state) => state.transformMode);
  const dragRef = useRef<{
    pointerId: number;
    startX: number;
    startY: number;
    cameraId: string;
    position: [number, number, number];
    target: [number, number, number];
    fov: number;
  } | null>(null);

  useEffect(() => {
    if (viewMode !== "camera") return;
    const element = gl.domElement;

    function activeCamera() {
      const state = useDirectorStore.getState();
      return state.project.cameras.find((camera) => camera.id === state.project.activeCameraId);
    }

    function handlePointerDown(event: PointerEvent) {
      if (event.button !== 0) return;
      const camera = activeCamera();
      if (!camera) return;
      dragRef.current = {
        pointerId: event.pointerId,
        startX: event.clientX,
        startY: event.clientY,
        cameraId: camera.id,
        position: [...camera.transform.position],
        target: [...camera.target],
        fov: camera.fov,
      };
      try {
        element.setPointerCapture?.(event.pointerId);
      } catch {
        /* 合成事件/部分浏览器没有活动指针，捕获失败不影响拖拽 */
      }
    }

    function handlePointerMove(event: PointerEvent) {
      const drag = dragRef.current;
      if (!drag || event.pointerId !== drag.pointerId) return;
      const camera = activeCamera();
      if (!camera || camera.id !== drag.cameraId) return;
      const dx = event.clientX - drag.startX;
      const dy = event.clientY - drag.startY;
      if (!dx && !dy) return;
      event.preventDefault();

      if (transformMode === "translate") {
        const position = new Vector3(...drag.position);
        const target = new Vector3(...drag.target);
        const forward = target.clone().sub(position);
        const distance = Math.max(0.1, forward.length());
        if (forward.lengthSq() === 0) forward.set(0, 0, -1);
        forward.normalize();
        const right = forward.clone().cross(new Vector3(0, 1, 0));
        if (right.lengthSq() < 1e-6) right.set(1, 0, 0);
        right.normalize();
        const up = right.clone().cross(forward).normalize();
        const worldHeight = 2 * Math.tan((drag.fov * Math.PI) / 360) * distance;
        const perPixel = worldHeight / Math.max(1, size.height);
        // 抓场景的手感：鼠标往右拖，镜头往左移，画面内容跟着手指走。
        const delta = right.multiplyScalar(-dx * perPixel).add(up.multiplyScalar(dy * perPixel));
        const nextPosition = position.clone().add(delta);
        const nextTarget = target.clone().add(delta);
        useDirectorStore.getState().updateCamera(drag.cameraId, {
          transform: {
            ...camera.transform,
            position: [nextPosition.x, nextPosition.y, nextPosition.z],
          },
          target: [nextTarget.x, nextTarget.y, nextTarget.z],
        });
        return;
      }

      if (transformMode === "rotate") {
        const target = new Vector3(...drag.target);
        const offset = new Vector3(...drag.position).sub(target);
        const length = Math.max(0.1, offset.length());
        const yaw = -dx * 0.005;
        const pitch = -dy * 0.005;
        offset.applyAxisAngle(new Vector3(0, 1, 0), yaw);
        const forward = target.clone().sub(target.clone().add(offset)).normalize();
        const right = forward.clone().cross(new Vector3(0, 1, 0));
        if (right.lengthSq() < 1e-6) right.set(1, 0, 0);
        right.normalize();
        offset.applyAxisAngle(right, pitch);
        if (Math.abs(offset.y) > length * 0.98) {
          offset.y = Math.sign(offset.y) * length * 0.98;
          const horizontal = Math.sqrt(Math.max(0, length * length - offset.y * offset.y));
          const flat = new Vector3(offset.x, 0, offset.z);
          if (flat.lengthSq() < 1e-6) flat.set(0, 0, horizontal);
          flat.setLength(horizontal);
          offset.x = flat.x;
          offset.z = flat.z;
        }
        const nextPosition = target.clone().add(offset);
        useDirectorStore.getState().updateCamera(drag.cameraId, {
          transform: {
            ...camera.transform,
            position: [nextPosition.x, nextPosition.y, nextPosition.z],
          },
        });
        return;
      }

      // 缩放模式：上下拖拽改 FOV（等价于变焦），不移动机位。
      const nextFov = Math.min(120, Math.max(10, drag.fov + dy * 0.12));
      useDirectorStore.getState().updateCamera(drag.cameraId, { fov: nextFov });
    }

    function handlePointerUp(event: PointerEvent) {
      const drag = dragRef.current;
      if (!drag || event.pointerId !== drag.pointerId) return;
      try {
        if (element.hasPointerCapture?.(event.pointerId)) {
          element.releasePointerCapture(event.pointerId);
        }
      } catch {
        /* 忽略捕获释放失败 */
      }
      dragRef.current = null;
    }

    element.addEventListener("pointerdown", handlePointerDown);
    window.addEventListener("pointermove", handlePointerMove);
    window.addEventListener("pointerup", handlePointerUp);
    window.addEventListener("pointercancel", handlePointerUp);
    return () => {
      element.removeEventListener("pointerdown", handlePointerDown);
      window.removeEventListener("pointermove", handlePointerMove);
      window.removeEventListener("pointerup", handlePointerUp);
      window.removeEventListener("pointercancel", handlePointerUp);
      dragRef.current = null;
    };
  }, [gl, size.height, transformMode, viewMode]);

  return null;
}