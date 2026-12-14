<!--
  选中节点拖动整组连线的手柄 —— 对齐参考项目 selectionHandle.vue。

  参考项目的行为：选中若干节点后，选区右侧中间浮出一个虚线圆圈按钮，
  按住拖到另一个节点的输入口，就把**整个选区**按类型兼容规则全连上去；
  拖到空白处松手则弹出「接到这个端口的节点」菜单（本项目的 port 模式菜单）。

  形状规格照抄：
    .selectionHandle  24×24、圆形、饼图居中、background = 画布底色、
                      color = 二级文字色、cursor: crosshair、touch-action: none
    拖拽预览线沿用 vue-flow 的 .vue-flow__connection-path（虚线蓝）
    有效目标的提示线用 primary，无效用 danger

  实现上和参考的差别：参考项目用 `getSelectionConnections()` 在
  selectionConnections.ts 里做「整组连到目标」的批量连边；本项目
  canvas3/dataType.ts 已经有 isTypeCompatible，这里就地算，不新增模块。
-->
<template>
  <button
    v-if="visible"
    type="button"
    class="selectionHandle"
    :style="handleStyle"
    :aria-label="t('连接选中节点')"
    :title="t('拖到另一个节点，把选中的节点全部连上去')"
    @pointerdown.stop.prevent="startConnection"
    @pointermove="moveConnection"
    @pointerup.stop="finishConnection"
    @pointercancel="clear"
    @mousedown.stop
    @click.stop
    @keydown.esc.stop="clear"
  >
    <CnIcon name="circle-dashed" :size="18" />
  </button>

  <!-- 拖拽中的预览线 -->
  <svg v-if="pointer" class="selectionConnection" aria-hidden="true">
    <path class="vue-flow__connection-path" :d="path" :class="{ valid: hitNode, invalid: hitNode === false }" />
  </svg>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { getRectOfNodes, useVueFlow, type GraphNode } from '@vue-flow/core'
import CnIcon from './CnIcon.vue'
import { defOf } from '@/canvas3/nodes'
import { isTypeCompatible } from '@/canvas3/dataType'
import { isGroupNode } from '@/canvas3/selection'
import { t } from '@/i18n'

const props = defineProps<{ disabled?: boolean }>()
const emit = defineEmits<{ release: [event: PointerEvent] }>()

const flow = useVueFlow()
const pointer = ref<{ x: number; y: number } | null>(null)
const dragging = ref(false)
/** undefined = 还没落在节点上；true/false = 落在节点上是否能连 */
const hitNode = ref<boolean | undefined>(undefined)

/**
 * 选区节点里「有 source 口」的那批。没有可连的就不显示手柄
 * （参考项目同样只在 connectionNodes 非空时渲染）。
 */
const connectable = computed<GraphNode[]>(() =>
  flow.getSelectedNodes.value.filter((node) => {
    if (isGroupNode(node) || node.hidden) return false
    return (defOf(String(node.type))?.handles || []).some((h) => h.type === 'source')
  }),
)

const visible = computed(
  () =>
    !props.disabled &&
    !flow.userSelectionActive.value &&
    connectable.value.length > 0 &&
    // 单选时节点自己的端口就够了，不再在右侧浮一个虚线圆，避免遮住边框。
    flow.getSelectedNodes.value.length > 1,
)

/** 锚点：选区包围盒右侧中点，跟随缩放。参考项目同款公式。 */
const anchor = computed(() => {
  const bounds = getRectOfNodes(connectable.value)
  const { x, y, zoom } = flow.viewport.value
  return { x: x + (bounds.x + bounds.width + 8) * zoom, y: y + (bounds.y + bounds.height / 2) * zoom }
})

const handleStyle = computed(() => ({
  left: `${anchor.value.x}px`,
  top: `${anchor.value.y}px`,
  transform: `translate(-50%, -50%) scale(${flow.viewport.value.zoom})`,
}))

/** 预览线：从锚点画一条三次贝塞尔到指针（与 vue-flow 连线形状一致）。 */
const path = computed(() => {
  if (!pointer.value) return ''
  const { x: sx, y: sy } = anchor.value
  const { x: tx, y: ty } = pointer.value
  const dx = Math.max(24, Math.abs(tx - sx) * 0.5)
  return `M${sx},${sy} C${sx + dx},${sy} ${tx - dx},${ty} ${tx},${ty}`
})

let pointerId = 0

function startConnection(event: PointerEvent) {
  if (event.button !== 0) return
  dragging.value = true
  hitNode.value = undefined
  pointerId = event.pointerId
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
  moveConnection(event)
}

function moveConnection(event: PointerEvent) {
  if (!dragging.value) return
  const pane = flow.vueFlowRef.value
  if (!pane) return
  const rect = pane.getBoundingClientRect()
  pointer.value = { x: event.clientX - rect.left, y: event.clientY - rect.top }

  const element = document.elementFromPoint(event.clientX, event.clientY) as HTMLElement | null
  const nodeEl = element?.closest<HTMLElement>('.vue-flow__node')
  if (!nodeEl) {
    hitNode.value = undefined
    return
  }
  const target = flow.findNode(nodeEl.getAttribute('data-id') || '') as GraphNode | undefined
  if (!target || connectable.value.some((node) => node.id === target.id)) {
    hitNode.value = undefined
    return
  }
  // 能连的条件：目标有 target 口，且与本选区任一 source 口类型兼容
  const targetHandles = (defOf(String(target.type))?.handles || []).filter((h) => h.type === 'target')
  const sources = connectable.value.flatMap((node) =>
    (defOf(String(node.type))?.handles || []).filter((h) => h.type === 'source'),
  )
  hitNode.value = targetHandles.some((h) => sources.some((s) => isTypeCompatible(s.dataType, h.dataType)))
}

function finishConnection(event: PointerEvent) {
  if (!dragging.value) return
  moveConnection(event)
  const ok = hitNode.value === true
  dragging.value = false
  ;(event.currentTarget as HTMLElement).releasePointerCapture(pointerId)
  pointer.value = null
  hitNode.value = undefined
  // 落在可连的目标上：emit release，由画布按类型兼容批量连线（走撤销栈）；
  // 落在空白处：画布弹「接到这个端口的节点」菜单。
  emit('release', event)
}

function clear() {
  dragging.value = false
  pointer.value = null
  hitNode.value = undefined
}

watch(visible, (value) => {
  if (!value) clear()
})

onBeforeUnmount(clear)
defineExpose({ clear })
</script>

<style scoped>
.selectionConnection {
  position: absolute;
  inset: 0;
  z-index: 5;
  width: 100%;
  height: 100%;
  pointer-events: none;
}

.selectionConnection .valid {
  stroke: var(--cn-accent);
}

.selectionConnection .invalid {
  stroke: var(--cn-danger);
}

.selectionHandle {
  position: absolute;
  z-index: 5;
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: var(--cn-bg);
  color: var(--cn-muted);
  cursor: crosshair;
  touch-action: none;
}

.selectionHandle:hover {
  color: var(--cn-accent);
}
</style>
