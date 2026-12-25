/**
 * 音频节点（对齐 Toonflow 的 audioNode）。
 *
 * Toonflow 的音频节点很重（变速、PCM 预览、转写）。这里保留主干：
 * 上传 / 接上游、播放、看波形长度、替换。
 *
 * 波形用 CSS 画一排伪随机高度的竖条，不引 wavesurfer：
 * 只是一个「这是音频」的视觉暗示，真波形要解码整段音频，节点只有 160px 高不值得。
 */
<script setup lang="ts">
import { computed } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import { emitOutput, mediaOf, mediaOutput, useStr } from './nodeShared'
import { useMediaUpload } from './useMediaUpload'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()

const src = computed(() => mediaOf(props, 'audio'))
const voiceCharacter = useStr(props, 'voiceCharacter')

const { uploading, progress, pick, setInput, accept, onChange, onDrop } = useMediaUpload('audio', (url, mimeType, file) => {
  emitOutput(props, 'audio', mediaOutput('AUDIO', url, mimeType))
  if (!props.data.label || props.data.label === '音频') props.data.label = file.name
  fireNode(props.data, props.id, 'dirty')
})

/**
 * 波形条：用文件名做种子，同一个文件每次渲染都一样。
 * 纯随机会导致每次重渲染都换一个形状，看起来像「音频变了」。
 */
const bars = computed(() => {
  const seed = (src.value || props.id || '').split('').reduce((sum, ch) => sum + ch.charCodeAt(0), 0)
  return Array.from({ length: 48 }, (_, i) => {
    const wave = Math.sin((i + seed) * 0.7) * 0.5 + Math.sin((i + seed) * 0.23) * 0.5
    return 20 + Math.abs(wave) * 80
  })
})

/** 音频控件在播放器内部，按在播放器上留给控件；按在波形区域时拖动节点。 */
function onAudioPointerDown(event: PointerEvent) {
  const el = event.currentTarget as HTMLElement | null
  if (!el) return
  const rect = el.getBoundingClientRect()
  if (event.clientY > rect.bottom - 44) event.stopPropagation()
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="n3-audio" @dragover.prevent @drop="onDrop">
      <template v-if="src">
        <div class="n3-wave" aria-hidden="true">
          <i v-for="(h, i) in bars" :key="i" :style="{ height: h + '%' }" />
        </div>
        <audio :src="src" controls preload="metadata" @pointerdown="onAudioPointerDown" />
        <input v-model.trim="voiceCharacter" class="n3-audio-role nodrag" maxlength="80" :disabled="data.canvasReadonly"
          :aria-label="t('角色音色参考')" :placeholder="t('填写角色名，作为音色参考')" />
      </template>
      <button v-else type="button" class="n3-drop" @click.stop="pick">
        <span class="n3-drop-icon">♫</span>
        <span>{{ t('上传音频，或从上游接一段') }}</span>
      </button>

      <div v-if="src" class="n3-audio-bar nodrag">
        <button type="button" :title="t('替换音频')" @click.stop="pick">⇄</button>
      </div>

      <div v-if="uploading" class="n3-progress">
        <span :style="{ width: progress + '%' }" />
      </div>
    </div>

    <input :ref="setInput" type="file" :accept="accept" style="display: none" @change="onChange" />
  </NodeSkeleton>
</template>

<style scoped>
.n3-audio {
  position: relative;
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 6px;
  height: 100%;
  min-height: 78px;
  border-radius: 7px;
}

.n3-drop {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 5px;
  width: 100%;
  height: 100%;
  min-height: 72px;
  border: 0;
  background: transparent;
  color: var(--cn-dim);
  font: inherit;
  font-size: 11.5px;
  cursor: pointer;
}

.n3-drop:hover {
  color: var(--cn-muted);
}

.n3-drop-icon {
  font-size: 17px;
}

.n3-wave {
  display: flex;
  align-items: center;
  gap: 2px;
  height: 34px;
  padding: 0 2px;
}

.n3-wave > i {
  flex: 1;
  min-width: 1px;
  border-radius: 1px;
  background: linear-gradient(
    to top,
    color-mix(in srgb, var(--cn-accent) 70%, transparent),
    color-mix(in srgb, var(--cn-accent) 22%, transparent)
  );
}

.n3-audio > audio {
  width: 100%;
  height: 30px;
}

.n3-audio-role {
  min-width: 0;
  padding: 4px 7px;
  border: 1px solid var(--cn-card-border);
  border-radius: 6px;
  background: var(--cn-node-bg);
  color: var(--cn-text);
  font: inherit;
}

.n3-audio-bar {
  position: absolute;
  top: 4px;
  right: 4px;
  opacity: 0;
  transition: opacity 120ms ease;
}

.n3-audio:hover .n3-audio-bar {
  opacity: 1;
}

.n3-audio-bar button {
  display: grid;
  place-items: center;
  width: 20px;
  height: 20px;
  padding: 0;
  border: 1px solid var(--cn-pill-border);
  border-radius: 5px;
  background: var(--cn-pill);
  color: var(--cn-muted);
  font: inherit;
  font-size: 10px;
  cursor: pointer;
}

.n3-progress {
  position: absolute;
  right: 8px;
  bottom: 6px;
  left: 8px;
  height: 2px;
  overflow: hidden;
  border-radius: 2px;
  background: color-mix(in srgb, var(--cn-text) 14%, transparent);
}

.n3-progress > span {
  display: block;
  height: 100%;
  background: var(--cn-accent);
  transition: width 220ms ease;
}
</style>
