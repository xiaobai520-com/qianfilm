<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { durationSummary, timeline } from '@/utils/shot-core'
import { mediaUrl } from '@/utils/media'
import { exportUrl, patchShot, shotOperation } from '@/api/workspace'
import { lookupWork, publishWork, setVisibility, type GalleryWork } from '@/api/gallery'
import { toast } from '@/composables/toast'
import { promptTextDialog } from '@/composables/confirm'
import { openContinuityDialog } from '@/composables/genDialogs'
import { openShotPlanDialog } from '@/composables/shotPlan'
import type { Episode, MediaRef, Project, Shot } from '@/types'
import SegmentSubtitleWorkspace from '@/components/SegmentSubtitleWorkspace.vue'
import DeliveryPanel from '@/components/DeliveryPanel.vue'
import { t } from '@/i18n'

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
  dubbing: boolean
}>()

const emit = defineEmits<{
  (e: 'select', id: string): void
  (e: 'updated', project: Project): void
  (e: 'render'): void
  (e: 'shots'): void
  (e: 'dub'): void
  (e: 'job', kind: string, input: Record<string, unknown>, msg: string): void
}>()

const editing = ref(false)
const disabled = computed(() => props.busy || props.project.archived || editing.value)
const segmentEditor = ref<InstanceType<typeof SegmentSubtitleWorkspace>>()
const deliveryPanel = ref<InstanceType<typeof DeliveryPanel>>()
const captionDraft = computed(() => Boolean(segmentEditor.value?.hasDraft()))

async function shotPlanAction() {
  if (disabled.value || captionDraft.value) return
  const choice = await openShotPlanDialog({
    project: props.project,
    episode: props.episode,
    kind: 'shot-layout',
  })
  if (!choice || disabled.value || captionDraft.value) return
  emit('job', 'shot-layout', choice, '分段编排已完成')
}

const shots = computed(() => props.episode.shots || [])
const shot = computed<Shot | undefined>(() => shots.value.find((s) => s.id === props.selectedId) || shots.value[0])

const summary = computed(() => durationSummary(props.project, props.episode))

function openDubbing() {
  segmentEditor.value?.openSound()
  emit('dub')
}

async function checkContinuity() {
  if (disabled.value || !shot.value) return
  let shotId = shot.value.id
  while (true) {
    const revision = props.project.revision
    const result = await openContinuityDialog({ episode: props.episode, shotId })
    if (!result || disabled.value) return
    shotId = result.shotId
    if (result.kind === 'select') continue

    const current = shots.value.find((entry) => entry.id === shotId)
    if (!current) return
    editing.value = true
    try {
      const project = await patchShot(props.project.id, props.episode.id, shotId, revision, {
        continuity: { ...current.continuity, ...result.continuity },
      })
      emit('updated', project)
      toast(t('连续性设定已保存，下次生成生效'))
    } catch (error) {
      toast(error instanceof Error ? error.message : t('保存失败'), true)
    } finally {
      editing.value = false
    }
    return
  }
}

/** 原版 ready：每镜都有视频，且剧本/资产已确认（画布模式豁免） */
const readyCount = computed(() => shots.value.filter((entry) => refUrl(entry.video)).length)
const ready = computed(() => {
  if (!shots.value.length || readyCount.value !== shots.value.length) return false
  if (props.project.creationMode === 'canvas') return true
  return Boolean(props.episode.scriptConfirmed && props.episode.assetsConfirmed)
})

const frames = computed(() => timeline(shots.value))
const totalSeconds = computed(() => frames.value.at(-1)?.end || 0)

async function pickToolShot(event: Event) {
  const input = event.target as HTMLSelectElement
  const next = input.value
  input.value = shot.value?.id || ''
  if (await segmentEditor.value?.confirmDiscard() !== false) emit('select', next)
}

async function shotSubtitleTool(operation: string, message: string) {
  const s = shot.value
  if (!s || disabled.value || captionDraft.value) return
  const owner = [props.project.id, props.episode.id]
  editing.value = true
  try {
    const p = await shotOperation(owner[0], owner[1], {
      revision: props.project.revision,
      operation,
      shotId: s.id,
    })
    if (owner[0] !== props.project.id || owner[1] !== props.episode.id) return
    emit('updated', p)
    toast(t(message))
  } catch (err) {
    toast(err instanceof Error ? err.message : '操作失败', true)
  } finally {
    editing.value = false
  }
}

