<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ImageOff, Plus, Trash2 } from 'lucide-vue-next'
import type { DirectorLightType, DirectorSceneLight } from '../schema/directorProject'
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

const LIGHT_TYPES: DirectorLightType[] = ['ambient', 'directional', 'point', 'spot']
const LIGHT_TYPE_LABELS: Record<DirectorLightType, string> = {
  ambient: '环境光',
  directional: '主光',
  point: '点光',
  spot: '射光',
}
const MAX_SCENE_LIGHTS = 8

const store = useDirectorStore()
const scene = computed(() => store.project.scene)
const assets = computed(() => store.project.assets)
const panoramaAsset = computed(() => assets.value.find((item) => item.id === store.project.panoramaAssetId))
const sceneLights = computed(() => scene.value.lights ?? [])
const newLightType = ref<DirectorLightType>('point')

function patchLight(id: string, patch: Partial<DirectorSceneLight>) {
  store.updateScene({
    lights: sceneLights.value.map((item) => (item.id === id ? { ...item, ...patch } : item)),
  })
}

function removeLight(id: string) {
  store.updateScene({ lights: sceneLights.value.filter((item) => item.id !== id) })
}

function patchLightPosition(id: string, axis: 0 | 1 | 2, value: string) {
  const parsed = Number(value)
  const light = sceneLights.value.find((item) => item.id === id)
  if (!light || !Number.isFinite(parsed)) return
  const position = [...light.position] as [number, number, number]
  position[axis] = parsed
  patchLight(id, { position })
}

function addLight() {
  if (sceneLights.value.length >= MAX_SCENE_LIGHTS) return
  const type = newLightType.value
  const index = sceneLights.value.length + 1
  store.updateScene({
    lights: [...sceneLights.value, {
      id: `light_${Date.now().toString(36)}_${index}`,
      type,
      name: `${LIGHT_TYPE_LABELS[type]}${index}`,
      color: type === 'ambient' ? '#ffffff' : '#ffe2b8',
      intensity: type === 'ambient' ? 0.4 : type === 'directional' ? 1 : 6,
      position: type === 'ambient' ? [0, 0, 0] : [1.5, 2.4, 1.5],
      target: type === 'directional' || type === 'spot' ? [0, 1, 0] : undefined,
      distance: type === 'point' || type === 'spot' ? 8 : undefined,
      angle: type === 'spot' ? 45 : undefined,
      penumbra: type === 'spot' ? 0.35 : undefined,
    } satisfies DirectorSceneLight],
  })
}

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
    <InspectorSection title="灯光">
      <InspectorRangeNumberField
        label="环境光"
        range-aria-label="环境光强度滑杆"
        number-aria-label="环境光强度"
        max="3"
        min="0"
        step="0.01"
        :value="scene.ambientIntensity ?? 1.15"
        :on-value-change="(value: string) => store.updateScene({ ambientIntensity: Number(value) })"
      />
      <InspectorRangeNumberField
        label="主光"
        range-aria-label="主光强度滑杆"
        number-aria-label="主光强度"
        max="5"
        min="0"
        step="0.01"
        :value="scene.sunIntensity ?? 1.2"
        :on-value-change="(value: string) => store.updateScene({ sunIntensity: Number(value) })"
      />
      <InspectorRangeNumberField
        label="曝光"
        range-aria-label="曝光滑杆"
        number-aria-label="曝光"
        max="3"
        min="0.2"
        step="0.01"
        :value="scene.exposure ?? 1"
        :on-value-change="(value: string) => store.updateScene({ exposure: Number(value) })"
      />
      <div v-for="light in sceneLights" :key="light.id" class="scene-light-card">
        <div class="scene-light-head">
          <span class="scene-light-title">{{ light.name || LIGHT_TYPE_LABELS[light.type] }}</span>
          <button
            class="scene-light-remove"
            type="button"
            :aria-label="`删除${light.name || LIGHT_TYPE_LABELS[light.type]}`"
            @click="removeLight(light.id)"
          >
            <Trash2 aria-hidden="true" :size="14" :stroke-width="1.9" />
          </button>
        </div>
        <InspectorColorField
          label="颜色"
          color-aria-label="灯光颜色"
          hex-aria-label="灯光颜色 HEX"
          :value="light.color"
          :on-color-change="(value: string) => patchLight(light.id, { color: value })"
          :on-hex-change="(value: string) => patchLight(light.id, { color: value })"
        />
        <InspectorAxisGroup
          v-if="light.type !== 'ambient'"
          label="位置"
          :axes="[
            { axis: 'X', ariaLabel: '灯光位置 X', step: '0.1', value: light.position[0], onChange: (value: string) => patchLightPosition(light.id, 0, value) },
            { axis: 'Y', ariaLabel: '灯光位置 Y', step: '0.1', value: light.position[1], onChange: (value: string) => patchLightPosition(light.id, 1, value) },
            { axis: 'Z', ariaLabel: '灯光位置 Z', step: '0.1', value: light.position[2], onChange: (value: string) => patchLightPosition(light.id, 2, value) },
          ]"
        />
        <InspectorRangeNumberField
          label="强度"
          range-aria-label="灯光强度滑杆"
          number-aria-label="灯光强度"
          max="60"
          min="0"
          step="0.1"
          :value="light.intensity"
          :on-value-change="(value: string) => patchLight(light.id, { intensity: Number(value) })"
        />
      </div>
      <div class="scene-light-add">
        <select v-model="newLightType" aria-label="新增灯光类型">
          <option v-for="type in LIGHT_TYPES" :key="type" :value="type">{{ LIGHT_TYPE_LABELS[type] }}</option>
        </select>
        <button type="button" :disabled="sceneLights.length >= MAX_SCENE_LIGHTS" @click="addLight">
          <Plus aria-hidden="true" :size="14" :stroke-width="1.9" />
          <span>添加灯光</span>
        </button>
      </div>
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