<script setup lang="ts">
/**
 * 客户端下载页（#/download，匿名可访问）。
 *
 * 为什么独立成一页、不挂在 AppLayout 里：
 *   - 下载链接会直接发给外部用户，未登录也得能看；
 *   - 主站导航是与原版 1:1 对齐的，往导航里加「下载」会破坏对齐，
 *     这里用独立 URL 更干净。
 * 数据来自后台「版本管理」里已发布的记录（GET /qianapi/app/latest）。
 */
import { computed, onMounted, ref } from 'vue'
import { getLatestApp, PLATFORM_LABELS, formatBytes, type AppLatestResp, type AppVersion } from '@/api/appDownloads'
import { t } from '@/i18n'

const platforms = ref<string[]>(['android', 'ios', 'windows', 'macos', 'harmony'])
const active = ref('android')
const data = ref<AppLatestResp | null>(null)
const loading = ref(true)
const error = ref('')

const latest = computed<AppVersion | null>(() => data.value?.latest || null)
const history = computed<AppVersion[]>(() => {
  const list = data.value?.versions || []
  // 最新那条在卡片里单独展示，历史列表去掉它
  return list.filter((v) => v.id !== latest.value?.id)
})

async function load(platform: string) {
  loading.value = true
  error.value = ''
  try {
    const res = await getLatestApp(platform)
    data.value = res.data
    if (res.data.platforms?.length) platforms.value = res.data.platforms
  } catch (e: any) {
    error.value = e?.message || t('加载失败')
    data.value = null
  } finally {
    loading.value = false
  }
}

function pick(platform: string) {
  if (platform === active.value) return
  active.value = platform
  void load(platform)
}

onMounted(() => void load(active.value))
</script>

<template>
  <main class="dl-page">
    <header class="dl-header">
      <a class="dl-brand" href="#/home">千影</a>
      <a class="dl-back" href="#/home">{{ t('返回创作工作台') }}</a>
    </header>

    <section class="dl-hero">
      <h1>{{ t('下载千影客户端') }}</h1>
      <p>{{ t('安卓、iOS 与桌面端安装包都在这里，直接下载安装即可。') }}</p>
    </section>

    <nav class="dl-tabs" :aria-label="t('选择平台')">
      <button
        v-for="p in platforms"
        :key="p"
        type="button"
        class="dl-tab"
        :class="{ active: active === p }"
        @click="pick(p)"
      >
        {{ t(PLATFORM_LABELS[p] || p) }}
      </button>
    </nav>

    <p v-if="loading" class="dl-hint">{{ t('正在加载…') }}</p>
    <p v-else-if="error" class="dl-hint error">{{ error }}</p>
    <p v-else-if="!latest" class="dl-hint">
      {{ t('这个平台还没有发布安装包，请换一个平台试试。') }}
    </p>

    <template v-else>
      <section class="dl-card">
        <div class="dl-card-main">
          <div class="dl-version">
            <strong>v{{ latest.version }}</strong>
            <span class="dl-badge" v-if="latest.channel === 'beta'">{{ t('公测版') }}</span>
            <span class="dl-badge force" v-if="latest.forceUpdate">{{ t('强制更新') }}</span>
          </div>
          <p class="dl-meta">
            {{ t('构建号') }} {{ latest.buildNo }}
            <template v-if="latest.fileBytes"> · {{ formatBytes(latest.fileBytes) }}</template>
            · {{ latest.createdAt }}
          </p>
          <a class="dl-btn" :href="latest.downloadUrl" rel="noopener">{{ t('立即下载') }}</a>
        </div>
        <div class="dl-changelog" v-if="latest.changelog">
          <h2>{{ t('更新说明') }}</h2>
          <pre>{{ latest.changelog }}</pre>
        </div>
      </section>

      <section class="dl-history" v-if="history.length">
        <h2>{{ t('历史版本') }}</h2>
        <ul>
          <li v-for="v in history" :key="v.id">
            <span class="dl-h-ver">v{{ v.version }}</span>
            <span class="dl-h-meta">
              {{ v.createdAt }}
              <template v-if="v.fileBytes"> · {{ formatBytes(v.fileBytes) }}</template>
            </span>
            <a :href="v.downloadUrl" rel="noopener">{{ t('下载') }}</a>
          </li>
        </ul>
      </section>
    </template>

    <footer class="dl-foot">{{ t('安装时如提示「未知来源」，请在系统设置中允许后重试。') }}</footer>
  </main>
