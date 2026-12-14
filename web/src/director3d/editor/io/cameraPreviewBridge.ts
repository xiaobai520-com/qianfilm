/**
 * 播放模式「镜头」缩略图桥。
 *
 * 时间轴每个机位一张小预览图；DirectorStage 用该机位在当前秒的画面渲染，
 * 然后立刻恢复主视口，避免缩略图刷新时主画面闪到别的机位。
 */
export type CameraPreviewHandler = (
  cameraId: string,
  width?: number,
  height?: number,
) => string;

let cameraPreviewHandler: CameraPreviewHandler | null = null;

export function setCameraPreviewHandler(handler: CameraPreviewHandler) {
  cameraPreviewHandler = handler;
}

export function clearCameraPreviewHandler() {
  cameraPreviewHandler = null;
}

export function requestCameraPreview(cameraId: string, width?: number, height?: number) {
  return cameraPreviewHandler?.(cameraId, width, height) ?? "";
}