<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import { t } from '@/i18n'
import { mediaFallback } from '@/utils/media'

const props = defineProps<{
  items: readonly { id: string; title: string; description: string; image: string; badge?: string; interactive?: boolean }[]
}>()
const emit = defineEmits<{ activate: [id: string] }>()
const selectedId = ref('')
const activeIndex = computed(() => Math.max(0, props.items.findIndex(({ id }) => id === selectedId.value)))
const AUTO_ADVANCE_MS = 5000
const mounted = ref(false)
const focused = ref(false)
const touching = ref(false)
const pageHidden = ref(false)
const stageEl = ref<HTMLElement>()
const enterFromLeft = ref(false)
const twoSlideSide = ref<'next' | 'prev'>('next')
let selectionVersion = 0
let timer: number | undefined
const autoAdvance = computed(() => mounted.value && props.items.length > 1 &&
  !focused.value && !touching.value && !pageHidden.value)

function updateVisibility() { pageHidden.value = document.hidden }

onMounted(() => {
  document.addEventListener('visibilitychange', updateVisibility)
  updateVisibility()
  mounted.value = true
})

onBeforeUnmount(() => {
  selectionVersion++
  window.clearTimeout(timer)
  document.removeEventListener('visibilitychange', updateVisibility)
})

watch([selectedId, autoAdvance], () => {
  window.clearTimeout(timer)
  if (autoAdvance.value) timer = window.setTimeout(() => step(1), AUTO_ADVANCE_MS)
})

function focusIn(event: FocusEvent) {
  focused.value = event.target instanceof Element && event.target.matches(':focus-visible')
}

function focusOut(event: FocusEvent) {
  if (!(event.relatedTarget instanceof Node) || !(event.currentTarget as HTMLElement).contains(event.relatedTarget)) focused.value = false
}

function recoverImage(event: Event) {
  const image = event.currentTarget as HTMLImageElement
  const fallback = mediaFallback(image.currentSrc)
  if (fallback && fallback !== image.getAttribute('src') && fallback !== image.currentSrc) image.src = fallback
}
watch(() => props.items, (items) => {
  if (!items.some(({ id }) => id === selectedId.value)) selectedId.value = items[0]?.id ?? ''
}, { immediate: true })

async function select(index: number, direction?: number) {
  const item = props.items[index]
  if (!item || item.id === selectedId.value) return
  const length = props.items.length
  const version = ++selectionVersion
  if (length === 2) {
    // The outgoing card uses the side opposite the incoming card.
    twoSlideSide.value = twoSlideSide.value === 'next' ? 'prev' : 'next'
  } else {
    const forward = (index - activeIndex.value + length) % length
    const fromLeft = direction === undefined ? forward > length / 2 : direction < 0
    if (fromLeft !== enterFromLeft.value) {
      enterFromLeft.value = fromLeft
      await nextTick()
      if (version !== selectionVersion || props.items[index]?.id !== item.id) return
      const offstage = stageEl.value?.querySelector('.banner-slide.is-away')
      // Resolve the new offstage position before promoting that card into view.
      offstage?.getBoundingClientRect()
    }
  }
  selectedId.value = item.id
}

function step(direction: number) {
  const length = props.items.length
  if (length > 1) void select((activeIndex.value + direction + length) % length, direction)
}

function position(index: number) {
  const relative = (index - activeIndex.value + props.items.length) % props.items.length
  if (relative === 0) return 'center'
  if (props.items.length === 2) return twoSlideSide.value
  if (relative === 1) return 'next'
  if (relative === props.items.length - 1) return 'prev'
  return 'away'
}

let start: { x: number; y: number } | undefined
let suppressClickUntil = 0

function startSwipe(event: TouchEvent) {
  touching.value = true
  const touch = event.touches[0]
  suppressClickUntil = 0
  start = event.touches.length === 1 && touch ? { x: touch.clientX, y: touch.clientY } : undefined
}

function endSwipe(event: TouchEvent) {
  touching.value = false
  const touch = event.changedTouches[0]
  if (!start || !touch) return
  const dx = touch.clientX - start.x
  const dy = touch.clientY - start.y
  start = undefined
  if (Math.abs(dx) < 36 || Math.abs(dx) <= Math.abs(dy)) return
  suppressClickUntil = performance.now() + 400
  step(dx < 0 ? 1 : -1)
}

