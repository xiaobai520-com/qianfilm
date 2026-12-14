/**
 * 镜头时间轴，原项目 editor-ui.js:11 track(e, id)。
 *
 *   section.tm-timeline[aria-label]
 *     > div.tm-track-heading > (strong + span)
 *     > div.tm-track > button.tm-clip[.selected] > (span + small + i)
 *     > label.tm-scrub-label > (output#tm-clock + input#tm-scrub)
 */
<script setup lang="ts">
import { computed, ref } from 'vue'
import { fmt, timestamp } from '@/utils/format'
import { timeline } from '@/utils/shot-core'
import type { Episode } from '@/types'
import { t } from '@/i18n'

const props = defineProps<{ episode: Episode; selectedId?: string }>()
const emit = defineEmits<{ (e: 'select', id: string): void; (e: 'seek', local: number): void }>()

const clips = computed(() => timeline(props.episode.shots))
const total = computed(() => clips.value.at(-1)?.end || 0)
const position = ref(0)

function onSeek(event: Event) {
  position.value = Number((event.target as HTMLInputElement).value) || 0
  emit('seek', position.value)
}
</script>

<template>
  <section class="tm-timeline" :aria-label="t('镜头时间轴')">
    <div class="tm-track-heading">
      <strong>{{ t('时间轴') }}</strong>
      <span>{{ fmt('{0} 个镜头 · {1}', episode.shots.length, timestamp(total)) }}</span>
    </div>
    <div class="tm-track">
      <button
        v-for="clip in clips"
        :key="clip.shot.id"
        type="button"
        class="tm-clip"
        :class="{ selected: clip.shot.id === selectedId }"
        :style="{ 'flex-grow': clip.shot.duration }"
        data-action="select-editor-shot"
        :data-id="clip.shot.id"
        :aria-label="fmt('选择镜头{0}', clip.index + 1)"
        @click="emit('select', clip.shot.id)"
      >
        <span>
          {{ String(clip.index + 1).padStart(2, '0') }} · {{ clip.shot.duration }}s{{
            (clip.shot as any).transition?.type && (clip.shot as any).transition.type !== 'cut' ? ' ↔' : ''
          }}
        </span>
        <small>{{ timestamp(clip.start).slice(3, 8) }} — {{ timestamp(clip.end).slice(3, 8) }}</small>
        <i :class="{ ready: clip.shot.video }">{{ clip.shot.video ? t('视频已就绪') : t('待生成 / 上传') }}</i>
      </button>
    </div>
    <label class="tm-scrub-label">
      {{ t('预览位置') }}
      <output id="tm-clock">{{ timestamp(position) }}</output>
      <input
        id="tm-scrub"
        type="range"
        min="0"
        :max="total"
        step="0.01"
        :value="position"
        :aria-label="t('预览时间轴')"
        @input="onSeek"
      />
    </label>
  </section>
</template>
