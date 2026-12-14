<script setup lang="ts">
import { computed } from 'vue'
import { BaseEdge, getBezierPath, type EdgeProps } from '@vue-flow/core'

const props = defineProps<EdgeProps>()

const fromSelection = computed(() => props.sourceNode.selected)
const toSelection = computed(() => props.targetNode.selected)
const active = computed(() => props.selected || fromSelection.value || toSelection.value)

const flowPath = computed(() =>
  getBezierPath({
    sourceX: props.sourceX,
    sourceY: props.sourceY,
    sourcePosition: props.sourcePosition,
    targetX: props.targetX,
    targetY: props.targetY,
    targetPosition: props.targetPosition,
    curvature: props.curvature,
  })[0],
)
</script>

<template>
  <g
    class="qi-edge"
    :class="{ 'is-active': active, 'is-incoming': toSelection && !fromSelection, 'is-outgoing': fromSelection }"
  >
    <BaseEdge
      :id="id"
      :path="flowPath"
      :marker-start="markerStart"
      :marker-end="markerEnd"
      :interaction-width="20"
      :style="style"
    />
    <!-- 动画沿同一条路径从源端口流向目标端口，透明命中区仍由 BaseEdge 提供。 -->
    <template v-if="active">
      <path class="qi-edge-flow qi-edge-flow-tail" :d="flowPath" pathLength="100" fill="none" />
      <path class="qi-edge-flow qi-edge-flow-head" :d="flowPath" pathLength="100" fill="none" />
    </template>
  </g>
</template>
