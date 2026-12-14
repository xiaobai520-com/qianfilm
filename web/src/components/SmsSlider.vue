<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import http from '@/api/http'
import { t } from '@/i18n'

/**
 * 短信验证码的滑块认证。
 *
 * 交互：按住滑块拖动，松手即验证。拼图位置按服务端返回的 width/height/
 * pieceSize/maxOffset 换算，不写死 320/126，避免后端调整后错位。
 * 父组件负责发送短信；失败时把 error 传回来，弹窗保持打开，用户可以直接
 * 换一张或重新拖动，而不是被关掉后从头点“获取验证码”。
 */
const props = defineProps<{
  phone: string
  flow: 'bonnie' | 'phone'
  busy?: boolean
  error?: string
}>()
const emit = defineEmits<{ close: []; verify: [answer: { id: string; offset: number }] }>()

type Puzzle = {
  id: string
  image: string
  piece: string
  top: number
  width?: number
  height?: number
  pieceSize?: number
  maxOffset?: number
}

const dialog = ref<HTMLDialogElement>()
const track = ref<HTMLElement>()
const puzzle = ref<Puzzle>()
const offset = ref(0)
const dragging = ref(false)
const fetching = ref(false)
const loading = ref(false)
const localError = ref('')
const hideExternalError = ref(false)
let controller: AbortController | undefined

const width = computed(() => puzzle.value?.width || 320)
const height = computed(() => puzzle.value?.height || 126)
const pieceSize = computed(() => puzzle.value?.pieceSize || 44)
const maxOffset = computed(() => puzzle.value?.maxOffset || Math.max(0, width.value - pieceSize.value))
const progress = computed(() => (maxOffset.value > 0 ? Math.max(0, Math.min(1, offset.value / maxOffset.value)) : 0))
const isBusy = computed(() => Boolean(props.busy) || loading.value)
const displayError = computed(() => localError.value || (hideExternalError.value ? '' : props.error || ''))
const pieceStyle = computed(() => ({
  left: `${(offset.value / width.value) * 100}%`,
  top: `${((puzzle.value?.top || 0) / height.value) * 100}%`,
  width: `${(pieceSize.value / width.value) * 100}%`,
}))
const handleStyle = computed(() => ({
  left: `${progress.value * 100}%`,
  transform: `translateX(-${progress.value * 100}%)`,
}))
const hint = computed(() => {
  if (fetching.value) return t('正在加载验证图片…')
  if (isBusy.value) return t('验证中…')
  if (offset.value > 0) return t('松开完成验证')
  return t('按住滑块拖动')
})

onMounted(() => {
  dialog.value?.showModal()
  void load()
})

onBeforeUnmount(() => {
  controller?.abort()
})

watch(() => props.phone, () => {
  if (dialog.value?.open) void load()
})

watch(() => props.error, (value) => {
  if (!value) return
  hideExternalError.value = false
  loading.value = false
})

watch(() => props.busy, (value) => {
  if (!value) loading.value = false
})

async function load() {
  controller?.abort()
  const ctl = new AbortController()
  controller = ctl
  fetching.value = true
  loading.value = false
  puzzle.value = undefined
  offset.value = 0
  localError.value = ''
  hideExternalError.value = true
  try {
    const { data } = await http.post(
      '/auth/sms-challenge',
      { phone: props.phone, flow: props.flow },
      { signal: ctl.signal },
    )
    if (ctl.signal.aborted) return
    puzzle.value = data as Puzzle
    await nextTick()
    track.value?.focus()
  } catch (err) {
    if (!ctl.signal.aborted) {
      localError.value = err instanceof Error ? err.message : t('验证图片加载失败')
    }
  } finally {
    if (!ctl.signal.aborted) fetching.value = false
  }
}

const HANDLE = 46

function updateFromClientX(clientX: number) {
  const el = track.value
  if (!el) return
  const rect = el.getBoundingClientRect()
  const travel = Math.max(1, rect.width - HANDLE)
  const ratio = Math.max(0, Math.min(1, (clientX - rect.left - HANDLE / 2) / travel))
  offset.value = Math.round(ratio * maxOffset.value)
}

function onPointerDown(event: PointerEvent) {
  if (isBusy.value || fetching.value || !puzzle.value) return
  event.preventDefault()
  dragging.value = true
  try {
    ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
  } catch {
    // Pointer capture can fail if the pointer already disappeared.
  }
  updateFromClientX(event.clientX)
}

function onPointerMove(event: PointerEvent) {
  if (!dragging.value) return
  event.preventDefault()
  updateFromClientX(event.clientX)
}

function onPointerUp(event: PointerEvent) {
  if (!dragging.value) return
  dragging.value = false
  try {
    ;(event.currentTarget as HTMLElement).releasePointerCapture(event.pointerId)
  } catch {
    // ignore
  }
  submit()
}

function onPointerCancel(event: PointerEvent) {
  dragging.value = false
  try {
    ;(event.currentTarget as HTMLElement).releasePointerCapture(event.pointerId)
  } catch {
    // ignore
  }
}

