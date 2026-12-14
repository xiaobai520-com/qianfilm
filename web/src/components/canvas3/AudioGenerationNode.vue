/**
 * 音频生成节点（对齐 Toonflow 的 audioGenerationNode）。
 *
 * 上游：文本（台词/描述）、音频（参考音色）、图片（多模态参考），产物是 audio 口。
 *
 * 后端现状（2026-11-25 已恢复）：
 *
 * 2026-11-20 曾为了「成片只用视频模型原声」把整条画布 TTS 停掉，
 * 连带这个节点也点不动。那是**成片混音**的取舍，不该砍掉「我就想单独生成
 * 一段配音/旁白」这个基本能力 —— 用户明确要求恢复。
 *
 * 现在的分工：
 *   - 音频节点 = 独立 TTS 产出，能播、能连下游；
 *   - 视频节点的声音 = 仍由视频模型自带（`CustomVoiceEnabled` 只管
 *     「视频这条片子要不要后期补配音」，与这里无关）。
 *
 * ## 参数区只放「真的会生效」的项
 *
 * 原来这里有 语种 / 采样率 / 格式 三个下拉。翻后端才发现它们**一个都没往下传**：
 * `provider.GenerateSpeech(ctx, httpc, cfg, ffmpeg, mediaDir, text, voice, speed, pitch)`
 * 的签名里只有 text / voice / speed / pitch 四项，语种靠音色自身决定，
 * 采样率与封装格式由网关固定。也就是说那三个下拉是纯装饰 —— 用户改了以为生效，
 * 实际声音一点没变，这比没有更糟。
 *
 * 现在换成后端真读的两项：
 *   - 音色 `voiceId` → ResolveRun 的 `dataStr(d, "voiceId")`，进 TTS 白名单校验；
 *   - 语速 `speed`   → 同上，后端夹在 0.5–2。
 *
 * 音色默认留空，交给后端 `provider.DefaultSpeechVoice()` 兜底（清朗青年）。
 * 这样新拖出来的节点不选音色也能直接生成，不会卡在「请选择已配置的配音音色」。
 */
<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import type { NodeProps } from '@vue-flow/core'
import type { FlowNodeData } from '@/canvas3/adapter'
import { fireNode } from '@/canvas3/adapter'
import NodeSkeleton from './NodeSkeleton.vue'
import PromptPanel from './PromptPanel.vue'
import { mediaOf, useNum, useStr } from './nodeShared'
import { speechVoices } from '@/config/studio'
import { voiceLabel, voiceGender } from '@/config/voices'
import { t } from '@/i18n'

const props = defineProps<NodeProps<FlowNodeData>>()

const prompt = useStr(props, 'prompt')
const model = useStr(props, 'speechModel')
const voiceId = useStr(props, 'voiceId')
const speed = useNum(props, 'speed', 1)

/** 音色列表：后端 /config 的 speechVoices（= 后台白名单 + 内置 44 音色的合并结果）。 */
const voices = computed(() => speechVoices.value)

/**
 * 按「男 / 女 / 童」分组，避免 40 来个音色在窄下拉里滚一长条。
 *
 * 分组用 `config/voices.ts` 的显式性别表，不靠 id 前缀猜 ——
 * MiniMax 命名不规范（`_IntellectualGirl` 结尾是 Girl 不是 _Girl，
 * `_Cute_Spirit` 压根没性别词），正则猜会把这两个女声扔进「其他」。
 *
 * 显式表里没有的（运营自填的克隆音色）才归「其他」。**任何 id 都不会被丢掉** ——
 * 丢一个就等于用户永远选不到那个音色。
 */
const GROUP_ORDER = [
  { key: 'male', label: '男声' },
  { key: 'female', label: '女声' },
  { key: 'child', label: '童声' },
] as const

const groups = computed(() => {
  const buckets: Record<string, { id: string; label: string }[]> = { male: [], female: [], child: [], other: [] }
  for (const id of voices.value) {
    const gender = voiceGender(id)
    buckets[gender || 'other'].push({ id, label: voiceLabel(id) })
  }
  const out: { key: string; label: string; items: { id: string; label: string }[] }[] = []
  for (const g of GROUP_ORDER) {
    if (buckets[g.key].length) out.push({ key: g.key, label: g.label, items: buckets[g.key] })
  }
  if (buckets.other.length) out.push({ key: 'other', label: '其他', items: buckets.other })
  return out
})

