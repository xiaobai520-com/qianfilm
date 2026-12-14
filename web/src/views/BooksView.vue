<script setup lang="ts">
/**
 * 小说库：/books 列表 + /book/:id 章节编辑。
 * 导入 TXT/DOCX 分章、章节增删改、所选章节创建项目。
 *
 * 排版（2026-11-11 重做）：
 *   列表页 = 顶部概览（藏书/章节/字数）+ 工具条（搜索、在用/已归档分段、导入）
 *            + 封面卡片网格（渐变书脊 + 首字 + 章数字数）。
 *   详情页 = 左侧章节导轨（筛选 + 批量选择 + 滚动列表） / 右侧正文编辑器。
 * 原来的 story-* 结构换成 novel-* 前缀，样式写在 styles/overrides.css 末节。
 *
 * 2026-11-13 加两个页签（/books 下，不新增路由）：
 *   我的小说  —— 上面这一套（有正文、能改编）；
 *   选题书目  —— 10 万本外部书目（只有书目没有正文，见 NovelCatalogPanel）。
 * 两者共用概览条与工具条样式，但数据模型完全不同，所以用页签而不是混在一个网格里：
 * 混在一起会出现「点进去没有章节」的假入口。
 */
import { computed, nextTick, onMounted, ref, watch, type Ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { toast } from '@/composables/toast'
import { confirmDialog } from '@/composables/confirm'
import { t } from '@/i18n'
import { readStoryFile } from '@/utils/document-import'
import { splitNovel, bookBackup, type Chapter, type SplitResult } from '@/utils/story-core'
import {
  listBooks, createBook, getBook, patchBook, bookProject, listHistory, restoreResource,
  type BookSummary, type Book, type HistoryRow,
} from '@/api/writing'
import NovelCatalogPanel from '@/components/NovelCatalogPanel.vue'
import { catalogStats as fetchCatalogStats, type CatalogStats } from '@/api/novels'
import { novelCatalogReady } from '@/config/studio'

const route = useRoute()
const router = useRouter()

const books = ref<BookSummary[]>([])
const book = ref<Book | null>(null)
const chapterId = ref('')
const selected = ref<Set<string>>(new Set())
const loading = ref(false)
const filterQuery = ref('')
const showArchived = ref(false)

/**
 * 页签：我的小说 / 选题书目。
 * 只在列表页生效（/book/:id 详情页强制回「我的小说」，避免刷新时落到书目页签）。
 */
const tab = ref<'mine' | 'catalog'>('mine')
const catalogStats = ref<CatalogStats | null>(null)
/** 书目面板首次打开后才挂载；之后用 v-show 保活，切回来不丢筛选和页码 */
const catalogMounted = ref(false)

/**
 * 「选题书目」是否可用：后端「功能开关」可整站关掉。
 * 关掉时页签不渲染（不留一个点进去 404 的死入口）；
 * 若用户此刻正停在书目页签（后台刚被关掉），自动回落到「我的小说」。
 */
watch(
  novelCatalogReady,
  (on) => {
    if (!on && tab.value === 'catalog') tab.value = 'mine'
  },
  { immediate: true },
)

const isBookPage = computed(() => route.name === 'book')
const currentChapter = computed<Chapter | null>(() => {
  if (!book.value || !book.value.chapters.length) return null
  return book.value.chapters.find((c) => c.id === chapterId.value) || book.value.chapters[0]
})

const visibleBooks = computed(() =>
  books.value.filter(
    (b) => b.archived === showArchived.value && b.title.toLowerCase().includes(filterQuery.value.toLowerCase()),
  ),
)

// ---------- 展示派生数据 ----------

const totalChapters = computed(() => books.value.reduce((n, b) => n + b.chapterCount, 0))
const totalCharacters = computed(() => books.value.reduce((n, b) => n + b.characters, 0))
const activeCount = computed(() => books.value.filter((b) => !b.archived).length)
const archivedCount = computed(() => books.value.filter((b) => b.archived).length)

function formatWan(n: number): string {
  if (n >= 10000) return `${(n / 10000).toFixed(n >= 100000 ? 0 : 1)} 万`
  return n.toLocaleString()
}

/* 书脊配色：按书名哈希取一组深色渐变，两套主题下都当「封面」保持原样 */
const COVERS: Array<[string, string]> = [
  ['#243b6b', '#131f3c'],
  ['#1d4640', '#0f2724'],
  ['#47305a', '#241a30'],
  ['#5a3327', '#2c1913'],
  ['#2b4152', '#16232c'],
  ['#3d3a63', '#1e1c33'],
]

function coverStyle(title: string) {
  let h = 0
  for (let i = 0; i < title.length; i += 1) h = (h * 31 + title.charCodeAt(i)) >>> 0
  const pair = COVERS[h % COVERS.length]
  return { backgroundImage: `linear-gradient(155deg, ${pair[0]}, ${pair[1]})` }
}

function initial(title: string): string {
  return (title || '书').trim().slice(0, 1)
}

// ---------- 章节导轨 ----------

const chapterQuery = ref('')

const chapterRows = computed(() => {
  const list = book.value?.chapters ?? []
  const q = chapterQuery.value.trim().toLowerCase()
  return list
    .map((c, i) => ({ c, index: i + 1 }))
    .filter((row) => !q || row.c.title.toLowerCase().includes(q) || String(row.index).startsWith(q))
})

const currentIndex = computed(() => {
  const list = book.value?.chapters ?? []
  const i = list.findIndex((c) => c.id === currentChapter.value?.id)
  return i < 0 ? 0 : i + 1
})

const bookCharacters = computed(() => (book.value?.chapters ?? []).reduce((n, c) => n + c.text.length, 0))

// ---------- 加载 ----------

async function load() {
  loading.value = true
  try {
    if (isBookPage.value) {
      const b = await getBook(String(route.params.id))
      book.value = b
      if (!b.chapters.some((c) => c.id === chapterId.value)) chapterId.value = b.chapters[0]?.id || ''
      selected.value = new Set([...selected.value].filter((id) => b.chapters.some((c) => c.id === id)))
    } else {
      book.value = null
      books.value = await listBooks()
    }
  } catch (err) {
    toast(err instanceof Error ? err.message : '加载失败', true)
  } finally {
    loading.value = false
  }
}

// 列表 ↔ 详情是同一条路由记录下的不同 name，组件可能被复用，不能只靠 onMounted
watch(() => route.fullPath, () => {
  if (isBookPage.value) tab.value = 'mine'
  void load()
})

/**
 * 页签切到书目时才去拉统计（概览条要显示「10 万本」这类数字）。
 * 首屏不拉：大多数用户进小说库是来编辑自己的书，白跑一次接口。
 */
watch(tab, (v) => {
  if (v !== 'catalog') return
  catalogMounted.value = true
  if (catalogStats.value) return
  void fetchCatalogStats()
    .then((s) => { catalogStats.value = s })
    .catch(() => { catalogStats.value = null })
})

/** 开关关闭时页签整体不渲染；渲染条件写在一处，避免三处模板各判一次判漏。 */
const showCatalogTab = computed(() => novelCatalogReady.value)

// ---------- 导入分章 ----------

const importOpen = ref(false)
const importTitle = ref('')
const importText = ref('')
const importMode = ref<'headings' | 'length'>('headings')
const importTargetLength = ref(8000)
const importSourceName = ref('粘贴文本')
const importResult = ref<SplitResult | null>(null)
const fileInput = ref<HTMLInputElement | null>(null)

function openImport(text = '', title = '', sourceName = '粘贴文本') {
  importResult.value = null
  importTitle.value = title
  importText.value = text
  importSourceName.value = sourceName
  importOpen.value = true
}

function pickFile() {
  fileInput.value?.click()
}

async function onFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  try {
    const data = await readStoryFile(file)
    const title = file.name.replace(/\.(txt|doc|docx)$/i, '').slice(0, 80)
    openImport(data.text, title, file.name.slice(0, 120))
  } catch (err) {
    toast(err instanceof Error ? err.message : '文件读取失败', true)
  } finally {
    input.value = ''
  }
}

