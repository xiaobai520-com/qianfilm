/**
 * 导演台的「库」入口：Vue 的 3D 节点直接 createRoot 这个导出。
 *
 * 不再使用 iframe。React 组件树和 Vue 页面在同一个 window / 同一条事件循环里，
 * 关闭、截图、全景导入全部走直接回调；样式通过 ShadowRoot 隔离。
 */
import { createRoot, type Root } from "react-dom/client";
import App from "./App";
import {
  openDirectorDeskPanorama,
  openDirectorDeskSession,
  setDirectorDeskDirectHost,
} from "./editor/io/hostBridge";
import "./styles/host.css";

export interface DirectorDeskPanoramaInput {
  imageUrl: string;
  fileName?: string;
  sourceNodeId?: string;
}

export interface DirectorDeskHostOptions {
  instanceId: string;
  theme?: "dark" | "light";
  panorama?: DirectorDeskPanoramaInput;
  onReady?: () => void;
  onClose?: () => void;
  onCaptures?: (captures: Array<{ dataUrl: string; fileName: string }>) => void;
  onPanoramaRemoved?: (payload: { edgeId: string; sourceNodeId: string }) => void;
}

export interface DirectorDeskMountResult {
  unmount: () => void;
}

/**
 * 把导演台挂到 Vue 提供的宿主元素里。
 *
 * container 推荐直接传 `host.attachShadow({mode:"open"})`：样式与页面彻底隔离，
 * 但 DOM / 事件 / canvas 仍然是同一个文档，不需要 postMessage。
 */
export function mountDirectorDesk(
  container: ShadowRoot | HTMLElement,
  options: DirectorDeskHostOptions,
): DirectorDeskMountResult {
  setDirectorDeskDirectHost({
    onReady: options.onReady,
    onClose: options.onClose,
    onCaptures: options.onCaptures,
    onPanoramaRemoved: options.onPanoramaRemoved,
  });

  openDirectorDeskSession({
    instanceId: options.instanceId,
    theme: options.theme ?? "dark",
  });
  if (options.panorama?.imageUrl) {
    openDirectorDeskPanorama(options.panorama);
  }

  const root: Root = createRoot(container);
  root.render(<App />);

  return {
    unmount: () => {
      root.unmount();
      setDirectorDeskDirectHost(null);
    },
  };
}