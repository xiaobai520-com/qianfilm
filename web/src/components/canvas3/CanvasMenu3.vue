/**
 * 画布菜单：空白处双击直接列出可添加的节点。
 *
 * 参考项目的层级：
 *   selection  在选中节点上右键
 *       ├ 打开资产库
 *       ├ 创建副本
 *       ├ 整理选中节点 ›         → arrange：‹ 返回 + 水平 / 垂直 / 宫格
 *       └ 删除选中节点      n
 *   actions    在空白处右键
 *       ├ 上传                    （参考项目是唯一的「上传」入口，二级里也有）
 *       ├ 添加节点 ›             → nodes：递归分组树，每一组还能再往下钻
 *       ├ 撤销 / 重做 / 粘贴
 *   nodes      添加节点的分组树（用右侧浮层递归展开，不是内联）
 *   arrange    选区排列方式
 *
 * 交互细节照参考项目抄：
 *   - 菜单项 hover/focus 用 primary-light-9 底 + primary 字（这里映射到 --cn-accent）
 *   - 子组用**右侧浮层**（参考 nodeMenuItems 用 el-popover placement="right-start"
 *     递归渲染自己），不是把父菜单撑高
 *   - 菜单列表 max-height: min(480px, calc(100dvh - 100px))，overscroll-behavior: contain
 *   - 子菜单浮层左侧留 8px 透明缓冲区，鼠标从父项斜着移过去不会闪断
 *   - 键盘：Up/Down/Home/End 循环、Right 进子组、Left/Esc 回父级、Tab 关闭
 *
 * 「添加节点」的节点来源仍是本项目 canvas3/nodes.ts 的注册表，端口过滤
 * 仍走 isTypeCompatible()（port 模式）—— 这部分业务逻辑不动。
 */
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t } from '@/i18n'
import CnIcon from './CnIcon.vue'
import { CANVAS_MENU, NODE_DEFS, NODE_ORDER, iconOf, type CanvasMenuItem, type NodeDef, type NodeType } from '@/canvas3/nodes'
import { isTypeCompatible, type NodeHandle } from '@/canvas3/dataType'

export type MenuMode = 'pane' | 'selection' | 'port' | 'add'
type MenuLevel = 'actions' | 'nodes' | 'selection' | 'arrange' | 'add' | 'canvas'

const props = defineProps<{
  open: boolean
  x: number
  y: number
  trigger?: { x: number; y: number }
  mode: MenuMode
  /** port 模式：从哪个端口拖出来的（用来筛可选节点） */
  port?: NodeHandle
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
  create: [type: NodeType]
  duplicate: []
  group: []
  ungroup: []
  remove: []
  undo: []
  redo: []
  paste: []
  align: [mode: 'left' | 'hcenter' | 'right' | 'top' | 'vcenter' | 'bottom']
  arrangeSelection: [mode: 'horizontal' | 'vertical' | 'grid']
  upload: [kind: 'image' | 'video' | 'audio']
  uploadAny: []
  openLibrary: []
}>()

/** 分组顺序：素材 → 生成 → 分析 → 预演。菜单按这个顺序排，不按字母。 */
const GROUP_ORDER: Array<NodeDef['group']> = ['素材', '剧本与分镜', '生成', '剪辑与合成', '分析', '预演']

const el = ref<HTMLElement | null>(null)
const level = ref<MenuLevel>('actions')
/**
 * 当前展开的**子组 label**（空串 = 全部收起）。
 *
 * 原来是 `nestedLevel: ref(0)`，一个 0/1 的全局开关：任何一组的 mouseenter
 * 都把它置 1，于是四组（素材/生成/分析/预演）的子菜单**同时展开**，
 * 并且各自 `top:0` 相对自己的 li 定位 → 四个浮层叠在一起，看着像"点不动"。
 * 更致命的是它只绑了 `@mouseenter`，**没绑 click** —— 触屏、键盘、
 * 或者鼠标移动过快跳过了 enter 事件时，点了完全没反应。
 * 现在换成记具体组名，并补上 click / 键盘展开。
 */
