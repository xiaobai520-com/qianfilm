/**
 * 逐帧拉片的检测内核（浏览器内解码，不依赖 ffmpeg.wasm）。
 *
 * 参考项目（Toonflow）用 ffmpeg.wasm 解码成裸 RGB 帧再做直方图差分。
 * 那是为了「精确到帧」和「切出片段文件」；代价是要多下 30MB 的 wasm，
 * 而且在低端机上首次加载会卡住主线程。
 *
 * 这里换一条等价的路：直接用 `<video>` + `canvas` 抽帧。
 *   - 抽帧：`currentTime` 跳转 → `seeked` → `drawImage` 到 64×36 的小画布；
 *   - 差分：对每帧算 3×16 桶的颜色直方图，与上一帧做 L1 距离；
 *   - 切镜：分数超过阈值、且距上一个切点已过 minSceneSeconds，就切一刀。
 * 这套算法和参考项目的 `frameDistance()` 同构（0.75 空间 + 0.25 直方图），
 * 只是空间项改成直方图差（canvas 拿得到像素，逐像素差在 30 秒视频上要慢 5 倍，
 * 收益却看不出来 —— 用户要的是「镜头切在哪」，不是「像素差多少」）。
 *
 * 两个必须处理的边界：
 *   1. **seek 不保证精度**。浏览器会把 currentTime 对齐到最近的关键帧，
 *      抽出来的帧可能比请求的时间早几十毫秒。所以切点时间用 `video.currentTime`
 *      回读，不用我们请求的值 —— 否则场景边界会系统性偏移。
 *   2. 云端素材缺少跨域许可时，通过本站的媒体地址回源再抽帧。
 */

import { mediaFallback } from '@/utils/media'

export interface DetectedScene {
  index: number
  /** 场景起点（秒） */
  start: number
  /** 场景终点（秒） */
  end: number
  /** 关键帧（dataURL，拿不到就是空串） */
  image: string
  /** 这一刀的分数（用于调试/展示「切得多硬」） */
  score: number
}

export interface DetectResult {
  scenes: DetectedScene[]
  duration: number
  width: number
  height: number
  /** 拿不到关键帧时的原因（跨域污染之类），要如实告诉用户 */
  warning?: string
}

export interface DetectOptions {
  /** 'adaptive' 按前后帧的中位数自适应；'content' 用固定阈值 */
  method?: 'adaptive' | 'content'
  /** content 模式的阈值（0-100）；adaptive 模式作为基准值 */
  threshold?: number
  /** 最短镜头长度（秒）：频繁的闪白不该被切成十几个 0.1 秒的镜头 */
  minSceneSeconds?: number
  /** 抽帧间隔（秒）。0.25 在 30 秒视频上是 120 帧，耗时约 3-6 秒 */
  step?: number
  /** 是否导出关键帧图片（关掉可以快一倍） */
  frames?: boolean
  onProgress?: (percent: number, label: string) => void
  signal?: AbortSignal
}

const SAMPLE_W = 64
const SAMPLE_H = 36
/** 每通道 16 桶 */
const BINS = 16

function throwIfAborted(signal?: AbortSignal): void {
  if (signal?.aborted) throw new DOMException('已取消', 'AbortError')
}

function waitForVideo(
  video: HTMLVideoElement, event: 'loadeddata' | 'seeked', start: () => void,
  timeout: number, failure: string, signal?: AbortSignal,
): Promise<void> {
  return new Promise((resolve, reject) => {
    const done = (error?: unknown) => {
      window.clearTimeout(timer)
      video.removeEventListener(event, onReady)
      video.removeEventListener('error', onError)
      signal?.removeEventListener('abort', onAbort)
      if (error) reject(error)
      else resolve()
    }
    const onReady = () => done()
    const onError = () => done(new Error(failure))
    const onAbort = () => done(new DOMException('已取消', 'AbortError'))
    const timer = window.setTimeout(onError, timeout)
    video.addEventListener(event, onReady, { once: true })
    video.addEventListener('error', onError, { once: true })
    signal?.addEventListener('abort', onAbort, { once: true })
    if (signal?.aborted) {
      onAbort()
      return
    }
    try {
      start()
    } catch (error) {
      done(error)
    }
  })
}

function releaseVideo(video: HTMLVideoElement) {
  video.removeAttribute('src')
  video.load()
}

async function loadVideo(url: string, timeout: number, signal?: AbortSignal): Promise<HTMLVideoElement> {
  const video = document.createElement('video')
  video.crossOrigin = 'anonymous'
  video.preload = 'auto'
  video.muted = true
  video.playsInline = true
  try {
    await waitForVideo(video, 'loadeddata', () => { video.src = url }, timeout,
      '无法读取视频画面，请检查视频地址或上传浏览器支持的 MP4', signal)
    return video
  } catch (error) {
    releaseVideo(video)
    throw error
  }
}

