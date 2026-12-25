/**
 * 2 代画布的节点卡片。
 *
 * 一个节点上同时有「输入口（左侧，按接受的类型各一个）」和「输出口（右侧，一个）」，
 * 这是 Tago 式画布的最小闭环：拖出去建下游、拖进来接上游，连线即输入。
 *
 * 卡片只负责渲染与就地编辑，**不做**任何坐标运算/连线判定：
 * 拖动与拖线都要 pan/zoom 换算，交给 CanvasView 统一处理（否则每张卡各算一套，
 * 缩放一改就对不上）。这里只把事件原样抛出去。
 */
<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import type { CanvasNode } from '@/types'
import { metaOf } from '@/canvas/kinds'
import { mediaUrl } from '@/utils/media'
import { videoResolutions, videoDurationBounds, videoRate, generationRate, estimateTextCredits, estimateCallCredits, resolveVideoResolution } from '@/utils/shot-core'
import {
  capResolutions,
  generationCatalog,
  canvasImageModel as imageModel,
  textMaxTokens,
  canvasTextModel as textModel,
  videoCatalog,
  canvasVideoModel as videoModel,
  videoModels,
  canvasVideoResolution as videoResolution,
  modelLabel,
  type ModelKind,
} from '@/config/studio'
import { t } from '@/i18n'

const props = defineProps<{
  node: CanvasNode
  selected: boolean
  /** 该节点正在被哪个任务的哪一项执行（null 表示空闲） */
  runningStatus?: string
  /** 正在从它拖线 */
  linking: boolean
  /** 是否只读（归档项目 / 任务执行中） */
  readonly: boolean
  /** 可选模型列表（按能力分：text / image / video） */
  textModels?: string[]
  imageModels?: string[]
  videoModels?: string[]
  /**
   * 左边接了几条线。
   *
   * 合成节点靠它告诉用户「现在接了几段」，否则一个空节点和一个接了 5 段的
   * 节点长得一模一样，用户只能靠连线自己数。卡片只负责显示，数线是画布的事
   * （卡片不持有 board，也不该有坐标/连线知识）。
   */
  inCount?: number
  /**
   * 分组里装了几个节点。
   *
   * 空分组看起来就是个半透明框，用户不知道它「有没有生效」——拖了节点进去
   * 也看不出变化。显示成员数能立刻确认「装进去了」。
   */
  members?: number
  /**
   * 上游文本节点给的内容（画布算好传进来）。
   *
   * 后端跑的时候会把上游文本拼进提示词，但用户在画布上看不见这件事 ——
   * 有值时卡片上会出现「用上游文本填充」按钮，点一下就把文字写进提示词框，
   * 变成可见、可编辑的内容。空串表示左边没有文本节点，按钮不出现。
   */
  upstreamText?: string
  /**
   * 分组是否已折叠。
   *
   * 折叠状态存在节点的 data 里（由画布决定），卡片只按它切文案 ——
   * 卡片不该持有「哪些节点该隐藏」的知识，那是画布的 renderNodes 该干的事。
   */
  collapsed?: boolean
  /**
   * 分组内的成员缩略（由画布算好传进来）。
   *
   * 用户口径：「在分组里面节点就会缩小在分组节点里面显示，然后分组节点可以
   * 展开和收缩」。收起之后如果只剩一句「组内 3 个节点」，用户就得凭记忆猜
   * 这组装了什么，只能反复展开确认 —— 那和不做折叠没区别。
   * 所以收起时在分组框里铺一排缩略小卡：看得见装了什么，又只占一个框。
   *
   * 卡片不碰 board：图/文/类型全部由画布摘好，这里只画。
   */
  memberTiles?: Array<{ id: string; kind: string; label: string; image: string; text: string }>
}>()

const emit = defineEmits<{
  (e: 'select', ev: PointerEvent): void
  (e: 'dragStart', ev: PointerEvent): void
  (e: 'portStart', ev: PointerEvent, port: 'text' | 'image' | 'video' | 'audio'): void
  (e: 'touch'): void
  (e: 'run'): void
  (e: 'duplicate'): void
  (e: 'remove'): void
  (e: 'open', url: string): void
  /** 分组右下角的拉伸手柄：坐标换算由画布做，卡片只把事件抛出去 */
  (e: 'resizeStart', ev: PointerEvent): void
  /** 把上游文本填进本节点的提示词（同步按钮） */
  (e: 'syncText'): void
  /** 分组改名：把新标题交回画布写进 node.title（卡片不直接改 props） */
  (e: 'rename', title: string): void
  /** 分组折叠/展开 */
  (e: 'toggleFold'): void
  /** 解散分组：成员留在画布上并恢复原始尺寸，只删掉这个框 */
  (e: 'ungroup'): void
}>()

const meta = computed(() => metaOf(props.node.kind))
const legacy = computed(() => !!props.node.type)
const data = computed(() => props.node.data || {})
const width = computed(() => props.node.width || meta.value?.width || 260)

const status = computed(() => props.runningStatus || data.value.status || '')
const statusLabel = computed(() => {
  switch (status.value) {
    case 'queued':
      return t('排队中')
    case 'running':
      return t('生成中')
    case 'completed':
      return t('已完成')
    case 'failed':
      return t('失败')
    case 'skipped':
      return t('已跳过')
    default:
      return ''
  }
})

/** 输入端口的类型列表（顺序即左侧端点的纵向排布顺序） */
const inTypes = computed(() => meta.value?.in || [])
const title = computed(() => props.node.title || meta.value?.label || t('未命名节点'))

function portTop(i: number) {
  return 38 + i * 22
}