const openGroup = ref('')

/**
 * 子组浮层的**固定定位坐标**。
 *
 * 为什么不用 `position:absolute; left:100%`（最直觉的写法）：
 * 子菜单在 `.menuEntries`（一个 `overflow-y:auto` 的滚动容器）里面。
 * 按 CSS 规范，**只要有一个方向不是 visible，另一个方向的 visible 会被强制算成 auto**，
 * 所以 `overflow-x:visible` 根本救不回来 —— 浮层照样被裁。
 * 裁掉之后的症状很阴：浮层**画出来了**（画在祖先 .nodeMenu 的区域里，因为它是
 * absolute 且祖先 overflow:visible），但**命中测试落到下面的 .vue-flow__pane 上**，
 * 点它等于点了画布空白 → 菜单关掉、节点没建、控制台无报错。
 * 用户体感就是「子菜单弹出来了，点上去没反应，建不了节点」。
 *
 * 所以浮层改成 `position:fixed`，彻底跳出滚动容器的裁剪，
 * 坐标在打开时按父按钮的 getBoundingClientRect 现算（右键/缩放/滚动都会重算）。
 */
const subPos = ref({ left: 0, top: 0, maxHeight: 0, origin: 'left top' })
const submenu = ref<HTMLElement | null>(null)

/** 每个分组按钮的 DOM 引用，key = 组名。量位置用，比按文字匹配稳。 */
const groupButtons = new Map<string, HTMLElement>()

function setGroupButton(label: string, node: unknown) {
  if (node instanceof HTMLElement) groupButtons.set(label, node)
  else groupButtons.delete(label)
}

/** 根据子菜单的实际宽度选择右侧或左侧，并限制在视口内。 */
function placeSubmenu(label: string) {
  const anchor = groupButtons.get(label)
  const parent = el.value
  if (!anchor || !parent || !submenu.value) return
  const width = submenu.value.offsetWidth
  const vw = window.innerWidth
  const vh = window.innerHeight
  const scroll = anchor.closest('.menuEntries')?.scrollTop ?? 0
  const anchorTop = placement.value.top + parent.clientTop + anchor.offsetTop - scroll
  const leftSpace = placement.value.left - 8
  const rightEdge = placement.value.left + parent.offsetWidth
  const rightSpace = vw - rightEdge - 8
  const toRight = rightSpace >= width + 2 || rightSpace >= leftSpace
  const preferredLeft = toRight ? rightEdge + 2 : placement.value.left - width - 2
  const left = Math.max(8, Math.min(preferredLeft, vw - width - 8))
  const top = Math.max(8, Math.min(anchorTop, vh - 160))
  subPos.value = { left, top, maxHeight: vh - top - 8, origin: toRight ? 'left top' : 'right top' }
}

/**
 * 可选节点。
 *
 * port 模式按数据类型过滤：源口拖出来，找「有没有能接这个类型的 target 口」。
 * 注意方向 —— 拖出来的是 source 口，要接的目标节点必须自己有 target 口，
 * 且类型兼容。反过来判断（找 source 口）会列出「全是输出口的节点」，全是错的。
 */
const groups = computed<Array<{ label: string; items: NodeDef[] }>>(() => {
  const compatible = (def: NodeDef): boolean => {
    if (props.mode !== 'port' || !props.port) return true
    return def.handles.some((h) => h.type === 'target' && isTypeCompatible(props.port!.dataType, h.dataType))
  }
  const list = NODE_ORDER.map((type) => NODE_DEFS[type]).filter(Boolean).filter(compatible)
  return GROUP_ORDER.map((label) => ({ label, items: list.filter((def) => def.group === label) })).filter(
    (group) => group.items.length > 0,
  )
})

