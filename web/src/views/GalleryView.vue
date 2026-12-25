<script setup lang="ts">
/**
 * 广场：把「导出作品」里选公开的成片聚到一起，可点赞、可评论。
 *
 * 后端（internal/handler/gallery.go）只存一条 upsert 记录：
 * 同一 project+episode 只有一行，visibility 在 public/private 之间翻。
 * 所以这里「我的发布」里也能看到自己已撤下的作品（灰掉、可重新公开），
 * 而不是「撤下即消失、想再发还得重新合成一次」。
 *
 * 排版沿用 styles/library.css 的冷蓝语言（gal-* 前缀），
 * 底色全部走 var(--panel)/--panel2/--border，不写死深色。
 *
 * 详情不做独立路由，用 <dialog> + showModal()：
 * 广场的核心是「划着看」，跳页会丢掉滚动位置；而且列表本身没有可分享的深链需求。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue'
import { ChevronDown, ChevronUp, Copy, Heart, MessageCircle, Search, Send, Sparkles, Workflow, X } from 'lucide-vue-next'
import { useRouter } from 'vue-router'
import { useDraftStore } from '@/stores/draft'
import { useProjectStore } from '@/stores/project'
import { t as tr } from '@/i18n'
import { toast } from '@/composables/toast'
import { confirmDialog } from '@/composables/confirm'
import { mediaUrl } from '@/utils/media'
import { toggleFollow } from '@/api/profile'
import {
  listGallery,
  getWork,
  listComments,
  addComment,
  removeComment,
  toggleLike,
  setVisibility,
  removeWork,
  type GalleryComment,
  type GalleryWork,
} from '@/api/gallery'

const props = defineProps<{ home?: boolean }>()
const router = useRouter()
const { draft: remixDraft } = useDraftStore()
const projects = useProjectStore()
const works = ref<GalleryWork[]>([])
const total = ref(0)
const loading = ref(false)
const loadingMore = ref(false)
const scope = ref<'all' | 'mine' | 'following'>('all')
const query = ref('')
const sort = ref<'popular' | 'latest'>('popular')
const loadError = ref(false)
const page = ref(0)
const reachedEnd = ref(false)
const loadMoreMarker = ref<HTMLElement | null>(null)
let feedRequest: AbortController | undefined

const defaultPageSize = 24
const homePageSize = 8
const defaultMaxPages = 500
const pageSize = computed(() => props.home ? homePageSize : defaultPageSize)
const maxPages = computed(() => Math.ceil(defaultMaxPages * defaultPageSize / pageSize.value))
const hasMore = computed(() => !reachedEnd.value && page.value < maxPages.value && page.value * pageSize.value < total.value)
const canObserveBottom = typeof IntersectionObserver !== 'undefined'

const visible = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q || props.home) return works.value
  return works.value.filter((w) =>
    `${w.title} ${w.description} ${w.ownerName}`.toLowerCase().includes(q),
  )
})

/** 概览数字：只统计已加载的部分，和列表口径一致，避免「写了 128 只看到 24 张」 */
const publicCount = computed(() => works.value.filter((w) => w.visibility === 'public').length)
const mineCount = computed(() => works.value.filter((w) => w.mine).length)

async function load(reset = true) {
  if (!reset && (loading.value || loadingMore.value || !hasMore.value)) return
  feedRequest?.abort()
  const request = new AbortController()
  feedRequest = request
  loadError.value = false
  if (reset) {
    stopCardPreview()
    loading.value = true
    loadingMore.value = false
    works.value = []
    total.value = 0
    page.value = 0
    reachedEnd.value = false
  } else {
    loadingMore.value = true
  }
  try {
    const nextPage = page.value + 1
    const data = await listGallery({ scope: scope.value, page: nextPage, limit: pageSize.value, includeCanvases: 1,
      ...(props.home ? { sort: sort.value === 'popular' ? 'popular' : undefined, q: query.value.trim(), includeCreationMode: 1 } : {}),
    }, request.signal)
    if (request.signal.aborted) return
    const existing = new Set(works.value.map((work) => work.id))
    works.value = reset ? data.items : [...works.value, ...data.items.filter((work) => !existing.has(work.id))]
    total.value = data.total
    page.value = nextPage
    reachedEnd.value = !data.items.length || data.page < nextPage
  } catch (err) {
    if (request.signal.aborted) return
    loadError.value = true
    toast(err instanceof Error ? err.message : tr('加载广场失败'), true)
  } finally {
    if (!request.signal.aborted) {
      loading.value = false
      loadingMore.value = false
    }
  }
}

watch(scope, () => void load())
watch([query, sort], (_, __, onCleanup) => {
  if (!props.home) return
  feedRequest?.abort()
  loading.value = true
  loadingMore.value = false
  loadError.value = false
  const timer = window.setTimeout(() => void load(), 200)
  onCleanup(() => window.clearTimeout(timer))
})

watch(loadMoreMarker, (marker, _, onCleanup) => {
  if (!marker || !canObserveBottom) return
  const observer = new IntersectionObserver((entries) => {
    if (marker === loadMoreMarker.value && entries.some((entry) => entry.isIntersecting)) void load(false)
  })
  observer.observe(marker)
  onCleanup(() => observer.disconnect())
}, { flush: 'post' })

onMounted(() => void load())
onBeforeUnmount(() => { feedRequest?.abort(); stopCardPreview() })

/* ---------------------------------------------------------------- 展示格式化 */

function seconds(v: number): string {
  const n = Math.max(0, Math.round(v || 0))
  const m = Math.floor(n / 60)
  const s = n % 60
  return `${m}:${String(s).padStart(2, '0')}`
}

function dayOf(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const now = Date.now()
  const diff = now - d.getTime()
  if (diff < 60_000) return tr('刚刚')
  if (diff < 3_600_000) return tr('{0} 分钟前', Math.floor(diff / 60_000))
  if (diff < 86_400_000) return tr('{0} 小时前', Math.floor(diff / 3_600_000))
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}