function previewSplit() {
  try {
    importResult.value = splitNovel(importText.value, {
      mode: importMode.value,
      targetLength: importTargetLength.value,
    })
  } catch (err) {
    toast(err instanceof Error ? err.message : '分章失败', true)
  }
}

async function saveBook() {
  try {
    const b = await createBook({
      title: importTitle.value,
      text: importText.value,
      mode: importMode.value,
      targetLength: importTargetLength.value,
      sourceName: importSourceName.value,
    })
    importOpen.value = false
    toast(t('完整小说已保存，可选择章节开始改编'))
    await router.push(`/book/${b.id}`)
    await load()
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败', true)
  }
}

// ---------- 章节操作 ----------

function openChapter(c: Chapter) {
  chapterId.value = c.id
}

function toggleSelect(c: Chapter) {
  const s = new Set(selected.value)
  if (s.has(c.id)) s.delete(c.id)
  else {
    if (s.size >= 120) {
      toast(t('每批最多选择 120 章'), true)
      return
    }
    s.add(c.id)
  }
  selected.value = s
}

const rangeFrom = ref(1)
const rangeTo = ref(12)

function selectRange() {
  if (!book.value) return
  const from = rangeFrom.value
  const to = rangeTo.value
  if (from < 1 || to < from || to > book.value.chapters.length || to - from >= 120) {
    toast(t('请选择连续的 1–120 章'), true)
    return
  }
  selected.value = new Set(book.value.chapters.slice(from - 1, to).map((c) => c.id))
}

