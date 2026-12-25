/**
 * 「自动时长与分镜编排」弹窗，对应原项目 shot-plan-ui.js 的 createShotPlanTools.show()。
 *
 * 原项目的「生成镜头脚本」不是直接发任务，而是先弹这个面板：
 *   片长进度 → 说明 → 当前模型与分段区间 → 分段最短/最长 → 实时预览 → 提交
 * 提交时把 `shotTiming`（mode/minSeconds/maxSeconds）塞进任务输入，后端按这个区间
 * 编排分段。v2 之前是点了就跑 `job('shots', {})`：用户既看不到模型支持多长，
 * 也选不了分段长短，跟原项目差一整层交互。
 *
 * 区间上限来自 videoDurationBounds —— 一个分段 = 一次视频生成请求，模型能出多长
 * 就只能排多长，不是按总时长算的。
 *
 * 弹窗内容在 openDialogAsync 里只渲染一次（body 是静态 VNode），所以这里的
 * 实时预览沿用原项目的做法：拿到 DOM 后直接改，不做响应式重渲染。
 */
import { h, type VNode } from 'vue'
import { openDialogAsync } from './dialog'
import { fmt } from '@/utils/format'
import { durationSummary, videoDurationBounds } from '@/utils/shot-core'
import { defaultVideoModel, modelLabel } from '@/config/studio'
import type { Episode, Project, ShotTiming } from '@/types'
import { t } from '@/i18n'

export type ShotPlanKind = 'shots' | 'shot-layout'

/** 按段重排时的范围：只影响这一段，其余分段原样保留。 */
export interface ShotPlanSegment {
  /** 分段在本集的分段序号（0 基），只用于文案。 */
  index: number
  /** 段内现有镜头 id，按顺序提交给后端做范围校验。 */
  shotIds: string[]
  /** 段内镜头总时长（秒），用于把「目标片长」收窄到这一段而不是整集。 */
  seconds: number
}

export interface ShotPlanInput {
  project: Project
  episode: Episode
  kind: ShotPlanKind
  segment?: ShotPlanSegment
  videoModel?: string
}

type ShotPlanChoice = { shotTiming: ShotTiming; requestedModels?: { video: string } }

const clamp = (n: number, lo: number, hi: number) => Math.max(lo, Math.min(hi, n))

/** 片长进度面板，对应原 durationPanel(p,e,false)。 */
function durationPanel(project: Project, episode: Episode): VNode {
  const d = durationSummary(project, episode)
  const children: VNode[] = [
    h('div', {}, [
      h('strong', {}, t('片长进度')),
      h('span', {}, fmt('目标 {0} 秒 · 分镜 {1} 秒 · 合成预计 {2} 秒', d.target, d.planned, d.composed)),
    ]),
    h('p', {}, fmt('视频就绪 {0}/{1} 镜 · 已有片段计划 {2} 秒', d.readyCount, d.count, d.readySeconds)),
  ]
  if (d.shortfall > 0.1) {
    children.push(h('p', { class: 'duration-warning' }, fmt('距离目标还差 {0} 秒；请补充镜头内容并生成视频。', d.shortfall)))
  }
  if (d.excess > 0.1) {
    children.push(
      h(
        'p',
        {},
        episode.shotTiming?.mode === 'auto'
          ? fmt('按内容编排为 {0} 秒，超过目标 {1} 秒；保留完整对白，视频生成前仍逐段报价。', d.planned, d.excess)
          : fmt('当前计划超过目标 {0} 秒，可裁剪或调整目标。', d.excess),
      ),
    )
  }
  if (d.overlap) children.push(h('small', {}, fmt('转场重叠减少 {0} 秒。', d.overlap)))
  children.push(h('small', {}, t('片长按镜头计划计算，实际素材长度在合成时校验；不会循环或放慢片段来凑时长。')))
  return h('section', { class: 'duration-panel', 'aria-label': t('片长进度') }, children)
}

function previewText(target: number, min: number, max: number): string {
  return fmt('目标 {0} 秒，由 AI 按内容安排 {1}–{2} 秒的视频分段，每段可包含多个子镜头；不预先固定镜头数。', target, min, max)
}

/** 这一段的目标时长：优先用传进来的实测总时长。 */
function segmentSeconds(segment: ShotPlanSegment): number {
  return Math.max(2, Math.round(segment.seconds || segment.shotIds.length * 5))
}

/** 按段重排的说明面板，替代整集的「片长进度」。 */
function segmentPanel(segment: ShotPlanSegment): VNode {
  return h('section', { class: 'duration-panel', 'aria-label': t('本段范围') }, [
    h('div', {}, [h('strong', {}, fmt('分段 {0}', segment.index + 1)), h('span', {}, fmt('{0} 个镜头', segment.shotIds.length))]),
    h('p', {}, t('只重新识别这一段：其它分段的镜头、视频与成片完全不受影响。')),
  ])
}

/**
 * 打开弹窗。确定返回 `{ shotTiming }`（直接作为任务输入），取消/ESC 返回 null。
 */
