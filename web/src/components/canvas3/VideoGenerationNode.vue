/**
 * 视频生成节点（对齐 Toonflow 的 videoGenerationNode）。
 *
 * 上游可以接图片（首帧）、视频（延长/参考）、音频（配乐）、文本（提示词），
 * 产物是自己的 video 口。
 *
 * 参数区按 Toonflow 的三段式：时长 / 分辨率 / 比例。
 * 三者的可选值不是写死的 —— 时长上限由模型决定（Seedance 2.5 到 30 秒，
 * MiniMax H3 只有 15 秒），所以时长区间跟着当前模型走。
 * 写死 4/8/12 会让用户选了一个模型不支持的时长，提交时才被服务商打回。
 */
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import { useVueFlow } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import PromptPanel from './PromptPanel.vue'
import VideoAudioMenu from './VideoAudioMenu.vue'
import { fitVideoNodeSize, mediaOf, useNum, useStr, type VideoConfig } from './nodeShared'
import { useFrameCapture } from './useFrameCapture'
import type { CameraMovementPreset } from './cameraMovements'
import { availableVideoResolutions, canvasVideoModel, defaultVideoResolution } from '@/config/studio'
import { videoDurationBounds } from '@/utils/shot-core'
import { videoPromptDuration } from '@/canvas3/videoPromptDuration'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()
const flow = useVueFlow()

const prompt = useStr(props, 'prompt')
const model = useStr(props, 'model')
const resolution = useStr(props, 'resolution')
const manualDuration = useNum(props, 'duration', 5)
const promptDuration = computed(() => videoPromptDuration(prompt.value))
const duration = computed(() => promptDuration.value ?? manualDuration.value)
const storedVideoMode = useStr(props, 'videoMode')

/** 旧节点可能将比例保存在 aspect 中。选择 Auto 时保存空字符串。 */
const ratio = computed({
  get: () => String(props.data.ratio ?? props.data.aspect ?? ''),
  set: (value: string) => {
    props.data.aspect = value
    props.data.ratio = value
    fireNode(props.data, props.id, 'dirty')
  },
})

/** 视频设置浮层里的音频 / 数量 / 合规校验（落节点 data）。 */
const generateAudio = computed({
  get: () => (props.data as Record<string, unknown>).generateAudio !== false,
  set: (value: boolean) => {
    ;(props.data as Record<string, unknown>).generateAudio = value
    fireNode(props.data, props.id, 'dirty')
  },
})

/** 已有首尾帧设置继续生效，旧版自动模式打开后默认使用参考图。 */
const videoConfig = computed<VideoConfig>(() => {
  const data = props.data as Record<string, unknown>
  const list = (value: unknown) =>
    Array.isArray(value) ? value.map((item) => String(item || '').trim()).filter(Boolean) : []
  return {
    mode: storedVideoMode.value === 'frames' ? 'frames' : 'reference',
    firstFrame: String(data.firstFrame || ''),
    lastFrame: String(data.lastFrame || ''),
    referenceImages: list(data.referenceImages),
    referenceVideos: list(data.referenceVideos),
    referenceAudios: list(data.referenceAudios),
  }
})

function setVideoConfig(next: VideoConfig) {
  const data = props.data as Record<string, unknown>
  data.videoMode = next.mode
  data.firstFrame = next.firstFrame
  data.lastFrame = next.lastFrame
  data.referenceImages = next.referenceImages
  data.referenceVideos = next.referenceVideos
  data.referenceAudios = next.referenceAudios
  fireNode(props.data, props.id, 'dirty')
}

/**
 * 自己上传的参考素材（`data.refs`）。
 *
 * 和后端 `canvas.nodeRefs()` 读同一个键 —— 用户在提示词里 @ 的名字靠它匹配，
 * 后端按正文出现顺序绑定参考图编号。
 *
 * 数组里每项是 `{ name, url, kind }`，kind 只取 image / video。
 */
const refs = computed(() => (props.data.refs as unknown[] | undefined) || [])