/** 封面优先级：手填封面 → 成片首帧（video 元素 preload=metadata 即可出首帧） */
function posterOf(w: GalleryWork): string {
  return w.cover ? mediaUrl(w.cover) : ''
}

const brokenCovers = ref(new Set<string>())
const hoverWorkId = ref('')
const previewPlaying = ref(false)
let previewVideo: HTMLVideoElement | undefined

function markCardPlaying(event: Event, id: string) {
  const video = event.currentTarget as HTMLVideoElement
  if (hoverWorkId.value !== id) { video.pause(); return }
  previewVideo = video
  previewPlaying.value = true
}

function startCardPreview(event: PointerEvent, work: GalleryWork) {
  if (event.pointerType !== 'mouse' || !work.video || detailOpen.value) return
  stopCardPreview()
  hoverWorkId.value = work.id
}

function stopCardPreview(id = hoverWorkId.value) {
  if (hoverWorkId.value !== id) return
  previewVideo?.pause()
  previewVideo = undefined
  hoverWorkId.value = ''
  previewPlaying.value = false
}

/* ---------------------------------------------------------------- 详情弹窗 */

const detailOpen = ref(false)
const detailClosing = ref(false)
const detailDlg = ref<HTMLDialogElement | null>(null)
const detail = ref<GalleryWork | null>(null)
const comments = ref<GalleryComment[]>([])
const loadingComments = ref(false)
const draft = ref('')
const sending = ref(false)
const copyingCanvas = ref(false)
let detailRequest = 0
let detailCloseTimer: ReturnType<typeof setTimeout> | undefined
const screeningScroll = ref<HTMLElement>()

function bindModal(open: Ref<boolean>, el: Ref<HTMLDialogElement | null>) {
  watch(open, async (isOpen) => {
    await nextTick()
    const d = el.value
    if (!d) return
    if (isOpen && !d.open) {
      d.showModal()
      if (props.home) void d.querySelector('video')?.play().catch(() => undefined)
    }
    else if (!isOpen && d.open) d.close()
  })
}
bindModal(detailOpen, detailDlg)

async function openDetail(w: GalleryWork) {
  clearTimeout(detailCloseTimer)
  detailClosing.value = false
  stopCardPreview()
  const request = ++detailRequest
  detail.value = { ...w, script: undefined, scriptPublished: undefined }
  comments.value = []
  draft.value = ''
  detailOpen.value = true
  loadingComments.value = true
  if (props.home) {
    screeningScroll.value?.scrollTo({ top: 0 })
    void nextTick(async () => {
      if (request !== detailRequest || !detailOpen.value || detailClosing.value) return
      const video = detailDlg.value?.querySelector<HTMLVideoElement>('.screening-video')
      if (!video) return
      try { await video.play() } catch (err) {
        if (request !== detailRequest || !detailOpen.value || detailClosing.value || !(err instanceof DOMException) || err.name !== 'NotAllowedError') return
        video.muted = true
        void video.play().catch(() => undefined)
      }
    })
  }
  void getWork(w.id).then((work) => {
    if (request !== detailRequest || !detailOpen.value || detail.value?.id !== w.id) return
    if (detail.value.scriptPublished !== undefined) return
    detail.value = {
      ...detail.value, creationMode: work.creationMode || detail.value.creationMode,
      canvasNodeCount: work.canvasNodeCount, visibility: work.visibility,
      cover: work.cover, video: work.video, duration: work.duration,
      script: work.script, scriptPublished: work.scriptPublished === true,
    }
  }).catch(() => { /* A detail request failure leaves the script hidden. */ })
  try {
    const loaded = await listComments(w.id)
    if (request === detailRequest) comments.value = loaded
  } catch (err) {
    if (request === detailRequest) toast(err instanceof Error ? err.message : tr('评论加载失败'), true)
  } finally {
    if (request === detailRequest) loadingComments.value = false
  }
}

function closeDetail() {
  if (detailClosing.value) return
  if (props.home && detailDlg.value?.open && !window.matchMedia('(prefers-reduced-motion: reduce)').matches) {
    detailClosing.value = true
    detailDlg.value.querySelector('video')?.pause()
    detailCloseTimer = setTimeout(() => { detailOpen.value = false }, 240)
    return
  }
  detailOpen.value = false
}

function onDetailClosed() {
  if (detailDlg.value?.open) return
  clearTimeout(detailCloseTimer)
  detailClosing.value = false
  detailDlg.value?.querySelector('video')?.pause()
  detailOpen.value = false
}

onBeforeUnmount(() => {
  detailRequest++
  clearTimeout(detailCloseTimer)
})

const detailIndex = computed(() => detail.value ? visible.value.findIndex((work) => work.id === detail.value?.id) : -1)
function adjacentWork(offset: number) {
  if (detailIndex.value < 0) return
  const next = visible.value[detailIndex.value + offset]
  if (next) void openDetail(next)
}

async function copyDescription() {
  const work = detail.value
  const text = work?.scriptPublished ? work.script || work.description : work?.description
  if (!text) return
  try { await navigator.clipboard.writeText(text); toast(tr('已复制')) }
  catch { toast(tr('复制失败，请手动选择文本'), true) }
}

const canCopyCanvas = computed(() => detail.value?.visibility === 'public' && !!(detail.value.canvasNodeCount && detail.value.cover && detail.value.video))
const canRemix = computed(() => detail.value?.visibility === 'public' && detail.value.creationMode !== 'canvas' &&
  detail.value.scriptPublished === true && Boolean(detail.value.script?.trim()))

async function copyCanvas() {
  const work = detail.value
  if (!work || !canCopyCanvas.value || copyingCanvas.value) return
  const request = detailRequest
  copyingCanvas.value = true
  try {
    const project = await projects.copyGalleryCanvas(work.id)
    toast(tr('已复制到新画布'))
    if (request === detailRequest && detailOpen.value && !detailClosing.value) {
      detailOpen.value = false
      await router.push({ name: 'canvas', params: { id: project.id } })
    }
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('画布复制失败'), true)
  } finally {
    copyingCanvas.value = false
  }
}

