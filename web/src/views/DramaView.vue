<script setup lang="ts">
/**
 * 短剧中心 —— 红果短剧（hongguoduanju.com）目录浏览与在线播放。
 *
 * 数据全部来自后端代理 /qianapi/dramas/*（server/internal/drama），
 * 前端不直连第三方：播放直链带 2 小时限时令牌，由后端每次现取。
 *
 * 页面结构：
 *   左侧      分类树（顶级 + 子级），选中即切列表
 *   主区头部  搜索框 + 排行榜四档切换
 *   主区内容  排行榜 / 分类列表 / 搜索结果（三态共用同一套卡片）
 *   右侧抽屉  选集播放器 —— 只在选中剧集时出现，避免常驻占版面
 */
import { computed, onMounted, ref, watch } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import { toast } from '@/composables/toast'
import {
  dramaApi,
  RANK_TABS,
  type DramaCategoryFlat,
  type DramaPlayInfo,
  type DramaRankType,
  type DramaSeries,
} from '@/api/drama'

/* ---------------------------------------------------------------------------
 * 状态
 * ------------------------------------------------------------------------- */

type Mode = 'rank' | 'category' | 'search'

const mode = ref<Mode>('rank')
const loading = ref(false)
const loadError = ref('')

// 分类树
const categories = ref<DramaCategoryFlat[]>([])
const activeCategory = ref('')

// 排行榜
const rankType = ref<DramaRankType>('hot')
const rankPage = ref(1)
const rankTotal = ref(1)
const rankItems = ref<DramaSeries[]>([])

// 分类列表 / 搜索（共用一份结果，靠 mode 区分来源）
const listPage = ref(1)
const listTotal = ref(1)
const listItems = ref<DramaSeries[]>([])

// 搜索
const keywordInput = ref('')
const activeKeyword = ref('')

// 播放抽屉
const current = ref<DramaSeries | null>(null)
const detailEpisodes = ref<{ ep: number; playable: boolean; source: string }[]>([])
const detailLoading = ref(false)
const currentEp = ref(1)
const playInfo = ref<DramaPlayInfo | null>(null)
const playLoading = ref(false)
const playError = ref('')
const videoEl = ref<HTMLVideoElement>()

/* ---------------------------------------------------------------------------
 * 派生
 * ------------------------------------------------------------------------- */

const topCategories = computed(() => categories.value.filter((c) => c.level === 1))
const subCategories = computed(() =>
  categories.value.filter((c) => c.level === 2 && c.parent === topCategories.value.find((t) => t.slug === activeTop.value)?.slug),
)

/** 当前选中分类所属的顶级分类（用于二级 tab 的归属判断） */
const activeTop = computed(() => {
  const slug = activeCategory.value
  if (!slug) return ''
  return slug.includes('/') ? slug.split('/')[0] : slug
})

const items = computed(() => (mode.value === 'rank' ? rankItems.value : listItems.value))
const curPage = computed(() => (mode.value === 'rank' ? rankPage.value : listPage.value))
const totalPage = computed(() => (mode.value === 'rank' ? rankTotal.value : listTotal.value))

const headline = computed(() => {
  if (mode.value === 'rank') {
    return RANK_TABS.find((t) => t.key === rankType.value)?.label || '排行榜'
  }
  if (mode.value === 'search') return `搜索「${activeKeyword.value}」`
  const hit = categories.value.find((c) => c.slug === activeCategory.value)
  return hit?.name || '短剧列表'
})

/** 播放地址里能直接看出是 1080p 还是源站 360p，给用户一个明确提示 */
const qualityLabel = computed(() => {
  const p = playInfo.value
  if (!p) return ''
  if (p.source === 'origin') return p.width && p.height ? `源站 ${Math.min(p.width, p.height)}p` : '源站直链'
  return p.quality ? `网页直出 ${p.quality}p` : '网页直出'
})

/* ---------------------------------------------------------------------------
 * 数据加载
 * ------------------------------------------------------------------------- */