function setRefs(next: unknown[]) {
  ;(props.data as Record<string, unknown>).refs = next
  fireNode(props.data, props.id, 'dirty')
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

const src = computed(() => mediaOf(props, 'video'))
const videoEl = ref<HTMLVideoElement | null>(null)
const { capturing: capturingFrame, capture: captureCurrentFrame } = useFrameCapture(
  props,
  videoEl,
  () => src.value,
  () => String(props.data.label || t('视频')),
)

const running = computed(() => {
  const s = props.data.runtime?.status
  return s === 'running' || s === 'queued'
})

/** 用节点自己的模型；没选就按站点默认模型算可选范围。 */
const modelId = computed(() => model.value.trim() || canvasVideoModel.value)

const bounds = computed(() => videoDurationBounds(modelId.value))
const resolutions = computed(() => availableVideoResolutions(modelId.value, 'canvas'))

const currentResolution = computed(() => {
  const selected = resolution.value.trim().toLowerCase()
  if (resolutions.value.includes(selected)) return selected
  const fallback = defaultVideoResolution(modelId.value, 'canvas')
  return resolutions.value.includes(fallback) ? fallback : resolutions.value[0] || ''
})

watch(resolutions, (allowed) => {
  if (allowed.length && resolution.value && !allowed.includes(resolution.value.trim().toLowerCase())) {
    resolution.value = ''
  }
}, { immediate: true })

/** 有产物按真实宽高，否则按用户选择的比例；节点宽度与参考节点一致为 320px。 */
const videoWidth = useNum(props, 'videoWidth', 0)
const videoHeight = useNum(props, 'videoHeight', 0)
const displayStyle = computed(() => {
	const fitted = fitVideoNodeSize(videoWidth.value, videoHeight.value, ratio.value)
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

const failed = computed(() => props.data.runtime?.status === 'failed')
const errorText = computed(() => String(props.data.runtime?.error || ''))

function onMeta(event: Event) {
  const el = event.target as HTMLVideoElement
  if (!el.videoWidth) return
  // 存进 data 只是为了让下次打开时宽高还是对的，不算业务改动，不标脏。
  ;(props.data as Record<string, unknown>).videoWidth = el.videoWidth
  ;(props.data as Record<string, unknown>).videoHeight = el.videoHeight
}

const generate = () => {
  if (!currentResolution.value) return
  if (storedVideoMode.value !== videoConfig.value.mode) storedVideoMode.value = videoConfig.value.mode
  if (resolution.value !== currentResolution.value) resolution.value = currentResolution.value
  fireNode(props.data, props.id, 'run')
}

/** 播放器控件在底部，按画面中间时允许拖动节点。 */
function onVideoPointerDown(event: PointerEvent) {
  const el = event.currentTarget as HTMLElement | null
  if (!el) return
  const rect = el.getBoundingClientRect()
  if (event.clientY > rect.bottom - 48) event.stopPropagation()
}
</script>

<template>
  <NodeSkeleton v-bind="props" :style="displayStyle">
    <div class="n3-vid">
      <div class="n3-vid-media" :class="{ 'is-empty': !src }">
        <video
          v-if="src"
          ref="videoEl"
          :src="src"
          controls
          playsinline
          preload="metadata"
          @pointerdown="onVideoPointerDown"
          @loadedmetadata="onMeta"
        />
        <div v-else class="n3-vid-empty">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path
              d="M4 6h11v12H4zM15 10l5-3v10l-5-3z"
              fill="none"
              stroke="currentColor"
              stroke-width="1.2"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
          <span>{{ failed && errorText ? errorText : t('生成后这里播放视频') }}</span>
        </div>

        <div v-if="src" class="n3-vid-audio">
          <VideoAudioMenu
            :src="src"
            :label="String(props.data.label || t('视频'))"
            :node-id="props.id"
            :data="props.data"
          />
        </div>

        <div v-if="src" class="n3-vid-bar nodrag">
          <button
            type="button"
            class="n3-vid-frame"
            :disabled="capturingFrame"
            :title="t('截取当前画面，在右侧生成图片节点')"
            @pointerdown.stop
            @click.stop="captureCurrentFrame()"
          >{{ capturingFrame ? '…' : t('截帧') }}</button>
        </div>
      </div>

      </div>

    <template #bottom>
      <PromptPanel
        v-model="prompt"
        v-model:model="model"
        :refs="refs"
        :node-id="props.id"
        kind="video"
        optimize-kind="video"
        :ratio="ratio"
        :resolution="currentResolution"
        :duration="duration"
        :duration-from-prompt="promptDuration !== undefined"
        :resolutions="resolutions"
        :duration-min="bounds.min"
        :duration-max="bounds.max"
        :audio="generateAudio"
        :video-config="videoConfig"
        :movements="movements"
        :running="running"
        @update:refs="setRefs"
        @update:movements="setMovements"
        @update:ratio="ratio = $event"
        @update:resolution="resolution = $event"
        @update:duration="manualDuration = $event"
        @update:audio="generateAudio = $event"
        @update:video-config="setVideoConfig"
        @generate="generate"
      />
    </template>
  </NodeSkeleton>
</template>

<style scoped>
.n3-vid {
  display: flex;
  flex-direction: column;
  gap: 6px;
  height: 100%;
}

.n3-vid-media {
  position: relative;
  display: grid;
  flex: 1;
  place-items: center;
  overflow: hidden;
  min-height: 120px;
  border-radius: 12px;
}

.n3-vid-audio {
  position: absolute;
  top: 6px;
  left: 6px;
  z-index: 2;
  opacity: 0.82;
  transition: opacity 120ms ease;
}

/* 截帧：放在右上角，与左侧音轨菜单分开，避免两个浮层叠在一起。 */
.n3-vid-bar {
  position: absolute;
  top: 6px;
  right: 6px;
  z-index: 2;
  display: flex;
  gap: 3px;
  opacity: 0.92;
  transition: opacity 120ms ease;
}

.n3-vid-media:hover .n3-vid-bar {
  opacity: 1;
}

.n3-vid-frame {
  display: grid;
  place-items: center;
  min-width: 22px;
  height: 22px;
  padding: 0 6px;
  border: 1px solid var(--cn-pill-border);
  border-radius: 5px;
  background: var(--cn-pill);
  color: var(--cn-muted);
  font: inherit;
  font-size: 11px;
  white-space: nowrap;
  cursor: pointer;
  backdrop-filter: blur(8px);
}

.n3-vid-frame:hover {
  color: var(--cn-text);
}

.n3-vid-frame:disabled {
  opacity: 0.55;
  cursor: default;
}

.n3-vid-media:hover .n3-vid-audio {
  opacity: 1;
}

.n3-vid-media.is-empty {
  border: 0;
  background: transparent;
}

.n3-vid-media > video {
  position: absolute;
  inset: 0;
  display: block;
  width: 100%;
  height: 100%;
  border-radius: 7px;
  background: #000;
  object-fit: contain;
}

.n3-vid-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 12px;
  color: var(--cn-dim);
  font-size: 11.5px;
  text-align: center;
}

.n3-vid-empty svg {
  width: 44px;
  height: 44px;
  opacity: 0.5;
}

.n3-vid-params {
  display: flex;
  flex-shrink: 0;
  gap: 4px;
}

.n3-vid-params label {
  display: flex;
  flex: 1;
  align-items: center;
  gap: 4px;
  min-width: 0;
  padding: 2px 4px;
  border-radius: 5px;
  background: color-mix(in srgb, var(--cn-text) 4%, transparent);
}

.n3-vid-params span {
  flex: none;
  color: var(--cn-dim);
  font-size: 10.5px;
}

.n3-vid-params select {
  flex: 1;
  min-width: 0;
  height: 20px;
  padding: 0;
  border: 0;
  outline: none;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 10.5px;
  cursor: pointer;
}

/* 参考视频接管提示：低调但看得见，不能做成警告色（这是正常行为，不是错误） */
.n3-vid-hint {
  flex-shrink: 0;
  margin: 0;
  padding: 3px 6px;
  border-radius: 5px;
  background: color-mix(in srgb, var(--cn-accent, #4f8cff) 10%, transparent);
  color: var(--cn-muted);
  font-size: 10px;
  line-height: 1.45;
}
</style>
