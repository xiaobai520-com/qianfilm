/**
 * 镜头画面监视器，原项目 editor-ui.js:15 preview()。
 *
 *   div.tm-monitor[--tm-ratio] > div.tm-screen
 *     > (video#tm-player | img | div.tm-no-media)
 *     > div#tm-caption.tm-caption[style][aria-live=off]
 *
 * 字幕层不从模板填字：原 bindEditor() 拿到节点后按播放头位置写 textContent，
 * 没有可见 cue 时置空并 hidden。这里用 captionAt() 算同一个结果。
 */
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { fmt } from '@/utils/format'
import { mediaUrl } from '@/utils/media'
import { captionAt } from '@/utils/shot-core'
import type { Episode, MediaRef, Project, Shot } from '@/types'
import { voiceDesignEnabled } from '@/config/studio'
import { t } from '@/i18n'

const props = defineProps<{
  project: Project
  episode: Episode
  shot?: Shot
  /** 播放头位置（秒，相对当前镜头），由外部拖动时间轴维护 */
  playhead?: number
  /** 分段预览从整条素材的开头播放。 */
  segmentPreview?: boolean
  /**
   * 是否在画面上叠字幕层。
   *
   * 默认 **关闭**（2026-11-16 用户反馈「分段视频里面不能有字幕」）：
   * 镜头视频这一阶段看的是「画面本身对不对」——人物长相、构图、运镜是否与
   * 分镜一致。叠一层 DOM 字幕会盖住脸和关键动作，而且在预览里看起来就像
   * 「视频被烧了字幕」，用户没法判断到底是模型画错了还是界面叠上去的。
   * 台词字幕在「字幕与导出」阶段由 SubtitleEditor 单独预览，那里才需要字幕。
   */
  showCaption?: boolean
}>()

/**
 * 播放用哪条视频。
 *
 * 【previewVideo 只在自定义音色启用时用】previewVideo 是「原声 + 后期 TTS 配音」
 * 的混音副本（见 worker/autodub.go）。2026-11-20 用户要求只用视频模型自带的声音、
 * 不要合成声音，但老项目的镜头里还挂着这些副本 —— 如果播放器照旧优先取它，
 * 用户听到的仍是那把后期嗓子，「不要合成声音」等于没生效。
 * 关掉自定义音色时一律回到 shot.video 原片，预览与导出听到的才是同一个声音。
 */
function videoUrl(s: Shot): string {
  const src = voiceDesignEnabled.value ? s.previewVideo || s.video : s.video
  if (!src) return ''
  return mediaUrl(typeof src === 'string' ? src : (src as MediaRef).url)
}

/**
 * 本镜头在视频素材里的**起点**。
 *
 * 【为什么还要起点】分段合成时，一条视频是**多个镜头共用**的：段内第 1 镜
 * sourceStart=0，第 2 镜 sourceStart=上一镜时长，以此类推。点第 3 个镜头
 * （sourceStart=11s）时如果从头播，画面是第 1 个镜头的内容 —— 2026-11-19 用户
 * 投诉过「人物在第 1 个镜头里说话，声音却配到了别的片段上」。
 * 导出成片时 render/episode.go 有 `-ss sourceStart`，所以成片是对的。
 *
 * 【为什么不再有「终点」】2026-11-20 用户第二次反馈「播放器还是播放不了完整的视频」。
 * 上一版给 `clipEnd` 加了真实时长校验，但只要还保留「播到某处就 pause 并回跳」，
 * 用户就永远看不到整条素材：模型实际出片时长和剧本 duration 差一点、用户改过时长、
 * 或者只是想往后拖看看下一镜 —— 全都会被这个自动回跳打断。
 *
 * 现在的口径：**起点归我们，播放权归用户**。
 * 切镜头时把播放头放到 sourceStart（保证第一帧是对的），之后完全不干预 ——
 * 不 pause、不回跳，原生 controls 可拖到整条素材的任意位置。
 */
const clipStart = computed(() => {
  if (props.segmentPreview) return 0
  const v = Number(props.shot?.sourceStart)
  return Number.isFinite(v) && v > 0 ? v : 0
})

const player = ref<HTMLVideoElement | null>(null)

/** 把播放头挪到本镜头起点。媒体片段的 #t= 各浏览器行为不一，统一手动 seek。 */
function seekToClipStart() {
  const v = player.value
  if (!v) return
  const start = clipStart.value
  // 不能加 `start > 0.02` 的前置条件：段内第 1 镜 sourceStart=0，
  // 从第 2 镜切回第 1 镜时不 seek 就会停在「上一镜播到的位置」甚至片尾，
  // 用户点播放先看到一段空白/静止画面。差异够小才跳过。
  if (Math.abs(v.currentTime - start) > 0.2) {
    try {
      v.currentTime = start
    } catch {
      /* 元数据还没到，onLoadedMetadata 会再来一次 */
    }
  }
}

