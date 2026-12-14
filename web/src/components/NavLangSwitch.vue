<script setup lang="ts">
/**
 * 界面语言切换（导航栏与账号弹层共用）。
 *
 * 只有中/英两档，用分段控件比原生 select 更紧凑，也不会出现浏览器默认下拉框；
 * 视觉样式在 styles/overrides.css 的 `.tago-nav .nav-lang`。
 */
import { locale, setLocale, t } from '@/i18n'
import { uiLanguages } from '@/utils/format'

function switchLocale(code: string) {
  if (locale() === code) return
  void setLocale(code)
}
</script>

<template>
  <div class="nav-lang" role="group" :aria-label="t('界面语言')">
    <button
      v-for="[code, label] in uiLanguages"
      :key="code"
      type="button"
      :class="{ active: locale() === code }"
      :aria-pressed="locale() === code"
      :aria-label="label"
      :title="label"
      @click="switchLocale(code)"
    >
      {{ code === 'en' ? 'EN' : '中' }}
    </button>
  </div>
</template>
