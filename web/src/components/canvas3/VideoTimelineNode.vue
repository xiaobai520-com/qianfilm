<script setup lang="ts">
import { computed, inject, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { useVueFlow, type NodeProps } from '@vue-flow/core'
import { AudioLines, Captions, ChevronDown, ChevronLeft, ChevronRight, Download, Eye, EyeOff, Film, Folder, Languages, Maximize, MessageSquare, MousePointer2, PanelRight, Pause, Play, Plus, Ratio, Redo2, Scissors, Sparkles, Trash2, Undo2, Upload, Volume2, VolumeX, X, ZoomIn, ZoomOut } from 'lucide-vue-next'
import { fireNode, type FlowNodeData, type TimelineClip, type TimelineSubtitle } from '@/canvas3/adapter'
import { connectedOutput, useUpstreamItems, type UpstreamItem } from '@/canvas3/upstream'
import { isNodeOutput } from '@/canvas3/dataType'
import { sourceHandles } from '@/canvas3/nodes'
import { runBilledCanvasText } from '@/canvas3/billedText'
import { frameSourceUrl } from '@/canvas3/frameDetect'
import { speechVoices, voiceReady } from '@/config/studio'
import { voiceLabel } from '@/config/voices'
import { toast } from '@/composables/toast'
import { timelineFonts, timelineSubtitleStyle, timelineWorkspaceKey, type TimelineAsset } from '@/canvas3/timelineWorkspace'
import { useProjectStore } from '@/stores/project'
import { fetchHistory } from '@/api/workspace'
import { mediaFallback, mediaUrl } from '@/utils/media'
import NodeSkeleton from './NodeSkeleton.vue'
import { mediaOf } from './nodeShared'
import { useMediaUpload } from './useMediaUpload'
import TimelineAssetLibrary from './TimelineAssetLibrary.vue'
import TimelineInspector from './TimelineInspector.vue'
import TimelineRangeClip from './TimelineRangeClip.vue'

type Track = 'video' | 'audio'
type Edit = NonNullable<FlowNodeData['timeline']>
const maxTimelineDuration = 600
type TimelineNodeProps = NodeProps<FlowNodeData>
const props = defineProps<Pick<TimelineNodeProps, 'id' | 'data' | 'selected'> & Partial<Omit<TimelineNodeProps, 'id' | 'data' | 'selected'>> & { standalone?: {
  assets: TimelineAsset[]
  video?: string
  previewTarget: HTMLElement
  inspectorTarget: HTMLElement
  close: () => void
  addMedia: (asset: TimelineAsset) => string
  exportFilm: (recognize: boolean) => void
} }>()
const flow = props.standalone ? undefined : useVueFlow()
const getNodes = computed(() => flow?.getNodes.value ?? [])
const project = useProjectStore()
const workspace = inject(timelineWorkspaceKey)
const canvasUpstream = props.standalone ? undefined : useUpstreamItems(props.id)
const upstream = computed<UpstreamItem[]>(() => canvasUpstream?.value ?? (props.standalone?.assets ?? []).map((asset) => ({
  edgeId: asset.id, source: asset.id, sourceHandle: asset.kind, label: asset.label, url: asset.url, text: '',
  dataType: asset.kind === 'video' ? 'VIDEO' : asset.kind === 'audio' ? 'AUDIO' : 'IMAGE',
})))
const sources = computed(() => new Map(upstream.value.map((item) => [item.source, item])))
const filmstripSources = computed(() => [...new Set(upstream.value
  .filter((item) => item.dataType === 'VIDEO' && item.url)
  .map((item) => sourceUrl(item.url)))])
const editor = ref<HTMLElement>()
const timelineScroll = ref<HTMLElement>()
const fullscreenDialog = ref<HTMLDialogElement>()
const chatTarget = ref<HTMLElement>()
const video = ref<HTMLVideoElement>()
const position = ref(0)
const playing = ref(false)
const muted = ref(false)
const expanded = ref(Boolean(props.standalone))
const libraryOpen = ref(true)
const inspectorOpen = ref(true)
const previewOnly = ref(false)
const workspaceShare = ref(62.8)
const sideWidths = ref({ left: 360, right: 360 })
const libraryTrack = ref<Track>()
const draggedAsset = ref<TimelineAsset>()
const cueIndex = ref(-1)
const showCaptions = ref(true)
const showVideo = ref(true)
const review = ref(false)
const note = ref('')
const draftHistory = ref<Awaited<ReturnType<typeof fetchHistory>>>()
const draftError = ref(false)
const translationLanguage = ref('英语')
const translating = ref(false)
const dubText = ref('')
const dubVoice = ref('')
const dubbing = ref(false)
const zoom = ref(72)
const selectedId = ref('')
const error = ref('')
const addMenu = ref<Track | null>(null)
const menuStyle = ref<Record<string, string>>({})
const popover = ref<HTMLElement>()
let menuTrigger: HTMLButtonElement | undefined
function addUploadedMedia(kind: Track, url: string, label: string, mimeType: string) {
  if (props.standalone) addWorkspaceAsset({ id: '', kind, url, label })
  else props.data.emit?.addTimelineMedia(props.id, { kind, url, label, mimeType }, (source) => addClip(kind, source))
}
const videoUpload = useMediaUpload('video', (url, mimeType, file) => addUploadedMedia('video', url, file.name, mimeType))
const audioUpload = useMediaUpload('audio', (url, mimeType, file, duration) => {
  if (duration !== undefined) rememberDuration(sourceUrl(url), duration)
  addUploadedMedia('audio', url, file.name, mimeType)
})

function selectEditor() {
  if (!flow || props.selected) return
  const node = flow.findNode(props.id)
  if (!node) return
  flow.removeSelectedElements()
  flow.addSelectedNodes([node])
}

function closeAddMenu(restoreFocus = false) {
  addMenu.value = null
  if (restoreFocus) menuTrigger?.focus({ preventScroll: true })
  menuTrigger = undefined
}
function outsideAddMenu(event: PointerEvent) {
  const target = event.target as Node
  if (!popover.value?.contains(target) && !menuTrigger?.contains(target)) closeAddMenu()
}
function openAddMenu(event: MouseEvent) {
  if (locked.value) return
  selectEditor()
  if (addMenu.value) { closeAddMenu(true); return }
  menuTrigger = event.currentTarget as HTMLButtonElement
  const rect = menuTrigger.getBoundingClientRect()
  menuStyle.value = { left: `${Math.max(8, Math.min(window.innerWidth - 204, rect.left))}px`, top: `${Math.max(8, Math.min(window.innerHeight - 184, rect.bottom + 6))}px` }
  addMenu.value = edit.value.video.length < 40 ? 'video' : 'audio'
  void nextTick(() => popover.value?.querySelector('button')?.focus({ preventScroll: true }))
}
async function pickMedia(from: 'upload' | 'library' | 'canvas') {
  const track = addMenu.value
  closeAddMenu(true)
  if (!track) return
  if (locked.value || edit.value[track].length >= 40) return
  if (from === 'library' && expanded.value) {
    libraryTrack.value = undefined
    await nextTick()
    libraryTrack.value = track
    libraryOpen.value = true
    return
  }
  if (from === 'upload') (track === 'video' ? videoUpload : audioUpload).pick()
  else {
    if (expanded.value) {
      exitFullscreen()
      await nextTick()
    }
    props.data.emit?.pickTimelineMedia(props.id, track, from, (source) => addClip(track, source))
  }
}
watch(addMenu, (track) => {
  window.removeEventListener('pointerdown', outsideAddMenu, true)
  if (track) window.addEventListener('pointerdown', outsideAddMenu, true)
})
watch(() => props.selected, (selected) => {
  if (!selected && !expanded.value) { stop(); closeAddMenu(); cancelGesture() }
})
onBeforeUnmount(() => window.removeEventListener('pointerdown', outsideAddMenu, true))
const metadata = ref<Record<string, { duration: number; thumbnail: string }>>({})
const filmFrames = ref<Record<string, string[]>>({})
type Draft = { edit: Edit; subtitles: TimelineSubtitle[] }
const undoStack = ref<Draft[]>([])
const redoStack = ref<Draft[]>([])
const result = computed(() => props.standalone ? (props.standalone.video || '') : mediaOf(props as TimelineNodeProps, 'video'))
const subtitles = computed(() => props.data.timelineSubtitles ?? [])
const currentCue = computed(() => showCaptions.value ? subtitles.value.find((cue) => !cue.hidden && cue.start <= position.value && position.value < cue.end) : undefined)
const selectedCue = computed(() => subtitles.value[cueIndex.value])
const cueStyle = computed(() => {
  const style = { ...timelineSubtitleStyle, ...currentCue.value?.style }
  const stroke = style.strokeWidth > 0 ? `${style.strokeWidth / 10.8}cqw ${style.stroke}${Math.round(style.strokeOpacity * 2.55).toString(16).padStart(2, '0')}` : '0 transparent'
  return { top: `${style.position}%`, bottom: 'auto', width: `${style.width}%`, textAlign: style.align,
    fontFamily: timelineFonts[style.font] || timelineFonts['宋体'], fontSize: `${style.size / 10.8}cqw`, color: style.color,
    fontWeight: style.bold ? 'bold' : 'normal', fontStyle: style.italic ? 'italic' : 'normal', lineHeight: style.lineHeight,
    letterSpacing: `${style.spacing / 10.8}cqw`, WebkitTextStroke: stroke }
})
const ratios = ['16:9', '9:16', '1:1']
const ratio = computed(() => {
  const value = props.data.timelineAspect || project.current?.ratio || ''
  return ratios.includes(value) ? value : '16:9'
})
const ratioNumber = computed(() => { const [width, height] = ratio.value.split(':').map(Number); return width / height })
const workspaceAssets = computed<TimelineAsset[]>(() => {
  if (!expanded.value) return []
  const items: TimelineAsset[] = []
  for (const asset of props.standalone?.assets ?? []) {
    const info = metadata.value[sourceUrl(asset.url)]
    items.push({ ...asset, thumbnail: info?.thumbnail, duration: info?.duration,
      added: asset.kind !== 'image' && edit.value[asset.kind].some((clip) => clip.source === asset.id) })
  }
  for (const node of flow?.getNodes.value ?? []) {
    if (!flow) break
    if (node.id === props.id) continue
    for (const handle of sourceHandles(node.type)) {
      const output = connectedOutput(flow.getEdges.value, flow.findNode, node, handle.id)
      if (!isNodeOutput(output) || (output.dataType !== 'VIDEO' && output.dataType !== 'AUDIO' && output.dataType !== 'IMAGE')) continue
      const kind = output.dataType === 'VIDEO' ? 'video' : output.dataType === 'AUDIO' ? 'audio' : 'image'
      const url = output.value.url
      const info = metadata.value[sourceUrl(url)]
      items.push({ id: `${node.id}:${handle.id}`, nodeId: node.id, url, kind, label: node.data.label || handle.label,
        thumbnail: info?.thumbnail, duration: info?.duration, added: kind !== 'image' && edit.value[kind].some((clip) => clip.source === node.id) })
    }
  }
  for (const asset of project.current?.assets || []) {
    if (asset.archived) continue
    if (asset.image) items.push({ id: `${asset.id}:image`, url: asset.image, kind: 'image', label: asset.name, tags: asset.traits })
    if (asset.audio) items.push({ id: `${asset.id}:audio`, url: asset.audio, kind: 'audio', label: asset.audioName || asset.name, tags: asset.traits })
  }
  return items
})
const locked = computed(() => props.data.canvasReadonly || ['queued', 'running', 'cancelling'].includes(props.data.runtime?.status ?? ''))

function newClip(source: string, id: string = crypto.randomUUID()): TimelineClip {
  return { id, source, start: 0, end: 0, speed: 1, volume: 1 }
}

const edit = computed<Edit>(() => {
  if (props.data.timeline) return props.data.timeline
  const videos = new Set(upstream.value.filter((item) => item.dataType === 'VIDEO').map((item) => item.source))
  const ordered = [...new Set([...(props.data.joinOrder ?? []).filter((id) => videos.has(id)), ...videos])]
  return {
    video: ordered.map((source) => ({ ...newClip(source, source), ...props.data.joinClips?.find((clip) => clip.source === source) })),
    audio: [...sources.value.values()].filter((item) => item.dataType === 'AUDIO').map((item) => ({ ...newClip(item.source, item.source), at: 0 })),
  }
})

function sourceUrl(url?: string) { return mediaFallback(mediaUrl(url)) }
function urlOf(clip: TimelineClip) { return sourceUrl(sources.value.get(clip.source)?.url) }
function mediaInfo(clip: TimelineClip) { return metadata.value[urlOf(clip)] }
function sourceEnd(clip: TimelineClip) { return clip.end || mediaInfo(clip)?.duration || 5 }
function playbackDuration(clip: TimelineClip) {
  return Math.max(0.1, (sourceEnd(clip) - clip.start) / clip.speed)
}
function durationOf(clip: TimelineClip) {
  return playbackDuration(clip) + (clip.holdStart ?? 0) + (clip.holdEnd ?? 0)
}

const videoLayout = computed(() => {
  let start = 0
  return edit.value.video.map((clip) => {
    const duration = durationOf(clip)
    const entry = { kind: 'video' as const, clip, start, duration }
    start += duration
    return entry
  })
})
const total = computed(() => videoLayout.value.reduce((sum, entry) => sum + entry.duration, 0))
const audioLayout = computed(() => {
  const ends: number[] = []
  return [...edit.value.audio].sort((a, b) => (a.at ?? 0) - (b.at ?? 0)).map((clip) => {
    const start = clip.at ?? 0
    const duration = durationOf(clip)
    const free = ends.findIndex((end) => end <= start)
    const row = free < 0 ? ends.length : free
    ends[row] = start + duration
    return { kind: 'audio' as const, clip, start, duration, row }
  })
})
const audioEnd = computed(() => Math.max(0, ...audioLayout.value.map(({ start, duration }) => start + duration)))
const captionLayout = computed(() => {
  const ends: number[] = []
  return subtitles.value.map((cue, index) => ({ cue, index })).sort((a, b) => a.cue.start - b.cue.start).map(({ cue, index }) => {
    const free = ends.findIndex((end) => end <= cue.start)
    const row = free < 0 ? ends.length : free
    ends[row] = cue.end
    return { kind: 'subtitle' as const, cue, index, row }
  })
})
const captionRowHeight = computed(() => expanded.value ? 32 : 28)
const captionHeight = computed(() => captionRowHeight.value * Math.max(1, ...captionLayout.value.map(({ row }) => row + 1)))
const active = computed(() => videoLayout.value.find((entry) => position.value < entry.start + entry.duration) ?? videoLayout.value.at(-1))
const selected = computed(() => [...edit.value.video, ...edit.value.audio].find((clip) => clip.id === selectedId.value))
const selectedClipName = computed(() => selected.value ? sources.value.get(selected.value.source)?.label : '')
const selectedTrack = computed<Track>(() => edit.value.audio.some((clip) => clip.id === selectedId.value) ? 'audio' : 'video')
const canExport = computed(() => !locked.value && edit.value.video.length > 0 && total.value <= maxTimelineDuration + 0.00001 &&
  [...edit.value.video, ...edit.value.audio].every((clip) => !!urlOf(clip)))
const tickStep = computed(() => zoom.value < 55 ? 5 : zoom.value < 90 ? 2 : 1)
const extent = computed(() => Math.max(expanded.value ? 26 : 8, previewTotal.value, audioEnd.value, ...subtitles.value.map((cue) => cue.end)))
const ticks = computed(() => Array.from({ length: Math.min(601, Math.ceil(extent.value / tickStep.value) + 1) }, (_, index) => index * tickStep.value))
const stripWidth = computed(() => Math.max(extent.value * zoom.value + 8, previewTotal.value * zoom.value + 68))
const canSplit = computed(() => {
  const entry = videoLayout.value.find(({ clip }) => clip.id === selectedId.value)
  if (!entry || locked.value || edit.value.video.length >= 40) return false
  const { clip, start } = entry
  const elapsed = position.value - start - (clip.holdStart ?? 0)
  const minimum = Math.max(0.1, 0.1 / clip.speed)
  return elapsed >= minimum && playbackDuration(clip) - elapsed >= minimum
})

function cloneEdit(value: Edit): Edit {
  return { video: value.video.map((clip) => ({ ...clip })), audio: value.audio.map((clip) => ({ ...clip })) }
}

function setEdit(value: Edit, cues = subtitles.value) {
  cancelGesture()
  stop()
  props.data.timeline = cloneEdit(value)
  props.data.timelineSubtitles = cues.map((cue) => ({ ...cue, style: cue.style && { ...cue.style } }))
  fireNode(props.data, props.id, 'dirty')
  void nextTick(() => seek(Math.min(position.value, total.value)))
}

function commit(value: Edit, cues = subtitles.value) {
  if (locked.value) return
  undoStack.value = [...undoStack.value.slice(-29), { edit: cloneEdit(edit.value), subtitles: subtitles.value }]
  redoStack.value = []
  setEdit(value, cues)
}

function history(reverse: boolean) {
  if (locked.value) return
  const from = reverse ? undoStack : redoStack
  const to = reverse ? redoStack : undoStack
  const value = from.value.pop()
  if (!value) return
  to.value.push({ edit: cloneEdit(edit.value), subtitles: subtitles.value })
  setEdit(value.edit, value.subtitles)
}

function split() {
  const entry = videoLayout.value.find(({ clip }) => clip.id === selectedId.value)
  if (!entry || !canSplit.value || !mediaInfo(entry.clip)?.duration) return
  const elapsed = position.value - entry.start - (entry.clip.holdStart ?? 0)
  const cut = Number((entry.clip.start + elapsed * entry.clip.speed).toFixed(3))
  const next = cloneEdit(edit.value)
  const index = next.video.findIndex((clip) => clip.id === entry.clip.id)
  const right = { ...entry.clip, id: crypto.randomUUID(), start: cut, holdStart: undefined }
  next.video.splice(index, 1, { ...entry.clip, end: cut, holdEnd: undefined }, right)
  commit(next)
  selectedId.value = right.id
}

function removeClip() {
  if (locked.value) return
  if (selectedCue.value) {
    commit(edit.value, subtitles.value.filter((_, index) => index !== cueIndex.value))
    cueIndex.value = -1
    return
  }
  if (!selected.value) return
  const next = cloneEdit(edit.value)
  next[selectedTrack.value] = next[selectedTrack.value].filter((clip) => clip.id !== selectedId.value)
  commit(next)
  selectedId.value = ''
}

function reorderVideo(id: string, target: string) {
  const video = [...edit.value.video]
  const from = video.findIndex((clip) => clip.id === id)
  const to = video.findIndex((clip) => clip.id === target)
  if (from < 0 || to < 0 || from === to) return video
  const [clip] = video.splice(from, 1)
  if (clip) video.splice(to, 0, clip)
  return video
}

function addClip(track: Track, source: string, at?: number) {
  if (locked.value || edit.value[track].length >= 40) return false
  const clip = newClip(source)
  if (track === 'audio') clip.at = Math.min(Math.max(0, at ?? position.value), 599)
  const next = cloneEdit(edit.value)
  const insertAt = track === 'video' && at !== undefined ? videoLayout.value.findIndex((entry) => at < entry.start + entry.duration / 2) : -1
  next[track].splice(insertAt < 0 ? next[track].length : insertAt, 0, clip)
  commit(next)
  selectedId.value = clip.id
  cueIndex.value = -1
  return true
}

function selectCue(index: number) {
  const cue = subtitles.value[index]
  if (!cue) return
  selectEditor()
  selectedId.value = ''
  cueIndex.value = index
  inspectorOpen.value = true
  review.value = false
  stop()
  seek(cue.start)
}

function selectClip(clip: TimelineClip) {
  selectEditor()
  stop()
  selectedId.value = clip.id
  cueIndex.value = -1
}

function addSubtitle() {
  if (locked.value || total.value < 0.04) return
  const start = Math.max(0, Math.min(position.value, total.value - 0.04))
  commit(edit.value, [...subtitles.value, { start, end: Math.min(total.value, start + 2), text: '新字幕' }])
  selectCue(subtitles.value.length - 1)
}

function updateCue(changes: Partial<TimelineSubtitle>) {
  if (!selectedCue.value) return
  commit(edit.value, subtitles.value.map((cue, index) => index === cueIndex.value ? { ...cue, ...changes } : cue))
  if (changes.start !== undefined) seek(changes.start)
}

function updateCueStyle(changes: NonNullable<TimelineSubtitle['style']>, all: boolean) {
  commit(edit.value, subtitles.value.map((cue, index) => all || index === cueIndex.value ? { ...cue, style: { ...cue.style, ...changes } } : cue))
}

function addWorkspaceAsset(item: TimelineAsset, at?: number) {
  const { kind } = item
  if (kind === 'image' || locked.value || edit.value[kind].length >= 40) return
  const add = (source: string) => addClip(kind, source, at)
  if (props.standalone) add(props.standalone.addMedia(item))
  else if (item.nodeId) props.data.emit?.connectTimelineMedia(props.id, item.nodeId, kind, add)
  else props.data.emit?.addTimelineMedia(props.id, { kind, label: item.label, url: item.url, mimeType: '' }, add)
}

defineExpose({ addWorkspaceAsset })

function dropAsset(event: DragEvent, track: Track) {
  if (draggedAsset.value?.kind !== track) return
  event.preventDefault()
  const element = event.currentTarget as HTMLElement
  const rect = element.getBoundingClientRect()
  addWorkspaceAsset(draggedAsset.value, (event.clientX - rect.left) * element.offsetWidth / rect.width / zoom.value)
  draggedAsset.value = undefined
}

function resizeWorkspace(event: PointerEvent, part: 'workspace' | 'left' | 'right') {
  const target = event.currentTarget as HTMLElement
  const rect = editor.value?.getBoundingClientRect()
  if (!rect || event.button !== 0) return
  target.setPointerCapture(event.pointerId)
  function move(pointer: PointerEvent) {
    if (part === 'workspace') workspaceShare.value = Math.min(76, Math.max(30, (pointer.clientY - rect!.top - 50) / (rect!.height - 50) * 100))
    else sideWidths.value[part] = Math.min(520, Math.max(180, part === 'left' ? pointer.clientX - rect!.left : rect!.right - pointer.clientX))
  }
  target.addEventListener('pointermove', move)
  target.addEventListener('lostpointercapture', () => target.removeEventListener('pointermove', move), { once: true })
}

function changeRatio(event: Event) {
  const value = (event.target as HTMLSelectElement).value
  // Selecting the project's own default does not change the draft's format.
  props.data.timelineAspect = value === project.current?.ratio ? undefined : value
  fireNode(props.data, props.id, 'dirty')
}

async function loadDraftHistory(event: Event) {
  if (!(event.target as HTMLDetailsElement).open || draftHistory.value || !project.current?.id) return
  draftError.value = false
  try { draftHistory.value = await fetchHistory(project.current.id) }
  catch { draftError.value = true }
}

function addNote() {
  if (locked.value || !note.value.trim()) return
  props.data.timelineNotes = [...(props.data.timelineNotes || []), { at: position.value, text: note.value.trim() }]
  note.value = ''
  fireNode(props.data, props.id, 'dirty')
}

function referenceClip() {
  if (!selected.value) return
  const asset = sources.value.get(selected.value.source)
  if (asset) workspace?.openChat(asset.source, asset.label)
}

async function translateSubtitles(event: Event) {
  const projectId = project.current?.id
  if (!projectId || !subtitles.value.length || locked.value || translating.value) return
  const original = subtitles.value
  closeDropdown(event)
  translating.value = true
  try {
    const reply = await runBilledCanvasText({ projectId, kind: 'canvas-subtitle-translate', messages: [
      { role: 'system', content: `将字幕逐条翻译成${translationLanguage.value}。保持顺序和条数，只返回由字符串组成的 JSON 数组，不要附加说明。` },
      { role: 'user', content: JSON.stringify(original.map((cue) => cue.text)) },
    ] })
    if (!reply) return
    const lines: unknown = JSON.parse(reply)
    if (!Array.isArray(lines) || lines.length !== original.length || !lines.every((line) => typeof line === 'string' && line.trim())) {
      throw new Error('字幕翻译结果与原字幕条数不一致')
    }
    if (subtitles.value !== original || locked.value) throw new Error('字幕在翻译期间发生了修改，已保留当前草稿')
    commit(edit.value, original.map((cue, index) => ({ ...cue, text: lines[index].trim() })))
    toast('字幕翻译完成')
  } catch (err) {
    toast(err instanceof Error ? err.message : '字幕翻译失败', true)
  } finally {
    translating.value = false
  }
}

function initDubbing(event: Event) {
  if ((event.target as HTMLDetailsElement).open && !dubText.value) dubText.value = subtitles.value.filter((cue) => !cue.hidden).map((cue) => cue.text).join('\n')
}

async function generateDubbing(event: Event) {
  if (!voiceReady.value || locked.value || dubbing.value || !dubText.value.trim() || !props.data.emit) return
  closeDropdown(event)
  dubbing.value = true
  try {
    await props.data.emit.generateTimelineDubbing(props.id, dubText.value.trim(), dubVoice.value, (source) => addClip('audio', source, 0))
  } catch (err) {
    toast(err instanceof Error ? err.message : '整片配音失败', true)
  } finally {
    dubbing.value = false
  }
}

function updateClip(key: 'start' | 'end' | 'volume' | 'speed' | 'at', event: Event) {
  const input = event.target as HTMLInputElement
  const clip = selected.value
  if (!clip || locked.value) return
  const value = input.valueAsNumber
  if (!Number.isFinite(value)) { input.value = String(clip[key] ?? 0); return }
  const next = { ...clip, [key]: value }
  const duration = mediaInfo(clip)?.duration
  if (next.start < 0 || next.end < 0 || (next.end || duration || Infinity) - next.start < Math.max(0.1, next.speed * 0.1) - 0.00001 ||
      (duration && next.end > duration) || next.volume < 0 || next.volume > 1 || next.speed < 0.5 || next.speed > 2 ||
      (next.at ?? 0) < 0 || (next.at ?? 0) >= 600) {
    input.value = String(clip[key] ?? 0)
    return
  }
  if (key === 'start') delete next.holdStart
  if (key === 'end') delete next.holdEnd
  const tracks = cloneEdit(edit.value)
  tracks[selectedTrack.value] = tracks[selectedTrack.value].map((item) => item.id === clip.id ? next : item)
  commit(tracks)
}

function syncAudio(force = false) {
  editor.value?.querySelectorAll<HTMLAudioElement>('audio[data-clip]').forEach((element) => {
    const clip = edit.value.audio.find((item) => item.id === element.dataset.clip)
    if (!clip) return
    const elapsed = position.value - (clip.at ?? 0)
    if (elapsed < 0 || elapsed >= durationOf(clip) || !playing.value) { element.pause(); return }
    const target = clip.start + elapsed * clip.speed
    if (element.readyState && (force || Math.abs(element.currentTime - target) > 0.3)) element.currentTime = target
    element.playbackRate = clip.speed
    element.volume = clip.volume
    element.muted = muted.value
    if (element.paused) void element.play().catch(() => {})
  })
}

let holdFrame = 0

function cancelHoldPlayback() {
  cancelAnimationFrame(holdFrame)
  holdFrame = 0
}

function playHold(until: number) {
  if (holdFrame) return
  const origin = position.value
  const started = performance.now()
  function tick(now: number) {
    position.value = Math.min(until, origin + (now - started) / 1000)
    if (position.value >= until) {
      holdFrame = 0
      if (until >= total.value - 0.001) stop()
      else seek(until)
      return
    }
    syncAudio()
    holdFrame = requestAnimationFrame(tick)
  }
  holdFrame = requestAnimationFrame(tick)
}

function syncVideo() {
  const entry = active.value
  const element = video.value
  if (!entry || !element?.readyState) return
  const { clip, start } = entry
  const playStart = start + (clip.holdStart ?? 0)
  const playEnd = playStart + playbackDuration(clip)
  const holdFirst = position.value < playStart
  const holdLast = (clip.holdEnd ?? 0) > 0 && position.value >= playEnd
  const target = holdLast ? Math.max(clip.start, sourceEnd(clip) - 1 / 24)
    : clip.start + Math.max(0, position.value - playStart) * clip.speed
  if (Math.abs(element.currentTime - target) > 0.001) element.currentTime = Math.max(0, Math.min(target, element.duration))
  element.playbackRate = clip.speed
  element.volume = clip.volume
  if (holdFirst || holdLast) {
    element.pause()
    if (playing.value) playHold(holdFirst ? playStart : start + entry.duration)
    return
  }
  if (playing.value) void element.play().catch((cause: DOMException) => {
    if (!playing.value || element !== video.value || cause.name === 'AbortError') return
    stop()
    error.value = '无法播放此片段'
  })
}

function seek(seconds: number) {
  cancelHoldPlayback()
  position.value = Math.max(0, Math.min(total.value, seconds))
  void nextTick(() => { syncVideo(); syncAudio(true) })
}

function scrub(event: PointerEvent) {
  const ruler = event.currentTarget as HTMLElement
  if (event.type === 'pointerdown') {
    stop()
    ruler.setPointerCapture(event.pointerId)
  } else if (!ruler.hasPointerCapture(event.pointerId)) return
  const rect = ruler.getBoundingClientRect()
  if (rect.width) seek((event.clientX - rect.left) * (ruler.offsetWidth / rect.width) / zoom.value)
}

function scrubKey(event: KeyboardEvent) {
  const direction = event.key === 'ArrowLeft' ? -1 : event.key === 'ArrowRight' ? 1 : 0
  if (!direction) return
  event.preventDefault()
  stop()
  seek(position.value + direction * (event.shiftKey ? 1 : 1 / 24))
}

function stop() {
  cancelHoldPlayback()
  playing.value = false
  video.value?.pause()
  syncAudio()
}

function togglePlayback() {
  if (playing.value) { stop(); return }
  if (!active.value || !urlOf(active.value.clip)) return
  error.value = ''
  playing.value = true
  seek(position.value >= total.value ? 0 : position.value)
}

function advance() {
  if (!playing.value || !active.value) return
  const end = active.value.start + active.value.duration
  if (end >= total.value - 0.001) { position.value = total.value; stop(); return }
  seek(end)
}

function finishSource(event?: Event) {
  if (!playing.value || holdFrame || !active.value) return
  const { clip, start } = active.value
  if (event && (event.target !== video.value || video.value?.dataset.clipId !== clip.id)) return
  if ((clip.holdEnd ?? 0) > 0) seek(start + (clip.holdStart ?? 0) + playbackDuration(clip))
  else advance()
}

function updateTime(event: Event) {
  const media = event.target as HTMLVideoElement
  if (!playing.value || holdFrame || media.paused || media !== video.value || media.seeking || !active.value || media.dataset.clipId !== active.value.clip.id) return
  const { clip, start } = active.value
  const elapsed = (media.currentTime - clip.start) / clip.speed
  if (elapsed >= playbackDuration(clip)) { finishSource(); return }
  if (elapsed >= 0) position.value = start + (clip.holdStart ?? 0) + elapsed
  syncAudio()
}

function remember(url: string, element: HTMLMediaElement) {
  rememberDuration(url, element.duration)
}

function rememberDuration(url: string, duration: number) {
  if (!Number.isFinite(duration) || duration <= 0) return
  metadata.value[url] = { duration, thumbnail: metadata.value[url]?.thumbnail ?? '' }
}

function startFilmstrip(url: string, event: Event) {
  const element = event.currentTarget as HTMLVideoElement
  remember(url, element)
  const count = filmFrames.value[url]?.length ?? 0
  if (count < 8 && Number.isFinite(element.duration) && element.duration > 0) {
    element.currentTime = element.duration * (count + .5) / 8
  }
}

function thumbnail(url: string, event: Event) {
  const element = event.target as HTMLVideoElement
  const frames = filmFrames.value[url] ?? []
  if (frames.length >= 8) return
  try {
    const frame = document.createElement('canvas')
    frame.width = 160
    frame.height = 90
    const context = frame.getContext('2d')
    if (!context || !element.videoWidth || !element.videoHeight) return
    context.fillStyle = '#080808'
    context.fillRect(0, 0, frame.width, frame.height)
    const scale = Math.min(frame.width / element.videoWidth, frame.height / element.videoHeight)
    const width = element.videoWidth * scale
    const height = element.videoHeight * scale
    context.drawImage(element, (frame.width - width) / 2, (frame.height - height) / 2, width, height)
    const image = frame.toDataURL('image/jpeg', 0.72)
    filmFrames.value[url] = [...frames, image]
    metadata.value[url] = { duration: element.duration, thumbnail: image }
    if (frames.length < 7) element.currentTime = element.duration * (frames.length + 1.5) / 8
    else { element.removeAttribute('src'); element.load() }
  } catch { /* Cross-origin media can still play without a filmstrip thumbnail. */ }
}

function thumbnailTime(clip: TimelineClip, index: number, count: number) {
  const elapsed = durationOf(clip) * (index + 0.5) / count - (clip.holdStart ?? 0)
  return clip.start + clampTime(elapsed, 0, playbackDuration(clip)) * clip.speed
}

function tiles(clip: TimelineClip) {
  return Math.max(1, Math.min(16, Math.ceil(durationOf(clip) * zoom.value / 100)))
}

function tileImage(clip: TimelineClip, index: number) {
  const frames = filmFrames.value[urlOf(clip)] ?? []
  const duration = mediaInfo(clip)?.duration || 5
  return frames[Math.min(frames.length - 1, Math.floor(thumbnailTime(clip, index, tiles(clip)) / duration * 8))] || mediaInfo(clip)?.thumbnail
}

type RangeMode = 'move' | 'start' | 'end'
type RangeSource =
  | { kind: 'subtitle'; index: number; cue: TimelineSubtitle }
  | { kind: Track; clip: TimelineClip; start: number; duration: number }
type RangeChange =
  | { kind: 'subtitle'; index: number; start: number; end: number }
  | { kind: Track; clip: TimelineClip; start: number; duration: number; target?: string }
interface RangeGesture {
  source: RangeSource
  mode: RangeMode
  pointerId: number
  originX: number
  scrollLeft: number
  scale: number
  zoom: number
  x: number
  delta: number
}

const gesture = shallowRef<RangeGesture>()
const gesturePreview = computed(() => {
  const drag = gesture.value
  return drag?.delta ? changeRange(drag.source, drag.mode, drag.delta) : undefined
})
const videoResize = computed(() => {
  const source = gesture.value?.source
  const preview = gesturePreview.value
  if (gesture.value?.mode === 'move' || source?.kind !== 'video' || preview?.kind !== 'video') return
  return { clip: preview.clip, start: source.start, delta: preview.duration - source.duration }
})
const previewTotal = computed(() => total.value + (videoResize.value?.delta ?? 0))
let scrollFrame = 0

function clampTime(value: number, low: number, high: number) {
  return Math.max(low, Math.min(high, value))
}

function changeRange(source: RangeSource, mode: RangeMode, delta: number): RangeChange | undefined {
  if (source.kind === 'subtitle') {
    const { cue, index } = source
    const length = cue.end - cue.start
    const limit = Math.max(total.value, cue.end)
    const start = mode === 'end' ? cue.start
      : clampTime(cue.start + delta, 0, mode === 'move' ? limit - length : cue.end - 0.04)
    const end = mode === 'move' ? start + length
      : mode === 'end' ? clampTime(cue.end + delta, cue.start + 0.04, limit) : cue.end
    if (start === cue.start && end === cue.end) return
    return { kind: 'subtitle', index, start, end }
  }

  const { clip, kind, start, duration } = source
  if (mode === 'move') {
    if (kind === 'audio') {
      const at = clampTime(start + delta, 0, 599)
      if (at !== start) return { kind, clip: { ...clip, at }, start: at, duration }
    } else {
      const left = Math.max(0, start + delta)
      const center = left + duration / 2
      const target = videoLayout.value.find((entry) => center < entry.start + entry.duration) ?? videoLayout.value.at(-1)
      return { kind, clip, start: left, duration, target: target?.clip.id }
    }
    return
  }

  const mediaDuration = mediaInfo(clip)?.duration
  if (!mediaDuration) return
  const end = Math.min(sourceEnd(clip), mediaDuration)
  const minLength = Math.min(end - clip.start, Math.max(0.1, clip.speed * 0.1))
  if (!(minLength > 0)) return

  if (kind === 'video') {
    const available = Math.max(0, maxTimelineDuration - total.value)
    const updated = { ...clip }
    if (mode === 'end') {
      const edge = end / clip.speed + (clip.holdEnd ?? 0)
      const next = clampTime(edge + delta, (clip.start + minLength) / clip.speed, edge + available)
      if (Math.abs(next - edge) < 0.00001) return
      updated.end = Math.min(mediaDuration, next * clip.speed)
      updated.holdEnd = Math.max(0, next - mediaDuration / clip.speed) || undefined
    } else {
      const edge = clip.start / clip.speed - (clip.holdStart ?? 0)
      const next = clampTime(edge + delta, edge - available, (end - minLength) / clip.speed)
      if (Math.abs(next - edge) < 0.00001) return
      updated.start = Math.max(0, next * clip.speed)
      updated.holdStart = Math.max(0, -next) || undefined
    }
    return { kind, clip: updated, start, duration: durationOf(updated) }
  }

  if (mode === 'end') {
    const nextEnd = clampTime(end + delta * clip.speed, clip.start + minLength, mediaDuration)
    if (Math.abs(nextEnd - end) < 0.00001) return
    return { kind, clip: { ...clip, end: nextEnd }, start, duration: (nextEnd - clip.start) / clip.speed }
  }

  const minStart = Math.max(0, clip.start - start * clip.speed)
  const maxStart = Math.min(end - minLength, clip.start + (599 - start) * clip.speed)
  const nextStart = clampTime(clip.start + delta * clip.speed, minStart, maxStart)
  const shift = (nextStart - clip.start) / clip.speed
  if (Math.abs(shift) < 0.00001) return
  const at = start + shift
  const updated = { ...clip, start: nextStart, at: Math.max(0, at) }
  return { kind, clip: updated, start: at, duration: (end - nextStart) / clip.speed }
}

function startGesture(event: PointerEvent, source: RangeSource, mode: RangeMode) {
  if (event.button !== 0 || gesture.value) return
  if (source.kind === 'subtitle') selectCue(source.index)
  else selectClip(source.clip)
  if (locked.value) return
  const scroll = timelineScroll.value
  if (!scroll?.offsetWidth) return
  const scale = scroll.getBoundingClientRect().width / scroll.offsetWidth
  if (!scale) return
  scroll.setPointerCapture(event.pointerId)
  gesture.value = { source, mode, pointerId: event.pointerId, originX: event.clientX,
    scrollLeft: scroll.scrollLeft, scale, zoom: zoom.value, x: event.clientX, delta: 0 }
  if (mode !== 'move') (event.currentTarget as HTMLElement).focus({ preventScroll: true })
}

function moveGesture(event: PointerEvent) {
  const drag = gesture.value
  const scroll = timelineScroll.value
  if (!drag || !scroll || drag.pointerId !== event.pointerId) return
  const distance = event.clientX - drag.originX
  const delta = (distance / drag.scale + scroll.scrollLeft - drag.scrollLeft) / drag.zoom
  if (!drag.delta && Math.abs(distance) < 3) return
  gesture.value = { ...drag, x: event.clientX, delta }
  if (!scrollFrame) scrollFrame = requestAnimationFrame(scrollGesture)
}

function scrollGesture() {
  scrollFrame = 0
  const drag = gesture.value
  const scroll = timelineScroll.value
  if (!drag || !scroll || !drag.delta) return
  const { left, right } = scroll.getBoundingClientRect()
  const edge = 25
  const step = Math.max(0, drag.x - right + edge) - Math.max(0, left + edge - drag.x)
  const before = scroll.scrollLeft
  scroll.scrollLeft += clampTime(step / 2, -20, 20)
  if (scroll.scrollLeft === before) return
  const delta = ((drag.x - drag.originX) / drag.scale + scroll.scrollLeft - drag.scrollLeft) / drag.zoom
  gesture.value = { ...drag, delta }
  scrollFrame = requestAnimationFrame(scrollGesture)
}

function cancelGesture(event?: PointerEvent) {
  const drag = gesture.value
  if (!drag || (event && drag.pointerId !== event.pointerId)) return
  gesture.value = undefined
  cancelAnimationFrame(scrollFrame)
  scrollFrame = 0
  if (timelineScroll.value?.hasPointerCapture(drag.pointerId)) timelineScroll.value.releasePointerCapture(drag.pointerId)
}

function finishGesture(event: PointerEvent) {
  const drag = gesture.value
  if (!drag || drag.pointerId !== event.pointerId) return
  const change = gesturePreview.value
  cancelGesture()
  applyRangeChange(change)
}

function applyRangeChange(change?: RangeChange) {
  if (!change || locked.value) return
  if (change.kind === 'subtitle') {
    const cues = subtitles.value.map((cue, index) => index === change.index ? { ...cue, start: change.start, end: change.end } : cue)
    commit(edit.value, cues)
    seek(change.start)
    return
  }
  if (change.target) {
    if (change.kind === 'video' && change.clip.id !== change.target) commit({ ...edit.value, video: reorderVideo(change.clip.id, change.target) })
    return
  }
  const next = cloneEdit(edit.value)
  next[change.kind] = next[change.kind].map((clip) => clip.id === change.clip.id ? change.clip : clip)
  commit(next)
}

function frameRange(source: RangeSource) {
  const preview = gesturePreview.value
  if (source.kind === 'subtitle') {
    const cue = preview?.kind === 'subtitle' && preview.index === source.index ? preview : source.cue
    return { start: cue.start, duration: cue.end - cue.start }
  }
  if (preview?.kind === source.kind && preview.clip.id === source.clip.id) return preview
  if (source.kind === 'video') {
    const resize = videoResize.value
    if (resize && source.start > resize.start) return { start: source.start + resize.delta, duration: source.duration }
    const start = videoDragPositions.value?.get(source.clip.id)
    if (start !== undefined) return { start, duration: source.duration }
  }
  return source
}

function filmstripClip(clip: TimelineClip) {
  return videoResize.value?.clip.id === clip.id ? videoResize.value.clip : clip
}

function rangeStyle(source: RangeSource, top = 0, height?: number) {
  const range = frameRange(source)
  return { left: `${range.start * zoom.value}px`, width: `${range.duration * zoom.value}px`,
    top: `${top}px`, height: height === undefined ? '100%' : `${height}px` }
}

const videoDragPositions = computed(() => {
  const change = gesturePreview.value
  if (change?.kind !== 'video' || !change.target || change.target === change.clip.id) return
  const positions = new Map<string, number>()
  let start = 0
  for (const clip of reorderVideo(change.clip.id, change.target)) {
    positions.set(clip.id, start)
    start += durationOf(clip)
  }
  return positions
})

const videoDropStyle = computed(() => {
  const change = gesturePreview.value
  if (change?.kind !== 'video') return
  const start = videoDragPositions.value?.get(change.clip.id)
  if (start === undefined) return
  return { left: `${start * zoom.value}px`, width: `${change.duration * zoom.value}px` }
})

function resizePreviewCue(event: PointerEvent, side: 'left' | 'right') {
  if (event.button !== 0 || locked.value || !selectedCue.value) return
  const target = event.currentTarget as HTMLElement
  const stage = target.closest('.timeline-stage')?.getBoundingClientRect()
  if (!stage?.width) return
  const width = stage.width
  const initialWidth = selectedCue.value.style?.width ?? timelineSubtitleStyle.width
  const initialX = event.clientX
  let value = initialWidth
  target.setPointerCapture(event.pointerId)
  function move(pointer: PointerEvent) {
    const delta = (pointer.clientX - initialX) / width * 200 * (side === 'right' ? 1 : -1)
    value = Math.round(Math.max(5, Math.min(100, initialWidth + delta)))
    target.parentElement?.style.setProperty('width', `${value}%`)
  }
  target.addEventListener('pointermove', move)
  target.addEventListener('lostpointercapture', () => {
    target.removeEventListener('pointermove', move)
    if (value !== initialWidth) updateCueStyle({ width: value }, false)
  }, { once: true })
}

function clock(seconds: number) {
  const frames = Math.floor(Math.max(0, seconds) * 24)
  return [Math.floor(frames / 1440), Math.floor(frames / 24) % 60, frames % 24].map((part) => String(part).padStart(2, '0')).join(':')
}

function exportFilm(recognize = false) {
  if (!canExport.value) return
  stop()
  if (!props.data.timeline) setEdit(edit.value)
  if (props.standalone) props.standalone.exportFilm(recognize)
  else fireNode(props.data, props.id, recognize ? 'recognizeTimelineSubtitles' : 'run')
}

function downloadSubtitles() {
  const timestamp = (seconds: number) => new Date(Math.round(seconds * 1000)).toISOString().slice(11, 23).replace('.', ',')
  const srt = subtitles.value.filter((cue) => !cue.hidden).sort((a, b) => a.start - b.start)
    .map((cue, index) => `${index + 1}\n${timestamp(cue.start)} --> ${timestamp(cue.end)}\n${cue.text}\n`).join('\n')
  const url = URL.createObjectURL(new Blob([srt], { type: 'application/x-subrip;charset=utf-8' }))
  const link = document.createElement('a')
  link.href = url
  link.download = `${props.data.label || '时间线'}.srt`
  link.click()
  window.setTimeout(() => URL.revokeObjectURL(url), 1000)
}

function toggleFullscreen() {
  if (expanded.value) { exitFullscreen(); return }
  const dialog = fullscreenDialog.value
  if (!dialog) return
  selectEditor()
  closeAddMenu()
  cancelGesture()
  if (!selected.value && !selectedCue.value) {
    const index = subtitles.value.findIndex((cue) => cue.start <= position.value && position.value < cue.end)
    if (index >= 0) cueIndex.value = index
    else selectedId.value = active.value?.clip.id || ''
  }
  dialog.showModal()
  expanded.value = true
  void nextTick(() => {
    if (workspace && expanded.value) workspace.chatTarget.value = chatTarget.value
    if (playing.value) syncVideo()
    editor.value?.focus({ preventScroll: true })
  })
}

function exitFullscreen() {
  if (props.standalone) { props.standalone.close(); return }
  closeAddMenu()
  cancelGesture()
  expanded.value = false
  previewOnly.value = false
  review.value = false
  libraryTrack.value = undefined
  if (workspace && workspace.chatTarget.value === chatTarget.value) workspace.chatTarget.value = undefined
  fullscreenDialog.value?.close()
  if (playing.value) void nextTick(() => syncVideo())
}

function cancelFullscreen() {
  const dropdown = editor.value?.querySelector('details[open]:focus-within')
  if (gesture.value) cancelGesture()
  else if (addMenu.value) closeAddMenu(true)
  else if (previewOnly.value) previewOnly.value = false
  else if (dropdown) dropdown.removeAttribute('open')
  else exitFullscreen()
}

function editorKeys(event: KeyboardEvent) {
  if (event.key === 'Escape' && gesture.value) {
    event.preventDefault()
    cancelGesture()
    return
  }
  if (!expanded.value || (event.target as HTMLElement).closest('input, textarea, select, [contenteditable]')) return
  const key = event.key.toLowerCase()
  if ((event.ctrlKey || event.metaKey) && (key === 'z' || key === 'y')) {
    event.preventDefault()
    history(key === 'z' && !event.shiftKey)
  } else if (key === 'delete' || key === 'backspace') {
    event.preventDefault()
    removeClip()
  } else if (event.code === 'Space' && !(event.target as HTMLElement).closest('button, summary, a')) {
    event.preventDefault()
    togglePlayback()
  }
}

function closeDropdown(event: Event) {
  (event.currentTarget as HTMLElement).closest('details')?.removeAttribute('open')
}

function onEditorPointerDown(event: PointerEvent) {
  if (event.button === 0) selectEditor()
  if (!expanded.value || !(event.target instanceof Element)) return
  const activeMenu = event.target.closest('details')
  editor.value?.querySelectorAll('details.workspace-dropdown[open], details.workspace-menu[open]').forEach((menu) => {
    if (menu !== activeMenu) menu.removeAttribute('open')
  })
}

async function switchEditor(id: string) {
  if (id === props.id || !workspace) return
  exitFullscreen()
  await nextTick()
  workspace.request.value = id
}

watch(() => workspace?.request.value, (id) => {
  if (id !== props.id || !workspace) return
  workspace.request.value = ''
  if (!expanded.value) toggleFullscreen()
})

watch(muted, () => syncAudio())
watch(() => active.value?.clip.id, () => {
  if (active.value && !urlOf(active.value.clip)) stop()
})
onBeforeUnmount(() => {
  if (!props.standalone && expanded.value) exitFullscreen()
  cancelGesture()
  stop()
})
</script>

<template>
  <component :is="standalone ? 'div' : NodeSkeleton" v-bind="standalone ? {} : props">
    <Teleport v-if="!standalone" to="body">
      <dialog ref="fullscreenDialog" class="timeline-fullscreen" aria-label="全屏编辑" @cancel.prevent="cancelFullscreen" />
    </Teleport>
    <Teleport :to="fullscreenDialog || 'body'" :disabled="!!standalone || !expanded">
    <section ref="editor" class="timeline-editor nopan nowheel"
      :class="{ 'timeline-workspace nodrag': expanded, 'embedded-timeline': standalone, 'is-canvas-draggable': !expanded && !data.canvasReadonly, 'preview-only': previewOnly }"
      :data-timeline-workspace="expanded || undefined"
      :style="expanded ? { '--workspace-share': `${workspaceShare}fr`, '--tracks-share': `${100 - workspaceShare}fr`, '--left-width': libraryOpen ? `min(${sideWidths.left}px, 26vw)` : '0px', '--right-width': inspectorOpen ? `min(${sideWidths.right + 7}px, calc(26vw + 7px))` : '0px', '--preview-ratio': ratioNumber } : undefined"
      tabindex="-1" @pointerdown.capture="onEditorPointerDown" @keydown.stop="editorKeys">
      <header v-if="expanded" class="workspace-header">
        <div>
          <span v-if="standalone"><Film />合并时间线</span>
          <details v-else class="workspace-dropdown"><summary aria-label="切换剪辑工程"><Film />多轨剪辑器<ChevronDown /></summary>
            <div class="workspace-pop"><button v-for="node in getNodes.filter((item) => item.type === 'remote-videoTimelineNode')" :key="node.id" type="button" :aria-current="node.id === props.id" @click="switchEditor(node.id)">{{ node.data.label }}</button></div>
          </details>
          <details v-if="!standalone" class="workspace-dropdown" @toggle="loadDraftHistory"><summary class="workspace-draft">当前草稿<ChevronDown /></summary>
            <div class="workspace-pop"><strong>历史版本</strong><span v-if="draftError">历史版本加载失败</span><span v-else-if="!draftHistory">正在加载…</span><span v-else-if="!draftHistory.length">暂无历史版本</span><span v-for="version in draftHistory" :key="version.version">版本 {{ version.version }} · {{ new Date(version.createdAt).toLocaleString() }}</span></div>
          </details>
          <button v-if="!standalone" class="workspace-chat-launcher" type="button" aria-label="与 AI 对话" title="与 AI 对话" @click="workspace?.openChat()">
            <Sparkles /><span>与 AI 对话</span>
          </button>
        </div>
        <div>
          <label class="workspace-ratio"><Ratio /><select aria-label="画幅比例" :value="ratio" :disabled="locked" @change="changeRatio"><option v-for="item in ratios" :key="item">{{ item }}</option></select></label>
          <button v-if="!standalone" type="button" class="workspace-review" :aria-pressed="review" @click="review = !review; if (review) inspectorOpen = true">批注模式</button>
          <details class="workspace-dropdown"><summary class="workspace-export">导出<ChevronDown /></summary>
            <div class="workspace-pop align-right">
              <button type="button" :disabled="!canExport" @click="closeDropdown($event); exportFilm()">导出 MP4</button>
              <a v-if="result" class="timeline-download-action" :href="mediaFallback(result)" download @click="closeDropdown">
                <Download :size="15" aria-hidden="true" /> <span>下载上次成片</span><small aria-hidden="true">MP4</small>
              </a>
              <button v-if="subtitles.length" type="button" @click="closeDropdown($event); downloadSubtitles()">下载字幕 SRT</button>
            </div>
          </details>
          <slot name="workspace-actions" />
          <button v-if="standalone" type="button" @click="exitFullscreen">返回分段</button>
          <button v-else type="button" aria-label="关闭全屏编辑" @click="exitFullscreen"><X /></button>
        </div>
      </header>
      <div v-if="expanded && !standalone" class="workspace-library" :class="{ collapsed: !libraryOpen }">
        <TimelineAssetLibrary v-show="libraryOpen" :assets="workspaceAssets" :subtitles="subtitles" :locked="!!locked" :can-recognize="canExport"
          :requested-kind="libraryTrack" @add="addWorkspaceAsset" @upload="(kind) => (kind === 'video' ? videoUpload : audioUpload).pick()" @drag-asset="draggedAsset = $event"
          @add-subtitle="addSubtitle" @recognize="exportFilm(true)" @select-subtitle="selectCue" @download-subtitles="downloadSubtitles" />
        <div v-if="libraryOpen" class="workspace-side-resize" role="separator" aria-orientation="vertical" aria-label="调整资产库宽度" @pointerdown="resizeWorkspace($event, 'left')" />
        <button class="workspace-edge" type="button" :aria-label="libraryOpen ? '收起资产库' : '展开资产库'" :aria-expanded="libraryOpen" @click="libraryOpen = !libraryOpen"><ChevronLeft v-if="libraryOpen" /><ChevronRight v-else /></button>
      </div>
      <Teleport :to="standalone?.previewTarget || 'body'" :disabled="!standalone">
      <div v-if="props.selected || expanded" class="timeline-monitor" :class="{ 'embedded-monitor': standalone }" :style="standalone ? { '--preview-ratio': ratioNumber } : undefined">
        <div class="timeline-stage-wrap" aria-label="时间线预览">
        <div class="timeline-stage">
        <video v-if="active && urlOf(active.clip)" :key="active.clip.id + urlOf(active.clip)" ref="video" :data-clip-id="active.clip.id" :class="{ 'video-hidden': expanded && !showVideo }"
          :src="urlOf(active.clip)" :muted="muted" playsinline preload="auto" draggable="false"
          @loadedmetadata="remember(urlOf(active.clip), $event.target as HTMLVideoElement); syncVideo()"
          @timeupdate="updateTime" @ended="finishSource" @error="stop(); error = '此片段无法预览'" @click="togglePlayback" />
        <span v-else>连接视频后预览</span>
        <div v-if="currentCue" class="timeline-subtitle" :class="{ 'cue-selected': expanded && currentCue === selectedCue }" :style="expanded ? cueStyle : undefined">
          {{ currentCue.text }}
          <template v-if="expanded && currentCue === selectedCue && !locked">
            <span class="preview-cue-handle left" @pointerdown.stop.prevent="resizePreviewCue($event, 'left')" /><span class="preview-cue-handle right" @pointerdown.stop.prevent="resizePreviewCue($event, 'right')" />
          </template>
        </div>
        </div>
        </div>
        <div v-if="expanded" class="workspace-playback">
          <div><button type="button" :aria-label="playing ? '暂停' : '播放'" :disabled="!active || !urlOf(active.clip)" @click="togglePlayback"><Pause v-if="playing" /><Play v-else /></button><span>{{ clock(position) }} <small>/ {{ clock(previewTotal) }}</small></span></div>
           <div><button type="button" :aria-label="muted ? '取消静音' : '静音'" @click="muted = !muted"><VolumeX v-if="muted" /><Volume2 v-else /></button><button v-if="!standalone" type="button" :aria-label="previewOnly ? '退出预览全屏' : '全屏预览'" @click="previewOnly = !previewOnly"><Maximize /></button></div>
        </div>
      </div>
      </Teleport>
      <Teleport :to="standalone?.inspectorTarget || 'body'" :disabled="!standalone">
      <div v-if="expanded" :class="standalone ? 'embedded-inspector' : ['workspace-inspector', { collapsed: !inspectorOpen }]">
        <div v-if="inspectorOpen && !standalone" class="workspace-side-resize" role="separator" aria-orientation="vertical" aria-label="调整片段设置宽度" @pointerdown="resizeWorkspace($event, 'right')" />
        <button v-if="!standalone" class="workspace-edge" type="button" :aria-label="inspectorOpen ? '收起片段设置' : '展开片段设置'" :aria-expanded="inspectorOpen" @click="inspectorOpen = !inspectorOpen"><ChevronRight v-if="inspectorOpen" /><ChevronLeft v-else /></button>
        <aside v-if="review && inspectorOpen" class="workspace-notes" aria-label="批注">
          <h2>批注</h2>
          <button v-for="(item, index) in data.timelineNotes" :key="index" type="button" @click="stop(); seek(item.at)">{{ clock(item.at) }} · {{ item.text }}</button>
          <form @submit.prevent="addNote"><textarea v-model="note" aria-label="批注内容" maxlength="500" placeholder="在当前位置添加批注" :disabled="locked" /><button type="submit" :disabled="locked || !note.trim()"><MessageSquare />添加批注</button></form>
        </aside>
        <TimelineInspector v-else-if="inspectorOpen" :cue="selectedCue" :cue-index="cueIndex" :clip="selected" :clip-label="selectedClipName" :audio="selectedTrack === 'audio'" :locked="!!locked" :duration="total" @cue-change="updateCue" @style-change="updateCueStyle" @clip-change="updateClip" />
      </div>
      </Teleport>
      <div v-if="expanded && !standalone" class="workspace-track-resize" role="separator" aria-orientation="horizontal" aria-label="调整时间轴高度" @pointerdown="resizeWorkspace($event, 'workspace')" />
      <Teleport to="body" :disabled="expanded && !standalone">
        <div v-if="addMenu" ref="popover" class="timeline-add-menu nodrag nopan" :style="menuStyle" role="menu" @pointerdown.stop @keydown.esc.stop.prevent="closeAddMenu(true)">
          <div class="timeline-add-type" role="group" aria-label="素材类型">
            <button type="button" :aria-pressed="addMenu === 'video'" :disabled="edit.video.length >= 40" @click="addMenu = 'video'">视频</button>
            <button type="button" :aria-pressed="addMenu === 'audio'" :disabled="edit.audio.length >= 40" @click="addMenu = 'audio'">音频</button>
          </div>
          <button type="button" role="menuitem" :disabled="(addMenu === 'video' ? videoUpload : audioUpload).uploading.value" @click="pickMedia('upload')"><Upload />本地上传</button>
          <button v-if="!standalone" type="button" role="menuitem" @click="pickMedia('library')"><Folder />从资产库添加</button>
          <button v-if="!standalone" type="button" role="menuitem" @click="pickMedia('canvas')"><MousePointer2 />在画布中选择</button>
        </div>
      </Teleport>
      <video v-for="url in filmstripSources" :key="url" class="timeline-probe" aria-hidden="true" muted playsinline
        crossorigin="anonymous" preload="metadata" :src="frameSourceUrl(url)"
        @loadedmetadata="startFilmstrip(url, $event)" @seeked="thumbnail(url, $event)" />
      <audio v-for="clip in edit.audio" :key="clip.id" :data-clip="clip.id" :src="urlOf(clip) || undefined" preload="metadata"
        @loadedmetadata="remember(urlOf(clip), $event.target as HTMLAudioElement); syncAudio(true)" />

      <div class="timeline-panel" aria-label="时间轴">
        <div class="timeline-toolbar" role="toolbar" aria-label="时间轴工具栏">
          <div class="nodrag">
            <button type="button" title="撤销" aria-label="撤销" :disabled="locked || !undoStack.length" @click="history(true)"><Undo2 /></button>
            <button type="button" title="重做" aria-label="重做" :disabled="locked || !redoStack.length" @click="history(false)"><Redo2 /></button>
            <i v-if="expanded" class="workspace-toolbar-divider" />
            <button type="button" title="分割片段" aria-label="分割片段" :disabled="!canSplit || !selected || !mediaInfo(selected)?.duration" @click="split"><Scissors /></button>
            <button type="button" title="删除片段" aria-label="删除片段" :disabled="locked || !(selected || selectedCue)" @click="removeClip"><Trash2 /></button>
            <i v-if="expanded" class="workspace-toolbar-divider" />
            <button v-if="expanded && !standalone" type="button" :disabled="!selected" @click="referenceClip">引用到对话</button>
            <details v-if="expanded && !standalone" class="workspace-dropdown" @toggle="initDubbing">
              <summary :aria-disabled="!voiceReady || locked || dubbing"><AudioLines />{{ dubbing ? '配音中…' : '整片配音' }}</summary>
              <form class="workspace-pop above workspace-job-form" @submit.prevent="generateDubbing">
                <label>配音文本<textarea v-model="dubText" aria-label="配音文本" rows="4" placeholder="输入台词或旁白" :disabled="locked || dubbing" /></label>
                <label>音色<select v-model="dubVoice" aria-label="配音音色"><option value="">默认音色</option><option v-for="id in speechVoices" :key="id" :value="id">{{ voiceLabel(id) }}</option></select></label>
                <p v-if="!voiceReady">当前服务未配置配音</p>
                <button type="submit" :disabled="!voiceReady || locked || dubbing || !dubText.trim()">生成配音</button>
              </form>
            </details>
            <button v-if="expanded" type="button" :disabled="locked || !total" @click="addSubtitle"><Captions />添加字幕</button>
            <i v-if="expanded" class="workspace-toolbar-divider" />
            <button type="button" :disabled="!canExport" @click="exportFilm(true)"><Captions />智能识别字幕<Sparkles v-if="expanded" class="workspace-ai-mark" /></button>
            <details v-if="expanded && !standalone" class="workspace-dropdown">
              <summary :aria-disabled="!subtitles.length || locked || translating"><Languages />{{ translating ? '翻译中…' : '字幕翻译' }}<Sparkles class="workspace-ai-mark" /></summary>
              <form class="workspace-pop above workspace-job-form" @submit.prevent="translateSubtitles">
                <label>目标语言<select v-model="translationLanguage" aria-label="目标语言"><option v-for="language in ['英语', '简体中文', '繁体中文', '日语', '韩语', '西班牙语']" :key="language">{{ language }}</option></select></label>
                <button type="submit" :disabled="!subtitles.length || locked || translating">翻译字幕</button>
              </form>
            </details>
          </div>
          <div v-if="!expanded" class="timeline-transport">
            <button class="nodrag" type="button" :title="playing ? '暂停' : '播放'" :aria-label="playing ? '暂停' : '播放'" :disabled="!active || !urlOf(active.clip)" @click="togglePlayback"><Pause v-if="playing" /><Play v-else /></button>
            <span>{{ clock(position) }} / {{ clock(previewTotal) }}</span>
          </div>
          <div class="nodrag">
            <button v-if="expanded && !standalone" type="button" aria-label="切换片段设置" :aria-pressed="inspectorOpen" @click="inspectorOpen = !inspectorOpen"><PanelRight /></button>
            <button v-if="expanded" type="button" aria-label="缩小时间线" @click="zoom = Math.max(14, zoom - 12)"><ZoomOut /></button>
            <input v-model.number="zoom" type="range" min="14" max="200" aria-label="缩放时间线" />
            <button v-if="expanded" type="button" aria-label="放大时间线" @click="zoom = Math.min(200, zoom + 12)"><ZoomIn /></button>
            <button v-if="!expanded" type="button" :title="muted ? '取消静音' : '静音'" :aria-label="muted ? '取消静音' : '静音'" @click="muted = !muted"><VolumeX v-if="muted" /><Volume2 v-else /></button>
            <button v-if="!expanded" type="button" aria-label="导出成片" title="导出成片" :disabled="!canExport" @click="exportFilm()"><Download /></button>
            <button v-if="!expanded" type="button" @click="toggleFullscreen"><Maximize />全屏编辑</button>
          </div>
        </div>

        <div ref="timelineScroll" class="timeline-scroll nodrag" @pointermove="moveGesture" @pointerup="finishGesture" @lostpointercapture="cancelGesture" @pointercancel="cancelGesture">
          <div class="timeline-lanes" :style="{ width: `${stripWidth}px` }">
            <div class="timeline-ruler" role="slider" tabindex="0" aria-label="播放位置" aria-valuemin="0" :aria-valuemax="total" :aria-valuenow="Number(position.toFixed(3))"
              :style="{ backgroundSize: `${zoom / 4}px 8px` }" @pointerdown="scrub" @pointermove="scrub" @keydown="scrubKey">
              <span v-for="tick in ticks" :key="tick" :style="{ left: `${tick * zoom}px` }">{{ clock(tick).slice(0, 5) }}</span>
            </div>
            <div v-if="subtitles.length" class="timeline-track timeline-captions" aria-label="字幕轨" :style="{ height: `${captionHeight}px` }">
              <div v-if="expanded" class="workspace-track-label"><button type="button" :aria-label="showCaptions ? '隐藏字幕预览' : '显示字幕预览'" @click="showCaptions = !showCaptions"><Eye v-if="showCaptions" /><EyeOff v-else /></button></div>
              <TimelineRangeClip v-for="entry in captionLayout" :key="entry.index" class="timeline-cue" kind="字幕"
                :label="entry.cue.text" :selected="cueIndex === entry.index" :can-trim="!locked"
                :style="rangeStyle(entry, entry.row * captionRowHeight, captionRowHeight)" @select="selectCue(entry.index)"
                @grab="(event, mode) => startGesture(event, entry, mode)" @nudge="(edge, seconds) => applyRangeChange(changeRange(entry, edge, seconds))">
                <span class="track-text"><Captions />{{ entry.cue.text }}</span>
              </TimelineRangeClip>
            </div>
            <div class="timeline-track timeline-video" aria-label="视频轨" :style="{ '--clip-end': `${previewTotal * zoom}px` }" @dragover="draggedAsset?.kind === 'video' && $event.preventDefault()" @drop="dropAsset($event, 'video')">
              <div v-if="expanded" class="workspace-track-label"><button type="button" :aria-label="showVideo ? '隐藏视频预览' : '显示视频预览'" @click="showVideo = !showVideo"><Eye v-if="showVideo" /><EyeOff v-else /></button></div>
              <div v-if="videoDropStyle" class="timeline-drop" :style="videoDropStyle" aria-hidden="true" />
              <TimelineRangeClip v-for="entry in videoLayout" :key="entry.clip.id" kind="视频"
                :label="sources.get(entry.clip.source)?.label || '已断开的片段'" :selected="selectedId === entry.clip.id" :can-trim="!locked && !!mediaInfo(entry.clip)?.duration"
                :class="{ 'is-moving': gesture?.mode === 'move' && gesturePreview?.kind === 'video' && gesturePreview.clip.id === entry.clip.id }"
                :style="rangeStyle(entry)" @select="selectClip(entry.clip)" @grab="(event, mode) => startGesture(event, entry, mode)"
                @nudge="(edge, seconds) => applyRangeChange(changeRange(entry, edge, seconds))">
                <span v-if="urlOf(entry.clip)" class="timeline-filmstrip" aria-hidden="true">
                  <img v-for="index in tiles(filmstripClip(entry.clip))" :key="index" :src="tileImage(filmstripClip(entry.clip), index - 1)" alt="" draggable="false" />
                </span>
                <span class="track-text">{{ sources.get(entry.clip.source)?.label || '已断开的片段' }}</span>
                <span class="track-duration">{{ frameRange(entry).duration.toFixed(2) }} 秒</span>
              </TimelineRangeClip>
              <button type="button" class="timeline-add" title="添加素材" aria-label="添加素材" aria-haspopup="menu" :aria-expanded="!!addMenu" :disabled="locked || (edit.video.length >= 40 && edit.audio.length >= 40)" @click.stop="openAddMenu"><Plus /></button>
            </div>
            <div v-if="edit.audio.length || draggedAsset?.kind === 'audio'" class="timeline-track timeline-audio" aria-label="音频轨" :style="{ height: `${28 * Math.max(1, ...audioLayout.map(({ row }) => row + 1))}px` }" @dragover="draggedAsset?.kind === 'audio' && $event.preventDefault()" @drop="dropAsset($event, 'audio')">
              <div v-if="expanded" class="workspace-track-label" title="音频轨"><Volume2 /></div>
              <TimelineRangeClip v-for="entry in audioLayout" :key="entry.clip.id" kind="音频"
                :label="sources.get(entry.clip.source)?.label || '已断开的片段'" :selected="selectedId === entry.clip.id" :can-trim="!locked && !!mediaInfo(entry.clip)?.duration"
                :style="rangeStyle(entry, entry.row * 28, 28)" @select="selectClip(entry.clip)"
                @grab="(event, mode) => startGesture(event, entry, mode)" @nudge="(edge, seconds) => applyRangeChange(changeRange(entry, edge, seconds))">
                <span class="track-text"><AudioLines />{{ sources.get(entry.clip.source)?.label || '已断开的片段' }}</span>
              </TimelineRangeClip>
            </div>
            <div class="timeline-playhead" :style="{ left: `${position * zoom}px` }" aria-hidden="true" />
          </div>
        </div>
        <p v-if="error || data.runtime?.error" class="timeline-error" role="alert">{{ error || data.runtime?.error }}</p>
        <p v-if="videoUpload.uploading.value || audioUpload.uploading.value" class="timeline-upload-status" role="status">正在上传素材…</p>
        <p v-if="expanded && ['queued', 'running'].includes(data.runtime?.status || '')" class="workspace-processing" role="status">正在处理时间线{{ data.runtime?.progress ? ` · ${data.runtime.progress}%` : '…' }}</p>
        <a v-if="!expanded && result" class="timeline-download-action is-compact nodrag" :href="mediaFallback(result)" download @pointerdown.stop>
          <Download :size="15" aria-hidden="true" /> <span>下载成片</span><small aria-hidden="true">MP4</small>
        </a>
      </div>
      <div v-if="expanded" ref="chatTarget" class="workspace-chat" />
      <input :ref="videoUpload.setInput" type="file" :accept="videoUpload.accept" hidden @change="videoUpload.onChange" />
      <input :ref="audioUpload.setInput" type="file" :accept="audioUpload.accept" hidden @change="audioUpload.onChange" />
    </section>
    </Teleport>
  </component>
</template>

<style scoped>
.timeline-editor { position: relative; width: 100%; height: 100%; display: flex; flex-direction: column; gap: 4px; color: #eee; }
.timeline-editor:focus { outline: none; }
.timeline-editor.is-canvas-draggable { cursor: grab; }
.timeline-editor.is-canvas-draggable .nodrag { cursor: auto; }
.timeline-editor.is-canvas-draggable .timeline-monitor video { cursor: grab; }
:global(.vue-flow__node.dragging) .timeline-editor.is-canvas-draggable,
:global(.vue-flow__node.dragging) .timeline-editor.is-canvas-draggable .timeline-monitor video { cursor: grabbing; }
.timeline-fullscreen { position: fixed; inset: 0; width: 100%; height: 100%; max-width: none; max-height: none; margin: 0; padding: 0; box-sizing: border-box; border: 0; border-radius: 0; background: #121212; overflow: hidden; color-scheme: dark; }
.timeline-monitor { position: absolute; bottom: calc(100% + 12px); left: 50%; transform: translateX(-50%); height: 250px; width: 440px; max-width: 90%; display: flex; justify-content: center; align-items: center; pointer-events: auto; }
.timeline-stage-wrap, .timeline-stage { position: relative; width: 100%; height: 100%; min-height: 0; min-width: 0; }
.timeline-stage { display: grid; place-items: center; }
.timeline-monitor video { display: block; width: 100%; height: 100%; object-fit: contain; border-radius: 10px; cursor: pointer; }
.timeline-subtitle { position: absolute; bottom: 12px; max-width: 90%; background: #000b; color: white; padding: 4px 8px; text-align: center; pointer-events: none; }
.timeline-probe { position: absolute; width: 1px; height: 1px; opacity: 0; pointer-events: none; }
.timeline-panel { flex: 1; min-height: 0; padding: 5px 10px 6px; background: #222; border: 1px solid #666; border-radius: 18px; }
.timeline-toolbar { display: grid; grid-template-columns: 1fr auto 1fr; align-items: center; gap: 8px; }
.timeline-toolbar > div { display: flex; align-items: center; gap: 4px; }
.timeline-toolbar > div:last-child { justify-content: flex-end; }
.timeline-toolbar button { display: inline-flex; align-items: center; gap: 5px; min-height: 30px; padding: 5px 7px; border: 0; border-radius: 6px; background: transparent; color: inherit; white-space: nowrap; cursor: pointer; }
.timeline-toolbar button:enabled:hover { background: #414141; }
.timeline-toolbar button:disabled { opacity: .3; cursor: default; }
.timeline-toolbar svg { width: 16px; height: 16px; }
.timeline-toolbar input { width: 70px; accent-color: #ddd; }
.timeline-transport { font-variant-numeric: tabular-nums; font-size: 13px; }
.timeline-scroll { overflow: auto; max-height: 200px; margin-top: 6px; }
.timeline-lanes { position: relative; min-width: 100%; }
.timeline-ruler { height: 28px; position: relative; cursor: ew-resize; touch-action: none; background: repeating-linear-gradient(90deg, #666 0 1px, transparent 1px 100%) left bottom / auto 8px repeat-x; }
.timeline-ruler span { position: absolute; top: 2px; pointer-events: none; font: 11px monospace; color: #ccc; }
.timeline-track { position: relative; background: #181818; margin-top: 3px; }
.timeline-video, .timeline-audio { display: flex; }
.timeline-video::before { content: ''; flex: 0 0 var(--clip-end, 0px); }
.timeline-video { height: 68px; }
.timeline-audio { --clip-background: #285b52; --timeline-trim-width: 12px; }
.timeline-captions { --clip-background: #63492d; }
.track-text, .track-duration { position: relative; z-index: 1; pointer-events: none; }
.track-text { display: block; padding: 2px 6px; overflow: hidden; text-overflow: ellipsis; font-size: 11px; }
.timeline-audio .track-text, .timeline-captions .track-text { display: flex; align-items: center; gap: 4px; }
.track-text svg { width: 12px; height: 12px; flex: none; }
.timeline-video .track-text, .track-duration { position: absolute; left: 0; right: 0; }
.timeline-video .track-text { top: 0; padding-bottom: 10px; background: linear-gradient(#0009, transparent); }
.track-duration { bottom: 0; padding: 6px 6px 2px; background: linear-gradient(transparent, #000a); font-size: 10px; font-variant-numeric: tabular-nums; }
.timeline-filmstrip { position: absolute; inset: 0; display: flex; overflow: hidden; pointer-events: none; background: #181818; }
.timeline-filmstrip img { flex: 1 0 0; width: 0; min-width: 0; height: 100%; object-fit: cover; pointer-events: none; }
.timeline-video .is-moving { z-index: 4; opacity: .86; box-shadow: 0 3px 9px #0009; }
.timeline-drop { position: absolute; inset-block: 0; border: 1px solid #555; border-radius: 4px; background: #ffffff18; pointer-events: none; }
.timeline-add { position: sticky; right: 0; z-index: 2; flex: 0 0 64px; height: 100%; background: #333; display: grid; place-items: center; color: #fff; border: 1px solid #414141; border-radius: 5px; cursor: pointer; }
.timeline-add:enabled:hover { background: #414141; }
.timeline-add:disabled { opacity: .4; cursor: default; }
.timeline-add svg { width: 18px; height: 18px; }
.timeline-add-menu { position: fixed; z-index: 6000; width: 192px; padding: 7px; background: #292929; border: 1px solid #444; border-radius: 14px; box-shadow: 0 12px 28px #0007; color: white; }
.timeline-add-menu button { display: flex; align-items: center; gap: 12px; width: 100%; padding: 11px; border: 0; background: transparent; color: inherit; border-radius: 8px; cursor: pointer; font-size: 13px; }
.timeline-add-menu button:hover { background: #414141; }
.timeline-add-menu button:disabled { opacity: .45; cursor: default; }
.timeline-add-menu svg { width: 16px; height: 16px; }
.timeline-add-type { display: flex; gap: 4px; }
.timeline-add-type button { justify-content: center; padding-block: 6px; }
.timeline-add-type button[aria-pressed=true] { background: #414141; }
.timeline-playhead { position: absolute; inset-block: 15px 0; width: 1px; background: #f6f6f6; z-index: 2; pointer-events: none; }
.timeline-playhead::before { content: ''; position: absolute; left: -4px; top: 0; border: 4px solid transparent; border-top-color: white; }
.timeline-upload-status, .timeline-error { display: block; margin: 6px 0 0; font-size: 12px; color: #ddd; }
.timeline-error { color: #ffa5a5; }
.timeline-download-action,
.workspace-pop > .timeline-download-action {
  display: inline-flex;
  align-items: center;
  justify-content: flex-start;
  gap: 8px;
  min-height: 34px;
  padding: 5px 10px;
  border: 1px solid #85b9ff6e;
  border-radius: 9px;
  background: linear-gradient(150deg, #465a7d, #253750);
  color: #eef6ff;
  font-size: 12px;
  font-weight: 600;
  text-decoration: none;
  white-space: nowrap;
  box-shadow: inset 0 1px 1px #ffffff22, 0 3px 8px #0003;
  transition: background .18s ease, border-color .18s ease, box-shadow .18s ease;
}
.timeline-download-action:is(:hover, :focus-visible) {
  border-color: #a5ceff;
  background: linear-gradient(150deg, #536b94, #314968);
  color: #fff;
}
.timeline-download-action.is-compact { width: fit-content; max-width: 100%; margin-top: 7px; }
.timeline-editor.is-canvas-draggable .timeline-download-action { cursor: pointer; }
.timeline-download-action svg { flex: none; }
.timeline-download-action span { overflow: hidden; text-overflow: ellipsis; }
.timeline-download-action small {
  margin-left: auto;
  padding: 2px 5px;
  border-radius: 4px;
  background: #c4dfff26;
  color: #e0eeff;
  font-size: 9px;
  letter-spacing: .04em;
}

.timeline-workspace { display: grid; grid-template: 48px minmax(0, var(--workspace-share)) 8px minmax(0, var(--tracks-share)) / var(--left-width) minmax(0, 1fr) var(--right-width); gap: 0; overflow: hidden; font: 13px/1.45 system-ui, sans-serif; }
.timeline-workspace.embedded-timeline { display: flex; height: auto; overflow: visible; background: #151515; --timeline-trim-width: 5px; --timeline-trim-marker: 1px; }
.timeline-workspace.embedded-timeline .workspace-header { min-height: 42px; padding: 4px 10px; flex-wrap: wrap; }
.timeline-workspace.embedded-timeline .workspace-header > div { flex-wrap: wrap; gap: 5px; }
.timeline-workspace.embedded-timeline .timeline-panel { margin: 0; }
.timeline-workspace.embedded-timeline .timeline-scroll { max-height: 48dvh; }
.timeline-workspace.embedded-timeline .timeline-lanes { min-height: 0; }
.timeline-monitor.embedded-monitor { position: relative; inset: auto; transform: none; display: flex; align-items: stretch; flex-direction: column; width: 100%; max-width: none; height: clamp(220px, 50dvh, 500px); padding: 8px; box-sizing: border-box; }
.embedded-monitor .timeline-stage-wrap { container-type: size; display: grid; place-items: center; flex: 1; min-height: 0; }
.embedded-monitor .timeline-stage { container-type: inline-size; width: min(100cqw, calc(100cqh * var(--preview-ratio))); height: auto; aspect-ratio: var(--preview-ratio); background: #000; overflow: hidden; }
.embedded-monitor .timeline-stage video { position: absolute; inset: 0; }
.embedded-monitor .timeline-stage video.video-hidden { visibility: hidden; }
.embedded-monitor .timeline-subtitle { position: absolute; left: 50%; transform: translate(-50%, -50%); max-width: 100%; margin: 0; padding: 0; background: none; white-space: pre-wrap; overflow-wrap: anywhere; paint-order: stroke fill; }
.timeline-workspace, .timeline-workspace :deep(*) { box-sizing: border-box; }
.workspace-header { grid-area: 1 / 1 / 2 / -1; z-index: 5; display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 0 16px; border-bottom: 1px solid #202020; }
.workspace-header > div, .workspace-playback > div { display: flex; align-items: center; gap: 8px; }
.workspace-header > div:first-child { gap: 16px; }
.workspace-header button, .workspace-header summary, .workspace-playback button, .workspace-track-label button, .workspace-notes button { display: inline-flex; align-items: center; justify-content: center; gap: 5px; padding: 0 8px; min-height: 27px; white-space: nowrap; color: inherit; background: transparent; border: 0; border-radius: 7px; cursor: pointer; font: inherit; }
.workspace-header button:enabled:hover, .workspace-header summary:hover, .workspace-playback button:enabled:hover, .workspace-track-label button:hover, .workspace-notes button:hover { background: #303030; }
.workspace-header svg, .workspace-playback svg, .workspace-track-label svg, .workspace-notes svg { width: 14px; height: 14px; }
.workspace-header summary svg:last-child { width: 11px; }
.workspace-dropdown { position: relative; }
.workspace-dropdown summary { list-style: none; }
.workspace-pop { position: absolute; z-index: 8; top: calc(100% + 6px); left: 0; display: grid; gap: 3px; width: max-content; max-width: min(320px, 60vw); max-height: 45vh; overflow: auto; padding: 7px; border: 1px solid #3d3d3d; border-radius: 8px; background: #252525; box-shadow: 0 8px 20px #0008; }
.workspace-pop.align-right { left: auto; right: 0; }
.workspace-pop.above { top: auto; bottom: calc(100% + 6px); }
.workspace-pop > * { padding: 4px 8px; color: inherit; }
.workspace-pop button { justify-content: flex-start; white-space: normal; }
.workspace-pop button[aria-current=true], .workspace-pop button:disabled { color: #888; }
.workspace-header .workspace-draft { min-height: 24px; background: #112b38; color: #00a9f7; }
.workspace-header .workspace-review { min-height: 35px; background: #262626; padding: 0 15px; }
.workspace-header .workspace-review[aria-pressed=true] { color: #31b8ff; }
.workspace-header .workspace-export, .workspace-header .workspace-export:hover { color: #151515; background: #f0f0f0; min-height: 34px; padding: 0 16px; }
.workspace-ratio { display: flex; align-items: center; gap: 4px; padding-inline: 5px; }
.workspace-ratio select { background: transparent; color: inherit; border: 0; font: inherit; cursor: pointer; }
.workspace-ratio option { background: #272727; }
.workspace-library, .workspace-inspector, .timeline-workspace .timeline-monitor { position: relative; background: #1b1b1b; border-radius: 11px; min-width: 0; min-height: 0; margin-top: 3px; }
.workspace-library { grid-area: 2 / 1; }
.workspace-inspector { grid-area: 2 / 3; margin-right: 7px; }
.workspace-library.collapsed, .workspace-inspector.collapsed { margin-right: 0; }
.workspace-edge { position: absolute; z-index: 4; top: 50%; transform: translateY(-50%); width: 13px; height: 25px; display: grid; place-items: center; padding: 0; border: 1px solid #373737; border-radius: 4px; background: #202020; color: #a5a5a5; cursor: pointer; opacity: 0; }
.workspace-library .workspace-edge { right: -7px; }
.workspace-inspector .workspace-edge { left: -7px; }
.workspace-library.collapsed .workspace-edge { right: -16px; }
.workspace-inspector.collapsed .workspace-edge { left: -16px; }
.workspace-library:hover .workspace-edge, .workspace-inspector:hover .workspace-edge, .workspace-edge:focus-visible, .collapsed .workspace-edge { opacity: 1; }
.workspace-edge svg { width: 11px; height: 11px; }
.workspace-side-resize { position: absolute; inset-block: 0; width: 8px; z-index: 3; cursor: col-resize; touch-action: none; }
.workspace-library .workspace-side-resize { right: -6px; }
.workspace-inspector .workspace-side-resize { left: -6px; }
.workspace-track-resize { grid-area: 3 / 1 / 4 / -1; cursor: row-resize; touch-action: none; }
.workspace-track-resize:hover, .workspace-side-resize:hover { background: #292929; }
.timeline-workspace .timeline-monitor { grid-area: 2 / 2; transform: none; inset: auto; width: auto; height: auto; max-width: none; margin-inline: 8px; padding: 8px 14px 11px; display: flex; align-items: stretch; flex-direction: column; }
.timeline-workspace .timeline-stage-wrap { container-type: size; display: grid; place-items: center; flex: 1; }
.timeline-workspace .timeline-stage { container-type: inline-size; width: min(100cqw, calc(100cqh * var(--preview-ratio))); height: auto; aspect-ratio: var(--preview-ratio); background: #000; border-radius: 8px; overflow: hidden; }
.timeline-workspace .timeline-stage video { position: absolute; inset: 0; border-radius: inherit; }
.timeline-workspace .timeline-stage video.video-hidden { visibility: hidden; }
.timeline-workspace .timeline-subtitle { position: absolute; left: 50%; transform: translate(-50%, -50%); max-width: 100%; margin: 0; padding: 0; background: none; white-space: pre-wrap; overflow-wrap: anywhere; text-shadow: 0 1px 2px #000a; paint-order: stroke fill; }
.timeline-workspace .cue-selected { outline: 1px solid #009efa; }
.preview-cue-handle { position: absolute; pointer-events: auto; top: 50%; width: 6px; height: 22px; background: #152630; border: 1px solid #009efa; transform: translateY(-50%); cursor: ew-resize; touch-action: none; }
.preview-cue-handle.left { left: -3px; }
.preview-cue-handle.right { right: -3px; }
.workspace-playback { position: relative; height: 40px; flex: none; display: grid; place-items: center; font-size: 12px; font-variant-numeric: tabular-nums; }
.workspace-playback > div:last-child { position: absolute; right: 0; gap: 6px; }
.workspace-playback button:disabled { opacity: .4; cursor: default; }
.workspace-playback small { color: #808080; font-size: inherit; }
.workspace-playback .lucide-play { fill: currentColor; }
.timeline-workspace.preview-only .timeline-monitor { position: absolute; grid-area: auto; z-index: 9; inset: 0; margin: 0; }
.timeline-workspace .timeline-panel { grid-area: 4 / 1 / 5 / -1; margin-right: 7px; padding: 0; border: 0; border-radius: 11px 11px 0 0; background: #1b1b1b; display: flex; flex-direction: column; min-width: 0; }
.timeline-workspace .timeline-toolbar { display: flex; justify-content: space-between; padding: 7px 22px 4px 15px; min-height: 41px; }
.timeline-workspace .timeline-toolbar > div:first-child { min-width: 0; flex-wrap: wrap; }
.timeline-workspace .timeline-toolbar .workspace-dropdown summary { cursor: pointer; list-style: none; white-space: nowrap; display: flex; gap: 5px; align-items: center; border-radius: 6px; padding: 4px 6px; height: 27px; }
.timeline-workspace .timeline-toolbar .workspace-dropdown summary:hover { background: #2b2b2b; }
.timeline-workspace .timeline-toolbar summary[aria-disabled=true] { color: #707070; }
.timeline-workspace .timeline-toolbar .workspace-ai-mark { width: 11px; color: #009efa; }
.workspace-job-form { min-width: 200px; }
.workspace-job-form label { display: grid; align-items: center; gap: 5px; }
.workspace-job-form textarea, .workspace-job-form select { width: 100%; color: #eee; padding: 5px; background: #151515; border: 1px solid #444; border-radius: 6px; font: inherit; }
.workspace-job-form button { justify-self: end; }
.workspace-processing { position: absolute; bottom: 6px; left: 49px; margin: 0; pointer-events: none; color: #ddd; }
.timeline-workspace .timeline-toolbar button { min-height: 27px; padding: 4px 6px; }
.timeline-workspace .timeline-toolbar button[aria-pressed=true] { color: #009efa; background: #2a2a2a; }
.workspace-toolbar-divider { background: #2c2c2c; width: 1px; height: 13px; margin: 0 8px; flex: none; }
.timeline-workspace .timeline-toolbar input { appearance: none; width: 80px; height: 20px; padding: 0; border: 0; border-radius: 0; background: transparent; cursor: pointer; }
.timeline-workspace .timeline-toolbar input::-webkit-slider-runnable-track { height: 11px; border-radius: 4px; background: #2d2d2d; }
.timeline-workspace .timeline-toolbar input::-webkit-slider-thumb { appearance: none; width: 4px; height: 16px; margin-top: -2.5px; border-radius: 4px; background: #eee; }
.timeline-workspace .timeline-toolbar input::-moz-range-track { height: 11px; border-radius: 4px; background: #2d2d2d; }
.timeline-workspace .timeline-toolbar input::-moz-range-thumb { width: 4px; height: 16px; border: 0; border-radius: 4px; background: #eee; }
.timeline-workspace .timeline-scroll { flex: 1; min-height: 0; max-height: none; margin: 0; scrollbar-width: thin; scrollbar-color: #333 transparent; }
.timeline-workspace .timeline-lanes { min-width: calc(100% - 43px); min-height: 100%; margin-left: 43px; padding-bottom: 20px; }
.timeline-workspace .timeline-lanes::before { content: ''; position: absolute; left: -43px; top: 0; bottom: 0; width: 42px; border-right: 1px solid #282828; background: #1b1b1b; }
.timeline-workspace .timeline-ruler { height: 50px; background-image: repeating-linear-gradient(90deg, #292929 0 1px, transparent 1px 100%); background-position: left 6px; }
.timeline-workspace .timeline-ruler span { top: 5px; font-size: 10px; color: #858585; }
.timeline-workspace .timeline-track { background: #232323; margin-top: 4px; }
.timeline-workspace .timeline-video { height: 62px; }
.timeline-workspace .timeline-captions { background: #292929; }
.timeline-workspace .timeline-add { background: #2a2a2a; border-color: #343434; color: #858585; }
.timeline-workspace .timeline-playhead { inset-block: 7px 0; z-index: 3; }
.timeline-workspace .timeline-playhead::before { top: -4px; left: -2px; width: 5px; height: 16px; background: #f6f6f6; border: 0; border-radius: 4px; }
.workspace-track-label { position: absolute; inset-block: 0; left: -43px; width: 42px; display: grid; place-items: center; color: #e2e2e2; background: #202020; }
.workspace-track-label button { padding: 0 5px; }
.workspace-notes { height: 100%; padding: 17px; overflow: auto; }
.workspace-notes h2 { font-size: 14px; margin: 0 0 12px; }
.workspace-notes > button { width: 100%; text-align: left; white-space: normal; justify-content: flex-start; }
.workspace-notes form { display: grid; gap: 8px; margin-top: 10px; }
.workspace-notes textarea { min-height: 80px; padding: 8px; border: 1px solid #444; border-radius: 8px; color: inherit; background: #292929; font: inherit; }
.workspace-notes button:disabled { opacity: .4; }
.workspace-header .workspace-chat-launcher { position: absolute; bottom: 12px; right: 14px; color: #bebebe; padding: 5px 9px; border: 1px solid #333; border-radius: 8px; background: #242424; }
.workspace-chat-launcher svg { width: 14px; color: #009efa; }
.workspace-chat { position: absolute; z-index: 12; inset: 51px 7px 46px auto; width: min(408px, 88vw); pointer-events: none; }
.workspace-chat :deep(.timeline-chat-panel) { height: 100%; border: 1px solid #393939; border-radius: 12px; background: #202020; color: #eee; pointer-events: auto; }
@media(max-width: 920px) {
  .workspace-header { padding-inline: 8px; }
  .workspace-header > div, .workspace-header > div:first-child { gap: 5px; }
  .timeline-workspace .timeline-toolbar { padding-inline: 6px; font-size: 12px; }
  .timeline-workspace .timeline-toolbar > div { gap: 2px; }
  .timeline-workspace .timeline-toolbar .workspace-toolbar-divider { margin-inline: 3px; }
}
@media (max-width: 1000px), (max-height: 760px) {
  .workspace-header .workspace-chat-launcher { position: static; padding: 0; width: 28px; border-color: transparent; background: transparent; }
  .workspace-chat-launcher span { display: none; }
}
</style>
