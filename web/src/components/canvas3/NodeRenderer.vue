/**
 * 节点派发器 —— vue-flow `nodeTypes` 表里真正注册的那一个组件。
 *
 * 为什么要多这一层：
 * vue-flow 的 `nodeTypes` 是 `{ [type]: Component }`，一张表里可以塞十几个组件，
 * 但主画布每次改节点都会重新渲染整张表；把 11 个组件都摊在 CanvasView 里，
 * 那个文件会多出 11 行 import + 11 行表项，而且「加一种节点」要改主画布。
 *
 * 这里改成「一张表 + 一个派发器」：CanvasView 把每个 Toonflow 类型都注册成本组件，
 * 具体渲染谁由 `props.type`（即 vue-flow 的 node.type）决定。
 * 代价是每次多一层组件，收益是节点体系和画布彻底解耦 —— 加节点只改本文件。
 *
 * 注意：组件表必须 `markRaw`。不 markRaw 时 vue-flow 会把组件对象塞进响应式
 * store，Vue 给每个组件套一层 Proxy，于是控制台刷出
 * 「Vue received a Component that was made a reactive object」。
 */
<script setup lang="ts">
import { computed, markRaw, type Component } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'

import TextNode from './TextNode.vue'
import ImageNode from './ImageNode.vue'
import VideoNode from './VideoNode.vue'
import AudioNode from './AudioNode.vue'
import ImageGenerationNode from './ImageGenerationNode.vue'
import VideoGenerationNode from './VideoGenerationNode.vue'
import AudioGenerationNode from './AudioGenerationNode.vue'
import FrameAnalysisNode from './FrameAnalysisNode.vue'
import Director3dNode from './Director3dNode.vue'
import RetiredPrevisNode from './RetiredPrevisNode.vue'
import GroupNode from './GroupNode.vue'
import ScriptNode from './ScriptNode.vue'
import ShotBreakdownNode from './ShotBreakdownNode.vue'
import StyleNode from './StyleNode.vue'
import VideoSwitchNode from './VideoSwitchNode.vue'
import VideoEditNode from './VideoEditNode.vue'
import VideoTimelineNode from './VideoTimelineNode.vue'

/**
 * vue-flow 会给节点组件塞一个 `onUpdateNodeInternals`（重算端口坐标用）。
 *
 * 这里显式声明它，是为了把它**消费掉**：节点组件普遍是两个根
 * （`NodeSkeleton` + `Teleport` 弹层），fragment 根不接收透传属性，
 * 不消费就会对每个节点刷一条「Extraneous non-emits event listeners」警告，
 * 把真正的报错埋掉。端口坐标由 vue-flow 的 ResizeObserver 自动重算，
 * 主画布也保留了 `updateNodeInternals()` 的主动调用，不依赖这条透传。
 */
const props = defineProps<NodeProps<FlowNodeData> & { onUpdateNodeInternals?: (ids?: string[]) => void }>()

/** 往下传的 props：剥掉上面那个仅供消费的回调。 */
const nodeProps = computed(() => {
  const { onUpdateNodeInternals: _consume, ...rest } = props
  return rest
})

/** 类型 id → 组件。markRaw 让它们不进响应式代理。 */
const REGISTRY: Record<string, Component> = {
  'remote-textNode': markRaw(TextNode),
  'remote-imageNode': markRaw(ImageNode),
  'remote-videoNode': markRaw(VideoNode),
  'remote-audioNode': markRaw(AudioNode),
  'remote-imageGenerationNode': markRaw(ImageGenerationNode),
  'remote-videoGenerationNode': markRaw(VideoGenerationNode),
  'remote-audioGenerationNode': markRaw(AudioGenerationNode),
  'remote-frameAnalysisNode': markRaw(FrameAnalysisNode),
  'remote-director3dNode': markRaw(Director3dNode),
  'remote-trumanMap': markRaw(RetiredPrevisNode),
  'remote-scriptNode': markRaw(ScriptNode),
  'remote-shotBreakdownNode': markRaw(ShotBreakdownNode),
  'remote-styleNode': markRaw(StyleNode),
  'remote-videoSwitchNode': markRaw(VideoSwitchNode),
  'remote-videoClipNode': markRaw(VideoEditNode),
  'remote-videoTimelineNode': markRaw(VideoTimelineNode),
  canvasGroup: markRaw(GroupNode),
}

/**
 * 派发目标。
 *
 * 兜底用文本节点而不是渲染一个「未知节点」空壳：老数据里可能有已经下线的类型
 * （比如插件卸载后留下的 remote-xxx），给一张能看能改的文本卡，用户至少能把内容
 * 捞出来再删掉；渲染一个纯报错卡等于把数据锁死。
 */
const target = computed<Component>(() => REGISTRY[props.type] ?? REGISTRY['remote-textNode'])
</script>

<template>
  <component :is="target" v-bind="nodeProps" />
</template>
