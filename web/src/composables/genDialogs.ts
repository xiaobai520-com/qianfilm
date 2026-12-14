/**
 * 「参考图与生成设置」与「连续性检查」两个弹窗，逐一对应原项目：
 *   generation-ui.js  的 createGenerationTools.show()      → openGenSettingsDialog
 *   continuity-ui.js  的 createContinuityTools.show()      → openContinuityDialog
 *   shot-assets-ui.js 的 referencePanel / filterReferenceCards
 *
 * 为什么又用 h() 手写：这两个弹窗的 DOM 不是通用表单骨架。
 * editor.css 里 .gen-reference-grid / .gen-reference-heading / .gen-reference-tools /
 * .gen-frames / .gen-reference-video / .continuity-list / .continuity-compare /
 * .director-fields 全部按原版类名写死，表单 id（#gen-settings / #continuity-form）
 * 甚至参与了选择器。用 formDialog 拼一版必然丢样式，用户一眼就看出「和原版不一样」。
 *
 * 交互里有一部分是「就地改 DOM」（搜索过滤、勾满 8 项回弹、切模型刷新清晰度、
 * 换造型刷新缩略图）。原版也是直接操作 DOM 而不是重渲染，这里照抄同样的做法。
 */
import { h, type VNode } from 'vue'
import { openDialogAsync } from './dialog'
import { toast } from './toast'
import { mediaUrl } from '@/utils/media'
import { savedSceneCell } from '@/utils/scene-grid'
import { t } from '@/i18n'
import {
  appearanceAsset,
  appearances,
  effectiveLookId,
  eligibleAssets,
  recognizeShotAssets,
  resolvedAssetIds,
  segmentGroups,
  videoModelName,
} from '@/utils/shot-core'
import {
  continuityAudit,
  continuityFields,
  continuityLimit,
  continuityOf,
  inheritContinuity,
} from '@/utils/continuity'
import { availableVideoResolutions, defaultVideoResolution, videoPricingRequired } from '@/config/studio'
import type { Asset, Episode, Project, Shot } from '@/types'

/** 原 reference-selection-core.js REFERENCE_LIMIT */
export const REFERENCE_LIMIT = 8

const isChecked = (root: ParentNode, selector: string) => root.querySelectorAll<HTMLInputElement>(selector)

/* ------------------------------------------------------------------ */
/* 参考形象面板（原 referencePanel + filterReferenceCards）             */
/* ------------------------------------------------------------------ */

interface ReferenceSelection {
  ids: string[]
  full: boolean
}

/** 原 referenceSelection(project, shot, adding) */
function referenceSelection(project: Project, shot: Shot, adding?: string): ReferenceSelection {
  const available = eligibleAssets(project)
  // 与后端 resolvedAssetIDs 同一条三级回退链：
  // referenceAssetIds（手动）→ assetAssociations.ids（AI 识别）→ assetIds。
  // 否则 AI 已把场景写进 assetAssociations 的镜头，参考面板仍然不勾场景。
  const explicit =
    shot.referenceAssetIds != null ||
    shot.assetAssociations?.ids !== undefined ||
    shot.assetIds !== undefined
  const base = explicit ? resolvedAssetIds(project, shot) : recognizeShotAssets(project, shot).ids
  const ids = base.filter((id) => available.some((a) => a.id === id))
  if (!adding || ids.includes(adding)) return { ids, full: false }
  if (!available.some((a) => a.id === adding)) throw new Error(t('参考资产不存在'))
  return ids.length >= REFERENCE_LIMIT ? { ids, full: true } : { ids: [...ids, adding], full: false }
}