async function loadCategories() {
  try {
    const res = await dramaApi.categories()
    categories.value = res.flat || []
    // 默认落在第一个顶级分类上，但初始 mode 是排行榜，不影响展示
    if (!activeCategory.value) {
      const first = categories.value.find((c) => c.level === 2) || categories.value.find((c) => c.level === 1)
      activeCategory.value = first?.slug || ''
    }
  } catch {
    // 分类树拉不到不致命：排行榜和搜索仍然可用，只是左侧栏空着
    categories.value = []
  }
}

async function loadRank() {
  loading.value = true
  loadError.value = ''
  try {
    const res = await dramaApi.rank(rankType.value, rankPage.value)
    rankItems.value = res.results || []
    rankTotal.value = Math.max(1, res.total_page || 1)
  } catch (err) {
    loadError.value = err instanceof Error ? err.message : '排行榜加载失败'
    rankItems.value = []
  } finally {
    loading.value = false
  }
}

async function loadList() {
  if (!activeCategory.value) return
  loading.value = true
  loadError.value = ''
  try {
    const res = await dramaApi.list(activeCategory.value, listPage.value)
    listItems.value = res.results || []
    listTotal.value = Math.max(1, res.pagination?.total || 1)
  } catch (err) {
    loadError.value = err instanceof Error ? err.message : '列表加载失败'
    listItems.value = []
  } finally {
    loading.value = false
  }
}

async function loadSearch() {
  if (!activeKeyword.value) return
  loading.value = true
  loadError.value = ''
  try {
    const res = await dramaApi.search(activeKeyword.value, listPage.value)
    listItems.value = res.results || []
    // 上游搜索不分页，total 恒为 1
    listTotal.value = Math.max(1, res.pagination?.total || 1)
  } catch (err) {
    loadError.value = err instanceof Error ? err.message : '搜索失败'
    listItems.value = []
  } finally {
    loading.value = false
  }
}

function reload() {
  if (mode.value === 'rank') return loadRank()
  if (mode.value === 'search') return loadSearch()
  return loadList()
}

/* ---------------------------------------------------------------------------
 * 交互
 * ------------------------------------------------------------------------- */

function pickRank(type: DramaRankType) {
  if (rankType.value === type && mode.value === 'rank') return
  rankType.value = type
  mode.value = 'rank'
  rankPage.value = 1
  void loadRank()
}

function pickCategory(slug: string) {
  if (!slug) return
  activeCategory.value = slug
  mode.value = 'category'
  listPage.value = 1
  void loadList()
}

function submitSearch() {
  const q = keywordInput.value.trim()
  if (!q) {
    // 清空搜索框就退回原来的浏览态，而不是停在空结果页
    keywordInput.value = ''
    if (mode.value === 'search') {
      mode.value = activeCategory.value ? 'category' : 'rank'
      if (mode.value === 'category') void loadList()
      else void loadRank()
    }
    return
  }
  activeKeyword.value = q
  mode.value = 'search'
  listPage.value = 1
  void loadSearch()
}

function goPage(p: number) {
  const target = Math.min(Math.max(1, p), totalPage.value)
  if (mode.value === 'rank') {
    if (target === rankPage.value) return
    rankPage.value = target
    void loadRank()
  } else {
    if (target === listPage.value) return
    listPage.value = target
    void reload()
  }
}

/* ---------------------------------------------------------------------------
 * 播放
 * ------------------------------------------------------------------------- */

async function openSeries(item: DramaSeries) {
  current.value = item
  currentEp.value = 1
  playInfo.value = null
  playError.value = ''
  detailEpisodes.value = []
  detailLoading.value = true
  try {
    const d = await dramaApi.detail(item.series_id)
    detailEpisodes.value = d.episodes || []
    // 首集不一定可播（上游偶尔缺前面几集），跳到最后可播的那集之前的第一个 true
    const firstPlayable = detailEpisodes.value.find((e) => e.playable)
    if (firstPlayable) currentEp.value = firstPlayable.ep
    await playEpisode(currentEp.value)
  } catch (err) {
    playError.value = err instanceof Error ? err.message : '详情加载失败'
  } finally {
    detailLoading.value = false
  }
}

