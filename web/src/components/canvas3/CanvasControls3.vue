/**
 * 画布左下角工具条 —— 严格对齐参考项目 panels/canvas/components/canvasControls.vue。
 *
 * 参考项目这一排（从左到右）：
 *   整理画布(icon-sitemap，右键出「撤销整理」) / 小地图(icon-map)
 *   / 网格吸附(icon-magnet) / 连线开关(icon-arrow-guide) / 适应视图(icon-focus-centered)
 *   / 缩放百分比（点开是 输入框 + 放大/缩小/适合屏幕，滚轮直接改百分比）
 *
 * 规格（参考 .toolButton / canvasControlsCard）：
 *   卡片 height: 34px，按钮 28×28，gap 2px，margin/padding 归零，字号 12px，
 *   百分比用 tabular-nums。全部是图标，不写字 —— 这一排每天点几十次。
 *
 * 与参考的差异只有一处：参考把「添加节点」放在**底部正中**的 .toolMenu 里，
 * 本项目保留它在这里的最左端，因为本项目的底部正中已被选集工具条与视口提示占用。
 * 图标全部换成内联 SVG（本项目没有 @tabler/icons-vue）。
 */
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import CnIcon from './CnIcon.vue'
import { t } from '@/i18n'

const props = defineProps<{
  zoom: number
  canArrange: boolean
  arranging: boolean
  canUndoArrange: boolean
  showMap: boolean
  snap: boolean
  showEdges: boolean
  disabled?: boolean
}>()

const emit = defineEmits<{
  add: [event: MouseEvent]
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
const zoomInput = ref(String(percent.value))
const zoomOpen = ref(false)
const zoomWrap = ref<HTMLElement>()
const zoomField = ref<HTMLInputElement>()

watch(percent, (value) => {
  if (!zoomOpen.value) zoomInput.value = String(value)
})

watch(zoomOpen, async (open) => {
  if (open) {
    zoomInput.value = String(percent.value)
    await nextTick()
    zoomField.value?.select()
    document.addEventListener('pointerdown', onDocPointerDown, true)
    document.addEventListener('keydown', onDocKeyDown, true)
  } else {
    document.removeEventListener('pointerdown', onDocPointerDown, true)
    document.removeEventListener('keydown', onDocKeyDown, true)
  }
})

function onDocPointerDown(event: PointerEvent) {
  const target = event.target as Node | null
  if (target && zoomWrap.value?.contains(target)) return
  zoomOpen.value = false
}

function onDocKeyDown(event: KeyboardEvent) {
  if (event.key === 'Escape') zoomOpen.value = false
}

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocPointerDown, true)
  document.removeEventListener('keydown', onDocKeyDown, true)
})

function applyZoom() {
  const value = Math.max(20, Math.min(800, Math.round(Number(zoomInput.value) || percent.value)))
  zoomInput.value = String(value)
  emit('zoomTo', value / 100)
}

/** 参考项目：百分比按钮自己吃滚轮，一格 10%。 */
function onZoomWheel(event: WheelEvent) {
  if (!event.deltaY) return
  const next = Math.max(20, Math.min(800, percent.value + (event.deltaY < 0 ? 10 : -10)))
  emit('zoomTo', next / 100)
}

/** 整理画布：右键出「撤销整理」（参考项目用 el-popover trigger="contextmenu"）。 */
const arrangeMenu = ref(false)

function onArrangeContext(event: MouseEvent) {
  event.preventDefault()
  if (!props.canUndoArrange) return
  arrangeMenu.value = true
}
</script>

