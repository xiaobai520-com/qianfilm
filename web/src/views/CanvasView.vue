<!--
  画布 v3 —— 按 Toonflow 的节点体系 1:1 复刻（cankao/Toonflow-app）。

  和 v2 的根本差别：**不再有「8 个 kind 对应 8 张卡片」的硬编码**。
  v2 虽然换了 vue-flow 底座，但节点种类仍然是旧那套 text/image/imageEdit/video/
  audio/storyboard/cover/merge，端口靠 kind 白名单判断 —— 用户要的不是这个。

  v3 的节点体系完全照搬参考项目：
    10 类节点（文本 / 图片 / 视频 / 音频 / 三种生成 / 逐帧拉片 / 3D 导演台 / 白模预演）
    + 分组框。端口按**数据类型**（STRING / IMAGE / VIDEO / AUDIO …）连，
    与节点种类无关，所以「图片 → 视频」这条规则对任何能出图的节点都成立。

  旧体系只保留一样东西：**积分计费与执行链**。
  画布保存、报价确认、入队、SSE 状态写回全部沿用旧实现（后端一个接口都没动），
  节点落库时通过 `canvas3/backend.ts` 映射成后端认识的 kind
  （素材节点带 readonly、工具节点记成 tool，都不产生生成任务）。

  分层：
    canvas3/adapter.ts   后端 ⇄ vue-flow（坐标 / 分组 / 产物双写）
    canvas3/nodes.ts     节点注册表（类型、图标、端口、默认尺寸）
    canvas3/dataType.ts  端口类型与兼容判断
    canvas3/backend.ts   类型 ⇄ kind、产物 ⇄ 后端字段
    canvas3/history.ts   撤销重做（只快照结构）
    canvas3/arrange.ts   自动整理（dagre）
    canvas3/selection.ts 分组归属
    components/canvas3/* 节点与画布 UI
-->
<script setup lang="ts">
import { computed, markRaw, nextTick, onBeforeUnmount, onMounted, provide, reactive, ref, watch } from 'vue'
import { onBeforeRouteLeave, useRoute, useRouter } from 'vue-router'
import {
  ConnectionMode,
  PanOnScrollMode,
  SelectionMode,
  VueFlow,
  useVueFlow,
  type Connection,
  type Edge,
  type EdgeMouseEvent,
  type GraphNode,
  type NodeTypesObject,
  type XYPosition,
} from '@vue-flow/core'
import { Background } from '@vue-flow/background'
import { MiniMap } from '@vue-flow/minimap'

import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'
import '@vue-flow/minimap/dist/style.css'
import '@/canvas3/canvas3.css'

import { toast } from '@/composables/toast'
import { onJobEvent, waitJob } from '@/composables/useJobEvents'
import http, { ApiClientError } from '@/api/http'
import { cancelJob, getJob, listJobsPage, uploadMedia, type JobInfo } from '@/api/workspace'
import { billingApi } from '@/api/billing'
import { confirmQuote } from '@/composables/billingDialogs'
import { confirmDialog } from '@/composables/confirm'
import { restoreCanvasMedia, runCanvasNodes, saveCanvas } from '@/api/canvas'
import { lookupCanvasPublication, publishCanvas, setVisibility, type GalleryWork } from '@/api/gallery'
import { useProjectStore } from '@/stores/project'
import { useAuthStore } from '@/stores/auth'
import type { Canvas, CanvasNode, Project } from '@/types'
import { canvasVideoModel, loadStudioConfig, speechVoices } from '@/config/studio'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { videoDurationBounds } from '@/utils/shot-core'
import { readStoryFile } from '@/utils/document-import'
import { t } from '@/i18n'

import {
  edgesToFlow,
  emptyData,
  fromFlow,
  groupDefaultSize,
  toFlow,
  type FlowNode,
  type FlowNodeData,
  type FlowNodeEmit,
} from '@/canvas3/adapter'
import { GROUP_TYPE } from '@/canvas3/selection'
import { useCanvasHistory } from '@/canvas3/history'
import { APP_CANVAS_BACK, isAppCanvas, loadAppCanvasBridge, reportAppCanvasExit } from '@/canvas3/appCanvas'
import { arrangeCanvas, arrangeSelection } from '@/canvas3/arrange'
import {
  GROUP_MAX_H,
  GROUP_MAX_W,
  finishGroupDrag,
  fitGroupBounds,
  getSelectionRoots,
  getSelectionTree,
  isGroupNode,
} from '@/canvas3/selection'
import { NODE_DEFS, NODE_ORDER, defOf, isGenerative, sourceHandles, targetHandles, type NodeType } from '@/canvas3/nodes'
import { isNodeOutput, isTypeCompatible, type NodeHandle, type NodeOutputs } from '@/canvas3/dataType'
import { outputsToFields, shapeOf } from '@/canvas3/backend'
import { connectedOutput } from '@/canvas3/upstream'
import { timelineWorkspaceKey } from '@/canvas3/timelineWorkspace'
import { anglePrompt, type ImageAngleRequest } from '@/canvas3/imageAngles'
import { shotPrompt, type CanvasShot, type StoryboardVideoMode } from '@/canvas3/storyboard'
import NodeRenderer from '@/components/canvas3/NodeRenderer.vue'
import CanvasEdge from '@/components/canvas3/CanvasEdge.vue'
import CanvasControls3 from '@/components/canvas3/CanvasControls3.vue'
import CanvasSidebar from '@/components/canvas3/CanvasSidebar.vue'
import type { CanvasPublicationFile, CanvasPublicationSlot, CanvasSidebarMedia, CanvasSidebarPanel } from '@/components/canvas3/sidebarTypes'
import SelectionToolbar3 from '@/components/canvas3/SelectionToolbar3.vue'
import CanvasHints3 from '@/components/canvas3/CanvasHints3.vue'
import CanvasAiChat from '@/components/canvas3/CanvasAiChat.vue'
import { layoutPlan, validateAiVisualPlan, validateAiVoicePlan, type AiCanvasExecutionMode, type AiCanvasPlan, type AiCanvasModels } from '@/canvas3/aiChat'
import CanvasMenu3, { type MenuMode } from '@/components/canvas3/CanvasMenu3.vue'
import CanvasMenuBar3 from '@/components/canvas3/CanvasMenuBar3.vue'
import CanvasEmpty3 from '@/components/canvas3/CanvasEmpty3.vue'
import SelectionHandle3 from '@/components/canvas3/SelectionHandle3.vue'
import CnIcon from '@/components/canvas3/CnIcon.vue'
import ImageGridSplitDialog from '@/components/canvas3/ImageGridSplitDialog.vue'

const route = useRoute()
const appCanvas = ref(isAppCanvas())
const router = useRouter()
const store = useProjectStore()

const project = ref<Project | null>(null)
const gridSplit = ref<{ nodeId: string; source: string }>()
const timelineChatTarget = ref<HTMLElement>()
const timelineRequest = ref('')
provide(timelineWorkspaceKey, { request: timelineRequest, chatTarget: timelineChatTarget, openChat: openTimelineChat })
/** 画布根节点：浮层定位、右键菜单居中都用它量可视区 */
const shellEl = ref<HTMLElement | null>(null)
const ready = ref(false)
const dragging = ref(false)

const restoringMedia = ref('')
const readonly = computed(() => !!project.value?.archived)

// ---------- vue-flow 实例 ----------

/**
 * 固定 id：`useVueFlow()` 在 setup 里不带 id 会「新建一个 store」，
 * 而 `<VueFlow>` 挂载时也按自己的 id 建/取 store。两边不一致就会出现
 * 「hook 里 getNodes 永远是空数组」这种鬼问题。写死常量，两边读同一个。
 */
const canvasId = String(route.params.id || '')
const FLOW_ID = `qianfilm-canvas3-${canvasId}`
const GRID_GAP = 20
const SNAP_GRID: [number, number] = [GRID_GAP, GRID_GAP]

const flow = useVueFlow(FLOW_ID)
const {
  getNodes,
  getEdges,
  setNodes,
  setEdges,
  addEdges,
  removeEdges,
  removeNodes,
  findNode,
  addSelectedNodes,
  removeSelectedElements,
  nodesSelectionActive,
  updateNode,
  updateNodeInternals,
  fitView,
  zoomIn,
  zoomOut,
  zoomTo,
  screenToFlowCoordinate,
  setCenter,
  viewport,
  dimensions,
} = flow

/**
 * 节点/边组件表必须 markRaw。
 *
 * vue-flow 会把这两张表存进自己的响应式 store，不 markRaw 时 Vue 会给组件对象
 * 套一层 Proxy，于是每条边、每个节点都报「Vue received a Component that was
 * made a reactive object」—— 几十条边的画布会刷出上百条告警。
 *
 * 这里把**每个节点类型都映射到同一个 NodeRenderer**：vue-flow 按 `node.type`
 * 查表，而 adapter 写进 node.type 的是 `remote-textNode` 这种真实类型
 * （分组是 canvasGroup），所以必须逐个登记，否则查不到就渲染成默认空节点 ——
 * 表现为「画布上的节点全变成白方块」，而且不报错。
 * 真正的组件派发在 NodeRenderer 里按 type 做，加节点只改那一个文件。
 */
const renderer = markRaw(NodeRenderer) as unknown as NodeTypesObject[string]
const nodeTypes: NodeTypesObject = Object.fromEntries(
  Object.keys(NODE_DEFS).map((type) => [type, renderer]),
) as NodeTypesObject

const edgeTypes = { 'qi-edge': markRaw(CanvasEdge) }

// ---------- 画布状态 ----------

const saveState = ref<'saved' | 'pending' | 'saving' | 'error'>('saved')
const dirtyFlag = ref(false)
const busy = ref(false)
const snap = ref(true)
const showMap = ref(false)
const showEdges = ref(true)
const handMode = ref(false)

/** 绑定画布 id：历史只在「同一个画布」内有效，切项目要清空。 */
const history = useCanvasHistory(flow, () => (ready.value ? canvasId : ''))

// ---------- 加载 ----------

const board = computed(() => ({
  nodes: project.value?.canvas?.nodes || [],
  edges: project.value?.canvas?.edges || [],
}))

function nodeById(id: string): CanvasNode | undefined {
  return board.value.nodes.find((n) => n.id === id)
}

/**
 * 节点事件桥：把节点组件里的按钮点击接回页面逻辑。
 *
 * 为什么不是 emits：节点组件由 vue-flow 通过 `nodeTypes` 表动态渲染，
 * 模板里根本没有 `<TextNode @run="…">` 的位置，父组件无法监听；
 * vue-flow 的 `events` 选项只认它自己声明的那几个事件。
 * 唯一不 patch 第三方包的办法就是把回调塞进节点的 `data` 里，组件端 `fireNode()` 调用。
 *
 * `data.emit` 不能进 JSON：`fromFlow()` 会显式剥掉它，所以不会污染保存数据。
 */
function bridgeFor(id: string): FlowNodeEmit {
  return {
    run: (nodeId) => runOne(nodeId),
    remove: (nodeId) => removeNode(nodeId),
    duplicate: (nodeId) => duplicateNode(nodeId),
    open: (_nodeId, url) => {
      showPreview(url)
    },
    dirty: () => touch(),
    ungroup: (nodeId) => {
      const node = findNode(nodeId) as GraphNode | undefined
      if (!node) return
      addSelectedNodes([node])
      ungroupSelected()
    },
    toggleFold: (nodeId) => toggleFold(nodeId),
    history: () => history.record(),
    disconnectInputs: (nodeId, edgeIds, updateReferences) => {
      if (!ready.value || readonly.value || restoringMedia.value || nodeInFlight(nodeId)) return false
      const incoming = getEdges.value.filter((edge) => edge.target === nodeId && edgeIds.has(edge.id) && edge.deletable !== false)
      if (incoming.length !== edgeIds.size) return false
      return history.changeInputReferences(nodeId, () => {
        updateReferences()
        removeEdges(incoming)
        touch()
      })
    },
    agent: (nodeId, label) => void openAgentForNode(nodeId, label),
    editImage: async (nodeId, prompt) => {
      try {
        return await createImageEditNode(nodeId, prompt, {})
      } catch (error) {
        toast(error instanceof Error ? error.message : t('提交失败'), true)
        return false
      }
    },
    splitImage: (nodeId, source) => {
      if (!readonly.value && source) gridSplit.value = { nodeId, source }
    },
    angleImage: (nodeId, request) => createImageEditNode(nodeId, anglePrompt(request.settings), { angle: request }),
    cancel: (nodeId) => void cancelNode(nodeId),
    placeStoryboard,
    runStoryboard,
    recognizeTimelineSubtitles: (id) => void runNodes([id], false, true),
    generateTimelineDubbing,
    addTimelineMedia: (id, item, addClip) => void addTimelineMedia(id, item, addClip),
    connectTimelineMedia,
    pickTimelineMedia: (id, kind, from, addClip) => {
      closeAiChat(false)
      closeMenu()
      timelinePicker.value = { id, kind, from, addClip }
      sidePanel.value = from === 'library' ? 'library' : null
      if (from === 'canvas') toast(t(kind === 'video' ? '请点击画布中的视频节点' : '请点击画布中的音频节点'))
    },
    splitClip,
    setOutput: (nodeId, handleId, output) => setOutput(nodeId, handleId, output),
    openTool: (nodeId, tool) => void openTool(nodeId, tool),
    placeImages: (nodeId, items, signal, onNode) =>
      placeImageFiles(nodeId, items as Array<{ file: File; label: string }>, signal, onNode),
    placeVideos: (nodeId, items, signal, onNode) =>
      placeVideoFiles(nodeId, items as Array<{ file: File; label: string }>, signal, onNode),
    placeAudios: (nodeId, items, signal, onNode) =>
      placeAudioFiles(nodeId, items as Array<{ file: File; label: string }>, signal, onNode),
    placeSeparatedMedia,
    placeImageUrls: (nodeId, items) => {
      void placeImageUrlsFromVideo(
        nodeId,
        items as Array<{ url: string; label: string; width?: number; height?: number }>,
      ).catch((err) => {
        toast(err instanceof Error ? err.message : t('截帧铺到画布失败'), true)
      })
    },
  }
}

/** 把事件桥写进每个节点的 data（保持引用稳定，避免每次渲染都换函数对象）。 */
function attachBridge(nodes: FlowNode[]): FlowNode[] {
  return nodes.map<FlowNode>((node) => ({
    ...node,
    data: { ...(node.data as FlowNodeData), canvasReadonly: readonly.value, emit: bridgeFor(node.id) },
  }))
}

/** 唯一的新增/替换节点入口：顺手补上事件桥（漏了就按钮点了没反应，且不报错）。 */
function applyNodes(nodes: FlowNode[]) {
  setNodes(attachBridge(nodes))
}

/** 后端节点 → vue-flow。父节点优先排序在 adapter 里做，这里只管灌进去。 */
function applyCanvas(canvas: Canvas | null | undefined) {
  const nodes = toFlowSorted(canvas)
  applyNodes(nodes)
  setEdges(edgesToFlow(canvas))
  void nextTick(() => {
    updateNodeInternals(nodes.map((n) => n.id))
  })
}

/** 分组框贴合内容后再进画布：老数据里的框可能比内容大一圈。 */
function toFlowSorted(canvas: Canvas | null | undefined): FlowNode[] {
  return toFlow(canvas)
}

/** 把 vue-flow 当前状态写回后端结构（白名单转换，运行时字段不落库）。 */
function snapshotCanvas(): Canvas {
  const vp = viewport.value
  return fromFlow(getNodes.value as FlowNode[], getEdges.value, { x: vp.x, y: vp.y, zoom: vp.zoom })
}

onMounted(async () => {
  window.addEventListener(APP_CANVAS_BACK, onAppCanvasBack)
  document.addEventListener('UniAppJSBridgeReady', detectAppCanvas)
  window.addEventListener('load', detectAppCanvas)
  detectAppCanvas()
  // 模型清单自己拉一次，不依赖路由守卫那一枪（它可能在后端刚起时失败）。
  void loadStudioConfig(useAuthStore().user?.id)
  stopJobs = onJobEvent(onJobPush)
  let opened: Project
  try {
    opened = await fetchCanvasProject()
  } catch {
    if (disposed) return
    toast(t('项目不存在'), true)
    await router.replace('/projects')
    return
  }
  if (disposed) return
  project.value = opened
  store.current = opened
  // 只有画布模式的项目有画布图。整剧 / 逐集项目直接改 URL 进来会得到一张永远空白的画布。
  if (project.value.creationMode !== 'canvas') {
    toast(t('这个项目不是画布模式，已打开创作工作台'), true)
    await router.replace({ name: 'project', params: { id: project.value.id } })
    return
  }

  applyCanvas(project.value.canvas)

  const vp = project.value.canvas?.viewport
  if (vp && vp.zoom > 0) {
    // 还原视角：setViewport 比 fitView 更忠实（用户上次看到哪儿就回到哪儿）。
    await nextTick()
    void flow.setViewport({ x: vp.x, y: vp.y, zoom: Math.min(2, Math.max(0.25, vp.zoom)) })
  } else {
    await nextTick()
    void fitView({ padding: 0.18, duration: 0 })
  }

  if (disposed) return
  savedCanvasContent = canvasContentKey(snapshotCanvas())
  ready.value = true
  const timeline = route.query.timeline
  if (typeof timeline === 'string' && opened.canvas?.nodes.some(node => node.id === timeline && node.data?.tn === 'remote-videoTimelineNode')) {
    await nextTick()
    if (disposed) return
    timelineRequest.value = timeline
  }
  resetStaleRunning()
  for (const job of earlyPushes.values()) applyJob(job)
  void restoreRunningJob()
  window.addEventListener('keydown', onKeydown)
  window.addEventListener('keyup', onKeyup)
  window.addEventListener('blur', onBlur)
})

let stopJobs: (() => void) | null = null
let disposed = false

async function fetchCanvasProject() {
  // A canvas can be reopened while a background job just finished. Avoid any
  // intermediate cache returning the pre-generation body.
  const { data } = await http.get<Project>(`/projects/${encodeURIComponent(canvasId)}`, {
    params: { _t: Date.now() },
    headers: { 'Cache-Control': 'no-cache', Pragma: 'no-cache' },
  })
  return data
}

async function placeGridTiles(items: Array<{ file: File; label: string }>, signal: AbortSignal) {
  const selection = gridSplit.value
  if (!selection || readonly.value || disposed) throw new Error(t('画布当前不可编辑'))
  await placeImageFiles(selection.nodeId, items, signal, undefined, true)
  await persist()
}

onBeforeUnmount(() => {
  disposed = true
  window.removeEventListener(APP_CANVAS_BACK, onAppCanvasBack)
  document.removeEventListener('UniAppJSBridgeReady', detectAppCanvas)
  window.removeEventListener('load', detectAppCanvas)
  window.removeEventListener('keydown', onKeydown)
  window.removeEventListener('keyup', onKeyup)
  window.removeEventListener('blur', onBlur)
  if (saveTimer) clearTimeout(saveTimer)
  clearPortDrag()
  stopJobs?.()
  stopJobs = null
  for (const timer of jobProbeTimers.values()) clearTimeout(timer)
  for (const timer of resultRetryTimers.values()) clearTimeout(timer)
  if (partialResultsRetry) clearTimeout(partialResultsRetry)
})

/** 本地残留的「生成中」清掉：真进度全部由 SSE 重画，留着会永远转圈。 */
function resetStaleRunning() {
  for (const node of getNodes.value) {
    const runtime = (node.data as FlowNodeData).runtime
    if (runtime?.status === 'queued' || runtime?.status === 'running') {
      ;(node.data as FlowNodeData).runtime = { ...runtime, status: 'idle', jobId: undefined }
    }
  }
}

// ---------- 产物写回 ----------

