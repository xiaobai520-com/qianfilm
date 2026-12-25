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
import { computed, ref, watch } from 'vue'
import type { GraphNode, NodeProps } from '@vue-flow/core'
import { useVueFlow } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import PromptPanel from './PromptPanel.vue'
import ImageNodeToolbar from './ImageNodeToolbar.vue'
import ImageAnnotations from './ImageAnnotations.vue'
import ImageElementToolbar from './ImageElementToolbar.vue'
import { useImageElementEditor } from './useImageElementEditor'
import { emitOutput, mediaOf, mediaOutput, useImageNodeFit, useStr } from './nodeShared'
import { useMediaUpload } from './useMediaUpload'
import { t } from '@/i18n'
import { downloadImageFile } from '@/utils/media'
import { toast } from '@/composables/toast'
import ImageAngleEditor from './ImageAngleEditor.vue'
import type { ImageAngleRequest } from '@/canvas3/imageAngles'

const props = defineProps<NodeProps<FlowNodeData>>()

const flow = useVueFlow()
const prompt = useStr(props, 'prompt')
const model = useStr(props, 'model')

const src = computed(() => mediaOf(props, 'image'))
const imageEl = ref<HTMLImageElement>()
const annotating = ref(false)
watch(src, () => { annotating.value = false })
watch(() => props.selected, (selected) => { if (!selected) annotating.value = false })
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

/** 单击只选中节点、显示顶部工具条；看大图交给双击和工具条按钮。 */
function selectNode() {
  const node = flow.findNode(props.id)
  if (node) flow.addSelectedNodes([node])
}

const editor = useImageElementEditor()
const editPrompt = ref('')
const editPromptOpen = ref(false)
const submittingEdit = ref(false)
const angleAnchor = ref<HTMLElement>()
const angleSource = ref('')

function openAngles(anchor: HTMLElement) {
  annotating.value = false
  angleAnchor.value = anchor
  angleSource.value = angleSource.value ? '' : src.value
}
async function generateAngle(request: ImageAngleRequest) {
  if (!props.data.emit?.angleImage) throw new Error('多角度编辑器尚未就绪')
  return props.data.emit.angleImage(props.id, request)
}

function openElements() {
  if (!src.value) return
  annotating.value = false
  editPromptOpen.value = false
  editPrompt.value = ''
  editor.open()
}

function closeElements() {
  if (submittingEdit.value) return
  editPromptOpen.value = false
  editor.close()
}

async function modifySelection() {
  if (!src.value || !editor.hasSelection.value || submittingEdit.value || props.data.canvasReadonly) return
  const detail = editPrompt.value.trim()
  const area = editor.selectionSummary()
  const editInstruction = `只修改这张图中${area}的内容${detail ? '：' + detail : ''}。选区以外的画面、人物、构图、光线和风格保持完全不变。`
  submittingEdit.value = true
  try {
    if (await props.data.emit?.editImage(props.id, editInstruction)) {
      editPromptOpen.value = false
      editor.close()
    }
  } finally {
    submittingEdit.value = false
  }
}

