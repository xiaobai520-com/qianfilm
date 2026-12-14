<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ImageOff, Trash2 } from 'lucide-vue-next'
import { useDirectorStore } from '../store/directorStore'
import InspectorPanel from '../ui/InspectorPanel.vue'
import InspectorAxisGroup from '../ui/InspectorAxisGroup.vue'
import InspectorColorField from '../ui/InspectorColorField.vue'
import InspectorRangeNumberField from '../ui/InspectorRangeNumberField.vue'
import InspectorSection from '../ui/InspectorSection.vue'

const PANORAMA_RADIUS_MIN = 10
const PANORAMA_RADIUS_MAX = 300
const PANORAMA_YAW_MIN = -180
const PANORAMA_YAW_MAX = 180
const SCENE_SCALE_MIN = 0.1
const SCENE_SCALE_MAX = 3
const GROUND_HEIGHT_MIN = -5
const GROUND_HEIGHT_MAX = 5

const store = useDirectorStore()
const scene = computed(() => store.project.scene)
const assets = computed(() => store.project.assets)
const panoramaAsset = computed(() => assets.value.find((item) => item.id === store.project.panoramaAssetId))

const sceneScaleDraft = ref(String(scene.value.scale))
const panoramaYawDraft = ref(String(scene.value.panoramaYaw))
const panoramaRadiusDraft = ref(String(scene.value.panoramaRadius))
const groundHeightDraft = ref(String(scene.value.groundHeight))

watch(
  () => scene.value.scale,
  (value) => {
    sceneScaleDraft.value = String(value)
  },
)
watch(
  () => scene.value.panoramaRadius,
  (value) => {
    panoramaRadiusDraft.value = String(value)
  },
)
watch(
  () => scene.value.panoramaYaw,
  (value) => {
    panoramaYawDraft.value = String(value)
  },
)
watch(
  () => scene.value.groundHeight,
  (value) => {
    groundHeightDraft.value = String(value)
  },
)

function replaceAxis(tuple: [number, number, number], axis: 0 | 1 | 2, value: number): [number, number, number] {
  return tuple.map((item, index) => (index === axis ? value : item)) as [number, number, number]
}

function clampNumber(value: number, min: number, max: number) {
  return Math.min(max, Math.max(min, value))
}

function commitSceneScale(value: string) {
  const parsed = Number(value)
  const nextScale = Number.isFinite(parsed)
    ? clampNumber(parsed, SCENE_SCALE_MIN, SCENE_SCALE_MAX)
    : scene.value.scale
  store.updateScene({ scale: nextScale })
  sceneScaleDraft.value = String(nextScale)
}

function commitPanoramaYaw(value: string) {
  const parsed = Number(value)
  const nextYaw = Number.isFinite(parsed)
    ? clampNumber(parsed, PANORAMA_YAW_MIN, PANORAMA_YAW_MAX)
    : scene.value.panoramaYaw
  store.updateScene({ panoramaYaw: nextYaw })
  panoramaYawDraft.value = String(nextYaw)
}

function commitPanoramaRadius(value: string) {
  const parsed = Number(value)
  const nextRadius = Number.isFinite(parsed)
    ? clampNumber(parsed, PANORAMA_RADIUS_MIN, PANORAMA_RADIUS_MAX)
    : scene.value.panoramaRadius
  store.updateScene({ panoramaRadius: nextRadius })
  panoramaRadiusDraft.value = String(nextRadius)
}

function commitGroundHeight(value: string) {
  const parsed = Number(value)
  const nextHeight = Number.isFinite(parsed)
    ? clampNumber(parsed, GROUND_HEIGHT_MIN, GROUND_HEIGHT_MAX)
    : scene.value.groundHeight
  store.updateScene({ groundHeight: nextHeight })
  groundHeightDraft.value = String(nextHeight)
}
</script>