function onKeydown(event: KeyboardEvent) {
  if (isBusy.value || !puzzle.value) return
  if (event.key === 'ArrowLeft' || event.key === 'ArrowRight') {
    event.preventDefault()
    const step = event.shiftKey ? 10 : 1
    offset.value = Math.max(0, Math.min(maxOffset.value, offset.value + (event.key === 'ArrowRight' ? step : -step)))
  } else if (event.key === 'Home') {
    event.preventDefault()
    offset.value = 0
  } else if (event.key === 'End') {
    event.preventDefault()
    offset.value = maxOffset.value
  } else if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    submit()
  }
}

function submit() {
  if (isBusy.value || !puzzle.value || offset.value <= 0) return
  loading.value = true
  hideExternalError.value = false
  emit('verify', { id: puzzle.value.id, offset: offset.value })
}

function reload() {
  if (isBusy.value) return
  void load()
}

function close() {
  if (isBusy.value) return
  emit('close')
}
</script>

<template>
  <dialog ref="dialog" class="sms-slider" aria-labelledby="sms-slider-title" @cancel.prevent="close">
    <header class="sms-slider-head">
      <div>
        <h2 id="sms-slider-title">{{ t('安全验证') }}</h2>
        <p>{{ t('拖动滑块，将拼图对准缺口') }}</p>
      </div>
      <button class="sms-close" type="button" :disabled="isBusy" :aria-label="t('关闭')" @click="close">×</button>
    </header>

    <div class="sms-slider-body">
      <template v-if="puzzle">
        <div class="puzzle-image" :style="{ aspectRatio: `${width} / ${height}` }">
          <img :src="puzzle.image" alt="" draggable="false" />
          <img
            class="puzzle-piece"
            :src="puzzle.piece"
            alt=""
            draggable="false"
            :style="pieceStyle"
          />
        </div>

        <div
          ref="track"
          class="slider-track"
          :class="{ dragging, filled: offset > 0, busy: isBusy }"
          role="slider"
          tabindex="0"
          :aria-valuemin="0"
          :aria-valuemax="maxOffset"
          :aria-valuenow="offset"
          :aria-label="t('拼图位置')"
          :aria-disabled="isBusy || fetching"
          @pointerdown="onPointerDown"
          @pointermove="onPointerMove"
          @pointerup="onPointerUp"
          @pointercancel="onPointerCancel"
          @keydown="onKeydown"
        >
          <span class="slider-fill" :style="{ width: `${progress * 100}%` }" aria-hidden="true" />
          <span class="slider-handle" :style="handleStyle" aria-hidden="true">
            <span v-if="isBusy" class="spinner light" />
            <span v-else class="chev">››</span>
          </span>
        </div>

        <div class="slider-meta" aria-live="polite">
          <span>{{ hint }}</span>
          <button class="sms-link" type="button" :disabled="isBusy" @click="reload">{{ t('换一张') }}</button>
        </div>

        <p v-if="displayError" class="sms-error" role="alert">{{ displayError }}</p>
      </template>

      <div v-else-if="fetching" class="sms-loading">
        <span class="spinner" />
        <span>{{ t('正在加载验证图片…') }}</span>
      </div>

      <div v-else class="sms-loading sms-loading-error">
        <p role="alert">{{ displayError || t('验证图片加载失败') }}</p>
        <button class="sms-btn" type="button" @click="reload">{{ t('重试') }}</button>
      </div>
    </div>
  </dialog>
</template>

<style scoped>
.sms-slider {
  width: min(382px, calc(100vw - 28px));
  max-height: calc(100dvh - 28px);
  margin: auto;
  padding: 0;
  overflow: auto;
  border: 1px solid #2b3036;
  border-radius: 16px;
  background:
    radial-gradient(120% 80% at 50% -10%, rgba(224, 138, 88, 0.12), transparent 58%),
    linear-gradient(180deg, #16191d 0%, #0d0f12 100%);
  color: #f2f4f6;
  box-shadow: 0 28px 90px rgba(0, 0, 0, 0.62), inset 0 1px 0 rgba(255, 255, 255, 0.04);
  color-scheme: dark;
}

.sms-slider::backdrop {
  background: rgba(4, 5, 7, 0.72);
  backdrop-filter: blur(8px);
}

.sms-slider-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 18px 20px 0;
}

.sms-slider-head h2 {
  margin: 0;
  font-size: 18px;
  font-weight: 640;
  letter-spacing: -0.1px;
  color: #f2f4f6;
}

.sms-slider-head p {
  margin: 5px 0 0;
  font-size: 12px;
  line-height: 1.55;
  color: #8b939b;
}

.sms-close {
  flex: none;
  width: 30px;
  height: 30px;
  display: grid;
  place-items: center;
  padding: 0;
  border: 1px solid transparent;
  border-radius: 8px;
  background: transparent;
  color: #7f8790;
  font-size: 22px;
  line-height: 1;
  cursor: pointer;
  transition: color 0.15s, background 0.15s, border-color 0.15s;
}

