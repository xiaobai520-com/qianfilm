<script setup lang="ts">
import { computed, watch } from 'vue'
import { getCrowdAnchorTransform, useDirectorStore } from '../store/directorStore'
import { posesForCharacter } from '../presets/mannequinPosePresets'
import type { PosePresetId } from '../schema/poseSchema'
import InspectorPanel from '../ui/InspectorPanel.vue'
import InspectorTextField from '../ui/InspectorTextField.vue'
import InspectorAxisGroup from '../ui/InspectorAxisGroup.vue'
import InspectorRangeNumberField from '../ui/InspectorRangeNumberField.vue'
import InspectorColorField from '../ui/InspectorColorField.vue'
import InspectorSection from '../ui/InspectorSection.vue'

const store = useDirectorStore()
const shapeOpen = defineModel<boolean>('shapeOpen', { required: true })
const activeTab = computed({
  get: () => store.characterPanelTab,
  set: (tab: 'properties' | 'pose') => store.setCharacterPanelTab(tab),
})

function openTab(tab: 'properties' | 'pose') {
  activeTab.value = tab
  shapeOpen.value = false
}

const selection = computed(() => {
  const objects = store.project.objects
  const role = objects.find((item) => item.id === store.selectedObjectId && item.kind === 'character')

  if (store.selectedCrowdId) {
    const crowdMembers = objects.filter(
      (item) => item.kind === 'character' && item.crowdId === store.selectedCrowdId,
    )
    const crowdAnchor = getCrowdAnchorTransform(objects, store.selectedCrowdId)
    if (crowdMembers.length && crowdAnchor) {
      return {
        mode: 'crowd' as const,
        crowdId: store.selectedCrowdId,
        crowdMembers,
        crowdAnchor,
        role: crowdMembers[crowdMembers.length - 1] ?? crowdMembers[0]!,
        name: crowdMembers[0]?.crowdLabel ?? '群众',
        color: crowdMembers[0]?.characterLook?.top ?? crowdMembers[0]?.color ?? '#4F8EF7',
      }
    }
  }

  if (!role) return null
  return {
    mode: 'single' as const,
    crowdId: null,
    crowdMembers: [role],
    crowdAnchor: role.transform,
    role,
    name: role.name,
    color: role.characterLook?.top ?? role.color ?? '#4F8EF7',
  }
})

const isCrowd = computed(() => selection.value?.mode === 'crowd')
const transform = computed(() => selection.value?.crowdAnchor)

const poseGroups = [
  { title: '身体', controls: [{ key: 'body.pitch', label: '前倾' }, { key: 'body.yaw', label: '转身' }, { key: 'body.roll', label: '侧倾' }] },
  { title: '躯干', controls: [{ key: 'torso.pitch', label: '前倾' }, { key: 'torso.yaw', label: '扭转' }, { key: 'torso.roll', label: '侧倾' }] },
  { title: '头部', controls: [{ key: 'head.pitch', label: '点头' }, { key: 'head.yaw', label: '转头' }, { key: 'head.roll', label: '歪头' }] },
  { title: '左肩', controls: [{ key: 'leftShoulder.pitch', label: '前举' }, { key: 'leftShoulder.spread', label: '外展' }, { key: 'leftShoulder.twist', label: '扭转' }] },
  { title: '右肩', controls: [{ key: 'rightShoulder.pitch', label: '前举' }, { key: 'rightShoulder.spread', label: '外展' }, { key: 'rightShoulder.twist', label: '扭转' }] },
  { title: '左肘', controls: [{ key: 'leftElbow.bend', label: '弯曲' }] },
  { title: '右肘', controls: [{ key: 'rightElbow.bend', label: '弯曲' }] },
  { title: '左髋', controls: [{ key: 'leftHip.pitch', label: '前抬' }, { key: 'leftHip.spread', label: '外展' }, { key: 'leftHip.twist', label: '扭转' }] },
  { title: '右髋', controls: [{ key: 'rightHip.pitch', label: '前抬' }, { key: 'rightHip.spread', label: '外展' }, { key: 'rightHip.twist', label: '扭转' }] },
  { title: '左膝', controls: [{ key: 'leftKnee.bend', label: '弯曲' }] },
  { title: '右膝', controls: [{ key: 'rightKnee.bend', label: '弯曲' }] },
] as const

function replaceAxis(tuple: [number, number, number], axis: 0 | 1 | 2, value: number): [number, number, number] {
  return tuple.map((item, index) => (index === axis ? value : item)) as [number, number, number]
}

function updateName(value: string) {
  const current = selection.value
  if (!current) return
  if (isCrowd.value && current.crowdId) {
    store.updateCrowdLabel(current.crowdId, value)
    return
  }
  store.updateObjectName(current.role.id, value)
}

function updateTransformAxis(
  group: 'position' | 'rotation' | 'scale',
  axis: 0 | 1 | 2,
  value: string,
) {
  const current = selection.value
  if (!current || !transform.value) return
  const nextTuple = replaceAxis(transform.value[group], axis, Number(value))
  if (isCrowd.value && current.crowdId) {
    store.updateCrowdTransform(current.crowdId, { [group]: nextTuple } as never)
  } else {
    store.updateObjectTransform(current.role.id, { [group]: nextTuple } as never)
  }
}

function updateUniform(value: string) {
  const current = selection.value
  if (!current) return
  if (isCrowd.value && current.crowdId) {
    store.updateCrowdUniformScale(current.crowdId, Number(value))
  } else {
    store.updateUniformScale(current.role.id, Number(value))
  }
}

function updateColor(value: string) {
  const current = selection.value
  if (!current) return
  if (isCrowd.value && current.crowdId) {
    store.updateCrowdColor(current.crowdId, value)
  } else {
    store.updateObjectColor(current.role.id, value)
  }
}

