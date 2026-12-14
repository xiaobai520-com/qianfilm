<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import type { GraphNode } from '@vue-flow/core'
import { listCanvasHistory } from '@/api/canvas'
import { listGallery } from '@/api/gallery'
import { listLibraryAssets } from '@/api/workspace'
import { NODE_DEFS, NODE_ORDER, defOf, type NodeType } from '@/canvas3/nodes'
import { formatDate, t } from '@/i18n'
import { mediaFallback, mediaUrl } from '@/utils/media'
import CnIcon from './CnIcon.vue'
import type { CanvasSidebarMedia, CanvasSidebarPanel } from './sidebarTypes'

const props = defineProps<{
  panel: CanvasSidebarPanel | null
  projectId: string
  nodes: GraphNode[]
  canEdit: boolean
  running: boolean
  canRunSelected: boolean
  canRunAll: boolean
  canUndo: boolean
  canRedo: boolean
  restoringId: string
  saveState: string
  historyRevision: number
}>()

const emit = defineEmits<{
  toggle: [panel: CanvasSidebarPanel]
  close: []
  create: [type: NodeType]
  upload: []
  locate: [id: string]
  insert: [media: CanvasSidebarMedia]
  preview: [media: CanvasSidebarMedia]
  restore: [id: string]
  run: [scope: 'selected' | 'all']
  undo: []
  redo: []
}>()

const navigation = [
  { id: 'nodes', label: '节点列表', icon: 'stack-2' },
  { id: 'gallery', label: '素材广场', icon: 'category' },
  { id: 'library', label: '资产库', icon: 'folders' },
  { id: 'history', label: '历史', icon: 'history' },
] as const

const active = computed(() => navigation.find((entry) => entry.id === props.panel))
const query = ref('')
const nodeTab = ref<'create' | 'current'>('create')
const searchField = ref<HTMLInputElement>()
const closeButton = ref<HTMLButtonElement>()
const content = ref<HTMLElement>()
const rail = ref<HTMLElement>()
const keyword = computed(() => query.value.trim().toLowerCase())
const nodeGroups = computed(() => {
  const groups = new Map<string, Array<(typeof NODE_DEFS)[NodeType]>>()
  for (const type of NODE_ORDER) {
    const node = NODE_DEFS[type]
    if (!`${t(node.label)} ${t(node.group)} ${t(node.hint || '')}`.toLowerCase().includes(keyword.value)) continue
    const group = groups.get(node.group) || []
    group.push(node)
    groups.set(node.group, group)
  }
  return Array.from(groups, ([label, nodes]) => ({ label, nodes }))
})
const currentNodes = computed(() => props.nodes.map((node) => {
  const definition = defOf(node.type)
  const type = t(definition?.label || '画布节点')
  return { id: node.id, label: String(node.data?.label || type), type, icon: definition?.icon, selected: node.selected }
}).filter((node) => `${node.label} ${node.type}`.toLowerCase().includes(keyword.value)))

type MediaEntry = CanvasSidebarMedia & { id: string; caption: string; thumbnail?: string; canInsert?: boolean }
const media = shallowRef<MediaEntry[]>([])
const visibleMedia = computed(() => media.value.filter((item) => `${item.label} ${item.caption}`.toLowerCase().includes(keyword.value)))
const pageSize = 24
const offset = ref(0)
const hasMore = ref(false)
const loading = ref(false)
const error = ref('')
let request = 0