/** 原 filterReferenceCards(form)：按搜索词 + 「只看本镜头资产」过滤卡片 */
function filterReferenceCards(form: HTMLFormElement | null) {
  if (!form) return
  const query = String(form.querySelector<HTMLInputElement>('[data-reference-search]')?.value || '')
    .trim()
    .toLowerCase()
  let visible = 0
  for (const card of Array.from(form.querySelectorAll<HTMLElement>('[data-reference-name]'))) {
    const name = card.dataset.referenceName
    if (typeof name !== 'string') continue
    const selected = card.querySelector<HTMLInputElement>('[name=reference]')?.checked
    card.hidden =
      !name.includes(query) ||
      (!query && form.dataset.showAllReferences !== 'true' && card.dataset.referenceMatched !== 'true' && !selected)
    if (!card.hidden) visible++
  }
  const empty = form.querySelector<HTMLElement>('[data-reference-empty]')
  if (empty) {
    empty.hidden = visible > 0
    empty.textContent = t(query ? '没有找到匹配的资产' : '未识别到明确资产，请从本剧资产中补充。')
  }
}

/** 原 referenceStatus(form)：刷新「已选择 N / 8 项」、来源说明和提示语 */
function referenceStatus(form: HTMLFormElement) {
  const count = isChecked(form, '[name=reference]:checked').length
  const counter = form.querySelector<HTMLElement>('[data-reference-count]')
  if (counter) counter.textContent = t('已选择 {0} / {1} 项', count, REFERENCE_LIMIT)
  filterReferenceCards(form)
  const origin = form.querySelector<HTMLElement>('[data-reference-origin]')
  if (origin) {
    const mode = form.dataset.referenceMode
    const source = form.dataset.referenceSource
    origin.textContent =
      mode === 'manual'
        ? t('当前为手动选择；可按分镜重新识别')
        : source === 'ai'
          ? t('已按 AI 分镜结果关联本镜头资产')
          : t('已按当前分镜脚本匹配资产')
  }
  const hint = form.querySelector<HTMLElement>('[data-reference-hint]')
  if (hint) {
    hint.textContent =
      count >= REFERENCE_LIMIT
        ? t('已选满，添加其他角色前请先取消一项，或清空后重新选择。')
        : t('仅影响后续生成；已有视频不会因勾选角色而改变。')
  }
}

