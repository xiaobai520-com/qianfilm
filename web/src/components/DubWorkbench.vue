<script setup lang="ts">
/**
 * 角色配音工作台，对应原项目 dubbing-ui.js 的 panel()。
 *
 * 挂在 .stage-3 的 work-content 末尾（main > section.sv-workspace + section.dub-workbench），
 * 是 sv-workspace 的**兄弟节点**，不是子节点 —— 位置错了整个 stage-3 的纵向布局都会变。
 *
 * 出场条件：本集有镜头才渲染；一镜都没有时原项目返回空串。
 * 每镜一个 section.dub-shot，内部是该镜的所有台词条 .dub-line。
 *
 * 接线约定（与 ShotWorkspace 一致）：
 * - 普通写回（narration/initialize/arrange/fit-shot/captions/settings/save-line/
 *   remove-line/select-version）组件内直调 patchDubbing，成功后 emit('updated') 同步父级 store；
 *   角色音色走 patchAsset 的 speechVoice 字段。
 * - 语音生成（单句 speech / 批量 batch）走 emit('job') 交给 ProjectView.runJob（入队+轮询+刷新）。
 * - 「刷新配音进度」emit('refresh') 让父级重新拉取项目。
 */
import { computed, ref } from 'vue'
import { fmt } from '@/utils/format'
import { mediaUrl } from '@/utils/media'
import { toast } from '@/composables/toast'
import { patchDubbing, patchAsset } from '@/api/workspace'
import type { Asset, DubLine, DubVersion, Episode, Project, Shot } from '@/types'
import { confirmDialog } from '@/composables/confirm'
import {
  openLineDialog,
  openProfilesDialog,
  openSettingsDialog,
  openVersionsDialog,
  type LineValues,
} from '@/composables/dubDialogs'
import { speechVoices } from '@/config/studio'
import { BATCH_LIMIT } from '@/utils/shot-core'
import { t } from '@/i18n'

const props = defineProps<{
  project: Project
  episode: Episode
  /** state.dubbingOpen：<details> 默认展开 */
  open?: boolean
  /** state.config.voiceReady，false 时多一行 .notice */
  voiceReady?: boolean
  busy?: boolean
}>()

const emit = defineEmits<{
  (e: 'updated', p: Project): void
  (e: 'job', kind: string, input: Record<string, unknown>, msg: string): void
  (e: 'refresh'): void
}>()

type ShotWithDub = Shot & {
  dubbing?: {
    enabled?: boolean
    originalVolume?: number
    needsReview?: boolean
    lines?: DubLine[]
    url?: string
    model?: string
    duration?: number
  }
}

const working = ref(false)
/** 批量生成勾选状态：lineId → boolean；未勾选过的行回落到「未生成/已失效默认选中」 */
const checked = ref<Record<string, boolean>>({})

const shots = computed(() => props.episode.shots || [])
const total = computed(() =>
  shots.value.reduce((n, s) => n + ((s as ShotWithDub).dubbing?.lines?.length || 0), 0),
)

/** 对应原版 activeDub(line)：当前启用版本存在 line.versions 里，不是 line.audio */
function activeDub(line: DubLine): DubVersion | null {
  return (line.versions || []).find((v) => v.id === line.activeVersion) || null
}

/**
 * 对应 lineVoice(project, episode, line)：这句台词实际使用的音色。
 * 原版没解析出音色就抛错，由 dubTiming 收进 issues，这里照搬。
 */
function resolveLineVoice(line: DubLine): { voiceId: string; speed: number; pitch?: number } {
  const actor = line.speakerId
    ? (props.project.assets as Asset[]).find(
        (a) => a.id === line.speakerId && a.kind === 'character' && !a.archived,
      )
    : null
  if (line.speakerId && !actor) throw new Error('配音角色不存在或已归档')
  const voice = line.voiceOverride || actor?.speechVoice || (!line.speakerId ? props.episode.narrationVoice : null)
  if (!voice) throw new Error(line.speakerId ? '请先保存角色的配音音色' : '请先保存旁白音色')
  return voice
}

