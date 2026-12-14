<!-- 推广与提现：推广政策、提现/奖励申请、咨询线索、金额与积分概况 -->
<template>
  <div class="admin-page p-4" v-loading="loading">
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">推广与提现</h2>
        <p class="text-sm text-gray-500">运营奖励规则、提现审核与定制需求处理</p>
      </div>
      <ElButton :loading="loading" @click="load">刷新</ElButton>
    </div>

    <!-- 推广政策 -->
    <ElCard shadow="never" class="mb-4">
      <div class="flex items-center justify-between mb-2">
        <h3 class="text-base font-semibold">推广政策</h3>
        <span class="text-xs text-gray-400">规则版本 {{ revision ?? '—' }}</span>
      </div>
      <p class="text-sm text-gray-600 mb-3">
        新规则仅作用于后续事件，历史订单和已记录收益不会重新计算。
      </p>
      <ElForm label-width="210px" style="max-width: 1080px">
        <ElRow :gutter="16">
          <ElCol v-for="f in policyFields" :key="f.key" :xs="24" :sm="12" :md="8">
            <ElFormItem :label="f.label">
              <ElInputNumber
                v-model="form[f.key]"
                :min="f.min"
                :max="f.max"
                :step="1"
                controls-position="right"
                style="width: 100%"
              />
            </ElFormItem>
          </ElCol>
        </ElRow>
        <ElFormItem>
          <ElButton type="primary" :loading="savingPolicy" @click="savePolicy">保存政策</ElButton>
        </ElFormItem>
      </ElForm>
    </ElCard>

    <!-- 提现 / 奖励申请 -->
    <ElCard shadow="never" class="mb-4">
      <div class="flex items-center justify-between mb-2">
        <h3 class="text-base font-semibold">提现 / 奖励申请</h3>
        <span class="text-xs text-gray-400">共 {{ claims.length }} 条</span>
      </div>
      <p class="text-sm text-gray-600 mb-3">
        核对真实收款账户后线下付款，再登记付款凭据；审核通过不会自动转账。
      </p>
      <ElTable :data="claims" size="small" border empty-text="暂无提现记录">
        <ElTableColumn label="用户名" min-width="120">
          <template #default="{ row }">{{ row.username || row.user_id || '—' }}</template>
        </ElTableColumn>
        <ElTableColumn label="类型" width="100">
          <template #default="{ row }">{{ unitLabel(row.unit) }}</template>
        </ElTableColumn>
        <ElTableColumn label="金额 / 积分" width="120" align="right">
          <template #default="{ row }">{{ claimAmount(row) }}</template>
        </ElTableColumn>
        <ElTableColumn label="收款信息" min-width="200">
          <template #default="{ row }">
            <template v-if="row.data?.account?.account">
              <div>{{ payoutMethod(row.data.account.method) }}</div>
              <div>{{ row.data.account.name }}</div>
              <div class="break-all">{{ row.data.account.account }}</div>
              <div v-if="row.data.account.bank" class="text-xs text-gray-400">
                {{ row.data.account.bank }}
              </div>
            </template>
            <span v-else class="text-gray-400">—</span>
          </template>
        </ElTableColumn>
        <ElTableColumn label="状态" width="100">
          <template #default="{ row }">
            <ElTag :type="statusType(String(row.status || ''))" size="small">
              {{ statusLabel(String(row.status || '')) }}
            </ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="申请时间" width="150">
          <template #default="{ row }">{{ time(row.created_at) }}</template>
        </ElTableColumn>
        <ElTableColumn label="处理说明" min-width="160">
          <template #default="{ row }">
            <span class="text-xs text-gray-600">{{ row.data?.note || '—' }}</span>
          </template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="230">
          <template #default="{ row }">
            <ElButton
              v-if="row.status === 'requested'"
              size="small"
              type="primary"
              @click="openClaim(row, 'approve')"
            >
              通过
            </ElButton>
            <ElButton
              v-if="row.status === 'approved'"
              size="small"
              type="primary"
              @click="openClaim(row, 'paid')"
            >
              登记已付款
            </ElButton>
            <ElButton
              v-if="['requested', 'approved'].includes(String(row.status))"
              size="small"
              type="danger"
              @click="openClaim(row, 'reject')"
            >
              拒绝
            </ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>

    <!-- 咨询 / 线索 -->
    <ElCard shadow="never" class="mb-4">
      <div class="flex items-center justify-between mb-2">
        <h3 class="text-base font-semibold">咨询 / 线索</h3>
        <span class="text-xs text-gray-400">共 {{ enquiries.length }} 条</span>
      </div>
      <ElTable :data="enquiries" size="small" border empty-text="暂无咨询记录">
        <ElTableColumn label="用户名" min-width="120">
          <template #default="{ row }">{{ row.username || row.user_id || '—' }}</template>
        </ElTableColumn>
        <ElTableColumn label="品牌 / 公司" min-width="140">
          <template #default="{ row }">{{ row.data?.brand || '—' }}</template>
        </ElTableColumn>
        <ElTableColumn label="联系方式" min-width="160">
          <template #default="{ row }">
            <span class="break-all">{{ row.data?.contact || '—' }}</span>
          </template>
        </ElTableColumn>
        <ElTableColumn label="内容摘要" min-width="240">
          <template #default="{ row }">
            <ElTooltip
              :content="String(row.data?.request || '—')"
              placement="top"
              :show-after="300"
            >
              <span>{{ excerpt(row.data?.request, 60) }}</span>
            </ElTooltip>
          </template>
        </ElTableColumn>
        <ElTableColumn label="状态" width="100">
          <template #default="{ row }">
            <ElTag :type="statusType(String(row.status || ''))" size="small">
              {{ statusLabel(String(row.status || '')) }}
            </ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="时间" width="150">
          <template #default="{ row }">{{ time(row.created_at) }}</template>
        </ElTableColumn>
        <ElTableColumn label="处理说明" min-width="160">
          <template #default="{ row }">
            <span class="text-xs text-gray-600">{{ row.data?.reply || '—' }}</span>
          </template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="230">
          <template #default="{ row }">
            <ElButton
              v-if="row.status === 'new'"
              size="small"
              @click="openEnquiry(row, 'contacted')"
            >
              标记已联系
            </ElButton>
            <ElButton
              v-if="!['completed', 'closed'].includes(String(row.status))"
              size="small"
              type="primary"
              @click="openEnquiry(row, 'completed')"
            >
              标记已处理
            </ElButton>
            <ElButton
              v-if="row.status !== 'closed'"
              size="small"
              type="danger"
              @click="openEnquiry(row, 'closed')"
            >
              关闭
            </ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>

    <!-- 金额 / 积分概况 -->
    <ElCard shadow="never" class="mb-4">
      <h3 class="text-base font-semibold mb-3">金额与积分概况</h3>
      <div class="text-sm text-gray-500 mb-2">现金收益</div>
      <ElRow :gutter="12">
        <ElCol v-for="c in cashCards" :key="c.label" :xs="12" :sm="8" :md="6">
          <div class="border rounded p-3 mb-3">
            <div class="text-sm text-gray-500">{{ c.label }}</div>
            <div class="text-lg font-semibold mt-1">{{ c.value }}</div>
          </div>
        </ElCol>
      </ElRow>
      <div class="text-sm text-gray-500 mb-2">积分收益</div>
      <ElRow :gutter="12">
        <ElCol v-for="c in pointsCards" :key="c.label" :xs="12" :sm="8" :md="6">
          <div class="border rounded p-3 mb-3">
            <div class="text-sm text-gray-500">{{ c.label }}</div>
            <div class="text-lg font-semibold mt-1">{{ c.value }}</div>
          </div>
        </ElCol>
      </ElRow>
      <p class="text-xs text-gray-400">
        现金收益以实际收款为准，退款会扣回相应收益；提现记录见上方列表。
      </p>
    </ElCard>

    <!-- 提现审核弹窗 -->
    <ElDialog v-model="claimDialog.visible" :title="claimTitle" width="520px">
      <p class="text-sm text-gray-600 mb-3">{{ claimHint }}</p>
      <ElInput
        v-model="claimDialog.note"
        type="textarea"
        :rows="4"
        maxlength="2000"
        show-word-limit
        placeholder="审核说明 / 付款流水与凭据（必填）"
      />
      <template #footer>
        <ElButton @click="claimDialog.visible = false">取消</ElButton>
        <ElButton type="primary" :loading="savingClaim" @click="submitClaim">提交</ElButton>
      </template>
    </ElDialog>

    <!-- 咨询处理弹窗 -->
    <ElDialog v-model="enquiryDialog.visible" title="处理需求" width="540px">
      <ElForm label-width="90px">
        <ElFormItem label="状态">
          <ElSelect v-model="enquiryDialog.status" style="width: 100%">
            <ElOption label="已联系" value="contacted" />
            <ElOption label="已完成" value="completed" />
            <ElOption label="已关闭" value="closed" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="处理说明">
          <ElInput
            v-model="enquiryDialog.reply"
            type="textarea"
            :rows="4"
            maxlength="2000"
            show-word-limit
            placeholder="回复或处理说明（必填，用户可见）"
          />
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="enquiryDialog.visible = false">取消</ElButton>
        <ElButton type="primary" :loading="savingEnquiry" @click="submitEnquiry">提交</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf from '@/api/qianfilm'
  import { money, statusLabel, statusType, time } from '@/utils/admin'

  defineOptions({ name: 'AdminPromotion' })

  const loading = ref(false)
  const savingPolicy = ref(false)
  const promotion = ref<Record<string, any> | null>(null)
  const revision = ref<number | null>(null)

  /** 推广政策数值字段（对齐 AdminView policyLabels / 后端 PromoSetPolicy） */
  const policyFields = [
    { key: 'firstPurchaseBonusPercent', label: '首充加赠 %', min: 0, max: 100 },
    { key: 'firstPurchaseHours', label: '首充窗口小时', min: 0, max: 720 },
    { key: 'referralFixedCredits', label: '普通付费奖励积分', min: 0, max: 10000 },
    { key: 'superReferralFixedCredits', label: '超级付费奖励积分', min: 0, max: 10000 },
    { key: 'referralUsagePercent', label: '普通消费返奖 %', min: 0, max: 100 },
    { key: 'superReferralUsagePercent', label: '超级消费返奖 %', min: 0, max: 100 },
    { key: 'directCashPercent', label: '直接现金返佣 %', min: 0, max: 100 },
    { key: 'indirectCashPercent', label: '二级现金返佣 %', min: 0, max: 100 },
    { key: 'partnerBonusFen', label: '平台邀请平台奖励（分）', min: 0, max: 100000 },
    { key: 'partnerSuperBonusFen', label: '平台邀请超级奖励（分）', min: 0, max: 100000 },
    { key: 'superPartnerBonusFen', label: '超级邀请平台奖励（分）', min: 0, max: 100000 },
    { key: 'superSuperBonusFen', label: '超级邀请超级奖励（分）', min: 0, max: 100000 },
    { key: 'observationDays', label: '现金观察期天数', min: 0, max: 365 },
    { key: 'withdrawalDay', label: '每月领取日', min: 1, max: 28 },
    { key: 'freeSuperThreshold', label: '免费升级有效邀请人数', min: 1, max: 10000 }
  ]

  const form = reactive<Record<string, number>>({})

  const claims = computed<any[]>(() => promotion.value?.claims || [])
  const enquiries = computed<any[]>(() => promotion.value?.enquiries || [])

  const unitLabel = (unit: unknown) => (unit === 'cash' ? '现金提现' : '积分领取')

  const claimAmount = (row: any) =>
    row.unit === 'cash' ? money(row.amount) : `${Number(row.amount ?? 0)} 积分`

  const PAYOUT_METHODS: Record<string, string> = {
    alipay: '支付宝',
    wechat: '微信',
    bank: '银行卡'
  }
  const payoutMethod = (value: unknown) =>
    PAYOUT_METHODS[String(value ?? '')] || String(value ?? '')

  function excerpt(value: unknown, max = 60) {
    const s = String(value ?? '').trim()
    if (!s) return '—'
    return s.length > max ? s.slice(0, max) + '…' : s
  }

  /** 收益概况：优先取接口返回的 cash / points 余额，缺省时按申请记录汇总 */
  function balanceCards(unit: 'cash' | 'points') {
    const fmt = (n: number) => (unit === 'cash' ? money(n) : `${n} 积分`)
    const raw = promotion.value?.[unit]
    if (raw && typeof raw === 'object') {
      return [
        {
          label: unit === 'cash' ? '现金收益总额' : '积分收益总额',
          value: fmt(Number(raw.total || 0))
        },
        { label: '观察期待确认', value: fmt(Number(raw.pending || 0)) },
        { label: unit === 'cash' ? '可提现' : '可领取', value: fmt(Number(raw.available || 0)) },
        { label: '已领取', value: fmt(Number(raw.claimed || 0)) }
      ]
    }
    const list = claims.value.filter((c: any) => (c.unit || 'cash') === unit)
    const sum = (statuses: string[]) =>
      list
        .filter((c: any) => statuses.includes(String(c.status || '')))
        .reduce((total: number, c: any) => total + Number(c.amount || 0), 0)
    return [
      { label: '申请总额', value: fmt(sum(['requested', 'approved', 'paid'])) },
      { label: '待审核', value: fmt(sum(['requested'])) },
      { label: '已批准待付款', value: fmt(sum(['approved'])) },
      { label: '已付款', value: fmt(sum(['paid'])) }
    ]
  }

  const cashCards = computed(() => balanceCards('cash'))
  const pointsCards = computed(() => balanceCards('points'))

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.promotion()
      promotion.value = data
      revision.value = data?.policyRevision ?? null
      for (const f of policyFields) form[f.key] = Number(data?.policy?.[f.key] ?? 0)
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  async function savePolicy() {
    savingPolicy.value = true
    try {
      const payload: Record<string, number> = { revision: Number(revision.value ?? 0) }
      for (const f of policyFields) payload[f.key] = Number(form[f.key] ?? 0)
      await qf.promotionAction('policy', payload)
      ElMessage.success('推广政策已保存')
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      savingPolicy.value = false
    }
  }

  // ---------- 提现审核（approve / reject / paid） ----------
  const claimDialog = reactive({ visible: false, id: '', action: 'approve', note: '' })
  const savingClaim = ref(false)

  const CLAIM_TITLES: Record<string, string> = {
    approve: '批准提现',
    reject: '驳回提现',
    paid: '登记已付款'
  }
  const CLAIM_HINTS: Record<string, string> = {
    approve: '核对收款账户后批准；批准只改变状态，不会自动转账。',
    reject: '驳回后用户可重新申请，请填写驳回原因。',
    paid: '请填写实际付款流水与凭据说明，便于后续对账。'
  }
  const claimTitle = computed(() => CLAIM_TITLES[claimDialog.action] || '审核提现')
  const claimHint = computed(() => CLAIM_HINTS[claimDialog.action] || '')

  function openClaim(row: any, action: string) {
    claimDialog.id = String(row.id || '')
    claimDialog.action = action
    claimDialog.note = ''
    claimDialog.visible = true
  }

  async function submitClaim() {
    const note = claimDialog.note.trim()
    if (!note) {
      ElMessage.warning('请填写审核说明')
      return
    }
    savingClaim.value = true
    try {
      await qf.promotionAction('claims', { note, action: claimDialog.action }, claimDialog.id)
      ElMessage.success('已保存')
      claimDialog.visible = false
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '操作失败')
    } finally {
      savingClaim.value = false
    }
  }

  // ---------- 咨询 / 线索处理（contacted / completed / closed） ----------
  const enquiryDialog = reactive({ visible: false, id: '', status: 'contacted', reply: '' })
  const savingEnquiry = ref(false)

  function openEnquiry(row: any, status: string) {
    enquiryDialog.id = String(row.id || '')
    enquiryDialog.status = status
    enquiryDialog.reply = String(row.data?.reply || '')
    enquiryDialog.visible = true
  }

  async function submitEnquiry() {
    const reply = enquiryDialog.reply.trim()
    if (!reply) {
      ElMessage.warning('请填写处理说明')
      return
    }
    savingEnquiry.value = true
    try {
      await qf.promotionAction(
        'enquiries',
        { status: enquiryDialog.status, reply },
        enquiryDialog.id
      )
      ElMessage.success('已保存')
      enquiryDialog.visible = false
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '操作失败')
    } finally {
      savingEnquiry.value = false
    }
  }

  onMounted(load)
</script>
