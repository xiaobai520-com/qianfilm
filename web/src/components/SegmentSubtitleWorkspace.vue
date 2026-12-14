<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { AudioLines, Captions, ChevronDown, Download, Film, Maximize, Plus, Save, ScanLine, Trash2, Wrench } from 'lucide-vue-next'
import { exportSegmentVideo, exportUrl, patchSubtitleStyle, shotOperation } from '@/api/workspace'
import { confirmDialog } from '@/composables/confirm'
import { toast } from '@/composables/toast'
import { t } from '@/i18n'
import type { Cue, Episode, Project, Shot } from '@/types'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { cuesFor, round3, segmentGroups, timeline, type SegmentGroup } from '@/utils/shot-core'

const props = defineProps<{ project: Project; episode: Episode; selectedId: string; busy: boolean }>()
const emit = defineEmits<{
  select: [id: string]
  updated: [project: Project]
  job: [kind: string, input: Record<string, unknown>, message: string]
}>()

const groups = computed(() => segmentGroups(props.episode))
const segment = computed(() => groups.value.find((group) => group.shots.some((shot) => shot.id === props.selectedId)) ?? groups.value[0])
const frames = computed(() => timeline(segment.value?.shots ?? []))
const duration = computed(() => frames.value.at(-1)?.end ?? 0)
const segmentId = computed(() => segment.value?.id ?? '')
const contextKey = computed(() => `${props.project.id}:${props.episode.id}:${segmentId.value}`)
const ready = computed(() => Boolean(segment.value?.shots.every((shot) => source(shot) && shot.duration > 0)))
const saving = ref(false)
const processing = ref(false)
const disabled = computed(() => props.busy || props.project.archived || saving.value || processing.value)
const quality = ref(1080)
const resolutions = [720, 1080, 1440, 2160]
const language = ref('auto')
const downloadOpen = ref(false)
const panels = [
  { id: 'edit', label: '分段与字幕', icon: Captions },
  { id: 'tools', label: '项目工具', icon: Wrench },
  { id: 'sound', label: '声音与成片', icon: AudioLines },
  { id: 'export', label: '导出与发布', icon: Download },
] as const
const activePanel = ref<(typeof panels)[number]['id']>('edit')
const soundPanel = ref<HTMLDivElement>()

function openSound() {
  activePanel.value = 'sound'
  void nextTick(() => document.getElementById('subtitle-tab-sound')?.focus())
}

function moveTabFocus(event: KeyboardEvent) {
  const tabs = Array.from((event.currentTarget as HTMLElement).querySelectorAll<HTMLButtonElement>('[role="tab"]'))
  const current = tabs.findIndex((tab) => tab === event.target)
  if (current < 0) return
  let next: number
  switch (event.key) {
    case 'ArrowRight': next = (current + 1) % tabs.length; break
    case 'ArrowLeft': next = (current + tabs.length - 1) % tabs.length; break
    case 'Home': next = 0; break
    case 'End': next = tabs.length - 1; break
    default: return
  }
  event.preventDefault()
  activePanel.value = panels[next].id
  tabs[next].focus()
}

const listKey = 'qianfilm-subtitle-list-collapsed'
const listOpen = ref(true)
try { listOpen.value = localStorage.getItem(listKey) !== '1' } catch { /* Storage can be unavailable. */ }
watch(listOpen, (open) => {
  try { localStorage.setItem(listKey, open ? '0' : '1') } catch { /* Keep the current view usable. */ }
})

function source(shot?: Shot) {
  return mediaUrl(typeof shot?.video === 'string' ? shot.video : shot?.video?.url)
}

function poster(shot: Shot) {
  return mediaUrl(typeof shot.image === 'string' ? shot.image : shot.image?.url)
}

function clock(seconds: number) {
  const whole = Math.floor(seconds)
  return `${String(Math.floor(whole / 60)).padStart(2, '0')}:${String(whole % 60).padStart(2, '0')}`
}

function projectAspect() {
  const [width, height] = (props.project.ratio || '16:9').split(':').map(Number)
  return width > 0 && height > 0 ? width / height : 16 / 9
}

type Caption = Cue & { id: number; shotId: string }
let captionId = 0
const captions = ref<Caption[]>([])
const dirty = ref(false)
let draftRevision = 0
function cueSignature(rows: Cue[]) {
  return JSON.stringify(rows.map(({ start, end, text, hidden }) => [start, end, text, Boolean(hidden)]))
}

const storedCaptions = computed(() => frames.value.map(({ shot, start }) => ({
  shotId: shot.id,
  cues: cuesFor(shot).filter((cue) => typeof cue.text === 'string' && cue.text.trim()).map((cue) => ({
    text: cue.text, hidden: cue.hidden, start: round3(start + cue.start), end: round3(start + cue.end),
  })),
})))
const subtitleData = computed(() => JSON.stringify(frames.value.map(({ shot, start }, index) => [
  shot.id, start, shot.duration, source(shot), shot.sourceStart ?? 0, cueSignature(storedCaptions.value[index].cues),
])))
let draftSource = ''
let savedByShot = new Map<string, string>()

function loadCaptions() {
  savedByShot = new Map(storedCaptions.value.map(({ shotId, cues }) => [shotId, cueSignature(cues)]))
  captions.value = storedCaptions.value.flatMap(({ shotId, cues }) => cues.map((cue) => ({ ...cue, id: ++captionId, shotId })))
  dirty.value = false
  draftRevision = props.project.revision
  draftSource = subtitleData.value
}

