<template>
  <div v-loading="loading" class="admin-page p-4">
    <div class="mb-4 flex items-center justify-between">
      <h2 class="text-lg font-semibold">字幕与高清</h2>
      <ElButton :disabled="saving" @click="load">刷新</ElButton>
    </div>
    <ElCard shadow="never">
      <template #header><span class="font-medium">高清化积分</span></template>
      <p class="mb-4 text-sm text-gray-500">按选定画质对每个分段收费。0 表示免费，任务失败或取消后退回积分。</p>
      <ElForm v-if="prices" label-position="top" :disabled="loading || saving" @submit.prevent="save">
        <div class="enhance-price-grid">
          <ElFormItem v-for="resolution in resolutions" :key="resolution" :label="`${resolution}p（积分 / 分段）`">
            <ElInputNumber v-model="prices[resolution]" :min="0" :max="2147483647" :precision="0" class="w-full" />
          </ElFormItem>
        </div>
        <ElButton native-type="submit" type="primary" :loading="saving" :disabled="!valid">保存高清化积分</ElButton>
      </ElForm>
    </ElCard>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf from '@/api/qianfilm'

  defineOptions({ name: 'AdminSubtitles' })
  const resolutions = [720, 1080, 1440, 2160]
  const prices = ref<Record<number, number>>()
  const loading = ref(false)
  const saving = ref(false)
  const valid = computed(() => prices.value && resolutions.every((resolution) => {
    const points = prices.value![resolution]
    return Number.isInteger(points) && points >= 0 && points <= 2147483647
  }))

  async function load() {
    loading.value = true
    try {
      prices.value = (await qf.segmentEnhancePrices()).data.prices
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '读取高清化积分失败')
    } finally {
      loading.value = false
    }
  }

  async function save() {
    if (!valid.value || !prices.value || saving.value || loading.value) return
    saving.value = true
    try {
      prices.value = (await qf.segmentEnhancePricesSave(prices.value)).data.prices
      ElMessage.success('高清化积分已保存')
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '保存高清化积分失败')
    } finally {
      saving.value = false
    }
  }

  onMounted(load)
</script>

<style scoped>
  .enhance-price-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 175px), 1fr)); gap: 0 20px; }
</style>
