<script setup lang="ts">
/**
 * 选题书目 —— 小说库的第二个标签页（只读）。
 *
 * 数据来自后端 /novels/catalog/*（追书神器 10 万本书目，MySQL + Redis）。
 *
 * 为什么要单独一栏、而不是直接塞进「我的小说」网格：
 *   这批数据**只有书目信息，没有正文**。小说库（/writing/books）的每本书都要求
 *   完整原文才能分章、改编、逐批建项目，两者模型根本不同 —— 混在一起会出现
 *   「点进去没有章节可以改编」的假入口。所以这里是「选题目录」：
 *   先在这里挑题材，再回原站拿 TXT 走小说库的导入流程。
 *
 * 交互取舍：
 *   - 分类用 chip 行而不是下拉：11 个分类一屏能看完，切换零点击成本；
 *   - 搜索只做前缀匹配（后端走索引），输入防抖 350ms，回车立即搜；
 *   - 封面是外链图（img22.ixdzs.com），nopic 占位图和加载失败都退化成本地
 *     生成的渐变书脊，避免一整页灰图。
 */
import { computed, nextTick, onMounted, ref, watch, type Ref } from 'vue'
import { t } from '@/i18n'
import { toast } from '@/composables/toast'
import {
  listCatalog,
  catalogCategories,
  catalogStats,
  coverProxySrc,
  getCatalogChapter,
  type CatalogBook,
  type CatalogCategory,
  type CatalogChapter,
  type CatalogQuery,
  type CatalogStats,
} from '@/api/novels'

/* ------------------------------------------------------------------ 排序档位 */

const SORTS: Array<{ key: string; label: string }> = [
  { key: 'updated', label: '最近更新' },
  { key: 'finish', label: '完结优先' },
  { key: 'word', label: '字数最多' },
  { key: 'new', label: '最新入库' },
]

/* ------------------------------------------------------------------ 状态 */

const loading = ref(false)
const failed = ref(false)
const errorMsg = ref('')

const books = ref<CatalogBook[]>([])
const total = ref(0)
const pages = ref(1)
const page = ref(1)
const limit = 24

const categories = ref<CatalogCategory[]>([])
const stats = ref<CatalogStats | null>(null)

const cat = ref('')
const status = ref('')
const sort = ref('updated')
const keywordInput = ref('')
const keyword = ref('')

/* ------------------------------------------------------------------ 封面 */

/* 与小说库同一套书脊渐变（BooksView.vue 的 COVERS），保证两栏视觉一致 */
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
  const s = title || '书'
  for (let i = 0; i < s.length; i += 1) h = (h * 31 + s.charCodeAt(i)) >>> 0
  const pair = COVERS[h % COVERS.length]
  return { backgroundImage: `linear-gradient(155deg, ${pair[0]}, ${pair[1]})` }
}

function initial(title: string): string {
  return (title || '书').trim().slice(0, 1)
}

/** 源站没有封面时给的是 nopic2.jpg，那张图当缩略图很脏，直接走渐变书脊 */
const brokenCovers = ref<Record<string, boolean>>({})
/** 已经改走代理重试过一次的 id，避免同一张图在两个地址间反复弹 */
const proxiedCovers = ref<Record<string, boolean>>({})

function hasRealCover(b: CatalogBook): boolean {
  return !!b.cover && !/nopic/i.test(b.cover) && !brokenCovers.value[b.id]
}

/**
 * 封面地址：优先直连源站图床，失败才换后端代理。
 *
 * 直连优先不是为了快，是为了**不占 API 连接**：代理和 /qianapi 同 host，
 * 浏览器单 host 只有 6 个连接，24 张封面同时回源会把列表/翻页请求堵住。
 * 源站图床独立 host、独立连接池，跑满也不影响接口。
 *
 * 图床会间歇性回「200 + 0 字节」（实测 24 张掉 4 张），所以 @error 里
 * 换代理重试一次；代理回源校验后落盘，之后这张图就稳了。
 */
