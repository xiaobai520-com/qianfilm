/**
 * 逐帧拉片（对齐 Toonflow 的 frameAnalysisNode）。
 *
 * 干什么：把一个视频切成若干个镜头，每个镜头出一张关键帧，并把镜头清单
 * 作为产物往右传（Toonflow 的做法是直接往画布上铺一组「图片节点 + 分组」）。
 *
 * 这里是浏览器内真跑：
 *   1. 从 `in` 端口（或本地上传）拿视频地址；
 *   2. `canvas3/frameDetect.ts` 用视频标签 + canvas 抽帧、算直方图差、切镜；
 *   3. 切完把镜头表写进 `data.scenes`（跟着节点落库），
 *      并把「关键帧拼成的联系图」当作 image 产物挂到节点上，方便右边预览。
 *
 * 为什么不铺一堆图片节点：那需要往画布上批量建节点 + 建分组，
 * 由主页面统一做（节点组件不该去调 addNodes）。这里只在 `emit` 桥里
 * 发一个 `openTool('frames')` 请求，主页面决定怎么落。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import { emitOutput, mediaOutput, useNum, useStr } from './nodeShared'
import { useUpstreamMedia } from '@/canvas3/upstream'
import { detectScenes, formatSeconds, type DetectedScene } from '@/canvas3/frameDetect'
import { mediaUrl } from '@/utils/media'
import { useMediaUpload } from './useMediaUpload'
import { toast } from '@/composables/toast'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()

/** 上游接进来的视频（`in` 端口），或本地上传的。按边查源节点，不读 outputs.in。 */
const upstreamVideo = useUpstreamMedia(props, 'in')
const upstream = computed(() => upstreamVideo.value?.kind === 'VIDEO' ? mediaUrl(upstreamVideo.value.url) : '')
/** 本地上传的那份（存在 data.localVideo 里，不占输出口 —— 拉片的结果才是产物）。 */
const localVideo = useStr(props, 'localVideo')
const source = computed(() => upstream.value || mediaUrl(localVideo.value))

const progress = useNum(props, 'progress', 0)
const progressLabel = useStr(props, 'progressLabel')

/** 已经跑过的结果（落库，刷新还在）。 */
interface ScenesData {
  scenes?: DetectedScene[]
  duration?: number
  width?: number
  height?: number
  warning?: string
  analyzedAt?: string
}
const result = computed<ScenesData>(() => (props.data as Record<string, unknown>).result as ScenesData || {})
const scenes = computed(() => result.value.scenes || [])

// useStr / useNum 返回的是只读 computed（只读 props.data）。
// 这两个值要给用户改，所以用可写 ref + 写回 data，别直接绑只读 computed ——
// v-model 绑只读 computed 在编译期不报错，运行时改了不生效，最难查。
const defaults = props.data as Record<string, unknown>
if (!defaults.method) defaults.method = 'adaptive'

const method = useStr(props, 'method')
const showSettings = ref(false)

/** 切算法：改完标脏，否则下次分析还用旧设置。 */
function setMethod(next: string) {
  defaults.method = next
  fireNode(props.data, props.id, 'dirty')
}

/** 最短镜头（秒）。数字输入要能改，所以单独一个 ref 双向绑定。 */
const minScene = ref(Number(defaults.minSceneSeconds) || 1)
function setMinScene(next: number) {
  const v = Math.min(30, Math.max(0.2, Number(next) || 1))
  minScene.value = v
  defaults.minSceneSeconds = v
  fireNode(props.data, props.id, 'dirty')
}

const uploading = useMediaUpload('video', (url, _mimeType, file) => {
  defaults.localVideo = url
  defaults.result = undefined
  props.data.runtime = { status: 'idle' }
  if (!props.data.label || props.data.label === '逐帧拉片') props.data.label = file.name
  fireNode(props.data, props.id, 'dirty')
})

const analyzing = ref(false)
let controller: AbortController | null = null