watch(subtitleData, () => { if (!dirty.value) loadCaptions() })
watch(() => props.project.revision, () => {
  if (!dirty.value || draftSource === subtitleData.value) draftRevision = props.project.revision
})

function findFrame(shotId: string) {
  return frames.value.find((frame) => frame.shot.id === shotId)
}

function addCaption() {
  const frame = frames.value[frameIndex.value] ?? frames.value[0]
  if (!frame) return
  const start = Math.max(frame.start, Math.min(playhead.value, frame.end - 0.1))
  captions.value.push({ id: ++captionId, shotId: frame.shot.id, text: '', start: round3(start), end: round3(Math.min(frame.end, start + 1.5)) })
  dirty.value = true
}

async function saveCaptions() {
  if (!dirty.value || disabled.value || !segment.value) return
  try {
    const current = contextKey.value
    const changes: { shotId: string; cues: Cue[] }[] = []
    for (const { shot, start, end } of frames.value) {
      const rows = captions.value.filter((cue) => cue.shotId === shot.id).sort((a, b) => Number(a.start) - Number(b.start))
      if (cueSignature(rows) === savedByShot.get(shot.id)) continue
      let previousEnd = start
      const cues = rows.map((cue) => {
        const from = Number(cue.start)
        const to = Number(cue.end)
        if (!cue.text.trim() || typeof cue.start !== 'number' || typeof cue.end !== 'number' || !Number.isFinite(from) || !Number.isFinite(to)
          || from < previousEnd - 0.001 || to <= from || to > end + 0.001) {
          throw new Error(t('请检查字幕文字和时间：同一镜头的字幕不能重叠，也不能超出镜头范围。'))
        }
        previousEnd = to
        return { text: cue.text.trim(), start: Math.max(0, round3(from - start)), end: Math.min(shot.duration, round3(to - start)), hidden: cue.hidden }
      })
      changes.push({ shotId: shot.id, cues })
    }
    if (!changes.length) { loadCaptions(); return }
    saving.value = true
    const project = await shotOperation(props.project.id, props.episode.id, {
      revision: draftRevision, operation: 'segment-subtitles', segmentId: segmentId.value, captions: changes,
    })
    if (contextKey.value === current) {
      dirty.value = false
      emit('updated', project)
      toast(t('字幕已保存'))
    }
  } catch (error) {
    toast(error instanceof Error ? error.message : t('保存失败'), true)
  } finally {
    saving.value = false
  }
}

function analysisFor(shot: Shot): { source: string; cues: Cue[] } | undefined {
  return shot.subtitleAnalysis as { source: string; cues: Cue[] } | undefined
}

function currentAnalysis(shot: Shot) {
  const analysis = analysisFor(shot)
  if (!analysis?.cues?.length) return null
  try {
    const [video, from, length] = JSON.parse(analysis.source) as [string, number, number]
    if (mediaFallback(source(shot)) === mediaFallback(video) && from === (shot.sourceStart || 0) && length === shot.duration) return analysis
  } catch { /* legacy recognition result without a matching source */ }
  return null
}

const hasAnalysis = computed(() => segment.value?.shots.some((shot) => Boolean(currentAnalysis(shot))))
const staleAnalysis = computed(() => segment.value?.shots.some((shot) => analysisFor(shot)?.cues?.length && !currentAnalysis(shot)))

function recognize() {
  if (disabled.value || !segment.value) return
  emit('job', 'subtitle-align', { episodeId: props.episode.id, segmentId: segmentId.value, language: language.value }, t('字幕识别完成，可采用识别结果'))
}

async function useRecognition() {
  const key = contextKey.value
  if (disabled.value || !await confirmDialog(t('采用本分段的识别结果，替换已识别镜头的字幕草稿？'))) return
  if (contextKey.value !== key) return
  for (const { shot, start } of frames.value) {
    const analysis = currentAnalysis(shot)
    if (!analysis) continue
    captions.value = captions.value.filter((cue) => cue.shotId !== shot.id)
    captions.value.push(...analysis.cues.map((cue) => ({ ...cue, id: ++captionId, shotId: shot.id, start: round3(start + cue.start), end: round3(start + cue.end) })))
  }
  dirty.value = true
  listOpen.value = true
}

function readStyle() {
  const style = props.episode.delivery?.subtitleStyle ?? {}
  return {
    size: Number(style.size ?? 32), color: String(style.color ?? '#ffffff'), position: String(style.position ?? 'bottom'),
    background: Boolean(style.background), backgroundColor: String(style.backgroundColor ?? '#101010'),
    backgroundOpacity: Number(style.backgroundOpacity ?? 100), outline: style.outline !== false,
    outlineColor: String(style.outlineColor ?? '#101010'), align: String(style.align ?? 'center'),
    margin: Number(style.margin ?? Math.round(32.4 / Math.min(1, projectAspect()))),
    shadowX: Number(style.shadowX ?? 1), shadowY: Number(style.shadowY ?? 1), shadowBlur: Number(style.shadowBlur ?? 0),
  }
}

const style = ref(readStyle())
const styleDirty = computed(() => JSON.stringify(style.value) !== JSON.stringify(readStyle()))
const showCaptions = ref(true)
watch(() => JSON.stringify(readStyle()), () => { style.value = readStyle() })

async function confirmDiscard() {
  if (saving.value) return false
  if (!dirty.value && !styleDirty.value) return true
  return confirmDialog(t('当前有未保存的字幕或样式，确认离开？'))
}

