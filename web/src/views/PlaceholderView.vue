<script setup lang="ts">import { t } from '@/i18n'

defineProps<{
  title: string
  description?: string
}>()
</script>

<template>
  <section class="placeholder-view">
    <h1>{{ title }}</h1>
    <p class="placeholder-note">
      {{ description || t('该页面正在从原版迁移中，功能尚未接入。') }}
    </p>
  </section>
</template>

<style scoped>
.placeholder-view {
  max-width: 720px;
  margin: 0 auto;
  padding: 48px 24px;
}
.placeholder-view h1 {
  font-size: 22px;
  margin-bottom: 12px;
}
.placeholder-note {
  color: var(--muted, #6b7280);
  font-size: 14px;
}
</style>