const quickTypes = new Set(CANVAS_MENU.map((item) => item.type).filter(Boolean))
const extraGroups = computed(() =>
  groups.value
    .map((group) => ({ ...group, items: group.items.filter((def) => !quickTypes.has(def.type)) }))
    .filter((group) => group.items.length > 0),
)

/**
 * 定位：按**实际渲染尺寸**夹进视口。
 * 先渲染、再量、再定位 —— 子组是浮层，主菜单高度只取决于当前层级，
 * 但层级切换会变高（nodes 列表比 actions 长），所以每层都要重量一次。
 *
 * ⚠️ 这里**绝对不能**监听 placement 本身去调 place()。
 * place() 每次都写一个新的 { left, top } 对象，`watch(placement, …, {deep:true})`
 * 会认为它每次都不一样 → place() 再写 → watch 再触发，无限循环。
 * 循环全在微任务里（nextTick）跑，事件循环永远不会让出，表现就是
 * **页面直接「此页面没有响应」**：双击空白弹菜单、右键、单选节点全都会卡死。
 * 需要跟着视口变化重定位时，监听 window resize/scroll，不要监听自己写出去的结果。
 */
const placement = ref({ left: 8, top: 8 })

function place() {
  if (!props.open) return
  const node = el.value
  if (!node) return
  const w = node.offsetWidth || 248
  const h = Math.max(node.scrollHeight, node.offsetHeight)
  const x = props.trigger ? props.trigger.x - 20 : props.x
  const y = props.trigger ? props.trigger.y - h - 10 : props.y
  const left = Math.max(8, Math.min(x, window.innerWidth - w - 8))
  const top = Math.max(8, Math.min(y, window.innerHeight - h - 8))
  // 值没变就不写：ref 里换了对象引用也会触发下游重渲染
  if (left === placement.value.left && top === placement.value.top) return
  placement.value = { left, top }
}

const style = computed(() => {
  const { left, top } = placement.value
  const origin = props.trigger ? `${props.trigger.x - left}px bottom` : 'left top'
  return { left: `${left}px`, top: `${top}px`, transformOrigin: origin }
})

/** 层级切换 / 打开坐标准备变了 → 重新量一次。 */
watch([() => props.open, level, () => groups.value.length, () => props.x, () => props.y, () => props.trigger], () => void nextTick(place))

/** 视口尺寸变化（打开着菜单时窗口被拉小）→ 重新夹进视口。 */
function onViewportChange() {
  if (!props.open) return
  void nextTick(() => {
    place()
    if (openGroup.value) placeSubmenu(openGroup.value)
  })
}
onMounted(() => {
  window.addEventListener('resize', onViewportChange)
  window.addEventListener('scroll', onViewportChange, true)
  /*
    ⚠️ 这两个监听以前**根本没注册过**（函数写了没人调），所以：
      - 点菜单外面关不掉菜单（只能点画布，走到 iframe/pane 自己的 closeMenu）
      - Esc 完全没反应
      - 子浮层是 Teleport 到 body 的，菜单关了它还挂在页面上
    用 pointerdown 而不是 click：按下就关，比 mouseup 更跟手，也覆盖触屏。
    capture 阶段注册，抢在 vue-flow 的 pane 处理之前拿到事件。
  */
  window.addEventListener('pointerdown', onDocDown, true)
  window.addEventListener('keydown', onKey, true)
})
onBeforeUnmount(() => {
  window.removeEventListener('resize', onViewportChange)
  window.removeEventListener('scroll', onViewportChange, true)
  window.removeEventListener('pointerdown', onDocDown, true)
  window.removeEventListener('keydown', onKey, true)
})

/** 每次打开或切换入口时，从该入口的首层开始。 */
watch(
  [() => props.open, () => props.mode],
  ([open, mode]) => {
    openGroup.value = ''
    level.value = mode === 'selection' ? 'selection' : mode === 'port' ? 'nodes' : 'canvas'
    if (open && mode === 'add') {
      void nextTick(() => el.value?.querySelector('button')?.focus({ preventScroll: true }))
    }
  },
  { immediate: true },
)