function coverSrcOf(b: CatalogBook): string {
  if (!b.cover) return ''
  return proxiedCovers.value[b.id] ? coverProxySrc(b.cover) : b.cover
}

function onCoverError(b: CatalogBook) {
  // 第一次失败 → 换代理重试；代理也失败才退化成渐变书脊
  if (!proxiedCovers.value[b.id]) {
    proxiedCovers.value = { ...proxiedCovers.value, [b.id]: true }
    return
  }
  brokenCovers.value = { ...brokenCovers.value, [b.id]: true }
}

/* ------------------------------------------------------------------ 展示派生 */

const activeCatName = computed(() => {
  if (!cat.value) return '全部题材'
  return categories.value.find((c) => c.slug === cat.value)?.name || cat.value
})

const totalPage = computed(() => Math.max(1, pages.value))

/** 4127 页不能逐页画：只给「首/当前±2/末」，中间折成省略号 */
const pageItems = computed<Array<number | '…'>>(() => {
  const last = totalPage.value
  const cur = page.value
  const out: Array<number | '…'> = []
  const push = (n: number) => {
    if (!out.includes(n)) out.push(n)
  }
  push(1)
  if (cur - 2 > 2) out.push('…')
  for (let n = Math.max(2, cur - 2); n <= Math.min(last - 1, cur + 2); n += 1) push(n)
  if (cur + 2 < last - 1) out.push('…')
  if (last > 1) push(last)
  return out
})

function formatWan(wan: number): string {
  if (!wan) return '—'
  return `${wan >= 100 ? wan.toFixed(0) : wan.toFixed(1)} 万字`
}

function shortDate(v: string): string {
  // 源数据是 "2024-11-30 21:55"，只留日期，避免卡片里塞满时间戳
  return v ? v.slice(0, 10) : ''
}

/* ------------------------------------------------------------------ 加载 */

async function loadMeta() {
  // 分类 / 统计几乎不变，失败不影响列表本身
  try {
    categories.value = await catalogCategories()
  } catch {
    categories.value = []
  }
  try {
    stats.value = await catalogStats()
  } catch {
    stats.value = null
  }
}

async function load() {
  loading.value = true
  failed.value = false
  errorMsg.value = ''
  try {
    const q: CatalogQuery = { page: page.value, limit }
    if (cat.value) q.cat = cat.value
    if (status.value) q.status = status.value
    if (sort.value) q.sort = sort.value
    if (keyword.value) q.q = keyword.value
    const res = await listCatalog(q)
    books.value = res.books || []
    total.value = res.total || 0
    pages.value = res.pages || 1
    if (page.value > pages.value) page.value = pages.value
  } catch (err) {
    failed.value = true
    books.value = []
    errorMsg.value = err instanceof Error ? err.message : '书目加载失败'
  } finally {
    loading.value = false
  }
}

/* 搜索防抖：输入停下 350ms 才发请求 */
let searchTimer: number | undefined
watch(keywordInput, (v) => {
  if (searchTimer) window.clearTimeout(searchTimer)
  searchTimer = window.setTimeout(() => {
    const next = v.trim()
    if (next === keyword.value) return
    keyword.value = next
    page.value = 1
    void load()
  }, 350)
})

function submitSearch() {
  if (searchTimer) window.clearTimeout(searchTimer)
  keyword.value = keywordInput.value.trim()
  page.value = 1
  void load()
}

function pickCat(slug: string) {
  if (cat.value === slug) return
  cat.value = slug
  page.value = 1
  void load()
}

function pickStatus(v: string) {
  if (status.value === v) return
  status.value = v
  page.value = 1
  void load()
}

function pickSort(key: string) {
  if (sort.value === key) return
  sort.value = key
  page.value = 1
  void load()
}

function goPage(n: number) {
  const target = Math.min(Math.max(1, n), totalPage.value)
  if (target === page.value) return
  page.value = target
  void load()
}

function resetFilters() {
  cat.value = ''
  status.value = ''
  keywordInput.value = ''
  keyword.value = ''
  sort.value = 'updated'
  page.value = 1
  void load()
}

