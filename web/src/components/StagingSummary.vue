<script setup lang="ts">
/**
 * 镜头卡片里的「出场安排」块，对应原项目 staging-ui.js 的 stagingSummary()。
 *
 * 三种形态（2026-11-17 改）：
 *   ready  → header + p(剧情时段/灯光) + ul(每个资产的出入场) + 可选 speech
 *   stale  → 同上，但 header 下多一行淡提示「镜头改过了，以下为旧安排」
 *   missing→ header + p.staging-warning + 「AI 补齐出场安排」
 *
 * 【为什么改】用户投诉「每一个镜头都是 0 秒开始」—— 旧版每张卡片的 header
 * 都硬写一句「以下时间从本视频分段 0 秒开始」，三张卡片三句「0 秒」，
 * 扫一眼就是「全是 0 秒」。而 `entries[].start` 本身就都是 0（AI 产出的时间轴
 * 是「相对本镜、整镜覆盖」），只有加上段内 offset 才是段内位置。
 * 所以 header 现在写具体数字：「本镜在分段内 3–6 秒」，每张卡片都不同。
 *
 * 【另一个改动】「调整出场安排」按钮去掉了。旧版点它只是重跑一遍 shot-layout
 * （整段分镜重排），并不是调整时间轴 —— 名字和实际行为不符，等于骗人。
 * 现在只有 missing 时给「AI 补齐出场安排」，其余状态纯只读。
 *
 * 标题显示分段内的区间，出场和对白按本镜 0 秒起算，与镜头编辑表单一致。
 *
 * 【2026-11-18 v43】「剧情时段」与「灯光」改成可编辑。
 * 用户原话：「分镜脚本里面的镜头下面的剧情时段我也可以自定义改」。
 * 这两行以前是死的，而 AI 生成出来的时段经常是错的（大白天写成清晨、
 * 室内写成室外光线）。用户没法改就只能重跑分镜，整段重排会把手调过的时间轴
 * 一起冲掉 —— 代价远大于改两个词。
 *
 * 编辑只 PATCH `staging.timeOfDay` / `staging.lighting` 两个键，
 * **不带 entries / speech**：后端 handler 按「带了哪个键覆盖哪个键」合并，
 * 漏传的键保留库里原值，所以那段精心排好的时间轴不会被顺手清空。
 */
import { computed } from 'vue'
import { mediaUrl } from '@/utils/media'
import { appearanceAsset, effectiveLookId, fitStaging, round3, seconds, stagingAssetLabel, stagingStatus } from '@/utils/shot-core'
import type { Project, Shot, StagingEntry } from '@/types'
import { t } from '@/i18n'

const props = defineProps<{
  project: Project
  shot: Shot
  /** 本镜头在所属分段内的起点秒数，用于把相对时间换算成段内时间 */
  offset?: number
  disabled?: boolean
  /** 分段提示词草稿里改过的「剧情时段/灯光」，未保存时也实时显示 */
  timeOfDayOverride?: string
  lightingOverride?: string
  /** 编辑镜头时，上面这块出场安排要实时反映表单里正在改的时间 */
  entriesOverride?: StagingEntry[]
  durationOverride?: number
}>()

const emit = defineEmits<{
  (e: 'todo', what: string): void
  /** 只改剧情时段 / 灯光，父级负责 PATCH + 同步 store */
  (e: 'edit-staging', patch: { shotId: string; timeOfDay?: string; lighting?: string }): void
}>()

const status = computed(() => (props.entriesOverride?.length ? 'ready' : stagingStatus(props.shot)))
const effectiveDuration = computed(() =>
  props.durationOverride !== undefined && Number.isFinite(Number(props.durationOverride))
    ? Number(props.durationOverride)
    : props.shot.duration || 0,
)
const staging = computed(() => {
  const saved = props.shot.staging
  if (!saved && !props.entriesOverride) return undefined
  return fitStaging({
    timeOfDay: '', lighting: '', speech: [], entries: [], ...saved,
    ...(props.entriesOverride ? { entries: props.entriesOverride } : {}),
  }, effectiveDuration.value)
})
const summaryEntries = computed(() => staging.value?.entries ?? [])
const summarySpeech = computed(() => staging.value?.speech ?? [])
// 分段提示词草稿里改了「剧情时段/灯光」时，出场安排要跟着实时变；
// 保存后后端会把同样的值写回 staging，两边仍然一致。
const shownTimeOfDay = computed(() => props.timeOfDayOverride || staging.value?.timeOfDay || '—')
const shownLighting = computed(() => props.lightingOverride || staging.value?.lighting || '—')

/** 本镜在分段内的区间：[起点, 终点]，段内时间口径 */
const span = computed(() => {
  const base = props.offset || 0
  return { from: base, to: round3(base + effectiveDuration.value) }
})

function band(start: number, end: number): string {
  return `${seconds(start)}–${seconds(end)}s`
}

const spanText = computed(() =>
  t('本镜在分段内 {0}–{1} 秒', seconds(span.value.from), seconds(span.value.to)),
)

const modes: Record<string, string> = {
  onscreen: '画内对白',
  offscreen: '画外音',
  narration: '旁白',
}

