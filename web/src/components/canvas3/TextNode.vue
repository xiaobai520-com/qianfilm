/**
 * 文本节点（对齐 Toonflow 的 textNode）。
 *
 * ## 卡片里不再铺开正文
 *
 * 以前是用一个 pre 标签把整段正文原样铺在卡片里。实际用下来这是画布
 * 最难看的一处：一段 800 字的分镜脚本会把节点撑成一面文字墙，周围节点全被挤开，
 * 连线上什么看不见。用户原话「每个节点写提示词都显示出来了…太大了」。
 *
 * 现在卡片里只有**一行摘要**（首句 + 字数），点一下从底部升起一个大编辑器。
 * 正文还是那份正文，只是不再抢画面。
 */
<script setup lang="ts">
import { computed, ref } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import PromptPanel from './PromptPanel.vue'
import CnIcon from './CnIcon.vue'
import { emitOutput, useStr } from './nodeShared'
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

function beginEdit() {
  draft.value = text.value
  editing.value = true
}

function saveEdit() {
  emitOutput(props, 'text', { dataType: 'STRING', value: draft.value })
  editing.value = false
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
        <span class="n3-text-count">{{ text.length }}</span>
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
    <Transition name="n3-sheet">
      <div v-if="editing" class="n3-sheet" @click.self="editing = false">
        <section class="n3-sheet-card cn-glass">
          <header>
            <div class="n3-sheet-title">
              <strong>{{ data.label || t('文本') }}</strong>
              <span class="n3-sheet-count">{{ draft.length }} {{ t('字') }}</span>
            </div>
            <button type="button" :title="t('关闭（Esc）')" @click="editing = false">✕</button>
          </header>
          <textarea
            v-model="draft"
            class="n3-sheet-body nodrag nowheel"
            :placeholder="t('在这里写正文：剧本、分镜描述、对白都可以')"
            spellcheck="false"
            @keydown.esc.prevent="editing = false"
          />
          <footer>
            <span class="n3-sheet-tip">{{ t('这份正文会作为文本输出流向右侧连着的节点') }}</span>
            <button type="button" class="is-primary" @click="saveEdit">{{ t('保存') }}</button>
          </footer>
        </section>
      </div>
    </Transition>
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

/* ---------- 底部编辑弹层 ---------- */

.n3-sheet {
  position: fixed;
  inset: 0;
  z-index: 4600;
  display: flex;
  align-items: flex-end;
  justify-content: center;
  background: color-mix(in srgb, #04060d 58%, transparent);
  backdrop-filter: blur(3px);
}

html[data-theme='light'] .n3-sheet {
  background: color-mix(in srgb, #0b1220 42%, transparent);
}

/*
 * 进出场过渡。类名由 <Transition name="n3-sheet"> 打在根元素 `.n3-sheet` 上，
 * 所以遮罩用同元素写法（.n3-sheet.n3-sheet-enter-active），
 * 面板 `.n3-sheet-card` 是子元素，可以用后代选择器。
 */
.n3-sheet.n3-sheet-enter-active,
.n3-sheet.n3-sheet-leave-active {
  transition: opacity 220ms ease;
}

.n3-sheet-enter-active .n3-sheet-card {
  transition: transform 260ms cubic-bezier(0.22, 0.9, 0.3, 1);
}

.n3-sheet-leave-active .n3-sheet-card {
  transition: transform 200ms cubic-bezier(0.4, 0, 0.7, 0.4);
}

.n3-sheet.n3-sheet-enter-from,
.n3-sheet.n3-sheet-leave-to {
  opacity: 0;
}

.n3-sheet-enter-from .n3-sheet-card,
.n3-sheet-leave-to .n3-sheet-card {
  transform: translateY(100%);
}



.n3-sheet-card {
  --cn-glass-radius: 24px 24px 0 0;
  --cn-glass-fill: .9;
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
  width: min(760px, 100%);
  max-height: 68vh;
  overflow: hidden;
  border-bottom: 0;
}

.n3-sheet-card header {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 11px 14px;
  border-bottom: 1px solid var(--cn-card-border);
}

.n3-sheet-title {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
}

.n3-sheet-title strong {
  overflow: hidden;
  font-size: 12.5px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.n3-sheet-count {
  flex: none;
  color: var(--cn-dim);
  font-size: 10.5px;
  font-variant-numeric: tabular-nums;
}

.n3-sheet-card header button {
  display: grid;
  flex: none;
  place-items: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  cursor: pointer;
}

.n3-sheet-card header button:hover {
  background: color-mix(in srgb, var(--cn-text) 10%, transparent);
  color: var(--cn-text);
}

.n3-sheet-body {
  flex: 1;
  box-sizing: border-box;
  width: 100%;
  min-height: 200px;
  padding: 12px 14px;
  border: 0;
  outline: none;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 13px;
  line-height: 1.75;
  resize: none;
}

.n3-sheet-body::placeholder {
  color: var(--cn-dim);
}

.n3-sheet-card footer {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 9px 14px;
  border-top: 1px solid var(--cn-card-border);
}

.n3-sheet-tip {
  overflow: hidden;
  min-width: 0;
  color: var(--cn-dim);
  font-size: 10.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.n3-sheet-card footer button {
  flex: none;
  padding: 5px 18px;
  border: 1px solid var(--cn-card-border);
  border-radius: 7px;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 12.5px;
  cursor: pointer;
}

.n3-sheet-card footer button.is-primary {
  border-color: transparent;
  background: var(--cn-accent);
  color: #fff;
  font-weight: 600;
}
</style>
