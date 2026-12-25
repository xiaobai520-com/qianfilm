/**
 * 撤销 / 重做。
 *
 * 对齐 Toonflow 的 `useCanvasHistory.ts`，核心是为「快照只存结构」：
 *
 * 画布上每个节点的 data 都很大（提示词、图片 URL、版本列表），
 * 「全量 JSON 快照」在 30 个节点时就是几 MB，撤 100 步直接吃光内存。
 * 但用户按 Ctrl+Z 想撤的是「我多拖了一个节点 / 连错了一条线」，
 * 不是「把我刚生成的图撤掉」。所以：
 *
 *   - 快照只记 id / 坐标 / 尺寸 / parentNode / type / 标题；
 *   - 被删掉的节点，其完整内容靠 `nodeReferences` 这个引用表兜住；
 *   - 撤销时先用引用表把节点「复活」，再把结构字段覆盖回去。
 *
 * 另一个必须有的东西是 `batch()`：一次用户动作如果内部有十几步 setNodes
 * （比如打组：先建框、再改一堆子节点的 parentNode），
 * 不合并的话用户要按十几次 Ctrl+Z 才能退回上一步。
 */
import { computed, nextTick, onScopeDispose, ref, shallowRef, watch } from 'vue'
import type { Edge, GraphNode, Node, VueFlowStore } from '@vue-flow/core'

interface Snapshot {
  nodes: Record<string, unknown>[]
  edges: Record<string, unknown>[]
  key: string
  inputReferenceChange?: InputReferenceChange
}

interface InputReferenceChange {
  nodeId: string
  before: Record<string, unknown>
  after: Record<string, unknown>
}

const INPUT_REFERENCE_FIELDS = [
  'prompt', 'firstFrame', 'lastFrame', 'referenceImages', 'referenceVideos', 'referenceAudios',
]

/** 运行时字段：它们由 vue-flow 自己维护，不能进快照，也不能被覆盖。 */
const NODE_RUNTIME = new Set([
  'data',
  'computedPosition',
  'handleBounds',
  'selected',
  'dimensions',
  'isParent',
  'resizing',
  'dragging',
  'events',
  'initialized',
])
const EDGE_RUNTIME = new Set([
  'data',
  'selected',
  'sourceNode',
  'targetNode',
  'sourceX',
  'sourceY',
  'targetX',
  'targetY',
  'events',
  'initialized',
])

function pick(element: Node | Edge, runtime: Set<string>): Record<string, unknown> {
  return Object.fromEntries(Object.entries(element).filter(([key]) => !runtime.has(key)))
}