function remixWork() {
  const work = detail.value
  if (!work || !canRemix.value) return
  const script = work.scriptPublished ? work.script?.trim() : ''
  remixDraft.title = work.title
  remixDraft.prompt = script || work.description?.trim() || work.title
  remixDraft.inputMode = script ? 'adapt' : 'idea'
  if (['16:9', '9:16', '1:1'].includes(work.ratio)) remixDraft.ratio = work.ratio
  closeDetail()
  if (props.home) document.getElementById('create-project')?.scrollIntoView({ block: 'center', behavior: 'smooth' })
  else void router.push('/home')
}

/** 本地回写：列表里那张卡和弹窗里的计数要同时变，别等刷新 */
function patch(work: GalleryWork) {
  if (props.home && work.visibility !== 'public') {
    works.value = works.value.filter((item) => item.id !== work.id)
    total.value = Math.max(0, total.value - 1)
    closeDetail()
    return
  }
  const i = works.value.findIndex((w) => w.id === work.id)
  if (i >= 0) works.value[i] = { ...works.value[i], ...work }
  const cur = detail.value
  if (cur && cur.id === work.id) detail.value = { ...cur, ...work }
}

async function like(w: GalleryWork) {
  if (w.visibility !== 'public') return
  try {
    const res = await toggleLike(w.id)
    patch({ ...w, liked: res.liked, likeCount: res.likeCount })
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('操作失败'), true)
  }
}

/**
 * 关注/取关作者。
 * 「我的关注」流里取关后这条作品就不该再出现 —— 直接重拉，比自己从数组里剔除更省心
 * （同一个作者可能有多条作品）。
 */
async function follow(w: GalleryWork) {
  if (w.mine) return
  try {
    const res = await toggleFollow(w.ownerId)
    if (scope.value === 'following' && !res.following) {
      void load(true)
      return
    }
    // 同一作者的其他作品也要一起变：只改当前卡片会出现「同一个人一半是已关注」
    works.value = works.value.map((x) =>
      x.ownerId === w.ownerId ? { ...x, authorFollowed: res.following } : x,
    )
    const cur = detail.value
    if (cur && cur.ownerId === w.ownerId) detail.value = { ...cur, authorFollowed: res.following }
    toast(res.following ? tr('已关注 {0}', w.ownerName || tr('作者')) : tr('已取消关注'))
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('操作失败'), true)
  }
}

async function send() {
  const text = draft.value.trim()
  const w = detail.value
  if (!w || !text || sending.value) return
  const request = detailRequest
  sending.value = true
  try {
    const c = await addComment(w.id, text)
    const current = detail.value?.id === w.id ? detail.value : works.value.find((work) => work.id === w.id) ?? w
    const alreadyLoaded = request === detailRequest && comments.value.some((item) => item.id === c.id)
    if (!alreadyLoaded) patch({ ...current, commentCount: current.commentCount + 1 })
    if (request !== detailRequest) return
    if (!alreadyLoaded) comments.value = [...comments.value, c]
    if (draft.value.trim() === text) draft.value = ''
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('评论失败'), true)
  } finally {
    sending.value = false
  }
}

async function delComment(c: GalleryComment) {
  const w = detail.value
  if (!w) return
  const ok = await confirmDialog(tr('删除这条评论？'), {
    confirmText: tr('删除'),
    cancelText: tr('取消'),
  })
  if (!ok) return
  try {
    await removeComment(c.id)
    comments.value = comments.value.filter((x) => x.id !== c.id)
    patch({ ...w, commentCount: Math.max(0, w.commentCount - 1) })
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('删除失败'), true)
  }
}

/** 我的作品：公开 ↔ 私密（撤下但不丢评论），或彻底删除 */
async function switchVisibility(w: GalleryWork) {
  const next = w.visibility === 'public' ? 'private' : 'public'
  try {
    const updated = await setVisibility(w.id, next)
    patch({ ...updated, script: updated.script, scriptPublished: updated.scriptPublished === true })
    toast(next === 'public' ? tr('已公开到广场') : tr('已从广场撤下'))
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('操作失败'), true)
  }
}

async function drop(w: GalleryWork) {
  const ok = await confirmDialog(tr('从广场删除《{0}》？评论和点赞会一起清除，成片文件不受影响。', w.title), {
    confirmText: tr('删除'),
    cancelText: tr('取消'),
  })
  if (!ok) return
  try {
    await removeWork(w.id)
    works.value = works.value.filter((x) => x.id !== w.id)
    total.value = Math.max(0, total.value - 1)
    if (detail.value?.id === w.id) closeDetail()
    toast(tr('已删除'))
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('删除失败'), true)
  }
}
</script>

