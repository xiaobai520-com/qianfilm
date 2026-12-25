/**
 * 画布的 AI 对话与节点方案。
 *
 * ## 它解决什么
 * 画布节点多起来以后，「从零搭一套短剧」需要连好剧本、人物图、场景图、分镜图和视频。
 * 这个面板让用户直接用自然语言说清楚要做什么，
 * 模型回一份**结构化的分镜方案**，前端照着一次性把节点和连线建出来。
 *
 * Agent 搭好节点后，用户再决定是否生成素材。
 */
import { ref } from 'vue'
import { speechVoices, type ModelKind } from '@/config/studio'
import { voiceLabel } from '@/config/voices'
import { runBilledCanvasText, type CanvasTextRequest } from './billedText'
import { defOf, type NodeType } from '@/canvas3/nodes'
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
  imageStage?: AiImageStage
  voiceCharacter?: string
  voiceId?: string
  voiceSourceId?: string
  /** 相对布局位置，模型可以不给（前端按列自动排）。 */
  position?: XYPosition
}

export interface AiCanvasPlan {
  title?: string
  summary?: string
  workflow?: 'short-drama' | 'custom'
  nodes: AiNodePlan[]
  edges: AiEdgePlan[]
}

export type AiCanvasModels = Record<ModelKind, string>
export type AiCanvasExecutionMode = 'manual' | 'automatic'

const imageStages = ['character', 'scene', 'storyboard'] as const
type AiImageStage = typeof imageStages[number]
type WorkflowStage = AiImageStage | 'script' | 'video' | 'voice'

const requiredStages: Record<WorkflowStage, readonly WorkflowStage[]> = {
  script: [],
  character: ['script'],
  scene: ['character'],
  storyboard: ['character', 'scene'],
  video: ['storyboard'],
  voice: [],
}
const stageLabels: Record<WorkflowStage, string> = {
  script: '剧本', character: '人物图', scene: '场景图', storyboard: '分镜图', video: '视频', voice: '角色音色样本',
}

function workflowStage(node: AiNodePlan): WorkflowStage | undefined {
  switch (node.type) {
    case 'remote-textNode': return 'script'
    case 'remote-imageGenerationNode': return node.imageStage
    case 'remote-videoGenerationNode': return 'video'
    case 'remote-audioGenerationNode': return 'voice'
  }
}

function isFullWorkflow(plan: AiCanvasPlan) {
  const hasVideo = plan.nodes.some((node) => node.type === 'remote-videoGenerationNode')
  const hasScript = plan.nodes.some((node) => node.type === 'remote-textNode')
  return plan.workflow === 'short-drama' || (hasVideo && (hasScript || plan.workflow !== 'custom'))
}

// Reject incomplete production graphs before applying them or quoting generation.
export function validateAiVisualPlan(plan: AiCanvasPlan) {
  if (!isFullWorkflow(plan)) return
  const stages = new Map<string, WorkflowStage>()
  const present = new Set<WorkflowStage>()
  for (const node of plan.nodes) {
    const stage = workflowStage(node)
    if (!stage || stages.has(node.key)) throw new Error('短剧方案有重复节点，或没有区分人物图、场景图和分镜图。请重新搭建。')
    if (stage !== 'voice' && !node.prompt?.trim()) throw new Error(`「${node.label || stageLabels[stage]}」缺少生成提示词。请重新搭建。`)
    stages.set(node.key, stage)
    present.add(stage)
  }
  const missing = (['script', ...imageStages, 'video'] as const).filter((stage) => !present.has(stage))
  if (missing.length) throw new Error(`短剧方案缺少${missing.map((stage) => stageLabels[stage]).join('、')}，请重新搭建。`)

  const inputs = new Map<string, Set<WorkflowStage>>()
  for (const edge of plan.edges) {
    const from = stages.get(edge.from)
    const to = stages.get(edge.to)
    if (!from || !to || !(requiredStages[to].includes(from) || (from === 'voice' && to === 'video'))) {
      throw new Error('短剧方案连线不符合「剧本 → 人物图 → 场景图 → 分镜图 → 视频」的顺序，请重新搭建。')
    }
    const connected = inputs.get(edge.to) ?? new Set<WorkflowStage>()
    connected.add(from)
    inputs.set(edge.to, connected)
  }
  for (const [key, stage] of stages) {
    const absent = requiredStages[stage].filter((source) => !inputs.get(key)?.has(source))
    if (absent.length) {
      const name = plan.nodes.find((node) => node.key === key)?.label || stageLabels[stage]
      throw new Error(`「${name}」缺少${absent.map((source) => stageLabels[source]).join('、')}的连线，请重新搭建。`)
    }
  }
}

