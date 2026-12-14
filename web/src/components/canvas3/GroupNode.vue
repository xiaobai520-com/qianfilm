/**
 * 分组节点（canvas3 版）。
 *
 * 分组的语义是「框住一块区域」：它当 vue-flow 的 parentNode，子节点坐标变成相对坐标，
 * 拖框等于拖整组。这张卡只画框和标题，不做归属判断 ——
 * 归属统一在 `canvas3/selection.ts` 的 `finishGroupDrag` 里算，
 * 否则拖动中和松手后两套逻辑必然打架。
 *
 * 与 canvas2 版的差别只有一个：字段名跟着 Toonflow 走。
 * 标题用 `data.label`（不是 `data.title`），收起状态用 `data.collapsed`（不是 `data.biz.collapsed`）——
 * canvas3 的 data 是扁平的，没有 `biz` 这一层。
 *
 * 三个必须照做的细节：
 * 1. **标题画在框外上方**，不占框内空间。挤进去会和第一个子节点重叠。
 * 2. **四个角都能拉伸**。只给右下角是偷懒做法；从左上往外拖是很自然的动作，
 *    拉伸时子节点的相对坐标要反补，否则整组内容会跟着框一起「长」。
 * 3. **拖动期间 `expandParent = false`**：默认行为会在子节点被推出父框时自动撑大父框，
 *    那会让「把节点拖出分组」永远做不到（框跟着长大，节点出不去）。
 */
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import type { GraphNode, NodeProps } from '@vue-flow/core'
import { useVueFlow } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import { GROUP_MAX_H, GROUP_MAX_W, fitGroupBounds } from '@/canvas3/selection'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()

const flow = useVueFlow()

/** 节点由 vue-flow 动态渲染，事件只能走 data.emit 桥。 */
const fire = (name: 'dirty' | 'remove' | 'ungroup' | 'toggleFold' | 'history' | 'duplicate' | 'runStoryboard', ...args: unknown[]) =>
  fireNode(props.data, props.id, name, ...args)

const readonly = computed(() => props.data.canvasReadonly === true)
const collapsed = computed(() => (props.data as Record<string, unknown>).collapsed === true)

/**
 * 分组配色。
 *
 * 存在 data 里而不是 style 里：style 是 vue-flow 的渲染属性，后端只存
 * x/y/width/height，刷一次就丢；data 是自由 map，能跟着节点落库。
 * 参考项目用 CSS 变量 `--groupColor/--groupOpacity`，这里读 data 后算成
 * 两个可直接用的颜色值，模板只负责上色。
 */
const tint = computed(() => {
  const d = props.data as Record<string, unknown>
  const color = typeof d.groupColor === 'string' && /^#[0-9a-f]{6}$/i.test(d.groupColor) ? d.groupColor : ''
  if (!color) return { fill: 'transparent', line: 'currentColor', active: false as const }
  const opacity = Math.min(80, Math.max(8, Number(d.groupOpacity) || 25))
  return { fill: hexAlpha(color, opacity / 100), line: color, active: true as const }
})

/** #rrggbb + 0–1 → rgba()。不用 color-mix 是为了让透明度能按 data 精确算。 */
function hexAlpha(hex: string, alpha: number): string {
  const n = Number.parseInt(hex.slice(1), 16)
  return `rgba(${(n >> 16) & 255}, ${(n >> 8) & 255}, ${n & 255}, ${alpha})`
}

const editingLabel = ref(false)
const labelDraft = ref('')
const labelInput = ref<HTMLInputElement>()

const corners = [
  { name: 'topLeft', x: -1, y: -1 },
  { name: 'topRight', x: 1, y: -1 },
  { name: 'bottomLeft', x: -1, y: 1 },
  { name: 'bottomRight', x: 1, y: 1 },
] as const
type Corner = (typeof corners)[number]

interface ResizeState {
  node: GraphNode
  corner: Corner
  element: HTMLElement
  pointerId: number
  point: { x: number; y: number }
  position: { x: number; y: number }
  width: number
  height: number
}

const resize = shallowRef<ResizeState>()

/** 组内直接子节点数（空组要看起来像空的，而不是一个神秘的空框）。 */
const childCount = computed(() => flow.getNodes.value.filter((node) => node.parentNode === props.id).length)

async function editLabel() {
  if (readonly.value) return
  labelDraft.value = props.data.label || t('分组')
  editingLabel.value = true
  await nextTick()
  labelInput.value?.select()
}

function saveLabel() {
  if (readonly.value || !editingLabel.value) return
  editingLabel.value = false
  const next = labelDraft.value.trim()
  // 清空等于放弃改名：分组变成没名字只会让用户下次找不到它。
  if (!next || next === props.data.label) return
  props.data.label = next
  fire('dirty')
}

