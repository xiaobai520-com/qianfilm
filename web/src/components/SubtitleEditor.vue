<script setup lang="ts">
import { computed, defineAsyncComponent, ref, watch } from 'vue'
import { mediaUrl } from '@/utils/media'
import { exportUrl, openEpisodeMerge, type EpisodeMergeDraft } from '@/api/workspace'
import { lookupWork, publishWork, setVisibility, type GalleryWork } from '@/api/gallery'
import { toast } from '@/composables/toast'
import type { Episode, MediaRef, Project } from '@/types'
import SegmentSubtitleWorkspace from '@/components/SegmentSubtitleWorkspace.vue'
import DeliveryPanel from '@/components/DeliveryPanel.vue'
import { t } from '@/i18n'

const EpisodeMergeWorkspace = defineAsyncComponent(() => import('./EpisodeMergeWorkspace.vue'))

/** video/image 既可能是裸路径也可能是 MediaRef，取 url 统一走这里 */
function refUrl(value: MediaRef | string | undefined): string {
  if (!value) return ''
  return mediaUrl(typeof value === 'string' ? value : value.url)
}

const props = defineProps<{
  project: Project
  episode: Episode
  selectedId: string
  busy: boolean
}>()

const emit = defineEmits<{
  (e: 'select', id: string): void
  (e: 'updated', project: Project): void
  (e: 'render'): void
  (e: 'shots'): void
  (e: 'job', kind: string, input: Record<string, unknown>, msg: string): void
}>()

const disabled = computed(() => props.busy || props.project.archived)
const segmentEditor = ref<InstanceType<typeof SegmentSubtitleWorkspace>>()
const deliveryPanel = ref<InstanceType<typeof DeliveryPanel>>()
const captionDraft = computed(() => Boolean(segmentEditor.value?.hasDraft()))

const shots = computed(() => props.episode.shots || [])
/** 原版 ready：每镜都有视频，且剧本/资产已确认（画布模式豁免） */
const readyCount = computed(() => shots.value.filter((entry) => refUrl(entry.video)).length)
const ready = computed(() => {
  if (!shots.value.length || readyCount.value !== shots.value.length) return false
  if (props.project.creationMode === 'canvas') return true
  return Boolean(props.episode.scriptConfirmed && props.episode.assetsConfirmed)
})


/* ---------------- 导出 ---------------- */

const srtUrl = computed(() => exportUrl(props.project.id, 'srt', props.episode.id))
const scriptUrl = computed(() => exportUrl(props.project.id, 'script'))
/** 下载视频走同源导出端点（后端吐 attachment + filename=xxx.mp4）。
 *
 *  为什么不能直接 <a href="媒体地址">：
 *   - 成片地址可能是跨域 COS 直链，download 属性会被浏览器忽略；
 *   - 也可能是 /media/xxx.mp4，而 Vite dev（只代理 /qianapi）或线上 nginx
 *     没代理该前缀时，请求会落回 SPA 的 index.html —— 于是「下载视频」
 *     存下来的是 .htm 文件，「预览成片」是一张空白页。
 *  同源端点由后端从本地缓存/云端回源真实文件，这两种情况都不会再出现。 */
const videoDownloadUrl = computed(() => exportUrl(props.project.id, 'video', props.episode.id))

const exportInfo = computed(() => {
  const ex = props.episode.export as (Record<string, unknown> | null) | undefined
  if (!ex) return null
  return {
    video: String(ex.url || ex.video || ''),
    subtitle: String(ex.subtitle || ''),
  }
})

/** 预览走同源导出端点，只多一个 inline=1：后端把 Content-Disposition
 *  换成 inline，浏览器就会直接播放而不是触发下载。
 *  没有成片地址时给空串，模板里据此隐藏按钮，避免 <a href=""> 变成
 *  「下载当前页面」——那正好会存出一个 .htm 文件。 */
const videoPreviewUrl = computed(() =>
  exportInfo.value?.video ? `${videoDownloadUrl.value}&inline=1` : '',
)

/** 有没有可播放的成片（决定预览/下载按钮是否出现） */
const hasVideo = computed(() => Boolean(exportInfo.value?.video))

/** 当前生效的字幕方式。后端 DeliverySettings 的默认值也是 burn，
 *  所以没保存过设置时同样是「烧进画面」。这一行是为了让用户一眼看出
 *  成片到底带不带字幕 —— 之前「字幕预览有、成片没有」就是这么产生的：
 *  默认走 sidecar，只额外给一个 .srt，视频本身是干净画面。 */
