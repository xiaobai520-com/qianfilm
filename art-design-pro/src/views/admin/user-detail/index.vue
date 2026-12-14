<!-- 用户详情：只读查看资料、积分、任务、项目、作品与关注关系 -->
<template>
  <div class="admin-page p-4" v-loading="loading">
    <div class="flex items-center justify-between mb-4">
      <div class="flex items-center gap-3">
        <ElButton @click="back">返回用户列表</ElButton>
        <div>
          <h2 class="text-lg font-semibold">{{ profile?.displayName || profile?.username || '用户详情' }}</h2>
          <p class="text-sm text-gray-500">{{ profile?.username }} · {{ profile?.id }}</p>
        </div>
      </div>
      <ElButton :loading="loading" @click="loadProfile">刷新</ElButton>
    </div>

    <ElAlert v-if="loadError" :title="loadError" type="error" :closable="false" class="mb-3" />

    <template v-if="profile">
      <ElRow :gutter="12" class="mb-4">
        <ElCol v-for="s in statCards" :key="s.label" :xs="12" :sm="8" :md="4">
          <ElCard shadow="never" class="mb-3">
            <div class="text-sm text-gray-500">{{ s.label }}</div>
            <div class="text-xl font-semibold mt-1">{{ s.value }}</div>
          </ElCard>
        </ElCol>
      </ElRow>

      <ElCard shadow="never" class="mb-4">
        <ElDescriptions :column="3" border size="small">
          <ElDescriptionsItem label="昵称">{{ profile.displayName || '—' }}</ElDescriptionsItem>
          <ElDescriptionsItem label="账号">{{ profile.username }}</ElDescriptionsItem>
          <ElDescriptionsItem label="角色">
            <ElTag :type="profile.isAdmin ? 'warning' : 'info'" size="small">
              {{ profile.isAdmin ? '管理员' : profile.isGuest ? '体验账号' : '普通用户' }}
            </ElTag>
          </ElDescriptionsItem>
          <ElDescriptionsItem label="手机号">{{ profile.phone || '未绑定' }}</ElDescriptionsItem>
          <ElDescriptionsItem label="Bonnie 关联">
            <ElTag :type="profile.bonnieBound ? 'success' : 'info'" size="small">
              {{ profile.bonnieBound ? '已关联' : '未关联' }}
            </ElTag>
          </ElDescriptionsItem>
          <ElDescriptionsItem label="共享积分">
            <ElTag :type="profile.bonnieWallet ? 'success' : 'info'" size="small">
              {{ profile.bonnieWallet ? '使用 Bonnie 余额' : '待关联 Bonnie' }}
            </ElTag>
          </ElDescriptionsItem>
          <ElDescriptionsItem label="可用积分">
            <template v-if="credits.error">{{ credits.error }}</template>
            <template v-else>{{ credits.available }}（只读）</template>
          </ElDescriptionsItem>
          <ElDescriptionsItem label="冻结积分">{{ credits.error ? '—' : credits.held }}</ElDescriptionsItem>
          <ElDescriptionsItem
            v-if="credits.source === 'bonnie' && (credits.localAvailable > 0 || credits.localHeld > 0)"
            label="本地旧账本"
            :span="2"
          >
            历史余额 {{ credits.localAvailable }}<span v-if="credits.localHeld"> · 历史冻结 {{ credits.localHeld }}</span>（仅供对账）
          </ElDescriptionsItem>
          <ElDescriptionsItem label="注册时间">{{ time(profile.createdAt) }}</ElDescriptionsItem>
          <ElDescriptionsItem label="状态">
            <ElTag :type="profile.disabled ? 'danger' : 'success'" size="small">
              {{ profile.disabled ? '已停用' : '正常' }}
            </ElTag>
          </ElDescriptionsItem>
          <ElDescriptionsItem label="简介" :span="2">{{ profile.bio || '—' }}</ElDescriptionsItem>
        </ElDescriptions>
        <p class="text-xs text-gray-500 mt-2">积分仅作查看；后台不提供手工加/减积分。共享积分账号的可用/冻结来自 Bonnie 实时余额。</p>
      </ElCard>

      <ElCard v-if="modelAccess" shadow="never" class="mb-4">
        <template #header>
          <div class="flex items-center justify-between flex-wrap gap-2">
            <strong>实际模型权限</strong>
            <RouterLink to="/admin-finance/pay" class="text-primary">打开支付配置</RouterLink>
          </div>
        </template>
        <ElDescriptions :column="2" size="small" border class="mb-3">
          <ElDescriptionsItem label="生效档位">
            {{ modelAccess.source === 'admin' ? '管理员' : modelAccess.source === 'free' ? '免费档' : modelAccess.membership?.name || modelAccess.source }}
            <span v-if="modelAccess.membership?.active && modelAccess.source !== 'admin'" class="text-gray-500">
              · {{ time(modelAccess.membership.endsAt) }} 到期
            </span>
          </ElDescriptionsItem>
          <ElDescriptionsItem label="视频清晰度上限">{{ modelAccess.maxResolution || '不限' }}</ElDescriptionsItem>
          <ElDescriptionsItem label="整剧 / 逐集默认">{{ modelAccess.storyText || '—' }} · {{ modelAccess.storyImage || '—' }}</ElDescriptionsItem>
          <ElDescriptionsItem label="画布默认">{{ modelAccess.canvasText || '—' }} · {{ modelAccess.canvasImage || '—' }}</ElDescriptionsItem>
          <ElDescriptionsItem label="配音模型">{{ modelAccess.speech || '—' }}</ElDescriptionsItem>
        </ElDescriptions>
        <ElTable :data="modelAccess.video" size="small" border empty-text="当前没有启用的视频模型">
          <ElTableColumn label="视频模型" prop="model" min-width="185" />
          <ElTableColumn label="整剧 / 逐集" min-width="115">
            <template #default="{ row }">{{ row.story.join(' / ') || '—' }}</template>
          </ElTableColumn>
          <ElTableColumn label="画布" min-width="115">
            <template #default="{ row }">{{ row.canvas.join(' / ') || '—' }}</template>
          </ElTableColumn>
          <ElTableColumn label="说明" min-width="155">
            <template #default="{ row }">{{ row.reason || (row.story.length && row.canvas.length ? '两个工作区均可用' : '仅显示已有可用档位的工作区') }}</template>
          </ElTableColumn>
        </ElTable>
      </ElCard>

      <ElCard shadow="never">
        <ElTabs v-model="tab" @tab-change="loadTab(true)">
          <ElTabPane label="任务" name="jobs">
            <ElTable :data="tabs.jobs.items" v-loading="tabs.jobs.loading" size="small" border>
              <ElTableColumn label="任务" min-width="200">
                <template #default="{ row }">
                  <div class="font-mono text-xs break-all">{{ row.id }}</div>
                  <div class="text-xs text-gray-500">{{ row.projectTitle || '—' }}</div>
                </template>
              </ElTableColumn>
              <ElTableColumn label="类型" width="120">
                <template #default="{ row }">{{ kindLabel(row.kind) }}</template>
              </ElTableColumn>
              <ElTableColumn label="状态" min-width="180">
                <template #default="{ row }">
                  <ElTag :type="statusType(row.status)" size="small">{{ statusLabel(row.status) }}</ElTag>
                  <div v-if="row.error" class="text-xs text-red-500 mt-1 break-all">{{ row.error }}</div>
                </template>
              </ElTableColumn>
              <ElTableColumn label="时间" width="170">
                <template #default="{ row }">{{ time(row.createdAt) }}</template>
              </ElTableColumn>
              <ElTableColumn label="操作" width="84" fixed="right">
                <template #default="{ row }">
                  <ElButton link type="primary" @click="openJob(row.id)">详情</ElButton>
                </template>
              </ElTableColumn>
            </ElTable>

            <Pager :state="tabs.jobs" @change="loadTab()" />
          </ElTabPane>

          <ElTabPane label="项目" name="projects">
            <ElTable :data="tabs.projects.items" v-loading="tabs.projects.loading" size="small" border>
              <ElTableColumn label="项目" min-width="240">
                <template #default="{ row }">
                  <div class="font-medium">{{ row.title }}</div>
                  <div class="font-mono text-xs text-gray-500">{{ row.id }}</div>
                </template>
              </ElTableColumn>
              <ElTableColumn label="模式" width="120" prop="creationMode" />
              <ElTableColumn label="状态" width="100">
                <template #default="{ row }">
                  <ElTag :type="row.archived ? 'info' : 'success'" size="small">
                    {{ row.archived ? '已归档' : '正常' }}
                  </ElTag>
                </template>
              </ElTableColumn>
              <ElTableColumn label="更新时间" width="170">
                <template #default="{ row }">{{ time(row.updatedAt) }}</template>
              </ElTableColumn>
            </ElTable>

            <Pager :state="tabs.projects" @change="loadTab()" />
          </ElTabPane>

          <ElTabPane label="作品" name="works">
            <ElTable :data="tabs.works.items" v-loading="tabs.works.loading" size="small" border>
              <ElTableColumn label="作品" min-width="240">
                <template #default="{ row }">
                  <div class="font-medium">{{ row.Title }}</div>
                  <div class="text-xs text-gray-500">{{ row.Description }}</div>
                </template>
              </ElTableColumn>
              <ElTableColumn label="可见性" width="100">
                <template #default="{ row }">
                  <ElTag :type="row.Visibility === 'public' ? 'success' : 'info'" size="small">
                    {{ row.Visibility === 'public' ? '公开' : '仅自己' }}
                  </ElTag>
                </template>
              </ElTableColumn>
              <ElTableColumn label="点赞 / 评论" width="120">
                <template #default="{ row }">{{ row.LikeCount }} / {{ row.CommentCount }}</template>
              </ElTableColumn>
              <ElTableColumn label="发布时间" width="170">
                <template #default="{ row }">{{ time(row.CreatedAt) }}</template>
              </ElTableColumn>
            </ElTable>

            <Pager :state="tabs.works" @change="loadTab()" />
          </ElTabPane>

          <ElTabPane label="关注" name="following">
            <ElTable :data="tabs.following.items" v-loading="tabs.following.loading" size="small" border>
              <ElTableColumn label="用户" min-width="220">
                <template #default="{ row }">
                  <div class="font-medium">{{ row.displayName || row.username }}</div>
                  <div class="text-xs text-gray-500">{{ row.username }}</div>
                </template>
              </ElTableColumn>
              <ElTableColumn label="关注时间" width="180">
                <template #default="{ row }">{{ time(row.createdAt) }}</template>
              </ElTableColumn>
            </ElTable>

            <Pager :state="tabs.following" @change="loadTab()" />
          </ElTabPane>

          <ElTabPane label="粉丝" name="followers">
            <ElTable :data="tabs.followers.items" v-loading="tabs.followers.loading" size="small" border>
              <ElTableColumn label="用户" min-width="220">
                <template #default="{ row }">
                  <div class="font-medium">{{ row.displayName || row.username }}</div>
                  <div class="text-xs text-gray-500">{{ row.username }}</div>
                </template>
              </ElTableColumn>
              <ElTableColumn label="关注时间" width="180">
                <template #default="{ row }">{{ time(row.createdAt) }}</template>
              </ElTableColumn>
            </ElTable>

            <Pager :state="tabs.followers" @change="loadTab()" />
          </ElTabPane>
        </ElTabs>
      </ElCard>
    </template>

    <ElDrawer v-model="job.open" title="任务详情" size="min(900px, 100vw)">
      <div v-loading="job.loading" class="min-h-32">
        <ElAlert v-if="job.error" :title="job.error" type="error" :closable="false" class="mb-3" />
        <template v-if="job.detail">
          <div class="flex flex-wrap items-center gap-2 mb-3">
            <span class="font-mono text-xs break-all">{{ job.detail.id }}</span>
            <ElTag :type="statusType(job.detail.status)" size="small">
              {{ statusLabel(job.detail.status) }}
            </ElTag>
          </div>
          <ElAlert v-if="job.detail.error" :title="job.detail.error" type="warning" :closable="false" />
          <h3 class="font-medium mt-4 mb-2">任务参数</h3>
          <pre class="job-json">{{ pretty(job.detail.input) }}</pre>
          <h3 class="font-medium mt-4 mb-2">模型请求与返回（{{ job.detail.records.length }} 条）</h3>
          <ElEmpty v-if="!job.detail.records.length" description="此任务暂无模型请求记录" :image-size="56" />
          <details v-for="record in job.detail.records" :key="record.id" class="job-record">
            <summary>
              {{ record.method }} {{ record.endpoint }}
              <ElTag v-if="record.statusCode" :type="record.statusCode < 400 ? 'success' : 'danger'" size="small">
                HTTP {{ record.statusCode }}
              </ElTag>
            </summary>
            <template v-if="record.request">
              <h4 class="text-sm font-medium">请求体</h4>
              <pre class="job-json">{{ pretty(record.request) }}</pre>
            </template>
            <template v-if="record.response">
              <h4 class="text-sm font-medium">模型返回</h4>
              <pre class="job-json">{{ pretty(record.response) }}</pre>
            </template>
            <ElAlert v-if="record.error" :title="record.error" type="error" :closable="false" />
          </details>
          <ElButton v-if="job.detail.nextAfter" :loading="job.loading" size="small" @click="loadJob(job.detail.nextAfter)">
            加载后续记录
          </ElButton>
        </template>
      </div>
    </ElDrawer>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import { useRoute, useRouter } from 'vue-router'
  import qf, { type GenerationJobDetail } from '@/api/qianfilm'
  import { kindLabel, statusLabel, statusType, time } from '@/utils/admin'
  import Pager from './Pager.vue'

  defineOptions({ name: 'AdminUserDetail' })

  interface PageState {
    items: any[]
    page: number
    pageSize: number
    total: number
    loading: boolean
  }
  const blank = (): PageState => ({ items: [], page: 1, pageSize: 20, total: 0, loading: false })

  const route = useRoute()
  const router = useRouter()
  const userId = computed(() => String(route.params.id || ''))
  const loading = ref(false)
  const loadError = ref('')
  const profile = ref<Record<string, any> | null>(null)
  const modelAccess = ref<{
    source: string
    membership?: { active?: boolean; name?: string; endsAt?: string }
    maxResolution?: string
    storyText?: string
    storyImage?: string
    canvasText?: string
    canvasImage?: string
    speech?: string
    video: Array<{ model: string; story: string[]; canvas: string[]; reason?: string }>
  }>()
  const credits = ref({ available: 0, held: 0, source: 'local', error: '', localAvailable: 0, localHeld: 0 })
  const stats = ref<Record<string, number>>({})
  const tab = ref('jobs')
  const tabs = reactive({
    jobs: blank(),
    projects: blank(),
    works: blank(),
    following: blank(),
    followers: blank()
  })

  const statCards = computed(() => [
    { label: '项目', value: stats.value.projects ?? 0 },
    { label: '任务', value: stats.value.jobs ?? 0 },
    { label: '作品', value: stats.value.works ?? 0 },
    { label: '关注', value: stats.value.following ?? 0 },
    { label: '粉丝', value: stats.value.followers ?? 0 }
  ])

  function back() {
    router.push({ name: 'AdminUsers' })
  }

  async function loadProfile() {
    if (!userId.value) return
    loading.value = true
    loadError.value = ''
    try {
      const { data } = await qf.userDetail(userId.value)
      profile.value = data?.user || null
      modelAccess.value = data?.modelAccess
      credits.value = data?.credits || { available: 0, held: 0, source: 'local', error: '', localAvailable: 0, localHeld: 0 }
      stats.value = data?.stats || {}
      await loadTab(true)
    } catch (e: any) {
      loadError.value = e?.message || '加载用户详情失败'
      ElMessage.error(loadError.value)
    } finally {
      loading.value = false
    }
  }

  const loaders = {
    jobs: (page: number) => qf.userJobs(userId.value, page),
    projects: (page: number) => qf.userProjects(userId.value, page),
    works: (page: number) => qf.userWorks(userId.value, page),
    following: (page: number) => qf.userFollowing(userId.value, page),
    followers: (page: number) => qf.userFollowers(userId.value, page)
  }

  async function loadTab(reset = false) {
    const name = tab.value as keyof typeof tabs
    const state = tabs[name]
    if (reset) state.page = 1
    state.loading = true
    try {
      const { data } = await loaders[name](state.page)
      state.items = Array.isArray(data?.items) ? data.items : []
      state.total = Number(data?.total ?? 0)
      state.pageSize = Number(data?.pageSize ?? state.pageSize)
      state.page = Number(data?.page ?? state.page)
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      state.loading = false
    }
  }

  const job = reactive({
    open: false,
    loading: false,
    error: '',
    id: '',
    detail: undefined as GenerationJobDetail | undefined
  })

  function pretty(value?: string) {
    if (!value) return ''
    try {
      const parsed = JSON.parse(value)
      return typeof parsed === 'string' ? parsed : JSON.stringify(parsed, null, 2)
    } catch {
      return value
    }
  }

  function openJob(id: string) {
    job.open = true
    job.id = id
    job.detail = undefined
    void loadJob()
  }

  async function loadJob(after = 0) {
    job.loading = true
    job.error = ''
    try {
      const { data } = await qf.jobDetail(job.id, after)
      job.detail = after && job.detail
        ? { ...data, records: [...job.detail.records, ...data.records] }
        : data
    } catch (e: any) {
      job.error = e?.message || '加载任务详情失败'
    } finally {
      job.loading = false
    }
  }

  watch(
    () => route.params.id,
    () => {
      profile.value = null
      Object.assign(tabs, {
        jobs: blank(),
        projects: blank(),
        works: blank(),
        following: blank(),
        followers: blank()
      })
      void loadProfile()
    }
  )

  onMounted(loadProfile)
</script>

<style scoped>
  .job-json {
    max-height: 360px;
    margin: 8px 0 12px;
    padding: 12px;
    overflow: auto;
    overflow-wrap: anywhere;
    white-space: pre-wrap;
    background: var(--el-fill-color-light);
    border-radius: 6px;
    font-size: 12px;
  }

  .job-record {
    margin-bottom: 10px;
    padding: 10px;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: 6px;
  }

  summary {
    cursor: pointer;
  }
</style>
