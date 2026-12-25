/**
 * 配音工作台的四个弹窗，逐一对应原项目 dubbing-ui.js 里的 lineForm / settings /
 * profiles / versions。
 *
 * 为什么不用 formDialog：原版这四处的 DOM 不是「一列 form-field + footer」的通用骨架，
 * 而是带 .dub-fields 三列栅格、label.dub-checkbox、<details> 折叠区、多张 .dub-profile
 * 卡片、.dub-versions 列表的结构；editor.css 里的
 *   .dialog-body label.dub-checkbox / .dub-fields / .dub-profile-grid / .dub-versions
 *   dialog:has(#dub-line-form,#dub-settings-form,.dub-profile-grid,.dub-versions)
 * 全部按这套 DOM 写死。用通用表单拼会丢栅格也丢吸顶，所以这里用 h() 一比一还原。
 *
 * 表单 id / 字段名也必须和原版一致（#dub-line-form / #dub-settings-form 参与 CSS 选择器，
 * name 参与提交体），否则弹窗一打开样式就不对。
 */
import { h, type VNode } from 'vue'
import { openDialog, closeDialog, setPendingCancel } from './dialog'
import { mediaUrl } from '@/utils/media'
import { t } from '@/i18n'
import { voiceLabel } from '@/config/voices'
import type { Asset, DubLine } from '@/types'

export interface DubVoice {
  voiceId: string
  speed: number
  /**
   * AI 按人物资料生成音色时附带的塑形参数。
   *
   * 【为什么必须有这三个字段】后端 handler 的 voiceSettings 是「传了什么键就写什么键」，
   * 漏传的键一律视为清空。旧版这里只有 {voiceId, speed}，于是用户在「角色与旁白音色」
   * 面板点一次「保存音色」（哪怕只是挪一下语速），PATCH 上去的对象里没有 pitch，
   * 后端按 pitch=0 处理并跳过写入，AI 设计出来的音高就没了 ——
   * 用户听到的还是「AI 之前那把嗓子」，投诉「我在角色配音里面听不到我 AI 生成的音色」。
   * 现在原样带回、原样提交，只有**换基底音色**时才由调用方清掉（见 DubWorkbench）。
   */
  pitch?: number
  style?: string
  reason?: string
  /** AI 按人物简介写出的声音设定原文。保存时必须带回，否则界面上只剩一个音色 id。 */
  voice?: string
}

/**
 * 音色下拉：文案统一走 config/voices.ts 的中文名映射（未命中回落 id）。
 * 原版把三个音色的映射内嵌在 dubbing-ui.js，加音色就显示裸 id，这里不再重复该问题。
 */
function voiceSelect(name: string, voices: string[], current?: string): VNode {
  // 第一项是「不绑定」：value 为空串。
  //
  // 空 voiceId 在后端就是「这个角色没绑音色」（provider/videovoice.go::voiceBound），
  // 于是提示词照常写台词让模型演说话口型，嗓子交回视频模型自己配 ——
  // 用户要的「去掉音色 = 默认不绑定 = 视频模型自动配音」就是这一条。
  // 没有这一项时下拉只能选具体音色，用户想解绑只能去别的入口，实际上无法撤销绑定。
  const opts = [h('option', { value: '', selected: !current }, t('不绑定音色（由视频模型自动配音）'))]
  for (const v of voices) {
    opts.push(h('option', { value: v, selected: v === current }, t(voiceLabel(v))))
  }
  return h('select', { name }, opts)
}

/** 读取整份表单控件值；复选框勾选记 'on'，与原文案 data.enabled==='on' 的判断对齐 */
function readForm(form: HTMLFormElement): Record<string, string> {
  const out: Record<string, string> = {}
  for (const el of Array.from(form.elements) as HTMLInputElement[]) {
    if (!el.name) continue
    if (el instanceof HTMLInputElement && el.type === 'checkbox') {
      if (el.checked) out[el.name] = 'on'
      continue
    }
    out[el.name] = el.value
  }
  return out
}

function num(value: string | undefined, fallback: number): number {
  const n = Number(value)
  return Number.isFinite(n) ? n : fallback
}

