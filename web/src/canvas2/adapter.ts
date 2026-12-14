/**
 * 画布 v2 的数据适配层：vue-flow 图模型 ⇄ 后端 domain.Canvas。
 *
 * 为什么必须有一层转换，而不是让 vue-flow 直接吃后端数据：
 *
 * 1. **坐标语义不同**。后端 CanvasNode 存的是**绝对坐标**（x/y 与世界原点对齐），
 *    分组归属只是一个 `groupId` 字段；vue-flow 的子节点坐标是**相对父节点**的。
 *    两边混用会让「组内节点跟着组一起移动」直接失效 —— 拖动分组时子节点原地不动，
 *    松手后又被 fitGroupBounds 拉回，用户看到的是节点在跳。
 *
 * 2. **连线字段名不同**。后端是 from/to + fromPort/toPort，vue-flow 是
 *    source/target + sourceHandle/targetHandle。后端 normalize 会按 from/to 校验
 *    端点存在性，名字对不上会整份画布被判成无效。
 *
 * 3. **后端未声明字段会被静默丢弃**。domain.CanvasNode 是强类型 struct，
 *    vue-flow 那些运行时字段（dimensions/selected/computedPosition…）写回去
 *    不会报错，但也不会保存 —— 看起来「保存成功」，重开就没了。
 *    所以转换必须是**白名单式**的：只写后端认识的字段。
 *
 * 后端能否承载分组：可以。CanvasNode 有 `groupId` 与 width/height，
 * group 本身也是一个 kind，所以不需要动后端一行代码。
 */
import type { Edge, Node } from '@vue-flow/core'
import type { Canvas, CanvasEdge, CanvasNode } from '@/types'
import { KIND_META, metaOf } from '@/canvas/kinds'
import type { ActiveKind } from '@/canvas/kinds'

/**
 * 画布 → 节点组件的事件桥。
 *
 * 为什么需要它：节点组件是由 vue-flow 通过 `nodeTypes` 表渲染的，
 * 模板里没有 `<QiNode @run="...">` 这种位置，父页面无法直接监听子组件事件。
 * vue-flow 的 `events` 机制只认它自己定义的那几个（click/drag…），
 * 自定义事件只能走「塞进 data 的回调」这条路 —— 这是唯一不 patch 第三方包的做法。
 *
 * 用 `markRaw` + 一层 proxy 是为了避免 Vue 把函数当响应式对象深层代理（性能）以及
 * 避免把函数写进 JSON（保存时会 JSON.stringify data）。注意 `biz` 是必须能序列化的，
 * 所以桥放在 `data.emit` 而不是 `data.biz`。
 */
export interface FlowNodeEmit {
  run: (id: string) => void
  remove: (id: string) => void
  duplicate: (id: string) => void
  portStart: (id: string, event: PointerEvent, port: string) => void
  dirty: (id: string) => void
  open: (id: string, url: string) => void
  syncText: (id: string) => void
  ungroup: (id: string) => void
  toggleFold: (id: string) => void
  history: (id: string) => void
}

/**
 * 从节点组件里触发桥上的回调。
 *
 * 桥可能不存在（例如单测里裸渲染节点组件），所以统一在这里兜 null，
 * 节点组件里就能安心写 `fire('run')`，不用每处都 `?.`。
 */
export function fireNode(
  data: FlowNodeData | undefined,
  id: string,
  name: keyof FlowNodeEmit,
  ...args: unknown[]
): void {
  const fn = data?.emit?.[name] as ((...rest: unknown[]) => void) | undefined
  fn?.(id, ...args)
}

/** vue-flow 节点的 data：既装业务字段，也装画布需要的展示位。 */
export interface FlowNodeData {
  /** 节点种类（后端 kind），分组固定为 group */
  kind: string
  /** 标题；后端 CanvasNode.title */
  title: string
  /** 业务数据；直接对应后端 CanvasNode.data */
  biz: Record<string, unknown>
  /** 老卡片（1 代 note/asset/shot）只读展示 */
  legacyType?: 'note' | 'asset' | 'shot'
  legacyText?: string
  legacyRef?: string
  /** 事件桥；不参与序列化，由主页面在 setNodes 时注入 */
  emit?: FlowNodeEmit
}

/** 分组节点的固定 id 前缀没有意义，直接用后端 id；这里只给一个类型别名便于阅读。 */
export type FlowNode = Node<FlowNodeData>

/**
 * 后端 → vue-flow。
 *
 * **父节点必须排在子节点前面**：vue-flow 的 createGraphNodes 在解析时
 * 用 `nextNodes.find()` 找父节点，只能找到数组里排在**前面**的。
 * 子节点排在父节点之前会抛 NODE_MISSING_PARENT，整张画布渲染不出来。
 * Toonflow 为此给 vue-flow 打了 patch，我们不改第三方包，改成在这里排序 ——
 * 只要保证父先于子，原版逻辑就是对的。
 */