async function playEpisode(ep: number) {
  if (!current.value) return
  currentEp.value = ep
  playLoading.value = true
  playError.value = ''
  playInfo.value = null
  try {
    // 不传 q/codec/mode：上游只在缺省时才直接给 ready:true 的 1080p 直链。
    // 带上 q=1080 / mode=file 会切到「先转码再出流」路径，ready 长期 false，
    // 表现就是播放器一直转圈（已实测确认）。
    playInfo.value = await dramaApi.play(current.value.series_id, ep)
  } catch (err) {
    playError.value = err instanceof Error ? err.message : '播放地址获取失败'
  } finally {
    playLoading.value = false
  }
}

function closeDrawer() {
  current.value = null
  playInfo.value = null
  playError.value = ''
  detailEpisodes.value = []
  // 抽屉关掉就停掉视频，否则音频会在后台继续跑
  videoEl.value?.pause()
}

function stepEp(delta: number) {
  const next = currentEp.value + delta
  const hit = detailEpisodes.value.find((e) => e.ep === next && e.playable)
  if (hit) void playEpisode(hit.ep)
}

const canPrev = computed(() => Boolean(detailEpisodes.value.find((e) => e.ep === currentEp.value - 1 && e.playable)))
const canNext = computed(() => Boolean(detailEpisodes.value.find((e) => e.ep === currentEp.value + 1 && e.playable)))

/* ---------------------------------------------------------------------------
 * 生命周期
 * ------------------------------------------------------------------------- */

onMounted(async () => {
  await loadCategories()
  await loadRank()
})

// 搜索关键词变化时如果结果页已开着，不自动重搜（避免每敲一个字打一次上游）；
// 只在切换排行榜/分类时由各自的 load 驱动。

watch(rankType, () => {
  /* 由 pickRank 驱动，这里留空以防将来加外部联动 */
})
</script>