export function useCanvasHistory(flow: VueFlowStore, binding: () => string) {
  const snapshots = shallowRef<Snapshot[]>([])
  const cursor = ref(-1)
  /** 正在应用快照：此期间禁止记录，否则撤销动作本身会被记进历史。 */
  const applying = ref(false)
  /** 批量层数：>0 表示「一次用户动作还没结束」，不提交中间态。 */
  const grouping = ref(0)
  const nodeReferences = new Map<string, Node>()
  const edgeReferences = new Map<string, Edge>()
  let revision = 0
  let dragging = false
  let timer: ReturnType<typeof setTimeout> | null = null

  const canUndo = computed(() => !!binding() && !applying.value && !grouping.value && cursor.value > 0)
  const canRedo = computed(
    () => !!binding() && !applying.value && !grouping.value && cursor.value < snapshots.value.length - 1,
  )

  function capture(): Snapshot {
    flow.getNodes.value.forEach((node) => nodeReferences.set(node.id, node))
    flow.getEdges.value.forEach((edge) => edgeReferences.set(edge.id, edge))
    const nodes = flow.getNodes.value.map((node) => ({
      ...pick(node, NODE_RUNTIME),
      // data 只留标题：节点的业务内容（提示词/产出）不属于「结构」，不该被撤销。
      // canvas3 的标题字段叫 label（对齐 Toonflow），不是 v2 的 title。
      data: { label: node.data?.label, collapsed: node.data?.collapsed, foldHeight: node.data?.foldHeight },
    }))
    const edges = flow.getEdges.value.map((edge) => pick(edge, EDGE_RUNTIME))
    const key = JSON.stringify({ nodes, edges })
    return { nodes, edges, key }
  }

  function commit(inputReferenceChange?: InputReferenceChange) {
    if (!binding() || applying.value || grouping.value) return
    const snapshot = capture()
    if (snapshot.key === snapshots.value[cursor.value]?.key) return
    snapshot.inputReferenceChange = inputReferenceChange
    // 保留 101 条（含当前状态）。再多也没人按得回来，只白占内存。
    snapshots.value = [...snapshots.value.slice(0, cursor.value + 1), snapshot].slice(-101)
    cursor.value = snapshots.value.length - 1
    // 引用表只留还有可能被「复活」的节点：已经不在任何快照里的一次性对象可以扔。
    const nodeIds = new Set(snapshots.value.flatMap((item) => item.nodes.map((node) => node.id as string)))
    const edgeIds = new Set(snapshots.value.flatMap((item) => item.edges.map((edge) => edge.id as string)))
    for (const id of nodeReferences.keys()) if (!nodeIds.has(id)) nodeReferences.delete(id)
    for (const id of edgeReferences.keys()) if (!edgeIds.has(id)) edgeReferences.delete(id)
  }

  /** 0ms 防抖：把同一帧内的多次 setNodes 合并成一次提交。 */
  function record() {
    if (timer) clearTimeout(timer)
    timer = setTimeout(() => {
      timer = null
      commit()
    }, 0)
  }

  function inputReferenceSettings(nodeId: string): Record<string, unknown> {
    const data = flow.findNode(nodeId)?.data
    return JSON.parse(JSON.stringify(Object.fromEntries(INPUT_REFERENCE_FIELDS.map((key) => [key, data?.[key]]))))
  }

  /** 断线时只记录受影响的输入，和连线一起撤销，不覆盖产物。 */
  function changeInputReferences(nodeId: string, update: () => void): boolean {
    if (!binding() || applying.value || grouping.value) return false
    commit()
    const before = inputReferenceSettings(nodeId)
    update()
    commit({ nodeId, before, after: inputReferenceSettings(nodeId) })
    return true
  }

  function restoreInputReferences(change: InputReferenceChange, undo: boolean) {
    const data = flow.findNode(change.nodeId)?.data
    if (!data) return
    const from = undo ? change.after : change.before
    const to = undo ? change.before : change.after
    for (const key of INPUT_REFERENCE_FIELDS) {
      // 普通提示词编辑不进结构历史；撤销断线时保留后来单独修改过的字段。
      if (JSON.stringify(data[key]) !== JSON.stringify(from[key])) continue
      if (!Object.hasOwn(to, key)) delete data[key]
      else data[key] = Array.isArray(to[key]) ? to[key].slice() : to[key]
    }
  }

  function restoreFields(element: Node | Edge, snapshot: Record<string, unknown>, runtime: Set<string>) {
    // 先删掉快照里没有的字段（例如撤销「新建」时要真的把节点退回去），
    // 但函数属性和运行时字段不能删，删了画布就不动了。
    for (const key of Object.keys(element)) {
      if (!runtime.has(key) && !Object.hasOwn(snapshot, key) && typeof Reflect.get(element, key) !== 'function') {
        Reflect.deleteProperty(element, key)
      }
    }
    for (const [key, value] of Object.entries(snapshot)) {
      if (!runtime.has(key)) Reflect.set(element, key, value)
    }
  }

  async function restore(index: number) {
    const target = snapshots.value[index]
    if (!target || !binding() || applying.value || grouping.value) return
    const snapshot = JSON.parse(JSON.stringify(target)) as Snapshot
    const undo = index < cursor.value
    const inputChange = undo ? snapshots.value[cursor.value]?.inputReferenceChange : target.inputReferenceChange
    const currentRevision = revision
    const before = capture()
    const nodeIds = new Set(snapshot.nodes.map((node) => node.id as string))
    const removedNodes = flow.getNodes.value.filter((node) => !nodeIds.has(node.id))
    applying.value = true
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    try {
      // 撤销「新建」时会把节点从图上拿掉。这里先让它们有机会自己收尾（比如断开媒体引用），
      // 不 await 任何网络动作 —— 画布历史必须是纯同步的，否则中途用户再按一次就错乱。
      for (const node of removedNodes) {
        if (currentRevision !== revision) return
        void node
      }
      if (capture().key !== before.key || removedNodes.some((node) => flow.findNode(node.id) !== node)) {
        throw new Error('画布已发生变化，请重新撤销或重做')
      }
      flow.setNodes(
        snapshot.nodes.map((saved) => {
          const node = flow.findNode(saved.id as string) as GraphNode | undefined
          if (node) {
            restoreFields(node, saved, NODE_RUNTIME)
            if (saved.data) {
              const { label, collapsed, foldHeight } = saved.data as { label?: string; collapsed?: boolean; foldHeight?: number }
              Object.assign(node.data, { label, collapsed, foldHeight })
            }
            return node
          }
          // 节点已被删除：用引用表里保留的原始对象复活，保留它的业务内容。
          const original = nodeReferences.get(saved.id as string)
          const data = JSON.parse(JSON.stringify(original?.data ?? saved.data ?? {}))
          if (saved.data) {
            const { label, collapsed, foldHeight } = saved.data as { label?: string; collapsed?: boolean; foldHeight?: number }
            Object.assign(data, { label, collapsed, foldHeight })
          }
          // emit 是函数，JSON 深拷贝会丢；复活后重新挂上，否则节点按钮点了没反应。
          if (original) data.emit = (original.data as { emit?: unknown }).emit
          const restored = { ...saved, data } as unknown as Node
          Reflect.deleteProperty(restored, 'initialized')
          return restored
        }),
      )
      flow.setEdges(
        snapshot.edges.map((saved) => {
          const edge = flow.findEdge(saved.id as string)
          if (edge) {
            restoreFields(edge, saved, EDGE_RUNTIME)
            return edge
          }
          const original = edgeReferences.get(saved.id as string)
          return {
            ...saved,
            data: JSON.parse(JSON.stringify(original?.data ?? saved.data ?? {})),
          } as Edge
        }),
      )
      if (inputChange) restoreInputReferences(inputChange, undo)
      await nextTick()
      if (currentRevision !== revision) return
      snapshots.value[index] = { ...capture(), inputReferenceChange: target.inputReferenceChange }
      cursor.value = index
    } finally {
      if (currentRevision === revision) {
        applying.value = false
        commit()
      }
    }
  }

  async function undo() {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    commit()
    if (canUndo.value) await restore(cursor.value - 1)
  }

  async function redo() {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    commit()
    if (canRedo.value) await restore(cursor.value + 1)
  }

  /**
   * 把一次用户动作包成单个历史步。
   *
   * 抛错时也必须把 grouping 退回去，否则整个画布的历史从此冻结
   * （用户再操作都记不进去了，Ctrl+Z 一直没反应）。
   */
  async function batch(action: () => Promise<void> | void) {
    if (!binding() || applying.value) throw new Error('画布尚未就绪')
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    commit()
    const currentRevision = revision
    grouping.value++
    try {
      await action()
    } finally {
      await nextTick()
      if (currentRevision === revision) {
        grouping.value--
        commit()
      }
    }
  }

  // 拖拽整段算一步：按下时关闸，松手后提交。
  flow.onNodeDragStart(() => {
    if (!binding() || applying.value || dragging) return
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
    commit()
    dragging = true
    grouping.value++
  })
  flow.onNodeDragStop(async () => {
    if (!dragging) return
    const currentRevision = revision
    dragging = false
    await nextTick()
    if (currentRevision !== revision) return
    grouping.value = Math.max(0, grouping.value - 1)
    commit()
  })

  watch(
    binding,
    (value) => {
      revision++
      if (timer) {
        clearTimeout(timer)
        timer = null
      }
      snapshots.value = []
      cursor.value = -1
      nodeReferences.clear()
      edgeReferences.clear()
      applying.value = false
      grouping.value = 0
      dragging = false
      if (value) commit()
    },
    { immediate: true, flush: 'sync' },
  )

  onScopeDispose(() => {
    revision++
    if (timer) clearTimeout(timer)
  })

  /** 引用表里的历史节点：复制/恢复时要用它们的完整内容。 */
  const getRetainedNodes = (): Node[] => [...nodeReferences.values(), ...flow.getNodes.value]

  return { canUndo, canRedo, record, commit, undo, redo, batch, changeInputReferences, getRetainedNodes }
}
