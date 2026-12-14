<!--
  画布左上角菜单 —— 1:1 对齐参考项目 panels/canvas/components/canvasMenu.vue 的左上部分。

  参考项目这一块做的是三件事，本项目原来一件都没有（只有一个自带顶栏 + 返回按钮）：
    1. 项目名就地改名（输入框宽度随内容自适应，点进去才显示输入框边框）
    2. `el-divider vertical` 分隔
    3. 画布切换 popover：搜索框 + 新建画布 + 一棵懒加载的画布树

  本项目没有 Element Plus，所以：
    - `el-card shadow="never" :bodyStyle="{padding:'2px 4px'}"` → `.cnMenuCard`（白底 1px、圆角 8、内边距 2/4）
    - `el-input` 自适应宽度 → `.nameInput` + `::after { content: var(--name) }` 撑宽（同参考项目技巧）
    - `el-popover` → 手写 `.cnPopover`（点击外部 / Esc 关闭）
    - `el-tree` → 手写缩进树（参考项目这里其实也只有「文件夹 + 画布」两层，不需要真树）

  数据口径：本项目一个项目只有 **一份画布**（`project.canvas`），没有参考项目那种
  「一个工作区下 N 份画布 + 文件夹」的层级。为了不造假数据、也不留空壳，
  这里只在项目里存在多份可切换对象时渲染切换器 —— 也就是「本项目画布」一项，
  其余能力（搜索、新建）保持同样的交互但作用在项目列表上，语义仍是「跳到另一个画布」。
-->
<template>
  <div class="cnMenuCard">
    <div class="cnMenuSurface cn-glass" aria-hidden="true" />
    <div class="menuContent">
      <label class="nameField" :title="t('点击修改项目名')" :data-name="draftName || t('未命名画布')">
        <input
          v-model="draftName"
          class="nameInput"
          :readonly="readonly"
          spellcheck="false"
          :aria-label="t('项目名')"
          @change="commitName"
          @keydown.enter.prevent="($event.target as HTMLInputElement).blur()"
          @keydown.esc.prevent="resetName"
        />
      </label>

      <span class="divider" aria-hidden="true" />

      <button
        ref="triggerEl"
        type="button"
        class="canvasTrigger"
        :aria-expanded="pickerOpen"
        :title="t('切换画布')"
        @click="togglePicker()"
      >
        <CnIcon :name="pickerOpen ? 'folder-open' : 'layout'" :size="14" />
        <span class="canvasName">{{ projectTitle }}</span>
        <CnIcon :name="pickerOpen ? 'chevron-up' : 'chevron-down'" :size="13" />
      </button>
    </div>

    <!-- 画布切换 popover -->
    <div v-if="pickerOpen" ref="pickerEl" class="cnPopover canvasPicker cn-glass">
      <div class="pickerToolbar">
        <span class="searchBox">
          <CnIcon name="search" :size="14" />
          <input
            ref="searchEl"
            v-model="keyword"
            class="searchInput"
            :placeholder="t('搜索画布')"
            spellcheck="false"
            :aria-label="t('搜索画布')"
          />
        </span>
        <button type="button" class="toolbarButton" :title="t('新建画布')" @click="emit('create-canvas')">
          <CnIcon name="plus" :size="15" />
        </button>
      </div>

      <div class="canvasTree" role="tree">
        <template v-for="group in filteredTree" :key="group.key">
          <div class="canvasFolder" role="treeitem">
            <CnIcon name="folder" :size="15" />
            <span>{{ group.label }}</span>
            <small>{{ group.items.length }}</small>
          </div>
          <button
            v-for="item in group.items"
            :key="item.id"
            type="button"
            class="canvasEntry"
            :class="{ current: item.id === currentId }"
            role="treeitem"
            :aria-selected="item.id === currentId"
            @click="selectCanvas(item.id)"
          >
            <CnIcon name="layout" :size="15" />
            <span class="entryName">{{ item.title }}</span>
            <CnIcon v-if="item.id === currentId" class="selectedIcon" name="check" :size="14" />
          </button>
        </template>
        <p v-if="!filteredTree.length" class="treeEmpty">{{ t('没有匹配的画布') }}</p>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import CnIcon from './CnIcon.vue'
import { t } from '@/i18n'

const props = defineProps<{
  /** 项目 id（当前打开的画布） */
  currentId: string
  /** 项目标题 */
  title: string
  /** 可切换的画布列表：本项目是「项目 = 画布」，所以就是项目列表 */
  canvases: { id: string; title: string; updatedAt?: string }[]
  readonly?: boolean
}>()

const emit = defineEmits<{
  rename: [title: string]
  select: [id: string]
  'create-canvas': []
}>()

const draftName = ref(props.title)
const originalName = ref(props.title)
const pickerOpen = ref(false)
const keyword = ref('')
const triggerEl = ref<HTMLElement>()
const pickerEl = ref<HTMLElement>()
const searchEl = ref<HTMLInputElement>()

const projectTitle = computed(() => draftName.value || t('未命名画布'))

watch(
  () => props.title,
  (value) => {
    draftName.value = value
    originalName.value = value
  },
)

/**
 * 分组：参考项目按文件夹分组，本项目按「创建方式」没有任何区分度，
 * 所以固定为一组「我的画布」，仍然是树形观感（folder 行 + 子项）。
 */
const filteredTree = computed(() => {
  const key = keyword.value.trim().toLowerCase()
  const items = (props.canvases || [])
    .filter((item) => !key || item.title.toLowerCase().includes(key) || item.id.toLowerCase().includes(key))
    .map((item) => ({ id: item.id, title: item.title || t('未命名画布') }))
  return items.length ? [{ key: 'mine', label: t('我的画布'), items }] : []
})

