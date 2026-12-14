/**
 * 分组节点。
 *
 * 分组的语义是「框住一块区域」：让它当 vue-flow 的 parentNode，子节点坐标变成相对坐标，
 * 拖框等于拖整组。这张卡只画框和标题，不做归属判断 ——
 * 归属在 selection.ts 的 finishGroupDrag 里统一算，否则拖动中和松手后两套逻辑必然打架。
 *
 * 三个细节：
 * 1. **标题画在框外上方**（和普通节点一致），不占框内空间。框内是内容区，
 *    标题挤进去会和第一个子节点重叠。
 * 2. **四个角都能拉伸**。只给右下角是常见的偷懒做法，但用户从左上往外拖是很自然的动作；
 *    拉伸时子节点的相对坐标要反补，否则整组内容会跟着框一起「长」。
 * 3. **拖动期间 `expandParent = false`**：vue-flow 默认会在子节点被推出父框时自动撑大父框，
 *    那会让用户「想把节点拖出分组」这个动作永远做不到（框跟着长大，节点出不去）。
 */
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import type { GraphNode, NodeProps } from '@vue-flow/core'
import { useVueFlow } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas2/adapter'
import { fireNode } from '@/canvas2/adapter'
import { t } from '@/i18n'
import { fitGroupBounds } from '@/canvas2/selection'

const props = defineProps<NodeProps<FlowNodeData>>()

/** 同上：节点由 vue-flow 动态渲染，事件只能走 data.emit 桥。 */
const fire = (name: 'dirty' | 'remove' | 'ungroup' | 'toggleFold' | 'history', ...args: unknown[]) =>
  fireNode(props.data, props.id, name, ...args)

const flow = useVueFlow()
const readonly = computed(() => props.data.biz?.readonly === true)
const collapsed = computed(() => props.data.biz?.collapsed === true)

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

/**
 * 分组配色。vue-flow 的 NodeProps 不带 `style`（那是 Node 输入侧的字段，
 * 组件里拿到的是 GraphNode 的状态），所以颜色直接从节点自己的 node.style 里取，
 * 拿不到就用中性灰 —— 不能给「默认色」写死成一个鲜艳值，否则所有空组都在抢视线。
 */
const color = computed(() => {
  const node = flow.findNode(props.id) as GraphNode | undefined
  const raw = node?.style as Record<string, unknown> | undefined
  return String(raw?.['--group-color'] || '#808080')
})

/** 框色由 main 层写进 node.style 的 CSS 变量，拿不到就中性灰。 */

async function editLabel() {
  if (readonly.value) return
  labelDraft.value = props.data.title || t('分组')
  editingLabel.value = true
  await nextTick()
  labelInput.value?.select()
}

function saveLabel() {
  if (readonly.value || !editingLabel.value) return
  editingLabel.value = false
  const next = labelDraft.value.trim()
  // 清空等于放弃改名：让分组变成没名字只会让用户下次找不到它。
  if (!next || next === props.data.title) return
  props.data.title = next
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
  const width = Math.max(160, state.width + (point.x - state.point.x) * state.corner.x)
  const height = Math.max(110, state.height + (point.y - state.point.y) * state.corner.y)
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
  () => props.data.biz?.collapsed,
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
  <div class="cn-group" :class="{ 'is-collapsed': collapsed, resizing: !!resize }">
    <!-- 标题：框外上方，双击改名 -->
    <div class="cn-group-head nodrag" @pointerdown.stop @dblclick.stop="editLabel">
      <input
        v-if="editingLabel && !readonly"
        ref="labelInput"
        v-model="labelDraft"
        class="cn-group-input"
        @pointerdown.stop
        @keydown.enter.prevent="saveLabel"
        @keydown.esc.prevent="editingLabel = false"
        @blur="saveLabel"
      />
      <span v-else class="cn-group-label" :title="readonly ? data.title : t('双击可以改名')">
        {{ data.title || t('分组') }}
      </span>
      <span class="cn-group-count">{{ childCount }}</span>
      <div v-if="!readonly" class="cn-group-actions" @pointerdown.stop>
        <button type="button" :title="collapsed ? t('展开') : t('收起')" @click.stop="fire('toggleFold')">
          {{ collapsed ? '▸' : '▾' }}
        </button>
        <button type="button" :title="t('解散分组（只拆框，不删内容）')" @click.stop="fire('ungroup')">⊟</button>
        <button type="button" :title="t('删除分组')" @click.stop="fire('remove')">✕</button>
      </div>
    </div>

    <!-- 框本体：虚线 + 极淡填色，不抢内容视觉 -->
    <div class="cn-group-surface" :style="{ '--cn-group-color': color }" @pointerup="settle">
      <span v-if="collapsed" class="cn-group-hint">{{ t('已收起 · {0} 个节点', String(childCount)) }}</span>
    </div>

    <!-- 四角拉伸手柄 -->
    <button
      v-for="corner in readonly ? [] : corners"
      :key="corner.name"
      type="button"
      class="cn-group-corner nodrag"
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
.cn-group {
  position: relative;
  box-sizing: border-box;
  width: 100%;
  height: 100%;
  padding-top: 22px;
}

/* ---------- 标题 ---------- */

.cn-group-head {
  position: absolute;
  left: 0;
  top: 0;
  display: flex;
  align-items: center;
  gap: 5px;
  height: 20px;
  max-width: 100%;
  color: var(--cn-muted);
  font-size: 11.5px;
  cursor: text;
}

.cn-group-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cn-group-head:hover .cn-group-label {
  color: var(--cn-text);
}

.cn-group-input {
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

.cn-group-count {
  flex: none;
  padding: 0 5px;
  border-radius: 8px;
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
  color: var(--cn-dim);
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}

.cn-group-actions {
  display: flex;
  gap: 1px;
  margin-left: 2px;
  opacity: 0;
  transition: opacity 120ms ease;
}

.cn-group:hover .cn-group-actions,
.cn-group.resizing .cn-group-actions {
  opacity: 1;
}

.cn-group-actions button {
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

.cn-group-actions button:hover {
  background: color-mix(in srgb, var(--cn-text) 12%, transparent);
  color: var(--cn-text);
}

/* ---------- 框 ---------- */

.cn-group-surface {
  position: relative;
  box-sizing: border-box;
  display: grid;
  place-items: center;
  width: 100%;
  height: 100%;
  border: 1px dashed color-mix(in srgb, var(--cn-group-color) 60%, transparent);
  border-radius: var(--cn-radius);
  background: color-mix(in srgb, var(--cn-group-color) 9%, transparent);
  transition: border-color 120ms ease, background 120ms ease;
}

.cn-group:hover .cn-group-surface {
  border-color: color-mix(in srgb, var(--cn-group-color) 90%, transparent);
  background: color-mix(in srgb, var(--cn-group-color) 13%, transparent);
}

.cn-group-hint {
  color: var(--cn-dim);
  font-size: 11.5px;
  pointer-events: none;
}

/* ---------- 拉伸手柄 ---------- */

.cn-group-corner {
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

.cn-group:hover .cn-group-corner,
.cn-group.resizing .cn-group-corner {
  opacity: 1;
}

.cn-group-corner.topLeft {
  top: 17px;
  left: -5px;
  cursor: nwse-resize;
}

.cn-group-corner.topRight {
  top: 17px;
  right: -5px;
  cursor: nesw-resize;
}

.cn-group-corner.bottomLeft {
  bottom: -5px;
  left: -5px;
  cursor: nesw-resize;
}

.cn-group-corner.bottomRight {
  right: -5px;
  bottom: -5px;
  cursor: nwse-resize;
}
</style>