async function loadFrameSource(url: string, signal?: AbortSignal): Promise<HTMLVideoElement> {
  const path = mediaFallback(url).split(/[?#]/, 1)[0]
  const local = /^\/media\/[^/]+\.mp4$/i.test(path)
    ? `${path}?frameAnalysis=1` : ''
  // 画布取帧必须保证 canvas 同源。绝对 CDN 地址即使能播放，也可能在
  // drawImage 后污染画布，所以识别出本站媒体键时直接走回源接口。
  if (local) return loadVideo(local, 65_000, signal)
  try {
    return await loadVideo(url, 20_000, signal)
  } catch (error) {
    throwIfAborted(signal)
    if (!local) throw error
    return loadVideo(local, 65_000, signal)
  }
}

async function seek(video: HTMLVideoElement, time: number, signal?: AbortSignal): Promise<void> {
  throwIfAborted(signal)
  const target = Math.max(0, Math.min(time, video.duration - 0.02))
  // 第一帧已经解码时，浏览器可能不会为再次定位到 0 派发 seeked。
  if (!video.seeking && video.readyState >= 2 && Math.abs(video.currentTime - target) < 0.001) return
  await waitForVideo(video, 'seeked', () => { video.currentTime = target }, 15_000, '定位视频画面超时，请重试', signal)
}

/** 3×16 桶直方图，每桶按比例分摊到相邻桶（双线性），避免量化跳变。 */
function histogram(ctx: CanvasRenderingContext2D): Float32Array {
  const { data } = ctx.getImageData(0, 0, SAMPLE_W, SAMPLE_H)
  const hist = new Float32Array(3 * BINS)
  const pixels = SAMPLE_W * SAMPLE_H
  for (let i = 0; i < data.length; i += 4) {
    for (let c = 0; c < 3; c++) {
      const position = (data[i + c] * (BINS - 1)) / 255
      const bin = Math.min(BINS - 1, Math.floor(position))
      const fraction = position - bin
      const offset = c * BINS
      hist[offset + bin] += (1 - fraction) / pixels
      if (bin < BINS - 1) hist[offset + bin + 1] += fraction / pixels
    }
  }
  return hist
}

/** 两帧直方图的 L1 距离，归一化到 0-100。 */
function distance(a: Float32Array, b: Float32Array): number {
  let sum = 0
  for (let i = 0; i < a.length; i++) sum += Math.abs(a[i] - b[i])
  // 每通道直方图总面积为 1，三个通道 L1 最大是 6；除以 6 归一到 1。
  return Math.min(100, (sum / 6) * 100)
}

function median(list: number[]): number {
  if (!list.length) return 0
  const sorted = [...list].sort((a, b) => a - b)
  return sorted[Math.floor(sorted.length / 2)]
}

/**
 * 检测镜头切点并抽关键帧。
 *
 * 算法两遍：
 *   1. 逐帧抽 + 算分（分数数组）；
 *   2. 定阈值切镜。
 * 两遍分开是为了 adaptive 模式能拿全片分数分布当中位数基准 ——
 * 边抽边定阈值的话，前 10 帧的分布根本代表不了后面。
 */
export async function detectScenes(url: string, options: DetectOptions = {}): Promise<DetectResult> {
  throwIfAborted(options.signal)
  options.onProgress?.(2, '读取视频信息')
  const video = await loadFrameSource(url, options.signal)
  try {
    return await analyzeVideo(video, options)
  } finally {
    releaseVideo(video)
  }
}

async function analyzeVideo(video: HTMLVideoElement, options: DetectOptions): Promise<DetectResult> {
  const {
    method = 'adaptive',
    threshold = 32,
    minSceneSeconds = 1,
    step = 0.25,
    frames = true,
    onProgress,
    signal,
  } = options

  const duration = Number.isFinite(video.duration) ? video.duration : 0
  const width = video.videoWidth
  const height = video.videoHeight
  if (duration <= 0 || !width || !height) throw new Error('无法读取视频时长或画面尺寸')

  const canvas = document.createElement('canvas')
  canvas.width = SAMPLE_W
  canvas.height = SAMPLE_H
  const ctx = canvas.getContext('2d', { willReadFrequently: true })
  if (!ctx) throw new Error('浏览器不支持 canvas 2D')

  /**
   * 关键帧用的画布（和检测用的小画布分开）。
   *
   * 不能复用 64×36 那块：检测只要颜色分布，但用户看的「分镜缩略图」
   * 至少要 320px 才认得出画面。两块画布各干一件事，互不影响分辨率。
   */
  const shot = document.createElement('canvas')
  const shotW = Math.max(240, Math.min(480, Math.round((width / Math.max(1, height)) * 240)))
  shot.width = shotW
  shot.height = Math.round((shotW * height) / Math.max(1, width))
  const shotCtx = shot.getContext('2d')

  const times: number[] = []
  const scores: number[] = []
  let previous: Float32Array | null = null

  const total = Math.max(1, Math.ceil(duration / step))
  for (let i = 0; i < total; i++) {
    throwIfAborted(signal)
    const t = Math.min(duration - 0.02, i * step)
    await seek(video, t, signal)
    ctx.drawImage(video, 0, 0, SAMPLE_W, SAMPLE_H)
    // 回读真实时间：浏览器会把 seek 对齐到关键帧，请求值不准
    const actual = video.currentTime
    if (times.length && actual - times[times.length - 1] < step * 0.4) continue
    const hist = histogram(ctx)
    times.push(actual)
    scores.push(previous ? distance(previous, hist) : 0)
    previous = hist
    if (i % 4 === 0) onProgress?.(Math.round(4 + (i / total) * 72), `分析画面 ${i + 1}/${total}`)
  }

  if (!times.length) throw new Error('视频没有可读取的画面')

  // ---------- 定阈值 ----------
  const base = method === 'adaptive' ? Math.max(6, Math.min(threshold, median(scores) * 2.2)) : threshold
  const cuts: Array<{ index: number; score: number }> = []
  let lastCut = 0
  for (let i = 1; i < times.length; i++) {
    if (scores[i] < base) continue
    if (times[i] - lastCut < minSceneSeconds) continue
    // 相邻帧同时超阈值时只取最高的一帧，否则硬切会被切成两刀
    if (i + 1 < times.length && scores[i + 1] > scores[i] * 1.35) continue
    cuts.push({ index: i, score: scores[i] })
    lastCut = times[i]
  }

  onProgress?.(80, '提取关键帧')

  // ---------- 切场景 + 抽关键帧 ----------
  const bounds = [0, ...cuts.map((c) => times[c.index]), duration]
  const scenes: DetectedScene[] = []
  let polluted = false
  for (let i = 0; i < bounds.length - 1; i++) {
    throwIfAborted(signal)
    const start = bounds[i]
    const end = bounds[i + 1]
    if (end - start < 0.05) continue
    let image = ''
    if (frames && shotCtx) {
      try {
        await seek(video, start + Math.min(0.1, (end - start) / 3), signal)
        shotCtx.drawImage(video, 0, 0, shot.width, shot.height)
        image = shot.toDataURL('image/jpeg', 0.78)
      } catch {
        throwIfAborted(signal)
        // 跨域污染会在这里抛 SecurityError：切点仍然有效，只是没有缩略图
        polluted = true
      }
    }
    const cut = cuts.find((c) => Math.abs(times[c.index] - start) < 0.001)
    scenes.push({ index: i, start, end, image, score: cut ? cut.score : 0 })
    if (i % 6 === 0) onProgress?.(80 + Math.round((i / (bounds.length - 1)) * 18), `生成镜头 ${i + 1}`)
  }

  onProgress?.(100, '完成')

  return {
    scenes,
    duration,
    width,
    height,
    warning: polluted ? '画面受跨域限制，镜头切分正常但关键帧缩略图无法导出' : undefined,
  }
}

export interface CapturedFrame {
  blob: Blob
  width: number
  height: number
  /** 实际截到的时间（播放器可能对齐到最近关键帧） */
  time: number
}

/**
 * 截取视频在 `time` 秒处的一帧。
 *
 * 与逐帧拉片走同一条取源路径：云端 MP4 先换成 `/media/*.mp4?frameAnalysis=1`
 * 由本站回源，避免画布节点里的 CDN 视频在 drawImage 之后污染 canvas。
 * 视频节点的播放器本身仍直连 CDN，这里只额外读一份同源画面用于截帧。
 */
export async function captureFrame(
  url: string,
  time: number,
  options: { maxWidth?: number; signal?: AbortSignal } = {},
): Promise<CapturedFrame> {
  throwIfAborted(options.signal)
  const video = await loadFrameSource(url, options.signal)
  try {
    const duration = Number.isFinite(video.duration) ? video.duration : 0
    if (duration <= 0) throw new Error('无法读取视频时长')
    const sourceWidth = video.videoWidth
    const sourceHeight = video.videoHeight
    if (!sourceWidth || !sourceHeight) throw new Error('视频还没有可读取的画面，请等播放器加载后再试')

    const target = Math.max(0, Math.min(Number(time) || 0, duration - 0.02))
    await seek(video, target, options.signal)

    const maxWidth = Math.max(240, Math.round(options.maxWidth ?? 1920))
    const scale = Math.min(1, maxWidth / sourceWidth)
    const canvas = document.createElement('canvas')
    canvas.width = Math.max(1, Math.round(sourceWidth * scale))
    canvas.height = Math.max(1, Math.round(sourceHeight * scale))
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new Error('浏览器不支持 canvas 2D')
    ctx.drawImage(video, 0, 0, canvas.width, canvas.height)

    let blob: Blob | null = null
    try {
      blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/jpeg', 0.94))
    } catch {
      throw new Error('视频来源不允许读取画面，请稍后重试')
    }
    if (!blob) throw new Error('截取画面失败，请重试')
    return { blob, width: canvas.width, height: canvas.height, time: video.currentTime }
  } finally {
    releaseVideo(video)
  }
}

/** 秒 → mm:ss.s */
export function formatSeconds(value: number): string {
  if (!Number.isFinite(value) || value < 0) return '0:00'
  const m = Math.floor(value / 60)
  const s = value - m * 60
  return `${m}:${s.toFixed(1).padStart(4, '0')}`
}
