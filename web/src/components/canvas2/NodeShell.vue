/**
 * 画布 v2 的节点外壳（对齐 Toonflow 的 nodeSkeleton）。
 *
 * 关键设计差异（相对旧画布的 CanvasNodeCard）：
 *
 * 1. **没有可见的卡片边框**。节点的视觉重量来自它承载的媒体本身，
 *    外壳只在悬停/选中时给一圈极淡的描边。旧画布那种「白底+边框+头部栏」
 *    看起来是表单控件，不是画布对象。
 * 2. **标题在卡片上方外侧**（Toonflow 做法），不占节点内部空间，
 *    所以图片节点能整块铺满，不会被标题栏切掉一块。
 * 3. **端口是独立的圆环图标**，位置按「可用端口数」均分，
 *    与 Toonflow 的 `(index+1)/(items+1)*100%` 一致。
 * 4. **浮动插槽**（floatingSlot）：工具条浮在节点外侧上下方，
 *    鼠标移入才出现，不挤压内容区 —— 这是 Toonflow 手感的关键。
 *
 * 本组件只负责「壳」，具体内容由 useNodeContent 派发到各 kind 的内容组件。
 */
<script setup lang="ts">
import { computed, ref } from 'vue'
import { Handle, Position, useVueFlow } from '@vue-flow/core'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas2/adapter'
import { fireNode } from '@/canvas2/adapter'
import { metaOf } from '@/canvas/kinds'

const props = defineProps<NodeProps<FlowNodeData>>()

const flow = useVueFlow()

/**
 * 事件出口。
 *
 * 节点是由 vue-flow 通过 `nodeTypes` 表渲染的，模板里没有 `<NodeShell @run="…">` 的位置，
 * 所以不能用 emits。统一走 data.emit 这座桥（由主页面在装配节点时注入），
 * 组件里自报 node id，父页面按 id 找回节点再处理。
 */
const fire = (name: 'run' | 'remove' | 'duplicate' | 'dirty', ...args: unknown[]) =>
  fireNode(props.data, props.id, name, ...args)
const meta = computed(() => metaOf(props.data.kind))
const isLegacy = computed(() => !!props.data.legacyType)
const hovered = ref(false)
const editingTitle = ref(false)
const titleDraft = ref('')

/** 左侧输入端口列表；分组没有端口。 */
const inPorts = computed(() => {
  if (props.data.kind === 'group' || isLegacy.value) return []
  return meta.value?.in ?? []
})
/** 右侧输出端口；合成/分组没有。 */
const outPorts = computed(() => {
  if (props.data.kind === 'group' || isLegacy.value) return []
  return meta.value?.out ?? []
})

const status = computed(() => String((props.data.biz?.status as string) || ''))
const running = computed(() => status.value === 'running' || status.value === 'queued')
const failed = computed(() => status.value === 'failed')

/** 已连接的端口（vue-flow 的 connectionLookup，键形如 `${nodeId}-source-${handle}`）。 */
function isConnected(type: 'source' | 'target', id: string) {
  return !!flow.connectionLookup.value.get(`${props.id}-${type}-${id}`)?.size
}

/** 端口纵向位置：与 Toonflow 一致，按 (i+1)/(n+1) 均分。 */
function portTop(i: number, n: number) {
  return `${((i + 1) / (n + 1)) * 100}%`
}

function beginTitle() {
  titleDraft.value = props.data.title || ''
  editingTitle.value = true
}

function commitTitle() {
  if (!editingTitle.value) return
  editingTitle.value = false
  const v = titleDraft.value.trim()
  if (v && v !== props.data.title) {
    props.data.title = v
    fire('dirty')
  }
}

function onPathDown(e: PointerEvent) {
  // 允许在输入框/按钮里正常操作，不要把 pointerdown 拦掉。
  const el = e.target as HTMLElement
  if (el.closest('input, textarea, select, button, .cn-nodrag, .nodrag')) e.stopPropagation()
}
</script>

