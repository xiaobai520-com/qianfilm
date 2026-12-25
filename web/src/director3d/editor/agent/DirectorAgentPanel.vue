<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { Bot, Loader2, Send, Sparkles, Square, X } from 'lucide-vue-next'
import { modelLabel } from '@/config/studio'
import {
  DirectorAgentSession,
  directorAgentToolLabel,
  readDirectorTextModel,
  type DirectorAgentToolEvent,
} from './directorAgentClient'

type ChatRole = 'user' | 'assistant' | 'error'

interface ChatMessage {
  id: string
  role: ChatRole
  text: string
  tools?: DirectorAgentToolEvent[]
}

function messageId() {
  return `msg_${Date.now()}_${Math.random().toString(36).slice(2, 8)}`
}

const WELCOME: ChatMessage = {
  id: 'welcome',
  role: 'assistant',
  text: '我是场景搭建助手。直接说「搭一个深夜办公室，两个人对坐」或「在场景中央加一张桌子和两把椅子」，我会调用几何体/角色/机位工具直接搭出来。',
}

const open = ref(false)
const messages = ref<ChatMessage[]>([WELCOME])
const input = ref('')
const running = ref(false)
const status = ref('')
const modelName = ref('DeepSeek')
const listRef = ref<HTMLDivElement | null>(null)
const inputRef = ref<HTMLTextAreaElement | null>(null)
let session: DirectorAgentSession | null = null
let abortController: AbortController | null = null
let focusTimer: number | undefined

watch(
  [messages, status],
  async () => {
    await nextTick()
    const list = listRef.value
    if (list) list.scrollTop = list.scrollHeight
  },
  { deep: true },
)

watch(open, (isOpen) => {
  if (!isOpen) return
  focusTimer = window.setTimeout(() => inputRef.value?.focus(), 120)
  void readDirectorTextModel().then((model) => {
    if (model) modelName.value = modelLabel('text', model)
  })
})

onBeforeUnmount(() => {
  if (focusTimer !== undefined) window.clearTimeout(focusTimer)
  abortController?.abort()
  void session?.close()
  session = null
})

function patchAssistant(id: string, patch: (current: ChatMessage) => ChatMessage) {
  messages.value = messages.value.map((message) => (message.id === id ? patch(message) : message))
}

function upsertTool(id: string, event: DirectorAgentToolEvent) {
  patchAssistant(id, (message) => {
    const tools = [...(message.tools ?? [])]
    const index = tools.findIndex((tool) => tool.id === event.id)
    if (index >= 0) tools[index] = { ...tools[index], ...event }
    else tools.push(event)
    return { ...message, tools }
  })
}

function getToolLabel(tool: DirectorAgentToolEvent) {
  return `${directorAgentToolLabel(tool.name)}${tool.status === 'error' ? ' · 失败' : ''}`
}

async function send() {
  const prompt = input.value.trim()
  if (!prompt || running.value) return
  input.value = ''
  running.value = true
  status.value = '连接 Agent'
  const userMessage: ChatMessage = { id: messageId(), role: 'user', text: prompt }
  const assistantId = messageId()
  const assistantMessage: ChatMessage = { id: assistantId, role: 'assistant', text: '', tools: [] }
  messages.value = [...messages.value, userMessage, assistantMessage]

  const controller = new AbortController()
  abortController = controller
  try {
    const agentSession = session ?? new DirectorAgentSession()
    session = agentSession
    await agentSession.ask(
      prompt,
      {
        onText: (text) => {
          status.value = ''
          patchAssistant(assistantId, (message) => ({ ...message, text }))
        },
        onTool: (event) => {
          status.value = event.status === 'running' ? directorAgentToolLabel(event.name) : ''
          upsertTool(assistantId, event)
        },
        onStatus: (message) => {
          status.value = message
        },
      },
      controller.signal,
    )
  } catch (error) {
    if (controller.signal.aborted) {
      patchAssistant(assistantId, (message) => ({
        ...message,
        text: message.text || '本轮已停止。',
      }))
    } else {
      const message = error instanceof Error ? error.message : 'Agent 执行失败'
      const errorMessage: ChatMessage = { id: messageId(), role: 'error', text: message }
      messages.value = [
        ...messages.value.filter((item) => item.id !== assistantId || item.text.trim() || item.tools?.length),
        errorMessage,
      ]
    }
  } finally {
    running.value = false
    status.value = ''
    abortController = null
  }
}

function stop() {
  abortController?.abort()
}

function closePanel() {
  abortController?.abort()
  void session?.close()
  session = null
  open.value = false
}

function togglePanel() {
  if (open.value) closePanel()
  else open.value = true
}

function onInput(event: Event) {
  input.value = (event.target as HTMLTextAreaElement).value
}

function onInputKeyDown(event: KeyboardEvent) {
  if (event.key === 'Enter' && !event.shiftKey) {
    event.preventDefault()
    void send()
  }
}
</script>

<template>
  <button
    type="button"
    class="director-agent-fab"
    :class="{ 'is-open': open }"
    aria-label="打开场景搭建 Agent"
    title="场景搭建 Agent"
    @click="togglePanel"
  >
    <Sparkles aria-hidden="true" :size="18" :stroke-width="1.9" />
    <span>Agent</span>
  </button>

  <section v-if="open" class="director-agent-panel" aria-label="场景搭建 Agent">
    <header class="director-agent-head">
      <span class="director-agent-heading">
        <Bot aria-hidden="true" :size="16" :stroke-width="1.9" />
        <strong>场景搭建 Agent</strong>
        <small :title="modelName">{{ modelName }}</small>
      </span>
      <button type="button" class="director-agent-icon" aria-label="关闭 Agent" @click="closePanel">
        <X aria-hidden="true" :size="15" :stroke-width="1.9" />
      </button>
    </header>

    <div ref="listRef" class="director-agent-list">
      <article
        v-for="message in messages"
        :key="message.id"
        class="director-agent-message"
        :class="`is-${message.role}`"
      >
        <p v-if="message.text">{{ message.text }}</p>
        <div v-if="message.tools?.length" class="director-agent-tools">
          <span
            v-for="tool in message.tools"
            :key="tool.id"
            class="director-agent-tool"
            :class="`is-${tool.status}`"
            :title="tool.detail || ''"
          >
            <Loader2
              v-if="tool.status === 'running'"
              aria-hidden="true"
              :size="11"
              :stroke-width="2"
              class="is-spin"
            />{{ getToolLabel(tool) }}
          </span>
        </div>
      </article>
      <div v-if="status" class="director-agent-status">
        <Loader2 aria-hidden="true" :size="12" :stroke-width="2" class="is-spin" />
        <span>{{ status }}</span>
      </div>
    </div>

    <footer class="director-agent-foot">
      <textarea
        ref="inputRef"
        :value="input"
        :rows="2"
        placeholder="例如：搭一个深夜办公室，两把椅子隔着办公桌，加两个人物和三个机位"
        :disabled="running"
        @input="onInput"
        @keydown="onInputKeyDown"
      />
      <button v-if="running" type="button" class="director-agent-send is-stop" aria-label="停止" @click="stop">
        <Square aria-hidden="true" :size="13" :stroke-width="2.2" />
      </button>
      <button
        v-else
        type="button"
        class="director-agent-send"
        aria-label="发送"
        :disabled="!input.trim()"
        @click="send"
      >
        <Send aria-hidden="true" :size="14" :stroke-width="2" />
      </button>
    </footer>
  </section>
</template>