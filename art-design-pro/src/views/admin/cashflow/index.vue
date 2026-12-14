<!-- 流水报表：收款 / 退款 / 积分消耗趋势 + 渠道构成 + 订单台账 -->
<template>
  <div class="admin-page p-4">
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">流水报表</h2>
        <p class="text-sm text-gray-500">
          收款按「已拿到支付流水号」的订单归日，退款按申请时间归日，积分消耗按账本归日；一律北京时间。
        </p>
      </div>
      <ElSpace>
        <ElButton :loading="loading" @click="load">刷新</ElButton>
        <ElButton :disabled="!rows.length" @click="exportCsv">导出明细 CSV</ElButton>
      </ElSpace>
    </div>

    <!-- 筛选 -->
    <ElCard shadow="never" class="mb-4">
      <div class="flex flex-wrap items-center gap-3">
        <ElSelect v-model="query.days" style="width: 130px" size="small" @change="reload">
          <ElOption v-for="d in DAY_OPTIONS" :key="d" :label="`最近 ${d} 天`" :value="d" />
        </ElSelect>
        <ElSelect v-model="query.kind" style="width: 110px" size="small" @change="reload">
          <ElOption label="日报" value="day" />
          <ElOption label="月报" value="month" />
          <ElOption label="明细" value="detail" />
        </ElSelect>
        <ElSelect v-model="query.channel" style="width: 120px" size="small" @change="reload">
          <ElOption label="全部渠道" value="" />
          <ElOption label="微信支付" value="wechat" />
          <ElOption label="支付宝" value="alipay" />
        </ElSelect>
        <ElSelect v-model="query.status" style="width: 130px" size="small" @change="reload">
          <ElOption label="全部状态" value="" />
          <ElOption label="已支付" value="paid" />
          <ElOption label="待支付" value="pending" />
          <ElOption label="已退款" value="refunded" />
          <ElOption label="部分退款" value="partially_refunded" />
          <ElOption label="已关闭" value="closed" />
        </ElSelect>
        <ElInput
          v-model="query.q"
          placeholder="订单号 / 支付流水号"
          clearable
          style="width: 220px"
          size="small"
          @keyup.enter="reload"
          @clear="reload"
        />
        <ElButton size="small" type="primary" @click="reload">查询</ElButton>
        <ElButton size="small" @click="reset">重置</ElButton>
      </div>
    </ElCard>

    <!-- 汇总卡片 -->
    <div class="grid grid-cols-2 md:grid-cols-3 xl:grid-cols-6 gap-3 mb-4">
      <ElCard v-for="k in cards" :key="k.label" shadow="never" body-class="!py-3">
        <div class="text-xs text-gray-500">{{ k.label }}</div>
        <div class="text-lg font-semibold mt-1" :class="k.danger ? 'text-red-500' : ''">
          {{ k.value }}
        </div>
        <div v-if="k.hint" class="text-xs text-gray-400 mt-0.5">{{ k.hint }}</div>
      </ElCard>
    </div>

    <div class="grid grid-cols-1 xl:grid-cols-3 gap-4 mb-4">
      <ElCard shadow="never" class="xl:col-span-2">
        <div class="flex items-center justify-between mb-2">
          <h3 class="text-base font-semibold">
            {{ query.kind === 'month' ? '月度流水趋势' : '每日流水趋势' }}
          </h3>
          <span class="text-xs text-gray-400">单位：元</span>
        </div>
        <EChart :option="trendOption" height="320px" />
      </ElCard>

      <ElCard shadow="never">
        <div class="flex items-center justify-between mb-2">
          <h3 class="text-base font-semibold">渠道构成</h3>
          <span class="text-xs text-gray-400">全量已收款</span>
        </div>
        <EChart :option="channelOption" height="320px" />
      </ElCard>
    </div>

    <!-- 台账明细 -->
    <ElCard shadow="never">
      <div class="flex items-center justify-between mb-3">
        <h3 class="text-base font-semibold">收款台账</h3>
        <span class="text-xs text-gray-400">
          共 {{ total }} 张订单 · 第 {{ query.page }} / {{ pages }} 页
        </span>
      </div>

      <ElTable :data="rows" v-loading="loading" size="small" border empty-text="该条件下没有订单">
        <ElTableColumn label="订单 / 支付流水" min-width="230">
          <template #default="{ row }">
            <div class="font-mono text-xs break-all">{{ row.id }}</div>
            <div class="font-mono text-xs text-gray-400 break-all">
              {{ row.providerTx || '— 无支付流水（未到账）' }}
            </div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="用户" width="130">
          <template #default="{ row }">
            <div class="break-all">{{ row.username || '—' }}</div>
            <div class="text-xs text-gray-400 break-all">{{ row.userId }}</div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="商品" min-width="160">
          <template #default="{ row }">
            <span class="text-xs">{{ row.product || '—' }}</span>
          </template>
        </ElTableColumn>
        <ElTableColumn label="渠道" width="90">
          <template #default="{ row }">{{ channelLabel(row.channel) }}</template>
        </ElTableColumn>
        <ElTableColumn label="金额" width="110" align="right">
          <template #default="{ row }">{{ money(row.totalFen) }}</template>
        </ElTableColumn>
        <ElTableColumn label="退款" width="100" align="right">
          <template #default="{ row }">
            <span :class="row.refundFen > 0 ? 'text-red-500' : 'text-gray-400'">
              {{ money(row.refundFen) }}
            </span>
          </template>
        </ElTableColumn>
        <ElTableColumn label="状态" width="100">
          <template #default="{ row }">
            <ElTag :type="statusType(String(row.status || ''))" size="small">
              {{ statusLabel(String(row.status || '')) }}
            </ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="支付时间" width="150">
          <template #default="{ row }">{{ time(row.paidAt || row.createdAt) }}</template>
        </ElTableColumn>
      </ElTable>

      <div class="flex items-center justify-end mt-3">
        <ElPagination
          v-model:current-page="query.page"
          :page-size="pageSize"
          :total="total"
          layout="prev, pager, next, jumper"
          background
          small
          @current-change="load"
        />
      </div>
    </ElCard>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf, { type Cashflow, type CashflowLedgerRow, type CashflowSeriesRow } from '@/api/qianfilm'
  import { money, statusLabel, statusType, time } from '@/utils/admin'
  import EChart from '../overview/EChart.vue'

  defineOptions({ name: 'AdminCashflow' })

  const DAY_OPTIONS = [7, 30, 90, 180, 365]

  const loading = ref(false)
  const data = ref<Cashflow | null>(null)
  const rows = ref<CashflowLedgerRow[]>([])
  const total = ref(0)
  const pageSize = ref(50)

  const query = reactive({
    days: 30,
    kind: 'day' as 'day' | 'month' | 'detail',
    channel: '',
    status: '',
    q: '',
    page: 1
  })

  const pages = computed(() => Math.max(1, Math.ceil(total.value / (pageSize.value || 50))))

  /** 图里用「元」，报表里全是分 */
  const yuan = (fen: number) => Number(((fen || 0) / 100).toFixed(2))

  const series = computed<CashflowSeriesRow[]>(() => {
    if (!data.value) return []
    if (query.kind === 'month' && data.value.monthly?.length) return data.value.monthly
    return data.value.series || []
  })

  const cards = computed(() => {
    const t = data.value?.totals
    if (!t) {
      return [
        { label: '收款', value: '¥0.00' },
        { label: '退款', value: '¥0.00' },
        { label: '净收入', value: '¥0.00' },
        { label: '积分消耗', value: '0' },
        { label: '订单数', value: '0' },
        { label: '客单价', value: '¥0.00' }
      ]
    }
    return [
      { label: '收款', value: money(t.incomeFen), hint: `最近 ${t.days} 天` },
      { label: '退款', value: money(t.refundFen), danger: t.refundFen > 0 },
      { label: '净收入', value: money(t.netFen), hint: '收款 − 退款' },
      { label: '积分消耗', value: `${t.credits}` },
      { label: '订单数', value: `${t.orders}` },
      { label: '客单价', value: money(t.avgOrderFen) }
    ]
  })

  const trendOption = computed(() => {
    const list = series.value
    return {
      grid: { left: 56, right: 24, top: 40, bottom: 34 },
      tooltip: { trigger: 'axis', valueFormatter: (v: number) => `¥${Number(v).toFixed(2)}` },
      legend: { data: ['收款', '退款', '净收入'], top: 6, icon: 'roundRect', itemHeight: 8 },
      xAxis: {
        type: 'category',
        data: list.map((r) => r.date),
        axisLabel: { fontSize: 11, color: '#8c8c8c' },
        axisLine: { lineStyle: { color: '#e5e7eb' } }
      },
      yAxis: {
        type: 'value',
        axisLabel: { fontSize: 11, color: '#8c8c8c', formatter: (v: number) => `¥${v}` },
        splitLine: { lineStyle: { color: '#f0f0f0' } }
      },
      series: [
        {
          name: '收款',
          type: 'bar',
          barMaxWidth: 22,
          itemStyle: { color: '#3b82f6', borderRadius: [3, 3, 0, 0] },
          data: list.map((r) => yuan(r.incomeFen))
        },
        {
          name: '退款',
          type: 'bar',
          barMaxWidth: 22,
          itemStyle: { color: '#f97316', borderRadius: [3, 3, 0, 0] },
          data: list.map((r) => yuan(r.refundFen))
        },
        {
          name: '净收入',
          type: 'line',
          smooth: true,
          symbolSize: 5,
          lineStyle: { width: 2, color: '#10b981' },
          itemStyle: { color: '#10b981' },
          data: list.map((r) => yuan(r.netFen))
        }
      ]
    }
  })

  const channelOption = computed(() => {
    const list = (data.value?.channels || []).map((c) => ({
      name: channelLabel(c.channel),
      value: yuan(c.amount)
    }))
    return {
      tooltip: { trigger: 'item', valueFormatter: (v: number) => `¥${Number(v).toFixed(2)}` },
      legend: { bottom: 0, icon: 'circle', itemHeight: 8 },
      color: ['#3b82f6', '#10b981', '#f59e0b', '#8b5cf6', '#94a3b8'],
      series: [
        {
          type: 'pie',
          radius: ['45%', '68%'],
          center: ['50%', '45%'],
          avoidLabelOverlap: true,
          label: { formatter: '{b}\n{d}%', fontSize: 11 },
          data: list.length ? list : [{ name: '暂无收款', value: 1 }]
        }
      ]
    }
  })

  const channelLabel = (c: string) => {
    if (!c || c === 'unknown') return '未知渠道'
    if (c === 'wechat') return '微信支付'
    if (c === 'alipay') return '支付宝'
    return c
  }

  async function load() {
    loading.value = true
    try {
      const { data: res } = await qf.cashflow({
        days: query.days,
        kind: query.kind,
        channel: query.channel || undefined,
        status: query.status || undefined,
        q: query.q.trim() || undefined,
        page: query.page
      })
      data.value = res
      rows.value = Array.isArray(res?.rows) ? res.rows : []
      total.value = Number(res?.total || 0)
      pageSize.value = Number(res?.pageSize || 50)
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  /** 改筛选条件 → 回到第 1 页 */
  function reload() {
    query.page = 1
    load()
  }

  function reset() {
    query.days = 30
    query.kind = 'day'
    query.channel = ''
    query.status = ''
    query.q = ''
    reload()
  }

  /** 导出当前页台账为 CSV（加 BOM，Excel 打开不乱码） */
  function exportCsv() {
    const head = ['订单号', '支付流水号', '用户', '用户ID', '商品', '渠道', '金额(元)', '退款(元)', '状态', '支付时间']
    const lines = [head.join(',')]
    for (const r of rows.value) {
      const cells = [
        r.id,
        r.providerTx,
        r.username,
        r.userId,
        r.product,
        channelLabel(r.channel),
        ((r.totalFen || 0) / 100).toFixed(2),
        ((r.refundFen || 0) / 100).toFixed(2),
        statusLabel(String(r.status || '')),
        r.paidAt || r.createdAt
      ]
      lines.push(
        cells
          .map((v) => {
            const s = String(v ?? '')
            return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s
          })
          .join(',')
      )
    }
    const stamp = new Date().toISOString().slice(0, 10)
    const blob = new Blob(['\ufeff' + lines.join('\r\n')], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `流水台账-${query.days}天-第${query.page}页-${stamp}.csv`
    a.click()
    URL.revokeObjectURL(url)
    ElMessage.success('已导出当前页，翻页后可再导出其它页')
  }

  onMounted(load)
</script>
