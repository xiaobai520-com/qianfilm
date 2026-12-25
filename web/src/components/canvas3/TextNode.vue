/**
 * 文本节点（对齐 Toonflow 的 textNode）。
 *
 * ## 卡片里不再铺开正文
 *
 * 以前是用一个 pre 标签把整段正文原样铺在卡片里。实际用下来这是画布
 * 最难看的一处：一段 800 字的分镜脚本会把节点撑成一面文字墙，周围节点全被挤开，
 * 连线上什么看不见。用户原话「每个节点写提示词都显示出来了…太大了」。
 *
 * 卡片只显示正文预览和字数，点击后打开居中的编辑器。
 * 正文还是那份正文，只是不再抢画面。
 */
<script setup lang="ts">
import { computed, nextTick, ref, useId } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import PromptPanel from './PromptPanel.vue'
import CnIcon from './CnIcon.vue'
import { canvasCharacterCount, emitOutput, useStr } from './nodeShared'
import { canvasPromptLimits, canvasTextMaxChars, loadStudioConfig } from '@/config/studio'
import { useAuthStore } from '@/stores/auth'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()

const prompt = useStr(props, 'prompt')
const model = useStr(props, 'model')
const textMode = useStr(props, 'textMode')
/** 文本节点模式：write（默认）| reverse（提示词反推）。 */
const reverse = computed({
  get: () => textMode.value === 'reverse',
  set: (value: boolean) => {
    textMode.value = value ? 'reverse' : 'write'
    if (value) model.value = 'qwen4-max'
  },
})
// 旧画布里已经是反推模式、但模型还停在其它的节点，打开时直接收敛到唯一开放的模型。
if (textMode.value === 'reverse' && model.value !== 'qwen4-max') model.value = 'qwen4-max'

const running = computed(() => {
  const s = props.data.runtime?.status
  return s === 'running' || s === 'queued'
})

const text = computed(() => {
  const out = props.data.outputs?.text
  return out && out.dataType === 'STRING' ? out.value : ''
})

const editing = ref(false)
const draft = ref('')
const textDialog = ref<HTMLDialogElement>()
const titleId = useId()
const draftCountId = useId()
const textCount = computed(() => canvasCharacterCount(text.value))
const draftCount = computed(() => canvasCharacterCount(draft.value))
const draftLimit = computed(() => canvasPromptLimits.value.text || canvasTextMaxChars.value)
const draftOverLimit = computed(() => draftCount.value > draftLimit.value)

async function beginEdit() {
  void loadStudioConfig(useAuthStore().user?.id, { refresh: true })
  draft.value = text.value
  editing.value = true
  await nextTick()
  if (textDialog.value && !textDialog.value.open) textDialog.value.showModal()
}

function closeEdit() {
  textDialog.value?.close()
}

function saveEdit() {
  if (draftOverLimit.value) return
  emitOutput(props, 'text', { dataType: 'STRING', value: draft.value })
  closeEdit()
}

const generate = () => fireNode(props.data, props.id, 'run')