async function run() {
  if (analyzing.value) return
  const url = source.value
  if (!url) {
    toast(t('先把视频连到左边，或点上传'), true)
    return
  }
  analyzing.value = true
  controller = new AbortController()
  props.data.runtime = { status: 'running' }
  ;(props.data as Record<string, unknown>).progress = 0
  try {
    const detected = await detectScenes(url, {
      method: method.value === 'content' ? 'content' : 'adaptive',
      minSceneSeconds: Math.max(0.2, minScene.value),
      frames: true,
      signal: controller.signal,
      onProgress: (percent, label) => {
        ;(props.data as Record<string, unknown>).progress = percent
        ;(props.data as Record<string, unknown>).progressLabel = label
      },
    })
    if (source.value !== url) {
      props.data.runtime = { status: 'idle' }
      return
    }
    ;(props.data as Record<string, unknown>).result = {
      scenes: detected.scenes,
      duration: detected.duration,
      width: detected.width,
      height: detected.height,
      warning: detected.warning,
      analyzedAt: new Date().toISOString(),
    } satisfies ScenesData

    // 产物：第一张关键帧当缩略图（能不能连出去由节点的 handles 决定 ——
    // 拉片节点只有 in 口，所以这里写 image 不会被当成可连的输出，
    // 但 preview 区能显示它，用户能立刻看到「切出了几个镜头」）。
    if (detected.scenes[0]?.image) {
      emitOutput(props, 'preview', mediaOutput('IMAGE', detected.scenes[0].image, 'image/jpeg'))
    }
    props.data.runtime = { status: 'completed' }
    fireNode(props.data, props.id, 'dirty')
    toast(t('拉片完成：{0} 个镜头').replace('{0}', String(detected.scenes.length)))
  } catch (err) {
    if (err instanceof DOMException && err.name === 'AbortError') {
      props.data.runtime = { status: 'idle' }
      return
    }
    const msg = err instanceof Error ? err.message : '拉片失败'
    props.data.runtime = { status: 'failed', error: msg }
    toast(msg, true)
  } finally {
    analyzing.value = false
    controller = null
    ;(props.data as Record<string, unknown>).progress = 0
    ;(props.data as Record<string, unknown>).progressLabel = ''
  }
}

function cancel() {
  controller?.abort()
}

/** 把镜头清单铺到画布（主页面接 `openTool('frames')`）。 */
function spillToCanvas() {
  if (!scenes.value.length) return
  fireNode(props.data, props.id, 'openTool', 'frames')
}

onBeforeUnmount(() => controller?.abort())