/**
 * 写入某个端口的产物。
 *
 * 必须**双写**：Toonflow 的节点读 `data.outputs[port]`，后端 worker 只认
 * `data.text / imageUrl / videoUrl / audioUrl`（见 server/internal/worker/finish.go）。
 * 少写一边，就会出现「节点显示有图、后端说没有」或者反过来。
 */
function setOutput(nodeId: string, handleId: string, output: NodeOutputs[string]) {
  if (readonly.value || restoringMedia.value) return
  const node = findNode(nodeId) as GraphNode | undefined
  if (!node) return
  const data = node.data as FlowNodeData
  const outputs: NodeOutputs = { ...(data.outputs || {}) }
  const removedType = output ? undefined : outputs[handleId]?.dataType
  const removedMedia = removedType === 'IMAGE' || removedType === 'MASK' || removedType === 'VIDEO'
  if (removedMedia && dirtyFlag.value) {
    void saveBeforeRemovingMedia().then((saved) => {
      if (saved && !disposed && !restoringMedia.value && findNode(nodeId) === node &&
          node.data.outputs?.[handleId] === outputs[handleId]) {
        setOutput(nodeId, handleId, output)
      }
    })
    return
  }
  if (output) outputs[handleId] = output
  else {
    for (const key of Object.keys(outputsToFields({ [handleId]: outputs[handleId] }))) {
      delete (data as Record<string, unknown>)[key]
    }
    delete outputs[handleId]
  }
  ;(data as Record<string, unknown>).outputs = outputs
  Object.assign(data, outputsToFields({ [handleId]: output }))
  touch()
  if (removedMedia) void persist()
}

// ---------- 保存 ----------

let saveTimer: ReturnType<typeof setTimeout> | null = null
let saveInFlight: Promise<void> | null = null
let editVersion = 0
let savedCanvasContent = ''

// 视口随下一次真实编辑保存，单独平移或缩放不新增项目修订。
function canvasContentKey({ nodes, edges }: Canvas) {
  return JSON.stringify({ nodes, edges })
}

function touch() {
  if (!ready.value || disposed || readonly.value) return
  editVersion++
  dirtyFlag.value = true
  saveState.value = 'pending'
  history.record()
  if (saveTimer) clearTimeout(saveTimer)
  // 1.5s 防抖：拖动节点时不会每帧都发请求。
  saveTimer = setTimeout(() => {
    saveTimer = null
    void persist()
  }, 1500)
}

async function changeHistory(redo: boolean) {
  if (readonly.value || restoringMedia.value) return
  try {
    if (redo) await history.redo()
    else await history.undo()
    touch()
  } catch (error) {
    toast(error instanceof Error ? error.message : t('画布已发生变化，请重试'), true)
  }
}

onBeforeRouteLeave(async () => {
  await persist()
})

async function persist() {
  while (saveInFlight) await saveInFlight
  const p = project.value
  if (disposed || !p || readonly.value || restoringMedia.value || !dirtyFlag.value) return
  if (saveTimer) {
    clearTimeout(saveTimer)
    saveTimer = null
  }
  saveInFlight = persistCanvas(p)
  try {
    await saveInFlight
  } finally {
    saveInFlight = null
  }
}

async function persistCanvas(p: Project, retryRevision = true) {
  const version = editVersion
  try {
    const payload = snapshotCanvas()
    const content = canvasContentKey(payload)
    if (content === savedCanvasContent) {
      dirtyFlag.value = false
      saveState.value = 'saved'
      return
    }
    saveState.value = 'saving'
    const saved = await saveCanvas(p.id, p.revision, payload)
    if (disposed) return
    const newerProject = saved.revision < (project.value?.revision ?? 0)
    if (!newerProject) {
      project.value = saved
      store.current = saved
    }
    // 上传后还可以继续连线，旧快照保存完成时不能把这批新修改标为已保存。
    dirtyFlag.value = version !== editVersion
    savedCanvasContent = newerProject && !dirtyFlag.value ? canvasContentKey(snapshotCanvas()) : content
    saveState.value = dirtyFlag.value ? 'pending' : 'saved'
  } catch (err) {
    if (disposed) return
    saveState.value = 'error'
    let msg = err instanceof Error ? err.message : '保存失败'
    // 版本冲突：拉最新项目，把服务端写入的产出并回来，再按新版本存一次。
    if (retryRevision && /已更新|版本|revision/i.test(msg)) {
      try {
        await refreshCanvasResults(true)
        if (!disposed && project.value) {
          dirtyFlag.value = true
          saveState.value = 'pending'
          await persistCanvas(project.value, false)
          return
        }
      } catch (error) {
        if (error instanceof Error) msg = error.message
      }
    }
    toast(msg, true)
  }
}

/**
 * 把服务端节点上的产出合并进本地节点。
 *
 * 只搬运行结果相关字段，不碰用户正在编辑的 prompt/名称/坐标 ——
 * 任务跑完项目版本会变，整份覆盖会把用户这期间敲的字一起冲掉。
 */
function mergeServerResults(fresh: Project) {
  const remote = new Map<string, CanvasNode>()
  for (const n of fresh.canvas?.nodes || []) remote.set(n.id, n)
  const previous = new Map(project.value?.canvas?.nodes.map((node) => [node.id, node.data]) || [])
  for (const node of getNodes.value) {
    const r = remote.get(node.id)
    if (!r?.data || !isRunnable(node.id)) continue
    const data = node.data as FlowNodeData
    const next = r.data as Record<string, unknown>
    const before = previous.get(node.id)
    // 产物：后端字段 → 前端 outputs（后端只写 imageUrl 这类）
    const outputs: NodeOutputs = { ...(data.outputs || {}) }
    const fill = (port: string, dataType: 'IMAGE' | 'VIDEO' | 'AUDIO', key: string, mimeType: string) => {
      if (before?.[key] === next[key]) return
      const url = typeof next[key] === 'string' ? (next[key] as string) : ''
      if (!url) return
      const current = outputs[port]
      const currentUrl = current && current.dataType !== 'STRING' ? String((current.value as { url?: string }).url || '') : ''
      if (currentUrl === url) return
      outputs[port] = { dataType, value: { url, mimeType } } as NodeOutputs[string]
    }
    fill('image', 'IMAGE', 'imageUrl', 'image/png')
    fill('video', 'VIDEO', 'videoUrl', 'video/mp4')
    fill('audio', 'AUDIO', 'audioUrl', 'audio/mpeg')
    if (node.type === 'remote-videoTimelineNode' && Array.isArray(next.timelineSubtitles) &&
        JSON.stringify(before?.timelineSubtitles) !== JSON.stringify(next.timelineSubtitles)) {
      data.timelineSubtitles = next.timelineSubtitles as FlowNodeData['timelineSubtitles']
    }
    if (before?.text !== next.text && typeof next.text === 'string' && next.text) {
      const current = outputs.text
      const currentText = current && current.dataType === 'STRING' ? current.value : ''
      if (currentText !== next.text) outputs.text = { dataType: 'STRING', value: next.text }
    }
    if (node.type === 'remote-shotBreakdownNode' && Array.isArray(next.shots) &&
        JSON.stringify(before?.shots) !== JSON.stringify(next.shots)) {
      data.shots = next.shots as CanvasShot[]
    }
    ;(data as Record<string, unknown>).outputs = outputs
  }
}

// ---------- 运行 ----------

const activeCanvasJobs = ref(new Set<string>())
const running = computed(() => activeCanvasJobs.value.size > 0)

function nodeInFlight(id: string) {
  const status = (findNode(id)?.data as FlowNodeData | undefined)?.runtime?.status
  return status === 'queued' || status === 'running' || status === 'cancelling'
}

/** 某个节点能不能跑：工具节点（拉片/导演台/白模）和素材节点不产生生成任务。 */
function isRunnable(id: string): boolean {
  const node = findNode(id) as GraphNode | undefined
  if (!node) return false
  const type = String(node.type || '')
  if (!isGenerative(type)) return false
  return !shapeOf(type).readonly
}

function runtimeOf(id: string): NonNullable<FlowNodeData['runtime']> | null {
  const node = findNode(id)
  if (!node) return null
  const data = node.data as FlowNodeData
  if (!data.runtime) data.runtime = {}
  return data.runtime
}

/**
 * 取消某个节点正在跑的任务。
 *
 * 画布一次提交可能把多个节点放进同一个后台任务，此时取消任一节点都会停整批 ——
 * 所以先确认，避免用户以为只停这一张卡。
 */
async function cancelNode(nodeId: string) {
  const p = project.value
  if (!p) return
  const runtime = runtimeOf(nodeId)
  if (!runtime || (runtime.status !== 'queued' && runtime.status !== 'running')) return
  if (runtime.cancelable === false) {
    toast(t('任务已提交到上游服务商，无法取消'), true)
    return
  }
  const jobId = runtime.jobId
  if (!jobId) {
    toast(t('没有找到这个节点对应的任务'), true)
    return
  }
  let job = earlyPushes.get(jobId)
  if (!job) {
    try {
      job = await getJob(jobId)
    } catch {
      // 拿不到任务详情时仍允许取消；只是无法判断是否会波及同批其它节点。
    }
  }
  const batch = (job?.canvasSteps?.length || 0) > 1
  if (batch) {
    const ok = await confirmDialog(t('这个节点和同批的其它节点共用一个任务，取消会停止整批生成。继续吗？'), {
      title: t('取消生成任务'),
      confirmText: t('停止整批任务'),
      danger: true,
    })
    if (!ok) return
  } else {
    // 单节点的图片/视频生成也要二次确认：一次取消会丢掉已经跑了几分钟的进度，
    // 误点「取消」后只能重新提交并重新计费。
    const node = findNode(nodeId)
    const kind = shapeOf(String(node?.type || '')).kind
    const cloudImage = kind === 'image' && !node?.data.imageUpscaleSource
    if (kind === 'image' || kind === 'video') {
      const ok = await confirmDialog(
        kind === 'video'
          ? t('视频正在生成，取消后本次生成会立即停止，已产生的进度不会保留。确定取消吗？')
          : cloudImage
            ? t('图片请求发给服务商之前可以取消。确定取消吗？')
            : t('图片正在生成，取消后本次生成会立即停止，已产生的进度不会保留。确定取消吗？'),
        {
          title: t('取消生成任务'),
          confirmText: t('取消任务'),
          cancelText: t('继续生成'),
          danger: true,
        },
      )
      if (!ok) return
    }
  }
  if (runtime.jobId !== jobId || !nodeInFlight(nodeId)) return
  const previousStatus = runtime.status
  runtime.status = 'cancelling'
  try {
    onJobPush(await cancelJob(jobId))
    toast(t('已取消任务'))
  } catch (err) {
    if (runtime.jobId === jobId && runtime.status === 'cancelling') runtime.status = previousStatus
    if (err instanceof ApiClientError && err.status === 409) {
      void getJob(jobId).then(onJobPush).catch(() => {})
    }
    toast(err instanceof Error ? err.message : t('取消失败'), true)
  }
}

class CanvasJobResponseLost extends Error {}

async function runNodes(nodeIds: string[], includeUpstream = false, recognizeTimelineSubtitles = false, editDraft = false, canvasPlan = false, automaticCanvasPlan = false) {
  const p = project.value
  if (!p) return
  if (readonly.value) {
    toast(t('项目已归档，请先恢复'), true)
    return
  }
  if (busy.value || restoringMedia.value) return
  const runnable = nodeIds.filter(isRunnable)
  if (!runnable.length) {
    toast(t('选中的节点不需要生成（素材 / 工具节点）'), true)
    return
  }
  const targets = runnable.filter((id) => !nodeInFlight(id))
  if (!targets.length) {
    toast(t('所选节点已经在生成，可继续运行其他独立节点'), true)
    return
  }
  busy.value = true
  let awaitingSubmission = false
  try {
    if (dirtyFlag.value) {
      await persist()
      if (disposed) return
      if (dirtyFlag.value) {
        toast(t('画布还没保存成功，请稍后再运行'), true)
        return
      }
    }
    const revision = project.value?.revision ?? p.revision
    const { data: quote } = await billingApi.quote(p.id, {
      kind: 'canvas-node',
      revision,
      canvasNodeIds: targets,
      ...(includeUpstream ? { includeUpstream: true } : {}),
      ...(recognizeTimelineSubtitles ? { recognizeTimelineSubtitles: true } : {}),
    })
    if (typeof quote?.required !== 'boolean' || !quote.hash || !Number.isFinite(quote.total) || quote.total < 0) {
      throw new Error(t('未收到有效的生成报价，请重试'))
    }
    const needsConfirmation = quote.required || editDraft || (canvasPlan && (!automaticCanvasPlan || quote.total > 0))
    if (needsConfirmation && !await confirmQuote(quote, canvasPlan)) {
      toast(t(canvasPlan ? '已保留画布，未提交生成' : '已取消生成'))
      return
    }

    if (disposed) return
    if ((editDraft || canvasPlan) && (dirtyFlag.value || project.value?.revision !== revision || targets.some((id) => !findNode(id)))) {
      throw new Error(t('画布已更新，请重新确认生成'))
    }
    awaitingSubmission = true
    const job = await runCanvasNodes(p.id, {
      revision: editDraft || canvasPlan ? revision : project.value?.revision ?? p.revision,
      nodeIds: targets,
      includeUpstream,
      recognizeTimelineSubtitles,
      quoteHash: quote.hash,
      ...(editDraft ? { idempotencyKey: `${p.id}:canvas-edit:${targets[0]}` } : {}),
    })
    if (disposed) return
    if (typeof job?.id !== 'string' || !job.id || job.projectId !== p.id || job.kind !== 'canvas-node') {
      throw new CanvasJobResponseLost()
    }
    awaitingSubmission = false
    // 较快的任务可能在 POST 返回前已收到进度或终态。
    const latest = earlyPushes.get(job.id) || job
    if (isActiveJob(latest) && !latest.canvasSteps?.length) {
      for (const id of targets) {
        const runtime = runtimeOf(id)
        if (runtime) Object.assign(runtime, { status: 'queued', progress: 0, error: undefined, jobId: job.id, cancelable: latest.cancelable !== false })
      }
    }
    toast(targets.length === 1 ? t('已提交，正在生成这一个节点') : t('已提交，正在同时生成 {0} 个节点', targets.length))
    onJobPush(latest)
    return latest
  } catch (err) {
    const status = err instanceof ApiClientError ? err.status : undefined
    if (err instanceof ApiClientError && err.code === 'CANVAS_PROMPT_LIMIT_EXCEEDED') {
      void loadStudioConfig(useAuthStore().user?.id, { refresh: true })
    }
    const responseLost = awaitingSubmission && (!status || status === 408 || status >= 500)
    if (editDraft) throw responseLost ? new CanvasJobResponseLost() : err
    toast(responseLost ? t('未收到提交结果，请先到任务中心确认是否已入队') : err instanceof Error ? err.message : t('提交失败'), true)
  } finally {
    busy.value = false
  }
}

function getRunnableIds(): string[] {
  return getNodes.value.map((n) => n.id).filter(isRunnable)
}

const runOne = (id: string) => void runNodes([id], false)

function runStoryboard(id: string) {
  const group = findNode(id)
  if (!group || !isGroupNode(group)) return
  const children = getSelectionTree([group], getNodes.value)
  const targets = children.filter((node) => {
    if (!isRunnable(node.id)) return false
    const data: FlowNodeData = node.data
    const status = data.runtime?.status || data.status
    if (status === 'failed' || status === 'cancelled' || status === 'skipped') return false
    if (node.type === 'remote-videoTimelineNode') return true
    const port = sourceHandles(node.type)[0]?.id
    const value = port && data.outputs?.[port]?.value
    return !(typeof value === 'object' && value?.url)
  })
  if (!targets.length) {
    toast(t('分镜组内没有待运行的节点'))
    return
  }
  void runNodes(targets.map((node) => node.id))
}

function runSelected() {
  const ids = getSelectedNodes()
    .map((n) => n.id)
    .filter(isRunnable)
  if (!ids.length) {
    toast(t('请先选中要运行的节点'), true)
    return
  }
  void runNodes(ids, false)
}

function runAll() {
  void runNodes(getRunnableIds(), true)
}

// ---------- SSE ----------

/**
 * 最近几条画布任务推送（按 id 缓存）。
 *
 * 入队是 POST、worker 在另一个进程：文本/图片几百毫秒就跑完，
 * 「completed」那条推送很可能先于 POST 返回值到达前端。
 * 那一刻本地还不知道 jobId，直接丢掉界面会永远停在「生成中」。
 */
const earlyPushes = new Map<string, JobInfo>()
const EARLY_PUSH_MAX = 80
const JOB_EVENT_IDLE_MS = 12000
const jobProbeTimers = new Map<string, ReturnType<typeof setTimeout>>()
const resultRetryTimers = new Map<string, ReturnType<typeof setTimeout>>()
let partialResultsPending = false
let partialResultsLoading = false
let partialResultsRetry: ReturnType<typeof setTimeout> | undefined

function rememberPush(job: JobInfo) {
  earlyPushes.delete(job.id)
  earlyPushes.set(job.id, job)
  if (earlyPushes.size > EARLY_PUSH_MAX) {
    const oldest = [...earlyPushes.keys()].find((id) => !activeCanvasJobs.value.has(id))
    if (oldest) earlyPushes.delete(oldest)
  }
}

function onJobPush(job: JobInfo) {
  if (disposed || job.projectId !== canvasId || job.kind !== 'canvas-node') return
  const previous = earlyPushes.get(job.id)
  if (previous && (Date.parse(job.updatedAt) < Date.parse(previous.updatedAt) ||
      (!isActiveJob(previous) && Date.parse(job.updatedAt) === Date.parse(previous.updatedAt)))) return
  rememberPush(job)
  if (ready.value) applyJob(job, previous)
}

function isActiveJob(job: JobInfo) {
  return job.status === 'queued' || job.status === 'running'
}

async function restoreRunningJob() {
  try {
    const { active } = await listJobsPage(canvasId, { limit: 1 })
    if (!stopJobs) return
    for (const job of active) onJobPush(job)
  } catch {
    // 连接恢复后继续接收 SSE 快照。
  } finally {
    // A job may finish between the initial project fetch and the active list.
    if (!disposed) void refreshCanvasResults().catch(() => {})
  }
}

function scheduleJobProbe(id: string) {
  clearTimeout(jobProbeTimers.get(id))
  jobProbeTimers.set(id, setTimeout(async () => {
    const before = earlyPushes.get(id)
    try {
      const job = await getJob(id)
      if (!stopJobs || !activeCanvasJobs.value.has(id)) return
      if (!isActiveJob(job) || earlyPushes.get(id) === before) onJobPush(job)
    } catch {
      // 推送和补查共用同一份运行状态，网络恢复后再核对。
    } finally {
      if (stopJobs && activeCanvasJobs.value.has(id) && earlyPushes.get(id) === before) scheduleJobProbe(id)
    }
  }, JOB_EVENT_IDLE_MS))
}

