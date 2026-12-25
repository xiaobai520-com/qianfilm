<!-- 总览：运营数据卡片 + 图表 + 账号策略 + 当前模型 -->
<template>
  <div class="admin-page p-4" v-loading="loading">
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">总览</h2>
        <p class="text-sm text-gray-500">用户、收费、模型消耗与运营状态</p>
      </div>
      <ElSpace>
        <ElButton tag="a" href="/" target="_blank">打开创作工作台</ElButton>
        <ElButton :loading="loading" @click="load">刷新</ElButton>
      </ElSpace>
    </div>

    <ElRow :gutter="12" class="mb-4">
      <ElCol v-for="s in stats" :key="s.label" :xs="12" :sm="8" :md="6">
        <ElCard shadow="never" class="mb-3">
          <div class="text-sm text-gray-500">{{ s.label }}</div>
          <div class="text-xl font-semibold mt-1">{{ s.value }}</div>
          <div v-if="s.detail" class="text-xs text-gray-400 mt-1">{{ s.detail }}</div>
        </ElCard>
      </ElCol>
    </ElRow>

    <!-- ── 配置地图 ── -->
    <ElCard shadow="never" class="mb-4">
      <template #header>
        <div>
          <span class="text-base font-semibold">配置地图</span>
          <p class="text-xs text-gray-500 mt-1">
            先看这里，再按分类进对应页面；不用在十几个菜单里来回找。
          </p>
        </div>
      </template>
      <ElRow :gutter="12">
        <ElCol v-for="item in configMap" :key="item.to" :xs="24" :sm="12" :md="8" :lg="6">
          <RouterLink :to="item.to" class="config-link">
            <div class="font-medium">{{ item.title }}</div>
            <div class="text-xs text-gray-500 mt-1">{{ item.desc }}</div>
          </RouterLink>
        </ElCol>
      </ElRow>
    </ElCard>

    <!-- ── 图表 ── -->
    <ElCard shadow="never" class="mb-4">
      <template #header>
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="flex items-center gap-2">
            <span class="text-base font-semibold">近 {{ chartDays }} 天任务与新增用户</span>
            <ElTag v-if="fallback" type="warning" size="small" effect="plain">
              旧后端：按最近 100 条任务估算
            </ElTag>
          </div>
          <ElRadioGroup v-model="chartDays" size="small" @change="loadCharts">
            <ElRadioButton :value="7">7 天</ElRadioButton>
            <ElRadioButton :value="14">14 天</ElRadioButton>
            <ElRadioButton :value="30">30 天</ElRadioButton>
          </ElRadioGroup>
        </div>
      </template>
      <EChart :option="trendOption" height="300px" />
    </ElCard>

    <ElRow :gutter="12" class="mb-4">
      <ElCol :xs="24" :md="12">
        <ElCard shadow="never" class="mb-4">
          <template #header>
            <span class="text-base font-semibold">任务类型分布</span>
          </template>
          <EChart :option="kindOption" height="300px" />
        </ElCard>
      </ElCol>
      <ElCol :xs="24" :md="12">
        <ElCard shadow="never" class="mb-4">
          <template #header>
            <span class="text-base font-semibold">任务状态分布</span>
          </template>
          <EChart :option="statusOption" height="300px" />
        </ElCard>
      </ElCol>
    </ElRow>

    <ElCard shadow="never" class="mb-4">
      <h3 class="text-base font-semibold mb-3">账号与权限</h3>
      <p class="text-sm text-gray-600 mb-2">
        管理员免积分，不受应用账号额度限制；普通用户按可用积分调用收费模型。
      </p>
      <ElSpace wrap>
        <ElTag :type="d?.auth?.registrationEnabled ? 'success' : 'info'">
          公开注册：{{ d?.auth?.registrationEnabled ? '已开启' : '已关闭' }}
        </ElTag>
        <ElTag :type="d?.auth?.guestEnabled ? 'success' : 'info'">
          guest 体验：{{ d?.auth?.guestEnabled ? '已开启' : '已关闭' }}
        </ElTag>
        <ElTag :type="d?.billingEnabled ? 'success' : 'warning'">
          收费：{{ d?.billingEnabled ? '已启用' : '未启用' }}
        </ElTag>
      </ElSpace>
    </ElCard>

    <ElCard shadow="never">
      <h3 class="text-base font-semibold mb-3">当前模型</h3>
      <ElRow :gutter="12">
        <ElCol v-for="m in models" :key="m.label" :xs="24" :sm="12" :md="6">
          <div class="border rounded p-3 mb-3">
            <div class="text-sm text-gray-500">{{ m.label }}</div>
            <div class="font-medium mt-1 break-all">{{ m.value || '未配置' }}</div>
          </div>
        </ElCol>
      </ElRow>
    </ElCard>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf from '@/api/qianfilm'
  import { bytes, kindLabel, money, statusLabel } from '@/utils/admin'
  import EChart from './EChart.vue'

  defineOptions({ name: 'AdminOverview' })

  /** 配置地图：把「什么配置在哪一页」固定写在总览里，避免后台菜单看起来一团乱。 */
  const configMap = [
    { title: '用户管理', desc: '账号、状态、项目/任务/作品与关注关系', to: '/admin-users/list' },
    { title: '生成任务', desc: '全站任务队列与失败原因', to: '/admin-users/jobs' },
    { title: '模型与密钥', desc: '文本 / 图片 / 视频 / 配音模型、API Key、网关地址', to: '/admin-models/providers' },
    { title: '一键创作', desc: '整剧 / 逐集的模型、积分与场景生图规则', to: '/admin-one-click/pricing' },
    { title: '画布创作', desc: '画布节点计费、模板、Agent Skills 和使用限制', to: '/admin-canvas/pricing' },
    { title: '功能开关', desc: '书目数据、小程序审核及全站额度', to: '/admin-models/features' },
    { title: '套餐权益', desc: '套餐、商品与价格、权益、虚拟道具 ID', to: '/admin-finance/pay' },
    { title: '支付记录', desc: '支付渠道、订单、退款与对账', to: '/admin-finance/billing' },
    { title: '积分赠送', desc: '会员每日积分与按量购买', to: '/admin-finance/credits' },
    { title: '推广与提现', desc: '推广政策、提现与奖励申请', to: '/admin-finance/promotion' },
    { title: '发票管理', desc: '用户开票申请与办理状态', to: '/admin-finance/invoices' },
    { title: '流水报表', desc: '收款 / 退款 / 积分消耗趋势', to: '/admin-finance/cashflow' },
    { title: '协议管理', desc: '用户协议、隐私协议的内容与更新', to: '/admin-system/legal' },
    { title: '版本管理', desc: '小程序 / 客户端安装包与发布', to: '/admin-system/app-versions' },
    { title: '操作记录', desc: '管理员操作审计', to: '/admin-system/audit' }
  ]

  /** 图表配色：和后台主色（#409eff）同一套调性，深浅错开 */
  const PALETTE = [
    '#5b8ff9',
    '#5ad8a6',
    '#f6bd16',
    '#e8684a',
    '#6dc8ec',
    '#9270ca',
    '#ff9d4d',
    '#269a99',
    '#ff99c3'
  ]

  const loading = ref(false)
  const d = ref<Record<string, any> | null>(null)
  const chartDays = ref(14)
  const fallback = ref(false)
  const daily = ref<Array<{ date: string; jobs: number; done: number; failed: number; signups: number }>>(
    []
  )
  const kinds = ref<Array<{ kind: string; count: number }>>([])
  const statuses = ref<Array<{ status: string; count: number }>>([])

  const stats = computed(() => {
    const v = d.value
    if (!v) return []
    return [
      { label: '用户数', value: String(v.users ?? 0), detail: '赠送与返奖规则在推广管理中配置' },
      { label: '项目数', value: String(v.projects ?? 0), detail: '' },
      { label: '执行中任务', value: String(v.activeJobs ?? 0), detail: '' },
      { label: '素材存储', value: bytes(v.mediaBytes), detail: '' },
      { label: '已收款', value: money(v.receivedFen), detail: '' },
      { label: '已退款', value: money(v.refundedFen), detail: '' },
      { label: '待处理退款', value: String(v.pendingRefunds ?? 0), detail: '' },
      { label: '收费状态', value: v.billingEnabled ? '已启用' : '未启用', detail: '' }
    ]
  })

  const models = computed(() => {
    const p = d.value?.providers || {}
    return [
      { label: '文本模型', value: p.textModel },
      { label: '图片模型', value: p.imageModel },
      { label: '视频模型', value: p.videoModel },
      { label: '配音模型', value: p.speechModel }
    ]
  })

  /** 横轴只显示「月-日」，鼠标悬浮再看完整日期与数值 */
  const dates = computed(() => daily.value.map((d) => d.date.slice(5)))

  const trendOption = computed(() => {
    const series: any[] = [
      {
        name: '已完成',
        type: 'bar',
        stack: 'jobs',
        barMaxWidth: 22,
        itemStyle: { color: PALETTE[1], borderRadius: [0, 0, 0, 0] },
        data: daily.value.map((d) => d.done)
      },
      {
        name: '失败',
        type: 'bar',
        stack: 'jobs',
        barMaxWidth: 22,
        itemStyle: { color: PALETTE[3] },
        data: daily.value.map((d) => d.failed)
      },
      {
        name: '其他',
        type: 'bar',
        stack: 'jobs',
        barMaxWidth: 22,
        itemStyle: { color: '#c8d3e0', borderRadius: [4, 4, 0, 0] },
        data: daily.value.map((d) => Math.max(0, d.jobs - d.done - d.failed))
      }
    ]
    if (!fallback.value) {
      series.push({
        name: '新增用户',
        type: 'line',
        smooth: true,
        symbolSize: 6,
        itemStyle: { color: PALETTE[0] },
        lineStyle: { width: 2 },
        data: daily.value.map((d) => d.signups)
      })
    }
    return {
      color: PALETTE,
      tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
      legend: { top: 0, icon: 'roundRect', itemWidth: 10, itemHeight: 10 },
      grid: { left: 12, right: 16, top: 40, bottom: 8, containLabel: true },
      xAxis: {
        type: 'category',
        data: dates.value,
        axisTick: { show: false },
        axisLine: { lineStyle: { color: '#e5e7eb' } },
        axisLabel: { color: '#6b7280' }
      },
      yAxis: [
        {
          type: 'value',
          minInterval: 1,
          splitLine: { lineStyle: { color: '#f0f2f5' } },
          axisLabel: { color: '#6b7280' }
        }
      ],
      series
    }
  })

  const kindOption = computed(() => {
    const rows = kinds.value.slice(0, 8).map((k) => ({
      name: kindLabel(k.kind),
      value: Number(k.count) || 0
    }))
    const rest = kinds.value.slice(8).reduce((sum, k) => sum + (Number(k.count) || 0), 0)
    if (rest > 0) rows.push({ name: '其他', value: rest })
    return {
      color: PALETTE,
      tooltip: { trigger: 'item', formatter: '{b}：{c} 个（{d}%）' },
      legend: {
        type: 'scroll',
        orient: 'vertical',
        right: 8,
        top: 'middle',
        icon: 'circle',
        itemWidth: 8,
        itemHeight: 8
      },
      series: [
        {
          type: 'pie',
          radius: ['45%', '68%'],
          center: ['38%', '52%'],
          avoidLabelOverlap: true,
          itemStyle: { borderColor: '#fff', borderWidth: 2 },
          label: { show: false },
          emphasis: { label: { show: true, fontSize: 13, fontWeight: 600, formatter: '{b}\n{c}' } },
          data: rows.length ? rows : [{ name: '暂无任务', value: 1, itemStyle: { color: '#eef1f6' } }]
        }
      ]
    }
  })

  const statusOption = computed(() => {
    const rows = statuses.value.map((s) => ({
      name: statusLabel(s.status),
      value: Number(s.count) || 0
    }))
    return {
      color: PALETTE,
      tooltip: { trigger: 'axis', axisPointer: { type: 'shadow' } },
      grid: { left: 12, right: 32, top: 16, bottom: 8, containLabel: true },
      xAxis: {
        type: 'value',
        minInterval: 1,
        splitLine: { lineStyle: { color: '#f0f2f5' } },
        axisLabel: { color: '#6b7280' }
      },
      yAxis: {
        type: 'category',
        inverse: true,
        data: rows.map((r) => r.name),
        axisTick: { show: false },
        axisLine: { lineStyle: { color: '#e5e7eb' } },
        axisLabel: { color: '#6b7280' }
      },
      series: [
        {
          type: 'bar',
          barMaxWidth: 18,
          itemStyle: {
            borderRadius: [0, 4, 4, 0],
            color: (p: any) => PALETTE[p.dataIndex % PALETTE.length]
          },
          label: { show: true, position: 'right', color: '#6b7280' },
          data: rows.length ? rows.map((r) => r.value) : [0]
        }
      ]
    }
  })

  /** 老后端没有 /admin/stats：用最近 100 条任务在本地凑一份，够看趋势 */
  function aggregate(jobs: any[], days: number) {
    const byDate = new Map<string, { jobs: number; done: number; failed: number; signups: number }>()
    const dayList: string[] = []
    const today = new Date()
    for (let i = days - 1; i >= 0; i--) {
      const dt = new Date(today.getFullYear(), today.getMonth(), today.getDate() - i)
      const key = `${dt.getFullYear()}-${String(dt.getMonth() + 1).padStart(2, '0')}-${String(dt.getDate()).padStart(2, '0')}`
      dayList.push(key)
      byDate.set(key, { jobs: 0, done: 0, failed: 0, signups: 0 })
    }
    const kindMap = new Map<string, number>()
    const statusMap = new Map<string, number>()
    jobs.forEach((j) => {
      const raw = String(j.created_at || j.createdAt || '')
      const key = raw.slice(0, 10)
      const row = byDate.get(key)
      if (row) {
        row.jobs += 1
        if (j.status === 'completed') row.done += 1
        if (j.status === 'failed') row.failed += 1
      }
      const kind = String(j.kind || 'unknown')
      kindMap.set(kind, (kindMap.get(kind) || 0) + 1)
      const st = String(j.status || 'unknown')
      statusMap.set(st, (statusMap.get(st) || 0) + 1)
    })
    return {
      daily: dayList.map((date) => ({ date, ...(byDate.get(date) as any) })),
      kinds: [...kindMap.entries()].map(([kind, count]) => ({ kind, count })),
      statuses: [...statusMap.entries()].map(([status, count]) => ({ status, count }))
    }
  }

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.dashboard()
      d.value = data
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
    await loadCharts()
  }

  async function loadCharts() {
    try {
      const { data } = await qf.stats(chartDays.value)
      daily.value = (data.daily as any[]) || []
      kinds.value = (data.kinds as any[]) || []
      statuses.value = (data.statuses as any[]) || []
      fallback.value = false
    } catch {
      // 后端还是旧版本（没有 /admin/stats）时不至于整页报错
      try {
        const { data: jobs } = await qf.jobs()
        const agg = aggregate(jobs || [], chartDays.value)
        daily.value = agg.daily
        kinds.value = agg.kinds
        statuses.value = agg.statuses
        fallback.value = true
      } catch {
        /* 图表区域留空即可 */
      }
    }
  }

  onMounted(load)
</script>

<style scoped>
  .config-link {
    display: block;
    margin-bottom: 12px;
    padding: 12px;
    border: 1px solid var(--el-border-color);
    border-radius: 8px;
    color: inherit;
    text-decoration: none;
    transition:
      border-color 0.2s,
      background-color 0.2s;
  }

  .config-link:hover {
    border-color: var(--el-color-primary);
    background: var(--el-fill-color-light);
  }
</style>
