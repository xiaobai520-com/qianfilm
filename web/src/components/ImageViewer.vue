<script setup lang="ts">
/**
 * 全屏图片查看器，逐行移植原项目 public/image-viewer.js。
 *
 * 结构（与原版一字不差）：
 *   dialog.image-lightbox
 *     > header
 *         > strong                      标题
 *         > div
 *             > span.image-original-size  "1600 × 900"
 *             > [data-viewer=out]  −
 *             > output             当前缩放百分比
 *             > [data-viewer=in]   ＋
 *             > [data-viewer=reset]      适应窗口
 *             > [data-viewer=native]     1:1 原图
 *             > a[download]              下载图片
 *             > [data-viewer=close] ×
 *     > div.image-viewer-stage
 *         > img
 *         > p（加载失败提示）
 *
 * 样式全部来自 styles/original/style.css 的 `.image-lightbox` / `.image-viewer-stage`
 * （已随设计稿一并引入），本组件只做行为，不写视觉规则。
 *
 * 交互清单（原版有的一个不少）：
 *   - 滚轮缩放（以指针位置为锚点）
 *   - 拖拽平移（只有放大到超出容器时才有可移动余量）
 *   - 双指缩放 + 双指拖动（触摸屏）
 *   - 双击：>1 倍时复位，否则放到 2 倍
 *   - 键盘 + / = / - / 0
 *   - 点背景空白处关闭（且必须「没拖动过」，否则拖拽结束会被误判成点击）
 *   - 关闭后把焦点还给触发它的元素
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { closePreview, previewState, bindPreviewDelegate } from '@/composables/imagePreview'
import { t } from '@/i18n'

const dialogEl = ref<HTMLDialogElement | null>(null)
const stageEl = ref<HTMLDivElement | null>(null)
const imgEl = ref<HTMLImageElement | null>(null)
const zoomText = ref('—')
const naturalSize = ref('')
const failed = ref(false)

/* ---------------------------------------------------------------- 视图状态 */

let zoom = 1
let x = 0
let y = 0
let gesture: { distance?: number; zoom: number; x: number; y: number; px?: number; py?: number; cx?: number; cy?: number } | null = null
let moved = false
let backgroundPress = false
const points = new Map<number, { x: number; y: number }>()

/** 原版 dimensions()：容器可用尺寸 + 「完整放进容器」的基准缩放比 */
function dimensions() {
  const stage = stageEl.value
  const img = imgEl.value
  if (!stage || !img) return { width: 1, height: 1, fit: 1 }
  const css = getComputedStyle(stage)
  const width = Math.max(1, stage.clientWidth - parseFloat(css.paddingLeft) - parseFloat(css.paddingRight))
  const height = Math.max(1, stage.clientHeight - parseFloat(css.paddingTop) - parseFloat(css.paddingBottom))
  const fit = img.naturalWidth ? Math.min(width / img.naturalWidth, height / img.naturalHeight, 1) : 1
  return { width, height, fit }
}

/** 原版 paint()：按 fit 定基准尺寸，再叠加 zoom/translate，并把位移夹在可移动余量内 */
function paint() {
  const img = imgEl.value
  const stage = stageEl.value
  if (!img || !stage) return
  const { width, height, fit } = dimensions()

  img.style.width = img.naturalWidth * fit + 'px'
  img.style.height = img.naturalHeight * fit + 'px'

  const limitX = Math.max(0, ((img.naturalWidth || 0) * fit * zoom - width) / 2)
  const limitY = Math.max(0, ((img.naturalHeight || 0) * fit * zoom - height) / 2)
  x = Math.max(-limitX, Math.min(limitX, x))
  y = Math.max(-limitY, Math.min(limitY, y))

  img.style.transform = `translate(${x}px, ${y}px) scale(${zoom})`
  zoomText.value = img.naturalWidth ? Math.round(fit * zoom * 100) + '%' : '—'
  naturalSize.value = img.naturalWidth ? `${img.naturalWidth} × ${img.naturalHeight}` : ''
}