function applyJob(job: JobInfo, previous?: JobInfo) {
  const steps = job.canvasSteps || []
  // 新版并发画布会同时返回多个 running；旧版串行任务没有逐项 running 状态，
  // 才用执行下标补。不能把并发时尚未开跑的 queued 节点也误标成 running。
  const hasExplicitRunning = steps.some((step) => step.status === 'running')
  for (const [index, step] of steps.entries()) {
    const runtime = runtimeOf(step.nodeId)
    if (!runtime || (runtime.jobId && runtime.jobId !== job.id && nodeInFlight(step.nodeId))) continue
    const status = step.status === 'queued' && job.status === 'running' && !hasExplicitRunning &&
      index === (job.completedTargets ?? 0)
      ? 'running'
      : step.status
    if (runtime.status !== 'cancelling' || runtime.jobId !== job.id || (status !== 'queued' && status !== 'running')) {
      runtime.status = status
    }
    runtime.progress = status === 'running' ? Math.min(99, Math.max(0, step.progress ?? job.progress)) : 0
    runtime.error = step.error
    runtime.jobId = status === 'queued' || status === 'running' ? job.id : undefined
    runtime.cancelable = job.cancelable !== false
  }
  if (isActiveJob(job)) {
    activeCanvasJobs.value.add(job.id)
    scheduleJobProbe(job.id)
    const completedBefore = new Set(previous?.canvasSteps?.filter((step) => step.status === 'completed').map((step) => step.nodeId))
    if (steps.some((step) => step.status === 'completed' && !completedBefore.has(step.nodeId))) {
      partialResultsPending = true
      void refreshPartialResults()
    }
    return
  }
  activeCanvasJobs.value.delete(job.id)
  clearTimeout(jobProbeTimers.get(job.id))
  jobProbeTimers.delete(job.id)
  for (const node of getNodes.value) {
    const runtime = (node.data as FlowNodeData).runtime
    if (runtime?.jobId !== job.id) continue
    runtime.status = job.status
    runtime.progress = 0
    runtime.error = job.error
    runtime.jobId = undefined
  }
  void afterJob(job)
}

class CanvasStructureChanged extends Error {}

async function refreshPartialResults() {
  if (disposed || partialResultsLoading || partialResultsRetry || !partialResultsPending) return
  partialResultsLoading = true
  partialResultsPending = false
  try {
    await refreshCanvasResults(true, true)
  } catch {
    if (!disposed) {
      partialResultsPending = true
      partialResultsRetry = setTimeout(() => {
        partialResultsRetry = undefined
        void refreshPartialResults()
      }, 1200)
    }
  } finally {
    partialResultsLoading = false
    if (partialResultsPending) void refreshPartialResults()
  }
}

async function refreshCanvasResults(checkStructure = false, mergeOnConflict = false) {
  const fresh = await fetchCanvasProject()
  if (disposed || !project.value || fresh.revision <= project.value.revision) return
  if (checkStructure && !sameCanvasStructure(project.value.canvas, fresh.canvas)) {
    if (mergeOnConflict) {
      // Show saved outputs without advancing the revision past another tab's edits.
      mergeServerResults(fresh)
      return
    }
    throw new CanvasStructureChanged(t('画布已在其他窗口修改，请刷新后再编辑'))
  }
  mergeServerResults(fresh)
  project.value = fresh
  if (store.current?.id === fresh.id) store.current = fresh
  if (!dirtyFlag.value) savedCanvasContent = canvasContentKey(snapshotCanvas())
}

function sameCanvasStructure(before?: Canvas, after?: Canvas) {
  const shape = (board?: Canvas) => (board?.nodes || []).map(({ id, x, y, groupId, title, type, kind, width, height, data }) => ({
    id, x, y, groupId, title, type, kind, width, height, collapsed: data?.collapsed,
  }))
  return JSON.stringify(shape(before)) === JSON.stringify(shape(after)) &&
    JSON.stringify(before?.edges || []) === JSON.stringify(after?.edges || [])
}

async function afterJob(job: JobInfo, retryDelay = 1000) {
  const completed = job.status === 'completed'
  try {
    await refreshCanvasResults(completed && dirtyFlag.value)
  } catch (err) {
    if (err instanceof CanvasStructureChanged) {
      resultRetryTimers.delete(job.id)
      toast(t('生成结果已保存。画布已在其他窗口修改，当前未保存的编辑未覆盖远端画布。'), true)
      return
    }
    if (!disposed) resultRetryTimers.set(job.id, setTimeout(() => void afterJob(job, Math.min(retryDelay * 2, 12000)), retryDelay))
    return
  }
  if (disposed) return
  resultRetryTimers.delete(job.id)
  if (completed) {
    // 结果在 worker 标记完成前已写入项目；如仍有本地编辑，合并产物后再保存一次。
    if (dirtyFlag.value) await persist()
    if (!disposed) toast(job.error || t(dirtyFlag.value ? '生成结果已保存，当前编辑尚未保存' : '生成完成，结果已保存'), Boolean(job.error))
  }
  else if (job.status === 'failed') toast(job.error || t('画布任务失败'), true)
}

// ---------- 选中 ----------

function getSelectedNodes(): GraphNode[] {
  return getNodes.value.filter((n) => n.selected) as GraphNode[]
}

const selectedCount = computed(() => getNodes.value.filter((n) => n.selected).length)
const hasGroupSelected = computed(() => getSelectedNodes().some(isGroupNode))
const canRunSelected = computed(() => !readonly.value && !restoringMedia.value && !busy.value && getSelectedNodes().some((node) => isRunnable(node.id) && !nodeInFlight(node.id)))
const canRunAll = computed(() => !readonly.value && !restoringMedia.value && !busy.value && getNodes.value.some((node) => isRunnable(node.id) && !nodeInFlight(node.id)))

// ---------- 连线 ----------

interface PortDrag {
  nodeId: string
  handle: NodeHandle
  nativeConnection?: Connection
}

let pendingPort: PortDrag | null = null
let highlightedDropNode: HTMLElement | null = null

/** 端口声明的数据类型（拿不到就当作 `*`，宁可多连一条也别让用户连不上）。 */
function handleType(type: string, handleId: string | null | undefined, dir: 'source' | 'target'): NodeHandle['dataType'] {
  const def = defOf(type)
  const handle = def?.handles.find((h) => h.id === handleId && h.type === dir)
  return handle?.dataType ?? '*'
}

/** Vue Flow 加载和还原已有连线时也会调用。这里只检查端口类型。 */
function isValidConnection(connection: Connection): boolean {
  const from = findNode(connection.source)
  const to = findNode(connection.target)
  if (!from || !to) return false
  const sourceType = handleType(String(from.type), connection.sourceHandle, 'source')
  const targetType = handleType(String(to.type), connection.targetHandle, 'target')
  return isTypeCompatible(sourceType, targetType)
}

/** 新增连线时才检查节点状态和重复连接。 */
function canConnect(connection: Connection): boolean {
  if (connection.source === connection.target) return false
  const from = findNode(connection.source)
  const to = findNode(connection.target)
  if (!from || !to || from.connectable === false || to.connectable === false) return false
  if (isGroupNode(from) || isGroupNode(to)) return false
  if (!isValidConnection(connection)) return false
  if (to.type === 'remote-videoClipNode' && getEdges.value.some((edge) => edge.target === to.id)) return false
  if (to.type === 'remote-videoTimelineNode' && getEdges.value.filter((edge) => edge.target === to.id).length >= 40) return false
  // 旧连线可以省略端口，vue-flow 会使用该侧的第一个端口。
  const defaultSource = sourceHandles(from.type)[0]?.id
  const defaultTarget = targetHandles(to.type)[0]?.id
  const exists = getEdges.value.some(
    (e) =>
      e.source === connection.source &&
      e.target === connection.target &&
      (e.sourceHandle || defaultSource) === (connection.sourceHandle || defaultSource) &&
      (e.targetHandle || defaultTarget) === (connection.targetHandle || defaultTarget),
  )
  return !exists
}

function onConnect(connection: Connection) {
  if (readonly.value) return
  if (pendingPort) {
    // vue-flow 先找到附近的端口，再通知松手。由松手位置决定目标节点。
    pendingPort.nativeConnection = connection
    return
  }
  if (!canConnect(connection)) {
    toast(t('这个节点的输入口不接受该类型'), true)
    return
  }
  void history.batch(async () => {
    addEdges([{ ...connection, id: crypto.randomUUID(), type: 'qi-edge' }])
    await nextTick()
  })
  touch()
}

/** 点连线 → 在中点浮出断开按钮（Toonflow 做法：不选中按 Delete，而是直接点）。 */
const cut = reactive({ show: false, x: 0, y: 0, id: '' })

function onEdgeClick({ edge, event }: EdgeMouseEvent) {
  const el = (event.target as SVGElement).closest('.vue-flow__edge') as SVGElement | null
  const path = el?.querySelector('.vue-flow__edge-path') as SVGPathElement | null
  if (!path) return
  const box = path.getBoundingClientRect()
  cut.show = true
  cut.x = box.left + box.width / 2
  cut.y = box.top + box.height / 2
  cut.id = edge.id
}

function cutEdge() {
  const id = cut.id
  cut.show = false
  cut.id = ''
  if (!id || readonly.value) return
  void history.batch(async () => {
    removeEdges([id])
    await nextTick()
  })
  touch()
}

// ---------- 节点操作 ----------

/** 在指定世界坐标建一个节点。 */
async function createNode(type: NodeType, position: XYPosition, connectFrom?: { nodeId: string; handle: NodeHandle }) {
  const p = project.value
  if (!p || readonly.value) return
  const def = defOf(type)
  const id = crypto.randomUUID()
  const group = type === GROUP_TYPE
  const size = group ? groupDefaultSize() : { width: def?.width ?? 300, height: def?.height ?? 220 }
  const fixedHeight = group || shapeOf(type).kind === 'audio'

  const node: FlowNode = {
    id,
    type,
    position: { x: Math.round(position.x), y: Math.round(position.y) },
    style: { width: `${size.width}px`, ...(fixedHeight ? { height: `${size.height}px` } : {}) },
    data: { ...emptyData(type), ...(group ? { collapsed: false } : {}) } as FlowNodeData,
    ...(group ? { connectable: false, expandParent: false } : {}),
  }

  await history.batch(async () => {
    applyNodes([...getNodes.value, node])
    await nextTick()
    updateNodeInternals([id])

    // 从端口拖出来建的：自动连一条线
    if (connectFrom && !group) {
      const targetHandle = (defOf(type)?.handles || []).find(
        (h) => h.type === 'target' && isTypeCompatible(connectFrom.handle.dataType, h.dataType),
      )
      if (targetHandle) {
        const connection: Connection = {
          source: connectFrom.nodeId,
          target: id,
          sourceHandle: connectFrom.handle.id,
          targetHandle: targetHandle.id,
        }
        addEdges([{ ...connection, id: crypto.randomUUID(), type: 'qi-edge' }])
        await nextTick()
      }
    }

    // 新建的节点立刻选中，用户接下来多半要挪它或改它
    removeSelectedElements()
    const created = findNode(id) as GraphNode | undefined
    if (created) addSelectedNodes([created])
  })
  touch()
}

/** Run a connected image edit while keeping the original image on its own node. */
async function createImageEditNode(sourceId: string, prompt: string, options: {
  angle?: ImageAngleRequest
}): Promise<boolean> {
  const { angle } = options
  const source = findNode(sourceId) as GraphNode | undefined
  if (!source || readonly.value || busy.value || restoringMedia.value || !prompt.trim()) return false
  if (nodeInFlight(sourceId)) return false
  if (getNodes.value.length >= 600 || getEdges.value.length >= 1200) {
    toast(t('画布已达到容量上限'), true)
    return false
  }

  const sourceStyle = typeof source.style === 'object' && source.style ? source.style : undefined
  const width = source.dimensions.width || Number.parseFloat(String(sourceStyle?.width || '400')) || 400
  const id = crypto.randomUUID()
  const sourceImage = connectedOutput(getEdges.value, findNode, source, 'image')
  const reference = isNodeOutput(sourceImage) && sourceImage.dataType === 'IMAGE'
    ? mediaFallback(mediaUrl(sourceImage.value.url)) : ''
  if (!reference) throw new Error(t('没有可用于编辑的原图'))
  if (angle && reference !== mediaFallback(angle.source)) {
    throw new Error(t('原图已更新，请重新打开多角度编辑器'))
  }
  const fields: Partial<FlowNodeData> = { prompt: prompt.trim(), aspect: source.data.ratio || source.data.aspect || '' }
  if (angle) {
    fields.imageAngleSource = reference
  } else {
    fields.imageEditMode = 'region'
    fields.imageElementSource = reference
  }
  const created = workflowNode(
    'remote-imageGenerationNode',
    t(angle ? '{0} · 多角度' : '{0} · 元素编辑',
      Array.from(String(source.data.label || t('图片'))).slice(0, 170).join('')),
    { x: Math.min(59000, source.computedPosition.x + width + 100), y: source.computedPosition.y },
    fields,
  )
  created.id = id
  const edge: Edge = {
    id: crypto.randomUUID(),
    type: 'qi-edge',
    source: source.id,
    sourceHandle: 'image',
    target: id,
    targetHandle: 'in',
  }

  await history.batch(async () => {
    applyNodes([...getNodes.value, created])
    await nextTick()
    addEdges([edge])
    updateNodeInternals([id])
  })
  touch()
  await nextTick()

  function revealResult() {
    const result = findNode(id)
    if (result) {
      removeSelectedElements()
      addSelectedNodes([result])
    }
    void fitView({ nodes: [sourceId, id], padding: 0.16, maxZoom: 1, duration: 220 })
  }

  async function discardDraft() {
    if (disposed || !findNode(id)) return
    await history.batch(() => {
      removeEdges([edge.id])
      removeNodes([id])
    })
    touch()
    await persist()
  }

  try {
    const job = await runNodes([id], false, false, true)
    if (job) revealResult()
    else await discardDraft()
    return !!job
  } catch (cause) {
    // A rejected quote never submits. A missing response after enqueue is
    // different: the job may exist, so keep its node and let task updates land.
    if (cause instanceof CanvasJobResponseLost) {
      toast(t('未收到提交结果，请先到任务中心确认是否已入队'), true)
      revealResult()
      return true
    }
    await discardDraft()
    throw cause
  }
}

function duplicateNode(id: string) {
  const source = findNode(id) as GraphNode | undefined
  if (!source) return
  // 分组复制要连子节点一起复制，否则「复制出来一个空框」看起来很怪。
  const sources = isGroupNode(source) ? getSelectionTree([source], getNodes.value as GraphNode[]) : [source]
  duplicateTree(sources, new Set([id]))
}

function workflowNode(type: NodeType, label: string, position: XYPosition, fields: Partial<FlowNodeData> = {}): FlowNode {
  const def = NODE_DEFS[type]
  return {
    id: crypto.randomUUID(), type, position,
    style: { width: `${def.width}px`, height: `${def.height}px` },
    data: { ...emptyData(type, label), ...fields },
  }
}

async function appendWorkflow(nodes: FlowNode[], edges: Edge[], focus?: string) {
  await history.batch(async () => {
    applyNodes([...getNodes.value, ...nodes])
    await nextTick()
    addEdges(edges)
    updateNodeInternals(nodes.map((node) => node.id))
    removeSelectedElements()
    const selected = nodes.filter((node) => !focus || node.id === focus).flatMap((node) => findNode(node.id) ?? [])
    addSelectedNodes(selected)
  })
  touch()
  void fitView({ nodes: nodes.map((node) => node.id), padding: 0.18, maxZoom: 1, duration: 220 })
}

async function placeStoryboard(id: string, shots: CanvasShot[], mode: StoryboardVideoMode) {
  const source = findNode(id)
  if (!source || readonly.value || running.value || busy.value || !shots.length) return
  const edgeCount = shots.length * (mode === 'text' ? 1 : 2)
  if (shots.length > 40 || getNodes.value.length + edgeCount + 2 > 600 || getEdges.value.length + edgeCount > 1200) {
    toast(t('分镜组超出当前画布容量'), true)
    return
  }
  const { min, max } = videoDurationBounds(canvasVideoModel.value)
  if (shots.some((shot) => shot.duration > max)) {
    toast(t('当前视频模型最多支持 {0} 秒，请调整分镜时长', max), true)
    return
  }

  const sourceName = Array.from(source.data.label || t('分镜')).slice(0, 160).join('')
  const ratio = project.value?.ratio || '16:9'
  const columnWidth = mode === 'text' ? 420 : 1100
  const rowHeight = ratio === '9:16' ? 740 : 540
  const rows = Math.min(8, shots.length)
  const columns = Math.ceil(shots.length / rows)
  const groupWidth = columns * columnWidth + NODE_DEFS['remote-videoTimelineNode'].width + 64
  const groupHeight = Math.max(rows * rowHeight, NODE_DEFS['remote-videoTimelineNode'].height) + 80
  const group = workflowNode(GROUP_TYPE, t('{0} · 分镜组', sourceName), {
    x: Math.min(60000 - groupWidth, source.computedPosition.x + (source.dimensions.width || 420) + 100),
    y: Math.min(60000 - groupHeight, source.computedPosition.y),
  }, { storyboardGroup: true })
  group.style = { width: `${groupWidth}px`, height: `${groupHeight}px` }
  group.connectable = false
  const timeline = workflowNode('remote-videoTimelineNode', t('多轨剪辑'), { x: columns * columnWidth + 32, y: 40 })
  timeline.parentNode = group.id
  const nodes: FlowNode[] = [group]
  const edges: Edge[] = []
  for (const [index, shot] of shots.entries()) {
    const x = Math.floor(index / rows) * columnWidth + 32
    const y = (index % rows) * rowHeight + 40
    const number = String(index + 1).padStart(2, '0')
    const video = workflowNode('remote-videoGenerationNode', t('镜头 {0} · 视频', number), {
      x: x + (mode === 'text' ? 0 : 700), y,
    }, {
      prompt: shotPrompt(shot, true), duration: Math.max(min, shot.duration), ratio,
      videoMode: mode === 'frames' ? 'frames' : 'reference',
    })
    video.parentNode = group.id
    if (mode !== 'text') {
      const image = workflowNode('remote-imageGenerationNode', t('镜头 {0} · 分镜图', number), { x, y }, {
        prompt: shotPrompt(shot, false), aspect: ratio,
      })
      image.parentNode = group.id
      nodes.push(image)
      edges.push({ id: crypto.randomUUID(), type: 'qi-edge', source: image.id, sourceHandle: 'image', target: video.id, targetHandle: 'in' })
    }
    nodes.push(video)
    edges.push({ id: crypto.randomUUID(), type: 'qi-edge', source: video.id, sourceHandle: 'video', target: timeline.id, targetHandle: 'in' })
  }
  nodes.push(timeline)
  await appendWorkflow(nodes, edges, group.id)
}

async function splitClip(id: string, start: number, splitAt: number, end: number) {
  const node = findNode(id)
  const inputs = getEdges.value.filter((edge) => edge.target === id)
  if (!node || readonly.value || running.value || inputs.length !== 1 || splitAt - start < 0.09999 || (end && end - splitAt < 0.09999)) return
  if (getNodes.value.length + 2 > 600 || getEdges.value.length + 2 > 1200) {
    toast(t('画布已达到容量上限'), true)
    return
  }
  const { x, y } = node.computedPosition
  const left = Math.min(59500, x + (node.dimensions.width || 380) + 80)
  const top = Math.min(59450, y)
  const first = workflowNode('remote-videoClipNode', t('前半段'), { x: left, y: top }, { clipStart: start, clipEnd: splitAt })
  const second = workflowNode('remote-videoClipNode', t('后半段'), { x: left, y: top + 445 }, { clipStart: splitAt, clipEnd: end })
  const edges = [first, second].map((child) => ({ ...inputs[0], id: crypto.randomUUID(), target: child.id }))
  await appendWorkflow([first, second], edges)
  await runNodes([first.id, second.id])
}

// ---------- AI 搭画布 ----------

const aiOpen = ref(false)
const aiButton = ref<HTMLButtonElement>()
const aiChat = ref<InstanceType<typeof CanvasAiChat>>()
const sidePanel = ref<CanvasSidebarPanel | null>(null)
const publication = ref<GalleryWork | null>(null)
const publicationBusy = ref(false)
const pendingPublicationFiles = reactive<Partial<Record<CanvasPublicationSlot, CanvasPublicationFile>>>({})
const publicationUploads = reactive({ cover: false, video: false })
const publicationFiles = computed(() => {
  const saved = publication.value
  const complete = saved?.cover && saved.video ? saved : null
  return {
    cover: pendingPublicationFiles.cover ?? (complete ? { url: complete.cover } : null),
    video: pendingPublicationFiles.video ?? (complete ? { url: complete.video } : null),
  }
})
const timelinePicker = ref<{ id: string; kind: 'video' | 'audio'; from: 'library' | 'canvas'; addClip: (source: string) => boolean } | null>(null)
watch(sidePanel, (panel) => {
  if (panel !== 'library' && timelinePicker.value?.from === 'library') timelinePicker.value = null
})

