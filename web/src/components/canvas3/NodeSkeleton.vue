/**
 * 节点骨架 —— 1:1 复刻 Toonflow 的 nodeSkeleton。
 *
 * 结构（照抄参考项目，顺序不能乱）：
 *
 *   [浮动工具条 topSlot]        ← 浮在卡片上方外侧，选中/悬停才出现
 *   [标题栏 titleBar]           ← 图标 + 名称 + 悬停时的操作按钮
 *   [卡片 cardContainer]
 *      ├ el-card 内容区
 *      ├ 左右端口（按 handles 均分高度）
 *      └ 右下角拉伸手柄
 *   [浮动面板 bottomSlot]       ← 浮在卡片下方外侧（提示词/模型选择）
 *
 * 四个必须照做的细节，否则"看起来像"但用起来不像：
 *
 * 1. **标题在卡片外侧**，占一行高度；不是把标题放进卡片里当表头。
 * 2. **可见加号悬在卡片外侧**（中心距边缘 32px，图标 30px），但真实连接点
 *    留在卡片边框上：已连接后只画线、不再显示加号；未连接时只在节点悬停
 *    才浮出，并在端口周围小范围跟鼠标做 ±8px 磁吸位移。
 * 3. **拉伸手柄只有 4px**，贴在右下圆角内侧，平时 opacity 0。
 * 4. **浮动槽用 absolute 定位**，不占文档流 —— 否则节点一选中就整体变高，
 *    画布上其它节点跟着位移。
 */
<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { Handle, Position, useVueFlow } from '@vue-flow/core'
import type { NodeProps } from '@vue-flow/core'
import { fireNode, type FlowNodeData } from '@/canvas3/adapter'
import { dataTypeColor, dataTypeText, type NodeHandle } from '@/canvas3/dataType'
import { defOf, isGenerative, sourceHandles, targetHandles } from '@/canvas3/nodes'
import { t } from '@/i18n'
import { mediaUrl } from '@/utils/media'

const props = defineProps<NodeProps<FlowNodeData>>()

const flow = useVueFlow()
const def = computed(() => defOf(props.type))
const hovered = ref(false)
const editingLabel = ref(false)
const labelDraft = ref('')
const labelInput = ref<HTMLInputElement>()
/**
 * 端口图标跟着鼠标做轻微磁吸位移：只在端口周围一小圈内生效，最大 ±8px。
 * 只移动图标，不移动真实的 Handle 容器，连线锚点保持稳定。
 */
const HANDLE_GAP = 32
const HANDLE_FOLLOW_RADIUS = 92
const HANDLE_NUDGE_MAX = 8
const leftHandleNudge = ref({ x: 0, y: 0 })
const rightHandleNudge = ref({ x: 0, y: 0 })

function nudgeFor(px: number, py: number, baseX: number, baseY: number) {
  const dx = px - baseX
  const dy = py - baseY
  if (Math.hypot(dx, dy) > HANDLE_FOLLOW_RADIUS) return { x: 0, y: 0 }
  const clamp = (value: number) => Math.max(-HANDLE_NUDGE_MAX, Math.min(HANDLE_NUDGE_MAX, value))
  return { x: clamp(dx * 0.12), y: clamp(dy * 0.12) }
}

function onNodePointerMove(event: PointerEvent) {
  const target = event.currentTarget as HTMLElement | null
  if (!target) return
  const rect = target.getBoundingClientRect()
  if (!rect.width || !rect.height) return
  const px = event.clientX - rect.left
  const py = event.clientY - rect.top
  leftHandleNudge.value = nudgeFor(px, py, -HANDLE_GAP, rect.height / 2)
  rightHandleNudge.value = nudgeFor(px, py, rect.width + HANDLE_GAP, rect.height / 2)
}

function resetHandleNudge() {
  leftHandleNudge.value = { x: 0, y: 0 }
  rightHandleNudge.value = { x: 0, y: 0 }
}

const inHandles = computed(() => targetHandles(props.type))
const outHandles = computed(() => sourceHandles(props.type))