<template>
  <main class="drama-page">
    <!-- 左：分类树 -->
    <aside class="drama-sidebar" :aria-label="'短剧分类'">
      <div class="drama-side-block">
        <h3>排行榜</h3>
        <button
          v-for="tab in RANK_TABS"
          :key="tab.key"
          type="button"
          class="drama-nav-item"
          :class="{ active: mode === 'rank' && rankType === tab.key }"
          @click="pickRank(tab.key)"
        >
          {{ tab.label }}
        </button>
      </div>

      <div class="drama-side-block">
        <h3>分类</h3>
        <template v-for="top in topCategories" :key="top.slug">
          <button
            type="button"
            class="drama-nav-item"
            :class="{ active: mode === 'category' && activeCategory === top.slug }"
            @click="pickCategory(top.slug)"
          >
            {{ top.name }}
          </button>
          <!-- 子分类只在所属顶级被选中时展开，避免左侧栏一上来就三四十条 -->
          <div v-if="activeTop === top.slug && subCategories.length" class="drama-sub">
            <button
              v-for="sub in subCategories"
              :key="sub.slug"
              type="button"
              class="drama-nav-sub"
              :class="{ active: activeCategory === sub.slug }"
              @click="pickCategory(sub.slug)"
            >
              {{ sub.name }}
            </button>
          </div>
        </template>
      </div>
    </aside>

    <!-- 右：主区 -->
    <section class="drama-main">
      <header class="drama-head">
        <div class="drama-head-title">
          <h1>{{ headline }}</h1>
          <p v-if="mode === 'rank'">红果短剧实时榜单，点开即可在线观看</p>
          <p v-else-if="mode === 'search'">共 {{ items.length }} 条结果</p>
          <p v-else>共 {{ items.length }} 部，第 {{ curPage }} / {{ totalPage }} 页</p>
        </div>

        <form class="drama-search" @submit.prevent="submitSearch">
          <AppIcon name="search" />
          <!-- 搜索在本地剧集库里做（上游 search 接口目前对所有词都返回空，
               后端已用「逛过的榜单/分类自动入库 + 启动预热」兜底）。
               这个 placeholder 要给出真能命中的词，别让用户以为搜坏了。 -->
          <input
            v-model="keywordInput"
            type="search"
            placeholder="搜索剧名，例如「闪婚」「重生」"
            aria-label="搜索短剧"
          />
          <button type="submit" class="drama-search-btn">搜索</button>
        </form>
      </header>

      <div v-if="loadError" class="drama-error">
        <AppIcon name="info" />
        <span>{{ loadError }}</span>
        <button type="button" class="btn small" @click="reload()">重试</button>
      </div>

      <div v-if="loading" class="drama-grid">
        <div v-for="i in 12" :key="i" class="drama-card skeleton" />
      </div>

      <div v-else-if="!items.length" class="drama-empty">
        <AppIcon name="film" />
        <!-- 搜索走本地剧集库（上游搜索接口当前失效，详见 api/drama.ts 注释），
             命中范围是本库已收录的剧，所以这里要给用户一个「换个路子」的出口 -->
        <p v-if="mode === 'search'">
          没有找到「{{ activeKeyword }}」，换个关键词，或从左侧分类里翻一翻
        </p>
        <p v-else>这个分类下暂时没有内容</p>
      </div>

      <div v-else class="drama-grid">
        <article
          v-for="item in items"
          :key="item.series_id"
          class="drama-card"
          tabindex="0"
          role="button"
          @click="openSeries(item)"
          @keydown.enter="openSeries(item)"
        >
          <div class="drama-cover">
            <img v-if="item.cover" :src="item.cover" :alt="item.name" loading="lazy" />
            <div v-else class="drama-cover-empty"><AppIcon name="film" /></div>
            <span v-if="item.rank" class="drama-rank-badge">{{ item.rank }}</span>
            <span v-if="item.score" class="drama-score">{{ item.score }}</span>
            <div class="drama-cover-mask"><AppIcon name="play" /></div>
          </div>
          <h4 :title="item.name">{{ item.name }}</h4>
          <div class="drama-meta">
            <span v-if="item.heat">{{ item.heat }}</span>
            <span v-else-if="item.tags?.length">{{ item.tags.slice(0, 2).join(' · ') }}</span>
          </div>
        </article>
      </div>

      <nav v-if="!loading && totalPage > 1" class="drama-pager" aria-label="分页">
        <button type="button" class="btn small" :disabled="curPage <= 1" @click="goPage(curPage - 1)">上一页</button>
        <span>{{ curPage }} / {{ totalPage }}</span>
        <button type="button" class="btn small" :disabled="curPage >= totalPage" @click="goPage(curPage + 1)">下一页</button>
      </nav>
    </section>

    <!-- 播放抽屉 -->
    <div v-if="current" class="drama-drawer-mask" @click.self="closeDrawer">
      <aside class="drama-drawer" :aria-label="'短剧播放'">
        <header class="drama-drawer-head">
          <div>
            <h3 :title="current.name">{{ current.name }}</h3>
            <p v-if="currentEp">第 {{ currentEp }} 集<template v-if="qualityLabel"> · {{ qualityLabel }}</template></p>
          </div>
          <button type="button" class="drama-close" aria-label="关闭" @click="closeDrawer">
            <AppIcon name="close" />
          </button>
        </header>

        <div class="drama-player">
          <div v-if="playLoading" class="drama-player-state">正在获取播放地址…</div>
          <div v-else-if="playError" class="drama-player-state error">
            <p>{{ playError }}</p>
            <button type="button" class="btn small" @click="playEpisode(currentEp)">重试</button>
          </div>
          <video
            v-else-if="playInfo"
            ref="videoEl"
            :key="playInfo.url"
            :src="playInfo.url"
            :poster="playInfo.poster || current.cover"
            controls
            autoplay
            playsinline
          />
          <div v-else class="drama-player-state">选择一集开始播放</div>
        </div>

        <div class="drama-ep-bar">
          <button type="button" class="btn small" :disabled="!canPrev" @click="stepEp(-1)">上一集</button>
          <button type="button" class="btn small" :disabled="!canNext" @click="stepEp(1)">下一集</button>
        </div>

        <div class="drama-drawer-body">
          <p v-if="current.intro" class="drama-intro">{{ current.intro }}</p>
          <div v-if="current.tags?.length" class="drama-tags">
            <span v-for="tag in current.tags" :key="tag">{{ tag }}</span>
          </div>

          <h4 class="drama-ep-title">
            选集
            <small v-if="detailEpisodes.length">共 {{ detailEpisodes.length }} 集</small>
          </h4>
          <div v-if="detailLoading" class="drama-ep-loading">正在加载集数…</div>
          <div v-else class="drama-ep-grid">
            <button
              v-for="ep in detailEpisodes"
              :key="ep.ep"
              type="button"
              class="drama-ep"
              :class="{ active: ep.ep === currentEp, disabled: !ep.playable }"
              :disabled="!ep.playable"
              :title="ep.playable ? `第 ${ep.ep} 集` : `第 ${ep.ep} 集暂不可播`"
              @click="playEpisode(ep.ep)"
            >
              {{ ep.ep }}
            </button>
          </div>
        </div>
      </aside>
    </div>
  </main>
