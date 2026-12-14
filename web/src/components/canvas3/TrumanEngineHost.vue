/**
 * 三维引擎宿主（可复用）—— 把参考项目 trumanMap 的真引擎挂进画布节点。
 *
 * ## 这个组件解决什么问题
 *
 * 真引擎要一整套宿主注入才能跑：
 *
 *   workspaceFiles     读写工作目录里的文件（场景、模型、导出包）
 *   workspaceDirectory 目录路径（ffmpeg 等拿它当 cwd）
 *   nodeDocument       节点的 DOM 挂载位与脏标记
 *   nodeProject        声明「我是独立工程」时，节点自己全屏打开
 *   nodePersistence    画布保存时怎么把场景落盘
 *   exportCanvas       导出面板的「导出到画布」通道
 *
 * `CanvasView.vue` 是画布，不认「工作目录」这个概念，一个都没 provide。
 * 所以必须由节点自己起一套宿主 —— 就是本组件。
 *
 * ## 为什么只挂 trumanMap
 *
 * 参考项目有两个三维节点，能力是**包含关系**：
 *
 *   trumanMap      —— 81,326 素材 / 13 层天气 / 13 种地形笔刷 /
 *                     机位分镜 / 时间轴演绎 / 8 项导出
 *   director3dNode —— 人偶 + 机位 + 关键帧，没有素材库、没有地形天气
 *
 * 用户要的是「一个节点干完所有事，并且能导出所有画面」，
 * 所以画布上只留一个「3D 导演台」节点，底层挂的是 trumanMap。
 * 原「白模预演」节点已从添加菜单下线（能力已并入）。
 *
 * ## 用法
 *
 * 在父组件里按 Vue 模板写法引用（**这段说明里不能出现尖括号组件标签**：
 * Vue 的 SFC 顶层扫描器会把 template 之前的文本当根级内容解析，
 * 一出现 `<` 就当开始标签，把下一行开头的 `*` 当成属性名，
 * 两行就是「Duplicate attribute.」，整个 .vue 编译 500 —— 表现为画布页打不开）。
 *
 * 组件自己负责：建目录（没给的话）/ 读或新建 `3D导演台.json` / 装配节点 / 卸载清理。
 */
<template>
  <div class="tmHost">
    <!-- 节点宿主：不可见。插件拿到画布上下文后自己 Teleport 出全屏编辑器 -->
    <div class="tmHostMount" inert aria-hidden="true">
      <VueFlow
        v-if="nodes"
        :id="flowId"
        :nodes="nodes"
        :node-types="nodeTypes"
        :nodes-draggable="false"
        :nodes-connectable="false"
        :elements-selectable="false"
        :delete-key-code="null"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, markRaw, onBeforeUnmount, onMounted, provide, shallowRef } from 'vue'
import { VueFlow, useVueFlow, type Node, type NodeTypesObject } from '@vue-flow/core'
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'

import { loadTrumanNode, hasProjectSupport, type NodeComponent } from '@/canvas3/loadTrumanNode'
import { createWorkspaceDirectory, createWorkspaceFiles } from '@/canvas3/workspaceFiles'
import type { PrevisPlan } from '@/canvas3/segmentPreview'
import { mediaUrl } from '@/utils/media'

type ProjectFile = {
  toonflowCanvas: true
  nodes: Node[]
  edges: unknown[]
  viewport: { x: number; y: number; zoom: number }
}

/**
 * 导出类型定义搬到 `@/canvas3/trumanExport.ts`：
 * CanvasView（真实画布）也要用同一份，adapter 那层不能 import .vue。
 */
import type { CanvasExportBundle, CanvasExporter } from '@/canvas3/trumanExport'

const props = withDefaults(
  defineProps<{
    /** 工作目录路径。不传就自动建一个（一个目录 = 一个场景）。 */
    directory?: string
    /** 项目文件名。默认 `3D导演台.json`。 */
    projectFile?: string
    /** 启动后要发给内置 Agent 的描述（一句话布景）。 */
    prompt?: string
    /**
     * 导出到画布的通道。不传就退化成「下载 ZIP」。
     *
     * 由外层（Director3dNode → CanvasView）提供：引擎不知道真实画布在哪，
     * 它只认得自己那块隐藏画布，所以必须由外层把成品接过去。
     */
    exporter?: CanvasExporter
    /**
     * 「视频 → 场景」的搭景计划。非空时，场景载入完成后自动依次执行，
     * 最后 worldApply 落盘。执行完由外层清空（不然重开会重复搭）。
     */
    scenePlan?: { title: string; steps: { tool: string; args: Record<string, unknown>; note: string }[] }
    /**
     * 剧本预演的搭建计划（分段剧本编译出来的）。
     *
     * 非空时走引擎原生的编辑器能力，**逐项**能做多少做多少：
     * `setTemplate` 用 40+ 套真实布景，`mood` 定日夜，
     * `coverage` 按台词切分镜。**优先级高于 `scenePlan`**。
     */
    previs?: PrevisPlan
  }>(),
  { directory: '', projectFile: '', prompt: '', exporter: undefined, scenePlan: undefined, previs: undefined },
)

const emit = defineEmits<{
  /**
   * 引擎装好、场景打开后触发。
   *
   * 带上实际使用的 `directory`：新节点第一次打开时是由这里建的目录，
   * 节点必须把它写进 `data.workspaceDir`，否则下次打开又是空目录。
   */
  ready: [directory: string]
  /** 用户关掉编辑器 / 插件报错退出。 */
  close: [error?: unknown]
  /** 场景数据变了（节点每次 dirty 都会触发），上层可据此标记节点脏。 */
  dirty: []
  /** 搭景进度（一句话）。 */
  planProgress: [text: string]
  /** 搭景结束。ok=false 时 error 是可直接展示的原因。 */
  planDone: [result: { ok: boolean; error?: string; applied?: number }]
}>()

