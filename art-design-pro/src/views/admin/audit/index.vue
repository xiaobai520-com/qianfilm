<!-- 操作记录：后台与管理动作审计（时间、操作者、动作、目标） -->
<template>
  <div class="admin-page p-4">
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">操作记录</h2>
        <p class="text-sm text-gray-500">后台管理动作审计，按时间倒序</p>
      </div>
      <ElSpace>
        <ElInput v-model="keyword" placeholder="筛选操作者 / 动作 / 目标" clearable style="width: 240px" />
        <ElButton :loading="loading" @click="load">刷新</ElButton>
      </ElSpace>
    </div>

    <ElCard shadow="never">
      <ElTable :data="filtered" v-loading="loading" size="small" border>
        <ElTableColumn label="时间" width="180">
          <template #default="{ row }">{{ time(row.created_at || row.createdAt) }}</template>
        </ElTableColumn>
        <ElTableColumn label="操作者" width="160">
          <template #default="{ row }">{{ row.actor || 'server' }}</template>
        </ElTableColumn>
        <ElTableColumn label="动作" min-width="220" prop="action" />
        <ElTableColumn label="目标" min-width="240" prop="target" />
      </ElTable>
    </ElCard>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf from '@/api/qianfilm'
  import { time } from '@/utils/admin'

  defineOptions({ name: 'AdminAudit' })

  const loading = ref(false)
  const list = ref<any[]>([])
  const keyword = ref('')

  const filtered = computed(() => {
    const k = keyword.value.trim().toLowerCase()
    if (!k) return list.value
    return list.value.filter((v) =>
      [v.actor, v.action, v.target]
        .filter(Boolean)
        .some((x) => String(x).toLowerCase().includes(k))
    )
  })

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.audit()
      list.value = Array.isArray(data) ? data : []
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  onMounted(load)
</script>