/** Validate the structured bindings before building or quoting any sample jobs. */
export function validateAiVoicePlan(plan: AiCanvasPlan, availableVoices: readonly string[], existingSamples: ReadonlySet<string>) {
  const videoKeys = new Set(plan.nodes.filter((node) => node.type === 'remote-videoGenerationNode').map((node) => node.key))
  const linkedSamples = new Set(plan.edges.filter((edge) => videoKeys.has(edge.to)).map((edge) => edge.from))
  const roles = new Set<string>()
  const voices = new Set<string>()
  for (const node of plan.nodes) {
    if (node.type !== 'remote-audioGenerationNode') continue
    const role = node.voiceCharacter
    const voice = node.voiceId
    const identity = node.voiceSourceId ? `sample:${node.voiceSourceId}` : `voice:${voice}`
    const sourceValid = node.voiceSourceId ? existingSamples.has(node.voiceSourceId) : !!voice && availableVoices.includes(voice)
    if (!role || role.length > 80 || /[\r\n]/.test(role) || roles.has(role) || !linkedSamples.has(node.key) ||
        !sourceValid || voices.has(identity)) {
      throw new Error('AI 方案未为每个角色绑定独立且可用的音色样本，请重新生成方案。')
    }
    roles.add(role)
    voices.add(identity)
  }
}

export interface ChatMessage {
  id: string
  role: 'user' | 'assistant'
  content: string
  /** 这一条回复里如果带了可落地的方案，就挂在这里。 */
  plan?: AiCanvasPlan
  models?: AiCanvasModels
  /** 应用状态：pending 可应用，done 已应用，error 失败。 */
  applied?: 'pending' | 'done' | 'error'
  at: number
}

