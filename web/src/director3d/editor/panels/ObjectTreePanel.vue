<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ChevronDown, ChevronRight, Eye, EyeOff, Lock, Search, Unlock } from 'lucide-vue-next'
import type { DirectorObject } from '../schema/directorProject'
import { useDirectorStore } from '../store/directorStore'
import ObjectKindIcon from './ObjectKindIcon.vue'

type IconKind = 'character' | 'crowd' | 'geometry' | 'model' | 'camera'

interface PreviewItem {
  id: string
  name: string
  icon: IconKind
}

interface TreeItem {
  id: string
  name: string
  icon: IconKind
  object?: DirectorObject
  objectIds: string[]
  crowdId?: string
  previewChildren?: PreviewItem[]
}

const GROUP_LABELS = [
  { key: 'characters', title: '角色' },
  { key: 'crowd', title: '群众' },
  { key: 'geometry', title: '几何体' },
  { key: 'my-models', title: '我的模型' },
  { key: 'cameras', title: '摄像机' },
] as const

const store = useDirectorStore()
const query = ref('')
const expandedCrowdIds = ref<string[]>([])

const assetsById = computed(() => new Map(store.project.assets.map((asset) => [asset.id, asset])))

function isModelBackedObject(object: DirectorObject | undefined) {
  if (!object?.assetRefId) return false
  const asset = assetsById.value.get(object.assetRefId)
  return !asset || asset.sourceType === 'model'
}

const groupedItems = computed(() => {
  const crowdItems = new Map<string, TreeItem>()
  const regularItems: TreeItem[] = []

  store.project.objects.forEach((object) => {
    if (object.kind === 'character' && object.crowdId && object.crowdLabel) {
      const existing = crowdItems.get(object.crowdId)
      if (existing) {
        existing.objectIds.push(object.id)
        existing.previewChildren = [
          ...(existing.previewChildren ?? []),
          { id: object.id, name: object.name, icon: 'character' },
        ]
        return
      }
      crowdItems.set(object.crowdId, {
        id: object.crowdId,
        name: object.crowdLabel,
        icon: 'crowd',
        crowdId: object.crowdId,
        objectIds: [object.id],
        previewChildren: [{ id: object.id, name: object.name, icon: 'character' }],
      })
      return
    }

    regularItems.push({
      id: object.id,
      name: object.name,
      icon:
        object.kind === 'camera'
          ? 'camera'
          : object.kind === 'character'
            ? 'character'
            : isModelBackedObject(object)
              ? 'model'
              : 'geometry',
      object,
      objectIds: [object.id],
    })
  })

  return {
    characters: regularItems.filter((item) => item.object?.kind === 'character'),
    crowd: Array.from(crowdItems.values()),
    geometry: regularItems.filter(
      (item) =>
        (item.object?.kind === 'scene' && !isModelBackedObject(item.object)) ||
        (item.object?.kind === 'prop' && !item.object?.assetRefId),
    ),
    models: regularItems.filter((item) => isModelBackedObject(item.object)),
    cameras: regularItems.filter((item) => item.object?.kind === 'camera'),
  }
})

const filteredGroups = computed(() => {
  const search = query.value.trim()
  return GROUP_LABELS.map((group) => {
    const itemsByGroup =
      group.key === 'characters'
        ? groupedItems.value.characters
        : group.key === 'crowd'
          ? groupedItems.value.crowd
          : group.key === 'geometry'
            ? groupedItems.value.geometry
            : group.key === 'my-models'
              ? groupedItems.value.models
              : groupedItems.value.cameras

    const items = itemsByGroup
      .map((item) => {
        if (!search) return item
        const matchedChildren = item.previewChildren?.filter((child) => child.name.includes(search)) ?? []
        if (!item.name.includes(search) && matchedChildren.length === 0) return null
        return matchedChildren.length ? { ...item, previewChildren: matchedChildren } : item
      })
      .filter((item): item is TreeItem => Boolean(item))

    return { ...group, items }
  }).filter((group) => group.items.length > 0)
})

const hasEmptySearchResult = computed(() => query.value.trim().length > 0 && filteredGroups.value.length === 0)

function getSelectedIds() {
  const state = useDirectorStore.getState()
  if (state.selectedObjectIds.length) return state.selectedObjectIds
  return state.selectedObjectId ? [state.selectedObjectId] : []
}

function selectTreeItem(item: TreeItem, event: MouseEvent) {
  if (item.crowdId) {
    const selectedIds = getSelectedIds()
    if (event.shiftKey) {
      const allSelected = item.objectIds.every((id) => selectedIds.includes(id))
      if (allSelected) {
        item.objectIds.forEach((id) => {
          if (getSelectedIds().includes(id)) store.toggleObjectSelection(id)
        })
        return
      }
      item.objectIds.forEach((id) => {
        if (!getSelectedIds().includes(id)) store.toggleObjectSelection(id)
      })
      return
    }
    store.selectCrowd(item.crowdId)
    return
  }

  if (item.objectIds.length > 1) {
    const selectedIds = getSelectedIds()
    if (event.shiftKey) {
      const allSelected = item.objectIds.every((id) => selectedIds.includes(id))
      if (allSelected) {
        item.objectIds.forEach((id) => {
          if (getSelectedIds().includes(id)) store.toggleObjectSelection(id)
        })
        return
      }
      item.objectIds.forEach((id) => {
        if (!getSelectedIds().includes(id)) store.toggleObjectSelection(id)
      })
      return
    }
    const [firstId, ...restIds] = item.objectIds
    store.selectObject(firstId ?? null)
    restIds.forEach((id) => store.toggleObjectSelection(id))
    return
  }

  if (event.shiftKey) {
    store.toggleObjectSelection(item.id)
    return
  }

  if (item.object?.kind === 'camera' && item.object.linkedCameraId) {
    store.setActiveCamera(item.object.linkedCameraId)
    return
  }
  store.selectObject(item.id)
}

