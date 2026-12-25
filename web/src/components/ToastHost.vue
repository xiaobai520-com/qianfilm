// 对应原项目 app.js 的 toast()。
// 原实现把 .toast 直接塞进 #toast，这里用 Teleport 放到 body 末尾，
// 位置与层级和原来一致（样式仍然全部来自 original/style.css 的 .toast 规则）。
<script setup lang="ts">
import { toasts } from '@/composables/toast'

defineProps<{ withinDialog?: boolean }>()
</script>

<template>
  <Teleport to="body" :disabled="withinDialog">
    <div :id="withinDialog ? undefined : 'toast'" role="status" aria-live="polite">
      <div v-for="t in toasts" :key="t.id" class="toast" :class="{ error: t.error }">
        {{ t.message }}
      </div>
    </div>
  </Teleport>
</template>
