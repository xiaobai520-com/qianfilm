<script setup lang="ts">
import { computed, ref } from 'vue'
import { Focus, ScanLine } from 'lucide-vue-next'
import { useDirectorStore } from '../store/directorStore'
import type { CharacterBodyType, DirectorObject } from '../schema/directorProject'
import {
  CHARACTER_LOOK_COLORS,
  CHARACTER_PROPORTIONS,
  DEFAULT_CHARACTER_LOOK,
  DEFAULT_LATHE_PROFILE,
  HAIR_STYLES,
  MODEL_PART_LABELS,
  SCULPT_CONTROLS,
  modelPartSchema,
  type DirectorCharacterLook,
  type DirectorHairStyle,
  type DirectorModelPart,
  type DirectorSculpt,
} from '../schema/modelShape'
import { BODY_TYPE_OPTIONS } from '../runtime/mannequin/bodyTypes'
import InspectorAxisGroup from '../ui/InspectorAxisGroup.vue'
import InspectorColorField from '../ui/InspectorColorField.vue'
import InspectorSection from '../ui/InspectorSection.vue'
import InspectorRangeNumberField from '../ui/InspectorRangeNumberField.vue'
import InspectorTextField from '../ui/InspectorTextField.vue'

const props = defineProps<{ object: DirectorObject }>()
const emit = defineEmits<{
  shapeFromImage: [object: DirectorObject]
  focusModel: [id: string]
}>()

const store = useDirectorStore()
const parts = computed(() => props.object.modelParts ?? [])
const isImported = computed(() => store.project.assets.some(asset => asset.id === props.object.assetRefId && asset.sourceType === 'model'))
const look = computed(() => props.object.characterLook)
const partIndex = ref(0)
const activeIndex = computed(() => Math.min(partIndex.value, parts.value.length - 1))
const part = computed(() => parts.value[activeIndex.value])
const hasSculpt = computed(() => Object.values(props.object.sculpt ?? {}).some(Boolean))
const hex = /^#[\da-f]{6}$/i

function numberInRange(raw: string, min: number, max: number) {
  const value = Number(raw)
  if (!raw.trim() || !Number.isFinite(value)) return undefined
  return Math.max(min, Math.min(max, value))
}

function updateSculpt(key: keyof DirectorSculpt, raw: string, min: number, max: number) {
  const value = numberInRange(raw, min, max)
  if (value === undefined) return
  store.updateObjectShape(props.object.id, { sculpt: { ...props.object.sculpt, [key]: value } })
}

function enableCharacterLook() {
  store.updateObjectShape(props.object.id, {
    characterLook: { ...DEFAULT_CHARACTER_LOOK, top: props.object.color || DEFAULT_CHARACTER_LOOK.top },
    modelParts: undefined,
    modelSize: undefined,
  })
}

function updateLook(patch: Partial<DirectorCharacterLook>) {
  if (!look.value) return
  store.updateObjectShape(props.object.id, { characterLook: { ...look.value, ...patch } })
}

function updateProportion(key: keyof typeof CHARACTER_PROPORTIONS, raw: string) {
  const value = numberInRange(raw, 0.65, 1.45)
  if (value !== undefined) updateLook({ [key]: value })
}

function updateLookColor(key: keyof typeof CHARACTER_LOOK_COLORS, value: string) {
  if (hex.test(value)) updateLook({ [key]: value })
}

function updatePart(patch: Partial<DirectorModelPart>) {
  if (!part.value) return
  const next = modelPartSchema.safeParse({ ...part.value, ...patch })
  if (!next.success) return
  store.updateObjectShape(props.object.id, {
    modelParts: parts.value.map((item, index) => index === activeIndex.value ? next.data : item),
  })
}

function changePartShape(shape: DirectorModelPart['shape']) {
  updatePart({ shape, profile: shape === 'lathe' ? DEFAULT_LATHE_PROFILE : undefined })
}