/**
 * 对应后端 handler/dubbing.go 的 dubFingerprint：JSON.stringify([speakerId,voiceId,speed,text])，
 * **pitch 非零时插在 speed 与 text 之间**。
 *
 * 【为什么必须逐字对齐】这是判断「已有配音是否过期」的唯一依据。
 * 两边算法不一致 → 每条配音都被判成 stale，界面永远提示「台词或音色已修改，
 * 请重新生成」，而用户刚生成的那条其实完全正确。历史上这里漏了 pitch，
 * 结果是「我在角色配音里面听不到我 AI 生成的音色」——
 * AI 改了音高、后端重算指纹、前端算出来对不上，一直催重生成。
 */
function speechFingerprint(
  line: DubLine,
  voice: { voiceId: string; speed: number; pitch?: number },
): string {
  const parts: unknown[] = [line.speakerId || '', voice.voiceId, voice.speed]
  const pitch = Number(voice.pitch) || 0
  if (pitch !== 0) parts.push(pitch)
  parts.push(line.text || '')
  return JSON.stringify(parts)
}

type DubIssue = {
  lineId: string
  type: 'voice' | 'missing' | 'stale' | 'overflow' | 'overlap'
  message: string
}
type DubClip = { line: DubLine; version: DubVersion; start: number; duration: number; end: number }

/**
 * 对应原版 dubTiming(project, episode, shot)：逐句算时间轴 + 五类问题。
 * 判断「有没有配音」必须看 activeVersion，不能看 line.audio（后端从来不写 audio，
 * 写了也永远查不到，会把全部分镜都当成未生成）。
 */
function timing(shot: ShotWithDub) {
  const list = lines(shot)
  const issues: DubIssue[] = []
  const clips: DubClip[] = []
  if (shot.dubbing?.enabled === false) return { clips, issues, end: 0 }
  for (const line of list) {
    if (line.enabled === false) continue
    const version = activeDub(line)
    let voice: { voiceId: string; speed: number; pitch?: number } | null = null
    try {
      voice = resolveLineVoice(line)
    } catch (err) {
      issues.push({
        lineId: line.id,
        type: 'voice',
        message: err instanceof Error ? err.message : '配音音色无效',
      })
    }
    if (!version) {
      issues.push({ lineId: line.id, type: 'missing', message: '台词尚未生成配音' })
      continue
    }
    if (voice && version.fingerprint !== speechFingerprint(line, voice)) {
      issues.push({
        lineId: line.id,
        type: 'stale',
        message: '台词或音色已修改，请重新生成或选择匹配版本',
      })
    }
    const start = line.start || 0
    const duration = (version.duration || 0) / (line.playbackRate || 1)
    const end = start + duration
    if (end > shot.duration + 0.025) {
      issues.push({ lineId: line.id, type: 'overflow', message: '配音超出镜头时长' })
    }
    clips.push({ line, version, start, duration, end })
  }
  const ordered = [...clips].sort((a, b) => a.start - b.start)
  let previousEnd = 0
  for (const c of ordered) {
    if (c.start < previousEnd - 0.025) {
      issues.push({ lineId: c.line.id, type: 'overlap', message: '台词时间重叠，请调整起点或顺序排列' })
    }
    previousEnd = Math.max(previousEnd, c.end)
  }
  return { clips, issues, end: Math.max(0, ...clips.map((c) => c.end)) }
}

/** 每镜的时间轴结果算一次，模板里按 shot.id 取，避免每行重复计算 */
const timings = computed(() => {
  const map = new Map<string, ReturnType<typeof timing>>()
  for (const s of shots.value as ShotWithDub[]) map.set(s.id, timing(s))
  return map
})

function timingOf(shot: ShotWithDub) {
  return timings.value.get(shot.id) || { clips: [], issues: [], end: 0 }
}

function lineIssues(shot: ShotWithDub, line: DubLine): string[] {
  return timingOf(shot)
    .issues.filter((i) => i.lineId === line.id)
    .map((i) => i.message)
}

/** 台词在时间轴上的实际占用（已除以播放速度），无配音时为「—」 */
function lineDuration(shot: ShotWithDub, line: DubLine): string {
  const clip = timingOf(shot).clips.find((c) => c.line.id === line.id)
  return clip ? clip.duration.toFixed(2) : '—'
}