.sms-close:hover:not(:disabled) {
  color: #f2f4f6;
  border-color: #343a41;
  background: #1a1d21;
}

.sms-close:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.sms-slider-body {
  padding: 14px 20px 18px;
}

.puzzle-image {
  position: relative;
  width: 100%;
  overflow: hidden;
  border: 1px solid rgba(255, 255, 255, 0.08);
  border-radius: 10px;
  background: #090b0e;
  box-shadow: inset 0 0 30px rgba(0, 0, 0, 0.35);
  user-select: none;
}

.puzzle-image img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
  pointer-events: none;
}

.puzzle-image .puzzle-piece {
  position: absolute;
  height: auto;
  filter: drop-shadow(0 5px 12px rgba(0, 0, 0, 0.58));
  will-change: left;
}

.slider-track {
  position: relative;
  height: 46px;
  margin-top: 14px;
  overflow: hidden;
  border: 1px solid #2b3036;
  border-radius: 10px;
  background: #0d0f12;
  box-shadow: inset 0 1px 3px rgba(0, 0, 0, 0.45);
  cursor: grab;
  touch-action: none;
  outline: none;
}

.slider-track:focus-visible {
  border-color: #c08a52;
  box-shadow: 0 0 0 3px rgba(192, 138, 82, 0.22);
}

.slider-track.dragging {
  cursor: grabbing;
}

.slider-track.busy {
  cursor: wait;
}

.slider-fill {
  position: absolute;
  inset: 0 auto 0 0;
  width: 0;
  background: linear-gradient(90deg, rgba(192, 138, 82, 0.12), rgba(224, 138, 88, 0.34));
  transition: width 0.08s linear;
}

.slider-track.dragging .slider-fill {
  transition: none;
}

.slider-handle {
  position: absolute;
  top: 3px;
  bottom: 3px;
  width: 46px;
  display: grid;
  place-items: center;
  border-radius: 8px;
  background: linear-gradient(180deg, #ffd7a3 0%, #e08a58 58%, #cf6b40 100%);
  box-shadow: 0 5px 16px rgba(207, 107, 64, 0.35), inset 0 1px 0 rgba(255, 255, 255, 0.35);
  color: #2a180b;
  transition: left 0.08s linear, transform 0.08s linear;
}

.slider-track.dragging .slider-handle {
  transition: none;
}

.slider-track.busy .slider-handle {
  opacity: 0.75;
}

.slider-handle .chev {
  font-size: 18px;
  font-weight: 700;
  letter-spacing: -2px;
  transform: translateX(-1px);
}

.slider-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 9px 2px 0;
  font-size: 11.5px;
  color: #7f8790;
}

.sms-link {
  padding: 0;
  border: 0;
  background: transparent;
  color: #c49563;
  font-size: 11.5px;
  cursor: pointer;
}

.sms-link:hover:not(:disabled) {
  color: #e0b57f;
  text-decoration: underline;
}

.sms-link:disabled {
  color: #5c646c;
  cursor: not-allowed;
}

.sms-error {
  margin: 11px 0 0;
  padding: 9px 11px;
  border: 1px solid rgba(255, 120, 96, 0.24);
  border-radius: 8px;
  background: rgba(255, 96, 72, 0.08);
  color: #ffb9a8;
  font-size: 11.5px;
  line-height: 1.55;
}

.sms-loading {
  min-height: 190px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
  color: #8b939b;
  font-size: 12.5px;
}

.sms-loading-error {
  flex-direction: column;
  text-align: center;
}

.sms-loading-error p {
  margin: 0;
  color: #ffb9a8;
  font-size: 12px;
  line-height: 1.6;
}

.sms-btn {
  height: 34px;
  padding: 0 16px;
  border: 1px solid #3a3027;
  border-radius: 8px;
  background: #1b1712;
  color: #e0b57f;
  font-size: 12px;
  cursor: pointer;
  transition: background 0.15s, border-color 0.15s;
}

.sms-btn:hover {
  background: #241d16;
  border-color: #5c4630;
}

.spinner {
  width: 16px;
  height: 16px;
  border: 2px solid rgba(224, 138, 88, 0.28);
  border-top-color: #e08a58;
  border-radius: 50%;
  animation: sms-spin 0.7s linear infinite;
}

.spinner.light {
  width: 15px;
  height: 15px;
  border-color: rgba(42, 24, 11, 0.25);
  border-top-color: #2a180b;
}

@keyframes sms-spin {
  to { transform: rotate(360deg); }
}

@media (max-width: 420px) {
  .sms-slider-head {
    padding: 16px 16px 0;
  }
  .sms-slider-body {
    padding: 12px 16px 16px;
  }
  .sms-slider-head h2 {
    font-size: 17px;
  }
}

@media (prefers-reduced-motion: reduce) {
  .slider-fill,
  .slider-handle,
  .sms-close,
  .sms-btn {
    transition: none;
  }
  .spinner {
    animation-duration: 1.6s;
  }
}
</style>