/**
 * 弹窗壳：把 finish 交给内容构造器，由内容自己决定何时结算。
 * keepOpen=true 时不关弹窗 —— 原版「保存音色」保存完是原地重开面板刷新，
 * 不能先 close 再 open，那样弹窗会闪一下。
 */
function openShell<T>(
  title: string,
  build: (finish: (value: T | null, opts?: { keepOpen?: boolean }) => void) => VNode,
): Promise<T | null> {
  return new Promise((resolve) => {
    let settled = false
    const finish = (value: T | null, opts?: { keepOpen?: boolean }) => {
      if (settled) return
      settled = true
      resolve(value)
      if (!opts?.keepOpen) closeDialog()
    }
    setPendingCancel(() => {
      if (!settled) {
        settled = true
        resolve(null)
      }
    })
    openDialog(title, build(finish))
  })
}

/* ------------------------------------------------------------------ */
/* 新增 / 编辑台词（原版 lineForm）                                     */
/* ------------------------------------------------------------------ */

export interface LineDraft {
  shotId: string
  /** 有值即编辑，无值即新增 */
  line?: DubLine
  characters: Asset[]
  voices: string[]
  /**
   * 这一镜的时长（秒）。HappyWan 等模型可生成 45 秒，台词起点不能仍卡在 30。
   * 不传时保留旧的 30 秒上限。
   */
  maxStart?: number
}

export interface LineValues {
  shotId: string
  lineId?: string
  text: string
  speakerId: string
  start: number
  playbackRate: number
  volume: number
  enabled: boolean
  voiceOverride: DubVoice | null
}

export function openLineDialog(draft: LineDraft): Promise<LineValues | null> {
  const { shotId, line, maxStart } = draft
  return openShell<LineValues>(t(line ? '编辑配音台词' : '新增配音台词'), (finish) =>
    h(
      'form',
      {
        id: 'dub-line-form',
        'data-shot': shotId,
        'data-line': line?.id || '',
        onSubmit: (e: Event) => {
          e.preventDefault()
          const form = e.currentTarget as HTMLFormElement
          if (!form.reportValidity()) return
          const v = readForm(form)
          finish({
            shotId,
            lineId: line?.id,
            text: v.text || '',
            speakerId: v.speakerId || '',
            start: num(v.start, 0),
            playbackRate: num(v.playbackRate, 1),
            volume: num(v.volume, 1),
            enabled: v.enabled === 'on',
            // 勾了「单独指定」但音色选了「不绑定」= 取消覆盖，回到跟随角色的设定。
            // 传 {voiceId:''} 上去等于给这句挂一把空嗓子，后端只能判为非法。
            voiceOverride:
              v.override === 'on' && v.voiceId
                ? { voiceId: v.voiceId, speed: num(v.speed, 1) }
                : null,
          })
        },
      },
      [
        h('label', [
          t('说话角色'),
          h(
            'select',
            { name: 'speakerId' },
            [
              h('option', { value: '', selected: !line?.speakerId }, t('旁白')),
              ...draft.characters.map((a) =>
                h('option', { value: a.id, selected: line?.speakerId === a.id }, a.name),
              ),
            ],
          ),
        ]),
        h('label', [
          t('配音台词'),
          h('textarea', { name: 'text', rows: 4, maxlength: 1000, required: true }, line?.text || ''),
        ]),
        h('div', { class: 'dub-fields' }, [
          h('label', [
            t('开始秒数'),
            h('input', {
              name: 'start',
              type: 'number',
              min: 0,
              max: maxStart && maxStart > 0 ? Math.ceil(maxStart) : 30,
              step: '0.001',
              value: line?.start || 0,
              required: true,
            }),
          ]),
          h('label', [
            t('播放速度'),
            h('input', {
              name: 'playbackRate',
              type: 'number',
              min: 0.5,
              max: 2,
              step: '0.01',
              value: line?.playbackRate || 1,
              required: true,
            }),
          ]),
          h('label', [
            t('配音音量'),
            h('input', {
              name: 'volume',
              type: 'number',
              min: 0,
              max: 2,
              step: '0.1',
              value: line?.volume ?? 1,
              required: true,
            }),
          ]),
        ]),
        h('label', { class: 'dub-checkbox' }, [
          h('input', { type: 'checkbox', name: 'enabled', checked: line?.enabled !== false }),
          t('启用这句配音'),
        ]),
        h('details', [
          h('summary', t('单句音色覆盖')),
          h('label', { class: 'dub-checkbox' }, [
            h('input', { type: 'checkbox', name: 'override', checked: !!line?.voiceOverride }),
            t('此句单独指定音色与生成语速'),
          ]),
          h('label', [t('配音音色'), voiceSelect('voiceId', draft.voices, line?.voiceOverride?.voiceId)]),
          h('label', [
            t('生成语速'),
            h('input', {
              name: 'speed',
              type: 'number',
              min: 0.5,
              max: 2,
              step: '0.1',
              value: line?.voiceOverride?.speed || 1,
            }),
          ]),
        ]),
        h('p', t('播放速度调整现有音频，不产生模型费用；文字或生成音色变化需要重新生成。')),
        h('button', { class: 'btn primary', type: 'submit' }, t('保存台词')),
      ],
    ),
  )
}