const fileName = computed(() => props.projectFile || '3D导演台.json')
const NODE_TYPE = 'remote-trumanMap'

const nodes = shallowRef<Node[]>()
const nodeTypes = shallowRef<NodeTypesObject>({})
const flowId = `trumanHost-${Math.random().toString(36).slice(2)}`
const flow = useVueFlow(flowId)

const nodeId = shallowRef('')
let directory = ''
let files: ReturnType<typeof createWorkspaceFiles> | undefined
let project: ProjectFile | undefined
let closed = false

// ---------------------------------------------------------------------------
// 宿主注入：名字必须与 nodeScaffold 的 provide key 逐字一致
// ---------------------------------------------------------------------------

provide('workspaceFiles', () => {
  if (!files) throw new Error('三维场景目录还没准备好')
  return files
})

provide('workspaceDirectory', () => {
  if (!directory) throw new Error('三维场景目录还没准备好')
  return directory
})

provide('nodeConfig', () => ({}))

provide('nodeDocument', {
  targets: new Map<string, HTMLElement>(),
  mounts: new Map<string, (target: HTMLElement) => () => void>(),
  states: new Map<string, { dirty: boolean; error?: string }>(),
})

// 撤销节点时不要把文件一起删掉
provide('retainNodeFiles', true)

// trumanMap 声明了 nodeProject: true，挂上去就会自己 openEditor()。
//
// `layout: 'dialog'` 是**画布场景专用的**：编辑器以居中弹窗打开
// （1440×860 上限 + 圆角 + 暗遮罩），不铺满整屏。
// 以前这里不给 layout，节点按默认全屏打开，用户看到的就是「跳到了新页面」。
provide('nodeProject', {
  close(error?: unknown) {
    if (error) console.error('[TrumanMap]', error)
    leave(error)
  },
  layout: 'dialog',
  // 导出到素材库：本项目没有「全局素材库」独立概念，走画布导出或下载
  chooseAssetFolder: undefined,
  saveAssets: undefined,
  // 导出到画布：由外层提供的 exporter 接管（见下方 provide('exportCanvas')）
  toCanvas: props.exporter
    ? {
        check: (needs: { image: boolean; video: boolean }) => props.exporter!.check(needs),
        deliver: (bundle: unknown, signal: AbortSignal, onNode?: () => void) =>
          props.exporter!.deliver(bundle as CanvasExportBundle, signal, onNode),
      }
    : undefined,
})

// 【关键】导出到画布的通道。
//
// trumanMap 的导出面板按 `project.toCanvas` 决定文案：
//   有值 → 「导出到画布」（在画布上铺图片/视频/文本节点）
//   无值 → 「下载」（打包 ZIP）
//
// 注意不能靠 provide('exportCanvas')：那是**不再存在**的老机制，
// trumanMap 内部读的是 useNodeProject().toCanvas（见上面 provide('nodeProject')）。
// 以前这里 inject 了但节点根本不读，所以用户在画布里只能下载。

provide('nodePersistence', () => {
  const dir = directory
  return dir
    ? {
        directory: dir,
        canvasPath: fileName.value,
        async save() {
          await saveProject()
        },
      }
    : undefined
})

async function saveProject() {
  if (!files || !project) return
  const data = flow.findNode(nodeId.value)?.data
  await files.writeJson(fileName.value, {
    ...project,
    nodes: project.nodes.map((item) => (item.id === nodeId.value && data ? { ...item, data } : item)),
  })
  emit('dirty')
}

function leave(error?: unknown) {
  if (closed) return
  closed = true
  emit('close', error)
}

// ---------------------------------------------------------------------------
// 节点函数调用（一句话布景用）
// ---------------------------------------------------------------------------

const nodeToolsKey = Symbol.for('toonflow.nodeTools')
type RegisteredTool = { name: string; execute?: (args: unknown, context?: { signal?: AbortSignal }) => unknown }

function nodeToolRegistry(): Map<string, RegisteredTool> | undefined {
  return (flow as unknown as Record<symbol, Map<string, RegisteredTool> | undefined>)[nodeToolsKey]
}

/**
 * 调引擎注册的节点函数。
 *
 * @param registerMs 等注册出现的时限。**worldBegin 要单独放宽**：它内部先
 *   `loadScene()` 再建草稿，冷启动第一帧会卡好几秒，用默认 10 秒会误判成
 *   「插件版本过旧」，用户看到的提示完全跑偏。
 */
async function callNodeTool(
  name: string,
  args: Record<string, unknown>,
  registerMs = 10_000,
): Promise<unknown> {
  const deadline = Date.now() + registerMs
  for (;;) {
    const entry = nodeToolRegistry()?.get(`${nodeId.value}:node:${name}`)
    if (entry?.execute) return await entry.execute(args, { signal: AbortSignal.timeout(180_000) })
    if (Date.now() > deadline) throw new Error(`节点函数 ${name} 长时间未注册，插件可能版本过旧`)
    await new Promise((r) => setTimeout(r, 50))
  }
}

async function sendPrompt() {
  const text = props.prompt.trim()
  if (!text) return
  try {
    await callNodeTool('editorAgentChat', { message: text })
  } catch (error) {
    console.error('[TrumanMap] 自动布景失败：', error)
  }
}

// ---------------------------------------------------------------------------
// 剧本 → 场景：走引擎原生「按剧本一键预演」
// ---------------------------------------------------------------------------

