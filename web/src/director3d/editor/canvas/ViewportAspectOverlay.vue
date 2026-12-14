<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Grid3X3 } from 'lucide-vue-next'
import type { ViewportAspectRatio } from '../schema/viewportAspectRatio'
import {
  FRAME_TOP_PADDING,
  getViewportAspectFrameRect,
  type ViewportSafeAreaInsets,
} from './viewportAspectFrame'

const props = withDefaults(
  defineProps<{
    ratio: ViewportAspectRatio
    bottomPadding?: number
    showRuleOfThirds?: boolean
    onToggleRuleOfThirds?: (enabled: boolean) => void
    safeAreaInsets?: ViewportSafeAreaInsets
  }>(),
  { bottomPadding: FRAME_TOP_PADDING, showRuleOfThirds: false },
)

const overlayRef = ref<HTMLElement | null>(null)
const overlaySize = ref({ width: 0, height: 0 })
let resizeObserver: ResizeObserver | null = null
let frameId = 0
let timeoutId = 0

function updateSize() {
  const element = overlayRef.value
  if (!element) return
  const next = { width: element.clientWidth, height: element.clientHeight }
  if (next.width !== overlaySize.value.width || next.height !== overlaySize.value.height) {
    overlaySize.value = next
  }
  if ((next.width === 0 || next.height === 0) && timeoutId === 0) {
    timeoutId = window.setTimeout(() => {
      timeoutId = 0
      updateSize()
    }, 60)
  }
}

function scheduleUpdate() {
  cancelAnimationFrame(frameId)
  frameId = requestAnimationFrame(updateSize)
}

function setupObserver() {
  resizeObserver?.disconnect()
  resizeObserver = null
  const element = overlayRef.value
  if (!element) return
  updateSize()
  scheduleUpdate()
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(scheduleUpdate)
    resizeObserver.observe(element)
  }
}

onMounted(() => {
  window.addEventListener('resize', scheduleUpdate)
  setupObserver()
})

// ratio 为「自动」时组件不渲染根节点；切到固定比例后根节点才出现。
// 必须等 DOM 更新后再测量，否则会一直停在 0×0，遮罩把整个视口糊掉。
watch(
  () => props.ratio,
  async () => {
    await nextTick()
    setupObserver()
  },
)

onBeforeUnmount(() => {
  window.clearTimeout(timeoutId)
  cancelAnimationFrame(frameId)
  window.removeEventListener('resize', scheduleUpdate)
  resizeObserver?.disconnect()
})

const frameRect = computed(() =>
  getViewportAspectFrameRect(
    props.ratio,
    overlaySize.value.width,
    overlaySize.value.height,
    props.bottomPadding,
    props.safeAreaInsets,
  ),
)

const shellStyle = computed(() => {
  const rect = frameRect.value
  if (!rect) return null
  return {
    width: `${rect.width}px`,
    height: `${rect.height}px`,
    left: `${rect.left}px`,
    top: `${rect.top}px`,
  }
})

const maskStyle = computed(() => {
  const rect = frameRect.value
  if (!rect) return null
  return {
    '--viewport-aspect-frame-left': `${rect.left}px`,
    '--viewport-aspect-frame-top': `${rect.top}px`,
    '--viewport-aspect-frame-width': `${rect.width}px`,
    '--viewport-aspect-frame-height': `${rect.height}px`,
  }
})

const guideToggleLabel = computed(() =>
  props.showRuleOfThirds ? '关闭九宫格辅助线' : '开启九宫格辅助线',
)

function toggleGuides() {
  props.onToggleRuleOfThirds?.(!props.showRuleOfThirds)
}
</script>

<template>
  <div v-if="frameRect && shellStyle" ref="overlayRef" class="viewport-aspect-overlay">
    <div
      v-if="maskStyle"
      class="viewport-aspect-mask"
      aria-label="视口画幅遮罩"
      aria-hidden="true"
      :style="maskStyle"
    />
    <div
      class="viewport-aspect-frame-shell"
      aria-label="视口画幅框"
      :data-aspect-ratio="props.ratio"
      :style="shellStyle"
    >
      <button
        :aria-label="guideToggleLabel"
        :aria-pressed="props.showRuleOfThirds"
        class="viewport-aspect-guide-toggle"
        :class="{ 'is-active': props.showRuleOfThirds }"
        type="button"
        @click="toggleGuides"
      >
        <Grid3X3 aria-hidden="true" :size="15" :stroke-width="1.8" />
      </button>
      <div v-if="props.showRuleOfThirds" class="viewport-rule-of-thirds" aria-label="九宫格辅助线">
        <div aria-label="九宫格辅助线-竖线" aria-hidden="true" class="viewport-rule-of-thirds-line is-vertical is-one-third" />
        <div aria-label="九宫格辅助线-竖线" aria-hidden="true" class="viewport-rule-of-thirds-line is-vertical is-two-thirds" />
        <div aria-label="九宫格辅助线-横线" aria-hidden="true" class="viewport-rule-of-thirds-line is-horizontal is-one-third" />
        <div aria-label="九宫格辅助线-横线" aria-hidden="true" class="viewport-rule-of-thirds-line is-horizontal is-two-thirds" />
      </div>
    </div>
  </div>
</template>