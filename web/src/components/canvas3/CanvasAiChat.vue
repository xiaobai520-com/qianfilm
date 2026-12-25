<script setup lang="ts">
/**
 * 画布的 AI 对话面板。
 *
 * 交互：输入需求 → Agent 返回方案 → 建图 → 确认是否生成。
 * 面板把建图交给 CanvasView ——
 * 那边才有 history（撤销）、applyNodes、addEdges 这些能力。
 */
import { computed, nextTick, ref, watch } from 'vue'
import { t } from '@/i18n'
import CnIcon from './CnIcon.vue'
import { ChevronDown, Copy, History, Package, Plus, Search, ShieldAlert, Wrench } from 'lucide-vue-next'
import CanvasSkillPicker from './CanvasSkillPicker.vue'
import type { CanvasSkill } from '@/api/canvasSkills'
import { useCanvasAiChat, type AiCanvasExecutionMode, type AiCanvasPlan, type AiCanvasModels } from '@/canvas3/aiChat'
import { useCanvasTextQuote } from '@/canvas3/billedText'
import { useCanvasChatHistory } from '@/canvas3/chatHistory'
import {
  availableVideoResolutions, canvasAgentModels, canvasImageModel, canvasSpeechModel, canvasTextModel,
  canvasVideoModel, defaultVideoResolution, loadStudioConfig, modelLabel, type ModelKind,
} from '@/config/studio'
import { useAuthStore } from '@/stores/auth'

type AiChatNode = {
  id: string
  label: string
  type: string
  preview?: string
  previewKind?: 'image' | 'video' | 'audio'
  voiceCharacter?: string
}

const props = defineProps<{
  open: boolean
  projectId: string
  title?: string
  nodeCount?: number
  nodes?: AiChatNode[]
  readonly?: boolean
  applyPlan: (plan: AiCanvasPlan, models: AiCanvasModels, mode: AiCanvasExecutionMode, projectId: string) => Promise<boolean>
}>()

const emit = defineEmits<{
  (event: 'preview-node', node: AiChatNode): void
  (event: 'close'): void
}>()

const auth = useAuthStore()
const chatScope = computed(() => auth.user?.id && props.projectId ? `${auth.user.id}:${props.projectId}` : '')
const { messages, sending, errorText, requestFor, send, markApplied } = useCanvasAiChat(() => chatScope.value)
const { conversations, currentId, openConversation } = useCanvasChatHistory(chatScope, messages)

const draft = ref('')
const listEl = ref<HTMLElement>()
const inputEl = ref<HTMLTextAreaElement>()
const mirrorEl = ref<HTMLElement>()
const closeButton = ref<HTMLButtonElement>()
const searchInput = ref<HTMLInputElement>()
const chatSearchOpen = ref(false)
const historyOpen = ref(false)
const historyButton = ref<HTMLButtonElement>()
const historyPanel = ref<HTMLElement>()
const chatQuery = ref('')
const filteredMessages = computed(() => {
  const query = chatQuery.value.trim().toLocaleLowerCase()
  return query ? messages.value.filter((item) => `${item.content} ${item.plan?.title ?? ''}`.toLocaleLowerCase().includes(query)) : messages.value
})
const applying = ref(false)
const executionMode = ref<AiCanvasExecutionMode>('manual')
const modeOpen = ref(false)
const modeAnchor = ref<HTMLElement>()
const modeButton = ref<HTMLButtonElement>()
const executionOptions = [
  { id: 'manual', label: '手动确认', detail: 'Agent 在铺到画布前会请求确认', icon: ShieldAlert },
  { id: 'automatic', label: '自动生成', detail: 'Agent 自动铺图并运行，付费生成仍需确认', icon: Wrench },
] as const
const activeExecutionOption = computed(() => executionMode.value === 'manual' ? executionOptions[0] : executionOptions[1])
const modelOpen = ref(false)
const modelButton = ref<HTMLButtonElement>()
const modelPanel = ref<HTMLElement>()
const activeModelKind = ref<ModelKind>('text')
const skillOpen = ref(false)
const skillButton = ref<HTMLButtonElement>()
const skillPanel = ref<HTMLElement>()
const selectedSkill = ref<CanvasSkill | null>(null)
const chosenModels = ref<AiCanvasModels>({ text: '', image: '', video: '', speech: '' })
const defaults = { text: canvasTextModel, image: canvasImageModel, video: canvasVideoModel, speech: canvasSpeechModel }
const modelFields: Array<{ kind: ModelKind; label: string; description: string }> = [
  { kind: 'video', label: '视频模型', description: '用于生成镜头和视频素材。' },
  { kind: 'image', label: '图片模型', description: '用于生成分镜画面和参考图。' },
  { kind: 'text', label: '文本模型', description: '用于 Agent 搭建画布，以及生成剧本和文本。' },
  { kind: 'speech', label: '音频模型', description: '用于将台词或旁白生成配音。' },
]
const modelOptions = computed(() => canvasAgentModels.value ?? { text: [], image: [], video: [], speech: [] })
const selectedModels = computed(() => {
  const selection = { ...chosenModels.value }
  for (const { kind } of modelFields) {
    if (!modelOptions.value[kind].includes(selection[kind])) selection[kind] = ''
  }
  return selection
})
watch(canvasAgentModels, () => { chosenModels.value = selectedModels.value })
const allAutomatic = computed(() => Object.values(chosenModels.value).every((model) => !model))
const modelField = computed(() => modelFields.find((field) => field.kind === activeModelKind.value)!)
const currentModel = computed(() => {
  const kind = activeModelKind.value
  const defaultModel = defaults[kind].value
  return selectedModels.value[kind] || (modelOptions.value[kind].includes(defaultModel) ? defaultModel : '')
})
const agentModelLabel = computed(() => {
  const model = selectedModels.value.text || canvasTextModel.value
  return model && modelOptions.value.text.includes(model) ? modelLabel('text', model) : t('自动选择')
})
const videoResolutions = computed(() => availableVideoResolutions(currentModel.value, 'canvas'))
const videoResolution = computed(() => defaultVideoResolution(currentModel.value, 'canvas'))
const working = computed(() => sending.value || applying.value)

