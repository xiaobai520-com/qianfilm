/**
 * 白模预演 TrumanMap 节点（画布内）。
 *
 * ## 它现在挂的是**真引擎**
 *
 * 以前这个节点用项目自研的 `SceneEditor`（`scene3d.ts`，652 行），
 * 只能摆「人偶 + 立方体 + 球 + 圆柱 + 圆锥 + 平面」6 种几何体。
 * 而独立页 `/truman-studio` 挂的是参考项目 trumanMap 的完整引擎：
 * 81,326 个素材、13 层天气、13 种地形笔刷、骨骼人物 + 27 段动作。
 *
 * 于是用户在画布里点开白模，看到的是一堆灰方块 ——
 * 他会以为「画布里的白模坏了」，其实是这个节点压根没接真引擎。
 *
 * 现在改成挂 `TrumanEngineHost`，两种入口是**同一个引擎、同一份数据**
 * （都读写工作目录下的 `白模预演.json`），在画布改的场景，
 * 去独立页打开还是那个场景，反之亦然。
 *
 * ## 保留的那点自研逻辑
 *
 * 「按剧本铺人」保留了：它只做一件真引擎不做的事 —— 从上游文本里切人名，
 * 按出场顺序摆人。名字列表通过 `prompt` 传给引擎，让引擎自己布景。
 */
<script setup lang="ts">
import { computed, ref } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import type { CanvasExporter } from '@/canvas3/trumanExport'
import { useUpstreamText } from '@/canvas3/upstream'
import NodeSkeleton from './NodeSkeleton.vue'
import TrumanEngineHost from './TrumanEngineHost.vue'
import { useStr } from './nodeShared'
import { toast } from '@/composables/toast'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()

const editing = ref(false)
const bootError = ref('')
const scriptDraft = useStr(props, 'script')

/**
 * 上游文本节点连进来的剧本。
 *
 * 按**边**查源节点产物 —— 画布不会写 `data.outputs.in`（详见 canvas3/upstream.ts）。
 */
const upstreamScript = useUpstreamText(props, 'in')

const script = computed(() => upstreamScript.value || scriptDraft.value)

/**
 * 从剧本里抽人物名。
 *
 * 两种常见写法：
 *   - 中文影视剧本：`张三：……` / `张三（画外）：……`
 *   - 英文剧本：`ZHANG SAN: ...`
 * 只认「行首 + 冒号」这个结构，不猜「张三走进房间」里的主语是谁 ——
 * 后者靠规则做不准，靠模型又要额外计费，不如让用户自己改。
 */
function namesFromScript(text: string): string[] {
  const names: string[] = []
  const seen = new Set<string>()
  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.trim()
    if (!line) continue
    const m = /^([^\s:：（）()]{1,12})\s*(?:[（(][^）)]{0,10}[）)])?\s*[:：]/.exec(line)
    if (!m) continue
    const name = m[1].trim()
    // 排除「场景」「镜头」这类表头，它们不是人
    if (/^(场景|地点|时间|内景|外景|镜头|备注|旁白|字幕|INT|EXT)$/i.test(name)) continue
    if (seen.has(name)) continue
    seen.add(name)
    names.push(name)
    if (names.length >= 8) break
  }
  return names
}

const detected = computed(() => namesFromScript(script.value))

/** 传给真引擎的初始描述：把认出的人物名交给它去布景。 */
const enginePrompt = computed(() => {
  if (!detected.value.length) return ''
  return `按剧本在场景里安排这些人物：${detected.value.join('、')}。每人一个站位，面向镜头方向。`
})

/** 导出到画布的通道：转给 CanvasView 的真实画布（详见 Director3dNode 同名注释）。 */
const exporter: CanvasExporter = {
  check(needs) {
    fireNode(props.data, props.id, 'checkExport', needs)
  },
  async deliver(bundle, signal, onNode) {
    const place = props.data.emit?.placeExport
    if (!place) throw new Error(t('当前画布版本不支持导出铺节点，请刷新页面重试'))
    return await place(props.id, bundle, signal, onNode)
  },
}

/**
 * 打开工作台。
 *
 * 直接从当前节点的 `data.workspaceDir` 取目录（缺省就让引擎自己建）。
 * 不用 `scene` 字段了 —— 真引擎的场景存在工作目录里，
 * 节点 `data` 只留一个目录指针，避免两份数据打架。
 */
function open() {
  bootError.value = ''
  editing.value = true
}

/**
 * 引擎就绪。
 *
 * `dir` 是引擎实际用的工作目录。第一次打开时由引擎新建，必须写进
 * `data.workspaceDir` —— 否则下次打开新建一个空目录，场景看起来「丢了」。
 */
function onReady(dir?: string) {
  if (dir) (props.data as Record<string, unknown>).workspaceDir = dir
  fireNode(props.data, props.id, 'dirty')
}

