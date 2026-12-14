import { useDirectorStore } from "../store/directorStore";

interface HostPanoramaPayload {
  edgeId?: unknown;
  sourceNodeId?: unknown;
  imageUrl?: unknown;
  fileName?: unknown;
  fallbackUrl?: unknown;
}

interface HostSessionPayload {
  instanceId?: unknown;
  theme?: unknown;
}

export interface HostCaptureItemPayload {
  dataUrl?: unknown;
  fileName?: unknown;
}

export interface HostCaptureBatchPayload {
  captures?: HostCaptureItemPayload[];
}

interface HostConnectedPanorama {
  edgeId: string;
  sourceNodeId: string;
}

let initialized = false;
let hostConnectedPanorama: HostConnectedPanorama | null = null;
let removeUnsubscribe: (() => void) | null = null;
let suppressNextPanoramaRemovalNotice = false;

/**
 * Vue 直接挂载模式（不是 iframe）下，由宿主传入回调。
 *
 * 以前导演台只在 iframe 里跑，关闭/截图都必须 postMessage 给父页面。
 * 现在同一个 Vue 页面里直接 createRoot，postMessage 的 event.source 校验
 * 反而会把消息挡掉，所以这里优先走直接回调。
 */
export interface DirectorDeskDirectHost {
  onReady?: () => void;
  onClose?: () => void;
  onCaptures?: (captures: Array<{ dataUrl: string; fileName: string }>) => void;
  /** 导演台导出的参考视频，直接交给宿主上传并铺到画布视频节点。 */
  onVideo?: (video: { file: File; label: string }) => void;
  onPanoramaRemoved?: (payload: { edgeId: string; sourceNodeId: string }) => void;
}

let directHost: DirectorDeskDirectHost | null = null;

export function setDirectorDeskDirectHost(host: DirectorDeskDirectHost | null) {
  directHost = host;
}

export function notifyDirectorDeskReady() {
  if (directHost?.onReady) {
    directHost.onReady();
    return;
  }
  window.parent?.postMessage({ type: "storyai:director-desk-ready" }, getHostOrigin());
}

export function closeDirectorDeskHost() {
  if (directHost?.onClose) {
    directHost.onClose();
    return;
  }
  window.parent?.postMessage({ type: "storyai:director-desk-close" }, getHostOrigin());
}

function normalizeString(value: unknown) {
  return typeof value === "string" ? value.trim() : "";
}

function getHostOrigin() {
  return window.location.origin;
}

function normalizeTheme(value: unknown): "dark" | "light" | null {
  return value === "light" || value === "dark" ? value : null;
}

function applyDirectorDeskTheme(theme: "dark" | "light") {
  document.documentElement.dataset.theme = theme;
  document.documentElement.classList.toggle("dark", theme === "dark");
}

function getInitialHostTheme() {
  try {
    return normalizeTheme(new URLSearchParams(window.location.search).get("theme"));
  } catch {
    return null;
  }
}

function notifyPanoramaRemoved() {
  if (!hostConnectedPanorama) {
    return;
  }

  if (directHost?.onPanoramaRemoved) {
    directHost.onPanoramaRemoved(hostConnectedPanorama);
  } else {
    window.parent?.postMessage(
      {
        type: "storyai:director-desk-panorama-removed",
        payload: hostConnectedPanorama,
      },
      getHostOrigin()
    );
  }
  hostConnectedPanorama = null;
}

function subscribeToPanoramaRemoval() {
  if (removeUnsubscribe) {
    return;
  }

  let previousPanoramaAssetId = useDirectorStore.getState().project.panoramaAssetId;
  removeUnsubscribe = useDirectorStore.subscribe((state) => {
    const nextPanoramaAssetId = state.project.panoramaAssetId;

    if (previousPanoramaAssetId && !nextPanoramaAssetId) {
      if (suppressNextPanoramaRemovalNotice) {
        suppressNextPanoramaRemovalNotice = false;
        hostConnectedPanorama = null;
      } else {
        notifyPanoramaRemoved();
      }
    }

    previousPanoramaAssetId = nextPanoramaAssetId;
  });
}