function cancelSwipe() {
  start = undefined
  touching.value = false
}

function openSlide(index: number, event: MouseEvent) {
  if (event.detail > 0 && performance.now() < suppressClickUntil) return
  if (index === activeIndex.value) {
    const item = props.items[index]
    if (item && item.interactive !== false) emit('activate', item.id)
  } else {
    void select(index)
  }
}
</script>

<template>
  <section class="home-banners" :aria-label="t('首页推荐')" @keydown.left.prevent="step(-1)" @keydown.right.prevent="step(1)"
    @focusin="focusIn" @focusout="focusOut">
    <div ref="stageEl" class="banner-stage" :class="{ 'is-entering-left': enterFromLeft }"
      @touchstart.passive="startSwipe" @touchend.passive="endSwipe" @touchcancel="cancelSwipe">
      <button
        v-for="(item, index) in items"
        :key="item.id"
        type="button"
        class="banner-slide"
        :class="`is-${position(index)}`"
        :tabindex="index === activeIndex ? 0 : -1"
        :aria-hidden="position(index) === 'away' ? true : undefined"
        :aria-disabled="index === activeIndex && item.interactive === false ? true : undefined"
        @click="openSlide(index, $event)"
      >
        <img :src="item.image" alt="" decoding="async" draggable="false" @error="recoverImage" />
        <span class="banner-copy">
          <span v-if="item.badge" class="banner-badge">{{ item.badge }}</span>
          <strong>{{ t(item.title) }}</strong>
          <small>{{ t(item.description) }}</small>
        </span>
      </button>
      <template v-if="items.length > 1">
        <button class="banner-arrow is-prev" type="button" :aria-label="t('上一张推荐')" @click="step(-1)">
          <AppIcon name="chevron" />
        </button>
        <button class="banner-arrow is-next" type="button" :aria-label="t('下一张推荐')" @click="step(1)">
          <AppIcon name="chevron" />
        </button>
      </template>
    </div>
    <div v-if="items.length > 1" class="banner-controls">
      <div class="banner-pages" role="group" :aria-label="t('选择推荐内容')">
        <button
          v-for="(item, index) in items"
          :key="item.id"
          type="button"
          :aria-label="t(item.title)"
          :aria-current="activeIndex === index ? 'true' : undefined"
          @click="select(index)"
        />
      </div>
    </div>
  </section>
</template>

<style scoped>
.home-banners {
  --banner-width: 41.3%;
  /* The perspective pivot is the outer edge; keep it just inside the stage. */
  --banner-offset: 69%;
  --banner-angle: 20deg;
  --banner-slide-time: .62s;
  --banner-slide-ease: cubic-bezier(.22, .78, .22, 1);
  width: calc(100% - 2 * clamp(32px, 5vw, 96px));
  margin: 34px auto 0;
}

.banner-stage {
  --entry-sign: 1;
  position: relative;
  isolation: isolate;
  overflow: hidden;
  touch-action: pan-y;
}

.banner-stage::before {
  display: block;
  width: var(--banner-width);
  aspect-ratio: 21 / 9;
  content: '';
}

.banner-stage.is-entering-left { --entry-sign: -1; }

.banner-slide {
  --side-offset: 0%;
  --side-angle: 0deg;
  --side-width: 1;
  position: absolute;
  inset: 0 auto 0 calc((100% - var(--banner-width)) / 2);
  width: var(--banner-width);
  overflow: hidden;
  padding: 0;
  border: 1px solid rgba(255, 255, 255, 0.12);
  border-radius: 14px;
  background: #1c2636;
  text-align: left;
  user-select: none;
  transform: perspective(max(1200px, 100vw)) translateX(var(--side-offset)) rotateY(var(--side-angle)) scaleX(var(--side-width));
  transition:
    transform var(--banner-slide-time) var(--banner-slide-ease),
    transform-origin var(--banner-slide-time) var(--banner-slide-ease),
    opacity 0.36s ease, border-color 0.36s ease;
}