<template>
  <InspectorPanel title="3D场景" ariaLabel="3D场景右侧属性面板" class-name="scene-inspector">
    <InspectorRangeNumberField
      label="场景缩放"
      range-aria-label="场景缩放滑杆"
      number-aria-label="场景缩放"
      :max="SCENE_SCALE_MAX"
      :min="SCENE_SCALE_MIN"
      step="0.01"
      :value="sceneScaleDraft"
      :on-value-change="commitSceneScale"
      :on-range-change="commitSceneScale"
      :on-number-blur="commitSceneScale"
      :on-number-change="(value: string) => {
        sceneScaleDraft = value
        if (value !== '') {
          const parsed = Number(value)
          if (Number.isFinite(parsed)) store.updateScene({ scale: parsed })
        }
      }"
    />
    <InspectorAxisGroup
      label="场景平移"
      :axes="[
        { axis: 'X', ariaLabel: '场景平移 X', step: '0.1', value: scene.position[0], onChange: (value: string) => store.updateScene({ position: replaceAxis(scene.position, 0, Number(value)) }) },
        { axis: 'Y', ariaLabel: '场景平移 Y', step: '0.1', value: scene.position[1], onChange: (value: string) => store.updateScene({ position: replaceAxis(scene.position, 1, Number(value)) }) },
        { axis: 'Z', ariaLabel: '场景平移 Z', step: '0.1', value: scene.position[2], onChange: (value: string) => store.updateScene({ position: replaceAxis(scene.position, 2, Number(value)) }) },
      ]"
    />
    <InspectorAxisGroup
      label="场景旋转"
      :axes="[
        { axis: 'X', ariaLabel: '场景旋转 X', step: '1', value: scene.rotation[0], onChange: (value: string) => store.updateScene({ rotation: replaceAxis(scene.rotation, 0, Number(value)) }) },
        { axis: 'Y', ariaLabel: '场景旋转 Y', step: '1', value: scene.rotation[1], onChange: (value: string) => store.updateScene({ rotation: replaceAxis(scene.rotation, 1, Number(value)) }) },
        { axis: 'Z', ariaLabel: '场景旋转 Z', step: '1', value: scene.rotation[2], onChange: (value: string) => store.updateScene({ rotation: replaceAxis(scene.rotation, 2, Number(value)) }) },
      ]"
    />
    <InspectorSection title="全景背景">
      <div v-if="panoramaAsset" class="panorama-thumbnail-card" aria-label="全景图缩略图卡片">
        <button aria-label="删除全景图" class="panorama-thumbnail-delete" type="button" @click="store.removePanoramaAsset()">
          <Trash2 aria-hidden="true" :size="14" :stroke-width="1.9" />
        </button>
        <img class="panorama-thumbnail-image" :alt="`${panoramaAsset.fileName} 全景图缩略图`" :src="panoramaAsset.url" />
        <span class="panorama-thumbnail-name">{{ panoramaAsset.fileName }}</span>
      </div>
      <div v-else class="panorama-empty-card" aria-label="全景图连接状态">
        <span class="panorama-empty-icon" data-testid="panorama-empty-icon">
          <ImageOff aria-hidden="true" :size="16" :stroke-width="1.8" />
        </span>
        <span>未连接全景图</span>
      </div>
      <InspectorColorField
        label="天空颜色"
        color-aria-label="天空颜色"
        hex-aria-label="天空颜色 HEX"
        :value="scene.backgroundColor"
        :on-color-change="(value: string) => store.updateScene({ backgroundColor: value })"
        :on-hex-change="(value: string) => store.updateScene({ backgroundColor: value })"
      />
    </InspectorSection>
    <InspectorSection title="全景球">
      <InspectorRangeNumberField
        label="水平旋转"
        range-aria-label="全景球水平旋转滑杆"
        number-aria-label="全景球水平旋转"
        :max="PANORAMA_YAW_MAX"
        :min="PANORAMA_YAW_MIN"
        step="1"
        :value="panoramaYawDraft"
        :on-value-change="commitPanoramaYaw"
        :on-range-change="commitPanoramaYaw"
        :on-number-blur="commitPanoramaYaw"
        :on-number-change="(value: string) => {
          panoramaYawDraft = value
          if (value !== '') {
            const parsed = Number(value)
            if (Number.isFinite(parsed)) store.updateScene({ panoramaYaw: parsed })
          }
        }"
      />
      <InspectorRangeNumberField
        label="球形半径"
        range-aria-label="全景球半径滑杆"
        number-aria-label="全景球半径"
        :max="PANORAMA_RADIUS_MAX"
        :min="PANORAMA_RADIUS_MIN"
        step="1"
        :value="panoramaRadiusDraft"
        :on-value-change="commitPanoramaRadius"
        :on-range-change="commitPanoramaRadius"
        :on-number-blur="commitPanoramaRadius"
        :on-number-change="(value: string) => {
          panoramaRadiusDraft = value
          if (value !== '') {
            const parsed = Number(value)
            if (Number.isFinite(parsed)) store.updateScene({ panoramaRadius: parsed })
          }
        }"
      />
    </InspectorSection>
    <InspectorSection title="开关项">
      <div class="scene-switch-row" role="group" aria-label="开关项设置">
        <div class="inspector-toggle-row">
          <input
            aria-label="角色标签"
            :checked="scene.showLabels"
            type="checkbox"
            @change="store.updateScene({ showLabels: ($event.target as HTMLInputElement).checked })"
          />
          <span>角色标签</span>
        </div>
        <div class="inspector-toggle-row">
          <input
            aria-label="网格吸附"
            :checked="scene.snapToGrid"
            type="checkbox"
            @change="store.updateScene({ snapToGrid: ($event.target as HTMLInputElement).checked })"
          />
          <span>网格吸附</span>
        </div>
        <div class="inspector-toggle-row">
          <input
            aria-label="地面"
            :checked="scene.showGround"
            type="checkbox"
            @change="store.updateScene({ showGround: ($event.target as HTMLInputElement).checked })"
          />
          <span>地面</span>
        </div>
      </div>
    </InspectorSection>
    <InspectorSection v-if="scene.showGround" title="地面">
      <InspectorRangeNumberField
        label="透明度"
        range-aria-label="地面透明度滑杆"
        number-aria-label="地面透明度"
        max="1"
        min="0"
        step="0.01"
        :value="scene.groundOpacity"
        :on-value-change="(value: string) => store.updateScene({ groundOpacity: Number(value) })"
      />
      <InspectorRangeNumberField
        label="高度"
        range-aria-label="地面高度滑杆"
        number-aria-label="地面高度"
        :max="GROUND_HEIGHT_MAX"
        :min="GROUND_HEIGHT_MIN"
        step="0.1"
        :value="groundHeightDraft"
        :on-value-change="commitGroundHeight"
        :on-range-change="commitGroundHeight"
        :on-number-blur="commitGroundHeight"
        :on-number-change="(value: string) => {
          groundHeightDraft = value
          if (value !== '') {
            const parsed = Number(value)
            if (Number.isFinite(parsed)) store.updateScene({ groundHeight: parsed })
          }
        }"
      />
    </InspectorSection>
  </InspectorPanel>
</template>