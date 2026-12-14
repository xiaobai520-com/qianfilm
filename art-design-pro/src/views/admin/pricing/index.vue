<!-- 模型计价：计价规则整表保存 + 历史版本恢复 -->
<template>
  <div class="admin-page p-4" v-loading="loading">
    <div class="flex items-center justify-between mb-4">
      <div class="flex items-center gap-3">
        <h2 class="text-lg font-semibold">模型计价</h2>
        <ElTag type="info" effect="plain">当前版本 #{{ revision }}</ElTag>
      </div>
      <div class="flex items-center gap-2">
        <ElButton size="small" :loading="loading" @click="load">刷新</ElButton>
        <ElButton size="small" type="primary" :loading="importing" @click="importReference">
          导入参考价目
        </ElButton>
      </div>
    </div>

    <ElCard shadow="never" class="mb-4">
      <div class="flex items-center justify-between mb-3">
        <h3 class="text-base font-semibold">计价规则</h3>
        <ElButton size="small" type="primary" @click="openCreate">新增规则</ElButton>
      </div>

      <ElTable :data="rules" size="small" border style="width: 100%" empty-text="尚未设置任何价格">
        <ElTableColumn label="类型" min-width="110">
          <template #default="{ row }">{{ kindLabel(row.kind) }}</template>
        </ElTableColumn>
        <ElTableColumn label="模型" min-width="180" show-overflow-tooltip>
          <template #default="{ row }">{{ row.model || '—' }}</template>
        </ElTableColumn>
        <ElTableColumn label="每次调用积分" width="120" align="right">
          <template #default="{ row }">{{ row.creditsPerCall ?? 0 }}</template>
        </ElTableColumn>
        <ElTableColumn label="每秒积分" width="100" align="right">
          <template #default="{ row }">{{ row.creditsPerSecond ?? 0 }}</template>
        </ElTableColumn>
        <ElTableColumn label="参考视频每秒积分" width="136" align="right">
          <template #default="{ row }">{{ row.creditsPerInputSecond ?? '—' }}</template>
        </ElTableColumn>
        <ElTableColumn label="分辨率" width="90">
          <template #default="{ row }">{{ row.resolution || '通用' }}</template>
        </ElTableColumn>
        <ElTableColumn label="工作区" width="110">
          <template #default="{ row }">{{ workspaceLabel(row.workspace) }}</template>
        </ElTableColumn>
        <ElTableColumn label="免费到期" width="190">
          <template #default="{ row }">{{ row.freeUntil || '—' }}</template>
        </ElTableColumn>
        <ElTableColumn label="输入/千 token" width="120" align="right">
          <template #default="{ row }">{{ row.inputPerThousand ?? '—' }}</template>
        </ElTableColumn>
        <ElTableColumn label="输出/千 token" width="120" align="right">
          <template #default="{ row }">{{ row.outputPerThousand ?? '—' }}</template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="140" fixed="right">
          <template #default="{ row, $index }">
            <ElButton size="small" @click="editRule($index)">编辑</ElButton>
            <ElButton size="small" type="danger" @click="deleteRule($index, row)">删除</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>

      <p class="text-xs text-gray-500 mt-3">
        视频积分 = 每次调用积分 + 生成时长 × 每秒积分 + 参考视频时长 × 参考视频每秒积分。
      </p>
      <p class="text-xs text-gray-500">文字按 token、图片按次结算，免费规则需填截止时间。</p>
    </ElCard>

    <ElCard shadow="never" class="mb-4">
      <h3 class="text-base font-semibold mb-3">历史版本</h3>
      <ElTable :data="history" size="small" border style="width: 100%" empty-text="暂无记录">
        <ElTableColumn label="时间" min-width="180">
          <template #default="{ row }">{{ formatTime(row) }}</template>
        </ElTableColumn>
        <ElTableColumn label="规则数" width="100" align="right">
          <template #default="{ row }">{{ row.data?.rules?.length ?? 0 }}</template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="170">
          <template #default="{ row }">
            <ElButton size="small" :loading="saving" @click="restore(row)">恢复到该版本</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>

    <ElDialog
      v-model="dialogVisible"
      :title="dialogTitle"
      width="640px"
      :close-on-click-modal="false"
    >
      <ElForm label-width="150px">
        <ElFormItem label="类型">
          <ElSelect v-model="form.kind" placeholder="请选择类型" style="width: 100%">
            <ElOption v-for="[k, label] in pricingKinds" :key="k" :label="label" :value="k" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="模型">
          <div class="w-full">
            <ElSelect
              v-model="form.model"
              filterable
              placeholder="请选择模型"
              style="width: 100%"
              @change="onModelChange"
            >
              <ElOption v-for="m in modelChoices(form.model)" :key="m" :label="m" :value="m" />
              <ElOption label="自定义模型…" :value="CUSTOM_MODEL" />
            </ElSelect>
            <ElInput
              v-if="form.model === CUSTOM_MODEL"
              ref="modelInput"
              v-model="form.modelCustom"
              class="mt-2"
              maxlength="100"
              placeholder="输入模型 ID，例如 glm-5.3-flash"
            />
          </div>
        </ElFormItem>
        <ElFormItem label="分辨率">
          <ElSelect v-model="form.resolution" placeholder="通用" style="width: 100%">
            <ElOption label="通用" value="" />
            <ElOption v-for="v in resolutionOptions" :key="v" :label="v" :value="v" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="工作区">
          <ElSelect v-model="form.workspace" placeholder="通用" style="width: 100%">
            <ElOption label="通用" value="" />
            <ElOption label="整剧 / 逐集" value="story" />
            <ElOption label="画布" value="canvas" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="每次调用积分">
          <ElInputNumber
            v-model="form.creditsPerCall"
            :min="0"
            :max="1000000"
            :step="1"
            style="width: 100%"
          />
        </ElFormItem>
        <ElFormItem label="每秒积分">
          <ElInputNumber
            v-model="form.creditsPerSecond"
            :min="0"
            :max="1000000"
            :step="1"
            style="width: 100%"
          />
        </ElFormItem>
        <ElFormItem v-if="form.kind === 'video'" label="参考视频每秒积分">
          <ElInputNumber
            v-model="form.creditsPerInputSecond"
            :min="0"
            :max="1000000"
            :precision="0"
            placeholder="未配置"
            style="width: 100%"
          />
        </ElFormItem>
        <ElFormItem label="输入/千 token 积分">
          <ElInputNumber
            v-model="form.inputPerThousand"
            :min="0"
            :max="1000"
            :step="1"
            style="width: 100%"
          />
        </ElFormItem>
        <ElFormItem label="输出/千 token 积分">
          <ElInputNumber
            v-model="form.outputPerThousand"
            :min="0"
            :max="1000"
            :step="1"
            style="width: 100%"
          />
        </ElFormItem>
        <ElFormItem label="免费到期">
          <ElInput v-model="form.freeUntil" placeholder="2026-10-30T15:59:59.999Z" />
        </ElFormItem>
      </ElForm>

      <template #footer>
        <ElButton size="small" @click="dialogVisible = false">取消</ElButton>
        <ElButton size="small" type="primary" :loading="saving" @click="submitRule">
          {{ editingIndex < 0 ? '添加规则' : '保存规则' }}
        </ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox } from 'element-plus'
  import qf from '@/api/qianfilm'
  import { KIND_LABELS, kindLabel, time } from '@/utils/admin'

  defineOptions({ name: 'AdminPricing' })

  /** 「自定义模型」在下拉里的哨兵值（与创作端一致） */
  const CUSTOM_MODEL = '__custom__'
  /** 不参与计价的类型（与创作端一致，过滤掉这四类） */
  const EXCLUDED_KINDS = ['subtitle-align', 'summary', 'shot-links', 'shot-layout']

  /** 计价规则可选类型：outline/assets/shots/rewrite/image/shot-image/video/speech */
  const pricingKinds = Object.entries(KIND_LABELS).filter(([k]) => !EXCLUDED_KINDS.includes(k))

  const loading = ref(false)
  const saving = ref(false)
  const importing = ref(false)

  const rules = ref<any[]>([])
  const revision = ref(0)
  const history = ref<any[]>([])
  const dashboard = ref<Record<string, any> | null>(null)

  const dialogVisible = ref(false)
  const editingIndex = ref(-1)
  const modelInput = ref<any>(null)

  const form = reactive<any>({
    kind: 'outline',
    model: '',
    modelCustom: '',
    resolution: '',
    workspace: '',
    freeUntil: '',
    creditsPerCall: 0,
    creditsPerSecond: 0,
    creditsPerInputSecond: undefined,
    inputPerThousand: undefined,
    outputPerThousand: undefined
  })

  const dialogTitle = computed(() => (editingIndex.value < 0 ? '新增计价规则' : '编辑计价规则'))

  /** 模型候选：网关可用模型 + 当前配置的文本/图片/视频/配音模型 */
  const modelOptions = computed(() => {
    const c = dashboard.value?.providers || {}
    const set = new Set<string>()
    const list = [
      c.textModel,
      c.imageModel,
      c.speechModel,
      c.videoModel,
      ...((c.videoModels as string[]) || []),
      ...((c.gatewayModels as string[]) || [])
    ]
    for (const m of list) {
      if (typeof m === 'string' && m.trim()) set.add(m.trim())
    }
    return [...set]
  })

  /** 下拉候选：已有规则里的模型名也并进来，改过 .env 的老规则不会显示成空 */
  function modelChoices(current = '') {
    const set = new Set<string>(modelOptions.value)
    if (current && current !== CUSTOM_MODEL) set.add(current)
    return [...set]
  }

  const resolutionOptions = computed(() => {
    const set = new Set(['480p', '720p', '768p', '1080p', '2k', '4k'])
    if (form.resolution) set.add(form.resolution)
    return [...set]
  })

  function workspaceLabel(value?: string) {
    if (value === 'story') return '整剧 / 逐集'
    if (value === 'canvas') return '画布'
    return '通用'
  }

  function formatTime(item: any) {
    return time(item?.createdAt || item?.created_at)
  }

  function numOrUndef(value: any) {
    if (value === '' || value === null || value === undefined) return undefined
    const n = Number(value)
    return Number.isFinite(n) ? n : undefined
  }

  /** 至少需要一项有效积分，否则不发请求（与创作端 ruleSubmitError 一致） */
  function ruleSubmitError(rule: any): string | null {
    if (
      rule.creditsPerCall === 0 &&
      (rule.kind !== 'video' || (!rule.creditsPerSecond && !rule.creditsPerInputSecond)) &&
      !(rule.inputPerThousand || rule.outputPerThousand) &&
      !rule.freeUntil
    ) {
      return '收费规则至少需要一项有效积分'
    }
    return null
  }

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.billingOverview()
      const pricing = data?.pricing || {}
      rules.value = Array.isArray(pricing.rules) ? JSON.parse(JSON.stringify(pricing.rules)) : []
      revision.value = Number(pricing.revision ?? data?.pricingRevision ?? 0)
      // 历史版本与模型候选各自兜底，任一失败不影响规则表格
      await Promise.all([loadHistory(), loadModels()])
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  async function loadHistory() {
    try {
      const { data } = await qf.pricingHistory()
      history.value = Array.isArray(data) ? data : []
    } catch (e: any) {
      ElMessage.error(e?.message || '加载历史版本失败')
    }
  }

  /** 模型候选只是辅助信息，取不到时仍可用「自定义模型」手动填写 */
  async function loadModels() {
    try {
      const { data } = await qf.dashboard()
      dashboard.value = data || null
    } catch {
      dashboard.value = null
    }
  }

  /** 整表覆盖保存（后端带 revision 冲突检查） */
  async function saveRules(list: any[], tip = '计价规则已保存') {
    saving.value = true
    try {
      await qf.pricingSave({ revision: revision.value, rules: list })
      ElMessage.success(tip)
      dialogVisible.value = false
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      saving.value = false
    }
  }

  function openCreate() {
    editingIndex.value = -1
    Object.assign(form, {
      kind: pricingKinds[0]?.[0] || 'outline',
      model: '',
      modelCustom: '',
      resolution: '',
      workspace: '',
      freeUntil: '',
      creditsPerCall: 0,
      creditsPerSecond: 0,
      creditsPerInputSecond: undefined,
      inputPerThousand: undefined,
      outputPerThousand: undefined
    })
    dialogVisible.value = true
  }

  function editRule(index: number) {
    const rule = rules.value[index] || {}
    const model = String(rule.model || '')
    editingIndex.value = index
    Object.assign(form, {
      kind: rule.kind || 'outline',
      // 不在候选里的模型名（自定义值）切到「自定义模型」输入框
      model: !model ? '' : modelChoices(model).includes(model) ? model : CUSTOM_MODEL,
      modelCustom: model,
      resolution: rule.resolution || '',
      workspace: rule.workspace || '',
      freeUntil: rule.freeUntil || '',
      creditsPerCall: Number(rule.creditsPerCall ?? 0),
      creditsPerSecond: Number(rule.creditsPerSecond ?? 0),
      creditsPerInputSecond: rule.creditsPerInputSecond ?? undefined,
      inputPerThousand: rule.inputPerThousand ?? undefined,
      outputPerThousand: rule.outputPerThousand ?? undefined
    })
    dialogVisible.value = true
  }

  function onModelChange(value: any) {
    if (value !== CUSTOM_MODEL) return
    nextTick(() => modelInput.value?.focus?.())
  }

  async function submitRule() {
    const model = String(form.model === CUSTOM_MODEL ? form.modelCustom : form.model || '').trim()
    if (!model) {
      ElMessage.error('请选择或填写模型名称')
      return
    }
    if (!form.kind) {
      ElMessage.error('请选择生成类型')
      return
    }
    // 保留已有规则的其他字段。
    const prev = editingIndex.value >= 0 ? rules.value[editingIndex.value] || {} : {}
    const rule: any = {
      ...prev,
      kind: form.kind,
      model,
      creditsPerCall: Number(form.creditsPerCall ?? 0),
      creditsPerSecond: Number(form.creditsPerSecond ?? 0),
      creditsPerInputSecond: form.kind === 'video' ? numOrUndef(form.creditsPerInputSecond) : undefined,
      resolution: form.resolution || undefined,
      workspace: form.workspace || undefined,
      freeUntil: String(form.freeUntil || '').trim() || undefined,
      inputPerThousand: numOrUndef(form.inputPerThousand),
      outputPerThousand: numOrUndef(form.outputPerThousand)
    }
    const err = ruleSubmitError(rule)
    if (err) {
      ElMessage.error(err)
      return
    }
    const list = JSON.parse(JSON.stringify(rules.value)) as any[]
    if (editingIndex.value < 0) list.push(rule)
    else list[editingIndex.value] = rule
    await saveRules(list)
  }

  async function deleteRule(index: number, rule: any) {
    try {
      await ElMessageBox.confirm(
        `确认删除「${kindLabel(rule?.kind || '')} · ${rule?.model || ''}」这条计价规则？`,
        '删除规则',
        { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' }
      )
    } catch {
      return
    }
    const list = JSON.parse(JSON.stringify(rules.value)) as any[]
    list.splice(index, 1)
    await saveRules(list, '计价规则已删除')
  }

  async function restore(item: any) {
    const list = Array.isArray(item?.data?.rules) ? item.data.rules : []
    try {
      await ElMessageBox.confirm(
        `将整表覆盖为 ${formatTime(item)} 版本的 ${list.length} 条规则，当前规则会被替换。`,
        '恢复历史版本',
        { type: 'warning', confirmButtonText: '恢复', cancelButtonText: '取消' }
      )
    } catch {
      return
    }
    await saveRules(JSON.parse(JSON.stringify(list)), '已恢复到该版本')
  }

  async function importReference() {
    try {
      await ElMessageBox.confirm(
        '将补充尚未覆盖的参考价目。确认导入？',
        '导入参考价目',
        { type: 'warning', confirmButtonText: '确认导入', cancelButtonText: '取消' }
      )
    } catch {
      return
    }
    importing.value = true
    try {
      const { data } = await qf.referencePricing()
      ElMessage.success(data?.message || '参考价目已导入')
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '导入失败')
    } finally {
      importing.value = false
    }
  }

  onMounted(load)
</script>