function startResize(event: PointerEvent, corner: Corner) {
  if (readonly.value || event.button !== 0 || resize.value) return
  const node = flow.findNode(props.id) as GraphNode | undefined
  if (!node) return
  fire('history')
  const element = event.currentTarget as HTMLElement
  resize.value = {
    node,
    corner,
    element,
    pointerId: event.pointerId,
    point: flow.screenToFlowCoordinate({ x: event.clientX, y: event.clientY }),
    position: { ...node.position },
    width: node.dimensions.width,
    height: node.dimensions.height,
  }
  node.resizing = true
  element.setPointerCapture(event.pointerId)
}

function moveResize(event: PointerEvent) {
  const state = resize.value
  if (!state || event.pointerId !== state.pointerId) return
  if (flow.findNode(props.id) !== state.node) return finishResize(event)
  const point = flow.screenToFlowCoordinate({ x: event.clientX, y: event.clientY })
  // 上限夹到 GROUP_MAX_*：后端 normalize2 会把 1200 以上的宽高截断，
  // 手动拉得比它大，保存回来框就比内容小，子节点露出框外。
  const width = Math.min(GROUP_MAX_W, Math.max(160, state.width + (point.x - state.point.x) * state.corner.x))
  const height = Math.min(GROUP_MAX_H, Math.max(110, state.height + (point.y - state.point.y) * state.corner.y))
  const position = {
    x: state.position.x + (state.corner.x < 0 ? state.width - width : 0),
    y: state.position.y + (state.corner.y < 0 ? state.height - height : 0),
  }
  // 框自己动了多少，子节点的相对坐标就要反着补回来 ——
  // 从左上角拉伸时框的 origin 变了，不补的话整组内容会跟着平移。
  const dx = position.x - state.node.position.x
  const dy = position.y - state.node.position.y
  if (dx || dy) {
    for (const child of flow.getNodes.value) {
      if (child.parentNode !== props.id) continue
      flow.updateNode(child.id, { position: { x: child.position.x - dx, y: child.position.y - dy } })
    }
  }
  flow.updateNode(props.id, {
    position,
    style: { ...(state.node.style as Record<string, unknown>), width: `${width}px`, height: `${height}px` },
  })
  state.node.dimensions = { width, height }
}

function finishResize(event?: PointerEvent) {
  const state = resize.value
  if (!state || (event && event.pointerId !== state.pointerId)) return
  resize.value = undefined
  state.node.resizing = false
  if (state.element.hasPointerCapture(state.pointerId)) state.element.releasePointerCapture(state.pointerId)
  fire('dirty')
}

onBeforeUnmount(() => finishResize())

watch(
  () => (props.data as Record<string, unknown>).collapsed,
  () => {
    editingLabel.value = false
    finishResize()
  },
)

// 子节点一出现就把 expandParent 关掉：不能让它把父框撑大，
// 否则「把节点拖出分组」永远做不到（框会跟着长大，节点出不去）。
watch(
  () => (readonly.value ? [] : flow.getNodes.value.filter((node) => node.parentNode === props.id)),
  (children) => {
    if (readonly.value) return
    children.forEach((node) => {
      node.expandParent = false
    })
  },
  { immediate: true },
)

/** 松手后把框收紧到刚好包住内容。 */
function settle() {
  if (readonly.value) return
  const nodes = flow.getNodes.value as GraphNode[]
  const self = nodes.find((node) => node.id === props.id)
  if (!self) return
  fitGroupBounds(nodes, new Set([self]))
  fire('dirty')
}
defineExpose({ settle })
</script>

<template>
  <div class="cn3-group" :class="{ 'is-collapsed': collapsed, 'resizing': !!resize }">
    <!-- 标题：框外上方，双击改名 -->
    <div class="cn3-group-head nodrag" @pointerdown.stop @dblclick.stop="editLabel">
      <input
        v-if="editingLabel && !readonly"
        ref="labelInput"
        v-model="labelDraft"
        class="cn3-group-input"
        @pointerdown.stop
        @keydown.enter.prevent="saveLabel"
        @keydown.esc.prevent="editingLabel = false"
        @blur="saveLabel"
      />
      <span v-else class="cn3-group-label" :title="readonly ? data.label : t('双击可以改名')">
        {{ data.label || t('分组') }}
      </span>
      <span class="cn3-group-count">{{ childCount }}</span>
      <div v-if="!readonly" class="cn3-group-actions" :class="{ 'is-storyboard': data.storyboardGroup }" @pointerdown.stop>
        <template v-if="data.storyboardGroup">
          <button type="button" class="cn3-group-run" :title="t('生成缺少的镜头，再合成')" @click.stop="fire('runStoryboard', true)">{{ t('补齐并合成') }}</button>
          <button type="button" class="cn3-group-run" :title="t('重新生成整个分镜组')" @click.stop="fire('runStoryboard', false)">{{ t('整组重跑') }}</button>
          <button type="button" :title="t('复制分镜组')" @click.stop="fire('duplicate')">⧉</button>
        </template>
        <button type="button" :title="collapsed ? t('展开') : t('收起')" @click.stop="fire('toggleFold')">
          {{ collapsed ? '▸' : '▾' }}
        </button>
        <button type="button" :title="t('解散分组（只拆框，不删内容）')" @click.stop="fire('ungroup')">⊟</button>
        <button type="button" :title="t('删除分组')" @click.stop="fire('remove')">✕</button>
      </div>
    </div>

    <!-- 框本体：虚线 + 极淡填色，不抢内容视觉；配色后边框与填色都跟着走 -->
    <div
      class="cn3-group-surface"
      :class="{ 'has-tint': tint.active }"
      :style="tint.active ? { background: tint.fill, borderColor: tint.line } : undefined"
      @pointerup="settle"
    >
      <span v-if="collapsed" class="cn3-group-hint">{{ t('已收起 · {0} 个节点', String(childCount)) }}</span>
    </div>

    <!-- 四角拉伸手柄 -->
    <button
      v-for="corner in readonly ? [] : corners"
      :key="corner.name"
      type="button"
      class="cn3-group-corner nodrag"
      :class="corner.name"
      :aria-label="t('调整分组大小')"
      @pointerdown.stop.prevent="startResize($event, corner)"
      @pointermove.stop="moveResize"
      @pointerup.stop="finishResize"
      @pointercancel="finishResize"
      @lostpointercapture="finishResize"
    />
  </div>