/**
 * 剧本预演：交给引擎内置的导演 Agent 自己搭。
 *
 * ## 为什么是 Agent，而不是一串编辑器工具调用
 *
 * `editorAgentChat` 是把需求交给节点里那个**会调模型的导演**：
 * 它自己查 8 万条素材库（「深夜写字楼」该用什么工位、「灰色老鼠」
 * 该用哪个模型）、自己摆位置、自己布光、自己排机位，还能看返回的
 * 截图纠错。
 *
 * 之前这里走的是一串 `editorSetTemplate` + `editorAddAssets`：
 * 模板只有 64 套通用布景，人物只能是胶囊人，位置靠我按「画面左侧/
 * 右侧」算坐标。结果必然是「场景和人物跟剧本一点关系都没有」——
 * 因为**猜素材这件事根本猜不准**，只有 Agent 能查。
 *
 * ## 超过 100 秒会先返回 jobId
 *
 * 搭景 + 排机位要跑几十秒到几分钟。引擎的约定是长任务先返回
 * `{ running: true, jobId }`，用 `editorWait` 接着等。这里循环等
 * 到它给出最终答复。
 */
async function waitEditorThenPrevis(plan: PrevisPlan) {
  const failures: string[] = []

  emit('planProgress', '等待引擎就绪')

  // 有 prompt 就走 Agent —— 这是主路径
  if (plan.prompt) {
    emit('planProgress', '等编辑器打开')
    try {
      await ensureEditorReady()
    } catch (error) {
      // 编辑器都开不起来，后面的 Agent 一定失败；直接进兜底。
      const reason = error instanceof Error ? error.message.split('\n')[0]! : String(error)
      failures.push(`编辑器：${reason.slice(0, 200)}`)
    }

    // 【先清场】不然后果是连锁的，v97 实测全中：
    //   ① 上一段的办公桌还在 → Agent `stageRead` 看到「已经是办公室」，一个物件都不加
    //      （整轮只新增 5 个物件，验收判没搭成）
    //   ② 就算它肯加，两段戏的家具叠在一起 = 用户说的「乱七八糟」
    // 「按剧本预演」的语义就是把这一段重新搭一遍，不是往旧场景上叠。
    emit('planProgress', '清掉上一段的场景')
    try {
      const cleared = await clearScene()
      if (cleared && cleared.removed > 0) {
        console.info('[TrumanMap] 清场：移除旧物件', cleared.removed, '个')
      }
    } catch (error) {
      // 清不掉不算致命：旧物件留着会影响成景质量，但 Agent 至少还能往上加。
      console.warn('[TrumanMap] 清场失败：', error)
    }

    // 快照要在**清场之后**取：这样「新增」就是这一轮真正搭出来的东西。
    const before = await snapshotScene()

    // 【把这一段的画面参考递给它】用户的原话是「你要给他把当前分段的场景参考
    // 给他，让他生成场景参考和道具参考」。只给文字剧本时它只能凭「深夜写字楼」
    // 五个字去猜；而分镜图上桌子多高、垃圾堆在哪一侧已经定死了。
    // 附图必须先进工作区（`editorAgentChat.images` 只收工作区相对路径）。
    emit('planProgress', '整理这一段的画面参考')
    const refs = await stageRefs(plan.refs)

    emit('planProgress', '交给导演 Agent：读素材库、搭景、摆人、排机位…')
    try {
      const reply = await runAgent(plan.prompt, plan.model, 6, refs)

      // 【必须验收，不能它说什么就信什么】
      // 实测 v92：场景开跑时 objects=0，模型只做了 5 次素材搜索
      // （笔记本/鼠类/动物），stageAct、stageShots **一次都没成功**，
      // 回复正文是空字符串 —— 可宿主照样报「预演就绪」。
      // 用户看到的画面其实是上一轮遗留的工位阵列，自然会认定
      // 「场景和人物跟剧本一点关系都没有」。这就是假成功。
      emit('planProgress', '核对场景有没有真的搭起来')
      const audit = await auditScene(before, plan.cast)
      if (audit.ok) {
        emit('dirty')
        emit('planDone', { ok: true, applied: audit.objects })
        return
      }

      // 没落地：带着「诊断结论」再补一枪。告诉它当前场景到底有什么、
      // 缺谁，比重复一遍原需求有用得多 —— 模型迷失时正是缺这个反馈。
      console.warn('[TrumanMap] Agent 交活但场景没变，补一枪：', audit.detail)
      emit('planProgress', `场景没搭起来（${audit.detail}），再催一次…`)
      const retry = await runAgent(retryPrompt(plan.prompt, audit), plan.model, 6, refs)
      console.info('[TrumanMap] 补枪回复：', retry.slice(0, 400))
      emit('planProgress', '核对第二次结果')
      const second = await auditScene(before, plan.cast)
      if (second.ok) {
        emit('dirty')
        emit('planDone', { ok: true, applied: second.objects })
        return
      }
      failures.push(`导演 Agent 两次都没搭起来：${second.detail}`)
      emit('planProgress', 'Agent 两次都没搭成，改用规则兜底')
    } catch (error) {
      const reason = error instanceof Error ? error.message.split('\n')[0]! : String(error)
      failures.push(`导演 Agent：${reason.slice(0, 200)}`)
      emit('planProgress', 'Agent 没能完成，改用规则兜底')
    }
  }

  // 兜底：规则拼出来的工具序列
  for (const [index, step] of plan.steps.entries()) {
    emit('planProgress', `(${index + 1}/${plan.steps.length}) ${step.note}`)
    try {
      await callNodeTool(step.tool, step.args, 30_000)
    } catch (error) {
      const reason = error instanceof Error ? error.message.split('\n')[0]! : String(error)
      failures.push(`${step.note}：${reason.slice(0, 180)}`)
      console.warn('[TrumanMap] 预演单步失败', step.tool, step.args, error)
    }
  }

  if (!plan.steps.length && !plan.prompt) {
    emit('planDone', { ok: false, error: failures[0] || '这段剧本没有可预演的内容' })
    return
  }

  emit('planProgress', '保存场景')
  try {
    await callNodeTool('editorSave', {}, 30_000)
  } catch (error) {
    const reason = error instanceof Error ? error.message : String(error)
    failures.push(`保存场景：${reason.slice(0, 160)}`)
  }

  emit('dirty')
  if (plan.steps.length) {
    emit('planDone', { ok: true, applied: plan.steps.length })
  } else {
    emit('planDone', { ok: false, error: failures[0] || '搭景失败' })
  }
  if (failures.length) console.warn('[TrumanMap] 预演部分失败：', failures)
}