function clearSelection() {
  selected.value = new Set()
}

async function chapterAction(action: 'move' | 'remove' | 'merge' | 'rename', c?: Chapter) {
  if (!book.value) return
  if (action === 'move') {
    await runPatch({ action, direction: -1 } as never)
    return
  }
  if (action === 'remove') {
    if (!(await confirmDialog(t('删除这一章？\\n原文会保留在最近 5 次小说修订中。')))) return
    await runPatch({ action: 'remove', chapterId: c?.id })
    return
  }
  if (action === 'merge') {
    if (!(await confirmDialog(t('与下一章合并？\\n两章的正文将合并到当前章节。')))) return
    await runPatch({ action: 'merge', chapterId: c?.id })
    return
  }
}

async function runPatch(body: Record<string, unknown>) {
  if (!book.value) return
  const b = book.value
  const rev = b.revision
  try {
    const updated = await patchBook(b.id, { revision: rev, ...body })
    book.value = updated
    if (!updated.chapters.some((c) => c.id === chapterId.value)) {
      chapterId.value = updated.chapters[0]?.id || ''
    }
    toast(t('章节已保存，可从修订历史恢复'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败', true)
  }
}

async function saveChapter() {
  if (!currentChapter.value) return
  await runPatch({
    action: 'edit',
    chapterId: currentChapter.value.id,
    title: currentChapter.value.title,
    text: currentChapter.value.text,
  })
}

// 拆分
const splitOpen = ref(false)
const splitOffset = ref(0)

function openSplit() {
  if (!currentChapter.value) return
  splitOffset.value = Math.floor(currentChapter.value.text.length / 2)
  splitOpen.value = true
}

async function doSplit() {
  if (!currentChapter.value) return
  await runPatch({ action: 'split', chapterId: currentChapter.value.id, offset: splitOffset.value })
  splitOpen.value = false
}

// 重命名
const renameOpen = ref(false)
const renameTitle = ref('')

function openRename() {
  if (!book.value) return
  renameTitle.value = book.value.title
  renameOpen.value = true
}

async function doRename() {
  if (!book.value) return
  await runPatch({ action: 'rename', title: renameTitle.value })
  renameOpen.value = false
}

async function toggleArchive(b: BookSummary) {
  try {
    await patchBook(b.id, { revision: b.revision, action: 'archive', archived: !b.archived })
    await load()
  } catch (err) {
    toast(err instanceof Error ? err.message : '操作失败', true)
  }
}

function exportBackup() {
  if (!book.value) return
  const blob = new Blob([JSON.stringify(bookBackup(book.value), null, 2)], { type: 'application/json' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = 'novel-backup.json'
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

// ---------- 所选章节创建项目 ----------

const projectOpen = ref(false)
const projectTitle = ref('')
const projectStyle = ref('2D 简笔画')
const projectRatio = ref('16:9')
const projectDuration = ref(60)
const projectLanguage = ref('中文')

const selectedCount = computed(() => selected.value.size)

function openProjectDialog() {
  if (!book.value) return
  projectTitle.value = book.value.title
  projectOpen.value = true
}

async function doCreateProject() {
  if (!book.value) return
  try {
    const p = await bookProject(book.value.id, {
      revision: book.value.revision,
      chapterIds: [...selected.value],
      title: projectTitle.value,
      style: projectStyle.value,
      ratio: projectRatio.value,
      duration: projectDuration.value,
      language: projectLanguage.value,
    })
    projectOpen.value = false
    toast(t('章节项目已创建，原文仍保留在小说库'))
    await router.push(`/project/${p.id}`)
  } catch (err) {
    toast(err instanceof Error ? err.message : '创建失败', true)
  }
}

// ---------- 修订历史 ----------

const historyOpen = ref(false)
const historyRows = ref<HistoryRow[]>([])
const historyKind = ref<'books' | 'templates'>('books')
const historyId = ref('')

async function openHistory(kind: 'books' | 'templates', id: string) {
  try {
    historyRows.value = await listHistory(kind, id)
    historyKind.value = kind
    historyId.value = id
    historyOpen.value = true
  } catch (err) {
    toast(err instanceof Error ? err.message : '加载历史失败', true)
  }
}

async function doRestore(version: number) {
  if (!book.value) return
  if (!(await confirmDialog(t('恢复资料版本？\\n当前内容会保留在历史记录。')))) return
  try {
    await restoreResource(historyKind.value, historyId.value, {
      revision: book.value.revision,
      version,
    })
    historyOpen.value = false
    await load()
    toast(t('资料已恢复'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '恢复失败', true)
  }
}

function fmtDate(v: string) {
  return new Date(v).toLocaleString()
}

// ---------- 弹窗：全部走 showModal() ----------
/**
 * `<dialog :open>` 只是把 open 属性置上（非模态），dialog 仍留在普通文档流里，
 * 会被 .page / 工作区的 overflow 裁掉，表现成「点了没反应」。
 * 走 showModal() 才进 top layer，同时拿到 ::backdrop 与 ESC 关闭。
 */
const importDlg = ref<HTMLDialogElement | null>(null)
const renameDlg = ref<HTMLDialogElement | null>(null)
const splitDlg = ref<HTMLDialogElement | null>(null)
const projectDlg = ref<HTMLDialogElement | null>(null)
const historyDlg = ref<HTMLDialogElement | null>(null)

function bindModal(open: Ref<boolean>, el: Ref<HTMLDialogElement | null>) {
  watch(open, async (isOpen) => {
    await nextTick()
    const d = el.value
    if (!d) return
    if (isOpen && !d.open) d.showModal()
    else if (!isOpen && d.open) d.close()
  })
}

bindModal(importOpen, importDlg)
bindModal(renameOpen, renameDlg)
bindModal(splitOpen, splitDlg)
bindModal(projectOpen, projectDlg)
bindModal(historyOpen, historyDlg)

onMounted(load)
</script>

<template>
  <main class="page novel-page">
    <!-- ============ 小说库列表 ============ -->
    <template v-if="!isBookPage">
      <header class="novel-hero">
        <div class="novel-hero-copy">
          <p class="novel-kicker">{{ tab === 'catalog' ? t('STORY CATALOG') : t('NOVEL LIBRARY') }}</p>
          <h1>{{ tab === 'catalog' ? t('选题书目') : t('小说库') }}</h1>
          <p v-if="tab === 'catalog'">
            {{ t('10 万本完结与连载书目，按题材筛选题材、主角和字数，挑好再回原站取 TXT 导入改编。') }}
          </p>
          <p v-else>{{ t('完整保存长篇原文，按章节逐批改编。') }}</p>
        </div>

        <dl v-if="tab === 'mine'" class="novel-stats">
          <div>
            <dt>{{ t('藏书') }}</dt>
            <dd>{{ books.length }}<small>{{ t('本') }}</small></dd>
          </div>
          <div>
            <dt>{{ t('章节') }}</dt>
            <dd>{{ totalChapters.toLocaleString() }}</dd>
          </div>
          <div>
            <dt>{{ t('总字数') }}</dt>
            <dd>{{ formatWan(totalCharacters) }}</dd>
          </div>
        </dl>

        <!-- 书目概览：收录量 / 完结占比 / 作者数 —— 让「10 万本」这个量级一眼可见 -->
        <dl v-else-if="showCatalogTab" class="novel-stats">
          <div>
            <dt>{{ t('收录') }}</dt>
            <dd>{{ (catalogStats?.total || 0).toLocaleString() }}<small>{{ t('本') }}</small></dd>
          </div>
          <div>
            <dt>{{ t('已完结') }}</dt>
            <dd>{{ (catalogStats?.finished || 0).toLocaleString() }}</dd>
          </div>
          <div>
            <dt>{{ t('作者') }}</dt>
            <dd>{{ (catalogStats?.authors || 0).toLocaleString() }}</dd>
          </div>
        </dl>
      </header>

      <!-- 页签：我的小说（有正文）/ 选题书目（只读书目）
           书目页签受后台「功能开关」控制，关掉时整条页签不渲染。 -->
      <div v-if="showCatalogTab" class="lib-tabs" role="tablist" :aria-label="t('小说库分区')">
        <button
          type="button"
          role="tab"
          :aria-selected="tab === 'mine'"
          :class="{ active: tab === 'mine' }"
          @click="tab = 'mine'"
        >
          {{ t('我的小说') }}<em>{{ books.length }}</em>
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="tab === 'catalog'"
          :class="{ active: tab === 'catalog' }"
          @click="tab = 'catalog'"
        >
          {{ t('选题书目') }}<em v-if="catalogStats">{{ (catalogStats.total / 10000).toFixed(0) }} 万</em>
        </button>
      </div>

      <!-- ---------------- 我的小说 ---------------- -->
      <template v-if="tab === 'mine'">
        <div class="novel-bar">
          <div class="novel-search">
            <input
              v-model="filterQuery"
              type="search"
              :aria-label="t('搜索小说')"
              :placeholder="t('搜索书名')"
            />
            <button class="btn small" type="button" @click="filterQuery = filterQuery.trim()">{{ t('搜索') }}</button>
          </div>

          <div class="novel-segment" role="tablist" :aria-label="t('小说状态')">
            <button
              type="button"
              role="tab"
              :aria-selected="!showArchived"
              :class="{ active: !showArchived }"
              @click="showArchived = false"
            >
              {{ t('在用') }}<em>{{ activeCount }}</em>
            </button>
            <button
              type="button"
              role="tab"
              :aria-selected="showArchived"
              :class="{ active: showArchived }"
              @click="showArchived = true"
            >
              {{ t('已归档') }}<em>{{ archivedCount }}</em>
            </button>
          </div>

          <button class="btn primary small novel-import-btn" type="button" @click="openImport()">
            + {{ t('导入小说 / DOCX') }}
          </button>
        </div>

        <div class="novel-grid">
          <article v-for="b in visibleBooks" :key="b.id" class="novel-card">
            <div class="novel-cover" :style="coverStyle(b.title)">
              <span class="novel-cover-char">{{ initial(b.title) }}</span>
              <span class="novel-cover-line" aria-hidden="true" />
              <span class="novel-cover-foot">QIANFILM</span>
            </div>

            <div class="novel-card-body">
              <h2 class="novel-card-title" :title="b.title">{{ b.title }}</h2>
              <p class="novel-card-meta">
                <span>{{ b.chapterCount }} {{ t('章') }}</span>
                <i aria-hidden="true" />
                <span>{{ b.characters.toLocaleString() }} {{ t('字') }}</span>
              </p>
              <p class="novel-card-foot">
                <small :title="b.sourceName">{{ b.sourceName }}</small>
                <small>{{ fmtDate(b.updatedAt) }}</small>
              </p>
              <div class="novel-card-actions">
                <button class="btn primary small" type="button" @click="router.push(`/book/${b.id}`)">
                  {{ t('打开章节') }}
                </button>
                <button class="btn small ghost" type="button" @click="toggleArchive(b)">
                  {{ b.archived ? t('恢复') : t('归档') }}
                </button>
              </div>
            </div>
          </article>

          <div v-if="!visibleBooks.length" class="novel-empty">
            <span class="novel-empty-mark" aria-hidden="true">＋</span>
            <h3>{{ filterQuery ? t('没有匹配的小说') : showArchived ? t('没有已归档的小说') : t('暂无小说') }}</h3>
            <p>{{ t('导入 TXT、DOCX 或粘贴小说开始分章。') }}</p>
            <button class="btn primary small" type="button" @click="openImport()">{{ t('导入第一本小说') }}</button>
          </div>
        </div>
      </template>

      <!-- ---------------- 选题书目 ----------------
           首次切过去才挂载（不在首屏白跑一次 10 万行统计），之后用 v-show 保活：
           用户翻到第 300 页切回「我的小说」再切回来，页码和筛选还在。
           后台关掉该功能时整块不渲染（后端接口也会 404）。 -->
      <NovelCatalogPanel v-if="catalogMounted && showCatalogTab" v-show="tab === 'catalog'" />
    </template>

    <!-- ============ 章节编辑 ============ -->
    <template v-else-if="book">
      <header class="novel-detail-head">
        <button class="novel-back" type="button" @click="router.push('/books')">← {{ t('小说库') }}</button>
        <div class="novel-detail-row">
          <div class="novel-detail-title">
            <h1>{{ book.title }}</h1>
            <div class="novel-meta">
              <span class="novel-meta-item"><b>{{ book.chapters.length }}</b> {{ t('章') }}</span>
              <span class="novel-meta-item"><b>{{ formatWan(bookCharacters) }}</b> {{ t('字') }}</span>
              <span class="novel-meta-item"><b>{{ selectedCount }}</b> {{ t('章已选') }}</span>
              <span v-if="book.archived" class="novel-flag">{{ t('已归档') }}</span>
            </div>
          </div>
          <div class="actions novel-detail-actions">
            <button class="btn small" type="button" :disabled="book.archived" @click="openRename()">{{ t('重命名') }}</button>
            <button class="btn small" type="button" @click="openHistory('books', book.id)">{{ t('修订历史') }}</button>
            <button class="btn small" type="button" @click="exportBackup()">{{ t('导出小说备份') }}</button>
            <button
              class="btn primary small"
              type="button"
              :disabled="!selectedCount || book.archived"
              @click="openProjectDialog()"
            >
              {{ t('所选章节创建项目') }}
            </button>
          </div>
        </div>
      </header>

      <div v-if="book.archived" class="notice">{{ t('小说已归档，请在小说库恢复后编辑。') }}</div>

      <div class="novel-workspace">
        <!-- 左：章节导轨 -->
        <aside class="novel-rail" :aria-label="t('小说章节')">
          <div class="novel-rail-head">
            <span class="novel-rail-title">{{ t('章节') }}<em>{{ book.chapters.length }}</em></span>
            <input v-model="chapterQuery" type="search" class="novel-rail-search" :placeholder="t('筛选章节')" :aria-label="t('筛选章节')" />
          </div>

          <div class="novel-batch">
            <span class="novel-batch-label">{{ t('批量选择') }}</span>
            <input v-model.number="rangeFrom" type="number" min="1" :max="book.chapters.length" :aria-label="t('起始章')" />
            <span class="novel-batch-dash">–</span>
            <input v-model.number="rangeTo" type="number" min="1" :max="book.chapters.length" :aria-label="t('结束章')" />
            <button class="btn small" type="button" :disabled="book.archived" @click="selectRange()">{{ t('选择') }}</button>
            <button class="btn small ghost" type="button" @click="clearSelection()">{{ t('清空') }}</button>
          </div>

          <div class="novel-chapter-list">
            <div
              v-for="row in chapterRows"
              :key="row.c.id"
              class="novel-chapter"
              :class="{ active: row.c.id === currentChapter?.id, checked: selected.has(row.c.id) }"
            >
              <input
                type="checkbox"
                :aria-label="`选择第 ${row.index} 章`"
                :checked="selected.has(row.c.id)"
                :disabled="book.archived"
                @change="toggleSelect(row.c)"
              />
              <button class="novel-chapter-open" type="button" @click="openChapter(row.c)">
                <span class="novel-chapter-no">{{ row.index }}</span>
                <span class="novel-chapter-name">{{ row.c.title }}</span>
                <span class="novel-chapter-size">{{ row.c.text.length }} {{ t('字') }}</span>
              </button>
            </div>
            <p v-if="!chapterRows.length" class="novel-chapter-none">{{ t('没有匹配的章节') }}</p>
          </div>
        </aside>

        <!-- 右：正文编辑器 -->
        <section class="novel-editor">
          <div class="novel-editor-head">
            <span class="novel-editor-index">{{ t('第') }} {{ currentIndex }} {{ t('章') }}</span>
            <span class="novel-editor-count">{{ (currentChapter?.text.length || 0).toLocaleString() }} {{ t('字') }}</span>
          </div>

          <form class="novel-editor-form" @submit.prevent="saveChapter">
            <input
              v-model="currentChapter!.title"
              class="novel-editor-title"
              maxlength="80"
              required
              :disabled="book.archived"
              :aria-label="t('章节标题')"
            />
            <textarea
              v-model="currentChapter!.text"
              class="novel-editor-body"
              :disabled="book.archived"
              :aria-label="t('章节正文')"
            />
            <div class="actions novel-editor-actions">
              <button class="btn primary" type="submit" :disabled="book.archived">{{ t('保存本章') }}</button>
              <button class="btn small" type="button" :disabled="book.archived" @click="chapterAction('move', currentChapter!)">{{ t('上移') }}</button>
              <button class="btn small" type="button" :disabled="book.archived" @click="openSplit()">{{ t('拆分') }}</button>
              <button class="btn small" type="button" :disabled="book.archived" @click="chapterAction('merge', currentChapter!)">{{ t('与下一章合并') }}</button>
              <button class="btn small ghost" type="button" :disabled="book.archived" @click="chapterAction('remove', currentChapter!)">{{ t('删除本章') }}</button>
            </div>
          </form>
        </section>
      </div>
    </template>

    <!-- ============ 导入分章 dialog ============ -->
    <dialog ref="importDlg" @close="importOpen = false">
      <div class="dialog-head">
        <h3>{{ importResult ? t('确认分章结果') : t('长篇小说分章') }}</h3>
        <button class="icon-btn" type="button" @click="importOpen = false">×</button>
      </div>
      <div class="dialog-body">
        <template v-if="!importResult">
          <p>{{ t('支持最多 100 万字、500 章。小说库完整保存原文，每批选择 1–120 章创建项目。') }}</p>
          <div class="form-field">
            <label>{{ t('书名') }}<input v-model="importTitle" maxlength="80" required /></label>
          </div>
          <div class="actions">
            <button class="btn small" type="button" @click="pickFile()">{{ t('选择 TXT / DOC / DOCX') }}</button>
            <button class="btn small" type="button" @click="importText = ''">{{ t('清空正文') }}</button>
          </div>
          <div class="form-field">
            <label>{{ t('小说正文') }}<textarea v-model="importText" maxlength="1000000" :placeholder="t('粘贴完整小说，或选择 TXT / DOCX 文件')" required /></label>
          </div>
          <div class="form-field two">
            <label>
              {{ t('分章方式') }}
              <select v-model="importMode">
                <option value="headings">{{ t('优先识别章标题') }}</option>
                <option value="length">{{ t('按字数分章') }}</option>
              </select>
            </label>
            <label>{{ t('无标题或超长章的目标字数') }}<input v-model.number="importTargetLength" type="number" min="500" max="30000" /></label>
          </div>
          <div class="dialog-footer">
            <button class="btn primary" type="button" @click="previewSplit()">{{ t('预览分章') }}</button>
          </div>
        </template>
        <template v-else>
          <p>《{{ importTitle }}》 · {{ importResult.chapters.length }} 章 · {{ importResult.totalCharacters.toLocaleString() }} 字。</p>
          <ol class="story-import-list">
            <li v-for="c in importResult.chapters" :key="c.id">{{ c.title }} <small>{{ c.text.length.toLocaleString() }} 字</small></li>
          </ol>
          <label>{{ t('首章预览') }}<textarea readonly :value="importResult.chapters[0]?.text.slice(0, 3000)" /></label>
          <div class="dialog-footer">
            <button class="btn" type="button" @click="importResult = null">{{ t('返回调整') }}</button>
            <button class="btn primary" type="button" @click="saveBook()">{{ t('保存到小说库') }}</button>
          </div>
        </template>
      </div>
    </dialog>

    <!-- 重命名 dialog -->
    <dialog ref="renameDlg" @close="renameOpen = false">
      <div class="dialog-head"><h3>{{ t('修改书名') }}</h3><button class="icon-btn" type="button" @click="renameOpen = false">×</button></div>
      <div class="dialog-body">
        <form @submit.prevent="doRename()">
          <div class="form-field"><label>{{ t('书名') }}<input v-model="renameTitle" maxlength="80" required /></label></div>
          <div class="dialog-footer"><button class="btn primary" type="submit">{{ t('保存书名') }}</button></div>
        </form>
      </div>
    </dialog>

    <!-- 拆分 dialog -->
    <dialog ref="splitDlg" @close="splitOpen = false">
      <div class="dialog-head"><h3>{{ t('拆分章节') }}</h3><button class="icon-btn" type="button" @click="splitOpen = false">×</button></div>
      <div class="dialog-body">
        <form @submit.prevent="doSplit()">
          <p>本章 {{ currentChapter?.text.length || 0 }} 字，在指定位置拆成两章。</p>
          <div class="form-field">
            <label>{{ t('拆分位置（第几个字符后）') }}<input v-model.number="splitOffset" type="number" min="1" required /></label>
          </div>
          <div class="dialog-footer"><button class="btn primary" type="submit">{{ t('拆成两章') }}</button></div>
        </form>
      </div>
    </dialog>

    <!-- 创建项目 dialog -->
    <dialog ref="projectDlg" @close="projectOpen = false">
      <div class="dialog-head"><h3>{{ t('从所选章节创建项目') }}</h3><button class="icon-btn" type="button" @click="projectOpen = false">×</button></div>
      <div class="dialog-body">
        <form @submit.prevent="doCreateProject()">
          <p>已选 {{ selectedCount }} 章，每章成为一个分集，原文保留为待改编剧本；不会自动调用 AI。</p>
          <div class="form-field"><label>{{ t('项目名称') }}<input v-model="projectTitle" maxlength="80" required /></label></div>
          <div class="form-field two">
            <label>{{ t('画面比例') }}<select v-model="projectRatio"><option>16:9</option><option>9:16</option><option>1:1</option></select></label>
            <label>{{ t('单集目标时长（秒）') }}<input v-model.number="projectDuration" type="number" min="5" max="600" /></label>
          </div>
          <div class="form-field two">
            <label>{{ t('画风') }}<input v-model="projectStyle" maxlength="100" /></label>
            <label>{{ t('对白语言') }}<select v-model="projectLanguage"><option>{{ t('自动') }}</option><option>{{ t('中文') }}</option><option>{{ t('英语') }}</option><option>{{ t('日语') }}</option><option>{{ t('韩语') }}</option><option>{{ t('西班牙语') }}</option></select></label>
          </div>
          <div class="dialog-footer"><button class="btn primary" type="submit">{{ t('创建章节项目') }}</button></div>
        </form>
      </div>
    </dialog>

    <!-- 修订历史 dialog -->
    <dialog ref="historyDlg" @close="historyOpen = false">
      <div class="dialog-head"><h3>{{ t('资料修订历史') }}</h3><button class="icon-btn" type="button" @click="historyOpen = false">×</button></div>
      <div class="dialog-body">
        <p>{{ t('保留最近 5 次修改。恢复会保留当前内容为新的历史记录。') }}</p>
        <div class="story-history-list">
          <div v-for="h in historyRows" :key="h.version">
            <span>版本 {{ h.version }} · {{ fmtDate(h.created_at) }}</span>
            <button class="btn small" type="button" @click="doRestore(h.version)">{{ t('恢复此版本') }}</button>
          </div>
          <p v-if="!historyRows.length">{{ t('尚无历史修改。') }}</p>
        </div>
      </div>
    </dialog>

    <input ref="fileInput" type="file" accept=".txt,.doc,.docx" hidden @change="onFile" />
  </main>
</template>