async function loadMedia(reset = true) {
  const panel = props.panel
  if (!panel || panel === 'nodes' || !props.projectId || (!reset && loading.value)) return
  const currentRequest = ++request
  const cursor = reset ? 0 : offset.value
  loading.value = true
  error.value = ''
  if (reset) {
    offset.value = 0
    hasMore.value = false
    media.value = []
  }
  try {
    let items: MediaEntry[]
    let count: number
    let more: boolean
    if (panel === 'history') {
      const result = await listCanvasHistory(props.projectId, cursor, pageSize)
      count = result.items.length
      more = cursor + count < result.total
      items = result.items.map((item) => ({
        id: item.id,
        kind: item.kind === 'canvas_video' ? 'video' : 'image',
        label: t(item.label),
        url: item.mediaUrl,
        caption: formatDate(item.createdAt),
      }))
    } else if (panel === 'gallery') {
      const result = await listGallery({ page: cursor / pageSize + 1, limit: pageSize })
      count = result.items.length
      more = cursor + count < result.total
      items = result.items.map((item) => ({
        id: item.id,
        kind: 'video',
        label: item.title,
        url: item.video,
        thumbnail: item.cover,
        caption: item.ownerName,
        canInsert: item.mine,
      }))
    } else {
      const result = await listLibraryAssets({ offset: cursor, limit: pageSize })
      count = result.length
      more = count === pageSize
      items = result.flatMap(({ asset, projectTitle }): MediaEntry[] => {
        if (asset.archived) return []
        return [
          ...(asset.image ? [{ id: `${asset.id}:image`, kind: 'image' as const, label: asset.name, url: asset.image, caption: projectTitle, canInsert: true }] : []),
          ...(asset.audio ? [{ id: `${asset.id}:audio`, kind: 'audio' as const, label: asset.name, url: asset.audio, caption: projectTitle, canInsert: true }] : []),
        ]
      })
    }
    if (currentRequest !== request) return
    media.value = [...media.value, ...items]
    offset.value = cursor + count
    hasMore.value = count > 0 && more
  } catch (err) {
    if (currentRequest === request) error.value = err instanceof Error ? err.message : t('加载失败')
  } finally {
    if (currentRequest === request) loading.value = false
  }
}

watch([() => props.panel, () => props.projectId], async ([panel, projectId], [previous, previousProject]) => {
  if (panel === previous && projectId !== previousProject) {
    if (panel) void loadMedia()
    return
  }
  request++
  query.value = ''
  if (panel === 'nodes') nodeTab.value = 'create'
  if (panel) {
    void loadMedia()
    await nextTick()
    content.value?.scrollTo({ top: 0 })
    if (props.panel === panel) (panel === 'history' ? closeButton.value : searchField.value)?.focus({ preventScroll: true })
  } else if (previous && content.value?.closest('.cn-sidebar')?.contains(document.activeElement)) {
    await nextTick()
    rail.value?.querySelector<HTMLButtonElement>(`#canvas-side-${previous}`)?.focus({ preventScroll: true })
  }
})

onBeforeUnmount(() => { request++ })

watch(() => props.historyRevision, () => {
  if (props.panel === 'history') void loadMedia()
})

function thumbnailError(event: Event) {
  const thumbnail = event.currentTarget as HTMLImageElement | HTMLVideoElement
  const source = thumbnail.getAttribute('src')
  const fallback = mediaFallback(source)
  if (fallback && fallback !== source) thumbnail.src = fallback
  else thumbnail.hidden = true
}

const searchLabel = computed(() => props.panel === 'nodes' ? t('搜索节点名称或类型') : t('搜索素材'))
const emptyLabel = computed(() => {
  if (keyword.value) return t('没有匹配的条目')
  if (props.panel === 'history') return t('暂无删除记录')
  if (props.panel === 'gallery') return t('暂无公开作品')
  return t('暂无可用资产')
})
</script>

