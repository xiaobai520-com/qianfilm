<script setup lang="ts">
/**
 * 回收站：被「重新识别」替换掉的镜头 / 分段 / 视频 / 分镜图。
 *
 * 条目由后端 worker 自动产生（用户在分镜里点「重新识别」时，旧内容先存一份再被替换），
 * 这里只负责查看 / 恢复 / 彻底删除。保留 60 天，到期后端定时任务按行删掉；
 * 前端显示的「还剩 N 天」用后端下发的 daysLeft，不在浏览器里重算 ——
 * 用户时区和服务器时区不一致时，自己算会出现「刚放进去就显示剩 59 天」。
 */
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { toast } from '@/composables/toast'
import { confirmDialog } from '@/composables/confirm'
import {
  clearRecycle,
  deleteRecycle,
  listRecycle,
  restoreRecycle,
  type RecycleItem,
  type RecycleKind,
} from '@/api/recycle'
import { t as tr } from '@/i18n'

const router = useRouter()

const items = ref<RecycleItem[]>([])
const total = ref(0)
const retentionDays = ref(60)
const loading = ref(false)
const busyId = ref('')

const kindFilter = ref<'all' | RecycleKind>('all')
const query = ref('')

const KIND_LABEL: Record<RecycleKind, string> = {
  segment: '分段',
  shot: '镜头',
  video: '视频',
  image: '分镜图',
}
/** 用几何符号而不是 emoji：emoji 在 Windows 上会被渲染成彩色字体，和冷蓝配色打架。 */
const KIND_ICON: Record<RecycleKind, string> = {
  segment: '▤',
  shot: '◫',
  video: '▶',
  image: '▧',
}

const visible = computed(() => {
  const q = query.value.trim().toLowerCase()
  return items.value.filter(
    (it) =>
      (kindFilter.value === 'all' || it.kind === kindFilter.value) &&
      (!q || `${it.projectTitle} ${it.episodeTitle} ${it.label}`.toLowerCase().includes(q)),
  )
})

const counts = computed(() => {
  const c = { segment: 0, shot: 0, video: 0, image: 0 }
  for (const it of items.value) {
    if (it.kind in c) c[it.kind]++
  }
  return c
})

async function load() {
  loading.value = true
  try {
    const data = await listRecycle()
    items.value = data.items || []
    total.value = data.total || items.value.length
    if (data.retentionDays) retentionDays.value = data.retentionDays
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('加载回收站失败'), true)
  } finally {
    loading.value = false
  }
}

/** 2026-11-24 15:33；后端给的是 UTC ISO，转成本地时间显示。 */
function fmtDate(iso: string) {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
}

async function restore(it: RecycleItem) {
  if (busyId.value) return
  busyId.value = it.id
  try {
    const res = await restoreRecycle([it.id])
    if (res.restored > 0) {
      toast(tr('已恢复到原分集'))
    } else {
      toast(tr('没有可恢复的内容：原镜头可能已被删除'), true)
    }
    await load()
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('恢复失败'), true)
  } finally {
    busyId.value = ''
  }
}

async function remove(it: RecycleItem) {
  if (
    !(await confirmDialog(
      tr('彻底删除后不可恢复，这条内容（含原视频引用）会立即清除。确定删除吗？'),
      { danger: true, confirmText: tr('彻底删除') },
    ))
  )
    return
  try {
    await deleteRecycle(it.id)
    toast(tr('已彻底删除'))
    await load()
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('删除失败'), true)
  }
}

async function clearAll() {
  if (!items.value.length) return
  if (
    !(await confirmDialog(
      tr('清空回收站会彻底删除全部 {0} 条内容，且不可恢复。确定清空吗？', total.value),
      { danger: true, confirmText: tr('清空回收站') },
    ))
  )
    return
  try {
    const res = await clearRecycle()
    toast(tr('已清空 {0} 条', res.deleted ?? 0))
    await load()
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('清空失败'), true)
  }
}

function openProject(it: RecycleItem) {
  // stage 3 = 镜头工作台（stageNames 的下标），直接落到能恢复的位置。
  router.push(`/project/${it.projectId}/3`)
}

onMounted(load)
</script>

