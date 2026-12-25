<!--
  3D 导演台节点（Vue 原生版）。

  页面、面板、时间轴、Agent 全部对齐 `web/3d-director` 的 React 导演台，
  但运行时代码已经 1:1 移植成 Vue + Three.js，不再加载任何 React / iframe。
  场景按节点 id 存在 localStorage（与 React 版一致），截图直接铺回画布。
-->
<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import { mediaUrl } from '@/utils/media'
import { toast } from '@/composables/toast'
import NodeSkeleton from './NodeSkeleton.vue'
import DirectorOverlay from '@/director3d/editor/DirectorOverlay.vue'
import { useUpstreamMedia } from '@/canvas3/upstream'
import { directorImageSource } from '@/director3d/editor/io/imageAnalysis'
import { t } from '@/i18n'

interface CapturePayload {
  dataUrl?: unknown
  fileName?: unknown
}

const props = defineProps<NodeProps<FlowNodeData>>()
const editing = ref(false)
const upstream = useUpstreamMedia(props, 'in', ['IMAGE'])
const route = useRoute()
const projectId = computed(() => String(route.params.id || ''))

const panoramaSource = computed(() => {
  const media = upstream.value
  if (!media || media.kind !== 'IMAGE' || !media.url) return undefined
  return directorImageSource(projectId.value, media.url, media.label || t('上游全景图'), media.source)
})

const preview = computed(() => {
  const stored = (props.data as Record<string, unknown>).preview
  if (typeof stored === 'string' && stored) return stored
  const out = props.data.outputs?.image
  return out && out.dataType === 'IMAGE' ? mediaUrl((out.value as { url?: string }).url || '') : ''
})

function open() {
  editing.value = true
}

function close() {
  editing.value = false
}

async function dataUrlToFile(capture: CapturePayload, index: number): Promise<File> {
  const dataUrl = String(capture.dataUrl || '')
  if (!dataUrl) throw new Error(t('截图内容为空'))
  const response = await fetch(dataUrl)
  const blob = await response.blob()
  const rawName = String(capture.fileName || '').trim()
  const fallback = `${t('导演台截图')}-${Date.now()}-${index + 1}.png`
  const fileName = (rawName || fallback).replace(/[\\/:*?"<>|]/g, '-')
  return new File([blob], fileName, { type: blob.type || 'image/png' })
}

async function placeCaptures(captures: CapturePayload[]) {
  if (!captures.length) return
  const emit = props.data.emit
  if (!emit?.placeImages) {
    toast(t('当前画布版本不支持截图落图，请刷新页面后重试'), true)
    return
  }
  try {
    const files: Array<{ file: File; label: string }> = []
    for (const [index, capture] of captures.entries()) {
      const file = await dataUrlToFile(capture, index)
      files.push({ file, label: file.name.replace(/\.[^.]+$/, '') || t('导演台截图') })
    }
    const placed = await emit.placeImages(props.id, files, new AbortController().signal)
    const first = placed[0]
    if (first?.url) {
      ;(props.data as Record<string, unknown>).preview = first.url
      fireNode(props.data, props.id, 'dirty')
    }
    toast(t('已把 {0} 张导演台截图铺到画布').replace('{0}', String(placed.length)))
  } catch (error) {
    toast(error instanceof Error ? error.message : t('截图落画布失败'), true)
  }
}

function onCaptures(items: Array<{ dataUrl: string; fileName: string }>) {
  void placeCaptures(items)
}

async function placeVideo(item: { file: File; label: string }) {
  const emit = props.data.emit
  if (!emit?.placeVideos) {
    toast(t('当前画布版本不支持视频落图，请刷新页面后重试'), true)
    return
  }
  try {
    const placed = await emit.placeVideos(
      props.id,
      [{ file: item.file, label: item.label }],
      new AbortController().signal,
    )
    if (!placed.length) return
    toast(t('参考视频已铺到画布，连到视频生成节点即可作为动作参考'))
  } catch (error) {
    toast(error instanceof Error ? error.message : t('参考视频落画布失败'), true)
  }
}

function onVideo(item: { file: File; label: string }) {
  void placeVideo(item)
}

function onSnapshot(dataUrl: string) {
  if (!dataUrl) return
  ;(props.data as Record<string, unknown>).preview = dataUrl
  fireNode(props.data, props.id, 'dirty')
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="n3-wrap">
      <button
        type="button"
        class="n3-dir nodrag"
        :title="t('打开三维导演台')"
        @pointerdown.stop
        @dblclick.stop
        @click.stop="open()"
      >
        <img v-if="preview" :src="mediaUrl(preview)" alt="" draggable="false" />
        <span v-else class="n3-dir-empty">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path
              d="M12 3l8 4.5v9L12 21l-8-4.5v-9zM12 12l8-4.5M12 12v9M12 12L4 7.5"
              fill="none"
              stroke="currentColor"
              stroke-width="1.1"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
          <em>{{ t('打开导演台') }}</em>
          <span class="n3-dir-hint">{{ t('角色 · 机位 · 姿态 · 时间轴 · 截图') }}</span>
        </span>
      </button>
      <p class="n3-dir-tip">{{ t('与 React 导演台同版界面；纯 Vue 实现，截图直接铺回画布') }}</p>
    </div>

    <DirectorOverlay
      v-if="editing"
      :instance-id="props.data.directorSceneId || props.id"
      :project-id="projectId"
      :panorama="panoramaSource"
      @close="close"
      @captures="onCaptures"
      @video="onVideo"
      @snapshot="onSnapshot"
    />
  </NodeSkeleton>
</template>

<style scoped>
.n3-wrap {
  display: flex;
  flex-direction: column;
  gap: 8px;
  height: 100%;
}

.n3-dir {
  position: relative;
  display: grid;
  flex: 1;
  place-items: center;
  width: 100%;
  min-height: 148px;
  overflow: hidden;
  padding: 0;
  border: 0;
  border-radius: 12px;
  background: color-mix(in srgb, var(--cn-text) 4%, transparent);
  cursor: pointer;
}

.n3-dir:hover {
  background: color-mix(in srgb, var(--cn-text) 7%, transparent);
}

.n3-dir > img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.n3-dir-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  color: var(--cn-dim);
}

.n3-dir-empty svg {
  width: 44px;
  height: 44px;
  opacity: 0.55;
}

.n3-dir-empty em {
  font-size: 13px;
  font-style: normal;
  color: var(--cn-muted);
}

.n3-dir-hint {
  padding: 0 12px;
  font-size: 10px;
  line-height: 1.4;
  text-align: center;
  opacity: 0.8;
}

.n3-dir-tip {
  margin: 0;
  color: var(--cn-dim);
  font-size: 10.5px;
  line-height: 1.4;
  text-align: center;
}
</style>
