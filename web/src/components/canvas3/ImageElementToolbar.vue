/**
 * 元素编辑模式顶部工具条。
 *
 * 点选 / 框选 / 画笔 / 撤销 / 关闭。画笔模式展开尺寸滑杆。
 * 与 ImageNodeToolbar 一样浮在图片节点上方，切换时用同一套入场动画。
 */
<script setup lang="ts">
import CnIcon from './CnIcon.vue'
import { t } from '@/i18n'
import type { ImageEditTool } from './useImageElementEditor'

defineProps<{
  tool: ImageEditTool
  canUndo: boolean
  brushSize: number
}>()

const emit = defineEmits<{
  close: []
  tool: [tool: ImageEditTool]
  undo: []
  brushSize: [value: number]
}>()
</script>

<template>
  <div class="n3-element-tools" role="toolbar" :aria-label="t('元素编辑工具')" @pointerdown.stop>
    <button type="button" class="n3-element-close" :title="t('退出元素编辑')" @click="emit('close')">
      <CnIcon name="x" :size="13" /><span>{{ t('元素编辑') }}</span>
    </button>
    <span class="n3-element-sep" />
    <button
      type="button"
      class="n3-element-icon"
      :class="{ 'is-on': tool === 'point' }"
      :title="t('点选')"
      @click="emit('tool', 'point')"
    >
      <CnIcon name="pointer" :size="15" />
    </button>
    <button
      type="button"
      class="n3-element-icon"
      :class="{ 'is-on': tool === 'marquee' }"
      :title="t('框选')"
      @click="emit('tool', 'marquee')"
    >
      <CnIcon name="deselect" :size="15" />
    </button>
    <button
      type="button"
      class="n3-element-icon"
      :class="{ 'is-on': tool === 'brush' }"
      :title="t('画笔')"
      @click="emit('tool', 'brush')"
    >
      <CnIcon name="pencil" :size="15" />
    </button>
    <template v-if="tool === 'brush'">
      <span class="n3-element-sep" />
      <CnIcon name="settings" :size="13" class="n3-element-slider-icon" />
      <input
        class="n3-element-slider"
        type="range"
        min="4"
        max="120"
        step="1"
        :value="brushSize"
        :aria-label="t('画笔大小')"
        @input="emit('brushSize', Number(($event.target as HTMLInputElement).value))"
      />
    </template>
    <span class="n3-element-sep" />
    <button type="button" class="n3-element-icon" :title="t('撤销')" :disabled="!canUndo" @click="emit('undo')">
      <CnIcon name="refresh" :size="15" />
    </button>
  </div>
</template>

<style scoped>
.n3-element-tools {
  display: flex;
  align-items: center;
  gap: 2px;
  padding: 5px 7px;
  border-radius: 12px;
  border: 1px solid rgba(220, 234, 240, 0.13);
  background: rgba(24, 30, 38, 0.94);
  box-shadow: 0 12px 30px rgba(0, 0, 0, 0.28);
  color: #dce7ee;
  white-space: nowrap;
  transform-origin: 50% 100%;
  animation: n3-element-tools-in 180ms cubic-bezier(0.2, 0.9, 0.3, 1.1);
  backdrop-filter: blur(14px);
}

@keyframes n3-element-tools-in {
  from { opacity: 0; transform: translateY(6px) scale(0.96); }
  to { opacity: 1; transform: translateY(0) scale(1); }
}

.n3-element-tools button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  height: 30px;
  padding: 0 8px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: 11.5px;
  cursor: pointer;
}

.n3-element-tools button:hover { background: rgba(255, 255, 255, 0.08); }
.n3-element-tools button:disabled { opacity: 0.35; cursor: default; }

.n3-element-close { padding: 0 9px !important; font-weight: 600 !important; }
.n3-element-icon { width: 30px; padding: 0 !important; }
.n3-element-icon.is-on { background: rgba(255, 255, 255, 0.14); color: #fff; }
.n3-element-sep { width: 1px; height: 18px; margin: 0 4px; background: rgba(220, 234, 240, 0.13); }
.n3-element-slider-icon { color: #93a4ae; }
.n3-element-slider { width: 92px; accent-color: #dce7ee; cursor: pointer; }
</style>