function back() {
  level.value = props.mode === 'selection' ? 'selection' : 'actions'
  openGroup.value = ''
}

/**
 * 展开某一组的子菜单。
 *
 * ⚠️ 点击**不能**做成 toggle。
 *
 * 按钮同时挂了 `@mouseenter` 和 `@click`。真实鼠标点击一定先经过 mouseenter，
 * 那时 openGroup 已经是这一组了；click 再 toggle 一次就把它**关掉**，
 * 用户看到的就是「点了没反应 / 点了又收起来」。
 * 所以：hover 负责切换（可以左右扫着看），click 只负责展开、从不收起
 * （收起走 Esc / 左键 / 点别处）。键盘 Enter 同理默认展开。
 */
function openGroupNow(label: string) {
  if (openGroup.value === label) return
  openGroup.value = label
  void nextTick(() => placeSubmenu(label))
}

/** hover 切换：移到别组就换过去，同时只显示一组。 */
function onGroupHover(label: string) {
  openGroupNow(label)
}

function toggleGroup(label: string) {
  // 键盘场景：同一个键按两次要能收起来
  if (openGroup.value === label) {
    openGroup.value = ''
    return
  }
  openGroupNow(label)
}

function pick(type: NodeType) {
  emit('create', type)
  emit('close')
}

function pickCanvasItem(item: CanvasMenuItem) {
  if (item.action === 'upload') {
    emit('uploadAny')
    emit('close')
    return
  }
  if (item.type) pick(item.type)
}

function onDocDown(event: PointerEvent) {
  if (!props.open) return
  const target = event.target as HTMLElement | null
  if (el.value?.contains(target as Node)) return
  // 子浮层已经 Teleport 到 body，不再是 el 的后代，必须按属性单独放行，
  // 否则点一下子项菜单就先被当成「点外面」关掉了，pick() 根本不执行。
  if (target?.closest?.('[data-cn-submenu]')) return
  emit('close')
}

function onKey(event: KeyboardEvent) {
  if (!props.open) return
  if (event.key === 'Escape') {
    event.preventDefault()
    if (openGroup.value) openGroup.value = ''
    else if (level.value === 'nodes' || level.value === 'arrange') back()
    else emit('close')
  }
}

/**
 * 菜单项横向键盘导航（参考 nodeMenuItems 的 Up/Down/Home/End 循环）。
 * 只处理**当前层级**里的直接按钮，子组里的按钮由子组自己接管。
 */
function onListKey(event: KeyboardEvent, target: HTMLElement) {
  const items = Array.from(target.querySelectorAll<HTMLElement>(':scope > li > .menuButton:not(:disabled)'))
  if (!items.length) return
  const index = items.indexOf(document.activeElement as HTMLElement)
  if (event.key === 'ArrowDown') {
    event.preventDefault()
    items[(index + 1) % items.length]?.focus()
  } else if (event.key === 'ArrowUp') {
    event.preventDefault()
    items[(index - 1 + items.length) % items.length]?.focus()
  } else if (event.key === 'Home') {
    event.preventDefault()
    items[0]?.focus()
  } else if (event.key === 'End') {
    event.preventDefault()
    items[items.length - 1]?.focus()
  }
}

defineExpose({ place })
</script>

