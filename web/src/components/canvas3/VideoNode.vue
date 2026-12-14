/**
 * 视频节点（对齐 Toonflow 的 videoNode）。
 *
 * 与图片节点同构，差别只有两点：
 *   - 播放器带 controls（视频必须能就地看一遍再决定要不要用）；
 *   - 支持「取末帧」当下一段的起点 —— 这是 Toonflow 里很实用的一手，
 *     用户接「视频 → 视频生成」时不必自己截帧。
 */
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { GraphNode, NodeProps } from '@vue-flow/core'
import { useVueFlow } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import PromptPanel from './PromptPanel.vue'
import VideoAudioMenu from './VideoAudioMenu.vue'
import { emitOutput, fitVideoNodeSize, mediaOf, mediaOutput, useNum, useStr } from './nodeShared'
import { useMediaUpload } from './useMediaUpload'
import { useFrameCapture } from './useFrameCapture'
import type { CameraMovementPreset } from './cameraMovements'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()

const flow = useVueFlow()
const prompt = useStr(props, 'prompt')
const model = useStr(props, 'model')
const resolution = useStr(props, 'resolution')
const duration = useNum(props, 'duration', 5)
const videoWidth = useNum(props, 'videoWidth', 0)
const videoHeight = useNum(props, 'videoHeight', 0)

const src = computed(() => mediaOf(props, 'video'))
const videoEl = ref<HTMLVideoElement | null>(null)
const { capturing: capturingFrame, capture: captureCurrentFrame } = useFrameCapture(
  props,
  videoEl,
  () => src.value,
  () => String(props.data.label || t('视频')),
)

const uploading = useMediaUpload('video', (url, mimeType, file) => {
  emitOutput(props, 'video', mediaOutput('VIDEO', url, mimeType))
  if (!props.data.label || props.data.label === '视频') props.data.label = file.name
  fireNode(props.data, props.id, 'dirty')
})

const incoming = computed(() => flow.edges.value.filter((e) => e.target === props.id).length)

/**
 * 自己上传的参考素材（`data.refs`）。
 *
 * 与生成节点的同名逻辑一致：这是「提示词里 @ 引用」用的素材，
 * 不是本节点自己的产物（产物在 data.videoUrl）。
 */
const refs = computed(() => (props.data.refs as unknown[] | undefined) || [])

function setRefs(next: unknown[]) {
  ;(props.data as Record<string, unknown>).refs = next
  fireNode(props.data, props.id, 'dirty')
}

const running = computed(() => {
  const s = props.data.runtime?.status
  return s === 'running' || s === 'queued'
})

const displayStyle = computed(() => {
  const fitted = fitVideoNodeSize(videoWidth.value, videoHeight.value)
  return { width: `${fitted.width}px`, height: `${fitted.height}px` }
})

watch(displayStyle, (style) => {
  const node = flow.findNode(props.id)
  if (!node || typeof node.style !== 'object' || !node.style) return
  const current = node.style as Record<string, unknown>
  if (current.width === style.width && current.height === style.height) return
  flow.updateNode(props.id, { style: { ...current, ...style } })
  flow.updateNodeInternals([props.id])
}, { immediate: true })

function onMeta(event: Event) {
  const video = event.target as HTMLVideoElement
  if (!video.videoWidth || !video.videoHeight) return
  ;(props.data as Record<string, unknown>).videoWidth = video.videoWidth
  ;(props.data as Record<string, unknown>).videoHeight = video.videoHeight
}

const movements = computed<CameraMovementPreset[]>(() => {
  const data = props.data as Record<string, unknown>
  const list = data.cameraMovements
  if (Array.isArray(list)) {
    return list.filter((item) => item && typeof item === 'object') as CameraMovementPreset[]
  }
  const single = data.cameraMovement as CameraMovementPreset | null | undefined
  return single ? [single] : []
})

function setMovements(next: CameraMovementPreset[]) {
  const data = props.data as Record<string, unknown>
  data.cameraMovements = next
  delete data.cameraMovement
  fireNode(props.data, props.id, 'dirty')
}

/**
 * 视频控件在底部，按在控件上要留给播放/进度条；按在画面中间时交给画布拖动节点。
 * 之前整个 video 都 stop，导致节点中间完全拖不动。
 */
function onVideoPointerDown(event: PointerEvent) {
  const el = event.currentTarget as HTMLElement | null
  if (!el) return
  const rect = el.getBoundingClientRect()
  if (event.clientY > rect.bottom - 48) event.stopPropagation()
}
</script>

