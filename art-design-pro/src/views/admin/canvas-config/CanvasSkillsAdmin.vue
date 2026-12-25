<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import http from '@/api/http'

type Skill = { id: string; name: string; description: string; markdown: string; revision: number; enabled: boolean }
const rows = ref<Skill[]>([])
const loading = ref(false)
const saving = ref(false)
const errorText = ref('')
const dialog = ref(false)
const blank = (): Skill => ({ id: '', name: '', description: '', markdown: '', revision: 0, enabled: false })
const form = ref(blank())

async function load() {
  if (loading.value) return
  loading.value = true
  errorText.value = ''
  try {
    const { data } = await http.get<{ skills: Skill[] }>('/admin/canvas-skills')
    rows.value = data.skills
  } catch (error) {
    errorText.value = error instanceof Error ? error.message : 'Skill 列表加载失败'
  } finally {
    loading.value = false
  }
}

function edit(skill?: Skill) {
  form.value = skill ? { ...skill } : blank()
  dialog.value = true
}

async function save() {
  if (saving.value || !form.value.name.trim() || !form.value.markdown.trim()) return
  saving.value = true
  try {
    await http.post('/admin/canvas-skills', form.value)
    dialog.value = false
    await load()
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : 'Skill 保存失败')
  } finally {
    saving.value = false
  }
}

async function remove(skill: Skill) {
  try { await ElMessageBox.confirm(`删除官方 Skill「${skill.name}」？`, '删除 Skill', { type: 'warning' }) }
  catch { return }
  if (saving.value) return
  saving.value = true
  try {
    await http.delete(`/admin/canvas-skills/${encodeURIComponent(skill.id)}`)
    await load()
  } catch (error) {
    ElMessage.error(error instanceof Error ? error.message : 'Skill 删除失败')
  } finally {
    saving.value = false
  }
}

onMounted(load)
</script>

<template>
  <ElCard shadow="never">
    <ElSpace class="mb-3" wrap>
      <ElButton :loading="loading" :disabled="saving" @click="load">刷新</ElButton>
      <ElButton type="primary" :disabled="loading || saving || !!errorText" @click="edit()">新增官方 Skill</ElButton>
    </ElSpace>
    <ElAlert v-if="errorText" :title="errorText" type="error" show-icon :closable="false" />
    <ElTable v-else v-loading="loading" :data="rows" border size="small" empty-text="暂无官方 Skill">
      <ElTableColumn prop="name" label="名称" min-width="150" />
      <ElTableColumn prop="description" label="简介" min-width="220" />
      <ElTableColumn label="状态" width="95">
        <template #default="{ row }"><ElTag :type="row.enabled ? 'success' : 'info'">{{ row.enabled ? '已发布' : '未发布' }}</ElTag></template>
      </ElTableColumn>
      <ElTableColumn label="操作" width="154">
        <template #default="{ row }">
          <ElButton size="small" :disabled="saving" @click="edit(row as Skill)">编辑</ElButton>
          <ElButton size="small" type="danger" :disabled="saving" @click="remove(row as Skill)">删除</ElButton>
        </template>
      </ElTableColumn>
    </ElTable>
  </ElCard>
  <ElDialog v-model="dialog" :title="form.id ? '编辑官方 Skill' : '新增官方 Skill'" width="min(720px, 96vw)" :show-close="!saving" :close-on-click-modal="false">
    <ElForm label-position="top" @submit.prevent="save">
      <ElFormItem label="名称" required><ElInput v-model="form.name" maxlength="100" /></ElFormItem>
      <ElFormItem label="简介"><ElInput v-model="form.description" maxlength="300" /></ElFormItem>
      <ElFormItem label="Markdown 指南" required><ElInput v-model="form.markdown" type="textarea" :rows="10" placeholder="填写 Agent 应遵循的创作步骤与输出要求" /></ElFormItem>
      <ElFormItem label="发布到画布 Agent"><ElSwitch v-model="form.enabled" /></ElFormItem>
    </ElForm>
    <template #footer>
      <ElButton :disabled="saving" @click="dialog = false">取消</ElButton>
      <ElButton type="primary" :loading="saving" :disabled="!form.name.trim() || !form.markdown.trim()" @click="save">保存</ElButton>
    </template>
  </ElDialog>
</template>