function closeModelPicker(restoreFocus = false) {
  modelOpen.value = false
  if (restoreFocus) modelButton.value?.focus()
}

function toggleModelPicker() {
  if (modelOpen.value) return closeModelPicker()
  mentionOpen.value = false
  skillOpen.value = false
  modeOpen.value = false
  activeModelKind.value = 'text'
  modelOpen.value = true
  void loadStudioConfig(auth.user?.id, { refresh: true })
  void nextTick(() => modelPanel.value?.querySelector<HTMLElement>('[aria-pressed="true"]')?.focus())
}

function onPanelPointerDown(event: PointerEvent) {
  if (event.target instanceof Node && !modelPanel.value?.contains(event.target) && !modelButton.value?.contains(event.target)) {
    closeModelPicker()
  }
  if (event.target instanceof Node && !skillPanel.value?.contains(event.target) && !skillButton.value?.contains(event.target)) {
    skillOpen.value = false
  }
  if (event.target instanceof Node && !modeAnchor.value?.contains(event.target)) modeOpen.value = false
  if (event.target instanceof Node && !historyPanel.value?.contains(event.target) && !historyButton.value?.contains(event.target)) {
    historyOpen.value = false
  }
}

function onEscape() {
  if (modelOpen.value) closeModelPicker(true)
  else if (skillOpen.value) { skillOpen.value = false; skillButton.value?.focus() }
  else if (modeOpen.value) { modeOpen.value = false; modeButton.value?.focus() }
  else if (historyOpen.value) { historyOpen.value = false; historyButton.value?.focus() }
  else if (chatSearchOpen.value) toggleChatSearch()
  else emit('close')
}

function toggleChatSearch() {
  historyOpen.value = false
  chatSearchOpen.value = !chatSearchOpen.value
  if (chatSearchOpen.value) void nextTick(() => searchInput.value?.focus())
  else chatQuery.value = ''
}

function toggleChatHistory() {
  if (working.value) return
  historyOpen.value = !historyOpen.value
  chatSearchOpen.value = false
  chatQuery.value = ''
  if (historyOpen.value) void nextTick(() => historyPanel.value?.querySelector('button')?.focus())
}

function selectConversation(id?: string) {
  if (working.value) return
  historyOpen.value = false
  if (id === currentId.value) return
  openConversation(id)
  chatQuery.value = ''
  draft.value = ''
  errorText.value = ''
  void nextTick(() => inputEl.value?.focus())
}

const copiedMessageId = ref('')
async function copyReply(id: string, content: string) {
  try {
    await navigator.clipboard.writeText(content)
    copiedMessageId.value = id
  } catch {
    errorText.value = t('复制失败，请手动选择文本')
  }
}

function toggleSkills() {
  closeModelPicker()
  mentionOpen.value = false
  modeOpen.value = false
  skillOpen.value = !skillOpen.value
}

function toggleExecutionMode() {
  closeModelPicker()
  skillOpen.value = false
  mentionOpen.value = false
  modeOpen.value = !modeOpen.value
  if (modeOpen.value) void nextTick(() => modeAnchor.value?.querySelector<HTMLButtonElement>('[aria-checked="true"]')?.focus())
}

function chooseExecutionMode(mode: AiCanvasExecutionMode) {
  executionMode.value = mode
  modeOpen.value = false
  modeButton.value?.focus()
}

function onModeMenuKeys(event: KeyboardEvent) {
  if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
  const options = Array.from(modeAnchor.value?.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]') ?? [])
  if (!options.length) return
  const at = options.indexOf(document.activeElement as HTMLButtonElement)
  const next = event.key === 'Home' ? 0 : event.key === 'End' ? options.length - 1
    : (at + options.length + (event.key === 'ArrowDown' ? 1 : -1)) % options.length
  event.preventDefault()
  options[next]?.focus()
}

function chooseSkill(skill: CanvasSkill | null) {
  selectedSkill.value = skill
  skillOpen.value = false
  inputEl.value?.focus()
}

function refreshSelectedSkill(skills: CanvasSkill[]) {
  if (selectedSkill.value) selectedSkill.value = skills.find((skill) => skill.id === selectedSkill.value?.id) ?? null
}

watch(() => props.open, (open) => { if (!open) { closeModelPicker(); skillOpen.value = false; modeOpen.value = false; historyOpen.value = false } })
watch(() => auth.user?.id, () => { selectedSkill.value = null; skillOpen.value = false; draft.value = ''; errorText.value = ''; historyOpen.value = false })

const placeholders = [
  '帮我做一个 30 秒的都市悬疑短剧，主角在便利店遇到故人',
  '古风宅斗，三幕，需要旁白台词',
  '把上面的方案改成更适合竖屏短视频的节奏',
]

const request = computed(() => {
  if (!props.open || !props.projectId || props.readonly) return null
  return requestFor(props.projectId, draft.value, {
    title: props.title,
    nodeCount: props.nodeCount,
    nodes: props.nodes,
  }, selectedModels.value, selectedSkill.value)
})
const { label: quoteLabel, error: quoteError } = useCanvasTextQuote(request)
const canSend = computed(() => !!request.value && !working.value)

/* ---------- @ 引用画布节点 ---------- */

const mentionOpen = ref(false)
const mentionQuery = ref('')
const mentionIndex = ref(0)
let mentionStart = 0

const mentionChoices = computed(() => {
  const query = mentionQuery.value.trim().toLowerCase()
  const list = (props.nodes || []).filter((node) => {
    if (!query) return true
    return node.label.toLowerCase().includes(query) || node.id.toLowerCase().includes(query)
  })
  return list.slice(0, 8)
})

