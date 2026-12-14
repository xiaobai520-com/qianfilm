/**
 * 画布的 AI 对话与节点方案。
 *
 * ## 它解决什么
 * 画布节点多起来以后，「从零搭一套短剧」是很重的体力活：文本 → 图 → 视频 → 配音
 * 四类节点、每条边都要自己连。这个面板让用户直接用自然语言说清楚要做什么，
 * 模型回一份**结构化的分镜方案**，前端照着一次性把节点和连线建出来。
 *
 * 方案由按积分计费的文本任务生成，用户确认后再铺到画布。
 */
import { computed, nextTick, ref, watch } from 'vue'
import { runBilledCanvasText, type CanvasTextRequest } from './billedText'
import type { NodeType } from '@/canvas3/nodes'
import type { XYPosition } from '@vue-flow/core'

/** 一条边：源节点 key → 目标节点 key，端口 id 必须和 NodeDef.handles 对上。 */
export interface AiEdgePlan {
  from: string
  to: string
  fromHandle?: string
  toHandle?: string
}

/** 一个节点。`key` 只用于本次方案内部的边引用，不落库。 */
export interface AiNodePlan {
  key: string
  type: NodeType
  label?: string
  prompt?: string
  /** 相对布局位置，模型可以不给（前端按列自动排）。 */
  position?: XYPosition
}

export interface AiCanvasPlan {
  title?: string
  summary?: string
  nodes: AiNodePlan[]
  edges: AiEdgePlan[]
}

export interface ChatMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  /** 这一条回复里如果带了可落地的方案，就挂在这里。 */
  plan?: AiCanvasPlan
  /** 应用状态：pending 可应用，done 已应用，error 失败。 */
  applied?: 'pending' | 'done' | 'error'
  at: number
}

/** 让模型知道能用哪些节点、各自吃什么吐什么。 */
const NODE_MENU = `
可用节点（type 必须原样使用）：
- remote-textNode        文本：写提示词 → 输出 STRING。多个文本节点可以串起来（上一段剧情喂下一段）
- remote-imageGenerationNode 图片生成：吃上游 STRING/IMAGE → 输出 IMAGE
- remote-videoGenerationNode 视频生成：吃上游 STRING/IMAGE/AUDIO → 输出 VIDEO
- remote-audioGenerationNode 配音生成：吃上游 STRING → 输出 AUDIO（台词写在 prompt 里；一个节点只放一个角色的台词/旁白）
- remote-frameAnalysisNode 逐帧拉片：吃 VIDEO → 不出线（只做分析，不要把它连到后面的节点）
- remote-director3dNode  3D 导演台：吃上游 STRING/IMAGE/VIDEO 做白模预演，**没有输出端口**，
                         所以它只能是整张图的末端，不要从它再往外连
`.trim()

const SYSTEM_PROMPT = `
你是「千影」画布的分镜规划助手。用户会说一段短剧需求，你要把它拆成画布节点图。

要求：
1. 只输出 JSON，不要 markdown 代码块，不要解释。
2. JSON 结构：
{
  "title": "一句话标题",
  "summary": "给用户看的方案说明，2-5 句，说清分几段、每段做什么",
  "nodes": [
    { "key": "n1", "type": "remote-textNode", "label": "第1幕 · 剧本", "prompt": "给这个节点的完整提示词" }
  ],
  "edges": [
    { "from": "n1", "to": "n2" }
  ]
}
3. key 用 n1/n2/n3 这种短标识，edges 里引用它们。
4. prompt 要具体可用：剧本节点写清人物/场景/冲突/时长；图片节点写清画面与构图；
   视频节点写清镜头运动与时长；配音节点把台词逐句写进去。
5. 结构约定：先 1 个剧本节点，再按幕展开 —— 每幕「图片生成 → 视频生成」各一个，
   需要台词时按角色分别建配音节点（一个节点只放一个角色的台词或一段旁白），
   不要把多个角色的台词塞进同一个配音节点。一般 3-6 幕，别一次堆太多。
6. 不要建素材节点（imageNode/videoNode/audioNode），那是用户自己上传的。
7. 如果用户只是闲聊或问问题，nodes 和 edges 都给空数组，summary 里正常回答。
8. 连线必须类型匹配，否则建图时会被丢弃：
   - 文本输出（STRING）→ 图片生成 / 视频生成 / 配音生成
   - 图片输出（IMAGE）→ 图片生成 / 视频生成
   - 配音输出（AUDIO）→ 视频生成（同一镜头的旁白要单独连到该镜头视频生成节点）
   - 不要把音频连到图片生成；不要从逐帧拉片或 3D 导演台往外连。

${NODE_MENU}
`.trim()

