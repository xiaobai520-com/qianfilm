<script setup lang="ts">
import { computed, ref } from 'vue'
import { useVueFlow, type NodeProps } from '@vue-flow/core'
import { fireNode, type FlowNodeData } from '@/canvas3/adapter'
import { storyboardText, type CanvasShot, type StoryboardVideoMode } from '@/canvas3/storyboard'
import { useUpstreamItems } from '@/canvas3/upstream'
import { canvasTextModel, modelLabel, textModels } from '@/config/studio'
import { t } from '@/i18n'
import NodeSkeleton from './NodeSkeleton.vue'
import { emitOutput, useNum, useStr } from './nodeShared'

const props = defineProps<NodeProps<FlowNodeData>>()
const flow = useVueFlow()
const upstream = useUpstreamItems(props.id)
const shots = computed(() => props.data.shots ?? [])
const model = useStr(props, 'model')
const duration = useNum(props, 'duration', 30)
const running = computed(() => ['queued', 'running', 'cancelling'].includes(props.data.runtime?.status ?? ''))
const editing = ref(false)
const draft = ref<CanvasShot[]>([])
const placing = ref(false)
const fromScript = computed<StoryboardVideoMode>(() => {
  for (const item of upstream.value) {
    const source = flow.findNode(item.source)
    if (source?.type === 'remote-scriptNode' && item.text.trim()) return source.data.scriptMode || 'reference'
  }
  return 'reference'
})
const hasScript = computed(() => upstream.value.some((item) => item.text.trim()))
const invalidDraft = computed(() => draft.value.some((shot) => !shot.description.trim() || !Number.isInteger(shot.duration) || shot.duration < 4 || shot.duration > 15))

const mode = computed({
  get: () => props.data.scriptMode ?? fromScript.value,
  set: (value: StoryboardVideoMode) => {
    props.data.scriptMode = value
    fireNode(props.data, props.id, 'dirty')
  },
})

function open() {
  draft.value = shots.value.map((shot) => ({ ...shot }))
  editing.value = true
}

function apply() {
  if (props.data.canvasReadonly || running.value || invalidDraft.value) return
  props.data.shots = draft.value
  emitOutput(props, 'text', { dataType: 'STRING', value: storyboardText(draft.value) })
  editing.value = false
}

async function place() {
  if (placing.value || !shots.value.length || props.data.canvasReadonly) return
  placing.value = true
  try {
    await props.data.emit?.placeStoryboard(props.id, shots.value, mode.value)
  } finally {
    placing.value = false
  }
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="cn3-workflow-card nodrag nopan nowheel" @pointerdown.stop>
      <div class="cn3-workflow-row">
        <label>{{ t('目标时长（秒）') }}<input v-model.number="duration" type="number" min="5" max="600" step="1" :disabled="running || data.canvasReadonly" /></label>
        <label>{{ t('文本模型') }}
          <select v-model="model" :disabled="running || data.canvasReadonly">
            <option value="">{{ canvasTextModel ? modelLabel('text', canvasTextModel) : t('默认模型') }}</option>
            <option v-for="item in textModels" :key="item" :value="item">{{ modelLabel('text', item) }}</option>
          </select>
        </label>
      </div>
      <p v-if="!hasScript" class="cn3-workflow-note">{{ t('请连接有正文的脚本或文本节点。') }}</p>
      <ol v-if="shots.length" class="cn3-workflow-list" :aria-label="t('分镜清单')">
        <li v-for="shot in shots" :key="shot.id"><span>{{ shot.description }}</span><small>{{ shot.duration }}s</small></li>
      </ol>
      <p v-if="data.runtime?.error" class="cn3-workflow-error" role="alert">{{ data.runtime.error }}</p>
      <div class="cn3-workflow-row">
        <button v-if="shots.length" type="button" :disabled="running" @click="open">{{ t('查看与编辑分镜') }}</button>
        <button
          type="button" :disabled="running || data.canvasReadonly || !hasScript || !Number.isInteger(duration) || duration < 5 || duration > 600"
          @click="fireNode(data, id, 'run')"
        >{{ t(shots.length ? '重新拆解' : '拆解分镜') }}</button>
      </div>
      <div v-if="shots.length && !data.canvasReadonly" class="cn3-workflow-row">
        <select v-model="mode" :aria-label="t('分镜组视频模式')" :disabled="running || placing">
          <option value="reference">{{ t('参考图') }}</option>
          <option value="frames">{{ t('首尾帧') }}</option>
          <option value="text">{{ t('文生视频') }}</option>
        </select>
        <button type="button" class="cn3-workflow-primary" :disabled="running || placing" @click="place">{{ t('铺成分镜组') }}</button>
      </div>
    </div>
  </NodeSkeleton>

  <Teleport to="body">
    <div v-if="editing" class="cn3-workflow-overlay" @click.self="editing = false" @keydown.esc.stop="editing = false">
      <section class="cn3-workflow-dialog cn-glass" role="dialog" aria-modal="true" :aria-label="t('分镜清单')">
        <header class="cn3-workflow-row"><strong>{{ t('分镜清单') }}</strong><button type="button" :aria-label="t('关闭')" @click="editing = false">×</button></header>
        <div class="cn3-workflow-scroll">
          <fieldset v-for="(shot, i) in draft" :key="shot.id" class="cn3-workflow-section" :disabled="data.canvasReadonly">
            <strong>{{ t('镜头 {0}', i + 1) }}</strong>
            <label>{{ t('画面描述') }}<textarea v-model="shot.description" rows="2" maxlength="3000" /></label>
            <label>{{ t('机位与运镜') }}<input v-model="shot.camera" maxlength="300" /></label>
            <label>{{ t('对白') }}<textarea v-model="shot.dialogue" rows="2" maxlength="3000" /></label>
            <label>{{ t('时长（秒）') }}<input v-model.number="shot.duration" type="number" min="4" max="15" step="1" /></label>
          </fieldset>
        </div>
        <footer v-if="!data.canvasReadonly" class="cn3-workflow-row">
          <button type="button" class="cn3-workflow-primary" :disabled="running || invalidDraft" @click="apply">{{ t('保存分镜') }}</button>
        </footer>
      </section>
    </div>
  </Teleport>
</template>
