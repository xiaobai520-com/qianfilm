<!-- 按量购买积分配置 -->
<template>
  <div class="admin-page p-4" v-loading="loading">
    <div class="flex items-center justify-between mb-4">
      <h2 class="text-lg font-semibold">积分赠送</h2>
      <ElButton :loading="loading" @click="load">刷新</ElButton>
    </div>

    <ElCard shadow="never">
      <p class="text-sm text-gray-600 mb-4">
        按量购买：用户在「购买积分」页输入数量，按下面单价计价下单。单价为 0 表示未启用按量购买。
      </p>
      <ElForm label-width="180px" style="max-width: 620px">
        <ElFormItem label="每积分单价（分）">
          <ElInputNumber v-model="form.creditUnitFen" :min="0" :max="100000" :step="1" />
          <span class="text-xs text-gray-500 ml-2">
            {{ form.creditUnitFen > 0 ? `= ¥${(form.creditUnitFen / 100).toFixed(2)} / 积分` : '0 = 未启用按量购买' }}
          </span>
        </ElFormItem>
        <ElFormItem label="单次最少购买积分">
          <ElInputNumber v-model="form.customMinCredits" :min="1" :max="1000000" :step="100" />
        </ElFormItem>
        <ElFormItem label="单次最多购买积分">
          <ElInputNumber v-model="form.customMaxCredits" :min="1" :max="10000000" :step="1000" />
        </ElFormItem>
        <ElFormItem label="购买积分有效天数">
          <ElInputNumber v-model="form.customCreditValidityDays" :min="1" :max="3650" :step="1" />
        </ElFormItem>
        <ElFormItem>
          <ElButton type="primary" :loading="saving" @click="save">保存按量购买配置</ElButton>
        </ElFormItem>
      </ElForm>
    </ElCard>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf from '@/api/qianfilm'

  defineOptions({ name: 'AdminCredits' })

  const loading = ref(false)
  const saving = ref(false)
  const revision = ref<number | undefined>(undefined)

  const form = reactive({
    creditUnitFen: 0,
    customMinCredits: 100,
    customMaxCredits: 100000,
    customCreditValidityDays: 365
  })

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.creditPolicy()
      revision.value = data?.revision
      form.creditUnitFen = Number(data?.creditUnitFen ?? 0)
      form.customMinCredits = Number(data?.customMinCredits ?? 100)
      form.customMaxCredits = Number(data?.customMaxCredits ?? 100000)
      form.customCreditValidityDays = Number(data?.customCreditValidityDays ?? 365)
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  async function save() {
    if (form.customMinCredits > form.customMaxCredits) {
      ElMessage.error('单次最少购买积分不能大于单次最多购买积分')
      return
    }
    saving.value = true
    try {
      await qf.creditPolicySave({
        revision: revision.value,
        creditUnitFen: Number(form.creditUnitFen),
        customMinCredits: Number(form.customMinCredits),
        customMaxCredits: Number(form.customMaxCredits),
        customCreditValidityDays: Number(form.customCreditValidityDays)
      })
      ElMessage.success('积分配置已保存')
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      saving.value = false
    }
  }

  onMounted(load)
</script>