<template>
  <main class="page rc-page">
    <header class="rc-hero">
      <div class="rc-hero-text">
        <h1>{{ tr('回收站') }}</h1>
        <p>
          {{
            tr(
              '被「重新识别」替换掉的镜头、分段、视频和分镜图会先保存在这里，{0} 天后自动清除。恢复会把原内容原样放回分集。',
              retentionDays,
            )
          }}
        </p>
      </div>
      <dl class="rc-stats">
        <div>
          <dt>{{ tr('全部') }}</dt>
          <dd>{{ total }}</dd>
        </div>
        <div>
          <dt>{{ tr('分段') }}</dt>
          <dd>{{ counts.segment }}</dd>
        </div>
        <div>
          <dt>{{ tr('视频') }}</dt>
          <dd>{{ counts.video }}</dd>
        </div>
        <div>
          <dt>{{ tr('保留期') }}</dt>
          <dd>{{ retentionDays }}<small>{{ tr('天') }}</small></dd>
        </div>
      </dl>
    </header>

    <div class="rc-bar">
      <div class="rc-segment" role="tablist" :aria-label="tr('条目类型')">
        <button
          type="button"
          role="tab"
          :aria-selected="kindFilter === 'all'"
          :class="{ active: kindFilter === 'all' }"
          @click="kindFilter = 'all'"
        >
          {{ tr('全部') }}
        </button>
        <button
          v-for="k in (['segment', 'shot', 'video', 'image'] as RecycleKind[])"
          :key="k"
          type="button"
          role="tab"
          :aria-selected="kindFilter === k"
          :class="{ active: kindFilter === k }"
          @click="kindFilter = k"
        >
          {{ tr(KIND_LABEL[k]) }}
        </button>
      </div>

      <div class="rc-search">
        <input
          v-model="query"
          type="search"
          :aria-label="tr('搜索回收站')"
          :placeholder="tr('搜索项目、分集或分段名')"
        />
      </div>

      <div class="rc-bar-right">
        <button class="btn small ghost" type="button" :disabled="loading" @click="load">
          {{ tr('刷新') }}
        </button>
        <button class="btn small ghost danger" type="button" :disabled="!total" @click="clearAll">
          {{ tr('清空回收站') }}
        </button>
      </div>
    </div>

    <div v-if="loading && !items.length" class="rc-empty">
      <span class="rc-empty-mark" aria-hidden="true">◇</span>
      <h3>{{ tr('正在加载…') }}</h3>
    </div>

    <div v-else-if="!visible.length" class="rc-empty">
      <span class="rc-empty-mark" aria-hidden="true">◇</span>
      <h3>{{ items.length ? tr('没有匹配的条目') : tr('回收站是空的') }}</h3>
      <p>
        {{
          items.length
            ? tr('换个类型或关键词试试。')
            : tr('在镜头工作台里点「重新识别」，被替换掉的旧内容会自动进这里，60 天内都能恢复。')
        }}
      </p>
    </div>

    <div v-else class="rc-grid">
      <article v-for="it in visible" :key="it.id" class="rc-card" :class="`kind-${it.kind}`">
        <header class="rc-card-head">
          <span class="rc-badge" :class="`kind-${it.kind}`">
            <span class="rc-badge-icon" aria-hidden="true">{{ KIND_ICON[it.kind] }}</span>
            {{ tr(KIND_LABEL[it.kind]) }}
          </span>
          <span class="rc-card-days" :class="{ soon: it.daysLeft <= 7 }">
            {{ it.daysLeft <= 0 ? tr('即将清除') : tr('还剩 {0} 天', it.daysLeft) }}
          </span>
        </header>

        <h2 class="rc-card-label">{{ it.label }}</h2>
        <p class="rc-card-where">
          <button type="button" class="rc-link" @click="openProject(it)">{{ it.projectTitle || tr('未命名项目') }}</button>
          <span aria-hidden="true">·</span>
          <span>{{ it.episodeTitle || tr('未命名分集') }}</span>
        </p>

        <dl class="rc-card-meta">
          <div>
            <dt>{{ tr('来源') }}</dt>
            <dd>{{ tr('重新识别') }}</dd>
          </div>
          <div v-if="it.size > 1">
            <dt>{{ tr('镜头数') }}</dt>
            <dd>{{ it.size }}</dd>
          </div>
          <div>
            <dt>{{ tr('移入时间') }}</dt>
            <dd>{{ fmtDate(it.createdAt) }}</dd>
          </div>
        </dl>

        <footer class="rc-card-actions">
          <button
            class="btn primary small"
            type="button"
            :disabled="busyId === it.id"
            @click="restore(it)"
          >
            {{ busyId === it.id ? tr('恢复中…') : tr('恢复') }}
          </button>
          <button class="btn small" type="button" @click="openProject(it)">{{ tr('打开项目') }}</button>
          <button class="btn small ghost danger" type="button" @click="remove(it)">{{ tr('彻底删除') }}</button>
        </footer>
      </article>
    </div>
  </main>
</template>