function escapeHtml(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

/**
 * textarea 本身不能给局部文字上色，所以在它后面铺一层同样排版的镜像。
 * 找到草稿里已经选中的 @节点名，用高亮 span 包起来；textarea 文字透明、
 * 只保留光标，用户看到的就是镜像里的高亮。
 */
const highlightedDraft = computed(() => {
  const text = draft.value
  if (!text) return ''
  const nodes = [...(props.nodes || [])].sort((a, b) => b.label.length - a.label.length)
  let html = ''
  let cursor = 0
  while (cursor < text.length) {
    if (text[cursor] === '@') {
      const matched = nodes.find((node) => node.label.length > 0 && text.startsWith(node.label, cursor + 1))
      if (matched) {
        html += `<span class="cn-ai-mention-hl" data-node-id="${escapeHtml(matched.id)}">@${escapeHtml(matched.label)}</span>`
        cursor += matched.label.length + 1
        continue
      }
    }
    html += escapeHtml(text[cursor]!)
    cursor += 1
  }
  return html
})

function syncInputScroll() {
  if (!mirrorEl.value || !inputEl.value) return
  mirrorEl.value.scrollTop = inputEl.value.scrollTop
  mirrorEl.value.scrollLeft = inputEl.value.scrollLeft
}

function onInputClick() {
  syncMention()
}

function onMirrorClick(event: MouseEvent) {
  const target = event.target as HTMLElement | null
  const id = target?.closest<HTMLElement>('[data-node-id]')?.dataset.nodeId
  const node = id ? (props.nodes || []).find((item) => item.id === id) : undefined
  if (node) emit('preview-node', node)
}

function syncMention(event?: Event) {
  const el = inputEl.value
  if (!el) {
    mentionOpen.value = false
    return
  }
  const value = (event?.target as HTMLTextAreaElement | null)?.value ?? draft.value
  const caret = el.selectionStart ?? value.length
  const match = value.slice(0, caret).match(/(?:^|\s)@([^\s@]*)$/)
  if (!match) {
    mentionOpen.value = false
    return
  }
  mentionQuery.value = match[1]
  mentionStart = caret - match[1].length - 1
  mentionIndex.value = 0
  mentionOpen.value = true
}

function chooseMention(node: { id: string; label: string }) {
  const el = inputEl.value
  const current = el?.value ?? draft.value
  const caret = el?.selectionStart ?? current.length
  const before = current.slice(0, mentionStart)
  const after = current.slice(caret)
  const spacer = after.startsWith(' ') || after.length === 0 ? '' : ' '
  draft.value = `${before}@${node.label}${spacer}${after}`
  mentionOpen.value = false
  nextTick(() => {
    const pos = before.length + node.label.length + 2
    el?.focus({ preventScroll: true })
    el?.setSelectionRange(pos, pos)
  })
}

/** 由父组件在「Agent 辅助创作」按钮点击时调用：把当前节点插入 @ 引用。 */
function mentionNode(id: string, label?: string) {
  const node = (props.nodes || []).find((item) => item.id === id)
  const name = label || node?.label || id
  const prefix = draft.value.trim().length > 0 && !draft.value.endsWith(' ') ? ' ' : ''
  draft.value += `${prefix}@${name} `
  mentionOpen.value = false
  nextTick(() => {
    const len = draft.value.length
    inputEl.value?.focus({ preventScroll: true })
    inputEl.value?.setSelectionRange(len, len)
  })
}

async function submit() {
  const input = request.value
  if (!input || working.value) return
  const mode = executionMode.value
  const response = await send(input, selectedModels.value)
  if (response) {
    draft.value = ''
    if (mode === 'automatic' && response.plan && response.models) {
      await applyMessage(response.id, response.plan, response.models, mode, input.projectId)
    }
  }
  scrollToEnd()
}

async function scrollToEnd() {
  await nextTick()
  const el = listEl.value
  if (el) el.scrollTop = el.scrollHeight
}

function onKeydown(event: KeyboardEvent) {
  if (mentionOpen.value && mentionChoices.value.length) {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      const count = mentionChoices.value.length
      mentionIndex.value = (mentionIndex.value + (event.key === 'ArrowDown' ? 1 : count - 1)) % count
      return
    }
    if (event.key === 'Enter') {
      event.preventDefault()
      chooseMention(mentionChoices.value[mentionIndex.value]!)
      return
    }
    if (event.key === 'Escape') {
      event.preventDefault()
      mentionOpen.value = false
      return
    }
  }
  // Enter 发送，Shift+Enter 换行 —— 和常见 IM 一致
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
    event.preventDefault()
    void submit()
  }
}

function onBeforeInput(event: InputEvent) {
  const input = inputEl.value
  if (!input || event.isComposing || !event.cancelable || input.value !== draft.value) return
  const backward = event.inputType === 'deleteContentBackward'
  if (!backward && event.inputType !== 'deleteContentForward') return
  let start = input.selectionStart
  let end = input.selectionEnd
  const hitStart = start === end && backward ? start - 1 : start
  const hitEnd = start === end && !backward ? end + 1 : end
  for (const node of props.nodes || []) {
    const token = `@${node.label}`
    let tokenStart = draft.value.indexOf(token)
    while (tokenStart >= 0) {
      const tokenEnd = tokenStart + token.length
      const adjacentSeparator = backward && start === end && tokenEnd === start - 1 && /\s/.test(draft.value[tokenEnd] || '')
      if ((tokenStart < hitEnd && tokenEnd > hitStart) || adjacentSeparator) {
        start = Math.min(start, tokenStart)
        end = Math.max(end, tokenEnd + (adjacentSeparator ? 1 : 0))
      }
      tokenStart = draft.value.indexOf(token, tokenStart + token.length)
    }
  }
  if (start === input.selectionStart && end === input.selectionEnd) return
  event.preventDefault()
  input.setRangeText('', start, end, 'end')
  draft.value = input.value
  mentionOpen.value = false
  nextTick(() => input.setSelectionRange(start, start))
}

async function applyMessage(id: string, plan: AiCanvasPlan, models: AiCanvasModels, mode: AiCanvasExecutionMode = 'manual', projectId = props.projectId) {
  if (props.readonly || working.value) return
  applying.value = true
  errorText.value = ''
  try {
    markApplied(id, await props.applyPlan(plan, models, mode, projectId))
  } catch (error) {
    markApplied(id, false)
    errorText.value = error instanceof Error ? error.message : t('搭建画布失败')
  } finally {
    applying.value = false
  }
}

function focusInput() {
  const target = inputEl.value?.disabled ? closeButton.value : inputEl.value
  target?.focus({ preventScroll: true })
  void scrollToEnd()
}

defineExpose({ focusInput, mentionNode })

watch(messages, scrollToEnd, { deep: true })
</script>

