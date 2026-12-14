<script setup lang="ts">
import { computed } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import { fireNode, type FlowNodeData } from '@/canvas3/adapter'
import { useUpstreamMedia } from '@/canvas3/upstream'
import { mediaUrl } from '@/utils/media'
import { t } from '@/i18n'
import NodeSkeleton from './NodeSkeleton.vue'
import { emitOutput, mediaOf, mediaOutput, useStr } from './nodeShared'
import { useMediaUpload } from './useMediaUpload'

const props = defineProps<NodeProps<FlowNodeData>>()
const notes = useStr(props, 'styleNotes')
const upstream = useUpstreamMedia(props, 'in', ['IMAGE'])
const ownImage = computed(() => mediaOf(props, 'image'))
const image = computed(() => ownImage.value || mediaUrl(upstream.value?.url))
const upload = useMediaUpload('image', (url, mime) => emitOutput(props, 'image', mediaOutput('IMAGE', url, mime)))

function updateNotes(event: Event) {
  const value = (event.target as HTMLTextAreaElement).value
  notes.value = value
  const text = value.trim() ? `风格参考（色彩、光线、材质与画风）：${value.trim()}` : ''
  emitOutput(props, 'text', { dataType: 'STRING', value: text })
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="cn3-workflow-card nodrag nopan nowheel" @pointerdown.stop>
      <img v-if="image" class="cn3-workflow-media" :src="image" :alt="t('风格参考图')" @click="fireNode(data, id, 'open', image)" />
      <label>{{ t('风格说明') }}
        <textarea :value="notes" :readonly="data.canvasReadonly" rows="3" maxlength="1200" :placeholder="t('描述色彩、光线、材质和画风')" @input="updateNotes" />
      </label>
      <div v-if="!data.canvasReadonly" class="cn3-workflow-row">
        <button type="button" :disabled="upload.uploading.value" @click="upload.pick">{{ t(upload.uploading.value ? '上传中…' : '上传风格图') }}</button>
        <button v-if="ownImage" type="button" @click="emitOutput(props, 'image', undefined)">{{ t('移除上传的风格图') }}</button>
      </div>
      <input :ref="upload.setInput" hidden type="file" :accept="upload.accept" @change="upload.onChange" />
    </div>
  </NodeSkeleton>
</template>