const running = computed(() => {
  const s = props.data.runtime?.status
  return s === 'running' || s === 'queued'
})
const cancelling = computed(() => props.data.runtime?.status === 'cancelling')
const canCancel = computed(() => !!props.data.runtime?.jobId && props.data.runtime.cancelable !== false)
const remoteSubmitted = computed(() => props.data.runtime?.cancelable === false)
const failed = computed(() => props.data.runtime?.status === 'failed')
const errorText = computed(() => String(props.data.runtime?.error || ''))
const canRun = computed(() => isGenerative(props.type) && outHandles.value.length > 0)
const progressLabel = computed(() => t(props.data.runtime?.status === 'queued' ? '排队中' : '生成中'))
const progress = computed(() => Math.round(props.data.runtime?.progress || 0))
const isTimeline = computed(() => props.type === 'remote-videoTimelineNode')
const showGenerationWave = computed(() => (running.value || cancelling.value) && canRun.value &&
  !isTimeline.value && (props.type === 'remote-textNode' || outHandles.value.some(({ dataType }) =>
    dataType === 'IMAGE' || dataType === 'VIDEO' || dataType === 'AUDIO')))
const waveDelays = Array.from({ length: 77 }, (_, index) =>
  `${Math.round(-1500 + Math.hypot(index % 11 - 5, Math.floor(index / 11) - 3) * 155)}ms`,
)

/** 端口是否已接线（vue-flow 的 connectionLookup 键：`${nodeId}-${type}-${handleId}`）。 */
function connected(h: NodeHandle): boolean {
  return !!flow.connectionLookup.value.get(`${props.id}-${h.type}-${h.id}`)?.size
}

/** 端口纵向位置：与 Toonflow 一致，(i+1)/(n+1)。 */
function portTop(index: number, total: number): string {
  return `${((index + 1) / (total + 1)) * 100}%`
}

const fire = (
  name: 'run' | 'remove' | 'duplicate' | 'dirty' | 'open' | 'ungroup' | 'toggleFold' | 'history' | 'cancel',
  ...args: unknown[]
) =>
  fireNode(props.data, props.id, name, ...args)

async function beginEdit() {
  if (props.data.canvasReadonly) return
  labelDraft.value = props.data.label || ''
  editingLabel.value = true
  await nextTick()
  labelInput.value?.select()
}

function saveLabel() {
  if (!editingLabel.value) return
  editingLabel.value = false
  const next = labelDraft.value.trim()
  if (next && next !== props.data.label) {
    props.data.label = next
    fire('dirty')
  }
}

/**
 * 产物预览：取第一个有值的输出。
 *
 * 不能硬编码 `outputs.image`：视频生成节点只有 video 口，
 * 音频生成只有 audio 口，写死一个键就有一半节点显示空白。
 */
const preview = computed(() => {
  const outputs = props.data.outputs || {}
  for (const h of outHandles.value) {
    const out = outputs[h.id]
    if (!out) continue
    if (out.dataType === 'STRING') {
      const text = String(out.value ?? '').trim()
      if (text) return { kind: 'text' as const, text }
      continue
    }
    const url = (out.value as { url?: string } | undefined)?.url
    if (!url) continue
    if (out.dataType === 'IMAGE') return { kind: 'image' as const, url: mediaUrl(url) }
    if (out.dataType === 'VIDEO') return { kind: 'video' as const, url: mediaUrl(url) }
    if (out.dataType === 'AUDIO') return { kind: 'audio' as const, url: mediaUrl(url) }
  }
  return null
})

/** 标题栏悬停才出现的操作（Toonflow 是 refresh + delete，这里换成 duplicate + delete）。 */
const showActions = computed(() => hovered.value && !running.value && !cancelling.value)

</script>