/** 从模型回复里抠出 JSON。模型经常裹 ```json 或前后加话。 */
export function parsePlan(raw: string): AiCanvasPlan | undefined {
  if (!raw) return undefined
  const cleaned = raw
    .replace(/^\s*```(?:json)?/i, '')
    .replace(/```\s*$/, '')
    .trim()
  const start = cleaned.indexOf('{')
  const end = cleaned.lastIndexOf('}')
  if (start < 0 || end <= start) return undefined
  let parsed: unknown
  try {
    parsed = JSON.parse(cleaned.slice(start, end + 1))
  } catch {
    return undefined
  }
  if (!parsed || typeof parsed !== 'object') return undefined
  const raw_ = parsed as Record<string, unknown>
  const nodes = Array.isArray(raw_.nodes) ? raw_.nodes : []
  const valid: AiNodePlan[] = []
  for (const item of nodes) {
    if (!item || typeof item !== 'object') continue
    const node = item as Record<string, unknown>
    const type = typeof node.type === 'string' ? node.type : ''
    // 只接受注册表里真实存在的节点类型，模型编出来的直接丢
    if (!type.startsWith('remote-')) continue
    if (!node.key) continue
    valid.push({
      key: String(node.key),
      type: type as NodeType,
      label: typeof node.label === 'string' ? node.label : undefined,
      prompt: typeof node.prompt === 'string' ? node.prompt : undefined,
    })
  }
  const keys = new Set(valid.map((n) => n.key))
  const edges = (Array.isArray(raw_.edges) ? raw_.edges : []).reduce<AiEdgePlan[]>((acc, item) => {
    if (!item || typeof item !== 'object') return acc
    const edge = item as Record<string, unknown>
    const from = String(edge.from ?? '')
    const to = String(edge.to ?? '')
    // 端点必须在本次方案里真实存在，否则连出来就是悬空的
    if (!keys.has(from) || !keys.has(to) || from === to) return acc
    acc.push({
      from,
      to,
      fromHandle: typeof edge.fromHandle === 'string' ? edge.fromHandle : undefined,
      toHandle: typeof edge.toHandle === 'string' ? edge.toHandle : undefined,
    })
    return acc
  }, [])
  if (!valid.length && !edges.length && !raw_.summary) return undefined
  return {
    title: typeof raw_.title === 'string' ? raw_.title : undefined,
    summary: typeof raw_.summary === 'string' ? raw_.summary : undefined,
    nodes: valid,
    edges,
  }
}

/** 面板状态。放在模块级，画布页面重新挂载时对话不丢。 */
const messages = ref<ChatMessage[]>([])
const sending = ref(false)
const errorText = ref('')

export function useCanvasAiChat() {
  const hasPlan = computed(() => messages.value.some((m) => m.plan && m.applied === 'pending'))

  function requestFor(projectId: string, text: string, context: { title?: string; nodeCount?: number }): CanvasTextRequest | null {
    const content = text.trim()
    if (!content) return null
    const history = messages.value.slice(-7).map(({ role, content }) => ({ role, content }))
    const contextLine = `\n\n[当前画布] 项目「${context.title ?? '未命名'}」，已有 ${context.nodeCount ?? 0} 个节点。`
    return {
      projectId,
      kind: 'canvas-structure',
      messages: [
        { role: 'system', content: SYSTEM_PROMPT + contextLine },
        ...history,
        { role: 'user', content },
      ],
    }
  }

  async function send(request: CanvasTextRequest) {
    const content = request.messages[request.messages.length - 1]?.content
    if (!content || sending.value) return false
    errorText.value = ''
    sending.value = true
    try {
      const reply = await runBilledCanvasText(request)
      if (reply === null) return false
      const plan = parsePlan(reply)
      messages.value.push({ id: crypto.randomUUID(), role: 'user', content, at: Date.now() })
      messages.value.push({
        id: crypto.randomUUID(),
        role: 'assistant',
        content: plan?.summary || reply,
        plan: plan && plan.nodes.length ? plan : undefined,
        applied: plan && plan.nodes.length ? 'pending' : undefined,
        at: Date.now(),
      })
      return true
    } catch (error) {
      errorText.value = (error as Error)?.message || '请求失败'
      return false
    } finally {
      sending.value = false
    }
  }

  function markApplied(id: string, ok: boolean) {
    const hit = messages.value.find((m) => m.id === id)
    if (hit) hit.applied = ok ? 'done' : 'error'
  }

  function clear() {
    messages.value = []
    errorText.value = ''
  }

  return { messages, sending, errorText, hasPlan, requestFor, send, markApplied, clear }
}

/** 给外部的布局工具用：按依赖层级分列排位置。 */
export function layoutPlan(plan: AiCanvasPlan, origin: XYPosition, gapX = 360, gapY = 40) {
  const incoming = new Map<string, string[]>()
  plan.nodes.forEach((node) => incoming.set(node.key, []))
  plan.edges.forEach((edge) => incoming.get(edge.to)?.push(edge.from))
  const depthCache = new Map<string, number>()
  const depthOf = (key: string, seen = new Set<string>()): number => {
    const cached = depthCache.get(key)
    if (cached !== undefined) return cached
    if (seen.has(key)) return 0
    seen.add(key)
    const parents = incoming.get(key) ?? []
    const depth = parents.length ? Math.max(...parents.map((p) => depthOf(p, seen) + 1)) : 0
    depthCache.set(key, depth)
    return depth
  }
  const columns = new Map<number, string[]>()
  plan.nodes.forEach((node) => {
    const depth = depthOf(node.key)
    const list = columns.get(depth) ?? []
    list.push(node.key)
    columns.set(depth, list)
  })
  const result = new Map<string, XYPosition>()
  columns.forEach((keys, depth) => {
    keys.forEach((key, index) => {
      result.set(key, {
        x: Math.round(origin.x + depth * gapX),
        y: Math.round(origin.y + index * (220 + gapY)),
      })
    })
  })
  return result
}