function referencePanel(
  draft: GenSettingsDraft,
  selection: ReferenceSelection,
  close: () => void,
): VNode {
  const { project, shot, adding, canAI } = draft
  const matched = recognizeShotAssets(project, shot)
  const shown = new Set([...matched.ids, ...selection.ids])
  const assets = eligibleAssets(project)
  const origin =
    shot.referenceAssetIds !== undefined
      ? t('当前为手动选择；可按分镜重新识别')
      : matched.source === 'ai'
        ? t('已按 AI 分镜结果关联本镜头资产')
        : t('已按当前分镜脚本匹配资产')

  const button = (label: string, action: string, handler: (form: HTMLFormElement) => void) =>
    h(
      'button',
      {
        type: 'button',
        class: 'btn small',
        'data-action': `gen-${action}`,
        onClick: (e: Event) => handler((e.currentTarget as HTMLButtonElement).form!),
      },
      t(label),
    )

  const cards = assets.map((a: Asset) => {
    const shape =
      a.kind === 'character'
        ? effectiveLookId(project, shot, a.id) || a.activeAppearanceId || 'initial'
        : undefined
    const look = appearanceAsset(a, shape)
    const kindLabel = a.kind === 'character' ? t('角色') : a.kind === 'scene' ? t('场景') : t('道具')
    return h(
      'section',
      {
        'data-reference-name': a.name.toLowerCase(),
        'data-reference-matched': String(shown.has(a.id)),
        hidden: !shown.has(a.id),
        class: a.id === adding ? 'gen-reference-target' : undefined,
      },
      [
        h('label', [
          h('input', {
            type: 'checkbox',
            name: 'reference',
            value: a.id,
            checked: selection.ids.includes(a.id),
            onChange: (e: Event) => {
              const input = e.target as HTMLInputElement
              const form = input.form!
              form.dataset.referenceMode = 'manual'
              if (isChecked(form, '[name=reference]:checked').length > REFERENCE_LIMIT) {
                input.checked = false
                toast(t('已选满 8 项，请先取消一个参考形象，再添加新角色'), true)
              }
              referenceStatus(form)
            },
          }),
          look.image
            ? h('img', { src: mediaUrl(look.image), alt: '' })
            : h('span', { class: 'gen-reference-no-image' }, t('待补参考图')),
          h('span', a.name),
          h('small', kindLabel),
        ]),
        a.kind === 'character'
          ? h('label', [
              t('参考造型'),
              h(
                'select',
                {
                  'data-appearance-for': a.id,
                  onChange: (e: Event) => {
                    const select = e.target as HTMLSelectElement
                    const asset = project.assets?.find((x) => x.id === a.id)
                    if (!asset) return
                    const img = select.closest('section')?.querySelector('img')
                    const next = appearanceAsset(asset, select.value)
                    if (img && next.image) img.src = mediaUrl(next.image)
                  },
                },
                appearances(a).map((look2) =>
                  h('option', { value: look2.id, selected: look2.id === shape }, look2.name),
                ),
              ),
            ])
          : null,
      ],
    )
  })

  return h('div', [
    h('div', { class: 'gen-reference-heading' }, [
      h('h3', t('本镜头资产')),
      h(
        'strong',
        { 'data-reference-count': '', role: 'status' },
        t('已选择 {0} / {1} 项', selection.ids.length, REFERENCE_LIMIT),
      ),
      button('清空选择', 'clear-references', (form) => {
        form.dataset.referenceMode = 'manual'
        for (const box of isChecked(form, '[name=reference]')) box.checked = false
        referenceStatus(form)
      }),
    ]),
    h(
      'p',
      { class: 'gen-reference-hint', 'data-reference-hint': '' },
      t(
        selection.ids.length > REFERENCE_LIMIT
          ? '本镜头匹配超过 8 项，请核对选择或拆分镜头后生成。'
          : '仅影响后续生成；已有视频不会因勾选角色而改变。',
      ),
    ),
    h('p', { class: 'gen-reference-origin', 'data-reference-origin': '' }, origin),
    h('div', { class: 'gen-reference-tools' }, [
      // 原版这里先弹确认框、确认后起 shot-links 任务；弹窗本身会被替换掉，
      // 所以先关掉本弹窗，避免和「确认生成费用」叠在一起。
      canAI
        ? button('AI 识别此镜头资产', 'ai-references', () => {
            close()
            draft.onAIReferences?.()
          })
        : null,
      button('按脚本匹配', 'detect-references', (form) => {
        const ids = new Set(recognizeShotAssets(project, shot, { forceScript: true }).ids)
        for (const box of isChecked(form, '[name=reference]')) {
          box.checked = ids.has(box.value)
          const card = box.closest<HTMLElement>('[data-reference-name]')
          if (card) card.dataset.referenceMatched = String(box.checked)
        }
        form.dataset.referenceMode = 'detect'
        referenceStatus(form)
        toast(t('已按当前分镜重新匹配，保存后生效'))
      }),
      button('添加其他资产', 'toggle-references', (form) => {
        form.dataset.showAllReferences = String(form.dataset.showAllReferences !== 'true')
        const btn = form.querySelector<HTMLButtonElement>('[data-action=gen-toggle-references]')
        if (btn) btn.textContent = t(form.dataset.showAllReferences === 'true' ? '只看本镜头资产' : '添加其他资产')
        filterReferenceCards(form)
      }),
    ]),
    adding
      ? h(
          'p',
          { class: 'notice' },
          t(
            selection.full
              ? '当前参考已满，请先取消其他形象，再勾选「{0}」。'
              : '已将「{0}」加入待保存参考，请点击“保存生成设置”生效。',
            assets.find((a) => a.id === adding)?.name || '',
          ),
        )
      : null,
    h('label', { class: 'gen-reference-search' }, [
      t('搜索参考形象'),
      h('input', {
        type: 'search',
        'aria-label': t('搜索参考形象'),
        'data-reference-search': '',
        onInput: (e: Event) => filterReferenceCards((e.target as HTMLInputElement).form),
      }),
    ]),
    h('div', { class: 'gen-reference-grid' }, [
      ...cards,
      h(
        'p',
        { 'data-reference-empty': '', hidden: shown.size > 0 },
        t('未识别到明确资产，请从本剧资产中补充。'),
      ),
    ]),
  ])
}

