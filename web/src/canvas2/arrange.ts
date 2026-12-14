/**
 * 自动整理画布。
 *
 * 对齐 Toonflow 的 `arrangeCanvas.ts`。三件事必须做对：
 *
 * 1. **按连通分量分行**。整张画布可能有 5 条互不相干的流程（一条 3 个节点、
 *    一条 8 个节点），全丢给 dagre 排成一张图，短流程会被拉长到跟最长的一样宽 ——
 *    画布上出现大片空白，节点之间隔半屏。所以先拆连通分量，每个分量单独排，
 *    再把它们像文字换行一样装箱。
 *
 * 2. **分组不参与排序**。dagre 只知道节点和边，分组框会被当成一个大方块塞进去。
 *    正确的做法是只用「最外层节点」参与布局，分组框排完后由 fitGroupBounds 贴合。
 *
 * 3. **排完要 fitView**。整理的价值是「让我看见全貌」，排完还停在原来那个角落
 *    等于没用。
 */
import { nextTick } from 'vue'
import { graphlib, layout } from '@dagrejs/dagre'
import type { GraphNode, VueFlowStore, XYPosition } from '@vue-flow/core'
import { getSelectionTree } from './selection'

export interface ArrangeResult {
  /** 整理前的位置，供「撤销整理」 */
  snapshot: Array<{ id: string; position: XYPosition }>
  arrangedNodeIds: string[]
}

export async function arrangeCanvas(flow: VueFlowStore, signal?: AbortSignal): Promise<ArrangeResult> {
  signal?.throwIfAborted()
  await nextTick()
  signal?.throwIfAborted()
  // 尺寸是 ResizeObserver 异步量的，刚加载完可能还是 0；
  // 强制刷新一次再读，否则会被下面的「尺寸未测量」挡住。
  flow.updateNodeInternals(flow.getNodes.value.map((node) => node.id))
  await nextTick()
  signal?.throwIfAborted()

  const nodes = flow.getNodes.value.filter((node) => !node.parentNode)
  const snapshot = nodes.map((node) => ({ id: node.id, position: { ...node.position } }))
  if (!nodes.length) return { snapshot, arrangedNodeIds: [] }

  for (const node of nodes) {
    if (node.draggable === false) throw new Error('有节点不允许移动')
    const { width, height } = node.dimensions
    if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) {
      throw new Error('节点尺寸还没算出来，等画面完全出现后再试')
    }
    if (!Number.isFinite(node.position.x) || !Number.isFinite(node.position.y)) {
      throw new Error('有节点的位置无效')
    }
  }

  // 间距按节点尺寸的中位数算：全是小卡片时排得紧，混着大图时自动拉开。
  // 写死固定值会让「一张 900 宽的封面图旁边挤着 3 个 200 宽的文字节点」这种构图重叠。
  const widths = nodes.map((node) => node.dimensions.width).sort((a, b) => a - b)
  const heights = nodes.map((node) => node.dimensions.height).sort((a, b) => a - b)
  const mid = <T,>(list: T[]) => list[Math.floor(list.length / 2)] ?? list[0]
  const nodeGap = Math.max(96, Math.min(160, (mid(heights) as number) / 4))
  const rankGap = Math.max(160, Math.min(320, (mid(widths) as number) / 2))
  const groupGap = Math.max(nodeGap, rankGap) * 1.5

  const graph = new graphlib.Graph()
  // 注意：dagre 的 GraphLabel 没有 `rankalign`（那是 graphviz 的属性，dagre 不认），
  // 对齐由 `align: 'UL'` 控制左上角对齐，写错字段会被静默忽略且类型检查报错。
  graph.setGraph({ rankdir: 'LR', align: 'UL', nodesep: nodeGap, ranksep: rankGap, edgesep: 32 })
  graph.setDefaultEdgeLabel(() => ({}))
  nodes.forEach((node) => graph.setNode(node.id, { width: node.dimensions.width, height: node.dimensions.height }))

  // 边要映射到「最外层祖先」：分组内部的连线对整体布局没有意义
  // （同组节点本来就该待在一起），只有跨组连线才决定分量的形状。
  const rootIds = new Map<string, string>()
  for (const node of getSelectionTree(flow.getNodes.value, flow.getNodes.value)) {
    const rootId = node.parentNode ? rootIds.get(node.parentNode) : node.id
    if (rootId) rootIds.set(node.id, rootId)
  }
  flow.getEdges.value.forEach((edge) => {
    const source = rootIds.get(edge.source)
    const target = rootIds.get(edge.target)
    if (source && target && source !== target) graph.setEdge(source, target)
  })

  const components = graphlib.alg.components(graph).map((ids) => {
    const members = new Set(ids)
    const subgraph = graph.filterNodes((id) => members.has(id))
    subgraph.setGraph({ ...graph.graph() })
    layout(subgraph)
    return {
      ids,
      graph: subgraph,
      width: (subgraph.graph().width as number) || 0,
      height: (subgraph.graph().height as number) || 0,
    }
  })

  // 按视口宽高比分行装箱：横屏画布多排几列，竖屏多排几行。
  const { width, height } = flow.dimensions.value
  const aspectRatio = width > 0 && height > 0 ? Math.max(0.75, Math.min(2, width / height)) : 1.6
  const area = components.reduce((sum, item) => sum + (item.width + groupGap) * (item.height + groupGap), 0)
  const rowWidth = Math.max(...components.map((item) => item.width), Math.sqrt(area * aspectRatio))
  const origin = {
    x: Math.min(...nodes.map((node) => node.position.x)),
    y: Math.min(...nodes.map((node) => node.position.y)),
  }

  let x = 0
  let y = 0
  let rowHeight = 0
  const positions = components.flatMap((component) => {
    if (x > 0 && x + component.width > rowWidth) {
      x = 0
      y += rowHeight + groupGap
      rowHeight = 0
    }
    const result = component.ids.map((id) => {
      const node = component.graph.node(id)
      const position = {
        x: origin.x + x + node.x - node.width / 2,
        y: origin.y + y + node.y - node.height / 2,
      }
      if (!Number.isFinite(position.x) || !Number.isFinite(position.y)) throw new Error('整理后的位置无效')
      return { id, position }
    })
    x += component.width + groupGap
    rowHeight = Math.max(rowHeight, component.height)
    return result
  })

  positions.forEach(({ id, position }) => flow.updateNode(id, { position }))
  await nextTick()
  signal?.throwIfAborted()
  await flow.fitView({ duration: 0 })
  signal?.throwIfAborted()
  return { snapshot, arrangedNodeIds: nodes.map((node) => node.id) }
}

