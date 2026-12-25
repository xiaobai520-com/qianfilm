<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watchEffect } from 'vue'
import { onBeforeRouteLeave, onBeforeRouteUpdate } from 'vue-router'
import { enqueueJob, getEpisodeMerge, getJob, saveEpisodeMerge, type EpisodeMergeDraft, type TimelineMediaItem } from '@/api/workspace'
import type { FlowNodeData } from '@/canvas3/adapter'
import type { TimelineAsset } from '@/canvas3/timelineWorkspace'
import { waitJob } from '@/composables/useJobEvents'
import { toast } from '@/composables/toast'
import { t } from '@/i18n'
import VideoTimelineNode from './canvas3/VideoTimelineNode.vue'

const timelineId = 'episode-merge-timeline'
const props = defineProps<{ projectId: string; draft: EpisodeMergeDraft; previewTarget: HTMLElement; inspectorTarget: HTMLElement }>()
const emit = defineEmits<{ close: [] }>()
const saved = ref(props.draft)
const board = ref(props.draft.board)
const timeline = reactive<FlowNodeData>({ label: t('合并视频') })
const editor = ref<InstanceType<typeof VideoTimelineNode>>()
defineExpose({ addLibraryMusic(item: TimelineMediaItem) {
  editor.value?.addWorkspaceAsset({ id: item.id, label: item.name, kind: 'audio', url: item.image })
} })
const busy = ref(false)
const running = ref(false)
const error = ref('')
let disposed = false

function applyDraft(draft: EpisodeMergeDraft) {
  saved.value = draft
  board.value = draft.board
  const data = draft.board.nodes.find((node) => node.id === timelineId)?.data
  timeline.timeline = data?.timeline as FlowNodeData['timeline']
  timeline.timelineSubtitles = data?.timelineSubtitles as FlowNodeData['timelineSubtitles']
  timeline.timelineAspect = data?.timelineAspect as FlowNodeData['timelineAspect']
  timeline.timelineNotes = data?.timelineNotes as FlowNodeData['timelineNotes']
}
applyDraft(props.draft)

const payload = computed(() => ({
  ...board.value,
  nodes: board.value.nodes.map((node) => node.id === timelineId ? { ...node, data: {
    ...node.data, timeline: timeline.timeline, timelineSubtitles: timeline.timelineSubtitles,
    timelineAspect: timeline.timelineAspect, timelineNotes: timeline.timelineNotes,
  } } : node),
}))
const dirty = computed(() => JSON.stringify(payload.value) !== JSON.stringify(saved.value.board))
watchEffect(() => {
  timeline.canvasReadonly = busy.value && !running.value
  timeline.runtime = { status: running.value ? 'running' : undefined, error: error.value }
})

const assets = computed<TimelineAsset[]>(() => board.value.nodes.flatMap((node) => {
  const kind = node.kind
  if (kind !== 'video' && kind !== 'audio') return []
  const url = node.data?.[`${kind}Url`]
  return typeof url === 'string' && url ? [{ id: node.id, kind, label: node.title, url }] : []
}))

function addMedia(asset: TimelineAsset) {
  const existing = assets.value.find((item) => item.kind === asset.kind && item.url === asset.url)
  if (existing) return existing.id
  const id = crypto.randomUUID()
  board.value = { ...board.value,
    nodes: [...board.value.nodes, { id, kind: asset.kind, title: Array.from(asset.label).slice(0, 100).join(''), x: 0, y: 0,
      data: { [`${asset.kind}Url`]: asset.url, readonly: true } }],
    edges: [...board.value.edges, { id: `merge-${id}`, from: id, fromPort: asset.kind, to: timelineId, toPort: 'in' }],
  }
  return id
}

async function save() {
  if (dirty.value) applyDraft(await saveEpisodeMerge(props.projectId, saved.value, payload.value))
}

async function perform(action: () => Promise<void>) {
  if (busy.value) return false
  busy.value = true
  error.value = ''
  try {
    await action()
    return true
  } catch (err) {
    error.value = err instanceof Error ? err.message : t('操作失败')
    if (!disposed) toast(error.value, true)
    return false
  } finally {
    busy.value = false
  }
}

async function close() {
  if (!dirty.value || await perform(save)) emit('close')
}

function exportFilm(recognize: boolean) {
  void perform(async () => {
    await save()
    const job = await enqueueJob(props.projectId, {
      kind: 'episode-merge', input: { mergeId: saved.value.id, mergeRevision: saved.value.revision, recognizeTimelineSubtitles: recognize },
    })
    running.value = true
    try {
      const result = await waitJob(job.id, undefined, () => getJob(job.id), 2500, 30 * 60_000)
      if (disposed) return
      if (result.status !== 'completed') throw new Error(result.error || t('合并任务未完成'))
      applyDraft(await getEpisodeMerge(props.projectId, saved.value.id))
      toast(t(recognize ? '字幕识别完成' : '合并成片已导出'))
    } finally {
      running.value = false
    }
  })
}

function guardUnload(event: BeforeUnloadEvent) {
  if (dirty.value) event.preventDefault()
}
onBeforeRouteLeave(() => !dirty.value || perform(save))
onBeforeRouteUpdate(() => !dirty.value || perform(save))
onMounted(() => window.addEventListener('beforeunload', guardUnload))
onBeforeUnmount(() => {
  disposed = true
  window.removeEventListener('beforeunload', guardUnload)
})
</script>

<template>
  <VideoTimelineNode ref="editor" :id="timelineId" :data="timeline" :selected="true"
    :standalone="{ assets, video: saved.export?.video, previewTarget, inspectorTarget, close, addMedia, exportFilm }">
    <template #workspace-actions>
      <button type="button" :disabled="busy || !dirty" @click="perform(save)">{{ t('保存草稿') }}</button>
    </template>
  </VideoTimelineNode>
</template>
