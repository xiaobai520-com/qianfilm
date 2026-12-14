<script setup lang="ts">
import { computed, ref } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { scriptBody, type ScriptScene, type StoryboardVideoMode } from '@/canvas3/storyboard'
import { useUpstreamText } from '@/canvas3/upstream'
import { t } from '@/i18n'
import NodeSkeleton from './NodeSkeleton.vue'
import { emitOutput, textOf } from './nodeShared'

const props = defineProps<NodeProps<FlowNodeData>>()
const upstream = useUpstreamText(props)
const editing = ref(false)
const scenes = ref<ScriptScene[]>([])
const mode = ref<StoryboardVideoMode>('reference')
const error = ref('')
const body = computed(() => textOf(props))

function scene(action = ''): ScriptScene {
  return { id: crypto.randomUUID(), heading: '', action, dialogue: '' }
}

function open() {
  const saved = props.data.scriptScenes
  scenes.value = saved?.length ? saved.map((item) => ({ ...item })) : [scene(body.value)]
  mode.value = props.data.scriptMode ?? 'reference'
  error.value = ''
  editing.value = true
}

function importText() {
  if (!upstream.value || scenes.value.length >= 40) return
  if (scenes.value.length === 1 && !scriptBody(scenes.value)) scenes.value = [scene(upstream.value)]
  else scenes.value.push(scene(upstream.value))
}

function save() {
  if (props.data.canvasReadonly) return
  const text = scriptBody(scenes.value)
  if (Array.from(text).length > 20000) {
    error.value = t('脚本最多 20000 字，请拆成多个脚本节点')
    return
  }
  props.data.scriptScenes = scenes.value.filter((item) => scriptBody([item]))
  props.data.scriptMode = mode.value
  emitOutput(props, 'text', { dataType: 'STRING', value: text })
  editing.value = false
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="cn3-workflow-card nodrag nopan nowheel" @pointerdown.stop>
      <p v-if="body" class="cn3-workflow-summary">{{ body }}</p>
      <p v-else class="cn3-workflow-note">{{ t('填写场次、动作和对白，再连到分镜拆解节点。') }}</p>
      <button type="button" class="cn3-workflow-primary" @click="open">
        {{ t(data.canvasReadonly ? '查看脚本' : '编辑脚本') }}
      </button>
    </div>
  </NodeSkeleton>

  <Teleport to="body">
    <div v-if="editing" class="cn3-workflow-overlay" @click.self="editing = false" @keydown.esc.stop="editing = false">
      <section class="cn3-workflow-dialog cn-glass" role="dialog" aria-modal="true" :aria-label="t('脚本')">
        <header class="cn3-workflow-row">
          <strong>{{ data.label || t('脚本') }}</strong>
          <button type="button" :aria-label="t('关闭')" @click="editing = false">×</button>
        </header>
        <div class="cn3-workflow-row">
          <label>{{ t('分镜组视频模式') }}
            <select v-model="mode" :disabled="data.canvasReadonly">
              <option value="reference">{{ t('参考图') }}</option>
              <option value="frames">{{ t('首尾帧') }}</option>
              <option value="text">{{ t('文生视频') }}</option>
            </select>
          </label>
          <button v-if="upstream && !data.canvasReadonly" type="button" :disabled="scenes.length >= 40" @click="importText">
            {{ t('从上游导入正文') }}
          </button>
        </div>
        <div class="cn3-workflow-scroll">
          <fieldset v-for="(item, index) in scenes" :key="item.id" class="cn3-workflow-section" :disabled="data.canvasReadonly">
            <div class="cn3-workflow-row">
              <strong>{{ t('第 {0} 场', index + 1) }}</strong>
              <button v-if="scenes.length > 1" type="button" @click="scenes.splice(index, 1)">{{ t('移除本场') }}</button>
            </div>
            <label>{{ t('场次名称') }}<input v-model="item.heading" maxlength="200" /></label>
            <label>{{ t('场景与动作') }}<textarea v-model="item.action" rows="4" maxlength="20000" /></label>
            <label>{{ t('对白') }}<textarea v-model="item.dialogue" rows="3" maxlength="20000" :placeholder="t('一行一句，可写成「角色：台词」')" /></label>
          </fieldset>
        </div>
        <p v-if="error" class="cn3-workflow-error" role="alert">{{ error }}</p>
        <footer v-if="!data.canvasReadonly" class="cn3-workflow-row">
          <button type="button" :disabled="scenes.length >= 40" @click="scenes.push(scene())">{{ t('添加场次') }}</button>
          <button type="button" class="cn3-workflow-primary" @click="save">{{ t('保存脚本') }}</button>
        </footer>
      </section>
    </div>
  </Teleport>
</template>
