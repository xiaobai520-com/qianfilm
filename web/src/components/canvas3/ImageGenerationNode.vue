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
import { computed, ref, watch } from 'vue'
import { downloadImageFile } from '@/utils/media'
import { toast } from '@/composables/toast'
import type { NodeProps } from '@vue-flow/core'
import { useVueFlow } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import PromptPanel from './PromptPanel.vue'
import ImageNodeToolbar from './ImageNodeToolbar.vue'
import ImageAnnotations from './ImageAnnotations.vue'
import ImageElementToolbar from './ImageElementToolbar.vue'
import { useImageElementEditor } from './useImageElementEditor'
import { mediaOf, useImageNodeFit, useStr } from './nodeShared'
import { canvasImageModel, imageQualityOptions } from '@/config/studio'
import { t } from '@/i18n'
import ImageAngleEditor from './ImageAngleEditor.vue'
import type { ImageAngleRequest } from '@/canvas3/imageAngles'

const props = defineProps<NodeProps<FlowNodeData>>()
const flow = useVueFlow()

const storedPrompt = useStr(props, 'prompt')
const characterPrompt = computed(() => {
  const preset = props.data.characterTemplate
  const text = storedPrompt.value.trimEnd()
  if (preset?.prompt && text.endsWith(preset.prompt)) {
    return { text: text.slice(0, -preset.prompt.length).replace(/\n$/, ''), preset }
  }
  return { text: storedPrompt.value }
})
const prompt = computed({
  get: () => characterPrompt.value.text,
  set: (text: string) => writePrompt(text, characterPrompt.value.preset),
})

function writePrompt(text: string, preset?: FlowNodeData['characterTemplate']) {
  props.data.characterTemplate = preset?.id ? {
    id: preset.id, name: preset.name, description: preset.description, prompt: preset.prompt, image: preset.image,
  } : undefined
  storedPrompt.value = preset ? (text ? `${text}\n${preset.prompt}` : preset.prompt) : text
}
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
const imageEl = ref<HTMLImageElement>()
const annotating = ref(false)
watch(src, () => { annotating.value = false })
watch(() => props.selected, (selected) => { if (!selected) annotating.value = false })
const upscale = computed(() => Boolean(props.data.imageUpscaleSource) || (
  props.data.imageEditMode === 'upscale' && props.data.prompt?.startsWith('在保持人物、构图、光线和整体风格完全一致的前提下，对这张图进行高清放大，')
))
const automaticPrompt = computed(() => upscale.value || Boolean(props.data.imageAngleSource || props.data.imageElementSource))
const pricingFeature = computed(() => {
  if (props.data.imageAngleSource) return 'image-angle'
  if (props.data.imageEditMode === 'region') return 'image-edit'
  if (props.data.imageEditMode === 'upscale') return 'image-upscale'
  return 'image'
})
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

function selectNode() {
  const node = flow.findNode(props.id)
  if (node) flow.addSelectedNodes([node])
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
  const instruction = `只修改这张图中${area}的内容${detail ? '：' + detail : ''}。选区以外的画面、人物、构图、光线和风格保持完全不变。`
  submittingEdit.value = true
  try {
    if (await props.data.emit?.editImage(props.id, instruction)) {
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
          @expand="fireNode(props.data, props.id, 'open', src)"
          @duplicate="fireNode(props.data, props.id, 'duplicate')"
          @remove="fireNode(props.data, props.id, 'remove')"
        />
      </template>
    </template>

    <div class="n3-gen">
      <div class="n3-gen-media" :class="{ 'is-empty': !src, 'is-element-editing': editor.editing.value }">
        <img
          v-if="src"
          ref="imageEl"
          :src="src"
          alt=""
          draggable="false"
          @load="fitImage"
          @click="selectNode"
          @dblclick.stop="fireNode(props.data, props.id, 'open', src)"
        />
        <ImageAnnotations v-if="src" v-model="data.imageAnnotations" :src="src" :image="imageEl"
          :active="annotating && !running && !data.canvasReadonly" :hidden="editor.editing.value"
          @update:model-value="fireNode(data, props.id, 'dirty')" />
        <div v-if="src && editor.editing.value" class="n3-element-layer nodrag"
          @pointerdown.stop="editor.pointerDown($event, $event.currentTarget as HTMLElement)"
          @pointermove.stop="editor.pointerMove($event, $event.currentTarget as HTMLElement)"
          @pointerup.stop="editor.pointerUp()"
          @pointercancel.stop="editor.pointerUp()"
        >
          <svg class="n3-element-svg" viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
            <rect v-if="editor.activeRect.value" :x="editor.activeRect.value.x" :y="editor.activeRect.value.y"
              :width="editor.activeRect.value.w" :height="editor.activeRect.value.h"
              class="n3-element-rect" vector-effect="non-scaling-stroke" />
            <template v-if="editor.activeRect.value">
              <circle :cx="editor.activeRect.value.x" :cy="editor.activeRect.value.y" r="1.3" class="n3-element-handle" />
              <circle :cx="editor.activeRect.value.x + editor.activeRect.value.w" :cy="editor.activeRect.value.y" r="1.3" class="n3-element-handle" />
              <circle :cx="editor.activeRect.value.x" :cy="editor.activeRect.value.y + editor.activeRect.value.h" r="1.3" class="n3-element-handle" />
              <circle :cx="editor.activeRect.value.x + editor.activeRect.value.w" :cy="editor.activeRect.value.y + editor.activeRect.value.h" r="1.3" class="n3-element-handle" />
            </template>
            <circle v-for="(point, index) in editor.points.value" :key="`p-${index}`" :cx="point.x" :cy="point.y"
              r="1.5" class="n3-element-point" />
            <path v-for="(stroke, index) in editor.strokes.value" :key="`s-${index}`"
              :d="stroke.points.map((p, i) => `${i ? 'L' : 'M'}${p.x} ${p.y}`).join(' ')"
              :stroke-width="stroke.width" class="n3-element-stroke" />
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
            <input v-model="editPrompt" type="text" :placeholder="t('描述选区要改成什么')"
              @keydown.enter.prevent="modifySelection" />
            <button type="button" @click="modifySelection">{{ t('生成修改') }}</button>
            <button type="button" class="is-ghost" @click="editPromptOpen = false">{{ t('取消') }}</button>
          </div>
        </div>
        <div v-else-if="!src" class="n3-gen-empty">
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

    <template v-if="!automaticPrompt && !editor.editing.value" #bottom>
      <PromptPanel
        v-model="prompt"
        v-model:model="model"
        :refs="refs"
        :node-id="props.id"
        kind="image"
        character-presets
        :character-name="characterPrompt.preset?.name"
        :pricing-feature="pricingFeature"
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
        @character-select="writePrompt(prompt, $event)"
        @generate="fireNode(props.data, props.id, 'run')"
      />
    </template>
  </NodeSkeleton>
  <ImageAngleEditor v-if="angleSource" :src="angleSource" :anchor="angleAnchor"
    :disabled="data.canvasReadonly || running" :generate="generateAngle" @close="angleSource = ''" />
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

.n3-gen-media.is-element-editing > img { cursor: crosshair; }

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

</style>