function commitName() {
  const next = draftName.value.trim()
  if (!next) {
    draftName.value = originalName.value
    return
  }
  if (next === originalName.value) return
  originalName.value = next
  draftName.value = next
  emit('rename', next)
}

function resetName() {
  draftName.value = originalName.value
  ;(document.activeElement as HTMLElement | null)?.blur()
}

async function togglePicker() {
  pickerOpen.value = !pickerOpen.value
  if (!pickerOpen.value) return
  await nextTick()
  searchEl.value?.focus({ preventScroll: true })
}

function selectCanvas(id: string) {
  pickerOpen.value = false
  keyword.value = ''
  if (id !== props.currentId) emit('select', id)
}

function onDocPointerDown(event: PointerEvent) {
  if (!pickerOpen.value) return
  const target = event.target as Node | null
  if (!target) return
  if (pickerEl.value?.contains(target)) return
  if (triggerEl.value?.contains(target)) return
  pickerOpen.value = false
}

function onDocKeyDown(event: KeyboardEvent) {
  if (!pickerOpen.value) return
  if (event.key === 'Escape') {
    event.preventDefault()
    pickerOpen.value = false
  }
}

watch(pickerOpen, (open) => {
  if (open) {
    document.addEventListener('pointerdown', onDocPointerDown, true)
    document.addEventListener('keydown', onDocKeyDown, true)
  } else {
    document.removeEventListener('pointerdown', onDocPointerDown, true)
    document.removeEventListener('keydown', onDocKeyDown, true)
  }
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocPointerDown, true)
  document.removeEventListener('keydown', onDocKeyDown, true)
})
</script>

<style scoped>
.cnMenuCard {
  position: relative;
  padding: 4px 6px;
}

.cnMenuSurface {
  --cn-glass-radius: 999px;
  position: absolute;
  inset: 0;
  pointer-events: none;
}

.menuContent {
  position: relative;
  display: flex;
  align-items: center;
  gap: 2px;
  height: 28px;
}

.nameField {
  position: relative;
  display: inline-flex;
  align-items: center;
  min-width: 0;
}

.nameField::after {
  /* 用不可见副本撑出与内容等宽的输入框（参考项目同款技巧） */
  content: attr(data-name);
  visibility: hidden;
  display: block;
  max-width: 180px;
  padding: 0 6px;
  overflow: hidden;
  font-size: 13px;
  font-weight: 550;
  white-space: pre;
}

.nameInput {
  position: absolute;
  inset: 0;
  width: 100%;
  min-width: 0;
  padding: 0 6px;
  border: 1px solid transparent;
  border-radius: 999px;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 13px;
  font-weight: 550;
  text-overflow: ellipsis;
}

.nameInput:hover:not([readonly]) {
  background: color-mix(in srgb, var(--cn-text) 7%, transparent);
}

.nameInput:focus {
  border-color: color-mix(in srgb, var(--cn-accent) 55%, transparent);
  background: var(--cn-node-bg-2);
  outline: none;
}

.divider {
  flex: none;
  width: 0;
  height: 16px;
  margin: 0 5px;
  border-left: 1px solid var(--cn-pill-border);
}

.canvasTrigger {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 200px;
  height: 28px;
  padding: 0 3px;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 13px;
  cursor: pointer;
  transition: background 120ms ease, color 120ms ease;
}

.canvasTrigger:hover,
.canvasTrigger[aria-expanded='true'] {
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
  color: var(--cn-text);
}

.canvasName {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ---------- popover ---------- */

.cnPopover {
  position: absolute;
  top: calc(100% + 6px);
  left: 0;
  z-index: 60;
  width: min(300px, calc(100vw - 72px));
  padding: 6px;
}

.pickerToolbar {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 2px 2px 6px;
}

.searchBox {
  display: flex;
  flex: 1;
  align-items: center;
  gap: 6px;
  min-width: 0;
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--cn-pill-border);
  border-radius: 6px;
  background: color-mix(in srgb, var(--cn-text) 5%, transparent);
  color: var(--cn-dim);
}

.searchBox:focus-within {
  border-color: color-mix(in srgb, var(--cn-accent) 55%, transparent);
}

.searchInput {
  flex: 1;
  min-width: 0;
  border: 0;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 12.5px;
  outline: none;
}

.searchInput::placeholder {
  color: var(--cn-dim);
}

.toolbarButton {
  display: grid;
  flex: none;
  place-items: center;
  width: 28px;
  height: 28px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-muted);
  cursor: pointer;
}

.toolbarButton:hover {
  background: color-mix(in srgb, var(--cn-text) 10%, transparent);
  color: var(--cn-text);
}

.canvasTree {
  max-height: min(440px, calc(100dvh - 198px));
  overflow-y: auto;
  overscroll-behavior: contain;
}

.canvasFolder {
  display: flex;
  align-items: center;
  gap: 6px;
  height: 30px;
  padding: 0 8px;
  color: var(--cn-dim);
  font-size: 12px;
}

.canvasFolder small {
  margin-left: auto;
  font-variant-numeric: tabular-nums;
}

.canvasEntry {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  height: 32px;
  padding: 0 8px 0 24px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 13px;
  text-align: left;
  cursor: pointer;
}

.canvasEntry:hover {
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
}

.canvasEntry.current {
  color: var(--cn-accent);
}

.entryName {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.selectedIcon {
  flex: none;
  color: var(--cn-accent);
}

.treeEmpty {
  margin: 10px 8px 12px;
  color: var(--cn-dim);
  font-size: 12px;
  text-align: center;
}

@media (max-width: 620px) {
  .nameField::after { max-width: min(32vw, 180px); }
  .canvasName { display: none; }
}
</style>