/* ------------------------------------------------------------------ */
/* 参考图与生成设置（原 #gen-settings）                                 */
/* ------------------------------------------------------------------ */

export interface GenSettings {
  referenceMode: string
  referenceAssetIds: string[]
  appearanceSelections: Record<string, string>
  generation: { mode: string; model: string; resolution: string; audio: boolean }
}

export type GenDialogResult =
  | { kind: 'save'; settings: GenSettings }
  | { kind: 'upload-reference-video' }
  | { kind: 'clear-reference-video' }
  | { kind: 'upload-frame'; field: 'image' | 'lastFrame' }
  | { kind: 'pick-frame'; field: 'image' | 'lastFrame' }
  | { kind: 'clear-frame'; field: 'image' | 'lastFrame' }
  | { kind: 'continue-from-frame' }

export interface GenSettingsDraft {
  project: Project
  episode: Episode
  shot: Shot
  /** 原版 gen-reference-add 传入的资产 id */
  adding?: string
  appearance?: string
  videoModels: string[]
  defaultModel: string
  /** 原 config.videoReferenceReady */
  videoReferenceReady?: boolean
  /** 原 c.mode==='live' && c.textReady */
  canAI?: boolean
  workspace?: 'story' | 'canvas'
  /** 「AI 识别此镜头资产」交给外部起任务（原 startJob('shot-links')） */
  onAIReferences?: () => void
}

const MODE_OPTIONS: Array<[string, string]> = [
  ['auto', '自动：优先首帧，其次参考形象'],
  ['text', '文字生成'],
  ['reference', '参考形象生成'],
  ['frames', '首尾帧生成'],
]

/** 渲染一段「首帧 / 尾帧」小卡（原 .gen-frames 里的 section） */
function frameSection(
  shot: Shot,
  field: 'image' | 'lastFrame',
  label: string,
  finish: (value: GenDialogResult) => void,
): VNode {
  // image 可能是字符串也可能是 {url}（MediaRef），两种都要能取到地址
  const raw = shot[field] as string | { url?: string } | undefined
  const value = typeof raw === 'string' ? raw : raw?.url || ''
  return h('section', [
    h('h3', label),
    value
      ? h('img', { src: mediaUrl(value), alt: label })
      : h('p', t('尚未设置')),
    h('div', { class: 'actions' }, [
      h(
        'button',
        { type: 'button', class: 'btn small', 'data-action': 'gen-upload', onClick: () => finish({ kind: 'upload-frame', field }) },
        t('上传图片'),
      ),
      h(
        'button',
        { type: 'button', class: 'btn small', 'data-action': 'gen-asset-pick', onClick: () => finish({ kind: 'pick-frame', field }) },
        t('从本剧资产选择'),
      ),
      value
        ? h(
            'button',
            { type: 'button', class: 'btn small', 'data-action': 'gen-clear', onClick: () => finish({ kind: 'clear-frame', field }) },
            t('清除'),
          )
        : null,
    ]),
  ])
}