<template>
  <component :is="home ? 'section' : 'main'" :class="home ? 'home-works' : 'page gal-page'" :aria-label="home ? tr('热门作品') : undefined">
    <template v-if="home">
      <header class="home-works-head">
        <h2>{{ tr('热门作品') }}</h2>
        <label class="home-works-search"><input v-model="query" type="search" maxlength="100" :aria-label="tr('搜索作品名称')" :placeholder="tr('输入作品名称搜索')" /><Search :size="16" aria-hidden="true" /></label>
      </header>
      <div class="home-work-filters" role="group" :aria-label="tr('作品排序')">
        <button type="button" :aria-pressed="sort === 'popular'" @click="sort = 'popular'">{{ tr('热门') }}</button>
        <button type="button" :aria-pressed="sort === 'latest'" @click="sort = 'latest'">{{ tr('最新') }}</button>
      </div>
      <div class="home-works-grid" :aria-busy="loading || loadingMore">
        <button v-for="work in visible" :key="work.id" type="button" class="home-work-card" :aria-label="tr('查看《{0}》', work.title)"
          @pointerenter="startCardPreview($event, work)" @pointerleave="stopCardPreview(work.id)" @pointercancel="stopCardPreview(work.id)" @click="openDetail(work)">
          <div class="home-work-cover">
            <img v-if="work.cover && !brokenCovers.has(work.cover)" :src="posterOf(work)" alt="" loading="lazy" decoding="async" @error="brokenCovers.add(work.cover)" />
            <video v-else-if="work.video" :src="`${mediaUrl(work.video)}#t=0.1`" preload="metadata" muted playsinline aria-hidden="true" />
            <video v-if="hoverWorkId === work.id" class="home-work-hover-video" :class="{ 'is-playing': previewPlaying }" :src="mediaUrl(work.video)"
              muted playsinline autoplay loop aria-hidden="true" @playing="markCardPlaying($event, work.id)" @error="stopCardPreview(work.id)" />
            <span v-if="work.canvasNodeCount && (!work.cover || brokenCovers.has(work.cover))" class="home-work-canvas" aria-hidden="true"><Workflow :size="28" /></span>
            <span v-else-if="work.video && (hoverWorkId !== work.id || !previewPlaying)" class="home-work-play" aria-hidden="true">▶</span>
            <span v-if="work.creationMode" class="home-work-mode">{{ tr(work.creationMode === 'canvas' ? '画布' : '一键') }}</span>
            <span v-if="work.duration" class="home-work-duration">{{ seconds(work.duration) }}</span>
          </div>
          <h3 :title="work.title">{{ work.title }}</h3>
          <div class="home-work-meta">
            <span class="gal-avatar-sm"><img v-if="work.ownerAvatar" :src="mediaUrl(work.ownerAvatar)" alt="" loading="lazy" /><template v-else>{{ (work.ownerName || '?').slice(0, 1) }}</template></span>
            <span class="home-work-author">{{ work.ownerName || tr('匿名创作者') }}</span>
            <span class="home-work-count" :title="tr('点赞')"><Heart :size="14" aria-hidden="true" />{{ work.likeCount }}</span>
            <span class="home-work-count" :title="tr('评论')"><MessageCircle :size="14" aria-hidden="true" />{{ work.commentCount }}</span>
          </div>
        </button>
      </div>
      <p v-if="loading" class="home-works-state" role="status">{{ tr('加载中…') }}</p>
      <div v-else-if="loadError" class="home-works-state"><span>{{ tr('作品加载失败') }}</span><button class="btn small" type="button" @click="load(page === 0)">{{ tr('重试') }}</button></div>
      <p v-else-if="!visible.length" class="home-works-state">{{ tr(query.trim() ? '没有匹配的作品' : '暂无公开作品') }}</p>
      <div v-else-if="hasMore" :key="`more-${page}`" ref="loadMoreMarker" class="home-works-state home-works-bottom">
        <span v-if="loadingMore" role="status">{{ tr('加载中…') }}</span>
        <button v-else-if="!canObserveBottom" class="btn small" type="button" @click="load(false)">{{ tr('加载更多') }}</button>
      </div>
    </template>
    <template v-else>
    <header class="gal-hero">
      <div class="gal-hero-copy">
        <p class="gal-kicker">{{ tr('PUBLIC SCREENING') }}</p>
        <h1>{{ tr('广场') }}</h1>
        <p>{{ tr('这里放的是创作者选择公开的成片。看到好作品，点个赞，或者留一句评论。') }}</p>
      </div>
      <dl class="gal-stats">
        <div>
          <dt>{{ tr('作品') }}</dt>
          <dd>{{ total }}<small>{{ tr('部') }}</small></dd>
        </div>
        <div>
          <dt>{{ tr('已公开') }}</dt>
          <dd>{{ publicCount }}</dd>
        </div>
        <div>
          <dt>{{ tr('我发布') }}</dt>
          <dd>{{ mineCount }}</dd>
        </div>
      </dl>
    </header>

    <div class="gal-bar">
      <div class="gal-search">
        <input
          v-model="query"
          type="search"
          :aria-label="tr('搜索广场作品')"
          :placeholder="tr('搜索标题、简介或作者')"
        />
      </div>

      <div class="gal-segment" role="tablist" :aria-label="tr('作品范围')">
        <button
          type="button"
          role="tab"
          :aria-selected="scope === 'all'"
          :class="{ active: scope === 'all' }"
          @click="scope = 'all'"
        >
          {{ tr('全部作品') }}
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="scope === 'following'"
          :class="{ active: scope === 'following' }"
          @click="scope = 'following'"
        >
          {{ tr('我的关注') }}
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="scope === 'mine'"
          :class="{ active: scope === 'mine' }"
          @click="scope = 'mine'"
        >
          {{ tr('我的发布') }}
        </button>
      </div>

      <div class="gal-bar-right">
        <button class="btn small ghost" type="button" :disabled="loading" @click="load(true)">
          {{ tr('刷新') }}
        </button>
      </div>
    </div>

    <div class="gal-grid">
      <article
        v-for="w in visible"
        :key="w.id"
        class="gal-card"
        :class="{ dim: w.visibility !== 'public' }"
        tabindex="0"
        role="button"
        :aria-label="tr('查看《{0}》', w.title)"
        @click="openDetail(w)"
        @keydown.enter.prevent="openDetail(w)"
        @keydown.space.prevent="openDetail(w)"
      >
        <div class="gal-thumb">
          <img v-if="posterOf(w)" :src="posterOf(w)" :alt="w.title" loading="lazy" />
          <video v-else-if="w.video" :src="mediaUrl(w.video)" preload="metadata" muted playsinline />
          <span v-else class="gal-thumb-blank" aria-hidden="true">▶</span>

          <span class="gal-play" aria-hidden="true">▶</span>
          <span v-if="w.duration" class="gal-duration">{{ seconds(w.duration) }}</span>
          <span v-if="w.visibility !== 'public'" class="gal-offline">{{ tr('未公开') }}</span>
        </div>

        <div class="gal-card-body">
          <h2 class="gal-card-title" :title="w.title">{{ w.title }}</h2>
          <p v-if="w.description" class="gal-card-desc">{{ w.description }}</p>

          <div class="gal-card-meta">
            <span class="gal-avatar-sm">
              <img v-if="w.ownerAvatar" :src="mediaUrl(w.ownerAvatar)" :alt="w.ownerName" />
              <template v-else>{{ (w.ownerName || '?').slice(0, 1) }}</template>
            </span>
            <span class="gal-author">{{ w.ownerName || tr('匿名创作者') }}</span>
            <button
              v-if="!w.mine"
              type="button"
              class="gal-follow"
              :class="{ on: w.authorFollowed }"
              :aria-pressed="w.authorFollowed"
              :title="w.authorFollowed ? tr('取消关注') : tr('关注这位作者')"
              @click.stop="follow(w)"
            >
              {{ w.authorFollowed ? tr('已关注') : '+ ' + tr('关注') }}
            </button>
            <span class="gal-dot" aria-hidden="true">·</span>
            <span class="gal-when">{{ dayOf(w.createdAt) }}</span>
          </div>

          <div class="gal-card-foot">
            <button
              type="button"
              class="gal-like"
              :class="{ on: w.liked }"
              :aria-pressed="w.liked"
              :disabled="w.visibility !== 'public'"
              @click.stop="like(w)"
            >
              <span aria-hidden="true">{{ w.liked ? '♥' : '♡' }}</span>
              {{ w.likeCount }}
            </button>
            <span class="gal-comments">
              <!-- 内联 SVG 而不是 💬：彩色 emoji 在暗底上会跳出一块脏色，尺寸也不受控 -->
              <svg class="gal-comment-icon" viewBox="0 0 16 16" aria-hidden="true">
                <path
                  d="M2.6 3.2h10.8v7.2H7.4L4.2 13V10.4H2.6z"
                  fill="none"
                  stroke="currentColor"
                  stroke-width="1.2"
                  stroke-linejoin="round"
                />
              </svg>
              {{ w.commentCount }}
            </span>
            <span class="gal-ratio">{{ w.ratio || '16:9' }}</span>
          </div>
        </div>
      </article>

      <div v-if="!loading && !visible.length" class="gal-empty">
        <span class="gal-empty-mark" aria-hidden="true">◇</span>
        <h3>
          {{
            query
              ? tr('没有匹配的作品')
              : scope === 'mine'
                ? tr('你还没有发布过作品')
                : scope === 'following'
                  ? tr('关注的人还没有发布作品')
                  : tr('广场还空着')
          }}
        </h3>
        <p>
          {{
            scope === 'mine'
              ? tr('在「导出作品」面板把成片设为公开，它就会出现在这里。')
              : scope === 'following'
                ? tr('在广场里点作者的「关注」，他们的作品就会汇总到这里。')
                : tr('去项目里合成成片，导出时勾选公开，就能把作品放进广场。')
          }}
        </p>
      </div>

      <div v-if="!loading && visible.length && hasMore" class="gal-more">
        <button class="btn small" type="button" :disabled="loadingMore" @click="load(false)">
          {{ loadingMore ? tr('加载中…') : tr('加载更多') }}
        </button>
      </div>
    </div>
    </template>

    <!-- 详情 + 评论 -->
    <dialog ref="detailDlg" :class="[home ? 'home-screening' : 'gal-dialog', { 'is-closing': detailClosing }]" @cancel.prevent="closeDetail" @close="onDetailClosed">
      <template v-if="home && detail">
        <div class="screening-layout" :inert="detailClosing" @keydown.up.self.prevent="adjacentWork(-1)" @keydown.down.self.prevent="adjacentWork(1)">
          <section class="screening-stage" :aria-label="detail.title">
            <div v-if="detail.cover" class="screening-ambient" aria-hidden="true" :style="{ backgroundImage: `url(${JSON.stringify(posterOf(detail))})` }" />
            <button class="screening-close" type="button" :aria-label="tr('关闭')" @click="closeDetail"><X :size="17" /></button>
            <video v-if="detail.video" :key="detail.id" class="screening-video" :src="mediaUrl(detail.video)" :poster="posterOf(detail)" controls playsinline autoplay preload="metadata" />
            <img v-else-if="detail.canvasNodeCount && detail.cover && !brokenCovers.has(detail.cover)" class="screening-video" :src="posterOf(detail)" :alt="detail.title" @error="brokenCovers.add(detail.cover)" />
            <div v-else-if="detail.canvasNodeCount" class="screening-canvas">
              <Workflow :size="42" aria-hidden="true" />
              <strong>{{ tr('画布') }}</strong>
            </div>
            <span v-else>{{ tr('成片地址缺失') }}</span>
            <div class="screening-navigation">
              <button type="button" :aria-label="tr('上一个作品')" :disabled="detailIndex <= 0" @click="adjacentWork(-1)"><ChevronUp :size="19" /></button>
              <button type="button" :aria-label="tr('下一个作品')" :disabled="detailIndex < 0 || detailIndex >= visible.length - 1" @click="adjacentWork(1)"><ChevronDown :size="19" /></button>
            </div>
          </section>
          <aside class="screening-info">
            <header class="screening-author">
              <span class="gal-avatar-sm"><img v-if="detail.ownerAvatar" :src="mediaUrl(detail.ownerAvatar)" alt="" /><template v-else>{{ (detail.ownerName || '?').slice(0, 1) }}</template></span>
              <strong>{{ detail.ownerName || tr('匿名创作者') }}</strong>
              <button v-if="!detail.mine" type="button" class="screening-follow" :aria-pressed="detail.authorFollowed" @click="follow(detail)">{{ detail.authorFollowed ? tr('已关注') : `＋ ${tr('关注')}` }}</button>
            </header>
            <div ref="screeningScroll" class="screening-scroll">
              <div class="screening-title"><h2>{{ detail.title }}</h2><button type="button" :aria-label="tr('点赞')" :aria-pressed="detail.liked" :disabled="detail.visibility !== 'public'" @click="like(detail)"><Heart :size="15" :fill="detail.liked ? 'currentColor' : 'none'" />{{ detail.likeCount }}</button><span><MessageCircle :size="15" />{{ detail.commentCount }}</span></div>
              <p v-if="detail.canvasNodeCount" class="screening-date">{{ tr('画布') }} · {{ tr('{0} 个节点', detail.canvasNodeCount) }}</p>
              <p v-if="detail.description" class="screening-description">{{ detail.description }}</p>
              <p class="screening-date">{{ dayOf(detail.createdAt) }} <template v-if="detail.ratio"> · {{ detail.ratio }}</template></p>
              <section v-if="(detail.scriptPublished && detail.script) || detail.description" class="screening-script">
                <header><strong>{{ tr(detail.scriptPublished && detail.script ? '剧本描述' : '作品简介') }}</strong><button type="button" :aria-label="tr('复制')" @click="copyDescription"><Copy :size="14" /></button></header>
                <p>{{ detail.scriptPublished && detail.script ? detail.script : detail.description }}</p>
              </section>
              <section class="screening-comments" :aria-label="tr('评论')">
                <h3><MessageCircle :size="15" aria-hidden="true" />{{ tr('评论') }} <small>{{ detail.commentCount }}</small></h3>
                <form v-if="detail.visibility === 'public'" class="screening-comment-form" @submit.prevent="send()">
                  <textarea v-model="draft" rows="2" maxlength="500" :placeholder="tr('说点什么…（最多 500 字）')" :aria-label="tr('评论')" />
                  <div><small>{{ draft.length }} / 500</small><button type="submit" :disabled="sending || !draft.trim()"><Send :size="13" aria-hidden="true" />{{ tr(sending ? '发送中…' : '发表评论') }}</button></div>
                </form>
                <p v-if="loadingComments" class="screening-comment-state" role="status">{{ tr('加载评论…') }}</p>
                <p v-else-if="!comments.length" class="screening-comment-state">{{ tr('还没有评论，来说第一句。') }}</p>
                <ul v-else class="screening-comment-list">
                  <li v-for="comment in comments" :key="comment.id">
                    <span class="screening-comment-avatar" aria-hidden="true">{{ (comment.ownerName || '?').slice(0, 1) }}</span>
                    <div class="screening-comment-body">
                      <header><strong>{{ comment.ownerName || tr('匿名创作者') }}</strong><time :datetime="comment.createdAt">{{ dayOf(comment.createdAt) }}</time></header>
                      <p>{{ comment.content }}</p>
                    </div>
                    <button v-if="comment.mine || detail.mine" type="button" :aria-label="tr('删除评论')" @click="delComment(comment)"><X :size="14" /></button>
                  </li>
                </ul>
              </section>
            </div>
            <footer v-if="canCopyCanvas">
              <button type="button" :disabled="copyingCanvas" @click="copyCanvas"><Copy :size="15" />{{ tr(copyingCanvas ? '复制中…' : '一键复制') }}</button>
            </footer>
            <footer v-else-if="canRemix"><button type="button" @click="remixWork"><Sparkles :size="15" />{{ tr('生成同款') }}</button></footer>
          </aside>
        </div>
      </template>
      <template v-else-if="detail">
        <div class="gal-dialog-head">
          <div>
            <h3>{{ detail.title }}</h3>
            <p class="gal-dialog-byline">
              <span class="gal-avatar-sm">
                <img v-if="detail.ownerAvatar" :src="mediaUrl(detail.ownerAvatar)" :alt="detail.ownerName" />
                <template v-else>{{ (detail.ownerName || '?').slice(0, 1) }}</template>
              </span>
              <span>{{ detail.ownerName || tr('匿名创作者') }}</span>
              <button
                v-if="!detail.mine"
                type="button"
                class="gal-follow"
                :class="{ on: detail.authorFollowed }"
                :aria-pressed="detail.authorFollowed"
                @click="follow(detail)"
              >
                {{ detail.authorFollowed ? tr('已关注') : '+ ' + tr('关注') }}
              </button>
              <span class="gal-dot" aria-hidden="true">·</span>
              <span>{{ dayOf(detail.createdAt) }}</span>
              <span class="gal-dot" aria-hidden="true">·</span>
              <span>{{ detail.ratio || '16:9' }}</span>
              <span v-if="detail.duration"> · {{ seconds(detail.duration) }}</span>
            </p>
          </div>
          <button class="icon-btn" type="button" :aria-label="tr('关闭')" @click="closeDetail">×</button>
        </div>

        <div class="gal-dialog-body">
          <div class="gal-player" :style="{ '--gal-ratio': String(detail.ratio || '16:9').replace(':', ' / ') }">
            <video v-if="detail.video" :src="mediaUrl(detail.video)" controls playsinline preload="metadata" />
            <div v-else-if="detail.canvasNodeCount" class="gal-player-blank">{{ tr('画布') }} · {{ tr('{0} 个节点', detail.canvasNodeCount) }}</div>
            <div v-else class="gal-player-blank">{{ tr('成片地址缺失') }}</div>
          </div>

          <p v-if="detail.description" class="gal-dialog-desc">{{ detail.description }}</p>

          <details v-if="detail.visibility === 'public' && detail.scriptPublished && detail.script" class="gal-script">
            <summary>{{ tr('本集剧本') }}</summary>
            <p class="gal-dialog-desc">{{ detail.script }}</p>
          </details>

          <div class="gal-dialog-actions">
            <button v-if="canCopyCanvas" class="btn primary small" type="button" :disabled="copyingCanvas" @click="copyCanvas">
              {{ tr(copyingCanvas ? '复制中…' : '一键复制') }}
            </button>
            <button
              type="button"
              class="gal-like"
              :class="{ on: detail.liked }"
              :aria-pressed="detail.liked"
              :disabled="detail.visibility !== 'public'"
              @click="like(detail)"
            >
              <span aria-hidden="true">{{ detail.liked ? '♥' : '♡' }}</span>
              {{ detail.likeCount }}
            </button>

            <template v-if="detail.mine">
              <button v-if="!detail.canvasNodeCount || detail.visibility === 'public'" class="btn small" type="button" @click="switchVisibility(detail)">
                {{ detail.visibility === 'public' ? tr('从广场撤下') : tr('公开到广场') }}
              </button>
              <button class="btn small ghost" type="button" @click="drop(detail)">{{ tr('删除') }}</button>
            </template>
            <span v-else-if="detail.visibility !== 'public'" class="gal-hint">
              {{ tr('这条作品未公开，只有作者自己能看到。') }}
            </span>
          </div>

          <section class="gal-comment-box" :aria-label="tr('评论')">
            <h4>{{ tr('评论') }} <small>{{ comments.length }}</small></h4>

            <p v-if="loadingComments" class="gal-hint">{{ tr('加载评论…') }}</p>
            <p v-else-if="!comments.length" class="gal-hint">{{ tr('还没有评论，来说第一句。') }}</p>

            <ul v-else class="gal-comment-list">
              <li v-for="c in comments" :key="c.id">
                <span class="gal-avatar">{{ (c.ownerName || '?').slice(0, 1) }}</span>
                <div>
                  <p class="gal-comment-head">
                    <strong>{{ c.ownerName || tr('匿名创作者') }}</strong>
                    <span>{{ dayOf(c.createdAt) }}</span>
                    <button
                      v-if="c.mine || detail.mine"
                      type="button"
                      class="gal-comment-del"
                      :aria-label="tr('删除评论')"
                      @click="delComment(c)"
                    >
                      ×
                    </button>
                  </p>
                  <p class="gal-comment-text">{{ c.content }}</p>
                </div>
              </li>
            </ul>

            <form
              v-if="detail.visibility === 'public'"
              class="gal-comment-form"
              @submit.prevent="send()"
            >
              <textarea
                v-model="draft"
                rows="3"
                maxlength="500"
                :placeholder="tr('说点什么…（最多 500 字）')"
                :disabled="sending"
              />
              <button class="btn primary small" type="submit" :disabled="sending || !draft.trim()">
                {{ sending ? tr('发送中…') : tr('发表评论') }}
              </button>
            </form>
            <p v-else class="gal-hint">{{ tr('作品未公开，暂不开放评论。') }}</p>
          </section>
        </div>
      </template>
    </dialog>
  </component>