/**
 * 等编辑器真正可以接活。
 *
 * `editorAgentChat` 在编辑器组件里第一行就是
 * `if (disposed || !viewport) throw "场景编辑器还没打开或已经关闭"`，
 * 而 `viewport` 要等 sceneStudio 的 `onMounted` 才挂上去。
 * `boot()` 是同步往下走的（不能 await 太久，否则卡住节点渲染），
 * 所以第一枪常常正好撞在这条缝里：一次失败 → 掉进规则兜底 →
 * 用户看到的还是「跟剧本没关系」。
 *
 * 这里用 `editorState` 探活：它是节点级事件，编辑器没开时会自动
 * `ensureEditor()` 打开并返回 `open: true`；顺带把模型清单催一下
 * （`hostAgentChat` 需要 `aiModels` 非空，否则报「先在设置里配置文本模型」）。
 */
async function ensureEditorReady(timeoutMs = 60_000): Promise<void> {
  const deadline = Date.now() + timeoutMs
  let delay = 500
  for (;;) {
    try {
      const state = (await callNodeTool('editorState', { objects: false }, 20_000)) as
        | { open?: boolean }
        | undefined
      if (state?.open) {
        // 编辑器已在，但模型清单可能是空的（首次打开）。
        // editorAgentChat 里 `hostEnsureModels` 最多等 15 秒，这里先确认一遍，
        // 免得用户看到「还没有可用的文本模型」这种根本性的误报。
        return
      }
    } catch {
      // 编辑器还没起来，继续等 —— 原因同上，不要在这里就判死。
    }
    if (Date.now() > deadline) {
      throw new Error(`编辑器 ${Math.round(timeoutMs / 1000)} 秒内没就绪`)
    }
    await new Promise((r) => setTimeout(r, delay))
    delay = Math.min(delay * 1.4, 2500)
  }
}

/**
 * 调导演 Agent，并把 `jobId` 轮询等到底。
 *
 * 引擎约定：超过约 100 秒的对话先返回 `{ running: true, jobId }`，
 * 用 `editorWait` 接着等（每次最多 100 秒）。这里一直等到它给出
 * 最终文本，或者超时。
 */
async function runAgent(prompt: string, model?: string, maxRounds = 6, images: string[] = []): Promise<string> {
  // newSession: true —— 每次预演都重新起一段对话。
  // 复用旧会话会让它带着上一段剧本的上下文（「刚才那个办公室」），
  // 换到街道戏时就会错乱。
  // 【不要传 thinking】引擎会按模型的 `reasoningLevels` 校验，等级不在清单里
  // 直接抛「XX 不支持调思考强度」。而本项目网关 `/qianapi/ai/models` 返回的
  // 每项只有 providerId/modelId/label/protocol/contextWindow/maxOutputTokens，
  // **没有 reasoningLevels** —— 于是 levels 是空数组，传任何 thinking 都必炸。
  // 一炸就掉进规则兜底，用户看到的就是「跟剧本完全没关系」。
  // 不传 = 交给引擎用模型自身默认档位。
  const send = (target?: string) =>
    callNodeTool(
      'editorAgentChat',
      {
        message: prompt,
        newSession: true,
        ...(target ? { model: target } : {}),
        // 附图只在第一枪带：补枪时它已经在同一段对话里看过这些图了，
        // 再传一遍既浪费上下文，也会让它误以为又来了新参考。
        ...(images.length ? { images } : {}),
      },
      30_000,
    )

  let reply: unknown
  try {
    reply = await send(model)
  } catch (error) {
    // 指定的模型不在清单里（下线、改名）→ 退回引擎默认，别让整轮预演失败。
    // 只有当错误确实是在说模型找不到时才退，别的错误（编辑器没开、
    // 没有可用模型）退了也没用，原样抛出去让上层记进 failures。
    const reason = error instanceof Error ? error.message : String(error)
    if (!model || !/没有模型|模型不存在|请先选择/.test(reason)) throw error
    console.warn('[TrumanMap] 指定模型不可用，退回默认：', reason)
    reply = await send()
  }

  for (let round = 0; round < maxRounds; round++) {
    const jobId = agentJobId(reply)
    if (!jobId) return agentText(reply)

    emit('planProgress', `导演 Agent 还在搭（第 ${round + 1} 次等待）…`)
    reply = await callNodeTool('editorWait', { jobId, seconds: 100 }, 120_000)
  }

  // 还没完，就把它已经做完的部分收下 —— 场景是实时改的，
  // 中途停下来也已经有东西可看，比报错强。
  return agentText(reply) || 'Agent 仍在搭建，已完成的改动已保留'
}