/** 默认勾选：没生成过配音，或已有版本已过期（原版同一套判断） */
function isPicked(shot: ShotWithDub, line: DubLine): boolean {
  const stale = timingOf(shot).issues.some((i) => i.lineId === line.id && i.type === 'stale')
  return checked.value[line.id] ?? (!activeDub(line) || stale)
}

function speakerOf(line: DubLine): string {
  const a = (props.project.assets as Asset[]).find((x) => x.id === line.speakerId)
  return a?.name || '旁白'
}

function lines(s: ShotWithDub): DubLine[] {
  return s.dubbing?.lines || []
}

function fail(err: unknown) {
  toast(err instanceof Error ? err.message : '操作失败，请稍后重试', true)
}

/** 普通写回：patchDubbing → emit('updated') 同步父级 */
async function mutate(body: Record<string, unknown>, done: string) {
  if (working.value) return
  working.value = true
  try {
    const updated = await patchDubbing(props.project.id, props.episode.id, props.project.revision, body)
    emit('updated', updated)
    toast(done)
  } catch (err) {
    fail(err)
  } finally {
    working.value = false
  }
}

/** 语音生成任务：交给父级 runJob */
function job(kind: string, input: Record<string, unknown>, msg: string) {
  emit('job', kind, { episodeId: props.episode.id, ...input }, msg)
}

// ---------- 顶部动作 ----------

/** 从返回的项目里取本集（保存音色后要用最新数据重开面板，不能等 props 更新） */
function episodeOf(p: Project): Episode | undefined {
  return p.episodes?.find((e) => e.id === props.episode.id)
}

function charactersOf(p: Project): Asset[] {
  return (p.assets as Asset[]).filter((a) => a.kind === 'character' && !a.archived)
}

/**
 * 角色与旁白音色：原版 profiles 是**一张网格面板**（旁白 + 每个角色一格，
 * 每格各有「保存音色 / 生成角色试听 / 试听回放」），不是多步输入向导。
 * 保存成功后拿最新数据原地重开面板 —— 等价原版 `await save(); profiles();`。
 */
async function voiceProfilesAction() {
  let characters = charactersOf(props.project)
  let narration = props.episode.narrationVoice ?? null
  for (;;) {
    const action = await openProfilesDialog({
      characters,
      narration,
      voices: speechVoices.value,
    })
    if (!action) return

    if (action.kind === 'audition') {
      const actor = characters.find((a) => a.id === action.assetId)
      if (!actor?.speechVoice) {
        toast(t('请先保存角色音色'), true)
        continue
      }
      const ok = await confirmDialog(t('使用保存的角色音色生成一句试听，会调用一次语音模型。'), {
        title: t('生成角色试听'),
      })
      if (!ok) continue
      job(
        'speech',
        { preview: true, assetId: actor.id, speechText: t('你好，很高兴与你一起开始这个故事。') },
        t('配音任务已提交，可在任务中心查看进度'),
      )
      return
    }

    if (working.value) return
    working.value = true
    try {
      if (action.kind === 'narration') {
        const updated = await patchDubbing(props.project.id, props.episode.id, props.project.revision, {
          operation: 'narration',
          voice: action.voice,
        })
        emit('updated', updated)
        narration = episodeOf(updated)?.narrationVoice ?? null
      } else {
        // 换了基底音色就得把上一把嗓子的塑形参数清掉：pitch 是相对某个音色的
        // 半音偏移，套到新音色上会变成「选了温柔女孩却像低音炮」。
        // 同一音色只改语速时整套参数原样保留（AI 设计出来的音色就是这么用的）。
        const prev = characters.find((a) => a.id === action.assetId)?.speechVoice
        // action.voice === null 是「不绑定音色」：直接提交 null，让后端把
        // speechVoice 清空。此后 voiceBound() 判为未绑定，生成视频时这个角色
        // 的台词只写进提示词（让模型演口型），嗓子交给视频模型自己配。
        const voice =
          action.voice && prev?.voiceId && prev.voiceId === action.voice.voiceId
            ? {
                ...action.voice,
                ...(typeof prev.pitch === 'number' && prev.pitch !== 0 ? { pitch: prev.pitch } : {}),
                ...(prev.style ? { style: prev.style } : {}),
                ...(prev.reason ? { reason: prev.reason } : {}),
                ...(prev.voice ? { voice: prev.voice } : {}),
              }
            : action.voice
        const updated = await patchAsset(props.project.id, action.assetId, props.project.revision, {
          speechVoice: voice,
        })
        emit('updated', updated)
        characters = charactersOf(updated)
      }
      toast(t('音色已保存'))
    } catch (err) {
      fail(err)
      return
    } finally {
      working.value = false
    }
  }
}

