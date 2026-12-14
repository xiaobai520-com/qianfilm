/**
 * 画布右键菜单。
 *
 * 三种上下文合用一个组件：
 *   1. 空白处右键 → 「添加节点」子菜单 + 撤销/重做/粘贴
 *   2. 选中节点右键 → 副本 / 打组 / 解组 / 对齐 / 删除
 *   3. 从端口拖出到空白处 → 只列「能接这个口」的节点
 *
 * 为什么不做成「点了就在原地建节点」：画布上建节点必须知道**建在哪**。
 * 直接建在鼠标处，用户往往只是想平移一下；给菜单等于给一次确认机会，
 * 而且能在同一处顺手选类型。
 */
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { menuKinds, KIND_META, targetsFor, metaOf } from '@/canvas/kinds'
import type { ActiveKind, PortType } from '@/canvas/kinds'
import { t } from '@/i18n'

export type MenuMode = 'pane' | 'selection' | 'port'

const props = defineProps<{
  open: boolean
  x: number
  y: number
  mode: MenuMode
  /** port 模式：从哪个端口拖出来的 */
  port?: PortType
  canUndo: boolean
  canRedo: boolean
  canPaste: boolean
  selectedCount: number
  hasGroup: boolean
  /** 只读（归档项目）时禁用写操作 */
  readonly: boolean
}>()

const emit = defineEmits<{
  close: []
  create: [kind: ActiveKind]
  duplicate: []
  group: []
  ungroup: []
  remove: []
  undo: []
  redo: []
  paste: []
  align: [mode: 'left' | 'hcenter' | 'right' | 'top' | 'vcenter' | 'bottom']
  arrangeSelection: []
  upload: []
}>()

const el = ref<HTMLElement | null>(null)
const sub = ref(false)

/** port 模式只列能接这个类型的节点；其余情况列全部。 */
const kinds = computed<ActiveKind[]>(() => {
  if (props.mode === 'port' && props.port) return targetsFor(props.port)
  return menuKinds().filter((kind) => kind !== 'group')
})

/** 菜单要能塞进视口：靠近右/下边缘时向左上翻。 */
const style = computed(() => {
  const width = props.mode === 'selection' ? 224 : 232
  const height = Math.min(420, 60 + kinds.value.length * 30 + (props.mode === 'selection' ? 190 : 110))
  const left = Math.max(8, Math.min(props.x, window.innerWidth - width - 8))
  const top = Math.max(8, Math.min(props.y, window.innerHeight - height - 8))
  return { left: `${left}px`, top: `${top}px` }
})

function pick(kind: ActiveKind) {
  emit('create', kind)
  emit('close')
}

function onDocDown(event: PointerEvent) {
  if (!props.open) return
  if (el.value?.contains(event.target as Node)) return
  emit('close')
}

function onKey(event: KeyboardEvent) {
  if (props.open && event.key === 'Escape') {
    event.preventDefault()
    emit('close')
  }
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocDown, true)
  document.addEventListener('keydown', onKey)
})
onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocDown, true)
  document.removeEventListener('keydown', onKey)
})

// 每次打开把子菜单收起来，避免上一次的状态残留
watch(
  () => props.open,
  async (open) => {
    if (!open) return
    sub.value = false
    await nextTick()
  },
)
</script>

