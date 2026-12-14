/**
 * 画布提示层（canvas3）：视口空提示 + 节点搜索。
 *
 * 两者都来自参考项目，但都很小，合在一个组件里：
 *   - `canvasViewportHint.vue`：节点还在、但滚出了可视区 → 底部一条
 *     「当前视窗没有节点 / 返回节点」。没有它，用户拖远之后会以为
 *     「节点全丢了」，然后去重新建一遍。
 *   - `nodeSearch.vue`：节点多了以后靠肉眼找不现实，一个搜索框直接跳过去。
 *
 * 搜索弹层不用 Teleport 到 body：画布本身是全屏布局，就地 absolute 即可，
 * 还能天然吃到 CSS 变量。
 */
<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { getNodesInside, useVueFlow, type GraphNode } from '@vue-flow/core'
import { defOf } from '@/canvas3/nodes'
import { isGroupNode } from '@/canvas3/selection'
import { t } from '@/i18n'
import CnIcon from './CnIcon.vue'

const props = defineProps<{ disabled?: boolean }>()

const flow = useVueFlow()

// ---------- 视口空提示 ----------

const dismissed = ref(false)

/** 有节点、但一个都不在当前视口内。 */
const viewportEmpty = computed(() => {
  const { width, height } = flow.dimensions.value
  if (!(width > 0 && height > 0)) return false
  const nodes = flow.nodes.value.filter((n) => !n.hidden)
  if (!nodes.length) return false
  return !getNodesInside(nodes, { x: 0, y: 0, width, height }, flow.viewport.value, true).length
})

// 重新看到节点就把「已关闭」复位，否则下次拖远再也不提示。
watch(viewportEmpty, (empty) => {
  if (!empty) dismissed.value = false
})

// ---------- 节点搜索 ----------

const open = ref(false)
const query = ref('')
const activeIndex = ref(0)
const inputEl = ref<HTMLInputElement>()
const listEl = ref<HTMLElement>()

interface Candidate {
  node: GraphNode
  label: string
  kindText: string
}

const results = computed<Candidate[]>(() => {
  const keyword = query.value.trim().toLowerCase()
  return flow.getNodes.value
    .filter((node) => !node.hidden)
    .map((node) => {
      const data = node.data as { label?: string } | undefined
      const label = String(data?.label || defOf(String(node.type))?.label || t('未命名节点'))
      const kindText = isGroupNode(node) ? t('分组') : defOf(String(node.type))?.label || String(node.type)
      return { node, label, kindText }
    })
    .filter((item) => `${item.label} ${item.kindText} ${item.node.id}`.toLowerCase().includes(keyword))
})

watch(query, () => {
  activeIndex.value = 0
})

watch(activeIndex, async (index) => {
  await nextTick()
  listEl.value?.children[index]?.scrollIntoView({ block: 'nearest' })
})

watch(
  () => props.disabled,
  (disabled) => {
    if (disabled) open.value = false
  },
)

function show() {
  if (props.disabled) return
  query.value = ''
  activeIndex.value = 0
  open.value = true
  void nextTick(() => inputEl.value?.focus())
}

function onKey(event: KeyboardEvent) {
  if (event.isComposing) return
  if (event.key === 'Escape') {
    open.value = false
    return
  }
  if (!['ArrowDown', 'ArrowUp', 'Enter'].includes(event.key)) return
  event.preventDefault()
  if (event.key === 'ArrowDown') activeIndex.value = Math.min(activeIndex.value + 1, results.value.length - 1)
  else if (event.key === 'ArrowUp') activeIndex.value = Math.max(activeIndex.value - 1, 0)
  else void jump(activeIndex.value)
}

/** 跳到某个节点：取消别的选中、选中它、把视口居中上去。 */
async function jump(index: number) {
  const hit = results.value[index]?.node
  if (!hit || props.disabled) return
  open.value = false
  flow.removeSelectedElements()
  flow.addSelectedNodes([hit])
  flow.nodesSelectionActive.value = false
  await nextTick()
  await flow.fitView({ nodes: [hit.id], padding: 0.4, maxZoom: 1.4, duration: 200 })
}

defineExpose({ open: show })
</script>

