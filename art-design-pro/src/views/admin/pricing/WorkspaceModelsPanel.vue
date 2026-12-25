<template>
  <ElCard shadow="never" class="mb-4">
    <details @toggle="openSettings">
      <summary class="cursor-pointer text-sm font-medium">本模式的可用模型与默认模型</summary>
      <p class="my-3 text-xs text-gray-500">
        可用模型留空时沿用站点配置。默认模型须符合当前套餐权限；用户已在项目或节点里选择的模型仍优先。
        <RouterLink to="/admin-models/providers" class="underline">管理模型接入</RouterLink>
      </p>
      <ElAlert v-if="error" :title="error" type="error" :closable="false" class="mb-3" />
      <ElForm label-position="top" :disabled="revision === undefined || loading || saving" @submit.prevent="save">
        <div v-for="field in fields" :key="field.kind" class="workspace-model-row">
          <ElFormItem :label="`${field.label}可用模型`">
            <ElSelect v-model="settings[field.kind].models" filterable multiple collapse-tags collapse-tags-tooltip clearable placeholder="沿用站点可用模型">
              <ElOption v-for="id in options(field.kind)" :key="id" :value="id" :label="id" />
            </ElSelect>
          </ElFormItem>
          <ElFormItem :label="`${field.label}默认模型`">
            <ElSelect v-model="settings[field.kind].model" filterable clearable placeholder="沿用当前默认模型">
              <ElOption v-for="id in defaultOptions(field.kind)" :key="id" :value="id" :label="id" />
            </ElSelect>
          </ElFormItem>
        </div>
        <ElButton native-type="submit" type="primary" :disabled="!valid || !dirty || revision === undefined" :loading="saving">保存本模式模型</ElButton>
        <ElButton :loading="loading" :disabled="saving" @click="load">刷新模型设置</ElButton>
        <span v-if="!valid" class="ml-2 text-xs text-orange-600">默认模型须在本模式的可用列表中。</span>
      </ElForm>
    </details>
  </ElCard>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf from '@/api/qianfilm'
  import type { PricingModelKind } from '@/types/pricing'

  const props = defineProps<{ workspace: 'story' | 'canvas'; catalog: Record<PricingModelKind, string[]> }>()
  const emit = defineEmits<{ saved: [] }>()
  const fields = [
    { kind: 'text', label: '文本' }, { kind: 'image', label: '图片' },
    { kind: 'video', label: '视频' }, { kind: 'speech', label: '音频' }
  ] as const
  type ModelPolicy = { model: string; models: string[] }
  const empty = (): ModelPolicy => ({ model: '', models: [] })
  const settings = reactive({ text: empty(), image: empty(), video: empty(), speech: empty() })
  const revision = ref<number>()
  const snapshot = ref('')
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')
  const section = `${props.workspace}Models`
  const dirty = computed(() => JSON.stringify(settings) !== snapshot.value)
  const valid = computed(() => fields.every(({ kind }) => {
    const { model, models } = settings[kind]
    return !model || !models.length || models.includes(model)
  }))

  function options(kind: PricingModelKind) {
    const { model, models } = settings[kind]
    return [...new Set([...(props.catalog[kind] || []), ...models, model].filter(Boolean))]
  }

  function defaultOptions(kind: PricingModelKind) {
    const { model, models } = settings[kind]
    return models.length ? [...new Set([...models, model].filter(Boolean))] : options(kind)
  }

  function apply(view: { revision: number; data: Record<string, Partial<Record<PricingModelKind, ModelPolicy>>> }) {
    if (!Number.isInteger(view?.revision) || view.revision < 1 || !view.data?.[section]) throw new Error('服务端未返回工作区模型配置')
    const policies = view.data[section]
    for (const { kind } of fields) {
      const policy = policies[kind]
      settings[kind] = { model: policy?.model || '', models: policy?.models || [] }
    }
    revision.value = view.revision
    snapshot.value = JSON.stringify(settings)
  }

  function openSettings(event: Event) {
    if ((event.currentTarget as HTMLDetailsElement).open && revision.value === undefined) void load()
  }

  async function load() {
    if (loading.value || saving.value) return
    loading.value = true
    error.value = ''
    try {
      const { data } = await qf.providers()
      apply(data.view)
    } catch (err) {
      error.value = err instanceof Error ? err.message : '加载工作区模型失败'
    } finally { loading.value = false }
  }

  async function save() {
    if (revision.value === undefined || loading.value || saving.value || !valid.value || !dirty.value) return
    saving.value = true
    error.value = ''
    try {
      const { data } = await qf.providersSave({ [section]: settings }, revision.value)
      if (data?.revision !== revision.value + 1 || data?.view?.revision !== data.revision) throw new Error('未收到配置保存确认，请刷新核对')
      apply(data.view)
      ElMessage.success('本模式模型已保存')
      emit('saved')
    } catch (err) {
      error.value = err instanceof Error ? err.message : '保存工作区模型失败'
    } finally { saving.value = false }
  }
</script>

<style scoped>
  .workspace-model-row { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 240px), 1fr)); gap: 4px 16px; }
  .workspace-model-row :deep(.el-select) { width: 100%; }
</style>