export function openGenSettingsDialog(draft: GenSettingsDraft): Promise<GenDialogResult | null> {
  const { shot, project, episode } = draft
  const g = (shot.generation || {}) as Record<string, unknown>
  const selection = referenceSelection(project, shot, draft.adding)
  const initialMode = (g.mode as string) || 'auto'
  const segment = segmentGroups(episode).find(group => group.shots.some(item => item.id === shot.id))
  const hasStagingImage = (segment?.shots || [shot]).some((item) => {
    if (item.stagingFusion?.url || item.stagingFusion?.cameraUrl) return true
    const cell = item.sceneCell
    return !!savedSceneCell(cell, project.assets.find(asset => asset.id === cell?.assetId))?.url
  })
  const workspace = draft.workspace || 'story'
  const model = (g.model as string) || draft.defaultModel
  const models = draft.videoModels.includes(model) || !videoPricingRequired.value
    ? draft.videoModels.length ? draft.videoModels : [model]
    : [model, ...draft.videoModels]
  const resolutions = availableVideoResolutions(model, workspace)
  const configured = defaultVideoResolution(model, workspace)
  const resolution = (g.resolution as string) || (resolutions.includes(configured) ? configured : resolutions[0]) || ''
  const modes: Array<[string, string]> = draft.videoReferenceReady || initialMode === 'video-reference'
    ? [...MODE_OPTIONS, ['video-reference', '参考视频生成']]
    : MODE_OPTIONS
  const index = (episode.shots || []).findIndex((s) => s.id === shot.id)
  const prev = index > 0 ? episode.shots[index - 1] : undefined

  return openDialogAsync<GenDialogResult>(t('镜头生成设置'), (finish) => {
    const form = h(
      'form',
      {
        id: 'gen-settings',
        'data-reference-mode': draft.adding ? 'manual' : shot.referenceAssetIds === undefined ? 'auto' : 'manual',
        // referenceStatus 从这里读来源，保持与原版 origin 文案三分支一致
        'data-reference-source': shot.referenceAssetIds !== undefined ? 'manual' : recognizeShotAssets(project, shot).source,
        onSubmit: (e: Event) => {
          e.preventDefault()
          const el = e.currentTarget as HTMLFormElement
          if (!el.reportValidity()) return
          try {
            finish({ kind: 'save', settings: readGenSettings(el, project) })
          } catch (err) {
            toast(err instanceof Error ? err.message : '生成设置无效', true)
          }
        },
      },
      [
        h(
          'p',
          t('参考形象用于保持角色和场景一致；视频可保留模型生成的声音。每次生成按服务商规则计费。'),
        ),
        h('label', [
          t('视频模式'),
          h(
            'select',
            { name: 'mode' },
            modes.map(([value, label]) => h('option', { value, selected: value === initialMode }, t(label))),
          ),
        ]),
        h(
          'p',
          { class: 'gen-mode-hint' },
          t(
            hasStagingImage
              ? '本段已有融合后的俯视站位参考，生成时会用它约束人物站位和走向。'
              : shot.image && initialMode === 'auto'
              ? '当前自动模式优先使用已有首帧；若要直接使用所选角色图片，请改选“参考形象生成”，或先重新生成分镜图。'
              : '参考形象需要在生成分镜图或参考形象视频时使用。保存设置不会把角色直接叠加到旧视频。',
          ),
        ),
        h('div', { class: 'form-field two' }, [
          h('label', [
            t('视频模型'),
            h(
              'select',
              {
                name: 'model',
                // 本地/演示环境可能没配视频模型，候选只有空串；这时不能加 required，
                // 否则表单永远校验不过（原版用「已停用」占位选项处理同一场景）。
                required: models.some((m) => m) ? true : undefined,
                onChange: (e: Event) => {
                  // 原版：切模型后就地重算清晰度候选，尽量保留当前值
                  const select = e.target as HTMLSelectElement
                  const res = (select.form?.elements.namedItem('resolution') as HTMLSelectElement) || null
                  if (!res) return
                  const values = availableVideoResolutions(select.value, workspace)
                  const fallback = defaultVideoResolution(select.value, workspace)
                  const current = values.includes(res.value) ? res.value : fallback
                  res.innerHTML = values
                    .map((v) => `<option value="${v}" ${v === current ? 'selected' : ''}>${v.toUpperCase()}</option>`)
                    .join('')
                },
              },
              models.map((m) => h('option', { value: m, selected: m === model },
                !m ? t('未配置模型') : draft.videoModels.includes(m) ? videoModelName(m) : `${videoModelName(m)} · ${t('未开放')}`,
              )),
            ),
          ]),
          h('label', [
            t('生成清晰度'),
            h(
              'select',
              { name: 'resolution' },
              (resolutions.includes(resolution) ? resolutions : [resolution, ...resolutions]).map((v) =>
                h('option', { value: v, selected: v === resolution }, v.toUpperCase()),
              ),
            ),
          ]),
        ]),
        h('label', { class: 'tm-checkbox' }, [
          h('input', { name: 'audio', type: 'checkbox', checked: g.audio !== false }),
          t('生成视频声音'),
        ]),
        h(
          'small',
          t(
            'Mini/Fast 支持 480p、720p；Seedance 2.0 最长 15 秒，2.5 最长 30 秒并支持 1080p。2.5 首尾帧生成时比例跟随首帧，最终合成按项目比例输出。上传配音可在「字幕与导出」中混音。',
          ),
        ),
        referencePanel(draft, selection, () => finish(null)),
        h('div', { class: 'gen-settings-actions' }, [
          h('span', t('保存后仅用于后续生成，不会修改已有视频')),
          h('button', { type: 'button', class: 'btn', 'data-action': 'close-dialog', onClick: () => finish(null) }, t('取消')),
          h('button', { type: 'submit', class: 'btn primary' }, t('保存生成设置')),
        ]),
      ],
    )

    const blocks: (VNode | null)[] = [form]

    // 参考视频（原版 videoReferenceReady 或已上传时显示）
    if (draft.videoReferenceReady || shot.referenceVideo) {
      const ref = shot.referenceVideo
      // 后端存的是 URL 字符串；旧数据里也有 {url,duration} 对象形态
      const refUrl = typeof ref === 'string' ? ref : ref?.url || ''
      const refDuration = typeof ref === 'string' ? 0 : ref?.duration || 0
      blocks.push(
        h('section', { class: 'gen-reference-video' }, [
          h('h3', t('参考视频')),
          refUrl ? h('video', { controls: true, playsinline: true, preload: 'metadata', src: mediaUrl(refUrl) }) : null,
          refUrl && refDuration ? h('p', `${refDuration}s`) : null,
          h('p', t('参考片段用于模型理解动作与镜头，生成时通过一小时有效链接提供给已配置的视频服务。')),
          h('small', t('MP4，2–15 秒，24–60 fps，至少约 720p，最大 16 MB。')),
          h('div', { class: 'actions' }, [
            h(
              'button',
              {
                type: 'button',
                class: 'btn small',
                'data-action': 'gen-reference-upload',
                onClick: () => finish({ kind: 'upload-reference-video' }),
              },
              t('上传参考视频'),
            ),
            refUrl
              ? h(
                  'button',
                  {
                    type: 'button',
                    class: 'btn small',
                    'data-action': 'gen-reference-clear',
                    onClick: () => finish({ kind: 'clear-reference-video' }),
                  },
                  t('移除参考视频'),
                )
              : null,
          ]),
        ]),
      )
    }

    blocks.push(h('hr'))
    blocks.push(
      h('div', { class: 'gen-frames' }, [
        frameSection(shot, 'image', t('首帧 / 分镜图'), finish),
        frameSection(shot, 'lastFrame', t('指定尾帧'), finish),
      ]),
    )
    blocks.push(
      h('div', { class: 'actions' }, [
        prev
          ? h(
              'button',
              {
                type: 'button',
                class: 'btn small',
                'data-action': 'gen-continue',
                onClick: () => finish({ kind: 'continue-from-frame' }),
              },
              t('沿用上一镜头的生成尾帧'),
            )
          : null,
        shot.generatedLastFrame
          ? h(
              'a',
              { class: 'btn small', href: mediaUrl(shot.generatedLastFrame), download: true },
              t('下载本镜头生成尾帧'),
            )
          : null,
      ]),
    )
    blocks.push(h('small', t('上传或切换图片时，会同时保存上方生成设置。')))
    return h('div', { class: 'gen-settings-body' }, blocks)
  })
}