/* ------------------------------------------------------------------ */
/* 镜头声音设置（原版 dub-settings-form）                               */
/* ------------------------------------------------------------------ */

export interface SettingsValues {
  shotId: string
  enabled: boolean
  originalVolume: number
}

export function openSettingsDialog(draft: {
  shotId: string
  enabled: boolean
  originalVolume: number
}): Promise<SettingsValues | null> {
  return openShell<SettingsValues>(t('镜头声音设置'), (finish) =>
    h(
      'form',
      {
        id: 'dub-settings-form',
        'data-shot': draft.shotId,
        onSubmit: (e: Event) => {
          e.preventDefault()
          const form = e.currentTarget as HTMLFormElement
          if (!form.reportValidity()) return
          const v = readForm(form)
          finish({
            shotId: draft.shotId,
            enabled: v.enabled === 'on',
            originalVolume: num(v.originalVolume, 0),
          })
        },
      },
      [
        h('label', { class: 'dub-checkbox' }, [
          h('input', { type: 'checkbox', name: 'enabled', checked: draft.enabled }),
          t('启用镜头配音'),
        ]),
        h('label', [
          t('配音时视频原声音量'),
          h('input', {
            name: 'originalVolume',
            type: 'number',
            min: 0,
            max: 2,
            step: '0.1',
            value: draft.originalVolume,
            required: true,
          }),
        ]),
        h('p', t('0 表示关闭视频原声，避免与新对白重叠；背景音乐和本集旁白仍按导出设置混音。')),
        h('button', { class: 'btn primary', type: 'submit' }, t('保存声音设置')),
      ],
    ),
  )
}

/* ------------------------------------------------------------------ */
/* 角色与旁白音色（原版 profiles：一格一卡，不是多步向导）              */
/* ------------------------------------------------------------------ */

export type ProfileAction =
  // voice: null 表示「不绑定音色」（从下拉里选回「不绑定」）——
  // 它在后端就等同于把 speechVoice 清空，生成视频时完全交给视频模型配音。
  | { kind: 'narration'; voice: DubVoice | null }
  | { kind: 'character'; assetId: string; voice: DubVoice | null }
  | { kind: 'audition'; assetId: string }

