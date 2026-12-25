<template>
  <div class="admin-page p-4">
    <header class="config-head mb-4">
      <div>
        <h2 class="text-lg font-semibold">{{ pageTitle }}</h2>
        <p class="text-sm text-gray-500">{{ isStyle ? '同名画风会替换首页封面，新名称会加入首页画风列表。' : showSkills ? '发布的官方 Skill 会出现在画布 Agent 的技能列表中。' : usageHint }}</p>
      </div>
      <ElSpace v-if="!showSkills" wrap>
        <ElButton :loading="loading" @click="load">刷新</ElButton>
        <ElButton type="primary" :disabled="loading || !!listError" @click="edit()">新增{{ categoryTitle }}</ElButton>
      </ElSpace>
    </header>
      <ElTabs v-if="!fixedKind" v-model="kind">
        <ElTabPane label="镜头模板" name="shot" />
        <ElTabPane label="运镜模板" name="movement" />
        <ElTabPane label="Agent Skills" name="skills" />
      </ElTabs>
    <CanvasSkillsAdmin v-if="showSkills" />
    <ElCard v-else shadow="never">
      <p class="mb-3 text-xs text-gray-500">数字越小，排序越靠前。</p>
      <ElAlert v-if="listError" :title="listError" type="error" show-icon :closable="false" />
      <ElTable v-else v-loading="loading" :data="rows" border size="small" :empty-text="`还没有添加${categoryTitle}`">
        <ElTableColumn label="预览" width="154">
          <template #default="{ row }">
            <ElImage class="template-thumb" :src="imageSource(row.imageUrl || row.image)"
              :preview-src-list="[imageSource(row.imageUrl || row.image)]" preview-teleported fit="cover" />
          </template>
        </ElTableColumn>
        <ElTableColumn :label="isStyle ? '名称 / 分类' : '名称 / 说明'" min-width="192">
          <template #default="{ row }"><strong>{{ row.name }}</strong><div class="text-xs text-gray-500">{{ row.description }}</div></template>
        </ElTableColumn>
        <ElTableColumn v-if="!isStyle" prop="prompt" label="提示词" min-width="220" show-overflow-tooltip />
        <ElTableColumn v-if="isSceneRule" label="版式" width="100">
          <template #default="{ row }">{{ row.sceneGridCount === 1 ? '单张' : `${row.sceneGridCount} 宫格` }}</template>
        </ElTableColumn>
        <ElTableColumn prop="sort" label="排序" width="80" />
        <ElTableColumn label="状态" width="90">
          <template #default="{ row }"><ElTag :type="row.enabled ? 'success' : 'info'" size="small">{{ row.enabled ? '已启用' : '已停用' }}</ElTag></template>
        </ElTableColumn>
        <ElTableColumn label="操作" width="155" fixed="right">
          <template #default="{ row }">
            <ElButton size="small" :disabled="deleting" @click="edit(row as CanvasTemplate)">编辑</ElButton>
            <ElButton size="small" type="danger" :disabled="deleting" @click="remove(row as CanvasTemplate)">删除</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>

    <ElDialog v-model="dialog" :title="`${form.id ? '编辑' : '新增'}${categoryTitle}`" width="min(660px, 96vw)"
      :close-on-click-modal="false" :close-on-press-escape="!saving && !uploading" :show-close="!saving && !uploading">
      <ElForm label-position="top" @submit.prevent="save">
        <ElFormItem label="名称" required>
          <ElSelect v-if="isStyle" v-model="form.name" filterable allow-create default-first-option
            placeholder="选择已有画风以换图，或直接输入新名称" @change="selectStyleName">
            <ElOption v-for="style in builtInStyles" :key="style.name" :label="style.name" :value="style.name" />
          </ElSelect>
          <ElInput v-else v-model="form.name" maxlength="80" placeholder="给模板起个易识别的名称" />
        </ElFormItem>
        <ElFormItem v-if="isStyle" label="画风分类" required>
          <ElSelect v-model="form.description" placeholder="选择首页分类"><ElOption v-for="category in ['真人', '2D', '3D']" :key="category" :label="category" :value="category" /></ElSelect>
        </ElFormItem>
        <ElFormItem v-else label="说明"><ElInput v-model="form.description" maxlength="200" placeholder="选填，描述适用场景" /></ElFormItem>
        <ElFormItem v-if="isSceneRule" label="出图版式" required>
          <ElSelect v-model="form.sceneGridCount" placeholder="选择版式">
            <ElOption v-for="layout in [1, 6, 9, 12]" :key="layout" :label="layout === 1 ? '单张场景图' : `${layout} 宫格`" :value="layout" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="预览图" required>
          <div class="template-media">
            <ElImage v-if="form.image" class="template-thumb" :src="imageSource(previewURL || form.image)" fit="cover" />
            <ElUpload :auto-upload="false" :show-file-list="false" accept="image/jpeg,image/png,image/webp" :on-change="upload">
              <ElButton :loading="uploading" :disabled="saving">上传图片</ElButton>
            </ElUpload>
            <ElInput v-model="form.image" placeholder="也可填写 HTTPS 图片地址" @input="previewURL = ''" />
          </div>
        </ElFormItem>
        <ElFormItem v-if="!isStyle" label="提示词" required>
          <ElInput v-model="form.prompt" type="textarea" :rows="5" maxlength="5000" show-word-limit :placeholder="isSceneRule ? '选择规则后，场景生成会使用这段提示词' : '用户确认模板后，会使用这段提示词'" />
        </ElFormItem>
        <div class="template-options">
          <ElFormItem label="排序"><ElInputNumber v-model="form.sort" :min="-9999" :max="9999" /></ElFormItem>
          <ElFormItem label="启用"><ElSwitch v-model="form.enabled" /></ElFormItem>
        </div>
      </ElForm>
      <template #footer>
        <ElButton :disabled="saving || uploading" @click="dialog = false">取消</ElButton>
        <ElButton type="primary" :loading="saving" :disabled="uploading" @click="save">保存</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox, type UploadFile } from 'element-plus'
  import { ApiError } from '@/api/http'
  import { useRoute } from 'vue-router'
  import qf, { type CanvasTemplate, type CanvasTemplateKind } from '@/api/qianfilm'
  import builtInStyles from '../../../../../web/src/assets/reference/styles.json'
  import CanvasSkillsAdmin from './CanvasSkillsAdmin.vue'

  defineOptions({ name: 'AdminCanvasConfiguration' })
  const route = useRoute()
  const fixedKind = computed(() => {
    switch (route.name) {
      case 'AdminStyleConfiguration': return 'style'
      case 'AdminOneClickSceneRule': return 'scene-rule'
      case 'AdminCharacterTemplates': return 'character'
    }
  })
  const isStyle = computed(() => fixedKind.value === 'style')
  const isSceneRule = computed(() => fixedKind.value === 'scene-rule')
  const activeTab = ref<'shot' | 'movement' | 'skills'>('shot')
  const kind = computed<CanvasTemplateKind | 'skills'>({
    get: () => fixedKind.value ?? activeTab.value,
    set: (value) => { if (value === 'shot' || value === 'movement' || value === 'skills') activeTab.value = value }
  })
  const pageTitle = computed(() => {
    if (isStyle.value) return '风格配置'
    if (isSceneRule.value) return '一键模式场景生图规则'
    if (fixedKind.value === 'character') return '共享形象模板'
    return '画布模板与 Agent Skills'
  })
  const showSkills = computed(() => kind.value === 'skills')
  const templateKind = computed<CanvasTemplateKind>(() => kind.value === 'skills' ? 'character' : kind.value)
  const categoryTitle = computed(() => ({ style: '画风', character: '形象模板', shot: '镜头模板', movement: '运镜模板', 'scene-rule': '场景生图规则' })[templateKind.value])
  const usageHint = computed(() => ({
    style: '显示于首页「选择画风」。', character: '显示于画布「新增形象」和一键模式的「形象模板」。',
    shot: '对应视频节点输入框上方「镜头模板 → 官方模板」。', movement: '对应画布视频节点的「运镜广场」。',
    'scene-rule': '项目选好规则后才可生成场景图，包括包含场景的批量生图。所选规则决定版式和提示词。'
  })[templateKind.value])
  const emptyForm = (): CanvasTemplate => ({ id: '', kind: templateKind.value, name: '', description: '', image: '', prompt: '', sort: 0, enabled: true })
  const form = ref(emptyForm())
  const rows = ref<CanvasTemplate[]>([])
  const dialog = ref(false)
  const loading = ref(false)
  const listError = ref('')
  const saving = ref(false)
  const uploading = ref(false)
  const deleting = ref(false)
  const previewURL = ref('')
  let listVersion = 0

  function imageSource(url: string) {
    return url.startsWith('/media/') ? `/qianapi${url}` : url
  }

  async function load() {
    const version = ++listVersion
    loading.value = true
    listError.value = ''
    try {
      const { data } = await qf.canvasTemplates(templateKind.value)
      if (version === listVersion) rows.value = data.templates
    } catch (error) {
      if (version === listVersion) {
        listError.value = error instanceof ApiError && error.status === 404
          ? '找不到画布配置接口 /qianapi/admin/canvas-templates（HTTP 404）。请检查当前运行的后端版本和反向代理。'
          : error instanceof Error ? error.message : '模板加载失败'
      }
    } finally {
      if (version === listVersion) loading.value = false
    }
  }

  watch(kind, (next) => {
    rows.value = []
    if (next !== 'skills') void load()
    else { listVersion++; loading.value = false }
  }, { immediate: true })

  function edit(row?: CanvasTemplate) {
    if (saving.value || uploading.value) return
    form.value = row ? { ...row } : emptyForm()
    previewURL.value = row?.imageUrl ?? ''
    dialog.value = true
  }

  function selectStyleName(name: string) {
    const existing = rows.value.find((row) => row.name === name)
    if (existing && !form.value.id) {
      edit(existing)
      return
    }
    const original = builtInStyles.find((style) => style.name === name)
    if (original) form.value.description = original.category
  }

  async function upload(file: UploadFile) {
    const source = file.raw
    if (!source || uploading.value || saving.value) return
    if (!/\.(jpe?g|png|webp)$/i.test(source.name) || source.size > 8 * 1024 * 1024) {
      ElMessage.error('预览图支持 JPG / PNG / WebP，不能超过 8 MB')
      return
    }
    uploading.value = true
    try {
      const { data } = await qf.uploadCanvasTemplateImage(source)
      form.value.image = data.path
      previewURL.value = data.url
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '图片上传失败')
    } finally {
      uploading.value = false
    }
  }

  async function save() {
    if (saving.value || uploading.value) return
    if (isSceneRule.value && !form.value.sceneGridCount) {
      ElMessage.warning('请选择出图版式')
      return
    }
    if (!form.value.name.trim() || !(isStyle.value ? form.value.description : form.value.prompt.trim()) || !form.value.image.trim()) {
      ElMessage.warning(isStyle.value ? '请填写名称、选择分类并设置预览图' : '请填写名称、提示词并设置预览图')
      return
    }
    saving.value = true
    try {
      await qf.saveCanvasTemplate(form.value)
      ElMessage.success('模板已保存')
      dialog.value = false
      await load()
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '模板保存失败')
    } finally {
      saving.value = false
    }
  }

  async function remove(row: CanvasTemplate) {
    if (deleting.value) return
    try {
      await ElMessageBox.confirm(`删除「${row.name}」？已应用到节点的提示词不会被删除。`, '删除模板', { type: 'warning' })
    } catch { return }
    deleting.value = true
    try {
      await qf.deleteCanvasTemplate(row.id, row.kind)
      ElMessage.success('模板已删除')
      await load()
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '模板删除失败')
    } finally {
      deleting.value = false
    }
  }
</script>

<style scoped>
  .config-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 14px; }
  .template-thumb { display: block; width: 124px; height: 70px; border-radius: 7px; }
  .template-media { display: flex; flex-wrap: wrap; width: 100%; align-items: center; gap: 10px; }
  .template-media > :deep(.el-input) { flex-basis: 100%; }
  .template-options { display: flex; flex-wrap: wrap; gap: 12px 24px; }
</style>
