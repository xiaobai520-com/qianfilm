<script setup lang="ts">
/**
 * 明/暗主题切换按钮（导航栏右侧，与「任务中心」图标同一排）。
 *
 * 直接复用原项目的 `.nav-icon` 尺寸与 hover 反馈，不引入新的视觉语言；
 * 图标在太阳/月亮之间切换，表示「点一下会变成什么」而不是「当前是什么」
 * （后者更符合工具类按钮的惯例：图标的动作语义 > 状态语义）。
 *
 * 点击时把按钮圆心的视口坐标交给 toggleThemeFrom：
 * 新主题以这个点为圆心向四周扩散（见 composables/theme.ts）。
 *
 * 样式写在 styles/theme-ripple.css 与 styles/theme-light.css。
 */
import { computed } from 'vue'
import { resolvedTheme, toggleThemeFrom } from '@/composables/theme'
import { t } from '@/i18n'

const isLight = computed(() => resolvedTheme() === 'light')

const label = computed(() => (isLight.value ? t('切换到暗色') : t('切换到亮色')))

/** 圆心必须取按钮本身，取鼠标位置会让扩散中心随点击偏移、看着不「跟手」 */
function onToggle(e: MouseEvent) {
  const btn = e.currentTarget as HTMLElement | null
  if (!btn) {
    toggleThemeFrom()
    return
  }
  const r = btn.getBoundingClientRect()
  toggleThemeFrom({ x: r.left + r.width / 2, y: r.top + r.height / 2 })
}
</script>

<template>
  <button
    class="nav-icon nav-theme"
    type="button"
    :aria-label="label"
    :title="label"
    :aria-pressed="isLight"
    @click="onToggle"
  >
    <!-- 月亮：当前暗色，点击变亮 -->
    <svg v-if="!isLight" class="icon" viewBox="0 0 24 24" aria-hidden="true">
      <path
        d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z"
        fill="none"
        stroke="currentColor"
        stroke-width="1.6"
        stroke-linejoin="round"
      />
    </svg>
    <!-- 太阳：当前亮色，点击变暗 -->
    <svg v-else class="icon" viewBox="0 0 24 24" aria-hidden="true">
      <circle cx="12" cy="12" r="4" fill="none" stroke="currentColor" stroke-width="1.6" />
      <path
        d="M12 2.6v2.2M12 19.2v2.2M2.6 12h2.2M19.2 12h2.2M5.3 5.3l1.6 1.6M17.1 17.1l1.6 1.6M18.7 5.3l-1.6 1.6M6.9 17.1l-1.6 1.6"
        fill="none"
        stroke="currentColor"
        stroke-width="1.6"
        stroke-linecap="round"
      />
    </svg>
  </button>
</template>
