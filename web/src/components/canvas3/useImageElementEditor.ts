import { computed, ref } from 'vue'

export type ImageEditTool = 'point' | 'marquee' | 'brush' | 'move'

type Point = { x: number; y: number }
type Rect = { x: number; y: number; w: number; h: number }
type Stroke = { points: Point[]; width: number }

type ImageEditOp =
  | { kind: 'point'; point: Point }
  | { kind: 'rect'; rect: Rect }
  | { kind: 'stroke'; stroke: Stroke }

/** 图片元素编辑的选区 / 点选 / 画笔状态。坐标统一是 0–100 的百分比。 */
export function useImageElementEditor() {
  const editing = ref(false)
  const tool = ref<ImageEditTool>('marquee')
  const brushSize = ref(36)
  const ops = ref<ImageEditOp[]>([])
  const dragging = ref(false)

  let startPoint: Point | null = null
  let moveStart: { point: Point; rect: Rect } | null = null
  let activeStroke: Stroke | null = null

  const activeRect = computed<Rect | null>(() => {
    for (let i = ops.value.length - 1; i >= 0; i -= 1) {
      const op = ops.value[i]
      if (op.kind === 'rect') return op.rect
    }
    return null
  })
  const points = computed<Point[]>(() =>
    ops.value.filter((op): op is Extract<ImageEditOp, { kind: 'point' }> => op.kind === 'point').map((op) => op.point),
  )
  const strokes = computed<Stroke[]>(() =>
    ops.value.filter((op): op is Extract<ImageEditOp, { kind: 'stroke' }> => op.kind === 'stroke').map((op) => op.stroke),
  )
  const hasSelection = computed(() => ops.value.length > 0)

  function open() {
    editing.value = true
    tool.value = 'marquee'
    ops.value = []
    dragging.value = false
    startPoint = null
    moveStart = null
    activeStroke = null
  }

  function close() {
    editing.value = false
    dragging.value = false
    startPoint = null
    moveStart = null
    activeStroke = null
  }

  function setTool(next: ImageEditTool) {
    tool.value = next
    dragging.value = false
    startPoint = null
    moveStart = null
    activeStroke = null
  }

  function percentPoint(event: PointerEvent, el: HTMLElement): Point {
    const rect = el.getBoundingClientRect()
    return {
      x: Math.max(0, Math.min(100, ((event.clientX - rect.left) / Math.max(1, rect.width)) * 100)),
      y: Math.max(0, Math.min(100, ((event.clientY - rect.top) / Math.max(1, rect.height)) * 100)),
    }
  }

  function pointerDown(event: PointerEvent, el: HTMLElement) {
    if (!editing.value) return
    event.preventDefault()
    const point = percentPoint(event, el)
    if (tool.value === 'move') {
      const rect = activeRect.value
      if (rect) {
        moveStart = { point, rect: { ...rect } }
        dragging.value = true
        el.setPointerCapture(event.pointerId)
      }
      return
    }
    if (tool.value === 'point') {
      ops.value.push({ kind: 'point', point })
      return
    }
    startPoint = point
    dragging.value = true
    el.setPointerCapture(event.pointerId)
    if (tool.value === 'brush') {
      const viewRect = el.getBoundingClientRect()
      activeStroke = {
        points: [point],
        width: Math.max(0.6, (brushSize.value / Math.max(1, viewRect.width)) * 100),
      }
      // 立即放进 ops，画笔才能边画边显示；抬笔只负责收尾。
      ops.value.push({ kind: 'stroke', stroke: activeStroke })
    }
  }

  function pointerMove(event: PointerEvent, el: HTMLElement) {
    if (!dragging.value) return
    const point = percentPoint(event, el)
    if (tool.value === 'move' && moveStart) {
      const dx = point.x - moveStart.point.x
      const dy = point.y - moveStart.point.y
      const next = {
        x: Math.max(0, Math.min(100 - moveStart.rect.w, moveStart.rect.x + dx)),
        y: Math.max(0, Math.min(100 - moveStart.rect.h, moveStart.rect.y + dy)),
        w: moveStart.rect.w,
        h: moveStart.rect.h,
      }
      for (let i = ops.value.length - 1; i >= 0; i -= 1) {
        const op = ops.value[i]
        if (op.kind === 'rect') {
          op.rect = next
          break
        }
      }
      return
    }
    if (tool.value === 'marquee' && startPoint) {
      const rect: Rect = {
        x: Math.min(startPoint.x, point.x),
        y: Math.min(startPoint.y, point.y),
        w: Math.abs(point.x - startPoint.x),
        h: Math.abs(point.y - startPoint.y),
      }
      const last = ops.value[ops.value.length - 1]
      if (last?.kind === 'rect') last.rect = rect
      else ops.value.push({ kind: 'rect', rect })
      return
    }
    if (tool.value === 'brush' && activeStroke) {
      activeStroke.points.push(point)
    }
  }

  function pointerUp() {
    if (!dragging.value) return
    dragging.value = false
    if (tool.value === 'brush' && activeStroke && activeStroke.points.length < 2) {
      const last = ops.value[ops.value.length - 1]
      if (last?.kind === 'stroke' && last.stroke === activeStroke) ops.value.pop()
    }
    startPoint = null
    moveStart = null
    activeStroke = null
  }

  function undo() {
    ops.value.pop()
  }

  function clear() {
    ops.value = []
  }

  /** 给提示词用的选区描述；模型不认坐标也能知道「只改选区」。 */
  function selectionSummary(): string {
    for (let i = ops.value.length - 1; i >= 0; i -= 1) {
      const op = ops.value[i]
      if (op.kind === 'rect') {
        const rect = op.rect
        return `矩形选区（左侧 ${rect.x.toFixed(1)}%，顶部 ${rect.y.toFixed(1)}%，宽 ${rect.w.toFixed(1)}%，高 ${rect.h.toFixed(1)}%）`
      }
      if (op.kind === 'stroke' && op.stroke.points.length > 0) {
        const xs = op.stroke.points.map((point) => point.x)
        const ys = op.stroke.points.map((point) => point.y)
        const left = Math.min(...xs)
        const top = Math.min(...ys)
        const right = Math.max(...xs)
        const bottom = Math.max(...ys)
        return `画笔标记区域（约左侧 ${left.toFixed(1)}%，顶部 ${top.toFixed(1)}%，宽 ${(right - left).toFixed(1)}%，高 ${(bottom - top).toFixed(1)}%）`
      }
      if (op.kind === 'point') {
        return `点选位置（${op.point.x.toFixed(1)}%，${op.point.y.toFixed(1)}%）`
      }
    }
    return '选区'
  }

  return {
    editing,
    tool,
    brushSize,
    ops,
    dragging,
    activeRect,
    points,
    strokes,
    hasSelection,
    open,
    close,
    setTool,
    pointerDown,
    pointerMove,
    pointerUp,
    undo,
    clear,
    selectionSummary,
  }
}