function onClose(error?: unknown) {
  editing.value = false
  if (error) {
    bootError.value = error instanceof Error ? error.message : String(error)
    toast(bootError.value, true)
  }
}

/** 节点上显示的目录名（有场景时给用户一点「这里存了东西」的反馈）。 */
const workspaceDir = computed(() => {
  const dir = (props.data as Record<string, unknown>).workspaceDir
  return typeof dir === 'string' ? dir : ''
})
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="n3-tm">
      <button
        type="button"
        class="n3-tm-cover nodrag"
        :title="t('打开白模预演工作台')"
        @pointerdown.stop
        @dblclick.stop
        @click.stop="open()"
      >
        <span class="n3-tm-empty">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M4 6l5-2 6 2 5-2v14l-5 2-6-2-5 2zM9 4v14M15 6v14" fill="none" stroke="currentColor" stroke-width="1.1" />
          </svg>
          <em>{{ t('打开预演台') }}</em>
          <span class="n3-tm-hint">{{ t('81,326 素材 · 13 层天气 · 13 种地形笔刷') }}</span>
        </span>
        <span v-if="detected.length" class="n3-tm-badge">{{ detected.length }} {{ t('人') }}</span>
      </button>

      <!-- 剧本：上游有就用上游的（只读显示人数），没有就让用户填 -->
      <div class="n3-tm-script nodrag" @pointerdown.stop>
        <template v-if="upstreamScript">
          <p class="n3-tm-src">{{ t('剧本来自上游文本节点') }} · {{ detected.length }} {{ t('个人物') }}</p>
        </template>
        <template v-else>
          <textarea
            v-model="scriptDraft"
            class="n3-tm-input"
            rows="2"
            :placeholder="t('粘贴剧本，格式：名字：台词')"
            @keydown.stop
          />
        </template>
        <button type="button" class="n3-tm-btn" :disabled="!script.trim()" @click.stop="open()">
          {{ detected.length ? t('带着 {0} 个人物进预演台').replace('{0}', String(detected.length)) : t('打开预演台') }}
        </button>
      </div>
    </div>

    <TrumanEngineHost
      v-if="editing"
      :directory="workspaceDir"
      :prompt="enginePrompt"
      :exporter="exporter"
      @ready="onReady"
      @close="onClose"
    />
  </NodeSkeleton>
</template>

<style scoped>
.n3-tm {
  display: flex;
  flex-direction: column;
  gap: 6px;
  height: 100%;
}

.n3-tm-cover {
  position: relative;
  display: grid;
  flex: 1;
  place-items: center;
  overflow: hidden;
  min-height: 128px;
  padding: 0;
  border: 0;
  border-radius: 7px;
  background: color-mix(in srgb, var(--cn-text) 5%, transparent);
  cursor: pointer;
}

.n3-tm-cover:hover {
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
}

.n3-tm-cover > img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.n3-tm-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  color: var(--cn-dim);
}

.n3-tm-empty svg {
  width: 36px;
  height: 36px;
  opacity: 0.5;
}

.n3-tm-empty em {
  font-size: 11.5px;
  font-style: normal;
}

/* 空态下面那行小字：告诉用户这个是真引擎，不是空壳 */
.n3-tm-hint {
  font-size: 9.5px;
  color: var(--cn-dim);
  opacity: 0.72;
  text-align: center;
  line-height: 1.4;
  padding: 0 8px;
}

.n3-tm-badge {
  position: absolute;
  right: 6px;
  bottom: 6px;
  padding: 1px 6px;
  border-radius: 8px;
  background: rgba(0, 0, 0, 0.62);
  color: rgba(255, 255, 255, 0.8);
  font-size: 9.5px;
  pointer-events: none;
}

.n3-tm-script {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.n3-tm-src {
  margin: 0;
  padding: 3px 6px;
  border-radius: 5px;
  background: var(--cn-accent-soft);
  color: var(--cn-accent);
  font-size: 10.5px;
}

.n3-tm-input {
  width: 100%;
  max-height: 68px;
  min-height: 40px;
  padding: 5px 7px;
  border: 1px solid var(--cn-card-border);
  border-radius: 6px;
  outline: none;
  background: color-mix(in srgb, var(--cn-bg) 55%, transparent);
  color: var(--cn-text);
  font: inherit;
  font-size: 11px;
  line-height: 1.55;
  resize: none;
}

.n3-tm-input:focus {
  border-color: color-mix(in srgb, var(--cn-accent) 60%, transparent);
}

.n3-tm-input::placeholder {
  color: var(--cn-dim);
}

.n3-tm-btn {
  align-self: flex-end;
  height: 22px;
  padding: 0 9px;
  border: 1px solid var(--cn-card-border);
  border-radius: 5px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 10.5px;
  cursor: pointer;
}

.n3-tm-btn:hover:not(:disabled) {
  border-color: var(--cn-accent);
  color: var(--cn-accent);
}

.n3-tm-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
</style>
