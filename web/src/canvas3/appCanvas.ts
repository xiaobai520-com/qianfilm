type CanvasAppWindow = Window & {
  uni?: { webView?: { postMessage: (message: { data: { type: string; saved: boolean } }) => void } }
  __uniapp_x_?: unknown
  __uniapp_x_postMessage?: unknown
  __dcloud_weex_?: unknown
  __dcloud_weex_postMessage?: unknown
  plus?: unknown
}

export const APP_CANVAS_BACK = 'qianfilm-app-canvas-back'

export function isAppCanvas() {
  const host = window as CanvasAppWindow
  // Older native releases open the plain canvas URL. Match the same native
  // bridge objects and user-agent markers used by DCloud's WebView SDK.
  return new URLSearchParams(host.location.search).get('appCanvas') === '1' ||
    Boolean(host.__uniapp_x_ || host.__uniapp_x_postMessage || host.__dcloud_weex_ ||
      host.__dcloud_weex_postMessage || host.plus || /uni-app|Html5Plus/i.test(host.navigator.userAgent))
}

let bridgeLoading: Promise<void> | undefined

export function loadAppCanvasBridge(): Promise<void> {
  if ((window as CanvasAppWindow).uni?.webView) return Promise.resolve()
  bridgeLoading ??= new Promise<void>((resolve, reject) => {
    const script = document.createElement('script')
    // Official DCloud WebView SDK, served alongside the canvas assets.
    script.src = `${import.meta.env.BASE_URL}uni.webview.1.5.5.js`
    script.onload = () => resolve()
    script.onerror = () => { script.remove(); reject(new Error('App bridge unavailable')) }
    document.head.append(script)
  }).catch((error: unknown) => {
    bridgeLoading = undefined
    throw error
  })
  return bridgeLoading
}

export async function reportAppCanvasExit(saved: boolean) {
  await loadAppCanvasBridge()
  ;(window as CanvasAppWindow).uni?.webView?.postMessage({ data: { type: 'qianfilm-canvas-exit', saved } })
}
