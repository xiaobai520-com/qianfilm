/**
 * 图片节点选中后的浮动工具条。
 *
 * 不做成 NodeSkeleton 的固定标题栏：图片节点需要的是「选中后浮出」的一条
 * 动作栏，位置在卡片上方，带淡入 + 上浮动画。元素编辑时由
 * ImageElementToolbar 替换这一条。
 */
<script setup lang="ts">
import { ref } from 'vue'
import CnIcon from './CnIcon.vue'
import { t } from '@/i18n'

defineProps<{
  running?: boolean
  anglesOpen?: boolean
  annotationsOpen?: boolean
  readonly?: boolean
}>()

const emit = defineEmits<{
  agent: []
  elements: []
  angles: [anchor: HTMLElement]
  grid: []
  annotate: []
  download: []
  expand: []
  duplicate: []
  remove: []
}>()

const moreOpen = ref(false)
type ToolbarEvent = 'agent' | 'elements' | 'grid' | 'annotate' | 'download' | 'expand' | 'duplicate' | 'remove'
const fire = emit as unknown as (event: ToolbarEvent) => void

function action(name: ToolbarEvent) {
  moreOpen.value = false
  fire(name)
}
</script>

<template>
  <div class="n3-img-tools" role="toolbar" :aria-label="t('图片工具')" @pointerdown.stop>
    <button type="button" class="n3-img-agent" :disabled="running" @click="action('agent')">
      <span class="n3-img-agent-dot" />
      <span>{{ t('Agent 辅助创作') }}</span>
    </button>
    <span class="n3-img-sep" />
    <button type="button" class="n3-img-tool" :disabled="running" @click="action('elements')">
      <CnIcon name="pencil" :size="13" /><span>{{ t('元素编辑') }}</span>
    </button>
    <button type="button" class="n3-img-tool" :disabled="running" aria-haspopup="dialog" :aria-expanded="anglesOpen"
      @click="moreOpen = false; emit('angles', $event.currentTarget as HTMLElement)">
      <CnIcon name="refresh" :size="13" /><span>{{ t('多角度') }}</span>
    </button>
    <button type="button" class="n3-img-tool" :disabled="running" @click="action('grid')">
      <CnIcon name="layout-grid" :size="13" /><span>{{ t('宫格切分') }}</span>
    </button>
    <button type="button" class="n3-img-tool" :disabled="running || readonly" :aria-pressed="!!annotationsOpen" @click="action('annotate')">
      <CnIcon name="pencil" :size="13" /><span>{{ t(annotationsOpen ? '完成标注' : '标注') }}</span>
    </button>
    <div class="n3-img-more">
      <button type="button" class="n3-img-tool" :disabled="running" @click="moreOpen = !moreOpen">
        <span>{{ t('更多') }}</span><CnIcon name="chevron-down" :size="11" />
      </button>
      <div v-if="moreOpen" class="n3-img-more-menu" @pointerdown.stop>
        <button type="button" @click="action('duplicate')">{{ t('创建副本') }}</button>
        <button type="button" class="is-danger" @click="action('remove')">{{ t('删除节点') }}</button>
      </div>
    </div>
    <span class="n3-img-sep" />
    <button type="button" class="n3-img-icon" :title="t('下载图片')" :aria-label="t('下载图片')" :disabled="running" @click.stop="action('download')">
      <CnIcon name="download" :size="14" />
    </button>
    <button type="button" class="n3-img-icon" :title="t('看大图')" :disabled="running" @click="action('expand')">
      <CnIcon name="maximize" :size="14" />
    </button>
  </div>
</template>

<style scoped>
.n3-img-tools {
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
  animation: n3-img-tools-in 180ms cubic-bezier(0.2, 0.9, 0.3, 1.1);
  backdrop-filter: blur(14px);
}

@keyframes n3-img-tools-in {
  from { opacity: 0; transform: translateY(6px) scale(0.96); }
  to { opacity: 1; transform: translateY(0) scale(1); }
}

.n3-img-tools button {
  display: inline-flex;
  align-items: center;
  gap: 4px;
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

.n3-img-tools button:hover {
  background: rgba(255, 255, 255, 0.08);
}

.n3-img-tools button:disabled {
  opacity: 0.45;
  cursor: default;
}

.n3-img-agent {
  padding: 0 10px !important;
  font-weight: 600 !important;
}

.n3-img-agent-dot {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  background: conic-gradient(from 210deg, #22d3ee, #6366f1, #ec4899, #22d3ee);
  box-shadow: 0 0 10px rgba(99, 102, 241, 0.55);
}

.n3-img-sep {
  width: 1px;
  height: 18px;
  margin: 0 4px;
  background: rgba(220, 234, 240, 0.13);
}

.n3-img-icon {
  width: 30px;
  justify-content: center;
  padding: 0 !important;
}

.n3-img-more {
  position: relative;
}

.n3-img-more-menu {
  position: absolute;
  top: calc(100% + 7px);
  left: 0;
  z-index: 5;
  min-width: 128px;
  padding: 4px;
  border-radius: 9px;
  border: 1px solid rgba(220, 234, 240, 0.13);
  background: rgba(24, 30, 38, 0.98);
  box-shadow: 0 12px 28px rgba(0, 0, 0, 0.3);
  animation: n3-img-menu-in 140ms ease-out;
}

@keyframes n3-img-menu-in {
  from { opacity: 0; transform: translateY(-3px); }
  to { opacity: 1; transform: translateY(0); }
}

.n3-img-more-menu button {
  display: block;
  width: 100%;
  justify-content: flex-start;
  padding: 0 9px;
  text-align: left;
}

.n3-img-more-menu .is-danger {
  color: #fca5a5;
}
</style>