/** 从镜头对白建立台词；带 shotId 只处理该镜（原版 dub-initialize 先确认再提交） */
async function initializeAction(shotId?: string) {
  const ok = await confirmDialog(
    t('只处理尚无配音台词的镜头，按换行和已知角色名识别；请检查角色与台词后再生成。'),
    { title: t('建立配音台词') },
  )
  if (!ok) return
  await mutate(
    shotId ? { operation: 'initialize', shotId } : { operation: 'initialize' },
    '已从镜头对白建立台词',
  )
}

/**
 * 批量生成选中台词：勾选优先，未勾选行回落「未生成默认选中」，
 * 上限取 BATCH_LIMIT（与后端批次防呆上限一致，不是并发限量）。
 * 提交前按原版给一次确认（句数 / 字数 / 调用次数），确认文案逐字一致。
 */
async function generateSelected() {
  const targets: Record<string, unknown>[] = []
  let characters = 0
  for (const s of shots.value as ShotWithDub[]) {
    if (s.dubbing?.enabled === false) continue
    for (const l of lines(s)) {
      if (l.enabled === false) continue
      if (!isPicked(s, l)) continue
      targets.push({ kind: 'speech', episodeId: props.episode.id, shotId: s.id, lineId: l.id })
      characters += (l.text || '').length
    }
  }
  if (!targets.length) {
    toast(t('请选择需要生成的台词'), true)
    return
  }
  if (targets.length > BATCH_LIMIT) {
    toast(t('每批最多 {0} 句，请减少选择', BATCH_LIMIT), true)
    return
  }
  const ok = await confirmDialog(
    t(
      '本次生成 {0} 句，共 {1} 字，将调用 {0} 次语音模型。提交前会核对积分；管理员免积分，服务商仍按实际用量收费。',
      targets.length,
      characters,
    ),
    { title: t('生成角色配音'), confirmText: t('开始生成') },
  )
  if (!ok) return
  for (const target of targets) delete checked.value[String(target.lineId)]
  // parallel：后端用协程同时跑，**选多少句就同时起多少**。
  // 写回仍是按序号串行的，所以「顺延起点」的自动排列不会乱。
  job('batch', { targets, parallel: true }, '配音任务已提交，可在任务中心查看进度')
}

function refreshAction() {
  emit('refresh')
}

// ---------- 每镜动作 ----------

/** 保存台词：新增与编辑走同一张表单（原版 lineForm），字段与提交体一致 */
async function saveLine(values: LineValues, done: string) {
  await mutate(
    {
      operation: 'save-line',
      shotId: values.shotId,
      lineId: values.lineId,
      text: values.text,
      speakerId: values.speakerId,
      start: values.start,
      volume: values.volume,
      playbackRate: values.playbackRate,
      enabled: values.enabled,
      voiceOverride: values.voiceOverride,
    },
    done,
  )
}

/** 新增台词：原版是「说话角色 / 台词 / 开始秒数 / 播放速度 / 音量 / 启用 / 单句音色覆盖」一张表 */
async function addLine(shot: ShotWithDub) {
  const values = await openLineDialog({
    shotId: shot.id,
    characters: charactersOf(props.project),
    voices: speechVoices.value,
    maxStart: shot.duration,
  })
  if (!values) return
  await saveLine(values, '台词已新增')
}

function arrangeAction(shot: ShotWithDub) {
  void mutate({ operation: 'arrange', shotId: shot.id }, '台词已顺序排列')
}