onBeforeRouteLeave(confirmDiscard)
onBeforeRouteUpdate((to, from) => {
  if (to.params.id !== from.params.id || to.params.stage !== from.params.stage || to.query.episode !== from.query.episode) return confirmDiscard()
})

async function saveStyle() {
  if (disabled.value || !styleDirty.value) return
  const key = contextKey.value
  saving.value = true
  try {
    const project = await patchSubtitleStyle(props.project.id, props.episode.id, props.project.revision, style.value)
    if (contextKey.value === key) {
      emit('updated', project)
      toast(t('字幕样式已保存'))
    }
  } catch (error) {
    toast(error instanceof Error ? error.message : t('保存失败'), true)
  } finally {
    saving.value = false
  }
}

defineExpose({ confirmDiscard, hasDraft: () => dirty.value || styleDirty.value || saving.value, openSound })

function preset(name: string) {
  style.value.color = name === 'yellow' ? '#ffe450' : '#ffffff'
  style.value.backgroundColor = '#000000'
  style.value.outlineColor = '#101010'
  style.value.background = name === 'box'
  style.value.outline = name !== 'clear'
}

const player = ref<HTMLVideoElement>()
const stage = ref<HTMLDivElement>()
const playhead = ref(0)
const frameIndex = ref(0)
const mediaError = ref('')
const fallbackSrc = ref('')
const dimensions = ref('')
const previewRatio = ref(0)
const version = ref('original')
const rendered = shallowRef<{ url: string; resolution: number; enhanced: boolean }>()
let exportRequest: AbortController | undefined
let resume = false
watch(activePanel, (_, previous) => {
  downloadOpen.value = false
  if (previous === 'edit') {
    resume = false
    player.value?.pause()
  }
  if (previous === 'sound') soundPanel.value?.querySelectorAll('audio').forEach((audio) => audio.pause())
})
const frame = computed(() => frames.value[frameIndex.value])
const previewUrl = computed(() => version.value === 'output' ? rendered.value?.url ?? '' : fallbackSrc.value || source(frame.value?.shot))
const currentCaption = computed(() => {
  if (!showCaptions.value || (version.value === 'output' && props.episode.delivery?.subtitleMode !== 'sidecar')) return ''
  const visible = captions.value.filter((cue) => !cue.hidden && playhead.value >= cue.start && playhead.value < cue.end)
  return version.value === 'output' ? visible[0]?.text ?? '' : visible.find((cue) => cue.shotId === frame.value?.shot.id)?.text ?? ''
})
const isDraggable = computed(() => showCaptions.value && version.value === 'original' && !disabled.value)
const dragPointer = ref<number | null>(null)

function dragCaption(event: PointerEvent) {
  if (dragPointer.value !== event.pointerId) return
  const bounds = (event.currentTarget as HTMLElement).parentElement?.getBoundingClientRect()
  if (!bounds || bounds.width === 0 || bounds.height === 0) return
  const y = Math.max(0, Math.min(bounds.height, event.clientY - bounds.top))
  style.value.position = y < bounds.height / 2 ? 'top' : 'bottom'
  const distance = style.value.position === 'top' ? y : bounds.height - y
  style.value.margin = Math.min(400, Math.round(distance * 720 / Math.min(bounds.width, bounds.height)))
}

function startCaptionDrag(event: PointerEvent) {
  if (!isDraggable.value || event.button !== 0) return
  event.preventDefault()
  dragPointer.value = event.pointerId
  const caption = event.currentTarget as HTMLElement
  caption.setPointerCapture(event.pointerId)
}

