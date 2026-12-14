/**
 * 图片节点（对齐 Toonflow 的 imageNode）。
 *
 * 这是「素材 + 生成」的合并体：Toonflow 里图片节点既能上传/接图，
 * 也能就地做图生图（inpaint / 光照 / 多角度）。这里保留主干：
 *
 *   1. 空态：点上传或把上游图接进来；
 *   2. 有图：铺满卡片，点击看大图，右下角悬停出现「替换 / 下载」；
 *   3. 有上游图时，可以在提示词面板里写「怎么改」，生成一张新图。
 *
 * 图片节点的 `data.outputs.image` 是唯一的产物槽。上游接进来只「参考」，
 * 不会自动覆盖自己的产物 —— 覆盖会让用户以为自己的图被悄悄换掉了。
 */
<script setup lang="ts">
import { computed } from 'vue'
import type { GraphNode, NodeProps } from '@vue-flow/core'
import { useVueFlow } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import PromptPanel from './PromptPanel.vue'
import { emitOutput, mediaOf, mediaOutput, useImageNodeFit, useStr } from './nodeShared'
import { useMediaUpload } from './useMediaUpload'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()

const flow = useVueFlow()
const prompt = useStr(props, 'prompt')
const model = useStr(props, 'model')

const src = computed(() => mediaOf(props, 'image'))
const fitImage = useImageNodeFit(props.id)
const uploading = useMediaUpload('image', (url, mimeType, file) => {
  emitOutput(props, 'image', mediaOutput('IMAGE', url, mimeType))
  if (!props.data.label || props.data.label === '图片') props.data.label = file.name
  fireNode(props.data, props.id, 'dirty')
})

/** 上游接了几张图（决定提示词面板的角标与「能不能改图」）。 */
const incoming = computed(() => {
  const node = flow.findNode(props.id) as GraphNode | undefined
  if (!node) return 0
  return flow.edges.value.filter((e) => e.target === props.id).length
})

/**
 * 自己上传的参考素材（`data.refs`）。
 *
 * 图片节点本身就有「上传图片」按钮，那份是**产物**（node.data.imageUrl）。
 * 这里的 refs 是另一回事：提示词里 `@` 引用的素材，后端 `canvas.nodeRefs()`
 * 读同一个键。两者必须分开，否则改图时会被自己的产物绕住。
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

const open = () => {
  if (src.value) fireNode(props.data, props.id, 'open', src.value)
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div
      class="n3-media"
      :class="{ 'is-empty': !src, 'is-busy': uploading.uploading }"
      @dragover.prevent
      @drop="uploading.onDrop"
    >
      <img v-if="src" :src="src" alt="" draggable="false" @load="fitImage" @click.stop="open" />
      <button v-else type="button" class="n3-drop" @click.stop="uploading.pick()">
        <span class="n3-drop-icon">⇪</span>
        <span>{{ t('上传图片，或从上游接一张') }}</span>
      </button>

      <div v-if="src" class="n3-media-bar nodrag">
        <button type="button" :title="t('替换图片')" @click.stop="uploading.pick()">⇄</button>
        <button type="button" :title="t('看大图')" @click.stop="open">⤢</button>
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
        kind="image"
        mode-label="图片"
        :running="running"
        @update:refs="setRefs"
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
  min-height: 120px;
  border-radius: 7px;
}

.n3-media > img {
  position: absolute;
  inset: 0;
  display: block;
  width: 100%;
  height: 100%;
  max-height: 100%;
  border-radius: 7px;
  object-fit: contain;
  cursor: zoom-in;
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
  min-height: 110px;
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
  opacity: 0;
  transition: opacity 120ms ease;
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
