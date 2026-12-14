<!-- 分页条：与用户详情内的各列表共用 -->
<template>
  <div class="flex items-center justify-between mt-3">
    <span class="text-xs text-gray-500">
      共 {{ state.total }} 条 · 第 {{ state.page }} / {{ pages }} 页
    </span>
    <ElPagination
      v-model:current-page="state.page"
      :page-size="state.pageSize"
      :total="state.total"
      layout="prev, pager, next"
      background
      small
      @current-change="emit('change')"
    />
  </div>
</template>

<script setup lang="ts">
  defineOptions({ name: 'AdminUserDetailPager' })

  const props = defineProps<{
    state: { items: any[]; page: number; pageSize: number; total: number; loading: boolean }
  }>()
  const emit = defineEmits<{ change: [] }>()

  const pages = computed(() => Math.max(1, Math.ceil((props.state.total || 0) / (props.state.pageSize || 20))))
</script>