async function fitShotAction(shot: ShotWithDub) {
  const ok = await confirmDialog(
    t('视频素材不足时会停留最后一帧，不会生成新的动作画面。'),
    { title: t('延长镜头至配音结束') },
  )
  if (!ok) return
  await mutate({ operation: 'fit-shot', shotId: shot.id }, '镜头已延长至配音结束')
}

async function captionsAction(shot: ShotWithDub) {
  const ok = await confirmDialog(
    t('将替换此镜头的现有字幕，以每句配音的起止时间生成；原字幕可通过修订历史恢复。'),
    { title: t('按配音生成字幕') },
  )
  if (!ok) return
  await mutate({ operation: 'captions', shotId: shot.id }, '已按配音生成字幕')
}

/** 镜头声音设置：原版是两个字段的表单（启用开关 + 原声音量），不是「on/off,0」文本 */
async function settingsAction(shot: ShotWithDub) {
  const dub = shot.dubbing
  const values = await openSettingsDialog({
    shotId: shot.id,
    enabled: dub?.enabled !== false,
    originalVolume: dub?.originalVolume ?? 0,
  })
  if (!values) return
  await mutate(
    {
      operation: 'settings',
      shotId: values.shotId,
      enabled: values.enabled,
      originalVolume: values.originalVolume,
    },
    '镜头声音设置已保存',
  )
}

/** 编辑台词：与新增同一张表单，预填当前值 */
async function editLine(shot: ShotWithDub, line: DubLine) {
  const values = await openLineDialog({
    shotId: shot.id,
    line,
    characters: charactersOf(props.project),
    voices: speechVoices.value,
    maxStart: shot.duration,
  })
  if (!values) return
  await saveLine(values, '台词已保存')
}

/** 单句生成/重新生成：speech 任务带 lineId，后端入队时合并音色与指纹 */
function generateLine(shot: ShotWithDub, line: DubLine) {
  job('speech', { shotId: shot.id, lineId: line.id }, '台词配音已生成')
}

/** 配音版本：原版是一列可试听的版本卡片（采用此版本 / 下载），不是「输入序号」 */
async function versionsAction(shot: ShotWithDub, line: DubLine) {
  const values = await openVersionsDialog({ shotId: shot.id, line })
  if (!values) return
  await mutate({ operation: 'select-version', ...values }, '已切换配音版本')
}

async function removeLine(shot: ShotWithDub, line: DubLine) {
  const ok = await confirmDialog(t('原配音文件保留，可通过项目修订历史恢复。'), {
    title: t('移除台词'),
  })
  if (!ok) return
  await mutate({ operation: 'remove-line', shotId: shot.id, lineId: line.id }, '台词已移除')
}

/** 供工作台工具条的「旁白配置」直接拉起音色面板（原版直达 dub-profiles） */
defineExpose({ openProfiles: voiceProfilesAction })
</script>