/** 原 settings(form)：把整份表单读成 PATCH 体 */
export function readGenSettings(form: HTMLFormElement, project: Project): GenSettings {
  const field = (name: string) => form.elements.namedItem(name) as HTMLInputElement | HTMLSelectElement | null
  const model = field('model')?.value || ''
  if (!model) throw new Error(t('请选择视频模型'))
  const references = Array.from(form.querySelectorAll<HTMLInputElement>('[name=reference]:checked')).map((n) => n.value)
  if (references.length > REFERENCE_LIMIT) throw new Error(t('最多选择 8 张参考形象'))
  const appearanceSelections: Record<string, string> = {}
  for (const select of Array.from(form.querySelectorAll<HTMLSelectElement>('[data-appearance-for]'))) {
    const id = select.dataset.appearanceFor || ''
    if (references.includes(id)) appearanceSelections[id] = select.value
  }
  return {
    referenceMode: form.dataset.referenceMode || 'manual',
    referenceAssetIds: references,
    appearanceSelections,
    generation: {
      mode: field('mode')?.value || 'auto',
      model,
      resolution: field('resolution')?.value || '',
      audio: (field('audio') as HTMLInputElement | null)?.checked ?? true,
    },
  }
}

/* ------------------------------------------------------------------ */
/* 从本剧资产选择图片（原 gen-asset-pick）                              */
/* ------------------------------------------------------------------ */