<template>
  <Teleport to="body">
    <div v-if="open" ref="el" class="cn-menu" :style="style" @contextmenu.prevent>
      <!-- 选区内右键 -->
      <template v-if="mode === 'selection'">
        <div class="cn-menu-label">{{ t('选中 {0} 个节点', String(selectedCount)) }}</div>
        <button type="button" class="cn-menu-item" :disabled="readonly" @click="emit('duplicate')">
          <span class="cn-menu-icon">⧉</span>{{ t('创建副本') }}
        </button>
        <button type="button" class="cn-menu-item" :disabled="readonly || selectedCount < 2" @click="emit('group')">
          <span class="cn-menu-icon">▣</span>{{ t('放进分组') }}<kbd>Ctrl+G</kbd>
        </button>
        <button type="button" class="cn-menu-item" :disabled="readonly || !hasGroup" @click="emit('ungroup')">
          <span class="cn-menu-icon">⊟</span>{{ t('解散分组') }}<kbd>Ctrl+⇧+G</kbd>
        </button>
        <div class="cn-menu-sep" />
        <div class="cn-menu-label">{{ t('对齐') }}</div>
        <div class="cn-align">
          <button type="button" title="左对齐" @click="emit('align', 'left')">⇤</button>
          <button type="button" title="水平居中" @click="emit('align', 'hcenter')">⇹</button>
          <button type="button" title="右对齐" @click="emit('align', 'right')">⇥</button>
          <button type="button" title="顶对齐" @click="emit('align', 'top')">⤒</button>
          <button type="button" title="垂直居中" @click="emit('align', 'vcenter')">⇳</button>
          <button type="button" title="底对齐" @click="emit('align', 'bottom')">⤓</button>
        </div>
        <button
          type="button"
          class="cn-menu-item"
          :disabled="readonly || selectedCount < 2"
          @click="emit('arrangeSelection')"
        >
          <span class="cn-menu-icon">⌗</span>{{ t('整理选中节点') }}
        </button>
        <div class="cn-menu-sep" />
        <button type="button" class="cn-menu-item" :disabled="readonly" @click="emit('remove')">
          <span class="cn-menu-icon">✕</span>{{ t('删除选中节点') }}<kbd>Del</kbd>
        </button>
      </template>

      <!-- 空白处右键 -->
      <template v-else>
        <button type="button" class="cn-menu-item" @click="sub = !sub">
          <span class="cn-menu-icon">＋</span>{{ t('添加节点') }}<span class="cn-menu-arrow">▸</span>
        </button>
        <button v-if="mode === 'pane'" type="button" class="cn-menu-item" :disabled="readonly" @click="emit('upload')">
          <span class="cn-menu-icon">⇪</span>{{ t('上传图片') }}
        </button>
        <div class="cn-menu-sep" />
        <button type="button" class="cn-menu-item" :disabled="!canPaste || readonly" @click="emit('paste')">
          <span class="cn-menu-icon">⎘</span>{{ t('粘贴') }}<kbd>Ctrl+V</kbd>
        </button>
        <button type="button" class="cn-menu-item" :disabled="!canUndo" @click="emit('undo')">
          <span class="cn-menu-icon">↶</span>{{ t('撤销') }}<kbd>Ctrl+Z</kbd>
        </button>
        <button type="button" class="cn-menu-item" :disabled="!canRedo" @click="emit('redo')">
          <span class="cn-menu-icon">↷</span>{{ t('重做') }}<kbd>Ctrl+⇧+Z</kbd>
        </button>

        <!-- 二级：节点类型 -->
        <div v-if="sub" class="cn-submenu">
          <div class="cn-menu-label">{{ mode === 'port' ? t('接到这个端口') : t('新建节点') }}</div>
          <button
            v-for="kind in kinds"
            :key="kind"
            type="button"
            class="cn-menu-item"
            :disabled="readonly"
            @click="pick(kind)"
          >
            <span class="cn-menu-icon" :style="{ color: KIND_META[kind].color }">◉</span>
            {{ KIND_META[kind].label }}
          </button>
          <div v-if="!kinds.length" class="cn-menu-item" style="opacity: 0.5">
            {{ t('没有能接这个端口的节点') }}
          </div>
        </div>
      </template>
    </div>
  </Teleport>
</template>

<style scoped>
.cn-menu {
  max-height: min(70vh, 460px);
  overflow-y: auto;
}

.cn-menu-arrow {
  margin-left: auto;
  color: var(--cn-dim);
  font-size: 10px;
}

.cn-menu-item:hover .cn-menu-arrow {
  color: rgba(255, 255, 255, 0.8);
}

.cn-align {
  display: grid;
  grid-template-columns: repeat(6, 1fr);
  gap: 2px;
  padding: 2px 6px 4px;
}

.cn-align button {
  display: grid;
  place-items: center;
  height: 26px;
  border: 1px solid var(--cn-pill-border);
  border-radius: 6px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 12px;
  cursor: pointer;
}

.cn-align button:hover {
  border-color: var(--cn-accent);
  color: var(--cn-accent);
}

.cn-submenu {
  margin-top: 4px;
  padding-top: 4px;
  border-top: 1px solid var(--cn-pill-border);
}
</style>