/** 从 Agent 的返回里取 jobId（长任务）。 */
function agentJobId(reply: unknown): string {
  if (!reply || typeof reply !== 'object') return ''
  const box = reply as Record<string, unknown>
  if (box.running !== true) return ''
  const id = box.jobId
  return typeof id === 'string' ? id : ''
}

/** 从 Agent 的返回里取文本正文。 */
function agentText(reply: unknown): string {
  if (typeof reply === 'string') return reply
  if (!reply || typeof reply !== 'object') return ''
  const box = reply as Record<string, unknown>
  for (const key of ['reply', 'text', 'content', 'message']) {
    const value = box[key]
    if (typeof value === 'string' && value.trim()) return value
  }
  return ''
}

/**
 * 把参考图存进工作区，返回可以交给 `editorAgentChat.images` 的相对路径。
 *
 * ## 为什么要绕这一道
 *
 * `images` 参数的类型是 `workspacePath` —— 只收**工作区里的相对路径**
 * （`editorEvents.ts:210`，`z.array(workspacePath).max(4)`）。
 * 直接传 `/media/xxx.png` 会被 schema 拒掉，整轮对话连一句话都发不出去。
 *
 * ## 失败不算致命
 *
 * 附图的目的是让 Agent 照着已经出好的画面搭景。拿不到图它照样能按文字搭，
 * 只是没那么准 —— 所以这里逐张 try，坏一张跳过，不拖垮整轮预演。
 * 但要在控制台留痕，排查「为什么它没照图搭」时需要看到是这一步就丢了。
 */
async function stageRefs(urls: string[] | undefined): Promise<string[]> {
  if (!urls?.length) return []
  if (!files) return []

  const out: string[] = []
  for (const [index, url] of urls.entries()) {
    const clean = String(url || '').trim()
    if (!clean) continue
    try {
      const response = await fetch(mediaUrl(clean))
      if (!response.ok) throw new Error(`HTTP ${response.status}`)
      const blob = await response.blob()
      // 先按响应头的 mime 判断，再看扩展名 —— CDN 有时不给 content-type。
      const ext = imageExt(blob.type, clean)
      if (!ext) throw new Error(`不是图片（${blob.type || '未知类型'}）`)
      const name = `refs/ref-${index + 1}.${ext}`
      // exclusive=false：同名覆盖。重搭同一段时用的是同一批图，
      // 覆盖比报「已存在」更符合直觉，也不会在工作区里堆 ref-1(1).png。
      await files.write(name, blob, false)
      out.push(name)
    } catch (error) {
      const reason = error instanceof Error ? error.message : String(error)
      console.warn('[TrumanMap] 参考图没取到，跳过：', clean, reason)
    }
    // 一次预演最多 4 张（引擎 schema 的硬上限）。
    if (out.length >= 4) break
  }
  return out
}

/**
 * 判定图片扩展名。
 *
 * 只认 png / jpg / webp —— `editorAgentChat.images` 的说明是
 * 「工作区里的 png/jpg/webp/gif」，别的格式传进去会被它自己筛掉，
 * 到时候现象是「明明附了图，Agent 说没看到」，很难查。
 */