<template>
  <div
    class="cn-node"
    :class="{
      'is-running': running,
      'is-failed': failed,
      'is-legacy': isLegacy,
    }"
    @mouseenter="hovered = true"
    @mouseleave="hovered = false"
  >
    <!-- 标题：在卡片外侧上方，双击改名（与 Toonflow 一致，任何节点都可改） -->
    <div class="cn-node-title nodrag" @pointerdown.stop @dblclick.stop="beginTitle">
      <span class="cn-node-title-icon" :style="{ color: meta?.color || 'var(--cn-dim)' }">◉</span>
      <input
        v-if="editingTitle"
        v-model="titleDraft"
        class="cn-node-title-input"
        @pointerdown.stop
        @keydown.enter.prevent="commitTitle"
        @keydown.esc.prevent="editingTitle = false"
        @blur="commitTitle"
      />
      <span v-else class="cn-node-title-text" :title="data.title">{{ data.title }}</span>
      <span v-if="running" class="cn-node-dot is-running" />
      <span v-else-if="failed" class="cn-node-dot is-failed" />
    </div>

    <!-- 浮动工具条：悬停/选中时浮在卡片上方 -->
    <div
      v-if="!isLegacy && data.kind !== 'group'"
      class="cn-node-tools nodrag"
      :class="{ 'is-visible': hovered }"
      @pointerdown.stop
    >
      <button type="button" title="复制节点" @click.stop="fire('duplicate')">⧉</button>
      <button
        type="button"
        :disabled="running"
        title="运行这个节点"
        @click.stop="fire('run')"
      >
        {{ running ? '⋯' : '▶' }}
      </button>
      <button type="button" title="删除节点" @click.stop="fire('remove')">✕</button>
    </div>

    <!-- 卡片主体 -->
    <div class="cn-node-surface" @pointerdown="onPathDown">
      <div v-if="isLegacy" class="cn-legacy">
        <p v-if="data.legacyType === 'note'">{{ data.legacyText || '空笔记' }}</p>
        <p v-else class="cn-legacy-ref">
          {{ data.legacyType === 'asset' ? '引用资产' : '引用镜头' }} · {{ data.legacyRef || '—' }}
        </p>
      </div>
      <slot v-else />
    </div>

    <!-- 输入端口 -->
    <Handle
      v-for="(p, i) in inPorts"
      :id="p"
      :key="'in-' + p"
      type="target"
      :position="Position.Left"
      class="cn-port is-in"
      :class="['is-' + p, { 'is-connected': isConnected('target', p) }]"
      :style="{ top: portTop(i, inPorts.length) }"
      :title="'接入 ' + p"
    >
      <span class="cn-port-ring" />
    </Handle>

    <!-- 输出端口 -->
    <Handle
      v-for="(p, i) in outPorts"
      :id="p"
      :key="'out-' + p"
      type="source"
      :position="Position.Right"
      class="cn-port is-out"
      :class="['is-' + p, { 'is-connected': isConnected('source', p) }]"
      :style="{ top: portTop(i, outPorts.length) }"
      :title="'从这里拖出，可创建下游节点'"
      @pointerdown="fireNode(data, id, 'portStart', $event as PointerEvent, p)"
    >
      <span class="cn-port-ring" />
    </Handle>
  </div>
</template>

<style scoped>
.cn-node {
  position: relative;
  width: 100%;
  user-select: none;
}

/* ---------- 标题 ---------- */

.cn-node-title {
  display: flex;
  align-items: center;
  gap: 5px;
  max-width: 100%;
  height: 20px;
  margin-bottom: 6px;
  padding: 0 2px;
  color: var(--cn-muted);
  font-size: 11.5px;
  cursor: text;
}

.cn-node-title-icon {
  flex-shrink: 0;
  font-size: 8px;
  opacity: 0.8;
}