/** 当前节点能用哪个模型下拉（用户口径：图片 / 视频 / 文本三种） */
const modelKind = computed<'text' | 'image' | 'video' | ''>(() => {
  switch (props.node.kind) {
    case 'text':
      return 'text'
    case 'image':
    case 'imageEdit':
    case 'storyboard':
    case 'cover':
      return 'image'
    case 'video':
      return 'video'
  }
  return ''
})

const modelOptions = computed<string[]>(() => {
  const list =
    modelKind.value === 'text'
      ? props.textModels || []
      : modelKind.value === 'image'
        ? props.imageModels || []
        : modelKind.value === 'video'
          ? props.videoModels || []
          : []
  const cur = String(data.value.model || '')
  const out = [...new Set(list.filter(Boolean))]
  if (cur && !out.includes(cur)) out.unshift(cur)
  return out
})

/** 下拉文案：有别名显示别名，value 仍是原模型 ID。 */
function optionLabel(id: string) {
  return modelKind.value ? modelLabel(modelKind.value as ModelKind, id) : id
}

const imageSrc = computed(() => mediaUrl(data.value.imageUrl as string | undefined))
const videoSrc = computed(() => mediaUrl(data.value.videoUrl as string | undefined))
const cells = computed(() => (data.value.cells as Array<{ url: string }> | undefined) || [])
const versions = computed(() => (data.value.versions as Array<Record<string, unknown>> | undefined) || [])

/**
 * 视频节点这一格实际会用哪个模型。
 *
 * data.model 留空 = 「用站点默认模型」，所以候选清晰度必须按**运行时真正会用的
 * 那个模型**算，不能按空串算 —— 空串在 videoResolutions 里落到兜底的
 * 720p/1080p，而站点默认若是 cdance-mini 就只能 480p/720p，
 * 用户会在下拉里看到 1080p、点运行却被后端 400 打回。
 */
const effectiveVideoModel = computed(() => String(data.value.model || videoModel.value || ''))

/**
 * 视频节点可选的清晰度。
 *
 * 和整剧 / 逐集完全同源：先按模型能力（videoResolutions），再按套餐上限
 * （capResolutions）。不在这里另写一张表 —— 另写一张必然和后端白名单对不上。
 */
const resolutionOptions = computed<string[]>(() =>
  props.node.kind === 'video' ? capResolutions(videoResolutions(effectiveVideoModel.value)) : [],
)

/** 视频时长区间同样按当前模型能力算，HappyWan 后台配到 45 秒时不能再卡 30。 */
const durationBounds = computed(() => {
  const bounds = videoDurationBounds(effectiveVideoModel.value)
  return { min: Math.max(1, bounds.min), max: Math.max(1, bounds.max) }
})

/**
 * 模型换了之后把已存的清晰度收敛回合法档位。
 *
 * 不收敛的话 select 会留一个该模型不支持的值（浏览器把 selectedIndex 打成 -1，
 * 下拉看起来是空白），而且这个值会被原样写进 target 送去报价和执行 ——
 * 后端 CheckJobModels 直接 400。所以这里是「改模型」这一个动作的完整语义：
 * 换模型 + 顺手把清晰度挪到最近的合法档。
 */
function convergeResolution() {
  if (props.node.kind !== 'video') return
  const list = resolutionOptions.value
  if (!list.length) return
  const cur = String(data.value.resolution || '')
  if (cur && list.includes(cur)) return
  const fallback = videoResolution.value && list.includes(videoResolution.value) ? videoResolution.value : list[0]
  // 即便画布处于只读（任务运行中），也要把缺失的清晰度补成一个该模型的合法档。
  // 否则 select 会留空（浏览器把 selectedIndex 打成 -1），这一格视频既不显示
  // 单价、报价时还会拿空值去匹配 —— 用户看到的就是「积分不计算」。
  // 这里只是把空值补成默认档，不改动用户已经选过的值。
  if (fallback && fallback !== cur) data.value.resolution = fallback
}

/** 模型候选里只有一项时也算「换过」：先跑一次，保证新建节点就有合法清晰度 */
watch(
  () => [modelKind.value, String(data.value.model || ''), videoModel.value, videoModels.value.length].join('|'),
  () => convergeResolution(),
  { immediate: true },
)

/** 换模型后把已填时长收敛回该模型区间，避免 45 秒留在只支持 15 秒的模型上。 */
watch(
  () => [effectiveVideoModel.value, durationBounds.value.min, durationBounds.value.max].join('|'),
  () => {
    if (props.node.kind !== 'video') return
    const current = Number(data.value.duration || 0)
    if (!Number.isFinite(current) || current <= 0) return
    const next = Math.min(durationBounds.value.max, Math.max(durationBounds.value.min, current))
    if (next !== current) data.value.duration = next
  },
  { immediate: true },
)

/**
 * 这一格视频大概要花多少积分。
 *
 * 用户口径：「积分消耗都是要计算的，文本、图片和视频的计算都是和整剧模式和
 * 逐集模式是一样的」。整剧 / 逐集在分镜工作台里用同一张 /config 的
 * videoCatalog 算「N 积分/秒 · 本段约 M 积分」，画布这边必须同源：
 * 同样的 model + resolution + workspace=canvas 走同一张表，
 * 否则用户在两个页面看到的价不一样，会以为画布在乱扣。
 *
 * 拿不到计价行时返回 null —— 显示「未配置」而不是「0 积分」，
 * 免得用户以为免费（后端报价会在入队时拦下来）。
 */