.banner-slide.is-center { z-index: 2; border-color: rgba(255, 255, 255, 0.32); }
html[data-theme='light'] .banner-slide { border-color: rgba(17, 22, 31, 0.126); background: #d2d8e3; }
html[data-theme='light'] .banner-slide.is-center { border-color: #11161f56; }
.banner-slide.is-prev { --side-offset: calc(-1 * var(--banner-offset)); --side-angle: var(--banner-angle); transform-origin: left center; z-index: 1; }
.banner-slide.is-next { --side-offset: var(--banner-offset); --side-angle: calc(-1 * var(--banner-angle)); transform-origin: right center; z-index: 1; }
.banner-slide:is(.is-prev, .is-next) { --side-width: .88; }
.banner-slide.is-away {
  --side-offset: calc(2 * var(--entry-sign) * var(--banner-offset));
  --side-angle: calc(-1 * var(--entry-sign) * var(--banner-angle));
  visibility: hidden;
  opacity: 0;
  pointer-events: none;
  transition: none;
}

.banner-slide img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: contain;
  filter: brightness(.62);
  transition: filter var(--banner-slide-time) var(--banner-slide-ease);
}

.banner-slide.is-center img { filter: brightness(1); }

.banner-slide::after {
  position: absolute;
  inset: 0;
  content: '';
  pointer-events: none;
  background: linear-gradient(to top, #040914b8, transparent 48%);
  opacity: 0;
  transition: opacity var(--banner-slide-time) var(--banner-slide-ease);
}
.banner-slide.is-center::after { opacity: 1; }

.banner-copy {
  position: absolute;
  z-index: 1;
  inset: auto 15px 18px;
  display: grid;
  gap: 5px;
  color: white;
  line-height: 1.4;
  transition: opacity 0.24s ease;
}

.banner-slide:not(.is-center) .banner-copy { opacity: 0; }
.banner-copy strong { font-size: clamp(17px, 2.1vw, 27px); }
.banner-copy small { color: #d5deeb; font-size: 12px; }
.banner-badge { justify-self: start; padding: 2px 7px; border-radius: 999px; background: #c3dcff32; color: #eef5ff; font-size: 11px; }
.banner-slide.is-center[aria-disabled='true'] { cursor: default; }

.banner-arrow {
  position: absolute;
  top: 50%;
  z-index: 3;
  display: grid;
  width: 33px;
  height: 33px;
  padding: 0;
  place-items: center;
  transform: translateY(-50%);
  border: 1px solid #ffffff45;
  border-radius: 50%;
  background: #121929aa;
  color: white;
  backdrop-filter: blur(6px);
}

.banner-arrow:hover { background: #243551ef; }
html[data-theme='light'] .banner-arrow { border-color: rgba(17, 22, 31, 0.284); background: #dee2ebaa; }
.banner-arrow .icon { width: 15px; height: 15px; }
.banner-arrow.is-prev .icon { transform: rotate(180deg); }
.banner-arrow.is-prev { left: calc(1% + 12px); }
.banner-arrow.is-next { right: calc(1% + 12px); }
.banner-slide:focus-visible { outline: 2px solid #a8cdff; outline-offset: -3px; }

.banner-controls { display: flex; justify-content: center; align-items: center; min-height: 24px; margin-top: 8px; }
.banner-pages { display: flex; gap: 5px; }
.banner-pages button {
  width: 17px;
  height: 14px;
  padding: 0;
  border: 0;
  background: transparent;
  color: #69798e;
  transition: width 0.24s ease;
}
.banner-pages button::before { display: block; width: 100%; height: 4px; border-radius: 4px; background: currentColor; content: ''; }
.banner-pages button[aria-current='true'] { width: 34px; color: #a8cdff; }
html[data-theme='light'] .banner-pages button[aria-current='true'] { color: #022555; }

@media (max-width: 600px) {
  .home-banners { --banner-width: 72%; --banner-offset: 18%; --banner-angle: 13deg; width: calc(100% - 28px); margin-top: 24px; }
  .banner-copy { inset: auto 12px 13px; }
  .banner-copy small { font-size: 11px; }
  .banner-arrow { width: 28px; height: 28px; }
  .banner-arrow.is-prev { left: 5px; }
  .banner-arrow.is-next { right: 5px; }
}

@media (prefers-reduced-motion: reduce) {
  .home-banners { --banner-slide-time: .28s; }
}
</style>
