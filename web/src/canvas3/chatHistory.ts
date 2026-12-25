import { computed, ref, shallowRef, watch, type Ref } from 'vue'
import type { ChatMessage } from './aiChat'

interface CanvasConversation {
  id: string
  messages: ChatMessage[]
  updatedAt: number
}

const maxConversations = 20
const maxMessages = 60
const maxStoredCharacters = 1_200_000

function validConversation(value: unknown): value is CanvasConversation {
  const entry = value as Partial<CanvasConversation> | null
  return !!entry && typeof entry.id === 'string' && Number.isFinite(entry.updatedAt) &&
    Array.isArray(entry.messages) && entry.messages.length > 0 && entry.messages.every((message) =>
      message && typeof message.id === 'string' && typeof message.content === 'string' &&
      (message.role === 'assistant' || message.role === 'user'))
}

/** Conversation history stays in this browser and is isolated by account and project. */
export function useCanvasChatHistory(scope: Readonly<Ref<string>>, messages: Ref<ChatMessage[]>) {
  const archived = shallowRef<CanvasConversation[]>([])
  const currentId = ref('')
  const updatedAt = ref(0)
  const active = computed<CanvasConversation | null>(() => currentId.value && messages.value.length
    ? { id: currentId.value, messages: messages.value.slice(-maxMessages), updatedAt: updatedAt.value }
    : null)
  const conversations = computed(() => (active.value ? [active.value, ...archived.value] : archived.value)
    .slice().sort((first, second) => second.updatedAt - first.updatedAt))
  const storageKey = () => `qianfilm.canvas-chat.v1:${scope.value}`

  function persist() {
    if (!scope.value) return
    const recent = archived.value.slice(0, maxConversations - (active.value ? 1 : 0))
    const current = active.value
    let text = JSON.stringify({ active: current, archived: recent })
    while (text.length > maxStoredCharacters && recent.length) {
      recent.pop()
      text = JSON.stringify({ active: current, archived: recent })
    }
    if (text.length > maxStoredCharacters) return
    try { localStorage.setItem(storageKey(), text) } catch { /* History keeps working in memory when storage is unavailable. */ }
  }

  watch(scope, () => {
    let saved: { active?: unknown; archived?: unknown } = {}
    if (scope.value) {
      try { saved = JSON.parse(localStorage.getItem(storageKey()) || '{}') || {} } catch { /* Start a fresh conversation. */ }
    }
    const current = validConversation(saved.active) ? saved.active : null
    currentId.value = current?.id ?? ''
    updatedAt.value = current?.updatedAt ?? 0
    archived.value = Array.isArray(saved.archived)
      ? saved.archived.filter(validConversation).filter((item) => item.id !== currentId.value).slice(0, maxConversations)
      : []
    messages.value = current?.messages ?? []
  }, { immediate: true, flush: 'sync' })

  watch(messages, () => {
    if (!messages.value.length) return
    if (!currentId.value) currentId.value = crypto.randomUUID()
    updatedAt.value = messages.value.at(-1)?.at ?? Date.now()
    persist()
  }, { deep: true })

  function openConversation(id?: string) {
    if (id === currentId.value) return
    const next = id ? archived.value.find((item) => item.id === id) : undefined
    if (id && !next) return
    const previous = active.value
    archived.value = (previous ? [previous, ...archived.value] : archived.value)
      .filter((item) => item.id !== id).slice(0, maxConversations - (next ? 1 : 0))
    currentId.value = next?.id ?? ''
    updatedAt.value = next?.updatedAt ?? 0
    messages.value = next?.messages ?? []
    persist()
  }

  return { conversations, currentId, openConversation }
}