const meta = computed(() => {
  const r = result.value
  if (!r.duration) return ''
  const bits = [formatSeconds(r.duration)]
  if (r.width) bits.push(`${r.width} × ${r.height}`)
  bits.push(t('{0} 个镜头').replace('{0}', String(scenes.value.length)))
  return bits.join(' · ')
})
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="n3-fa">
      <!-- 有结果：镜头条 -->
      <div v-if="scenes.length" class="n3-fa-strip">
        <button
          v-for="scene in scenes.slice(0, 8)"
          :key="scene.index"
          type="button"
          class="n3-fa-shot nodrag"
          :title="`${formatSeconds(scene.start)} – ${formatSeconds(scene.end)}`"
          @pointerdown.stop
          @click.stop="scene.image && fireNode(props.data, props.id, 'open', scene.image)"
        >
          <img v-if="scene.image" :src="scene.image" alt="" draggable="false" />
          <span v-else class="n3-fa-noshot">{{ scene.index + 1 }}</span>
          <em>{{ formatSeconds(scene.start) }}</em>
        </button>
        <div v-if="scenes.length > 8" class="n3-fa-more">+{{ scenes.length - 8 }}</div>
      </div>

      <!-- 没结果：上传区 / 上游等待 -->
      <div v-else class="n3-fa-empty" :class="{ 'is-linked': !!source }" @dragover.prevent @drop="!analyzing && uploading.onDrop($event)">
        <template v-if="source">
          <p>{{ upstream ? t('上游视频已就位') : t('视频已上传') }}</p>
          <button type="button" class="n3-btn nodrag" :disabled="analyzing || uploading.uploading.value" @pointerdown.stop @click.stop="run()">
            {{ analyzing ? t('分析中…') : t('开始拉片') }}
          </button>
        </template>
        <template v-else>
          <button type="button" class="n3-fa-pick nodrag" :disabled="uploading.uploading.value" @pointerdown.stop @click.stop="uploading.pick()">
            <svg viewBox="0 0 24 24" aria-hidden="true">
              <path d="M4 6h11v12H4zM15 10l5-3v10l-5-3z" fill="none" stroke="currentColor" stroke-width="1.3" />
            </svg>
            <span>{{ uploading.uploading.value ? `${t('上传中')} ${uploading.progress.value}%` : t('选择视频') }}</span>
          </button>
        </template>
      </div>
      <input :ref="uploading.setInput" type="file" accept="video/mp4,.mp4" hidden @change="uploading.onChange" />

      <!-- 进度 -->
      <div v-if="analyzing || (progress > 0 && progress < 100)" class="n3-fa-prog">
        <div class="n3-fa-bar"><i :style="{ width: `${progress}%` }" /></div>
        <span>{{ progressLabel || t('分析中') }} · {{ progress }}%</span>
      </div>

      <!-- 元信息 + 操作 -->
      <div v-if="source || scenes.length" class="n3-fa-foot nodrag" @pointerdown.stop>
        <span class="n3-fa-meta">{{ meta }}</span>
        <button type="button" class="n3-btn is-text" :disabled="analyzing" @click.stop="showSettings = !showSettings">
          {{ t('设置') }}
        </button>
        <button v-if="analyzing" type="button" class="n3-btn is-text" @click.stop="cancel()">{{ t('取消') }}</button>
        <button v-else-if="scenes.length" type="button" class="n3-btn is-text" :disabled="!source || uploading.uploading.value" @click.stop="run()">{{ t('重跑') }}</button>
        <button v-if="localVideo && !upstream && !analyzing" type="button" class="n3-btn is-text"
          :disabled="uploading.uploading.value" @click.stop="uploading.pick()">{{ uploading.uploading.value ? t('上传中') : t('更换视频') }}</button>
        <button v-if="scenes.length" type="button" class="n3-btn is-text" @click.stop="spillToCanvas()">{{ t('铺到画布') }}</button>
      </div>

      <!-- 检测设置 -->
      <div v-if="showSettings" class="n3-fa-settings nodrag" @pointerdown.stop>
        <label>
          <span>{{ t('算法') }}</span>
          <select :value="method" @change="setMethod(($event.target as HTMLSelectElement).value)">
            <option value="adaptive">{{ t('自适应变化') }}</option>
            <option value="content">{{ t('固定阈值') }}</option>
          </select>
        </label>
        <label>
          <span>{{ t('最短镜头') }}</span>
          <input
            :value="minScene"
            type="number"
            min="0.2"
            max="30"
            step="0.2"
            @change="setMinScene(Number(($event.target as HTMLInputElement).value))"
          /> {{ t('秒') }}
        </label>
        <p>{{ t('阈值越低切得越碎；最短镜头限制连续的闪白不被拆成一堆小段。') }}</p>
      </div>

      <p v-if="result.warning" class="n3-fa-warn">{{ result.warning }}</p>
      <p v-if="props.data.runtime?.status === 'failed'" class="n3-fa-err">{{ props.data.runtime?.error }}</p>
    </div>
  </NodeSkeleton>
</template>

<style scoped>
.n3-fa {
  display: flex;
  flex-direction: column;
  gap: 7px;
  height: 100%;
}