<template>
  <aside
    class="cn-ai cn-glass"
    role="dialog"
    :aria-label="t('千影小助手')"
    :inert="!open"
    @pointerdown.stop="onPanelPointerDown"
    @wheel.stop
    @keydown.esc.stop.prevent="onEscape"
    @keydown.stop
  >
    <header class="cn-ai-head">
      <div class="cn-ai-heading">
        <span class="cn-ai-title">{{ t('千影小助手') }}</span>
        <span class="cn-ai-status" :class="{ 'is-busy': working }">{{ t(working ? '处理中' : '待命') }}</span>
      </div>
      <div class="cn-ai-actions">
        <button type="button" :title="t('搜索消息')" :aria-label="t('搜索消息')" :aria-expanded="chatSearchOpen" @click="toggleChatSearch">
          <Search :size="15" aria-hidden="true" />
        </button>
        <button ref="historyButton" type="button" :title="t('历史记录')" :aria-label="t('历史记录')" :aria-expanded="historyOpen" :disabled="working" @click="toggleChatHistory">
          <History :size="15" aria-hidden="true" />
        </button>
        <button type="button" :title="t('新建对话')" :aria-label="t('新建对话')" :disabled="working" @click="selectConversation()">
          <Plus :size="15" aria-hidden="true" />
        </button>
        <button ref="closeButton" type="button" :aria-label="t('关闭')" @click="emit('close')">
          <CnIcon name="x" :size="14" />
        </button>
      </div>
    </header>
    <section v-if="historyOpen" ref="historyPanel" class="cn-ai-history" :aria-label="t('历史记录')">
      <header><strong>{{ t('历史记录') }}</strong><button type="button" @click="selectConversation()"><Plus :size="13" />{{ t('新建对话') }}</button></header>
      <p v-if="!conversations.length" class="cn-ai-empty-hint">{{ t('还没有对话记录') }}</p>
      <button v-for="item in conversations" :key="item.id" type="button" class="cn-ai-history-row" :aria-current="item.id === currentId ? 'true' : undefined" @click="selectConversation(item.id)">
        <strong>{{ item.messages.find((message) => message.role === 'user')?.content ?? item.messages[0]?.content }}</strong>
        <small>{{ new Date(item.updatedAt).toLocaleString() }}<template v-if="item.id === currentId"> · {{ t('当前对话') }}</template></small>
      </button>
    </section>
    <label v-if="chatSearchOpen" class="cn-ai-chat-search">
      <Search :size="14" aria-hidden="true" />
      <input ref="searchInput" v-model="chatQuery" type="search" :aria-label="t('搜索消息')" :placeholder="t('搜索消息')" />
    </label>

    <div ref="listEl" class="cn-ai-list">
      <div v-if="!messages.length" class="cn-ai-empty">
        <p class="cn-ai-empty-title">说一句话，我帮你把短剧搭成画布</p>
        <p class="cn-ai-empty-hint">{{ t('描述你的任务，或用 @ 把画布节点交给 Agent。') }}</p>
        <div class="cn-ai-samples">
          <button v-for="item in placeholders" :key="item" type="button" @click="draft = item">{{ item }}</button>
        </div>
      </div>

      <p v-if="chatQuery.trim() && messages.length && !filteredMessages.length" class="cn-ai-empty-hint" role="status">{{ t('没有匹配的消息') }}</p>
      <div v-for="message in filteredMessages" :key="message.id" class="cn-ai-msg" :class="`is-${message.role}`">
        <div class="cn-ai-bubble">{{ message.content }}</div>

        <div v-if="message.plan" class="cn-ai-plan">
          <div class="cn-ai-plan-meta">
            <strong>{{ message.plan.title || '画布方案' }}</strong>
            <span>{{ message.plan.nodes.length }} 个节点 · {{ message.plan.edges.length }} 条连线</span>
          </div>
          <ul class="cn-ai-plan-nodes">
            <li v-for="node in message.plan.nodes.slice(0, 8)" :key="node.key">
              <em>{{ node.label || node.type.replace('remote-', '') }}</em>
              <span>{{ node.prompt ? node.prompt.slice(0, 40) : '' }}</span>
            </li>
            <li v-if="message.plan.nodes.length > 8" class="is-more">
              还有 {{ message.plan.nodes.length - 8 }} 个节点…
            </li>
          </ul>
          <button
            type="button"
            class="cn-ai-apply"
            :disabled="readonly || working || message.applied === 'done'"
            @click="applyMessage(message.id, message.plan, message.models!)"
          >
            <CnIcon :name="message.applied === 'done' ? 'check' : 'plus'" :size="14" />
            {{ t(message.applied === 'done' ? '已搭好画布' : applying ? '正在搭建…' : '确认铺到画布') }}
          </button>
        </div>
        <div v-if="message.role === 'assistant'" class="cn-ai-message-actions">
          <button type="button" :aria-label="t('复制')" :title="t(copiedMessageId === message.id ? '已复制' : '复制')" @click="copyReply(message.id, message.content)">
            <CnIcon v-if="copiedMessageId === message.id" name="check" :size="14" /><Copy v-else :size="14" aria-hidden="true" />
          </button>
        </div>
      </div>

      <div v-if="sending" class="cn-ai-msg is-assistant">
        <div class="cn-ai-bubble is-typing">
          <span /><span /><span />
        </div>
      </div>
    </div>

    <footer class="cn-ai-foot">
      <div v-if="quoteError || quoteLabel" class="cn-ai-tip" :class="{ 'cn-ai-quote': quoteLabel, 'cn-ai-err': quoteError }" role="status">
        {{ quoteError || quoteLabel }}
      </div>
      <div v-if="mentionOpen && mentionChoices.length" class="cn-ai-mentions" role="listbox" :aria-label="t('引用节点')">
        <button
          v-for="(node, index) in mentionChoices"
          :key="node.id"
          type="button"
          role="option"
          :aria-selected="index === mentionIndex"
          :class="{ 'is-on': index === mentionIndex }"
          @mousedown.prevent
          @click="chooseMention(node)"
        >
          <strong>@{{ node.label }}</strong>
          <small>{{ node.type.replace('remote-', '') }}</small>
        </button>
      </div>
      <div class="cn-ai-composer">
      <div v-if="selectedSkill" class="cn-ai-selected-skill">
        <Package :size="13" aria-hidden="true" /><span>{{ selectedSkill.name }}</span>
        <button type="button" :disabled="readonly || working" :aria-label="t('移除当前 Skill')" @click="chooseSkill(null)"><CnIcon name="x" :size="12" /></button>
      </div>
      <div class="cn-ai-input-wrap">
        <div ref="mirrorEl" class="cn-ai-input-mirror" aria-hidden="true" v-html="highlightedDraft" @click="onMirrorClick"></div>
        <textarea
          ref="inputEl"
          v-model="draft"
          class="cn-ai-input"
          rows="3"
          :placeholder="'写下灵感、剧情或任务，输入 @ 引用画布节点'"
          :aria-label="t('描述你要做的短剧')"
          :disabled="readonly || working"
          @input="syncMention"
          @beforeinput="onBeforeInput"
          @keydown="onKeydown"
          @keyup="syncMention"
          @click="onInputClick"
          @scroll="syncInputScroll"
          @blur="mentionOpen = false"
        />
      </div>
      <div class="cn-ai-foot-bar">
        <div ref="modeAnchor" class="cn-ai-mode-anchor">
          <button ref="modeButton" type="button" class="cn-ai-model-trigger cn-ai-mode-trigger" :aria-expanded="modeOpen"
            aria-haspopup="menu" :disabled="readonly || working" @click="toggleExecutionMode">
            <component :is="activeExecutionOption.icon" :size="14" aria-hidden="true" />
            <span>{{ t(activeExecutionOption.label) }}</span><ChevronDown :size="11" aria-hidden="true" />
          </button>
          <div v-if="modeOpen" class="cn-ai-mode-menu" role="menu" :aria-label="t('执行模式')" @keydown="onModeMenuKeys">
            <button v-for="option in executionOptions" :key="option.id" type="button" role="menuitemradio"
              :aria-checked="executionMode === option.id" @click="chooseExecutionMode(option.id)">
              <component :is="option.icon" :size="16" aria-hidden="true" />
              <span><strong>{{ t(option.label) }}</strong><small>{{ t(option.detail) }}</small></span>
              <CnIcon v-if="executionMode === option.id" name="check" :size="15" />
            </button>
          </div>
        </div>
        <button ref="skillButton" type="button" class="cn-ai-model-trigger cn-ai-skill-trigger" :aria-expanded="skillOpen"
          :disabled="readonly || working" :title="t('选择 Skill')" :aria-label="t('选择 Skill')" @click="toggleSkills">
          <Package :size="14" aria-hidden="true" /><span>Skill</span>
        </button>
        <button ref="modelButton" type="button" class="cn-ai-model-trigger" :aria-expanded="modelOpen"
          :aria-label="t('模型设置')" :disabled="readonly || working" @click="toggleModelPicker">
          <CnIcon name="box-multiple" :size="15" /><small class="cn-ai-choice-label">{{ agentModelLabel }}</small>
        </button>
        <button type="button" class="cn-ai-send" :aria-label="t('发送')" :disabled="!canSend" @click="submit()">
          <CnIcon name="arrow-up" :size="15" />
        </button>
      </div>
      </div>
      <div v-if="skillOpen" ref="skillPanel">
        <CanvasSkillPicker :selected="selectedSkill" :disabled="readonly || working" @select="chooseSkill" @refresh="refreshSelectedSkill" />
      </div>
      <section v-if="modelOpen" ref="modelPanel" class="cn-ai-model-picker" :aria-label="t('模型设置')">
        <header class="cn-ai-model-head">
          <div class="cn-ai-model-tabs" role="group" :aria-label="t('模型类别')">
            <button v-for="field in modelFields" :key="field.kind" type="button"
              :aria-pressed="activeModelKind === field.kind" @click="activeModelKind = field.kind">{{ t(field.label) }}</button>
          </div>
          <button type="button" class="cn-ai-model-reset" :disabled="allAutomatic || working"
            @click="chosenModels = { text: '', image: '', video: '', speech: '' }">{{ t('全部自动') }}</button>
        </header>
        <div class="cn-ai-model-body">
          <div class="cn-ai-model-list">
            <h3>{{ t('模型选择') }}</h3>
            <p v-if="!modelOptions[activeModelKind].length" class="cn-ai-model-empty">{{ t('当前套餐暂无可选模型') }}</p>
            <button type="button" class="cn-ai-model-option" :aria-pressed="!chosenModels[activeModelKind]" :disabled="working"
              @click="chosenModels[activeModelKind] = ''">
              <CnIcon :name="chosenModels[activeModelKind] ? 'sparkles' : 'check'" :size="14" />
              <span>{{ t('智能选择') }}<small>{{ t('使用画布默认模型') }}</small></span>
            </button>
            <button v-for="model in modelOptions[activeModelKind]" :key="model" type="button" class="cn-ai-model-option"
              :aria-pressed="chosenModels[activeModelKind] === model" :disabled="working" @click="chosenModels[activeModelKind] = model">
              <CnIcon v-if="chosenModels[activeModelKind] === model" name="check" :size="14" />
              <i v-else aria-hidden="true">•</i>
              <span>{{ modelLabel(activeModelKind, model) }}</span>
            </button>
          </div>
          <div class="cn-ai-model-details" aria-live="polite">
            <h3>{{ t('当前模型') }}</h3>
            <strong>{{ currentModel ? modelLabel(activeModelKind, currentModel) : t('尚未配置') }}</strong>
            <p>{{ t(modelField.description) }}</p>
            <template v-if="activeModelKind === 'video' && videoResolutions.length">
              <h3>{{ t('支持的分辨率') }}</h3>
              <div class="cn-ai-model-resolutions">
                <span v-for="value in videoResolutions" :key="value" :class="{ 'is-default': value === videoResolution }">{{ value }}</span>
              </div>
            </template>
          </div>
        </div>
      </section>
      <p v-if="errorText && errorText !== quoteError" class="cn-ai-submit-error cn-ai-err" role="alert">{{ errorText }}</p>
    </footer>
  </aside>