/* ------------------------------------------------------------------ 详情弹窗 */

const detail = ref<CatalogBook | null>(null)
const detailDlg = ref<HTMLDialogElement | null>(null)
const detailOpen = ref(false)

function bindModal(open: Ref<boolean>, el: Ref<HTMLDialogElement | null>) {
  watch(open, async (isOpen) => {
    await nextTick()
    const d = el.value
    if (!d) return
    if (isOpen && !d.open) d.showModal()
    else if (!isOpen && d.open) d.close()
  })
}

/* ------------------------------------------------------------------ 正文阅读 */

/**
 * 详情弹窗里直接读正文，不再跳源站。
 *
 * 后端 /novels/catalog/:id/chapter?n=N 是**现抓现解析**的（源站没有目录接口，
 * 也不能透传 HTML），所以：
 *   - 第一次点开某一章有 1~3 秒延迟，必须给加载态；
 *   - 翻页只改 n，同一本书连着翻时后端会复用 TLS 连接；
 *   - 章节序号从 1 开始，源站没有完整目录页，只能顺序翻 / 输入序号跳转。
 */
const chapter = ref<CatalogChapter | null>(null)
const chapterLoading = ref(false)
const chapterError = ref('')
/** 用户点「下一章」越过末章时置位：此时保留当前这一章，只提示已读完 */
const atEnd = ref(false)
/** 请求序号：连点翻页时丢弃过期响应，避免 A 章覆盖 B 章 */
let chapterSeq = 0
/** 最近一次请求的章节序号，失败重试时用它（此时 chapter 可能还是 null） */
const requestedIndex = ref(1)

const readerScrollRef = ref<HTMLElement | null>(null)
const jumpInput = ref('')

/** 正文段落数很多（末章 358 段），渲染 key 用 index 就够 */
const readerParas = computed(() => chapter.value?.paras || [])

async function loadChapter(index: number, opts: { keepOnFail?: boolean } = {}) {
  const book = detail.value
  if (!book) return
  if (index < 1) index = 1

  const seq = (chapterSeq += 1)
  requestedIndex.value = index
  chapterLoading.value = true
  chapterError.value = ''
  atEnd.value = false
  try {
    const res = await getCatalogChapter(book.id, index)
    // 过期响应直接丢（用户已经翻到别的章了）
    if (seq !== chapterSeq) return
    chapter.value = res
    // 换章后回到正文顶部，否则还停在上一次的滚动位置
    await nextTick()
    readerScrollRef.value?.scrollTo({ top: 0 })
  } catch (err) {
    if (seq !== chapterSeq) return
    const msg = err instanceof Error ? err.message : '正文加载失败'
    if (/最后一章/.test(msg)) {
      atEnd.value = true
      if (!chapter.value || opts.keepOnFail) {
        chapterError.value = msg
      }
    } else {
      chapterError.value = msg
    }
  } finally {
    if (seq === chapterSeq) chapterLoading.value = false
  }
}

function gotoChapter(index: number) {
  if (chapterLoading.value) return
  void loadChapter(index)
}

function prevChapter() {
  if (!chapter.value || !chapter.value.hasPrev) return
  gotoChapter(chapter.value.prevIndex || chapter.value.index - 1)
}

function nextChapter() {
  if (!chapter.value || !chapter.value.hasNext) return
  gotoChapter(chapter.value.nextIndex || chapter.value.index + 1)
}

function submitJump() {
  const n = Number.parseInt(jumpInput.value, 10)
  if (!Number.isFinite(n) || n < 1) {
    toast('请输入章节序号', true)
    return
  }
  jumpInput.value = ''
  gotoChapter(n)
}

function openDetail(b: CatalogBook) {
  detail.value = b
  detailOpen.value = true
  // 每次打开都从第 1 章开始，不记忆上次进度 —— 这栏是「找选题」，
  // 不是阅读器，记住进度反而让人以为回到了上次的地方。
  chapter.value = null
  chapterError.value = ''
  atEnd.value = false
  jumpInput.value = ''
  requestedIndex.value = 1
  void loadChapter(1)
}

