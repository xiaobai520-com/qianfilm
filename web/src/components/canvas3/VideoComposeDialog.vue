<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { X } from 'lucide-vue-next'
import { mediaUrl } from '@/utils/media'
import { t } from '@/i18n'

export interface ComposeSource {
  id: string
  label: string
  url: string
}

export interface ComposeClip {
  source: string
  start: number
  end: number
  speed: number
  volume: number
}

const props = defineProps<{
  open: boolean
  sources: ComposeSource[]
  order: string[]
  transition: string
  overlap: number
  clips: ComposeClip[]
  running?: boolean
  canRun?: boolean
}>()

const emit = defineEmits<{
  close: []
  update: [payload: { order: string[]; transition: string; overlap: number; clips: ComposeClip[] }]
  run: []
}>()

const localOrder = ref<string[]>([])
const localClips = ref<Record<string, ComposeClip>>({})
const localTransition = ref('')
const localOverlap = ref(0.5)
const selectedId = ref('')
const durations = ref<Record<string, number>>({})
const dragFrom = ref('')
const ready = ref(false)

const sourceById = computed(() => new Map(props.sources.map((source) => [source.id, source])))
const selected = computed(() => sourceById.value.get(selectedId.value))
const selectedClip = computed(() => (selectedId.value ? clipOf(selectedId.value) : undefined))
const previewURL = computed(() => mediaUrl(selected.value?.url))

function clipOf(id: string): ComposeClip {
  return localClips.value[id] ?? { source: id, start: 0, end: 0, speed: 1, volume: 1 }
}

function durationOf(id: string): number {
  return durations.value[id] || 5
}

function endOf(id: string): number {
  const clip = clipOf(id)
  return clip.end > 0 ? Math.min(clip.end, durationOf(id)) : durationOf(id)
}

function effectiveDuration(id: string): number {
  const clip = clipOf(id)
  return Math.max(0.1, (endOf(id) - Math.max(0, clip.start)) / (clip.speed || 1))
}

const totalDuration = computed(() =>
  localOrder.value.reduce((sum, id) => sum + effectiveDuration(id), 0),
)

function formatTime(value: number): string {
  const seconds = Math.max(0, value)
  const minutes = Math.floor(seconds / 60)
  const rest = (seconds % 60).toFixed(1)
  return `${minutes}:${rest.padStart(4, '0')}`
}

function resetFromProps() {
  const known = new Set(props.sources.map((source) => source.id))
  const requested = props.order.filter((id) => known.has(id))
  for (const source of props.sources) {
    if (!requested.includes(source.id)) requested.push(source.id)
  }
  localOrder.value = requested
  const clips: Record<string, ComposeClip> = {}
  for (const clip of props.clips) {
    if (known.has(clip.source)) {
      clips[clip.source] = { ...clip, speed: clip.speed || 1, volume: clip.volume ?? 1 }
    }
  }
  for (const id of requested) {
    if (!clips[id]) clips[id] = { source: id, start: 0, end: 0, speed: 1, volume: 1 }
  }
  localClips.value = clips
  localTransition.value = props.transition || ''
  localOverlap.value = props.overlap || 0.5
  selectedId.value = requested[0] || ''
  ready.value = true
}

function loadDurations() {
  for (const source of props.sources) {
    if (durations.value[source.id]) continue
    const video = document.createElement('video')
    video.preload = 'metadata'
    video.src = mediaUrl(source.url)
    video.onloadedmetadata = () => {
      if (Number.isFinite(video.duration) && video.duration > 0) {
        durations.value = { ...durations.value, [source.id]: video.duration }
      }
      video.removeAttribute('src')
      video.load()
    }
    video.onerror = () => {
      video.removeAttribute('src')
      video.load()
    }
  }
}

function payload() {
  return {
    order: [...localOrder.value],
    transition: localTransition.value,
    overlap: localOverlap.value,
    clips: localOrder.value.map((id) => ({ ...clipOf(id), source: id })),
  }
}