function toggleCrowdExpanded(crowdId: string) {
  expandedCrowdIds.value = expandedCrowdIds.value.includes(crowdId)
    ? expandedCrowdIds.value.filter((id) => id !== crowdId)
    : [...expandedCrowdIds.value, crowdId]
}

function isSelected(item: TreeItem) {
  if (item.crowdId) {
    return store.selectedCrowdId === item.crowdId || item.objectIds.every((id) => store.selectedObjectIds.includes(id))
  }
  if (item.objectIds.length > 1) return item.objectIds.every((id) => store.selectedObjectIds.includes(id))
  if (store.selectedObjectIds.length) return store.selectedObjectIds.includes(item.id)
  return item.id === store.selectedObjectId
}

function isEditableKeyboardTarget(event: KeyboardEvent) {
  return event.composedPath().some((node) => {
    if (!(node instanceof HTMLElement)) return false
    if (node.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(node.tagName)) return true
    // Agent 面板里按 Delete 是删输入文字，不能顺带删场景对象。
    return node.classList.contains('director-agent-panel')
  })
}

function handleKeyDown(event: KeyboardEvent) {
  if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return
  if (event.key !== 'Delete' && event.key !== 'Backspace') return
  if (isEditableKeyboardTarget(event)) return
  const state = useDirectorStore.getState()
  if (!state.selectedObjectId && state.selectedObjectIds.length === 0) return
  event.preventDefault()
  store.deleteSelectedObject()
}

onMounted(() => document.addEventListener('keydown', handleKeyDown))
onBeforeUnmount(() => document.removeEventListener('keydown', handleKeyDown))
</script>

<template>
  <section class="panel-card object-tree-panel">
    <h2 class="visually-hidden">场景对象</h2>
    <label class="object-search-field">
      <Search aria-hidden="true" :size="16" :stroke-width="1.8" />
      <input
        class="ui-field"
        aria-label="搜索场景内容"
        :value="query"
        placeholder="请输入搜索内容"
        @input="query = ($event.target as HTMLInputElement).value"
      />
    </label>
    <div v-if="hasEmptySearchResult" class="object-search-empty-state" role="status" aria-label="未搜索到内容">
      <span class="object-search-empty-icon" data-testid="object-search-empty-icon">
        <Search aria-hidden="true" :size="16" :stroke-width="1.8" />
      </span>
      <span>未搜索到内容</span>
    </div>
    <div v-else class="object-tree-groups" role="tree" aria-label="场景对象列表">
      <section
        v-for="group in filteredGroups"
        :key="group.key"
        class="object-tree-group"
        role="group"
        :aria-label="`${group.title}分组`"
      >
        <h3>{{ group.title }}</h3>
        <ul class="object-list">
          <li v-for="item in group.items" :key="item.id" class="object-list-item">
            <div
              class="object-row"
              :class="{ 'is-selected': isSelected(item), 'object-row-crowd': !!item.crowdId }"
              role="treeitem"
              :aria-label="item.name"
              :aria-selected="isSelected(item)"
              @click="selectTreeItem(item, $event)"
            >
              <div class="object-row-main">
                <button
                  v-if="item.crowdId"
                  :aria-label="`${expandedCrowdIds.includes(item.crowdId) ? '收起' : '展开'} ${item.name}`"
                  class="object-row-toggle-button"
                  type="button"
                  @click.stop="toggleCrowdExpanded(item.crowdId!)"
                >
                  <ChevronDown v-if="expandedCrowdIds.includes(item.crowdId!)" aria-hidden="true" :size="14" :stroke-width="1.8" />
                  <ChevronRight v-else aria-hidden="true" :size="14" :stroke-width="1.8" />
                </button>
                <button class="object-select-button" type="button">
                  <ObjectKindIcon :icon="item.icon" />
                  <span>{{ item.name }}</span>
                </button>
              </div>
              <template v-if="item.object">
                <button
                  class="object-flag-button object-icon-flag-button"
                  type="button"
                  :aria-label="`${item.name} 可见性`"
                  @click.stop="store.toggleObjectVisible(item.id)"
                >
                  <Eye v-if="item.object.visible" aria-hidden="true" :size="15" :stroke-width="1.8" />
                  <EyeOff v-else aria-hidden="true" :size="15" :stroke-width="1.8" />
                </button>
                <button
                  class="object-flag-button object-icon-flag-button"
                  type="button"
                  :aria-label="`${item.name} 锁定`"
                  @click.stop="store.toggleObjectLocked(item.id)"
                >
                  <Lock v-if="item.object.locked" aria-hidden="true" :size="15" :stroke-width="1.8" />
                  <Unlock v-else aria-hidden="true" :size="15" :stroke-width="1.8" />
                </button>
              </template>
            </div>
            <ul
              v-if="item.crowdId && expandedCrowdIds.includes(item.crowdId) && item.previewChildren?.length"
              class="object-crowd-preview-list"
              :aria-label="`${item.name} 成员预览`"
            >
              <li v-for="child in item.previewChildren" :key="child.id">
                <div class="object-row object-row-preview" :class="{ 'is-selected': isSelected(item) }">
                  <span class="object-row-preview-spacer" aria-hidden="true" />
                  <div class="object-row-main">
                    <button class="object-select-button" type="button" @click="selectTreeItem(item, $event)">
                      <ObjectKindIcon :icon="child.icon" />
                      <span>{{ child.name }}</span>
                    </button>
                  </div>
                </div>
              </li>
            </ul>
          </li>
        </ul>
      </section>
    </div>
  </section>
</template>