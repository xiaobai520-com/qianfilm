<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { AudioLines, Captions, ChevronDown, Download, Film, Maximize, Plus, Save, ScanLine, Trash2, Upload, ZoomIn, ZoomOut } from 'lucide-vue-next'
import TimelineRangeClip from '@/components/canvas3/TimelineRangeClip.vue'
import { enqueueJob, exportSegmentVideo, exportUrl, getJob, listTimelineMedia, patchSubtitleStyle, segmentEnhanceVideoUrl, shotOperation, uploadMedia, type DeliveryAudioTrack, type TimelineMediaItem } from '@/api/workspace'
import { billingApi } from '@/api/billing'
import { ApiClientError } from '@/api/http'
import { confirmQuote } from '@/composables/billingDialogs'
import { waitJob } from '@/composables/useJobEvents'
import { confirmDialog } from '@/composables/confirm'
import { toast } from '@/composables/toast'
import { t } from '@/i18n'
import type { Cue, Episode, Project, Shot } from '@/types'
import { mediaFallback, mediaUrl } from '@/utils/media'
import { cuesFor, round3, segmentGroups, timeline, type Frame } from '@/utils/shot-core'

const props = defineProps<{ project: Project; episode: Episode; selectedId: string; busy: boolean; mergeActive?: boolean }>()
const emit = defineEmits<{
  select: [id: string]
  updated: [project: Project]
  'add-merge-music': [item: TimelineMediaItem]
  job: [kind: string, input: Record<string, unknown>, message: string]
}>()

const groups = computed(() => segmentGroups(props.episode))
const groupByShot = computed(() => new Map(groups.value.flatMap((group) => group.shots.map((shot) => [shot.id, group.index] as const))))
const shots = computed(() => props.episode.shots ?? [])
const shotOrder = ref<string[]>([])
const storedFrames = computed(() => timeline(shots.value))
const orderDirty = computed(() => shotOrder.value.length > 0)
const frames = computed(() => {
  if (!orderDirty.value) return storedFrames.value
  const byId = new Map(shots.value.map((shot) => [shot.id, shot]))
  const ordered = shotOrder.value.map((id) => byId.get(id))
  return ordered.length === shots.value.length && ordered.every((shot, index): shot is Shot =>
    !!shot && groupByShot.value.get(shot.id) === groupByShot.value.get(shots.value[index].id))
    ? timeline(ordered) : storedFrames.value
})
const segments = computed(() => {
  let startIndex = 0
  return groups.value.map((group) => {
    const items = frames.value.slice(startIndex, startIndex + group.shots.length)
    startIndex += items.length
    return {
      id: group.id, index: group.index, frames: items,
      hasVideo: items.some(({ shot }) => source(shot)),
      ready: items.every(({ shot }) => source(shot) && shot.duration > 0),
      start: items[0].start, end: items[items.length - 1].end,
    }
  })
})
const duration = computed(() => frames.value.at(-1)?.end ?? 0)
const activeShotId = ref('')
const frameIndex = computed(() => frames.value.findIndex(({ shot }) => shot.id === activeShotId.value))
const frame = computed(() => frames.value[frameIndex.value])
const segment = computed(() => segments.value[groupByShot.value.get(activeShotId.value) ?? -1])
const segmentLabel = (index: number) => t('第 {0} 段', index + 1)
const contextKey = computed(() => `${props.project.id}:${props.episode.id}`)
const saving = ref(false)
const processing = ref(false)
const uploadingAudio = ref(false)
const disabled = computed(() => props.busy || props.project.archived || saving.value || processing.value || uploadingAudio.value)
const quality = ref(1080)
const resolutions = [720, 1080, 1440, 2160]
const language = ref('auto')
const downloadOpen = ref(false)
const leftModule = ref<'base' | 'music' | 'subtitles'>('base')
const rightModule = ref<'clip' | 'style' | 'position'>('style')
const musicShelf = ref<HTMLElement>()
type LibraryModule = 'music' | 'subtitles'
const libraries = ref<Record<LibraryModule, TimelineMediaItem[]>>({ music: [], subtitles: [] })
const libraryState = ref<Record<LibraryModule, 'loading' | 'ready' | 'error'>>({ music: 'ready', subtitles: 'ready' })

async function loadLibrary(module: LibraryModule) {
  if (libraryState.value[module] === 'loading') return
  libraryState.value[module] = 'loading'
  try {
    libraries.value[module] = await listTimelineMedia(module === 'music' ? 'music' : 'subtitle-image')
    libraryState.value[module] = 'ready'
  } catch {
    libraryState.value[module] = 'error'
  }
}

function pauseLibraryMusic(except?: EventTarget | null) {
  musicShelf.value?.querySelectorAll('audio').forEach((audio) => { if (audio !== except) audio.pause() })
}

function previewLibraryMusic(event: Event) {
  player.value?.pause()
  pauseTimelineAudio()
  pauseLibraryMusic(event.target)
}

watch(leftModule, (module) => {
  if (module !== 'music') pauseLibraryMusic()
  if (module !== 'base') void loadLibrary(module)
})
const mergedPreview = ref<HTMLElement>()
const mergedInspector = ref<HTMLElement>()
const audioKinds = ['voice', 'music'] as const
type AudioKind = typeof audioKinds[number]
type AudioChanges = Partial<Record<AudioKind, DeliveryAudioTrack | null>>
const audioChanges = ref<AudioChanges>({})
const selectedAudio = ref<AudioKind>()
const audioDirty = computed(() => Object.keys(audioChanges.value).length > 0)
const savedAudio = computed(() => JSON.stringify(audioKinds.map((kind) => props.episode.delivery?.[kind])))

function audioTrack(kind: AudioKind) {
  return Object.hasOwn(audioChanges.value, kind)
    ? audioChanges.value[kind]
    : props.episode.delivery?.[kind] as DeliveryAudioTrack | undefined
}

watch(() => props.mergeActive, (active) => { if (active) { player.value?.pause(); pauseTimelineAudio() } })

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
const selectedCaption = ref<number>()
const activeCue = computed(() => captions.value.find((cue) => cue.id === selectedCaption.value))
const dirty = ref(false)
const hasEdits = computed(() => dirty.value || orderDirty.value || audioDirty.value)
let draftRevision = 0
function cueSignature(rows: Cue[], offset = 0) {
  return JSON.stringify(rows.map(({ start, end, text, hidden }) => [
    typeof start === 'number' ? round3(start - offset) : start,
    typeof end === 'number' ? round3(end - offset) : end, text, Boolean(hidden),
  ]))
}

const storedCaptions = computed(() => storedFrames.value.map(({ shot, start }) => ({
  shotId: shot.id,
  start,
  cues: cuesFor(shot).filter((cue) => typeof cue.text === 'string' && cue.text.trim()).map((cue) => ({
    text: cue.text, hidden: cue.hidden, start: round3(start + cue.start), end: round3(start + cue.end),
  })),
})))
const subtitleData = computed(() => JSON.stringify(storedFrames.value.map(({ shot, start }, index) => [
  shot.id, groupByShot.value.get(shot.id), start, shot.duration, source(shot), shot.sourceStart ?? 0,
  cueSignature(storedCaptions.value[index].cues),
])))
let draftSource = ''
let draftAudioSource = ''
let savedByShot = new Map<string, string>()

function loadCaptions() {
  shotOrder.value = []
  selectedCaption.value = undefined
  savedByShot = new Map(storedCaptions.value.map(({ shotId, start, cues }) => [shotId, cueSignature(cues, start)]))
  captions.value = storedCaptions.value.flatMap(({ shotId, cues }) => cues.map((cue) => ({ ...cue, id: ++captionId, shotId })))
  dirty.value = false
  draftRevision = props.project.revision
  draftSource = subtitleData.value
  draftAudioSource = savedAudio.value
}

