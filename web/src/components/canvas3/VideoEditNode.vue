<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import { fireNode, type FlowNodeData } from '@/canvas3/adapter'
import { useUpstreamItems } from '@/canvas3/upstream'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { t } from '@/i18n'
import NodeSkeleton from './NodeSkeleton.vue'
import { mediaOf, useNum } from './nodeShared'

const props = defineProps<NodeProps<FlowNodeData>>()
const upstream = useUpstreamItems(props.id)
const sources = computed(() => upstream.value.filter((item) => item.dataType === 'VIDEO'))
const start = useNum(props, 'clipStart', 0)
const end = useNum(props, 'clipEnd', 0)
const preview = ref<HTMLVideoElement>()
const time = ref(0)
const length = ref(0)
const inputVideo = computed(() => mediaUrl(sources.value[0]?.url))
const result = computed(() => mediaOf(props, 'video'))
const locked = computed(() => props.data.canvasReadonly || ['queued', 'running', 'cancelling'].includes(props.data.runtime?.status ?? ''))
const canRender = computed(() => !locked.value && sources.value.length === 1 && inputVideo.value &&
  start.value >= 0 && end.value >= 0 && (!end.value || end.value - start.value >= 0.09999) &&
  (!length.value || (end.value <= length.value + 0.05 && (end.value || length.value) - start.value >= 0.09999)))
watch(inputVideo, () => { length.value = 0; time.value = 0 })

function changedTime(event: Event) {
  const video = event.target as HTMLVideoElement
  time.value = Number(video.currentTime.toFixed(3))
  if (Number.isFinite(video.duration)) length.value = video.duration
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="cn3-workflow-card nodrag nopan nowheel" @pointerdown.stop>
      <video v-if="inputVideo" :key="inputVideo" ref="preview" class="cn3-workflow-media" :src="inputVideo" controls playsinline preload="metadata" @loadedmetadata="changedTime" @timeupdate="changedTime" @seeked="changedTime" />
      <p v-else class="cn3-workflow-note">{{ t('连接一段已上传或生成的视频。') }}</p>
      <div class="cn3-workflow-row">
        <label>{{ t('入点（秒）') }}<input v-model.number="start" type="number" min="0" :max="length || undefined" step="0.01" :disabled="locked" /></label>
        <label>{{ t('出点（秒，0 为结尾）') }}<input v-model.number="end" type="number" min="0" :max="length || undefined" step="0.01" :disabled="locked" /></label>
      </div>
      <div class="cn3-workflow-row">
        <button type="button" :disabled="!preview || locked" @click="start = time">{{ t('设为入点') }}</button>
        <button type="button" :disabled="!preview || locked || time <= start" @click="end = time">{{ t('设为出点') }}</button>
        <button type="button" :disabled="!canRender" @click="fireNode(data, id, 'splitClip', start, time, end)">{{ t('从播放位置拆分') }}</button>
      </div>
      <p v-if="data.runtime?.error" class="cn3-workflow-error" role="alert">{{ data.runtime.error }}</p>
      <div class="cn3-workflow-row">
        <button type="button" class="cn3-workflow-primary" :disabled="!canRender" @click="fireNode(data, id, 'run')">{{ t('生成剪辑') }}</button>
        <button v-if="result" type="button" @click="fireNode(data, id, 'open', result)">{{ t('预览剪辑') }}</button>
        <a v-if="result" :href="mediaFallback(result)" download>{{ t('下载 MP4') }}</a>
      </div>
    </div>
  </NodeSkeleton>
</template>
