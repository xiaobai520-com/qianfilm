<!-- 支付记录：支付渠道、退款审核、异常费用核对、订单对账 -->
<template>
  <div class="admin-page p-4">
    <!-- 1. 顶部工具条 -->
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">支付记录</h2>
        <p class="text-sm text-gray-500">支付渠道、退款审核、异常费用核对与订单对账</p>
      </div>
      <div class="flex items-center gap-2">
        <ElTag :type="enabled ? 'success' : 'info'">
          收费总开关：{{ enabled ? '已启用' : '未启用' }}
        </ElTag>
        <ElTag :type="overview?.xpayReady ? 'success' : 'danger'">
          小程序虚拟支付：{{ overview?.xpayReady ? '已配置' : '未配置' }}
        </ElTag>
        <ElTag :type="overview?.xpayPushReady ? 'success' : 'warning'">
          发货推送：{{ overview?.xpayPushReady ? '已配置' : '未配置' }}
        </ElTag>
        <ElButton size="small" :loading="loading" @click="load">刷新</ElButton>
      </div>
    </div>

    <!-- 2. 支付接入准备 -->
    <ElCard shadow="never" class="mb-4">
      <h3 class="text-base font-semibold mb-3">支付接入准备</h3>
      <ElRow :gutter="12">
        <ElCol v-for="c in readiness" :key="c.id" :xs="24" :sm="12" :md="8">
          <div class="border rounded p-3 mb-3">
            <div class="flex items-center justify-between mb-2">
              <span class="font-medium">{{ channelTitle(c.id) }}</span>
              <ElTag :type="c.configured ? 'success' : 'danger'" size="small">
                {{ c.configured ? '商户配置已完成' : '商户配置待完成' }}
              </ElTag>
            </div>
            <div class="text-sm text-gray-600">接口连通：{{ connectionLabel(c.connection) }}</div>
            <div class="text-sm text-gray-600">支付方式：{{ modeText(c.modes) }}</div>
            <div v-if="c.checkedAt" class="text-xs text-gray-400 mt-1">检查时间：{{ time(c.checkedAt) }}</div>
          </div>
        </ElCol>
      </ElRow>
      <p v-if="!readiness.length" class="text-sm text-gray-400">暂无支付渠道报告</p>
      <p class="text-xs text-gray-400 mt-1">接口连通不代表已开放收费，支付方式以最终开通结果为准。</p>
    </ElCard>

    <!-- 3. 小程序虚拟支付：下单凭据 + 发货推送 -->
    <ElCard v-if="xpay" shadow="never" class="mb-4">
      <template #header>
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h3 class="text-base font-semibold">小程序虚拟支付配置</h3>
            <p class="text-xs text-gray-500 mt-1">
              小程序内购买会员 / 积分走微信虚拟支付，和网页微信支付是两套配置。
            </p>
          </div>
          <div class="flex items-center gap-2">
            <ElTag :type="xpay.ready ? 'success' : 'danger'" size="small">
              下单：{{ xpay.ready ? '已就绪' : '未就绪' }}
            </ElTag>
            <ElTag :type="xpay.pushReady ? 'success' : 'warning'" size="small">
              发货推送：{{ xpay.pushReady ? '已就绪' : '未就绪' }}
            </ElTag>
          </div>
        </div>
      </template>

      <ElAlert v-if="!xpay.ready" type="warning" :closable="false" show-icon class="mb-3">
        <template #title>下单还缺：{{ xpayMissing.join('、') || '未知配置' }}</template>
        <p class="text-xs">
          现网环境填 WECHAT_XPAY_APP_KEY；沙箱环境填 WECHAT_XPAY_SANDBOX_APP_KEY。
          AppSecret 配置项是文件路径，不是密钥正文。
        </p>
      </ElAlert>
      <ElAlert v-if="!xpay.pushReady" type="warning" :closable="false" show-icon class="mb-3">
        <template #title>发货推送还缺：WECHAT_XPAY_PUSH_TOKEN</template>
        <p class="text-xs">必须和微信公众平台「开发管理 → 消息推送」里的 Token 完全一致。</p>
      </ElAlert>
      <ElAlert v-if="xpay.originError" type="error" :closable="false" show-icon class="mb-3">
        支付回调域名无效：{{ xpay.originError }}。请把 PAYMENT_PUBLIC_ORIGIN 改成
        https://qianfilm.yuanjet.com（只写域名，不要带路径）。
      </ElAlert>

      <ElRow :gutter="12">
        <ElCol :xs="24" :md="12">
          <div class="border rounded p-3 mb-3 text-sm">
            <div class="flex justify-between gap-3">
              <span class="text-gray-500">OfferID</span><span>{{ xpay.offerId || '未配置' }}</span>
            </div>
            <div class="flex justify-between gap-3 mt-2">
              <span class="text-gray-500">运行环境</span><span>{{ Number(xpay.env) === 1 ? '沙箱' : '现网' }}</span>
            </div>
            <div class="flex justify-between gap-3 mt-2">
              <span class="text-gray-500">小程序 AppID</span><span>{{ xpay.appId || '未配置' }}</span>
            </div>
            <div class="flex justify-between gap-3 mt-2">
              <span class="text-gray-500">AppSecret 文件</span>
              <span>{{ xpay.appSecretConfigured ? '已读取' : '未读取 / 路径错误' }}</span>
            </div>
            <div class="flex justify-between gap-3 mt-2">
              <span class="text-gray-500">现网 AppKey</span>
              <span>{{ xpay.appKeyConfigured ? '已配置' : '未配置' }}</span>
            </div>
            <div class="flex justify-between gap-3 mt-2">
              <span class="text-gray-500">沙箱 AppKey</span>
              <span>{{ xpay.sandboxKeyConfigured ? '已配置' : '未配置' }}</span>
            </div>
          </div>
        </ElCol>
        <ElCol :xs="24" :md="12">
          <div class="border rounded p-3 mb-3 text-sm">
            <div class="text-gray-500 mb-1">发货推送地址</div>
            <div class="flex items-center gap-2">
              <ElInput :model-value="xpay.pushUrl || '未配置 PAYMENT_PUBLIC_ORIGIN'" readonly />
              <ElButton size="small" :disabled="!xpay.pushUrl" @click="copyPushUrl">复制</ElButton>
            </div>
            <p class="text-xs text-gray-500 mt-2">
              这是微信 POST 回调地址，直接用浏览器打开会返回 401，属于正常现象。
              微信保存消息推送时会先发带 signature / timestamp / nonce / echostr 的 GET 校验，
              校验通过才会保存。
            </p>
            <p class="text-xs text-orange-500 mt-1">
              这里显示的域名必须和浏览器地址栏一致；不一致就是 PAYMENT_PUBLIC_ORIGIN / PUBLIC_ORIGIN 写错了。
            </p>
            <div class="flex justify-between gap-3 mt-2">
              <span class="text-gray-500">消息推送 Token</span>
              <span>{{ xpay.pushTokenConfigured ? '已配置' : '未配置' }}</span>
            </div>
            <div class="flex justify-between gap-3 mt-2">
              <span class="text-gray-500">消息格式 / 加密</span><span>JSON / 明文</span>
            </div>
          </div>
        </ElCol>
      </ElRow>

      <ElAlert type="info" :closable="false" class="mt-1">
        <p class="text-xs">OfferID、现网 AppKey：微信公众平台 → 小程序 → 虚拟支付 → 基本配置。</p>
        <p class="text-xs">推送 URL、Token：微信公众平台 → 开发管理 → 开发设置 → 消息推送。</p>
        <p class="text-xs">
          每个套餐还要在下方「商品与价格」里填写已发布的虚拟支付道具 ID，
          否则小程序下单会提示该套餐未接入虚拟支付。
        </p>
      </ElAlert>
    </ElCard>

    <!-- 5. 退款审核 -->
    <ElCard shadow="never" class="mb-4">
      <h3 class="text-base font-semibold mb-3">退款审核</h3>
      <ElTable :data="refunds" v-loading="loading" size="small" border>
        <ElTableColumn label="退款单号" min-width="190">
          <template #default="{ row }">
            <div>{{ row.id }}</div>
            <div v-if="row.data?.reason" class="text-xs text-gray-400">{{ row.data.reason }}</div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="订单号" min-width="190" show-overflow-tooltip>
          <template #default="{ row }">{{ row.order_id }}</template>
        </ElTableColumn>
        <ElTableColumn label="金额" width="110">
          <template #default="{ row }">{{ money(row.amount_fen) }}</template>
        </ElTableColumn>
        <ElTableColumn label="状态" width="110">
          <template #default="{ row }">
            <ElTag :type="statusType(row.status)" size="small">{{ statusLabel(row.status) }}</ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="申请时间" width="160">
          <template #default="{ row }">{{ time(row.created_at) }}</template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="210" fixed="right">
          <template #default="{ row }">
            <template v-if="row.status === 'requested'">
              <ElButton size="small" type="primary" :disabled="!enabled" @click="onRefund('approve', row.id)">
                批准
              </ElButton>
              <ElButton size="small" @click="onRefund('reject', row.id)">拒绝</ElButton>
            </template>
            <ElButton
              v-else-if="['processing', 'review', 'approved'].includes(row.status)"
              size="small"
              @click="onRefund('query', row.id)"
            >
              查状态
            </ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
      <p v-if="!refunds.length" class="text-sm text-gray-400 mt-2">暂无退款申请</p>
    </ElCard>

    <!-- 6. 异常费用核对 -->
    <ElCard shadow="never" class="mb-4">
      <h3 class="text-base font-semibold mb-3">异常费用核对</h3>
      <ElTable :data="reviewRows" v-loading="loading" size="small" border>
        <ElTableColumn label="任务编号" min-width="190" show-overflow-tooltip>
          <template #default="{ row }">{{ row.jobId }}</template>
        </ElTableColumn>
        <ElTableColumn label="标题" min-width="170">
          <template #default="{ row }">{{ row.title }}</template>
        </ElTableColumn>
        <ElTableColumn label="待核对积分" width="120">
          <template #default="{ row }">{{ row.credits }} 积分</template>
        </ElTableColumn>
        <ElTableColumn label="时间" width="160">
          <template #default="{ row }">{{ time(row.updatedAt) }}</template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="210" fixed="right">
          <template #default="{ row }">
            <ElButton size="small" type="primary" @click="onHold('settle', row.jobId)">结算</ElButton>
            <ElButton size="small" @click="onHold('release', row.jobId)">退回</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
      <p v-if="!reviewRows.length" class="text-sm text-gray-400 mt-2">暂无待核对费用</p>
    </ElCard>

    <!-- 7. 订单对账 -->
    <ElCard shadow="never" class="mb-4">
      <h3 class="text-base font-semibold mb-3">订单对账</h3>
      <p class="text-xs text-gray-400 mb-2">
        未支付订单从创建起超过 30 分钟会自动关闭（服务端定时任务每分钟检查一次）。
      </p>
      <ElTable :data="orders" v-loading="loading" size="small" border>
        <ElTableColumn label="订单号" min-width="200">
          <template #default="{ row }">
            <div>{{ row.id }}</div>
            <div class="text-xs text-gray-400">{{ row.user_id }}</div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="类型" width="120">
          <template #default="{ row }">{{ orderKind(row) }}</template>
        </ElTableColumn>
        <ElTableColumn label="金额" width="110">
          <template #default="{ row }">{{ money(row.total_fen) }}</template>
        </ElTableColumn>
        <ElTableColumn label="状态" width="110">
          <template #default="{ row }">
            <ElTag :type="statusType(row.status)" size="small">{{ statusLabel(row.status) }}</ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="创建时间" width="160">
          <template #default="{ row }">{{ time(row.created_at) }}</template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="130" fixed="right">
          <template #default="{ row }">
            <ElButton size="small" @click="onQueryOrder(row.id)">查询状态</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
      <p v-if="!orders.length" class="text-sm text-gray-400 mt-2">暂无订单</p>
    </ElCard>

  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox } from 'element-plus'
  import qf from '@/api/qianfilm'
  import { money, statusLabel, statusType, time } from '@/utils/admin'

  defineOptions({ name: 'AdminBilling' })

  /** 商品类型（与 AdminView 的 kindLabels 一致） */
  const PRODUCT_KIND_LABELS: Record<string, string> = {
    credits: '积分包',
    team: '团队会员',
    partner: '合伙人',
    membership: '会员'
  }

  const loading = ref(false)
  const overview = ref<Record<string, any> | null>(null)

  const enabled = computed(() => Boolean(overview.value?.billingEnabled ?? overview.value?.enabled ?? false))
  const readiness = computed<any[]>(() => overview.value?.readiness || [])
  const refunds = computed<any[]>(() => overview.value?.refunds || [])
  const orders = computed<any[]>(() => overview.value?.orders || [])
  const xpay = computed<Record<string, any> | null>(() => overview.value?.xpay || null)

  const xpayMissing = computed<string[]>(() => {
    const x = xpay.value
    if (!x) return []
    const out: string[] = []
    if (!x.offerId) out.push('WECHAT_XPAY_OFFER_ID')
    if (Number(x.env) === 1) {
      if (!x.sandboxKeyConfigured) out.push('WECHAT_XPAY_SANDBOX_APP_KEY')
    } else if (!x.appKeyConfigured) {
      out.push('WECHAT_XPAY_APP_KEY（现网 AppKey）')
    }
    if (!x.appId) out.push('WECHAT_MINI_APP_ID')
    if (!x.appSecretConfigured) out.push('WECHAT_MINI_APP_SECRET_FILE（文件是否存在/可读）')
    return out
  })

  async function copyPushUrl() {
    const url = String(xpay.value?.pushUrl || '')
    if (!url) return
    try {
      await navigator.clipboard.writeText(url)
      ElMessage.success('发货推送地址已复制')
    } catch {
      ElMessage.error('复制失败，请手动选择地址复制')
    }
  }

  /** 只展示 data.items 里还有 state === 'review' 的冻结记录（按条目展开） */
  const reviewRows = computed<any[]>(() => {
    const rows: any[] = []
    for (const hold of overview.value?.holds || []) {
      for (const item of hold?.data?.items || []) {
        if (item?.state !== 'review') continue
        rows.push({
          jobId: hold.job_id,
          title: item.label || item.title || item.kind || '待核对费用',
          credits: Number(item.credits || 0),
          updatedAt: hold.updated_at || hold.created_at
        })
      }
    }
    return rows
  })

  const channelTitle = (id: string) => (id === 'wechat' ? '微信支付' : id === 'alipay' ? '支付宝' : id)
  const connectionLabel = (v: string) =>
    v === 'verified' ? '只读接口验证通过' : v === 'failed' ? '接口验证待处理' : '接口验证待完成'
  const modeText = (modes: any) => (Array.isArray(modes) && modes.length ? modes.join(' / ') : '—')

  function orderKind(row: any) {
    const product = row?.data?.product || {}
    return PRODUCT_KIND_LABELS[product.kind] || product.name || '—'
  }

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.billingOverview()
      overview.value = data || null
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  // ---------- 账务操作（说明必填） ----------
  async function askNote(message: string): Promise<string | null> {
    try {
      const { value } = await ElMessageBox.prompt(message, '确认账务操作', {
        confirmButtonText: '提交',
        cancelButtonText: '取消',
        inputType: 'textarea',
        inputPlaceholder: '请填写说明与核对依据（必填）',
        inputValidator: (v: string) => (String(v || '').trim() ? true : '说明不能为空')
      })
      return String(value || '').trim()
    } catch {
      return null
    }
  }

  async function onRefund(action: string, id: string) {
    if (action === 'query') {
      try {
        await qf.refundAction(id, { action: 'query' })
        await load()
        ElMessage.success('状态已更新')
      } catch (e: any) {
        ElMessage.error(e?.message || '查询失败')
      }
      return
    }
    const note = await askNote(
      action === 'approve' ? '批准后将向支付渠道提交原路退款。' : '请依据渠道记录核对后提交。'
    )
    if (note === null) return
    try {
      await qf.refundAction(id, { action, note })
      await load()
      ElMessage.success('已提交')
    } catch (e: any) {
      ElMessage.error(e?.message || '提交失败')
    }
  }

  async function onHold(action: 'settle' | 'release', jobId: string) {
    const note = await askNote(
      action === 'settle' ? '确认已消费后按实际用量结算。' : '确认未消费后将已扣积分退回。'
    )
    if (note === null) return
    try {
      await qf.holdAction(jobId, { action, note })
      await load()
      ElMessage.success('已提交')
    } catch (e: any) {
      ElMessage.error(e?.message || '提交失败')
    }
  }

  // ---------- 订单对账 ----------
  async function onQueryOrder(id: string) {
    try {
      await qf.queryOrder(id)
      await load()
      ElMessage.success('状态已更新')
    } catch (e: any) {
      ElMessage.error(e?.message || '查询失败')
    }
  }

  onMounted(load)
</script>