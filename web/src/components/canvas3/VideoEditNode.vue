<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import { fireNode, type FlowNodeData } from '@/canvas3/adapter'
import { useUpstreamItems } from '@/canvas3/upstream'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { t } from '@/i18n'
import NodeSkeleton from './NodeSkeleton.vue'
import VideoComposeDialog, { type ComposeClip, type ComposeSource } from './VideoComposeDialog.vue'
import { mediaOf, useNum, useStr } from './nodeShared'

const props = defineProps<NodeProps<FlowNodeData>>()
const upstream = useUpstreamItems(props.id)
const clip = computed(() => props.type === 'remote-videoClipNode')
const sources = computed(() => upstream.value.filter((item) => item.dataType === 'VIDEO'))
const ordered = computed(() => {
  const byId = new Map(sources.value.map((item) => [item.source, item]))
  const items = []
  for (const id of props.data.joinOrder ?? []) {
    const item = byId.get(id)
    if (item) items.push(item)
    byId.delete(id)
  }
  return [...items, ...byId.values()]
})
const transition = useStr(props, 'joinTransition')
const overlap = useNum(props, 'joinOverlap', 0.5)
const start = useNum(props, 'clipStart', 0)
const end = useNum(props, 'clipEnd', 0)
const preview = ref<HTMLVideoElement>()
const time = ref(0)
const sourceLength = ref(0)
const effectiveEnd = computed(() => end.value || sourceLength.value)
const inputVideo = computed(() => mediaUrl(ordered.value[0]?.url))
const result = computed(() => mediaOf(props, 'video'))
const running = computed(() => ['queued', 'running', 'cancelling'].includes(props.data.runtime?.status ?? ''))
const locked = computed(() => running.value || props.data.canvasReadonly)
const validRange = computed(() => start.value >= 0 && end.value >= 0 &&
  (end.value === 0 || end.value - start.value >= 0.09999) && (!sourceLength.value || (end.value <= sourceLength.value + 0.05 && effectiveEnd.value - start.value >= 0.09999)))
const canRender = computed(() => {
  if (locked.value || !ordered.value.length || ordered.value.some((item) => !item.url)) return false
  if (clip.value) return ordered.value.length === 1 && validRange.value
  return ordered.value.length <= 40
})

const composeOpen = ref(false)
const composeSources = computed<ComposeSource[]>(() =>
  ordered.value.filter((item) => item.url).map((item) => ({ id: item.source, label: item.label, url: item.url })),
)
const composeOrder = computed(() => ordered.value.map((item) => item.source))
const composeClips = computed<ComposeClip[]>(() => {
  const raw = props.data.joinClips
  if (!Array.isArray(raw)) return []
  return raw
    .map((item) => ({
      source: String(item.source ?? ''),
      start: Number(item.start) || 0,
      end: Number(item.end) || 0,
      speed: Number(item.speed) || 1,
      volume: item.volume === undefined ? 1 : Number(item.volume),
    }))
    .filter((item) => item.source)
})

/** Keep the saved order in sync with the currently connected videos. */
watch(ordered, (items) => {
  const ids = items.map((item) => item.source)
  const saved = (props.data.joinOrder ?? []).filter((id) => ids.includes(id))
  if (saved.length !== ids.length || saved.some((id, index) => id !== ids[index])) {
    props.data.joinOrder = ids
  }
}, { immediate: true })

watch(inputVideo, () => { sourceLength.value = 0; time.value = 0 })

function changedTime(event: Event) {
  const video = event.target as HTMLVideoElement
  time.value = Number(video.currentTime.toFixed(3))
  if (Number.isFinite(video.duration)) sourceLength.value = video.duration
}

function applyCompose(payload: { order: string[]; transition: string; overlap: number; clips: ComposeClip[] }) {
  const data = props.data as FlowNodeData & Record<string, unknown>
  data.joinOrder = payload.order
  data.joinTransition = payload.transition
  data.joinOverlap = payload.overlap
  data.joinClips = payload.clips
  fireNode(props.data, props.id, 'dirty')
}

