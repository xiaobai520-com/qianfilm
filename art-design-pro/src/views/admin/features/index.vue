<!--
  功能开关

  全站级别的开关（不是按套餐、不是按用户），保存在 app_features 表里，
  写库后由后端原子替换内存快照并清缓存 —— 保存即生效，不用重启服务。

  右半边顺带把「选题书目」的数据集状态摆出来：
  线上点了书目是空列表，99% 就是这张表没数据（发布包不带那 10 万行），
  把投放目录、目录里的文件、表里条数直接显示出来，运营自己就能判断。
-->
<template>
  <div v-loading="loading" class="admin-page p-4">
    <div class="mb-4 flex items-center justify-between">
      <h2 class="text-lg font-semibold">功能开关</h2>
      <div class="flex items-center gap-2">
        <span v-if="revision !== undefined" class="text-xs text-gray-400">版本 r{{ revision }}</span>
        <ElButton :loading="loading" @click="load">刷新</ElButton>
      </div>
    </div>

    <!-- ── 开关 ── -->
    <ElCard shadow="never" class="mb-4">
      <template #header>
        <span class="font-medium">全站功能</span>
      </template>

      <div class="feature-row">
        <div class="flex-1">
          <div class="flex flex-wrap items-center gap-2">
            <span class="font-medium">选题书目</span>
            <ElTag :type="form.novelCatalog ? 'success' : 'info'" size="small">
              {{ form.novelCatalog ? '已开启' : '已关闭' }}
            </ElTag>
          </div>
          <p class="mt-1 text-xs text-gray-500">
            小说库里的「选题书目」页签（内置书目检索 / 筛选 / 章节试读）。
            关闭后后台接口一并停用，前端页签直接隐藏，用户看不到空列表。
          </p>
        </div>
        <ElSwitch v-model="form.novelCatalog" :loading="saving" @change="save" />
      </div>

      <p class="mt-3 text-xs text-gray-400">
        保存立即生效，无需重启服务；已打开的页面刷新后同步。
      </p>
    </ElCard>

    <!-- ── 数据集 ── -->
    <ElCard shadow="never">
      <template #header>
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-medium">书目数据集</span>
          <ElTag :type="rows > 0 ? 'success' : 'warning'" size="small">
            {{ rows > 0 ? `已导入 ${rows} 条` : '表里没有数据' }}
          </ElTag>
          <ElButton
            class="ml-auto"
            size="small"
            type="primary"
            plain
            :loading="importing"
            @click="runImport"
          >
            重新导入
          </ElButton>
        </div>
      </template>

      <ElAlert
        v-if="hint"
        :title="hint"
        type="warning"
        :closable="false"
        show-icon
        class="mb-4"
      />

      <ElDescriptions :column="1" border size="small">
        <ElDescriptionsItem label="投放目录">
          <div class="flex items-center gap-2">
            <code class="break-all">{{ dataset?.dir || '—' }}</code>
            <ElButton link type="primary" size="small" @click="copyDir">复制</ElButton>
          </div>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="目录状态">
          <span v-if="!dataset?.exists" class="text-gray-400">目录不存在（首次导入时会自动创建）</span>
          <span v-else>已存在，{{ (dataset?.files || []).length }} 个可用文件</span>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="可用文件">
          <div v-if="datasetFiles.length" class="flex flex-col gap-1">
            <span v-for="f in datasetFiles" :key="f" class="text-xs">{{ f }}</span>
          </div>
          <span v-else class="text-gray-400">无（支持 .xlsx / .ndjson / .csv）</span>
        </ElDescriptionsItem>
        <ElDescriptionsItem label="表内条数">
          {{ rows }} 条 / {{ dataset?.categories ?? 0 }} 个分类
        </ElDescriptionsItem>
        <ElDescriptionsItem v-if="dataset?.lastError" label="上次失败原因">
          <span class="text-red-500">{{ dataset?.lastError }}</span>
        </ElDescriptionsItem>
      </ElDescriptions>

      <div class="mt-4 rounded bg-gray-50 p-3 text-xs leading-relaxed text-gray-600">
        <p class="mb-1 font-medium text-gray-700">怎么灌数据</p>
        <p>1. 把 <code>books.xlsx</code>（或 <code>books.ndjson</code> / <code>books.csv</code>）放到上面那个投放目录。</p>
        <p>2. 点右上角「重新导入」，或者重启服务（启动时会自动导一次）。</p>
        <p>3. 表头需要有一列「书名」；其余列按名字识别：作者 / 分类 / 字数 / 状态 / 简介 / 封面。</p>
        <p class="mt-1 text-gray-400">重复导入是幂等的，不会产生重复行。</p>
      </div>
    </ElCard>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf from '@/api/qianfilm'

  defineOptions({ name: 'AdminFeatures' })

  interface DatasetStatus {
    dir: string
    exists: boolean
    files: string[]
    rows: number
    categories: number
    lastError?: string
  }

  const loading = ref(false)
  const saving = ref(false)
  const importing = ref(false)
  const revision = ref<number | undefined>(undefined)
  const hint = ref('')
  const dataset = ref<DatasetStatus | null>(null)

  const form = reactive({ novelCatalog: true })

  const rows = computed(() => dataset.value?.rows ?? 0)
  const datasetFiles = computed<string[]>(() => dataset.value?.files ?? [])

  function apply(data: any) {
    const f = data?.features || {}
    if (typeof f.novelCatalog === 'boolean') form.novelCatalog = f.novelCatalog
    if (data?.dataset) dataset.value = data.dataset as DatasetStatus
    hint.value = String(data?.hint || '')
    if (typeof data?.revision === 'number') revision.value = data.revision
  }

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.features()
      apply(data)
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  async function save() {
    saving.value = true
    const next = form.novelCatalog
    try {
      const { data } = await qf.featuresSave({ novelCatalog: next })
      apply(data)
      if (typeof data?.revision === 'number') revision.value = data.revision
      ElMessage.success(`选题书目已${next ? '开启' : '关闭'}，立即生效`)
    } catch (e: any) {
      // 失败要把开关拨回去，别让界面显示的和库里不一致
      form.novelCatalog = !next
      ElMessage.error(e?.message || '保存失败')
    } finally {
      saving.value = false
    }
  }

  async function runImport() {
    importing.value = true
    try {
      const { data } = await qf.featuresImport()
      if (data?.dataset) dataset.value = data.dataset as DatasetStatus
      hint.value = ''
      ElMessage.success(`导入完成：${data?.imported ?? 0} 条（${data?.file || ''}）`)
    } catch (e: any) {
      ElMessage.error(e?.message || '导入失败')
    } finally {
      importing.value = false
    }
  }

  async function copyDir() {
    const dir = dataset.value?.dir
    if (!dir) return
    try {
      await navigator.clipboard.writeText(dir)
      ElMessage.success('已复制投放目录')
    } catch {
      ElMessage.warning('复制失败，请手动选中路径')
    }
  }

  onMounted(load)
</script>

<style scoped>
  .feature-row {
    display: flex;
    align-items: flex-start;
    gap: 24px;
    padding: 4px 0;
  }
</style>