<template>
  <!-- 视口空提示 -->
  <div v-if="viewportEmpty && !dismissed" class="cn3-viewhint cn-glass" @pointerdown.stop @click.stop @wheel.stop>
    <span class="cn3-viewhint-text" role="status">{{ t('当前视窗没有节点') }}</span>
    <button type="button" class="cn3-viewhint-btn" @click="flow.fitView({ duration: 250 })">{{ t('返回节点') }}</button>
    <button type="button" class="cn3-viewhint-close" :aria-label="t('关闭提示')" @click="dismissed = true">
      <CnIcon name="x" :size="12" />
    </button>
  </div>

  <!-- 节点搜索 -->
  <Teleport to="body">
    <div v-if="open" class="cn3-search-mask" @click.self="open = false" @keydown.esc="open = false">
      <div class="cn3-search cn-glass" @keydown="onKey">
        <header>
          <strong>{{ t('画布节点搜索') }}</strong>
          <button type="button" :aria-label="t('关闭')" @click="open = false">✕</button>
        </header>
        <input
          ref="inputEl"
          v-model="query"
          type="text"
          class="cn3-search-input"
          :placeholder="t('搜索节点名称或类型')"
          :aria-label="t('搜索画布节点')"
        />
        <div ref="listEl" class="cn3-search-list" role="listbox" :aria-label="t('画布节点')">
          <button
            v-for="(item, index) in results"
            :key="item.node.id"
            type="button"
            role="option"
            class="cn3-search-item"
            :aria-selected="activeIndex === index"
            @mouseenter="activeIndex = index"
            @click="jump(index)"
          >
            <span class="cn3-search-label">{{ item.label }}</span>
            <span class="cn3-search-kind">{{ item.kindText }}</span>
          </button>
          <p v-if="!results.length" class="cn3-search-empty">{{ t('没有匹配的节点') }}</p>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.cn3-viewhint {
  --cn-glass-radius: 999px;
  position: absolute;
  bottom: 62px;
  left: 50%;
  z-index: 5;
  display: flex;
  align-items: center;
  gap: 6px;
  width: max-content;
  max-width: calc(100% - 32px);
  box-sizing: border-box;
  padding: 4px 4px 4px 11px;
  transform: translateX(-50%);
}

.cn3-viewhint-text {
  color: var(--cn-muted);
  font-size: 12px;
}

.cn3-viewhint-btn {
  height: 24px;
  padding: 0 8px;
  border: 0;
  border-radius: 6px;
  background: color-mix(in srgb, var(--cn-accent) 18%, transparent);
  color: var(--cn-text);
  font: inherit;
  font-size: 12px;
  cursor: pointer;
}

.cn3-viewhint-btn:hover {
  background: color-mix(in srgb, var(--cn-accent) 30%, transparent);
}

.cn3-viewhint-close {
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-dim);
  font-size: 11px;
  cursor: pointer;
}

.cn3-viewhint-close:hover {
  background: color-mix(in srgb, var(--cn-text) 9%, transparent);
  color: var(--cn-text);
}

/* ---------- 搜索弹层 ---------- */

.cn3-search-mask {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: grid;
  place-items: start center;
  padding-top: 14vh;
  background: rgba(0, 0, 0, 0.48);
}

.cn3-search {
  --cn-glass-radius: 24px;
  --cn-glass-fill: .85;
  display: flex;
  flex-direction: column;
  gap: 10px;
  width: min(480px, calc(100vw - 32px));
  max-height: 62vh;
  padding: 14px;
}

.cn3-search header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  color: var(--cn-text, #e8e8e8);
  font-size: 13px;
}

.cn3-search header button {
  width: 24px;
  height: 24px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-muted, #a1a1a1);
  cursor: pointer;
}

.cn3-search-input {
  height: 34px;
  padding: 0 10px;
  border: 1px solid var(--cn-card-border);
  border-radius: 12px;
  outline: none;
  background: color-mix(in srgb, var(--cn-text) 5%, transparent);
  color: var(--cn-text);
  font: inherit;
  font-size: 13px;
}

.cn3-search-input:focus {
  border-color: color-mix(in srgb, var(--cn-accent, #4d7cfe) 60%, transparent);
}

.cn3-search-list {
  max-height: min(340px, 46vh);
  overflow-y: auto;
}

.cn3-search-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  width: 100%;
  padding: 9px 11px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: var(--cn-text, #e8e8e8);
  font: inherit;
  font-size: 12.5px;
  text-align: left;
  cursor: pointer;
}

.cn3-search-item[aria-selected='true'] {
  background: color-mix(in srgb, var(--cn-accent, #4d7cfe) 20%, transparent);
}

.cn3-search-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cn3-search-kind {
  flex: none;
  color: var(--cn-dim, #8a8a8a);
  font-size: 11px;
}

.cn3-search-empty {
  margin: 22px 0;
  color: var(--cn-dim, #8a8a8a);
  font-size: 12px;
  text-align: center;
}
</style>