</template>

<style scoped>
.cn-ai {
  --agent-panel: #272729;
  --agent-bg: #212121;
  --agent-border: #ffffff21;
  --agent-text: #e8eaf0;
  --agent-muted: #9ba4b2;
  --agent-chip: #ffffff14;
  --agent-composer: #ffffff09;
  --agent-send: #fff;
  --agent-send-text: #1b1b1b;
  --agent-accent: #47cfcc;
  --cn-text: var(--agent-text);
  --cn-muted: var(--agent-muted);
  --cn-border: var(--agent-border);
  --cn-glass-radius: 14px;
  display: flex;
  flex-direction: column;
  min-height: 0;
  min-width: 0;
  box-sizing: border-box;
  overflow: hidden;
  background: var(--agent-bg);
  color: var(--agent-text);
  border-color: var(--agent-border);
  box-shadow: 0 18px 48px #0005;
}
.cn-ai.cn-ai-popover {
  --cn-glass-radius: 0px;
  box-shadow: -12px 0 36px #0004;
}

:global(html[data-theme='light']) .cn-ai {
  --agent-panel: #fff;
  --agent-bg: #f8fafc;
  --agent-border: #dce2e9;
  --agent-text: #152334;
  --agent-muted: #637286;
  --agent-chip: #e9eef3;
  --agent-composer: #fff;
  --agent-send: #182433;
  --agent-send-text: #fff;
  --agent-accent: #00858b;
}