function addPart() {
  if (parts.value.length >= 16) return
  const next: DirectorModelPart = {
    name: `部件 ${parts.value.length + 1}`,
    shape: 'box',
    position: [0, 0.5, 0.3],
    size: [0.24, 0.24, 0.24],
    rotation: [0, 0, 0],
    color: part.value?.color ?? '#d7e7ff',
  }
  store.updateObjectShape(props.object.id, { modelParts: [...parts.value, next] })
  partIndex.value = parts.value.length - 1
}

function removePart() {
  if (parts.value.length <= 1) return
  store.updateObjectShape(props.object.id, { modelParts: parts.value.filter((_, index) => index !== activeIndex.value) })
  partIndex.value = activeIndex.value
}

function axesFor(key: 'position' | 'size' | 'rotation', label: string, min: number, max: number, step: string) {
  const values = part.value?.[key]
  if (!values) return []
  return (['X', 'Y', 'Z'] as const).map((axis, index) => ({
    axis,
    ariaLabel: `部件${label} ${axis}`,
    value: values[index],
    min: String(min), max: String(max), step,
    onChange: (raw: string) => {
      const value = numberInRange(raw, min, max)
      const current = part.value?.[key]
      if (value === undefined || !current) return
      const next: [number, number, number] = [...current]
      next[index] = value
      updatePart({ [key]: next })
    },
  }))
}

function updateProfile(index: number, axis: 0 | 1, raw: string) {
  const profile = part.value?.profile
  if (!profile) return
  const min = axis === 0 ? 0 : profile[index - 1]?.[1] ?? 0
  const max = axis === 0 ? 0.5 : profile[index + 1]?.[1] ?? 1
  const value = numberInRange(raw, min, max)
  if (value === undefined) return
  const next = profile.map(([radius, height], row): [number, number] => {
    if (row !== index) return [radius, height]
    return axis === 0 ? [value, height] : [radius, value]
  })
  updatePart({ profile: next })
}
</script>

