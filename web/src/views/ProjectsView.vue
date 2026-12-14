<script setup lang="ts">
/**
 * 项目中心，对应原项目 app.js:318 的 projects()。
 *
 * 版式照「工作台」：左侧新建面板，右侧一行标题 + 搜索 + 操作，
 * 项目按行排列（缩略图 / 标题 / 元信息 / 行内操作）。
 * 搜索是「输入停 350ms 自动查」，回车仍然立即查。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import AppIcon from '@/components/AppIcon.vue'
import ProjectRow from '@/components/ProjectRow.vue'
import { useProjectStore } from '@/stores/project'
import { importBackup, uploadMedia } from '@/api/workspace'
import { toast } from '@/composables/toast'
import { useChunkedRender } from '@/composables/useChunkedRender'
import { confirmDialog, promptDialog } from '@/composables/confirm'
import { projectRoute } from '@/utils/projectRoute'
import { mediaUrl } from '@/utils/media'
import { t } from '@/i18n'

const router = useRouter()
const projects = useProjectStore()

// 全部 / 创作中 / 已归档
const filter = ref<'all' | 'active' | 'archived'>('all')
const keyword = ref('')
const busy = ref(false)

const filterLabel = computed(() => {
  if (filter.value === 'archived') return t('已归档')
  if (filter.value === 'active') return t('创作中')
  return t('全部')
})

// 对应 state.projectSort：updated / created / title
const sort = ref<'updated' | 'created' | 'title'>('updated')
const sortOptions = [
  ['updated', '最近修改'],
  ['created', '最近创建'],
  ['title', '项目名称'],
] as const

/**
 * 列表完全由服务端分页/排序/过滤：本地不再对全量数组排序，
 * 否则翻页后只能排「已加载的那部分」，顺序会跳。
 */
const visible = computed(() => projects.list)

// 每帧只铺 8 行：首屏响应优先，剩下的在后续动画帧里补齐。
const { shown, pending } = useChunkedRender(visible, 8)

function archivedParam(): 'all' | 'false' | 'true' {
  if (filter.value === 'archived') return 'true'
  if (filter.value === 'active') return 'false'
  return 'all'
}

async function load() {
  busy.value = true
  projects.search = keyword.value.trim()
  try {
    await projects.fetchList({ archived: archivedParam(), sort: sort.value })
  } catch {
    toast(projects.lastError || '加载项目失败', true)
  } finally {
    busy.value = false
  }
}

/** 加载下一页；失败不打断当前列表 */
async function loadMore() {
  try {
    await projects.fetchMore()
  } catch {
    toast(projects.lastError || '加载更多失败', true)
  }
}

/** 全部 / 创作中 / 已归档：切换后立即重查 */
function setFilter(next: 'all' | 'active' | 'archived') {
  if (filter.value === next) return
  filter.value = next
  void load()
}

/** 清空搜索词并立即重查，避免用户还要自己再点一次「搜索」 */
function clearSearch() {
  if (!keyword.value) return
  keyword.value = ''
  void load()
}

// 排序切换即时重查（原项目是点「应用排序」提交，这里两者都保留）
watch(sort, () => {
  void load()
})

/**
 * 搜索改成「停下来就查」：输入后 350ms 自动查一次，回车仍然立即查。
 * 少一个搜索按钮，工具条干净很多。
 */
let searchTimer: ReturnType<typeof setTimeout> | undefined
watch(keyword, () => {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    if (keyword.value.trim() === projects.search) return
    void load()
  }, 350)
})

/** 导入文字备份：选择导出的 JSON，POST /projects/import 建新项目 */
const backupInput = ref<HTMLInputElement | null>(null)

function pickBackup() {
  backupInput.value?.click()
}

async function onBackupFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  try {
    const backup = JSON.parse(await file.text())
    if (!(await confirmDialog(`导入备份「${String(backup?.project?.title || file.name)}」为新项目？`))) return
    busy.value = true
    const p = await importBackup(backup)
    await projects.fetchList()
    toast(t('备份已导入'))
    void router.push(projectRoute(p))
  } catch (err) {
    toast(err instanceof Error ? err.message : '导入失败，请检查备份文件', true)
  } finally {
    busy.value = false
  }
}