async function addTimelineMedia(id: string, item: { kind: 'video' | 'audio'; url: string; label: string; mimeType?: string }, addClip: (source: string) => boolean) {
  const target = findNode(id)
  if (!target || readonly.value || nodeInFlight(id)) return
  if (getNodes.value.length >= 600 || getEdges.value.length >= 1200 || getEdges.value.filter((edge) => edge.target === id).length >= 40) {
    toast(t('画布已达到容量上限'), true)
    return
  }
  const dataType = item.kind === 'video' ? 'VIDEO' : 'AUDIO'
  const mimeType = item.mimeType || (item.kind === 'video' ? 'video/mp4' : 'audio/mpeg')
  const outputs: NodeOutputs = { [item.kind]: { dataType, value: { url: item.url, mimeType } } }
  const node = workflowNode(item.kind === 'video' ? 'remote-videoNode' : 'remote-audioNode', Array.from(item.label || t('素材')).slice(0, 200).join(''),
    { x: target.computedPosition.x - 440, y: target.computedPosition.y }, { outputs, ...outputsToFields(outputs) })
  await history.batch(async () => {
    // Commit the clip before attaching the edge so implicit legacy tracks don't also pick up the new source.
    if (!addClip(node.id)) return
    applyNodes([...getNodes.value, node])
    await nextTick()
    addEdges([{ id: crypto.randomUUID(), type: 'qi-edge', source: node.id, sourceHandle: item.kind, target: id, targetHandle: 'in' }])
    updateNodeInternals([node.id])
  })
}

async function generateTimelineDubbing(id: string, text: string, voiceId: string, addClip: (source: string) => boolean) {
  const target = findNode(id)
  if (!target || !ready.value || readonly.value || busy.value || restoringMedia.value || nodeInFlight(id)) return
  if (getNodes.value.length >= 600 || getEdges.value.length >= 1200 || getEdges.value.filter((edge) => edge.target === id).length >= 40) {
    throw new Error(t('画布已达到容量上限'))
  }
  const node = workflowNode('remote-audioGenerationNode', t('整片配音'), {
    x: target.computedPosition.x - 440, y: target.computedPosition.y,
  }, { prompt: text, voiceId, timelineDubbing: true })
  applyNodes([...getNodes.value, node])
  touch()
  const job = await runNodes([node.id])
  if (!job) return
  const result = await waitJob(job.id, undefined, () => getJob(job.id), JOB_EVENT_IDLE_MS)
  if (disposed) return
  if (result.status !== 'completed') throw new Error(result.error || t('配音未完成'))
  const current = await fetchCanvasProject()
  const audio = current.canvas?.nodes.find((item) => item.id === node.id)?.data?.audioUrl
  if (typeof audio !== 'string' || !audio) throw new Error(t('未收到配音文件'))
  if (!findNode(node.id)) return
  setOutput(node.id, 'audio', { dataType: 'AUDIO', value: { url: audio, mimeType: 'audio/mpeg' } })
  connectTimelineMedia(id, node.id, 'audio', addClip)
}

function chooseTimelineSource(event: { node: GraphNode }) {
  const picker = timelinePicker.value
  if (picker?.from !== 'canvas' || !connectTimelineMedia(picker.id, event.node.id, picker.kind, picker.addClip)) return
  timelinePicker.value = null
  const target = findNode(picker.id)
  if (target) {
    removeSelectedElements()
    addSelectedNodes([target])
  }
}

function connectTimelineMedia(id: string, sourceId: string, kind: 'video' | 'audio', addClip: (source: string) => boolean) {
  const target = findNode(id)
  const source = findNode(sourceId)
  if (!target || !source || id === sourceId || readonly.value || nodeInFlight(id)) return false
  const handle = sourceHandles(source.type).find((port) => port.dataType === (kind === 'video' ? 'VIDEO' : 'AUDIO'))
  if (!handle) return false
  const output = connectedOutput(getEdges.value, findNode, source, handle.id)
  if (!isNodeOutput(output) || output.dataType !== handle.dataType) {
    toast(t('此节点没有可添加的素材'), true)
    return false
  }
  const connection = { source: sourceId, sourceHandle: handle.id, target: id, targetHandle: 'in' }
  const linked = getEdges.value.some((edge) => edge.source === sourceId && edge.target === id &&
    (edge.sourceHandle || sourceHandles(source.type)[0]?.id) === handle.id && (edge.targetHandle || 'in') === 'in')
  if (!linked && (!canConnect(connection) || getEdges.value.length >= 1200)) {
    toast(t('无法连接此素材，请检查时间线容量和连线'), true)
    return false
  }
  let added = false
  void history.batch(() => {
    added = addClip(sourceId)
    if (!added) return
    if (!linked) addEdges([{ ...connection, id: crypto.randomUUID(), type: 'qi-edge' }])
  })
  return added
}

function toggleSidebar(panel: CanvasSidebarPanel) {
  if (sidePanel.value === panel) {
    sidePanel.value = null
    return
  }
  closeAiChat(false)
  closeMenu()
  sidePanel.value = panel
  if (panel === 'history' && dirtyFlag.value) void persist()
  if (panel === 'publish') void loadCanvasPublication()
}

async function loadCanvasPublication() {
  if (!project.value || publicationBusy.value) return
  publicationBusy.value = true
  try {
    const work = await lookupCanvasPublication(project.value.id)
    if (!disposed) publication.value = work
  } catch (err) {
    if (!disposed) toast(err instanceof Error ? err.message : t('加载失败'), true)
  } finally {
    publicationBusy.value = false
  }
}

async function uploadPublicationFile(slot: CanvasPublicationSlot, file: File) {
  if (!ready.value || readonly.value || publicationBusy.value || publicationUploads[slot]) return
  if (!file.size || file.size > 16 * 1024 * 1024) {
    toast(t('单个文件须在 1 字节到 16 MB 之间'), true)
    return
  }
  publicationUploads[slot] = true
  try {
    const { url } = await uploadMedia(slot === 'cover' ? 'image' : 'video', file)
    if (!url) throw new Error(t('上传失败'))
    if (!disposed) pendingPublicationFiles[slot] = { url, name: file.name }
  } catch (err) {
    if (!disposed) toast(err instanceof Error ? err.message : t('上传失败'), true)
  } finally {
    publicationUploads[slot] = false
  }
}

async function changeCanvasPublication(visibility: 'public' | 'private') {
  const current = project.value
  const publishedWork = publication.value
  if (!current || publicationBusy.value) return
  publicationBusy.value = true
  try {
    if (visibility === 'private') {
      if (!publishedWork) return
      publication.value = await setVisibility(publishedWork.id, 'private')
      if (!disposed) toast(t('已从广场撤下'))
      return
    }
    if (readonly.value || busy.value || restoringMedia.value || !getNodes.value.length) return
    const { cover, video } = publicationFiles.value
    if (!cover?.url || !video?.url || publicationUploads.cover || publicationUploads.video) {
      toast(t('请先上传封面图和项目视频'), true)
      return
    }
    await persist()
    if (disposed || !project.value || readonly.value) return
    if (dirtyFlag.value) {
      toast(t('请先保存画布再公开'), true)
      return
    }
    publication.value = await publishCanvas(current.id, project.value.revision, { cover: cover.url, video: video.url })
    delete pendingPublicationFiles.cover
    delete pendingPublicationFiles.video
    if (!disposed) toast(t('画布已公开到首页'))
  } catch (err) {
    if (!disposed) toast(err instanceof Error ? err.message : t('操作失败'), true)
  } finally {
    publicationBusy.value = false
  }
}

function showLibrary() {
  closeAiChat(false)
  sidePanel.value = 'library'
}

function closeAiChat(restoreFocus = true) {
  aiOpen.value = false
  if (restoreFocus) aiButton.value?.focus({ preventScroll: true })
}

function openTimelineChat(nodeId?: string, label?: string) {
  aiOpen.value = true
  void nextTick(() => {
    if (nodeId) aiChat.value?.mentionNode(nodeId, label)
    else aiChat.value?.focusInput()
  })
}

watch(timelineChatTarget, (target, previous) => {
  if (previous && !target) closeAiChat(false)
})

async function toggleAiChat() {
  if (aiOpen.value) {
    closeAiChat()
    return
  }
  sidePanel.value = null
  aiOpen.value = true
  await nextTick()
  if (aiOpen.value) aiChat.value?.focusInput()
}

/** 图片节点工具条「Agent 辅助创作」：打开面板并把节点作为 @ 引用。 */
async function openAgentForNode(nodeId: string, label?: string) {
  sidePanel.value = null
  aiOpen.value = true
  await nextTick()
  aiChat.value?.mentionNode(nodeId, label)
}

function dismissCanvasPopovers(event: PointerEvent) {
  const target = event.target
  if (!(target instanceof Element)) return
  if (timelineChatTarget.value && aiOpen.value && !target.closest('#canvas-ai-chat, .agentButton')) closeAiChat(false)
}

/**
 * 把 AI 方案一次性铺到画布上。
 *
 * 要点：
 * 1. **整批进 history.batch**，撤销一次就全退掉 —— 逐个建会让撤销栈里躺 20 步。
 * 2. 位置由 `layoutPlan` 按依赖层级分列算，不依赖模型给坐标（它给的位置经常重叠）。
 * 3. 起点取当前视口中心，用户不用拖到别处去找新建的东西。
 * 4. 连线只连两端都存在、且端口类型兼容的；类型不兼容就跳过并计数，
 *    最后一起报给用户，而不是静默连错。
 */
async function applyAiPlan(plan: AiCanvasPlan, models: AiCanvasModels, mode: AiCanvasExecutionMode, projectId: string): Promise<boolean> {
  if (project.value?.id !== projectId || disposed || !ready.value || readonly.value || restoringMedia.value) return false
  validateAiVisualPlan(plan)
  const existingSamples = new Map<string, NodeOutputs[string]>()
  for (const sample of plan.nodes) {
    if (sample.type !== 'remote-audioGenerationNode' || !sample.voiceSourceId) continue
    const data = findNode(sample.voiceSourceId)?.data as FlowNodeData | undefined
    const output = data?.outputs?.audio
    if (output?.dataType === 'AUDIO' && output.value.url && (!data?.voiceCharacter || data.voiceCharacter === sample.voiceCharacter)) {
      existingSamples.set(sample.voiceSourceId, output)
    }
  }
  validateAiVoicePlan(plan, speechVoices.value, new Set(existingSamples.keys()))
  if (plan.nodes.length > 200 || getNodes.value.length + plan.nodes.length > 600 || getEdges.value.length + plan.edges.length > 1200) {
    throw new Error(t('画布已达到容量上限'))
  }
  const origin = screenToFlowCoordinate({
    x: dimensions.value.width / 2,
    y: dimensions.value.height / 2,
  })
  const layout = layoutPlan(plan, origin)

  const created: FlowNode[] = []
  const byKey = new Map<string, FlowNode>()
  const newEdges: Edge[] = []
  let skipped = 0
  const reachable = (from: string, to: string): boolean => {
    const pending = [from]
    const visited = new Set<string>()
    while (pending.length) {
      const current = pending.pop()!
      if (current === to) return true
      if (visited.has(current)) continue
      visited.add(current)
      for (const edge of newEdges) if (edge.source === current) pending.push(edge.target)
    }
    return false
  }

  await history.batch(async () => {
    for (const planNode of plan.nodes) {
      const voiceSample = planNode.type === 'remote-audioGenerationNode'
      const reusableSample = voiceSample && planNode.voiceSourceId ? existingSamples.get(planNode.voiceSourceId) : undefined
      const type = reusableSample ? 'remote-audioNode' : planNode.type
      const def = defOf(type)
      if (!def || byKey.has(planNode.key)) {
        skipped += 1
        continue
      }
      const position = layout.get(planNode.key) ?? { x: origin.x, y: origin.y }
      const kind = shapeOf(type).kind
      const model = models[kind === 'audio' ? 'speech' : kind as keyof AiCanvasModels]
      const node: FlowNode = {
        id: crypto.randomUUID(),
        type,
        position,
        style: {
          width: `${def.width}px`,
          ...(kind === 'audio' ? { height: `${def.height}px` } : {}),
        },
        data: {
          ...emptyData(type, planNode.label),
          ...(voiceSample ? { voiceCharacter: planNode.voiceCharacter, voiceId: planNode.voiceId }
            : planNode.prompt ? { prompt: planNode.prompt } : {}),
          ...(planNode.imageStage ? { aiImageStage: planNode.imageStage } : {}),
          ...(reusableSample ? { outputs: { audio: reusableSample } } : model ? { model } : {}),
        } as FlowNodeData,
      }
      created.push(node)
      byKey.set(planNode.key, node)
    }

    if (!created.length) return

    applyNodes([...getNodes.value, ...created])
    await nextTick()
    created.forEach((node) => updateNodeInternals([node.id]))

    for (const planned of plan.edges) {
      const source = byKey.get(planned.from)
      const target = byKey.get(planned.to)
      if (!source || !target) {
        skipped += 1
        continue
      }
      const sourceDef = defOf(source.type as NodeType)
      const targetDef = defOf(target.type as NodeType)
      // 只有源节点的 source 端口、目标节点的 target 端口类型对得上才连
      const sourceHandle =
        (sourceDef?.handles ?? []).find(
          (h) => h.type === 'source' && (!planned.fromHandle || h.id === planned.fromHandle),
        ) ?? (sourceDef?.handles ?? []).find((h) => h.type === 'source')
      const targetHandle =
        (targetDef?.handles ?? []).find(
          (h) => h.type === 'target' && (!planned.toHandle || h.id === planned.toHandle),
        ) ?? (targetDef?.handles ?? []).find((h) => h.type === 'target')
      if (!sourceHandle || !targetHandle) {
        skipped += 1
        continue
      }
      if (!isTypeCompatible(sourceHandle.dataType, targetHandle.dataType) || reachable(target.id, source.id) ||
          newEdges.some((edge) => edge.source === source.id && edge.target === target.id &&
            edge.sourceHandle === sourceHandle.id && edge.targetHandle === targetHandle.id)) {
        skipped += 1
        continue
      }
      newEdges.push({
        id: crypto.randomUUID(),
        type: 'qi-edge',
        source: source.id,
        target: target.id,
        sourceHandle: sourceHandle.id,
        targetHandle: targetHandle.id,
      })
    }

    if (newEdges.length) {
      addEdges(newEdges)
      await nextTick()
    }

    // 铺完立刻框进视野，否则新节点可能落在屏幕外，看着像没反应
    removeSelectedElements()
    const fresh = created.map((node) => findNode(node.id)).filter((node): node is GraphNode => !!node)
    if (fresh.length) addSelectedNodes(fresh)
  })

  if (!created.length) return false
  touch()
  await nextTick()
  const ids = created.map((node) => node.id)
  void fitView({ padding: 0.16, duration: 320, nodes: ids })
  if (skipped) toast(t('已跳过 {0} 个无效节点或连线', skipped))
  await persist()
  if (dirtyFlag.value || disposed || project.value?.id !== projectId || mode !== 'automatic') return true
  if (busy.value) {
    toast(t('画布已搭好，当前有任务正在提交，可稍后运行所选节点'))
  } else if (ids.some(isRunnable)) {
    await runNodes(ids, false, false, false, true, true)
  }
  return true
}

/**
 * 复制一棵节点树（含分组内的子节点），整体往右挪一个包围盒宽度 + 48。
 *
 * `leftmost` 标记「树里最外层的那些」：只有它们需要位移。
 * 子节点是相对坐标，跟着父框一起走，单独挪会让内容散开。
 */
function duplicateTree(sources: GraphNode[], leftmost: Set<string>) {
  if (readonly.value || !sources.length) return
  const sourceIds = new Set(sources.map((node) => node.id))
  const sourceEdges = getEdges.value.filter((edge) => sourceIds.has(edge.source) && sourceIds.has(edge.target))
  if (getNodes.value.length + sources.length > 600 || getEdges.value.length + sourceEdges.length > 1200) {
    toast(t('画布已达到容量上限'), true)
    return
  }
  void history.batch(async () => {
    const cloneIds = new Map<string, string>()
    for (const node of sources) cloneIds.set(node.id, crypto.randomUUID())
    // 位移量按最外层那批的包围盒算，副本整块贴在原选区右边。
    const roots = sources.filter((n) => leftmost.has(n.id))
    const boundLeft = Math.min(...roots.map((n) => n.position.x))
    const boundRight = Math.max(...roots.map((n) => n.position.x + (n.dimensions.width || 240)))
    const shift = boundRight - boundLeft + 48
    const clones: FlowNode[] = sources.map((node) => {
      const data = node.data as FlowNodeData
      const isRoot = leftmost.has(node.id)
      return {
        id: cloneIds.get(node.id)!,
        type: node.type,
        parentNode: node.parentNode ? (cloneIds.get(node.parentNode) ?? node.parentNode) : undefined,
        position: { x: node.position.x + (isRoot ? shift : 0), y: node.position.y },
        style: typeof node.style === 'object' && node.style ? { ...node.style } : undefined,
        hidden: node.hidden,
        data: {
          ...copiedWorkflowData(data, cloneIds),
          label: `${data.label || '未命名'} - 副本`,
          runtime: undefined,
        },
      } as FlowNode
    })
    // 父先子后：新数组也要保持这个顺序，否则 setNodes 会报 NODE_MISSING_PARENT
    clones.sort((a, b) => (a.parentNode ? 1 : 0) - (b.parentNode ? 1 : 0))
    applyNodes([...getNodes.value, ...clones])
    await nextTick()
    addEdges(copiedWorkflowEdges(sourceEdges, cloneIds))
    updateNodeInternals(clones.map((n) => n.id))
    removeSelectedElements()
    const created = clones.flatMap((n) => findNode(n.id) ?? []).filter(Boolean) as GraphNode[]
    if (created.length) addSelectedNodes(created)
  })
  touch()
}

function copiedWorkflowData(data: FlowNodeData, ids: ReadonlyMap<string, string>): FlowNodeData {
  const next: FlowNodeData = { ...data }
  if (data.selectedVideoSource) next.selectedVideoSource = ids.get(data.selectedVideoSource) ?? data.selectedVideoSource
  if (data.joinOrder) next.joinOrder = data.joinOrder.map((id) => ids.get(id) ?? id)
  if (data.joinClips) next.joinClips = data.joinClips.map((clip) => ({ ...clip, source: ids.get(clip.source) ?? clip.source }))
  if (data.timeline) {
    next.timeline = {
      video: data.timeline.video.map((clip) => ({ ...clip, source: ids.get(clip.source) ?? clip.source })),
      audio: data.timeline.audio.map((clip) => ({ ...clip, source: ids.get(clip.source) ?? clip.source })),
    }
  }
  return next
}

function copiedWorkflowEdges(edges: Edge[], ids: ReadonlyMap<string, string>): Edge[] {
  return edges.flatMap((edge) => {
    const source = ids.get(edge.source)
    const target = ids.get(edge.target)
    return source && target ? [{ ...edge, id: crypto.randomUUID(), source, target, selected: false }] : []
  })
}

/** 浮动工具栏的「创建副本」：整选区（含分组子节点）一起复制。 */
function duplicateSelected() {
  const selected = getSelectedNodes()
  if (!selected.length) return
  const all = getNodes.value as GraphNode[]
  duplicateTree(getSelectionTree(selected, all), new Set(getSelectionRoots(selected, all).map((n) => n.id)))
}