</template>

<style scoped>
/* ============================================================
   短剧中心：与首页/项目中心同一套冷蓝配色
   #04060a 底 / rgba 面板 / #7cb0ff 唯一强调色
   ============================================================ */
.drama-page {
  display: grid;
  grid-template-columns: 208px minmax(0, 1fr);
  gap: 20px;
  width: min(1560px, calc(100% - 48px));
  margin: 0 auto;
  padding: 20px 0 48px;
  color: #e8eef8;
}

/* ---- 左侧分类 ---- */
.drama-sidebar {
  position: sticky;
  top: 78px;
  align-self: start;
  max-height: calc(100dvh - 110px);
  overflow-y: auto;
  padding: 14px 10px;
  border-radius: 16px;
  border: 1px solid rgba(124, 176, 255, 0.14);
  background: rgba(12, 17, 28, 0.72);
  backdrop-filter: blur(14px);
}

.drama-side-block + .drama-side-block {
  margin-top: 18px;
  padding-top: 16px;
  border-top: 1px solid rgba(124, 176, 255, 0.1);
}

.drama-side-block h3 {
  margin: 0 0 8px;
  padding: 0 8px;
  font-size: 11.5px;
  font-weight: 500;
  letter-spacing: 0.12em;
  color: #7f8fa8;
}

.drama-nav-item,
.drama-nav-sub {
  display: block;
  width: 100%;
  padding: 7px 10px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: #b9c6d8;
  font-size: 13px;
  text-align: left;
  cursor: pointer;
  transition: background 0.18s, color 0.18s;
}

.drama-nav-item:hover,
.drama-nav-sub:hover {
  background: rgba(124, 176, 255, 0.1);
  color: #eaf2ff;
}

.drama-nav-item.active,
.drama-nav-sub.active {
  background: rgba(124, 176, 255, 0.18);
  color: #cfe4ff;
  box-shadow: inset 0 0 0 1px rgba(124, 176, 255, 0.34);
}

.drama-sub {
  margin: 2px 0 4px 8px;
  padding-left: 8px;
  border-left: 1px solid rgba(124, 176, 255, 0.16);
}

.drama-nav-sub {
  padding: 5px 8px;
  font-size: 12.5px;
  color: #93a4bb;
}

/* ---- 主区头部 ---- */
.drama-main {
  min-width: 0;
}

.drama-head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  justify-content: space-between;
  gap: 14px;
  margin-bottom: 18px;
}

.drama-head-title h1 {
  margin: 0;
  font-size: 24px;
  font-weight: 500;
  letter-spacing: 0.04em;
  color: #f2f7ff;
}

