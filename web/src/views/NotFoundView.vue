<script setup lang="ts">
/** 404 页，复用原项目的 .empty 空态块，不新增视觉规则 */
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import AppIcon from '@/components/AppIcon.vue'
import { t } from '@/i18n'

const route = useRoute()
const path = computed(() => route.fullPath)
</script>

<template>
  <div class="page" style="padding: 80px 40px">
    <div class="empty">
      <AppIcon name="info" />
      <h3>{{ t('页面不存在') }}</h3>
      <p>没有找到 {{ path }}</p>
      <RouterLink class="btn" to="/home">{{ t('回到工作台') }}</RouterLink>
    </div>
  </div>
</template>