const videoCost = computed(() => {
  if (props.node.kind !== 'video') return null
  const secs = Number(data.value.duration || 0)
  if (!secs || secs <= 0) return null
  const model = effectiveVideoModel.value
  const resolution = resolveVideoResolution(model, String(data.value.resolution || ''), videoResolution.value)
  const rate = videoRate(videoCatalog.value, model, resolution, 'canvas')
  if (!rate) return null
  const per = Number(rate.creditsPerSecond || 0)
  const call = Number(rate.creditsPerCall || 0)
  return {
    perSecond: per,
    total: Math.round(call + per * secs),
  }
})

/**
 * 这一格文本大概要花多少积分。
 *
 * 与整剧 / 逐集同一口径：文本按 token 计价（creditsPerCall + 输入/输出千 token）。
 * 画布文本节点在后端走 pricingKind=rewrite（见 billing.QuoteJob 的 text 分支），
 * 所以这里也只能查 rewrite 的规则 —— 查别的类目会拿到别的价。
 *
 * 模型留空 = 用站点默认文本模型（和视频那边的 effectiveVideoModel 一个道理）。
 */
const textCost = computed(() => {
  if (props.node.kind !== 'text') return null
  const model = String(data.value.model || '') || textModel.value
  if (!model) return null
  const rate = generationRate(generationCatalog.value, 'rewrite', model, 'canvas')
  const promptChars = String(data.value.prompt || '').length
  const total = estimateTextCredits(rate, promptChars, textMaxTokens.value)
  if (!total) return null
  return { total, model, free: total <= 0 }
})

/**
 * 图片 / 封面 / 分镜图 / 图片编辑这几类都是「按次」计价，
 * 统一走这一条，差别只在查哪个类目：
 *
 *   image / imageEdit / cover / storyboard → image（封面也是出一张图）
 *
 * 配音（audio）节点已在 2026-11-20 下线，不再有 speech 计价。
 *
 * 为什么 imageEdit 也查 image：后端 TaskKindOf 把 imageEdit 归到 image 能力，
 * 报价按 image 规则算，前端另查一个类目就会出现「卡片说 44、实际扣 50」。
 */
const callCost = computed(() => {
  const kind = props.node.kind
  let pricingKind = ''
  if (kind === 'image' || kind === 'imageEdit' || kind === 'cover' || kind === 'storyboard') {
    pricingKind = 'image'
  } else {
    return null
  }
  // 图片节点有模型下拉，留空表示用站点默认图片模型。
  const model = String(data.value.model || '') || imageModel.value
  if (!model) return null
  const rate = generationRate(generationCatalog.value, pricingKind, model, 'canvas')
  const total = estimateCallCredits(rate, 0)
  if (!total) return null
  return { total, model, perCall: Number(rate?.creditsPerCall || 0) }
})

/** 合成节点左侧接了几段（由画布算好传进来，卡片不碰连线）。 */
const timelineInputCount = computed(() => Math.max(0, props.inCount || 0))

/** 分组里装了几个节点（同样由画布算）。 */
const groupMembers = computed(() => Math.max(0, props.members || 0))

/** 收起时显示在分组框里的成员缩略（最多 8 个，多出来的用「+N」表示）。 */
const memberTiles = computed(() => (props.memberTiles || []).slice(0, 8))
const memberOverflow = computed(() => Math.max(0, (props.memberTiles || []).length - 8))

/**
 * 分组卡片的实际高度。
 *
 * 收起时不能再沿用展开时的 height —— 那会留下一大片空白框，占着画布却什么
 * 都不显示（用户会以为「收起坏了」）。有缩略时给一行缩略 + 标题的高度，
 * 空组就只留一条标题栏。
 */
const groupHeight = computed(() => {
  if (props.node.kind !== 'group') return 0
  if (!props.collapsed) return props.node.height || meta.value?.height || 300
  return memberTiles.value.length ? 44 + 58 : 40
})

/** 有上游文本才显示同步按钮（空串 = 左边没有文本节点）。 */
const hasUpstreamText = computed(() => !!(props.upstreamText || '').trim())

/** 结果里的时间是「哪一次跑出来的」，给用户一个「这份不是新的」的判据 */
const resultAt = computed(() => {
  const last = versions.value[versions.value.length - 1]
  const at = last?.createdAt
  if (typeof at !== 'string' || !at) return ''
  const d = new Date(at)
  if (Number.isNaN(d.getTime())) return ''
  return `${d.getMonth() + 1}/${d.getDate()} ${String(d.getHours()).padStart(2, '0')}:${String(
    d.getMinutes(),
  ).padStart(2, '0')}`
})

function markDirty() {
  emit('touch')
}

// ---------- 分组改名 ----------

const editingTitle = ref(false)
const titleDraft = ref('')
const titleInputEl = ref<HTMLInputElement | null>(null)

async function beginTitleEdit() {
  if (props.readonly || props.node.kind !== 'group') return
  titleDraft.value = props.node.title || ''
  editingTitle.value = true
  await nextTick()
  titleInputEl.value?.focus()
  titleInputEl.value?.select()
}

function commitTitle() {
  if (!editingTitle.value) return
  editingTitle.value = false
  const next = titleDraft.value.trim()
  // 清空等于「不想改名」，保留原名 —— 让分组变成无标题只是丢信息，
  // 用户下次找不到这一组。
  if (!next || next === (props.node.title || '')) return
  emit('rename', next)
}

function cancelTitle() {
  editingTitle.value = false
  titleDraft.value = props.node.title || ''
}
</script>

