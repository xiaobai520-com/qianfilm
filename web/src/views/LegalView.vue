<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import http from '@/api/http'
import { useAuthStore } from '@/stores/auth'
import { t } from '@/i18n'

const props = defineProps<{ slug: 'user-agreement' | 'privacy-agreement' }>()
const auth = useAuthStore()
const label = computed(() => t(props.slug === 'privacy-agreement' ? '隐私协议' : '用户协议'))
const doc = ref<{ title: string; content: string; updatedAt?: string }>()
const error = ref('')
const retry = ref(0)

watch([() => props.slug, retry], async ([slug], _, onCleanup) => {
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  doc.value = undefined
  error.value = ''
  try {
    const { data } = await http.get(`/legal/${slug}`, { signal: controller.signal })
    if (!controller.signal.aborted) doc.value = data
  } catch (err) {
    if (!controller.signal.aborted) error.value = err instanceof Error ? err.message : t('协议加载失败')
  }
}, { immediate: true })
</script>

<template>
  <main class="legal-page">
    <header>
      <RouterLink :to="{ name: auth.isLoggedIn ? 'home' : 'login' }" class="btn ghost">{{ t('返回千影') }}</RouterLink>
      <nav :aria-label="t('协议')">
        <RouterLink :to="{ name: 'legal', params: { slug: 'user-agreement' } }">{{ t('用户协议') }}</RouterLink>
        <RouterLink :to="{ name: 'legal', params: { slug: 'privacy-agreement' } }">{{ t('隐私协议') }}</RouterLink>
      </nav>
    </header>
    <article :aria-busy="!doc && !error">
      <h1>{{ doc?.title || label }}</h1>
      <small v-if="doc?.updatedAt">{{ t('更新日期') }} {{ doc.updatedAt.slice(0, 10) }}</small>
      <div v-if="doc" class="legal-content">{{ doc.content }}</div>
      <template v-else-if="error">
        <p role="alert">{{ error }}</p>
        <button type="button" class="btn" @click="retry++">{{ t('重试') }}</button>
      </template>
      <p v-else role="status">{{ t('正在加载…') }}</p>
    </article>
  </main>
</template>

<style scoped>
.legal-page { max-width: 880px; margin: auto; padding: clamp(16px, 4vw, 48px); }
.legal-page header, .legal-page nav { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; }
.legal-page header { justify-content: space-between; margin-bottom: 24px; }
.legal-page nav .router-link-exact-active { text-decoration: underline; text-underline-offset: 4px; }
.legal-page h1 { margin: 0 0 8px; font-size: clamp(24px, 4vw, 36px); }
.legal-content { margin-top: 24px; white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.85; }
</style>