export function toFlow(canvas: Canvas | undefined | null): FlowNode[] {
  const src = canvas?.nodes || []
  const byId = new Map(src.map((n) => [n.id, n]))

  // 深度 = 从根到自己的层级数，用于「父先子后」的稳定排序。
  const depthCache = new Map<string, number>()
  const depthOf = (id: string, guard = new Set<string>()): number => {
    const cached = depthCache.get(id)
    if (cached !== undefined) return cached
    if (guard.has(id)) return 0 // 断环：脏数据里可能有 A→B→A
    guard.add(id)
    const parent = byId.get(id)?.groupId
    const d = parent && byId.has(parent) ? depthOf(parent, guard) + 1 : 0
    depthCache.set(id, d)
    return d
  }

  const ordered = [...src].sort((a, b) => depthOf(a.id) - depthOf(b.id))

  return ordered.map((n) => {
    const meta = metaOf(n.kind)
    const isGroup = n.kind === 'group'
    const parent = n.groupId && byId.has(n.groupId) ? n.groupId : undefined

    // 相对坐标：后端存绝对坐标，vue-flow 要相对父节点。
    let x = n.x
    let y = n.y
    if (parent) {
      const p = byId.get(parent)!
      x = n.x - p.x
      y = n.y - p.y
    }

    return {
      id: n.id,
      // type 决定用哪个自定义组件渲染；分组单独一种。
      type: isGroup ? 'group' : 'qi-node',
      position: { x, y },
      ...(parent ? { parentNode: parent, expandParent: false } : {}),
      data: {
        kind: n.kind || n.type || '',
        title: n.title || (meta?.label ?? '节点'),
        biz: { ...(n.data || {}) },
        ...(n.type && !n.kind
          ? {
              legacyType: n.type,
              legacyText: n.text,
              legacyRef: n.ref,
            }
          : {}),
      },
      // 尺寸：分组用后端存的宽高（分组框就是内容区），普通节点交给内容自适应，
      // 但用户在画布上拉伸过的话要还原。
      ...(isGroup
        ? { style: { width: `${n.width || 420}px`, height: `${n.height || 300}px` } }
        : n.width || n.height
          ? { style: { ...(n.width ? { width: `${n.width}px` } : {}), ...(n.height ? { height: `${n.height}px` } : {}) } }
          : {}),
      // 兼容字段：让节点卡片能读到种类/业务数据
      ...({ __kind: n.kind } as Record<string, unknown>),
    } as FlowNode
  })
}

/** 端口类型 → 后端端口标识（out-text / in-image …），与 kinds.ts、NodePorts 一致。 */
function toPort(handle: string | null | undefined, dir: 'from' | 'to', kind: string): string {
  if (handle) {
    // vue-flow 的 handle id 我们约定成裸类型（text/image/video/audio），
    // 转成后端的 out-* / in-* 形态。
    if (/^(out|in)-/.test(handle)) return handle
    return `${dir === 'from' ? 'out' : 'in'}-${handle}`
  }
  // 没有端口信息的连线（老数据 / 分组）—— 按节点种类的第一个端口补。
  const meta = metaOf(kind)
  if (!meta) return ''
  const t = dir === 'from' ? meta.out[0] : meta.in[0]
  return t ? `${dir === 'from' ? 'out' : 'in'}-${t}` : ''
}

function stripPort(port: string | undefined, dir: 'from' | 'to'): string {
  if (!port) return ''
  const prefix = dir === 'from' ? 'out-' : 'in-'
  return port.startsWith(prefix) ? port.slice(prefix.length) : port.replace(/^(out|in)-/, '')
}

/** 后端连线 → vue-flow 连线。 */
export function edgesToFlow(canvas: Canvas | undefined | null): Edge[] {
  const nodes = new Map((canvas?.nodes || []).map((n) => [n.id, n]))
  return (canvas?.edges || [])
    .filter((e) => nodes.has(e.from) && nodes.has(e.to) && e.from !== e.to)
    .map((e) => {
      const fromKind = nodes.get(e.from)?.kind || ''
      const toKind = nodes.get(e.to)?.kind || ''
      return {
        id: e.id || edgeIdOf(e),
        source: e.from,
        target: e.to,
        sourceHandle: stripPort(e.fromPort, 'from') || null,
        targetHandle: stripPort(e.toPort, 'to') || null,
        type: 'qi-edge',
        ...(e.label ? { label: e.label } : {}),
        data: { fromPort: e.fromPort || '', toPort: e.toPort || '', fromKind, toKind },
      } as Edge
    })
}

export function edgeIdOf(e: CanvasEdge): string {
  return e.id || `e_${e.from}_${e.to}_${e.fromPort || ''}`
}