async function archive(id: string, archived: boolean) {
  try {
    await projects.archive(id, archived)
    toast(archived ? '项目已归档' : '项目已恢复')
  } catch {
    toast(projects.lastError || '操作失败', true)
  }
}

/**
 * 重命名 / 复制。原版是弹一个只含「项目名称」的对话框，
 * 成功文案分别是「项目名称已保存」和「独立副本已创建」（复制后跳到新项目）。
 */
function findProject(id: string) {
  return projects.list.find((p) => p.id === id)
}

const editOpen = ref(false)
const editId = ref('')
const editTitle = ref('')
const editCover = ref('')
const editCoverDirty = ref(false)
const editSaving = ref(false)
const editUploading = ref(false)
const coverInput = ref<HTMLInputElement | null>(null)

function openEditProject(id: string) {
  const p = findProject(id)
  if (!p) return
  editId.value = id
  editTitle.value = p.title || ''
  editCover.value = p.cover || ''
  editCoverDirty.value = false
  editOpen.value = true
}

function closeEditProject() {
  if (editSaving.value) return
  editOpen.value = false
}

function pickCover() {
  coverInput.value?.click()
}

async function onCoverFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (!file.type.startsWith('image/')) {
    toast('请选择图片文件', true)
    return
  }
  editUploading.value = true
  try {
    const uploaded = await uploadMedia('image', file)
    editCover.value = uploaded.url
    editCoverDirty.value = true
  } catch (err) {
    toast(err instanceof Error ? err.message : '封面上传失败', true)
  } finally {
    editUploading.value = false
  }
}

function clearCover() {
  editCover.value = ''
  editCoverDirty.value = true
}

async function saveEditProject() {
  const title = editTitle.value.trim()
  if (!title) {
    toast('项目名称不能为空', true)
    return
  }
  editSaving.value = true
  try {
    await projects.updateMeta(editId.value, {
      title,
      ...(editCoverDirty.value ? { coverImage: editCover.value } : {}),
    })
    toast(t('项目名称已保存'))
    editOpen.value = false
  } catch {
    toast(projects.lastError || '保存失败', true)
  } finally {
    editSaving.value = false
  }
}

async function removeProject(id: string) {
  const p = findProject(id)
  const name = p?.title || id
  if (!(await confirmDialog(`确定永久删除项目「${name}」吗？删除后无法恢复。`))) return
  try {
    await projects.remove(id)
    toast('项目已删除')
  } catch {
    toast(projects.lastError || '删除失败', true)
  }
}

async function copyProject(id: string) {
  const p = findProject(id)
  const title = await promptDialog(t('新项目名称'), p ? `${p.title}（副本）` : '')
  if (title === null) return
  const next = title.trim()
  if (!next) return
  try {
    const created = await projects.copy(id, next)
    toast(t('独立副本已创建'))
    void router.push(projectRoute(created))
  } catch {
    toast(projects.lastError || '复制失败', true)
  }
}

onMounted(() => {
  keyword.value = projects.search
  void load()
})

