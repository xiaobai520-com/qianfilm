/**
 * 画布 v2 的节点。
 *
 * 结构：NodeShell（标题 / 工具条 / 端口） + 这里的内容。
 * 内容按 kind 派发，每种 kind 只画它该有的东西：
 *
 *   text           提示词 + 生成结果正文
 *   image          提示词 + 图片
 *   imageEdit      提示词 + 编辑结果（输入只收 image）
 *   video          提示词 + 视频 + 时长 + 清晰度
 *   cover/storyboard 提示词 + 图片（多格时铺格子）
 *   merge          成片 + 已接片段数
 *
 * 为什么内容不做成「一张表单」：画布上用户第一眼要看的是**结果**
 * （那张图、那条片子），参数是第二层的。所以结果区占满卡片，
 * 参数是结果下方的一行小字，点开才编辑。
 */
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { GraphNode, NodeProps } from '@vue-flow/core'
import NodeShell from './NodeShell.vue'
import type { FlowNodeData } from '@/canvas2/adapter'
import { fireNode } from '@/canvas2/adapter'
import { metaOf } from '@/canvas/kinds'
import { mediaUrl } from '@/utils/media'
import { t } from '@/i18n'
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
  canvasImageModels as imageModels,
  textModels,
  modelLabel,
  type ModelKind,
} from '@/config/studio'
import {
  videoRate,
  generationRate,
  estimateTextCredits,
  estimateCallCredits,
  resolveVideoResolution,
  videoDurationBounds,
  videoResolutions,
} from '@/utils/shot-core'

const props = defineProps<NodeProps<FlowNodeData>>()

/**
 * 主页面注入的回调桥（见 canvas2/adapter.ts 的 FlowNodeEmit）。
 * 节点由 vue-flow 动态渲染，模板里没有位置写 @event，所以一律走桥。
 */
const fire = (name: 'run' | 'dirty' | 'open' | 'syncText', ...args: unknown[]) =>
  fireNode(props.data, props.id, name, ...args)

const flowNode = computed(() => props as unknown as GraphNode)
const meta = computed(() => metaOf(props.data.kind))
const biz = computed(() => props.data.biz)
const readonly = computed(() => biz.value.readonly === true)

const status = computed(() => String(biz.value.status || ''))
const running = computed(() => status.value === 'running' || status.value === 'queued')
const failed = computed(() => status.value === 'failed')

// ---------- 双向绑定（写回 biz 并标脏） ----------

function bind(key: string) {
  return computed({
    get: () => String(biz.value[key] ?? ''),
    set: (value: string) => {
      biz.value[key] = value
      fire('dirty')
    },
  })
}

const prompt = bind('prompt')
const model = bind('model')
const resolution = bind('resolution')

const duration = computed({
  get: () => Number(biz.value.duration || 0),
  set: (value: number) => {
    biz.value.duration = Number.isFinite(value) ? value : 0
    fire('dirty')
  },
})

// ---------- 产物 ----------

const imageSrc = computed(() => mediaUrl(biz.value.imageUrl as string | undefined))
const videoSrc = computed(() => mediaUrl(biz.value.videoUrl as string | undefined))
const lastFrameSrc = computed(() => mediaUrl(biz.value.lastFrame as string | undefined))
const cells = computed(() => (Array.isArray(biz.value.cells) ? (biz.value.cells as Array<{ url: string }>) : []))
const textResult = computed(() => String(biz.value.text || ''))
const versions = computed(() =>
  Array.isArray(biz.value.versions) ? (biz.value.versions as Array<Record<string, unknown>>) : [],
)

