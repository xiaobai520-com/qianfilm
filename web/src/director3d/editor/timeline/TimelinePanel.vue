<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import {
  ChevronDown,
  Monitor,
  Pause,
  PersonStanding,
  Play,
  Plus,
  Repeat,
  SkipBack,
  SkipForward,
  Trash2,
} from 'lucide-vue-next'
import { MANNEQUIN_POSE_PRESETS, posesForCharacter } from '../presets/mannequinPosePresets'
import { findTimelineTrack, formatTimelineTime } from '../schema/timeline'
import type { DirectorObject, DirectorTimelineKeyframe } from '../schema/directorProject'
import type { PosePresetId } from '../schema/poseSchema'
import { useDirectorStore } from '../store/directorStore'

/**
 * 播放模式时间轴。
 *
 * 每一行是一个角色/道具或机位；点「＋」把当前秒的变换存成关键帧。
 * 角色行除了动作预设，还能点「姿势」打开右侧骨骼滑杆；滑杆改动会
 * 自动写进当前秒的关键帧，所以可以逐帧细调动作。
 */

interface TimelineRow {
  kind: 'object' | 'camera'
  id: string
  name: string
  subtitle: string
  object?: DirectorObject
}

const store = useDirectorStore()
defineProps<{ exporting?: boolean }>()
const shapeOpen = defineModel<boolean>('shapeOpen', { required: true })
const emit = defineEmits<{ exportVideo: [fps: number] }>()
const fps = ref(30)
const loop = ref(false)

const duration = computed(() => Math.max(1, Number(store.project.timeline?.duration) || 10))

const rows = computed<TimelineRow[]>(() => {
  const objectRows = store.project.objects
    .filter((item) => item.kind !== 'camera')
    .map((item) => ({
      kind: 'object' as const,
      id: item.id,
      name: item.name,
      subtitle: item.kind === 'character' ? '角色' : '物体',
      object: item,
    }))
  // 角色排最前：播放模式里最常改的就是角色动作和姿势。
  const characterRows = objectRows.filter((row) => row.object?.kind === 'character')
  const propRows = objectRows.filter((row) => row.object?.kind !== 'character')
  const cameraRows = store.project.cameras.map((item) => ({
    kind: 'camera' as const,
    id: item.id,
    name: item.name,
    subtitle: '机位',
    object: undefined,
  }))

  return [...characterRows, ...cameraRows, ...propRows]
})

const ticks = computed(() => {
  const value = duration.value
  const tickStep = value <= 10 ? 1 : value <= 30 ? 5 : 10
  const values: number[] = []
  for (let tick = 0; tick < value - tickStep / 2; tick += tickStep) values.push(tick)
  values.push(value)
  return values
})

const scrubStyle = computed<Record<string, string>>(() => ({
  '--timeline-progress': `${Math.min(100, Math.max(0, (store.timelineTime / duration.value) * 100))}%`,
}))

let raf = 0

function stopPlaybackLoop() {
  if (raf) cancelAnimationFrame(raf)
  raf = 0
}

function startPlaybackLoop() {
  stopPlaybackLoop()
  let last = performance.now()
  const tick = (now: number) => {
    const elapsed = now - last
    last = now
    const next = store.timelineTime + elapsed / 1000
    if (next >= duration.value && !loop.value) {
      store.setTimelineTime(duration.value)
      store.setTimelinePlaying(false)
      return
    }
    store.setTimelineTime(next % duration.value)
    raf = requestAnimationFrame(tick)
  }
  raf = requestAnimationFrame(tick)
}

watch(
  [() => store.timelineOpen, () => store.timelinePlaying],
  ([open, playing]) => {
    if (open && playing) startPlaybackLoop()
    else stopPlaybackLoop()
  },
  { immediate: true },
)

onBeforeUnmount(stopPlaybackLoop)

function togglePlay() {
  if (store.timelinePlaying) {
    store.setTimelinePlaying(false)
    return
  }
  if (store.timelineTime >= duration.value - 0.01) store.setTimelineTime(0)
  store.setTimelinePlaying(true)
}

