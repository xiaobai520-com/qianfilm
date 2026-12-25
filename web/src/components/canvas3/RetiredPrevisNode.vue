<script setup lang="ts">
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { t } from '@/i18n'
import NodeSkeleton from './NodeSkeleton.vue'

const props = defineProps<NodeProps<FlowNodeData>>()
</script>

<template>
  <NodeSkeleton v-bind="props">
    <p class="retired-previs">{{ t('旧白模预演已停用，请使用画布中的「3D 导演台」。') }}</p>
  </NodeSkeleton>
</template>

<style scoped>
.retired-previs { margin: 0; padding: 12px; overflow-wrap: anywhere; }
</style>