<template>
  <section v-if="shots.length" id="dub-workbench" class="dub-workbench">
    <details :open="open">
      <summary>
        <strong>{{ t('角色配音工作台') }}</strong>
        <span>{{ fmt('{0} 句台词', total) }}</span>
      </summary>
      <p>{{ t('固定角色音色，逐句生成、试听、对齐并合成。未生成或超时的启用台词会在导出前提示。') }}</p>
      <div class="actions">
        <button class="btn small" type="button" :disabled="busy" @click="voiceProfilesAction">{{ t('角色与旁白音色') }}</button>
        <button class="btn small" type="button" :disabled="busy" @click="initializeAction()">{{ t('从镜头对白建立台词') }}</button>
        <button class="btn small" type="button" :disabled="busy || working" @click="generateSelected">{{ t('批量生成选中台词') }}</button>
        <button class="btn small" type="button" :disabled="busy" @click="refreshAction">{{ t('刷新配音进度') }}</button>
      </div>
      <small>{{ t('默认选中未就绪台词，选多少句就同时生成多少句。完成后可继续下一批；失败任务在任务中心手动续作。') }}</small>
      <p v-if="voiceReady === false" class="notice">{{ t('独立配音尚未配置，可继续上传声音并混音') }}</p>

      <!-- details 内的子节点顺序必须和原版一致：
           summary / p / div.actions / small / p.notice / div.dub-shots，多一个节点就会整段错位。
           角色音色在原版里走「角色与旁白音色」弹窗，不在面板里平铺。 -->
      <div class="dub-shots">
        <section v-for="(shot, index) in (shots as ShotWithDub[])" :key="shot.id" class="dub-shot">
          <div class="dub-heading">
            <h3>{{ fmt('镜头 {0}', index + 1) }} · {{ shot.duration }}s</h3>
            <span>{{ fmt('配音结束 {0} 秒', timingOf(shot).end.toFixed(2)) }}</span>
          </div>
          <p v-if="shot.dubbing?.needsReview" class="notice">
            {{ t('镜头已裁剪或拆分，配音暂未启用，请检查台词位置后重新启用。') }}
          </p>
          <div class="actions">
            <button class="btn small" type="button" :data-shot="shot.id" :disabled="busy" @click="addLine(shot)">{{ t('新增台词') }}</button>
            <button class="btn small" type="button" :data-shot="shot.id" :disabled="busy" @click="arrangeAction(shot)">{{ t('顺序排列台词') }}</button>
            <button class="btn small" type="button" :data-shot="shot.id" :disabled="busy" @click="fitShotAction(shot)">{{ t('延长镜头至配音结束') }}</button>
            <button class="btn small" type="button" :data-shot="shot.id" :disabled="busy" @click="captionsAction(shot)">{{ t('按配音生成字幕') }}</button>
            <button class="btn small" type="button" :data-shot="shot.id" :disabled="busy" @click="settingsAction(shot)">{{ t('镜头声音设置') }}</button>
          </div>
          <p v-if="shot.dubbing?.enabled === false">{{ t('此镜头配音已关闭，合成使用视频原声。') }}</p>

          <article v-for="(line, i) in lines(shot)" :key="line.id" class="dub-line" :data-dub-line="line.id">
            <label class="dub-select">
              <input
                type="checkbox"
                data-dub-select
                :data-shot="shot.id"
                :data-line="line.id"
                :checked="isPicked(shot, line)"
                :disabled="busy || !line.enabled || shot.dubbing?.enabled === false"
                @change="checked[line.id] = ($event.target as HTMLInputElement).checked"
              />
              <strong>{{ i + 1 }}. {{ speakerOf(line) }}</strong>
            </label>
            <p>{{ line.text }}</p>
            <small>{{ fmt('开始 {0} 秒 · 配音 {1} 秒', line.start || 0, lineDuration(shot, line)) }}</small>
            <small v-if="line.modelVoiced" class="dub-model-voiced" style="display:block;color:var(--warn,#c98a2b)">
              {{ t('这句由视频模型配音（说话人还没绑定音色）；想用配音，请先给该角色分配音色再打开这一行') }}
            </small>
            <p v-if="lineIssues(shot, line).length" class="dub-issue">{{ lineIssues(shot, line).join(' · ') }}</p>
            <audio
              v-if="activeDub(line)"
              controls
              preload="none"
              :src="mediaUrl(activeDub(line)!.url)"
              :aria-label="t('台词试听')"
            />
            <div class="actions">
              <button class="btn small" type="button" :data-shot="shot.id" :data-line="line.id" :disabled="busy" @click="editLine(shot, line)">{{ t('编辑台词') }}</button>
              <button class="btn small" type="button" :data-shot="shot.id" :data-line="line.id" :disabled="busy" @click="generateLine(shot, line)">
                {{ activeDub(line) ? t('重新生成此句') : t('生成此句') }}
              </button>
              <button class="btn small" type="button" :data-shot="shot.id" :data-line="line.id" :disabled="busy" @click="versionsAction(shot, line)">{{ t('配音版本') }}</button>
              <button class="btn small" type="button" :data-shot="shot.id" :data-line="line.id" :disabled="busy" @click="removeLine(shot, line)">{{ t('移除台词') }}</button>
            </div>
          </article>
        </section>
      </div>
    </details>
  </section>
</template>