function seekTo(value: number) {
  store.setTimelineTime(Math.max(0, Math.min(duration.value, value)))
}

function seekFromEvent(event: MouseEvent) {
  const target = event.currentTarget
  if (!(target instanceof HTMLElement)) return
  const rect = target.getBoundingClientRect()
  const ratio = Math.max(0, Math.min(1, (event.clientX - rect.left) / Math.max(1, rect.width)))
  store.setTimelineTime(ratio * duration.value)
}

function onDurationInput(event: Event) {
  store.setTimelineDuration(Number((event.target as HTMLInputElement).value))
}

function onScrubInput(event: Event) {
  store.setTimelineTime(Number((event.target as HTMLInputElement).value))
}

function getTrack(row: TimelineRow) {
  return findTimelineTrack(store.project.timeline, row.kind, row.id)
}

function getKeyframes(row: TimelineRow) {
  return getTrack(row)?.keyframes ?? []
}

function isCharacterRow(row: TimelineRow) {
  return row.kind === 'object' && row.object?.kind === 'character'
}

function rowColor(row: TimelineRow) {
  if (row.kind === 'camera') return '#8AB4FF'
  if (row.object?.kind === 'character') return row.object.color || '#4F8EF7'
  return '#94A3B8'
}

function isRowSelected(row: TimelineRow) {
  if (row.kind === 'object') {
    return store.selectedObjectId === row.id || store.selectedObjectIds.includes(row.id)
  }
  const linked = store.project.objects.find(
    (item) => item.kind === 'camera' && item.linkedCameraId === row.id,
  )
  return Boolean(linked && store.selectedObjectId === linked.id)
}

function currentKeyframeId(row: TimelineRow) {
  return (
    getKeyframes(row).find((keyframe) => Math.abs(keyframe.time - store.timelineTime) <= 0.02)
      ?.id ?? ''
  )
}

function getPosePresetId(row: TimelineRow) {
  const current = getKeyframes(row).find(
    (keyframe) => Math.abs(keyframe.time - store.timelineTime) <= 0.06,
  )
  return current?.posePresetId || row.object?.characterRig?.posePresetId || 'stand'
}

function onPosePresetChange(row: TimelineRow, event: Event) {
  store.selectObject(row.id)
  store.applyPosePreset(row.id, (event.target as HTMLSelectElement).value as PosePresetId)
  store.addTimelineKeyframe('object', row.id)
}

function selectRow(row: TimelineRow) {
  if (row.kind === 'camera') {
    const linked = store.project.objects.find(
      (item) => item.kind === 'camera' && item.linkedCameraId === row.id,
    )
    if (linked) {
      store.selectObject(linked.id)
      return
    }
    store.setActiveCamera(row.id)
    return
  }
  store.selectObject(row.id)
}

function drawTrack(row: TimelineRow) {
  selectRow(row)
  store.setTimelinePlaying(false)
  store.setViewMode('director')
  store.setPathDraft(null)
  store.setPathToolActive(true)
}

function focusPosePanel() {
  if (store.viewportPanelsCollapsed) store.setViewportPanelsCollapsed(false)
  store.setCharacterPanelTab('pose')
  shapeOpen.value = false
}

function ensureCurrentKeyframe(row: TimelineRow) {
  const exists = getKeyframes(row).some(
    (keyframe) => Math.abs(keyframe.time - store.timelineTime) <= 0.001,
  )
  if (!exists) store.addTimelineKeyframe('object', row.id)
}

/** 点「姿势」：选中角色、翻到右侧姿势页，并保证当前秒有关键帧。 */
function editCharacterPose(row: TimelineRow) {
  if (!isCharacterRow(row)) return
  if (store.timelinePlaying) store.setTimelinePlaying(false)
  store.selectObject(row.id)
  store.applyPoseAtCurrentTime(row.id)
  focusPosePanel()
  ensureCurrentKeyframe(row)
}

/** 点关键帧：定位到该秒；角色直接打开姿势调节，方便逐帧修动作。 */
function activateKeyframe(row: TimelineRow, keyframe: DirectorTimelineKeyframe) {
  if (store.timelinePlaying) store.setTimelinePlaying(false)
  store.setTimelineTime(keyframe.time)
  if (isCharacterRow(row)) {
    store.selectObject(row.id)
    store.applyPoseAtCurrentTime(row.id)
    focusPosePanel()
    return
  }
  selectRow(row)
}

