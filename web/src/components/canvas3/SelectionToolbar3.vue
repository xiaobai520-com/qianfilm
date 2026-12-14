/**
 * 选中浮动工具栏（对齐 Toonflow 的 selectionToolbar.vue）。
 *
 * 选中节点后浮在选区上方，提供：分组配色、排列（水平/垂直/宫格）、
 * 创建副本、打组、解组。参考项目用 element-plus 的 ElCard/ElButton，
 * 这里用原生按钮 + canvas3 的深色变量，视觉与画布一致、不引 UI 库。
 *
 * 定位要点（照抄参考项目的算法，这两条是他们踩出来的）：
 *   - 水平方向夹在容器内，但**允许略微超出选区中点**，否则选区靠边时工具栏
 *     会一半露在画布外。
 *   - 垂直方向取选区顶边再往上，最小不低于「工具栏高度 + 顶栏」，
 *     否则选区贴顶时工具栏被顶栏盖住看不见。
 */
<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { getRectOfNodes, useVueFlow, type GraphNode } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { isGroupNode } from '@/canvas3/selection'
import { t } from '@/i18n'

const props = defineProps<{
  disabled?: boolean
  /** 顶栏高度，工具栏不低于它，否则被盖住。 */
  topOffset?: number
}>()

const emit = defineEmits<{
  duplicate: []
  group: []
  ungroup: []
  arrange: [mode: 'horizontal' | 'vertical' | 'grid']
  color: [value: string, opacity: number]
}>()

const flow = useVueFlow()
const toolbar = ref<HTMLElement>()
const colorOpen = ref(false)

/** Toonflow 的那 11 个预设色。 */
const COLORS = [
  { label: '灰色', value: '#808080' },
  { label: '红色', value: '#ef4444' },
  { label: '橙色', value: '#f98b28' },
  { label: '黄色', value: '#f8bd3e' },
  { label: '绿色', value: '#2acb70' },
  { label: '青色', value: '#0db5d0' },
  { label: '蓝色', value: '#3b82f6' },
  { label: '紫色', value: '#8b5cf6' },
  { label: '粉色', value: '#ec399d' },
  { label: '棕色', value: '#b7794e' },
  { label: '白色', value: '#e6e6e6' },
]

const selected = computed(() => flow.getSelectedNodes.value as GraphNode[])
const groups = computed(() => selected.value.filter(isGroupNode))
const hasGroup = computed(() => groups.value.length > 0)
const count = computed(() => selected.value.length)

/** 选中两个以上才能排列；尺寸未知（刚建还没测量）时不给排，否则会排到重叠。 */
const canArrange = computed(
  () =>
    !props.disabled &&
    selected.value.length > 1 &&
    selected.value.every((n) => n.dimensions.width > 0 && n.dimensions.height > 0),
)

/** 当前分组的颜色（多选时取第一个）。 */
const currentColor = computed(() => {
  const g = groups.value[0]
  if (!g) return { value: COLORS[0].value, opacity: 25 }
  const s = (typeof g.style === 'function' ? g.style(g) : g.style) as Record<string, unknown> | undefined
  return {
    value: String(s?.groupColor ?? s?.['--groupColor'] ?? COLORS[0].value),
    opacity: Number.parseFloat(String(s?.groupOpacity ?? s?.['--groupOpacity'] ?? '25')) || 25,
  }
})

/**
 * 显示条件照抄参考项目：框选中（nodesSelectionActive）或选中了分组。
 * 单选一个普通节点不弹 —— 那样每点一个节点就冒出一条工具栏，很吵。
 */
const visible = computed(
  () => !props.disabled && !flow.userSelectionActive.value && count.value > 0 && (flow.nodesSelectionActive.value || hasGroup.value),
)

watch(
  () => visible.value && hasGroup.value,
  (ok) => {
    if (!ok) colorOpen.value = false
  },
)

const box = ref({ left: 0, top: 0 })

async function place() {
  if (!visible.value) return
  await nextTick()
  const nodes = selected.value
  if (!nodes.length) return
  const bounds = getRectOfNodes(nodes)
  const { x, y, zoom } = flow.viewport.value
  const el = toolbar.value
  const width = el?.offsetWidth ?? 0
  const height = el?.offsetHeight ?? 0
  const dims = flow.dimensions.value
  const topOffset = props.topOffset ?? 56
  const half = width / 2 + 8
  const left = Math.max(half, Math.min(x + (bounds.x + bounds.width / 2) * zoom, dims.width - half))
  // 分组有标题在框外，多让 30×zoom，否则工具栏压在标题上。
  const lift = hasGroup.value ? 30 * zoom : 0
  const top = Math.max(height + topOffset + 8, Math.min(y + bounds.y * zoom - 12 - lift, dims.height - 8))
  box.value = { left, top }
}

