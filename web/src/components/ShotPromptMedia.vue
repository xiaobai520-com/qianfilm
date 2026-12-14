<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import type { PromptRef } from '@/api/workspace'
import type { ShotSceneCell } from '@/types'
import { t } from '@/i18n'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { sceneCellBackground } from '@/utils/scene-grid'

const props = defineProps<{
  text?: string
  textClass?: string
  references?: PromptRef[] | null
  draftSceneCell?: ShotSceneCell | null
}>()

const labels = { image: '参考图{0}', video: '参考视频{0}', audio: '参考音频{0}' }
const mediaTypes = { 参考图片: 'image', 参考图: 'image', 图片: 'image', 参考视频: 'video', 视频: 'video', 参考音频: 'audio', 音频: 'audio' } as const
const references = computed(() => (props.references ?? []).map((item) => ({ ...item, mediaType: item.mediaType ?? 'image' as const })))
type Reference = typeof references.value[number]

function referenceLabel(item: Reference) {
  return t(labels[item.mediaType], item.index)
}

function titledReference(item: Reference) {
  return [referenceLabel(item), item.name, item.previewOnly && t('仅预览')].filter(Boolean).join(' · ')
}

const parts = computed(() => {
  const text = props.text ?? ''
  const output: { text: string; reference?: Reference }[] = []
  let offset = 0
  for (const match of text.matchAll(/[@＠]?(参考图片|参考图|参考视频|参考音频|图片|视频|音频)(?:[\t ]*([0-9０-９]+))?/g)) {
    const [token, label, digits] = match
    const candidates = references.value.filter(ref => ref.mediaType === mediaTypes[label as keyof typeof mediaTypes])
    let reference: Reference | undefined
    if (digits) {
      reference = candidates.find(ref => ref.index === Number(digits.normalize('NFKC')))
    } else if (label?.startsWith('参考')) {
      const tail = text.slice(match.index + token.length)
      if (label === '参考音频' && tail.startsWith('是旁白音色参考')) {
        reference = candidates.find(ref => ref.kind === 'narration')
      } else if (candidates.length === 1 && /^(?:\s|[，。；、：:）)是用为]|$)/.test(tail)) {
        reference = candidates[0]
      }
    }
    if (!reference) continue
    if (match.index > offset) output.push({ text: text.slice(offset, match.index) })
    output.push({ text: token, reference })
    offset = match.index + token.length
  }
  if (offset < text.length) output.push({ text: text.slice(offset) })
  return output
})

const dialog = ref<HTMLDialogElement>()
const preview = ref<Reference>()
const previewURL = ref('')
const previewError = ref(false)
const showFootings = ref(true)
const gridSize = ref<{ width: number; height: number }>()
const pendingCrop = computed(() => {
  const cell = props.draftSceneCell
  return cell?.url && preview.value?.mediaType === 'image' && mediaFallback(preview.value.url) === mediaFallback(cell.url) ? cell : null
})
const cropStyle = computed(() => {
  const cell = pendingCrop.value
  if (!cell || !gridSize.value) return undefined
  const style = sceneCellBackground(previewURL.value, cell.count, cell.index, gridSize.value)
  return { ...style, '--crop-aspect': style.aspectRatio }
})

async function openPreview(item: Reference) {
  if (!item.url) return
  preview.value = item
  previewURL.value = mediaUrl(pendingCrop.value?.gridUrl ?? item.url)
  previewError.value = false
  showFootings.value = true
  gridSize.value = undefined
  await nextTick()
  if (dialog.value && !dialog.value.open) dialog.value.showModal()
}

function captureGridSize(event: Event) {
  const image = event.currentTarget as HTMLImageElement
  gridSize.value = { width: image.naturalWidth, height: image.naturalHeight }
}

function handleMediaError() {
  const fallback = mediaFallback(previewURL.value)
  if (fallback !== previewURL.value) previewURL.value = fallback
  else previewError.value = true
}
</script>