<template>
  <NodeSkeleton v-bind="props" :style="displayStyle">
    <div
      class="n3-media"
      :class="{ 'is-empty': !src, 'is-busy': uploading.uploading }"
      @dragover.prevent
      @drop="uploading.onDrop"
    >
      <video v-if="src" ref="videoEl" :src="src" controls playsinline preload="metadata" @pointerdown="onVideoPointerDown" @loadedmetadata="onMeta" />
      <button v-else type="button" class="n3-drop" @click.stop="uploading.pick()">
        <span class="n3-drop-icon">⇪</span>
        <span>{{ t('上传视频，或从上游接一条') }}</span>
      </button>

      <div v-if="src" class="n3-media-bar nodrag">
        <button
          type="button"
          class="n3-frame-btn"
          :disabled="capturingFrame"
          :title="t('截取当前画面，在右侧生成图片节点')"
          @pointerdown.stop
          @click.stop="captureCurrentFrame()"
        >{{ capturingFrame ? '…' : t('截帧') }}</button>
        <button type="button" :title="t('替换视频')" @click.stop="uploading.pick()">⇄</button>
      </div>

      <div v-if="src" class="n3-media-audio">
        <VideoAudioMenu
          :src="src"
          :label="String(props.data.label || t('视频'))"
          :node-id="props.id"
          :data="props.data"
        />
      </div>

      <div v-if="uploading.uploading" class="n3-progress">
        <span :style="{ width: uploading.progress + '%' }" />
      </div>
    </div>

    <input :ref="uploading.setInput" type="file" :accept="uploading.accept" style="display: none" @change="uploading.onChange" />

    <template v-if="incoming" #bottom>
      <PromptPanel
        v-model="prompt"
        v-model:model="model"
        :refs="refs"
        :node-id="props.id"
        kind="video"
        mode-label="视频"
        :resolution="resolution"
        :duration="duration"
        :movements="movements"
        :running="running"
        @update:refs="setRefs"
        @update:movements="setMovements"
        @generate="fireNode(props.data, props.id, 'run')"
      />
    </template>
  </NodeSkeleton>
</template>

<style scoped>
.n3-media {
  position: relative;
  display: grid;
  place-items: center;
  overflow: hidden;
  height: 100%;
  min-height: 130px;
  border-radius: 7px;
}

.n3-media > video {
  position: absolute;
  inset: 0;
  display: block;
  width: 100%;
  height: 100%;
  max-height: 100%;
  border-radius: 7px;
  object-fit: contain;
  background: #000;
}

.n3-empty {
  border: 0;
  background: transparent;
}

.n3-drop {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  width: 100%;
  height: 100%;
  min-height: 120px;
  padding: 12px;
  border: 0;
  background: transparent;
  color: var(--cn-dim);
  font: inherit;
  font-size: 11.5px;
  cursor: pointer;
}

.n3-drop:hover {
  color: var(--cn-muted);
}

.n3-drop-icon {
  font-size: 18px;
}

.n3-media-bar {
  position: absolute;
  top: 6px;
  right: 6px;
  display: flex;
  gap: 3px;
  /* 截帧是主动作，不能只在悬停时才看得见。 */
  opacity: 0.92;
  transition: opacity 120ms ease;
}

.n3-media-audio {
  position: absolute;
  top: 6px;
  left: 6px;
  z-index: 2;
  opacity: 0.82;
  transition: opacity 120ms ease;
}

.n3-media:hover .n3-media-audio {
  opacity: 1;
}

.n3-media:hover .n3-media-bar {
  opacity: 1;
}

.n3-media-bar button {
  display: grid;
  place-items: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 1px solid var(--cn-pill-border);
  border-radius: 5px;
  background: var(--cn-pill);
  color: var(--cn-muted);
  font: inherit;
  font-size: 11px;
  cursor: pointer;
  backdrop-filter: blur(8px);
}

/* 「截帧」是文字按钮，比图标按钮宽一点；最小宽度仍保持 22px 与 ⇄ 对齐。 */
.n3-media-bar .n3-frame-btn {
  width: auto;
  min-width: 22px;
  padding: 0 6px;
  white-space: nowrap;
}

.n3-media-bar button:disabled {
  opacity: 0.55;
  cursor: default;
}

.n3-media-bar button:hover {
  color: var(--cn-text);
}

.n3-progress {
  position: absolute;
  right: 8px;
  bottom: 8px;
  left: 8px;
  height: 2px;
  overflow: hidden;
  border-radius: 2px;
  background: color-mix(in srgb, var(--cn-text) 14%, transparent);
}

.n3-progress > span {
  display: block;
  height: 100%;
  background: var(--cn-accent);
  transition: width 220ms ease;
}
</style>