function publish() {
  if (!ready.value) return
  emit('update', payload())
}

function selectClip(id: string) {
  selectedId.value = id
}

function updateClip(patch: Partial<ComposeClip>) {
  const id = selectedId.value
  if (!id) return
  const current = clipOf(id)
  const next = { ...current, ...patch }
  const duration = durationOf(id)
  next.start = Math.max(0, Math.min(next.start, duration - 0.1))
  next.end = Math.max(0, Math.min(next.end, duration))
  if (next.end > 0 && next.end - next.start < 0.1) next.end = Math.min(duration, next.start + 0.1)
  next.speed = Math.max(0.5, Math.min(2, next.speed || 1))
  next.volume = Math.max(0, Math.min(1, next.volume ?? 1))
  localClips.value = { ...localClips.value, [id]: next }
  publish()
}

function moveClip(id: string, offset: number) {
  const index = localOrder.value.indexOf(id)
  const target = index + offset
  if (index < 0 || target < 0 || target >= localOrder.value.length) return
  const next = [...localOrder.value]
  next.splice(index, 1)
  next.splice(target, 0, id)
  localOrder.value = next
  publish()
}

function dropOn(target: string) {
  const from = dragFrom.value
  dragFrom.value = ''
  if (!from || from === target) return
  const next = [...localOrder.value]
  const fromIndex = next.indexOf(from)
  const targetIndex = next.indexOf(target)
  if (fromIndex < 0 || targetIndex < 0) return
  next.splice(fromIndex, 1)
  next.splice(targetIndex, 0, from)
  localOrder.value = next
  publish()
}

function removeClip(id: string) {
  if (localOrder.value.length <= 1) return
  localOrder.value = localOrder.value.filter((item) => item !== id)
  if (selectedId.value === id) selectedId.value = localOrder.value[0] || ''
  publish()
}

function changeTransition(value: string) {
  localTransition.value = value
  publish()
}

function changeOverlap(value: number) {
  localOverlap.value = Math.max(0.1, Math.min(2, value || 0.5))
  publish()
}

function close() {
  if (props.running) return
  emit('close')
}

function run() {
  if (props.running || props.canRun === false) return
  publish()
  emit('run')
  emit('close')
}

function onKeydown(event: KeyboardEvent) {
  if (!props.open) return
  if (event.key === 'Escape') {
    event.preventDefault()
    close()
  }
}

