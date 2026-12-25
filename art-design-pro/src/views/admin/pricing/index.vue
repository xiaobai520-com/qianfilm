<template>
  <div v-loading="loading" class="admin-page pricing-page p-4">
    <header class="pricing-header">
      <div>
        <div class="flex items-center gap-3">
          <h2 class="text-xl font-semibold">{{ family === 'canvas' ? '画布创作' : '一键创作' }} · 模型与计费</h2>
          <ElTag v-if="loaded" type="info" effect="plain">当前版本 #{{ revision }}</ElTag>
        </div>
        <p class="pricing-note">选择功能来设置模型价、统一积分，或查看各套餐的实际报价。</p>
      </div>
      <div class="flex flex-wrap gap-2">
        <ElButton :disabled="saving || importing" @click="load">刷新</ElButton>
        <ElButton v-if="workspace === 'story' || workspace === 'canvas'" :disabled="!loaded || saving" :loading="importing" @click="importReference">补充本模式参考价目</ElButton>
      </div>
    </header>

    <WorkspaceModelsPanel v-if="loaded && models" :key="family" :workspace="family" :catalog="models"
      @saved="modelRevision++" />

    <ElCard v-if="loaded" shadow="never" class="mb-4">
      <ElTabs v-if="family === 'story'" v-model="storyScope">
        <ElTabPane v-for="tab in scopes.slice(0, 3)" :key="tab.workspace" :name="tab.workspace" :label="tab.label" />
      </ElTabs>
      <div class="pricing-workspace">
        <nav class="pricing-features" aria-label="扣积分功能">
          <ElInput v-model="keyword" clearable placeholder="搜索功能，如配音、多角度" aria-label="搜索功能" />
          <p v-if="!filteredFeatures.length" class="pricing-note">没有匹配的功能</p>
          <button v-for="feature in filteredFeatures" :key="feature.kind" type="button"
            :class="{ selected: feature.kind === selectedKind }" :aria-pressed="feature.kind === selectedKind"
            @click="selectedKind = feature.kind">
            <span>{{ featureName(feature) }}</span>
            <span class="feature-state">{{ featureState(feature.kind) }}</span>
          </button>
        </nav>

        <section v-if="selectedFeature" class="pricing-detail" :aria-label="featureName(selectedFeature)">
          <div class="pricing-header">
            <div>
              <h3 class="text-base font-semibold">{{ featureName(selectedFeature) }}</h3>
              <p class="pricing-note">{{ scopeLabel(workspace) }} · {{ modelKindLabels[selectedFeature.modelKind] }}</p>
            </div>
            <div class="flex flex-wrap gap-2">
              <ElButton :disabled="saving || importing" @click="openUniform">{{ uniformRule ? '编辑统一价' : '统一定价' }}</ElButton>
              <ElButton type="primary" :disabled="saving || importing" @click="openRule()">添加模型价</ElButton>
            </div>
          </div>
          <PricingPreviewPanel :workspace="workspace" :feature="selectedFeature" :revision="revision" :model-revision="modelRevision" :rate-label="rateLabel" />

          <ElTable :data="currentRules" border size="small" empty-text="当前范围没有设置价目">
            <ElTableColumn label="适用模型" min-width="160" show-overflow-tooltip>
              <template #default="{ row }">
                {{ modelLabel(row.model) }}
                <ElTag v-if="row.basePrice" size="small" type="info" class="ml-2">本模式基础价</ElTag>
                <ElTag v-else-if="uniformRule && row.model !== allModels" size="small" type="info" class="ml-2">已保留</ElTag>
              </template>
            </ElTableColumn>
            <ElTableColumn label="清晰度" width="90">
              <template #default="{ row }">{{ row.resolution || '不限' }}</template>
            </ElTableColumn>
            <ElTableColumn label="积分" min-width="190">
              <template #default="{ row }">
                {{ rateLabel(row as PricingRule) }}
                <div v-if="row.freeUntil" class="pricing-note">有效至 {{ time(row.freeUntil) }}</div>
              </template>
            </ElTableColumn>
            <ElTableColumn label="操作" width="120" fixed="right">
              <template #default="{ row }">
                <ElButton link type="primary" :disabled="saving || importing" @click="openRule(row as PricingRule)">编辑</ElButton>
                <ElButton link type="danger" :disabled="saving || importing" @click="removeRule(row as PricingRule)">{{ row.model === allModels && !row.basePrice ? '改用模型价' : '删除' }}</ElButton>
              </template>
            </ElTableColumn>
          </ElTable>
          <p class="pricing-note mt-3">
            专价优先于本模式基础价。同一范围内的统一价优先于模型价；整剧和逐集未单独设置时沿用一键默认价。
          </p>
          <p v-if="selectedFeature.kind === 'voice-design' || selectedFeature.kind === 'voice-design-sample'" class="pricing-note">
            AI 音色包含设计方案和合成样音两项；实际扣除为两项之和。
          </p>
          <details v-if="inheritedRules.length" class="pricing-details mt-4">
            <summary>查看可沿用的默认价目</summary>
            <div class="mt-3">
              <ElTable :data="inheritedRules" size="small" border>
                <ElTableColumn label="来源" min-width="135">
                  <template #default="{ row }">{{ scopeLabel(row.workspace) }} · {{ labelOf(row.kind) }}</template>
                </ElTableColumn>
                <ElTableColumn label="模型 / 清晰度" min-width="155" show-overflow-tooltip>
                  <template #default="{ row }">{{ modelLabel(row.model) }}{{ row.resolution ? ` · ${row.resolution}` : '' }}</template>
                </ElTableColumn>
                <ElTableColumn label="积分" min-width="180">
                  <template #default="{ row }">{{ rateLabel(row as PricingRule) }}</template>
                </ElTableColumn>
              </ElTable>
            </div>
          </details>
          <p v-else-if="selectedFeature.kind === 'director-image-analysis'" class="pricing-note mt-4">
            未配置专用价时，沿用 AI 识图的原价（20 积分/次）。
          </p>
        </section>
      </div>
    </ElCard>

    <ElCard v-if="loaded" shadow="never">
      <details class="pricing-details">
        <summary>当前范围的定价历史与恢复</summary>
        <div class="mt-3">
          <ElTable :data="history" size="small" border empty-text="暂无历史记录">
            <ElTableColumn label="保存时间" min-width="190">
              <template #default="{ row }">{{ time(row.created_at) }}</template>
            </ElTableColumn>
            <ElTableColumn label="规则数" width="100" align="right">
              <template #default="{ row }">{{ rulesInScope(row.data?.rules ?? []).length }}</template>
            </ElTableColumn>
            <ElTableColumn label="操作" width="150">
              <template #default="{ row }">
                <ElButton link type="primary" :disabled="saving || importing" @click="restore(row as PricingHistoryEntry)">恢复此版本</ElButton>
              </template>
            </ElTableColumn>
          </ElTable>
        </div>
      </details>
    </ElCard>

    <ElDialog v-model="dialogVisible" :title="dialogTitle" width="min(620px, 94vw)" :close-on-click-modal="false">
      <ElForm v-if="selectedFeature" label-position="top" :disabled="saving">
        <ElFormItem label="适用模型">
          <span v-if="draft.model === allModels">所有模型</span>
          <ElSelect v-else v-model="draft.model" filterable allow-create default-first-option
            placeholder="请选择或输入模型 ID" style="width: 100%">
            <ElOption v-for="model in modelChoices" :key="model" :value="model" :label="model" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem v-if="isVideo && !uniformDialog" label="清晰度">
          <ElSelect v-model="draft.resolution" style="width: 100%">
            <ElOption label="全部清晰度" value="" />
            <ElOption v-for="resolution in resolutions" :key="resolution" :value="resolution" :label="resolution" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem v-if="allowsUsage" label="计费方式">
          <ElRadioGroup v-model="draft.flatRate">
            <ElRadioButton :value="true">固定积分</ElRadioButton>
            <ElRadioButton :value="false">{{ isVideo ? '按秒计价' : '按 token 计价' }}</ElRadioButton>
          </ElRadioGroup>
        </ElFormItem>
        <div class="pricing-fields">
          <ElFormItem :label="draft.flatRate ? '每项固定积分' : '每次调用基础积分'">
            <ElInputNumber v-model="draft.creditsPerCall" :min="0" :max="1000000" :precision="0" placeholder="填写积分" />
          </ElFormItem>
          <template v-if="!draft.flatRate && isVideo">
            <ElFormItem label="生成每秒积分">
              <ElInputNumber v-model="draft.creditsPerSecond" :min="0" :max="1000000" :precision="0" />
            </ElFormItem>
            <ElFormItem label="参考视频每秒积分">
              <ElInputNumber v-model="draft.creditsPerInputSecond" :min="0" :max="1000000" :precision="0" placeholder="无附加费填 0" />
            </ElFormItem>
          </template>
          <template v-else-if="!draft.flatRate && allowsUsage">
            <ElFormItem label="输入 / 千 token 积分">
              <ElInputNumber v-model="draft.inputPerThousand" :min="0" :max="1000" :precision="0" />
            </ElFormItem>
            <ElFormItem label="输出 / 千 token 积分">
              <ElInputNumber v-model="draft.outputPerThousand" :min="0" :max="1000" :precision="0" />
            </ElFormItem>
          </template>
        </div>
        <ElFormItem v-if="editingRule?.freeUntil" label="原免费活动的到期时间">
          <ElInput v-model="draft.freeUntil" clearable placeholder="清空表示不设到期时间" />
        </ElFormItem>
        <p class="pricing-note">
          {{ draft.flatRate ? '填 0 表示免费。批量任务按实际生成的每个条目分别计价。' : isVideo
            ? '积分 = 基础积分 + 生成时长 × 生成每秒价 + 参考视频时长 × 参考视频每秒价。'
            : '入队前估算，完成后按实际 token 用量结算。' }}
        </p>
        <p v-if="uniformDialog && currentRules.some((row) => row.model !== allModels)" class="pricing-note">
          保存后所有模型使用统一价，已设置的模型价可以恢复使用。
        </p>
      </ElForm>
      <template #footer>
        <ElButton :disabled="saving" @click="dialogVisible = false">取消</ElButton>
        <ElButton type="primary" :loading="saving" @click="submitRule">保存定价</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox } from 'element-plus'
  import { useRoute } from 'vue-router'
  import qf from '@/api/qianfilm'
  import type { AdminPricing, PricingFeature, PricingHistoryEntry, PricingRule, PricingScope, PricingSnapshot } from '@/types/pricing'
  import { time } from '@/utils/admin'
  import PricingPreviewPanel from './PricingPreviewPanel.vue'
  import WorkspaceModelsPanel from './WorkspaceModelsPanel.vue'

  defineOptions({ name: 'AdminPricing' })

  const allModels = '*'
  const route = useRoute()
  const family = computed(() => route.meta.pricingFamily === 'canvas' ? 'canvas' : 'story')
  const scopes = [
    { workspace: 'story', label: '一键默认（整剧 / 逐集）' },
    { workspace: 'whole', label: '整剧专价' },
    { workspace: 'episodic', label: '逐集专价' },
    { workspace: 'canvas', label: '画布' }
  ] as const
  const modelKindLabels = { text: '文本模型', image: '图片模型', video: '视频模型', speech: '语音模型' }
  const resolutions = ['480p', '720p', '768p', '1080p', '2k', '4k']
  const storyScope = ref<PricingScope>('story')
  const workspace = computed<PricingScope>(() => family.value === 'canvas' ? 'canvas' : storyScope.value)
  const selectedKind = ref('outline')
  const keyword = ref('')
  const loaded = ref(false)
  const loading = ref(false)
  const saving = ref(false)
  const importing = ref(false)
  const rules = ref<PricingRule[]>([])
  const revision = ref(0)
  const modelRevision = ref(0)
  const history = ref<PricingHistoryEntry[]>([])
  const features = ref<PricingFeature[]>([])
  const models = ref<AdminPricing['models']>()
  const featureModels = ref<AdminPricing['featureModels']>({})

  const visibleFeatures = computed(() => features.value.filter((item) =>
    !item.workspace || item.workspace === family.value || (family.value === 'canvas' && item.kind === 'rewrite')
  ))
  const filteredFeatures = computed(() => visibleFeatures.value.filter((item) => featureName(item).includes(keyword.value.trim())))
  const selectedFeature = computed(() => visibleFeatures.value.find((item) => item.kind === selectedKind.value))
  const currentRules = computed(() => scopedRules(selectedKind.value))
  const uniformRule = computed(() => currentRules.value.find((row) => !row.basePrice && row.model === allModels && !row.resolution))
  const inheritedRules = computed(() => {
    const feature = selectedFeature.value
    if (!feature) return []
    return rules.value.filter((row) => {
      const scope = row.workspace
      const applies = scope === workspace.value ||
        (scope === 'story' && (workspace.value === 'whole' || workspace.value === 'episodic'))
      return applies && (row.kind === feature.legacyKind || (row.kind === feature.kind && scope !== workspace.value))
    })
  })
  watch(visibleFeatures, (items) => {
    if (!items.some((item) => item.kind === selectedKind.value)) selectedKind.value = items[0]?.kind ?? ''
  })
  const dialogVisible = ref(false)
  const uniformDialog = ref(false)
  const editingRule = shallowRef<PricingRule>()
  const draft = reactive({
    model: '', resolution: '', flatRate: true, freeUntil: '',
    creditsPerCall: undefined as number | undefined,
    creditsPerSecond: 0, creditsPerInputSecond: undefined as number | undefined,
    inputPerThousand: 0, outputPerThousand: 0
  })
  const isVideo = computed(() => selectedFeature.value?.modelKind === 'video')
  const allowsUsage = computed(() => isVideo.value || selectedFeature.value?.modelKind === 'text')
  const modelChoices = computed(() => {
    const feature = selectedFeature.value
    if (!feature) return []
    const candidates = featureModels.value[feature.kind] || models.value?.[feature.modelKind] || []
    return [...new Set([...candidates, ...currentRules.value.map((row) => row.model), draft.model])]
      .filter((model) => model && model !== allModels)
  })
  const dialogTitle = computed(() => `${scopeLabel(workspace.value)} · ${selectedFeature.value ? featureName(selectedFeature.value) : ''}`)
  watch(workspace, () => {
    keyword.value = ''
    dialogVisible.value = false
  })

  function scopeLabel(value: PricingScope) {
    return scopes.find((tab) => tab.workspace === value)?.label ?? value
  }

  function featureName(feature: PricingFeature) {
    if (workspace.value === 'canvas') {
      if (feature.kind === 'image') return '图片节点生成'
      if (feature.kind === 'video') return '视频节点生成'
      if (feature.kind === 'speech') return '音频节点配音'
      if (feature.kind === 'rewrite') return '画布文本工具基础价'
    }
    return feature.label
  }

  function labelOf(kind: string) {
    const feature = features.value.find((item) => item.kind === kind)
    return feature ? featureName(feature) : kind
  }

  function modelLabel(model: string) { return model === allModels ? '所有模型' : model }

  function rulesInScope(list: PricingRule[]) {
    return list.filter((row) => row.workspace === workspace.value)
  }

  function scopedRules(kind: string) {
    return rulesInScope(rules.value).filter((row) => row.kind === kind)
  }

  function featureState(kind: string) {
    const list = scopedRules(kind)
    if (list.some((row) => row.model === allModels && !row.basePrice)) return '统一价'
    return list.length ? `${list.length} 条价目` : '未单独设置'
  }

  function rateLabel(rule: PricingRule) {
    if (rule.flatRate) return rule.creditsPerCall ? `${rule.creditsPerCall} 积分/项` : '免费（0 积分）'
    const parts = []
    if (rule.creditsPerCall) parts.push(`${rule.creditsPerCall} 积分/次`)
    if (rule.creditsPerSecond) parts.push(`生成 ${rule.creditsPerSecond} 积分/秒`)
    if (rule.creditsPerInputSecond) parts.push(`参考 ${rule.creditsPerInputSecond} 积分/秒`)
    if (rule.inputPerThousand !== undefined) parts.push(`输入 ${rule.inputPerThousand} / 输出 ${rule.outputPerThousand ?? 0} 积分/千 token`)
    return parts.join(' + ') || '免费（0 积分）'
  }

  function applyPricing(data: PricingSnapshot) {
    rules.value = data.pricing.rules
    revision.value = data.pricingRevision
  }

  async function loadHistory() {
    try { history.value = (await qf.pricingHistory()).data }
    catch (error) { ElMessage.error(message(error, '历史版本加载失败')) }
  }

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.pricing()
      features.value = data.features
      models.value = data.models
      featureModels.value = data.featureModels
      applyPricing(data)
      loaded.value = true
      await loadHistory()
    } catch (error) {
      ElMessage.error(message(error, '定价加载失败'))
    } finally { loading.value = false }
  }

  function openRule(rule?: PricingRule) {
    editingRule.value = rule
    uniformDialog.value = false
    Object.assign(draft, {
      model: rule?.model || '', resolution: rule?.resolution || '', freeUntil: rule?.freeUntil || '',
      flatRate: rule?.flatRate === true || !rule || (!isVideo.value && rule.inputPerThousand === undefined && rule.kind !== 'outline'),
      creditsPerCall: rule?.creditsPerCall,
      creditsPerSecond: rule?.creditsPerSecond ?? 0,
      creditsPerInputSecond: rule?.creditsPerInputSecond,
      inputPerThousand: rule?.inputPerThousand ?? 0,
      outputPerThousand: rule?.outputPerThousand ?? 0
    })
    dialogVisible.value = true
  }

  function openUniform() {
    openRule(uniformRule.value)
    draft.model = allModels
    draft.resolution = ''
    uniformDialog.value = true
  }

  async function submitRule() {
    if (saving.value || !selectedFeature.value) return
    const model = draft.model.trim()
    if (!model || (model === allModels && !uniformDialog.value && editingRule.value?.model !== allModels)) {
      ElMessage.error('请选择或填写模型；所有模型请使用统一定价')
      return
    }
    if (draft.creditsPerCall == null) { ElMessage.error('请填写积分（免费请填 0）'); return }
    const previous = editingRule.value
    const flatRate = draft.flatRate || !allowsUsage.value
    const rule: PricingRule = {
      kind: selectedKind.value, model, workspace: workspace.value, basePrice: previous?.basePrice,
      resolution: draft.resolution || undefined, freeUntil: draft.freeUntil.trim() || undefined,
      creditsPerCall: draft.creditsPerCall, creditsPerSecond: flatRate ? 0 : draft.creditsPerSecond || 0,
      flatRate: flatRate || undefined,
      exactModel: model !== allModels && (!previous || previous.exactModel === true),
      creditsPerInputSecond: !flatRate && isVideo.value ? draft.creditsPerInputSecond : undefined,
      inputPerThousand: !flatRate && !isVideo.value ? draft.inputPerThousand || 0 : undefined,
      outputPerThousand: !flatRate && !isVideo.value ? draft.outputPerThousand || 0 : undefined
    }
    const list = rulesInScope(rules.value)
    if (list.some((row) => row !== previous && row.kind === rule.kind && row.model === rule.model &&
      !!row.basePrice === !!rule.basePrice && (row.resolution || '') === (rule.resolution || ''))) {
      ElMessage.error('此模型和清晰度已有价目，请编辑原有规则')
      return
    }
    const index = previous ? list.indexOf(previous) : -1
    if (previous && index < 0) { ElMessage.error('定价已更新，请重新打开编辑'); return }
    if (index < 0) list.push(rule)
    else list[index] = rule
    await saveRules(list)
  }

  async function saveRules(list: PricingRule[], tip = '定价已保存') {
    if (saving.value || !loaded.value) return
    saving.value = true
    try {
      const { data } = await qf.pricingSave({ revision: revision.value, workspace: workspace.value, rules: rulesInScope(list) })
      applyPricing(data)
      dialogVisible.value = false
      ElMessage.success(tip)
      await loadHistory()
    } catch (error) {
      ElMessage.error(message(error, '定价保存失败'))
    } finally { saving.value = false }
  }

  async function removeRule(rule: PricingRule) {
    const uniform = rule.model === allModels && !rule.basePrice
    const text = uniform
      ? `将「${labelOf(rule.kind)}」改用已保存的模型价和默认价？`
      : `删除「${labelOf(rule.kind)} · ${modelLabel(rule.model)}」的这条价目？`
    if (!await confirm(text, '调整定价') || rule.workspace !== workspace.value) return
    await saveRules(rules.value.filter((row) => row !== rule), uniform ? '已改用模型价' : '价目已删除')
  }

  async function restore(item: PricingHistoryEntry) {
    const scope = workspace.value
    const list = rulesInScope(item.data?.rules ?? [])
    if (!await confirm(`将「${scopeLabel(scope)}」恢复为 ${time(item.created_at)} 保存的 ${list.length} 条规则？`, '恢复当前范围') || workspace.value !== scope) return
    await saveRules(list, '已恢复历史版本')
  }

  async function importReference() {
    const scope = workspace.value
    if (scope !== 'story' && scope !== 'canvas') return
    if (!await confirm(`为「${scopeLabel(scope)}」补充缺失的参考价目？`, '导入参考价目')) return
    importing.value = true
    try {
      const { data } = await qf.referencePricing(scope)
      ElMessage.success(data?.message || '参考价目已导入')
      await load()
    } catch (error) {
      ElMessage.error(message(error, '导入参考价目失败'))
    } finally { importing.value = false }
  }

  async function confirm(text: string, title: string) {
    try { await ElMessageBox.confirm(text, title, { type: 'warning' }); return true }
    catch { return false }
  }

  function message(error: unknown, fallback: string) { return error instanceof Error ? error.message : fallback }

  onMounted(load)
