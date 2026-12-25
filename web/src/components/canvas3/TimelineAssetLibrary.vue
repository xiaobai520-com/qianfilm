<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { AudioLines, Captions, ChevronDown, Ellipsis, Film, FolderOpen, GripVertical, Image, LayoutGrid, List, Plus, Search, Upload } from 'lucide-vue-next'
import { listGallery } from '@/api/gallery'
import { listLibraryAssets } from '@/api/workspace'
import type { TimelineSubtitle } from '@/canvas3/adapter'
import type { TimelineAsset } from '@/canvas3/timelineWorkspace'
import { mediaFallback, mediaUrl } from '@/utils/media'

const props = defineProps<{
  requestedKind?: 'video' | 'audio'
  assets: TimelineAsset[]
  subtitles: TimelineSubtitle[]
  locked: boolean
  canRecognize: boolean
}>()
const emit = defineEmits<{
  add: [item: TimelineAsset]
  upload: [kind: 'video' | 'audio']
  dragAsset: [item?: TimelineAsset]
  addSubtitle: []
  recognize: []
  selectSubtitle: [index: number]
  downloadSubtitles: []
}>()

const tabs = [{ id: 'assets', label: '资产库' }, { id: 'subtitles', label: '字幕' }, { id: 'music', label: '音乐库' }] as const
const tab = ref<(typeof tabs)[number]['id']>('assets')
const scope = ref<'project' | 'library'>('project')
const category = ref('')
const tag = ref('')
const query = ref('')
const grid = ref(false)
const grouped = ref(true)
const library = ref<TimelineAsset[]>([])
const offset = ref(0)
const galleryHasMore = ref(true)
const libraryHasMore = ref(true)
const loading = ref(false)
const loadError = ref('')
const pageSize = 48

const entries = computed(() => {
  const candidates = tab.value === 'music'
    ? [...props.assets, ...library.value].filter((item) => item.kind === 'audio')
    : scope.value === 'project' ? props.assets : library.value
  const seen = new Set<string>()
  return candidates.filter((item) => {
    if (seen.has(item.url)) return false
    seen.add(item.url)
    return true
  })
})
const tags = computed(() => [...new Set(entries.value.flatMap((item) => item.tags || []))])
const visible = computed(() => entries.value.filter((item) =>
  (!category.value || tab.value === 'music' || item.kind === category.value) &&
  (!tag.value || tab.value === 'music' || item.tags?.includes(tag.value)) &&
  item.label.toLowerCase().includes(query.value.trim().toLowerCase())))
const filteredSubtitles = computed(() => props.subtitles.map((cue, index) => ({ cue, index }))
  .filter(({ cue }) => cue.text.toLowerCase().includes(query.value.trim().toLowerCase())))
const usesLibrary = computed(() => tab.value === 'music' || (tab.value === 'assets' && scope.value === 'library'))

async function loadMore() {
  if (loading.value || (!libraryHasMore.value && !galleryHasMore.value)) return
  loading.value = true
  loadError.value = ''
  const results = await Promise.allSettled([
    libraryHasMore.value ? listLibraryAssets({ offset: offset.value, limit: pageSize }) : [],
    galleryHasMore.value ? listGallery({ scope: 'mine', page: offset.value / pageSize + 1, limit: pageSize }) : null,
  ])
  loading.value = false
  if (results.some((result) => result.status === 'rejected')) {
    loadError.value = '素材加载失败'
    return
  }
  const assets = results[0].status === 'fulfilled' ? results[0].value : []
  const works = results[1].status === 'fulfilled' ? results[1].value : null
  for (const { asset } of assets) {
    if (asset.archived) continue
    const details = { tags: asset.traits }
    if (asset.image) library.value.push({ ...details, id: `${asset.id}:image`, kind: 'image', label: asset.name, url: asset.image })
    if (asset.audio) library.value.push({ ...details, id: `${asset.id}:audio`, kind: 'audio', label: asset.audioName || asset.name, url: asset.audio })
  }
  for (const work of works?.items || []) {
    if (work.mine && work.video) library.value.push({ id: work.id, kind: 'video', label: work.title, url: work.video, thumbnail: work.cover, duration: work.duration })
  }
  offset.value += pageSize
  libraryHasMore.value = assets.length === pageSize
  galleryHasMore.value = !!works && offset.value < works.total
}

