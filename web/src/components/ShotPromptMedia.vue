<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import type { PromptRef } from '@/api/workspace'
import { t } from '@/i18n'
import { mediaFallback, mediaUrl } from '@/utils/media'

const props = defineProps<{
  text?: string
  textClass?: string
  references?: PromptRef[] | null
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

async function openPreview(item: Reference) {
  if (!item.url) return
  preview.value = item
  previewURL.value = mediaUrl(item.url)
  previewError.value = false
  await nextTick()
  if (dialog.value && !dialog.value.open) dialog.value.showModal()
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
        <img v-else-if="preview.mediaType === 'image'" :src="previewURL" :alt="titledReference(preview)" @error="handleMediaError" />
        <video v-else-if="preview.mediaType === 'video'" :src="previewURL" controls playsinline preload="metadata" @error="handleMediaError" />
        <audio v-else :src="previewURL" controls preload="metadata" @error="handleMediaError" />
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
</style>
