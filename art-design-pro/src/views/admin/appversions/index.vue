<!-- 客户端版本管理：上传安装包 / 外部下载地址，发布后前台 #/download 匿名可下 -->
<template>
  <div class="admin-page p-4">
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">版本管理</h2>
        <p class="text-sm text-gray-500">
          发布客户端安装包或外部下载地址。只有「已发布」的版本才会出现在前台下载页。
        </p>
      </div>
      <ElSpace>
        <ElButton :loading="loading" @click="load">刷新</ElButton>
        <ElButton type="primary" @click="openCreate">新建版本</ElButton>
      </ElSpace>
    </div>

    <ElCard shadow="never" class="mb-4">
      <div class="flex flex-wrap gap-x-8 gap-y-2 text-sm">
        <div>
          <span class="text-gray-500">安装包目录：</span>
          <span class="font-mono text-xs">DATA_DIR/apps/</span>
        </div>
        <div>
          <span class="text-gray-500">匿名下载：</span>
          <span class="font-mono text-xs">/qianapi/app/download/&lt;版本id&gt;</span>
        </div>
        <div>
          <span class="text-gray-500">客户端检查更新：</span>
          <span class="font-mono text-xs">/qianapi/app/latest?platform=android</span>
        </div>
      </div>
    </ElCard>

    <ElCard shadow="never">
      <div class="flex items-center justify-between mb-3">
        <div class="flex items-center gap-3">
          <ElSelect v-model="platformFilter" style="width: 130px" size="small">
            <ElOption label="全部平台" value="" />
            <ElOption
              v-for="p in platforms"
              :key="p"
              :label="platformLabel(p)"
              :value="p"
            />
          </ElSelect>
          <ElSelect v-model="publishFilter" style="width: 130px" size="small">
            <ElOption label="全部状态" value="" />
            <ElOption label="已发布" value="published" />
            <ElOption label="未发布" value="draft" />
          </ElSelect>
          <span class="text-xs text-gray-400">共 {{ filtered.length }} 个版本</span>
        </div>
      </div>

      <ElTable :data="filtered" v-loading="loading" size="small" border empty-text="还没有发布过任何版本">
        <ElTableColumn label="平台" width="100">
          <template #default="{ row }">
            <ElTag size="small" effect="plain">{{ platformLabel(row.platform) }}</ElTag>
          </template>
        </ElTableColumn>

        <ElTableColumn label="版本" min-width="150">
          <template #default="{ row }">
            <div class="font-medium">
              {{ row.version }}
              <span class="text-xs text-gray-400 font-normal">({{ row.buildNo }})</span>
            </div>
            <div class="text-xs text-gray-500">
              渠道：{{ row.channel === 'beta' ? '测试' : '正式' }}
              <span v-if="row.forceUpdate" class="text-red-500 ml-1">强制更新</span>
            </div>
          </template>
        </ElTableColumn>

        <ElTableColumn label="安装包" min-width="220">
          <template #default="{ row }">
            <div v-if="row.hasFile" class="text-xs break-all">{{ row.fileName || '—' }}</div>
            <div v-else class="text-xs break-all text-gray-500">
              外部地址：{{ row.downloadPath || '—' }}
            </div>
            <div class="text-xs text-gray-400">
              {{ row.hasFile ? bytes(row.fileBytes) : '外链' }}
            </div>
          </template>
        </ElTableColumn>

        <ElTableColumn label="下载次数" width="95" align="right">
          <template #default="{ row }">{{ row.downloads }}</template>
        </ElTableColumn>

        <ElTableColumn label="状态" width="90">
          <template #default="{ row }">
            <ElTag :type="row.published ? 'success' : 'info'" size="small">
              {{ row.published ? '已发布' : '未发布' }}
            </ElTag>
          </template>
        </ElTableColumn>

        <ElTableColumn label="更新时间" width="150">
          <template #default="{ row }">{{ time(row.updatedAt) }}</template>
        </ElTableColumn>

        <ElTableColumn label="操作" width="270" fixed="right">
          <template #default="{ row }">
            <ElButton size="small" :disabled="busy" @click="openEdit(row)">编辑</ElButton>
            <ElButton
              v-if="row.published"
              size="small"
              type="warning"
              :disabled="busy"
              @click="act(row, 'unpublish')"
            >
              下线
            </ElButton>
            <ElButton
              v-else
              size="small"
              type="primary"
              :disabled="busy || !row.downloadPath"
              @click="act(row, 'publish')"
            >
              发布
            </ElButton>
            <ElButton size="small" :disabled="!row.downloadUrl" @click="copy(row.downloadUrl)">
              复制链接
            </ElButton>
            <ElButton size="small" type="danger" :disabled="busy" @click="act(row, 'remove')">
              删除
            </ElButton>
          </template>
        </ElTableColumn>
      </ElTable>

      <div class="mt-3 flex items-center justify-end gap-2">
        <ElButton size="small" :disabled="!latest?.downloadUrl" @click="copy(latest!.downloadUrl)">
          复制最新版链接
        </ElButton>
      </div>
    </ElCard>

    <!-- 新建 / 编辑 -->
    <ElDialog
      v-model="dialog"
      :title="form.id ? '编辑版本' : '新建版本'"
      width="640px"
      :close-on-click-modal="false"
    >
      <ElForm label-width="96px" label-position="right">
        <ElFormItem label="平台" required>
          <ElSelect v-model="form.platform" style="width: 100%">
            <ElOption
              v-for="p in platforms"
              :key="p"
              :label="platformLabel(p)"
              :value="p"
            />
          </ElSelect>
        </ElFormItem>

        <ElFormItem label="版本号" required>
          <ElInput v-model="form.version" placeholder="如 1.2.0（展示给用户看的）" />
        </ElFormItem>

        <ElFormItem label="构建号">
          <ElInputNumber v-model="form.buildNo" :min="0" :max="100000000" :step="1" />
          <span class="ml-2 text-xs text-gray-400">客户端用它比新旧，必须递增；1.10.0 比 1.9.0 新</span>
        </ElFormItem>

        <ElFormItem label="发布渠道">
          <ElRadioGroup v-model="form.channel">
            <ElRadioButton value="stable">正式</ElRadioButton>
            <ElRadioButton value="beta">测试</ElRadioButton>
          </ElRadioGroup>
        </ElFormItem>

        <ElFormItem label="安装包来源">
          <ElRadioGroup v-model="form.source">
            <ElRadioButton value="file">上传安装包</ElRadioButton>
            <ElRadioButton value="url">外部下载地址</ElRadioButton>
          </ElRadioGroup>
        </ElFormItem>

        <ElFormItem v-if="form.source === 'file'" label="安装包">
          <div class="w-full">
            <div class="flex items-center gap-3">
              <ElUpload
                :auto-upload="false"
                :show-file-list="false"
                accept=".apk,.aab,.ipa,.exe,.msi,.dmg,.pkg,.zip"
                :on-change="onPick"
              >
                <ElButton :loading="uploading">选择文件</ElButton>
              </ElUpload>
              <span class="text-xs text-gray-500">
                支持 apk / aab / ipa / exe / msi / dmg / pkg / zip，单个不超过 512 MB
              </span>
            </div>
            <div v-if="form.fileName" class="mt-2 flex items-center gap-2 text-xs">
              <ElTag size="small" type="success" effect="plain">已上传</ElTag>
              <span class="break-all">{{ form.fileName }}</span>
              <span class="text-gray-400">{{ bytes(form.fileBytes) }}</span>
            </div>
            <ElProgress
              v-if="uploading || uploadPercent > 0"
              :percentage="uploadPercent"
              :status="uploadPercent >= 100 ? 'success' : undefined"
              class="mt-2"
            />
            <div v-if="form.id && form.hasFile && !form.stored" class="mt-1 text-xs text-gray-400">
              不重新选择文件就继续用当前这个包
            </div>
          </div>
        </ElFormItem>

        <ElFormItem v-if="form.source === 'url'" label="下载地址" required>
          <ElInput
            v-model="form.downloadURL"
            placeholder="https://cdn.example.com/qianying-1.2.0.apk"
          />
          <div class="text-xs text-gray-400 mt-1">
            已经上传到对象存储或应用市场时填这里；填了外部地址会覆盖本地上传的包
          </div>
        </ElFormItem>

        <ElFormItem label="更新说明">
          <ElInput
            v-model="form.changelog"
            type="textarea"
            :rows="5"
            maxlength="5000"
            show-word-limit
            placeholder="一行一条，前台下载页会按行展示"
          />
        </ElFormItem>

        <ElFormItem label="强制更新">
          <ElSwitch v-model="form.forceUpdate" />
          <span class="ml-2 text-xs text-gray-400">打开后旧版本客户端必须更新才能继续用</span>
        </ElFormItem>

        <ElFormItem label="立即发布">
          <ElSwitch v-model="form.published" />
          <span class="ml-2 text-xs text-gray-400">建议先传包核对无误再发布</span>
        </ElFormItem>
      </ElForm>
      <template #footer>
        <ElButton @click="dialog = false">取消</ElButton>
        <ElButton type="primary" :loading="saving" @click="submit">保存</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox, type UploadFile } from 'element-plus'
  import qf, { type AppVersion } from '@/api/qianfilm'
  import { bytes, time } from '@/utils/admin'

  defineOptions({ name: 'AdminAppVersions' })

  const PLATFORM_LABELS: Record<string, string> = {
    android: '安卓',
    ios: 'iOS',
    windows: 'Windows',
    macos: 'macOS',
    harmony: '鸿蒙'
  }
  const platformLabel = (p: string) => PLATFORM_LABELS[p] || p || '—'

  const loading = ref(false)
  const busy = ref(false)
  const saving = ref(false)
  const uploading = ref(false)
  const uploadPercent = ref(0)
  const dialog = ref(false)

  const versions = ref<AppVersion[]>([])
  const platforms = ref<string[]>(['android', 'ios', 'windows', 'macos', 'harmony'])
  const platformFilter = ref('')
  const publishFilter = ref('')

  const emptyForm = () => ({
    id: '',
    platform: 'android',
    version: '',
    buildNo: 0,
    channel: 'stable',
    source: 'file' as 'file' | 'url',
    // 上传接口返回的三个字段，保存时原样带回
    stored: '',
    fileName: '',
    fileBytes: 0,
    // 这条版本库里是否已经有包（编辑时用）
    hasFile: false,
    downloadURL: '',
    changelog: '',
    forceUpdate: false,
    published: false
  })
  const form = ref(emptyForm())

  const filtered = computed(() => {
    return versions.value.filter((v) => {
      if (platformFilter.value && v.platform !== platformFilter.value) return false
      if (publishFilter.value === 'published' && !v.published) return false
      if (publishFilter.value === 'draft' && v.published) return false
      return true
    })
  })

  /** 「最新版」= 已发布里构建号最大的一条，用来给个一键复制 */
  const latest = computed(() => {
    const list = versions.value.filter((v) => v.published && v.downloadUrl)
    if (!list.length) return null
    return list.reduce((a, b) => (b.buildNo > a.buildNo ? b : a))
  })

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.appVersions()
      versions.value = Array.isArray(data?.versions) ? data.versions : []
      if (Array.isArray(data?.platforms) && data.platforms.length) platforms.value = data.platforms
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  function openCreate() {
    form.value = emptyForm()
    uploadPercent.value = 0
    dialog.value = true
  }

  // ElTable 插槽给的 row 类型是 DefaultRow，运行时就是接口返回的那条记录
  function openEdit(row: any) {
    form.value = {
      ...emptyForm(),
      id: row.id,
      platform: row.platform,
      version: row.version,
      buildNo: row.buildNo,
      channel: row.channel || 'stable',
      // 有本地包就默认还是「上传安装包」，只有外链的默认「外部地址」
      source: row.hasFile ? 'file' : 'url',
      hasFile: row.hasFile,
      fileName: row.fileName || '',
      fileBytes: row.fileBytes || 0,
      downloadURL: row.hasFile ? '' : row.downloadPath || '',
      changelog: row.changelog || '',
      forceUpdate: !!row.forceUpdate,
      published: !!row.published
    }
    uploadPercent.value = 0
    dialog.value = true
  }

  /** 选完文件立刻上传：安装包大，先传完再保存，避免表单提交时一起等 */
  async function onPick(file: UploadFile) {
    const raw = file.raw
    if (!raw) return
    if (raw.size > 512 * 1024 * 1024) {
      ElMessage.error('安装包不能超过 512 MB')
      return
    }
    uploading.value = true
    uploadPercent.value = 0
    try {
      const { data } = await qf.uploadAppPackage(raw, (p) => {
        uploadPercent.value = p
      })
      form.value.stored = data.stored
      form.value.fileName = data.fileName
      form.value.fileBytes = data.fileBytes
      form.value.hasFile = true
      ElMessage.success('安装包已上传，记得点保存挂到版本上')
    } catch (e: any) {
      uploadPercent.value = 0
      ElMessage.error(e?.message || '上传失败')
    } finally {
      uploading.value = false
    }
  }

  async function submit() {
    const f = form.value
    if (!f.platform) return ElMessage.warning('请选择平台')
    if (!f.version.trim()) return ElMessage.warning('请填写版本号')
    if (f.source === 'url' && !f.downloadURL.trim()) return ElMessage.warning('请填写下载地址')
    if (f.source === 'file' && !f.stored && !f.hasFile) {
      return ElMessage.warning('请上传安装包，或切换成外部下载地址')
    }

    const payload: Record<string, any> = {
      platform: f.platform,
      version: f.version.trim(),
      buildNo: Number(f.buildNo) || 0,
      channel: f.channel,
      changelog: f.changelog,
      forceUpdate: f.forceUpdate,
      published: f.published
    }
    if (f.id) payload.id = f.id
    if (f.source === 'file') {
      // 只有这次真传了新包才带 stored；否则后端保留原包
      if (f.stored) {
        payload.stored = f.stored
        payload.fileName = f.fileName
        payload.fileBytes = f.fileBytes
      }
    } else {
      payload.downloadURL = f.downloadURL.trim()
    }

    saving.value = true
    try {
      await qf.saveAppVersion(payload)
      ElMessage.success(f.id ? '已保存' : '版本已创建')
      dialog.value = false
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      saving.value = false
    }
  }

  const ACTION_TEXT: Record<string, string> = {
    publish: '发布',
    unpublish: '下线',
    remove: '删除'
  }

  async function act(row: any, action: 'publish' | 'unpublish' | 'remove') {
    const text = ACTION_TEXT[action] || '操作'
    if (action === 'remove') {
      try {
        await ElMessageBox.confirm(
          `确定删除 ${platformLabel(row.platform)} ${row.version} 吗？安装包文件也会一起删掉，已发出去的下载链接会失效。`,
          '删除版本',
          { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' }
        )
      } catch {
        return
      }
    }
    busy.value = true
    try {
      await qf.appVersionAction(row.id, action)
      ElMessage.success(`已${text}`)
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || `${text}失败`)
    } finally {
      busy.value = false
    }
  }

  async function copy(url: string) {
    if (!url) return
    try {
      await navigator.clipboard.writeText(url)
      ElMessage.success('下载链接已复制')
    } catch {
      // http 页面里 clipboard 不可用（非安全上下文），退回手动选中
      ElMessageBox.alert(url, '复制失败，请手动复制', { confirmButtonText: '知道了' })
    }
  }

  onMounted(load)
</script>