const captionCss = computed(() => {
  const s = style.value
  const ratio = monitorCss.value.aspectRatio
  const hex = s.backgroundColor.match(/^#[0-9a-f]{6}$/i) ? s.backgroundColor : '#000000'
  const opacity = Math.round(255 * Math.max(0, Math.min(100, Number(s.backgroundOpacity))) / 100).toString(16).padStart(2, '0')
  const distance = Math.min(45, Number(s.margin) * Math.min(ratio, 1) / 7.2) + '%'
  const shadow = `${Number(s.shadowX)}px ${Number(s.shadowY)}px ${Math.max(0, Number(s.shadowBlur))}px #000000`
  return {
    color: s.color, fontSize: `calc(var(--video-short-edge) * ${Number(s.size) / 720})`,
    textAlign: s.align as 'left' | 'center' | 'right', backgroundColor: s.background ? hex + opacity : 'transparent',
    textShadow: !s.background && s.outline ? `${shadow}, 1px 0 1px ${s.outlineColor}, -1px 0 1px ${s.outlineColor}` : 'none',
    ...(s.position === 'top' ? { top: distance } : s.position === 'middle' ? { top: '50%', transform: 'translateY(-50%)' } : { bottom: distance }),
  }
})
const monitorCss = computed(() => {
  const ratio = previewRatio.value || projectAspect()
  return { aspectRatio: ratio, '--video-aspect': ratio }
})

function discardRender() {
  exportRequest?.abort()
  exportRequest = undefined
  processing.value = false
  if (rendered.value) URL.revokeObjectURL(rendered.value.url)
  rendered.value = undefined
  if (version.value === 'output') chooseVersion('original')
}

watch(contextKey, () => {
  discardRender()
  player.value?.pause()
  resume = false
  playhead.value = 0
  frameIndex.value = 0
  fallbackSrc.value = ''
  mediaError.value = ''
  dimensions.value = ''
  previewRatio.value = 0
  style.value = readStyle()
  loadCaptions()
}, { immediate: true })
watch(() => props.project.revision, discardRender)
onBeforeUnmount(discardRender)

async function pickSegment(group: SegmentGroup) {
  if (group.id === segmentId.value || !await confirmDiscard()) return
  emit('select', group.id)
}

function updatePosition() {
  const el = player.value
  if (!el || el.readyState < 1) return
  const active = frame.value
  el.currentTime = version.value === 'output'
    ? Math.min(el.duration, playhead.value)
    : Math.min(el.duration, (active?.shot.sourceStart || 0) + Math.max(0, playhead.value - (active?.start || 0)))
  if (resume) {
    resume = false
    void el.play().catch(() => {})
  }
}

function loaded() {
  const el = player.value
  if (!el) return
  dimensions.value = el.videoWidth && el.videoHeight ? `${el.videoWidth} × ${el.videoHeight}` : ''
  previewRatio.value = el.videoWidth > 0 && el.videoHeight > 0 ? el.videoWidth / el.videoHeight : 0
  updatePosition()
}

function seek(seconds: number, keepPlaying = !player.value?.paused && Boolean(player.value)) {
  if (!Number.isFinite(seconds)) return
  const wasUrl = previewUrl.value
  playhead.value = Math.max(0, Math.min(duration.value, seconds))
  let found = frames.value.length - 1
  while (found > 0 && frames.value[found].start > playhead.value) found--
  if (found >= 0 && found !== frameIndex.value) {
    fallbackSrc.value = ''
    frameIndex.value = found
  }
  mediaError.value = ''
  resume = keepPlaying
  if (previewUrl.value === wasUrl) updatePosition()
}

function tick() {
  const el = player.value
  const active = frame.value
  if (!el || !active || el.seeking || el.readyState < 2) return
  if (version.value === 'output') {
    playhead.value = el.currentTime
    return
  }
  const local = el.currentTime - (active.shot.sourceStart || 0)
  playhead.value = Math.min(active.end, Math.max(active.start, active.start + local))
  const following = frames.value[frameIndex.value + 1]
  if (following && playhead.value >= following.start) {
    seek(following.start, !el.paused)
  } else if (local < 0 || local >= active.shot.duration) {
    if (local < 0) seek(active.start)
    else el.pause()
  }
}

function ended() {
  const next = frames.value[frameIndex.value + 1]
  if (activePanel.value === 'edit' && version.value === 'original' && next) seek(next.start, true)
}

function onVideoError() {
  const fallback = mediaFallback(previewUrl.value)
  if (version.value === 'original' && fallback && fallback !== previewUrl.value) fallbackSrc.value = fallback
  else mediaError.value = t('当前视频无法播放')
}

function chooseVersion(next: string) {
  if (next === version.value) return
  resume = Boolean(player.value && !player.value.paused)
  version.value = next
  dimensions.value = ''
  previewRatio.value = 0
  mediaError.value = ''
  if (next === 'original') seek(playhead.value, resume)
}

async function makeOutput(enhance: boolean) {
  if (!ready.value || disabled.value || !segment.value) return
  if (dirty.value || styleDirty.value) { toast(t('请先保存字幕和样式修改'), true); return }
  const resolution = enhance ? quality.value : Number(props.episode.delivery?.resolution ?? 720)
  const key = contextKey.value
  const controller = new AbortController()
  exportRequest = controller
  processing.value = true
  try {
    const file = await exportSegmentVideo(props.project.id, props.episode.id, segmentId.value, props.project.revision, resolution, enhance, controller.signal)
    if (controller.signal.aborted || key !== contextKey.value) return
    if (file.size === 0 || !file.type.includes('video/')) throw new Error(t('未能生成分段视频'))
    if (rendered.value) URL.revokeObjectURL(rendered.value.url)
    rendered.value = { url: URL.createObjectURL(file), resolution, enhanced: enhance }
    if (enhance) chooseVersion('output')
    else downloadOutput()
  } catch (error) {
    if (!controller.signal.aborted) toast(error instanceof Error ? error.message : t('导出失败'), true)
  } finally {
    if (exportRequest === controller) {
      exportRequest = undefined
      processing.value = false
    }
  }
}

function downloadOutput() {
  if (!rendered.value || !segment.value) return
  const link = document.createElement('a')
  link.href = rendered.value.url
  link.download = `${props.episode.title || props.project.title}-分段${segment.value.index + 1}-${rendered.value.resolution}p.mp4`
  link.click()
}

async function fullscreen() {
  try {
    if (document.fullscreenElement) await document.exitFullscreen()
    else await stage.value?.requestFullscreen()
  } catch { /* Fullscreen is optional. */ }
}

const segmentsZip = computed(() => exportUrl(props.project.id, 'segment-videos', props.episode.id))
const cutDownload = computed(() => exportUrl(props.project.id, 'video', props.episode.id))
const hasSource = computed(() => (props.episode.shots || []).some((shot) => Boolean(source(shot))))
</script>

<template>
  <section class="segment-workspace" aria-labelledby="subtitle-workspace-title">
    <header class="segment-toolbar">
      <h2 id="subtitle-workspace-title">{{ t('字幕与高清') }}</h2>
      <div class="segment-actions">
        <button v-if="segment" type="button" :disabled="!ready || disabled" @click="makeOutput(false)"><Download :size="15" />{{ t('导出当前分段视频') }}</button>
        <div class="download-menu">
          <button type="button" :aria-expanded="downloadOpen" @click="downloadOpen = !downloadOpen">{{ t('下载全部视频') }}<ChevronDown :size="14" /></button>
          <div v-if="downloadOpen" class="download-options">
            <a v-if="hasSource" :href="segmentsZip" download @click="downloadOpen = false">{{ t('本集原始视频 ZIP') }}</a>
            <a v-if="episode.export?.video || episode.export?.url" :href="cutDownload" download @click="downloadOpen = false">{{ t('本集合成视频') }}</a>
            <span v-if="!hasSource && !episode.export?.video && !episode.export?.url">{{ t('暂无可下载的视频') }}</span>
          </div>
        </div>
      </div>
    </header>

    <div class="workspace-tabs" role="tablist" :aria-label="t('字幕与高清')" @keydown="moveTabFocus">
      <button v-for="panel in panels" :id="`subtitle-tab-${panel.id}`" :key="panel.id" type="button" role="tab"
        :aria-selected="activePanel === panel.id" :tabindex="activePanel === panel.id ? 0 : -1"
        :aria-controls="`subtitle-workspace-${panel.id}`" @click="activePanel = panel.id">
        <component :is="panel.icon" :size="16" aria-hidden="true" />{{ t(panel.label) }}
      </button>
    </div>

    <div v-show="activePanel === 'edit'" id="subtitle-workspace-edit" role="tabpanel" aria-labelledby="subtitle-tab-edit">
      <div class="segment-columns" :class="{ 'no-segments': !segment }">
          <aside v-if="segment" class="segment-tools">
            <section>
              <h3>{{ t('字幕识别') }}</h3>
              <label>{{ t('识别语言') }}
                <select v-model="language" :disabled="disabled">
                  <option value="auto">{{ t('自动识别') }}</option><option value="zh">中文</option><option value="en">English</option>
                  <option value="ja">日本語</option><option value="ko">한국어</option>
                </select>
              </label>
              <button type="button" :disabled="!hasSource || disabled || !segment.shots.some((shot) => shot.video)" @click="recognize">
                <ScanLine :size="15" />{{ t(hasAnalysis || staleAnalysis ? '重新识别字幕' : '识别字幕') }}
              </button>
              <p v-if="staleAnalysis" class="warning">{{ t('输入视频已更新，请重新识别字幕') }}</p>
              <button v-if="hasAnalysis" type="button" :disabled="disabled" @click="useRecognition">{{ t('采用识别字幕') }}</button>
            </section>
            <section>
              <h3>{{ t('高清化') }}</h3>
              <div class="enhance-modes">
                <span>{{ t('极速高清') }}</span><button type="button" disabled :title="t('尚未接入 AI 高清服务')">{{ t('AI 高清') }}</button>
              </div>
              <label>{{ t('输出画质') }}
                <select v-model.number="quality" :disabled="disabled">
                  <option v-for="n in resolutions" :key="n" :value="n">{{ n }}p</option>
                </select>
              </label>
              <button type="button" :disabled="!ready || disabled" @click="makeOutput(true)">{{ t('开始增强画质') }}</button>
              <button v-if="rendered?.enhanced" type="button" @click="downloadOutput"><Download :size="15" />{{ t('下载高清版') }}</button>
            </section>
          </aside>

          <div v-if="segment" ref="stage" class="segment-preview">
            <div class="preview-header">
              <h3>{{ t('预览视频') }}</h3>
              <div class="segment-actions">
                <button type="button" :disabled="!rendered?.enhanced" @click="chooseVersion(version === 'original' ? 'output' : 'original')">{{ t('高清对比') }}</button>
                <select :value="version" :aria-label="t('预览视频选择')" @change="chooseVersion(($event.target as HTMLSelectElement).value)">
                  <option value="original">{{ t('原始视频') }}{{ version === 'original' && dimensions ? ` · ${dimensions}` : '' }}</option>
                  <option v-if="rendered" value="output">{{ t(rendered.enhanced ? '高清版' : '导出版') }} · {{ rendered.resolution }}p</option>
                </select>
                <button type="button" :disabled="!previewUrl" @click="fullscreen" :title="t('放大预览')" :aria-label="t('放大预览')"><Maximize :size="15" /></button>
              </div>
            </div>
            <div class="preview-body">
              <div class="video-stage" :style="monitorCss">
                <video v-if="previewUrl" :key="previewUrl" ref="player" :src="previewUrl" controls playsinline preload="metadata"
                  @loadedmetadata="loaded" @timeupdate="tick" @ended="ended" @error="onVideoError" />
                <img v-else-if="frame && poster(frame.shot)" :src="poster(frame.shot)" :alt="t('当前镜头画面')" />
                <div v-else class="preview-empty"><Film :size="22" />{{ t('当前镜头暂无视频') }}</div>
                <div v-if="currentCaption" class="preview-caption" :class="{ draggable: isDraggable, dragging: dragPointer !== null }"
                  :style="captionCss" :title="isDraggable ? t('拖动调整字幕位置') : undefined"
                  @pointerdown="startCaptionDrag" @pointermove="dragCaption" @lostpointercapture="dragPointer = null">{{ currentCaption }}</div>
              </div>
            </div>
            <div class="preview-track">
              <span>{{ clock(playhead) }}</span>
              <input type="range" min="0" :max="duration" step="0.001" :value="playhead" :aria-label="t('分段预览进度')" @input="seek(Number(($event.target as HTMLInputElement).value))" />
              <span>{{ clock(duration) }}</span>
            </div>
            <p v-if="mediaError || processing" class="preview-status" role="status">{{ mediaError || t('正在处理分段视频…') }}</p>

            <section class="caption-section">
              <div class="caption-header">
                <button type="button" :aria-expanded="listOpen" @click="listOpen = !listOpen"><ChevronDown :size="15" :class="{ folded: !listOpen }" />{{ t('字幕片段') }} · {{ captions.length }}</button>
                <button type="button" :disabled="!dirty || disabled" @click="saveCaptions"><Save :size="15" />{{ t('保存字幕') }}</button>
              </div>
              <div v-if="listOpen" class="caption-track">
                <article v-for="(cue, i) in captions" :key="cue.id" class="cue-card" :class="{ active: playhead >= cue.start && playhead < cue.end }">
                  <div class="cue-bar">
                    <button type="button" @click="seek(Number(cue.start), false)">{{ t('片段') }} {{ i + 1 }}</button>
                    <div class="cue-times">
                      <label>{{ t('开始') }}<input v-model.number="cue.start" type="number" inputmode="decimal" step="0.001" :min="findFrame(cue.shotId)?.start" :max="findFrame(cue.shotId)?.end" :disabled="disabled" @input="dirty = true" /></label>
                      <label>{{ t('结束') }}<input v-model.number="cue.end" type="number" inputmode="decimal" step="0.001" :min="findFrame(cue.shotId)?.start" :max="findFrame(cue.shotId)?.end" :disabled="disabled" @input="dirty = true" /></label>
                    </div>
                    <button type="button" :title="t('删除字幕')" :aria-label="t('删除字幕')" :disabled="disabled" @click="captions.splice(i, 1); dirty = true"><Trash2 :size="15" /></button>
                  </div>
                  <textarea v-model="cue.text" rows="3" maxlength="1000" :aria-label="t('字幕文字')" :disabled="disabled" @input="dirty = true" />
                  <label class="toggle"><input v-model="cue.hidden" type="checkbox" :disabled="disabled" @change="dirty = true" />{{ t('隐藏字幕') }}</label>
                </article>
                <button type="button" class="add-cue" :disabled="disabled" @click="addCaption"><Plus :size="16" />{{ t('新增片段') }}</button>
              </div>
            </section>
          </div>
          <slot v-else name="empty" />

          <aside class="segment-settings">
            <h3>{{ t('字幕设置') }}</h3>
            <fieldset :disabled="disabled">
              <label>{{ t('字体') }}<span class="settings-value">{{ t('思源黑体') }}</span></label>
              <label>{{ t('字体大小') }}<input v-model.number="style.size" type="number" min="18" max="72" /></label>
              <div class="presets" :aria-label="t('预设样式')">
                <button type="button" @click="preset('white')">{{ t('经典白字') }}</button><button type="button" @click="preset('box')">{{ t('黑底白字') }}</button>
                <button type="button" @click="preset('yellow')">{{ t('黄色字幕') }}</button><button type="button" @click="preset('clear')">{{ t('透明背景') }}</button>
              </div>
              <label class="color-label">{{ t('文字颜色') }}<input v-model="style.color" type="color" /></label>
              <label class="toggle"><input v-model="style.background" type="checkbox" />{{ t('显示背景') }}</label>
              <label class="color-label">{{ t('背景颜色') }}<input v-model="style.backgroundColor" type="color" :disabled="!style.background" /></label>
              <label v-if="style.background">{{ t('背景不透明度 (%)') }}<input v-model.number="style.backgroundOpacity" type="number" min="0" max="100" /></label>
              <label class="toggle"><input v-model="style.outline" type="checkbox" :disabled="style.background" />{{ t('显示描边') }}</label>
              <label class="color-label">{{ t('描边颜色') }}<input v-model="style.outlineColor" type="color" :disabled="style.background || !style.outline" /></label>
              <label>{{ t('对齐') }}<select v-model="style.align"><option value="left">{{ t('左对齐') }}</option><option value="center">{{ t('居中') }}</option><option value="right">{{ t('右对齐') }}</option></select></label>
              <label>{{ t('字幕位置') }}<select v-model="style.position"><option value="top">{{ t('顶部') }}</option><option value="middle">{{ t('居中') }}</option><option value="bottom">{{ t('底部') }}</option></select></label>
              <label v-if="style.position !== 'middle'">{{ t('字幕边距 (px)') }}<input v-model.number="style.margin" type="number" min="0" max="400" /></label>
              <details v-if="style.outline && !style.background" class="subtitle-shadow">
                <summary>{{ t('高级阴影') }}</summary>
                <label>{{ t('模糊 (px)') }}<input v-model.number="style.shadowBlur" type="number" min="0" max="10" /></label>
                <label>{{ t('水平偏移 (px)') }}<input v-model.number="style.shadowX" type="number" min="-20" max="20" /></label>
                <label>{{ t('垂直偏移 (px)') }}<input v-model.number="style.shadowY" type="number" min="-20" max="20" /></label>
              </details>
              <label v-if="segment" class="toggle"><input v-model="showCaptions" type="checkbox" />{{ t('预览字幕') }}</label>
              <div class="settings-buttons">
                <button type="button" @click="style = readStyle()">{{ t('重置') }}</button>
                <button type="button" :disabled="!styleDirty" @click="saveStyle"><Save :size="15" />{{ t('保存') }}</button>
              </div>
            </fieldset>
          </aside>
      </div>

      <footer v-if="segment" class="segments-footer">
        <h3>{{ t('视频分段') }}</h3>
        <div class="segment-rail">
          <button v-for="group in groups" :key="group.id" type="button" class="segment-tile"
            :aria-pressed="group.id === segment.id" @click="pickSegment(group)">
            <img v-if="poster(group.shots[0])" :src="poster(group.shots[0])" alt="" loading="lazy" />
            <video v-else-if="source(group.shots[0])" :src="`${source(group.shots[0])}#t=${(group.shots[0]?.sourceStart || 0) + 0.01}`" muted playsinline preload="metadata" aria-hidden="true" />
            <span class="tile-label"><strong>{{ t('分段') }} {{ group.index + 1 }}</strong><span>{{ group.duration }}s</span></span>
            <small v-if="group.shots.some((shot) => currentAnalysis(shot) || cuesFor(shot).some((cue) => !cue.hidden && cue.text && shot.subtitles?.length))">{{ t('已有字幕') }}</small>
          </button>
        </div>
      </footer>
    </div>

    <div v-show="activePanel === 'tools'" id="subtitle-workspace-tools" class="workspace-panel" role="tabpanel" aria-labelledby="subtitle-tab-tools">
      <slot name="tools" />
    </div>
    <div v-show="activePanel === 'sound'" id="subtitle-workspace-sound" ref="soundPanel" class="workspace-panel" role="tabpanel" aria-labelledby="subtitle-tab-sound">
      <slot name="sound" />
    </div>
    <div v-show="activePanel === 'export'" id="subtitle-workspace-export" class="workspace-panel" role="tabpanel" aria-labelledby="subtitle-tab-export">
      <slot name="export" />
    </div>
  </section>
</template>

<style scoped>
.segment-workspace {
  container: subtitle-workspace / inline-size;
  --panel: #151515;
  --raised: #202020;
  --edge: #353535;
  --fg: #ededed;
  --muted: #ababab;
  --accent: #93c5fd;
  background: #101010;
  color: var(--fg);
  border: 1px solid var(--edge);
  border-radius: 8px;
  margin-bottom: 16px;
  font-size: 13px;
  min-width: 0;
}
.segment-toolbar, .preview-header, .caption-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  border-bottom: 1px solid var(--edge);
  padding: 10px 12px;
}
.workspace-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--edge);
}
.workspace-tabs button {
  background: transparent;
  border-color: transparent;
  color: var(--muted);
}
.workspace-tabs button[aria-selected='true'] {
  background: var(--raised);
  border-color: var(--edge);
  color: var(--accent);
}
.workspace-panel {
  --bg: #101010;
  --panel2: var(--raised);
  --border: var(--edge);
  --text: var(--fg);
  --dim: var(--muted);
  padding: 14px 16px;
  min-width: 0;
}
.workspace-panel :deep(:is(.duration-panel, .tm-subtitle-panel, .delivery-panel, .tm-export-panel, .dub-workbench)) {
  margin: 0;
  padding: 0;
  background: transparent;
  border: 0;
  border-radius: 0;
  color: var(--text);
}
.workspace-panel :deep(.tm-subtitle-panel) {
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--border);
}
.workspace-panel :deep(.dub-workbench) {
  margin-bottom: 14px;
  padding-bottom: 12px;
  border-bottom: 1px solid var(--border);
}
.workspace-panel :deep(audio) { max-width: 100%; }
h2, h3 { margin: 0; color: var(--fg); font-weight: 600; }
h2 { font-size: 16px; }
h3 { font-size: 13px; }
.segment-actions, .settings-buttons, .enhance-modes { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.segment-actions { min-width: 0; max-width: 100%; }
.segment-workspace :where(button, select, input:not([type=checkbox]):not([type=range]), textarea), .download-options a {
  appearance: none;
  border: 1px solid var(--edge);
  border-radius: 6px;
  background: var(--raised);
  color: var(--fg);
  font: inherit;
  min-width: 0;
  padding: 5px 8px;
}
.segment-workspace button {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 5px;
  min-height: 32px;
  max-width: 100%;
  line-height: 1.4;
  cursor: pointer;
}
.segment-workspace button svg { flex-shrink: 0; }
.segment-workspace :is(button, select):disabled { opacity: 0.48; cursor: not-allowed; }
.segment-workspace button:hover:not(:disabled), .download-options a:hover { border-color: var(--accent); }
.segment-workspace :is(button, select, input, textarea, a):focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.download-menu { position: relative; }
.download-options { position: absolute; right: 0; top: calc(100% + 4px); z-index: 5; display: grid; gap: 4px; min-width: 166px; padding: 6px; background: var(--panel); border: 1px solid var(--edge); border-radius: 6px; }
.download-options a { text-decoration: none; }
.segment-columns { display: grid; grid-template-columns: minmax(176px, 0.85fr) minmax(0, 3fr) minmax(210px, 0.95fr); }
.segment-columns.no-segments { grid-template-columns: minmax(0, 1fr) minmax(210px, 26%); }
.segment-tools, .segment-settings { background: var(--panel); padding: 12px; min-width: 0; }
.segment-tools { border-right: 1px solid var(--edge); }
.segment-settings { border-left: 1px solid var(--edge); }
.segment-tools section, .segment-settings fieldset { display: grid; gap: 9px; }
.segment-tools section + section { margin-top: 16px; padding-top: 13px; border-top: 1px solid var(--edge); }
.segment-workspace label { display: grid; gap: 4px; color: var(--muted); font-size: 12px; }
.segment-workspace select { appearance: auto; width: 100%; max-width: 100%; }
.preview-header select { width: auto; }
.enhance-modes { gap: 5px; }
.enhance-modes span { padding: 5px 7px; border: 1px solid var(--accent); border-radius: 6px; }
.warning, .preview-status { font-size: 12px; color: #f3c76e; margin: 0; }
.segment-preview { min-width: 0; background: #101010; }
.segment-preview:fullscreen { overflow-y: auto; }
.preview-body { display: flex; align-items: center; justify-content: center; background: #090909; min-height: 208px; }
.video-stage { position: relative; container-type: size; width: min(100%, 720px, calc(clamp(220px, 49dvh, 440px) * var(--video-aspect))); }
.video-stage :is(video, img) { display: block; width: 100%; height: 100%; object-fit: contain; }
.video-stage { --video-short-edge: min(100cqw, 100cqh); }
.preview-caption { position: absolute; left: 5%; right: 5%; pointer-events: none; white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.3; }
.preview-caption.draggable { pointer-events: auto; touch-action: none; cursor: grab; }
.preview-caption.dragging { cursor: grabbing; }
.preview-empty { display: grid; place-content: center; justify-items: center; height: 100%; gap: 8px; color: var(--muted); }
.preview-track { display: flex; align-items: center; gap: 9px; padding: 6px 12px; font-variant-numeric: tabular-nums; font-size: 12px; color: var(--muted); }
.preview-track input { flex: 1; min-width: 0; accent-color: var(--accent); }
.preview-status { padding: 5px 12px; }
.caption-section { border-top: 1px solid var(--edge); }
.caption-header { border-bottom: 0; padding: 8px 10px; }
.caption-header button, .cue-bar button { white-space: nowrap; }
.folded { transform: rotate(-90deg); }
.caption-track { display: flex; align-items: start; gap: 8px; padding: 4px 10px 12px; overflow-x: auto; }
.cue-card {
  flex: 0 0 min(20rem, 100%);
  min-width: 0;
  border: 1px solid var(--edge);
  border-radius: 7px;
  padding: 9px;
  background: var(--panel);
}
.cue-card.active { border-color: var(--accent); }
.cue-bar, .cue-times { display: grid; gap: 8px; }
.cue-bar { grid-template-columns: auto minmax(0, 1fr) auto; align-items: end; }
.cue-times { grid-template-columns: repeat(2, minmax(0, 1fr)); }
.cue-times input { width: 100%; max-width: none; font-variant-numeric: tabular-nums; }
.cue-card textarea {
  display: block;
  width: 100%;
  min-height: 5.5rem;
  margin-block: 8px;
  padding: 8px 10px;
  font-size: 14px;
  line-height: 1.5;
  resize: vertical;
}
.caption-track .add-cue { flex: 0 0 auto; align-self: stretch; min-height: 74px; padding-inline: 12px; border-style: dashed; white-space: nowrap; }
.segment-settings fieldset { border: 0; margin: 11px 0 0; padding: 0; min-width: 0; }
.presets { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 5px; }
.presets button { font-size: 12px; white-space: normal; }
.settings-value { color: var(--fg); }
.subtitle-shadow summary { color: var(--muted); cursor: pointer; }
.subtitle-shadow label { margin-top: 7px; }
.segment-workspace .toggle,
.workspace-panel :deep(label:has(> input[type='checkbox'])) {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 24px;
  line-height: 1.45;
}
.segment-workspace :deep(input[type='checkbox']) {
  flex: 0 0 16px;
  width: 16px;
  height: 16px;
  margin: 0;
  padding: 0;
  accent-color: var(--accent);
}
.segment-workspace .color-label { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.color-label input { flex: 0 0 35px; width: 35px; height: 28px; padding: 2px; }
.segments-footer { border-top: 1px solid var(--edge); padding: 10px 12px; }
.segment-rail { display: flex; gap: 8px; overflow-x: auto; padding: 7px 1px 3px; }
.segment-workspace .segment-tile { position: relative; flex: 0 0 138px; height: 78px; padding: 0; overflow: hidden; background: #1b1b1b; }
.segment-tile[aria-pressed=true] { border-color: var(--accent); box-shadow: 0 0 0 1px var(--accent); }
.segment-tile :is(img, video) { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; pointer-events: none; }
.tile-label { position: absolute; top: 4px; left: 6px; right: 6px; display: flex; justify-content: space-between; gap: 4px; }
.tile-label span, .tile-label strong, .segment-tile small { padding: 0 3px; border-radius: 3px; background: #080808d9; color: #fff; }
.segment-tile small { position: absolute; bottom: 4px; left: 6px; }
@container subtitle-workspace (max-width: 840px) {
  .segment-columns { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .segment-preview { grid-area: 1 / 1 / 2 / -1; }
  .segment-tools, .segment-settings { border-top: 1px solid var(--edge); }
}
@container subtitle-workspace (max-width: 540px) {
  .workspace-tabs { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); padding-inline: 8px; }
  .workspace-panel { padding-inline: 12px; }
  .segment-columns { display: flex; flex-direction: column; }
  .segment-preview { order: -1; }
  .segment-tools, .segment-settings { border-inline: 0; }
  .workspace-panel :deep(.form-field.two) { grid-template-columns: minmax(0, 1fr); }
}
@container subtitle-workspace (max-width: 320px) {
  .cue-bar { grid-template-columns: minmax(0, 1fr) auto; }
  .cue-bar button:first-child { justify-self: start; }
  .cue-times { grid-area: 2 / 1 / 3 / -1; }
}
</style>