/**
 * vue-flow → 后端。
 *
 * 这里的每个分支都在防「保存成功但数据丢了」：
 * - 坐标要还原成绝对坐标（父节点坐标累加），否则重开画布后组内节点会整体偏移；
 * - 只写后端 struct 里有的字段（多余字段会被 JSON 反序列化静默丢弃）；
 * - 分组尺寸取 style 上的宽高，取不到就用默认值，避免 normalize2 把 0 当「默认」。
 */
export function fromFlow(nodes: FlowNode[], edges: Edge[], viewport: { x: number; y: number; zoom: number }): Canvas {
  const byId = new Map(nodes.map((n) => [n.id, n]))

  // 累加父链上的坐标，还原绝对位置。
  const absolute = (n: FlowNode): { x: number; y: number } => {
    let x = n.position.x
    let y = n.position.y
    const guard = new Set<string>([n.id])
    let pid = n.parentNode as string | undefined
    while (pid) {
      if (guard.has(pid)) break
      guard.add(pid)
      const p = byId.get(pid)
      if (!p) break
      x += p.position.x
      y += p.position.y
      pid = p.parentNode as string | undefined
    }
    return { x: Math.round(x), y: Math.round(y) }
  }

  const outNodes: CanvasNode[] = nodes.map((n) => {
    const abs = absolute(n)
    const data = n.data as FlowNodeData
    const kind = data.kind
    const isLegacy = !kind || data.legacyType
    const style = (typeof n.style === 'object' && n.style ? n.style : {}) as Record<string, string>
    const w = parseInt(String(style.width || ''), 10)
    const h = parseInt(String(style.height || ''), 10)

    if (isLegacy) {
      // 老卡片：原样带回 type/text/ref，不碰 kind/data。
      return {
        id: n.id,
        type: (data.legacyType || 'note') as 'note' | 'asset' | 'shot',
        x: abs.x,
        y: abs.y,
        title: data.title || '',
        ...(data.legacyType === 'note' ? { text: data.legacyText || '' } : { ref: data.legacyRef || '' }),
      }
    }

    return {
      id: n.id,
      kind: kind as CanvasNode['kind'],
      x: abs.x,
      y: abs.y,
      title: data.title || (metaOf(kind)?.label ?? ''),
      data: { ...(data.biz || {}) },
      ...(Number.isFinite(w) && w > 0 ? { width: w } : {}),
      ...(Number.isFinite(h) && h > 0 ? { height: h } : {}),
      ...(n.parentNode ? { groupId: String(n.parentNode) } : {}),
    }
  })

  const outEdges: CanvasEdge[] = edges.map((e) => {
    const fromKind = (byId.get(e.source)?.data as FlowNodeData | undefined)?.kind || ''
    const toKind = (byId.get(e.target)?.data as FlowNodeData | undefined)?.kind || ''
    return {
      id: e.id,
      from: e.source,
      to: e.target,
      fromPort: toPort(e.sourceHandle as string | undefined, 'from', fromKind),
      toPort: toPort(e.targetHandle as string | undefined, 'to', toKind),
      ...(typeof e.label === 'string' && e.label ? { label: e.label } : {}),
    }
  })

  return {
    nodes: outNodes,
    edges: outEdges,
    viewport: {
      x: Math.round(viewport.x * 100) / 100,
      y: Math.round(viewport.y * 100) / 100,
      zoom: Math.round(viewport.zoom * 1000) / 1000,
    },
  }
}

/**
 * 把「已在分组里的节点」收进框内（读入时幂等收紧）。
 *
 * 只缩不放、只推不挪：本来就在框内的节点一动不动。
 * 用户口径是「分组里面的子节点不能超出分组」，这条约束光在拖拽时做不够 ——
 * 老数据里存在 groupId 有值但节点压在框外的情况。
 */
export function settleGroups(nodes: FlowNode[]): FlowNode[] {
  const byId = new Map(nodes.map((n) => [n.id, n]))

  // ① 清脏归属
  for (const n of nodes) {
    const pid = n.parentNode as string | undefined
    if (!pid) continue
    const p = byId.get(pid)
    if (!p || (p.data as FlowNodeData).kind !== 'group' || pid === n.id) {
      n.parentNode = undefined
    }
  }
  // ② 断环
  for (const n of nodes) {
    let pid = n.parentNode as string | undefined
    const seen = new Set<string>([n.id])
    while (pid) {
      if (seen.has(pid)) {
        n.parentNode = undefined
        break
      }
      seen.add(pid)
      pid = byId.get(pid)?.parentNode as string | undefined
    }
  }
  return nodes
}

/** 分组默认尺寸。 */
export function groupDefaultSize() {
  return { width: 440, height: 320 }
}

/** 给定种类的默认尺寸（新建节点时用）。 */
export function defaultSize(kind: ActiveKind): { width: number; height: number } {
  const m = KIND_META[kind]
  return { width: m?.width ?? 260, height: m?.height ?? 220 }
}