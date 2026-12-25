<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { mediaFallback } from '@/utils/media'
import { t } from '@/i18n'
import CnIcon from './CnIcon.vue'

const props = defineProps<{
  src: string
  place: (tiles: Array<{ file: File; label: string }>, signal: AbortSignal) => Promise<void>
}>()
const emit = defineEmits<{ close: [] }>()
const dialog = ref<HTMLDialogElement>()
const preview = ref('')
const width = ref(0)
const height = ref(0)
const working = ref(false)
const error = ref('')
const controller = new AbortController()
const sizeLabel = computed(() => `${width.value} × ${height.value}`)
let bitmap: ImageBitmap | undefined

onMounted(async () => {
  dialog.value?.showModal()
  try {
    let blob: Blob | undefined
    const local = mediaFallback(props.src)
    const pixelURL = local.startsWith('/media/') ? `${local.split(/[?#]/, 1)[0]}?imagePixels=1` : local
    for (const url of new Set([pixelURL, props.src])) {
      try {
        const response = await fetch(url, { signal: controller.signal })
        if (response.ok) {
          blob = await response.blob()
          break
        }
      } catch {
        controller.signal.throwIfAborted()
      }
    }
    if (!blob) throw new Error(t('无法读取原图'))
    bitmap = await createImageBitmap(blob)
    if (controller.signal.aborted) {
      bitmap.close()
      return
    }
    if (bitmap.width < 3 || bitmap.height < 3) throw new Error(t('图片太小，无法切成九宫格'))
    width.value = bitmap.width
    height.value = bitmap.height
    preview.value = URL.createObjectURL(blob)
  } catch (cause) {
    if (!controller.signal.aborted) error.value = cause instanceof Error ? cause.message : t('无法读取原图')
  }
})

onBeforeUnmount(() => {
  controller.abort()
  bitmap?.close()
  if (preview.value) URL.revokeObjectURL(preview.value)
})

async function split() {
  if (!bitmap || !preview.value || working.value) return
  working.value = true
  error.value = ''
  const source = bitmap
  const canvas = document.createElement('canvas')
  try {
    const tiles: Array<{ file: File; label: string }> = []
    for (let index = 0; index < 9; index++) {
      controller.signal.throwIfAborted()
      const col = index % 3
      const row = Math.floor(index / 3)
      const x = Math.floor(col * source.width / 3)
      const y = Math.floor(row * source.height / 3)
      canvas.width = Math.floor((col + 1) * source.width / 3) - x
      canvas.height = Math.floor((row + 1) * source.height / 3) - y
      const context = canvas.getContext('2d')
      if (!context) throw new Error(t('浏览器无法裁切图片'))
      context.drawImage(source, x, y, canvas.width, canvas.height, 0, 0, canvas.width, canvas.height)
      const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/png'))
      if (!blob) throw new Error(t('无法保存裁切后的图片'))
      tiles.push({ file: new File([blob], `grid-${index + 1}.png`, { type: blob.type }), label: t('宫格 {0}', index + 1) })
    }
    await props.place(tiles, controller.signal)
    emit('close')
  } catch (cause) {
    if (!controller.signal.aborted) error.value = cause instanceof Error ? cause.message : t('宫格切分失败')
  } finally {
    canvas.width = canvas.height = 0
    working.value = false
  }
}
</script>

<template>
  <Teleport to="body">
    <dialog ref="dialog" class="grid-split" :aria-label="t('宫格切分预览')" @cancel.prevent="!working && emit('close')">
      <header><h2>{{ t('宫格切分预览') }}</h2><button type="button" :aria-label="t('关闭')" :disabled="working" @click="emit('close')"><CnIcon name="x" /></button></header>
      <p>{{ t('按从左到右、从上到下切成 9 张图片。保留原图，不扣积分。') }}</p>
      <div v-if="preview" class="split-preview">
        <img :src="preview" :alt="t('原图')" />
        <div class="split-lines" aria-hidden="true"><span v-for="number in 9" :key="number">{{ number }}</span></div>
      </div>
      <p v-else-if="!error" role="status">{{ t('正在读取原图…') }}</p>
      <p v-if="error" class="split-error" role="alert">{{ error }}</p>
      <footer>
        <small v-if="preview">{{ sizeLabel }} · 3 × 3</small>
        <button type="button" :disabled="working" @click="emit('close')">{{ t('取消') }}</button>
        <button type="button" class="split-confirm" :disabled="!preview || working" @click="split">{{ t(working ? '正在切分…' : '确认切分') }}</button>
      </footer>
    </dialog>
  </Teleport>
</template>

<style scoped>
.grid-split { width: min(720px, calc(100vw - 32px)); max-height: calc(100dvh - 32px); padding: 18px; box-sizing: border-box; color: #eee; background: #202023; border: 1px solid #404044; border-radius: 16px; }
.grid-split::backdrop { background: #0009; }
.grid-split header, .grid-split footer { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.grid-split h2 { margin: 0; font-size: 16px; }
.grid-split p { color: #b7b7bd; margin: 10px 0; font-size: 13px; }
.grid-split button { padding: 6px 12px; background: #323236; color: #eee; border: 0; border-radius: 7px; cursor: pointer; }
.grid-split button:disabled { opacity: .45; cursor: default; }
.grid-split footer { margin-top: 14px; justify-content: flex-end; }
.grid-split small { margin-right: auto; color: #aaa; }
.grid-split .split-confirm { background: #eee; color: #191919; }
.split-preview { position: relative; width: fit-content; margin: auto; overflow: hidden; border-radius: 7px; background: #161616; }
.split-preview img { display: block; max-width: 100%; max-height: 58dvh; }
.split-lines { position: absolute; inset: 0; display: grid; grid-template: repeat(3, 1fr) / repeat(3, 1fr); }
.split-lines span { padding: 4px 7px; border: 1px solid #ffffffa8; color: #fff; text-shadow: 0 1px 3px #000, 0 0 5px #000; font-size: 13px; }
.grid-split .split-error { color: #ff9898; }
</style>
