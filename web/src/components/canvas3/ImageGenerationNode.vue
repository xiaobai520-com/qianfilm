/**
 * 图片生成节点（对齐 Toonflow 的 imageGenerationNode）。
 *
 * 与「图片节点」的区别：这个节点**只能生成**，不能上传。
 * 它的上游是文本（提示词/剧本）和图片（参考图/改图），产物自己往外给。
 *
 * 参数区复刻 Toonflow 的常用几项：尺寸档位、比例、模型。
 * 尺寸与比例同时存在的理由：有些模型只认 size（1024x1024），
 * 有些只认 ratio（16:9）—— 两个都留着，用户选哪个由模型决定用哪个。
 */
<script setup lang="ts">
import { computed, watch } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import PromptPanel from './PromptPanel.vue'
import { mediaOf, useImageNodeFit, useStr } from './nodeShared'
import { canvasImageModel, imageQualityOptions } from '@/config/studio'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()

const prompt = useStr(props, 'prompt')
const model = useStr(props, 'model')
const selectedModel = computed(() => model.value.trim() || canvasImageModel.value)
const qualities = computed(() => imageQualityOptions.value?.[selectedModel.value])
const quality = computed(() => {
  const saved = String(props.data.quality ?? '').trim().toLowerCase()
  return qualities.value?.values.find((value) => value.toLowerCase() === saved) || ''
})
const size = computed(() => String(props.data.size ?? '').trim().toLowerCase().replace('×', 'x'))
const ratio = computed(() => {
  const saved = String(props.data.ratio ?? props.data.aspect ?? '').trim()
  return sizeMatchesRatio(size.value, saved) ? saved : ''
})

function sizeMatchesRatio(pixels: string, aspect: string): boolean {
  if (!pixels || !aspect) return true
  const [width, height] = pixels.split('x').map(Number)
  const [ratioWidth, ratioHeight] = aspect.split(':').map(Number)
  return width * ratioHeight === height * ratioWidth
}

function setRatio(value: string) {
  props.data.ratio = value
  if (!sizeMatchesRatio(size.value, value)) props.data.size = ''
  fireNode(props.data, props.id, 'dirty')
}

function setSize(value: string) {
  props.data.ratio = sizeMatchesRatio(value, ratio.value) ? ratio.value : ''
  props.data.size = value
  if (value && qualities.value?.parameter === 'size') props.data.quality = ''
  fireNode(props.data, props.id, 'dirty')
}

function setQuality(value: string) {
  props.data.quality = value
  if (value && qualities.value?.parameter === 'size') props.data.size = ''
  fireNode(props.data, props.id, 'dirty')
}

watch([imageQualityOptions, selectedModel], () => {
  if (imageQualityOptions.value && selectedModel.value && props.data.quality && !quality.value) setQuality('')
}, { immediate: true })

const src = computed(() => mediaOf(props, 'image'))
const fitImage = useImageNodeFit(props.id)

/**
 * 自己上传的参考素材（`data.refs`）。
 *
 * 与视频生成节点同一套结构 —— 后端 `canvas.nodeRefs()` 对 image / imageEdit
 * 也走同一段 `@` 排序逻辑（ResolveRun 里那个 `node.Kind == "image"` 分支），
 * 所以图片节点也该给这个入口，否则用户在图片节点里打 @ 什么都不会发生。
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

const SIZES = [
  ['', '自动'],
  ['1024x1024', '1024²'],
  ['1280x720', '1280×720'],
  ['720x1280', '720×1280'],
  ['1536x1024', '1536×1024'],
  ['1024x1536', '1024×1536'],
] as const
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="n3-gen">
      <div class="n3-gen-media" :class="{ 'is-empty': !src }">
        <img
          v-if="src"
          :src="src"
          alt=""
          draggable="false"
          @load="fitImage"
          @click.stop="fireNode(props.data, props.id, 'open', src)"
        />
        <div v-else class="n3-gen-empty">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path
              d="M4 5h16v14H4zM4 15l4-4 4 4 3-3 5 5M9 9a1.5 1.5 0 1 0 0-3 1.5 1.5 0 0 0 0 3z"
              fill="none"
              stroke="currentColor"
              stroke-width="1.2"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
          <span>{{ t('生成后这里显示图片') }}</span>
        </div>
      </div>

      </div>

    <template #bottom>
      <PromptPanel
        v-model="prompt"
        v-model:model="model"
        :refs="refs"
        :node-id="props.id"
        kind="image"
        optimize-kind="image"
        mode-label="文生图"
        :ratio="ratio"
        :size="size"
        :sizes="SIZES"
        :quality="quality"
        :qualities="qualities?.values"
        :running="running"
        @update:refs="setRefs"
        @update:ratio="setRatio"
        @update:size="setSize"
        @update:quality="setQuality"
        @generate="fireNode(props.data, props.id, 'run')"
      />
    </template>
  </NodeSkeleton>
</template>

<style scoped>
.n3-gen {
  display: flex;
  flex-direction: column;
  gap: 6px;
  height: 100%;
}

.n3-gen-media {
  position: relative;
  display: grid;
  flex: 1;
  place-items: center;
  overflow: hidden;
  min-height: 120px;
  border-radius: 12px;
}

.n3-gen-media.is-empty {
  border: 0;
  background: transparent;
}

.n3-gen-media > img {
  position: absolute;
  inset: 0;
  display: block;
  width: 100%;
  height: 100%;
  border-radius: 7px;
  object-fit: contain;
  cursor: zoom-in;
}

.n3-gen-hint {
  padding: 12px;
  color: var(--cn-dim);
  font-size: 11.5px;
  text-align: center;
}

.n3-gen-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  padding: 16px;
  color: var(--cn-dim);
  font-size: 12px;
  text-align: center;
}

.n3-gen-empty svg {
  width: 44px;
  height: 44px;
  opacity: 0.5;
}

</style>