<template>
  <Teleport to="body">
    <Transition name="cn-glass-pop">
    <div v-if="open" ref="el" class="nodeMenu cn-glass" :style="style" @contextmenu.prevent @keydown.stop>
      <!-- ============ 画布添加节点 ============ -->
      <ul v-if="level === 'canvas'" class="menuEntries" role="menu" :aria-label="t('添加节点')" @keydown="onListKey($event, $event.currentTarget as HTMLElement)">
        <li v-for="item in CANVAS_MENU" :key="item.key" role="none">
          <button
            type="button"
            role="menuitem"
            class="menuButton"
            :disabled="readonly"
            @click="pickCanvasItem(item)"
          >
            <svg class="nodeGlyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path :d="item.icon" />
            </svg>
            <span class="menuLabel">{{ t(item.label) }}</span>
          </button>
        </li>
        <template v-for="group in extraGroups" :key="group.label">
          <li class="menuDivider" role="separator" />
          <li class="menuCaption" role="presentation">{{ t(group.label) }}</li>
          <li v-for="def in group.items" :key="def.type" role="none">
            <button type="button" role="menuitem" class="menuButton" :disabled="readonly" @click="pick(def.type)">
              <svg class="nodeGlyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path :d="def.icon" />
              </svg>
              <span class="menuLabel">{{ t(def.label) }}</span>
            </button>
          </li>
        </template>
      </ul>

      <!-- ============ 选区 ============ -->
      <ul v-else-if="level === 'selection'" class="menuEntries" role="menu" @keydown="onListKey($event, $event.currentTarget as HTMLElement)">
        <li>
          <button type="button" class="menuButton" @click="emit('openLibrary'); emit('close')">
            <CnIcon name="folders" :size="14" /><span class="menuLabel">{{ t('打开资产库') }}</span>
          </button>
        </li>
        <li>
          <button type="button" class="menuButton" :disabled="readonly" @click="emit('duplicate'); emit('close')">
            <CnIcon name="copy-plus" :size="14" /><span class="menuLabel">{{ t('创建副本') }}</span>
            <span class="menuHint">{{ t('{0} 个', String(selectedCount)) }}</span>
          </button>
        </li>
        <li>
          <button
            type="button"
            class="menuButton"
            :disabled="readonly || selectedCount < 2"
            @click="level = 'arrange'"
          >
            <CnIcon name="layout-grid" :size="14" /><span class="menuLabel">{{ t('整理选中节点') }}</span>
            <CnIcon class="menuArrow" name="chevron-right" :size="13" />
          </button>
        </li>
        <!--
          分组 / 解散。
          ⚠️ 这两项以前**模板里根本没有**：CanvasView 传了 `hasGroup`、绑了
          `@group` / `@ungroup`，但菜单没渲染按钮，所以用户右键选区只看到
          「添加到素材库 / 创建副本 / 整理选中节点 / 删除」，压根找不到分组入口。
          用户那句「请拆成几个分组，分组有问题」的真实感受就是这里 ——
          提示让拆，菜单里却没有分组。
        -->
        <li class="menuDivider" role="separator" />
        <li>
          <button
            type="button"
            class="menuButton"
            :disabled="readonly || selectedCount < 2"
            @click="emit('group'); emit('close')"
          >
            <CnIcon name="box-multiple" :size="14" /><span class="menuLabel">{{ t('放进分组') }}</span>
            <span class="menuHint">{{ t('{0} 个', String(selectedCount)) }}</span>
          </button>
        </li>
        <li v-if="hasGroup">
          <button type="button" class="menuButton" :disabled="readonly" @click="emit('ungroup'); emit('close')">
            <CnIcon name="box-multiple-2" :size="14" /><span class="menuLabel">{{ t('解散分组') }}</span>
          </button>
        </li>
        <li v-if="hasGroup" class="menuDivider" role="separator" />
        <li>
          <button type="button" class="menuButton isDanger" :disabled="readonly" @click="emit('remove'); emit('close')">
            <CnIcon name="trash" :size="14" /><span class="menuLabel">{{ t('删除选中节点') }}</span>
            <kbd>Del</kbd>
          </button>
        </li>
      </ul>

      <!-- ============ 选中整理（子级） ============ -->
      <ul v-else-if="level === 'arrange'" class="menuEntries" role="menu" @keydown="onListKey($event, $event.currentTarget as HTMLElement)">
        <li>
          <button type="button" class="menuButton" @click="back()">
            <CnIcon name="chevron-left" :size="14" /><span class="menuLabel">{{ t('返回') }}</span>
          </button>
        </li>
        <li class="menuDivider" role="separator" />
        <li>
          <button type="button" class="menuButton" @click="emit('arrangeSelection', 'horizontal'); emit('close')">
            <CnIcon name="layout-columns" :size="14" /><span class="menuLabel">{{ t('水平排列') }}</span>
          </button>
        </li>
        <li>
          <button type="button" class="menuButton" @click="emit('arrangeSelection', 'vertical'); emit('close')">
            <CnIcon name="layout-rows" :size="14" /><span class="menuLabel">{{ t('垂直排列') }}</span>
          </button>
        </li>
        <li>
          <button type="button" class="menuButton" @click="emit('arrangeSelection', 'grid'); emit('close')">
            <CnIcon name="grid" :size="14" /><span class="menuLabel">{{ t('宫格排列') }}</span>
          </button>
        </li>
        <li class="menuDivider" role="separator" />
        <li>
          <button type="button" class="menuButton" :disabled="readonly || selectedCount < 2" @click="emit('align', 'left')">
            <CnIcon name="arrow-move" :size="14" /><span class="menuLabel">{{ t('左对齐') }}</span>
          </button>
        </li>
        <li>
          <button type="button" class="menuButton" :disabled="readonly || selectedCount < 2" @click="emit('align', 'top')">
            <CnIcon name="arrow-move" :size="14" /><span class="menuLabel">{{ t('顶对齐') }}</span>
          </button>
        </li>
      </ul>

      <!-- ============ 空白处操作 ============ -->
      <ul v-else-if="level === 'actions'" class="menuEntries" role="menu" @keydown="onListKey($event, $event.currentTarget as HTMLElement)">
        <li>
          <button type="button" class="menuButton" :disabled="readonly" @click="emit('upload', 'image'); emit('close')">
            <CnIcon name="upload" :size="14" /><span class="menuLabel">{{ t('上传素材') }}</span>
          </button>
        </li>
        <li>
          <button
            type="button"
            class="menuButton"
            :disabled="readonly"
            @click="level = 'nodes'"
          >
            <CnIcon name="plus" :size="14" /><span class="menuLabel">{{ t('添加节点') }}</span>
            <CnIcon class="menuArrow" name="chevron-right" :size="13" />
          </button>
        </li>
        <li class="menuDivider" role="separator" />
        <li>
          <button type="button" class="menuButton" :disabled="!canUndo" @click="emit('undo'); emit('close')">
            <CnIcon name="arrow-back-up" :size="14" /><span class="menuLabel">{{ t('撤销') }}</span><kbd>Ctrl+Z</kbd>
          </button>
        </li>
        <li>
          <button type="button" class="menuButton" :disabled="!canRedo" @click="emit('redo'); emit('close')">
            <CnIcon name="arrow-forward-up" :size="14" /><span class="menuLabel">{{ t('重做') }}</span><kbd>Ctrl+⇧+Z</kbd>
          </button>
        </li>
        <li>
          <button type="button" class="menuButton" :disabled="!canPaste || readonly" @click="emit('paste'); emit('close')">
            <CnIcon name="clipboard" :size="14" /><span class="menuLabel">{{ t('粘贴') }}</span><kbd>Ctrl+V</kbd>
          </button>
        </li>
      </ul>

      <ul v-else-if="level === 'add'" class="menuEntries" role="menu" :aria-label="t('添加节点')" @keydown="onListKey($event, $event.currentTarget as HTMLElement)">
        <template v-for="group in groups" :key="group.label">
          <li class="menuCaption" role="presentation">{{ t(group.label) }}</li>
          <li v-for="def in group.items" :key="def.type" role="none">
            <button type="button" role="menuitem" class="menuButton" :disabled="readonly" @click="pick(def.type)">
              <svg class="nodeGlyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path :d="def.icon" />
              </svg>
              <span class="menuLabel">{{ t(def.label) }}</span>
            </button>
          </li>
        </template>
      </ul>

      <!-- ============ 添加节点（分组树） ============ -->
      <template v-else>
        <ul class="menuEntries" role="menu" @keydown="onListKey($event, $event.currentTarget as HTMLElement)">
          <li v-if="mode === 'port'">
            <div class="menuCaption">{{ t('接到这个端口') }}</div>
          </li>
          <li v-else>
            <button type="button" class="menuButton" @click="back()">
              <CnIcon name="chevron-left" :size="14" /><span class="menuLabel">{{ t('返回') }}</span>
            </button>
          </li>
          <li class="menuDivider" role="separator" />
          <template v-for="group in groups" :key="group.label">
            <!-- 单组多节点时也做成子级浮层：和参考一致，主菜单只列组名 -->
            <li class="hasChildItem">
              <button
                type="button"
                class="menuButton hasChild"
                :ref="(node) => setGroupButton(group.label, node)"
                :data-group="group.label"
                :class="{ expanded: openGroup === group.label }"
                :aria-expanded="openGroup === group.label"
                @mouseenter="onGroupHover(group.label)"
                @click="openGroupNow(group.label)"
                @keydown.right.prevent="openGroupNow(group.label)"
                @keydown.enter.prevent="toggleGroup(group.label)"
              >
                <CnIcon name="box-multiple" :size="14" /><span class="menuLabel">{{ t(group.label) }}</span>
                <span class="menuHint">{{ group.items.length }}</span>
                <CnIcon class="menuArrow" name="chevron-right" :size="13" />
              </button>

              <!--
                子组浮层必须 Teleport 到 body。
                ⚠️ 不能只写 position:fixed 留在这里 —— 祖先 .nodeMenu 上有
                `backdrop-filter: blur(18px)`，按 CSS 规范 backdrop-filter
                会**创建包含块**，fixed 于是变成相对 .nodeMenu 定位，
                left 写 860 实际落到 860+640=1500（1600 宽视口外），
                浮层飘出屏幕、命中测试落到画布上 → 点不着。
              -->
              <Teleport to="body">
                <Transition name="cn-glass-pop">
                <ul
                  v-if="openGroup === group.label"
                  :ref="(node) => { submenu = node as HTMLElement | null }"
                  class="menuEntries childMenu cn-glass"
                  data-cn-submenu
                  role="menu"
                  :style="{ left: subPos.left + 'px', top: subPos.top + 'px', maxHeight: subPos.maxHeight + 'px', transformOrigin: subPos.origin }"
                  @keydown="onListKey($event, $event.currentTarget as HTMLElement)"
                  @keydown.left.prevent="openGroup = ''"
                >
                  <li v-for="def in group.items" :key="def.type">
                    <button type="button" class="menuButton" :disabled="readonly" @click="pick(def.type)">
                      <svg class="nodeGlyph" viewBox="0 0 24 24" aria-hidden="true">
                        <path
                          :d="iconOf(def.type)"
                          fill="none"
                          stroke="currentColor"
                          stroke-width="1.6"
                          stroke-linecap="round"
                          stroke-linejoin="round"
                        />
                      </svg>
                      <span class="menuLabel">{{ t(def.label) }}</span>
                      <span v-if="def.hint" class="menuHint">{{ t(def.hint) }}</span>
                    </button>
                  </li>
                </ul>
                </Transition>
              </Teleport>
            </li>
          </template>
          <li v-if="!groups.length">
            <div class="menuCaption">{{ t('没有能接这个端口的节点') }}</div>
          </li>
        </ul>
      </template>
    </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.nodeMenu,