.drama-head-title p {
  margin: 6px 0 0;
  font-size: 12.5px;
  color: #8290a5;
}

.drama-search {
  display: flex;
  align-items: center;
  gap: 8px;
  width: min(360px, 100%);
  padding: 0 6px 0 12px;
  border-radius: 999px;
  border: 1px solid rgba(124, 176, 255, 0.2);
  background: rgba(255, 255, 255, 0.03);
  transition: border-color 0.18s, box-shadow 0.18s;
}

.drama-search:focus-within {
  border-color: rgba(124, 176, 255, 0.55);
  box-shadow: 0 0 0 3px rgba(124, 176, 255, 0.12);
}

.drama-search .icon {
  width: 15px;
  height: 15px;
  flex: none;
  color: #6f8098;
  fill: currentColor;
}

.drama-search input {
  flex: 1;
  min-width: 0;
  padding: 9px 0;
  border: 0;
  background: transparent;
  color: #e8eef8;
  font-size: 13px;
  outline: none;
}

.drama-search input::placeholder {
  color: #5d6b80;
}

.drama-search-btn {
  flex: none;
  padding: 6px 14px;
  border: 0;
  border-radius: 999px;
  background: rgba(124, 176, 255, 0.9);
  color: #04060a;
  font-size: 12.5px;
  font-weight: 600;
  cursor: pointer;
  transition: background 0.18s;
}

.drama-search-btn:hover {
  background: #a3ccff;
}

/* ---- 卡片网格 ---- */
.drama-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(148px, 1fr));
  gap: 16px;
}

.drama-card {
  position: relative;
  display: flex;
  flex-direction: column;
  border-radius: 12px;
  background: rgba(14, 19, 30, 0.7);
  border: 1px solid rgba(124, 176, 255, 0.1);
  overflow: hidden;
  cursor: pointer;
  transition: transform 0.22s cubic-bezier(0.22, 0.61, 0.36, 1), border-color 0.22s, box-shadow 0.22s;
}

.drama-card:hover,
.drama-card:focus-visible {
  transform: translateY(-4px);
  border-color: rgba(124, 176, 255, 0.5);
  box-shadow: 0 18px 36px -20px rgba(96, 165, 250, 0.75);
  outline: none;
}

.drama-cover {
  position: relative;
  aspect-ratio: 3 / 4;
  overflow: hidden;
  background: #0a0e17;
}

.drama-cover img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  transition: transform 0.35s ease, opacity 0.3s;
}

.drama-card:hover .drama-cover img {
  transform: scale(1.06);
}

.drama-cover-empty {
  display: flex;
  align-items: center;
  justify-content: center;
  height: 100%;
  color: rgba(124, 176, 255, 0.28);
}

.drama-cover-empty .icon {
  width: 30px;
  height: 30px;
  fill: currentColor;
}

.drama-rank-badge {
  position: absolute;
  top: 8px;
  left: 8px;
  min-width: 22px;
  padding: 2px 6px;
  border-radius: 6px;
  background: rgba(4, 6, 10, 0.78);
  border: 1px solid rgba(124, 176, 255, 0.4);
  color: #cfe4ff;
  font-size: 11.5px;
  font-weight: 600;
  text-align: center;
}

/* 前三名用强调色点一下，但仍只在冷蓝系里 */
.drama-card:nth-child(1) .drama-rank-badge,
.drama-card:nth-child(2) .drama-rank-badge,
.drama-card:nth-child(3) .drama-rank-badge {
  background: rgba(124, 176, 255, 0.9);
  border-color: transparent;
  color: #04060a;
}

.drama-score {
  position: absolute;
  right: 8px;
  bottom: 8px;
  padding: 1px 6px;
  border-radius: 5px;
  background: rgba(4, 6, 10, 0.72);
  color: #ffd48a;
  font-size: 11.5px;
  font-weight: 600;
}