async function saveBeforeRemovingMedia() {
  if (running.value) {
    toast(t('请等待当前任务完成'), true)
    return false
  }
  if (dirtyFlag.value) await persist()
  if (!dirtyFlag.value) return true
  toast(t('请先保存画布'), true)
  return false
}

async function removeCanvasNodes(selection: GraphNode[]) {
  if (readonly.value || restoringMedia.value) return
  const tree = getSelectionTree(selection, getNodes.value as GraphNode[])
  if (!tree.length) return
  const hasMedia = tree.some((node) => {
    const data = node.data as FlowNodeData & { imageUrl?: string; videoUrl?: string }
    const { imageUrl, videoUrl } = outputsToFields(data.outputs)
    return Boolean(imageUrl || videoUrl || data.imageUrl || data.videoUrl || (data.legacyType !== 'note' && data.legacyRef))
  })
  if (hasMedia && !(await saveBeforeRemovingMedia())) return
  if (disposed || readonly.value || restoringMedia.value || tree.some((node) => findNode(node.id) !== node)) return
  const ids = new Set(tree.map((n) => n.id))
  try {
    await history.batch(async () => {
      const edges = getEdges.value.filter((e) => ids.has(e.source) || ids.has(e.target)).map((e) => e.id)
      if (edges.length) removeEdges(edges)
      removeNodes([...ids].reverse(), true)
      touch()
      await nextTick()
    })
    void persist()
  } catch (err) {
    toast(err instanceof Error ? err.message : t('删除失败'), true)
  }
}

function removeNode(id: string) {
  const node = findNode(id) as GraphNode | undefined
  if (node) void removeCanvasNodes([node])
}

function removeSelected() {
  void removeCanvasNodes(getSelectedNodes())
}

// ---------- 分组 ----------

/**
 * 把选中的节点打进一个分组。
 *
 * 选区超过 GROUP_MAX_W/H 时**不再拒绝**（以前直接弹「范围太大，请拆成几个分组」，
 * 用户被逼着手工拆一遍）。现在按空间位置自动聚类成 2~N 个分组：
 * 先按包围盒长边决定拆几列几行，再按每个节点中心落在哪一格归组。
 * 只有落在同一格的节点才会被放进同一个框，所以拆出来的框互不重叠。
 */
function groupSelected() {
  if (readonly.value) return
  const selected = getSelectedNodes()
  const roots = getSelectionRoots(selected, getNodes.value as GraphNode[])
  if (roots.length < 2) {
    toast(t('至少选中两个节点才能放进分组'), true)
    return
  }
  // 包围盒按 roots 算：只框最外层，子节点本来就在里面
  const left = Math.min(...roots.map((n) => n.computedPosition.x))
  const top = Math.min(...roots.map((n) => n.computedPosition.y))
  const right = Math.max(...roots.map((n) => n.computedPosition.x + n.dimensions.width))
  const bottom = Math.max(...roots.map((n) => n.computedPosition.y + n.dimensions.height))
  const rawWidth = right - left + 48
  const rawHeight = bottom - top + 64

  // 装得下就一个框，装不下自动拆。聚类依据是包围盒 + 每块的期望尺寸。
  const buckets =
    rawWidth <= GROUP_MAX_W && rawHeight <= GROUP_MAX_H
      ? [roots]
      : splitIntoBuckets(roots, left, top, right, bottom)

  if (buckets.length > 1) {
    toast(
      t('选区超出单框上限（{0}×{1}），已自动拆成 {2} 个分组', String(GROUP_MAX_W), String(GROUP_MAX_H), String(buckets.length)),
    )
  }

  void history.batch(async () => {
    const createdIds: string[] = []
    // 这里统一用 FlowNode：分组是 FlowNode、子节点是 FlowNode，
    // 只有 `getNodes.value` 那边是 GraphNode（带 computedPosition）。
    let nodes: FlowNode[] = getNodes.value.map((n) => n as FlowNode)
    for (const bucket of buckets) {
      const bLeft = Math.min(...bucket.map((n) => n.computedPosition.x))
      const bTop = Math.min(...bucket.map((n) => n.computedPosition.y))
      const bRight = Math.max(...bucket.map((n) => n.computedPosition.x + n.dimensions.width))
      const bBottom = Math.max(...bucket.map((n) => n.computedPosition.y + n.dimensions.height))
      const position = { x: bLeft - 24, y: bTop - 40 }
      // 夹住：后端 clamp 到 0–8000，超了框就比内容小、子节点跑框外，看着像「分组散了」。
      const w = Math.min(GROUP_MAX_W, Math.max(160, bRight - bLeft + 48))
      const h = Math.min(GROUP_MAX_H, Math.max(110, bBottom - bTop + 64))
      const id = crypto.randomUUID()
      createdIds.push(id)
      const group: FlowNode = {
        id,
        type: GROUP_TYPE,
        position,
        style: { width: `${w}px`, height: `${h}px` },
        data: { ...emptyData(GROUP_TYPE), collapsed: false } as FlowNodeData,
        connectable: false,
        expandParent: false,
      }
      const bucketIds = new Set(bucket.map((n) => n.id))
      nodes = nodes.map((node): FlowNode => {
        if (!bucketIds.has(node.id)) return node
        const gnode = node as GraphNode
        return {
          ...node,
          parentNode: id,
          position: {
            x: gnode.computedPosition.x - position.x,
            y: gnode.computedPosition.y - position.y,
          },
          extent: undefined,
          expandParent: false,
        } as FlowNode
      })
      // 分组插到第一个子节点前面，保证「父先子后」
      const firstChild = nodes.findIndex((node) => bucketIds.has(node.id))
      nodes.splice(firstChild < 0 ? nodes.length : firstChild, 0, group)
    }
    applyNodes(nodes)
    await nextTick()
    updateNodeInternals([...createdIds, ...roots.map((n) => n.id)])
    removeSelectedElements()
    const created = createdIds.map((id) => findNode(id)).filter(Boolean) as GraphNode[]
    if (created.length) addSelectedNodes(created)
  })
  touch()
  if (buckets.length <= 1) toast(t('已放进分组'))
}

/**
 * 把一堆 roots 按空间位置切成若干块，每块单独成一个分组。
 *
 * 网格数由**包围盒尺寸 / 单框上限**决定（向上取整，最少 1×1），
 * 然后按节点**中心点**归档。空网格直接丢弃 —— 所以节点分布稀疏时
 * 实际框数会少于 cols×rows，不会留一堆空框。
 */
function splitIntoBuckets(roots: GraphNode[], left: number, top: number, right: number, bottom: number): GraphNode[][] {
  const spanW = Math.max(1, right - left)
  const spanH = Math.max(1, bottom - top)
  const cols = Math.max(1, Math.ceil(spanW / GROUP_MAX_W))
  const rows = Math.max(1, Math.ceil(spanH / GROUP_MAX_H))
  const cellW = spanW / cols
  const cellH = spanH / rows
  const map = new Map<string, GraphNode[]>()
  for (const node of roots) {
    const cx = node.computedPosition.x + node.dimensions.width / 2
    const cy = node.computedPosition.y + node.dimensions.height / 2
    // 正好落在最右/最下边界的节点会算出 cols/rows，夹回去
    const col = Math.min(cols - 1, Math.max(0, Math.floor((cx - left) / cellW)))
    const row = Math.min(rows - 1, Math.max(0, Math.floor((cy - top) / cellH)))
    const key = `${row}:${col}`
    const list = map.get(key)
    if (list) list.push(node)
    else map.set(key, [node])
  }
  return [...map.values()]
}

/** 解散：只拆框，内容全留在画布上（位置不变）。 */
function ungroupSelected() {
  if (readonly.value) return
  const groups = getSelectedNodes().filter(isGroupNode)
  if (!groups.length) {
    toast(t('先选中一个分组，再点「解散」'), true)
    return
  }
  void history.batch(async () => {
    const goneIds = new Set(groups.map((g) => g.id))
    // 从内到外拆：内层先提升到外层，再拆外层时它们才跟着被正确提升
    const ordered = groups.slice().sort((a, b) => depthOf(b) - depthOf(a))
    for (const group of ordered) {
      const parentId = group.parentNode
      const parentPos = parentId
        ? ((findNode(parentId) as GraphNode | undefined)?.computedPosition ?? { x: 0, y: 0 })
        : { x: 0, y: 0 }
      for (const child of getNodes.value) {
        if (child.parentNode !== group.id) continue
        updateNode(child.id, {
          parentNode: parentId,
          position: {
            x: child.computedPosition.x - parentPos.x,
            y: child.computedPosition.y - parentPos.y,
          },
          extent: undefined,
          expandParent: false,
        })
      }
    }
    await nextTick()
    removeNodes([...goneIds], true)
    await nextTick()
    updateNodeInternals(getNodes.value.map((n) => n.id))
    removeSelectedElements()
    const freed = getNodes.value.filter((n) => !n.parentNode) as GraphNode[]
    if (freed.length) addSelectedNodes(freed)
  })
  touch()
  toast(t('已解散分组，内容都留在画布上'))
}

function depthOf(node: GraphNode): number {
  let depth = 0
  let parent = node.parentNode
  const seen = new Set([node.id])
  while (parent && !seen.has(parent)) {
    seen.add(parent)
    depth++
    parent = (findNode(parent) as GraphNode | undefined)?.parentNode
  }
  return depth
}

/**
 * 折叠/展开分组。
 *
 * 只是把子节点 `hidden = true`，不删不改坐标 —— 展开时原样回来。
 * 收起状态记在 `data.collapsed`，跟着节点 data 一起落库，
 * 所以刷新后分组还是收着的（这是用户对「收起」的预期）。
 */
function toggleFold(id: string) {
  if (readonly.value) return
  const group = findNode(id) as GraphNode | undefined
  if (!group || !isGroupNode(group)) return
  const data = group.data as FlowNodeData & { collapsed?: boolean }
  const next = data.collapsed !== true
  void history.batch(async () => {
    data.collapsed = next
    // 子节点递归隐藏：只隐藏直接子节点不够，嵌套分组里的节点还会浮在框外。
    const children = getSelectionTree([group], getNodes.value as GraphNode[]).filter((n) => n.id !== id)
    for (const child of children) updateNode(child.id, { hidden: next })
    // 收起时把框压成一条标题栏高度，否则画布上留一个巨大的空框把别的节点挤开。
    // 原高度先存进 data.foldHeight，展开时原样还回去。
    const style = { ...(typeof group.style === 'object' && group.style ? group.style : {}) } as Record<string, string>
    if (next) {
      ;(data as Record<string, unknown>).foldHeight = group.dimensions.height || 220
      updateNode(id, { style: { ...style, height: '22px' } })
    } else {
      const back = Number((data as Record<string, unknown>).foldHeight || 0) || group.dimensions.height || 220
      updateNode(id, { style: { ...style, height: `${back}px` } })
    }
    await nextTick()
    updateNodeInternals(getNodes.value.map((n) => n.id))
  })
  touch()
}

/** 对齐选中的节点（按包围盒的对齐方式）。 */
function alignSelection(mode: 'left' | 'hcenter' | 'right' | 'top' | 'vcenter' | 'bottom') {
  if (readonly.value) return
  const roots = getSelectionRoots(getSelectedNodes(), getNodes.value as GraphNode[])
  if (roots.length < 2) return
  const left = Math.min(...roots.map((n) => n.computedPosition.x))
  const top = Math.min(...roots.map((n) => n.computedPosition.y))
  const right = Math.max(...roots.map((n) => n.computedPosition.x + n.dimensions.width))
  const bottom = Math.max(...roots.map((n) => n.computedPosition.y + n.dimensions.height))
  const cx = (left + right) / 2
  const cy = (top + bottom) / 2
  void history.batch(async () => {
    for (const node of roots) {
      const parentPos = node.parentNode
        ? ((findNode(node.parentNode) as GraphNode | undefined)?.computedPosition ?? { x: 0, y: 0 })
        : { x: 0, y: 0 }
      let x = node.position.x
      let y = node.position.y
      if (mode === 'left') x = left - parentPos.x
      if (mode === 'hcenter') x = cx - node.dimensions.width / 2 - parentPos.x
      if (mode === 'right') x = right - node.dimensions.width - parentPos.x
      if (mode === 'top') y = top - parentPos.y
      if (mode === 'vcenter') y = cy - node.dimensions.height / 2 - parentPos.y
      if (mode === 'bottom') y = bottom - node.dimensions.height - parentPos.y
      updateNode(node.id, { position: { x, y } })
    }
  })
  touch()
}

// ---------- 复制 / 粘贴 ----------

/**
 * 剪贴板：存的是**节点结构 + 业务数据的深拷贝**。
 *
 * 存引用会让「复制 A、改 A、粘贴」粘贴出改后的内容；
 * 存 id 会在原节点删掉后粘不出来。所以存快照。
 */
let clipNodes: FlowNode[] = []
let clipEdges: Edge[] = []

function copySelected() {
  const selected = getSelectedNodes()
  if (!selected.length) return
  const tree = getSelectionTree(selected, getNodes.value as GraphNode[])
  const ids = new Set(tree.map((node) => node.id))
  clipEdges = getEdges.value.filter((edge) => ids.has(edge.source) && ids.has(edge.target)).map((edge) => ({ ...edge }))
  // emit 是函数，JSON 会丢；恢复时由 attachBridge 重新注入。
  clipNodes = JSON.parse(JSON.stringify(tree.map(({ data, ...rest }) => ({ ...rest, data: { ...data, emit: undefined } })))) as FlowNode[]
  toast(t('已复制 {0} 个节点', String(clipNodes.length)))
}

function pasteNodes() {
  if (!clipNodes.length || readonly.value) return
  if (getNodes.value.length + clipNodes.length > 600 || getEdges.value.length + clipEdges.length > 1200) {
    toast(t('画布已达到容量上限'), true)
    return
  }
  void history.batch(async () => {
    const idMap = new Map<string, string>()
    for (const node of clipNodes) idMap.set(node.id, crypto.randomUUID())
    const clones = clipNodes.map((node) => {
      const data = node.data as FlowNodeData
      return {
        ...node,
        id: idMap.get(node.id)!,
        parentNode: node.parentNode ? (idMap.get(node.parentNode) ?? node.parentNode) : undefined,
        position: node.parentNode && idMap.has(node.parentNode) ? { ...node.position } : { x: node.position.x + 32, y: node.position.y + 32 },
        selected: false,
        data: { ...copiedWorkflowData(data, idMap), runtime: undefined },
      } as FlowNode
    })
    clones.sort((a, b) => (a.parentNode ? 1 : 0) - (b.parentNode ? 1 : 0))
    applyNodes([...getNodes.value, ...clones])
    await nextTick()
    clipEdges = copiedWorkflowEdges(clipEdges, idMap)
    addEdges(clipEdges)
    updateNodeInternals(clones.map((n) => n.id))
    removeSelectedElements()
    const created = clones.flatMap((n) => findNode(n.id) ?? []).filter(Boolean) as GraphNode[]
    if (created.length) addSelectedNodes(created)
    clipNodes = clones
  })
  touch()
  toast(t('已粘贴 {0} 个节点', String(clipNodes.length)))
}

// ---------- 整理 ----------

const arranging = ref(false)
const arrangeUndo = ref<Array<{ id: string; position: XYPosition }> | null>(null)