<template>
  <div
    class="cv-node"
    :class="{
      'is-selected': selected,
      'is-linking': linking,
      'is-running': status === 'running' || status === 'queued',
      'is-failed': status === 'failed',
      'is-legacy': legacy,
      'is-group': node.kind === 'group',
    }"
    :style="{
      width: width + 'px',
      '--cv-kind': meta?.color || 'var(--cv-border-strong)',
      ...(node.kind === 'group' ? { height: groupHeight + 'px' } : {}),
    }"
    :data-node-id="node.id"
    :data-kind="node.kind"
    @pointerdown="emit('select', $event)"
  >
    <header class="cv-node-head" @pointerdown="!readonly && emit('dragStart', $event)">
      <span class="cv-node-dot" />
      <!-- 分组标题双击改名。
           为什么不给所有节点都加：非分组节点的标题是「这个节点干什么」的类型名
           （文本/图片/合成），改名只会让人误以为是另一类节点；分组是用户自己
           画的框，叫「第一集素材」「林晚相关」是真实需求。
           用双击而不是单击：单击已经被「选中/拖动」占用了，抢过来会让拖分组变别扭。 -->
      <input
        v-if="node.kind === 'group' && editingTitle"
        ref="titleInputEl"
        v-model="titleDraft"
        class="cv-node-title is-editing"
        :disabled="readonly"
        @pointerdown.stop
        @click.stop
        @keydown.enter.prevent="commitTitle()"
        @keydown.esc.prevent="cancelTitle()"
        @blur="commitTitle()"
      />
      <span
        v-else
        class="cv-node-title"
        :class="{ 'is-editable': node.kind === 'group' && !readonly }"
        :title="node.kind === 'group' && !readonly ? t('双击可以改名') : title"
        @dblclick.stop="node.kind === 'group' && beginTitleEdit()"
        >{{ title }}</span
      >
      <span v-if="statusLabel" class="cv-node-status" :class="'is-' + status">{{ statusLabel }}</span>
      <!-- 分组折叠：折叠后组内节点整体隐藏、只留这一个框。
           多个分组时（第一集素材/第二集素材），展开着满屏都是卡片，
           折叠是唯一能把画布看清的办法。 -->
      <button
        v-if="node.kind === 'group' && !legacy"
        class="cv-node-fold"
        type="button"
        :title="collapsed ? t('展开这一组') : t('收起这一组')"
        @pointerdown.stop
        @click.stop="emit('toggleFold')"
      >
        {{ collapsed ? t('展开') : t('收起') }}
      </button>
      <!-- 解散分组：把框去掉，里面的节点全部留在原地、恢复原始大小。
           以前只有「删分组」—— 删框后成员虽然留着，但缩放也复位了，用户常常
           以为「我删的是节点」。这里是明确的「只拆框、不删内容」，
           Ctrl+Shift+G 也能触发。 -->
      <button
        v-if="node.kind === 'group' && !legacy && !readonly"
        class="cv-node-fold cv-node-ungroup"
        type="button"
        :title="t('解散分组：只去掉这个框，里面的节点留在画布上')"
        @pointerdown.stop
        @click.stop="emit('ungroup')"
      >
        {{ t('解散') }}
      </button>
      <button
        v-if="!readonly && (node.kind && node.kind !== 'group')"
        class="cv-node-run"
        type="button"
        :disabled="status === 'running' || status === 'queued'"
        :title="t('只运行这一个节点，上游直接用已有结果')"
        @pointerdown.stop
        @click.stop="emit('run')"
      >
        {{ status === 'running' || status === 'queued' ? t('执行中') : t('运行') }}
      </button>
    </header>

    <!-- 老卡片（1 代 note/asset/shot）：只读展示，保持旧画布可用 -->
    <template v-if="legacy">
      <div class="cv-legacy-body">
        <p v-if="node.type === 'note'">{{ node.text || t('空笔记') }}</p>
        <p v-else class="cv-legacy-ref">
          {{ node.type === 'asset' ? t('引用资产') : t('引用镜头') }} · {{ node.ref || '—' }}
        </p>
      </div>
    </template>

    <!-- 2 代节点 -->
    <template v-else>
      <div class="cv-node-body">
        <textarea
          v-if="node.kind === 'text'"
          v-model="data.prompt as string"
          class="cv-input cv-prompt"
          rows="3"
          :placeholder="meta?.hint"
          :disabled="readonly"
          @input="markDirty()"
          @pointerdown.stop
        />
        <div v-if="node.kind === 'text'" class="cv-text-result">
          <span v-if="!data.text" class="cv-empty">{{ t('运行后这里会显示 AI 写出的正文') }}</span>
          <pre v-else>{{ data.text }}</pre>
        </div>
        <!-- 文本积分预估：按 token 计价，和整剧 / 逐集同一套规则（rewrite 类目）。
             不显示的话用户会以为文本节点免费，实际每次生成都在扣。 -->
        <p v-if="textCost" class="cv-node-hint" data-cost="text">
          {{ t('约 {0} 积分（按文本 token 估算，实际以提交时报价为准）', String(textCost.total)) }}
        </p>

        <template v-else-if="node.kind === 'image' || node.kind === 'imageEdit'">
          <textarea
            v-model="data.prompt as string"
            class="cv-input cv-prompt"
            rows="2"
            :placeholder="meta?.hint"
            :disabled="readonly"
            @input="markDirty()"
            @pointerdown.stop
          />
          <div class="cv-media">
            <img
              v-if="imageSrc"
              :src="imageSrc"
              alt=""
              draggable="false"
              @click.stop="emit('open', imageSrc)"
            />
            <div v-else class="cv-empty">
              <span>{{ node.kind === 'imageEdit' ? t('连一张图到左边，运行后显示编辑结果') : t('运行后显示图片') }}</span>
            </div>
          </div>
          <!-- 图片按次计价：这里显示的是单张的成本（封面/分镜图同理）。 -->
          <p v-if="callCost" class="cv-node-hint" data-cost="image">
            {{ t('约 {0} 积分（每张）', String(callCost.total)) }}
          </p>
        </template>

        <template v-else-if="node.kind === 'video'">
          <textarea
            v-model="data.prompt as string"
            class="cv-input cv-prompt"
            rows="2"
            :placeholder="meta?.hint"
            :disabled="readonly"
            @input="markDirty()"
            @pointerdown.stop
          />
          <div class="cv-media">
            <video v-if="videoSrc" :src="videoSrc" controls playsinline preload="metadata" @pointerdown.stop />
            <img
              v-else-if="data.lastFrame"
              :src="mediaUrl(data.lastFrame as string)"
              alt=""
              draggable="false"
              @click.stop="emit('open', mediaUrl(data.lastFrame as string))"
            />
            <div v-else class="cv-empty"><span>{{ t('运行后显示视频；有上游图时以它为画面起点') }}</span></div>
          </div>
          <div class="cv-node-row">
            <label>{{ t('时长') }}</label>
            <input
              v-model.number="data.duration as number"
              class="cv-input"
              type="number"
              :min="durationBounds.min"
              :max="durationBounds.max"
              :disabled="readonly"
              @change="markDirty()"
              @pointerdown.stop
            />
            <span class="cv-unit">{{ t('秒') }}</span>
          </div>
          <!-- 清晰度：候选按当前模型能力算，再按套餐上限收窄。
               和分镜工作台共用同一份 videoResolutions / capResolutions，
               不在这里另写一张表 —— 另写一张必然与后端白名单对不上，
               用户能选到一个保存时才被 409 打回的档位。 -->
          <div v-if="resolutionOptions.length" class="cv-node-row">
            <label>{{ t('清晰度') }}</label>
            <select
              v-model="data.resolution as string"
              class="cv-input cv-select"
              :disabled="readonly"
              @change="markDirty()"
              @pointerdown.stop
            >
              <option v-for="r in resolutionOptions" :key="r" :value="r">{{ r.toUpperCase() }}</option>
            </select>
          </div>
          <!-- 单价与预估：和分镜工作台同一张价目表、同一个 workspace=canvas，
               目的就是「两个页面看到的价必须一样」。 -->
          <p v-if="videoCost" class="cv-node-hint">
            {{ t('约 {0} 积分（{1} 积分/秒 × {2} 秒）', String(videoCost.total), String(videoCost.perSecond), String(data.duration || 0)) }}
          </p>
        </template>

        <!-- 配音节点已下线（2026-11-20）。
             老画布里还有 audio 节点，数据不删（删了等于替用户丢内容），
             但也不给任何可操作入口 —— 只留一句说明，让它看起来是「已停用」
             而不是「画布坏了、节点变空白」。 -->
        <template v-else-if="node.kind === 'audio'">
          <div class="cv-empty">
            <span>{{ t('配音节点已停用') }}</span>
            <small>{{ t('现在统一使用视频模型自带的声音，不做后期配音合成。') }}</small>
          </div>
        </template>

        <!-- 封面图：整集主视觉。产物同样走图片能力，格数固定 1。 -->
        <template v-else-if="node.kind === 'cover' || node.kind === 'storyboard'">
          <textarea
            v-model="data.prompt as string"
            class="cv-input cv-prompt"
            rows="2"
            :placeholder="meta?.hint"
            :disabled="readonly"
            @input="markDirty()"
            @pointerdown.stop
          />
          <div class="cv-media">
            <img
              v-if="imageSrc"
              :src="imageSrc"
              alt=""
              draggable="false"
              @click.stop="emit('open', imageSrc)"
            />
            <div v-else-if="cells.length" class="cv-cells">
              <img v-for="(c, i) in cells" :key="i" :src="mediaUrl(c.url)" alt="" draggable="false" />
            </div>
            <div v-else class="cv-empty">
              <span>{{ node.kind === 'cover' ? t('运行后显示整集封面') : t('运行后显示分镜格') }}</span>
            </div>
          </div>
          <p v-if="callCost" class="cv-node-hint" data-cost="cover">
            {{ t('约 {0} 积分（每张）', String(callCost.total)) }}
          </p>
        </template>

		<!-- 多轨时间线：多个上游视频 → 一条成片 -->
		<template v-else-if="node.kind === 'timeline'">
          <div class="cv-media">
            <video v-if="videoSrc" :src="videoSrc" controls playsinline preload="metadata" @pointerdown.stop />
            <div v-else class="cv-empty">
              <span>{{ t('把视频节点接到左边（可接多条），点「运行」打开多轨时间线') }}</span>
            </div>
          </div>
          <p class="cv-group-hint">
            {{ t('接了几个片段：{0}', String(timelineInputCount)) }}
          </p>
          <p class="cv-group-hint">{{ t('连线上带数字的圆点就是拼接顺序，点它可以把这一段往后挪一位。') }}</p>
        </template>

        <template v-else-if="node.kind === 'group'">
          <p v-if="!collapsed" class="cv-group-hint">
            {{ t('分组只做组织，不能单独运行。把节点拖进框里就归到这一组，拖出去就离组；把一个分组拖进另一个分组就是多级分组。双击标题可以改名，点「解散」只拆框、不删内容。') }}
          </p>
          <p class="cv-group-hint is-count">
            {{ groupMembers ? t('组内 {0} 个节点', String(groupMembers)) : t('这个分组还是空的') }}
            <template v-if="collapsed && groupMembers"> · {{ t('已收起') }}</template>
          </p>
          <!-- 收起后的成员缩略：只看这一排就知道组里装了什么，不用反复展开。
               空组不渲染这一排（会只剩一条空白边）。 -->
          <div v-if="collapsed && memberTiles.length" class="cv-group-tiles" data-group-tiles>
            <div
              v-for="tile in memberTiles"
              :key="tile.id"
              class="cv-group-tile"
              :class="'is-' + tile.kind"
              :title="tile.label"
              :data-member-id="tile.id"
            >
              <img v-if="tile.image" :src="tile.image" alt="" draggable="false" />
              <span v-else class="cv-group-tile-ph">{{
                tile.text ? tile.text.slice(0, 8) : tile.label.slice(0, 2)
              }}</span>
              <small>{{ tile.label }}</small>
            </div>
            <span v-if="memberOverflow" class="cv-group-tile-more">+{{ memberOverflow }}</span>
          </div>
        </template>
      </div>

      <!-- 上游内容同步：只要左边有能提供文字的上游就出现（文本节点正文，
           或者图片/视频/配音节点自己写的画面描述）。
           不加这个入口，「文本连到图片」「图片连到视频」对用户都是一条看不见的线 ——
           后端确实拼了提示词，但画布上没有任何变化，看起来就像没生效。 -->
      <div v-if="!legacy && hasUpstreamText && !readonly && meta?.in.includes('text')" class="cv-node-row cv-node-sync">
        <button type="button" class="cv-sync-btn" :title="t('把左边上游节点的内容填进本节点提示词')" @pointerdown.stop @click.stop="emit('syncText')">
          {{ t('用上游内容填充提示词') }}
        </button>
      </div>

      <!-- 模型下拉：图片 / 视频 / 文本三种节点各自选自己的模型。
           放在提示词下面而不是头部，是因为它属于「这次怎么生成」的参数，
           和时长、音色是一类东西。 -->
      <div v-if="!legacy && modelKind" class="cv-node-row cv-node-model">
        <label>{{ t('模型') }}</label>
        <select
          v-model="data.model as string"
          class="cv-input cv-select"
          :disabled="readonly"
          :title="t('留空用站点默认模型')"
          @change="markDirty()"
          @pointerdown.stop
        >
          <option value="">{{ t('默认模型') }}</option>
          <option v-for="m in modelOptions" :key="m" :value="m">{{ optionLabel(m) }}</option>
        </select>
      </div>

      <footer v-if="data.error || resultAt" class="cv-node-foot">
        <span v-if="data.error" class="cv-node-error" :title="data.error as string">{{ data.error }}</span>
        <span v-else class="cv-node-time">{{ resultAt }}</span>
      </footer>
    </template>

    <!-- 端口 -->
    <template v-if="!legacy && node.kind !== 'group'">
      <button
        v-for="(pt, i) in inTypes"
        :key="'in-' + pt"
        class="cv-port is-in"
        :class="'is-' + pt"
        type="button"
        :style="{ top: portTop(i) + 'px' }"
        :title="t('接入 {0}', t(pt))"
        :data-in-type="pt"
        @pointerdown.stop
      />
      <button
        v-if="meta && meta.out.length"
        class="cv-port is-out"
        :class="'is-' + meta.out[0]"
        type="button"
        :title="t('从这里拖出，可创建下游节点')"
        :data-out-type="meta.out[0]"
        @pointerdown.stop="emit('portStart', $event, meta.out[0] as 'text' | 'image' | 'video' | 'audio')"
      />
    </template>

    <div v-if="selected && !readonly" class="cv-node-tools" @pointerdown.stop>
      <button type="button" :title="t('复制节点')" @click.stop="emit('duplicate')">⧉</button>
      <button type="button" :title="t('删除节点')" @click.stop="emit('remove')">✕</button>
    </div>

    <!-- 分组的右下角拉伸手柄：分组框大小决定「多大范围算在这一组」，
         没有手柄就只能用默认尺寸，装不下第二排节点。 -->
    <div
      v-if="node.kind === 'group' && !readonly && !collapsed"
      class="cv-group-resize"
      :title="t('拖动调整分组大小')"
      @pointerdown.stop="emit('resizeStart', $event)"
    />
  </div>