/**
 * 原版 setZoom()：围绕锚点缩放，保持锚点下的像素不动。
 * 上界 Math.max(5, 2/fit) —— 保证小图也能放到至少 2 倍真实像素。
 */
function setZoom(value: number, anchor = { x: 0, y: 0 }) {
  const { fit } = dimensions()
  const next = Math.max(1, Math.min(Math.max(5, 2 / fit), value))
  const factor = next / zoom
  x = anchor.x - (anchor.x - x) * factor
  y = anchor.y - (anchor.y - y) * factor
  zoom = next
  paint()
}

function reset() {
  zoom = 1
  x = 0
  y = 0
  paint()
}

/* ------------------------------------------------------------------ 打开 */

const title = computed(() => previewState.title || t('图片预览'))
const downloadHref = computed(() => previewState.url)

watch(
  () => previewState.open,
  async (open) => {
    await nextTick()
    const d = dialogEl.value
    if (!d) return
    if (open) {
      const img = imgEl.value
      if (img) {
        img.src = previewState.url
        img.alt = title.value
      }
      failed.value = false
      points.clear()
      gesture = null
      reset()
      if (!d.open) d.showModal()
      paint()
    } else if (d.open) {
      d.close()
    }
  },
)

/** dialog 的 close 事件：ESC、点背景、按钮三路都会走到这里，统一收尾 */
function onClose() {
  points.clear()
  gesture = null
  const img = imgEl.value
  if (img) img.removeAttribute('src')
  // 原版：关闭后把焦点还给打开它的元素，键盘用户才不会掉回文档顶部
  previewState.opener?.focus?.({ preventScroll: true })
  previewState.opener = null
  // 兜底：确保 reactive 状态与 DOM 同步（ESC 关闭时用户没走 closePreview）
  if (previewState.open) closePreview()
}

function onImgLoad() {
  reset()
}

function onImgError() {
  failed.value = true
}

/* ---------------------------------------------------------------- 交互事件 */

function onDialogClick(event: MouseEvent) {
  const action = (event.target as HTMLElement)?.closest?.('[data-viewer]') as HTMLElement | null
  const name = action?.dataset.viewer
  if (name === 'close') closePreview()
  else if (name === 'in') setZoom(zoom * 1.25)
  else if (name === 'out') setZoom(zoom / 1.25)
  else if (name === 'reset') reset()
  else if (name === 'native') setZoom(1 / dimensions().fit)
  // 点背景关闭：只在「按下时就在背景上」且「没拖动过」时成立，
  // 否则拖拽到一半松手在背景上会误关闭
  else if (event.target === stageEl.value && backgroundPress && !moved) closePreview()
}

function onWheel(event: WheelEvent) {
  event.preventDefault()
  const stage = stageEl.value
  if (!stage) return
  const r = stage.getBoundingClientRect()
  setZoom(zoom * (event.deltaY < 0 ? 1.15 : 1 / 1.15), {
    x: event.clientX - r.left - r.width / 2,
    y: event.clientY - r.top - r.height / 2,
  })
}

function onDblClick() {
  if (zoom > 1) reset()
  else setZoom(2)
}

/** 原版 begin()：根据当前按下的手指数决定手势类型 */
function beginGesture() {
  const values = [...points.values()]
  if (values.length === 2) {
    const [a, b] = values
    gesture = {
      distance: Math.hypot(a.x - b.x, a.y - b.y),
      zoom,
      x,
      y,
      cx: (a.x + b.x) / 2,
      cy: (a.y + b.y) / 2,
    }
  } else if (values.length === 1) {
    gesture = { zoom, x, y, px: values[0].x, py: values[0].y }
  } else {
    gesture = null
  }
}