function imageExt(mime: string, url: string): string {
  const type = mime.toLowerCase()
  if (type.includes('png')) return 'png'
  if (type.includes('jpeg') || type.includes('jpg')) return 'jpg'
  if (type.includes('webp')) return 'webp'
  if (type.includes('gif')) return 'gif'
  // content-type 不可用（有些 CDN 回 application/octet-stream）时看扩展名。
  const m = /\.(png|jpe?g|webp|gif)(?:[?#]|$)/i.exec(url)
  if (m) return m[1]!.toLowerCase() === 'jpeg' ? 'jpg' : m[1]!.toLowerCase()
  return ''
}

/**
 * 清空场景里上一段留下的东西。
 *
 * 【为什么必须清】`editorSetTemplate` 的说明是「场景有东西时**自动找空地**」——
 * 它不清场，只往旁边加。于是点第二次「按剧本预演」时：
 *   ① Agent 先 `stageRead`，看到一堆办公桌，认为「已经是办公室了」，于是一个物件都不加
 *      （v97 实测：整轮只新增 5 个物件，验收直接判没搭成）
 *   ② 就算它肯加，两段戏的家具也会叠在一起 —— 这正是用户说的「乱七八糟」
 *
 * 「按剧本预演」的语义就是**把这一段重新搭一遍**，不是往旧场景上叠。
 * 所以先把旧物件、旧机位、旧演绎一起清掉，让 Agent 面对一张白纸。
 */
async function clearScene(): Promise<{ removed: number } | undefined> {
  let now: Awaited<ReturnType<typeof readScene>>
  try {
    now = await readScene()
  } catch {
    return undefined
  }
  const ids = [...now.ids]
  if (!ids.length) return { removed: 0 }

  try {
    // targets 上限 500；一段戏的布景远到不了这个量级。
    // 分块删，避免某一段场景特别大时一次超限被拒。
    for (let i = 0; i < ids.length; i += 200) {
      await callNodeTool(
        'editorObjects',
        { action: 'remove', targets: ids.slice(i, i + 200) },
        30_000,
      )
    }
    return { removed: ids.length }
  } catch (error) {
    const reason = error instanceof Error ? error.message.split('\n')[0]! : String(error)
    console.warn('[TrumanMap] 清场失败（继续往下搭，可能和旧场景叠在一起）：', reason)
    return undefined
  }
}

/** 场景验收结论。 */
type SceneAudit = {
  /** 这一轮**真的**搭出东西了（相对开跑前的快照） */
  ok: boolean
  /** 物件总数 */
  objects: number
  /** 人形/生物物件的名字（Agent 摆进去的角色） */
  people: string[]
  /** 机位数 */
  cameras: number
  /** 一句话诊断，进日志和进度里给用户看 */
  detail: string
}

/** 开跑前的场景快照，用来判断「这一轮到底动了没」。 */
type SceneSnapshot = {
  ids: Set<string>
  objects: number
  cameras: number
}

/** 读一次场景的客观状态。 */
async function readScene() {
  const state = (await callNodeTool('editorState', { objects: true }, 25_000)) as
    | Record<string, unknown>
    | undefined
  const objects = Array.isArray(state?.objects) ? (state!.objects as Record<string, unknown>[]) : []
  const objectCount =
    typeof state?.objectCount === 'number' ? (state.objectCount as number) : objects.length
  const performers = Array.isArray(state?.performers)
    ? (state!.performers as Record<string, unknown>[])
    : []
  const cameras = Array.isArray(state?.cameras) ? (state!.cameras as unknown[]) : []
  const film = (state?.film || {}) as Record<string, unknown>
  const shots = Array.isArray(film.shots) ? (film.shots as unknown[]) : []

  // 人：优先信演绎轨道（Agent 的 stageAct 会往这里写），
  // 没有轨道时按名字/素材名兜底认一遍（不是所有人形模型都进演绎）。
  const names = performers.map((item) => String(item.who || '')).filter(Boolean)
  const fallback = objects
    .filter((item) => /人|男|女|鼠|猫|狗|鸟/.test(`${item.name || ''}${item.asset || ''}`))
    .map((item) => String(item.name || ''))

  return {
    ids: new Set(objects.map((item) => String(item.id || '')).filter(Boolean)),
    objects: objectCount,
    people: names.length ? names : fallback,
    // 验收要按剧本角色名去比对：物件名（Agent 通常按剧本改名）和素材名
    // （万一它没改名、直接用素材原名）两边都得查。
    peopleNames: names.length ? names : fallback,
    assetNames: objects.map((item) => `${item.name || ''} ${item.asset || ''}`),
    cameras: cameras.length || shots.length,
  }
}

/** 开跑前留一份快照。 */
async function snapshotScene(): Promise<SceneSnapshot | undefined> {
  try {
    const now = await readScene()
    return { ids: now.ids, objects: now.objects, cameras: now.cameras }
  } catch {
    // 读不到就不做对比，退回「只看有没有东西」的粗判 —— 有总比崩了好。
    return undefined
  }
}

/**
 * 核对 Agent 交的活是不是真的落地了。
 *
 * 【为什么必须做这一步】`editorAgentChat` 返回的是**模型的回复文本**，
 * 不是「场景已改」的承诺。模型完全可能：
 *   ① 只搜了几次素材就以为自己做完了（v92 实测：5 次搜索、正文空）
 *   ② 报了个「我先看看场景」的过场话就结束（v88 实测）
 * 而引擎那边不会因此报错 —— 对话正常结束就算成功。
 * 我们若直接 `planDone({ok:true})`，用户看到的是「预演就绪」+ 上一轮的旧场景，
 * 这就是他说的「跟剧本一点关系都没有」。
 *
 * 【三条判据，都看客观事实，不看模型说了什么】
 *   1. 新增了足够多物件（相对快照）—— 没新增说明连景都没搭
 *   2. 剧本角色在场景里 —— 有名字就按名字找（**不能看人数差**：
 *      Agent 会先清掉模板自带的 14 个同事再放林浩，14→1 会被误判成「没摆人」）
 *   3. 有机位 —— 没机位就没法预演
 */
async function auditScene(before: SceneSnapshot | undefined, cast: string[] = []): Promise<SceneAudit> {
  let now: Awaited<ReturnType<typeof readScene>>
  try {
    now = await readScene()
  } catch (error) {
    const reason = error instanceof Error ? error.message.split('\n')[0]! : String(error)
    return { ok: false, objects: 0, people: [], cameras: 0, detail: `读不到场景：${reason.slice(0, 120)}` }
  }

  const added = before ? [...now.ids].filter((id) => !before.ids.has(id)).length : now.objects
  const addedCameras = before ? Math.max(0, now.cameras - before.cameras) : now.cameras

  // 角色在场：按剧本里的名字去场景物件名/素材名里找。
  // 允许模糊（「林浩」命中「林浩（老鼠形态）」「林浩-胶囊人」都算）。
  const haystack = now.peopleNames.join('|') + '|' + now.assetNames.join('|')
  const present = cast.filter((name) => haystack.includes(name))
  const absent = cast.filter((name) => !haystack.includes(name))

  const missing: string[] = []
  // 门限：新增 ≥6 个物件才算搭了布景（一套办公室家具远不止 6 个；
  // 只加一两个说明它只是随手补了点零碎，不是「按剧本搭好」）。
  if (added < 6) missing.push(before ? `只新增了 ${added} 个物件` : `场景只有 ${now.objects} 个物件`)
  // 有明确角色清单时按名单验收；没给名单（老调用）才退回「场景里有几个人」。
  if (cast.length) {
    if (present.length === 0) missing.push(`剧本角色一个都没进场景（缺：${absent.join('、')}）`)
  } else if (now.people.length === 0) {
    missing.push('没摆人')
  }
  if (addedCameras < 1) missing.push('没排机位')

  return {
    ok: missing.length === 0,
    objects: now.objects,
    people: now.people,
    cameras: now.cameras,
    detail: missing.length
      ? missing.join('、')
      : `新增 ${added} 个物件、${present.length ? `角色到位 ${present.join('/')}` : `${now.people.length} 个人`}、${addedCameras} 个机位`,
  }
}

/**
 * 补枪用的 prompt：把「现在缺什么」直接告诉它。
 *
 * 原 prompt 是「从零搭一场戏」，适合场景空白时第一次用。
 * 模型迷失（搜素材搜到忘了要干什么）时，重复原 prompt 往往还是重新搜一遍素材；
 * 换成「你已经做了一半，但场景里还是没有 X」这种带现状的催办，成功率明显更高。
 */
function retryPrompt(original: string, audit: SceneAudit): string {
  const lines: string[] = []
  // 不要说死「还是空的」：实测有的轮次是布景搭了、人没摆（模板同事占满座位），
  // 有的是机位没排。直接引 audit 的诊断结论，模型才知道缺哪一块。
  lines.push('【催办】上一次没搭完，导演台里的状态还不对。')
  lines.push(`现状核对：${audit.detail}。`)
  lines.push('')
  lines.push('这一步**不要再反复搜素材了**，直接照着下面做，做完再回话：')
  lines.push('1. 场景里没有合适的布景，就先套一个和剧本地点最接近的一键布景模板（editorFindAssets 会列出一键布景），让场景里有墙、有家具。')
  lines.push('2. 用 stageAct 的 cast 把剧本角色放进场景（素材就用手边已有的，别为了找「最像的」反复搜索），按上面写的位置安排坐下/站着。')
  lines.push('3. 用 stageShots 按台词排机位。')
  lines.push('4. 做完必须核对：场景里有陈设、剧本角色都在、有机位。三件齐了再说做完了。')
  lines.push('')
  lines.push('— 以下是原始需求 —')
  lines.push(original)
  return lines.join('\n')
}

// ---------------------------------------------------------------------------
// 视频 → 场景：执行搭景计划
// ---------------------------------------------------------------------------

/**
 * 等编辑器打开后再执行搭景。
 *
 * 走的是引擎对外的世界协议（和内置 Agent 完全同一条路）：
 *
 *   worldBegin  → 建私有草稿，拿 baseRevision + worldTools 参数契约
 *   worldTool   → 逐个执行世界工具（createModel / addAsset / setTime / setWeather）
 *   worldApply  → 校验并落盘，成为新修订
 *
 * 为什么不直接改 `3D导演台.json`：场景文档里还有 baseRevision、重力、支撑面、
 * 资产哈希这些引擎自己维护的不变量。手写 JSON 绕过它们，下次打开必报校验失败。
 *
 * ## worldBegin 只能调一次
 *
 * 它内部第一件事就是 `clearPublicDraft()` —— 反复调会把刚拿到的草稿丢掉，
 * 后面 worldApply 的 baseRevision 直接失效。而草稿是全局单例（publicDraft），
 * 所以「重试」也没意义：要么等它成功，要么这次就放弃。
 * 于是这里改成**指数退避**，失败累计到 30 秒才报错，不再每 500ms 打一次。
 *
 * 单步失败**不中断整轮**：一件道具形状不对不该让整个场景白搭。
 * 全部走完后仍然 worldApply，把成功的部分落盘，失败数进结果里。
 */
async function waitEditorThenBuild(plan: NonNullable<typeof props.scenePlan>) {
  const deadline = Date.now() + 30_000
  emit('planProgress', '等待引擎就绪')

  let lastError = ''
  let delay = 400
  for (;;) {
    try {
      // 用 worldBegin 探活：它内部走 ensureEditor()，编辑器没开时会抛错。
      // 成功的同时也就拿到了正式搭景要用的草稿、baseRevision 和工具契约。
      const ready = (await callNodeTool('worldBegin', {}, 20_000)) as
        | { baseRevision?: string; worldTools?: { name: string }[] }
        | undefined
      if (!ready?.baseRevision) throw new Error('引擎没有返回草稿版本')
      await runScenePlan(plan, ready.baseRevision, ready.worldTools)
      return
    } catch (error) {
      lastError = error instanceof Error ? error.message : String(error)
      if (Date.now() > deadline) {
        emit('planDone', { ok: false, error: `引擎没能在 30 秒内就绪：${lastError}` })
        return
      }
      await new Promise((r) => setTimeout(r, delay))
      delay = Math.min(delay * 1.6, 3000)
    }
  }
}

/**
 * 执行计划：逐步 worldTool，最后 worldApply 落盘。
 *
 * @param available worldBegin 返回的 worldTools 名单。**必须按它过滤**：
 *        引擎只认自己这一版导出的工具，计划里写了不存在的名字（比如以后
 *        改名或降级了插件版本）会整轮报错，而不是「这一件没搭上」。
 */
async function runScenePlan(
  plan: NonNullable<typeof props.scenePlan>,
  baseRevision: string,
  available?: { name: string }[],
) {
  const known = available?.length ? new Set(available.map((t) => t.name)) : undefined
  const total = plan.steps.length
  const failures: string[] = []
  let succeeded = 0

  try {
    // 引擎协议强制要求：任何写操作前必须 worldRead 一次。
    // 缺了就是「请先调用 worldRead，读取接受态、真实 ID 与当前能力」——
    // 上一版就是漏了这一步，第一步 createModel 直接失败，整轮零产出。
    emit('planProgress', '读取当前场景')
    try {
      await callNodeTool('worldRead', { section: 'overview' })
    } catch (error) {
      throw new Error(
        `读取场景失败：${error instanceof Error ? error.message : String(error)}`,
      )
    }

    for (let i = 0; i < total; i++) {
      const step = plan.steps[i]!
      if (known && !known.has(step.tool)) {
        failures.push(`${step.note}：引擎不支持工具 ${step.tool}`)
        continue
      }
      emit('planProgress', `(${i + 1}/${total}) ${step.note}`)
      try {
        await callNodeTool('worldTool', { name: step.tool, args: step.args })
        succeeded++
      } catch (error) {
        const reason = error instanceof Error ? error.message : String(error)
        failures.push(`${step.note}：${reason.split('\n')[0]!.slice(0, 160)}`)
        // 参数错要能看见原样发了什么，否则只看到「校验失败」没法定位。
        console.warn('[TrumanMap] 搭景单步失败', step.tool, step.args, error)
      }
    }
    if (!succeeded) throw new Error(failures[0] || `全部 ${total} 步都没能执行`)

    emit('planProgress', '校验并保存场景')
    await callNodeTool('worldApply', { baseRevision })
    // worldApply 走引擎自己的保存通道，落盘后节点要标脏让画布记下新场景。
    emit('dirty')
    emit('planDone', { ok: true, applied: succeeded })
    if (failures.length) console.warn('[TrumanMap] 搭景部分失败：', failures)
  } catch (error) {
    console.error('[TrumanMap] 搭景失败：', error)
    emit('planDone', {
      ok: false,
      error: error instanceof Error ? error.message : String(error),
      applied: succeeded,
    })
  }
}

// ---------------------------------------------------------------------------
// 启动
// ---------------------------------------------------------------------------

async function boot() {
  try {
    const component: NodeComponent = await loadTrumanNode()
    if (!hasProjectSupport(component)) {
      throw new Error('插件版本过旧：不支持独立场景工程（缺少 nodeProject）')
    }

    // 目录：优先用传入的；没有就自动建一个。
    //
    // 【关键】新建的目录必须**回传给节点**（emit('ready', dir)），由节点写进
    // data.workspaceDir。否则下次打开 props.directory 还是空（它是从
    // data.workspaceDir 算来的），又新建一个全新目录 ——
    // 用户看到的就是「我明明生成好了场景，关掉再打开变空白」。
    let dir = props.directory.trim()
    if (!dir) {
      const made = await createWorkspaceDirectory(
        `3D导演台 ${new Date().toLocaleString('zh-CN', { hour12: false }).replace(/[/:]/g, '-')}`,
      )
      dir = made.path
    }

    files = createWorkspaceFiles(dir)
    directory = dir

    // 有旧场景就打开，没有就新建（只新建，不覆盖）
    const listing = await files.list()
    let saved: ProjectFile | undefined
    const exists = listing.entries.some((e) => e.path === fileName.value && e.type === 'file')
    if (exists) {
      saved = await files.readJson<ProjectFile>(fileName.value)
    } else {
      saved = {
        toonflowCanvas: true,
        nodes: [{ id: crypto.randomUUID(), type: NODE_TYPE, position: { x: 0, y: 0 }, data: { label: '3D 导演台' } }],
        edges: [],
        viewport: { x: 0, y: 0, zoom: 1 },
      }
      await files.writeJson(fileName.value, saved, true)
    }

    const node =
      saved?.toonflowCanvas === true && Array.isArray(saved.nodes)
        ? saved.nodes.find((item) => item?.type === NODE_TYPE && typeof item.id === 'string')
        : undefined
    if (!node) throw new Error(`「${fileName.value}」不是有效的场景工程`)

    project = saved
    nodeId.value = node.id
    nodeTypes.value = { [NODE_TYPE]: markRaw(component) }
    nodes.value = [node]

    // 目录是这次新建的，交给节点写进 data.workspaceDir（下次才能找回同一个场景）。
    emit('ready', dir)

    // 搭景计划要等编辑器真正打开 —— worldBegin 内部走 ensureEditor()，
    // 编辑器没开时场景文档还没载入，直接调会报「场景还没载入完」。
    // 这里不阻塞 boot：编辑器打开是插件自己异步做的，等太久会卡住节点渲染。
    /**
     * "剧本预演"优先级：
     *
     *   1. `previs`（分段剧本编译出的搭建计划）→ 引擎原生编辑器能力
     *      布景用 `editorSetTemplate`（40+ 套真实场景），日夜用 `editorWorld`，
     *      对白分镜用 `editorAutoCoverage`。这是本项目能拿到的最好效果，
     *      且**完全不花钱**（纯规则，不调模型）。
     *
     *   2. 只有 `scenePlan` 时才走手写的世界工具序列（兜底）。
     *      它只会堆盒体，质量明显不如上面那条；保留是因为引擎版本
     *      可能没有这些编辑器事件（老插件），那时至少还能出个白模。
     */
    if (props.previs) {
      void waitEditorThenPrevis(props.previs)
    } else if (props.scenePlan?.steps.length) {
      void waitEditorThenBuild(props.scenePlan)
    } else if (props.prompt) {
      void sendPrompt()
    }
  } catch (error) {
    emit('close', error)
  }
}


onMounted(() => {
  void boot()
})

onBeforeUnmount(() => {
  nodes.value = undefined
  nodeTypes.value = {}
})
</script>

<style scoped>
.tmHost {
  position: fixed;
  inset: 0;
  /* 自己不可见、也不挡交互：真正的编辑器由插件 Teleport 到 body */
  pointer-events: none;
  z-index: 0;
}

.tmHostMount {
  position: absolute;
  top: 0;
  left: 0;
  width: 320px;
  height: 240px;
  visibility: hidden;
  pointer-events: none;
}
</style>
