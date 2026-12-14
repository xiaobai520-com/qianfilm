/**
 * 自定义连线。
 *
 * 视觉目标：极细的贝塞尔曲线，只有选中/悬停时变亮变粗。默认 1.25px、中灰，
 * 因为画布上通常有几十条线，每条都强调一遍会把节点淹掉。
 *
 * 三个和默认 BezierEdge 不同的地方：
 *
 * 1. **中点有编号**。合成节点按连线顺序拼片子，用户必须能看出「哪条是第一段」。
 *    编号直接画在 `label` 上，由 adapter 从后端 edges 顺序算出来。
 * 2. **中点可点出断开按钮**。默认的断开方式是「选中边按 Delete」，
 *    但用户第一反应是去点那条线 —— 点了没反应会被当成「连线不能删」。
 *    这里把点击交给画布（`@edgeClick`），由画布 teleport 一个圆形按钮。
 * 3. **`interactionWidth` 放大到 20**。1px 的线用鼠标根本点不中，
 *    视觉细不等于命中区也细。
 */
<script setup lang="ts">
import { computed } from 'vue'
import { BezierEdge, EdgeLabelRenderer, type EdgeProps } from '@vue-flow/core'

const props = defineProps<EdgeProps>()

const data = computed(() => (props.data ?? {}) as { order?: number; merge?: boolean })
</script>

<template>
  <BezierEdge
    :id="id"
    :source-x="sourceX"
    :source-y="sourceY"
    :target-x="targetX"
    :target-y="targetY"
    :source-position="sourcePosition"
    :target-position="targetPosition"
    :marker-end="markerEnd"
    :interaction-width="20"
    :style="style"
  />
  <EdgeLabelRenderer v-if="data.merge && data.order">
    <div
      class="cn-edge-order nodrag nopan"
      :style="{
        position: 'absolute',
        transform: `translate(-50%, -50%) translate(${(sourceX + targetX) / 2}px, ${(sourceY + targetY) / 2}px)`,
      }"
    >
      {{ data.order }}
    </div>
  </EdgeLabelRenderer>
</template>

<style scoped>
.cn-edge-order {
  display: grid;
  place-items: center;
  width: 16px;
  height: 16px;
  border-radius: 50%;
  background: var(--cn-pill);
  box-shadow: var(--cn-shadow-sm);
  color: var(--cn-muted);
  font-size: 9.5px;
  font-variant-numeric: tabular-nums;
  pointer-events: none;
  backdrop-filter: blur(8px);
}
</style>