/**
 * 原版这一屏是 .gen-version-grid 的图片网格，点「使用此图片」选一张。
 * 只读本地资产，不调用模型。
 */
export function openAssetPickerDialog(
  choices: Array<{ name: string; image: string }>,
): Promise<string | null> {
  return openDialogAsync<string>(t('从本剧资产选择'), (finish) =>
    h('div', [
      h('p', t('选择图片作为首帧或尾帧，不调用模型；设置首帧会切换为首尾帧生成。')),
      h(
        'div',
        { class: 'gen-version-grid' },
        choices.length
          ? choices.map((choice) =>
              h('section', [
                h('img', { src: mediaUrl(choice.image), alt: '' }),
                h('p', choice.name),
                h(
                  'button',
                  {
                    type: 'button',
                    class: 'btn small',
                    'data-action': 'gen-asset-use',
                    onClick: () => finish(choice.image),
                  },
                  t('使用此图片'),
                ),
              ]),
            )
          : [h('p', t('先在本集资产中上传或生成形象。'))],
      ),
    ]),
  )
}

/* ------------------------------------------------------------------ */
/* 连续性检查（原 #continuity-form）                                    */
/* ------------------------------------------------------------------ */

/** 四个 issue key 的中文说明，顺序与原版 labels 一致 */
const ISSUE_LABELS: Record<string, string> = {
  missing: '尚未填写完整设定',
  lighting: '光线设定发生变化',
  props: '道具设定发生变化',
  state: '前后状态需要核对',
}

export interface ContinuityResult {
  /** save：保存当前镜头的设定；select：切到另一个镜头重新打开 */
  kind: 'save' | 'select'
  shotId: string
  continuity?: Record<string, string>
}

/** 媒体预览：有视频优先用视频，并按 sourceStart / 尾帧位置定位 */
function continuityMedia(shot: Shot | undefined, end: boolean): VNode {
  if (shot?.video) {
    const url = typeof shot.video === 'string' ? shot.video : shot.video.url
    return h('video', {
      controls: true,
      playsinline: true,
      preload: 'metadata',
      src: mediaUrl(url),
      'data-continuity-end': String(end),
      'data-shot-start': String(shot.sourceStart || 0),
      'data-shot-duration': String(shot.duration),
      onLoadedmetadata: (e: Event) => {
        // 原版：上一镜头跳到结尾前 0.08s，当前镜头跳到 sourceStart
        const v = e.target as HTMLVideoElement
        const start = Number(v.dataset.shotStart || 0)
        const duration = Number(v.dataset.shotDuration || 0)
        const target = end ? start + duration - 0.08 : start
        v.currentTime = Math.max(0, Math.min(v.duration - 0.04 || 0, target))
      },
    })
  }
  if (shot?.image) {
    const url = typeof shot.image === 'string' ? shot.image : shot.image.url
    return h('img', { src: mediaUrl(url), alt: '' })
  }
  return h('p', t('暂无视频或图片'))
}

