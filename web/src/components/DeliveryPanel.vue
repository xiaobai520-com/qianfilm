<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { mediaFallback } from '@/utils/media'
import { patchDelivery, type DeliveryAudioTrack } from '@/api/workspace'
import { toast } from '@/composables/toast'
import type { Episode, Project } from '@/types'
import { t } from '@/i18n'

const props = defineProps<{
  project: Project
  episode: Episode
  busy: boolean
}>()

const emit = defineEmits<{
  (e: 'updated', project: Project): void
}>()

const working = ref(false)
const disabled = computed(() => props.busy || props.project.archived || working.value)

interface Settings {
  resolution: number
  subtitleMode: 'sidecar' | 'burn'
  originalVolume: number
}

/** 对应原版 deliverySettings()：缺失值按默认填 */
function readSettings(episode = props.episode): Settings {
  const d = episode.delivery ?? {}
  return {
    resolution: Number(d.resolution || 720),
    // 默认「烧进画面」：字幕预览里看得到，成片就该有字幕。
    // 独立 SRT 依然会一并导出，「下载同步字幕」拿到的就是它。
    subtitleMode: (d.subtitleMode === 'sidecar' ? 'sidecar' : 'burn') as Settings['subtitleMode'],
    originalVolume: d.originalVolume === undefined ? 1 : Number(d.originalVolume),
  }
}

const settings = ref<Settings>(readSettings())
const savedSettings = computed(() => JSON.stringify(readSettings()))

watch(savedSettings, () => {
  settings.value = readSettings()
})

defineExpose({ hasDraft: () => working.value || JSON.stringify(settings.value) !== savedSettings.value })

async function save() {
  if (disabled.value) return
  const episodeId = props.episode.id
  const voice = props.episode.delivery?.voice as DeliveryAudioTrack | undefined
  const music = props.episode.delivery?.music as DeliveryAudioTrack | undefined
  working.value = true
  try {
    const project = await patchDelivery(props.project.id, episodeId, props.project.revision, {
      ...settings.value,
      subtitleStyle: props.episode.delivery?.subtitleStyle,
      voice: voice ? { ...voice, url: mediaFallback(voice.url) } : undefined,
      music: music ? { ...music, url: mediaFallback(music.url) } : undefined,
    })
    const updated = project.episodes.find((episode) => episode.id === episodeId)
    if (updated) settings.value = readSettings(updated)
    emit('updated', project)
    toast(t('声音与导出设置已保存'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败', true)
  } finally {
    working.value = false
  }
}

</script>

<template>
  <section class="settings-card delivery-panel">
    <form id="delivery-form" @submit.prevent="save">
      <div class="form-field">
        <label
          >{{ t('字幕方式') }}<select v-model="settings.subtitleMode" name="subtitleMode" data-dirty :disabled="disabled">
            <option value="burn">{{ t('字幕烧进画面（另附 SRT）') }}</option>
            <option value="sidecar">{{ t('只出 SRT 文件（视频不带字幕）') }}</option>
          </select>
        </label>
      </div>

      <label
        >{{ t('视频原声响度（0 为静音，1 为原音量）') }}<input
          v-model.number="settings.originalVolume"
          :aria-label="t('视频原声响度')"
          name="originalVolume"
          type="number"
          min="0"
          max="2"
          step="0.001"
          data-dirty
          :disabled="disabled"
      /></label>

      <button type="submit" class="btn primary" :disabled="disabled">{{ t('保存声音与导出设置') }}</button>
    </form>

  </section>
</template>