async function copyTitle(b: CatalogBook) {
  try {
    await navigator.clipboard.writeText(b.title)
    toast('书名已复制')
  } catch {
    toast('复制失败，请手动选择', true)
  }
}

bindModal(detailOpen, detailDlg)

onMounted(() => {
  void loadMeta()
  void load()
})

defineExpose({ loadMeta, load })
</script>

<template>
  <div class="cat-panel">
    <!-- 工具条：搜索 / 状态 / 排序 -->
    <div class="novel-bar cat-bar">
      <div class="novel-search">
        <input
          v-model="keywordInput"
          type="search"
          :aria-label="t('搜索书名、作者或主角')"
          :placeholder="t('搜索书名、作者或主角')"
          @keydown.enter.prevent="submitSearch"
        />
      </div>

      <div class="novel-segment" role="tablist" :aria-label="t('连载状态')">
        <button
          v-for="s in [
            { key: '', label: '全部' },
            { key: '已完结', label: '已完结' },
            { key: '连载中', label: '连载中' },
          ]"
          :key="s.label"
          type="button"
          role="tab"
          :aria-selected="status === s.key"
          :class="{ active: status === s.key }"
          @click="pickStatus(s.key)"
        >
          {{ t(s.label) }}
        </button>
      </div>

      <div class="novel-segment cat-sort" role="tablist" :aria-label="t('排序')">
        <button
          v-for="s in SORTS"
          :key="s.key"
          type="button"
          role="tab"
          :aria-selected="sort === s.key"
          :class="{ active: sort === s.key }"
          @click="pickSort(s.key)"
        >
          {{ t(s.label) }}
        </button>
      </div>

      <button class="btn small ghost cat-reset" type="button" @click="resetFilters">
        {{ t('重置') }}
      </button>
    </div>

    <!-- 题材 chip 行 -->
    <div v-if="categories.length" class="cat-chips" role="group" :aria-label="t('题材分类')">
      <button
        type="button"
        class="cat-chip"
        :class="{ active: !cat }"
        @click="pickCat('')"
      >
        {{ t('全部题材') }}
        <em v-if="stats">{{ stats.total.toLocaleString() }}</em>
      </button>
      <button
        v-for="c in categories"
        :key="c.slug"
        type="button"
        class="cat-chip"
        :class="{ active: cat === c.slug }"
        @click="pickCat(c.slug)"
      >
        {{ c.name }}
        <em>{{ c.count.toLocaleString() }}</em>
      </button>
    </div>

    <!-- 结果计数 -->
    <div class="cat-result">
      <span v-if="loading">{{ t('加载中…') }}</span>
      <span v-else-if="failed" class="cat-result-error">{{ errorMsg }}</span>
      <span v-else>
        {{ activeCatName }}
        <template v-if="keyword"> · {{ t('搜索') }}「{{ keyword }}」</template>
        · {{ total.toLocaleString() }} {{ t('本') }}
      </span>
      <button
        v-if="failed"
        class="btn small ghost"
        type="button"
        @click="load()"
      >
        {{ t('重试') }}
      </button>
    </div>

    <!-- 网格 -->
    <div class="novel-grid cat-grid">
      <article v-for="b in books" :key="b.id" class="novel-card cat-card">
        <div class="novel-cover cat-cover" :style="coverStyle(b.title)">
          <span class="novel-cover-char" :class="{ 'cat-under': hasRealCover(b) }">{{ initial(b.title) }}</span>
          <img
            v-if="hasRealCover(b)"
            :src="coverSrcOf(b)"
            :alt="b.title"
            loading="lazy"
            referrerpolicy="no-referrer"
            @error="onCoverError(b)"
          />
          <span class="novel-cover-line" aria-hidden="true" />
          <span class="novel-cover-foot">QIANFILM</span>
        </div>

        <div class="novel-card-body">
          <h2 class="novel-card-title" :title="b.title">{{ b.title }}</h2>
          <p class="novel-card-meta">
            <span class="cat-author" :title="b.author || '佚名'">{{ b.author || t('佚名') }}</span>
            <i aria-hidden="true" />
            <span>{{ formatWan(b.wordCountWan) }}</span>
          </p>
          <p class="cat-tags">
            <span class="cat-tag">{{ b.category }}</span>
            <span class="cat-tag" :class="b.status === '已完结' ? 'done' : 'live'">{{ b.status }}</span>
          </p>
          <p class="cat-intro">{{ b.intro }}</p>
          <p class="novel-card-foot">
            <small :title="b.lastChapter">{{ b.lastChapter || '—' }}</small>
            <small>{{ shortDate(b.updated) }}</small>
          </p>
          <div class="novel-card-actions">
            <button class="btn primary small" type="button" @click="openDetail(b)">
              {{ t('详情与原文') }}
            </button>
            <a
              v-if="b.sourceUrl"
              class="btn small ghost cat-link"
              :href="b.sourceUrl"
              target="_blank"
              rel="noopener noreferrer"
            >
              {{ t('原站阅读') }}
            </a>
          </div>
        </div>
      </article>

      <div v-if="!loading && !books.length" class="novel-empty">
        <span class="novel-empty-mark" aria-hidden="true">◎</span>
        <h3>{{ failed ? t('书目加载失败') : t('没有匹配的书目') }}</h3>
        <p>{{ failed ? t('后端书目接口异常，稍后再试或检查服务是否在运行。') : t('换个题材，或直接搜书名、作者。') }}</p>
        <button class="btn small" type="button" @click="resetFilters">{{ t('查看全部书目') }}</button>
      </div>
    </div>

    <!-- 分页 -->
    <div v-if="totalPage > 1" class="cat-pager">
      <button class="btn small ghost" type="button" :disabled="page <= 1 || loading" @click="goPage(page - 1)">
        {{ t('上一页') }}
      </button>
      <template v-for="(item, i) in pageItems" :key="`${item}-${i}`">
        <span v-if="item === '…'" class="cat-pager-gap">…</span>
        <button
          v-else
          class="cat-pager-no"
          type="button"
          :class="{ active: item === page }"
          :disabled="loading"
          @click="goPage(item as number)"
        >
          {{ item }}
        </button>
      </template>
      <button class="btn small ghost" type="button" :disabled="page >= totalPage || loading" @click="goPage(page + 1)">
        {{ t('下一页') }}
      </button>
      <span class="cat-pager-info">{{ page }} / {{ totalPage.toLocaleString() }}</span>
    </div>

    <!-- 详情 + 正文 -->
    <dialog ref="detailDlg" class="gal-dialog cat-dialog" @close="detailOpen = false">
      <div class="gal-dialog-head">
        <div class="cat-dialog-title">
          <h3>{{ detail?.title }}</h3>
          <p>
            {{ detail?.author || t('佚名') }}
            · {{ detail?.category }}
            · {{ formatWan(detail?.wordCountWan || 0) }}
            · {{ detail?.status }}
          </p>
        </div>
        <button class="icon-btn" type="button" @click="detailOpen = false">×</button>
      </div>

      <div class="gal-dialog-body cat-reader-body">
        <div v-if="detail" class="cat-dialog-top">
          <div class="novel-cover cat-dialog-cover" :style="coverStyle(detail.title)">
            <span class="novel-cover-char" :class="{ 'cat-under': hasRealCover(detail) }">{{ initial(detail.title) }}</span>
            <img
              v-if="hasRealCover(detail)"
              :src="coverSrcOf(detail)"
              :alt="detail.title"
              referrerpolicy="no-referrer"
              @error="onCoverError(detail)"
            />
            <span class="novel-cover-foot">QIANFILM</span>
          </div>
          <dl class="cat-facts">
            <div>
              <dt>{{ t('主角') }}</dt>
              <dd>{{ detail.protagonist || '—' }}</dd>
            </div>
            <div>
              <dt>{{ t('最新一章') }}</dt>
              <dd>{{ detail.lastChapter || '—' }}</dd>
            </div>
            <div>
              <dt>{{ t('源站更新') }}</dt>
              <dd>{{ detail.updated || '—' }}</dd>
            </div>
            <div>
              <dt>{{ t('书目编号') }}</dt>
              <dd>{{ detail.id }}</dd>
            </div>
          </dl>
        </div>

        <p class="gal-dialog-desc cat-dialog-intro">{{ detail?.intro }}</p>

        <!-- 正文阅读区 -->
        <section class="novel-reader" :aria-busy="chapterLoading">
          <header class="novel-reader-bar">
            <div class="novel-reader-pos">
              <strong v-if="chapter">{{ chapter.title }}</strong>
              <strong v-else>{{ t('正文') }}</strong>
              <span v-if="chapter">
                {{ t('第') }} {{ chapter.index }} {{ t('页') }}
                · {{ chapter.wordCount.toLocaleString() }} {{ t('字') }}
              </span>
            </div>
            <div class="novel-reader-jump">
              <input
                v-model="jumpInput"
                type="number"
                min="1"
                inputmode="numeric"
                :placeholder="t('跳转到第 N 页')"
                :aria-label="t('跳转到第 N 页')"
                @keydown.enter.prevent="submitJump"
              />
              <button class="btn small ghost" type="button" :disabled="chapterLoading" @click="submitJump">
                {{ t('跳转') }}
              </button>
            </div>
          </header>

          <div ref="readerScrollRef" class="novel-reader-scroll">
            <!-- 加载态：首章没有内容时铺满，翻页时只在顶部压一条 -->
            <div v-if="chapterLoading" class="novel-reader-loading">
              <span class="novel-reader-spinner" aria-hidden="true" />
              <p>{{ t('正在读取原站正文…') }}</p>
            </div>

            <template v-if="chapter">
              <p v-for="(para, i) in readerParas" :key="i" class="novel-reader-p">{{ para }}</p>
            </template>

            <div v-if="!chapter && !chapterLoading && chapterError" class="novel-reader-fail">
              <p>{{ chapterError }}</p>
              <button class="btn small" type="button" @click="loadChapter(requestedIndex)">
                {{ t('重试') }}
              </button>
            </div>

            <p v-if="atEnd && chapter" class="novel-reader-end">{{ t('已经是最后一章了') }}</p>
          </div>

          <footer class="novel-reader-foot">
            <button
              class="btn small ghost"
              type="button"
              :disabled="!chapter?.hasPrev || chapterLoading"
              @click="prevChapter"
            >
              {{ t('上一页') }}
            </button>

            <span class="novel-reader-count">
              <template v-if="chapter">{{ chapter.index }}</template>
              <template v-else>—</template>
            </span>

            <button
              class="btn small ghost"
              type="button"
              :disabled="!chapter?.hasNext || chapterLoading"
              @click="nextChapter"
            >
              {{ t('下一页') }}
            </button>

            <a
              v-if="chapter"
              class="novel-reader-src"
              :href="chapter.sourceUrl"
              target="_blank"
              rel="noopener noreferrer"
            >
              {{ t('源站打开') }} ↗
            </a>
          </footer>
        </section>

        <div class="cat-hint">
          <strong>{{ t('正文来自原站页面') }}</strong>
          <span>
            {{ t('这里直接抓取并解析原站章节页（不调用任何接口），只保留纯文本正文。要改编成短剧，仍建议把原文导入小说库，导入后才能分章、逐章编辑、直接建项目。') }}
          </span>
        </div>

        <div class="gal-dialog-actions">
          <button class="btn small" type="button" @click="detail && copyTitle(detail)">
            {{ t('复制书名') }}
          </button>
          <button class="btn small ghost" type="button" @click="detailOpen = false">
            {{ t('关闭') }}
          </button>
        </div>
      </div>
    </dialog>
  </div>
</template>
