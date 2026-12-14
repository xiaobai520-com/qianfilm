<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { t } from '@/i18n'
import { toast } from '@/composables/toast'
import type { FlowNodeData } from '@/canvas3/adapter'
import { useProjectStore } from '@/stores/project'
import { extractCanvasAudio, type CanvasAudioMode } from '@/api/canvas'

const props = defineProps<{
  src: string
  label: string
  nodeId: string
  data: FlowNodeData
}>()

const project = useProjectStore()
const open = ref(false)
const busy = ref(false)
const triggerEl = ref<HTMLElement | null>(null)
const popEl = ref<HTMLElement | null>(null)
const popStyle = ref<Record<string, string>>({})
let request: AbortController | undefined

const items: Array<{
  mode: CanvasAudioMode
  label: string
  hint: string
}> = [
  { mode: 'separate', label: t('分离音视频'), hint: t('无声视频与完整音轨') },
  { mode: 'vocal', label: t('人声提取'), hint: t('分离对白和歌声') },
]

const triggerLabel = computed(() => (busy.value ? t('处理中…') : t('分离音视频')))

function placePopover() {
  const rect = triggerEl.value?.getBoundingClientRect()
  if (!rect) return
  const width = 188
  const left = Math.min(
    window.innerWidth - width - 8,
    Math.max(8, rect.right - width),
  )
  const spaceBelow = window.innerHeight - rect.bottom
  const top = spaceBelow > 190 ? rect.bottom + 6 : Math.max(8, rect.top - 186)
  popStyle.value = {
    left: `${Math.round(left)}px`,
    top: `${Math.round(top)}px`,
    width: `${width}px`,
  }
}

function removeOutsideListener() {
  window.removeEventListener('pointerdown', onOutsidePointerDown, true)
  window.removeEventListener('resize', close)
  window.removeEventListener('scroll', close, true)
}

function onOutsidePointerDown(event: PointerEvent) {
  const target = event.target
  if (!(target instanceof Node)) return close()
  if (triggerEl.value?.contains(target) || popEl.value?.contains(target)) return
  close()
}

function close() {
  if (!open.value) return
  open.value = false
  removeOutsideListener()
}

function toggle() {
  if (busy.value) return
  if (open.value) {
    close()
    return
  }
  placePopover()
  open.value = true
  window.addEventListener('pointerdown', onOutsidePointerDown, true)
  window.addEventListener('resize', close)
  window.addEventListener('scroll', close, true)
}

async function run(mode: CanvasAudioMode) {
  if (busy.value) return
  const place = props.data.emit?.placeSeparatedMedia
  if (!place) return
  const source = props.src
  const label = props.label
  const controller = new AbortController()
  request = controller
  close()
  busy.value = true
  try {
    const projectId = project.current?.id
    if (!projectId) throw new Error(t('当前画布项目还没有准备好，请稍后再试'))
    if (project.current?.archived) throw new Error(t('项目已归档，请先恢复'))
    const result = await extractCanvasAudio(projectId, { url: source, mode }, controller.signal)
    if (controller.signal.aborted || props.src !== source || project.current?.id !== projectId) return

    if (!result.url || result.mode !== mode || (mode === 'separate' ? !result.videoUrl : !result.model)) {
      throw new Error(t('分离接口返回的素材不完整，请确认后端已更新'))
    }
    const audio = { url: result.url, label: `${t(result.label)} · ${label}` }
    const video = mode === 'separate' && result.videoUrl
      ? { url: result.videoUrl, label: `${t('无声视频')} · ${label}` }
      : undefined
    await place(props.nodeId, audio, video)
    toast(t(video ? '已添加无声视频和完整音轨' : '已将分离出的音频添加到画布'))
  } catch (error) {
    if (!controller.signal.aborted) {
      toast(error instanceof Error ? error.message : t('音频分离失败'), true)
    }
  } finally {
    request = undefined
    busy.value = false
  }
}

onBeforeUnmount(() => {
  request?.abort()
  removeOutsideListener()
})
</script>

<template>
  <div class="cn3-audio-menu nodrag" @pointerdown.stop @dblclick.stop>
    <button
      ref="triggerEl"
      type="button"
      class="cn3-audio-trigger cn-glass"
      :class="{ 'is-busy': busy }"
      :disabled="busy || !src"
      :aria-expanded="open"
      :aria-label="triggerLabel"
      :title="t('分离音视频 / 人声提取')"
      @click.stop="toggle"
    >
      <svg class="cn3-audio-wave" viewBox="0 0 16 16" aria-hidden="true">
        <path
          d="M2.5 8h1.2M5 5.4v5.2M7.5 3.2v9.6M10 5.8v4.4M12.5 7.2v1.6M14 8h.5"
          fill="none"
          stroke="currentColor"
          stroke-width="1.3"
          stroke-linecap="round"
        />
      </svg>
      <span>{{ triggerLabel }}</span>
      <svg class="cn3-audio-chevron" :class="{ 'is-open': open }" viewBox="0 0 16 16" aria-hidden="true">
        <path d="m5 6 3 3 3-3" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" />
      </svg>
    </button>

    <Teleport to="body">
      <div
        v-if="open"
        ref="popEl"
        class="cn3-audio-pop cn-glass"
        :style="popStyle"
        role="menu"
        :aria-label="t('分离音视频')"
        @pointerdown.stop
      >
        <p class="cn3-audio-pop-title">{{ t('分离音视频') }}</p>
        <button
          v-for="item in items"
          :key="item.mode"
          type="button"
          role="menuitem"
          @click.stop="run(item.mode)"
        >
          <span>{{ item.label }}</span>
          <small>{{ item.hint }}</small>
        </button>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.cn3-audio-menu {
  position: relative;
  display: inline-flex;
}

.cn3-audio-trigger {
  --cn-glass-radius: 999px;
  --cn-glass-blur: 12px;
  display: inline-flex;
  height: 24px;
  align-items: center;
  gap: 4px;
  padding: 0 7px;
  color: var(--cn-muted, #b9bec9);
  font: inherit;
  font-size: 10px;
  white-space: nowrap;
  cursor: pointer;
}

.cn3-audio-trigger:hover:not(:disabled),
.cn3-audio-trigger[aria-expanded='true'] {
  border-color: color-mix(in srgb, var(--cn-accent, #4f8cff) 62%, #3a3f48);
  color: var(--cn-text, #f2f4f8);
}

.cn3-audio-trigger:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.cn3-audio-wave {
  width: 13px;
  height: 13px;
}

.cn3-audio-chevron {
  width: 10px;
  height: 10px;
  transition: transform 0.14s ease;
}

.cn3-audio-chevron.is-open {
  transform: rotate(180deg);
}
</style>

<style>
/* 弹层 Teleport 到 body，不能写在 scoped 里 */
.cn3-audio-pop {
  --cn-glass-fill: .87;
  position: fixed;
  z-index: 3100;
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 6px;
}

.cn3-audio-pop-title {
  margin: 2px 6px 4px;
  color: var(--cn-muted);
  font-size: 10px;
  font-weight: 500;
  letter-spacing: 0.02em;
}

.cn3-audio-pop button {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 1px;
  padding: 7px 8px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 11.5px;
  text-align: left;
  cursor: pointer;
}

.cn3-audio-pop button:hover {
  background: color-mix(in srgb, var(--cn-text) 10%, transparent);
}

.cn3-audio-pop button small {
  color: var(--cn-dim);
  font-size: 9.5px;
  font-weight: 400;
}

</style>
