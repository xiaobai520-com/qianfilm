<template>
  <div v-loading="loading" class="admin-page p-4">
    <header class="mb-4 flex flex-wrap items-center justify-between gap-2">
      <h2 class="text-lg font-semibold">画布功能与限制</h2>
      <RouterLink class="text-sm underline" :to="{ path: '/admin-finance/pay', query: { workspace: 'canvas' } }">配置套餐的画布权限与并发</RouterLink>
    </header>
    <ElCard shadow="never" class="mb-4">
      <template #header>生图工具默认模型</template>
      <ElForm label-position="top" :disabled="loading || savingTools || revision === undefined" @submit.prevent="saveTools">
        <div class="setting-fields">
          <ElFormItem v-for="field in imageFields" :key="field.key" :label="field.label">
            <ElSelect v-model="imageTools[field.key]" filterable clearable placeholder="跟随画布的默认图片模型">
              <ElOption v-for="name in imageModels" :key="name" :label="name" :value="name" />
            </ElSelect>
          </ElFormItem>
        </div>
        <p class="mb-3 text-xs text-gray-500">可从已启用且支持参考图的图片模型中选择。</p>
        <ElButton native-type="submit" type="primary" :loading="savingTools">保存默认模型</ElButton>
      </ElForm>
    </ElCard>
    <ElCard shadow="never">
      <template #header>输入字数限制</template>
      <ElForm v-if="maxChars" label-position="top" :disabled="loading || savingLimits" @submit.prevent="saveLimits">
        <div class="setting-fields">
          <ElFormItem v-for="field in limitFields" :key="field.key" :label="field.label">
            <ElInputNumber v-model="limits[field.key]" :min="0" :max="maxChars" :precision="0" class="w-full" />
          </ElFormItem>
        </div>
        <p class="mb-3 text-xs text-gray-500">填 0 沿用系统上限；只统计输入框里的文字。</p>
        <ElButton native-type="submit" type="primary" :loading="savingLimits" :disabled="!validLimits">保存字数限制</ElButton>
      </ElForm>
      <p v-else-if="!loading" class="text-sm text-gray-500">服务端未返回画布字数限制配置。</p>
    </ElCard>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf, { type CanvasPromptLimits } from '@/api/qianfilm'

  defineOptions({ name: 'AdminCanvasLimits' })
  const imageFields = [
    { key: 'canvasElementEditModel', label: '元素编辑' },
    { key: 'canvasAngleImageModel', label: '多角度' }
  ] as const
  const limitFields = [
    { key: 'video', label: '视频生成（字）' }, { key: 'image', label: '图片生成（字）' },
    { key: 'audio', label: '音频生成（字）' }, { key: 'text', label: '文本（字）' }
  ] as const
  const imageTools = reactive({ canvasElementEditModel: '', canvasAngleImageModel: '' })
  const imageModels = ref<string[]>([])
  const revision = ref<number>()
  const limits = reactive<CanvasPromptLimits>({ video: 0, image: 0, audio: 0, text: 0 })
  const maxChars = ref(0)
  const loading = ref(false)
  const savingLimits = ref(false)
  const savingTools = ref(false)
  const validLimits = computed(() => maxChars.value > 0 && limitFields.every(({ key }) =>
    Number.isInteger(limits[key]) && limits[key] >= 0 && limits[key] <= maxChars.value))

  async function loadImageTools() {
    const { data } = await qf.providers()
    const image = data.view?.data?.image
    if (!image || !Number.isInteger(data.view?.revision) || data.view.revision < 1) throw new Error('无法读取当前模型配置')
    for (const { key } of imageFields) imageTools[key] = image[key] || ''
    const models = Array.isArray(image.models) ? image.models : []
    imageModels.value = [...new Set<string>([image.model, ...models, ...Object.values(imageTools)].filter(Boolean))]
    revision.value = data.view.revision
  }

  async function load() {
    loading.value = true
    const results = await Promise.allSettled([
      loadImageTools(),
      qf.features().then(({ data }) => {
        maxChars.value = Number(data.canvasPromptMaxChars) || 0
        for (const { key } of limitFields) limits[key] = data.features?.canvasPromptLimits?.[key] ?? 0
      })
    ])
    loading.value = false
    for (const result of results) {
      if (result.status === 'rejected') ElMessage.error(result.reason instanceof Error ? result.reason.message : '加载配置失败')
    }
  }

  async function saveTools() {
    if (revision.value === undefined || loading.value || savingTools.value) return
    savingTools.value = true
    try {
      const { data } = await qf.providersSave({ image: { ...imageTools } }, revision.value)
      if (data?.revision !== revision.value + 1 || data?.view?.revision !== data.revision) throw new Error('未收到配置保存确认，请刷新核对')
      revision.value = data.revision
      ElMessage.success('画布生图工具默认模型已保存')
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '保存默认模型失败')
    } finally { savingTools.value = false }
  }

  async function saveLimits() {
    if (!validLimits.value || loading.value || savingLimits.value) return
    savingLimits.value = true
    try {
      const { data } = await qf.featuresSave({ canvasPromptLimits: { ...limits } })
      const saved = data.features?.canvasPromptLimits
      if (!saved) throw new Error('未收到字数限制的保存结果')
      for (const { key } of limitFields) limits[key] = saved[key] ?? 0
      ElMessage.success('画布字数限制已保存')
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '保存字数限制失败')
    } finally { savingLimits.value = false }
  }

  onMounted(load)
</script>

<style scoped>
  .setting-fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr)); gap: 8px 14px; }
  .setting-fields :deep(.el-select) { width: 100%; }
</style>