/**
 * 播放模式下第一次改姿势时，如果角色还没有时间轴轨，就补一个当前秒关键帧；
 * 否则滑杆只改了本体，播放时会被其他关键帧覆盖。
 */
function ensurePoseKeyframes(ids: string[]) {
  if (!store.timelineOpen) return
  for (const id of ids) {
    const hasTrack = store.project.timeline?.tracks.some(
      (track) => track.kind === 'object' && track.targetId === id,
    )
    if (!hasTrack) store.addTimelineKeyframe('object', id)
  }
}

function applyPreset(id: PosePresetId) {
  const current = selection.value
  if (!current) return
  if (isCrowd.value && current.crowdId) {
    store.applyCrowdPosePreset(current.crowdId, id)
    ensurePoseKeyframes(current.crowdMembers.map((member) => member.id))
  } else {
    store.applyPosePreset(current.role.id, id)
    ensurePoseKeyframes([current.role.id])
  }
}

function updatePoseControl(key: string, value: string) {
  const current = selection.value
  if (!current) return
  if (isCrowd.value && current.crowdId) {
    store.updateCrowdPoseControl(current.crowdId, key, Number(value))
    ensurePoseKeyframes(current.crowdMembers.map((member) => member.id))
  } else {
    store.updatePoseControl(current.role.id, key, Number(value))
    ensurePoseKeyframes([current.role.id])
  }
}

watch(
  () => [
    store.timelineOpen,
    store.timelinePlaying,
    store.timelineTime,
    store.selectedObjectId,
    store.characterPanelTab,
    shapeOpen.value,
  ],
  () => {
    if (shapeOpen.value || !store.timelineOpen || store.timelinePlaying || store.characterPanelTab !== 'pose') return
    const current = selection.value
    if (!current || isCrowd.value) return
    store.applyPoseAtCurrentTime(current.role.id)
  },
  { immediate: true },
)

function axesFor(group: 'position' | 'rotation' | 'scale') {
  const current = transform.value
  if (!current) return []
  const axisNames = ['X', 'Y', 'Z'] as const
  const ariaPrefix = group === 'position' ? '角色位置' : group === 'rotation' ? '角色旋转' : '角色缩放'
  return axisNames.map((axis, index) => ({
    axis,
    ariaLabel: `${ariaPrefix} ${axis}`,
    step: group === 'scale' ? '0.01' : undefined,
    value: current[group][index],
    onChange: (value: string) => updateTransformAxis(group, index as 0 | 1 | 2, value),
  }))
}
</script>

<template>
  <InspectorPanel
    v-if="selection && transform"
    title="角色"
    ariaLabel="角色右侧属性面板"
    class-name="character-inspector"
    :tabs="[
      { label: '属性', active: (!shapeOpen || !$slots.shape) && activeTab === 'properties', onClick: () => openTab('properties') },
      { label: '姿势', active: (!shapeOpen || !$slots.shape) && activeTab === 'pose', onClick: () => openTab('pose') },
      ...($slots.shape ? [{ label: '捏型', active: shapeOpen, onClick: () => (shapeOpen = true) }] : []),
    ]"
  >
    <slot v-if="shapeOpen && $slots.shape" name="shape" />
    <template v-else-if="activeTab === 'properties'">
      <InspectorTextField label="名称" ariaLabel="角色名称" :value="selection.name" @change="updateName" />
      <InspectorAxisGroup label="位置" :axes="axesFor('position')" />
      <InspectorAxisGroup label="旋转" :axes="axesFor('rotation')" />
      <InspectorAxisGroup label="缩放" :axes="axesFor('scale')" />
      <InspectorRangeNumberField
        label="统一缩放"
        range-aria-label="角色统一缩放滑杆"
        number-aria-label="角色统一缩放"
        max="3"
        min="0.2"
        step="0.01"
        :value="transform.scale[0]"
        :on-value-change="updateUniform"
      />
      <InspectorColorField
        label="颜色"
        color-aria-label="角色颜色"
        hex-aria-label="角色颜色 HEX"
        :value="selection.color"
        :on-color-change="updateColor"
        :on-hex-change="updateColor"
      />
    </template>

    <InspectorSection v-else title="姿势预设" class-name="pose-preset-section">
      <template v-if="selection.role.characterRig">
        <div class="preset-grid">
          <button
            v-for="preset in posesForCharacter(selection.role)"
            :key="preset.id"
            :class="{ 'is-active': selection.role.characterRig?.posePresetId === preset.id }"
            type="button"
            @click="applyPreset(preset.id)"
          >
            {{ preset.label }}
          </button>
        </div>
        <InspectorSection title="姿势调节" class-name="pose-adjust-section">
          <p v-if="store.timelineOpen" class="pose-timeline-hint">
            当前 {{ store.timelineTime.toFixed(1) }} 秒，调姿势会自动写入这一秒的关键帧
          </p>
          <div class="pose-groups">
            <section v-for="group in poseGroups" :key="group.title" class="pose-group">
              <h4>{{ group.title }}</h4>
              <InspectorRangeNumberField
                v-for="control in group.controls"
                :key="control.key"
                :label="control.label"
                :range-aria-label="`${group.title} · ${control.label} 滑杆`"
                :number-aria-label="`${group.title} · ${control.label}`"
                max="90"
                min="-90"
                step="1"
                :value="selection.role.characterRig?.controls[control.key] ?? 0"
                :on-value-change="(value: string) => updatePoseControl(control.key, value)"
              />
            </section>
          </div>
        </InspectorSection>
      </template>
      <p v-else>该模型未识别到标准 humanoid 骨骼，暂不支持姿势编辑。</p>
    </InspectorSection>
  </InspectorPanel>
</template>
