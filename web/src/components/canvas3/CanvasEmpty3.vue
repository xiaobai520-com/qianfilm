<!--
  空画布提示 —— 1:1 对齐参考项目 panels/canvas/components/canvasEmpty.vue。

  参考项目这一块的结构（尺寸全部照抄，改了就不是那个观感了）：
    .canvasEmpty  绝对铺满、z-index 4、flex 纵列居中、gap 32px、pointer-events:none
    .emptyHint    icon-click 24px + 「双击画布 自由生成节点」
                  14px / font-weight 500 / 二级文字色
    .emptyActions flex-wrap 居中、gap 8px
    .emptyAction  **200×56**、横向 flex、gap 16、圆角 16px、
                  1px 极淡描边、浅填充底、font-weight 600、左对齐
                  .actionIcon  flex:0 0 40px、高 40、圆角 12、更深的浅填充底

  只有三项：图片生成 / 视频生成 / 音频生成（参考项目就这三个）。
  本项目也是这三个生成节点，一一对应。
-->
<template>
  <div v-if="visible" class="canvasEmpty" @dblclick.self="emit('dblclick')">
    <p class="emptyHint">
      <CnIcon name="click" :size="24" />
      <span>{{ t('双击画布 自由生成节点') }}</span>
    </p>

    <div class="emptyActions">
      <button
        v-for="action in actions"
        :key="action.type"
        type="button"
        class="emptyAction cn-glass"
        :disabled="disabled"
        @click="emit('create', action.type)"
      >
        <span class="actionIcon">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path
              :d="action.icon"
              fill="none"
              stroke="currentColor"
              stroke-width="1.6"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
        </span>
        <span class="actionText">{{ t(action.label) }}</span>
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import CnIcon from './CnIcon.vue'
import { NODE_DEFS, iconOf, type NodeType } from '@/canvas3/nodes'
import { t } from '@/i18n'

const props = defineProps<{ visible: boolean; disabled?: boolean }>()
const emit = defineEmits<{ create: [type: NodeType]; dblclick: [] }>()

/** 参考项目的三项，顺序也一致：图片 → 视频 → 音频。 */
const actions = computed(() =>
  (['remote-imageGenerationNode', 'remote-videoGenerationNode', 'remote-audioGenerationNode'] as NodeType[])
    .filter((type) => NODE_DEFS[type])
    .map((type) => ({ type, label: NODE_DEFS[type].label, icon: iconOf(type) })),
)
</script>

<style scoped>
.canvasEmpty {
  position: absolute;
  inset: 0;
  z-index: 4;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 32px;
  pointer-events: none;
}

.emptyHint {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  color: var(--cn-muted);
  font-size: 14px;
  font-weight: 500;
}

.emptyActions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 8px;
  max-width: calc(100% - 32px);
  pointer-events: auto;
}

.emptyAction {
  --cn-glass-radius: 18px;
  display: flex;
  flex-direction: row;
  align-items: center;
  gap: 16px;
  width: 200px;
  height: 56px;
  padding: 0 14px;
  font: inherit;
  font-weight: 600;
  text-align: left;
  cursor: pointer;
  transition: border-color 130ms ease, background 130ms ease, transform 130ms ease;
}

.emptyAction:hover:not(:disabled) {
  --cn-glass-fill: .86;
  border-color: color-mix(in srgb, var(--cn-accent) 50%, transparent);
  transform: translateY(-1px);
}

.emptyAction:focus-visible {
  outline: 2px solid var(--cn-accent);
  outline-offset: 2px;
}

.emptyAction:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.actionIcon {
  display: grid;
  flex: 0 0 40px;
  place-items: center;
  height: 40px;
  border-radius: 12px;
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
  color: var(--cn-text);
}

.actionIcon svg {
  width: 20px;
  height: 20px;
}

.actionText {
  font-size: 14px;
}
</style>