</template>

<style scoped>
.cv-node {
  position: absolute;
  border: 1px solid var(--cv-border);
  border-radius: var(--cv-radius);
  background: var(--cv-panel);
  box-shadow: var(--cv-shadow-soft);
  overflow: visible;
  cursor: default;
  transition: border-color 0.15s, box-shadow 0.15s;
  user-select: none;
}
.cv-node.is-selected {
  border-color: var(--cv-kind);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--cv-kind) 35%, transparent), var(--cv-shadow);
}
.cv-node.is-linking {
  border-style: dashed;
  border-color: var(--cv-warn);
}
.cv-node.is-failed {
  border-color: var(--cv-danger);
}
.cv-node.is-group {
  background: color-mix(in srgb, var(--cv-panel) 70%, transparent);
  border-style: dashed;
}
.cv-node.is-legacy {
  opacity: 0.86;
}
/* 分组标题可改名：给一点「这是可编辑的」暗示，但不要做成输入框的样子，
   否则整张画布看起来像一堆表单。 */
.cv-node-title.is-editable {
  cursor: text;
}
.cv-node-title.is-editable:hover {
  text-decoration: underline dotted;
  text-underline-offset: 3px;
}
.cv-node-title.is-editing {
  flex: 1;
  min-width: 0;
  height: 22px;
  padding: 0 6px;
  border-radius: 5px;
  border: 1px solid var(--cv-border-strong);
  background: var(--cv-bg);
  color: var(--cv-text);
  font-size: 12px;
  font-weight: 600;
}
.cv-node-fold {
  flex: none;
  height: 20px;
  padding: 0 7px;
  border-radius: 5px;
  border: 1px solid var(--cv-border-strong);
  background: transparent;
  color: var(--cv-muted);
  font-size: 11px;
  cursor: pointer;
}
.cv-node-fold:hover {
  color: var(--cv-text);
  border-color: var(--cv-kind);
}
/* 解散按钮：颜色比「收起」更弱，避免和主操作抢注意力；
   悬停时才显出警告色（它是破坏性的框操作，但不删内容）。 */