<template>
  <div class="director-model-shape">
    <div class="director-shape-actions">
      <button type="button" :disabled="object.locked" @click="emit('shapeFromImage', object)">
        <ScanLine :size="15" aria-hidden="true" /> AI 参考图塑形
      </button>
      <button type="button" :disabled="!object.visible" @click="emit('focusModel', object.id)">
        <Focus :size="15" aria-hidden="true" /> 聚焦
      </button>
    </div>
    <p v-if="object.locked" class="section-note">解锁模型后可编辑造型。</p>
    <template v-else>
      <InspectorSection v-if="object.kind === 'character'" title="人物外观">
        <button v-if="!look" type="button" class="director-shape-button" @click="enableCharacterLook">
          使用可调人物素体
        </button>
        <template v-else>
          <label class="inspector-field">
            <span class="inspector-field-label">素体</span>
            <select class="inspector-text-input" :value="object.bodyType ?? 'mannequin'"
              @change="store.updateObjectShape(object.id, { bodyType: ($event.target as HTMLSelectElement).value as CharacterBodyType })">
              <option v-for="option in BODY_TYPE_OPTIONS" :key="option.bodyType" :value="option.bodyType">{{ option.label }}</option>
            </select>
          </label>
          <InspectorRangeNumberField
            v-for="(label, key) in CHARACTER_PROPORTIONS" :key="key"
            :label="label" :number-aria-label="label" :range-aria-label="`${label}滑杆`"
            :value="look[key]" :min="0.65" :max="1.45" :step="0.01"
            :on-value-change="(value) => updateProportion(key, value)"
          />
          <label class="inspector-field">
            <span class="inspector-field-label">发型</span>
            <select class="inspector-text-input" :value="look.hair"
              @change="updateLook({ hair: ($event.target as HTMLSelectElement).value as DirectorHairStyle })">
              <option v-for="(label, key) in HAIR_STYLES" :key="key" :value="key">{{ label }}</option>
            </select>
          </label>
          <InspectorColorField
            v-for="(label, key) in CHARACTER_LOOK_COLORS" :key="key"
            :label="label" :color-aria-label="label" :hex-aria-label="`${label} HEX`" :value="look[key]"
            :on-color-change="(value) => updateLookColor(key, value)" :on-hex-change="(value) => updateLookColor(key, value)"
          />
        </template>
      </InspectorSection>

      <InspectorSection v-if="part" title="模型部件">
        <label class="inspector-field">
          <span class="inspector-field-label">编辑部件</span>
          <select class="inspector-text-input" :value="activeIndex" @change="partIndex = Number(($event.target as HTMLSelectElement).value)">
            <option v-for="(item, index) in parts" :key="index" :value="index">{{ item.name }}</option>
          </select>
        </label>
        <InspectorTextField label="名称" ariaLabel="部件名称" :value="part.name" @change="value => updatePart({ name: value })" />
        <label class="inspector-field">
          <span class="inspector-field-label">形状</span>
          <select class="inspector-text-input" :value="part.shape" @change="changePartShape(($event.target as HTMLSelectElement).value as DirectorModelPart['shape'])">
            <option v-for="(label, shape) in MODEL_PART_LABELS" :key="shape" :value="shape">{{ label }}</option>
          </select>
        </label>
        <InspectorAxisGroup label="相对位置" :axes="axesFor('position', '位置', -2, 2, '0.01')" />
        <InspectorAxisGroup label="尺寸比例" :axes="axesFor('size', '尺寸', 0.01, 2, '0.01')" />
        <InspectorAxisGroup label="旋转（度）" :axes="axesFor('rotation', '旋转', -360, 360, '1')" />
        <InspectorColorField
          label="部件颜色" color-aria-label="部件颜色" hex-aria-label="部件颜色 HEX" :value="part.color"
          :on-color-change="value => updatePart({ color: value })" :on-hex-change="value => updatePart({ color: value })"
        />
        <details v-if="part.shape === 'lathe' && part.profile" class="director-shape-profile">
          <summary>轮廓截面</summary>
          <div v-for="(point, index) in part.profile" :key="index" class="director-shape-profile-row">
            <label>
              半径
              <input class="inspector-text-input" :aria-label="`截面 ${index + 1} 半径`" type="number" min="0" max="0.5" step="0.01"
                :value="point[0]" @change="updateProfile(index, 0, ($event.target as HTMLInputElement).value)" />
            </label>
            <label>
              高度
              <input class="inspector-text-input" :aria-label="`截面 ${index + 1} 高度`" type="number" min="0" max="1" step="0.01"
                :value="point[1]" @change="updateProfile(index, 1, ($event.target as HTMLInputElement).value)" />
            </label>
          </div>
        </details>
        <div class="director-shape-actions">
          <button type="button" :disabled="parts.length >= 16" @click="addPart">添加部件</button>
          <button type="button" :disabled="parts.length <= 1" @click="removePart">删除部件</button>
        </div>
      </InspectorSection>

      <InspectorSection title="整体变形">
        <InspectorRangeNumberField
          v-for="control in SCULPT_CONTROLS" :key="control.key"
          :label="control.label" :number-aria-label="control.label" :range-aria-label="`${control.label}滑杆`"
          :value="object.sculpt?.[control.key] ?? 0" :min="control.min" :max="control.max" :step="control.step"
          :on-value-change="(value) => updateSculpt(control.key, value, control.min, control.max)"
        />
        <button type="button" class="director-shape-button" :disabled="!hasSculpt" @click="store.updateObjectShape(object.id, { sculpt: undefined })">
          重置变形
        </button>
      </InspectorSection>
      <button v-if="isImported && (part || look)" type="button" class="director-shape-button"
        @click="store.updateObjectShape(object.id, { modelParts: undefined, modelSize: undefined, characterLook: undefined, sculpt: undefined })">
        恢复导入模型
      </button>
    </template>
  </div>
</template>