<template>
  <div
    class="cn3-node"
    :class="{
      'is-running': running,
      'is-failed': failed,
      'is-hover': hovered,
      'is-video': props.type === 'remote-videoNode' || props.type === 'remote-videoGenerationNode',
      'is-image': props.type === 'remote-imageNode' || props.type === 'remote-imageGenerationNode',
      'is-timeline': props.type === 'remote-videoTimelineNode',
    }"
    :style="{
      '--cn-handle-nudge-left-x': `${leftHandleNudge.x}px`,
      '--cn-handle-nudge-left-y': `${leftHandleNudge.y}px`,
      '--cn-handle-nudge-right-x': `${rightHandleNudge.x}px`,
      '--cn-handle-nudge-right-y': `${rightHandleNudge.y}px`,
    }"
    @mouseenter="hovered = true"
    @mouseleave="hovered = false; resetHandleNudge()"
    @pointermove="onNodePointerMove"
    @pointerleave="resetHandleNudge"
  >
    <!-- 上方浮动工具条 -->
    <div v-if="$slots.top" class="cn3-slot is-top nodrag" @pointerdown.stop @dblclick.stop @contextmenu.stop>
      <slot name="top" />
    </div>

    <!--
      标题栏就是拖动把手。
      ⚠️ 这里以前是 `class="cn3-title nodrag" @pointerdown.stop`，等于把**唯一能拖的地方**
      封死了：卡片主体（.cn3-card）里全是按钮/文本域，它们各自也 nodrag，
      结果整个节点在画布上按哪儿都拖不动 —— 用户反馈的「白模节点拖动不了」就是这个。
      现在标题条不挂 nodrag、不拦 pointerdown，交给 vue-flow 当拖拽手柄；
      只有里面的改名输入框自己 stop（否则光标定位会变成拖节点）。
    -->
    <div class="cn3-title" @dblclick.stop="beginEdit">
      <svg class="cn3-title-icon" viewBox="0 0 24 24" aria-hidden="true">
        <path :d="def?.icon || ''" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" />
      </svg>
      <input
        v-if="editingLabel"
        ref="labelInput"
        v-model="labelDraft"
        class="cn3-title-input nodrag"
        @pointerdown.stop
        @keydown.enter.prevent="saveLabel"
        @keydown.esc.prevent="editingLabel = false"
        @blur="saveLabel"
      />
      <span v-else class="cn3-title-text" :title="`${data.label}（双击编辑名称）`">{{ data.label }}</span>

      <span v-if="running" class="cn3-dot is-running" />
      <span v-else-if="failed" class="cn3-dot is-failed" />

      <div v-if="showActions && !data.canvasReadonly" class="cn3-actions cn-glass nodrag" @pointerdown.stop @dblclick.stop>
        <button v-if="canRun && type !== 'remote-videoTimelineNode'" type="button" title="运行这个节点" @click.stop="fire('run')">▶</button>
        <button type="button" title="创建副本" @click.stop="fire('duplicate')">⧉</button>
        <button type="button" title="移除节点" @click.stop="fire('remove')">✕</button>
      </div>
      <div v-else-if="hovered && ((running && canCancel) || cancelling)" class="cn3-actions cn3-actions-cancel cn-glass nodrag" @pointerdown.stop @dblclick.stop>
        <button
          type="button"
          class="cn3-cancel"
          :title="cancelling ? '正在取消任务' : '取消这个节点正在跑的任务'"
          :disabled="cancelling"
          @click.stop="fire('cancel')"
        >
          {{ cancelling ? '取消中' : '取消' }}
        </button>
      </div>
    </div>

    <!-- 卡片 -->
    <div class="cn3-card" :class="{ 'is-timeline-card': isTimeline }">
      <div class="cn3-content" :class="{ 'is-timeline-content': isTimeline }" :inert="showGenerationWave">
        <slot>
          <!-- 没有内容 slot 时的兜底：显示产物或空态 -->
          <div class="cn3-preview" :class="{ 'is-empty': !preview }">
            <template v-if="preview?.kind === 'text'">
              <pre class="cn3-text">{{ preview.text }}</pre>
            </template>
            <img
              v-else-if="preview?.kind === 'image'"
              :src="preview.url"
              alt=""
              draggable="false"
              @click.stop="fire('open', preview.url)"
            />
            <video v-else-if="preview?.kind === 'video'" :src="preview.url" controls playsinline preload="metadata" @pointerdown.stop />
            <audio v-else-if="preview?.kind === 'audio'" :src="preview.url" controls @pointerdown.stop />
            <span v-else class="cn3-placeholder">{{ def?.hint }}</span>
          </div>
        </slot>
      </div>

      <div v-if="showGenerationWave" class="cn3-generation-wave">
        <div class="cn3-wave-dots" aria-hidden="true">
          <i v-for="(delay, index) in waveDelays" :key="index" :style="{ animationDelay: delay }" />
        </div>
        <span class="cn3-wave-label" role="status">{{ cancelling ? t('取消中') : progressLabel }}</span>
        <span v-if="progress > 0" class="cn3-wave-percent">{{ progress }}%</span>
        <button v-if="cancelling || canCancel" type="button" class="cn3-progress-cancel cn3-wave-cancel nodrag"
          :disabled="cancelling" @pointerdown.stop @click.stop="fire('cancel')">{{ cancelling ? t('正在取消…') : t('取消任务') }}</button>
        <span v-else-if="remoteSubmitted" class="cn3-wave-remote">{{ t('已提交服务商 · 无法取消') }}</span>
      </div>
      <div v-else-if="running || cancelling" class="cn3-generation-progress" :class="{ 'is-cancelling': cancelling }">
        <div class="cn3-generation-status"><span>{{ progressLabel }}</span><span>{{ progress }}%</span></div>
        <progress :value="progress" max="100" :aria-label="progressLabel" />
        <button
          v-if="cancelling || canCancel"
          type="button"
          class="cn3-progress-cancel nodrag"
          :disabled="cancelling"
          @pointerdown.stop
          @click.stop="fire('cancel')"
        >
          {{ cancelling ? '正在取消…' : '取消任务' }}
        </button>
      </div>

      <!-- 输入端口 -->
      <Handle
        v-for="(h, i) in inHandles"
        :id="h.id"
        :key="'in-' + h.id"
        type="target"
        :position="Position.Left"
        class="cn3-handle is-in"
        :class="{ 'is-connected': connected(h) }"
        :style="{ top: portTop(i, inHandles.length) }"
        :title="`${h.label ?? h.id} · ${dataTypeText(h.dataType)}`"
      >
        <span class="cn3-handle-hit" aria-hidden="true" />
        <svg class="cn3-handle-icon" viewBox="0 0 24 24" :style="{ color: dataTypeColor(h.dataType) }">
          <circle class="cn3-handle-ring" cx="12" cy="12" r="9" />
          <path class="cn3-handle-plus" d="M12 7.5v9M7.5 12h9" />
        </svg>
      </Handle>

      <!-- 输出端口 -->
      <Handle
        v-for="(h, i) in outHandles"
        :id="h.id"
        :key="'out-' + h.id"
        type="source"
        :position="Position.Right"
        class="cn3-handle is-out"
        :class="{ 'is-connected': connected(h) }"
        :style="{ top: portTop(i, outHandles.length) }"
        :title="`${h.label ?? h.id} · ${dataTypeText(h.dataType)}`"
      >
        <span class="cn3-handle-hit" aria-hidden="true" />
        <svg class="cn3-handle-icon" viewBox="0 0 24 24" :style="{ color: dataTypeColor(h.dataType) }">
          <circle class="cn3-handle-ring" cx="12" cy="12" r="9" />
          <path class="cn3-handle-plus" d="M12 7.5v9M7.5 12h9" />
        </svg>
      </Handle>
    </div>

    <!-- 下方浮动面板：libtv 只在选中节点时显示提示词面板 -->
    <div
      v-if="selected && $slots.bottom"
      class="cn3-slot is-bottom nodrag"
      @pointerdown.stop
      @dblclick.stop
      @contextmenu.stop
    >
      <slot name="bottom" />
    </div>

    <!-- 失败原因 -->
    <p v-if="failed && errorText" class="cn3-error" :title="errorText">{{ errorText }}</p>
  </div>