</script>

<style scoped>
  .pricing-header { display: flex; align-items: flex-start; justify-content: space-between; flex-wrap: wrap; gap: 12px; margin-bottom: 16px; }
  .pricing-note { margin-top: 4px; color: var(--el-text-color-secondary); font-size: 13px; line-height: 1.5; }
  .pricing-workspace { display: grid; grid-template-columns: minmax(215px, 280px) minmax(0, 1fr); gap: 24px; }
  .pricing-features { display: flex; flex-direction: column; gap: 3px; max-height: 62vh; overflow: auto; padding-right: 10px; border-right: 1px solid var(--el-border-color-lighter); }
  .pricing-features :deep(.el-input) { margin-bottom: 8px; flex-shrink: 0; }
  .pricing-features button { display: flex; align-items: center; justify-content: space-between; gap: 8px; padding: 8px 10px; border-radius: 6px; text-align: left; font-size: 13px; }
  .pricing-features button:hover, .pricing-features button.selected { background: var(--el-color-primary-light-9); color: var(--el-color-primary); }
  .feature-state { flex-shrink: 0; font-size: 11px; opacity: 0.75; }
  .pricing-detail { min-width: 0; }
  .pricing-details summary { cursor: pointer; font-weight: 500; }
  .pricing-fields { display: flex; flex-wrap: wrap; gap: 0 14px; }
  @media (max-width: 840px) {
    .pricing-workspace { grid-template-columns: 1fr; gap: 14px; }
    .pricing-features { max-height: 210px; border-right: 0; padding-right: 0; }
  }
</style>