function getKeyframePoseLabel(keyframe: DirectorTimelineKeyframe) {
  return keyframe.posePresetId
    ? MANNEQUIN_POSE_PRESETS.find((item) => item.id === keyframe.posePresetId)?.label
    : ''
}

function getKeyframeTitle(keyframe: DirectorTimelineKeyframe) {
  const pose = getKeyframePoseLabel(keyframe)
  return `${keyframe.time.toFixed(1)}s${pose ? ` · ${pose}` : ''}（点击定位，右键删除）`
}

function percentLeft(value: number) {
  return `${(value / duration.value) * 100}%`
}

function isLastTick(value: number) {
  return Math.abs(value - duration.value) < 0.001
}
</script>

<template>
  <section
    class="director-timeline"
    aria-label="播放模式时间轴"
    data-director-timeline
  >
    <header class="director-timeline-head">
      <div class="director-timeline-transport" role="group" aria-label="播放控制">
        <button type="button" aria-label="回到开头" title="回到开头" @click="seekTo(0)">
          <SkipBack aria-hidden="true" :size="14" :stroke-width="2" />
        </button>
        <button
          type="button"
          class="is-primary"
          :aria-label="store.timelinePlaying ? '暂停' : '播放'"
          :title="store.timelinePlaying ? '暂停' : '播放'"
          @click="togglePlay"
        >
          <Pause v-if="store.timelinePlaying" aria-hidden="true" :size="15" :stroke-width="2.1" />
          <Play v-else aria-hidden="true" :size="15" :stroke-width="2.1" />
        </button>
        <button type="button" aria-label="跳到结尾" title="跳到结尾" @click="seekTo(duration)">
          <SkipForward aria-hidden="true" :size="14" :stroke-width="2" />
        </button>
        <button type="button" aria-label="循环播放" title="循环播放" :aria-pressed="loop" @click="loop = !loop">
          <Repeat aria-hidden="true" :size="14" />
        </button>
        <span class="director-timeline-clock">
          <b>{{ formatTimelineTime(store.timelineTime) }}</b>
        </span>
        <label class="director-timeline-duration">
          <input
            type="number"
            :min="1"
            :max="120"
            :step="1"
            :value="duration"
            aria-label="时间轴时长"
            @change="onDurationInput"
          />
          <span>s</span>
        </label>
      </div>

      <div class="director-timeline-ruler">
        <span
          v-for="value in ticks"
          :key="value"
          :class="{ 'is-first': value === 0, 'is-last': isLastTick(value) }"
          :style="{ left: percentLeft(value) }"
        >{{ value }}s</span>
        <input
          class="director-timeline-scrub"
          type="range"
          :min="0"
          :max="duration"
          :step="0.05"
          :value="store.timelineTime"
          :style="scrubStyle"
          aria-label="时间轴播放头"
          @input="onScrubInput"
        />
      </div>

      <div class="director-timeline-head-right">
        <button
          type="button"
          class="director-timeline-close"
          :title="store.timelinePreviewCollapsed ? '显示机位预览' : '隐藏机位预览'"
          :aria-label="store.timelinePreviewCollapsed ? '显示机位预览' : '隐藏机位预览'"
          :aria-pressed="!store.timelinePreviewCollapsed"
          :disabled="store.project.cameras.length === 0"
          @click="store.setTimelinePreviewCollapsed(!store.timelinePreviewCollapsed)"
        >
          <Monitor aria-hidden="true" :size="14" />
        </button>
        <select v-model.number="fps" aria-label="导出帧率" :disabled="exporting">
          <option :value="24">24 帧/秒</option>
          <option :value="30">30 帧/秒</option>
          <option :value="60">60 帧/秒</option>
        </select>
        <button type="button" class="director-timeline-export" :disabled="exporting" @click="emit('exportVideo', fps)">
          {{ exporting ? '导出中…' : '导出视频到画布' }}
        </button>
        <button
          type="button"
          class="director-timeline-close"
          aria-label="收起时间轴"
          title="收起时间轴"
          @click="store.setTimelineOpen(false)"
        >
          <ChevronDown aria-hidden="true" :size="15" :stroke-width="2" />
        </button>
      </div>
    </header>

    <div class="director-timeline-body">
      <div class="director-timeline-rows">
        <div
          v-for="row in rows"
          :key="`${row.kind}-${row.id}`"
          class="director-timeline-row"
          :class="{ 'is-selected': isRowSelected(row), 'is-character': isCharacterRow(row) }"
        >
          <div
            class="director-timeline-name"
            :title="`${row.name} · ${row.subtitle}`"
            @click="selectRow(row)"
          >
            <span class="director-timeline-dot" :style="{ background: rowColor(row) }" />
            <span class="director-timeline-kind">{{ row.subtitle }}</span>
            <b :title="row.name">{{ row.name }}</b>
            <button v-if="isCharacterRow(row)" type="button" class="director-timeline-draw" @click.stop="drawTrack(row)">绘制轨迹</button>

            <select
              v-if="isCharacterRow(row)"
              class="director-timeline-action"
              title="选一个动作，会在当前秒自动加关键帧"
              :aria-label="`${row.name} 的动作`"
              :value="getPosePresetId(row)"
              @click.stop
              @change="onPosePresetChange(row, $event)"
            >
              <option v-for="preset in posesForCharacter(row.object)" :key="preset.id" :value="preset.id">
                {{ preset.label }}
              </option>
            </select>

            <button
              v-if="isCharacterRow(row)"
              type="button"
              class="director-timeline-pose"
              :class="{
                'is-active': isRowSelected(row) && !shapeOpen && store.characterPanelTab === 'pose',
              }"
              :aria-label="`调整 ${row.name} 的姿势`"
              title="姿势调节：打开右侧骨骼滑杆，改动会写入当前秒关键帧"
              @click.stop="editCharacterPose(row)"
            >
              <PersonStanding aria-hidden="true" :size="12" :stroke-width="2" />
              <span>姿势</span>
            </button>

            <span class="director-timeline-row-actions">
              <button
                type="button"
                title="在当前秒添加关键帧"
                :aria-label="`给 ${row.name} 添加关键帧`"
                @click.stop="store.addTimelineKeyframe(row.kind, row.id)"
              >
                <Plus aria-hidden="true" :size="13" :stroke-width="2.2" />
              </button>
              <button
                v-if="getTrack(row)"
                type="button"
                class="director-timeline-clear"
                title="清空这条轨"
                :aria-label="`清空 ${row.name} 的时间轴`"
                @click.stop="store.clearTimelineTrack(row.kind, row.id)"
              >
                <Trash2 aria-hidden="true" :size="12" :stroke-width="2" />
              </button>
            </span>
          </div>

          <div
            class="director-timeline-track"
            :class="{ 'is-empty': getKeyframes(row).length === 0 }"
            title="点击定位播放头"
            @click="seekFromEvent"
          >
            <span class="director-timeline-playhead" :style="{ left: percentLeft(store.timelineTime) }" />
            <span v-if="getKeyframes(row).length === 0" class="director-timeline-empty">
              ＋ 记录当前秒
            </span>
            <button
              v-for="keyframe in getKeyframes(row)"
              :key="keyframe.id"
              type="button"
              class="director-timeline-keyframe"
              :class="{ 'is-current': currentKeyframeId(row) === keyframe.id }"
              :style="{ left: `clamp(7px, ${percentLeft(keyframe.time)}, calc(100% - 7px))`, '--keyframe-color': rowColor(row) }"
              :title="getKeyframeTitle(keyframe)"
              :aria-label="`${row.name} ${keyframe.time.toFixed(1)} 秒关键帧`"
              @click.stop="activateKeyframe(row, keyframe)"
              @contextmenu.prevent.stop="store.removeTimelineKeyframe(row.kind, row.id, keyframe.id)"
            >
              <span class="director-timeline-keyframe-dot" aria-hidden="true" />
            </button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>