<template>
  <aside class="cn-sidebar" :aria-label="t('画布侧栏')">
    <nav ref="rail" class="cn-sidebar-rail cn-glass" :aria-label="t('画布工具')">
      <button
        v-for="entry in navigation"
        :id="`canvas-side-${entry.id}`"
        :key="entry.id"
        type="button"
        class="cn-sidebar-tab"
        :class="{ 'is-active': panel === entry.id }"
        :aria-expanded="panel === entry.id"
        :aria-controls="panel === entry.id ? 'canvas-side-panel' : undefined"
        :title="t(entry.label)"
        @click="emit('toggle', entry.id)"
      >
        <CnIcon :name="entry.icon" :size="19" :stroke-width="1.65" />
        <span>{{ t(entry.label) }}</span>
      </button>
    </nav>

    <Transition name="cn-sidebar-reveal">
      <section v-if="active" id="canvas-side-panel" class="cn-sidebar-panel cn-glass" :aria-label="t(active.label)">
        <header class="cn-sidebar-header">
          <h2>{{ t(active.label) }}</h2>
          <button ref="closeButton" type="button" class="cn-sidebar-icon" :aria-label="t('关闭')" @click="emit('close')">
            <CnIcon name="x" :size="16" />
          </button>
        </header>

        <div v-if="panel === 'nodes'" class="cn-sidebar-switch">
          <button type="button" :aria-pressed="nodeTab === 'create'" @click="nodeTab = 'create'">{{ t('添加节点') }}</button>
          <button type="button" :aria-pressed="nodeTab === 'current'" @click="nodeTab = 'current'">{{ t('当前节点') }}</button>
        </div>

        <label v-if="panel !== 'history'" class="cn-sidebar-search">
          <CnIcon name="search" :size="15" />
          <input ref="searchField" v-model="query" type="search" :placeholder="searchLabel" :aria-label="searchLabel" />
        </label>

        <div ref="content" class="cn-sidebar-content">
          <template v-if="panel === 'nodes'">
            <template v-if="nodeTab === 'create'">
              <button v-if="!keyword" type="button" class="cn-sidebar-node" :disabled="!canEdit" @click="emit('upload')">
                <span class="cn-sidebar-node-icon"><CnIcon name="upload" :size="17" /></span>
                <strong>{{ t('上传素材') }}</strong>
                <CnIcon name="plus" :size="14" />
              </button>
              <section v-for="group in nodeGroups" :key="group.label" class="cn-sidebar-group">
                <h3>{{ t(group.label) }}</h3>
                <button v-for="node in group.nodes" :key="node.type" type="button" class="cn-sidebar-node" :disabled="!canEdit" @click="emit('create', node.type)">
                  <span class="cn-sidebar-node-icon">
                    <svg viewBox="0 0 24 24" width="17" height="17" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path :d="node.icon" /></svg>
                  </span>
                  <strong>{{ t(node.label) }}</strong>
                  <CnIcon name="plus" :size="14" />
                </button>
              </section>
              <p v-if="!nodeGroups.length" class="cn-sidebar-message">{{ t('没有匹配的节点') }}</p>
            </template>
            <template v-else>
              <button v-for="node in currentNodes" :key="node.id" type="button" class="cn-sidebar-node" :class="{ 'is-selected': node.selected }" @click="emit('locate', node.id)">
                <span class="cn-sidebar-node-icon">
                  <svg v-if="node.icon" viewBox="0 0 24 24" width="17" height="17" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path :d="node.icon" /></svg>
                  <CnIcon v-else name="stack-2" :size="17" />
                </span>
                <span class="cn-sidebar-media-info"><strong>{{ node.label }}</strong><small>{{ node.type }}</small></span>
                <CnIcon name="focus-centered" :size="15" />
              </button>
              <p v-if="!currentNodes.length" class="cn-sidebar-message">{{ t(keyword ? '没有匹配的节点' : '画布还没有节点') }}</p>
            </template>
          </template>

          <template v-else>
            <p v-if="panel === 'history' && saveState !== 'saved'" class="cn-sidebar-message" role="status">
              {{ t(saveState === 'error' ? '请保存画布后刷新历史' : '删除记录将在保存后显示') }}
            </p>
            <article v-for="item in visibleMedia" :key="item.id" class="cn-sidebar-media-row">
              <button
                type="button"
                class="cn-sidebar-media-preview"
                :disabled="!item.url"
                :title="item.label"
                :aria-label="t('预览 {0}', item.label)"
                @click="emit('preview', item)"
              >
                <CnIcon :name="item.kind === 'video' ? 'movie' : item.kind === 'audio' ? 'music' : 'photo'" :size="18" />
                <img v-if="item.thumbnail || (item.kind === 'image' && item.url)" :src="mediaUrl(item.thumbnail || item.url)" loading="lazy" alt="" @error="thumbnailError" />
                <video v-else-if="item.kind === 'video' && item.url" :src="mediaUrl(item.url)" muted playsinline preload="metadata" aria-hidden="true" @error="thumbnailError" />
              </button>
              <span class="cn-sidebar-media-info">
                <strong :title="item.label">{{ item.label }}</strong>
                <small v-if="item.caption">{{ item.caption }}</small>
              </span>
              <button
                v-if="panel === 'history'"
                type="button"
                class="cn-sidebar-action"
                :disabled="!canEdit || running || !!restoringId"
                :aria-label="t('恢复 {0}', item.label)"
                @click="emit('restore', item.id)"
              >{{ t(restoringId === item.id ? '恢复中…' : '恢复') }}</button>
              <button
                v-else-if="item.canInsert && item.url"
                type="button"
                class="cn-sidebar-icon"
                :disabled="!canEdit || running"
                :title="t('添加到画布')"
                :aria-label="t('添加 {0} 到画布', item.label)"
                @click="emit('insert', item)"
              ><CnIcon name="plus" :size="17" /></button>
            </article>
            <p v-if="loading" class="cn-sidebar-message" role="status">{{ t('正在加载…') }}</p>
            <div v-else-if="error" class="cn-sidebar-message" role="status">
              <p>{{ error }}</p>
              <button type="button" class="cn-sidebar-action" @click="loadMedia(!offset)">{{ t('重试') }}</button>
            </div>
            <p v-else-if="!visibleMedia.length && !hasMore" class="cn-sidebar-message">{{ emptyLabel }}</p>
            <button v-if="hasMore && !error" type="button" class="cn-sidebar-action cn-sidebar-more" :disabled="loading" @click="loadMedia(false)">{{ t('加载更多') }}</button>
          </template>
        </div>

        <footer v-if="panel === 'nodes'" class="cn-sidebar-footer">
          <button type="button" class="cn-sidebar-icon" :disabled="!canUndo" :title="t('撤销')" :aria-label="t('撤销')" @click="emit('undo')"><CnIcon name="arrow-back-up" :size="16" /></button>
          <button type="button" class="cn-sidebar-icon" :disabled="!canRedo" :title="t('重做')" :aria-label="t('重做')" @click="emit('redo')"><CnIcon name="arrow-forward-up" :size="16" /></button>
          <RouterLink class="cn-sidebar-icon" :to="{ name: 'jobs' }" target="_blank" rel="noopener" :title="t('任务中心')" :aria-label="t('任务中心')"><CnIcon name="list-check" :size="17" /></RouterLink>
          <button type="button" class="cn-sidebar-action" :disabled="!canRunSelected" @click="emit('run', 'selected')">{{ t('运行选中') }}</button>
          <button type="button" class="cn-sidebar-action is-primary" :disabled="!canRunAll" @click="emit('run', 'all')">{{ t(running && canRunAll ? '运行其余节点' : '运行全部') }}</button>
        </footer>
        <footer v-else class="cn-sidebar-footer">
          <RouterLink v-if="panel !== 'history'" class="cn-sidebar-link" :to="{ name: panel === 'gallery' ? 'gallery' : 'assets' }" target="_blank" rel="noopener">
            {{ t(panel === 'gallery' ? '打开广场' : '打开资产库') }}<CnIcon name="arrow-up-right" :size="14" />
          </RouterLink>
          <button type="button" class="cn-sidebar-icon" :disabled="loading" :title="t('刷新')" :aria-label="t('刷新')" @click="loadMedia()"><CnIcon name="refresh" :size="16" /></button>
        </footer>
      </section>
    </Transition>
  </aside>
</template>