.n3-fa-strip {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.n3-fa-shot {
  position: relative;
  width: 56px;
  height: 38px;
  overflow: hidden;
  padding: 0;
  border: 1px solid var(--cn-card-border);
  border-radius: 4px;
  background: color-mix(in srgb, var(--cn-text) 5%, transparent);
  cursor: zoom-in;
}

.n3-fa-shot > img {
  display: block;
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.n3-fa-shot > em {
  position: absolute;
  right: 1px;
  bottom: 0;
  padding: 0 3px;
  border-radius: 3px 0 0 0;
  background: rgba(0, 0, 0, 0.66);
  color: #fff;
  font-size: 8.5px;
  font-style: normal;
  font-variant-numeric: tabular-nums;
}

.n3-fa-noshot {
  display: grid;
  place-items: center;
  height: 100%;
  color: var(--cn-dim);
  font-size: 11px;
}

.n3-fa-more {
  display: grid;
  place-items: center;
  width: 34px;
  height: 38px;
  border-radius: 4px;
  background: color-mix(in srgb, var(--cn-text) 6%, transparent);
  color: var(--cn-dim);
  font-size: 10.5px;
}

.n3-fa-empty {
  display: grid;
  flex: 1;
  place-items: center;
  gap: 8px;
  min-height: 96px;
  border: 1px dashed color-mix(in srgb, var(--cn-text) 13%, transparent);
  border-radius: 7px;
  color: var(--cn-dim);
  font-size: 11.5px;
  text-align: center;
}

.n3-fa-empty.is-linked {
  border-color: color-mix(in srgb, var(--cn-accent) 40%, transparent);
  background: var(--cn-accent-soft);
  color: var(--cn-muted);
}

.n3-fa-pick {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 8px 14px;
  border: 0;
  border-radius: 7px;
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: 11.5px;
  cursor: pointer;
}

.n3-fa-pick:hover {
  background: color-mix(in srgb, var(--cn-text) 6%, transparent);
  color: var(--cn-text);
}

.n3-fa-pick svg {
  width: 26px;
  height: 26px;
  opacity: 0.7;
}

.n3-fa-prog {
  display: flex;
  flex-direction: column;
  gap: 4px;
  color: var(--cn-dim);
  font-size: 10.5px;
}

.n3-fa-bar {
  height: 3px;
  overflow: hidden;
  border-radius: 2px;
  background: color-mix(in srgb, var(--cn-text) 10%, transparent);
}

.n3-fa-bar > i {
  display: block;
  height: 100%;
  border-radius: 2px;
  background: var(--cn-accent);
  transition: width 160ms ease;
}

.n3-fa-foot {
  display: flex;
  align-items: center;
  gap: 4px;
}

.n3-fa-meta {
  flex: 1;
  overflow: hidden;
  color: var(--cn-dim);
  font-size: 10.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.n3-btn {
  flex: none;
  height: 22px;
  padding: 0 8px;
  border: 1px solid var(--cn-card-border);
  border-radius: 5px;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 10.5px;
  cursor: pointer;
}

.n3-btn:hover:not(:disabled) {
  border-color: var(--cn-accent);
  color: var(--cn-accent);
}

.n3-btn:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}

.n3-btn.is-text {
  border-color: transparent;
}

.n3-btn.is-text:hover:not(:disabled) {
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
}

.n3-fa-settings {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 7px 8px;
  border: 1px solid var(--cn-card-border);
  border-radius: 7px;
  background: var(--cn-node-bg-2);
}

.n3-fa-settings label {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--cn-muted);
  font-size: 10.5px;
}

.n3-fa-settings label > span {
  flex: 0 0 56px;
  color: var(--cn-dim);
}

.n3-fa-settings select,
.n3-fa-settings input {
  flex: 1;
  min-width: 0;
  height: 22px;
  padding: 0 4px;
  border: 1px solid var(--cn-card-border);
  border-radius: 4px;
  outline: none;
  background: var(--cn-node-bg);
  color: var(--cn-text);
  font: inherit;
  font-size: 10.5px;
}

.n3-fa-settings p {
  margin: 0;
  color: var(--cn-dim);
  font-size: 10px;
  line-height: 1.5;
}

.n3-fa-warn {
  margin: 0;
  color: var(--cn-warn);
  font-size: 10.5px;
  line-height: 1.5;
}

.n3-fa-err {
  margin: 0;
  color: var(--cn-danger);
  font-size: 10.5px;
  line-height: 1.5;
}
</style>