function runCompose() {
  fireNode(props.data, props.id, 'run')
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="cn3-workflow-card nodrag nopan nowheel" @pointerdown.stop>
      <template v-if="clip">
        <video v-if="inputVideo" :key="inputVideo" ref="preview" class="cn3-workflow-media" :src="inputVideo" controls playsinline preload="metadata" @loadedmetadata="changedTime" @timeupdate="changedTime" @seeked="changedTime" />
        <p v-else class="cn3-workflow-note">{{ t('连接一段已上传或生成的视频。') }}</p>
        <div class="cn3-workflow-row">
          <label>{{ t('入点（秒）') }}<input v-model.number="start" type="number" min="0" :max="sourceLength || undefined" step="0.01" :disabled="locked" /></label>
          <label>{{ t('出点（秒，0 为结尾）') }}<input v-model.number="end" type="number" min="0" :max="sourceLength || undefined" step="0.01" :disabled="locked" /></label>
        </div>
        <div class="cn3-workflow-row">
          <button type="button" :disabled="!preview || locked" @click="start = time">{{ t('设为入点') }}</button>
          <button type="button" :disabled="!preview || locked || time <= start" @click="end = time">{{ t('设为出点') }}</button>
          <button type="button" :disabled="!canRender || locked" @click="fireNode(data, id, 'splitClip', start, time, end)">{{ t('从播放位置拆分') }}</button>
        </div>
        <p v-if="data.runtime?.error" class="cn3-workflow-error" role="alert">{{ data.runtime.error }}</p>
        <div class="cn3-workflow-row">
          <button type="button" class="cn3-workflow-primary" :disabled="!canRender" @click="fireNode(data, id, 'run')">{{ t('生成剪辑') }}</button>
          <button v-if="result" type="button" @click="fireNode(data, id, 'open', result)">{{ t('预览剪辑') }}</button>
          <a v-if="result" :href="mediaFallback(result)" download>{{ t('下载 MP4') }}</a>
        </div>
      </template>

      <template v-else>
        <div class="cn3-compose-preview">
          <video v-if="result" :src="mediaUrl(result)" controls playsinline preload="metadata" @pointerdown.stop />
          <div v-else class="cn3-compose-empty">
            <span>▣</span>
            <span>{{ ordered.length ? t('打开合成，把片段排成一条片子') : t('连接视频后开始合成') }}</span>
          </div>
        </div>
        <div class="cn3-compose-meta">
          <span>{{ ordered.length }} {{ t('段') }}</span>
          <span v-if="transition">{{ transition === 'fade' ? t('叠化') : transition === 'wipeleft' ? t('左擦除') : t('硬切') }}</span>
        </div>
        <div class="cn3-workflow-row">
          <button type="button" :disabled="!ordered.length || locked" @click="composeOpen = true">{{ t('打开合成') }}</button>
          <button type="button" class="cn3-workflow-primary" :disabled="!canRender" @click="fireNode(data, id, 'run')">{{ t('合成视频') }}</button>
          <a v-if="result" :href="mediaFallback(result)" download>{{ t('下载 MP4') }}</a>
        </div>
        <p v-if="data.runtime?.error" class="cn3-workflow-error" role="alert">{{ data.runtime.error }}</p>

        <VideoComposeDialog
          :open="composeOpen"
          :sources="composeSources"
          :order="composeOrder"
          :transition="transition"
          :overlap="overlap"
          :clips="composeClips"
          :running="running"
          :can-run="canRender"
          @close="composeOpen = false"
          @update="applyCompose"
          @run="runCompose"
        />
      </template>
    </div>
  </NodeSkeleton>
</template>

<style scoped>
.cn3-compose-preview {
  display: flex;
  flex: 1;
  min-height: 0;
  align-items: stretch;
  justify-content: center;
  overflow: hidden;
  border-radius: 12px;
  background: #0b0c10;
}

.cn3-compose-preview > video {
  width: 100%;
  height: 100%;
  max-height: 240px;
  object-fit: contain;
}

.cn3-compose-empty {
  display: flex;
  flex: 1;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  color: var(--cn-dim);
  font-size: 11.5px;
}

.cn3-compose-empty > span:first-child {
  font-size: 28px;
  opacity: 0.45;
}

.cn3-compose-meta {
  display: flex;
  flex: none;
  align-items: center;
  gap: 10px;
  color: var(--cn-muted);
  font-size: 10.5px;
  font-variant-numeric: tabular-nums;
}
</style>
