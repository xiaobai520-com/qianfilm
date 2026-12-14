/**
 * 选区与分组几何。
 *
 * 对齐 Toonflow 的 `selectionNodes.ts`：分组不是「一个 kind 的节点」，
 * 而是 vue-flow 的 parentNode 父子关系。所以「选中一个分组但没选它的成员」
 * 和「选中了成员但没选分组」必须能区分开 —— 前者只动框，后者要带框一起动。
 *
 * 三个概念：
 *   - roots：选区里**没有被同选区内的祖先包住**的节点。拖动只移动 roots，
 *     否则子节点会被移动两遍（父一次、自己一次）。
 *   - tree：roots + 它们的全部子孙。删除/复制必须按树走，否则删了分组
 *     会留下孤儿节点挂在幽灵 parentNode 上。
 *   - fitGroupBounds：把分组框收紧到刚好包住内容。分组框的大小决定
 *     「多大范围算在这一组」，框大了一圈，拖别的节点进来就会被误吸。
 */
import type { GraphNode } from '@vue-flow/core'

/** 分组节点的 vue-flow type。与 canvas3/adapter 的 `canvasGroup` 一致。 */
export const GROUP_TYPE = 'canvasGroup'

export function isGroupNode(node: GraphNode | undefined): boolean {
  return node?.type === GROUP_TYPE
}

export function getSelectionRoots(selection: GraphNode[], nodes: GraphNode[]): GraphNode[] {
  const selected = new Map(selection.map((node) => [node.id, node]))
  const byId = new Map(nodes.map((node) => [node.id, node]))
  return [...selected.values()].filter((node) => {
    const visited = new Set([node.id])
    let parentId = node.parentNode
    while (parentId && !visited.has(parentId)) {
      if (selected.has(parentId)) return false
      visited.add(parentId)
      parentId = byId.get(parentId)?.parentNode
    }
    return true
  })
}

export function getSelectionTree(selection: GraphNode[], nodes: GraphNode[]): GraphNode[] {
  const children = new Map<string, GraphNode[]>()
  for (const node of nodes) {
    if (!node.parentNode) continue
    const siblings = children.get(node.parentNode) ?? []
    siblings.push(node)
    children.set(node.parentNode, siblings)
  }
  const result: GraphNode[] = []
  const visited = new Set<string>()
  function visit(node: GraphNode) {
    if (visited.has(node.id)) return
    visited.add(node.id)
    result.push(node)
    children.get(node.id)?.forEach(visit)
  }
  getSelectionRoots(selection, nodes).forEach(visit)
  // 选区里可能包含「某个根的后代」，上面已经访问过；再兜一遍防止数组顺序导致的漏项。
  selection.forEach(visit)
  return result
}

/** 分组框相对内容的内边距。顶部要留出标题（标题画在框外上方）。 */
export const GROUP_PAD = 24
export const GROUP_HEAD = 40

/**
 * 分组框尺寸上限（后端硬限制）。
 *
 * server/internal/canvas/canvas.go::normalize2 里 `Width / Height` 被 clamp 到 0–8000，
 * 超过就截断。框被截断后比内容小，子节点会跑到框外 ——
 * 用户看到的是「分组散架了」，而且不报错。所以这里主动夹住。
 *
 * 历史：原先两边都是 1200 / 1180，结果是「选中 8 个节点就弹『范围太大，请拆成几个分组』」，
 * 用户被逼着手工拆。8 个节点横排约 4000px，1200 从来就不合理。现在放到 8000，
 * 正常一屏能框住的选区一律放行。
 */
export const GROUP_MAX_W = 7980
export const GROUP_MAX_H = 7980

function styleOf(node: GraphNode): Record<string, string | number | undefined> {
  const s = typeof node.style === 'function' ? node.style(node) : node.style
  return (s ?? {}) as Record<string, string | number | undefined>
}

function clampSize(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), max)
}

/**
 * 把分组框收紧到刚好包住直接子节点。
 *
 * 逆序（深的先算）：先定内层框，外层再按内层的**新**尺寸收紧。
 * 反过来做的话外层用的是旧坐标，一缩就把内层挤出去。
 */