</template>

<style scoped>
.cn3-node {
  position: relative;
  width: 100%;
  height: 100%;
  user-select: none;
  animation: cn3NodeIn 180ms cubic-bezier(0.2, 0.9, 0.25, 1);
}

@keyframes cn3NodeIn {
  from {
    opacity: 0;
    transform: translateY(4px) scale(0.985);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

/* ---------- 标题栏 ---------- */

/*
 * libtv 的标题在卡片**外侧上方**，不占节点高度：
 * 高 24、字号 13、颜色 #919191，距卡片上沿 4px。这里用绝对定位复刻，
 * 这样 ReactFlow/VueFlow 量到的节点尺寸就是卡片本身（622×350 / 350×350）。
 */
.cn3-title {
  position: absolute;
  right: 0;
  bottom: calc(100% + 4px);
  left: 0;
  z-index: 3;
  display: flex;
  align-items: center;
  gap: 4px;
  height: 20px;
  padding: 0;
  color: #919191;
  font-size: 12px;
  line-height: 20px;
  cursor: text;
}

/* 视频节点的标题在媒体卡片下方，和参考视频节点的 title-bar 层级一致。 */
.cn3-node.is-video .cn3-title {
  top: calc(100% + 4px);
  bottom: auto;
}

.cn3-title-icon {
  flex-shrink: 0;
  width: 13px;
  height: 13px;
  opacity: 0.9;
}

.cn3-title-text {
  flex: 1;
  overflow: hidden;
  min-width: 0;
  text-overflow: ellipsis;
  white-space: nowrap;
  cursor: grab;
}

.cn3-title:hover .cn3-title-text {
  color: var(--cn-text);
}

.cn3-title-input {
  flex: 1;
  min-width: 0;
  height: 100%;
  padding: 0 6px;
  border: 1px solid var(--cn-accent);
  border-radius: 6px;
  outline: none;
  background: var(--cn-node-bg);
  color: var(--cn-text);
  font: inherit;
  font-size: inherit;
  line-height: inherit;
}

.cn3-dot {
  flex-shrink: 0;
  width: 5px;
  height: 5px;
  border-radius: 50%;
}

.cn3-dot.is-running {
  background: var(--cn-accent);
  animation: cn3Pulse 1.1s ease-in-out infinite;
}

.cn3-dot.is-failed {
  background: var(--cn-danger);
}

@keyframes cn3Pulse {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.25;
  }
}

.cn3-actions {
  --cn-glass-radius: 999px;
  --cn-glass-blur: 12px;
  display: flex;
  flex-shrink: 0;
  gap: 2px;
  padding: 1px 3px;
  animation: cn3ActionsIn 140ms ease-out;
}

@keyframes cn3ActionsIn {
  from {
    opacity: 0;
    transform: translateY(-3px) scale(0.94);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

.cn3-actions button {
  display: grid;
  place-items: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--cn-dim);
  font: inherit;
  font-size: 10px;
  cursor: pointer;
}

.cn3-actions button:hover {
  background: color-mix(in srgb, var(--cn-text) 12%, transparent);
  color: var(--cn-text);
}

.cn3-actions-cancel .cn3-cancel {
  width: auto;
  padding: 0 7px;
  border: 1px solid color-mix(in srgb, var(--cn-danger, #d6455c) 40%, transparent);
  color: var(--cn-danger, #d6455c);
  font-size: 11px;
}

.cn3-actions-cancel .cn3-cancel:hover:not(:disabled) {
  background: color-mix(in srgb, var(--cn-danger, #d6455c) 14%, transparent);
  color: var(--cn-danger, #d6455c);
}

.cn3-actions-cancel .cn3-cancel:disabled {
  cursor: default;
  opacity: 0.6;
}

/* ---------- 卡片 ---------- */

.cn3-card {
  position: relative;
  height: 100%;
  box-sizing: border-box;
  border: 1px solid var(--cn-card-border);
  border-radius: var(--cn-radius);
  background: var(--cn-node-bg);
  box-shadow: none;
  transition: border-color 120ms ease, box-shadow 120ms ease;
}

.cn3-node.is-hover .cn3-card {
  border-color: var(--cn-card-border-hover);
}

.cn3-node.is-timeline:not(.is-running):not(.is-failed) .cn3-card {
  border-color: transparent;
  background: transparent;
}

.cn3-card.is-timeline-card {
  background: transparent;
}

.cn3-node.is-running .cn3-card {
  border-color: color-mix(in srgb, var(--cn-accent) 55%, transparent);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--cn-accent) 30%, transparent);
  animation: cn3RunningGlow 1.9s ease-in-out infinite;
}

@keyframes cn3RunningGlow {
  0%,
  100% {
    box-shadow: 0 0 0 1px color-mix(in srgb, var(--cn-accent) 28%, transparent),
      0 0 0 0 color-mix(in srgb, var(--cn-accent) 0%, transparent);
  }
  50% {
    box-shadow: 0 0 0 1px color-mix(in srgb, var(--cn-accent) 55%, transparent),
      0 0 18px 2px color-mix(in srgb, var(--cn-accent) 22%, transparent);
  }
}

.cn3-node.is-failed .cn3-card {
  border-color: color-mix(in srgb, var(--cn-danger) 55%, transparent);
}

.cn3-generation-wave {
  position: absolute;
  inset: 1px;
  z-index: 2;
  display: grid;
  place-items: center;
  overflow: hidden;
  border-radius: inherit;
  background: radial-gradient(ellipse at center, color-mix(in srgb, var(--cn-accent) 10%, var(--cn-node-bg)), var(--cn-node-bg) 80%);
}

.cn3-wave-dots {
  position: absolute;
  inset: 8% 5%;
  display: grid;
  grid-template-columns: repeat(11, 1fr);
  grid-template-rows: repeat(7, 1fr);
  place-items: center;
  mask-image: radial-gradient(ellipse, #000 55%, #0005 88%, transparent 100%);
}

.cn3-wave-dots i {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: color-mix(in srgb, var(--cn-accent) 65%, white);
  animation: cn3DotWave 1.65s ease-in-out infinite;
}

@keyframes cn3DotWave {
  0%, 72%, 100% { opacity: .18; transform: translateY(1px) scale(.72); }
  27% { opacity: 1; transform: translateY(-6px) scale(1.5); }
  51% { opacity: .35; transform: translateY(2px) scale(.8); }
}

.cn3-wave-label {
  z-index: 1;
  padding: 5px 12px;
  border-radius: 999px;
  background: var(--cn-node-bg);
  color: var(--cn-text);
  font-size: 13px;
  font-weight: 600;
}

.cn3-wave-percent, .cn3-wave-cancel, .cn3-wave-remote { position: absolute; bottom: 7px; }
.cn3-wave-percent { left: 9px; color: var(--cn-dim); font-size: 11px; font-variant-numeric: tabular-nums; }
.cn3-wave-cancel { right: 8px; }
.cn3-wave-remote { right: 8px; color: var(--cn-dim); font-size: 11px; }

@media (prefers-reduced-motion: reduce) {
  .cn3-wave-dots i { animation-name: cn3DotPulse; }
}

@keyframes cn3DotPulse {
  0%, 72%, 100% { opacity: .18; }
  27% { opacity: .9; }
}

.cn3-generation-progress {
  position: absolute;
  right: 8px;
  bottom: 8px;
  left: 8px;
  z-index: 3;
  display: grid;
  gap: 5px;
  padding: 7px 9px;
  border: 1px solid var(--cn-pill-border);
  border-radius: 7px;
  background: var(--cn-pill);
  color: var(--cn-text);
  font-size: 12px;
  pointer-events: auto;
  animation: cn3ProgressIn 180ms cubic-bezier(0.2, 0.9, 0.25, 1);
}

@keyframes cn3ProgressIn {
  from {
    opacity: 0;
    transform: translateY(6px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

.cn3-generation-progress.is-cancelling {
  opacity: 0.7;
}

.cn3-generation-status {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-variant-numeric: tabular-nums;
}

.cn3-generation-progress progress {
  display: block;
  width: 100%;
  height: 4px;
  accent-color: var(--cn-accent);
}

.cn3-progress-cancel {
  justify-self: end;
  margin-top: 1px;
  padding: 2px 8px;
  border: 1px solid color-mix(in srgb, var(--cn-danger, #d6455c) 35%, transparent);
  border-radius: 999px;
  background: transparent;
  color: var(--cn-danger, #d6455c);
  font: inherit;
  font-size: 11px;
  cursor: pointer;
  transition: background 120ms ease, transform 120ms ease;
}

.cn3-progress-cancel:hover:not(:disabled) {
  background: color-mix(in srgb, var(--cn-danger, #d6455c) 14%, transparent);
  transform: translateY(-1px);
}

.cn3-progress-cancel:disabled {
  cursor: default;
  opacity: 0.55;
}

.cn3-content {
  box-sizing: border-box;
  height: 100%;
  overflow: hidden;
  padding: 12px;
  border-radius: calc(var(--cn-radius) - 1px);
}

.cn3-content.is-timeline-content {
  padding: 0;
  overflow: visible;
}

.cn3-node.is-video .cn3-content {
  padding: 0;
}

.cn3-node.is-video .cn3-card {
  border-radius: 8px;
  background: #0b0c10;
}

.cn3-preview {
  display: grid;
  place-items: center;
  min-height: 96px;
  overflow: hidden;
  border-radius: 12px;
}

.cn3-preview.is-empty {
  background: transparent;
}

.cn3-preview > img,
.cn3-preview > video {
  display: block;
  width: 100%;
  max-height: 326px;
  border-radius: 12px;
  object-fit: contain;
}

.cn3-preview > audio {
  width: 100%;
}

.cn3-text {
  overflow: auto;
  max-height: 260px;
  margin: 0;
  padding: 8px 10px;
  color: var(--cn-text);
  font-family: inherit;
  font-size: 12.5px;
  line-height: 1.7;
  white-space: pre-wrap;
  word-break: break-word;
}

.cn3-placeholder {
  padding: 10px 12px;
  color: var(--cn-dim);
  font-size: 12px;
  text-align: center;
}

/* ---------- 端口 ---------- */

.cn3-handle {
  display: grid;
  place-items: center;
  width: 26px !important;
  height: 26px !important;
  min-width: 26px;
  min-height: 26px;
  border: 0 !important;
  background: transparent !important;
  transform: translate(-50%, -50%);
}

/*
 * 真实连接点留在节点边缘：已连接的线直接收在卡片边框上，不再连到外边。
 * 可见的加号只是向外偏移的图标；另有一个跟随图标的透明命中层补上中间空隙，
 * 这样从节点移动到加号时鼠标不会先离开节点导致加号消失。
 */
.cn3-handle.vue-flow__handle-left {
  left: 0 !important;
}

.cn3-handle.vue-flow__handle-right {
  right: 0 !important;
  transform: translate(50%, -50%);
}

/* 左右端口各自使用自己的基础偏移和磁吸位移，互不影响。 */
.cn3-handle.is-in {
  --cn-handle-base-x: -32px;
  --cn-handle-follow-x: var(--cn-handle-nudge-left-x, 0px);
  --cn-handle-follow-y: var(--cn-handle-nudge-left-y, 0px);
}

.cn3-handle.is-out {
  --cn-handle-base-x: 32px;
  --cn-handle-follow-x: var(--cn-handle-nudge-right-x, 0px);
  --cn-handle-follow-y: var(--cn-handle-nudge-right-y, 0px);
}

/* 命中区放大到 46px，但视觉只有 26px —— 小圆点好点中才不烦人 */
.cn3-handle::before {
  content: '';
  position: absolute;
  inset: -10px;
  border-radius: 50%;
}

/* 加号外侧的透明命中层：和图标一起偏移，覆盖“节点边框 → 加号”之间的空隙。 */
.cn3-handle-hit {
  position: absolute;
  top: 50%;
  left: 50%;
  width: 46px;
  height: 46px;
  border-radius: 50%;
  pointer-events: none;
  transform: translate(
    calc(-50% + var(--cn-handle-base-x, 0px) + var(--cn-handle-follow-x, 0px)),
    calc(-50% + var(--cn-handle-follow-y, 0px))
  );
}

.cn3-node.is-hover .cn3-handle:not(.is-connected) .cn3-handle-hit {
  pointer-events: auto;
}

.cn3-handle-icon {
  width: 30px;
  height: 30px;
  opacity: 0;
  pointer-events: none;
  filter: drop-shadow(0 2px 7px rgba(0, 0, 0, 0.45));
  transform: translate(
      calc(var(--cn-handle-base-x, 0px) + var(--cn-handle-follow-x, 0px)),
      var(--cn-handle-follow-y, 0px)
    )
    scale(0.72);
  transition:
    opacity 150ms ease,
    transform 200ms cubic-bezier(0.2, 0.9, 0.25, 1.2);
}

.cn3-handle-ring {
  fill: var(--cn-node-bg-2);
  stroke: currentColor;
  stroke-width: 1.35;
  transition:
    fill 150ms ease,
    stroke 150ms ease;
}

.cn3-handle-plus {
  fill: none;
  stroke: currentColor;
  stroke-width: 1.8;
  stroke-linecap: round;
}

.cn3-node.is-hover .cn3-handle:not(.is-connected) .cn3-handle-icon,
.cn3-handle.vue-flow__handle-connecting:not(.is-connected) .cn3-handle-icon {
  opacity: 1;
  transform: translate(
      calc(var(--cn-handle-base-x, 0px) + var(--cn-handle-follow-x, 0px)),
      var(--cn-handle-follow-y, 0px)
    )
    scale(1);
}

.cn3-node.is-hover .cn3-handle:not(.is-connected):hover .cn3-handle-icon {
  opacity: 1;
  transform: translate(
      calc(var(--cn-handle-base-x, 0px) + var(--cn-handle-follow-x, 0px)),
      var(--cn-handle-follow-y, 0px)
    )
    scale(1.16);
}

/* 已连接后只保留连线，不再显示加号圆点。 */
.cn3-handle.is-connected .cn3-handle-icon,
.cn3-handle.is-connected:hover .cn3-handle-icon {
  opacity: 0 !important;
  transform: translate(0, 0) scale(1);
}

.cn3-handle.is-connected .cn3-handle-ring {
  fill: currentColor;
}

.cn3-handle.is-connected .cn3-handle-plus {
  stroke: var(--cn-node-bg);
}

.cn3-handle.vue-flow__handle-valid {
  color: var(--cn-ok);
}

.cn3-handle.vue-flow__handle-valid .cn3-handle-icon {
  opacity: 1;
  animation: cn3HandlePulse 900ms ease-in-out infinite;
}

@keyframes cn3HandlePulse {
  0%,
  100% {
    transform: translate(
        calc(var(--cn-handle-base-x, 0px) + var(--cn-handle-follow-x, 0px)),
        var(--cn-handle-follow-y, 0px)
      )
      scale(1);
  }
  50% {
    transform: translate(
        calc(var(--cn-handle-base-x, 0px) + var(--cn-handle-follow-x, 0px)),
        var(--cn-handle-follow-y, 0px)
      )
      scale(1.18);
  }
}

/* ---------- 浮动槽 ---------- */

.cn3-slot {
  position: absolute;
  left: 50%;
  z-index: 2;
  transform: translateX(-50%);
}

.cn3-slot.is-top {
  /* 标题栏本身占节点上方 4–24px；工具条再贴 8px 会被节点名挡住。 */
  bottom: calc(100% + 30px);
}

.cn3-slot.is-bottom {
  top: calc(100% + 16px);
}

.cn3-node.is-video .cn3-slot.is-bottom {
  top: calc(100% + 30px);
}

/* 图片节点把「创建副本 / 删除」收进顶部工具条的「更多」菜单，
   标题栏不再浮出第二排小按钮，避免和工具条叠在一起。 */
.cn3-node.is-image .cn3-actions {
  display: none;
}

.cn3-error {
  overflow: hidden;
  margin: 6px 0 0;
  color: var(--cn-danger);
  font-size: 11.5px;
  line-height: 1.5;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
