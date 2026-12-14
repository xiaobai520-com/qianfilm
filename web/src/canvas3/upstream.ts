/**
 * 上游接入读取：按**边**查源节点，而不是读 `data.outputs[in]`。
 *
 * ## 为什么必须有这个文件
 *
 * 之前几个节点（3D 导演台、白模预演、拉片分析）都写：
 *
 *     const out = props.data.outputs?.in
 *
 * 但画布**从来不写** `outputs.in` —— `CanvasView.setOutput()` 只写节点自己的
 * 产物槽（`text` / `image` / `video` / `audio`）。上游产物存在**源节点**的
 * `data.outputs[源handleId]` 里，中间靠一条 edge 连着。
 *
 * 所以 `outputs.in` 永远是 undefined，直接导致：
 *   - 「照视频搭场景」按钮永远不出现（canBuildFromMedia 恒 false）
 *   - 拉片节点看不到上游视频
 *   - 白模预演取不到上游剧本
 *
 * 正确做法：拿本节点 id → 找 `edge.target === id` 的入边 → 读 `edge.source`
 * 节点的 `data.outputs[edge.sourceHandle]`。
 *
 * ## 为什么必须 `useVueFlow()` 在 setup 顶层调
 *
 * `useVueFlow()` 内部是 `inject(VueFlow)`。inject 只在 setup 期间有效；
 * 放进 `computed()` 的 getter 里（求值发生在渲染期）会**拿不到实例**，
 * 于是它按 `storage.getId()` 新建一个空 store —— 那个 store 里没有节点也没有边，
 * 表现就是「明明连着，却读不到上游」，而且**不报任何错**（踩过）。
 *
 * 所以这里一律导出**函数**，由节点组件在 setup 顶层调用一次。
 */
import { computed, type ComputedRef } from 'vue'
import { useVueFlow, type Edge, type NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fieldsToOutputs, shapeOf } from '@/canvas3/backend'
import { isNodeOutput, type NodeDataType, type NodeOutput } from '@/canvas3/dataType'
import { sourceHandles } from '@/canvas3/nodes'

/** 一条入边带来的上游产物。 */
export interface UpstreamItem {
  edgeId: string
  /** 源节点 id */
  source: string
  /** 源端口 id（bare，如 `image` / `video` / `text`） */
  sourceHandle: string
  /** 源节点显示名，给 UI 用 */
  label: string
  /** 上游产物类型 */
  dataType: NodeDataType
  /** 媒体地址；文本产物这里是空串 */
  url: string
  /** 文本产物内容；媒体产物这里是空串 */
  text: string
}

/** 媒体产物读取结果。 */
export interface UpstreamMedia {
  source: string
  label: string
  kind: 'VIDEO' | 'IMAGE' | 'AUDIO'
  url: string
}

/** bare 端口名：`in-image` / `out-image` → `image`。老数据两种写法都有。 */
export function barePort(port: string | undefined | null): string {
  if (!port) return ''
  return port.replace(/^(in|out)-/, '')
}

/** 从 flow 里收集连到某节点某端口的入边产物（纯函数，不依赖 inject）。 */
type SourceNode = { id: string; type?: string; data: FlowNodeData }

function outputPort(edge: Edge, node: SourceNode) {
  return barePort(edge.sourceHandle) || sourceHandles(node.type)[0]?.id || ''
}

export function connectedOutput(
  edges: readonly Edge[], findNode: (id: string) => SourceNode | undefined,
  node: SourceNode, port: string, seen = new Set<string>(),
): NodeOutput | undefined {
  if (seen.has(node.id)) return undefined
  const output = node.data.outputs?.[port] ?? fieldsToOutputs({ kind: shapeOf(node.type || '').kind, data: node.data })[port]
  const isSwitch = node.type === 'remote-videoSwitchNode' && port === 'video'
  const isStyle = node.type === 'remote-styleNode' && port === 'image' && !isNodeOutput(output)
  if (!isSwitch && !isStyle) return output

  const candidates = edges.filter((edge) => {
    if (edge.target !== node.id) return false
    const source = findNode(edge.source)
    return source != null && outputPort(edge, source) === port
  })
  const selected = candidates.find((edge) => isSwitch && edge.source === node.data.selectedVideoSource) ?? candidates[0]
  const source = selected && findNode(selected.source)
  if (!source) return undefined
  seen.add(node.id)
  return connectedOutput(edges, findNode, source, port, seen)
}