async function arrangeAll() {
  if (arranging.value || readonly.value) return
  arranging.value = true
  try {
    await history.batch(async () => {
      const result = await arrangeCanvas(flow)
      if (result.arrangedNodeIds.length) arrangeUndo.value = result.snapshot
    })
    touch()
    toast(t('已按上下游关系整理成横向流程'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '整理画布失败', true)
  } finally {
    arranging.value = false
  }
}

function undoArrange() {
  const snapshot = arrangeUndo.value
  if (!snapshot) return
  void history.batch(async () => {
    for (const item of snapshot) {
      if (findNode(item.id)) updateNode(item.id, { position: { ...item.position } })
    }
    arrangeUndo.value = null
  })
  touch()
}

/** 排列选中（浮动工具栏的 水平/垂直/宫格）。 */
function arrangeSelectedWith(mode: 'horizontal' | 'vertical' | 'grid') {
  if (readonly.value) return
  const selected = getSelectedNodes()
  if (selected.length < 2) return
  void history.batch(async () => {
    arrangeSelection(flow, selected, mode)
  })
  touch()
}

/** 给选中的分组统一上色（浮动工具栏的配色板）。 */
function tintGroups(color: string, opacity: number) {
  if (readonly.value) return
  const groups = getSelectedNodes().filter(isGroupNode)
  if (!groups.length) return
  void history.batch(async () => {
    for (const group of groups) {
      updateNode(group.id, {
        data: { ...(group.data as Record<string, unknown>), groupColor: color, groupOpacity: opacity },
      })
    }
  })
  touch()
}

function arrangeSelected() {
  if (readonly.value) return
  const selected = getSelectedNodes()
  if (selected.length < 2) return
  void history.batch(async () => {
    arrangeSelection(flow, selected, 'grid')
  })
  touch()
}

/** 分组框收紧到内容（拖动结束、缩放结束都走它）。 */
function settleEveryGroup() {
  const groups = new Set(getNodes.value.filter(isGroupNode) as GraphNode[])
  if (!groups.size) return
  fitGroupBounds(getNodes.value as GraphNode[], groups)
  void nextTick(() => updateNodeInternals([...groups].map((n) => n.id)))
}

// ---------- 拖拽 ----------

/**
 * 拖动开始：把「当前还在的分组」记下来，松手后统一判归属。
 *
 * 为什么要等松手：边拖边判的话，一旦节点被吸进某个组，坐标就变成相对坐标，
 * 后续判断基于一个已经变了的位置 —— 会被本来不相交的组误吸。
 */
function onNodeDragStart() {
  dragging.value = true
  cut.show = false
}

function onNodeDragStop({ nodes }: { nodes: GraphNode[] }) {
  dragging.value = false
  if (readonly.value) return
  void history.batch(async () => {
    finishGroupDrag(getNodes.value as GraphNode[], nodes)
    await nextTick()
    updateNodeInternals(getNodes.value.map((n) => n.id))
  })
  touch()
}

// ---------- 右键菜单 ----------

const menu = reactive({
  open: false,
  x: 0,
  y: 0,
  trigger: undefined as XYPosition | undefined,
  mode: 'pane' as MenuMode,
  port: undefined as NodeHandle | undefined,
  /** port 模式下从哪个节点拖出来的 */
  from: '',
})

function openMenu(event: MouseEvent | TouchEvent, mode: MenuMode, port?: NodeHandle, fromNode?: string) {
  event.preventDefault()
  event.stopPropagation()
  cut.show = false
  const point = 'changedTouches' in event ? event.changedTouches[0] : event
  if (!point) return
  menu.open = true
  menu.x = point.clientX
  menu.y = point.clientY
  menu.trigger = undefined
  menu.mode = mode
  menu.port = port
  menu.from = fromNode || ''
}

function closeMenu() {
  menu.open = false
  menu.port = undefined
  menu.from = ''
}

function onPaneContextMenu(event: MouseEvent) {
  // 参考项目：空白处右键 = actions 层，选中节点右键 = selection 层。
  // 这里有选中时仍然给 selection（vue-flow 的 selection-context-menu 只在
  // 选区元素上触发，空白处右键应当是 actions）。
  openMenu(event, 'pane')
}

function onSelectionContextMenu({ event }: { event: MouseEvent }) {
  openMenu(event, 'selection')
}

function onPaneClick() {
  if (timelinePicker.value?.from === 'canvas') timelinePicker.value = null
  cut.show = false
  closeMenu()
}

/**
 * 记录「从哪个端口开始拖」。
 *
 * 用 vue-flow 的 `connect-start` 而不是在节点里绑 @pointerdown：
 * 端口是 vue-flow 自己渲染的 `<Handle>`，在节点组件里拿不到稳定的事件，
 * 而 connect-start 恰好把 nodeId / handleId / handleType 都给了。
 */
function onConnectStart(params: { nodeId?: string; handleId?: string | null; handleType?: 'source' | 'target' }) {
  clearPortDrag()
  if (readonly.value || !params.nodeId || !params.handleId) return
  const node = findNode(params.nodeId) as GraphNode | undefined
  if (!node) return
  const dir = params.handleType === 'target' ? 'target' : 'source'
  const handle = (defOf(String(node.type))?.handles || []).find((h) => h.id === params.handleId && h.type === dir)
  if (!handle) return
  pendingPort = { nodeId: params.nodeId, handle }
}

function connectionAtNode(port: PortDrag, nodeId: string): Connection | undefined {
  const node = findNode(nodeId)
  if (!node || node.id === port.nodeId || node.hidden || node.connectable === false) return
  const fromSource = port.handle.type === 'source'
  const native = port.nativeConnection
  if (native && (fromSource ? native.target : native.source) === nodeId && canConnect(native)) return native

  const handles = fromSource ? targetHandles(node.type) : sourceHandles(node.type)
  for (const handle of handles) {
    const connection: Connection = fromSource
      ? { source: port.nodeId, sourceHandle: port.handle.id, target: nodeId, targetHandle: handle.id }
      : { source: nodeId, sourceHandle: handle.id, target: port.nodeId, targetHandle: port.handle.id }
    if (canConnect(connection)) return connection
  }
}

function setConnectionHighlight(node: HTMLElement | null) {
  if (node === highlightedDropNode) return
  highlightedDropNode?.removeAttribute('data-connection-drop')
  node?.setAttribute('data-connection-drop', '')
  highlightedDropNode = node
}

function clearPortDrag() {
  pendingPort = null
  setConnectionHighlight(null)
}

function onConnectionDragMove(event: MouseEvent | TouchEvent) {
  if (!pendingPort) return
  const point = 'touches' in event ? event.touches[0] : event
  const node = point && document.elementFromPoint(point.clientX, point.clientY)?.closest<HTMLElement>('.vue-flow__node')
  setConnectionHighlight(node && connectionAtNode(pendingPort, node.dataset.id || '') ? node : null)
}

/** 鼠标周围点亮背景点阵：CSS 变量给第二层 Background 的径向遮罩用。 */
function onCanvasPointerGlow(event: MouseEvent | TouchEvent) {
  const target = event.currentTarget as HTMLElement | null
  const point = 'touches' in event ? event.touches[0] : event
  if (!target || !point) return
  const rect = target.getBoundingClientRect()
  target.style.setProperty('--cn-pointer-x', `${point.clientX - rect.left}px`)
  target.style.setProperty('--cn-pointer-y', `${point.clientY - rect.top}px`)
}

function onCanvasPointerMove(event: MouseEvent | TouchEvent) {
  if (!appCanvas.value) onCanvasPointerGlow(event)
  onConnectionDragMove(event)
}

function onCanvasPointerLeave() {
  setConnectionHighlight(null)
  const target = shellEl.value?.querySelector<HTMLElement>('.vue-flow')
  target?.style.setProperty('--cn-pointer-x', '-1000px')
  target?.style.setProperty('--cn-pointer-y', '-1000px')
}

function onConnectEnd(event?: MouseEvent | TouchEvent) {
  const pending = pendingPort
  clearPortDrag()
  if (readonly.value || !pending || !event) return
  const point = 'changedTouches' in event ? event.changedTouches[0] : event
  if (!point) return
  const target = document.elementFromPoint(point.clientX, point.clientY)
  const node = target?.closest<HTMLElement>('.vue-flow__node')
  if (node) {
    const connection = connectionAtNode(pending, node.dataset.id || '')
    if (connection) onConnect(connection)
    return
  }
  if (!target?.classList.contains('vue-flow__pane')) return
  if (pending.nativeConnection) {
    onConnect(pending.nativeConnection)
  } else if (pending.handle.type === 'source') {
    openMenu(event, 'port', pending.handle, pending.nodeId)
  }
}

/** 菜单里选了类型 → 在右键位置建节点（port 模式下自动连线）。 */
function onMenuCreate(type: NodeType) {
  const position = screenToFlowCoordinate({ x: menu.x, y: menu.y })
  const from = menu.from
  const handle = menu.port
  closeMenu()
  void createNode(type, position, from && handle ? { nodeId: from, handle } : undefined)
}

// ---------- 上传 ----------

const fileInput = ref<HTMLInputElement | null>(null)
const uploadKind = ref<'image' | 'video' | 'audio' | 'any'>('image')
let uploadPosition: XYPosition = { x: 0, y: 0 }
/** 提示层（视口空提示 + 节点搜索）的句柄，Ctrl+F 走它。 */
const hints = ref<{ open: () => void } | null>(null)
/** 文件导入加载态：大文件解析/上传时显示动画，避免画布像卡死。 */
const fileImporting = ref(false)
const fileImportLabel = ref('')

function pickUpload(kind: 'image' | 'video' | 'audio') {
  closeMenu()
  uploadKind.value = kind
  uploadPosition = screenToFlowCoordinate({ x: menu.x || dimensions.value.width / 2, y: menu.y || dimensions.value.height / 2 })
  if (fileInput.value) {
    fileInput.value.accept = `${kind}/*`
    fileInput.value.click()
  }
}

function pickAnyUpload() {
  openMediaPicker(screenToFlowCoordinate({ x: menu.x || dimensions.value.width / 2, y: menu.y || dimensions.value.height / 2 }))
}

function openMediaPicker(position: XYPosition) {
  closeMenu()
  uploadKind.value = 'any'
  uploadPosition = position
  if (fileInput.value) {
    fileInput.value.accept = 'image/*,video/*,audio/*,.txt,.doc,.docx,.md,.markdown,.json,.csv'
    fileInput.value.click()
  }
}

type CanvasFileKind = 'image' | 'video' | 'audio' | 'document' | 'unsupported'

function canvasFileKind(file: File): CanvasFileKind {
  const ext = file.name.split('.').pop()?.toLowerCase() || ''
  const type = String(file.type || '').toLowerCase()
  if (type.startsWith('image/') || ['png', 'jpg', 'jpeg', 'webp', 'gif', 'bmp', 'svg', 'avif'].includes(ext)) return 'image'
  if (type.startsWith('video/') || ['mp4', 'mov', 'webm', 'mkv', 'm4v'].includes(ext)) return 'video'
  if (type.startsWith('audio/') || ['mp3', 'wav', 'm4a', 'aac', 'ogg', 'flac'].includes(ext)) return 'audio'
  if (['txt', 'docx', 'md', 'markdown', 'json', 'csv'].includes(ext)) return 'document'
  return 'unsupported'
}

async function readDocumentText(file: File): Promise<string> {
  const ext = file.name.split('.').pop()?.toLowerCase() || ''
  if (ext === 'doc') throw new Error('旧版 DOC 暂不支持，请另存为 DOCX 后再拖入')
  if (ext === 'txt' || ext === 'docx') return (await readStoryFile(file)).text
  if (file.size > 10 * 1024 * 1024) throw new Error('文档不能超过 10 MB')
  const text = await file.text()
  if (!text.trim()) throw new Error('文档没有可导入的文字')
  if (text.length > 1000000) throw new Error('文档正文不能超过 100 万字')
  return text
}

/** 把拖入/选中的文件统一变成画布节点；媒体走后台上传，文档在本地解析。 */
async function importFilesToCanvas(files: File[], position: XYPosition) {
  if (!files.length || readonly.value) return
  if (getNodes.value.length >= 600) {
    toast(t('画布已达到容量上限'), true)
    return
  }
  const room = Math.max(0, 600 - getNodes.value.length)
  const list = files.slice(0, room)
  if (files.length > room) toast(t('画布节点数已达上限，超过的文件已跳过'), true)
  if (!list.length) return
  const startedAt = performance.now()
  fileImporting.value = true
  busy.value = true
  const nodes: FlowNode[] = []
  try {
    for (const [index, file] of list.entries()) {
      fileImportLabel.value = t('正在导入 {0}…', file.name)
      await nextTick()
      const pos = { x: Math.round(position.x + index * 36), y: Math.round(position.y + index * 36) }
      const kind = canvasFileKind(file)
      try {
        if (kind === 'unsupported') {
          throw new Error(`不支持的文件类型：${file.name}`)
        }
        if (kind === 'document') {
          const text = await readDocumentText(file)
          const outputs: NodeOutputs = { text: { dataType: 'STRING', value: text } }
          nodes.push(
            workflowNode('remote-textNode', file.name.slice(0, 200), pos, {
              outputs,
              ...outputsToFields(outputs),
            } as Partial<FlowNodeData>),
          )
          continue
        }
        const { url } = await uploadMedia(kind, file)
        const mimeType = file.type || `${kind}/octet-stream`
        const nodeType: NodeType =
          kind === 'image' ? 'remote-imageNode' : kind === 'video' ? 'remote-videoNode' : 'remote-audioNode'
        const port = kind === 'image' ? 'image' : kind === 'video' ? 'video' : 'audio'
        const dataType = kind === 'image' ? 'IMAGE' : kind === 'video' ? 'VIDEO' : 'AUDIO'
        const outputs: NodeOutputs = {
          [port]: { dataType, value: { url, mimeType } },
        }
        nodes.push(
          workflowNode(nodeType, file.name.slice(0, 200), pos, {
            outputs,
            ...outputsToFields(outputs),
          } as Partial<FlowNodeData>),
        )
      } catch (err) {
        toast(err instanceof Error ? err.message : `导入失败：${file.name}`, true)
      }
    }
    if (nodes.length) await appendWorkflow(nodes, [])
  } finally {
    // 小文件也可能几十毫秒就完成；至少让转圈动画露一下脸，避免看起来什么都没发生。
    const remain = 260 - (performance.now() - startedAt)
    if (remain > 0) await new Promise((resolve) => setTimeout(resolve, remain))
    fileImporting.value = false
    fileImportLabel.value = ''
    busy.value = false
  }
}

async function onFilePicked(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file || readonly.value) return
  await importFilesToCanvas([file], uploadPosition)
}

async function onCanvasDrop(event: DragEvent) {
  if (!event.dataTransfer?.files?.length || readonly.value) return
  const target = event.target as HTMLElement | null
  // 节点内部有自己的拖放处理（图片/视频/音频上传），不要重复建节点。
  if (target?.closest('.cn3-node, dialog, .cnp-lib')) return
  const files = Array.from(event.dataTransfer.files)
  const position = screenToFlowCoordinate({ x: event.clientX, y: event.clientY })
  await importFilesToCanvas(files, position)
}

// ---------- 工具节点：把拉片结果铺到画布 ----------

/**
 * 把拉片结果铺到画布。
 *
 * 必须遵守后端的两条硬限制（见 server/internal/canvas/canvas.go::normalize2）：
 *   1. 节点 width / height 会被 clamp 到 **0–1200**，超过就截断 ——
 *      分组框一旦超过 1200，会出现「框比内容小、子节点跑到框外面」；
 *   2. 画布最多 600 个节点、1200 条连线。
 * 所以这里是「按 1200 宽装箱、装不下就开第二个分组、超过上限就截断」，
 * 而不是一把把全部镜头铺出去。
 */
const FRAME_CELL_W = 200
const FRAME_CELL_H = 168
const FRAME_GAP = 16
const FRAME_GROUP_MAX_W = 1160
const FRAME_GROUP_MAX_H = 1160
const CANVAS_NODE_LIMIT = 590

async function openTool(nodeId: string, tool: string) {
  if (tool !== 'frames') return
  const node = findNode(nodeId) as GraphNode | undefined
  if (!node) return
  const data = node.data as FlowNodeData
  const result = (data as Record<string, unknown>).result as
    | { scenes?: Array<{ index: number; start: number; end: number; image: string }> }
    | undefined
  const scenes = (result?.scenes || []).filter((scene) => !!scene.image)
  if (!scenes.length) {
    toast(t('还没有可铺的关键帧'), true)
    return
  }

  const room = Math.max(0, CANVAS_NODE_LIMIT - getNodes.value.length)
  const usable = scenes.slice(0, room)
  if (!usable.length) {
    toast(t('画布节点数已达上限，先删掉一些再铺'), true)
    return
  }

  const cols = Math.max(1, Math.floor((FRAME_GROUP_MAX_W - FRAME_GAP) / (FRAME_CELL_W + FRAME_GAP)))
  const rowsPerGroup = Math.max(1, Math.floor((FRAME_GROUP_MAX_H - FRAME_GAP - 22) / (FRAME_CELL_H + FRAME_GAP)))
  const perGroup = cols * rowsPerGroup

  const originX = node.computedPosition.x + node.dimensions.width + 120
  const originY = node.computedPosition.y
  const groups: FlowNode[] = []
  const images: FlowNode[] = []

  usable.forEach((scene, index) => {
    const groupIndex = Math.floor(index / perGroup)
    const inGroup = index % perGroup
    const col = inGroup % cols
    const row = Math.floor(inGroup / cols)
    const groupId = `frames-${nodeId}-${groupIndex}`

    if (inGroup === 0) {
      const count = Math.min(perGroup, usable.length - groupIndex * perGroup)
      const groupCols = Math.min(cols, count)
      const groupRows = Math.ceil(count / cols)
      groups.push({
        id: groupId,
        type: GROUP_TYPE,
        position: { x: originX + groupIndex * (FRAME_GROUP_MAX_W + 80), y: originY },
        style: {
          width: `${groupCols * FRAME_CELL_W + (groupCols + 1) * FRAME_GAP}px`,
          height: `${groupRows * FRAME_CELL_H + (groupRows + 1) * FRAME_GAP + 22}px`,
        },
        data: {
          ...emptyData(GROUP_TYPE),
          label: groupIndex === 0 ? t('拉片镜头') : t('拉片镜头 {0}', String(groupIndex + 1)),
          collapsed: false,
        } as FlowNodeData,
        connectable: false,
        expandParent: false,
      })
    }

    const mm = String(Math.floor(scene.start / 60)).padStart(2, '0')
    const ss = String(Math.floor(scene.start % 60)).padStart(2, '0')
    images.push({
      id: `frame-${nodeId}-${index}`,
      type: 'remote-imageNode',
      parentNode: groupId,
      expandParent: false,
      position: { x: FRAME_GAP + col * (FRAME_CELL_W + FRAME_GAP), y: 22 + FRAME_GAP + row * (FRAME_CELL_H + FRAME_GAP) },
      style: { width: `${FRAME_CELL_W}px` },
      data: {
        ...emptyData('remote-imageNode'),
        label: `${t('镜头')} ${index + 1} · ${mm}:${ss}`,
        outputs: {
          image: { dataType: 'IMAGE', value: { url: scene.image, mimeType: 'image/jpeg' } },
        },
      } as FlowNodeData,
    } as FlowNode)
  })

  await history.batch(async () => {
    applyNodes([...getNodes.value, ...groups, ...images])
    await nextTick()
    updateNodeInternals([...groups, ...images].map((n) => n.id))
  })
  touch()
  const skipped = scenes.length - usable.length
  toast(
    skipped > 0
      ? t('已铺 {0} 个镜头，超出画布上限的 {1} 个未铺').replace('{0}', String(usable.length)).replace('{1}', String(skipped))
      : t('已把 {0} 个镜头铺到画布').replace('{0}', String(usable.length)),
  )
  void fitView({ padding: 0.2, duration: 260 })
}

// ---------- 3D 导演台：导出铺节点 ----------

const EXPORT_NODE_LIMIT = 590

const EXPORT_SIZE = {
  image: { width: 240 * (16 / 9) + 18, height: 320 },
  video: { width: 480, height: 340 },
  audio: NODE_DEFS['remote-audioNode'],
  text: { width: 360, height: 420 },
  gap: 24,
}

/**
 * 在源节点右侧找一块垂直空位。
 *
 * 每张截图/每段参考视频都从同一个 x 开始纵向铺；如果每次都从源节点的 y
 * 开始，第二次导出会和第一次完全重叠，用户只看到一个节点。这里扫描已有
 * 节点，把新内容放到它们下面。
 */
function findFreeStackY(startX: number, width: number, desiredY: number) {
  const gap = 24
  let y = desiredY
  for (const node of getNodes.value) {
    const nodeX = node.computedPosition.x
    const nodeWidth =
      node.dimensions?.width ||
      Number.parseFloat(String((node.style as { width?: string } | undefined)?.width || '')) ||
      300
    if (nodeX >= startX + width || nodeX + nodeWidth <= startX) continue
    const nodeHeight =
      node.dimensions?.height ||
      Number.parseFloat(String((node.style as { height?: string } | undefined)?.height || '')) ||
      400
    y = Math.max(y, node.computedPosition.y + nodeHeight + gap)
  }
  return y
}

/**
 * 三维导演台截图落画布：上传图片，在源节点右侧纵向铺图片节点。
 *
 * ????? URL ????????????????
 */
async function placeImageFiles(
  nodeId: string,
  items: Array<{ file: File; label: string }>,
  signal: AbortSignal,
  onNode?: () => void,
  grid = false,
): Promise<Array<{ url: string; label: string }>> {
  if (!items.length) return []
  const origin = findNode(nodeId) as GraphNode | undefined
  if (!origin) throw new Error(t(grid ? '找不到原图节点' : '找不到当前节点，请重新打开导演台后再截图'))
  const room = Math.max(0, EXPORT_NODE_LIMIT - getNodes.value.length)
  if (room <= 0 || grid && room < items.length) throw new Error(t('画布已达到容量上限'))

  const take = items.slice(0, room)
  const created: FlowNode[] = []
  const outputs: Array<{ url: string; label: string }> = []
  const startX = origin.computedPosition.x + (origin.dimensions.width || 622) + 80
  const stepX = EXPORT_SIZE.image.width + EXPORT_SIZE.gap
  const stepY = EXPORT_SIZE.image.height + EXPORT_SIZE.gap
  const startY = findFreeStackY(startX, grid ? stepX * 3 : EXPORT_SIZE.image.width, origin.computedPosition.y)
  for (const item of take) {
    signal.throwIfAborted()
    const { url } = await uploadMedia('image', item.file, signal)
    signal.throwIfAborted()
    const output: NodeOutputs[string] = {
      dataType: 'IMAGE',
      value: { url, mimeType: item.file.type || 'image/png' },
    }
    const node: FlowNode = {
      id: crypto.randomUUID(),
      type: 'remote-imageNode',
      position: {
        x: Math.round(startX + (grid ? (created.length % 3) * stepX : 0)),
        y: Math.round(startY + (grid ? Math.floor(created.length / 3) : created.length) * stepY),
      },
      style: { width: `${EXPORT_SIZE.image.width}px`, height: `${EXPORT_SIZE.image.height}px` },
      data: {
        ...emptyData('remote-imageNode'),
        label: item.label,
        imageUrl: url,
        outputs: { image: output },
        ...outputsToFields({ image: output }),
      } as FlowNodeData,
    }
    created.push(node)
    outputs.push({ url, label: item.label })
    onNode?.()
  }
  if (!created.length) return []
  if (grid && (disposed || readonly.value || !findNode(nodeId))) throw new Error(t('画布当前不可编辑'))
  if (grid && getNodes.value.length + created.length > EXPORT_NODE_LIMIT) throw new Error(t('画布已达到容量上限'))
  await history.batch(async () => {
    applyNodes([...getNodes.value, ...created])
    await nextTick()
    updateNodeInternals(created.map((n) => n.id))
  })
  touch()
  toast(t(grid ? '已将 {0} 张切分图片放到画布' : '已把 {0} 张截图铺到画布', created.length))
  void fitView({ padding: 0.2, duration: 260, nodes: created.map((n) => n.id) })
  return outputs
}