</template>

<style scoped>
.cn3-group {
  position: relative;
  box-sizing: border-box;
  width: 100%;
  height: 100%;
  padding-top: 22px;
}

/* ---------- 标题 ---------- */

.cn3-group-head {
  position: absolute;
  top: 0;
  left: 0;
  display: flex;
  align-items: center;
  gap: 5px;
  height: 20px;
  max-width: 100%;
  color: var(--cn-muted);
  font-size: 11.5px;
  cursor: text;
}

.cn3-group-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cn3-group-head:hover .cn3-group-label {
  color: var(--cn-text);
}

.cn3-group-input {
  min-width: 60px;
  padding: 0 4px;
  border: 1px solid var(--cn-accent);
  border-radius: 4px;
  outline: none;
  background: var(--cn-node-bg);
  color: var(--cn-text);
  font: inherit;
  font-size: 11.5px;
}

.cn3-group-count {
  flex: none;
  padding: 0 5px;
  border-radius: 8px;
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
  color: var(--cn-dim);
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}

.cn3-group-actions {
  display: flex;
  gap: 1px;
  margin-left: 2px;
  opacity: 0;
  transition: opacity 120ms ease;
}

.cn3-group:hover .cn3-group-actions,
.cn3-group.resizing .cn3-group-actions,
.cn3-group-actions.is-storyboard {
  opacity: 1;
}

.cn3-group-actions button {
  display: grid;
  place-items: center;
  width: 18px;
  height: 18px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--cn-dim);
  font: inherit;
  font-size: 10px;
  cursor: pointer;
}

.cn3-group-actions .cn3-group-run {
  width: auto;
  padding: 0 5px;
  white-space: nowrap;
  color: var(--cn-text);
}

.cn3-group-actions button:hover {
  background: color-mix(in srgb, var(--cn-text) 12%, transparent);
  color: var(--cn-text);
}

/* ---------- 框 ---------- */

.cn3-group-surface {
  box-sizing: border-box;
  display: grid;
  place-items: center;
  width: 100%;
  height: 100%;
  border: 1px dashed color-mix(in srgb, var(--cn-text) 20%, transparent);
  border-radius: 10px;
  background: color-mix(in srgb, var(--cn-text) 2.5%, transparent);
  transition: border-color 130ms ease, background 130ms ease;
}

.cn3-group:hover .cn3-group-surface {
  border-color: color-mix(in srgb, var(--cn-text) 34%, transparent);
  background: color-mix(in srgb, var(--cn-text) 4%, transparent);
}

/* 配过色的分组：hover 不再抢自己的色，只把边框提亮一点。 */
.cn3-group:hover .cn3-group-surface.has-tint {
  background: var(--cn3-tint, transparent);
  border-color: currentColor;
  filter: brightness(1.18);
}

.cn3-group-hint {
  color: var(--cn-dim);
  font-size: 11.5px;
  pointer-events: none;
}

/* ---------- 拉伸手柄 ---------- */

.cn3-group-corner {
  position: absolute;
  width: 9px;
  height: 9px;
  padding: 0;
  border: 1px solid var(--cn-accent);
  border-radius: 2px;
  background: var(--cn-node-bg);
  opacity: 0;
  touch-action: none;
  transition: opacity 120ms ease;
}

.cn3-group:hover .cn3-group-corner,
.cn3-group.resizing .cn3-group-corner {
  opacity: 1;
}

.cn3-group-corner.topLeft {
  top: 17px;
  left: -5px;
  cursor: nwse-resize;
}

.cn3-group-corner.topRight {
  top: 17px;
  right: -5px;
  cursor: nesw-resize;
}

.cn3-group-corner.bottomLeft {
  bottom: -5px;
  left: -5px;
  cursor: nesw-resize;
}

.cn3-group-corner.bottomRight {
  right: -5px;
  bottom: -5px;
  cursor: nwse-resize;
}
</style>