.cn-node-title-text {
  overflow: hidden;
  min-width: 0;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cn-node-title:hover .cn-node-title-text {
  color: var(--cn-text);
}

.cn-node-title-input {
  min-width: 0;
  width: 100%;
  padding: 0 3px;
  border: 1px solid var(--cn-accent);
  border-radius: 4px;
  outline: none;
  background: var(--cn-node-bg);
  color: var(--cn-text);
  font: inherit;
  font-size: 11.5px;
}

.cn-node-dot {
  flex-shrink: 0;
  width: 5px;
  height: 5px;
  border-radius: 50%;
}

.cn-node-dot.is-running {
  background: var(--cn-accent);
  animation: cnPulse 1.1s ease-in-out infinite;
}

.cn-node-dot.is-failed {
  background: var(--cn-danger);
}

@keyframes cnPulse {
  0%, 100% { opacity: 1; }
  50% { opacity: 0.25; }
}

/* ---------- 浮动工具条 ---------- */

.cn-node-tools {
  position: absolute;
  top: -34px;
  left: 50%;
  z-index: 3;
  display: flex;
  gap: 2px;
  padding: 3px;
  border: 1px solid var(--cn-pill-border);
  border-radius: 9px;
  background: var(--cn-pill);
  box-shadow: var(--cn-shadow-sm);
  opacity: 0;
  pointer-events: none;
  transform: translateX(-50%) translateY(4px);
  transition: opacity 120ms ease, transform 120ms ease;
  backdrop-filter: blur(12px);
}

.cn-node-tools.is-visible {
  opacity: 1;
  pointer-events: auto;
  transform: translateX(-50%) translateY(0);
}

.cn-node-tools button {
  display: grid;
  place-items: center;
  width: 24px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 11px;
  cursor: pointer;
}

.cn-node-tools button:hover:not(:disabled) {
  background: color-mix(in srgb, var(--cn-text) 10%, transparent);
  color: var(--cn-text);
}

.cn-node-tools button:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

/* ---------- 卡片主体 ---------- */

.cn-node-surface {
  position: relative;
  overflow: hidden;
  border-radius: var(--cn-radius);
  background: var(--cn-node-bg);
  box-shadow: var(--cn-shadow-sm);
}

/* 选中光晕由外层 css 统一加，这里只处理运行态的呼吸边 */
.cn-node.is-running .cn-node-surface {
  box-shadow: 0 0 0 1px var(--cn-accent), var(--cn-shadow-sm);
}

.cn-node.is-failed .cn-node-surface {
  box-shadow: 0 0 0 1px var(--cn-danger), var(--cn-shadow-sm);
}

/* 图片/视频铺满卡片时不要圆角白边缝 */
.cn-node-surface > img,
.cn-node-surface > video {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
}

/* ---------- 老卡片 ---------- */

.cn-legacy {
  padding: 10px 12px;
  color: var(--cn-muted);
  font-size: 12px;
  line-height: 1.6;
}

.cn-legacy-ref {
  color: var(--cn-dim);
  font-size: 11.5px;
}

/* ---------- 端口 ---------- */

.cn-port {
  display: grid;
  place-items: center;
  width: 18px !important;
  height: 18px !important;
  min-width: 18px;
  min-height: 18px;
  border: 0 !important;
  background: transparent !important;
  transform: translate(-50%, -50%);
}

.cn-port.vue-flow__handle-right {
  transform: translate(50%, -50%);
}

.cn-port-ring {
  display: block;
  width: 7px;
  height: 7px;
  border: 1.5px solid var(--cn-line-strong);
  border-radius: 50%;
  background: var(--cn-bg);
  opacity: 0;
  transition: opacity 120ms ease, border-color 120ms ease, transform 120ms ease;
}

/* 悬停节点时所有端口浮出；已连接的常驻 */
.cn-node:hover .cn-port-ring,
.cn-port.is-connected .cn-port-ring {
  opacity: 1;
}

.cn-port:hover .cn-port-ring {
  border-color: var(--cn-accent);
  transform: scale(1.25);
}

/* 按类型着色：一眼看出这条线能传什么 */
.cn-port.is-in.is-text .cn-port-ring,
.cn-port.is-out.is-text .cn-port-ring {
  border-color: #7aa2f7;
}

.cn-port.is-in.is-image .cn-port-ring,
.cn-port.is-out.is-image .cn-port-ring {
  border-color: #52cbb7;
}

.cn-port.is-in.is-video .cn-port-ring,
.cn-port.is-out.is-video .cn-port-ring {
  border-color: #e2b76c;
}

.cn-port.is-in.is-audio .cn-port-ring,
.cn-port.is-out.is-audio .cn-port-ring {
  border-color: #c678dd;
}

/* 连线时高亮可接的端口 */
.cn-port.vue-flow__handle-connecting {
  background: transparent !important;
}
</style>