watch(
  () => props.open,
  async (open) => {
    if (open) {
      resetFromProps()
      await nextTick()
      loadDurations()
      window.addEventListener('keydown', onKeydown)
    } else {
      ready.value = false
      window.removeEventListener('keydown', onKeydown)
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
</script>

<template>
  <Teleport to="body">
    <Transition name="cn-compose">
      <div v-if="open" class="cn-compose-mask" @click.self="close">
        <section class="cn-compose-dialog cn-glass" role="dialog" aria-modal="true" :aria-label="t('视频合成')" @click.stop>
          <header class="cn-compose-head">
            <div>
              <strong>{{ t('视频合成') }}</strong>
              <span>{{ localOrder.length }} {{ t('段') }} · {{ formatTime(totalDuration) }}</span>
            </div>
            <button type="button" class="cn-compose-close" :aria-label="t('关闭')" :disabled="running" @click="close">
              <X :size="16" />
            </button>
          </header>

          <div class="cn-compose-main">
            <div class="cn-compose-preview">
              <video v-if="previewURL" :key="previewURL" :src="previewURL" controls playsinline preload="metadata" />
              <div v-else class="cn-compose-empty">{{ t('连接视频后开始合成') }}</div>
              <div class="cn-compose-preview-meta">
                <span>{{ selected?.label || t('未选择片段') }}</span>
                <span v-if="selectedClip">{{ formatTime(selectedClip.start) }} – {{ formatTime(endOf(selectedId)) }}</span>
              </div>
            </div>

            <aside class="cn-compose-settings">
              <template v-if="selectedClip">
                <h4>{{ t('片段设置') }}</h4>
                <label>
                  <span>{{ t('入点（秒）') }}</span>
                  <input
                    type="number" min="0" :max="durationOf(selectedId)" step="0.01"
                    :value="selectedClip.start"
                    @change="updateClip({ start: Number(($event.target as HTMLInputElement).value) })"
                  />
                </label>
                <label>
                  <span>{{ t('出点（秒，0 为结尾）') }}</span>
                  <input
                    type="number" min="0" :max="durationOf(selectedId)" step="0.01"
                    :value="selectedClip.end"
                    @change="updateClip({ end: Number(($event.target as HTMLInputElement).value) })"
                  />
                </label>
                <label>
                  <span>{{ t('倍速') }}</span>
                  <select :value="selectedClip.speed" @change="updateClip({ speed: Number(($event.target as HTMLSelectElement).value) })">
                    <option :value="0.5">0.5×</option>
                    <option :value="1">1×</option>
                    <option :value="1.5">1.5×</option>
                    <option :value="2">2×</option>
                  </select>
                </label>
                <label>
                  <span>{{ t('音量') }} {{ Math.round(selectedClip.volume * 100) }}%</span>
                  <input
                    type="range" min="0" max="100" step="1"
                    :value="Math.round(selectedClip.volume * 100)"
                    @input="updateClip({ volume: Number(($event.target as HTMLInputElement).value) / 100 })"
                  />
                </label>
                <button type="button" class="cn-compose-remove" :disabled="localOrder.length <= 1" @click="removeClip(selectedId)">
                  {{ t('移除这一段') }}
                </button>
              </template>

              <template v-if="localOrder.length > 1">
                <h4>{{ t('转场') }}</h4>
                <label>
                  <span>{{ t('效果') }}</span>
                  <select :value="localTransition" @change="changeTransition(($event.target as HTMLSelectElement).value)">
                    <option value="">{{ t('硬切') }}</option>
                    <option value="fade">{{ t('叠化') }}</option>
                    <option value="wipeleft">{{ t('左擦除') }}</option>
                  </select>
                </label>
                <label v-if="localTransition">
                  <span>{{ t('转场时长（秒）') }}</span>
                  <input
                    type="number" min="0.1" max="2" step="0.1"
                    :value="localOverlap"
                    @change="changeOverlap(Number(($event.target as HTMLInputElement).value))"
                  />
                </label>
              </template>
            </aside>
          </div>

          <div class="cn-compose-timeline" :aria-label="t('合成时间线')">
            <div class="cn-compose-ruler">
              <span>0:00.0</span>
              <span>{{ formatTime(totalDuration / 2) }}</span>
              <span>{{ formatTime(totalDuration) }}</span>
            </div>
            <div class="cn-compose-track">
              <button
                v-for="(id, index) in localOrder"
                :key="id"
                type="button"
                class="cn-compose-clip"
                :class="{ 'is-selected': id === selectedId, 'is-dragging': id === dragFrom }"
                :style="{ flexGrow: Math.max(1, effectiveDuration(id)) }"
                draggable="true"
                :title="`${sourceById.get(id)?.label || id} · ${formatTime(effectiveDuration(id))}`"
                @click="selectClip(id)"
                @dragstart="dragFrom = id"
                @dragend="dragFrom = ''"
                @dragover.prevent
                @drop.prevent="dropOn(id)"
              >
                <span class="cn-compose-clip-index">{{ index + 1 }}</span>
                <span class="cn-compose-clip-name">{{ sourceById.get(id)?.label || id }}</span>
                <span class="cn-compose-clip-time">{{ formatTime(effectiveDuration(id)) }}</span>
                <i class="cn-compose-clip-handle is-left" aria-hidden="true" />
                <i class="cn-compose-clip-handle is-right" aria-hidden="true" />
              </button>
            </div>
          </div>

          <footer class="cn-compose-foot">
            <span>{{ t('拖动片段可调整顺序；点选片段后可裁剪、变速和调音量。') }}</span>
            <div>
              <button type="button" :disabled="running" @click="close">{{ t('取消') }}</button>
              <button type="button" class="is-primary" :disabled="running || canRun === false || !localOrder.length" @click="run">
                {{ running ? t('合成中…') : t('合成视频') }}
              </button>
            </div>
          </footer>
        </section>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.cn-compose-mask {
  position: fixed;
  inset: 0;
  z-index: 5200;
  display: grid;
  place-items: center;
  padding: 18px;
  background: rgb(0 0 0 / 0.56);
  backdrop-filter: blur(5px);
}

.cn-compose-dialog {
  --cn-glass-fill: .92;
  --cn-glass-radius: 26px;
  display: flex;
  width: min(1120px, calc(100vw - 24px));
  height: min(780px, calc(100dvh - 24px));
  flex-direction: column;
  overflow: hidden;
  color: var(--cn-text);
}

.cn-compose-head {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 18px;
  border-bottom: 1px solid var(--cn-card-border);
}

.cn-compose-head div {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
}

.cn-compose-head strong {
  font-size: 15px;
  font-weight: 600;
}

.cn-compose-head span {
  color: var(--cn-muted);
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
}

.cn-compose-close {
  display: grid;
  flex: none;
  place-items: center;
  width: 30px;
  height: 30px;
  padding: 0;
  border: 0;
  border-radius: 50%;
  background: transparent;
  color: var(--cn-muted);
  cursor: pointer;
}

.cn-compose-close:hover {
  background: color-mix(in srgb, var(--cn-text) 10%, transparent);
  color: var(--cn-text);
}

.cn-compose-main {
  display: grid;
  flex: 1;
  grid-template-columns: minmax(0, 1fr) 270px;
  min-height: 0;
}

.cn-compose-preview {
  display: flex;
  min-width: 0;
  min-height: 0;
  flex-direction: column;
  gap: 8px;
  padding: 16px;
}

.cn-compose-preview video {
  width: 100%;
  min-height: 0;
  flex: 1;
  border-radius: 12px;
  background: #08090c;
  object-fit: contain;
}

.cn-compose-empty {
  display: grid;
  flex: 1;
  place-items: center;
  border: 1px dashed var(--cn-card-border);
  border-radius: 12px;
  color: var(--cn-dim);
  font-size: 12px;
}

.cn-compose-preview-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  color: var(--cn-muted);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}

.cn-compose-settings {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
  overflow-y: auto;
  padding: 16px 16px 16px 0;
  border-left: 1px solid var(--cn-card-border);
}

.cn-compose-settings h4 {
  margin: 4px 0 2px;
  color: var(--cn-text);
  font-size: 12px;
  font-weight: 600;
}

.cn-compose-settings label {
  display: grid;
  gap: 4px;
  color: var(--cn-muted);
  font-size: 11px;
}

.cn-compose-settings input,
.cn-compose-settings select {
  width: 100%;
  height: 30px;
  box-sizing: border-box;
  padding: 0 8px;
  border: 1px solid var(--cn-card-border);
  border-radius: 8px;
  background: color-mix(in srgb, var(--cn-text) 5%, transparent);
  color: var(--cn-text);
  font: inherit;
  font-size: 12px;
}

.cn-compose-settings input[type='range'] {
  height: 22px;
  padding: 0;
  accent-color: color-mix(in srgb, var(--cn-accent) 78%, white);
}

.cn-compose-remove {
  align-self: flex-start;
  margin-top: 2px;
  padding: 5px 9px;
  border: 1px solid color-mix(in srgb, var(--cn-danger) 35%, var(--cn-card-border));
  border-radius: 8px;
  background: transparent;
  color: var(--cn-danger);
  font: inherit;
  font-size: 11px;
  cursor: pointer;
}

.cn-compose-timeline {
  flex: none;
  padding: 0 18px 10px;
}

.cn-compose-ruler {
  display: flex;
  justify-content: space-between;
  padding: 0 2px 5px;
  color: var(--cn-dim);
  font-size: 10px;
  font-variant-numeric: tabular-nums;
}

.cn-compose-track {
  display: flex;
  gap: 4px;
  min-height: 74px;
  padding: 8px;
  border: 1px solid var(--cn-card-border);
  border-radius: 14px;
  background: color-mix(in srgb, var(--cn-text) 3%, transparent);
}

.cn-compose-clip {
  position: relative;
  display: flex;
  min-width: 74px;
  flex-direction: column;
  align-items: flex-start;
  justify-content: center;
  gap: 2px;
  overflow: hidden;
  padding: 6px 10px;
  border: 1px solid color-mix(in srgb, var(--cn-accent) 28%, var(--cn-card-border));
  border-radius: 9px;
  background: color-mix(in srgb, var(--cn-accent) 12%, transparent);
  color: var(--cn-text);
  font: inherit;
  text-align: left;
  cursor: grab;
}

.cn-compose-clip.is-selected {
  border-color: color-mix(in srgb, var(--cn-accent) 78%, white);
  box-shadow: inset 0 0 0 1px color-mix(in srgb, var(--cn-accent) 55%, transparent);
}

.cn-compose-clip.is-dragging {
  opacity: 0.45;
}

.cn-compose-clip-index {
  color: var(--cn-dim);
  font-size: 9px;
}

.cn-compose-clip-name {
  width: 100%;
  overflow: hidden;
  font-size: 11px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cn-compose-clip-time {
  color: var(--cn-muted);
  font-size: 9.5px;
  font-variant-numeric: tabular-nums;
}

.cn-compose-clip-handle {
  position: absolute;
  top: 50%;
  width: 4px;
  height: 24px;
  border-radius: 2px;
  background: color-mix(in srgb, var(--cn-text) 28%, transparent);
  transform: translateY(-50%);
}

.cn-compose-clip-handle.is-left { left: 3px; }
.cn-compose-clip-handle.is-right { right: 3px; }

.cn-compose-foot {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 18px 14px;
  border-top: 1px solid var(--cn-card-border);
  color: var(--cn-dim);
  font-size: 11px;
}

.cn-compose-foot > div {
  display: flex;
  gap: 8px;
}

.cn-compose-foot button {
  height: 32px;
  padding: 0 14px;
  border: 1px solid var(--cn-card-border);
  border-radius: 999px;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 12px;
  cursor: pointer;
}

.cn-compose-foot button.is-primary {
  border-color: color-mix(in srgb, var(--cn-accent) 72%, white);
  background: color-mix(in srgb, var(--cn-accent) 78%, #1b2d60);
  color: #fff;
}

.cn-compose-foot button:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.cn-compose-enter-active,
.cn-compose-leave-active {
  transition: opacity 180ms ease;
}

.cn-compose-enter-active .cn-compose-dialog,
.cn-compose-leave-active .cn-compose-dialog {
  transition: transform 260ms cubic-bezier(0.2, 0.85, 0.3, 1), opacity 180ms ease;
}

.cn-compose-enter-from,
.cn-compose-leave-to {
  opacity: 0;
}

.cn-compose-enter-from .cn-compose-dialog,
.cn-compose-leave-to .cn-compose-dialog {
  opacity: 0;
  transform: translateY(14px) scale(0.94);
}

@media (max-width: 760px) {
  .cn-compose-main {
    grid-template-columns: 1fr;
  }

  .cn-compose-settings {
    max-height: 240px;
    padding: 0 16px 12px;
    border-top: 1px solid var(--cn-card-border);
    border-left: 0;
  }

  .cn-compose-foot > span {
    display: none;
  }

  .cn-compose-foot {
    justify-content: flex-end;
  }
}
</style>