/**
 * 视频节点「截帧」：图片已经在节点里上传完，这里只负责在源节点右侧铺图片节点。
 *
 * 与 placeImageFiles 分开的原因：
 *   - 截帧的尺寸来自真实视频帧，不能套 3D 截图的固定竖版尺寸；
 *   - 上传错误要在视频节点里 toast（用户正盯着那个节点），这里不重复提示。
 */
async function placeImageUrlsFromVideo(
  nodeId: string,
  items: Array<{ url: string; label: string; width?: number; height?: number }>,
): Promise<void> {
  if (!items.length) return
  const origin = findNode(nodeId) as GraphNode | undefined
  if (!origin) throw new Error(t('找不到当前视频节点'))
  const room = Math.max(0, EXPORT_NODE_LIMIT - getNodes.value.length)
  if (room <= 0) {
    toast(t('画布节点数已达上限，先删掉一些再截帧'), true)
    return
  }

  const take = items.slice(0, room)
  const created: FlowNode[] = []
  const startX = origin.computedPosition.x + (origin.dimensions.width || 320) + 80
  let y = findFreeStackY(startX, 360, origin.computedPosition.y)
  for (const item of take) {
    const output: NodeOutputs[string] = {
      dataType: 'IMAGE',
      value: { url: item.url, mimeType: 'image/jpeg' },
    }
    const size = frameNodeSize(item.width, item.height)
    const node: FlowNode = {
      id: crypto.randomUUID(),
      type: 'remote-imageNode',
      position: { x: Math.round(startX), y: Math.round(y) },
      style: { width: `${size.width}px`, height: `${size.height}px` },
      data: {
        ...emptyData('remote-imageNode'),
        label: item.label,
        imageUrl: item.url,
        outputs: { image: output },
        ...outputsToFields({ image: output }),
      } as FlowNodeData,
    }
    created.push(node)
    y += size.height + EXPORT_SIZE.gap
  }
  if (!created.length) return
  await history.batch(async () => {
    applyNodes([...getNodes.value, ...created])
    await nextTick()
    updateNodeInternals(created.map((n) => n.id))
  })
  touch()
  void fitView({ padding: 0.2, duration: 260, nodes: created.map((n) => n.id) })
}

/** 截帧节点的显示尺寸：按真实帧比例装进 400×420，另加图片节点 12px 内边距。 */
function frameNodeSize(width?: number, height?: number): { width: number; height: number } {
  const w = Number(width) || 0
  const h = Number(height) || 0
  if (w <= 0 || h <= 0) return { width: 320, height: 204 }
  const scale = Math.min(400 / w, 420 / h)
  return {
    width: Math.max(180, Math.round(w * scale)) + 24,
    height: Math.max(120, Math.round(h * scale)) + 24,
  }
}

/**
 * 三维导演台参考视频落画布：上传 MP4，在源节点右侧铺视频节点。
 *
 * 这些视频节点是「白模参考视频」——用户把它们接到视频生成节点的
 * `in` 端口，后端会按 video-reference 模式送给模型。
 */
async function placeVideoFiles(
  nodeId: string,
  items: Array<{ file: File; label: string }>,
  signal: AbortSignal,
  onNode?: () => void,
): Promise<Array<{ url: string; label: string }>> {
  if (!items.length) return []
  const origin = findNode(nodeId) as GraphNode | undefined
  if (!origin) throw new Error(t('找不到当前节点，请重新打开导演台后再导出'))
  const room = Math.max(0, EXPORT_NODE_LIMIT - getNodes.value.length)
  if (room <= 0) throw new Error(t('画布节点数已达上限，先删掉一些再导出'))

  const take = items.slice(0, room)
  const created: FlowNode[] = []
  const outputs: Array<{ url: string; label: string }> = []
  const startX = origin.computedPosition.x + (origin.dimensions.width || 622) + 80
  let y = findFreeStackY(startX, EXPORT_SIZE.video.width, origin.computedPosition.y)
  for (const item of take) {
    signal.throwIfAborted()
    const { url } = await uploadMedia('video', item.file)
    signal.throwIfAborted()
    const output: NodeOutputs[string] = {
      dataType: 'VIDEO',
      value: { url, mimeType: item.file.type || 'video/mp4' },
    }
    const node: FlowNode = {
      id: crypto.randomUUID(),
      type: 'remote-videoNode',
      position: { x: Math.round(startX), y: Math.round(y) },
      style: { width: `${EXPORT_SIZE.video.width}px`, height: `${EXPORT_SIZE.video.height}px` },
      data: {
        ...emptyData('remote-videoNode'),
        label: item.label,
        outputs: { video: output },
        ...outputsToFields({ video: output }),
      } as FlowNodeData,
    }
    created.push(node)
    outputs.push({ url, label: item.label })
    y += EXPORT_SIZE.video.height + EXPORT_SIZE.gap
    onNode?.()
  }
  if (!created.length) return []
  await history.batch(async () => {
    applyNodes([...getNodes.value, ...created])
    await nextTick()
    updateNodeInternals(created.map((n) => n.id))
  })
  touch()
  toast(t('已把 {0} 段参考视频铺到画布，连到视频生成节点即可当动作参考').replace('{0}', String(created.length)))
  void fitView({ padding: 0.2, duration: 260, nodes: created.map((n) => n.id) })
  return outputs
}

/**
 * 视频节点分离出来的音轨落画布：上传 WAV，在源节点右侧铺音频节点。
 *
 * 音频节点是独立素材，用户可以把它的 audio 口接到视频生成节点的音频输入，
 * 也可以只当配音/背景音素材用。
 */
async function placeAudioFiles(
  nodeId: string,
  items: Array<{ file: File; label: string }>,
  signal: AbortSignal,
  onNode?: () => void,
): Promise<Array<{ url: string; label: string }>> {
  if (!items.length) return []
  const origin = findNode(nodeId) as GraphNode | undefined
  if (!origin) throw new Error(t('找不到当前视频节点，请刷新画布后再试'))
  const room = Math.max(0, EXPORT_NODE_LIMIT - getNodes.value.length)
  if (room <= 0) throw new Error(t('画布节点数已达上限，先删掉一些再分离音频'))

  const take = items.slice(0, room)
  const created: FlowNode[] = []
  const outputs: Array<{ url: string; label: string }> = []
  const startX = origin.computedPosition.x + (origin.dimensions.width || 480) + 80
  let y = findFreeStackY(startX, EXPORT_SIZE.audio.width, origin.computedPosition.y)
  for (const item of take) {
    signal.throwIfAborted()
    const { url } = await uploadMedia('audio', item.file)
    signal.throwIfAborted()
    const output: NodeOutputs[string] = {
      dataType: 'AUDIO',
      value: { url, mimeType: item.file.type || 'audio/wav' },
    }
    const node: FlowNode = {
      id: crypto.randomUUID(),
      type: 'remote-audioNode',
      position: { x: Math.round(startX), y: Math.round(y) },
      style: { width: `${EXPORT_SIZE.audio.width}px`, height: `${EXPORT_SIZE.audio.height}px` },
      data: {
        ...emptyData('remote-audioNode'),
        label: item.label,
        outputs: { audio: output },
        ...outputsToFields({ audio: output }),
      } as FlowNodeData,
    }
    created.push(node)
    outputs.push({ url, label: item.label })
    y += EXPORT_SIZE.audio.height + EXPORT_SIZE.gap
    onNode?.()
  }
  if (!created.length) return []
  await history.batch(async () => {
    applyNodes([...getNodes.value, ...created])
    await nextTick()
    updateNodeInternals(created.map((n) => n.id))
  })
  touch()
  toast(t('已把 {0} 条音频铺到画布').replace('{0}', String(created.length)))
  void fitView({ padding: 0.2, duration: 260, nodes: created.map((n) => n.id) })
  return outputs
}

/** 分离结果一起落画布，撤销一次即可移除本次产出的所有节点。 */
async function placeSeparatedMedia(
  nodeId: string,
  audio: { url: string; label: string },
  video?: { url: string; label: string },
): Promise<void> {
  if (readonly.value) throw new Error(t('项目已归档，请先恢复'))
  const origin = findNode(nodeId) as GraphNode | undefined
  if (!origin) throw new Error(t('找不到当前视频节点，请刷新画布后再试'))
  const count = video ? 2 : 1
  if (getNodes.value.length + count > CANVAS_NODE_LIMIT) {
    throw new Error(t('画布空间不足，请为分离结果留出节点位置'))
  }
  const startX = origin.computedPosition.x + (origin.dimensions.width || 480) + 80
  const audioSize = EXPORT_SIZE.audio
  const videoSize = NODE_DEFS['remote-videoNode']
  const width = video ? Math.max(audioSize.width, videoSize.width) : audioSize.width
  const y = findFreeStackY(startX, width, origin.computedPosition.y)

  function mediaNode(item: { url: string; label: string }, kind: 'audio' | 'video', top: number): FlowNode {
    const type = kind === 'video' ? 'remote-videoNode' : 'remote-audioNode'
    const size = kind === 'video' ? videoSize : audioSize
    const outputs: NodeOutputs = kind === 'video'
      ? { video: { dataType: 'VIDEO', value: { url: item.url, mimeType: 'video/mp4' } } }
      : { audio: { dataType: 'AUDIO', value: { url: item.url, mimeType: 'audio/mpeg' } } }
    return {
      id: crypto.randomUUID(),
      type,
      position: { x: Math.round(startX), y: Math.round(top) },
      style: { width: `${size.width}px`, height: `${size.height}px` },
      data: {
        ...emptyData(type),
        label: item.label,
        outputs,
        ...outputsToFields(outputs),
      },
    }
  }
  const created = [mediaNode(audio, 'audio', y)]
  if (video) created.push(mediaNode(video, 'video', y + audioSize.height + EXPORT_SIZE.gap))
  await history.batch(async () => {
    applyNodes([...getNodes.value, ...created])
    await nextTick()
    updateNodeInternals(created.map((n) => n.id))
  })
  touch()
  void fitView({ padding: 0.2, duration: 260, nodes: [nodeId, ...created.map((n) => n.id)] })
}

// ---------- 空态 ----------

const isEmpty = computed(() => ready.value && getNodes.value.length === 0)

/** 空态卡片：按 Toonflow 的菜单顺序，去掉分组（分组要选两个节点才有意义）。 */
const emptyTypes = computed(() => NODE_ORDER.filter((type) => defOf(type)?.handles.length))

// ---------- 快捷键 ----------

function onKeydown(event: KeyboardEvent) {
  // 导演台是 Teleport 到 body 的全屏 Shadow DOM 覆盖层，事件 target 到 window
  // 时会被重定向成 host，不能靠 target.tagName 判断是否在输入。导演台打开期间
  // 画布快捷键（尤其 Delete / Ctrl+C / Ctrl+V）必须全部让位给导演台自己。
  if (restoringMedia.value || document.querySelector('[data-director-overlay], [data-timeline-workspace], [data-image-angle-editor]')) return
  const target = event.target as HTMLElement | null
  const typing = ['INPUT', 'TEXTAREA', 'SELECT'].includes(target?.tagName || '') || target?.isContentEditable === true
  const modal = !!document.querySelector('dialog[open]')
  const mod = event.ctrlKey || event.metaKey
  const key = event.key.toLowerCase()

  if (mod && key === 's') {
    event.preventDefault()
    void persist()
    return
  }
  if (target?.closest('.cn3-workflow-dialog') || modal) return
  // 撤销 / 重做：Ctrl+Z、Ctrl+Shift+Z、Ctrl+Y 三种习惯都认
  if (!typing && mod && key === 'z') {
    event.preventDefault()
    void changeHistory(event.shiftKey)
    return
  }
  if (!typing && mod && key === 'y') {
    event.preventDefault()
    void changeHistory(true)
    return
  }
  if (!typing && mod && key === 'c') {
    if (!selectedCount.value) return
    event.preventDefault()
    copySelected()
    return
  }
  if (!typing && mod && key === 'v') {
    if (!clipNodes.length) return
    event.preventDefault()
    pasteNodes()
    return
  }
  if (!typing && mod && key === 'd') {
    event.preventDefault()
    duplicateSelected()
    return
  }
  // Shift 版必须排在普通版前面：按住 Shift 时 key 仍是 'g'，
  // 先判 Ctrl+G 会把「解散」当成「再建一个分组」。
  if (!typing && mod && event.shiftKey && key === 'g') {
    event.preventDefault()
    ungroupSelected()
    return
  }
  if (!typing && mod && key === 'g') {
    event.preventDefault()
    groupSelected()
    return
  }
  if (!typing && mod && key === 'a') {
    event.preventDefault()
    removeSelectedElements()
    addSelectedNodes(getNodes.value as GraphNode[])
    nodesSelectionActive.value = true
    return
  }
  // Ctrl+F 打开节点搜索：节点一多，靠肉眼看画布找不现实。
  if (!typing && mod && key === 'f') {
    event.preventDefault()
    hints.value?.open()
    return
  }
  if (event.key === 'Escape') {
    if (preview.value) preview.value = ''
    else if (aiOpen.value) closeAiChat()
    else if (menu.open) closeMenu()
    else if (timelinePicker.value?.from === 'canvas') timelinePicker.value = null
    else if (sidePanel.value) sidePanel.value = null
    else if (cut.show) cut.show = false
    else removeSelectedElements()
    return
  }
  if (typing || target?.closest('.cn-sidebar')) return
  if (event.key === 'Delete' || event.key === 'Backspace') {
    event.preventDefault()
    removeSelected()
    return
  }
  if (event.code === 'Space') {
    if (target?.closest('button, a, video, audio')) return
    // 空格按住 → 抓手，左键拖动即平移。
    event.preventDefault()
    handMode.value = true
    return
  }
  if (key === 'v' && !mod) {
    handMode.value = false
    return
  }
  if (key === 'h' && !mod) {
    handMode.value = true
  }
}

function onKeyup(event: KeyboardEvent) {
  if (event.code === 'Space') handMode.value = false
}

/** 切走窗口时收不到 keyup，空格状态会一直挂着 —— 失焦复位。 */
function onBlur() {
  handMode.value = false
  clearPortDrag()
}

// ---------- 顶栏 ----------

const saveLabel = computed(() => {
  switch (saveState.value) {
    case 'pending':
      return t('待保存')
    case 'saving':
      return t('保存中…')
    case 'error':
      return t('保存失败')
    default:
      return t('已保存')
  }
})

const nodeCount = computed(() => getNodes.value.filter((n) => !isGroupNode(n as GraphNode)).length)
const aiChatNodes = computed(() =>
  getNodes.value
    .filter((n) => !isGroupNode(n as GraphNode))
    .map((n) => {
      const data = n.data as FlowNodeData | undefined
      const outputs = data?.outputs || {}
      let preview = ''
      let previewKind: 'image' | 'video' | 'audio' | undefined
      for (const [port, kind] of [
        ['image', 'image'],
        ['video', 'video'],
        ['audio', 'audio'],
      ] as const) {
        const out = outputs[port]
        if (!out || out.dataType === 'STRING') continue
        const url = (out.value as { url?: string } | undefined)?.url
        if (!url) continue
        preview = mediaUrl(url)
        previewKind = kind
        break
      }
      return {
        id: n.id,
        label: String(data?.label || defOf(n.type)?.label || n.type || n.id),
        type: String(n.type || ''),
        preview,
        previewKind,
        voiceCharacter: data?.voiceCharacter,
      }
    }),
)

// ---------- 大图 / 视频预览 ----------

const preview = ref('')
const explicitPreviewKind = ref<CanvasSidebarMedia['kind']>()

const previewKind = computed<'image' | 'video' | 'audio'>(() => {
  if (explicitPreviewKind.value) return explicitPreviewKind.value
  const url = preview.value.split('?')[0].toLowerCase()
  if (/\.(mp4|webm|mov|mkv)$/.test(url)) return 'video'
  if (/\.(mp3|wav|m4a|aac|ogg)$/.test(url)) return 'audio'
  return 'image'
})

const previewSrc = computed(() => (preview.value ? mediaUrl(preview.value) : ''))

function showPreview(url: string, kind?: CanvasSidebarMedia['kind']) {
  explicitPreviewKind.value = kind
  preview.value = url
}

function previewFallback(event: Event) {
  const media = event.currentTarget as HTMLImageElement | HTMLVideoElement | HTMLAudioElement
  const fallback = mediaFallback(preview.value)
  if (fallback && fallback !== media.getAttribute('src')) preview.value = fallback
}

// ---------- 左侧栏 ----------

function sidebarNodePosition(): XYPosition {
  const shell = shellEl.value?.getBoundingClientRect()
  if (!shell) return { x: 0, y: 0 }
  const panel = shellEl.value?.querySelector('#canvas-side-panel')?.getBoundingClientRect()
  const left = panel && shell.right - panel.right >= 200 ? panel.right : shell.left
  const position = screenToFlowCoordinate({ x: (left + shell.right) / 2, y: (shell.top + shell.bottom) / 2 })
  return { x: Math.max(-60000, Math.min(position.x, 60000)), y: Math.max(-60000, Math.min(position.y, 60000)) }
}

function createSidebarNode(type: NodeType) {
  if (getNodes.value.length >= 600) {
    toast(t('画布已达到容量上限'), true)
    return
  }
  const position = sidebarNodePosition()
  sidePanel.value = null
  shellEl.value?.focus({ preventScroll: true })
  void createNode(type, position)
}

function uploadSidebarMedia() {
  if (getNodes.value.length >= 600) {
    toast(t('画布已达到容量上限'), true)
    return
  }
  const position = sidebarNodePosition()
  sidePanel.value = null
  openMediaPicker(position)
}

function previewAiNode(node: { id: string; preview?: string; previewKind?: 'image' | 'video' | 'audio' }) {
  if (node.preview) {
    showPreview(node.preview, node.previewKind)
    return
  }
  void locateSidebarNode(node.id)
}

async function locateSidebarNode(id: string) {
  const node = findNode(id)
  if (!node) return
  let visible = node
  const seen = new Set([node.id])
  while (visible.hidden && visible.parentNode && !seen.has(visible.parentNode)) {
    const parent = findNode(visible.parentNode)
    if (!parent) break
    seen.add(parent.id)
    visible = parent
  }
  sidePanel.value = null
  shellEl.value?.focus({ preventScroll: true })
  removeSelectedElements()
  addSelectedNodes([visible])
  nodesSelectionActive.value = false
  await nextTick()
  void fitView({ nodes: [visible.id], padding: 0.35, maxZoom: 1.25, duration: 240 })
}

async function insertSidebarMedia(item: CanvasSidebarMedia) {
  const picker = timelinePicker.value
  if (picker?.from === 'library') {
    if (item.kind !== picker.kind) { toast(t('请选择对应类型的视频或音频素材'), true); return }
    timelinePicker.value = null
    sidePanel.value = null
    await addTimelineMedia(picker.id, { ...item, kind: picker.kind }, picker.addClip)
    return
  }
  if (!ready.value || readonly.value || running.value) return
  if (getNodes.value.length >= 600) {
    toast(t('画布已达到容量上限'), true)
    return
  }
  const type = { image: 'remote-imageNode', video: 'remote-videoNode', audio: 'remote-audioNode' } as const
  const dataType = { image: 'IMAGE', video: 'VIDEO', audio: 'AUDIO' } as const
  const outputs: NodeOutputs = { [item.kind]: { dataType: dataType[item.kind], value: { url: item.url, mimeType: '' } } }
  const node = workflowNode(type[item.kind], Array.from(item.label || t('素材')).slice(0, 200).join(''), sidebarNodePosition(), {
    outputs, ...outputsToFields(outputs),
  })
  sidePanel.value = null
  shellEl.value?.focus({ preventScroll: true })
  await appendWorkflow([node], [])
  void persist()
}