.childMenu {
  --cn-glass-radius: 34px;
  --cn-glass-blur: 20px;
  width: max-content;
  min-width: min(166px, calc(100vw - 16px));
  max-width: min(320px, calc(100vw - 16px));
  position: fixed;
  box-sizing: border-box;
  padding: 11px;
}

.nodeMenu {
  z-index: 3000;
}

.nodeMenu > .menuEntries {
  max-height: min(480px, calc(100dvh - 40px));
  border-radius: 22px;
}

.menuEntries {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 0;
  padding: 0;
  overflow-x: hidden;
  overflow-y: auto;
  overscroll-behavior: contain;
  list-style: none;
}

li {
  list-style: none;
}

.menuButton {
  display: flex;
  box-sizing: border-box;
  align-items: center;
  gap: 10px;
  width: 100%;
  min-width: 0;
  max-width: min(320px, calc(100vw - 16px));
  height: 36px;
  padding: 0 9px;
  border: 0;
  border-radius: 999px;
  background: transparent;
  color: var(--cn-text);
  font: inherit;
  font-size: 13px;
  line-height: 1.2;
  text-align: left;
  cursor: pointer;
}

.menuButton:hover:not(:disabled),
.menuButton:focus-visible,
.menuButton.expanded {
  background: color-mix(in srgb, var(--cn-text) 9%, transparent);
}