export type ArrangeSelectionMode = 'horizontal' | 'vertical' | 'grid'

/**
 * 只整理选中的节点（保持选区内部的相对次序）。
 *
 * 和整张画布整理的区别：这里不拆连通分量、不改分组归属，
 * 只是把选中的这一堆方块摆整齐 —— 用户框选了几个乱放的节点，
 * 想让它们对齐成一行，不该触发全画布重排。
 */
export function arrangeSelection(flow: VueFlowStore, selection: GraphNode[], mode: ArrangeSelectionMode): void {
  const roots = selection.filter((node) => !node.hidden && node.dimensions.width > 0 && node.dimensions.height > 0)
  if (roots.length < 2) return
  const gap = 24
  const left = Math.min(...roots.map((node) => node.position.x))
  const top = Math.min(...roots.map((node) => node.position.y))

  if (mode === 'horizontal') {
    let cursor = left
    for (const node of roots) {
      flow.updateNode(node.id, { position: { x: cursor, y: top } })
      cursor += node.dimensions.width + gap
    }
    return
  }
  if (mode === 'vertical') {
    let cursor = top
    for (const node of roots) {
      flow.updateNode(node.id, { position: { x: left, y: cursor } })
      cursor += node.dimensions.height + gap
    }
    return
  }
  // 宫格：列数取 √n 向上取整，保持接近正方形
  const cols = Math.ceil(Math.sqrt(roots.length))
  const cellW = Math.max(...roots.map((node) => node.dimensions.width))
  const cellH = Math.max(...roots.map((node) => node.dimensions.height))
  roots.forEach((node, i) => {
    const col = i % cols
    const row = Math.floor(i / cols)
    flow.updateNode(node.id, {
      position: { x: left + col * (cellW + gap), y: top + row * (cellH + gap) },
    })
  })
}
