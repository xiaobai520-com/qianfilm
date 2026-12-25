<template>
  <ElCard shadow="never" class="mb-4">
    <template #header>
      <div class="platform-heading">
        <strong>{{ capability }}平台</strong>
        <div>
          <ElButton text size="small" :aria-expanded="showDirect" @click="showDirect = !showDirect">{{ showDirect ? '收起直连' : '可选直连' }}</ElButton>
          <ElButton type="primary" size="small" :loading="saving" :disabled="loading" @click="emit('save')">保存配置</ElButton>
        </div>
      </div>
    </template>
    <p class="platform-note mb-3">多个平台可以同时开启。选中的模型只走绑定的平台，关闭开关后该平台不再接收新的{{ capability }}任务。设置保存在数据库。</p>
    <div class="platform-grid">
      <section v-for="platform in visiblePlatforms" :key="platform.id" class="platform-card">
        <div class="platform-heading mb-2">
          <strong>{{ platform.label }}</strong>
          <ElSwitch v-model="settings[platform.id].enabled" :aria-label="`${platform.label}${capability}开关`" :disabled="loading || saving" />
        </div>
        <ElTag :type="settings[platform.id].enabled ? (ready(platform.id) ? 'success' : 'warning') : 'info'" size="small">
          {{ settings[platform.id].enabled ? (ready(platform.id) ? '已开启' : '已开启 · 待补齐连接') : '已关闭' }}
        </ElTag>
        <p v-if="platform.id === 'beatapi'" class="platform-note mt-3">使用本页顶部的 BeatAPI 共用密钥。</p>
        <template v-else>
          <label class="platform-field mt-3">
            接口地址
            <ElInput v-model.trim="settings[platform.id].base" :aria-label="`${platform.label}接口地址`" :disabled="loading || saving" placeholder="https://…" />
          </label>
          <label class="platform-field mt-2">
            API 密钥
            <ElInput v-model.trim="settings[platform.id].key" :aria-label="`${platform.label} API 密钥`" :disabled="loading || saving" type="password" autocomplete="off"
              :placeholder="settings[platform.id].keySet ? '已配置，留空保留' : '填写该平台的密钥'" />
          </label>
        </template>
        <ElButton v-if="canLoadCatalog" size="small" class="mt-3" :loading="catalogLoading === platform.id"
          :disabled="!ready(platform.id) || saving || loading || !!catalogLoading" @click="emit('catalog', platform.id)">拉取模型</ElButton>
      </section>
    </div>
  </ElCard>
</template>

<script setup lang="ts">
  const props = withDefaults(defineProps<{
    platforms: ReadonlyArray<{ id: string; label: string; direct?: boolean }>
    settings: Record<string, { enabled: boolean; base: string; key: string; keySet: boolean }>
    ready: (id: string) => boolean
    saving: boolean
    loading: boolean
    capability?: string
    canLoadCatalog?: boolean
    catalogLoading?: string
  }>(), { capability: '视频' })
  const emit = defineEmits<{ save: []; catalog: [id: string] }>()
  const showDirect = ref(false)
  const visiblePlatforms = computed(() => props.platforms.filter((platform) => !platform.direct || showDirect.value))
</script>

<style scoped>
  .platform-heading { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; justify-content: space-between; }
  .platform-note { color: var(--el-text-color-secondary); font-size: 12px; }
  .platform-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 215px), 1fr)); gap: 10px; }
  .platform-card { min-width: 0; padding: 12px; border: 1px solid var(--el-border-color-lighter); border-radius: 8px; }
  .platform-field { display: grid; gap: 4px; font-size: 12px; }
</style>