<template>
  <div v-if="text" :class="textClass" tabindex="0">
    <template v-for="(part, index) in parts" :key="index">
      <button
        v-if="part.reference?.url"
        type="button"
        class="shot-prompt-ref"
        :data-media="part.reference.mediaType"
        :title="t('预览 {0}', titledReference(part.reference))"
        @click="openPreview(part.reference)"
      >{{ part.text }}</button>
      <span v-else-if="part.reference" class="shot-prompt-ref" :data-media="part.reference.mediaType">{{ part.text }}</span>
      <template v-else>{{ part.text }}</template>
    </template>
  </div>
  <div v-if="references.length" class="shot-prompt-refs" :aria-label="t('参考素材')" role="group">
    <template v-for="item in references" :key="`${item.mediaType}-${item.index}`">
      <button
        v-if="item.url" type="button" class="shot-prompt-ref" :data-media="item.mediaType"
        :aria-label="t('预览 {0}', titledReference(item))" @click="openPreview(item)"
      >{{ titledReference(item) }}</button>
      <span v-else class="shot-prompt-ref" :data-media="item.mediaType">{{ titledReference(item) }}</span>
    </template>
  </div>
  <Teleport to="body">
    <dialog
      v-if="preview" ref="dialog" class="shot-prompt-preview" :aria-label="t('预览 {0}', titledReference(preview))"
      @close="preview = undefined" @click.self="dialog?.close()" @keydown.esc.stop
    >
      <div class="shot-prompt-preview-content">
        <header>
          <strong>{{ titledReference(preview) }}</strong>
          <button type="button" :aria-label="t('关闭预览')" @click="dialog?.close()">✕</button>
        </header>
        <p v-if="previewError" role="alert">{{ t('素材无法加载') }}</p>
        <template v-else-if="preview.mediaType === 'image'">
          <img v-if="pendingCrop" class="shot-prompt-grid-source" :src="previewURL" alt="" @load="captureGridSize" @error="handleMediaError" />
          <div
            v-if="!pendingCrop || cropStyle"
            class="shot-prompt-image"
            :class="{ 'shot-prompt-crop': pendingCrop }"
            :style="cropStyle"
            :role="pendingCrop ? 'img' : undefined"
            :aria-label="pendingCrop ? titledReference(preview) : undefined"
          >
            <img v-if="!pendingCrop" :src="previewURL" :alt="titledReference(preview)" @error="handleMediaError" />
            <template v-if="showFootings">
              <span
                v-for="(footing, index) in preview.footings" :key="index"
                class="shot-prompt-footing"
                :class="{ 'is-right': footing.x > 50, 'is-top': footing.y < 14 }"
                :style="{ left: `${footing.x}%`, top: `${footing.y}%`, '--footing-color': footing.color }"
                aria-hidden="true"
              ><span>{{ footing.name }}</span></span>
            </template>
          </div>
        </template>
        <video v-else-if="preview.mediaType === 'video'" :src="previewURL" controls playsinline preload="metadata" @error="handleMediaError" />
        <audio v-else :src="previewURL" controls preload="metadata" @error="handleMediaError" />
        <div v-if="!previewError && preview.footings?.length" class="shot-prompt-guide">
          <label><input v-model="showFootings" type="checkbox" /> {{ t('显示人物站位') }}</label>
          <span>{{ t('彩点和姓名仅用于预览。发送给视频模型的是干净场景图、人物落脚说明和俯视调度图。') }}</span>
          <ul v-if="showFootings" class="shot-prompt-footings" :aria-label="t('落脚点')">
            <li v-for="(footing, index) in preview.footings" :key="index">
              <i :style="{ backgroundColor: footing.color }" /> {{ footing.name }}<span v-if="footing.note"> · {{ footing.note }}</span>
            </li>
          </ul>
        </div>
      </div>
    </dialog>
  </Teleport>
</template>

<style scoped>
.shot-prompt-refs {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding: 7px 10px;
  border-top: 1px solid #2c3441;
}
.shot-prompt-ref {
  display: inline;
  padding: 1px 4px;
  border: 0;
  border-radius: 4px;
  background: #1d3757;
  color: #b9daff;
  font: inherit;
  text-decoration: underline;
  text-underline-offset: 2px;
  box-decoration-break: clone;
  overflow-wrap: anywhere;
}
.shot-prompt-ref[data-media='video'] { background: #392a52; color: #e6ceff; }
.shot-prompt-ref[data-media='audio'] { background: #17433b; color: #b1f3da; }
button.shot-prompt-ref { cursor: pointer; }
button.shot-prompt-ref:hover,
button.shot-prompt-ref:focus-visible { outline: 1px solid currentColor; }
.shot-prompt-refs .shot-prompt-ref { font-size: 11px; padding: 4px 7px; text-align: left; }

.shot-prompt-preview {
  width: min(880px, calc(100vw - 24px));
  max-width: none;
  max-height: 92dvh;
  padding: 0;
  border: 1px solid #3a4352;
  border-radius: 12px;
  background: #151920;
  color: #e4e9f0;
}
.shot-prompt-preview::backdrop { background: rgb(0 0 0 / 0.66); }
.shot-prompt-preview-content { display: grid; justify-items: center; gap: 12px; padding: 12px; }
.shot-prompt-preview header { width: 100%; display: flex; align-items: center; justify-content: space-between; gap: 10px; }
.shot-prompt-preview header strong { overflow-wrap: anywhere; }
.shot-prompt-preview header button {
  border: 1px solid #414c5c;
  border-radius: 5px;
  padding: 5px 8px;
  background: #202733;
  color: inherit;
  cursor: pointer;
}
.shot-prompt-preview img,
.shot-prompt-preview video { display: block; max-width: 100%; max-height: 76dvh; object-fit: contain; }
.shot-prompt-preview audio { width: min(100%, 600px); }
.shot-prompt-preview img.shot-prompt-grid-source { display: none; }
.shot-prompt-image { position: relative; overflow: hidden; max-width: 100%; }
.shot-prompt-crop { width: min(100%, calc(var(--crop-aspect) * 74dvh)); background-repeat: no-repeat; }
.shot-prompt-footing {
  position: absolute;
  width: 10px;
  height: 10px;
  transform: translate(-50%, -50%);
  border: 2px solid #fff;
  border-radius: 50%;
  background: var(--footing-color);
  box-shadow: 0 0 0 1px #16191f;
  pointer-events: none;
}
.shot-prompt-footing > span {
  position: absolute;
  bottom: calc(100% + 4px);
  left: 0;
  max-width: min(28vw, 140px);
  padding: 2px 5px;
  overflow: hidden;
  border-radius: 4px;
  background: rgb(12 16 22 / 92%);
  color: white;
  font-size: 11px;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.shot-prompt-footing.is-right > span { right: 0; left: auto; }
.shot-prompt-footing.is-top > span { top: calc(100% + 4px); bottom: auto; }
.shot-prompt-guide {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  width: 100%;
  gap: 6px 12px;
  font-size: 12px;
}
.shot-prompt-guide label { display: inline-flex; flex: none; align-items: center; gap: 4px; font-weight: 600; white-space: nowrap; }
.shot-prompt-guide input[type='checkbox'] { flex: none; width: 14px; height: 14px; min-width: 0; margin: 0; padding: 0; }
.shot-prompt-footings {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 12px;
  width: 100%;
  margin: 0;
  padding: 0;
  list-style: none;
  font-size: 12px;
}
.shot-prompt-footings i { display: inline-block; width: 7px; height: 7px; border-radius: 50%; }
</style>
