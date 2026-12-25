<!-- PC 和小程序各自管理首页轮播图。 -->
<template>
  <div class="admin-page p-4">
    <div class="flex items-center justify-between mb-4">
      <div>
        <h2 class="text-lg font-semibold">{{ pageTitle }}</h2>
        <p class="text-sm text-gray-500">
          只展示「启用」的条目，排序数字越小越靠前。{{ isPC ? 'PC 首页自动轮播，建议使用约 2.3:1 的横图。停用全部已配置的条目可隐藏轮播区。' : '用于小程序首页顶部。' }}
        </p>
      </div>
      <ElSpace>
        <ElButton :loading="loading" @click="load">刷新</ElButton>
        <ElButton type="primary" :disabled="busy || saving || uploading" @click="openCreate">新建轮播图</ElButton>
      </ElSpace>
    </div>

    <ElCard shadow="never">
      <ElTable :data="banners" v-loading="loading" size="small" border :empty-text="`还没有${pageTitle}`">
        <ElTableColumn label="预览" width="170">
          <template #default="{ row }">
            <ElImage
              v-if="row.image"
              :src="imageSrc(row.imageUrl || row.image)"
              fit="cover"
              :preview-src-list="[imageSrc(row.imageUrl || row.image)]"
              preview-teleported
              style="width: 132px; height: 74px; border-radius: 8px"
            />
            <span v-else class="text-xs text-gray-400">未设置</span>
          </template>
        </ElTableColumn>

        <ElTableColumn label="文案" min-width="300">
          <template #default="{ row }">
            <div class="flex items-center gap-2">
              <ElTag size="small" effect="plain">{{ row.badge || '无角标' }}</ElTag>
              <span class="font-medium">{{ row.title }}</span>
            </div>
            <div class="text-xs text-gray-500 mt-1">{{ row.subtitle || '—' }}</div>
            <div v-if="isPC && row.link" class="text-xs text-gray-500 mt-1 break-all">跳转：{{ row.link }}</div>
          </template>
        </ElTableColumn>

        <ElTableColumn label="排序" width="80" align="center">
          <template #default="{ row }">{{ row.sort }}</template>
        </ElTableColumn>

        <ElTableColumn label="状态" width="92">
          <template #default="{ row }">
            <ElTag :type="row.enabled ? 'success' : 'info'" size="small">
              {{ row.enabled ? '启用中' : '已停用' }}
            </ElTag>
          </template>
        </ElTableColumn>

        <ElTableColumn label="更新时间" width="160">
          <template #default="{ row }">{{ time(row.updatedAt) }}</template>
        </ElTableColumn>

        <ElTableColumn label="操作" width="150" fixed="right">
          <template #default="{ row }">
            <ElButton size="small" :disabled="busy" @click="openEdit(row as HomeBanner)">编辑</ElButton>
            <ElButton size="small" type="danger" :disabled="busy" @click="remove(row as HomeBanner)">删除</ElButton>
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>

    <ElDialog
      v-model="dialog"
      :title="form.id ? '编辑轮播图' : '新建轮播图'"
      width="680px"
      :close-on-click-modal="false"
      :close-on-press-escape="!uploading && !saving"
      :show-close="!uploading && !saving"
    >
      <ElForm label-width="96px" label-position="right">
        <ElFormItem label="轮播图片" required>
          <div class="w-full">
            <div class="flex items-start gap-4">
              <div class="banner-thumb">
                <ElImage
                  v-if="form.image"
                  :src="imageSrc(form.image)"
                  fit="cover"
                  style="width: 240px; height: 135px; border-radius: 10px"
                />
                <div v-else class="banner-thumb-empty">还没有图片</div>
              </div>
              <div class="flex flex-col gap-2">
                <ElUpload
                  :auto-upload="false"
                  :show-file-list="false"
                  accept="image/jpeg,image/png,image/webp"
                  :on-change="onPick"
                >
                  <ElButton :loading="uploading">上传图片</ElButton>
                </ElUpload>
                <span class="text-xs text-gray-500">jpg / png / webp，单张不超过 8 MB</span>
              </div>
            </div>
            <ElInput
              v-model="form.image"
              class="mt-3"
              placeholder="也可以直接填图片地址：https://… 或 /media/…"
            />
          </div>
        </ElFormItem>

        <ElFormItem label="角标文字">
          <ElInput v-model="form.badge" maxlength="32" show-word-limit placeholder="如：模型上新" />
          <div class="text-xs text-gray-400 mt-1">显示在轮播图上，可留空。</div>
        </ElFormItem>

        <ElFormItem v-if="isPC" label="跳转地址">
          <ElInput v-model="form.link" maxlength="1024" placeholder="站内路径，如 /templates；或 HTTPS 链接" />
          <span class="text-xs text-gray-500">留空只展示图片，不跳转。</span>
        </ElFormItem>

        <ElFormItem label="主标题" required>
          <ElInput v-model="form.title" maxlength="120" show-word-limit placeholder="如：seedance 2.5 全量开放" />
        </ElFormItem>

        <ElFormItem label="副标题">
          <ElInput
            v-model="form.subtitle"
            maxlength="200"
            show-word-limit
            placeholder="如：探索更真实、清晰的影像创作"
          />
        </ElFormItem>

        <ElFormItem label="排序">
          <ElInputNumber v-model="form.sort" :min="-9999" :max="9999" :step="10" />
          <span class="ml-2 text-xs text-gray-400">数字小的排前面</span>
        </ElFormItem>

        <ElFormItem label="启用">
          <ElSwitch v-model="form.enabled" />
          <span class="ml-2 text-xs text-gray-400">关闭后对应首页不再显示这张</span>
        </ElFormItem>
      </ElForm>

      <template #footer>
        <ElButton :disabled="uploading || saving" @click="dialog = false">取消</ElButton>
        <ElButton type="primary" :loading="saving" :disabled="uploading" @click="submit">保存</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox, type UploadFile } from 'element-plus'
  import qf, { type BannerPlatform, type HomeBanner } from '@/api/qianfilm'
  import { time } from '@/utils/admin'

  defineOptions({ name: 'AdminMiniAppBanners' })

  const props = withDefaults(defineProps<{ platform?: BannerPlatform }>(), { platform: 'miniapp' })
  const isPC = computed(() => props.platform === 'pc')
  const pageTitle = computed(() => isPC.value ? 'PC 端轮播图' : '小程序轮播图')

  const loading = ref(false)
  const saving = ref(false)
  const uploading = ref(false)
  const busy = ref(false)
  const dialog = ref(false)
  const banners = ref<HomeBanner[]>([])

  function emptyForm(): HomeBanner {
    return {
      id: '',
      image: '',
      badge: isPC.value ? '' : '模型上新',
      title: '',
      subtitle: '',
      link: '',
      sort: 0,
      enabled: true
    }
  }

  const form = ref<HomeBanner>(emptyForm())

  function imageSrc(url: string): string {
    if (!url) return ''
    if (url.startsWith('http://') || url.startsWith('https://') || url.startsWith('data:')) return url
    return '/qianapi' + (url.startsWith('/') ? url : '/' + url)
  }

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.homeBanners(props.platform)
      banners.value = Array.isArray(data?.banners) ? data.banners : []
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  function openCreate() {
    form.value = emptyForm()
    dialog.value = true
  }

  function openEdit(r: HomeBanner) {
    form.value = {
      id: r.id,
      image: r.image,
      badge: r.badge || '',
      title: r.title || '',
      subtitle: r.subtitle || '',
      link: r.link || '',
      sort: r.sort || 0,
      enabled: !!r.enabled
    }
    dialog.value = true
  }

  async function onPick(file: UploadFile) {
    const raw = file.raw
    if (!raw) return
    if (!/\.(jpe?g|png|webp)$/i.test(raw.name || '')) {
      ElMessage.error('只支持 jpg / png / webp 图片')
      return
    }
    if (raw.size > 8 * 1024 * 1024) {
      ElMessage.error('图片不能超过 8 MB')
      return
    }
    uploading.value = true
    try {
      const { data } = await qf.uploadHomeBanner(props.platform, raw)
      form.value.image = isPC.value ? data.path || data.url : data.url
      ElMessage.success('图片已上传，记得保存轮播图')
    } catch (e: any) {
      ElMessage.error(e?.message || '上传失败')
    } finally {
      uploading.value = false
    }
  }

  async function submit() {
    if (uploading.value || saving.value) return
    if (!form.value.image.trim()) {
      ElMessage.error('请上传或填写轮播图片')
      return
    }
    if (!form.value.title.trim()) {
      ElMessage.error('请填写主标题')
      return
    }
    saving.value = true
    try {
      await qf.saveHomeBanner(props.platform, {
        id: form.value.id,
        image: form.value.image.trim(),
        badge: form.value.badge.trim(),
        title: form.value.title.trim(),
        subtitle: form.value.subtitle.trim(),
        link: form.value.link?.trim(),
        sort: form.value.sort,
        enabled: form.value.enabled
      })
      ElMessage.success(form.value.id ? '已保存' : '轮播图已创建')
      dialog.value = false
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      saving.value = false
    }
  }

  async function remove(r: HomeBanner) {
    try {
      await ElMessageBox.confirm(`确定删除「${r.title}」这张轮播图吗？`, '删除轮播图', {
        type: 'warning',
        confirmButtonText: '删除',
        cancelButtonText: '取消'
      })
    } catch {
      return
    }
    busy.value = true
    try {
      await qf.deleteHomeBanner(props.platform, r.id)
      ElMessage.success('已删除')
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '删除失败')
    } finally {
      busy.value = false
    }
  }

  load()
</script>

<style scoped>
  .banner-thumb-empty {
    width: 240px;
    height: 135px;
    border-radius: 10px;
    border: 1px dashed #d0d5dd;
    display: flex;
    align-items: center;
    justify-content: center;
    color: #98a2b3;
    font-size: 12px;
  }
</style>