</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="n3-text" :class="{ 'is-empty': !text, 'is-reverse': reverse }">
      <span v-if="reverse" class="n3-text-mode">{{ t('提示词反推') }}</span>
      <!-- 空态：libtv 文本节点是「大图标 + 尝试」，不是一条空输入框 -->
      <div v-if="!text" class="n3-text-empty">
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <path d="M5 5h14M5 10h14M5 15h9M5 20h11" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" />
        </svg>
        <div class="n3-text-try">
          <span>{{ t('尝试：') }}</span>
          <button type="button" class="nodrag" @click.stop="beginEdit">
            <CnIcon name="pencil" :size="14" />{{ t('自己编写内容') }}
          </button>
        </div>
      </div>
      <!-- 有正文时在节点里铺多行预览，点开下面的大编辑器看全文。 -->
      <button v-else type="button" class="n3-text-line nodrag" :title="text" @click.stop="beginEdit">
        <span class="n3-text-sum">{{ text }}</span>
        <span class="n3-text-count">{{ textCount }}</span>
      </button>
    </div>

    <template #bottom>
      <PromptPanel
        v-model="prompt"
        v-model:model="model"
        v-model:reverse="reverse"
        :node-id="props.id"
        kind="text"
        mode-label="文本"
        :running="running"
        @generate="generate"
      />
    </template>
  </NodeSkeleton>

  <Teleport to="body">
    <dialog ref="textDialog" class="n3-sheet-card cn-glass" :aria-labelledby="titleId"
      @close="editing = false" @click.self="closeEdit">
      <template v-if="editing">
        <header>
          <span class="n3-sheet-icon" aria-hidden="true"><CnIcon name="file-text" :size="20" /></span>
          <h2 :id="titleId" :title="data.label || t('文本')">{{ data.label || t('文本') }}</h2>
          <button type="button" :title="t('关闭（Esc）')" :aria-label="t('关闭')" autofocus @click="closeEdit">
            <CnIcon name="x" :size="18" />
          </button>
        </header>
        <div class="n3-sheet-reading">
          <textarea
            v-model="draft"
            class="n3-sheet-body nodrag nowheel"
            :aria-label="t('正文')"
            :aria-describedby="draftCountId"
            :aria-invalid="draftOverLimit"
            :placeholder="t('在这里写正文：剧本、分镜描述、对白都可以')"
            spellcheck="false"
          />
          <div :id="draftCountId" class="n3-sheet-count" :class="{ 'is-over': draftOverLimit }">
            <span v-if="draftOverLimit">{{ t('超出 {0} 字', draftCount - draftLimit) }}</span>
            <span>{{ t('{0} / {1} 字', draftCount, draftLimit) }}</span>
          </div>
        </div>
        <footer>
          <span class="n3-sheet-tip">{{ t('这份正文会作为文本输出流向右侧连着的节点') }}</span>
          <button type="button" class="is-primary" :disabled="draftOverLimit" @click="saveEdit">{{ t('保存') }}</button>
        </footer>
      </template>
    </dialog>
  </Teleport>
</template>

<style scoped>
.n3-text {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 6px;
  height: 100%;
  min-height: 40px;
}