export function openShotPlanDialog(input: ShotPlanInput): Promise<ShotPlanChoice | null> {
  const { project, episode, kind, segment } = input
  const first = segment && episode.shots.find((shot) => shot.id === segment.shotIds[0])
  const model = String((first && first.generation?.model) || input.videoModel || episode.generation?.model || defaultVideoModel(project.creationMode || 'whole'))
  const bounds = videoDurationBounds(model)
  let minSeconds = clamp(episode.shotTiming?.minSeconds ?? bounds.min, bounds.min, bounds.max)
  let maxSeconds = clamp(episode.shotTiming?.maxSeconds ?? Math.min(15, bounds.max), minSeconds, bounds.max)

  // 按段重排有独立标题：用户点的是「重识别本段」，弹窗标题写「AI 自动识别段内镜头」
  // 会让人以为要重排整集，不敢按确定。
  const title = segment
    ? fmt('重新识别分段 {0} 的镜头', segment.index + 1)
    : kind === 'shot-layout'
      ? t('AI 重排整集分段')
      : t('自动时长与分镜编排')
  return openDialogAsync<ShotPlanChoice>(title, (finish) => {
    let formEl: HTMLFormElement | null = null
    let previewEl: HTMLElement | null = null
    let submitEl: HTMLButtonElement | null = null
    const submitDisabled = () => project.archived === true || (kind === 'shots' && !episode.assetsConfirmed)
    // 按段重排时目标是「这一段的时长」，不是整集片长 —— 用 project.duration
    // 会让预览写「目标 300 秒」，用户以为要重排整集。
    const targetSeconds = segment ? segmentSeconds(segment) : project.duration
    const currentPreview = () => previewText(segment ? clamp(targetSeconds, minSeconds, maxSeconds) : targetSeconds, minSeconds, maxSeconds)
    const refresh = () => {
      if (previewEl) previewEl.textContent = currentPreview()
      if (submitEl) submitEl.disabled = submitDisabled()
    }

    const setInput = (name: 'minSeconds' | 'maxSeconds', value: number) => {
      const other = formEl?.querySelector<HTMLInputElement>(`input[name=${name === 'minSeconds' ? 'maxSeconds' : 'minSeconds'}]`)
      if (other) other.value = String(value)
    }

    const numberField = (name: 'minSeconds' | 'maxSeconds', label: string, value: number) =>
      h('label', {}, [
        t(label),
        h('input', {
          name,
          type: 'number',
          min: bounds.min,
          max: bounds.max,
          step: 1,
          required: true,
          value: String(value),
          onInput: (e: Event) => {
            const n = Number((e.target as HTMLInputElement).value)
            if (!Number.isFinite(n)) return
            if (name === 'minSeconds') {
              minSeconds = clamp(Math.round(n), bounds.min, bounds.max)
              if (maxSeconds < minSeconds) {
                maxSeconds = minSeconds
                setInput('minSeconds', maxSeconds)
              }
            } else {
              maxSeconds = clamp(Math.round(n), bounds.min, bounds.max)
              if (minSeconds > maxSeconds) {
                minSeconds = maxSeconds
                setInput('maxSeconds', minSeconds)
              }
            }
            refresh()
          },
        }),
      ])

    return h(
      'form',
      {
        id: 'shot-plan-form',
        class: 'dialog-form',
        onSubmit: (e: Event) => {
          e.preventDefault()
          if (submitDisabled()) return
          // 夹进模型区间再提交：分段上限是模型能力，超了生成视频时会被上游拒绝。
          const lo = clamp(Math.round(minSeconds), bounds.min, bounds.max)
          const hi = clamp(Math.round(maxSeconds), lo, bounds.max)
          finish({
            shotTiming: { mode: 'auto', minSeconds: lo, maxSeconds: hi },
            ...(model ? { requestedModels: { video: model } } : {}),
          })
        },
        onVnodeMounted: (vnode) => {
          formEl = vnode.el as HTMLFormElement
          refresh()
        },
      },
      [
        // 按段重排时不能显示「整集片长进度」：那会让用户以为整集都会重排。
        segment ? segmentPanel(segment) : durationPanel(project, episode),
        h('p', {}, t('分析动作、对白、情绪停顿和场景变化，自动分配每个子镜头的时长，再组织成视频分段。')),
        h('p', {}, fmt('当前模型：{0}，视频分段支持 {1}–{2} 秒。', modelLabel('video', model) || t('默认模型'), bounds.min, bounds.max)),
        h('div', { class: 'form-field two' }, [
          numberField('minSeconds', '分段最短时长（秒）', minSeconds),
          numberField('maxSeconds', '分段最长时长（秒）', maxSeconds),
        ]),
        h(
          'p',
          {
            id: 'shot-plan-preview',
            role: 'status',
            onVnodeMounted: (vnode) => {
              previewEl = vnode.el as HTMLElement
            },
          },
          currentPreview(),
        ),
        h('small', {}, t('子镜头可以短于模型的最短视频时长，同一分段会作为一次视频生成请求。')),
        segment ? h('small', {}, t('原段或对白放不下一段时，会拆为多个符合范围的分段。')) : null,
        h('small', {}, t('目标片长作为参考；各批统一分配时长，完整对白需要更多时间时自动延长分镜计划，不删减或加速台词。')),
        h('p', {}, t('生成分镜只调用文字模型。视频需要随后逐镜头或批量生成，按服务商用量计费。')),
        segment
          ? h(
              'p',
              { class: 'duration-warning' },
              fmt(
                '只重排分段 {0} 的 {1} 个镜头。本段原有视频会保留在「重识别前的视频」。',
                segment.index + 1,
                segment.shotIds.length,
              ),
            )
          : episode.shots.length
            ? h('p', { class: 'duration-warning' }, t('重新编排会替换本集分镜，原镜头、视频和成片可从项目修订与成片历史查看。'))
            : null,
        h('div', { class: 'dialog-footer' }, [
          h('button', { class: 'btn', type: 'button', onClick: () => finish(null) }, t('取消')),
          h(
            'button',
            {
              class: 'btn primary',
              type: 'submit',
              onVnodeMounted: (vnode) => {
                submitEl = vnode.el as HTMLButtonElement
              },
            },
            segment ? t('重识别这一段的镜头') : kind === 'shot-layout' ? t('AI 重排并分段') : t('AI 自动识别并生成分镜'),
          ),
        ]),
      ],
    )
  })
}