.drama-cover-mask {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(4, 6, 10, 0.45);
  opacity: 0;
  transition: opacity 0.22s;
}

.drama-cover-mask .icon {
  width: 40px;
  height: 40px;
  padding: 10px;
  border-radius: 50%;
  background: rgba(124, 176, 255, 0.92);
  fill: #04060a;
  box-sizing: border-box;
}

.drama-card:hover .drama-cover-mask,
.drama-card:focus-visible .drama-cover-mask {
  opacity: 1;
}

.drama-card h4 {
  margin: 9px 10px 0;
  font-size: 13px;
  font-weight: 500;
  line-height: 1.45;
  color: #e4ebf6;
  /* 剧名普遍长，两行截断，避免卡片高低参差 */
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.drama-meta {
  margin: 4px 10px 11px;
  font-size: 11.5px;
  color: #75849a;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* 骨架屏：只占位，不做扫光动画（一屏十几张会太吵） */
.drama-card.skeleton {
  height: 262px;
  border-color: rgba(124, 176, 255, 0.06);
  background: linear-gradient(180deg, rgba(20, 27, 40, 0.8), rgba(14, 19, 30, 0.6));
  cursor: default;
}

/* ---- 空态 / 错误 / 分页 ---- */
.drama-empty,
.drama-error {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 10px;
  padding: 48px 20px;
  border-radius: 14px;
  border: 1px dashed rgba(124, 176, 255, 0.18);
  color: #7d8ca3;
  font-size: 13px;
}

.drama-empty {
  flex-direction: column;
}

.drama-empty .icon {
  width: 30px;
  height: 30px;
  fill: rgba(124, 176, 255, 0.3);
}

.drama-error {
  margin-bottom: 16px;
  border-style: solid;
  border-color: rgba(255, 138, 138, 0.28);
  background: rgba(255, 120, 120, 0.05);
  color: #ffb4b4;
}

.drama-pager {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 14px;
  margin-top: 24px;
  font-size: 12.5px;
  color: #8290a5;
}

/* ---- 播放抽屉 ---- */
.drama-drawer-mask {
  position: fixed;
  inset: 0;
  z-index: 60;
  display: flex;
  justify-content: flex-end;
  background: rgba(3, 5, 9, 0.62);
  backdrop-filter: blur(3px);
  animation: drama-fade 0.2s ease-out both;
}

@keyframes drama-fade {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}

.drama-drawer {
  display: flex;
  flex-direction: column;
  width: min(460px, 100%);
  height: 100%;
  overflow-y: auto;
  background: #070a11;
  border-left: 1px solid rgba(124, 176, 255, 0.16);
  box-shadow: -30px 0 70px -30px rgba(0, 0, 0, 0.9);
  animation: drama-slide 0.28s cubic-bezier(0.22, 0.61, 0.36, 1) both;
}

@keyframes drama-slide {
  from {
    transform: translateX(34px);
    opacity: 0;
  }
  to {
    transform: translateX(0);
    opacity: 1;
  }
}

.drama-drawer-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 16px 18px 12px;
  border-bottom: 1px solid rgba(124, 176, 255, 0.1);
}

.drama-drawer-head h3 {
  margin: 0;
  font-size: 15px;
  font-weight: 500;
  line-height: 1.4;
  color: #f0f5ff;
}

.drama-drawer-head p {
  margin: 5px 0 0;
  font-size: 12px;
  color: #7f8fa8;
}

.drama-close {
  flex: none;
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border: 0;
  border-radius: 8px;
  background: rgba(255, 255, 255, 0.05);
  color: #9fb0c6;
  cursor: pointer;
}

.drama-close:hover {
  background: rgba(124, 176, 255, 0.16);
  color: #dce9fb;
}

.drama-close .icon {
  width: 14px;
  height: 14px;
  fill: currentColor;
}

.drama-player {
  background: #000;
  aspect-ratio: 9 / 16;
  max-height: 52dvh;
  display: flex;
  align-items: center;
  justify-content: center;
}

.drama-player video {
  width: 100%;
  height: 100%;
  object-fit: contain;
  background: #000;
}

.drama-player-state {
  padding: 20px;
  font-size: 13px;
  color: #7d8ca3;
  text-align: center;
}

.drama-player-state.error {
  color: #ffb4b4;
}

.drama-player-state.error p {
  margin: 0 0 10px;
}

.drama-ep-bar {
  display: flex;
  gap: 8px;
  padding: 10px 18px;
  border-bottom: 1px solid rgba(124, 176, 255, 0.1);
}

.drama-drawer-body {
  padding: 16px 18px 28px;
}

.drama-intro {
  margin: 0 0 12px;
  font-size: 12.5px;
  line-height: 1.8;
  color: #97a5ba;
  /* 简介动辄几百字，收 6 行 */
  display: -webkit-box;
  -webkit-line-clamp: 6;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.drama-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  margin-bottom: 16px;
}

.drama-tags span {
  padding: 2px 9px;
  border-radius: 999px;
  border: 1px solid rgba(124, 176, 255, 0.22);
  background: rgba(124, 176, 255, 0.08);
  color: #a8c4e4;
  font-size: 11.5px;
}

.drama-ep-title {
  margin: 0 0 10px;
  font-size: 12.5px;
  font-weight: 500;
  letter-spacing: 0.06em;
  color: #8fa0b8;
}

.drama-ep-title small {
  margin-left: 6px;
  font-weight: 400;
  color: #64748a;
}

.drama-ep-loading {
  font-size: 12.5px;
  color: #75849a;
}

.drama-ep-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(44px, 1fr));
  gap: 7px;
}

