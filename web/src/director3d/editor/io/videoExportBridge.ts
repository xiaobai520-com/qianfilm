/**
 * 导演台参考视频导出桥。
 *
 * 录制本身由 `DirectorStage` 完成：逐帧离线渲染当前机位，再用 WebCodecs
 * 编码成 MP4。工具栏只负责发起请求、显示进度，并把生成的文件交给宿主
 * 铺到画布上的视频节点。
 */
export interface ViewportVideoProgress {
  phase: "preparing" | "recording" | "finishing";
  /** 已渲染到的秒数。 */
  time: number;
  /** 总时长（秒）。 */
  duration: number;
  /** 已渲染帧数。 */
  frame: number;
  /** 总帧数。 */
  frameCount: number;
  width: number;
  height: number;
}

export interface ViewportVideoRecordRequest {
  fps?: number;
  signal?: AbortSignal;
  onProgress?: (progress: ViewportVideoProgress) => void;
}

export interface ViewportVideoRecordResult {
  file: File;
  mimeType: string;
  extension: "mp4" | "webm";
  duration: number;
  width: number;
  height: number;
}

export type ViewportVideoRecordHandler = (
  request: ViewportVideoRecordRequest,
) => Promise<ViewportVideoRecordResult>;

let viewportVideoRecordHandler: ViewportVideoRecordHandler | null = null;

export function setViewportVideoRecordHandler(handler: ViewportVideoRecordHandler) {
  viewportVideoRecordHandler = handler;
}

export function clearViewportVideoRecordHandler() {
  viewportVideoRecordHandler = null;
}

export async function requestViewportVideoRecord(request: ViewportVideoRecordRequest = {}) {
  if (!viewportVideoRecordHandler) {
    throw new Error("视频导出功能还没有准备好");
  }
  return viewportVideoRecordHandler(request);
}