/** 导入本集 SRT（operation=import-srt）。 */
async function importSrt() {
  if (disabled.value || captionDraft.value) return
  const owner = [props.project.id, props.episode.id]
  const input = await promptTextDialog(t('导入本集字幕（SRT 内容，可附偏移）'), {
    initial: '',
    placeholder: t('粘贴 SRT 内容后，在第一行以「offset=秒」指定整体偏移（可选）'),
    rows: 14,
  })
  if (input === null || owner[0] !== props.project.id || owner[1] !== props.episode.id || disabled.value || captionDraft.value) return
  let offset = 0
  let text = input
  const m = input.match(/^\s*offset\s*=\s*(-?\d+(?:\.\d+)?)\s*\n/i)
  if (m) {
    offset = Number(m[1])
    text = input.slice(m[0].length)
  }
  if (!text.trim()) {
    toast(t('SRT 内容不能为空'), true)
    return
  }
  editing.value = true
  try {
    const p = await shotOperation(owner[0], owner[1], {
      revision: props.project.revision,
      operation: 'import-srt',
      text,
      offset,
    })
    if (owner[0] !== props.project.id || owner[1] !== props.episode.id) return
    emit('updated', p)
    toast(t('字幕已导入'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '导入失败', true)
  } finally {
    editing.value = false
  }
}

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

/* ---------------- 公开到广场 ----------------
 * 首次公开需要已有成片；重新合成时更新同一条广场记录。
 */
const shareWork = ref<GalleryWork | null>(null)
const sharePublic = ref(false)
const shareBusy = ref(true)

/** 封面取第一个有图的镜头：浏览器解不出成片首帧，后端也不做抽帧 */
const shareCover = computed(() => {
  const s = shots.value.find((x) => x.image)
  return s ? refUrl(s.image as MediaRef | string) : ''
})

const shareVideo = computed(() => exportInfo.value?.video || '')

/** 与广场里那条记录相比，是否还有未同步的差异 */
const shareDirty = computed(() => {
  const w = shareWork.value
  if (!sharePublic.value) return Boolean(w && w.visibility === 'public')
  if (!shareVideo.value) return false
  if (!w) return true
  return w.visibility !== 'public' || w.video !== shareVideo.value
})

const shareHint = computed(() => {
  if (shareBusy.value) return t('正在同步到广场…')
  if (!sharePublic.value) return t('默认私密，只有你自己能看到。')
  return t('已公开，所有人都能在广场观看与评论。')
})

async function loadShare() {
  try {
    const w = await lookupWork(props.project.id, props.episode.id)
    if (w) {
      shareWork.value = w
      sharePublic.value = w.visibility === 'public'
    }
  } catch {
    /* 查询失败不影响导出本身，开关按「未发布」处理 */
  } finally {
    shareBusy.value = false
  }
}

void loadShare()

async function syncShare(force = false, shareScript?: boolean) {
  if (shareBusy.value || props.project.archived) return
  if (!force && !shareDirty.value) return

  const work = shareWork.value
  const scriptEdit = shareScript !== undefined && work?.visibility === 'public' ? work : null
  const video = scriptEdit?.video || shareVideo.value
  if (sharePublic.value && !video) {
    sharePublic.value = work?.visibility === 'public'
    toast(t('还没有合成成片，请先合成再公开'), true)
    return
  }

  shareBusy.value = true
  const wantPublic = sharePublic.value
  try {
    if (!wantPublic) {
      if (work?.visibility === 'public') {
        shareWork.value = await setVisibility(work.id, 'private')
        toast(t('已从广场撤下'))
      }
      return
    }
    const base = props.project.title?.trim()
    const ep = props.episode.title?.trim()
    shareWork.value = await publishWork({
      projectId: props.project.id,
      episodeId: props.episode.id,
      title: scriptEdit?.title ?? (base && ep ? `${base} · ${ep}` : base || ep || t('未命名作品')),
      description: work?.description || '',
      shareScript,
      cover: scriptEdit?.cover ?? shareCover.value,
      video,
      duration: scriptEdit?.duration ?? totalSeconds.value,
      ratio: scriptEdit?.ratio ?? props.project.ratio,
      visibility: 'public',
    })
    toast(t(shareScript === undefined ? '已公开到广场' : shareScript ? '已公开本集剧本' : '已取消公开剧本'))
  } catch (err) {
    // 以服务端真实状态为准：失败就不要留在「已公开」这个假状态上。
    sharePublic.value = shareWork.value?.visibility === 'public'
    toast(err instanceof Error ? err.message : '同步失败', true)
  } finally {
    shareBusy.value = false
  }
}

async function toggleShare() {
  if (shareBusy.value || disabled.value) return
  sharePublic.value = !sharePublic.value
  await syncShare(true)
}

async function toggleShareScript(event: Event) {
  const input = event.target as HTMLInputElement
  await syncShare(true, input.checked)
  input.checked = Boolean(shareWork.value?.scriptPublished)
}

/** 重新合成后同步广场上的成片地址。 */
watch(shareVideo, (v) => {
  if (v && sharePublic.value) void syncShare()
})
</script>

<template>
  <SegmentSubtitleWorkspace
    ref="segmentEditor"
    :project="project"
    :episode="episode"
    :selected-id="selectedId"
    :busy="busy || editing"
    @select="emit('select', $event)"
    @updated="emit('updated', $event)"
    @job="(kind, input, message) => emit('job', kind, input, message)"
  >
    <template #empty>
      <div class="empty subtitle-empty">
        <h3>{{ t('先准备镜头，再调整字幕') }}</h3>
        <button class="btn" type="button" @click="emit('shots')">{{ t('前往镜头视频') }}</button>
      </div>
    </template>

    <template #tools>
      <section class="duration-panel" :aria-label="t('片长进度')">
        <div>
          <strong>{{ t('片长进度') }}</strong>
          <span>{{ `目标 ${summary.target} 秒 · 分镜 ${summary.planned} 秒 · 合成预计 ${summary.composed} 秒` }}</span>
        </div>
        <p>{{ `视频就绪 ${summary.readyCount}/${summary.count} 镜 · 已有片段计划 ${summary.readySeconds} 秒` }}</p>
        <p v-if="summary.shortfall > 0.1" class="duration-warning">
          {{ `距离目标还差 ${summary.shortfall} 秒；请补充镜头内容并生成视频。` }}
        </p>
        <p v-if="summary.excess > 0.1">
          {{ episode.shotTiming?.mode === 'auto'
            ? `按内容编排为 ${summary.planned} 秒，超过目标 ${summary.excess} 秒；保留完整对白，视频生成前仍逐段报价。`
            : `当前计划超过目标 ${summary.excess} 秒，可裁剪或调整目标。` }}
        </p>
        <small v-if="summary.overlap">{{ `转场重叠减少 ${summary.overlap} 秒。` }}</small>
        <small>{{ t('片长按镜头计划计算，实际素材长度在合成时校验；不会循环或放慢片段来凑时长。') }}</small>
        <div class="actions">
          <button type="button" class="btn small" :disabled="disabled || captionDraft" @click="shotPlanAction">{{ t('时长规划') }}</button>
          <button v-if="shot" type="button" class="btn small" :disabled="disabled" @click="checkContinuity">{{ t('连续性检查') }}</button>
          <button v-if="shot && dubbing" type="button" class="btn small" @click="openDubbing">{{ t('角色配音') }}</button>
        </div>
      </section>

      <section v-if="shot" class="tm-subtitle-panel">
        <h3>{{ t('单镜头字幕工具') }}</h3>
        <p v-if="captionDraft" role="status">{{ t('请先保存字幕和样式修改') }}</p>
        <div class="actions">
          <select :value="shot.id" :aria-label="t('选择镜头')" :disabled="disabled" @change="pickToolShot">
            <option v-for="(entry, index) in shots" :key="entry.id" :value="entry.id">{{ t('镜头 {0}', index + 1) }}</option>
          </select>
          <button type="button" class="btn small" :disabled="disabled || captionDraft" @click="shotSubtitleTool('clean-caption-speakers', '已去除人名标签')">{{ t('去除人名标签') }}</button>
          <button type="button" class="btn small" :disabled="disabled || captionDraft" @click="shotSubtitleTool('split-dialogue', '已按对白分句')">{{ t('按对白分句') }}</button>
          <button type="button" class="btn small" :disabled="disabled || captionDraft" @click="shotSubtitleTool('reset-subtitle', '已恢复镜头原对白')">{{ t('恢复镜头原对白') }}</button>
          <button type="button" class="btn small" :disabled="disabled || captionDraft" @click="importSrt">{{ t('导入本集 SRT') }}</button>
        </div>
      </section>
    </template>

    <template #sound>
      <slot name="dubbing" :busy="disabled || captionDraft" />
      <DeliveryPanel ref="deliveryPanel" :project="project" :episode="episode" :busy="disabled" @updated="emit('updated', $event)" />
    </template>

    <template #export>
      <section class="tm-export-panel">
        <div>
          <h3>{{ t('导出作品') }}</h3>
          <p>{{ `${project.ratio} · MP4 / 24fps · 已就绪 ${readyCount}/${shots.length} 个视频 · 字幕：${subtitleModeText}` }}</p>
          <small v-if="!subtitleBurned">
            {{ t('当前成片不带字幕；需要字幕请到「声音与成片设置」把字幕方式改成「字幕烧进画面」。') }}
          </small>
          <small>{{ t('将生成或上传的片段合成为 MP4，并生成同步字幕文件。') }}</small>
        </div>

        <div class="tm-share-bar" :class="{ on: sharePublic }">
          <button type="button" class="tm-share-switch" role="switch"
            :aria-checked="sharePublic" :aria-label="t('公开到广场')" :disabled="shareBusy || disabled" @click="toggleShare">
            <span class="tm-share-knob" aria-hidden="true" />
          </button>
          <div class="tm-share-copy">
            <strong>{{ t('公开到广场') }} <em>{{ sharePublic ? t('公开') : t('私密') }}</em></strong>
            <small>{{ shareHint }}</small>
            <label v-if="sharePublic && shareWork?.visibility === 'public' && (episode.script?.trim() || shareWork.scriptPublished)">
              <input type="checkbox" :checked="Boolean(shareWork.scriptPublished)" :disabled="shareBusy || disabled" @change="toggleShareScript" />{{ t('公开本集剧本') }}
            </label>
          </div>
          <router-link v-if="shareWork" class="tm-share-link" to="/gallery">{{ t('去广场看看') }}</router-link>
        </div>

        <div class="actions">
          <a class="btn" :href="srtUrl" download>{{ t('下载字幕 SRT') }}</a>
          <a class="btn" :href="scriptUrl" download>{{ t('导出剧本') }}</a>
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
</template>

<style scoped>
.subtitle-empty {
  align-self: start;
  margin: 12px;
}
</style>