watch(usesLibrary, (show) => { if (show && !offset.value) void loadMore() })
watch(tab, () => { query.value = ''; category.value = ''; tag.value = '' })
watch(scope, () => { category.value = ''; tag.value = '' })
watch(() => props.requestedKind, async (kind) => {
  if (!kind) return
  tab.value = 'assets'
  await nextTick()
  category.value = kind
})

function durationLabel(seconds: number) {
  const value = Math.floor(seconds)
  return `${Math.floor(value / 60)}:${String(value % 60).padStart(2, '0')}`
}

function dragStart(event: DragEvent, item: TimelineAsset) {
  if (props.locked || item.kind === 'image' || !event.dataTransfer) { event.preventDefault(); return }
  event.dataTransfer.setData('application/x-qianfilm-timeline-asset', item.id)
  event.dataTransfer.effectAllowed = 'copy'
  emit('dragAsset', item)
}
</script>

<template>
  <section class="library" aria-label="资产库">
    <nav class="library-tabs" role="tablist" aria-label="素材类型">
      <button v-for="item in tabs" :key="item.id" type="button" role="tab" :aria-selected="tab === item.id"
        @click="tab = item.id">{{ item.label }}</button>
    </nav>
    <div class="library-tools">
      <label class="library-search"><Search /><input v-model="query" type="search" :aria-label="tab === 'subtitles' ? '搜索字幕' : '搜索素材'" :placeholder="tab === 'subtitles' ? '搜索字幕' : '搜索素材'" /></label>
      <details v-if="tab === 'assets'" class="workspace-menu">
        <summary aria-label="创建" title="创建"><Plus /></summary>
        <div class="workspace-menu-pop">
          <button type="button" :disabled="locked" @click="emit('upload', 'video')"><Upload />上传视频</button>
          <button type="button" :disabled="locked" @click="emit('upload', 'audio')"><Upload />上传音频</button>
        </div>
      </details>
      <button v-else-if="tab === 'music'" type="button" aria-label="上传音频" title="上传音频" :disabled="locked" @click="emit('upload', 'audio')"><Plus /></button>
      <button v-else type="button" aria-label="添加字幕" title="添加字幕" :disabled="locked" @click="emit('addSubtitle')"><Plus /></button>
    </div>
    <div v-if="tab === 'assets'" class="library-filters">
      <label><select v-model="scope" aria-label="资产库范围"><option value="project">全集</option><option value="library">我的资产</option></select><ChevronDown /></label>
      <label><select v-model="category" aria-label="资产分类"><option value="">全部</option><option value="video">视频</option><option value="image">图片</option><option value="audio">音频</option></select><ChevronDown /></label>
      <label><select v-model="tag" aria-label="标签"><option value="">标签</option><option v-for="item in tags" :key="item" :value="item">{{ item }}</option></select><ChevronDown /></label>
      <div class="library-display" aria-label="切换资产库视图">
        <button type="button" title="列表视图" aria-label="列表视图" :aria-pressed="!grid" @click="grid = false"><List /></button>
        <button type="button" title="宫格视图" aria-label="宫格视图" :aria-pressed="grid" @click="grid = true"><LayoutGrid /></button>
      </div>
    </div>
    <div v-if="tab === 'subtitles'" class="library-content" role="tabpanel" aria-label="字幕">
      <div class="library-subtitle-actions">
        <button type="button" :disabled="!canRecognize" @click="emit('recognize')"><Captions />智能识别字幕</button>
        <button v-if="subtitles.length" type="button" @click="emit('downloadSubtitles')">下载 SRT</button>
      </div>
      <button v-for="{ cue, index } in filteredSubtitles" :key="index" type="button" class="library-cue" @click="emit('selectSubtitle', index)">{{ durationLabel(cue.start) }} <span>{{ cue.text }}</span></button>
      <p v-if="!filteredSubtitles.length" class="library-empty">{{ query ? '没有匹配的字幕' : '添加字幕，或从时间线识别字幕' }}</p>
    </div>
    <div v-else class="library-content" role="tabpanel" :aria-label="tab === 'music' ? '音乐库' : '资产库'">
      <button type="button" class="library-group" :aria-expanded="grouped" @click="grouped = !grouped">
        <ChevronDown :class="{ collapsed: !grouped }" /><FolderOpen />{{ tab === 'music' ? '可用音频' : scope === 'project' ? '全剧资产' : '我的资产' }}
      </button>
      <div v-if="grouped" class="library-list" :class="{ 'library-grid': grid && tab === 'assets' }" role="list">
        <article v-for="item in visible" :key="item.id" class="library-row" role="listitem">
          <button type="button" class="library-item" :title="item.label" :aria-label="item.kind === 'image' ? item.label : `将${item.label}添加到时间线`"
            :aria-disabled="locked || item.kind === 'image'" :draggable="!locked && item.kind !== 'image'"
            @dragstart="dragStart($event, item)" @dragend="emit('dragAsset')" @click="!locked && item.kind !== 'image' && emit('add', item)">
            <GripVertical class="library-grip" aria-hidden="true" />
            <span class="library-thumb">
              <img v-if="item.thumbnail || item.kind === 'image'" :src="mediaFallback(mediaUrl(item.thumbnail || item.url))" alt="" loading="lazy" draggable="false" />
              <Film v-else-if="item.kind === 'video'" /><AudioLines v-else-if="item.kind === 'audio'" /><Image v-else />
              <small v-if="item.duration">{{ durationLabel(item.duration) }}</small>
            </span>
            <span class="library-name">{{ item.label }}</span><small v-if="item.added" class="library-added">已添加</small>
          </button>
          <details v-if="item.kind !== 'image'" class="workspace-menu library-row-menu">
            <summary :aria-label="`${item.label}：更多`"><Ellipsis /></summary>
            <div class="workspace-menu-pop"><button type="button" :disabled="locked" @click="emit('add', item)"><Plus />添加到时间线</button></div>
          </details>
        </article>
      </div>
      <p v-if="loading" class="library-empty" role="status">正在加载素材…</p>
      <p v-else-if="loadError" class="library-empty" role="alert">{{ loadError }}</p>
      <p v-else-if="grouped && !visible.length" class="library-empty">{{ query ? '没有匹配的素材' : '暂无可用素材' }}</p>
      <button v-if="usesLibrary && (libraryHasMore || galleryHasMore) && !loading" type="button" class="library-more" @click="loadMore">{{ loadError ? '重新加载素材' : '加载更多' }}</button>
    </div>
  </section>
