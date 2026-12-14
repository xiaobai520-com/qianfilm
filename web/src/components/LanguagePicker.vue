<script setup lang="ts">
import { ref } from 'vue'
import { languages, locale, setLocale, t } from '@/i18n'

const selected = ref<'zh-CN' | 'en'>(locale())

async function onChange(e: Event) {
  const value = (e.target as HTMLSelectElement).value as 'zh-CN' | 'en'
  await setLocale(value)
  selected.value = value
}
</script>

<template>
  <label class="ui-language">
    {{ t('界面语言') }}
    <select data-ui-locale :value="selected" :aria-label="t('界面语言')" @change="onChange">
      <option v-for="[code, label] in languages" :key="code" :value="code">{{ label }}</option>
    </select>
  </label>
</template>

<style scoped>
.ui-language {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--q-text-muted, #666);
}
.ui-language select {
  padding: 4px 8px;
  border: 1px solid var(--q-border, #ddd);
  border-radius: 6px;
  background: var(--q-surface, #fff);
  color: var(--q-text, #222);
  font-size: 13px;
}
</style>