.cv-node-ungroup {
  margin-left: -2px;
  color: var(--cv-muted);
}
.cv-node-ungroup:hover {
  color: #e2b76c;
  border-color: #e2b76c;
}

.cv-node-head {
  display: flex;
  align-items: center;
  gap: 7px;
  height: 36px;
  padding: 0 9px;
  border-bottom: 1px solid var(--cv-border);
  border-radius: var(--cv-radius) var(--cv-radius) 0 0;
  background: var(--cv-panel-2);
  cursor: grab;
  touch-action: none;
}
.cv-node-head:active {
  cursor: grabbing;
}
.cv-node-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--cv-kind);
  flex: none;
}
.cv-node-title {
  flex: 1;
  min-width: 0;
  font-size: 12.5px;
  font-weight: 600;
  color: var(--cv-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cv-node-status {
  font-size: 10.5px;
  padding: 1px 6px;
  border-radius: 999px;
  border: 1px solid var(--cv-border);
  color: var(--cv-muted);
  flex: none;
}
.cv-node-status.is-running,
.cv-node-status.is-queued {
  border-color: var(--cv-warn);
  color: var(--cv-warn);
  background: var(--cv-warn-soft);
}
.cv-node-status.is-completed {
  border-color: var(--cv-accent);
  color: var(--cv-accent);
  background: var(--cv-accent-soft);
}
.cv-node-status.is-failed {
  border-color: var(--cv-danger);
  color: var(--cv-danger);
  background: var(--cv-danger-soft);
}
.cv-node-run {
  flex: none;
  height: 22px;
  padding: 0 8px;
  border-radius: 6px;
  border: 1px solid var(--cv-border-strong);
  background: var(--cv-panel-3);
  color: var(--cv-text);
  font-size: 11px;
  cursor: pointer;
}
.cv-node-run:hover:not(:disabled) {
  border-color: var(--cv-accent);
  color: var(--cv-accent);
}
.cv-node-run:disabled {
  opacity: 0.5;
  cursor: default;
}

.cv-node-body {
  display: grid;
  gap: 7px;
  padding: 9px;
}
.cv-input {
  width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--cv-border);
  border-radius: 7px;
  background: var(--cv-panel-2);
  color: var(--cv-text);
  font-size: 12px;
  line-height: 1.5;
  padding: 6px 7px;
  font-family: inherit;
  resize: vertical;
}
.cv-input::placeholder {
  color: var(--cv-dim);
}
.cv-input:focus {
  outline: none;
  border-color: var(--cv-accent);
}
.cv-prompt {
  min-height: 46px;
}
.cv-node-row {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11.5px;
  color: var(--cv-muted);
}
.cv-node-row label {
  flex: none;
}
.cv-node-row .cv-input {
  flex: 1;
  min-width: 0;
  padding: 3px 6px;
}
.cv-unit {
  flex: none;
  color: var(--cv-dim);
}
.cv-media {
  height: 128px;
  border-radius: 8px;
  border: 1px solid var(--cv-border);
  background: var(--cv-panel-3);
  overflow: hidden;
  display: grid;
  place-items: center;
}
.cv-media img {
  width: 100%;
  height: 100%;
  object-fit: contain;
  cursor: zoom-in;
}
.cv-media video {
  width: 100%;
  height: 100%;
  object-fit: contain;
  background: #000;
}
.cv-empty {
  font-size: 11.5px;
  color: var(--cv-dim);
  text-align: center;
  padding: 0 10px;
  line-height: 1.6;
}
.cv-empty-inline {
  padding: 4px 0;
}
/* 音频播放器必须限宽。<audio controls> 的默认宽度是 300px，比 260px 的卡片还宽，
   会直接溢出到卡片外 —— 用户截图里那个「生成后超出卡片」的凸出就是它。
   max-width + box-sizing 一起写，避免内边距再把宽度顶出去。 */
.cv-audio,
.cv-audio audio {
  width: 100%;
  max-width: 100%;
  min-width: 0;
  box-sizing: border-box;
  display: block;
}
.cv-audio audio {
  height: 32px;
}
/* 下拉（音色 / 模型）：select 默认会按最长选项撑宽，必须显式限宽 + 省略号。 */
.cv-select {
  width: 100%;
  min-width: 0;
  max-width: 100%;
  text-overflow: ellipsis;
  appearance: auto;
}
.cv-node-model {
  padding: 0 9px 9px;
}
.cv-node-sync {
  padding: 0 9px 9px;
}
.cv-sync-btn {
  width: 100%;
  height: 24px;
  border-radius: 6px;
  border: 1px dashed var(--cv-border-strong);
  background: transparent;
  color: var(--cv-muted);
  font-size: 11px;
  cursor: pointer;
  padding: 0 8px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cv-sync-btn:hover {
  border-style: solid;
  border-color: var(--cv-accent);
  color: var(--cv-accent);
}
.cv-text-result {
  max-height: 96px;
  overflow: auto;
  border: 1px solid var(--cv-border);
  border-radius: 8px;
  background: var(--cv-panel-2);
  padding: 7px 8px;
  font-size: 12px;
  line-height: 1.6;
}
.cv-text-result pre {
  margin: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-family: inherit;
  color: var(--cv-text);
}
.cv-cells {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 5px;
}
.cv-cells img {
  width: 100%;
  border-radius: 6px;
  object-fit: cover;
  aspect-ratio: 16 / 9;
  background: var(--cv-panel-3);
}
.cv-group-hint {
  margin: 0;
  font-size: 11.5px;
  color: var(--cv-dim);
}
/* 节点内的说明/预估：比分组的提示更弱一点，它属于「参考信息」而不是「操作说明」 */
.cv-node-hint {
  margin: 0;
  padding: 0 2px;
  font-size: 11px;
  line-height: 1.4;
  color: var(--cv-dim);
}
.cv-group-hint.is-count {
  color: var(--cv-muted);
  font-weight: 600;
}
/* 收起后的成员缩略：一排小卡，装得下 8 个，多了给 +N。
   小卡只画「是什么」（图/首行文字 + 类型名），不画完整内容 ——
   它存在的意义是让用户认得出这一组装了什么，不是代替节点本身。 */
.cv-group-tiles {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 4px;
  overflow: hidden;
}
.cv-group-tile {
  width: 52px;
  flex: 0 0 auto;
  display: flex;
  flex-direction: column;
  gap: 3px;
  border: 1px solid var(--cv-border);
  border-radius: 6px;
  background: var(--cv-panel-2);
  padding: 3px;
}
.cv-group-tile img {
  width: 100%;
  aspect-ratio: 16 / 10;
  object-fit: cover;
  border-radius: 4px;
  background: var(--cv-panel-3);
}
/* 文字占位：48px 宽只放得下 3–4 个汉字，所以调用方已截到 8 个字符，
   这里再靠两行截断兜底 —— 绝不让它把整段提示词糊成一片。 */
.cv-group-tile-ph {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  align-items: center;
  justify-content: center;
  width: 100%;
  aspect-ratio: 16 / 10;
  border-radius: 4px;
  background: var(--cv-panel-3);
  color: var(--cv-muted);
  font-size: 9.5px;
  line-height: 1.25;
  overflow: hidden;
  text-align: center;
  word-break: break-all;
  padding: 2px;
}
.cv-group-tile small {
  display: block;
  font-size: 9px;
  color: var(--cv-dim);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-align: center;
}
.cv-group-tile-more {
  flex: 0 0 auto;
  font-size: 10px;
  color: var(--cv-dim);
  font-weight: 600;
}
.cv-legacy-body {
  padding: 9px 10px;
  font-size: 12px;
  line-height: 1.6;
  color: var(--cv-muted);
  max-height: 120px;
  overflow: auto;
}
.cv-legacy-body p {
  margin: 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.cv-legacy-ref {
  color: var(--cv-dim);
}
.cv-node-foot {
  padding: 0 10px 8px;
  font-size: 11px;
  overflow: hidden;
}
.cv-node-error {
  display: block;
  color: var(--cv-danger);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cv-node-time {
  color: var(--cv-dim);
}

/* 端口：左进右出，颜色随类型 */
.cv-port {
  position: absolute;
  width: 11px;
  height: 11px;
  border-radius: 50%;
  padding: 0;
  border: 2px solid var(--cv-border-strong);
  background: var(--cv-panel);
  cursor: crosshair;
  z-index: 3;
}
.cv-port.is-in {
  left: -7px;
}
.cv-port.is-out {
  right: -7px;
  top: 38px;
}
.cv-port.is-text {
  border-color: #7aa2f7;
}
.cv-port.is-image {
  border-color: #52cbb7;
}
.cv-port.is-video {
  border-color: #e2b76c;
}
.cv-port.is-audio {
  border-color: #e08a5a;
}
.cv-port:hover {
  transform: scale(1.4);
  background: var(--cv-panel-3);
}
/* 复制/删除浮在卡片**下沿外侧**：放上沿会跟头部的「运行」按钮和状态徽标打架，
   260px 宽的卡片里三者挤在同一行，用户根本分不清哪个能点。 */
.cv-node-tools {
  position: absolute;
  bottom: -11px;
  right: 6px;
  display: flex;
  gap: 3px;
}
.cv-node-tools button {
  width: 22px;
  height: 22px;
  border-radius: 6px;
  border: 1px solid var(--cv-border-strong);
  background: var(--cv-panel-3);
  color: var(--cv-text);
  font-size: 12px;
  line-height: 1;
  cursor: pointer;
  padding: 0;
}
.cv-node-tools button:hover {
  border-color: var(--cv-danger);
  color: var(--cv-danger);
}
/* 分组拉伸手柄：右下角小三角，只在分组节点上出现。 */
.cv-group-resize {
  position: absolute;
  right: -1px;
  bottom: -1px;
  width: 16px;
  height: 16px;
  cursor: nwse-resize;
  border-right: 2px solid var(--cv-border-strong);
  border-bottom: 2px solid var(--cv-border-strong);
  border-radius: 0 0 var(--cv-radius) 0;
  background: linear-gradient(
    135deg,
    transparent 46%,
    var(--cv-border-strong) 46%,
    var(--cv-border-strong) 54%,
    transparent 54%
  );
  opacity: 0.75;
}
.cv-group-resize:hover {
  opacity: 1;
  border-color: var(--cv-accent);
}
</style>
