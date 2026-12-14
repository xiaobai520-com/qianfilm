<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { patchDelivery, uploadMedia } from '@/api/workspace'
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

interface Track {
  name?: string
  url?: string
  start?: number
  sourceStart?: number
  duration?: number
  fadeIn?: number
  fadeOut?: number
  volume?: number
  loop?: boolean
}

interface Settings {
  resolution: number
  subtitleMode: 'sidecar' | 'burn'
  originalVolume: number
  voice: Track | null
  music: Track | null
}

/** 对应原版 deliverySettings()：缺失值按默认填 */
function readSettings(episode = props.episode): Settings {
  const d = episode.delivery ?? {}
  const voice = d.voice as Track | undefined
  const music = d.music as Track | undefined
  return {
    resolution: Number(d.resolution || 720),
    // 默认「烧进画面」：字幕预览里看得到，成片就该有字幕。
    // 独立 SRT 依然会一并导出，「下载同步字幕」拿到的就是它。
    subtitleMode: (d.subtitleMode === 'sidecar' ? 'sidecar' : 'burn') as Settings['subtitleMode'],
    originalVolume: d.originalVolume === undefined ? 1 : Number(d.originalVolume),
    voice: voice ? { ...voice } : null,
    music: music ? { ...music } : null,
  }
}

const settings = ref<Settings>(readSettings())
const savedSettings = computed(() => JSON.stringify(readSettings()))

watch(savedSettings, () => {
  settings.value = readSettings()
})

defineExpose({ hasDraft: () => working.value || JSON.stringify(settings.value) !== savedSettings.value })

const resolutions: [number, string][] = [
  [720, '720p'],
  [1080, '1080p'],
  [1440, '2K · 1440p'],
  [2160, '4K · 2160p'],
]

async function save() {
  if (disabled.value) return
  const episodeId = props.episode.id
  const { voice, music } = settings.value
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

/* ---------------- 音轨上传 / 移除 ---------------- */

const fileInput = ref<HTMLInputElement | null>(null)
const pendingKind = ref<'voice' | 'music'>('voice')

function pick(kind: 'voice' | 'music') {
  if (disabled.value) return
  pendingKind.value = kind
  fileInput.value?.click()
}

async function onFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file || disabled.value) return
  if (file.size > 16 * 1024 * 1024) {
    toast(t('音频文件不能超过 16 MB'), true)
    return
  }
  const kind = pendingKind.value
  working.value = true
  try {
    const { url } = await uploadMedia('audio', file)
    settings.value[kind] = {
      name: file.name,
      url,
      start: 0,
      sourceStart: 0,
      duration: 0,
      fadeIn: 0,
      fadeOut: 0,
      volume: 1,
      loop: false,
    }
    toast(kind === 'voice' ? '旁白已上传，记得保存设置' : '配乐已上传，记得保存设置')
  } catch (err) {
    toast(err instanceof Error ? err.message : '上传失败', true)
  } finally {
    working.value = false
  }
}

function remove(kind: 'voice' | 'music') {
  settings.value[kind] = null
}

const tracks = computed(() =>
  (['voice', 'music'] as const).map((kind) => ({
    kind,
    label: kind === 'voice' ? '旁白' : '配乐',
    track: settings.value[kind],
  })),
)
</script>

<template>
  <section class="settings-card delivery-panel">
    <h3>{{ t('声音与成片设置') }}</h3>
    <p>{{ t('上传录制好的旁白和配乐；合成时按时间起点混音。MP3 / WAV，每个文件最多 16 MB、10 分钟。') }}</p>

    <form id="delivery-form" @submit.prevent="save">
      <div class="form-field two">
        <label
          >{{ t('导出尺寸') }}<select v-model.number="settings.resolution" name="resolution" data-dirty :disabled="disabled">
            <option v-for="[value, label] in resolutions" :key="value" :value="value">{{ label }}</option>
          </select>
        </label>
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

      <!-- 旁白 / 配乐两条 track，结构完全一致，只有「循环配乐」是配乐独有 -->
      <section v-for="{ kind, label, track } in tracks" :key="kind" class="delivery-track">
        <h4>{{ label }}</h4>
        <template v-if="track">
          <p>{{ track.name }}</p>
          <audio controls preload="metadata" :src="mediaUrl(track.url)" />
          <div class="form-field two">
            <label
              >{{ `${label}起点（秒）` }}<input
                v-model.number="track.start"
                :name="`${kind}Start`"
                type="number"
                min="0"
                max="600"
                step="0.001"
                data-dirty
                :disabled="disabled"
            /></label>
            <label
              >{{ `${label}响度` }}<input
                v-model.number="track.volume"
                :name="`${kind}Volume`"
                type="number"
                min="0"
                max="2"
                step="0.001"
                data-dirty
                :disabled="disabled"
            /></label>
          </div>
          <div class="form-field two">
            <label
              >{{ t('素材截取起点（秒）') }}<input
                v-model.number="track.sourceStart"
                :name="`${kind}SourceStart`"
                type="number"
                min="0"
                max="600"
                step="0.001"
                data-dirty
                :disabled="disabled"
            /></label>
            <label
              >{{ t('截取长度（秒，0 为剩余全部）') }}<input
                v-model.number="track.duration"
                :name="`${kind}Duration`"
                type="number"
                min="0"
                max="600"
                step="0.001"
                data-dirty
                :disabled="disabled"
            /></label>
            <label
              >{{ t('淡入（秒）') }}<input
                v-model.number="track.fadeIn"
                :name="`${kind}FadeIn`"
                type="number"
                min="0"
                max="10"
                step="0.001"
                data-dirty
                :disabled="disabled"
            /></label>
            <label
              >{{ t('淡出（秒）') }}<input
                v-model.number="track.fadeOut"
                :name="`${kind}FadeOut`"
                type="number"
                min="0"
                max="10"
                step="0.001"
                data-dirty
                :disabled="disabled"
            /></label>
          </div>
          <label v-if="kind === 'music'"
            ><input v-model="track.loop" name="musicLoop" type="checkbox" data-dirty :disabled="disabled" />{{ t('循环配乐至片尾') }}</label
          >
        </template>
        <p v-else>{{ t('尚未添加') }}</p>
        <div class="actions">
          <button type="button" class="btn small" :disabled="disabled" @click="pick(kind)">
            {{ track ? `替换${label}` : `上传${label}` }}
          </button>
          <button v-if="track" type="button" class="btn small" :disabled="disabled" @click="remove(kind)">
            {{ `移除${label}` }}
          </button>
        </div>
      </section>

      <button type="submit" class="btn primary" :disabled="disabled">{{ t('保存声音与导出设置') }}</button>
    </form>

    <small>{{ t('导出尺寸调整不会补回源视频缺失的细节。声音和烧录字幕请在下载的成片中核对。') }}</small>

    <Teleport to="body">
      <input ref="fileInput" type="file" accept="audio/mpeg,audio/wav,audio/*" hidden @change="onFile" />
    </Teleport>
  </section>
</template>
