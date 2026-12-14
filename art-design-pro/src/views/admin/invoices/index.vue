<!-- 发票管理：登记开票 / 红冲 / 驳回结果 -->
<template>
  <div class="admin-page p-4" v-loading="loading">
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">发票管理</h2>
        <p class="text-sm text-gray-500">
          开票、邮件发送和红冲由管理员在实际开票系统中完成，再登记处理结果。
        </p>
      </div>
      <ElButton :loading="loading" @click="load">刷新</ElButton>
    </div>

    <ElCard shadow="never" class="mb-4">
      <div class="flex items-center justify-between mb-3">
        <h3 class="text-base font-semibold">发票申请</h3>
        <span class="text-xs text-gray-400">共 {{ invoices.length }} 条</span>
      </div>
      <ElTable :data="invoices" size="small" border empty-text="暂无发票申请">
        <ElTableColumn label="申请时间" width="150">
          <template #default="{ row }">{{ time(row.created_at) }}</template>
        </ElTableColumn>
        <ElTableColumn label="用户 / 团队" min-width="130">
          <template #default="{ row }">
            <span class="break-all">{{ row.username || row.user_id || '—' }}</span>
          </template>
        </ElTableColumn>
        <ElTableColumn label="订单" min-width="150">
          <template #default="{ row }">
            <span class="text-xs text-gray-500 break-all">{{ row.order_id || '—' }}</span>
          </template>
        </ElTableColumn>
        <ElTableColumn label="金额" width="110" align="right">
          <template #default="{ row }">{{ money(row.data?.amountFen || 0) }}</template>
        </ElTableColumn>
        <ElTableColumn label="类型" width="90">
          <template #default="{ row }">{{ invoiceKind(row) }}</template>
        </ElTableColumn>
        <ElTableColumn label="抬头" min-width="200">
          <template #default="{ row }">
            <div>{{ row.data?.title || '—' }}</div>
            <div v-if="row.data?.taxId" class="text-xs text-gray-500"
              >税号 {{ row.data.taxId }}</div
            >
            <div v-if="row.data?.email" class="text-xs text-gray-400 break-all">
              {{ row.data.email }}
            </div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="状态" width="100">
          <template #default="{ row }">
            <ElTag :type="statusType(String(row.status || ''))" size="small">
              {{ statusLabel(String(row.status || '')) }}
            </ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="处理说明" min-width="180">
          <template #default="{ row }">
            <span class="text-xs text-gray-600">{{ row.data?.note || '—' }}</span>
          </template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="210">
          <template #default="{ row }">
            <ElButton
              v-if="canIssue(row)"
              size="small"
              type="primary"
              :disabled="busy"
              @click="review(row, 'issued')"
            >
              开票
            </ElButton>
            <ElButton
              v-if="canRed(row)"
              size="small"
              type="warning"
              :disabled="busy"
              @click="review(row, 'red_issued')"
            >
              红冲
            </ElButton>
            <ElButton
              v-if="canReject(row)"
              size="small"
              type="danger"
              :disabled="busy"
              @click="review(row, 'rejected')"
            >
              驳回
            </ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox } from 'element-plus'
  import qf from '@/api/qianfilm'
  import { money, statusLabel, statusType, time } from '@/utils/admin'

  defineOptions({ name: 'AdminInvoices' })

  const loading = ref(false)
  const busy = ref(false)
  const invoices = ref<any[]>([])

  const statusOf = (row: any) => String(row?.status || '')

  /** 个人抬头无税号，企业抬头一般填写纳税人识别号 */
  function invoiceKind(row: any) {
    return row?.data?.taxId ? '企业' : '个人'
  }

  const canIssue = (row: any) => ['requested', 'rejected'].includes(statusOf(row))
  const canReject = (row: any) => statusOf(row) === 'requested'
  const canRed = (row: any) => ['issued', 'refund_review'].includes(statusOf(row))

  const ACTION_TITLES: Record<string, string> = {
    issued: '开票',
    rejected: '驳回',
    red_issued: '红冲'
  }
  const ACTION_PROMPTS: Record<string, string> = {
    issued: '请填写发票号码与开票说明（必填）',
    rejected: '请填写驳回原因（必填）',
    red_issued: '请填写红冲原因与凭据说明（必填）'
  }

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.invoices()
      invoices.value = Array.isArray(data) ? data : []
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  async function review(row: any, action: string) {
    const title = ACTION_TITLES[action] || '处理发票'
    let note = ''
    try {
      const result = await ElMessageBox.prompt(
        ACTION_PROMPTS[action] || '请填写处理说明（必填）',
        `发票${title}`,
        {
          confirmButtonText: '提交',
          cancelButtonText: '取消',
          inputType: 'textarea',
          inputPlaceholder: '处理说明与发票号码，最多 2000 字',
          inputValidator: (value: string) => {
            const text = String(value || '').trim()
            if (!text) return '请填写处理说明'
            if (text.length > 2000) return '处理说明最多 2000 字'
            return true
          }
        }
      )
      note = String(result?.value || '').trim()
    } catch {
      return
    }

    busy.value = true
    try {
      await qf.invoiceAction(String(row.id), { status: action, action, note })
      ElMessage.success(`已登记${title}结果`)
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '操作失败')
    } finally {
      busy.value = false
    }
  }

  onMounted(load)
</script>
