<script setup lang="ts">
import { computed } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import { fireNode, type FlowNodeData } from '@/canvas3/adapter'
import { useUpstreamItems } from '@/canvas3/upstream'
import { mediaUrl } from '@/utils/media'
import { t } from '@/i18n'
import NodeSkeleton from './NodeSkeleton.vue'

const props = defineProps<NodeProps<FlowNodeData>>()
const upstream = useUpstreamItems(props.id)
const videos = computed(() => upstream.value.filter((item) => item.dataType === 'VIDEO'))
const selected = computed(() => videos.value.find((item) => item.source === props.data.selectedVideoSource) ?? videos.value[0])

function choose(event: Event) {
  props.data.selectedVideoSource = (event.target as HTMLSelectElement).value
  fireNode(props.data, props.id, 'dirty')
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="cn3-workflow-card nodrag nopan nowheel" @pointerdown.stop>
      <label v-if="videos.length">{{ t('输出到下游') }}
        <select :value="selected?.source" :disabled="data.canvasReadonly" @change="choose">
          <option v-for="(video, i) in videos" :key="video.edgeId" :value="video.source">
            {{ i + 1 }}. {{ video.label }}{{ video.url ? '' : ` · ${t('待生成')}` }}
          </option>
        </select>
      </label>
      <video v-if="selected?.url" class="cn3-workflow-media" :src="mediaUrl(selected.url)" controls playsinline preload="metadata" />
      <p v-else class="cn3-workflow-note">{{ t(videos.length ? '所选来源的视频尚未就绪。' : '连接多个视频节点，选择其中一路作为输出。') }}</p>
    </div>
  </NodeSkeleton>
</template>