export function openContinuityDialog(input: {
  episode: Episode
  shotId: string
}): Promise<ContinuityResult | null> {
  const { episode } = input
  const shots = episode.shots || []
  const shot = shots.find((s) => s.id === input.shotId) || shots[0]
  if (!shot) return Promise.resolve(null)
  const index = shots.indexOf(shot)
  const prev = index > 0 ? shots[index - 1] : undefined
  const c = continuityOf(shot)
  const audit = continuityAudit(episode)
  const row = audit[index]

  return openDialogAsync<ContinuityResult>(t('连续性检查'), (finish) => {
    // 未保存的改动：原版用 #dialog.dataset.changed 判断，切换镜头前会拦下来
    let changed = false
    return h('div', [
      h(
        'p',
        t('核对相邻镜头的光线、道具和动作。下方检查仅比较文字设定，画面仍需人工预览；保存不调用模型、不改动已有成片。'),
      ),
      h(
        'div',
        { class: 'continuity-list' },
        audit.map((r) =>
          h(
            'button',
            {
              type: 'button',
              class: `btn small${r.shotId === shot.id ? ' primary' : ''}`,
              'data-action': 'continuity-select',
              'data-id': r.shotId,
              onClick: () => {
                if (r.shotId === shot.id) return
                if (changed) {
                  toast(t('请先保存当前修改'), true)
                  return
                }
                finish({ kind: 'select', shotId: r.shotId })
              },
            },
            `${t('镜头 {0}', r.index + 1)}${r.issues.length ? ' · !' : ''}`,
          ),
        ),
      ),
      h(
        'p',
        { role: 'status' },
        row?.issues.map((key) => t(ISSUE_LABELS[key])).join(' · ') || t('未发现设定差异，仍需预览画面'),
      ),
      h('div', { class: 'continuity-compare' }, [
        h('section', [h('h3', t('上一镜头结尾')), continuityMedia(prev, true)]),
        h('section', [h('h3', t('当前镜头开场')), continuityMedia(shot, false)]),
      ]),
      h(
        'form',
        {
          id: 'continuity-form',
          onInput: () => {
            changed = true
          },
          onSubmit: (e: Event) => {
            e.preventDefault()
            const form = e.currentTarget as HTMLFormElement
            const values: Record<string, string> = {}
            for (const [key] of continuityFields) {
              values[key] = String((form.elements.namedItem(key) as HTMLTextAreaElement | null)?.value || '')
            }
            finish({ kind: 'save', shotId: shot.id, continuity: values })
          },
        },
        [
          h(
            'p',
            t('同一场景使用相同标识。道具写明外形、数量和位置；有意改变光线或状态时填写变化原因。'),
          ),
          prev
            ? h(
                'button',
                {
                  type: 'button',
                  class: 'btn small',
                  'data-action': 'continuity-inherit',
                  onClick: (e: Event) => {
                    const form = (e.currentTarget as HTMLButtonElement).form!
                    const inherited = inheritContinuity(prev)
                    for (const [key] of continuityFields) {
                      const el = form.elements.namedItem(key) as HTMLTextAreaElement | null
                      if (el) el.value = inherited[key] || ''
                    }
                    changed = true
                  },
                },
                t('继承上一镜头设定'),
              )
            : null,
          h(
            'div',
            { class: 'director-fields' },
            continuityFields.map(([key, label]) =>
              h('label', [
                t(label),
                h(
                  'textarea',
                  {
                    name: key,
                    maxlength: continuityLimit(key),
                    'aria-label': t(label),
                  },
                  c[key] || '',
                ),
              ]),
            ),
          ),
          h('button', { type: 'submit', class: 'btn primary' }, t('保存连续性设定')),
        ],
      ),
    ])
  })
}