export function openProfilesDialog(input: {
  characters: Asset[]
  narration?: DubVoice | null
  voices: string[]
}): Promise<ProfileAction | null> {
  return openShell<ProfileAction>(t('角色与旁白音色'), (finish) => {
    const card = (name: string, id: string, voice?: DubVoice | null, asset?: Asset) =>
      h(
        'form',
        {
          class: 'dub-profile',
          'data-dub-profile': id,
          onSubmit: (e: Event) => {
            e.preventDefault()
            const form = e.currentTarget as HTMLFormElement
            if (!form.reportValidity()) return
            const v = readForm(form)
            const voiceId = (v.voiceId || '').trim()
            // 选「不绑定音色」= 解绑：提交 null，而不是 {voiceId:''}。
            //
            // 后端把 null 解释成「把这个角色/旁白的音色清空」（library.go / asset.go
            // 里 speechVoice==null 就直接置 nil），于是 voiceBound() 判为未绑定，
            // 生成视频时台词照常写进提示词让模型演口型，嗓子交回视频模型自己配。
            if (!voiceId) {
              finish(
                id ? { kind: 'character', assetId: id, voice: null } : { kind: 'narration', voice: null },
                { keepOpen: true },
              )
              return
            }
            const next: DubVoice = {
              voiceId,
              speed: num(v.speed, 1),
            }
            // 换了基底音色 = 换了一把嗓子，上一把的 pitch/style/reason 必须丢掉，
            // 否则「选了温柔女孩却听着像低音炮」。音色没变就原样带回去 ——
            // 少带这三个键，AI 设计出来的音高会在保存时被静默清空。
            if (voice?.voiceId && voice.voiceId === next.voiceId) {
              if (typeof voice.pitch === 'number' && voice.pitch !== 0) next.pitch = voice.pitch
              if (voice.style) next.style = voice.style
              if (voice.reason) next.reason = voice.reason
              // voice 是 AI 写的声音设定原文，丢了就等于「AI 只看了一次资料」——
              // 用户以后打开面板只看得到一个音色 id，没法确认 AI 究竟怎么判断这个人。
              if (voice.voice) next.voice = voice.voice
            }
            // keepOpen：保存后由调用方拿最新数据重开本面板，等价原版 profiles() 原地刷新
            finish(
              id ? { kind: 'character', assetId: id, voice: next } : { kind: 'narration', voice: next },
              { keepOpen: true },
            )
          },
        },
        [
          h('h3', name),
          h('label', [t('配音音色'), voiceSelect('voiceId', input.voices, voice?.voiceId)]),
          h('label', [
            t('生成语速'),
            h('input', {
              name: 'speed',
              type: 'number',
              min: 0.5,
              max: 2,
              step: '0.1',
              value: voice?.speed || 1,
              required: true,
            }),
          ]),
          h('button', { class: 'btn', type: 'submit' }, t('保存音色')),
          id
            ? h(
                'button',
                {
                  class: 'btn small',
                  type: 'button',
                  'data-action': 'dub-audition',
                  'data-actor': id,
                  onClick: () => finish({ kind: 'audition', assetId: id }),
                },
                t('生成角色试听'),
              )
            : null,
          id && asset?.speechPreview?.url
            ? h('audio', {
                controls: true,
                preload: 'none',
                src: mediaUrl(asset.speechPreview.url),
              })
            : null,
        ],
      )

    return h('div', [
      h('p', t('角色音色用于生成台词；上传的声音样本不会自动克隆。')),
      h('div', { class: 'dub-profile-grid' }, [
        card(t('旁白'), '', input.narration),
        ...input.characters.map((a) => card(a.name, a.id, a.speechVoice, a)),
      ]),
    ])
  })
}

/* ------------------------------------------------------------------ */
/* 配音版本（原版 dub-versions：试听 + 采用 + 下载）                    */
/* ------------------------------------------------------------------ */

export interface VersionValues {
  shotId: string
  lineId: string
  versionId: string
}

export function openVersionsDialog(input: { shotId: string; line: DubLine }): Promise<VersionValues | null> {
  const versions = input.line.versions || []
  return openShell<VersionValues>(t('配音版本'), (finish) =>
    h('div', { class: 'dub-versions' }, versions.length
      ? versions.map((v, i) =>
          h('article', [
            h('strong', t('版本 {0}', i + 1)),
            h('p', v.text || ''),
            h('small', `${v.voiceId || ''} · ${v.speed ?? 1}× · ${(v.duration ?? 0).toFixed(2)}s`),
            h('audio', { controls: true, preload: 'none', src: mediaUrl(v.url) }),
            h('div', { class: 'actions' }, [
              h(
                'button',
                {
                  class: 'btn small',
                  type: 'button',
                  'data-action': 'dub-select-version',
                  'data-shot': input.shotId,
                  'data-line': input.line.id,
                  'data-version': v.id,
                  onClick: () =>
                    finish({ shotId: input.shotId, lineId: input.line.id, versionId: v.id }),
                },
                t('采用此版本'),
              ),
              h('a', { class: 'btn small', href: mediaUrl(v.url), download: '' }, t('下载')),
            ]),
          ]),
        )
      : [h('p', t('尚无配音版本'))]),
  )
}