<template>
  <div ref="zoomWrap" class="canvasControlsCard">
    <div class="canvasControlsSurface cn-glass" aria-hidden="true" />
    <div class="canvasControls">
      <!-- 添加节点 -->
      <button type="button" class="toolButton isAdd" :disabled="disabled" :title="t('添加节点')" @click="emit('add', $event)">
        <CnIcon name="plus" :size="16" />
      </button>

      <!-- 整理画布（右键撤销） -->
      <button
        type="button"
        class="toolButton"
        :disabled="!canArrange || arranging"
        :title="t('整理画布（右键可撤销整理）')"
        @contextmenu="onArrangeContext"
        @click="emit('arrange')"
      >
        <CnIcon name="sitemap" :size="15" />
      </button>
      <div v-if="arrangeMenu && canUndoArrange" class="zoomPopover arrangePopover cn-glass">
        <button type="button" class="popoverItem" @click="emit('undoArrange'); arrangeMenu = false">
          <CnIcon name="arrow-back-up" :size="14" />
          <span>{{ t('撤销整理') }}</span>
        </button>
      </div>

      <!-- 小地图 -->
      <button
        type="button"
        class="toolButton"
        :class="{ isActive: showMap }"
        :title="showMap ? t('隐藏小地图') : t('显示小地图')"
        :aria-pressed="showMap"
        @click="emit('update:showMap', !showMap)"
      >
        <CnIcon name="map" :size="15" />
      </button>

      <!-- 网格吸附 -->
      <button
        type="button"
        class="toolButton"
        :class="{ isActive: snap }"
        :title="snap ? t('关闭网格吸附') : t('开启网格吸附')"
        :aria-pressed="snap"
        @click="emit('update:snap', !snap)"
      >
        <CnIcon name="magnet" :size="15" />
      </button>

      <!-- 连线开关 -->
      <button
        type="button"
        class="toolButton"
        :class="{ isActive: showEdges }"
        :title="showEdges ? t('隐藏连线') : t('显示连线')"
        :aria-pressed="showEdges"
        @click="emit('update:showEdges', !showEdges)"
      >
        <CnIcon name="arrow-guide" :size="15" />
      </button>

      <!-- 适应视图 -->
      <button type="button" class="toolButton" :title="t('适应视图')" @click="emit('fit')">
        <CnIcon name="focus-centered" :size="15" />
      </button>

      <!-- 缩放：点开输入框 -->
      <button
        type="button"
        class="toolButton zoomButton"
        :title="t('缩放比例，滚轮可直接调节')"
        :aria-expanded="zoomOpen"
        @click="zoomOpen = !zoomOpen"
        @wheel.stop.prevent="onZoomWheel"
      >
        {{ percent }}%
      </button>

      <div v-if="zoomOpen" class="zoomPopover zoomInputPopover cn-glass" @pointerdown.stop>
        <input
          ref="zoomField"
          v-model="zoomInput"
          class="zoomField"
          type="number"
          min="20"
          max="800"
          :aria-label="t('缩放百分比')"
          @keydown.enter.prevent="applyZoom(); zoomOpen = false"
          @keydown.esc.prevent="zoomOpen = false"
          @blur="applyZoom"
        />
        <div class="zoomActions">
          <button type="button" class="toolButton" :title="t('放大')" @click="emit('zoomIn')">
            <CnIcon name="plus" :size="14" />
          </button>
          <button type="button" class="toolButton" :title="t('缩小')" @click="emit('zoomOut')">
            <CnIcon name="zoom-out" :size="14" />
          </button>
          <button type="button" class="toolButton" :title="t('适合屏幕')" @click="emit('fit'); zoomOpen = false">
            <CnIcon name="focus-centered" :size="14" />
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.canvasControlsCard {
  position: relative;
  display: flex;
  align-items: center;
  height: 50px;
  padding: 0 9px;
  box-sizing: border-box;
}

.canvasControlsSurface {
  --cn-glass-radius: 999px;
  position: absolute;
  inset: 0;
  pointer-events: none;
}

.canvasControls {
  position: relative;
  display: flex;
  align-items: center;
  gap: 6px;
}

.toolButton {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  margin: 0;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  cursor: pointer;
  transition: background 120ms ease, color 120ms ease;
}

.toolButton:hover:not(:disabled) {
  background: color-mix(in srgb, var(--cn-text) 9%, transparent);
}

.toolButton:disabled {
  opacity: 0.36;
  cursor: not-allowed;
}

.toolButton.isActive,
.toolButton.isActive:hover {
  background: color-mix(in srgb, var(--cn-accent) 19%, transparent);
  color: var(--cn-text);
  box-shadow: inset 0 0 0 1px var(--cn-glass-rim);
}

.toolButton.isAdd {
  background: color-mix(in srgb, var(--cn-text) 10%, transparent);
}

.zoomButton {
  min-width: 44px;
  padding: 0 6px;
  border-radius: 999px;
  font-size: 11.5px;
}

.toolDivider {
  width: 0;
  height: 16px;
  margin: 0 3px;
  border-left: 1px solid var(--cn-pill-border);
}

/* 缩放 / 整理的小浮层：贴在按钮上方 */
.zoomPopover {
  position: absolute;
  bottom: calc(100% + 7px);
  z-index: 40;
  padding: 5px;
}

.zoomInputPopover {
  right: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.zoomField {
  width: 100%;
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--cn-pill-border);
  border-radius: 6px;
  background: color-mix(in srgb, var(--cn-text) 5%, transparent);
  color: var(--cn-text);
  font: inherit;
  font-size: 12px;
  text-align: center;
  outline: none;
  box-sizing: border-box;
}

.zoomField:focus {
  border-color: color-mix(in srgb, var(--cn-accent) 55%, transparent);
}

.zoomField::-webkit-outer-spin-button,
.zoomField::-webkit-inner-spin-button {
  margin: 0;
  -webkit-appearance: none;
}

.zoomActions {
  display: flex;
  gap: 1px;
}

.arrangePopover {
  left: 36px;
  min-width: 130px;
}

.popoverItem {
  display: flex;
  align-items: center;
  gap: 7px;
  width: 100%;
  height: 30px;
  padding: 0 8px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 12.5px;
  text-align: left;
  cursor: pointer;
}

.popoverItem:hover {
  background: color-mix(in srgb, var(--cn-text) 10%, transparent);
}

@media (max-width: 620px) {
  .canvasControlsCard { height: 42px; padding: 0 6px; }
  .canvasControls { gap: 1px; }
  .toolButton { width: 30px; height: 32px; }
  .toolDivider { margin: 0 2px; }
}

@media (max-width: 420px) {
  .canvasControlsCard { padding-inline: 4px; }
  .toolButton { width: clamp(22px, 7vw, 30px); }
}
</style>
