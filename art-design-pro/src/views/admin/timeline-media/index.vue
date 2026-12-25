<template>
  <div class="admin-page p-4">
    <div class="mb-4 flex flex-wrap items-center justify-between gap-2">
      <h2 class="text-lg font-semibold">{{ title }}</h2>
      <ElButton type="primary" :disabled="saving || !!uploading" @click="edit()">{{ music ? '新增音乐' : '新增字幕图片' }}</ElButton>
    </div>
    <ElTable v-loading="loading" :data="rows" row-key="id">
      <ElTableColumn prop="name" label="名称" min-width="150" />
      <ElTableColumn label="预览" min-width="230">
        <template #default="{ row }">
          <div v-if="music" class="music-preview-row">
            <ElImage v-if="row.cover" class="music-cover" fit="cover" :src="row.coverUrl || row.cover" :alt="row.name" />
            <audio class="media-preview" controls preload="none" :src="row.imageUrl || row.image" />
          </div>
          <ElImage v-else class="image-preview" fit="contain" :src="row.imageUrl || row.image" :alt="row.name" />
        </template>
      </ElTableColumn>
      <ElTableColumn prop="sort" label="顺序" width="75" />
      <ElTableColumn label="状态" width="90">
        <template #default="{ row }"><ElTag :type="row.enabled ? 'success' : 'info'">{{ row.enabled ? '启用' : '停用' }}</ElTag></template>
      </ElTableColumn>
      <ElTableColumn label="操作" width="130">
        <template #default="{ row }">
          <ElButton text type="primary" @click="edit(row as TimelineMediaItem)">编辑</ElButton>
          <ElButton text type="danger" :disabled="saving || deleting" @click="remove(row as TimelineMediaItem)">删除</ElButton>
        </template>
      </ElTableColumn>
    </ElTable>

    <ElDialog v-model="dialog" :title="form.id ? '编辑素材' : (music ? '新增音乐' : '新增字幕图片')" width="min(520px, 95vw)"
      :close-on-click-modal="!saving && !uploading" :close-on-press-escape="!saving && !uploading" :show-close="!saving && !uploading">
      <ElForm label-position="top" :disabled="saving || !!uploading" @submit.prevent="save">
        <ElFormItem label="名称"><ElInput v-model="form.name" maxlength="80" /></ElFormItem>
        <div class="upload-grid" :class="{ 'has-cover': music }">
          <ElFormItem :label="music ? '音频' : '字幕图片'" required>
            <div class="upload-card">
              <audio v-if="music && form.image" class="media-preview" controls preload="none" :src="form.imageUrl || form.image" />
              <ElImage v-else-if="form.image" class="image-preview" fit="contain" :src="form.imageUrl || form.image" />
              <ElUpload :accept="music ? '.mp3,.wav' : '.png,.jpg,.jpeg,.webp'" :auto-upload="false" :show-file-list="false" :disabled="saving || !!uploading"
                :on-change="(file) => upload(file, music ? 'audio' : 'image')">
                <ElButton type="primary" plain :loading="uploading === (music ? 'audio' : 'image')">
                  <ArtSvgIcon icon="ri:upload-cloud-line" /> {{ form.image ? '更换文件' : (music ? '选择音频' : '选择图片') }}
                </ElButton>
              </ElUpload>
              <small>{{ music ? 'MP3 / WAV，最多 16 MB' : 'PNG / JPEG / WebP，最多 16 MB' }}</small>
            </div>
          </ElFormItem>
          <ElFormItem v-if="music" label="音乐封面" required>
            <div class="upload-card">
              <ElImage v-if="form.cover" class="music-cover is-large" fit="cover" :src="form.coverUrl || form.cover" />
              <ElUpload accept=".png,.jpg,.jpeg,.webp" :auto-upload="false" :show-file-list="false" :disabled="saving || !!uploading"
                :on-change="(file) => upload(file, 'cover')">
                <ElButton type="primary" plain :loading="uploading === 'cover'"><ArtSvgIcon icon="ri:image-add-line" /> {{ form.cover ? '更换封面' : '选择封面' }}</ElButton>
              </ElUpload>
              <small>PNG / JPEG / WebP，最多 16 MB</small>
            </div>
          </ElFormItem>
        </div>
        <div class="flex flex-wrap items-center gap-3">
          <ElFormItem label="顺序"><ElInputNumber v-model="form.sort" :min="-9999" :max="9999" :precision="0" /></ElFormItem>
          <ElFormItem label="启用"><ElSwitch v-model="form.enabled" /></ElFormItem>
        </div>
        <ElButton native-type="submit" type="primary" :disabled="!canSave" :loading="saving">保存</ElButton>
      </ElForm>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox, type UploadFile } from 'element-plus'
  import qf, { type TimelineMediaItem, type TimelineMediaKind } from '@/api/qianfilm'

  const route = useRoute()
  const music = computed(() => route.name === 'AdminMusicLibrary')
  const kind = computed<TimelineMediaKind>(() => music.value ? 'music' : 'subtitle-image')
  const title = computed(() => music.value ? '音乐库管理' : '字幕管理')
  const blank = (): TimelineMediaItem => ({ id: '', kind: kind.value, name: '', description: '', image: '', prompt: '', sort: 0, enabled: true })
  const rows = ref<TimelineMediaItem[]>([])
  const form = ref(blank())
  const loading = ref(false)
  const dialog = ref(false)
  const saving = ref(false)
  type UploadKind = 'audio' | 'image' | 'cover'
  const uploading = ref<UploadKind | ''>('')
  const deleting = ref(false)
  const canSave = computed(() => Boolean(form.value.name.trim() && form.value.image && (!music.value || form.value.cover)) && !uploading.value && !saving.value)
  let request = 0

  async function load() {
    const version = ++request
    loading.value = true
    try {
      const { data } = await qf.timelineMedia(kind.value)
      if (request === version) rows.value = data.templates
    } catch (err) {
      if (request === version) ElMessage.error(err instanceof Error ? err.message : '素材加载失败')
    } finally { if (request === version) loading.value = false }
  }

  watch(kind, () => { dialog.value = false; rows.value = []; void load() }, { immediate: true })

  function edit(row?: TimelineMediaItem) {
    if (saving.value || uploading.value || deleting.value) return
    form.value = row ? { ...row } : blank()
    dialog.value = true
  }

  async function upload(picked: UploadFile, targetKind: UploadKind) {
    const file = picked.raw
    if (!file || uploading.value || saving.value) return
    const target = form.value
    const isAudio = targetKind === 'audio'
    if (file.size > 16 * 1024 * 1024 || !(isAudio ? /\.(mp3|wav)$/i : /\.(png|jpe?g|webp)$/i).test(file.name)) {
      ElMessage.error(isAudio ? '请上传不超过 16 MB 的 MP3 或 WAV' : '请上传不超过 16 MB 的 PNG、JPEG 或 WebP')
      return
    }
    uploading.value = targetKind
    try {
      const base64 = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader()
        reader.onload = () => resolve(String(reader.result).split(',')[1] || '')
        reader.onerror = () => reject(new Error('读取文件失败'))
        reader.readAsDataURL(file)
      })
      const { data } = await qf.uploadTimelineMedia(isAudio ? 'audio' : 'image', base64)
      if (form.value !== target || kind.value !== target.kind) return
      if (targetKind === 'cover') {
        target.cover = data.url
        target.coverUrl = data.url
      } else {
        target.image = data.url
        target.imageUrl = data.url
        if (!target.name.trim()) target.name = file.name.replace(/\.[^.]+$/, '').slice(0, 80)
      }
    } catch (err) {
      ElMessage.error(err instanceof Error ? err.message : '上传失败')
    } finally { uploading.value = '' }
  }

  async function save() {
    if (!canSave.value) return
    saving.value = true
    try {
      await qf.saveTimelineMedia(form.value)
      dialog.value = false
      ElMessage.success('已保存')
      await load()
    } catch (err) {
      ElMessage.error(err instanceof Error ? err.message : '保存失败')
    } finally { saving.value = false }
  }

  async function remove(row: TimelineMediaItem) {
    if (deleting.value) return
    try { await ElMessageBox.confirm(`从素材库删除「${row.name}」？已使用的素材不会被删除。`, '删除素材', { type: 'warning' }) }
    catch { return }
    if (deleting.value) return
    deleting.value = true
    try { await qf.deleteTimelineMedia(row.id, row.kind); await load() }
    catch (err) { ElMessage.error(err instanceof Error ? err.message : '删除失败') }
    finally { deleting.value = false }
  }
</script>

<style scoped>
  .media-preview { width: min(240px, 100%); display: block; }
  .image-preview { width: 104px; height: 58px; }
  .music-preview-row { display: flex; align-items: center; gap: 8px; }
  .music-cover { flex: none; width: 44px; height: 44px; border-radius: 6px; }
  .music-cover.is-large { width: 72px; height: 72px; }
  .upload-grid { display: grid; gap: 0 12px; }
  .upload-grid.has-cover { grid-template-columns: repeat(auto-fit, minmax(min(100%, 190px), 1fr)); }
  .upload-card { box-sizing: border-box; width: 100%; min-height: 106px; padding: 12px; border: 1px dashed var(--el-border-color); border-radius: 8px; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 8px; }
  .upload-card small { color: var(--el-text-color-secondary); font-size: 12px; line-height: 1.3; }
</style>