onBeforeUnmount(() => {
  if (searchTimer) clearTimeout(searchTimer)
})
</script>
<template>
  <main class="tago-projects page">
    <div class="pl-layout">
      <!-- 左：新建项目 -->
      <aside class="pl-create">
        <h2>{{ t('创建新项目') }}</h2>
        <div class="pl-create-panel">
          <strong>{{ t('创建新项目') }}</strong>
          <p>{{ t('从空白开始或选择模板') }}</p>
          <button type="button" class="pl-btn mint lg" @click="router.push('/home')">
            <AppIcon name="plus" />{{ t('开始创建') }}
          </button>
        </div>
      </aside>

      <!-- 右：项目列表 -->
      <section class="pl-main">
        <header class="pl-head">
          <div class="pl-head-title">
            <h1>{{ t('我的项目') }}</h1>
            <span class="pl-count">{{ filterLabel }} · {{ projects.total }} {{ t('个项目') }}</span>
          </div>

          <form class="pl-search" role="search" @submit.prevent="load">
            <AppIcon name="search" />
            <input
              id="project-search"
              v-model="keyword"
              type="search"
              maxlength="200"
              :placeholder="t('搜索项目名称或描述…')"
              :aria-label="t('搜索项目')"
            />
            <button
              v-if="keyword"
              type="button"
              class="pl-search-clear"
              :aria-label="t('清空搜索')"
              @click="clearSearch"
            >
              <AppIcon name="close" />
            </button>
          </form>

          <button type="button" class="pl-btn ghost" @click="pickBackup">
            <AppIcon name="upload" /><span class="pl-import-label">{{ t('导入文字备份') }}</span>
          </button>
          <button type="button" class="pl-btn mint" @click="router.push('/home')">
            <AppIcon name="plus" />{{ t('新建项目') }}
          </button>
        </header>

        <div class="pl-filters">
          <div class="pl-chips" role="group" :aria-label="t('项目分类')">
            <button
              type="button"
              :class="{ active: filter === 'all' }"
              :aria-pressed="filter === 'all'"
              @click="setFilter('all')"
            >
              {{ t('全部') }}
            </button>
            <button
              type="button"
              :class="{ active: filter === 'active' }"
              :aria-pressed="filter === 'active'"
              @click="setFilter('active')"
            >
              {{ t('创作中') }}
            </button>
            <button
              type="button"
              :class="{ active: filter === 'archived' }"
              :aria-pressed="filter === 'archived'"
              @click="setFilter('archived')"
            >
              {{ t('已归档') }}
            </button>
          </div>

          <label class="pl-sort">
            <select id="wf-project-sort" v-model="sort" :aria-label="t('项目排序')">
              <option v-for="[v, label] in sortOptions" :key="v" :value="v">{{ t(label) }}</option>
            </select>
            <AppIcon name="down" />
          </label>
        </div>

        <div id="project-results" class="pl-list">
          <ProjectRow
            v-for="p in shown"
            :key="p.id"
            :project="p"
            @archive="archive"
            @rename="openEditProject"
            @copy="copyProject"
            @remove="removeProject"
          />
        </div>

        <!-- 空状态：搜不到 / 归档为空 / 一个项目都没有 -->
        <div v-if="!projects.loading && !shown.length" class="projects-empty">
          <template v-if="projects.search">
            <AppIcon name="search" />
            <strong>{{ t('没有找到匹配的项目') }}</strong>
            <p>{{ t('换个关键词试试，或清空搜索查看全部项目。') }}</p>
            <button type="button" class="pl-btn ghost" @click="clearSearch">{{ t('清空搜索') }}</button>
          </template>
          <template v-else-if="filter === 'archived'">
            <AppIcon name="archive" />
            <strong>{{ t('还没有归档的项目') }}</strong>
            <p>{{ t('归档的项目会出现在这里，随时可以恢复。') }}</p>
            <button type="button" class="pl-btn ghost" @click="setFilter('all')">{{ t('返回全部') }}</button>
          </template>
          <template v-else>
            <AppIcon name="film" />
            <strong>{{ t('还没有项目') }}</strong>
            <p>{{ t('从左侧「创建新项目」开始，或导入一份文字备份。') }}</p>
            <button type="button" class="pl-btn mint" @click="router.push('/home')">{{ t('开始创建') }}</button>
          </template>
        </div>

        <!-- 只有「还有下一页」或「本帧还没铺完」时才出现，空列表不会多出节点 -->
        <div v-if="projects.hasMore || pending > 0" class="list-more">
          <button v-if="projects.hasMore" type="button" class="btn" :disabled="projects.loadingMore" @click="loadMore">
            {{ projects.loadingMore ? t('加载中…') : t('加载更多（{0}/{1}）', projects.list.length, projects.total) }}
          </button>
          <span v-else class="list-more-hint">{{ t('正在渲染 {0} 项…', pending) }}</span>
        </div>
      </section>
    </div>

    <!-- 隐藏的文件选择框不能留在工具栏里：多一个节点会让工具栏的 flex 布局整体位移 -->
    <Teleport to="body">
      <input ref="backupInput" type="file" accept=".json,application/json" hidden @change="onBackupFile" />
      <input ref="coverInput" type="file" accept="image/*" hidden @change="onCoverFile" />
    </Teleport>

    <Teleport to="body">
      <div v-if="editOpen" class="project-edit-mask" @click.self="closeEditProject">
        <div class="project-edit-dialog" role="dialog" aria-modal="true" aria-labelledby="project-edit-title">
          <header class="project-edit-head">
            <h3 id="project-edit-title">{{ t('编辑项目') }}</h3>
            <button type="button" class="pl-btn icon" :aria-label="t('关闭')" @click="closeEditProject">
              <AppIcon name="close" />
            </button>
          </header>

          <label class="project-edit-field">
            <span>{{ t('项目名称') }}</span>
            <input v-model="editTitle" maxlength="200" :placeholder="t('项目名称')" />
          </label>

          <div class="project-edit-cover">
            <div class="project-edit-cover-preview">
              <img v-if="editCover" :src="mediaUrl(editCover)" alt="" />
              <span v-else>{{ t('暂无封面') }}</span>
            </div>
            <div class="project-edit-cover-actions">
              <button type="button" class="pl-btn ghost" :disabled="editUploading" @click="pickCover">
                {{ editUploading ? t('上传中…') : t('上传封面图') }}
              </button>
              <button v-if="editCover" type="button" class="pl-btn ghost" :disabled="editUploading" @click="clearCover">
                {{ t('移除封面') }}
              </button>
              <p>{{ t('建议使用 16:9 横图，展示在项目中心列表。') }}</p>
            </div>
          </div>

          <footer class="project-edit-actions">
            <button type="button" class="pl-btn ghost" :disabled="editSaving" @click="closeEditProject">
              {{ t('取消') }}
            </button>
            <button type="button" class="pl-btn mint" :disabled="editSaving || editUploading" @click="saveEditProject">
              {{ editSaving ? t('保存中…') : t('保存') }}
            </button>
          </footer>
        </div>
      </div>
    </Teleport>
  </main>