.cn-ai-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 36px;
  padding: 4px 10px 4px 12px;
  border-bottom: 1px solid var(--cn-border, rgba(255, 255, 255, 0.08));
  flex: none;
  background: var(--agent-panel);
}

.cn-ai-heading, .cn-ai-status { display: flex; align-items: center; gap: 8px; }
.cn-ai-heading { gap: 10px; }
.cn-ai-status { color: var(--agent-muted); font-size: 11px; }
.cn-ai-status::before { content: ''; width: 5px; height: 5px; border-radius: 50%; background: var(--agent-accent); }
.cn-ai-status.is-busy::before { background: #e7af56; }

.cn-ai-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 14px;
  font-weight: 600;
}

.cn-ai-actions {
  display: inline-flex;
  gap: 4px;
}

.cn-ai-actions button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-muted, #9a9aa4);
  cursor: pointer;
}

.cn-ai-actions button:hover:not(:disabled) {
  background: var(--cn-hover, rgba(255, 255, 255, 0.08));
  color: var(--cn-text, #e7e7ea);
}

.cn-ai-actions button:disabled {
  opacity: 0.35;
  cursor: default;
}

.cn-ai-chat-search { display: flex; align-items: center; gap: 8px; margin: 8px 12px 0; padding-inline: 8px; border-radius: 7px; border: 1px solid var(--agent-border); color: var(--agent-muted); }
.cn-ai-chat-search input { width: 100%; min-width: 0; border: 0; padding: 6px 0; background: transparent; color: var(--agent-text); font: inherit; outline: 0; }
.cn-ai-history { position: absolute; z-index: 8; top: 44px; right: 8px; width: min(325px, calc(100% - 16px)); max-height: min(410px, 65%); overflow: auto; padding: 7px; border-radius: 10px; border: 1px solid var(--agent-border); background: var(--agent-panel); box-shadow: 0 12px 25px #0006; }
.cn-ai-history header { display: flex; align-items: center; justify-content: space-between; padding: 3px 6px 7px; font-size: 12px; }
.cn-ai-history button { display: flex; align-items: center; gap: 4px; padding: 6px 8px; border: 0; border-radius: 6px; background: transparent; color: var(--agent-text); font: inherit; cursor: pointer; }
.cn-ai-history button:hover, .cn-ai-history button[aria-current='true'] { background: var(--agent-chip); }
.cn-ai-history button.cn-ai-history-row { width: 100%; display: grid; gap: 3px; text-align: left; font-size: 12px; }
.cn-ai-history-row strong { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.cn-ai-history-row small { color: var(--agent-muted); }
.cn-ai-history > p { margin: 6px; }
.cn-ai-message-actions { padding-inline-start: 6px; display: flex; }
.cn-ai-message-actions button { display: inline-grid; place-items: center; width: 25px; height: 24px; border-radius: 6px; background: transparent; border: 0; color: var(--agent-muted); cursor: pointer; }
.cn-ai-message-actions button:hover { background: var(--agent-chip); color: var(--agent-text); }

.cn-ai-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 16px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.cn-ai-empty {
  margin: auto 0;
  text-align: left;
}

.cn-ai-empty-title {
  margin: 0 0 6px;
  font-size: 13px;
  font-weight: 600;
}

.cn-ai-empty-hint {
  margin: 0 0 12px;
  font-size: 11.5px;
  line-height: 1.65;
  color: var(--cn-muted, #9a9aa4);
}

.cn-ai-samples {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.cn-ai-samples button {
  padding: 8px 10px;
  border: 1px solid var(--cn-border, rgba(255, 255, 255, 0.1));
  border-radius: 8px;
  background: transparent;
  color: var(--cn-text, #e7e7ea);
  font-size: 11.5px;
  line-height: 1.5;
  text-align: left;
  cursor: pointer;
}

.cn-ai-samples button:hover {
  border-color: var(--cn-accent, #6b8afd);
  background: var(--cn-hover, rgba(255, 255, 255, 0.05));
}

.cn-ai-msg {
  display: flex;
  flex-direction: column;
  gap: 6px;
  /* 同上：不写 min-width:0 的话，消息里的长英文/长数字会把整列撑宽，
     气泡和方案卡片一起溢出面板。 */
  min-width: 0;
  max-width: 100%;
}

.cn-ai-msg.is-user {
  align-items: flex-end;
}

.cn-ai-bubble {
  padding: 8px 11px;
  border-radius: 14px;
  background: transparent;
  font-size: 13px;
  line-height: 1.68;
  white-space: pre-wrap;
  word-break: break-word;
  /* 中文可以自由断行，但长英文/URL 不会 —— 必须再加 overflow-wrap 兜住 */
  overflow-wrap: anywhere;
  min-width: 0;
  max-width: 100%;
}

.cn-ai-msg.is-user .cn-ai-bubble {
  background: var(--agent-chip);
  color: var(--agent-text);
  max-width: 88%;
}

.cn-ai-bubble.is-typing {
  display: inline-flex;
  gap: 4px;
  padding: 10px 12px;
}

.cn-ai-bubble.is-typing span {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: currentColor;
  opacity: 0.45;
  animation: cnAiBlink 1.1s infinite ease-in-out;
}

.cn-ai-bubble.is-typing span:nth-child(2) {
  animation-delay: 0.15s;
}

.cn-ai-bubble.is-typing span:nth-child(3) {
  animation-delay: 0.3s;
}

@keyframes cnAiBlink {
  0%,
  80%,
  100% {
    opacity: 0.25;
    transform: translateY(0);
  }
  40% {
    opacity: 0.9;
    transform: translateY(-2px);
  }
}

.cn-ai-plan {
  border: 1px solid var(--cn-border, rgba(255, 255, 255, 0.1));
  border-radius: 10px;
  padding: 9px 10px;
  background: var(--cn-card-bg, rgba(255, 255, 255, 0.04));
  /* 卡片里的节点提示词可能很长，不限制就会把卡片（进而把整个面板）撑宽 */
  min-width: 0;
  max-width: 100%;
  overflow: hidden;
}

.cn-ai-plan-meta {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 7px;
}

.cn-ai-plan-meta strong {
  font-size: 11.5px;
}

.cn-ai-plan-meta span {
  font-size: 10.5px;
  color: var(--cn-muted, #9a9aa4);
  white-space: nowrap;
}

.cn-ai-plan-nodes {
  margin: 0 0 8px;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.cn-ai-plan-nodes li {
  display: flex;
  gap: 6px;
  font-size: 10.5px;
  line-height: 1.5;
  color: var(--cn-muted, #a9a9b4);
}

.cn-ai-plan-nodes em {
  flex: none;
  max-width: 96px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-style: normal;
  color: var(--cn-text, #e7e7ea);
}

.cn-ai-plan-nodes li > span {
  /* flex 子项默认 min-width:auto，会被长文本撑到自然宽度，
     上面的 ellipsis 就永远不生效 —— 表现是文字直接顶出面板被裁掉。
     必须显式给 0 + flex:1，才轮到 overflow:hidden 起作用。 */
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cn-ai-plan-nodes .is-more {
  color: var(--cn-muted, #8a8a95);
}

.cn-ai-apply {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  width: 100%;
  height: 28px;
  border: 0;
  border-radius: 7px;
  background: var(--cn-accent, #4059d6);
  color: #fff;
  font-size: 11.5px;
  font-weight: 600;
  cursor: pointer;
}

.cn-ai-apply:disabled {
  opacity: 0.55;
  cursor: default;
}

.cn-ai-foot {
  position: relative;
  flex: none;
  padding: 12px 12px 14px;
}

.cn-ai-mode-anchor { position: relative; flex: none; }
.cn-ai-mode-menu { position: absolute; z-index: 6; left: 0; bottom: calc(100% + 8px); width: min(300px, calc(100vw - 44px)); padding: 7px; border: 1px solid var(--agent-border); border-radius: 13px; background: var(--agent-panel); box-shadow: 0 10px 28px #0006; }
.cn-ai-mode-menu button { display: flex; align-items: flex-start; width: 100%; gap: 9px; padding: 8px; border: 0; border-radius: 9px; background: transparent; color: var(--agent-text); font: inherit; text-align: left; cursor: pointer; }
.cn-ai-mode-menu button + button { margin-top: 4px; }
.cn-ai-mode-menu button:hover, .cn-ai-mode-menu button:focus-visible, .cn-ai-mode-menu button[aria-checked='true'] { background: var(--agent-chip); }
.cn-ai-mode-menu button > svg { flex: none; margin-top: 2px; }
.cn-ai-mode-menu button > span { flex: 1; min-width: 0; }
.cn-ai-mode-menu strong, .cn-ai-mode-menu small { display: block; }
.cn-ai-mode-menu strong { font-size: 13px; }
.cn-ai-mode-menu small { margin-top: 3px; font-size: 11px; color: var(--agent-muted); line-height: 1.4; }

.cn-ai-composer {
  background: var(--agent-composer);
  border: 1px solid var(--agent-border);
  border-radius: 14px;
  padding: 6px 8px 8px;
}
.cn-ai-selected-skill { display: inline-flex; align-items: center; max-width: calc(100% - 10px); gap: 6px; padding: 3px 6px; margin: 3px 5px 0; border-radius: 6px; border: 1px solid var(--agent-border); background: var(--agent-chip); font-size: 11px; }
.cn-ai-selected-skill span { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.cn-ai-selected-skill button { display: inline-flex; padding: 2px; color: var(--agent-muted); border: 0; background: transparent; cursor: pointer; }

.cn-ai-mentions {
  position: absolute;
  left: 12px;
  right: 12px;
  bottom: calc(100% + 6px);
  z-index: 4;
  max-height: 220px;
  overflow-y: auto;
  padding: 4px;
  border: 1px solid var(--cn-border, rgba(255, 255, 255, 0.13));
  border-radius: 9px;
  background: rgba(24, 30, 38, 0.98);
  box-shadow: 0 14px 30px rgba(0, 0, 0, 0.34);
}

.cn-ai-mentions button {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  width: 100%;
  padding: 7px 9px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: #dce7ee;
  font: inherit;
  font-size: 11.5px;
  text-align: left;
  cursor: pointer;
}

.cn-ai-mentions button:hover,
.cn-ai-mentions button.is-on { background: rgba(255, 255, 255, 0.09); }
.cn-ai-mentions small { color: #8fa0ab; font-size: 10px; }

.cn-ai-foot textarea {
  width: 100%;
  box-sizing: border-box;
  resize: none;
  padding: 8px 10px;
  border: 1px solid var(--cn-border, rgba(255, 255, 255, 0.12));
  border-radius: 8px;
  background: var(--cn-input-bg, rgba(255, 255, 255, 0.04));
  color: inherit;
  font-family: inherit;
  font-size: 12px;
  line-height: 1.6;
  outline: none;
}

.cn-ai-foot textarea:focus {
  border-color: var(--cn-accent, #6b8afd);
}

.cn-ai-input-wrap {
  position: relative;
  border-radius: 8px;
  background: transparent;
}

.cn-ai-input-mirror {
  position: absolute;
  inset: 0;
  z-index: 2;
  box-sizing: border-box;
  padding: 9px 11px;
  overflow: hidden;
  color: var(--cn-text, #dce7ee);
  font-family: inherit;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  overflow-wrap: break-word;
  pointer-events: none;
}

.cn-ai-mention-hl {
  padding: 0 2px;
  border-radius: 4px;
  background: rgba(107, 138, 253, 0.2);
  color: #9db9ff;
  box-decoration-break: clone;
  pointer-events: auto;
  cursor: pointer;
}

.cn-ai-foot textarea.cn-ai-input {
  position: relative;
  z-index: 1;
  background: transparent;
  border-color: transparent;
  color: transparent;
  caret-color: var(--cn-text, #dce7ee);
}

.cn-ai-foot textarea.cn-ai-input::placeholder {
  color: var(--cn-muted, #8a8a95);
}

.cn-ai-foot-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 3px;
}

.cn-ai-model-trigger, .cn-ai-model-picker button {
  border: 0;
  font: inherit;
  cursor: pointer;
}

.cn-ai-model-trigger {
  display: inline-flex;
  flex: 0 1 auto;
  min-width: 0;
  max-width: 40%;
  align-items: center;
  gap: 5px;
  padding: 6px 9px;
  border-radius: 999px;
  border: 1px solid var(--agent-border);
  background: transparent;
  color: var(--agent-text);
  font-size: 12px;
}

.cn-ai-model-trigger small { color: var(--agent-text); font-size: 11px; }
.cn-ai-mode-trigger, .cn-ai-skill-trigger { max-width: none; font-size: 11px; }
.cn-ai-model-trigger svg { flex: none; }
.cn-ai-choice-label { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.cn-ai-tip { min-width: 0; overflow-wrap: anywhere; }
.cn-ai-foot .cn-ai-send { margin-left: auto; flex: none; border-radius: 50%; }
.cn-ai-foot .cn-ai-send:not(:disabled) { background: var(--agent-send); color: var(--agent-send-text); border: 0; }
.cn-ai-foot .cn-ai-send:disabled { background: var(--agent-chip); color: var(--agent-muted); border: 0; opacity: 1; }
.cn-ai-model-trigger:hover:not(:disabled),
.cn-ai-model-trigger[aria-expanded='true'] { background: #3c3c3c; }
.cn-ai-model-trigger:disabled, .cn-ai-model-picker button:disabled { cursor: default; opacity: .5; }

.cn-ai-model-picker {
  position: absolute;
  z-index: 6;
  right: 8px;
  bottom: 48px;
  left: 8px;
  display: flex;
  flex-direction: column;
  max-height: min(342px, calc(100dvh - 165px));
  overflow: hidden;
  border: 1px solid #2c2c2c;
  border-radius: 16px;
  background: #181818;
  color: #ddd;
  font-size: 12px;
  box-shadow: 0 12px 32px #0008;
}

.cn-ai-model-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
  padding: 9px 8px 7px;
}

.cn-ai-model-tabs {
  display: flex;
  min-width: 0;
  overflow-x: auto;
  padding: 2px;
  border-radius: 999px;
  background: #242424;
  scrollbar-width: none;
}

.cn-ai-model-tabs button, .cn-ai-model-reset {
  padding: 5px 7px;
  border-radius: 999px;
  background: transparent;
  color: #aaa;
  white-space: nowrap;
}

.cn-ai-model-reset { color: #c0c0c0; }
.cn-ai-model-tabs button[aria-pressed='true'] { background: #3b3b3b; color: #f5f5f5; }
.cn-ai-model-reset:hover:not(:disabled), .cn-ai-model-tabs button:hover { color: #fff; }

.cn-ai-model-body {
  display: grid;
  grid-template-columns: 1.15fr 1fr;
  min-height: 0;
  overflow-y: auto;
  padding: 0 8px 9px;
  scrollbar-width: thin;
}

.cn-ai-model-list, .cn-ai-model-details { min-width: 0; padding: 6px 8px; }
.cn-ai-model-details { border-left: 1px solid #252525; }
.cn-ai-model-body h3 { margin: 0 0 8px; font-size: 11px; font-weight: 500; color: #a7a7a7; }

.cn-ai-model-option {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  width: 100%;
  margin-bottom: 3px;
  padding: 8px 6px;
  border-radius: 8px;
  background: transparent;
  color: #c1c1c1;
  text-align: left;
  overflow-wrap: anywhere;
}

.cn-ai-model-option:hover, .cn-ai-model-option[aria-pressed='true'] { background: #262626; color: #fff; }
.cn-ai-model-option i { flex: 0 0 14px; text-align: center; font-style: normal; color: #929292; }
.cn-ai-model-option small { display: block; margin-top: 3px; color: #999; font-size: 11px; }
.cn-ai-model-empty { color: #aaa; margin: 0 0 7px; }
.cn-ai-model-details strong { display: block; color: #f2f2f2; font-weight: 600; overflow-wrap: anywhere; }
.cn-ai-model-details p { margin: 5px 0 14px; color: #aaa; line-height: 1.55; }
.cn-ai-model-resolutions { display: flex; flex-wrap: wrap; gap: 3px; padding: 3px; border-radius: 10px; background: #252525; }
.cn-ai-model-resolutions span { padding: 3px 7px; border-radius: 7px; color: #b0b0b0; }
.cn-ai-model-resolutions .is-default { background: #3a3a3a; color: #fff; }
.cn-ai-model-picker button:focus-visible, .cn-ai-model-trigger:focus-visible { outline: 1px solid #aaa; outline-offset: -1px; }

.cn-ai-tip,
.cn-ai-err {
  font-size: 10.5px;
  color: var(--cn-muted, #8a8a95);
  overflow-wrap: anywhere;
}

.cn-ai-tip { margin-left: auto; text-align: right; }

.cn-ai-quote {
  color: inherit;
  font-size: 12px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.cn-ai-err {
  color: var(--cn-danger);
}

.cn-ai-submit-error {
  margin: 6px 0 0;
}

.cn-ai-send {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: 50%;
  background: var(--cn-accent, #4059d6);
  color: #fff;
  cursor: pointer;
}

.cn-ai-send:disabled {
  opacity: 0.4;
  cursor: default;
}
</style>