function onPointerDown(event: PointerEvent) {
  if (event.button && event.pointerType === 'mouse') return
  const stage = stageEl.value
  if (!stage) return
  backgroundPress = event.target === stage
  stage.setPointerCapture(event.pointerId)
  points.set(event.pointerId, { x: event.clientX, y: event.clientY })
  moved = false
  beginGesture()
}

function onPointerMove(event: PointerEvent) {
  if (!points.has(event.pointerId) || !gesture) return
  points.set(event.pointerId, { x: event.clientX, y: event.clientY })
  const values = [...points.values()]
  const stage = stageEl.value
  if (!stage) return
  const g = gesture

  if (values.length === 2 && g.distance) {
    const [a, b] = values
    const cx = (a.x + b.x) / 2
    const cy = (a.y + b.y) / 2
    const r = stage.getBoundingClientRect()
    zoom = g.zoom
    x = g.x
    y = g.y
    setZoom((g.zoom * Math.hypot(a.x - b.x, a.y - b.y)) / g.distance, {
      x: (g.cx ?? 0) - r.left - r.width / 2,
      y: (g.cy ?? 0) - r.top - r.height / 2,
    })
    x += cx - (g.cx ?? 0)
    y += cy - (g.cy ?? 0)
    paint()
    moved = true
    return
  }

  if (values.length === 1 && g.px !== undefined) {
    x = g.x + event.clientX - g.px
    y = g.y + event.clientY - g.py!
    moved = Math.abs(event.clientX - g.px) + Math.abs(event.clientY - g.py!) > 4
    paint()
  }
}

function onPointerUp(event: PointerEvent) {
  points.delete(event.pointerId)
  beginGesture()
}

function onKeydown(event: KeyboardEvent) {
  if (!['+', '=', '-', '0'].includes(event.key)) return
  event.preventDefault()
  if (event.key === '0') reset()
  else setZoom(zoom * (event.key === '-' ? 1 / 1.25 : 1.25))
}

function onResize() {
  if (dialogEl.value?.open) paint()
}

/* ------------------------------------------------------------- 生命周期 */

let unbind: (() => void) | null = null

onMounted(() => {
  unbind = bindPreviewDelegate()
  window.addEventListener('resize', onResize)
})

onBeforeUnmount(() => {
  unbind?.()
  window.removeEventListener('resize', onResize)
})
</script>

<template>
  <dialog
    ref="dialogEl"
    class="image-lightbox"
    :aria-label="t('图片预览')"
    @click="onDialogClick"
    @close="onClose"
    @keydown="onKeydown"
  >
    <header>
      <strong>{{ title }}</strong>
      <div>
        <span class="image-original-size">{{ naturalSize }}</span>
        <button type="button" data-viewer="out" :aria-label="t('缩小图片')" :title="t('缩小图片')">−</button>
        <output>{{ zoomText }}</output>
        <button type="button" data-viewer="in" :aria-label="t('放大图片')" :title="t('放大图片')">＋</button>
        <button type="button" data-viewer="reset">{{ t('适应窗口') }}</button>
        <!-- 原版（image-viewer.js:6）这里就是写死的「1:1 原图」，i18n 表里也没有对应 key。
             照抄原文，别改成 t('原图') —— 那会退化成中文原文，英文环境反而更差。 -->
        <button type="button" data-viewer="native">1:1 原图</button>
        <a :href="downloadHref" download>{{ t('下载图片') }}</a>
        <button type="button" data-viewer="close" :aria-label="t('关闭图片预览')" :title="t('关闭图片预览')">×</button>
      </div>
    </header>

    <div
      ref="stageEl"
      class="image-viewer-stage"
      @wheel.prevent="onWheel"
      @dblclick="onDblClick"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="onPointerUp"
      @pointercancel="onPointerUp"
    >
      <img ref="imgEl" draggable="false" :alt="title" @load="onImgLoad" @error="onImgError" />
      <p v-show="failed" :hidden="!failed">{{ t('图片暂时无法加载，请关闭后重试') }}</p>
    </div>
  </dialog>
</template>