// 选区、视口、尺寸任一变化都要重定位：拖节点时工具栏要跟着走。
watch(
  () => [visible.value, count.value, flow.viewport.value.x, flow.viewport.value.y, flow.viewport.value.zoom, flow.dimensions.value.width, flow.dimensions.value.height],
  () => void place(),
  { flush: 'post' },
)

function pick(value: string) {
  emit('color', value, 25)
  colorOpen.value = false
}

function fire(kind: 'duplicate' | 'group' | 'ungroup') {
  if (props.disabled) return
  // defineEmits 的签名是「每个事件名一个字面量」，不能传联合类型，所以逐个分支。
  if (kind === 'duplicate') emit('duplicate')
  else if (kind === 'group') emit('group')
  else emit('ungroup')
}

function arrange(mode: 'horizontal' | 'vertical' | 'grid') {
  if (!canArrange.value) return
  emit('arrange', mode)
}
</script>

<template>
  <div
    v-if="visible"
    ref="toolbar"
    class="cn3-seltool nodrag nopan nowheel"
    :style="{ left: box.left + 'px', top: box.top + 'px' }"
    @pointerdown.stop
    @mousedown.stop
    @click.stop
    @dblclick.stop
    @contextmenu.stop
  >
    <div class="cn3-seltool-surface cn-glass" aria-hidden="true" />
    <div class="cn3-seltool-row">
      <!-- 分组配色：只有选中分组时才出现 -->
      <div v-if="hasGroup" class="cn3-seltool-color">
        <button
          type="button"
          class="cn3-seltool-btn is-color"
          :disabled="disabled"
          :title="t('分组背景颜色')"
          @click="colorOpen = !colorOpen"
        >
          <span class="cn3-swatch" :style="{ background: currentColor.value }" />
        </button>
        <div v-if="colorOpen" class="cn3-swatches cn-glass" @pointerdown.stop>
          <button
            v-for="c in COLORS"
            :key="c.value"
            type="button"
            class="cn3-swatch is-lg"
            :style="{ background: c.value }"
            :title="t(c.label)"
            :aria-pressed="currentColor.value === c.value"
            @click="pick(c.value)"
          />
        </div>
      </div>

      <button type="button" class="cn3-seltool-btn" :disabled="!canArrange" :title="t('水平排列')" @click="arrange('horizontal')">
        ⇉
      </button>
      <button type="button" class="cn3-seltool-btn" :disabled="!canArrange" :title="t('垂直排列')" @click="arrange('vertical')">
        ⇊
      </button>
      <button type="button" class="cn3-seltool-btn" :disabled="!canArrange" :title="t('宫格排列')" @click="arrange('grid')">
        ⊞
      </button>
      <span class="cn3-seltool-sep" />
      <button type="button" class="cn3-seltool-btn is-text" :disabled="disabled" @click="fire('duplicate')">
        {{ t('创建副本') }}
      </button>
      <button type="button" class="cn3-seltool-btn is-text" :disabled="disabled" @click="fire('group')">
        {{ t('打组') }}
      </button>
      <button type="button" class="cn3-seltool-btn is-text" :disabled="disabled || !hasGroup" @click="fire('ungroup')">
        {{ t('解组') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.cn3-seltool {
  position: absolute;
  z-index: 7;
  transform: translate(-50%, -100%);
}

.cn3-seltool-surface {
  --cn-glass-radius: 999px;
  position: absolute;
  inset: 0;
  pointer-events: none;
}

.cn3-seltool-row {
  position: relative;
  display: flex;
  align-items: center;
  gap: 2px;
  padding: 4px;
  white-space: nowrap;
}

.cn3-seltool-btn {
  height: 32px;
  min-width: 32px;
  padding: 0 8px;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 12px;
  cursor: pointer;
}

.cn3-seltool-btn.is-text {
  padding: 0 8px;
  color: var(--cn-text);
}

.cn3-seltool-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--cn-text) 9%, transparent);
  color: var(--cn-text);
}

.cn3-seltool-btn:disabled {
  opacity: 0.34;
  cursor: default;
}

.cn3-seltool-btn.is-color {
  display: grid;
  place-items: center;
  width: 26px;
  padding: 0;
}

.cn3-seltool-sep {
  width: 1px;
  height: 15px;
  margin: 0 3px;
  background: var(--cn-card-border);
}

.cn3-seltool-color {
  position: relative;
}

.cn3-swatch {
  display: block;
  width: 15px;
  height: 15px;
  border: 1px solid rgba(255, 255, 255, 0.24);
  border-radius: 50%;
}

.cn3-swatch.is-lg {
  width: 22px;
  height: 22px;
  cursor: pointer;
}

.cn3-swatch.is-lg[aria-pressed='true'] {
  outline: 2px solid var(--cn-text);
  outline-offset: 2px;
}

.cn3-swatches {
  position: absolute;
  top: calc(100% + 7px);
  left: 0;
  display: grid;
  grid-template-columns: repeat(6, 22px);
  gap: 9px;
  padding: 10px;
}
</style>