function onLoadedMetadata() {
  seekToClipStart()
  updatePlayback()
}

function updatePlayback() {
  const v = player.value
  if (!v) return
  local.value = Math.max(0, v.currentTime - clipStart.value)
}

function imageUrl(s: Shot): string {
  if (!s.image) return ''
  return mediaUrl(typeof s.image === 'string' ? s.image : (s.image as MediaRef).url)
}

/** 字幕层内联样式，原 preview() 里那段三元判断原样搬过来 */
const captionStyle = computed(() => {
  const st = (props.episode as { delivery?: { subtitleStyle?: { color?: string; size?: number; position?: string; background?: boolean } } })
    .delivery?.subtitleStyle
  return {
    color: st?.color || '#ffffff',
    '--caption-size': String(st?.size || 32),
    ...(st?.position === 'top' ? { top: '5%', bottom: 'auto' } : {}),
    ...(st?.position === 'middle' ? { top: '45%', bottom: 'auto' } : {}),
    ...(st?.background ? { background: '#000a' } : {}),
  }
})

const local = ref(props.playhead || 0)
watch(
  // 同上：返回原始值，别返回数组（数组每次都是新引用，等于监听「每次渲染」）。
  () => `${props.shot?.id ?? ''}|${props.playhead ?? ''}`,
  () => {
    local.value = props.playhead || 0
  },
)
watch(
  // getter 必须返回**原始值**（拼成字符串），不能返回数组。
  // 返回数组时 Vue 每次都拿到一个新数组，Object.is 比较必然判为「变了」，
  // 于是父级任何一次重新渲染（任务进度推送、项目静默回拉…）都会触发回调，
  // 把播放头拽回 sourceStart —— 用户那边看到的就是「播几秒就退回开头」。
  // 拼成一个 key 后，只有真正的镜头切换 / 起点变更才会重定位。
  () => `${props.shot?.id ?? ''}|${clipStart.value}`,
  () => {
    local.value = 0
    const v = player.value
    // 同一个分段里切换镜头时 <video> 的 src 完全没变（三个镜头共用一条视频），
    // loadedmetadata 不会再触发，必须手动把播放头挪到新镜头的起点，
    // 否则点第 3 个镜头看到的还是第 1 个镜头的画面。
    // 编辑里改了「视频素材起点」也要跟着重定位。
    seekToClipStart()
    if (v && Number.isFinite(v.duration)) updatePlayback()
  },
  { flush: 'post' },
)

// 切镜头时播放头的定位由 loadedmetadata + 上面那个 watch 负责，没有别的旁路逻辑。

const caption = computed(() => captionAt(props.shot, local.value))
</script>

<template>
  <div class="tm-monitor" :class="{ 'is-segment-preview': segmentPreview }" :style="{ '--tm-ratio': project.ratio.replace(':', ' / ') }">
    <div class="tm-screen">
      <video
        v-if="shot && videoUrl(shot)"
        id="tm-player"
        ref="player"
        :src="videoUrl(shot)"
        controls
        playsinline
        preload="metadata"
        @loadedmetadata="onLoadedMetadata"
        @timeupdate="updatePlayback"
      />
      <img v-else-if="shot && imageUrl(shot)" :src="imageUrl(shot)" :alt="t('当前镜头画面')" />
      <div v-else class="tm-no-media">
        <span>▶</span>
        <strong>{{ fmt('镜头 {0}', episode.shots.findIndex((s) => s.id === shot?.id) + 1) }}</strong>
        <p>{{ t('生成或上传视频后可播放、定位与连续预览') }}</p>
      </div>
      <div
        v-if="showCaption"
        v-show="caption"
        id="tm-caption"
        class="tm-caption"
        :style="captionStyle"
        aria-live="off"
      >{{ caption }}</div>
    </div>
  </div>
</template>

<style scoped>
.tm-monitor.is-segment-preview {
  display: block;
  flex: none;
  min-height: 0;
}

.is-segment-preview .tm-screen {
  display: block;
  min-height: 160px;
  max-height: min(480px, 48dvh);
}

.is-segment-preview :is(video, img) {
  position: absolute;
  inset: 0;
  display: block;
  width: 100%;
  height: 100%;
  object-fit: contain;
}

.is-segment-preview .tm-no-media {
  display: grid;
  min-height: 160px;
  place-content: center;
}
</style>
