<script setup lang="ts">
/**
 * 画布的 AI 对话面板。
 *
 * 交互：输入需求 → 模型回方案（带节点/连线预览）→ 点「铺到画布」一键建图。
 * 面板本身只管显示与提交，「建图」通过 `apply` 事件交回 CanvasView ——
 * 那边才有 history（撤销）、applyNodes、addEdges 这些能力。
 */
import { computed, nextTick, ref, watch } from 'vue'
import { t } from '@/i18n'
import CnIcon from './CnIcon.vue'
import { useCanvasAiChat, type AiCanvasPlan } from '@/canvas3/aiChat'
import { useCanvasTextQuote } from '@/canvas3/billedText'

const props = defineProps<{
  open: boolean
  projectId: string
  title?: string
  nodeCount?: number
  readonly?: boolean
}>()

const emit = defineEmits<{
  (event: 'apply', payload: { id: string; plan: AiCanvasPlan }): void
  (event: 'close'): void
}>()

const { messages, sending, errorText, requestFor, send, markApplied, clear } = useCanvasAiChat()

const draft = ref('')
const listEl = ref<HTMLElement>()
const inputEl = ref<HTMLTextAreaElement>()
const closeButton = ref<HTMLButtonElement>()

const placeholders = [
  '帮我做一个 30 秒的都市悬疑短剧，主角在便利店遇到故人',
  '古风宅斗，三幕，需要旁白台词',
  '把上面的方案改成更适合竖屏短视频的节奏',
]

const request = computed(() => {
  if (!props.open || !props.projectId || props.readonly) return null
  return requestFor(props.projectId, draft.value, { title: props.title, nodeCount: props.nodeCount })
})
const { label: quoteLabel, error: quoteError } = useCanvasTextQuote(request)
const canSend = computed(() => !!request.value && !sending.value)

async function submit() {
  const input = request.value
  if (!input || sending.value) return
  if (await send(input)) {
    draft.value = ''
  }
  scrollToEnd()
}

async function scrollToEnd() {
  await nextTick()
  const el = listEl.value
  if (el) el.scrollTop = el.scrollHeight
}

function onKeydown(event: KeyboardEvent) {
  // Enter 发送，Shift+Enter 换行 —— 和常见 IM 一致
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
    event.preventDefault()
    void submit()
  }
}

function applyMessage(id: string, plan: AiCanvasPlan) {
  if (props.readonly) return
  emit('apply', { id, plan })
}

/** 由父组件在真正铺完之后调用，保证「已应用」是做完才置位。 */
function confirmApplied(id: string, ok = true) {
  markApplied(id, ok)
}

function focusInput() {
  const target = inputEl.value?.disabled ? closeButton.value : inputEl.value
  target?.focus({ preventScroll: true })
  void scrollToEnd()
}

defineExpose({ confirmApplied, focusInput })

watch(messages, scrollToEnd, { deep: true })
</script>

<template>
  <aside
    class="cn-ai cn-glass"
    role="dialog"
    :aria-label="t('AI 搭画布')"
    :inert="!open"
    @pointerdown.stop
    @wheel.stop
    @keydown.esc.stop.prevent="emit('close')"
    @keydown.stop
  >
    <header class="cn-ai-head">
      <span class="cn-ai-title"><CnIcon name="sparkles" :size="15" />{{ t('AI 搭画布') }}</span>
      <div class="cn-ai-actions">
        <button type="button" :title="`清空对话`" :disabled="!messages.length || sending" @click="clear()">
          <CnIcon name="trash" :size="14" />
        </button>
        <button ref="closeButton" type="button" :aria-label="t('关闭')" @click="emit('close')">
          <CnIcon name="x" :size="14" />
        </button>
      </div>
    </header>

    <div ref="listEl" class="cn-ai-list">
      <div v-if="!messages.length" class="cn-ai-empty">
        <p class="cn-ai-empty-title">说一句话，我帮你把短剧搭成画布</p>
        <p class="cn-ai-empty-hint">我会拆好剧本、画面、视频和配音节点，并连好线。生成仍然要你自己点运行。</p>
        <div class="cn-ai-samples">
          <button v-for="item in placeholders" :key="item" type="button" @click="draft = item">{{ item }}</button>
        </div>
      </div>

      <div v-for="message in messages" :key="message.id" class="cn-ai-msg" :class="`is-${message.role}`">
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
            :disabled="readonly || message.applied === 'done'"
            @click="applyMessage(message.id, message.plan)"
          >
            <CnIcon :name="message.applied === 'done' ? 'check' : 'plus'" :size="14" />
            {{ message.applied === 'done' ? '已铺到画布' : '铺到画布' }}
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
      <textarea
        ref="inputEl"
        v-model="draft"
        rows="3"
        :placeholder="'描述你要做的短剧，Enter 发送 / Shift+Enter 换行'"
        :aria-label="t('描述你要做的短剧')"
        :disabled="readonly || sending"
        @keydown="onKeydown"
      />
      <div class="cn-ai-foot-bar">
        <span class="cn-ai-tip" :class="{ 'cn-ai-quote': quoteLabel, 'cn-ai-err': quoteError }" role="status">
          {{ quoteError || quoteLabel || t('输入需求后显示所需积分') }}
        </span>
        <button type="button" class="cn-ai-send" :aria-label="t('发送')" :disabled="!canSend" @click="submit()">
          <CnIcon name="arrow-up" :size="15" />
        </button>
      </div>
      <p v-if="errorText && errorText !== quoteError" class="cn-ai-submit-error cn-ai-err" role="alert">{{ errorText }}</p>
    </footer>
  </aside>
</template>

<style scoped>
.cn-ai {
  --cn-glass-radius: 24px;
  --cn-glass-fill: .84;
  display: flex;
  flex-direction: column;
  min-height: 0;
  min-width: 0;
  box-sizing: border-box;
  overflow: hidden;
}

.cn-ai-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--cn-border, rgba(255, 255, 255, 0.08));
  flex: none;
}

.cn-ai-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12.5px;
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

.cn-ai-list {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 12px;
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
  border-radius: 10px;
  background: var(--cn-card-bg, rgba(255, 255, 255, 0.06));
  font-size: 12px;
  line-height: 1.68;
  white-space: pre-wrap;
  word-break: break-word;
  /* 中文可以自由断行，但长英文/URL 不会 —— 必须再加 overflow-wrap 兜住 */
  overflow-wrap: anywhere;
  min-width: 0;
  max-width: 100%;
}

.cn-ai-msg.is-user .cn-ai-bubble {
  background: var(--cn-accent, #4059d6);
  color: #fff;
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
  flex: none;
  padding: 10px 12px 12px;
  border-top: 1px solid var(--cn-border, rgba(255, 255, 255, 0.08));
}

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

.cn-ai-foot-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: 7px;
}

.cn-ai-tip,
.cn-ai-err {
  font-size: 10.5px;
  color: var(--cn-muted, #8a8a95);
  overflow-wrap: anywhere;
}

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