const subtitleModeText = computed(() => {
  const d = props.episode.delivery as Record<string, unknown> | undefined
  const mode = String(d?.subtitleMode || 'burn')
  return mode === 'sidecar' ? t('不烧字幕（另出 SRT）') : t('烧进画面')
})

/** 字幕是否会烧进成片（false = 只出 SRT，视频本身干净） */
const subtitleBurned = computed(() => {
  const d = props.episode.delivery as Record<string, unknown> | undefined
  return String(d?.subtitleMode || 'burn') !== 'sidecar'
})

function renderEpisode() {
  if (disabled.value || !ready.value) return
  if (captionDraft.value || deliveryPanel.value?.hasDraft()) {
    toast(t('本集有未保存的字幕或声音设置'), true)
    return
  }
  emit('render')
}

const mergeDialog = ref<HTMLDialogElement>()
const shareDialog = ref<HTMLDialogElement>()
const mergeIds = ref<string[]>([])
const mergeBusy = ref(false)
const mergeDraft = ref<EpisodeMergeDraft>()
const mergeWorkspace = ref<InstanceType<typeof EpisodeMergeWorkspace>>()
const shareIds = ref<string[]>([])
const shareScript = ref(false)
const shareBusy = ref(false)
const publishedWorks = ref<Record<string, GalleryWork>>({})

function exportedVideo(episode: Episode) {
  return episode.export?.video || episode.export?.url || ''
}

function canImport(episode: Episode) {
  const shots = episode.shots ?? []
  return Boolean(exportedVideo(episode) || (shots.length > 0 && shots.every((shot) => shot.video && shot.duration > 0)))
}

async function startMerge() {
  if (mergeBusy.value || mergeIds.value.length < 2 || mergeIds.value.length > 40) return
  mergeBusy.value = true
  try {
    const draft = await openEpisodeMerge(props.project.id, mergeIds.value)
    mergeDialog.value?.close()
    mergeDraft.value = draft
  } catch (err) {
    toast(err instanceof Error ? err.message : t('导入分集失败'), true)
  } finally {
    mergeBusy.value = false
  }
}

const shareable = computed(() => props.project.episodes.filter((episode) => exportedVideo(episode)))
const selectedForShare = computed(() => shareable.value.filter((episode) => shareIds.value.includes(episode.id)))
const currentPublished = computed(() => publishedWorks.value[props.episode.id]?.visibility === 'public')

async function openShare() {
  shareIds.value = exportedVideo(props.episode) ? [props.episode.id] : []
  shareScript.value = false
  shareDialog.value?.showModal()
  shareBusy.value = true
  try {
    const work = await lookupWork(props.project.id, props.episode.id)
    if (work) {
      publishedWorks.value = { ...publishedWorks.value, [props.episode.id]: work }
      shareScript.value = Boolean(work.scriptPublished)
    }
  } catch { /* A listing failure does not prevent publishing an exported episode. */ }
  finally { shareBusy.value = false }
}

function publishEpisode(project: Project, episode: Episode, script: boolean, existing?: GalleryWork) {
  const base = project.title?.trim()
  const ep = episode.title?.trim()
  const cover = episode.shots?.find((shot) => shot.image)?.image
  return publishWork({
    projectId: project.id, episodeId: episode.id,
    title: Array.from(existing?.title || (base && ep ? `${base} · ${ep}` : base || ep || t('未命名作品'))).slice(0, 160).join(''),
    description: existing?.description || '', shareScript: script,
    cover: existing?.cover || refUrl(cover as MediaRef | string | undefined), video: exportedVideo(episode),
    ratio: project.ratio, visibility: 'public',
  })
}

async function publishSelected() {
  const selection = selectedForShare.value
  if (shareBusy.value || !selection.length || (shareScript.value && selection.some((episode) => !episode.script?.trim()))) return
  shareBusy.value = true
  const script = shareScript.value
  const project = props.project
  let count = 0
  try {
    for (const episode of selection) {
      const existing = publishedWorks.value[episode.id] || await lookupWork(project.id, episode.id)
      const work = await publishEpisode(project, episode, script, existing ?? undefined)
      publishedWorks.value = { ...publishedWorks.value, [episode.id]: work }
      count++
    }
    shareDialog.value?.close()
    toast(t('已公开 {0} 集', count))
  } catch (err) {
    toast(`${count ? `${t('已公开 {0} 集', count)} · ` : ''}${err instanceof Error ? err.message : t('公开失败')}`, true)
  } finally {
    shareBusy.value = false
  }
}

