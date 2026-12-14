<template>
  <div class="admin-page p-4">
    <div class="flex flex-wrap items-center justify-between gap-3 mb-4">
      <div>
        <h2 class="text-lg font-semibold">协议管理</h2>
        <p class="text-sm text-gray-500">
          网页和微信小程序共用这两份协议。保存后，两个端的登录页与设置页都会读取最新内容。
        </p>
      </div>
      <ElButton :loading="loading" @click="load">刷新</ElButton>
    </div>

    <ElTabs v-model="active" v-loading="loading">
      <ElTabPane
        v-for="doc in docs"
        :key="doc.slug"
        :label="doc.title || labelOf(doc.slug)"
        :name="doc.slug"
      >
        <ElCard shadow="never">
          <ElForm label-width="96px">
            <ElFormItem label="协议标题">
              <ElInput v-model="doc.title" maxlength="120" show-word-limit />
            </ElFormItem>
            <ElFormItem label="协议内容">
              <ElInput
                v-model="doc.content"
                type="textarea"
                :rows="24"
                maxlength="200000"
                show-word-limit
                resize="vertical"
              />
            </ElFormItem>
            <ElFormItem>
              <div class="flex flex-wrap items-center gap-3">
                <ElButton type="primary" :loading="saving[doc.slug]" @click="save(doc)">
                  保存
                </ElButton>
                <ElTag v-if="!doc.saved" type="warning" size="small">当前是内置模板，尚未保存</ElTag>
                <span v-else class="text-xs text-gray-400">
                  最后保存：{{ doc.updatedAt ? time(doc.updatedAt) : '—' }}
                </span>
              </div>
            </ElFormItem>
          </ElForm>
        </ElCard>
      </ElTabPane>
    </ElTabs>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf, { type LegalDoc } from '@/api/qianfilm'
  import { time } from '@/utils/admin'

  defineOptions({ name: 'AdminLegal' })

  const loading = ref(false)
  const active = ref('user-agreement')
  const docs = ref<LegalDoc[]>([])
  const saving = reactive<Record<string, boolean>>({})

  function labelOf(slug: string) {
    return slug === 'privacy-agreement' ? '隐私协议' : '用户协议'
  }

  async function load() {
    loading.value = true
    try {
      const { data } = await qf.legalDocs()
      docs.value = Array.isArray(data?.docs) ? data.docs : []
      if (docs.value.length && !docs.value.some((doc) => doc.slug === active.value)) {
        active.value = docs.value[0].slug
      }
    } catch (e: any) {
      ElMessage.error(e?.message || '协议加载失败')
    } finally {
      loading.value = false
    }
  }

  async function save(doc: LegalDoc) {
    if (!String(doc.title || '').trim()) {
      ElMessage.warning('协议标题不能为空')
      return
    }
    if (!String(doc.content || '').trim()) {
      ElMessage.warning('协议内容不能为空')
      return
    }
    saving[doc.slug] = true
    try {
      const { data } = await qf.saveLegalDoc({
        slug: doc.slug,
        title: String(doc.title).trim(),
        content: String(doc.content).trim()
      })
      if (data?.doc) {
        const index = docs.value.findIndex((item) => item.slug === doc.slug)
        if (index >= 0) docs.value[index] = data.doc
      }
      ElMessage.success('协议已发布到网页和小程序')
    } catch (e: any) {
      ElMessage.error(e?.message || '协议保存失败')
    } finally {
      saving[doc.slug] = false
    }
  }

  onMounted(load)
</script>