export function fitGroupBounds(nodes: GraphNode[], groups: Set<GraphNode>): void {
  for (const group of getSelectionTree([...groups], nodes).reverse()) {
    if (!groups.has(group)) continue
    const children = nodes.filter((node) => node.parentNode === group.id)
    if (!children.length) continue
    if (children.some((node) => !node.dimensions.width || !node.dimensions.height)) continue
    const left = Math.min(...children.map((node) => node.position.x)) - GROUP_PAD
    const top = Math.min(...children.map((node) => node.position.y)) - GROUP_HEAD
    const right = Math.max(...children.map((node) => node.position.x + node.dimensions.width))
    const bottom = Math.max(...children.map((node) => node.position.y + node.dimensions.height))
    const width = right - left + GROUP_PAD
    const height = bottom - top + GROUP_PAD
    // 框的位置一动，子节点的相对坐标要反向补偿，否则整组内容看起来「跳」了一下。
    if (left || top) {
      group.position = { x: group.position.x + left, y: group.position.y + top }
      for (const child of children) {
        child.position = { x: child.position.x - left, y: child.position.y - top }
      }
    }
    // 上限必须夹住：后端 clamp 到 1200，这里若写 1400，刷新后框会缩到 1200、
    // 子节点整个露在框外，看起来像「分组散架」。宁可框偏小，也不能前后不一致。
    const w = clampSize(width, 180, GROUP_MAX_W)
    const h = clampSize(height, 120, GROUP_MAX_H)
    const style = styleOf(group)
    group.style = { ...style, width: `${w}px`, height: `${h}px` }
    group.dimensions = { width: w, height: h }
  }
}

/**
 * 拖拽结束后重算归属。
 *
 * 关键点：**所有相交判断都用松手那一刻的矩形**。
 * 如果边拖边判断，先被吸进去的组会让节点的坐标变成相对坐标，
 * 后续判断就基于一个已经变了的位置 —— 节点会被一个本来不相交的组吸走。
 *
 * 分组的遍历顺序是「深的优先、小的优先」：嵌套分组里要点名落在最内层，
 * 不能因为外层框先被遍历到就把节点归到外层。
 */
export function finishGroupDrag(nodes: GraphNode[], draggedNodes: GraphNode[]): void {
  const byId = new Map(nodes.map((node) => [node.id, node]))

  function ancestors(node: GraphNode): GraphNode[] {
    const result: GraphNode[] = []
    const visited = new Set([node.id])
    let parent = byId.get(node.parentNode ?? '')
    while (parent && !visited.has(parent.id)) {
      visited.add(parent.id)
      result.push(parent)
      parent = byId.get(parent.parentNode ?? '')
    }
    return result
  }

  const rectangles = new Map(
    nodes.map((node) => {
      const parents = ancestors(node)
      const position = parents.reduce(
        (point, parent) => ({ x: point.x + parent.position.x, y: point.y + parent.position.y }),
        { ...node.position },
      )
      return [node.id, { ...position, width: node.dimensions.width, height: node.dimensions.height, depth: parents.length }]
    }),
  )

  const groups = nodes
    .filter((node) => isGroupNode(node) && !node.hidden)
    .sort((a, b) => {
      const first = rectangles.get(a.id)!
      const second = rectangles.get(b.id)!
      return second.depth - first.depth || first.width * first.height - second.width * second.height
    })

  function intersects(node: GraphNode, group: GraphNode) {
    const a = rectangles.get(node.id)!
    const b = rectangles.get(group.id)!
    return (
      a.width > 0 &&
      a.height > 0 &&
      b.width > 0 &&
      b.height > 0 &&
      a.x < b.x + b.width &&
      a.x + a.width > b.x &&
      a.y < b.y + b.height &&
      a.y + a.height > b.y
    )
  }

  const affected = new Set<GraphNode>()
  let reparented = false

  for (const node of getSelectionRoots(draggedNodes.filter((item) => byId.get(item.id) === item), nodes)) {
    const parent = byId.get(node.parentNode ?? '')
    ancestors(node)
      .filter(isGroupNode)
      .forEach((ancestor) => affected.add(ancestor))
    if (!node.dimensions.width || !node.dimensions.height) continue
    const retainsParent = parent && isGroupNode(parent) && intersects(node, parent)
    const target =
      groups.find((group) => {
        const parents = ancestors(group)
        return (
          group !== node &&
          intersects(node, group) &&
          !parents.includes(node) &&
          (!retainsParent || parents.includes(parent!))
        )
      }) ?? (retainsParent ? parent : undefined)
    if (target === parent || (!target && !isGroupNode(parent))) continue
    const position = rectangles.get(node.id)!
    const parentPosition = target ? rectangles.get(target.id)! : { x: 0, y: 0 }
    node.parentNode = target?.id
    node.position = { x: position.x - parentPosition.x, y: position.y - parentPosition.y }
    node.extent = undefined
    node.expandParent = false
    reparented = true
    ancestors(node)
      .filter(isGroupNode)
      .forEach((ancestor) => affected.add(ancestor))
  }

  fitGroupBounds(nodes, affected)
  // 父子关系变了之后数组顺序可能不再是「父先子后」，重排一次，
  // 保证下一次 setNodes 不会因为父节点在后面而报 NODE_MISSING_PARENT。
  if (reparented) nodes.splice(0, nodes.length, ...getSelectionTree(nodes, nodes))
}