/** 当前选中的音色名（未选时显示后端会用的默认音色，让用户知道将听到谁的嗓子）。 */
const voiceName = computed(() => (voiceId.value ? voiceLabel(voiceId.value) : t('默认音色')))

const src = computed(() => mediaOf(props, 'audio'))

const running = computed(() => {
  const s = props.data.runtime?.status
  return s === 'running' || s === 'queued'
})

const failed = computed(() => props.data.runtime?.status === 'failed')
const errorText = computed(() => String(props.data.runtime?.error || ''))

/**
 * 语速用「档位」而不是连续滑块。
 *
 * 配音语速 0.5–2 是很大的区间，滑块拖到 1.37 这种值听感上没有意义，
 * 而且滑块在小卡片里容易误触。给 5 个常用档，够用且一按就准。
 */
const SPEEDS = [
  [0.75, '慢'],
  [0.9, '稍慢'],
  [1, '标准'],
  [1.15, '稍快'],
  [1.35, '快'],
] as const

const speedLabel = computed(() => SPEEDS.find(([v]) => Math.abs(v - speed.value) < 0.01)?.[1] || `${speed.value}x`)

const generate = () => fireNode(props.data, props.id, 'run')

/**
 * 试听：用浏览器自带 speechSynthesis 读一小段，不是真的调 TTS。
 *
 * 目的只是让用户「听个大概」判断男声女声、老年少年 —— 后端音色没法在
 * 客户端采样，真要精确试听得走一次付费 TTS，不适合放在下拉切换时触发。
 * 所以这里明确只做性别/年龄的粗略演示，且失败静默（很多环境没装中文语音）。
 */
const previewing = ref(false)

function previewVoice() {
  const synth = window.speechSynthesis
  if (!synth) return
  synth.cancel()
  const name = voiceName.value
  const u = new SpeechSynthesisUtterance(`这是一段试听，当前音色是${name}`)
  u.lang = 'zh-CN'
  // 用音色名里的线索粗调音高，让不同音色听感上有点区分
  const isFemale = /女|妹|姐|母|阿姨|奶奶|萌/.test(name)
  const isChild = /童|学弟|学妹/.test(name)
  const isElder = /长辈|老年|阿姨|奶奶|爷爷/.test(name)
  u.pitch = isChild ? 1.4 : isFemale ? 1.15 : isElder ? 0.85 : 1
  u.rate = speed.value
  u.onstart = () => (previewing.value = true)
  u.onend = () => (previewing.value = false)
  u.onerror = () => (previewing.value = false)
  synth.speak(u)
}

onBeforeUnmount(() => window.speechSynthesis?.cancel())

/** 音频控件在底部，按波形区域时允许拖动节点。 */
function onAudioPointerDown(event: PointerEvent) {
  const el = event.currentTarget as HTMLElement | null
  if (!el) return
  const rect = el.getBoundingClientRect()
  if (event.clientY > rect.bottom - 44) event.stopPropagation()
}
</script>

<template>
  <NodeSkeleton v-bind="props">
    <div class="n3-aud">
      <div class="n3-aud-media" :class="{ 'is-empty': !src }">
        <audio v-if="src" :src="src" controls preload="metadata" @pointerdown="onAudioPointerDown" />
        <div v-else class="n3-aud-empty">
          <div class="n3-aud-wave" aria-hidden="true">
            <i v-for="n in 22" :key="n" :style="{ height: `${18 + ((n * 37) % 62)}%` }" />
          </div>
          <span>{{ failed && errorText ? errorText : t('生成后这里播放音频') }}</span>
        </div>
      </div>
    </div>

    <template #bottom>
      <PromptPanel
        v-model="prompt"
        v-model:model="model"
        :node-id="props.id"
        kind="audio"
        optimize-kind="audio"
        :show-settings="true"
        :settings-summary="`${voiceName} · ${speedLabel}`"
        :running="running"
        @generate="generate"
      >
        <template #settings>
          <section class="n3-aud-settings">
            <label class="n3-aud-voice">
              <span>{{ t('音色') }}</span>
              <select :value="voiceId" :title="voiceName" @change="voiceId = ($event.target as HTMLSelectElement).value">
                <option v-if="!voiceId" value="">{{ t('默认音色') }}</option>
                <optgroup v-for="g in groups" :key="g.key" :label="g.label">
                  <option v-for="v in g.items" :key="v.id" :value="v.id">{{ v.label }}</option>
                </optgroup>
              </select>
              <button
                type="button"
                class="n3-aud-try"
                :class="{ 'is-on': previewing }"
                :title="t('试听（系统语音粗听音色，不是最终合成效果）')"
                :disabled="!voices.length"
                @click.stop="previewVoice"
              >
                ♫
              </button>
            </label>
            <label class="n3-aud-speed">
              <span>{{ t('语速') }}</span>
              <select :value="String(speed)" @change="speed = Number(($event.target as HTMLSelectElement).value)">
                <option v-for="[v, label] in SPEEDS" :key="v" :value="String(v)">{{ label }}</option>
                <option v-if="!SPEEDS.some(([v]) => Math.abs(v - speed) < 0.01)" :value="String(speed)">
                  {{ speedLabel }}
                </option>
              </select>
            </label>
          </section>
        </template>
      </PromptPanel>
    </template>
  </NodeSkeleton>