</template>

<style scoped>
.home-screening { position: fixed; inset: 0; width: 100%; height: 100dvh; max-width: none; max-height: none; margin: 0; padding: 0; border: 0; background: #0a0c0c; color: #eee; color-scheme: dark; overflow: hidden; }
.home-screening[open] { animation: screening-fade-in 260ms ease-out both; }
.home-screening::backdrop { background: #000a; }
.home-screening[open]::backdrop { animation: screening-fade-in 260ms ease-out both; }
.home-screening[open] .screening-video { animation: screening-video-in 440ms cubic-bezier(.17,.82,.28,1) both; }
.home-screening[open] .screening-info { animation: screening-info-in 460ms cubic-bezier(.17,.82,.28,1) both; }
.home-screening.is-closing[open], .home-screening.is-closing[open]::backdrop { animation: screening-fade-out 230ms ease-in both; }
@keyframes screening-fade-in { from { opacity: 0; } to { opacity: 1; } }
@keyframes screening-fade-out { from { opacity: 1; } to { opacity: 0; } }
@keyframes screening-video-in { from { opacity: 0; transform: translateY(24px) scale(.91); } to { opacity: 1; transform: none; } }
@keyframes screening-info-in { from { opacity: 0; transform: translateX(54px); } to { opacity: 1; transform: none; } }
.screening-layout { display: grid; grid-template-columns: minmax(0, 1fr) clamp(320px, 22vw, 430px); height: 100%; }
.screening-stage { position: relative; isolation: isolate; display: grid; place-items: center; min-height: 0; overflow: hidden; padding: 52px 6% 42px; background: linear-gradient(#061818, #080909 45%); }
.screening-ambient { position: absolute; z-index: -1; inset: -35px; background-position: center; background-size: cover; filter: blur(55px) brightness(.24); opacity: .65; }
.screening-video { display: block; width: 100%; max-height: calc(100dvh - 94px); object-fit: contain; border-radius: 14px; background: #000; }
.screening-canvas { display: grid; place-items: center; gap: 12px; text-align: center; }
.screening-stage button, .screening-info button { border: 0; color: inherit; background: transparent; cursor: pointer; }
.screening-stage button:disabled, .screening-info button:disabled { opacity: .35; cursor: default; }
.screening-stage .screening-close { position: absolute; z-index: 2; right: 14px; top: 20px; width: 34px; height: 34px; display: grid; place-items: center; border-radius: 50%; background: #ffffff20; }
.screening-navigation { position: absolute; right: 11px; top: 50%; transform: translateY(-50%); display: grid; gap: 13px; }
.screening-navigation button { width: 34px; height: 34px; display: grid; place-items: center; border-radius: 50%; }
.screening-navigation button:hover:not(:disabled) { background: #fff2; }
.screening-info { display: grid; grid-template-rows: auto minmax(0, 1fr) auto; min-height: 0; border-left: 1px solid #ffffff13; background: #090b0b; font-size: 13px; }
.screening-author { display: flex; align-items: center; gap: 9px; padding: 21px 22px 15px; margin-inline: 1px; border-bottom: 1px solid #ffffff14; background: #071515; }
.screening-author .gal-avatar-sm { width: 29px; height: 29px; }
.screening-info .screening-follow { margin-left: auto; padding: 5px 12px; background: #f6f6f6; color: #111; border-radius: 30px; }
.screening-scroll { overflow: auto; overscroll-behavior: contain; padding: 13px 22px 9px; scrollbar-width: thin; }
.screening-title { display: flex; align-items: flex-start; gap: 10px; }
.screening-title h2 { flex: 1; min-width: 0; font-size: 14px; margin: 0; overflow-wrap: anywhere; }
.screening-title button, .screening-title span { display: flex; align-items: center; gap: 3px; padding: 0; }
.screening-title button[aria-pressed='true'] { color: #fa7187; }
.screening-description, .screening-script p { white-space: pre-wrap; overflow-wrap: anywhere; color: #bcbcbc; line-height: 1.75; }
.screening-date { color: #898989; font-size: 11px; }
.screening-script, .screening-comments { margin-top: 15px; padding: 12px 14px; background: #141515; border-radius: 12px; }
.screening-script header { display: flex; justify-content: space-between; }
.screening-comments h3 { display: flex; align-items: center; gap: 6px; margin: 0 0 12px; font-size: 13px; }
.screening-comments h3 small, .screening-comment-form small, .screening-comment-body time { color: #aaa; font-size: 11px; font-weight: 400; }
.screening-comment-form { display: grid; gap: 6px; }
.screening-comment-form textarea { box-sizing: border-box; width: 100%; min-height: 52px; padding: 8px; resize: vertical; border: 1px solid #fff2; border-radius: 8px; color: inherit; background: #090b0b; font: inherit; }
.screening-comment-form > div { display: flex; align-items: center; justify-content: space-between; gap: 6px; }
.screening-info .screening-comment-form button { display: inline-flex; align-items: center; gap: 5px; border-radius: 20px; background: #f3f3f3; color: #151515; padding: 5px 10px; }
.screening-comment-list { margin: 12px 0 0; padding: 0; list-style: none; }
.screening-comment-list li { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; align-items: start; gap: 8px; padding: 10px 0; border-top: 1px solid #ffffff14; }
.screening-comment-avatar { display: grid; width: 28px; height: 28px; place-items: center; border-radius: 50%; background: #333a3a; }
.screening-comment-body header { display: flex; align-items: baseline; flex-wrap: wrap; gap: 4px 8px; }
.screening-comment-body p { margin: 4px 0 0; line-height: 1.55; color: #ccc; white-space: pre-wrap; overflow-wrap: anywhere; }
.screening-comment-state { padding: 10px 0 1px; text-align: center; color: #aaa; }
.screening-info footer { padding: 10px 22px 16px; }
.screening-info footer button { display: flex; align-items: center; justify-content: center; gap: 6px; width: 100%; padding: 10px; border-radius: 24px; background: #292a2a; }
.screening-info footer button:hover:not(:disabled) { background: #393b3b; }
@media (max-width: 760px) { .screening-layout { grid-template-columns: minmax(0, 1fr); grid-template-rows: minmax(0, 44vh) minmax(0, 1fr); } .screening-stage { padding: 34px 40px 5px 12px; } .screening-video { max-height: 100%; } .screening-stage .screening-close { right: 5px; top: 4px; } .screening-navigation { right: 3px; gap: 1px; } .screening-author { padding: 10px 14px; } .screening-scroll { padding-inline: 14px; } }
@media (prefers-reduced-motion: reduce) { .home-screening[open], .home-screening[open]::backdrop, .home-screening[open] :is(.screening-video, .screening-info) { animation: none; } }
.home-works { position: relative; z-index: 1; width: calc(100% - 2 * clamp(14px, 3.4vw, 64px)); margin: 32px auto 0; color: var(--text, #eef0f5); }
.home-works-head { display: flex; align-items: center; flex-wrap: wrap; gap: 10px; }
.home-works-head h2 { margin: 0 auto 0 0; font-size: 18px; font-weight: 700; }
.home-works-search { display: flex; align-items: center; gap: 7px; width: min(240px, 100%); padding: 5px 11px; border: 1px solid var(--border, #ffffff26); border-radius: 100px; }
.home-works-search input { width: 100%; min-width: 0; height: 22px; padding: 0; border: 0; background: transparent; color: inherit; font: inherit; font-size: 12px; }
.home-works-search svg { flex: none; }
.home-work-filters { display: flex; gap: 15px; margin: 14px 0; }
.home-work-filters button { border: 0; padding: 4px 1px; background: transparent; color: inherit; opacity: .65; cursor: pointer; }
.home-work-filters button[aria-pressed='true'] { opacity: 1; font-weight: 700; }
.home-works-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 22px 16px; }
.home-work-card { min-width: 0; padding: 0; border: 0; background: transparent; color: inherit; text-align: left; cursor: pointer; }
.home-work-cover { position: relative; overflow: hidden; aspect-ratio: 16 / 9; border: 1px solid var(--border, #ffffff26); border-radius: 9px; background: #252732; }
.home-work-cover :is(img, video) { display: block; width: 100%; height: 100%; object-fit: cover; }
.home-work-canvas { position: absolute; inset: 0; display: grid; place-items: center; color: inherit; }
.home-work-hover-video { position: absolute; inset: 0; opacity: 0; pointer-events: none; transition: opacity 160ms ease; }
.home-work-hover-video.is-playing { opacity: 1; }
.home-work-mode { position: absolute; top: 7px; right: 7px; padding: 3px 7px; border-radius: 5px; background: #000b; color: #fff; font-size: 11px; line-height: 1.2; }
.home-work-play { position: absolute; inset: 0; display: grid; place-items: center; color: white; opacity: 0; background: #0003; transition: opacity 140ms ease; }
.home-work-cover:not(:has(img, video)) .home-work-play, .home-work-card:is(:hover, :focus-visible) .home-work-play { opacity: 1; }
.home-work-duration { position: absolute; right: 7px; bottom: 7px; padding: 2px 5px; border-radius: 4px; background: #0009; color: white; font-size: 11px; }
.home-work-card h3 { margin: 9px 0 5px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: 13px; }
.home-work-meta { display: flex; align-items: center; gap: 6px; font-size: 11px; }
.home-work-author { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; opacity: .75; }
.home-work-count { display: inline-flex; align-items: center; gap: 3px; }
.home-works-state { display: flex; align-items: center; justify-content: center; gap: 8px; margin: 24px 0; font-size: 13px; }
.home-works-bottom { min-height: 22px; }
@media (max-width: 1050px) { .home-works-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); } }
@media (max-width: 720px) { .home-works-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px 10px; } .home-works-search { order: 2; width: 100%; } }
.gal-script { margin-top: 14px; }
.gal-script summary { cursor: pointer; }
.gal-script p {
  max-height: 16rem;
  overflow: auto;
  overflow-wrap: anywhere;
}
</style>