.n3-text-mode {
  flex: none;
  align-self: flex-end;
  padding: 2px 6px;
  border-radius: 999px;
  background: color-mix(in srgb, #8b6cff 22%, transparent);
  color: #cfc1ff;
  font-size: 10px;
  line-height: 1.3;
  pointer-events: none;
}

.n3-text-empty {
  display: flex;
  flex: 1;
  flex-direction: column;
  align-items: center;
  justify-content: space-between;
  gap: 20px;
  padding: 24px;
  box-sizing: border-box;
  color: rgba(255, 255, 255, 0.3);
}

.n3-text-empty > svg {
  width: 54px;
  height: 54px;
  margin: auto;
  opacity: 0.45;
}

.n3-text-try {
  display: flex;
  flex-direction: column;
  align-self: flex-start;
  gap: 6px;
  width: 100%;
  font-size: 12px;
}

.n3-text-try > span {
  color: rgba(255, 255, 255, 0.25);
}

.n3-text-try > button {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  align-self: flex-start;
  padding: 0;
  border: 0;
  background: transparent;
  color: rgba(255, 255, 255, 0.78);
  font: inherit;
  font-size: 13px;
  cursor: pointer;
}

.n3-text-try > button:hover {
  color: #fff;
}

/* 多行正文预览：填满节点，但限制行数，避免长剧本把画布撑爆。 */
.n3-text-line {
  display: flex;
  flex: 1;
  align-items: flex-start;
  gap: 8px;
  box-sizing: border-box;
  width: 100%;
  min-height: 0;
  padding: 8px 10px;
  overflow: hidden;
  border: 1px solid var(--cn-card-border);
  border-radius: 7px;
  background: color-mix(in srgb, var(--cn-text) 3%, transparent);
  color: var(--cn-text);
  font: inherit;
  text-align: left;
  cursor: text;
}

.n3-text-line:hover {
  border-color: color-mix(in srgb, var(--cn-text) 20%, transparent);
  background: color-mix(in srgb, var(--cn-text) 6%, transparent);
}

.n3-text-sum {
  display: -webkit-box;
  flex: 1;
  overflow: hidden;
  min-width: 0;
  font-size: 12.5px;
  line-height: 1.65;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 12;
}

.n3-text.is-empty .n3-text-sum {
  color: var(--cn-dim);
}

.n3-text-count {
  flex: none;
  align-self: flex-end;
  color: var(--cn-dim);
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}

.n3-sheet-card {
  --cn-glass-radius: 22px;
  --cn-glass-fill: 1;
  position: fixed;
  inset: 0;
  margin: auto;
  padding: 0;
  box-sizing: border-box;
  width: min(860px, calc(100% - 32px));
  height: min(570px, calc(100dvh - 40px));
  max-width: none;
  max-height: none;
  overflow: hidden;
}

.n3-sheet-card[open] {
  display: flex;
  flex-direction: column;
}

:global(html:has(.n3-sheet-card[open])) {
  overflow: hidden;
}

.n3-sheet-card::backdrop {
  background: rgb(5 9 18 / .58);
  backdrop-filter: blur(5px);
}

:global(html[data-theme='light']) .n3-sheet-card::backdrop {
  background: rgb(20 31 54 / .36);
}

@media (prefers-reduced-motion: no-preference) {
  .n3-sheet-card[open] { animation: n3-sheet-in 180ms ease-out; }
}

@keyframes n3-sheet-in {
  from { opacity: 0; transform: scale(.985); }
  to { opacity: 1; transform: none; }
}

.n3-sheet-card header {
  display: flex;
  flex: none;
  align-items: center;
  gap: 12px;
  padding: 16px clamp(16px, 3.2vw, 28px);
  border-bottom: 1px solid var(--cn-card-border);
}

.n3-sheet-icon {
  display: grid;
  flex: none;
  width: 38px;
  height: 38px;
  place-items: center;
  border-radius: 11px;
  background: var(--cn-accent-soft);
  color: var(--cn-accent);
}

.n3-sheet-card h2 {
  min-width: 0;
  margin: 0;
  overflow: hidden;
  font-size: 16px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.n3-sheet-count {
  display: flex;
  flex: none;
  justify-content: flex-end;
  gap: 8px;
  padding: 0 clamp(14px, 3.5vw, 30px) 10px;
  color: var(--cn-muted);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}

.n3-sheet-count.is-over { color: var(--cn-danger, #f0716b); }

.n3-sheet-card header button {
  display: grid;
  flex: none;
  place-items: center;
  width: 34px;
  height: 34px;
  margin-left: auto;
  padding: 0;
  border: 0;
  border-radius: 9px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  cursor: pointer;
}

.n3-sheet-card header button:hover {
  background: color-mix(in srgb, var(--cn-text) 10%, transparent);
  color: var(--cn-text);
}

.n3-sheet-reading {
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-height: 0;
  margin: 14px clamp(12px, 2.8vw, 24px);
  border: 1px solid var(--cn-card-border);
  border-radius: 13px;
  background: var(--cn-node-bg);
}

.n3-sheet-reading:focus-within {
  border-color: color-mix(in srgb, var(--cn-accent) 55%, var(--cn-card-border));
}

.n3-sheet-body {
  flex: 1 1 auto;
  box-sizing: border-box;
  width: 100%;
  min-height: 0;
  padding: clamp(14px, 3.5vw, 30px);
  overflow: auto;
  border: 0;
  border-radius: inherit;
  outline: none;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: clamp(14px, 1.8vw, 16px);
  font-weight: 400;
  line-height: 1.9;
  resize: none;
  scrollbar-width: thin;
  scrollbar-color: var(--cn-line) transparent;
  overscroll-behavior: contain;
}

.n3-sheet-body::placeholder {
  color: var(--cn-dim);
}

.n3-sheet-card footer {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px clamp(16px, 3.2vw, 28px);
  border-top: 1px solid var(--cn-card-border);
}

.n3-sheet-tip {
  min-width: 0;
  color: var(--cn-dim);
  font-size: 12px;
  line-height: 1.5;
}

.n3-sheet-card footer button {
  flex: none;
  min-height: 36px;
  padding: 0 22px;
  border: 0;
  border-radius: 9px;
  background: var(--cn-accent);
  color: #fff;
  font: inherit;
  font-size: 13px;
  font-weight: 600;
  cursor: pointer;
}

.n3-sheet-card footer button:hover {
  background: color-mix(in srgb, var(--cn-accent) 82%, #19358c);
}

@media (max-width: 520px) {
  .n3-sheet-card { --cn-glass-radius: 16px; width: calc(100% - 20px); }
  .n3-sheet-card header { gap: 8px; padding-block: 12px; }
  .n3-sheet-card h2 { font-size: 14px; }
  .n3-sheet-icon { width: 30px; height: 30px; }
  .n3-sheet-reading { margin-block: 10px; }
}
</style>