</template>

<style scoped>
.n3-aud {
  display: flex;
  flex-direction: column;
  gap: 6px;
  height: 100%;
}

.n3-aud-media {
  display: grid;
  flex: 1;
  place-items: center;
  overflow: hidden;
  min-height: 84px;
  border-radius: 12px;
}

.n3-aud-media.is-empty {
  border: 0;
  background: transparent;
}

.n3-aud-media > audio {
  width: 100%;
}

.n3-aud-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  padding: 12px;
  color: var(--cn-dim);
  font-size: 11.5px;
  text-align: center;
}

/* 伪波形：纯 CSS 竖条，不用 canvas —— 空态画个静态波形足够表达「这是音频」 */
.n3-aud-wave {
  display: flex;
  align-items: center;
  gap: 2px;
  width: 100%;
  max-width: 180px;
  height: 34px;
}

.n3-aud-wave > i {
  flex: 1;
  min-width: 2px;
  border-radius: 1px;
  background: color-mix(in srgb, var(--cn-text) 22%, transparent);
}

.n3-aud-settings {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 14px 16px;
  border-top: 1px solid rgba(255, 255, 255, 0.06);
}

.n3-aud-settings label {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  padding: 2px 4px;
  border-radius: 5px;
  background: color-mix(in srgb, var(--cn-text) 4%, transparent);
}

/* 音色名较长（「Chinese (Mandarin)…」会回落到裸 id），给它更多宽度 */
.n3-aud-voice {
  flex: 1 1 auto;
}

.n3-aud-speed {
  flex: 0 0 74px;
}

.n3-aud-settings span {
  flex: none;
  color: var(--cn-dim);
  font-size: 10.5px;
}

.n3-aud-settings select {
  flex: 1;
  min-width: 0;
  height: 20px;
  padding: 0;
  border: 0;
  outline: none;
  background: transparent;
  color: var(--cn-muted);
  font: inherit;
  font-size: 10.5px;
  cursor: pointer;
}

/* 展开后的选项面板是**操作系统原生控件**，不吃 `background: transparent`。
   暗色主题下它的背景由 `color-scheme: dark` 决定（深色），所以这里绝不能再写
   固定的深色字（曾经写死 #1d1d1f → 深色主题下黑字压深底，整列看不见）。
   统一跟随主题变量，并把背景也显式给出来，避免个别浏览器回落到白色面板。 */
.n3-aud-settings option {
  background: var(--cn-node-bg);
  color: var(--cn-text);
  font-size: 12px;
}

/* 分组标题：用次级色 + 小一号，别用默认粗体大字顶开卡片 */
.n3-aud-settings optgroup {
  background: var(--cn-node-bg);
  color: var(--cn-muted);
  font-size: 10.5px;
  font-weight: 600;
}

.n3-aud-try {
  display: grid;
  flex: none;
  place-items: center;
  width: 18px;
  height: 18px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: color-mix(in srgb, var(--cn-text) 8%, transparent);
  color: var(--cn-muted);
  font-size: 9px;
  line-height: 1;
  cursor: pointer;
}

.n3-aud-try:hover:not(:disabled) {
  background: color-mix(in srgb, var(--cn-accent) 24%, transparent);
  color: var(--cn-text);
}

.n3-aud-try.is-on {
  background: color-mix(in srgb, var(--cn-ok) 26%, transparent);
  color: var(--cn-ok);
}

.n3-aud-try:disabled {
  opacity: 0.4;
  cursor: not-allowed;
}
</style>