async function restoreHistoryItem(id: string) {
  if (!ready.value || readonly.value || restoringMedia.value || running.value || busy.value) return
  await persist()
  const current = project.value
  if (!current || disposed || readonly.value || restoringMedia.value || running.value || busy.value) return
  if (dirtyFlag.value) {
    toast(t('请先保存画布再恢复素材'), true)
    return
  }
  restoringMedia.value = id
  try {
    const result = await restoreCanvasMedia(current.id, id, current.revision)
    if (disposed) return
    const originalEdges = new Set(getEdges.value.map((edge) => edge.id))
    const restored = toFlow(result.project.canvas).find((node) => node.id === result.nodeId)
    project.value = result.project
    store.current = result.project
    await history.batch(async () => {
      const node = restored && findNode(restored.id)
      if (restored && !node) {
        applyNodes([...getNodes.value, restored])
        await nextTick()
        updateNodeInternals([restored.id])
      } else if (restored && node) {
        Object.assign(node.data, {
          outputs: restored.data?.outputs,
          ...outputsToFields(restored.data?.outputs),
        })
      }
      const edges = edgesToFlow(result.project.canvas).filter((edge) => !originalEdges.has(edge.id))
      if (edges.length) addEdges(edges)
    })
    savedCanvasContent = canvasContentKey(snapshotCanvas())
    await locateSidebarNode(result.nodeId)
    toast(t('素材已恢复到画布'))
  } catch (err) {
    if (err instanceof ApiClientError) {
      try {
        const fresh = await fetchCanvasProject()
        if (!disposed && !dirtyFlag.value && project.value?.revision === current.revision) {
          project.value = fresh
          store.current = fresh
          applyCanvas(fresh.canvas)
          savedCanvasContent = canvasContentKey(snapshotCanvas())
        }
      } catch { /* Preserve the restore error. */ }
    }
    toast(err instanceof Error ? err.message : t('恢复失败'), true)
  } finally {
    restoringMedia.value = ''
    if (!disposed && dirtyFlag.value) void persist()
  }
}

// ---------- 左上菜单：项目名 / 画布切换 ----------

/**
 * 画布切换列表：本项目「项目 = 一份画布」，所以列项目列表。
 * 不造假数据 —— 列表没拉过就是只有当前这一个。
 */
const canvasSwitcher = computed(() =>
  (store.list || []).map((item) => ({
    id: item.id,
    title: item.title,
    updatedAt: item.updatedAt,
  })),
)
/** 就地改项目名（左上输入框失焦 / 回车触发）。 */
async function renameProject(title: string) {
  const p = project.value
  if (!p || readonly.value) return
  const next = title.trim()
  if (!next || next === p.title) return
  try {
    const saved = await store.rename(p.id, next)
    if (saved) {
      project.value = { ...p, title: saved.title }
      if (store.current?.id === p.id) store.current = { ...store.current, title: saved.title }
    }
    toast(t('已重命名'))
  } catch (err) {
    toast(err instanceof Error ? err.message : t('重命名失败'), true)
  }
}

/** 切到另一份画布：先把当前画布落库，再跳路由。 */
async function switchCanvas(id: string) {
  if (!id || id === project.value?.id) return
  await persist()
  if (dirtyFlag.value) {
    toast(t(running.value ? '任务完成后会保存当前修改，请稍后切换画布' : '当前修改尚未保存，请保存后切换画布'), true)
    return
  }
  void router.push(`/canvas/${encodeURIComponent(id)}`)
}

/** 参考项目「新建画布」：本项目用「新建自由画布项目」实现同一件事。 */
async function createCanvasProject() {
  try {
    const created = await store.create({
      title: t('未命名画布'),
      prompt: '',
      creationMode: 'canvas',
    })
    if (created) void router.push(`/canvas/${encodeURIComponent(created.id)}`)
  } catch (err) {
    toast(err instanceof Error ? err.message : t('新建失败'), true)
  }
}

/** 返回：优先回浏览器上一页，避免用户从别处进来时被锁在画布。 */
function goBack() {
  if (appCanvas.value || isAppCanvas()) {
    detectAppCanvas()
    return
  }
  if (window.history.length > 1) router.back()
  else void router.push('/projects')
}

/** 在视口正中打开添加节点菜单（工具条的 + 号）。 */
function openMenuAtCenter(event: MouseEvent) {
  if (readonly.value) return
  const { width, height } = dimensions.value
  const rect = shellEl.value?.getBoundingClientRect()
  if (!rect) return
  menu.open = true
  menu.x = rect.left + width / 2
  menu.y = rect.top + height / 2
  const button = (event.currentTarget as HTMLElement).getBoundingClientRect()
  menu.trigger = { x: button.left + button.width / 2, y: button.top }
  menu.mode = 'pane'
  menu.port = undefined
  menu.from = ''
}

/** 双击空白处直接打开节点列表。 */
function onCanvasDblClick(event: MouseEvent) {
  if (readonly.value) return
  if (!(event.target instanceof Element) || !event.target.classList.contains('vue-flow__pane')) return
  openMenu(event, 'add')
}

function detectAppCanvas() {
  if (!isAppCanvas()) return
  appCanvas.value = true
  void loadAppCanvasBridge().catch(() => {})
}

async function onAppCanvasBack() {
  if (!isAppCanvas()) return
  appCanvas.value = true
  await persist()
  const saved = !dirtyFlag.value && !busy.value && !restoringMedia.value
  if (!saved) toast(t('当前画布仍有修改或操作尚未完成，请稍后再返回'), true)
  await reportAppCanvasExit(saved).catch(() => toast(t('无法连接 App 返回，请使用原生返回按钮'), true))
}

/**
 * 选区整体连线手柄释放（参考 selectionHandle 的 finishConnection）。
 *
 * 落在某个节点的可连入口上 → 把选区里所有类型兼容的 source 口批量连过去；
 * 落在空白处 → 弹「接到这个端口的节点」菜单，让用户选个新节点连。
 */
function onSelectionHandleRelease(event: PointerEvent) {
  if (readonly.value) return
  const element = document.elementFromPoint(event.clientX, event.clientY) as HTMLElement | null
  const nodeEl = element?.closest<HTMLElement>('.vue-flow__node')
  const selected = getSelectedNodes().filter((n) => !isGroupNode(n))
  if (!selected.length) return

  if (!nodeEl) {
    // 空白处：拿选区里第一个 source 口开 port 菜单
    const first = selected
      .flatMap((node) => (defOf(String(node.type))?.handles || []).filter((h) => h.type === 'source').map((h) => ({ node, h })))[0]
    if (first) openMenu(event as unknown as MouseEvent, 'port', first.h, first.node.id)
    return
  }

  const target = findNode(nodeEl.getAttribute('data-id') || '') as GraphNode | undefined
  if (!target) return
  if (!targetHandles(target.type).length) {
    toast(t('该节点没有可接入的端口'), true)
    return
  }

  const edges: Edge[] = []
  for (const node of selected) {
    for (const handle of sourceHandles(node.type)) {
      const connection = connectionAtNode({ nodeId: node.id, handle }, target.id)
      if (connection) edges.push({ ...connection, id: crypto.randomUUID(), type: 'qi-edge' })
    }
  }
  if (!edges.length) return

  void history.batch(async () => {
    addEdges(edges)
    await nextTick()
  })
  touch()
}
</script>

<template>
  <main
    ref="shellEl"
    class="cn-shell"
    tabindex="-1"
    :aria-busy="!!restoringMedia"
    :class="{ 'is-hand': handMode, 'hide-edges': !showEdges, 'is-app-canvas': appCanvas }"
    @pointerdown.capture="dismissCanvasPopovers"
    @dragover.prevent
    @drop.prevent="onCanvasDrop"
  >
    <VueFlow
      :id="FLOW_ID"
      class="cn-flow"
      :inert="!!restoringMedia"
      :node-types="nodeTypes"
      :edge-types="edgeTypes"
      :snap-to-grid="snap"
      :snap-grid="SNAP_GRID"
      :min-zoom="0.2"
      :max-zoom="4"
      :nodes-connectable="!readonly"
      :nodes-draggable="!readonly"
      :nodes-focusable="false"
      :edges-focusable="false"
      :edges-updatable="false"
      :elevate-nodes-on-select="true"
      :elevate-edges-on-select="false"
      :disable-keyboard-a11y="true"
      :select-nodes-on-drag="false"
      :zoom-on-double-click="false"
      :zoom-on-scroll="false"
      :pan-on-scroll="true"
      :pan-on-scroll-mode="PanOnScrollMode.Free"
      :pan-on-scroll-speed="1"
      :pan-on-drag="true"
      :delete-key-code="null"
      :selection-key-code="'Control'"
      :selection-mode="SelectionMode.Partial"
      :multi-selection-key-code="null"
      :connection-mode="ConnectionMode.Strict"
      :is-valid-connection="isValidConnection"
      :only-render-visible-elements="appCanvas"
      :prevent-scrolling="true"
      :default-edge-options="{ type: 'qi-edge' }"
      @connect="onConnect"
      @connect-start="onConnectStart"
      @connect-end="onConnectEnd"
      @mousemove.capture="onCanvasPointerMove"
      @touchmove.capture.passive="onCanvasPointerMove"
      @touchcancel.capture="clearPortDrag"
      @mouseleave="onCanvasPointerLeave"
      @dblclick.capture="onCanvasDblClick"
      @edge-click="onEdgeClick"
      @pane-click="onPaneClick"
      @node-click="chooseTimelineSource"
      @pane-context-menu="onPaneContextMenu"
      @selection-context-menu="onSelectionContextMenu"
      @node-drag-start="onNodeDragStart"
      @node-drag-stop="onNodeDragStop"
      @move-start="closeMenu(); cut.show = false"
    >
      <Background :gap="GRID_GAP" :size="1" :offset="0.5" pattern-color="var(--cn-dot)" />
      <!--
        高亮点阵单独包一层：径向遮罩必须作用在 HTML 元素上。
        直接给 Vue Flow 的 <svg> 加 mask 时，Chrome 会按 objectBoundingBox
        解释渐变坐标，圆心的 px 位置被放大到画布外，整层点阵都看不见。
      -->
      <div v-if="!appCanvas" class="cn3-dot-glow">
        <Background
          id="dot-glow"
          :gap="GRID_GAP"
          :size="1.6"
          :offset="0.5"
          pattern-color="var(--cn-dot-glow)"
        />
      </div>

      <MiniMap
        v-if="showMap"
        class="cn-minimap cn-glass nopan nowheel"
        position="bottom-left"
        :aria-label="t('画布小地图')"
        :width="168"
        :height="106"
        :pannable="true"
        :zoomable="true"
        node-color="var(--cn-line-strong)"
        mask-color="color-mix(in srgb, var(--cn-bg) 70%, transparent)"
        mask-stroke-color="var(--cn-accent)"
        @click="({ position }) => setCenter(position.x, position.y, { zoom: viewport.zoom, duration: 250 })"
      />
    </VueFlow>

    <CanvasSidebar
      :panel="sidePanel"
      :timeline-media-kind="sidePanel === 'library' && timelinePicker?.from === 'library' ? timelinePicker.kind : undefined"
      :project-id="project?.id || ''"
      :nodes="getNodes"
      :can-edit="ready && !readonly && !busy && !restoringMedia"
      :running="running"
      :can-run-selected="canRunSelected"
      :can-run-all="canRunAll"
      :can-undo="!readonly && !restoringMedia && history.canUndo.value"
      :can-redo="!readonly && !restoringMedia && history.canRedo.value"
      :restoring-id="restoringMedia"
      :save-state="saveState"
      :history-revision="project?.revision || 0"
      :published="publication?.visibility === 'public'"
      :publication-busy="publicationBusy"
      :publication-files="publicationFiles"
      :publication-uploads="publicationUploads"
      @toggle="toggleSidebar"
      @close="sidePanel = null"
      @create="createSidebarNode"
      @upload="uploadSidebarMedia"
      @locate="locateSidebarNode"
      @insert="insertSidebarMedia"
      @preview="showPreview($event.url, $event.kind)"
      @restore="restoreHistoryItem"
      @run="sidePanel = null; $event === 'selected' ? runSelected() : runAll()"
      @undo="changeHistory(false)"
      @redo="changeHistory(true)"
      @publish="changeCanvasPublication"
      @publish-upload="uploadPublicationFile"
    />

    <!-- 左上：返回 + 项目名 + 画布切换 -->
    <div class="cn-overlay cn-overlay-tl">
      <button v-if="!appCanvas" type="button" class="cn-back cn-glass" :title="t('返回')" :aria-label="t('返回')" @click="goBack()">
        <CnIcon name="chevron-left" :size="17" />
      </button>
      <CanvasMenuBar3
        v-if="project"
        :current-id="project.id"
        :title="project.title"
        :canvases="canvasSwitcher"
        :readonly="readonly"
        @rename="renameProject"
        @select="switchCanvas"
        @create-canvas="createCanvasProject"
      />
    </div>

    <!-- 右上：保存状态（参考项目这里是供应商余额；本项目只有积分，挪到 BillingView，
         这里保留一个极轻的保存态提示，避免改了没存还不自知） -->
    <div class="cn-overlay cn-overlay-tr">
      <span class="saveChip cn-glass" :class="'is-' + saveState">
        <span class="saveDot" aria-hidden="true" />
        {{ saveLabel }}
        <button type="button" class="saveNow" :disabled="readonly || !!restoringMedia || saveState === 'saving'" @click="persist()">
          {{ t('立即保存') }}
        </button>
      </span>
    </div>

    <!-- 底部居中：工具条（libtv 的 toolbar 也在底部正中；小地图仍贴左下） -->
    <div class="cn-overlay cn-overlay-bc">
      <CanvasControls3
        :zoom="viewport.zoom"
        :can-arrange="nodeCount > 0 && !arranging"
        :arranging="arranging"
        :can-undo-arrange="!!arrangeUndo"
        :show-map="showMap"
        :snap="snap"
        :show-edges="showEdges"
        :disabled="readonly || !!restoringMedia"
        @add="openMenuAtCenter"
        @arrange="arrangeAll()"
        @undo-arrange="undoArrange()"
        @update:show-map="showMap = $event"
        @update:snap="snap = $event"
        @update:show-edges="showEdges = $event"
        @fit="fitView({ padding: 0.18, duration: 250 })"
        @zoom-in="zoomIn()"
        @zoom-out="zoomOut()"
        @zoom-to="zoomTo($event)"
      />

      <button
        ref="aiButton"
        type="button"
        class="agentButton"
        :title="t('AI 搭画布')"
        :aria-label="t('AI 搭画布')"
        :aria-expanded="aiOpen"
        aria-haspopup="dialog"
        aria-controls="canvas-ai-chat"
        :disabled="!project || !!restoringMedia"
        @click="toggleAiChat"
      >
        <CnIcon :name="aiOpen ? 'x' : 'sparkles'" :size="20" />
      </button>
    </div>

      <Teleport :to="timelineChatTarget || 'body'" :disabled="!timelineChatTarget">
      <Transition name="cn-ai-pop">
        <CanvasAiChat
          v-if="project"
          :key="project.id"
          v-show="aiOpen"
          id="canvas-ai-chat"
          ref="aiChat"
          :class="timelineChatTarget ? 'timeline-chat-panel' : 'cn-ai-popover'"
          :open="aiOpen"
          :project-id="project.id"
          :title="project.title"
          :node-count="nodeCount"
          :nodes="aiChatNodes"
          :readonly="readonly"
          :apply-plan="applyAiPlan"
          @preview-node="previewAiNode"
          @close="closeAiChat()"
        />
      </Transition>
      </Teleport>

    <!-- 右下：搜索节点 -->
    <div class="cn-overlay cn-overlay-br">
      <button type="button" class="roundButton cn-glass" :title="t('搜索节点（Ctrl+F）')" @click="hints?.open()">
        <CnIcon name="search" :size="16" />
      </button>
    </div>

    <!-- 空态：双击画布 自由生成节点 + 三张生成卡（参考 canvasEmpty） -->
    <CanvasEmpty3
      :visible="isEmpty"
      :disabled="readonly || !!restoringMedia"
      @create="createNode($event, screenToFlowCoordinate({ x: dimensions.width / 2, y: dimensions.height / 2 }))"
    />

    <!-- 视口空提示 + 节点搜索（Ctrl+F） -->
    <CanvasHints3 ref="hints" :disabled="readonly" />

    <!-- 选中整体连线手柄（参考 selectionHandle） -->
    <SelectionHandle3 :disabled="readonly || !!restoringMedia" @release="onSelectionHandleRelease" />

    <!-- 选中浮动工具栏（对齐 Toonflow 的 selectionToolbar） -->
    <SelectionToolbar3
      :disabled="readonly || !!restoringMedia"
      :top-offset="56"
      @duplicate="duplicateSelected()"
      @group="groupSelected()"
      @ungroup="ungroupSelected()"
      @arrange="arrangeSelectedWith($event)"
      @color="(value, opacity) => tintGroups(value, opacity)"
    />

    <!-- 连线中点：断开按钮 -->
    <button
      v-if="cut.show"
      type="button"
      class="cn-edge-cut cn-glass"
      :style="{ left: cut.x + 'px', top: cut.y + 'px' }"
      :title="t('断开这条连线')"
      @click="cutEdge()"
    >
      <CnIcon name="x" :size="12" />
    </button>

    <!-- 右键菜单（四级：actions / nodes / selection / arrange） -->
    <CanvasMenu3
      :open="menu.open"
      :x="menu.x"
      :y="menu.y"
      :trigger="menu.trigger"
      :mode="menu.mode"
      :port="menu.port"
      :can-undo="history.canUndo.value"
      :can-redo="history.canRedo.value"
      :can-paste="!!clipNodes.length"
      :selected-count="selectedCount"
      :has-group="hasGroupSelected"
      :readonly="readonly || !!restoringMedia"
      @close="closeMenu()"
      @create="onMenuCreate"
      @duplicate="duplicateSelected(); closeMenu()"
      @group="groupSelected(); closeMenu()"
      @ungroup="ungroupSelected(); closeMenu()"
      @remove="removeSelected(); closeMenu()"
      @undo="changeHistory(false); closeMenu()"
      @redo="changeHistory(true); closeMenu()"
      @paste="pasteNodes(); closeMenu()"
      @align="alignSelection($event); closeMenu()"
      @arrange-selection="arrangeSelectedWith($event); closeMenu()"
      @upload="pickUpload($event)"
      @upload-any="pickAnyUpload"
      @open-library="showLibrary"
    />

    <!-- 上传：右键菜单里的入口 -->
    <input
      ref="fileInput"
      type="file"
      accept="image/*,video/*,audio/*,.txt,.doc,.docx,.md,.markdown,.json,.csv"
      style="display: none"
      @change="onFilePicked"
    />

    <!-- 文件导入加载态：大文档解析、视频上传时显示 -->
    <div v-if="fileImporting" class="cn-import-loading cn-glass" role="status" aria-live="polite">
      <span class="cn-import-spinner" aria-hidden="true" />
      <span>{{ fileImportLabel || t('正在导入文件…') }}</span>
    </div>

    <!-- 大图 / 视频 / 音频预览 -->
    <Teleport to="body">
      <div v-if="preview" class="cn-preview" @click="preview = ''">
        <img v-if="previewKind === 'image'" :src="previewSrc" alt="" @error="previewFallback" />
        <video v-else-if="previewKind === 'video'" :src="previewSrc" controls autoplay playsinline @click.stop @error="previewFallback" />
        <audio v-else :src="previewSrc" controls autoplay @click.stop @error="previewFallback" />
      </div>
    </Teleport>
    <ImageGridSplitDialog v-if="gridSplit" :src="gridSplit.source" :place="placeGridTiles" @close="gridSplit = undefined" />
  </main>
</template>