.menuButton:focus-visible {
  outline-offset: -2px;
}

.menuButton:disabled {
  opacity: 0.36;
  cursor: not-allowed;
}

.menuButton.isDanger:hover:not(:disabled) {
  background: color-mix(in srgb, var(--cn-danger) 16%, transparent);
  color: var(--cn-danger);
}

.menuLabel {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.menuHint {
  flex: none;
  color: var(--cn-dim);
  font-size: 10px;
  white-space: nowrap;
}

.menuButton:hover .menuHint {
  color: var(--cn-muted);
}

.menuArrow {
  flex: none;
  color: var(--cn-dim);
}

.menuButton:hover .menuArrow,
.menuButton.expanded .menuArrow {
  color: var(--cn-text);
}

.menuDivider {
  height: 1px;
  margin: 4px 8px;
  background: var(--cn-card-border);
}

.menuCaption {
  display: flex;
  align-items: center;
  height: 28px;
  padding: 0 8px;
  color: var(--cn-muted);
  font-size: 12px;
  font-weight: 500;
  letter-spacing: 0;
}

kbd {
  flex: none;
  margin-left: 8px;
  padding: 0 4px;
  border-radius: 4px;
  background: color-mix(in srgb, var(--cn-text) 9%, transparent);
  color: var(--cn-dim);
  font-family: inherit;
  font-size: 10px;
  line-height: 16px;
}

.menuButton:hover kbd {
  background: color-mix(in srgb, var(--cn-accent) 22%, transparent);
  color: var(--cn-accent);
}

.nodeGlyph {
  flex: none;
  width: 14px;
  height: 14px;
}

/* ---------- 子组浮层 ---------- */

.childMenu {
  /*
    ⚠️ position:fixed 是**为了逃开滚动容器裁剪**，不是随手选的。
    放在 .menuEntries（overflow-y:auto）里用 absolute + left:100% 时，
    浮层会被裁掉且命中测试穿透到画布（详见 script 里 subPos 的注释）。
    fixed + 现算 left/top 后，浮层不再属于任何 overflow 容器，
    坐标由 placeSubmenu() 按父按钮的 getBoundingClientRect 给出。
    z-index 要比菜单本体高一层（Teleport 到 body，层级是独立的）。
  */
  z-index: 3001;
}

/* 参考项目 ::global(.nodeChildMenu::before) 同款：左侧 8px 透明缓冲，
   鼠标从父项斜着移进子面板时不会因为穿过缝隙而收起。 */
.childMenu::before {
  position: absolute;
  top: 0;
  bottom: 0;
  left: -8px;
  width: 8px;
  content: '';
}

/* 子组浮层定位由 placeSubmenu() 现算（fixed），这里不再靠 li 相对定位。 */
</style>
