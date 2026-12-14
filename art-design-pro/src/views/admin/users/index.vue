<!-- 用户管理：列表、搜索、编辑资料、停用/启用、一次性密码重置授权、查看用户详情 -->
<template>
  <div class="admin-page p-4">
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">用户管理</h2>
        <p class="text-sm text-gray-500">编辑昵称、启停账号、签发一次性密码重置授权；积分只能查看，不能在这里调整</p>
      </div>
      <ElButton :loading="loading" @click="load">刷新</ElButton>
    </div>

    <ElCard shadow="never" class="mb-4">
      <ElForm inline @submit.prevent="search">
        <ElFormItem label="搜索">
          <ElInput
            v-model="query"
            placeholder="搜索账号或昵称"
            clearable
            style="width: 240px"
            @keyup.enter="search"
            @clear="search"
          />
        </ElFormItem>
        <ElFormItem>
          <ElButton type="primary" @click="search">搜索</ElButton>
        </ElFormItem>
        <ElFormItem>
          <span class="text-sm text-gray-500">共 {{ users.total ?? 0 }} 位用户</span>
        </ElFormItem>
      </ElForm>
      <!-- 列表查不到数据时把原因摆出来：以前这里只显示「共 N 位用户」，
           后端那条带积分的 JOIN 挂了也不会有任何提示（错误被吞掉）。 -->
      <ElAlert
        v-if="loadError"
        type="error"
        :closable="false"
        show-icon
        class="mt-2"
        :title="`用户列表加载失败：${loadError}`"
      />
      <!-- 后端带积分的查询挂了、降级成「积分恒 0」时必须说出来。
           否则运营加了积分、看到一列 0，只会以为发放没生效。 -->
      <ElAlert
        v-if="creditsUnavailable"
        type="warning"
        :closable="false"
        show-icon
        class="mt-2"
        :title="`积分列不可用（显示为 0 不代表真实余额）：${creditsUnavailable}`"
      />
    </ElCard>

    <ElCard shadow="never">
      <ElTable
        :data="users.users || []"
        v-loading="loading"
        size="small"
        border
        :empty-text="loading ? '加载中…' : loadError ? '加载失败，见上方错误信息' : '没有匹配的用户'"
      >
        <ElTableColumn label="账号" min-width="200">
          <template #default="{ row }">
            <div class="font-medium">{{ row.username }}</div>
            <div class="text-xs text-gray-500">{{ row.displayName || '—' }}</div>
            <div class="text-xs text-gray-400">{{ time(row.createdAt) }}</div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="角色" width="170">
          <template #default="{ row }">
            <ElTag :type="row.isAdmin ? 'warning' : 'info'" size="small">
              {{ row.isAdmin ? '管理员 · 不限额度' : '普通用户' }}
            </ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="项目与存储" width="150">
          <template #default="{ row }">
            {{ row.projects ?? 0 }} · {{ bytes(row.mediaBytes) }}
          </template>
        </ElTableColumn>
        <ElTableColumn label="积分（只读）" width="180">
          <template #default="{ row }">
            <template v-if="row.isAdmin">
              <span class="text-xs text-gray-400">管理员 · 不限额度</span>
            </template>
            <template v-else-if="row.bonnieWallet">
              <div class="font-medium">Bonnie 共享积分</div>
              <div class="text-xs text-gray-500">实时余额见用户详情</div>
            </template>
            <template v-else>
              <div class="font-medium">未关联 Bonnie</div>
              <div v-if="row.available" class="text-xs text-gray-500">历史本地余额 {{ row.available }}</div>
            </template>
          </template>
        </ElTableColumn>
        <ElTableColumn label="状态" width="90">
          <template #default="{ row }">
            <ElTag :type="row.disabled ? 'danger' : 'success'" size="small">
              {{ row.disabled ? '已停用' : '正常' }}
            </ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="290">
          <template #default="{ row }">
            <ElButton size="small" @click="openDetail(row)">详情</ElButton>
            <ElButton size="small" @click="openEdit(row)">编辑</ElButton>
            <ElButton size="small" :disabled="row.id === me" @click="toggle(row)">
              {{ row.disabled ? '启用' : '停用' }}
            </ElButton>
            <ElButton size="small" :disabled="!!row.disabled" @click="reset(row)">重置密码</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>

    <div class="flex items-center justify-center gap-3 mt-4">
      <ElButton size="small" :disabled="page <= 1" @click="prev">上一页</ElButton>
      <span class="text-sm text-gray-500">{{ users.page || 1 }} / {{ totalPages }}</span>
      <ElButton size="small" :disabled="(users.page || 1) >= totalPages" @click="next">下一页</ElButton>
    </div>

    <!-- 编辑用户 -->
    <ElDialog v-model="edit.visible" title="编辑用户" width="460px">
      <ElForm label-width="90px">
        <ElFormItem label="账号">
          <span class="text-sm">{{ edit.username }}</span>
        </ElFormItem>
        <ElFormItem label="昵称">
          <ElInput v-model="edit.displayName" maxlength="64" show-word-limit placeholder="显示名称" />
        </ElFormItem>
      </ElForm>
      <p class="text-xs text-gray-500">密码不在后台明文设置；需要重置时用列表里的「重置密码」签发一次性授权码。</p>
      <template #footer>
        <ElButton @click="edit.visible = false">取消</ElButton>
        <ElButton type="primary" :loading="edit.saving" @click="submitEdit">保存</ElButton>
      </template>
    </ElDialog>

    <ElDialog v-model="resetVisible" title="一次性密码重置授权" width="520px">
      <p class="text-sm text-gray-600 mb-2">
        将此授权码通过安全渠道交给对应用户，有效期 24 小时，使用一次后失效。
      </p>
      <ElInput v-model="resetToken" type="textarea" :rows="3" readonly />
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox } from 'element-plus'
  import { useRouter } from 'vue-router'
  import qf from '@/api/qianfilm'
  import { useUserStore } from '@/store/modules/user'
  import { bytes, time } from '@/utils/admin'

  defineOptions({ name: 'AdminUsers' })

  const router = useRouter()
  const userStore = useUserStore()
  const me = computed(() => Number(userStore.info?.userId) || 0)

  const loading = ref(false)
  const loadError = ref('')
  // 后端「带积分的查询」失败时会降级成积分全 0，并把原因带回来。
  // 单独用一个 ref 承接，模板里据此出横幅；不能混进 loadError ——
  // 那种情况下列表本身是好的，报「加载失败」会误导。
  const creditsUnavailable = ref('')
  const query = ref('')
  const page = ref(1)
  const users = ref<Record<string, any>>({ users: [], total: 0, page: 1, pageSize: 30 })

  const totalPages = computed(() => {
    const size = users.value.pageSize || 30
    return Math.max(1, Math.ceil((users.value.total || 0) / size))
  })

  async function load() {
    loading.value = true
    loadError.value = ''
    creditsUnavailable.value = ''
    try {
      const { data } = await qf.users(query.value, page.value)
      users.value = data
      creditsUnavailable.value = String(data?.creditsUnavailable || '')
      // 后端有数据、前端拿到的行却是空 —— 显式提示，别再让人对着空表格猜。
      if (!(data?.users?.length ?? 0) && Number(data?.total ?? 0) > 0 && page.value === 1) {
        loadError.value = `接口返回 ${data.total} 位用户但列表为空，请检查后端日志`
      }
    } catch (e: any) {
      users.value = { users: [], total: 0, page: page.value, pageSize: 30 }
      loadError.value = e?.message || '加载失败'
      ElMessage.error(loadError.value)
    } finally {
      loading.value = false
    }
  }

  function search() {
    page.value = 1
    load()
  }

  function prev() {
    if (page.value <= 1) return
    page.value -= 1
    load()
  }

  function next() {
    if (page.value >= totalPages.value) return
    page.value += 1
    load()
  }

  // ---------- 编辑昵称 ----------
  const edit = reactive({ visible: false, id: '', username: '', displayName: '', saving: false })

  function openEdit(row: Record<string, any>) {
    edit.id = String(row.id || '')
    edit.username = String(row.username || '')
    edit.displayName = String(row.displayName || '')
    edit.visible = true
  }

  async function submitEdit() {
    const name = edit.displayName.trim()
    if (!name) {
      ElMessage.warning('昵称不能为空')
      return
    }
    edit.saving = true
    try {
      await qf.userPatch(edit.id, { displayName: name })
      ElMessage.success('已保存')
      edit.visible = false
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      edit.saving = false
    }
  }

  // ---------- 用户详情 ----------
  function openDetail(row: Record<string, any>) {
    router.push({ name: 'AdminUserDetail', params: { id: String(row.id || '') } })
  }

  // ---------- 停用 / 启用 ----------
  async function toggle(row: Record<string, any>) {
    const action = row.disabled ? '启用' : '停用'
    try {
      await ElMessageBox.confirm(`确定${action}账号 ${row.username} 吗？`, '确认操作', {
        type: 'warning'
      })
    } catch {
      return
    }
    try {
      await qf.userPatch(String(row.id), { disabled: !row.disabled })
      ElMessage.success(`已${action}`)
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '操作失败')
    }
  }

  const resetVisible = ref(false)
  const resetToken = ref('')

  async function reset(row: Record<string, any>) {
    try {
      await ElMessageBox.confirm(
        `为 ${row.username} 生成一次性密码重置授权码？（覆盖原密码，24 小时内有效）`,
        '确认重置',
        { type: 'warning' }
      )
    } catch {
      return
    }
    try {
      const { data } = await qf.userReset(String(row.id))
      resetToken.value = String(data?.token || '')
      resetVisible.value = true
    } catch (e: any) {
      ElMessage.error(e?.message || '重置失败')
    }
  }

  onMounted(load)
</script>