async function unpublishCurrent() {
  const work = publishedWorks.value[props.episode.id]
  if (shareBusy.value || !work || !currentPublished.value) return
  shareBusy.value = true
  try {
    publishedWorks.value = { ...publishedWorks.value, [props.episode.id]: await setVisibility(work.id, 'private') }
    shareDialog.value?.close()
    toast(t('已从广场撤下'))
  } catch (err) {
    toast(err instanceof Error ? err.message : t('同步失败'), true)
  } finally { shareBusy.value = false }
}

watch(() => exportedVideo(props.episode), async (video) => {
  if (!video || props.project.archived) return
  const project = props.project
  const episode = props.episode
  try {
    const work = await lookupWork(project.id, episode.id)
    if (work?.visibility === 'public' && work.video !== video) {
      const updated = await publishEpisode(project, episode, Boolean(work.scriptPublished), work)
      publishedWorks.value = { ...publishedWorks.value, [episode.id]: updated }
    }
  } catch (err) {
    toast(err instanceof Error ? err.message : t('同步失败'), true)
  }
})
</script>

<template>
  <SegmentSubtitleWorkspace
    ref="segmentEditor"
    :project="project"
    :episode="episode"
    :selected-id="selectedId"
    :busy="busy"
    :merge-active="Boolean(mergeDraft)"
    @select="emit('select', $event)"
    @updated="emit('updated', $event)"
    @add-merge-music="mergeWorkspace?.addLibraryMusic($event)"
    @job="(kind, input, message) => emit('job', kind, input, message)"
  >
    <template #empty>
      <div class="empty subtitle-empty">
        <h3>{{ t('先准备镜头，再调整字幕') }}</h3>
        <button class="btn" type="button" @click="emit('shots')">{{ t('前往镜头视频') }}</button>
      </div>
    </template>

    <template #export-script>
      <a class="btn small" :href="scriptUrl" download>{{ t('导出剧本') }}</a>
      <button type="button" :disabled="disabled" @click="openShare">{{ t('公开到广场') }}</button>
    </template>

    <template #merge>
      <button v-if="project.creationMode !== 'canvas' && project.episodes.length > 1" type="button" :disabled="disabled || !!mergeDraft"
        @click="mergeIds = []; mergeDialog?.showModal()">{{ t('合并视频') }}</button>
    </template>

    <template #merged-timeline="{ previewTarget, inspectorTarget }">
      <EpisodeMergeWorkspace v-if="mergeDraft" ref="mergeWorkspace" :project-id="project.id" :draft="mergeDraft" :preview-target="previewTarget" :inspector-target="inspectorTarget" @close="mergeDraft = undefined" />
    </template>

    <template #sound>
      <DeliveryPanel ref="deliveryPanel" :project="project" :episode="episode" :busy="disabled" @updated="emit('updated', $event)" />
      <section class="tm-export-panel">
        <div>
          <h3>{{ t('成片') }}</h3>
          <p>{{ `${project.ratio} · MP4 / 24fps · 已就绪 ${readyCount}/${shots.length} 个视频 · 字幕：${subtitleModeText}` }}</p>
          <small v-if="!subtitleBurned">
            {{ t('当前成片不带字幕，可在基础设置里改为「字幕烧进画面」。') }}
          </small>
        </div>

        <div class="actions">
          <a class="btn" :href="srtUrl" download>{{ t('下载字幕 SRT') }}</a>
          <button class="btn primary" type="button" :disabled="!ready || disabled" @click="renderEpisode">
            {{ exportInfo ? t('重新合成并预览') : t('合成并预览') }}
          </button>
          <template v-if="hasVideo">
            <a class="btn" :href="videoPreviewUrl" target="_blank" rel="noopener">{{ t('预览成片') }}</a>
            <a class="btn" :href="videoDownloadUrl">{{ t('下载视频') }}</a>
            <a v-if="exportInfo?.subtitle" class="btn" :href="mediaUrl(exportInfo.subtitle)"
              :title="t('SRT 字幕文件，用播放器或记事本打开；它不是视频。')" download>{{ t('下载同步字幕') }}</a>
          </template>
          <small v-else-if="exportInfo">{{ t('成片地址缺失，请重新合成后再预览或下载。') }}</small>
        </div>
      </section>
    </template>
  </SegmentSubtitleWorkspace>
  <dialog ref="mergeDialog" class="episode-action-dialog" aria-labelledby="merge-dialog-title" @cancel="mergeBusy && $event.preventDefault()">
    <form @submit.prevent="startMerge">
      <h3 id="merge-dialog-title">{{ t('合并视频') }}</h3>
      <p>{{ t('选择要导入的分集。优先导入已合成的成片，未合成时导入已完成的镜头视频。') }}</p>
      <fieldset :disabled="mergeBusy" class="episode-action-list">
        <legend>{{ t('全部分集') }}</legend>
        <label v-for="(item, i) in project.episodes" :key="item.id">
          <input v-model="mergeIds" type="checkbox" :value="item.id" :disabled="!canImport(item)" />
          <span>{{ i + 1 }}. {{ item.title }}</span>
          <small v-if="!canImport(item)">{{ t('视频未就绪') }}</small>
        </label>
      </fieldset>
      <div class="actions">
        <button class="btn" type="button" :disabled="mergeBusy" @click="mergeDialog?.close()">{{ t('取消') }}</button>
        <button class="btn primary" type="submit" :disabled="mergeBusy || mergeIds.length < 2 || mergeIds.length > 40">{{ t('导入剪辑') }} · {{ mergeIds.length }}</button>
      </div>
    </form>
  </dialog>
  <dialog ref="shareDialog" class="episode-action-dialog" aria-labelledby="share-dialog-title" @cancel="shareBusy && $event.preventDefault()">
    <form @submit.prevent="publishSelected">
      <h3 id="share-dialog-title">{{ t('公开到广场') }}</h3>
      <fieldset :disabled="shareBusy" class="episode-action-list">
        <legend>{{ t('选择公开分集') }}</legend>
        <label v-for="(item, i) in project.episodes" :key="item.id">
          <input v-model="shareIds" type="checkbox" :value="item.id" :disabled="!exportedVideo(item)" />
          <span>{{ i + 1 }}. {{ item.title }}</span>
          <small v-if="!exportedVideo(item)">{{ t('尚未合成成片') }}</small>
        </label>
      </fieldset>
      <fieldset :disabled="shareBusy" class="episode-action-options">
        <legend>{{ t('公开内容') }}</legend>
        <label><input v-model="shareScript" type="radio" name="share-mode" :value="false" />{{ t('只公开视频') }}</label>
        <label><input v-model="shareScript" type="radio" name="share-mode" :value="true" />{{ t('同时公开剧本和视频') }}</label>
        <small v-if="shareScript && selectedForShare.some((item) => !item.script?.trim())">{{ t('部分所选分集还没有剧本，可取消选择或改为只公开视频。') }}</small>
      </fieldset>
      <div class="actions">
        <button v-if="currentPublished" class="btn" type="button" :disabled="shareBusy" @click="unpublishCurrent">{{ t('撤下本集') }}</button>
        <button class="btn" type="button" :disabled="shareBusy" @click="shareDialog?.close()">{{ t('取消') }}</button>
        <button class="btn primary" type="submit" :disabled="shareBusy || !selectedForShare.length || (shareScript && selectedForShare.some((item) => !item.script?.trim()))">{{ t('确认公开') }}</button>
      </div>
    </form>
  </dialog>
</template>

<style scoped>
.subtitle-empty {
  align-self: start;
  margin: 12px;
}
.episode-action-dialog { width: min(480px, calc(100vw - 24px)); max-height: 85dvh; box-sizing: border-box; overflow: auto; padding: 18px; color: var(--text, #eee); background: var(--panel, #181818); border: 1px solid var(--border, #444); border-radius: 12px; }
.episode-action-dialog::backdrop { background: #0009; }
.episode-action-dialog form { display: grid; gap: 12px; }
.episode-action-dialog h3, .episode-action-dialog p { margin: 0; }
.episode-action-dialog fieldset { border: 1px solid var(--border, #444); min-width: 0; margin: 0; padding: 8px 10px; }
.episode-action-dialog label { display: flex; align-items: center; gap: 8px; min-height: 28px; }
.episode-action-dialog input { width: auto; flex: none; }
.episode-action-dialog small { color: var(--dim, #aaa); }
.episode-action-list { max-height: 42dvh; overflow: auto; }
.episode-action-list small { margin-left: auto; }
.episode-action-dialog .actions { justify-content: flex-end; flex-wrap: wrap; }
</style>