</template>

<style scoped>
  .project-edit-mask {
    position: fixed;
    inset: 0;
    z-index: 1000;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 20px;
    background: rgba(0, 0, 0, 0.64);
    backdrop-filter: blur(6px);
  }

  .project-edit-dialog {
    width: min(560px, 100%);
    padding: 20px;
    border: 1px solid var(--border, #2c2c2c);
    border-radius: 16px;
    background: var(--panel, #141414);
    color: var(--text, #f5f5f5);
    box-shadow: 0 28px 90px rgba(0, 0, 0, 0.55);
  }

  .project-edit-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 18px;
  }

  .project-edit-head h3 {
    margin: 0;
    font-size: 17px;
    font-weight: 700;
  }

  .project-edit-field {
    display: grid;
    gap: 8px;
    margin-bottom: 18px;
    font-size: 12px;
    color: var(--muted, #999);
  }

  .project-edit-field input {
    width: 100%;
    height: 42px;
    padding: 0 12px;
    border: 1px solid var(--border, #2c2c2c);
    border-radius: 10px;
    background: var(--panel2, #1b1b1b);
    color: var(--text, #f5f5f5);
    font: inherit;
    font-size: 14px;
    outline: none;
    box-sizing: border-box;
  }

  .project-edit-field input:focus {
    border-color: rgba(124, 176, 255, 0.55);
  }

  .project-edit-cover {
    display: flex;
    align-items: flex-start;
    gap: 16px;
    margin-bottom: 22px;
  }

  .project-edit-cover-preview {
    display: flex;
    flex: 0 0 180px;
    width: 180px;
    aspect-ratio: 16 / 9;
    align-items: center;
    justify-content: center;
    overflow: hidden;
    border: 1px dashed var(--border, #2c2c2c);
    border-radius: 10px;
    background: var(--panel2, #1b1b1b);
    color: var(--muted, #999);
    font-size: 12px;
  }

  .project-edit-cover-preview img {
    width: 100%;
    height: 100%;
    object-fit: cover;
  }

  .project-edit-cover-actions {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }

  .project-edit-cover-actions p {
    width: 100%;
    margin: 2px 0 0;
    color: var(--muted, #999);
    font-size: 11px;
    line-height: 1.6;
  }

  .project-edit-actions {
    display: flex;
    justify-content: flex-end;
    gap: 10px;
  }

  @media (max-width: 560px) {
    .project-edit-cover {
      flex-direction: column;
    }

    .project-edit-cover-preview {
      flex-basis: auto;
      width: 100%;
    }
  }
</style>