async function downloadImage() {
  if (!src.value) return
  try {
    await downloadImageFile(src.value, String(props.data.label || 'image'))
  } catch {
    toast(t('图片下载失败，请稍后重试'), true)
  }
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <template #top>
      <template v-if="props.selected && src">
        <ImageElementToolbar
          v-if="editor.editing.value"
          :tool="editor.tool.value"
          :can-undo="editor.hasSelection.value"
          :brush-size="editor.brushSize.value"
          @close="closeElements"
          @tool="editor.setTool"
          @undo="editor.undo"
          @brush-size="editor.brushSize.value = $event"
        />
        <ImageNodeToolbar
          v-else
          :running="running"
          :angles-open="!!angleSource"
          :annotations-open="annotating"
          :readonly="data.canvasReadonly"
          @agent="fireNode(props.data, props.id, 'agent')"
          @elements="openElements"
          @angles="openAngles"
          @annotate="annotating = !annotating"
          @grid="fireNode(props.data, props.id, 'splitImage', src)"
          @download="downloadImage"
          @expand="open"
          @duplicate="fireNode(props.data, props.id, 'duplicate')"
          @remove="fireNode(props.data, props.id, 'remove')"
        />
      </template>
    </template>

    <div
      class="n3-media"
      :class="{ 'is-empty': !src, 'is-busy': uploading.uploading, 'is-element-editing': editor.editing.value }"
      @dragover.prevent
      @drop="uploading.onDrop"
    >
      <img v-if="src" ref="imageEl" :src="src" alt="" draggable="false" @load="fitImage" @click="selectNode" @dblclick.stop="open" />
      <ImageAnnotations v-if="src" v-model="data.imageAnnotations" :src="src" :image="imageEl"
        :active="annotating && !running && !data.canvasReadonly" :hidden="editor.editing.value"
        @update:model-value="fireNode(data, props.id, 'dirty')" />

      <div
        v-if="src && editor.editing.value"
        class="n3-element-layer nodrag"
        @pointerdown.stop="editor.pointerDown($event, $event.currentTarget as HTMLElement)"
        @pointermove.stop="editor.pointerMove($event, $event.currentTarget as HTMLElement)"
        @pointerup.stop="editor.pointerUp()"
        @pointercancel.stop="editor.pointerUp()"
      >
        <svg class="n3-element-svg" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
          <rect
            v-if="editor.activeRect.value"
            :x="editor.activeRect.value.x"
            :y="editor.activeRect.value.y"
            :width="editor.activeRect.value.w"
            :height="editor.activeRect.value.h"
            class="n3-element-rect"
            vector-effect="non-scaling-stroke"
          />
          <template v-if="editor.activeRect.value">
            <circle :cx="editor.activeRect.value.x" :cy="editor.activeRect.value.y" r="1.3" class="n3-element-handle" />
            <circle :cx="editor.activeRect.value.x + editor.activeRect.value.w" :cy="editor.activeRect.value.y" r="1.3" class="n3-element-handle" />
            <circle :cx="editor.activeRect.value.x" :cy="editor.activeRect.value.y + editor.activeRect.value.h" r="1.3" class="n3-element-handle" />
            <circle :cx="editor.activeRect.value.x + editor.activeRect.value.w" :cy="editor.activeRect.value.y + editor.activeRect.value.h" r="1.3" class="n3-element-handle" />
          </template>
          <circle
            v-for="(point, index) in editor.points.value"
            :key="`p-${index}`"
            :cx="point.x"
            :cy="point.y"
            r="1.5"
            class="n3-element-point"
          />
          <path
            v-for="(stroke, index) in editor.strokes.value"
            :key="`s-${index}`"
            :d="stroke.points.map((p, i) => `${i ? 'L' : 'M'}${p.x} ${p.y}`).join(' ')"
            :stroke-width="stroke.width"
            class="n3-element-stroke"
          />
        </svg>

        <div v-if="editor.hasSelection.value && !editPromptOpen && !submittingEdit" class="n3-element-actions" @pointerdown.stop>
          <button type="button" class="n3-element-action is-active" @click="editor.setTool('marquee')">
            <span class="n3-element-thumb" :style="{ backgroundImage: `url(${src})` }" />
            {{ t('选区') }}
          </button>
          <button type="button" class="n3-element-action" @click="editPromptOpen = true">{{ t('修改') }}</button>
          <button type="button" class="n3-element-action" @click="editor.setTool('move')">{{ t('移动') }}</button>
        </div>

        <div v-if="editPromptOpen && !submittingEdit" class="n3-element-prompt" @pointerdown.stop>
          <input
            v-model="editPrompt"
            type="text"
            :placeholder="t('描述选区要改成什么')"
            @keydown.enter.prevent="modifySelection"
          />
          <button type="button" @click="modifySelection">{{ t('生成修改') }}</button>
          <button type="button" class="is-ghost" @click="editPromptOpen = false">{{ t('取消') }}</button>
        </div>
      </div>

      <button v-if="!src" type="button" class="n3-drop" @click.stop="uploading.pick()">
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

    <template v-if="incoming && !editor.editing.value" #bottom>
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
  <ImageAngleEditor v-if="angleSource" :src="angleSource" :anchor="angleAnchor"
    :disabled="data.canvasReadonly || running" :generate="generateAngle" @close="angleSource = ''" />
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

.n3-media.is-element-editing > img { cursor: crosshair; }

.n3-element-layer {
  position: absolute;
  inset: 0;
  z-index: 4;
  cursor: crosshair;
  touch-action: none;
}

.n3-element-svg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  overflow: visible;
  pointer-events: none;
}

.n3-element-rect {
  fill: rgba(255, 255, 255, 0.06);
  stroke: rgba(255, 255, 255, 0.9);
  stroke-width: 1;
  stroke-dasharray: 4 3;
}

.n3-element-handle {
  fill: #1b222c;
  stroke: #fff;
  stroke-width: 0.8;
}

.n3-element-point {
  fill: rgba(255, 255, 255, 0.9);
  stroke: rgba(20, 26, 34, 0.8);
  stroke-width: 1;
}

.n3-element-stroke {
  fill: none;
  stroke: rgba(255, 255, 255, 0.78);
  stroke-linecap: round;
  stroke-linejoin: round;
}

.n3-element-actions,
.n3-element-prompt {
  position: absolute;
  left: 50%;
  bottom: 10px;
  z-index: 5;
  display: flex;
  align-items: center;
  gap: 3px;
  padding: 4px;
  border-radius: 10px;
  border: 1px solid rgba(220, 234, 240, 0.14);
  background: rgba(24, 30, 38, 0.94);
  box-shadow: 0 10px 24px rgba(0, 0, 0, 0.28);
  transform: translateX(-50%);
  animation: n3-element-actions-in 150ms ease-out;
  backdrop-filter: blur(12px);
}

@keyframes n3-element-actions-in {
  from { opacity: 0; transform: translate(-50%, 5px); }
  to { opacity: 1; transform: translate(-50%, 0); }
}

.n3-element-actions button,
.n3-element-prompt button {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 28px;
  padding: 0 9px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: #dce7ee;
  font: inherit;
  font-size: 11px;
  white-space: nowrap;
  cursor: pointer;
}

.n3-element-actions button:hover,
.n3-element-prompt button:hover { background: rgba(255, 255, 255, 0.09); }
.n3-element-actions button.is-active { background: rgba(255, 255, 255, 0.11); }
.n3-element-prompt input {
  width: 170px;
  height: 28px;
  padding: 0 8px;
  border: 1px solid rgba(220, 234, 240, 0.14);
  border-radius: 7px;
  background: rgba(0, 0, 0, 0.25);
  color: #f2f7fa;
  font: inherit;
  font-size: 11px;
  outline: none;
}
.n3-element-prompt .is-ghost { color: #9fb0ba; }

.n3-element-thumb {
  display: inline-block;
  width: 20px;
  height: 20px;
  border-radius: 5px;
  background-color: #1b222c;
  background-position: center;
  background-size: cover;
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