</template>

<style scoped>
.dl-page {
  min-height: 100vh;
  padding: 0 24px 64px;
  background: #f7f7f8;
  color: #1b1b1f;
  font: 14px/1.6 system-ui, -apple-system, 'Segoe UI', 'Microsoft YaHei', sans-serif;
}
.dl-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  max-width: 860px;
  margin: 0 auto;
  padding: 20px 0;
}
.dl-brand {
  font-size: 18px;
  font-weight: 700;
  color: #e0372d;
  text-decoration: none;
}
.dl-back {
  color: #5b5b66;
  text-decoration: none;
  font-size: 13px;
}
.dl-back:hover {
  color: #e0372d;
}
.dl-hero {
  max-width: 860px;
  margin: 12px auto 24px;
}
.dl-hero h1 {
  margin: 0 0 8px;
  font-size: 26px;
}
.dl-hero p {
  margin: 0;
  color: #5b5b66;
}
.dl-tabs {
  display: flex;
  gap: 8px;
  max-width: 860px;
  margin: 0 auto 18px;
  flex-wrap: wrap;
}
.dl-tab {
  padding: 8px 18px;
  border-radius: 999px;
  border: 1px solid #dcdfe6;
  background: #fff;
  color: #5b5b66;
  font: inherit;
  cursor: pointer;
}
.dl-tab.active {
  border-color: #e0372d;
  background: #e0372d;
  color: #fff;
}
.dl-hint {
  max-width: 860px;
  margin: 24px auto;
  color: #8b8b95;
}
.dl-hint.error {
  color: #e0372d;
}
.dl-card {
  display: grid;
  gap: 20px;
  max-width: 860px;
  margin: 0 auto 20px;
  padding: 24px;
  border-radius: 14px;
  background: #fff;
  box-shadow: 0 2px 12px rgba(24, 26, 32, 0.06);
}
.dl-version {
  display: flex;
  align-items: center;
  gap: 10px;
}
.dl-version strong {
  font-size: 28px;
  letter-spacing: 0.5px;
}
.dl-badge {
  padding: 2px 8px;
  border-radius: 6px;
  background: #f1f2f5;
  color: #5b5b66;
  font-size: 12px;
}
.dl-badge.force {
  background: #fdecea;
  color: #e0372d;
}
.dl-meta {
  margin: 6px 0 16px;
  color: #8b8b95;
  font-size: 13px;
}
.dl-btn {
  display: inline-block;
  padding: 12px 34px;
  border-radius: 10px;
  background: #e0372d;
  color: #fff;
  font-weight: 600;
  text-decoration: none;
}
.dl-btn:hover {
  background: #c92f26;
}
.dl-changelog h2,
.dl-history h2 {
  margin: 0 0 8px;
  font-size: 15px;
}
.dl-changelog pre {
  margin: 0;
  padding: 14px;
  border-radius: 10px;
  background: #f7f7f8;
  color: #3a3a42;
  font: inherit;
  white-space: pre-wrap;
  word-break: break-word;
}
.dl-history {
  max-width: 860px;
  margin: 0 auto;
  padding: 20px 24px;
  border-radius: 14px;
  background: #fff;
  box-shadow: 0 2px 12px rgba(24, 26, 32, 0.06);
}
.dl-history ul {
  list-style: none;
  margin: 0;
  padding: 0;
}
.dl-history li {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 10px 0;
  border-top: 1px solid #f1f2f5;
}
.dl-history li:first-child {
  border-top: 0;
}
.dl-h-ver {
  font-weight: 600;
  min-width: 90px;
}
.dl-h-meta {
  flex: 1;
  color: #8b8b95;
  font-size: 13px;
}
.dl-history a {
  color: #e0372d;
  text-decoration: none;
  font-size: 13px;
}
.dl-foot {
  max-width: 860px;
  margin: 28px auto 0;
  color: #a5a5ad;
  font-size: 12px;
  text-align: center;
}
</style>
