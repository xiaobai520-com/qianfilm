<script setup lang="ts">
const props = defineProps<{
  label: string
  kind: '视频' | '音频' | '字幕'
  selected: boolean
  canTrim: boolean
}>()

const emit = defineEmits<{
  select: []
  grab: [event: PointerEvent, mode: 'move' | 'start' | 'end']
  nudge: [edge: 'start' | 'end', seconds: number]
}>()

function grabClip(event: PointerEvent) {
  // Preventing the default pointer action also prevents the button from
  // taking focus. Audio shortcuts need focus to follow the selected clip.
  if (props.kind === '音频' && event.button === 0) {
    (event.currentTarget as HTMLButtonElement).focus({ preventScroll: true })
  }
  emit('grab', event, 'move')
}

function nudge(event: KeyboardEvent, edge: 'start' | 'end') {
  const direction = event.key === 'ArrowLeft' ? -1 : event.key === 'ArrowRight' ? 1 : 0
  if (!direction) return
  event.preventDefault()
  emit('nudge', edge, direction * (event.shiftKey ? 0.5 : 1 / 24))
}
</script>

<template>
  <div class="timeline-clip-frame" :class="{ selected }">
    <button type="button" class="timeline-clip" :aria-label="label" :aria-pressed="selected" :title="label"
      @pointerdown.stop.prevent="grabClip" @click.stop="emit('select')">
      <slot />
    </button>
    <template v-if="canTrim && (kind === '视频' || selected)">
      <button type="button" class="timeline-trim trim-start" :aria-label="`调整${kind}片段开始位置`" :title="`拖动左端调整${kind}时长`"
        @pointerdown.stop.prevent="emit('grab', $event, 'start')" @click.stop="emit('select')" @keydown="nudge($event, 'start')" />
      <button type="button" class="timeline-trim trim-end" :aria-label="`调整${kind}片段结束位置`" :title="`拖动右端调整${kind}时长`"
        @pointerdown.stop.prevent="emit('grab', $event, 'end')" @click.stop="emit('select')" @keydown="nudge($event, 'end')" />
    </template>
  </div>
</template>

<style scoped>
.timeline-clip-frame { position: absolute; min-width: 2px; touch-action: none; }
.timeline-clip-frame.selected { z-index: 3; }
.timeline-clip {
  position: absolute; inset: 0; box-sizing: border-box; width: 100%; height: 100%; padding: 0;
  overflow: hidden; border: 1px solid #424242; border-radius: 4px; background: var(--clip-background, #3d4550);
  color: #fff; font: inherit; text-align: left; white-space: nowrap; cursor: grab; touch-action: none; user-select: none;
}
.timeline-clip:active { cursor: grabbing; }
.selected .timeline-clip { border-color: #eee; }
.timeline-clip-frame > .timeline-trim {
  position: absolute; z-index: 1; top: 0; bottom: 0; box-sizing: border-box;
  width: min(var(--timeline-trim-width, 16px), 40%); min-width: 0; min-height: 0; display: grid; place-items: center;
  appearance: none; padding: 0; border: 0; border-radius: 0; background: transparent; box-shadow: none; cursor: ew-resize; touch-action: none;
  opacity: .48;
}
.timeline-clip-frame:hover .timeline-trim, .selected .timeline-trim, .timeline-trim:focus-visible { opacity: 1; }
.timeline-trim::before { content: ''; width: min(var(--timeline-trim-marker, 4px), 100%); height: min(20px, 65%); border-radius: 3px; background: #fff; box-shadow: 0 0 3px #000; }
.timeline-trim:hover::before, .timeline-trim:focus-visible::before { background: #89d1ff; }
.trim-start { left: 0; }
.trim-end { right: 0; }
</style>