function importHostPanorama(payload: HostPanoramaPayload) {
  const imageUrl = normalizeString(payload.imageUrl);
  if (!imageUrl) {
    return;
  }

  const fileName = normalizeString(payload.fileName) || "画布全景图.png";
  const edgeId = normalizeString(payload.edgeId);
  const sourceNodeId = normalizeString(payload.sourceNodeId);

  hostConnectedPanorama = edgeId && sourceNodeId ? { edgeId, sourceNodeId } : null;
  useDirectorStore.getState().addImportedAsset({
    kind: "panorama",
    name: fileName,
    fileName,
    url: imageUrl,
    projectionMode: "auto",
    fallbackUrl: normalizeString(payload.fallbackUrl) || undefined,
    sourceNodeId: sourceNodeId || undefined,
  });
}

function openHostSession(payload: HostSessionPayload) {
  const instanceId = normalizeString(payload.instanceId);
  const theme = normalizeTheme(payload.theme);
  // 直接挂载时导演台只是 Vue 页面里的一块，绝不能改整页的 html data-theme。
  if (theme && !directHost) {
    applyDirectorDeskTheme(theme);
  }
  suppressNextPanoramaRemovalNotice = Boolean(useDirectorStore.getState().project.panoramaAssetId);
  useDirectorStore.getState().openScopedScene(instanceId || null);
  suppressNextPanoramaRemovalNotice = false;
  hostConnectedPanorama = null;
}

export function postDirectorDeskCapturesToHost(
  captures: Array<{
    dataUrl: string;
    fileName?: string;
  }>
) {
  const normalizedCaptures = captures
    .map((capture, index) => {
      const dataUrl = normalizeString(capture.dataUrl);
      if (!dataUrl) {
        return null;
      }

      return {
        dataUrl,
        fileName: normalizeString(capture.fileName) || `director-desk-capture-${index + 1}.png`,
      };
    })
    .filter((capture): capture is { dataUrl: string; fileName: string } => Boolean(capture));

  if (normalizedCaptures.length === 0) {
    return;
  }

  if (directHost?.onCaptures) {
    directHost.onCaptures(normalizedCaptures);
    return;
  }

  window.parent?.postMessage(
    {
      type: "storyai:director-desk-captures-sent",
      payload: {
        captures: normalizedCaptures,
      },
    },
    getHostOrigin()
  );
}

/**
 * 把导演台录好的参考视频交给宿主。
 *
 * 直接挂载模式下回调里能拿到真实 File；没有宿主时退化为浏览器下载，
 * 至少不会把用户刚录好的视频丢掉。
 */
export function postDirectorDeskVideoToHost(file: File, label?: string) {
  const normalizedLabel = normalizeString(label) || file.name.replace(/\.[^.]+$/, '') || '导演台参考视频';
  if (directHost?.onVideo) {
    directHost.onVideo({ file, label: normalizedLabel });
    return true;
  }

  const url = URL.createObjectURL(file);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = file.name || `${normalizedLabel}.mp4`;
  anchor.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 4000);
  return false;
}

function handleHostMessage(event: MessageEvent) {
  if (event.origin !== getHostOrigin()) {
    return;
  }

  if (event.data?.type === "storyai:director-desk-session") {
    openHostSession((event.data.payload || {}) as HostSessionPayload);
    return;
  }

  if (event.data?.type === "storyai:director-desk-panorama") {
    importHostPanorama((event.data.payload || {}) as HostPanoramaPayload);
  }
}

/** 直接挂载：由 host.tsx 在 React 渲染前初始化节点实例。 */
export function openDirectorDeskSession(payload: { instanceId?: unknown; theme?: unknown }) {
  openHostSession(payload);
}

/** 直接挂载：导入上游图片作为全景参考。 */
export function openDirectorDeskPanorama(payload: {
  imageUrl?: unknown;
  fileName?: unknown;
  edgeId?: unknown;
  sourceNodeId?: unknown;
  fallbackUrl?: unknown;
}) {
  importHostPanorama(payload);
}

export function initDirectorDeskHostBridge() {
  if (initialized) {
    return;
  }

  initialized = true;
  if (!directHost) {
    applyDirectorDeskTheme(getInitialHostTheme() ?? "dark");
  }
  window.addEventListener("message", handleHostMessage);
  subscribeToPanoramaRemoval();
}

export function clearDirectorDeskHostBridge() {
  if (!initialized) {
    return;
  }

  initialized = false;
  hostConnectedPanorama = null;
  suppressNextPanoramaRemovalNotice = false;
  window.removeEventListener("message", handleHostMessage);
  removeUnsubscribe?.();
  removeUnsubscribe = null;
}
