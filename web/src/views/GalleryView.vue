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
import { computed, nextTick, onMounted, ref, watch, type Ref } from 'vue'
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

const works = ref<GalleryWork[]>([])
const total = ref(0)
const loading = ref(false)
const loadingMore = ref(false)
const scope = ref<'all' | 'mine' | 'following'>('all')
const query = ref('')

const PAGE = 24

const visible = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return works.value
  return works.value.filter((w) =>
    `${w.title} ${w.description} ${w.ownerName}`.toLowerCase().includes(q),
  )
})

/** 概览数字：只统计已加载的部分，和列表口径一致，避免「写了 128 只看到 24 张」 */
const publicCount = computed(() => works.value.filter((w) => w.visibility === 'public').length)
const mineCount = computed(() => works.value.filter((w) => w.mine).length)

async function load(reset = true) {
  if (reset) {
    loading.value = true
    works.value = []
  } else {
    loadingMore.value = true
  }
  try {
    const page = reset ? 1 : Math.floor(works.value.length / PAGE) + 1
    const data = await listGallery({ scope: scope.value, page, limit: PAGE })
    works.value = reset ? data.items : [...works.value, ...data.items]
    total.value = data.total
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('加载广场失败'), true)
  } finally {
    loading.value = false
    loadingMore.value = false
  }
}

watch(scope, () => void load())

onMounted(() => void load())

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

/* ---------------------------------------------------------------- 详情弹窗 */

const detailOpen = ref(false)
const detailDlg = ref<HTMLDialogElement | null>(null)
const detail = ref<GalleryWork | null>(null)
const comments = ref<GalleryComment[]>([])
const loadingComments = ref(false)
const draft = ref('')
const sending = ref(false)
let detailRequest = 0

function bindModal(open: Ref<boolean>, el: Ref<HTMLDialogElement | null>) {
  watch(open, async (isOpen) => {
    await nextTick()
    const d = el.value
    if (!d) return
    if (isOpen && !d.open) d.showModal()
    else if (!isOpen && d.open) d.close()
  })
}
bindModal(detailOpen, detailDlg)

async function openDetail(w: GalleryWork) {
  const request = ++detailRequest
  detail.value = { ...w, script: undefined, scriptPublished: undefined }
  comments.value = []
  draft.value = ''
  detailOpen.value = true
  loadingComments.value = true
  void getWork(w.id).then((work) => {
    if (request !== detailRequest || !detailOpen.value || detail.value?.id !== w.id) return
    if (detail.value.scriptPublished !== undefined) return
    detail.value = { ...detail.value, visibility: work.visibility, script: work.script, scriptPublished: work.scriptPublished === true }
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
  detailOpen.value = false
}

/** 本地回写：列表里那张卡和弹窗里的计数要同时变，别等刷新 */
function patch(work: GalleryWork) {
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
  if (!w || !text) return
  sending.value = true
  try {
    const c = await addComment(w.id, text)
    comments.value = [...comments.value, c]
    draft.value = ''
    patch({ ...w, commentCount: w.commentCount + 1 })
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
  <main class="page gal-page">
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

      <div v-if="!loading && visible.length && works.length < total" class="gal-more">
        <button class="btn small" type="button" :disabled="loadingMore" @click="load(false)">
          {{ loadingMore ? tr('加载中…') : tr('加载更多') }}
        </button>
      </div>
    </div>

    <!-- 详情 + 评论 -->
    <dialog ref="detailDlg" class="gal-dialog" @close="detailOpen = false">
      <template v-if="detail">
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
            <div v-else class="gal-player-blank">{{ tr('成片地址缺失') }}</div>
          </div>

          <p v-if="detail.description" class="gal-dialog-desc">{{ detail.description }}</p>

          <details v-if="detail.visibility === 'public' && detail.scriptPublished && detail.script" class="gal-script">
            <summary>{{ tr('本集剧本') }}</summary>
            <p class="gal-dialog-desc">{{ detail.script }}</p>
          </details>

          <div class="gal-dialog-actions">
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
              <button class="btn small" type="button" @click="switchVisibility(detail)">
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
  </main>
</template>

<style scoped>
.gal-script { margin-top: 14px; }
.gal-script summary { cursor: pointer; }
.gal-script p {
  max-height: 16rem;
  overflow: auto;
  overflow-wrap: anywhere;
}
</style>