/** 结果时间：让用户知道「这份不是新的」 */
const resultAt = computed(() => {
  const last = versions.value[versions.value.length - 1]
  const at = last?.createdAt
  if (typeof at !== 'string' || !at) return ''
  const d = new Date(at)
  if (Number.isNaN(d.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getMonth() + 1}/${d.getDate()} ${pad(d.getHours())}:${pad(d.getMinutes())}`
})

// ---------- 模型候选 ----------

const modelKind = computed<'text' | 'image' | 'video' | ''>(() => {
  switch (props.data.kind) {
    case 'text':
      return 'text'
    case 'image':
    case 'imageEdit':
    case 'cover':
    case 'storyboard':
      return 'image'
    case 'video':
      return 'video'
    default:
      return ''
  }
})

const modelOptions = computed<string[]>(() => {
  const list =
    modelKind.value === 'text'
      ? textModels.value || []
      : modelKind.value === 'image'
        ? imageModels.value || []
        : modelKind.value === 'video'
          ? videoModels.value || []
          : []
  const current = String(biz.value.model || '')
  const out = [...new Set(list.filter(Boolean))]
  if (current && !out.includes(current)) out.unshift(current)
  return out
})

/** 下拉文案：有别名显示别名，value 仍是原模型 ID。 */
function optionLabel(id: string) {
  return modelKind.value ? modelLabel(modelKind.value as ModelKind, id) : id
}

/**
 * 视频这一格实际会用的模型。
 *
 * data.model 留空表示「用站点默认」，所以清晰度候选必须按**真正会用的那个模型**算 ——
 * 按空串算会落到兜底 1080p，而站点默认若是 cdance-mini 只能 480p/720p，
 * 用户能在下拉里选到 1080p、点运行却被后端 400 打回。
 */
const effectiveVideoModel = computed(() => String(biz.value.model || videoModel.value || ''))

const resolutionOptions = computed<string[]>(() =>
  props.data.kind === 'video' ? capResolutions(videoResolutions(effectiveVideoModel.value)) : [],
)

/** 时长区间按模型能力算：HappyWan 后台配置 45 秒时这里不能再写死 30。 */
const durationBounds = computed(() => {
  const bounds = videoDurationBounds(effectiveVideoModel.value)
  return { min: Math.max(1, bounds.min), max: Math.max(1, bounds.max) }
})

watch(
  () => [effectiveVideoModel.value, durationBounds.value.min, durationBounds.value.max].join('|'),
  () => {
    if (props.data.kind !== 'video') return
    const current = Number(biz.value.duration || 0)
    if (!Number.isFinite(current) || current <= 0) return
    const next = Math.min(durationBounds.value.max, Math.max(durationBounds.value.min, current))
    if (next !== current) biz.value.duration = next
  },
  { immediate: true },
)

/** 换模型后把已存清晰度收敛回合法档，否则 select 会留一个空选项。 */
function convergeResolution() {
  if (props.data.kind !== 'video') return
  const list = resolutionOptions.value
  if (!list.length) return
  const current = String(biz.value.resolution || '')
  if (current && list.includes(current)) return
  const fallback = videoResolution.value && list.includes(videoResolution.value) ? videoResolution.value : list[0]
  if (fallback && fallback !== current) biz.value.resolution = fallback
}

// ---------- 积分预估 ----------

/**
 * 视频：按「每秒 × 秒数 + 每次」算，与分镜工作台同一张价目表、同一个 workspace=canvas。
 * 拿不到计价行返回 null（显示「未配置」而不是 0，免得用户以为免费）。
 */
const videoCost = computed(() => {
  if (props.data.kind !== 'video') return null
  const secs = Number(biz.value.duration || 0)
  if (!secs || secs <= 0) return null
  const model = effectiveVideoModel.value
  const resolution = resolveVideoResolution(model, String(biz.value.resolution || ''), videoResolution.value)
  const rate = videoRate(videoCatalog.value, model, resolution, 'canvas')
  if (!rate) return null
  const per = Number(rate.creditsPerSecond || 0)
  const call = Number(rate.creditsPerCall || 0)
  return { perSecond: per, total: Math.round(call + per * secs) }
})

/** 文本：按 token 估（backend 走 rewrite 类目）。 */
const textCost = computed(() => {
  if (props.data.kind !== 'text') return null
  const m = String(biz.value.model || '') || textModel.value
  if (!m) return null
  const rate = generationRate(generationCatalog.value, 'rewrite', m, 'canvas')
  const chars = String(biz.value.prompt || '').length
  const total = estimateTextCredits(rate, chars, textMaxTokens.value)
  if (!total) return null
  return { total }
})

/** 图片 / 封面 / 分镜 / 图片编辑：按次计价，都查 image 类目。 */
const callCost = computed(() => {
  const kind = props.data.kind
  if (kind !== 'image' && kind !== 'imageEdit' && kind !== 'cover' && kind !== 'storyboard') return null
  const m = String(biz.value.model || '') || imageModel.value
  if (!m) return null
  const rate = generationRate(generationCatalog.value, 'image', m, 'canvas')
  const total = estimateCallCredits(rate, 0)
  if (!total) return null
  return { total }
})

// ---------- 交互 ----------

/** 输入框里按回车不触发画布快捷键；多行用 Esc 收焦点。 */
function stopPointer(event: PointerEvent) {
  event.stopPropagation()
}

const editing = ref(false)
</script>

<template>
  <NodeShell v-if="data.kind !== 'group'" v-bind="props">
    <div class="cn-content" :class="'is-' + data.kind">
      <!-- 文本 -->
      <template v-if="data.kind === 'text'">
        <div class="cn-result cn-result-text" :class="{ 'is-empty': !textResult }">
          <pre v-if="textResult" class="cn-text-out">{{ textResult }}</pre>
          <span v-else class="cn-placeholder">{{ t('运行后这里会显示 AI 写出的正文') }}</span>
        </div>
      </template>

      <!-- 图片 / 图片编辑 -->
      <template v-else-if="data.kind === 'image' || data.kind === 'imageEdit'">
        <div class="cn-media" :class="{ 'is-empty': !imageSrc }">
          <img v-if="imageSrc" :src="imageSrc" alt="" draggable="false" @click.stop="fire('open', imageSrc)" />
          <span v-else class="cn-placeholder">
            {{ data.kind === 'imageEdit' ? t('连一张图到左边，运行后显示编辑结果') : t('运行后显示图片') }}
          </span>
        </div>
      </template>

      <!-- 视频 -->
      <template v-else-if="data.kind === 'video'">
        <div class="cn-media" :class="{ 'is-empty': !videoSrc && !lastFrameSrc }">
          <video v-if="videoSrc" :src="videoSrc" controls playsinline preload="metadata" @pointerdown.stop />
          <img
            v-else-if="lastFrameSrc"
            :src="lastFrameSrc"
            alt=""
            draggable="false"
            @click.stop="fire('open', lastFrameSrc)"
          />
          <span v-else class="cn-placeholder">{{ t('运行后显示视频；有上游图时以它为画面起点') }}</span>
        </div>
      </template>

      <!-- 封面 / 分镜 -->
      <template v-else-if="data.kind === 'cover' || data.kind === 'storyboard'">
        <div class="cn-media" :class="{ 'is-empty': !imageSrc && !cells.length }">
          <img v-if="imageSrc" :src="imageSrc" alt="" draggable="false" @click.stop="fire('open', imageSrc)" />
          <div v-else-if="cells.length" class="cn-cells">
            <img v-for="(cell, i) in cells" :key="i" :src="mediaUrl(cell.url)" alt="" draggable="false" />
          </div>
          <span v-else class="cn-placeholder">
            {{ data.kind === 'cover' ? t('运行后显示整集封面') : t('运行后显示分镜格') }}
          </span>
        </div>
      </template>

	  <!-- 多轨时间线 -->
	  <template v-else-if="data.kind === 'timeline'">
        <div class="cn-media" :class="{ 'is-empty': !videoSrc }">
          <video v-if="videoSrc" :src="videoSrc" controls playsinline preload="metadata" @pointerdown.stop />
          <span v-else class="cn-placeholder">{{ t('把视频节点接到左边，点「运行」打开多轨时间线') }}</span>
        </div>
      </template>

      <!-- 老卡片（audio 等已下线种类） -->
      <template v-else>
        <div class="cn-result is-empty">
          <span class="cn-placeholder">{{ t('这个节点类型已停用') }}</span>
        </div>
      </template>

      <!-- 参数区：默认收起，点「参数」展开 -->
      <div v-if="!readonly && data.kind !== 'timeline'" class="cn-params">
        <button type="button" class="cn-params-toggle nodrag" @pointerdown.stop @click.stop="editing = !editing">
          {{ editing ? t('收起参数') : t('参数') }}
        </button>
      </div>

      <div v-if="editing && !readonly" class="cn-params-body nodrag" @pointerdown.stop>
        <textarea
          v-model="prompt"
          class="cn-input cn-textarea"
          rows="3"
          :placeholder="meta?.hint"
          @keydown.esc="editing = false"
        />

        <div v-if="data.kind === 'video'" class="cn-row">
          <label>{{ t('时长') }}</label>
          <input
            v-model.number="duration"
            class="cn-input"
            type="number"
            :min="durationBounds.min"
            :max="durationBounds.max"
          />
          <span class="cn-unit">{{ t('秒') }}</span>
        </div>

        <div v-if="data.kind === 'video' && resolutionOptions.length" class="cn-row">
          <label>{{ t('清晰度') }}</label>
          <select v-model="resolution" class="cn-input" @change="convergeResolution">
            <option v-for="r in resolutionOptions" :key="r" :value="r">{{ r.toUpperCase() }}</option>
          </select>
        </div>

        <div v-if="modelKind" class="cn-row">
          <label>{{ t('模型') }}</label>
          <select v-model="model" class="cn-input" :title="t('留空用站点默认模型')" @change="convergeResolution">
            <option value="">{{ t('默认模型') }}</option>
            <option v-for="m in modelOptions" :key="m" :value="m">{{ optionLabel(m) }}</option>
          </select>
        </div>

        <p v-if="videoCost" class="cn-cost">
          {{ t('约 {0} 积分（{1} 积分/秒 × {2} 秒）', String(videoCost.total), String(videoCost.perSecond), String(duration)) }}
        </p>
        <p v-else-if="textCost" class="cn-cost">
          {{ t('约 {0} 积分（按文本 token 估算）', String(textCost.total)) }}
        </p>
        <p v-else-if="callCost" class="cn-cost">{{ t('约 {0} 积分（每张）', String(callCost.total)) }}</p>

        <button
          v-if="meta?.in.includes('text')"
          type="button"
          class="cn-sync"
          :title="t('把左边上游节点的内容填进本节点提示词')"
          @click.stop="fire('syncText')"
        >
          {{ t('用上游内容填充提示词') }}
        </button>
      </div>

      <!-- 错误 / 时间 -->
      <footer v-if="biz.error || resultAt" class="cn-foot">
        <span v-if="biz.error" class="cn-error" :title="String(biz.error)">{{ biz.error }}</span>
        <span v-else class="cn-time">{{ resultAt }}</span>
      </footer>
    </div>
  </NodeShell>
</template>

<style scoped>
.cn-content {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-height: 0;
}

/* ---------- 结果区 ---------- */

.cn-result,
.cn-media {
  position: relative;
  overflow: hidden;
  border-radius: calc(var(--cn-radius) - 3px);
  background: var(--cn-node-bg-2);
}

.cn-media {
  aspect-ratio: 16 / 9;
}

.cn-media > img,
.cn-media > video {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.cn-media > video {
  background: #000;
}

.cn-media.is-empty,
.cn-result.is-empty {
  display: grid;
  place-items: center;
  min-height: 104px;
  padding: 12px;
  border: 1px dashed var(--cn-pill-border);
  background: color-mix(in srgb, var(--cn-node-bg-2) 60%, transparent);
}

.cn-result-text {
  max-height: 220px;
  overflow: auto;
  padding: 10px 12px;
}

.cn-text-out {
  margin: 0;
  color: var(--cn-text);
  font-family: inherit;
  font-size: 12px;
  line-height: 1.65;
  white-space: pre-wrap;
  word-break: break-word;
}

.cn-placeholder {
  color: var(--cn-dim);
  font-size: 11.5px;
  line-height: 1.6;
  text-align: center;
}

.cn-cells {
  display: grid;
  grid-template-columns: repeat(2, 1fr);
  gap: 2px;
  width: 100%;
}

.cn-cells img {
  width: 100%;
  aspect-ratio: 16 / 9;
  object-fit: cover;
}

/* ---------- 参数 ---------- */

.cn-params {
  display: flex;
  justify-content: flex-end;
}

.cn-params-toggle {
  padding: 1px 6px;
  border: 0;
  border-radius: 5px;
  background: transparent;
  color: var(--cn-dim);
  font: inherit;
  font-size: 10.5px;
  cursor: pointer;
}

.cn-params-toggle:hover {
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
  color: var(--cn-text);
}

.cn-params-body {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding-top: 2px;
  border-top: 1px solid var(--cn-pill-border);
}

.cn-input {
  width: 100%;
  padding: 4px 6px;
  border: 1px solid var(--cn-pill-border);
  border-radius: 5px;
  outline: none;
  background: var(--cn-node-bg-2);
  color: var(--cn-text);
  font: inherit;
  font-size: 11.5px;
}

.cn-input:focus {
  border-color: var(--cn-accent);
}

.cn-textarea {
  resize: vertical;
  min-height: 56px;
  line-height: 1.55;
}

.cn-row {
  display: flex;
  align-items: center;
  gap: 6px;
}

.cn-row > label {
  flex: none;
  width: 42px;
  color: var(--cn-dim);
  font-size: 11px;
}

.cn-row > .cn-input {
  flex: 1;
  min-width: 0;
}

.cn-unit {
  flex: none;
  color: var(--cn-dim);
  font-size: 10.5px;
}

.cn-cost {
  margin: 0;
  color: var(--cn-dim);
  font-size: 10.5px;
}

.cn-sync {
  align-self: flex-start;
  padding: 2px 7px;
  border: 1px solid var(--cn-pill-border);
  border-radius: 5px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 10.5px;
  cursor: pointer;
}

.cn-sync:hover {
  border-color: var(--cn-accent);
  color: var(--cn-accent);
}

/* ---------- 脚注 ---------- */

.cn-foot {
  display: flex;
  min-width: 0;
  padding: 0 2px;
}

.cn-error,
.cn-time {
  overflow: hidden;
  color: var(--cn-dim);
  font-size: 10.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cn-error {
  color: var(--cn-danger);
}
</style>