.drama-ep {
  padding: 7px 0;
  border-radius: 7px;
  border: 1px solid rgba(124, 176, 255, 0.16);
  background: rgba(255, 255, 255, 0.03);
  color: #b9c6d8;
  font-size: 12px;
  cursor: pointer;
  transition: background 0.16s, color 0.16s, border-color 0.16s;
}

.drama-ep:hover:not(:disabled) {
  background: rgba(124, 176, 255, 0.16);
  color: #eaf2ff;
}

.drama-ep.active {
  background: rgba(124, 176, 255, 0.92);
  border-color: transparent;
  color: #04060a;
  font-weight: 600;
}

.drama-ep.disabled,
.drama-ep:disabled {
  color: #4a566a;
  border-color: rgba(255, 255, 255, 0.05);
  cursor: not-allowed;
}

/* ---- 窄屏：分类栏收成横向滚动条 ---- */
@media (max-width: 900px) {
  .drama-page {
    grid-template-columns: minmax(0, 1fr);
    width: calc(100% - 28px);
    padding-top: 14px;
  }

  .drama-sidebar {
    position: static;
    max-height: none;
    display: flex;
    gap: 16px;
    overflow-x: auto;
    padding: 10px 12px;
  }

  .drama-side-block {
    flex: none;
  }

  .drama-side-block + .drama-side-block {
    margin-top: 0;
    padding-top: 0;
    border-top: 0;
    border-left: 1px solid rgba(124, 176, 255, 0.1);
    padding-left: 16px;
  }

  .drama-side-block h3 {
    padding: 0;
  }

  /* 横向滚动时分类按钮排成一行 */
  .drama-side-block {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
  }

  .drama-side-block h3 {
    width: 100%;
  }

  .drama-sub {
    display: contents;
    margin: 0;
    padding: 0;
    border: 0;
  }

  .drama-nav-item,
  .drama-nav-sub {
    width: auto;
    white-space: nowrap;
  }

  .drama-grid {
    grid-template-columns: repeat(auto-fill, minmax(118px, 1fr));
    gap: 12px;
  }
}

@media (max-width: 600px) {
  .drama-head-title h1 {
    font-size: 20px;
  }

  .drama-search {
    width: 100%;
  }

  .drama-drawer {
    width: 100%;
  }

  .drama-player {
    max-height: 44dvh;
  }
}
</style>