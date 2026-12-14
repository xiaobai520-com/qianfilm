<script setup lang="ts">
import { computed } from 'vue'
import { useDirectorStore } from '../store/directorStore'
import InspectorPanel from '../ui/InspectorPanel.vue'
import InspectorTextField from '../ui/InspectorTextField.vue'
import InspectorAxisGroup from '../ui/InspectorAxisGroup.vue'
import InspectorRangeNumberField from '../ui/InspectorRangeNumberField.vue'
import InspectorColorField from '../ui/InspectorColorField.vue'

const store = useDirectorStore()
const shapeOpen = defineModel<boolean>('shapeOpen', { required: true })

const prop = computed(() => {
  const selected = store.project.objects.find((item) => item.id === store.selectedObjectId)
  const selectedAsset = selected?.assetRefId
    ? store.project.assets.find((asset) => asset.id === selected.assetRefId)
    : undefined
  if (!selected) return undefined
  if (selected.kind === 'prop') return selected
  if (selectedAsset?.sourceType === 'model') return selected
  return undefined
})

const propColor = computed(() => prop.value?.color ?? '#d7e7ff')

function replaceAxis(tuple: [number, number, number], axis: 0 | 1 | 2, value: number): [number, number, number] {
  return tuple.map((item, index) => (index === axis ? value : item)) as [number, number, number]
}
</script>

<template>
  <InspectorPanel
    v-if="prop" title="模型" ariaLabel="模型右侧属性面板" class-name="prop-inspector"
    :tabs="$slots.shape ? [
      { label: '属性', active: !shapeOpen, onClick: () => (shapeOpen = false) },
      { label: '捏型', active: shapeOpen, onClick: () => (shapeOpen = true) },
    ] : undefined"
  >
    <slot v-if="shapeOpen && $slots.shape" name="shape" />
    <template v-else>
    <InspectorTextField
      label="名称"
      ariaLabel="模型名称"
      :value="prop.name"
      @change="(value: string) => store.updateObjectName(prop!.id, value)"
    />
    <InspectorAxisGroup
      label="位置"
      :axes="[
        { axis: 'X', ariaLabel: '模型位置 X', value: prop.transform.position[0], onChange: (value: string) => store.updateObjectTransform(prop!.id, { position: replaceAxis(prop!.transform.position, 0, Number(value)) }) },
        { axis: 'Y', ariaLabel: '模型位置 Y', value: prop.transform.position[1], onChange: (value: string) => store.updateObjectTransform(prop!.id, { position: replaceAxis(prop!.transform.position, 1, Number(value)) }) },
        { axis: 'Z', ariaLabel: '模型位置 Z', value: prop.transform.position[2], onChange: (value: string) => store.updateObjectTransform(prop!.id, { position: replaceAxis(prop!.transform.position, 2, Number(value)) }) },
      ]"
    />
    <InspectorAxisGroup
      label="旋转"
      :axes="[
        { axis: 'X', ariaLabel: '模型旋转 X', value: prop.transform.rotation[0], onChange: (value: string) => store.updateObjectTransform(prop!.id, { rotation: replaceAxis(prop!.transform.rotation, 0, Number(value)) }) },
        { axis: 'Y', ariaLabel: '模型旋转 Y', value: prop.transform.rotation[1], onChange: (value: string) => store.updateObjectTransform(prop!.id, { rotation: replaceAxis(prop!.transform.rotation, 1, Number(value)) }) },
        { axis: 'Z', ariaLabel: '模型旋转 Z', value: prop.transform.rotation[2], onChange: (value: string) => store.updateObjectTransform(prop!.id, { rotation: replaceAxis(prop!.transform.rotation, 2, Number(value)) }) },
      ]"
    />
    <InspectorAxisGroup
      label="缩放"
      :axes="[
        { axis: 'X', ariaLabel: '模型缩放 X', step: '0.01', value: prop.transform.scale[0], onChange: (value: string) => store.updateObjectTransform(prop!.id, { scale: replaceAxis(prop!.transform.scale, 0, Number(value)) }) },
        { axis: 'Y', ariaLabel: '模型缩放 Y', step: '0.01', value: prop.transform.scale[1], onChange: (value: string) => store.updateObjectTransform(prop!.id, { scale: replaceAxis(prop!.transform.scale, 1, Number(value)) }) },
        { axis: 'Z', ariaLabel: '模型缩放 Z', step: '0.01', value: prop.transform.scale[2], onChange: (value: string) => store.updateObjectTransform(prop!.id, { scale: replaceAxis(prop!.transform.scale, 2, Number(value)) }) },
      ]"
    />
    <InspectorRangeNumberField
      label="统一缩放"
      range-aria-label="模型统一缩放滑杆"
      number-aria-label="模型统一缩放"
      max="3"
      min="0.2"
      step="0.01"
      :value="prop.transform.scale[0]"
      :on-value-change="(value: string) => store.updateUniformScale(prop!.id, Number(value))"
    />
    <InspectorColorField
      v-if="!prop.modelParts?.length"
      label="颜色"
      color-aria-label="模型颜色"
      hex-aria-label="模型颜色 HEX"
      :value="propColor"
      :on-color-change="(value: string) => store.updateObjectColor(prop!.id, value)"
      :on-hex-change="(value: string) => store.updateObjectColor(prop!.id, value)"
    />
    <p v-if="prop.assetRefId && !prop.modelParts?.length" class="section-note">
      导入的模型是静态道具，不支持骨骼姿势。需要能摆动作的角色，请用底部工具栏「添加角色」。
    </p>
    </template>
  </InspectorPanel>
</template>
