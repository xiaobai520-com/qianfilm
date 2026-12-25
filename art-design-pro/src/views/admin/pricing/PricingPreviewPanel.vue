<template>
  <section class="pricing-preview" aria-label="生效预览">
    <div class="preview-heading">
      <h4 class="text-sm font-semibold">套餐生效预览</h4>
      <RouterLink class="text-xs underline" :to="{ path: '/admin-finance/pay', query: { plan, workspace } }">
        配置该套餐的权限和并发
      </RouterLink>
    </div>
    <div class="preview-fields">
      <label>套餐
        <ElSelect v-model="plan" :loading="loadingPlans">
          <ElOption v-for="item in plans" :key="item.key" :value="item.key" :label="item.name" />
        </ElSelect>
      </label>
      <label>试算模型
        <ElSelect v-model="model" clearable filterable :placeholder="preview?.defaultModel || '套餐有效默认模型'">
          <ElOption v-for="item in preview?.models || []" :key="item.model" :value="item.model" :label="item.model">
            {{ item.model }}<small v-if="item.reason" class="ml-2 text-gray-500">{{ item.reason }}</small>
          </ElOption>
        </ElSelect>
      </label>
      <template v-if="feature.modelKind === 'video'">
        <label>清晰度
          <ElSelect v-model="resolution" clearable :placeholder="preview?.resolution || '默认清晰度'">
            <ElOption v-for="value in resolutions" :key="value" :value="value" :label="value" />
          </ElSelect>
        </label>
        <label>生成时长（秒）
          <ElInputNumber v-model="seconds" :min="1" :max="600" :precision="0" />
        </label>
      </template>
    </div>
    <p v-if="planError" class="mt-2 text-xs text-orange-600">{{ planError }}</p>
    <div class="preview-result" aria-live="polite">
      <span v-if="loading">正在核对…</span>
      <ElTag v-else-if="error || preview?.reason" type="warning" effect="plain">{{ error || preview?.reason }}</ElTag>
      <template v-else-if="preview?.rule">
        <strong>{{ preview.credits === undefined ? rateLabel(preview.rule) : `${preview.credits} 积分` }}</strong>
        <span>{{ preview.model }}</span>
        <ElTag size="small" effect="plain">{{ rateSource }}</ElTag>
        <span v-if="preview.credits !== undefined" class="text-gray-500">{{ rateLabel(preview.rule) }}</span>
        <span v-if="preview.pricedAs && preview.pricedAs !== preview.model">按 {{ preview.pricedAs }} 价目</span>
      </template>
    </div>
    <p class="text-xs text-gray-500">{{ feature.modelKind === 'video' ? '按不带参考视频试算。' : '' }}仅查看计价，不会提交任务或扣积分。</p>
  </section>
</template>

<script setup lang="ts">
  import qf from '@/api/qianfilm'
  import type { PricingFeature, PricingPreview, PricingRule, PricingScope } from '@/types/pricing'

  const props = defineProps<{
    workspace: PricingScope
    feature: PricingFeature
    revision: number
    modelRevision: number
    rateLabel: (rule: PricingRule) => string
  }>()
  const plans = ref([{ key: 'free', name: '免费档' }])
  const plan = ref('free')
  const model = ref('')
  const resolution = ref('')
  const seconds = ref<number | undefined>(15)
  const preview = shallowRef<PricingPreview>()
  const loading = ref(false)
  const loadingPlans = ref(false)
  const error = ref('')
  const planError = ref('')
  let request = 0

  const resolutions = computed(() => preview.value?.models.find(({ model: id }) => id === (model.value || preview.value?.model))?.resolutions ?? [])
  const rateSource = computed(() => {
    const rule = preview.value?.rule
    if (!rule?.workspace) return '功能内置价'
    if (rule.workspace !== props.workspace) return '沿用一键默认价'
    if (rule.basePrice) return '本模式基础价'
    return rule.model === '*' ? '本范围统一价' : '本范围模型价'
  })

  async function load() {
    const current = ++request
    loading.value = true
    error.value = ''
    try {
      const { data } = await qf.pricingPreview({ workspace: props.workspace, plan: plan.value, feature: props.feature.kind,
        model: model.value, resolution: resolution.value, seconds: props.feature.modelKind === 'video' ? seconds.value ?? 15 : 0 })
      if (request === current) preview.value = data
    } catch (err) {
      if (request === current) error.value = err instanceof Error ? err.message : '读取生效价目失败'
    } finally {
      if (request === current) loading.value = false
    }
  }

  watch([() => props.workspace, () => props.feature.kind, plan], () => {
    model.value = ''
    resolution.value = ''
    preview.value = undefined
  })
  watch(model, () => { resolution.value = '' })
  watch([() => props.workspace, () => props.feature.kind, () => props.revision, () => props.modelRevision, plan, model, resolution, seconds], load,
    { immediate: true, flush: 'post' })

  onMounted(async () => {
    loadingPlans.value = true
    try {
      const { data } = await qf.adminEntitlements()
      const groups: Array<{ key: string; name: string; kind: string }> = data.groups ?? []
      plans.value.push(...groups.filter(({ kind }) => ['membership', 'team', 'partner'].includes(kind)))
    } catch {
      planError.value = '套餐列表暂未加载，仍可查看免费档。'
    } finally { loadingPlans.value = false }
  })
  onBeforeUnmount(() => { request++ })
</script>

<style scoped>
  .pricing-preview { margin: 10px 0 14px; padding: 12px; border: 1px solid var(--el-border-color-lighter); border-radius: 8px; }
  .preview-heading, .preview-result { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 12px; }
  .preview-heading { justify-content: space-between; }
  .preview-fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 140px), 1fr)); gap: 8px; margin-top: 8px; }
  .preview-fields label { display: grid; gap: 4px; min-width: 0; font-size: 12px; }
  .preview-fields :deep(.el-input-number) { width: 100%; }
  .preview-result { padding: 8px 0 4px; font-size: 13px; }
  .preview-result :deep(.el-tag) { height: auto; min-height: 20px; white-space: normal; }
</style>