/**
 * 出场资产名（带造型后缀）。stale 状态下 entries 里可能留着已经移出本镜
 * （甚至已删除）的资产 id，查不到名字时给一句可读的占位，不能渲染成一个
 * 空白按钮 —— 那看起来就像界面坏了。
 *
 * 换造型也走这里：用户在「选择参考形象」里把林晚从便装换成晚礼服，
 * 上方这一段必须跟着写成「林晚 · 晚礼服」，否则他没法确认那套衣服生效了没有。
 * 这是 2026-11-18「改参考图 → 出场安排跟着变」需求里值最大的一半 ——
 * 减人/加人靠写库（见 shot-core 的 syncStagingWithReferences），
 * 换造型不需要写库，参考图一改这里立刻就对。
 */
function name(assetId: string) {
  return stagingAssetLabel(props.project, props.shot, assetId) || t('已移出的资产')
}

/**
 * 出场行里的资产名可点，点了**原地放大这张图**，不跳资产页。
 *
 * 用户原话（2026-11-19）：「这里面的这些高亮的点击是可以直接放大的，
 * 不是跳转到其他页面」。旧版 @click 发的是 `emit('todo','查看资产')`，
 * 父级一路把整页切到第 2 步资产页，正在看的分镜直接被切走。
 *
 * 图地址挂到 data-preview-image，交给全局 <ImageViewer> 的委托监听：
 * 大图浮层、可缩放、Esc 关闭，路由与编辑状态都不动。
 * 角色按本镜选中的造型取图（appearanceSelections），否则点开的是初始形象。
 */
function previewAttrs(assetId: string): Record<string, string> {
  const asset = props.project.assets.find((a) => a.id === assetId && !a.archived)
  if (!asset) return {}
  const lookId = effectiveLookId(props.project, props.shot, assetId)
  const shown = asset.kind === 'character' ? appearanceAsset(asset, lookId) : asset
  const img = shown?.image || asset.image || ''
  return {
    'data-preview-image': img ? mediaUrl(img) : '',
    'data-preview-title': name(assetId),
  }
}

/**
 * 台词行的说话人。有 speakerId 时用「造型化资产名」，与出场行同一套写法；
 * 拿不到（旁白、或资产已被删）才回落到快照里的 speaker 文本 ——
 * 直接回落到「已移出的资产」会把「旁白」这种没有资产的行写坏。
 */
function speakerName(speakerId: string, speaker: string) {
  if (!speakerId) return speaker
  return stagingAssetLabel(props.project, props.shot, speakerId) || speaker
}

/*
 * 剧情时段 / 灯光：只读展示。
 *
 * v43 曾在这里做过「点修改就地改两个输入框」，但卡片上还有一个「编辑镜头」，
 * 于是同一份数据有两个入口 —— 用户原话「时间不要单独的修改，可以直接编辑镜头
 * 里面一起修改」。现在统一由 ShotWorkspace 的整卡编辑表单负责，这里只显示。
 */

</script>

<template>
  <section class="staging-summary">
    <header>
      <strong>{{ t('出场安排') }}</strong>
      <small v-if="status !== 'missing'">{{ spanText }}</small>
      <button
        v-if="status === 'missing'"
        type="button"
        class="btn small"
        data-action="shot-layout"
        :data-id="shot.id"
        :disabled="disabled"
        @click="emit('todo', 'AI 补齐出场安排')"
      >
        {{ t('AI 补齐出场安排') }}
      </button>
    </header>

    <!--
      剧情时段 / 灯光：**不跟着 entries 是否存在**。
      没有出场条目（status === 'missing'）的镜头一样有「白天还是夜里」这个属性，
      而 AI 分镜经常把时段留空或写错。以前这行被包在 status !== 'missing' 里，
      结果是「越需要改的镜头越改不了」。
    -->
    <p class="staging-meta" data-staging-meta-view>
      {{ t('剧情时段') }}：{{ shownTimeOfDay }}　{{ t('灯光') }}：{{ shownLighting }}
    </p>

    <template v-if="status !== 'missing' && (staging || entriesOverride)">
      <p v-if="summaryEntries.length || summarySpeech.length" class="staging-hint">{{ t('出场时间从本镜 0 秒起算') }}</p>
      <p v-if="status === 'stale'" class="staging-hint">{{ t('镜头已修改，以下为旧的出场安排，仅作参考') }}</p>
      <ul>
        <li v-for="(entry, i) in summaryEntries" :key="`${entry.assetId}-${i}`">
          <time>{{ band(entry.start, entry.end) }}</time>
          <button
            type="button"
            class="staging-asset-tag"
            data-action="shot-asset-preview"
            :data-id="entry.assetId"
            :data-look="effectiveLookId(project, shot, entry.assetId)"
            v-bind="previewAttrs(entry.assetId)"
            :title="t('点击放大这张图')"
            >{{ name(entry.assetId) }}</button
          ><span>{{ entry.position }} · {{ entry.action }}</span>
        </li>
      </ul>
      <div v-if="summarySpeech.length" class="staging-speech">
        <p v-for="(cue, i) in summarySpeech" :key="`speech-${i}`">
          <time>{{ band(cue.start, cue.end) }}</time>
          <strong>{{ speakerName(cue.speakerId, cue.speaker) }}</strong
          ><small>{{ modes[cue.mode] }}</small>：{{ cue.text }}
        </p>
      </div>
    </template>

    <p v-else class="staging-warning">{{ t('尚无细化出场安排，可使用 AI 自动识别段内镜头补齐') }}</p>

  </section>
</template>