function collect(
  edges: readonly Edge[], findNode: (id: string) => SourceNode | undefined,
  selfId: string,
  handleId?: string,
): UpstreamItem[] {
  const want = barePort(handleId)
  const items: UpstreamItem[] = []

  for (const edge of edges) {
    if (String(edge.target) !== selfId) continue
    if (want && barePort(edge.targetHandle || 'in') !== want) continue

    const src = findNode(edge.source)
    if (!src) continue

    const handle = outputPort(edge, src)
    const output = connectedOutput(edges, findNode, src, handle)
    const raw = isNodeOutput(output) ? output : undefined
    const dataType = raw?.dataType ?? sourceHandles(src.type).find((port) => port.id === handle)?.dataType
    if (typeof dataType !== 'string') continue
    items.push({
      edgeId: edge.id,
      source: String(edge.source),
      sourceHandle: handle,
      label: String(src.data.label || handle),
      dataType,
      url: raw && typeof raw.value === 'object' ? raw.value.url : '',
      text: raw?.dataType === 'STRING' ? raw.value : '',
    })
  }
  return items
}

export function useUpstreamItems(nodeId: string, handleId = 'in'): ComputedRef<UpstreamItem[]> {
  const flow = useVueFlow()
  return computed(() => collect(flow.getEdges.value, flow.findNode, nodeId, handleId))
}

/** 「没有上游」的常量：让模板里的判断不用处理 undefined 边界。 */
const NO_MEDIA: UpstreamMedia | undefined = undefined

/**
 * 上游媒体产物（VIDEO 优先，其次 IMAGE，再其次 AUDIO）。
 *
 * 必须在 setup 顶层调用。
 */
export function useUpstreamMedia(
  props: NodeProps<FlowNodeData>,
  handleId = 'in',
  kinds: readonly UpstreamMedia['kind'][] = ['VIDEO', 'IMAGE', 'AUDIO'],
): ComputedRef<UpstreamMedia | undefined> {
  const upstream = useUpstreamItems(props.id, handleId)
  return computed<UpstreamMedia | undefined>(() => {
    // VIDEO 优先：用户说的「合成好的总视频接过来」就是这条
    for (const kind of kinds) {
      for (const item of upstream.value) {
        if (item.dataType !== kind || !item.url) continue
        return { source: item.source, label: item.label, kind, url: item.url }
      }
    }
    return NO_MEDIA
  })
}

/** 上游第一条非空文本。必须在 setup 顶层调用。 */
export function useUpstreamText(
  props: NodeProps<FlowNodeData>,
  handleId = 'in',
): ComputedRef<string> {
  const upstream = useUpstreamItems(props.id, handleId)
  return computed(() => {
    for (const item of upstream.value) {
      if (item.dataType !== 'STRING') continue
      if (item.text.trim()) return item.text
    }
    return ''
  })
}

/**
 * 上游接了几段视频。必须在 setup 顶层调用。
 *
 * 视频节点要用它决定「时长 / 比例」这两个下拉到底算不算数：接了参考视频之后，
 * 服务商会把任务判成「视频编辑」，输出比例和时长**跟随输入视频**，用户在这两个
 * 下拉里选什么都会被后端强制覆写成 `adaptive` / `-1`（实测 2026-11-26，报
 * `InvalidParameter.TaskTypeConstraint`）。界面上不说明的话，就是「我选了 5 秒，
 * 出来却是 4.7 秒」这种无从解释的现象。
 */
export function useUpstreamVideoCount(
  props: NodeProps<FlowNodeData>,
  handleId = 'in',
): ComputedRef<number> {
  const upstream = useUpstreamItems(props.id, handleId)
  return computed(() => upstream.value.filter((it) => it.dataType === 'VIDEO' && it.url).length)
}