/** 让模型知道能用哪些节点、各自吃什么吐什么。 */
const NODE_MENU = `
可用节点（type 必须原样使用）：
- remote-textNode        文本：写提示词 → 输出 STRING。多个文本节点可以串起来（上一段剧情喂下一段）
- remote-imageGenerationNode 图片生成：吃上游 STRING/IMAGE → 输出 IMAGE。完整短剧的每个图片节点必须提供 imageStage，值为 character（人物图）、scene（场景图）或 storyboard（分镜图）。
- remote-videoGenerationNode 视频生成：吃上游 STRING/IMAGE/AUDIO → 输出 VIDEO
- remote-audioGenerationNode 角色音色样本：输出 AUDIO；含 voiceCharacter（角色名），如用户指定已有音频则填 voiceSourceId（现有音频节点的 id），否则填 voiceId（从候选列表选）。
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
  "workflow": "short-drama",
  "summary": "给用户看的方案说明，2-5 句，说清分几段、每段做什么",
  "nodes": [
    { "key": "n1", "type": "remote-textNode", "label": "短剧剧本", "prompt": "剧本写作要求" },
    { "key": "n2", "type": "remote-imageGenerationNode", "imageStage": "character", "label": "人物图 · 小林", "prompt": "完整的人物外形描述" },
    { "key": "n3", "type": "remote-imageGenerationNode", "imageStage": "scene", "label": "场景图 · 雨夜车站", "prompt": "完整的空场描述" },
    { "key": "n4", "type": "remote-imageGenerationNode", "imageStage": "storyboard", "label": "分镜图 · 镜头 01", "prompt": "完整的单帧构图和人物动作" },
    { "key": "n5", "type": "remote-videoGenerationNode", "label": "视频 · 镜头 01", "prompt": "完整的时长、动作、运镜和对白" }
  ],
  "edges": [
    { "from": "n1", "to": "n2" }, { "from": "n2", "to": "n3" }, { "from": "n2", "to": "n4" },
    { "from": "n3", "to": "n4" }, { "from": "n4", "to": "n5" }
  ]
}
3. key 用 n1/n2/n3 这种短标识，edges 里引用它们。
4. 完整短剧标记 workflow="short-drama"，主线必须是「剧本 → 人物图 → 场景图 → 分镜图 → 视频」，五步都不能省略。
    - 剧本：一个文本节点，写清角色、场景、剧情、对白与时长。
    - 人物图：每个主要角色一张，接剧本。写清脸、发型、服装与体态；角色跨镜头复用。
    - 场景图：每个主要场景一张，接相关人物图。只画环境、布景、道具和光线，不画角色。
    - 分镜图：每个要生成视频的镜头一张，同时接该镜头的人物图和场景图。生成该镜头的单幅画面，写清人物站位、景别、构图、动作和视线。
    - 视频：每个视频都接对应的分镜图，人物图和场景图不要越过分镜图直接接视频。写清镜头运动、时长，以及谁在何时说哪句台词。
    只有用户明确只要某个环节时才标记 workflow="custom"，按要求制作该部分。不要用 custom 绕开完整流程。
5. 每个说话角色整张画布只建一个角色音色样本节点，label 用「角色名 · 音色样本」。
    用户用 @ 指定已有音频作参考时，按角色绑定对应 voiceSourceId，不用系统音色替换；否则给各角色选合适且不同的 voiceId。
    不要创建逐幕台词音频；没有现成样本时由系统用统一的试音句生成。一般 3-6 幕，别一次堆太多。
6. 不要建素材节点（imageNode/videoNode/audioNode），那是用户自己上传的。
7. 如果用户只是闲聊或问问题，nodes 和 edges 都给空数组，summary 里正常回答。
8. 连线必须类型匹配，完整短剧只使用第 4 条要求的画面连线。
   - 角色音色样本（AUDIO）→ 该角色说话的所有视频节点。同一个音色节点复用到多个镜头；只参考声线、音高和口音，视频模型按各镜头的对白重新演绎，不播放样本原话。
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
    if (!type.startsWith('remote-') || !defOf(type)) continue
    if (!node.key) continue
    valid.push({
      key: String(node.key),
      type: type as NodeType,
      label: typeof node.label === 'string' ? node.label : undefined,
      prompt: typeof node.prompt === 'string' ? node.prompt : undefined,
      imageStage: imageStages.find((stage) => stage === node.imageStage),
      voiceCharacter: typeof node.voiceCharacter === 'string' ? node.voiceCharacter.trim() : undefined,
      voiceId: typeof node.voiceId === 'string' ? node.voiceId.trim() : undefined,
      voiceSourceId: typeof node.voiceSourceId === 'string' ? node.voiceSourceId.trim() : undefined,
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
    workflow: raw_.workflow === 'short-drama' || raw_.workflow === 'custom' ? raw_.workflow : undefined,
    nodes: valid,
    edges,
  }
}

export function useCanvasAiChat(getScope: () => string = () => '') {
  const messages = ref<ChatMessage[]>([])
  const sending = ref(false)
  const errorText = ref('')

  function requestFor(
    projectId: string,
    text: string,
    context: {
      title?: string
      nodeCount?: number
      nodes?: Array<{ id: string; label: string; type: string; previewKind?: string; voiceCharacter?: string }>
    },
    models: AiCanvasModels,
    skill?: { id: string; revision: number } | null,
  ): CanvasTextRequest | null {
    const content = text.trim()
    if (!content) return null
    const history = messages.value.slice(-7).map(({ role, content }) => ({ role, content }))
    const nodeLines = (context.nodes || [])
      .slice(0, 80)
      .map((node) => `- ${node.label}（${node.type.replace('remote-', '')}，id=${node.id}${node.previewKind === 'audio' ? '，有音频产物' : ''}${node.voiceCharacter ? `，角色音色：${node.voiceCharacter}` : ''}）`)
      .join('\n')
    const nodeContext = nodeLines ? `\n现有节点：\n${nodeLines}` : ''
    const contextLine = `\n\n[当前画布] 项目「${context.title ?? '未命名'}」，已有 ${context.nodeCount ?? 0} 个节点。${nodeContext}`
    const voiceChoices = speechVoices.value.map((id) => `${id}（${voiceLabel(id)}）`).join('、')
    const voiceLine = `\n\n[可用音色] ${voiceChoices || '暂无可用音色；不要编造 voiceId 或创建角色音色样本节点。'}`
    return {
      projectId,
      kind: 'canvas-structure',
      model: models.text || undefined,
      ...(skill ? { skillId: skill.id, skillRevision: skill.revision } : {}),
      messages: [
        { role: 'system', content: SYSTEM_PROMPT + voiceLine + contextLine },
        ...history,
        { role: 'user', content },
      ],
    }
  }

  async function send(request: CanvasTextRequest, models: AiCanvasModels) {
    const content = request.messages[request.messages.length - 1]?.content
    if (!content || sending.value) return false
    errorText.value = ''
    sending.value = true
    const scope = getScope()
    try {
      const reply = await runBilledCanvasText(request)
      if (reply === null || scope !== getScope()) return false
      const plan = parsePlan(reply)
      messages.value.push({ id: crypto.randomUUID(), role: 'user', content, at: Date.now() })
      const response: ChatMessage = {
        id: crypto.randomUUID(),
        role: 'assistant',
        content: plan?.summary || reply,
        plan: plan && plan.nodes.length ? plan : undefined,
        models,
        applied: plan && plan.nodes.length ? 'pending' : undefined,
        at: Date.now(),
      }
      messages.value.push(response)
      return response
    } catch (error) {
      if (scope === getScope()) errorText.value = (error as Error)?.message || '请求失败'
      return false
    } finally {
      sending.value = false
    }
  }

  function markApplied(id: string, ok: boolean) {
    const hit = messages.value.find((m) => m.id === id)
    if (hit) hit.applied = ok ? 'done' : 'error'
  }

  return { messages, sending, errorText, requestFor, send, markApplied }
}

/** 给外部的布局工具用：按依赖层级分列排位置。 */
export function layoutPlan(plan: AiCanvasPlan, origin: XYPosition, gapX = 70, gapY = 40) {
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
  const columns = new Map<number, AiNodePlan[]>()
  plan.nodes.forEach((node) => {
    const depth = isFullWorkflow(plan) && workflowStage(node) === 'voice' ? 3 : depthOf(node.key)
    const list = columns.get(depth) ?? []
    list.push(node)
    columns.set(depth, list)
  })
  const result = new Map<string, XYPosition>()
  let x = origin.x
  for (const [, nodes] of [...columns.entries()].sort(([a], [b]) => a - b)) {
    let y = origin.y
    let width = 0
    const ordered = [...nodes].sort((a, b) => Number(workflowStage(a) === 'voice') - Number(workflowStage(b) === 'voice'))
    for (const node of ordered) {
      const def = defOf(node.type)
      result.set(node.key, { x: Math.round(x), y: Math.round(y) })
      width = Math.max(width, def?.width ?? 360)
      y += (def?.height ?? 260) + gapY
    }
    x += width + gapX
  }
  return result
}