</template>

<style scoped>
.library { display: flex; flex-direction: column; height: 100%; min-height: 0; min-width: 0; padding-top: 16px; }
.library button, .library summary { display: inline-flex; align-items: center; justify-content: center; gap: 5px; color: inherit; font: inherit; background: transparent; border: 0; border-radius: 7px; cursor: pointer; }
.library button:enabled:hover, .library summary:hover { background: #2b2b2b; }
.library button:disabled { color: #666; cursor: default; }
.library svg { width: 14px; height: 14px; flex: none; }
.library-tabs { display: flex; align-items: center; gap: 4px; margin: 0 11px 15px; }
.library-tabs button { padding: 0 16px; height: 36px; }
.library-tabs button[aria-selected=true] { background: #282828; }
.library-tools { display: flex; align-items: center; gap: 9px; margin: 0 15px 11px; }
.library-tools > button, .library-tools summary { width: 32px; height: 32px; }
.library-search { flex: 1; min-width: 0; display: flex; align-items: center; gap: 7px; height: 32px; padding: 0 10px; border: 1px solid #2b2b2b; border-radius: 8px; color: #818181; }
.library-search input { width: 100%; border: 0; background: transparent; color: #eee; outline: none; font: inherit; }
.library-search:focus-within { border-color: #686868; }
.library-filters { display: flex; align-items: center; margin: 0 15px 12px; height: 28px; }
.library-filters label { display: flex; align-items: center; position: relative; min-width: 0; }
.library-filters label + label { border-left: 1px solid #2b2b2b; margin-left: 2px; }
.library-filters select { appearance: none; border: 0; border-radius: 5px; max-width: 80px; padding: 3px 17px 3px 7px; color: inherit; background: #1b1b1b; font: inherit; cursor: pointer; }
.library-filters label svg { position: absolute; right: 5px; width: 9px; pointer-events: none; color: #8c8c8c; }
.library-display { margin-left: auto; display: flex; padding: 2px; border: 1px solid #272727; border-radius: 8px; }
.library-display button { width: 32px; height: 21px; color: #a5a5a5; }
.library-display button[aria-pressed=true] { background: #292929; color: #eee; }
.library-content { overflow: auto; flex: 1; min-height: 0; padding: 11px 12px 10px; scrollbar-width: thin; scrollbar-color: #373737 transparent; }
.library button.library-group { height: 28px; padding-inline: 8px; }
.library-group svg { color: #666; }
.library-group svg:first-child { width: 9px; margin-left: -4px; }
.library-group .collapsed { rotate: -90deg; }
.library-row { position: relative; min-width: 0; display: flex; align-items: center; }
.library button.library-item { width: 100%; justify-content: flex-start; height: 44px; min-width: 0; padding: 4px 8px; gap: 9px; text-align: left; }
.library-item[draggable=true] { cursor: grab; }
.library-grip { position: absolute; left: -7px; color: #797979; opacity: 0; }
.library-row:hover .library-grip { opacity: 1; }
.library-thumb { position: relative; flex: 0 0 32px; height: 32px; display: grid; place-items: center; border-radius: 7px; background: #282828; overflow: hidden; }
.library-thumb img { position: absolute; inset: 0; width: 100%; height: 100%; object-fit: cover; }
.library-thumb small { position: absolute; bottom: 1px; left: 3px; color: #fff; font-size: 9px; text-shadow: 0 1px 3px #000; }
.library-name, .library-cue span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.library-added { white-space: nowrap; font-size: 11px; color: #ddd; background: #303030; border-radius: 9px; padding: 2px 6px; }
.library-row-menu { flex: 0 0 auto; opacity: 0; }
.library-row:hover .library-row-menu, .library-row-menu:focus-within { opacity: 1; }
.library-row-menu summary { width: 26px; height: 26px; }
.library-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 6px; }
.library-grid .library-item { height: auto; align-items: stretch; flex-direction: column; gap: 3px; }
.library-grid .library-thumb { height: auto; flex: none; aspect-ratio: 1; }
.library-grid .library-grip, .library-grid .library-row-menu { display: none; }
.library-grid .library-added { position: absolute; top: 6px; right: 8px; }
.library-empty { margin: 12px 8px; color: #989898; }
.library-subtitle-actions { display: flex; gap: 6px; flex-wrap: wrap; }
.library-subtitle-actions button, .library-more { padding: 5px 8px; }
.library button.library-cue { display: flex; justify-content: flex-start; gap: 9px; width: 100%; padding: 10px 8px; }
.library-cue span { text-align: left; }
.workspace-menu { position: relative; }
.workspace-menu summary { list-style: none; }
.workspace-menu-pop { position: absolute; top: 100%; right: 0; z-index: 4; display: grid; padding: 4px; min-width: max-content; border: 1px solid #3d3d3d; border-radius: 8px; background: #252525; box-shadow: 0 8px 20px #0007; }
.workspace-menu-pop button { justify-content: flex-start; padding: 7px 9px; }
@media (max-width: 920px) { .library-tabs button { padding-inline: 8px; } .library-filters { margin-inline: 8px; } .library-display button { width: 22px; } }
</style>