watch(subtitleData, () => { if (!hasEdits.value) loadCaptions() })
watch(() => props.project.revision, () => {
  if (!hasEdits.value || (draftSource === subtitleData.value && (!audioDirty.value || draftAudioSource === savedAudio.value))) draftRevision = props.project.revision
})

function findFrame(shotId: string) {
  return frames.value.find((frame) => frame.shot.id === shotId)
}

function addCaption() {
  const frame = frames.value[frameIndex.value] ?? frames.value[0]
  if (!frame) return
  const start = Math.max(frame.start, Math.min(playhead.value, frame.end - 0.1))
  captions.value.push({ id: ++captionId, shotId: frame.shot.id, text: '', start: round3(start), end: round3(Math.min(frame.end, start + 1.5)) })
  selectedAudio.value = undefined
  selectedCaption.value = captionId
  rightModule.value = 'clip'
  dirty.value = true
}

function removeCaption() {
  if (!activeCue.value || disabled.value) return
  captions.value = captions.value.filter((cue) => cue.id !== selectedCaption.value)
  selectedCaption.value = undefined
  dirty.value = true
}

async function saveCaptions() {
  if (!hasEdits.value || disabled.value || !frames.value.length) return
  try {
    const current = contextKey.value
    const changes: { shotId: string; cues: Cue[] }[] = []
    for (const { shot, start, end } of frames.value) {
      const rows = captions.value.filter((cue) => cue.shotId === shot.id).sort((a, b) => Number(a.start) - Number(b.start))
      if (cueSignature(rows, start) === savedByShot.get(shot.id)) continue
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
    const order = orderDirty.value ? [...shotOrder.value] : undefined
    const audio = audioDirty.value ? audioChanges.value : undefined
    if (!changes.length && !order && !audio) { loadCaptions(); return }
    saving.value = true
    const project = await shotOperation(props.project.id, props.episode.id, {
      revision: draftRevision, operation: 'episode-subtitles', captions: changes, shotOrder: order, audioTracks: audio,
    })
    if (contextKey.value === current) {
      dirty.value = false
      shotOrder.value = []
      audioChanges.value = {}
      emit('updated', project)
      await nextTick()
      if (contextKey.value === current) loadCaptions()
      toast(t(order ? '镜头顺序已同步到镜头视频' : audio ? '时间线已保存' : '字幕已保存'))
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

const hasAnalysis = computed(() => segment.value?.frames.some(({ shot }) => Boolean(currentAnalysis(shot))))
const staleAnalysis = computed(() => segment.value?.frames.some(({ shot }) => analysisFor(shot)?.cues?.length && !currentAnalysis(shot)))

function recognize() {
  if (disabled.value || !segment.value) return
  player.value?.pause()
  emit('job', 'subtitle-align', { episodeId: props.episode.id, segmentId: segment.value.id, language: language.value }, t('字幕识别完成，可采用识别结果'))
}

async function useRecognition() {
  const target = segment.value
  if (disabled.value || !target) return
  player.value?.pause()
  if (!await confirmDialog(t('采用本分段的识别结果，替换已识别镜头的字幕草稿？')) || segment.value?.id !== target.id) return
  for (const { shot, start } of segment.value.frames) {
    const analysis = currentAnalysis(shot)
    if (!analysis) continue
    captions.value = captions.value.filter((cue) => cue.shotId !== shot.id)
    captions.value.push(...analysis.cues.map((cue) => ({ ...cue, id: ++captionId, shotId: shot.id, start: round3(start + cue.start), end: round3(start + cue.end) })))
  }
  dirty.value = true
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
  if (!hasEdits.value && !styleDirty.value) return true
  return confirmDialog(t('当前有未保存的时间线修改，确认离开？'))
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

defineExpose({ confirmDiscard, hasDraft: () => hasEdits.value || styleDirty.value || saving.value })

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
const zoom = ref(64)
const timelineWidth = computed(() => Math.max(1, duration.value * zoom.value))
const timelineScroll = ref<HTMLElement>()
const audioLengths = ref<Record<string, number>>({})
const audioInput = ref<HTMLInputElement>()
const audioHost = ref<HTMLElement>()
const episodeDuration = computed(() => Math.min(600, duration.value))
const freeAudioKind = computed(() => audioKinds.find((kind) => !audioTrack(kind)?.url))
const activeAudio = computed(() => audioKinds.flatMap((kind) => {
  const track = audioTrack(kind)
  const url = mediaFallback(mediaUrl(track?.url))
  return track && url ? [{ kind, track, url }] : []
}))
type AudioClip = { id: string; label: string; start: number; end: number; kind?: AudioKind }

function audioSourceEnd(track: DeliveryAudioTrack) {
  const url = mediaFallback(mediaUrl(track.url))
  return Math.min(600, audioLengths.value[url] || (Number(track.sourceStart ?? 0) + Number(track.duration ?? 0)))
}

function audioDuration(track: DeliveryAudioTrack) {
  const available = Math.max(0, audioSourceEnd(track) - Number(track.sourceStart ?? 0))
  const trim = Number(track.duration ?? 0)
  return trim > 0 ? Math.min(trim, available) : available
}

const audioTracks = computed(() => {
  const original = Number(props.episode.delivery?.originalVolume ?? 1) > 0
    ? frames.value.filter((item) => source(item.shot)).map((item) => ({ id: item.shot.id, label: t('视频原声'), start: item.start, end: item.end }))
    : []
  const rows: AudioClip[][] = [original]
  for (const { kind, track } of activeAudio.value) {
    const start = Number(track.start ?? 0)
    const end = Math.min(duration.value, track.loop ? duration.value : start + audioDuration(track))
    if (end > Math.max(0, start)) rows.push([{ id: kind, kind, label: track.name || t('音频'), start: Math.max(0, start), end }])
  }
  return rows
})

function recordAudioLength(url: string, event: Event) {
  const length = (event.currentTarget as HTMLAudioElement).duration
  if (Number.isFinite(length) && length > 0) audioLengths.value[url] = length
  syncTimelineAudio()
}

function changeAudio(kind: AudioKind, track: DeliveryAudioTrack | null) {
  if (!audioDirty.value) draftAudioSource = savedAudio.value
  const existing = props.episode.delivery?.[kind] ?? null
  const next = { ...audioChanges.value }
  if (JSON.stringify(existing) === JSON.stringify(track)) delete next[kind]
  else next[kind] = track
  audioChanges.value = next
}

async function uploadTimelineAudio(event: Event) {
  const input = event.currentTarget as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  const kind = freeAudioKind.value
  if (!file || !kind || disabled.value) return
  if (file.size > 16 * 1024 * 1024) { toast(t('音频文件不能超过 16 MB'), true); return }
  const current = contextKey.value
  uploadingAudio.value = true
  try {
    const { url, duration: sourceDuration } = await uploadMedia('audio', file)
    if (current !== contextKey.value || props.mergeActive) return
    if (sourceDuration && Number.isFinite(sourceDuration) && sourceDuration > 0) {
      audioLengths.value[mediaFallback(mediaUrl(url))] = sourceDuration
    }
    insertTimelineAudio(kind, url, file.name, 1)
  } catch (err) {
    toast(err instanceof Error ? err.message : t('上传失败'), true)
  } finally { uploadingAudio.value = false }
}

function insertTimelineAudio(kind: AudioKind, url: string, name: string, volume: number) {
  const start = Math.min(playhead.value, Math.max(0, episodeDuration.value - 0.1))
  changeAudio(kind, { name, url: mediaFallback(url), start, sourceStart: 0, duration: 0, volume })
  selectedCaption.value = undefined
  selectedAudio.value = kind
}

function addLibraryMusic(item: TimelineMediaItem) {
  if (disabled.value) return
  if (props.mergeActive) {
    pauseLibraryMusic()
    emit('add-merge-music', item)
    return
  }
  const kind = freeAudioKind.value
  if (!kind || !frames.value.length) return
  pauseLibraryMusic()
  insertTimelineAudio(kind, item.image, item.name, 0.2)
}

function removeAudio() {
  const kind = selectedAudio.value
  if (!kind || disabled.value) return
  audioGesture = undefined
  audioHost.value?.querySelector<HTMLAudioElement>(`audio[data-kind="${kind}"]`)?.pause()
  changeAudio(kind, null)
  selectedAudio.value = undefined
}

function timelineKeys(event: KeyboardEvent) {
  if ((event.key !== 'Delete' && event.key !== 'Backspace') || !selectedAudio.value || disabled.value || event.isComposing) return
  if (event.target instanceof Element && event.target.closest('input, textarea, select, [contenteditable]')) return
  event.preventDefault()
  event.stopPropagation()
  removeAudio()
}

let audioGesture: { kind: AudioKind; track: DeliveryAudioTrack; mode: TrimMode; pointer: number; x: number; moved: boolean } | undefined

function selectAudio(clip: AudioClip) {
  selectedAudio.value = clip.kind
  selectedCaption.value = undefined
  seek(clip.start, false)
}

function editAudio(kind: AudioKind, track: DeliveryAudioTrack, mode: TrimMode, delta: number) {
  const start = Number(track.start ?? 0)
  const from = Number(track.sourceStart ?? 0)
  const length = audioDuration(track)
  if (!(length > 0)) return
  const minimum = Math.min(length, 0.05)
  if (mode === 'move') {
    const limit = track.loop ? episodeDuration.value - minimum : episodeDuration.value - length
    const next = round3(Math.max(0, Math.min(start + delta, Math.max(start, limit))))
    changeAudio(kind, next !== start ? { ...track, start: next } : track)
    return
  }
  if (mode === 'start') {
    const shift = Math.max(-Math.min(start, from), Math.min(delta, length - minimum))
    changeAudio(kind, Math.abs(shift) >= 0.001 ? { ...track, start: round3(start + shift), sourceStart: round3(from + shift), duration: round3(length - shift), loop: false } : track)
  } else {
    const limit = Math.min(audioSourceEnd(track) - from, Math.max(length, episodeDuration.value - start))
    // A track can extend past the end of the episode. Trim from the visible edge.
    const visibleLength = Math.min(length, duration.value - start)
    const edge = delta < 0 && !track.loop ? visibleLength : length
    const next = round3(Math.min(limit, Math.max(minimum, edge + delta)))
    changeAudio(kind, next !== round3(length) ? { ...track, duration: next, loop: false } : track)
  }
}

function grabAudio(event: PointerEvent, clip: AudioClip, mode: TrimMode) {
  if (event.button !== 0) return
  if (mode === 'move') selectAudio(clip)
  if (!clip.kind || disabled.value) return
  const track = audioTrack(clip.kind)
  if (!track) return
  audioGesture = { kind: clip.kind, track: { ...track }, mode, pointer: event.pointerId, x: event.clientX, moved: false }
  const handle = event.currentTarget as HTMLElement
  if (mode !== 'move') handle.focus({ preventScroll: true })
  handle.setPointerCapture(event.pointerId)
}

function dragAudio(event: PointerEvent) {
  const gesture = audioGesture
  if (!gesture || gesture.pointer !== event.pointerId || disabled.value) return
  const delta = event.clientX - gesture.x
  if (!gesture.moved && Math.abs(delta) < 3) return
  gesture.moved = true
  editAudio(gesture.kind, gesture.track, gesture.mode, delta / zoom.value)
}

function endAudioDrag(event: PointerEvent) {
  if (audioGesture?.pointer === event.pointerId) audioGesture = undefined
}

function nudgeAudio(kind: AudioKind | undefined, edge: 'start' | 'end', delta: number) {
  if (!kind || disabled.value) return
  const track = audioTrack(kind)
  if (track) editAudio(kind, track, edge, delta)
}
const tickStep = computed(() => zoom.value >= 48 ? 1 : zoom.value >= 28 ? 2 : 5)
const ticks = computed(() => Array.from({ length: Math.floor(duration.value / tickStep.value) + 1 }, (_, i) => i * tickStep.value))

function clipStyle(start: number, end: number) {
  return { left: `${Number(start) * zoom.value}px`, width: `${Math.max(2, (Number(end) - Number(start)) * zoom.value)}px` }
}

function scrubTimeline(event: PointerEvent) {
  const ruler = event.currentTarget as HTMLElement
  if (event.type === 'pointerdown') {
    if (event.button !== 0) return
    ruler.setPointerCapture(event.pointerId)
  } else if (!ruler.hasPointerCapture(event.pointerId)) return
  seek((event.clientX - ruler.getBoundingClientRect().left) / zoom.value)
}

function scrubKeys(event: KeyboardEvent) {
  const delta = event.shiftKey ? 1 : 1 / 24
  const targets: Record<string, number> = { ArrowLeft: playhead.value - delta, ArrowRight: playhead.value + delta, Home: 0, End: duration.value }
  if (!Object.hasOwn(targets, event.key)) return
  event.preventDefault()
  seek(targets[event.key])
}

function selectCue(cue: Caption) {
  selectedAudio.value = undefined
  selectedCaption.value = cue.id
  rightModule.value = 'clip'
  player.value?.pause()
  seek(Number(cue.start), false)
}

type TrimMode = 'move' | 'start' | 'end'
let captionGesture: { cue: Caption; pointer: number; x: number; start: number; end: number; mode: TrimMode } | undefined

function adjustCue(cue: Caption, mode: TrimMode, delta: number, start = Number(cue.start), end = Number(cue.end)) {
  const shot = findFrame(cue.shotId)
  if (!shot || disabled.value || !Number.isFinite(start) || !Number.isFinite(end) || end <= start) return
  let lower = shot.start
  let upper = shot.end
  for (const other of captions.value) {
    if (other.id === cue.id || other.shotId !== cue.shotId) continue
    if (other.end <= start) lower = Math.max(lower, Number(other.end))
    if (other.start >= end) upper = Math.min(upper, Number(other.start))
  }
  const minimum = Math.min(end - start, 1 / 24)
  const from = mode === 'end' ? start : Math.max(lower, Math.min(start + delta, mode === 'move' ? upper - (end - start) : end - minimum))
  const to = mode === 'start' ? end : mode === 'move' ? from + (end - start) : Math.min(upper, Math.max(end + delta, start + minimum))
  const nextStart = round3(from)
  const nextEnd = round3(to)
  if (nextStart >= nextEnd || (cue.start === nextStart && cue.end === nextEnd)) return
  cue.start = nextStart
  cue.end = nextEnd
  dirty.value = true
}

function grabCue(event: PointerEvent, cue: Caption, mode: TrimMode) {
  if (event.button !== 0) return
  if (mode === 'move') selectCue(cue)
  if (disabled.value) return
  const handle = event.currentTarget as HTMLElement
  captionGesture = { cue, pointer: event.pointerId, x: event.clientX, start: Number(cue.start), end: Number(cue.end), mode }
  handle.setPointerCapture(event.pointerId)
}

function dragCue(event: PointerEvent) {
  const gesture = captionGesture
  if (!gesture || gesture.pointer !== event.pointerId) return
  adjustCue(gesture.cue, gesture.mode, (event.clientX - gesture.x) / zoom.value, gesture.start, gesture.end)
}

function endCueDrag(event: PointerEvent) {
  if (captionGesture?.pointer === event.pointerId) captionGesture = undefined
}

const videoLane = ref<HTMLElement>()
const shotDrop = ref('')
let shotGesture: { id: string; pointer: number; x: number } | undefined

function selectShot(item: Frame) {
  selectedAudio.value = undefined
  seek(item.start, undefined, item.index)
  emit('select', item.shot.id)
}

function videoClipLabel(item: Frame) {
  const group = segments.value[groupByShot.value.get(item.shot.id) ?? -1]
  const shotLabel = `${t('镜头')} ${item.index + 1}`
  if (!group) return shotLabel
  const label = segmentLabel(group.index)
  return group.frames.length > 1 ? `${label} · ${shotLabel}` : label
}

function grabShot(event: PointerEvent, item: Frame) {
  if (event.button !== 0) return
  selectShot(item)
  if (disabled.value || (segment.value?.frames.length ?? 0) < 2 || !videoLane.value) return
  shotGesture = { id: item.shot.id, pointer: event.pointerId, x: event.clientX }
  videoLane.value.setPointerCapture(event.pointerId)
}

function dragShot(event: PointerEvent) {
  const gesture = shotGesture
  if (!gesture || gesture.pointer !== event.pointerId || !videoLane.value) return
  if (Math.abs(event.clientX - gesture.x) < 4) { shotDrop.value = ''; return }
  const at = (event.clientX - videoLane.value.getBoundingClientRect().left) / zoom.value
  const target = frameAt(at)?.shot.id
  shotDrop.value = target && target !== gesture.id && groupByShot.value.get(target) === groupByShot.value.get(gesture.id) ? target : ''
}

function cancelShotDrag(event?: PointerEvent) {
  if (event && event.pointerId !== shotGesture?.pointer) return
  shotGesture = undefined
  shotDrop.value = ''
}

function endShotDrag(event: PointerEvent) {
  if (!shotGesture || shotGesture.pointer !== event.pointerId) return
  const { id } = shotGesture
  const target = shotDrop.value
  cancelShotDrag(event)
  if (target && !disabled.value) moveTimelineShot(id, target)
}

function moveTimelineShot(id: string, target: string) {
  const before = frames.value
  const ordered = before.map((item) => item.shot.id)
  const from = ordered.indexOf(id)
  const to = ordered.indexOf(target)
  if (from < 0 || to < 0 || to === from) return
  const [moved] = ordered.splice(from, 1)
  ordered.splice(to, 0, moved)
  shotOrder.value = ordered.every((shotId, i) => shotId === storedFrames.value[i]?.shot.id) ? [] : ordered

  const oldStarts = new Map(before.map((item) => [item.shot.id, item.start]))
  const newStarts = new Map(frames.value.map((item) => [item.shot.id, item.start]))
  for (const cue of captions.value) {
    const shift = (newStarts.get(cue.shotId) ?? 0) - (oldStarts.get(cue.shotId) ?? 0)
    if (!shift) continue
    if (typeof cue.start === 'number') cue.start = round3(cue.start + shift)
    if (typeof cue.end === 'number') cue.end = round3(cue.end + shift)
  }
  player.value?.pause()
  seek(newStarts.get(id) ?? 0, false, to)
}
const mediaError = ref('')
const fallbackFor = ref('')
const dimensions = ref('')
const previewRatio = ref(0)
const version = ref('original')
type SegmentOutput = { segmentId: string; url: string; resolution: number; enhanced: boolean; downloadUrl?: string }
const rendered = shallowRef<SegmentOutput>()
const selectedOutput = computed(() => rendered.value?.segmentId === segment.value?.id ? rendered.value : undefined)
let exportRequest: AbortController | undefined
let pendingEnhance: { quote: string; key: string } | undefined
let resume = false
const nextPlayable = computed(() => frames.value.slice(frameIndex.value + 1).find(({ shot }) => source(shot)))
const previewUrl = computed(() => {
  if (version.value === 'output') return selectedOutput.value?.url ?? ''
  const original = source(frame.value?.shot)
  return fallbackFor.value === original ? mediaFallback(original) : original
})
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
  captionGesture = undefined
  audioGesture = undefined
  audioChanges.value = {}
  selectedAudio.value = undefined
  pauseTimelineAudio()
  cancelShotDrag()
  discardRender()
  player.value?.pause()
  resume = false
  const first = storedFrames.value.find(({ shot }) => shot.id === props.selectedId)
    ?? storedFrames.value.find(({ shot }) => source(shot)) ?? storedFrames.value[0]
  playhead.value = first?.start ?? 0
  activeShotId.value = first?.shot.id ?? ''
  fallbackFor.value = ''
  mediaError.value = ''
  dimensions.value = ''
  previewRatio.value = 0
  style.value = readStyle()
  loadCaptions()
}, { immediate: true })
watch(storedFrames, () => {
  const active = frame.value
  if (active) {
    if (playhead.value < active.start || playhead.value > active.end) seek(active.start, false, active.index)
    return
  }
  const first = frames.value.find(({ shot }) => source(shot)) ?? frames.value[0]
  if (first) seek(first.start, false, first.index)
  else {
    activeShotId.value = ''
    playhead.value = 0
  }
})
watch([frameIndex, timelineScroll], () => {
  const scroll = timelineScroll.value
  if (!scroll) return
  const position = playhead.value * zoom.value
  if (position < scroll.scrollLeft || position > scroll.scrollLeft + scroll.clientWidth - 12) {
    scroll.scrollLeft = Math.max(0, position - scroll.clientWidth / 4)
  }
}, { flush: 'post' })
watch(() => props.project.revision, discardRender)
onBeforeUnmount(discardRender)
onBeforeUnmount(pauseTimelineAudio)

function frameAt(seconds: number, items = frames.value): Frame | undefined {
  let index = items.length - 1
  while (index > 0 && items[index].start > seconds) index--
  return items[index]
}

function updatePosition() {
  const el = player.value
  if (!el || el.readyState < 1) return
  const active = frame.value
  el.currentTime = version.value === 'output'
    ? Math.min(el.duration, Math.max(0, playhead.value - (segment.value?.start ?? 0)))
    : Math.min(el.duration, (active?.shot.sourceStart || 0) + Math.max(0, playhead.value - (active?.start || 0)))
  if (resume) {
    resume = false
    void el.play().catch(() => {})
  }
  syncTimelineAudio()
}

function pauseTimelineAudio() {
  audioHost.value?.querySelectorAll('audio').forEach((audio) => audio.pause())
}

function syncTimelineAudio() {
  if (props.mergeActive || version.value !== 'original') { pauseTimelineAudio(); return }
  const playing = !!player.value && !player.value.paused && !player.value.ended && !player.value.seeking
  if (player.value) player.value.volume = Math.max(0, Math.min(1, Number(props.episode.delivery?.originalVolume ?? 1)))
  const at = playhead.value
  for (const { kind, track } of activeAudio.value) {
    const audio = audioHost.value?.querySelector<HTMLAudioElement>(`audio[data-kind="${kind}"]`)
    if (!audio || audio.readyState < 1) continue
    const elapsed = at - Number(track.start ?? 0)
    const length = audioDuration(track)
    if (elapsed < 0 || !(length > 0) || (!track.loop && elapsed >= length)) { audio.pause(); continue }
    const position = Number(track.sourceStart ?? 0) + (track.loop ? elapsed % length : elapsed)
    if (Math.abs(audio.currentTime - position) > 0.2) audio.currentTime = position
    audio.volume = Math.max(0, Math.min(1, Number(track.volume ?? (kind === 'music' ? 0.2 : 1))))
    if (playing && audio.paused) void audio.play().catch(() => {})
    if (!playing && !audio.paused) audio.pause()
  }
}

watch(activeAudio, syncTimelineAudio, { flush: 'post' })

function loaded() {
  const el = player.value
  if (!el) return
  dimensions.value = el.videoWidth && el.videoHeight ? `${el.videoWidth} × ${el.videoHeight}` : ''
  previewRatio.value = el.videoWidth > 0 && el.videoHeight > 0 ? el.videoWidth / el.videoHeight : 0
  updatePosition()
}

function seek(seconds: number, keepPlaying = resume || Boolean(player.value && !player.value.paused), shotIndex?: number) {
  if (!Number.isFinite(seconds)) return
  const position = Math.max(0, Math.min(duration.value, seconds))
  const target = shotIndex === undefined ? frameAt(position) : frames.value[shotIndex]
  if (!target) return
  const wasUrl = previewUrl.value
  if (version.value === 'output' && groupByShot.value.get(target.shot.id) !== segment.value?.index) {
    version.value = 'original'
  }
  activeShotId.value = target.shot.id
  playhead.value = position
  mediaError.value = ''
  resume = keepPlaying && Boolean(previewUrl.value)
  if (previewUrl.value === wasUrl) updatePosition()
  else {
    dimensions.value = ''
    previewRatio.value = 0
  }
}

function tick() {
  const el = player.value
  const active = frame.value
  if (!el || !active || el.seeking || el.readyState < 2) return
  if (version.value === 'output') {
    const target = segment.value
    if (!target) return
    playhead.value = Math.min(target.end, target.start + el.currentTime)
    activeShotId.value = frameAt(playhead.value, target.frames)?.shot.id ?? active.shot.id
    return
  }
  const local = el.currentTime - (active.shot.sourceStart || 0)
  playhead.value = Math.min(active.end, Math.max(active.start, active.start + local))
  const next = nextPlayable.value
  if (next && !el.paused && !el.ended && (playhead.value >= next.start || local >= active.shot.duration)) {
    seek(next.start, true, next.index)
  } else if (local < 0 || local >= active.shot.duration) {
    if (local < 0) seek(active.start, undefined, active.index)
    else el.pause()
  }
}

function ended() {
  const next = nextPlayable.value
  if (version.value === 'original' && next) seek(next.start, true, next.index)
}

function onVideoError() {
  const original = source(frame.value?.shot)
  if (version.value === 'original' && original !== fallbackFor.value && mediaFallback(original) !== original) {
    fallbackFor.value = original
  } else {
    resume = false
    mediaError.value = t('当前视频无法播放')
  }
}

function chooseVersion(next: string) {
  if (next === version.value || (next === 'output' && !selectedOutput.value)) return
  resume = Boolean(player.value && !player.value.paused)
  version.value = next
  if (next !== 'original') pauseTimelineAudio()
  dimensions.value = ''
  previewRatio.value = 0
  mediaError.value = ''
  if (next === 'original') seek(playhead.value, resume, frameIndex.value)
}

async function makeOutput(enhance: boolean) {
  const target = segment.value
  if (!target?.ready || disabled.value) return
  if (hasEdits.value || styleDirty.value) { toast(t('请先保存时间线和字幕样式'), true); return }
  const { id: projectId, revision } = props.project
  const episodeId = props.episode.id
  const resolution = enhance ? quality.value : Number(props.episode.delivery?.resolution ?? 720)
  const key = contextKey.value
  const controller = new AbortController()
  exportRequest = controller
  processing.value = true
  player.value?.pause()
  resume = false
  try {
    let output: SegmentOutput
    if (enhance) {
      const input = { kind: 'segment-enhance', revision, episodeId, segmentId: target.id, resolution }
      const { data: quote } = await billingApi.quote(projectId, input, controller.signal)
      if (controller.signal.aborted) return
      if (quote.required && !await confirmQuote(quote)) return
      if (controller.signal.aborted) return
      if (pendingEnhance?.quote !== quote.hash) pendingEnhance = { quote: quote.hash, key: crypto.randomUUID() }
      const submission = pendingEnhance
      const job = await enqueueJob(projectId, { kind: input.kind, input, quoteHash: quote.hash, idempotencyKey: submission.key }).catch((error) => {
        if (pendingEnhance === submission && error instanceof ApiClientError && error.status !== undefined && error.status < 500) pendingEnhance = undefined
        throw error
      })
      if (pendingEnhance === submission) pendingEnhance = undefined
      const status = await waitJob(job.id, undefined, () => getJob(job.id), 2500, 30 * 60_000)
      if (controller.signal.aborted || key !== contextKey.value) return
      if (status.status !== 'completed') throw new Error(status.error || t('高清化未完成'))
      const downloadUrl = segmentEnhanceVideoUrl(job.id)
      output = { segmentId: target.id, url: `${downloadUrl}?inline=1`, downloadUrl, resolution, enhanced: true }
    } else {
      const file = await exportSegmentVideo(projectId, episodeId, target.id, revision, resolution, controller.signal)
      if (controller.signal.aborted || key !== contextKey.value) return
      if (file.size === 0 || !file.type.includes('video/')) throw new Error(t('未能生成分段视频'))
      output = { segmentId: target.id, url: URL.createObjectURL(file), resolution, enhanced: false }
    }
    if (segment.value?.id !== target.id) chooseVersion('original')
    if (rendered.value) URL.revokeObjectURL(rendered.value.url)
    rendered.value = output
    if (!enhance) downloadOutput()
    else if (segment.value?.id === target.id) chooseVersion('output')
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
  const output = rendered.value
  const target = segments.value.find((item) => item.id === output?.segmentId)
  if (!output || !target) return
  const link = document.createElement('a')
  link.href = output.downloadUrl || output.url
  link.download = `${props.episode.title || props.project.title}-分段${target.index + 1}-${output.resolution}p.mp4`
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
const hasSource = computed(() => shots.value.some((shot) => Boolean(source(shot))))
</script>

<template>
  <section class="segment-workspace" aria-labelledby="subtitle-workspace-title">
    <header class="segment-toolbar">
      <h2 id="subtitle-workspace-title">{{ t('字幕与高清') }}</h2>
      <div class="segment-actions">
        <slot name="export-script" />
        <slot name="merge" />
        <button v-if="segment && !mergeActive" type="button" :disabled="!segment.ready || disabled" @click="makeOutput(false)"><Download :size="15" />{{ t('导出当前分段视频') }}</button>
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

    <div>
      <div class="segment-columns">
          <aside class="segment-tools">
            <div class="workspace-modules" role="group" :aria-label="t('工作区设置')">
              <button type="button" :aria-pressed="leftModule === 'base'" @click="leftModule = 'base'">{{ t('基础设置') }}</button>
              <button type="button" :aria-pressed="leftModule === 'music'" @click="leftModule = 'music'">{{ t('音乐库') }}</button>
              <button type="button" :aria-pressed="leftModule === 'subtitles'" @click="leftModule = 'subtitles'">{{ t('字幕') }}</button>
            </div>
            <section v-if="segment && !mergeActive" v-show="leftModule === 'base'">
              <h3>{{ t('高清化 · {0}', segmentLabel(segment.index)) }}</h3>
              <label>{{ t('输出画质') }}
                <select v-model.number="quality" :disabled="disabled">
                  <option v-for="n in resolutions" :key="n" :value="n">{{ n }}p</option>
                </select>
              </label>
              <button type="button" :disabled="!segment.ready || disabled" @click="makeOutput(true)">{{ t('开始增强画质') }}</button>
              <button v-if="selectedOutput?.enhanced" type="button" @click="downloadOutput"><Download :size="15" />{{ t('下载高清版') }}</button>
            </section>
            <section v-show="leftModule === 'base'" class="workspace-panel">
              <slot name="sound" />
            </section>
            <section v-if="leftModule === 'music' || leftModule === 'subtitles'" ref="musicShelf" class="media-library" @play.capture="previewLibraryMusic">
              <p v-if="libraryState[leftModule] === 'loading'" role="status">{{ t('加载中…') }}</p>
              <button v-else-if="libraryState[leftModule] === 'error'" type="button" @click="loadLibrary(leftModule)">{{ t('加载失败，点击重试') }}</button>
              <p v-else-if="!libraries[leftModule].length" role="status">{{ t(leftModule === 'music' ? '音乐库暂无音频' : '暂无字幕图片') }}</p>
              <template v-else-if="leftModule === 'music'">
                <article v-for="item in libraries.music" :key="item.id">
                  <div class="music-library-title"><img v-if="item.cover" :src="mediaUrl(item.coverUrl || item.cover)" alt="" loading="lazy" /><strong>{{ item.name }}</strong></div>
                  <audio controls preload="none" :src="mediaUrl(item.imageUrl || item.image)" />
                <button type="button" :disabled="disabled || (!mergeActive && (!frames.length || !freeAudioKind))" @click="addLibraryMusic(item)"><Plus :size="14" />{{ t('添加到时间线') }}</button>
                </article>
              </template>
              <div v-else class="subtitle-image-grid">
                <figure v-for="item in libraries.subtitles" :key="item.id">
                  <img :src="mediaUrl(item.imageUrl || item.image)" :alt="item.name" loading="lazy" />
                  <figcaption>{{ item.name }}</figcaption>
                </figure>
              </div>
            </section>
          </aside>

          <div v-if="segments.length || mergeActive" ref="stage" class="segment-preview">
            <div class="preview-header">
              <h3>{{ mergeActive ? t('预览视频') : t('本集预览') }}</h3>
              <div class="segment-actions">
                <template v-if="!mergeActive">
                <span v-if="segment" class="preview-segment">{{ segmentLabel(segment.index) }}</span>
                <button type="button" :disabled="!selectedOutput?.enhanced" @click="chooseVersion(version === 'original' ? 'output' : 'original')">{{ t('高清对比') }}</button>
                <select :value="version" :aria-label="t('预览视频选择')" @change="chooseVersion(($event.target as HTMLSelectElement).value)">
                  <option value="original">{{ t('原始视频') }}{{ version === 'original' && dimensions ? ` · ${dimensions}` : '' }}</option>
                  <option v-if="selectedOutput" value="output">{{ t(selectedOutput.enhanced ? '高清版' : '导出版') }} · {{ selectedOutput.resolution }}p</option>
                </select>
                <button type="button" :disabled="!previewUrl" @click="fullscreen" :title="t('放大预览')" :aria-label="t('放大预览')"><Maximize :size="15" /></button>
                </template>
              </div>
            </div>
            <div v-if="mergeActive" ref="mergedPreview" class="merged-preview" />
            <div v-else class="preview-body">
              <div class="video-stage" :style="monitorCss">
                <video v-if="previewUrl" :key="previewUrl" ref="player" :src="previewUrl" controls playsinline preload="metadata"
                  @loadedmetadata="loaded" @timeupdate="tick(); syncTimelineAudio()" @ended="ended(); pauseTimelineAudio()"
                  @error="onVideoError(); pauseTimelineAudio()" @playing="pauseLibraryMusic(); syncTimelineAudio()" @pause="pauseTimelineAudio()"
                  @seeking="pauseTimelineAudio()" @seeked="syncTimelineAudio()" />
                <img v-else-if="frame && poster(frame.shot)" :src="poster(frame.shot)" :alt="t('当前镜头画面')" />
                <div v-else class="preview-empty"><Film :size="22" />{{ t('当前镜头暂无视频') }}</div>
                <div v-if="currentCaption" class="preview-caption" :class="{ draggable: isDraggable, dragging: dragPointer !== null }"
                  :style="captionCss" :title="isDraggable ? t('拖动调整字幕位置') : undefined"
                  @pointerdown="startCaptionDrag" @pointermove="dragCaption" @lostpointercapture="dragPointer = null">{{ currentCaption }}</div>
              </div>
            </div>
            <p v-if="!mergeActive && (mediaError || processing)" class="preview-status" role="status">{{ mediaError || t('正在处理分段视频…') }}</p>
          </div>
          <slot v-else name="empty" />

          <aside class="segment-settings">
            <div v-if="mergeActive" ref="mergedInspector" />
            <template v-else>
            <div class="workspace-modules" role="group" :aria-label="t('字幕设置')">
              <button type="button" :aria-pressed="rightModule === 'clip'" @click="rightModule = 'clip'">{{ t('片段') }}</button>
              <button type="button" :aria-pressed="rightModule === 'style'" @click="rightModule = 'style'">{{ t('样式') }}</button>
              <button type="button" :aria-pressed="rightModule === 'position'" @click="rightModule = 'position'">{{ t('位置') }}</button>
            </div>
            <fieldset v-if="rightModule === 'clip' && activeCue" :key="activeCue.id" class="selected-cue" :disabled="disabled">
              <legend>{{ t('字幕文字') }}</legend>
              <textarea v-model="activeCue.text" rows="2" maxlength="1000" :aria-label="t('字幕文字')" @input="dirty = true" />
              <div class="cue-times">
                <label>{{ t('开始') }}<input v-model.number="activeCue.start" type="number" inputmode="decimal" step="0.001" :min="findFrame(activeCue.shotId)?.start" :max="findFrame(activeCue.shotId)?.end" @input="dirty = true" /></label>
                <label>{{ t('结束') }}<input v-model.number="activeCue.end" type="number" inputmode="decimal" step="0.001" :min="findFrame(activeCue.shotId)?.start" :max="findFrame(activeCue.shotId)?.end" @input="dirty = true" /></label>
              </div>
              <div class="settings-buttons">
                <label class="toggle"><input v-model="activeCue.hidden" type="checkbox" @change="dirty = true" />{{ t('隐藏字幕') }}</label>
                <button type="button" :aria-label="t('删除字幕')" :title="t('删除字幕')" @click="removeCaption"><Trash2 :size="15" /></button>
              </div>
            </fieldset>
            <p v-else-if="rightModule === 'clip'" class="settings-hint">{{ t('从时间线选择一个字幕片段') }}</p>
            <fieldset v-if="rightModule === 'style'" :disabled="disabled">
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
              <details v-if="style.outline && !style.background" class="subtitle-shadow">
                <summary>{{ t('高级阴影') }}</summary>
                <label>{{ t('模糊 (px)') }}<input v-model.number="style.shadowBlur" type="number" min="0" max="10" /></label>
                <label>{{ t('水平偏移 (px)') }}<input v-model.number="style.shadowX" type="number" min="-20" max="20" /></label>
                <label>{{ t('垂直偏移 (px)') }}<input v-model.number="style.shadowY" type="number" min="-20" max="20" /></label>
              </details>
            </fieldset>
            <fieldset v-if="rightModule === 'position'" :disabled="disabled">
              <label>{{ t('对齐') }}<select v-model="style.align"><option value="left">{{ t('左对齐') }}</option><option value="center">{{ t('居中') }}</option><option value="right">{{ t('右对齐') }}</option></select></label>
              <label>{{ t('字幕位置') }}<select v-model="style.position"><option value="top">{{ t('顶部') }}</option><option value="middle">{{ t('居中') }}</option><option value="bottom">{{ t('底部') }}</option></select></label>
              <label v-if="style.position !== 'middle'">{{ t('字幕边距 (px)') }}<input v-model.number="style.margin" type="number" min="0" max="400" /></label>
              <label v-if="segment" class="toggle"><input v-model="showCaptions" type="checkbox" />{{ t('预览字幕') }}</label>
            </fieldset>
            <div v-if="rightModule !== 'clip'" class="settings-buttons module-actions">
              <button type="button" :disabled="disabled" @click="style = readStyle()">{{ t('重置') }}</button>
              <button type="button" :disabled="disabled || !styleDirty" @click="saveStyle"><Save :size="15" />{{ t('保存') }}</button>
            </div>
            </template>
          </aside>
      </div>

      <slot v-if="mergeActive && mergedPreview && mergedInspector" name="merged-timeline" :preview-target="mergedPreview" :inspector-target="mergedInspector" />
             <section v-if="segments.length && !mergeActive" class="caption-section" :aria-label="t('本集时间线')" @keydown="timelineKeys">
              <div class="caption-header">
                <div class="segment-actions caption-recognition">
                  <h3>{{ t('字幕片段') }} · {{ captions.length }}</h3>
                  <select v-model="language" :aria-label="t('识别语言')" :disabled="disabled">
                    <option value="auto">{{ t('自动识别') }}</option><option value="zh">中文</option><option value="en">English</option>
                    <option value="ja">日本語</option><option value="ko">한국어</option>
                  </select>
                    <button v-if="segment" type="button" :disabled="!segment.hasVideo || disabled" @click="recognize">
                     <ScanLine :size="15" />{{ t(hasAnalysis || staleAnalysis ? '{0} · 重新识别字幕' : '{0} · 识别字幕', segmentLabel(segment.index)) }}
                  </button>
                  <button v-if="hasAnalysis" type="button" :disabled="disabled" @click="useRecognition">{{ t('采用识别字幕') }}</button>
                </div>
                <div class="segment-actions">
                  <button type="button" :disabled="disabled" @click="addCaption"><Plus :size="15" />{{ t('新增片段') }}</button>
                  <button type="button" :disabled="!hasEdits || disabled" @click="saveCaptions"><Save :size="15" />{{ t(orderDirty || audioDirty ? '保存时间线' : '保存字幕') }}</button>
                </div>
              </div>
              <p v-if="staleAnalysis" class="preview-status warning">{{ t('输入视频已更新，请重新识别字幕') }}</p>
              <div class="timeline-tools">
                <span>{{ clock(playhead) }} / {{ clock(duration) }}</span>
                <div class="segment-actions">
                  <input ref="audioInput" type="file" accept=".mp3,.wav,audio/mpeg,audio/wav" hidden @change="uploadTimelineAudio" />
                  <button type="button" :disabled="disabled || !freeAudioKind" :title="freeAudioKind ? undefined : t('音轨已满，请先移除一条音频')" @click="audioInput?.click()">
                    <Upload :size="14" />{{ t(uploadingAudio ? '正在上传音频…' : '上传音频') }}
                  </button>
                   <button v-if="selectedAudio" type="button" aria-keyshortcuts="Delete Backspace" :disabled="disabled" @click="removeAudio"><Trash2 :size="14" />{{ t('移除音频') }}</button>
                  <button type="button" :aria-label="t('缩小时间线')" :disabled="zoom <= 16" @click="zoom = Math.max(16, zoom - 16)"><ZoomOut :size="15" /></button>
                  <button type="button" :aria-label="t('放大时间线')" :disabled="zoom >= 160" @click="zoom = Math.min(160, zoom + 16)"><ZoomIn :size="15" /></button>
                </div>
              </div>
              <div class="timeline-grid">
                <div class="timeline-labels" aria-hidden="true"><span></span><span>{{ t('字幕') }}</span><span>{{ t('视频') }}</span><span>{{ t('音频') }}</span></div>
                 <div ref="timelineScroll" class="timeline-scroll">
                   <div class="timeline-lanes" :style="{ width: `${timelineWidth}px` }">
                     <div class="timeline-ruler" role="slider" tabindex="0" :aria-label="t('本集预览进度')" :aria-valuemin="0" :aria-valuemax="duration"
                      :aria-valuenow="round3(playhead)" :aria-valuetext="clock(playhead)" @pointerdown="scrubTimeline" @pointermove="scrubTimeline" @keydown="scrubKeys">
                      <span v-for="second in ticks" :key="second" :style="{ left: `${second * zoom}px` }">{{ clock(second) }}</span>
                    </div>
                    <div class="timeline-lane subtitle-lane" :aria-label="t('字幕片段')"
                      @pointermove="dragCue" @pointerup="endCueDrag" @pointercancel="endCueDrag" @lostpointercapture="endCueDrag">
                      <TimelineRangeClip v-for="cue in captions" :key="cue.id" kind="字幕" :label="cue.text || t('新增片段')"
                        :selected="selectedCaption === cue.id" :can-trim="!disabled" :class="{ 'hidden-cue': cue.hidden }"
                        :style="clipStyle(cue.start, cue.end)" @select="selectCue(cue)" @grab="(event, mode) => grabCue(event, cue, mode)"
                        @nudge="(edge, delta) => adjustCue(cue, edge, delta)">
                        <span class="timeline-clip-label"><Captions :size="13" />{{ cue.text || t('新增片段') }}</span>
                      </TimelineRangeClip>
                    </div>
                    <div ref="videoLane" class="timeline-lane video-lane" @pointermove="dragShot" @pointerup="endShotDrag" @pointercancel="cancelShotDrag" @lostpointercapture="cancelShotDrag">
                       <TimelineRangeClip v-for="item in frames" :key="item.shot.id" kind="视频" :label="videoClipLabel(item)"
                         :selected="frameIndex === item.index" :can-trim="false" :style="clipStyle(item.start, item.end)" :data-shot-id="item.shot.id"
                         :class="{ 'shot-drop-target': shotDrop === item.shot.id, 'missing-video': !source(item.shot) }" @grab="(event) => grabShot(event, item)" @select="selectShot(item)">
                        <img v-if="poster(item.shot)" :src="poster(item.shot)" alt="" loading="lazy" draggable="false" />
                         <span class="timeline-clip-label"><Film :size="13" />{{ videoClipLabel(item) }}</span>
                      </TimelineRangeClip>
                    </div>
                    <div v-for="(row, index) in audioTracks" :key="row[0]?.kind ?? index" class="timeline-lane audio-lane" :aria-label="t('音频')"
                      @pointermove="dragAudio" @pointerup="endAudioDrag" @pointercancel="endAudioDrag" @lostpointercapture="endAudioDrag">
                      <TimelineRangeClip v-for="clip in row" :key="clip.id" kind="音频" :label="clip.label" :selected="!!clip.kind && selectedAudio === clip.kind" :can-trim="!!clip.kind && !disabled"
                        :style="clipStyle(clip.start, clip.end)" @grab="(event, mode) => grabAudio(event, clip, mode)" @select="selectAudio(clip)"
                        @nudge="(edge, delta) => nudgeAudio(clip.kind, edge, delta)">
                        <span class="timeline-clip-label"><AudioLines :size="13" />{{ clip.label }}</span>
                      </TimelineRangeClip>
                    </div>
                    <div class="timeline-playhead" :style="{ left: `${playhead * zoom}px` }" aria-hidden="true" />
                  </div>
                </div>
              </div>
            </section>
      <div ref="audioHost" hidden>
        <audio v-for="{ kind, url } in activeAudio" :key="`${kind}:${url}`" :data-kind="kind" :src="url" preload="metadata" @loadedmetadata="recordAudioLength(url, $event)" />
      </div>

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
  --timeline-trim-width: 5px;
  --timeline-trim-marker: 1px;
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
.preview-segment { color: var(--muted); }
.workspace-panel {
  --bg: #101010;
  --panel2: var(--raised);
  --border: var(--edge);
  --text: var(--fg);
  --dim: var(--muted);
  min-width: 0;
}
.workspace-modules { display: flex; gap: 4px; margin-bottom: 8px; }
.workspace-modules button { flex: 1; min-width: 0; }
.workspace-modules button[aria-pressed='true'] { border-color: var(--accent); color: var(--accent); }
.media-library article { display: grid; gap: 6px; padding: 7px 0; border-bottom: 1px solid var(--edge); }
.media-library audio { width: 100%; height: 32px; }
.music-library-title { display: flex; align-items: center; gap: 8px; }
.music-library-title img { width: 38px; height: 38px; border-radius: 5px; object-fit: cover; }
.media-library p { margin: 0; color: var(--muted); }
.subtitle-image-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 7px; }
.subtitle-image-grid figure { margin: 0; min-width: 0; }
.subtitle-image-grid img { width: 100%; height: 60px; object-fit: contain; }
.subtitle-image-grid figcaption { overflow-wrap: anywhere; color: var(--muted); }
.module-actions { margin-top: 8px; }
.settings-hint { color: var(--muted); font-size: 12px; }
.workspace-panel :deep(.form-field.two) { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px; }
.workspace-panel :deep(.actions) { flex-wrap: wrap; }
.workspace-panel :deep(.tm-share-copy) { flex-basis: 90px; }
  .workspace-panel :deep(.delivery-panel p) { margin: 4px 0 6px; font-size: 11px; }
.workspace-panel :deep(.tm-export-panel) { display: grid; gap: 6px; }
.workspace-panel :deep(.tm-export-panel h3) { margin-bottom: 4px; font-size: 13px; }
.workspace-panel :deep(.tm-export-panel p) { margin: 0; }
.workspace-panel :deep(.tm-share-bar) { gap: 5px; padding: 6px; }
.workspace-panel :deep(.actions .btn) { margin: 0; padding: 4px 6px; font-size: 11px; white-space: normal; }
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
.segment-actions, .settings-buttons { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.segment-actions { min-width: 0; max-width: 100%; }
.segment-workspace :where(button:not(.tm-share-switch), select, input:not([type=checkbox]):not([type=range]), textarea), .download-options a {
  appearance: none;
  border: 1px solid var(--edge);
  border-radius: 6px;
  background: var(--raised);
  color: var(--fg);
  font: inherit;
  min-width: 0;
  padding: 5px 8px;
}
.segment-workspace button:not(:where(.tm-share-switch)) {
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
.segment-columns { display: grid; grid-template-columns: minmax(192px, 0.85fr) minmax(0, 3fr) minmax(190px, 0.85fr); }
.segment-tools, .segment-settings { background: var(--panel); padding: 12px; min-width: 0; }
.segment-tools { border-right: 1px solid var(--edge); padding: 8px; align-self: start; max-height: min(68dvh, 610px); overflow-y: auto; }
.segment-settings { border-left: 1px solid var(--edge); }
.segment-tools > section, .segment-settings fieldset { display: grid; gap: 7px; }
.segment-tools > section + section { margin-top: 8px; padding-top: 7px; border-top: 1px solid var(--edge); }
.segment-tools :is(button:not(.tm-share-switch), select, input:not([type='checkbox'])),
.workspace-panel :deep(:is(button:not(.tm-share-switch), select, input:not([type='checkbox']))) { min-height: 25px; padding: 3px 5px; font-size: 11px; }
.segment-workspace label { display: grid; gap: 4px; color: var(--muted); font-size: 12px; }
.segment-workspace select { appearance: auto; width: 100%; max-width: 100%; }
.preview-header select { width: auto; }
.warning, .preview-status { font-size: 12px; color: #f3c76e; margin: 0; }
.segment-preview { min-width: 0; background: #101010; }
.segment-preview:fullscreen { overflow-y: auto; }
.preview-body { display: flex; align-items: center; justify-content: center; background: #090909; min-height: clamp(230px, 48dvh, 540px); }
.video-stage { position: relative; container-type: size; width: min(100%, 1080px, calc(clamp(260px, 61dvh, 620px) * var(--video-aspect))); }
.video-stage :is(video, img) { display: block; width: 100%; height: 100%; object-fit: contain; }
.video-stage { --video-short-edge: min(100cqw, 100cqh); }
.preview-caption { position: absolute; left: 5%; right: 5%; pointer-events: none; white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.3; }
.preview-caption.draggable { pointer-events: auto; touch-action: none; cursor: grab; }
.preview-caption.dragging { cursor: grabbing; }
.preview-empty { display: grid; place-content: center; justify-items: center; height: 100%; gap: 8px; color: var(--muted); }
.preview-status { padding: 5px 12px; }
.caption-section { border-top: 1px solid var(--edge); }
.caption-header { border-bottom: 0; padding: 8px 10px; }
.caption-recognition select { width: auto; }
.caption-header button { white-space: nowrap; }
.timeline-tools { display: flex; justify-content: space-between; align-items: center; padding: 3px 10px; background: var(--panel); color: var(--muted); font-variant-numeric: tabular-nums; }
.timeline-tools button { min-height: 24px; padding: 2px 5px; }
.timeline-grid { display: grid; grid-template-columns: auto minmax(0, 1fr); border-block: 1px solid var(--edge); margin-bottom: 8px; background: #111; }
.timeline-labels { display: grid; grid-template-rows: 27px 36px 52px minmax(32px, 1fr); background: var(--panel); border-right: 1px solid var(--edge); }
.timeline-labels span:last-child { align-items: start; padding-top: 5px; }
.timeline-labels span { display: flex; align-items: center; padding-inline: 6px; color: var(--muted); font-size: 11px; }
.timeline-scroll { min-height: 0; overflow-x: auto; overflow-y: hidden; }
.timeline-lanes { position: relative; min-width: 100%; }
.timeline-ruler { position: relative; height: 27px; cursor: crosshair; touch-action: none; user-select: none; }
.timeline-ruler span { position: absolute; padding: 2px 3px 4px; border-left: 1px solid #555; color: #bbb; font-size: 10px; pointer-events: none; }
.timeline-lane { position: relative; box-sizing: border-box; overflow: hidden; border-top: 1px solid var(--edge); }
.subtitle-lane { height: 36px; --clip-background: #594270; }
.video-lane { height: 52px; --clip-background: #354e61; }
.audio-lane { height: 32px; --clip-background: #315d50; --timeline-trim-width: 12px; }
.timeline-lane :deep(.timeline-clip-frame) { inset-block: 2px; }
.video-lane :deep(.shot-drop-target > .timeline-clip) { border-color: var(--accent); background-color: #456d88; }
.video-lane .missing-video { --clip-background: #333; }
.timeline-clip-label { position: relative; display: flex; align-items: center; gap: 4px; width: max-content; padding-inline: 5px; font-size: 11px; }
.timeline-clip-label svg { flex: none; }
.video-lane img { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; opacity: .45; pointer-events: none; }
.hidden-cue { opacity: .45; }
.timeline-playhead { position: absolute; z-index: 4; inset-block: 0; width: 1px; background: #f0cc67; pointer-events: none; }
.timeline-playhead::before { content: ''; position: absolute; left: -3px; border: 4px solid transparent; border-top-color: #f0cc67; }
.segment-settings fieldset { border: 0; margin: 11px 0 0; padding: 0; min-width: 0; }
.segment-settings .selected-cue { margin: 0 0 10px; padding-bottom: 10px; border-bottom: 1px solid var(--edge); }
.selected-cue legend { margin-bottom: 6px; padding: 0; color: var(--fg); font-weight: 600; }
.selected-cue textarea { box-sizing: border-box; width: 100%; resize: vertical; }
.cue-times { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px; }
.cue-times input { width: 100%; font-variant-numeric: tabular-nums; }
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
@container subtitle-workspace (max-width: 840px) {
  .segment-columns { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .segment-preview { grid-area: 1 / 1 / 2 / -1; }
  .segment-tools, .segment-settings { border-top: 1px solid var(--edge); }
}
@container subtitle-workspace (max-width: 540px) {
  .segment-columns { display: flex; flex-direction: column; }
  .segment-preview { order: -1; }
  .segment-tools, .segment-settings { border-inline: 0; }
}
</style>
