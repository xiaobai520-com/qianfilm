/**
 * 底部工具条（对齐 Toonflow 的 canvasControls）。
 *
 * 一条胶囊，从左到右：整理画布 / 小地图 / 网格吸附 / 隐藏连线 / 适应视图 / 缩放。
 * 全部图标 + tooltip，不写字 —— 这一排每天要看几十次，文字会把画布压窄。
 */
<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/i18n'

const props = defineProps<{
  zoom: number
  canArrange: boolean
  arranging: boolean
  canUndoArrange: boolean
  showMap: boolean
  snap: boolean
  showEdges: boolean
}>()

const emit = defineEmits<{
  arrange: []
  undoArrange: []
  'update:showMap': [value: boolean]
  'update:snap': [value: boolean]
  'update:showEdges': [value: boolean]
  fit: []
  zoomIn: []
  zoomOut: []
  zoomTo: [value: number]
}>()

const percent = computed(() => Math.round(props.zoom * 100))
</script>

<template>
  <div class="cn-controls cn-pill">
    <button
      type="button"
      class="cn-pill-btn"
      :disabled="!canArrange || arranging"
      :title="t('按上下游关系把节点整理成横向流程')"
      @click="emit('arrange')"
    >
      ⤢
    </button>
    <button
      v-if="canUndoArrange"
      type="button"
      class="cn-pill-btn"
      :title="t('撤销整理')"
      @click="emit('undoArrange')"
    >
      ↶
    </button>
    <span class="cn-pill-sep" />
    <button
      type="button"
      class="cn-pill-btn"
      :class="{ 'is-active': showMap }"
      :title="showMap ? t('隐藏地图') : t('显示地图')"
      @click="emit('update:showMap', !showMap)"
    >
      ⊞
    </button>
    <button
      type="button"
      class="cn-pill-btn"
      :class="{ 'is-active': snap }"
      :title="snap ? t('关闭网格吸附') : t('开启网格吸附')"
      @click="emit('update:snap', !snap)"
    >
      ⌗
    </button>
    <button
      type="button"
      class="cn-pill-btn"
      :class="{ 'is-active': showEdges }"
      :title="showEdges ? t('隐藏连线') : t('显示连线')"
      @click="emit('update:showEdges', !showEdges)"
    >
      ⌇
    </button>
    <button type="button" class="cn-pill-btn" :title="t('适应视图')" @click="emit('fit')">⤢</button>
    <span class="cn-pill-sep" />
    <button type="button" class="cn-pill-btn" :title="t('缩小')" @click="emit('zoomOut')">−</button>
    <button
      type="button"
      class="cn-zoom-label"
      :title="t('点击恢复 100%')"
      @click="emit('zoomTo', 1)"
    >
      {{ percent }}%
    </button>
    <button type="button" class="cn-pill-btn" :title="t('放大')" @click="emit('zoomIn')">+</button>
  </div>
</template>

<style scoped>
.cn-controls {
  gap: 0;
}

.cn-zoom-label {
  min-width: 42px;
  height: 28px;
  padding: 0 2px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
  cursor: pointer;
}

.cn-zoom-label:hover {
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
  color: var(--cn-text);
}
</style>
