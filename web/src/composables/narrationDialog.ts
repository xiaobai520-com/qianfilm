/**
 * 「旁白音色」弹窗（镜头视频工具条）。
 *
 * 【语义是音色参考，不是旁白稿】用户 2026-11-24 原话：「我是让你生成音色给模型，
 * 让模型参考这个模型（音色），不是自己配置旁白说什么」。
 * 所以这里只有三件事：选音色 → 合成（或上传）一段该音色的样音 → 这段音频作为
 * reference_audio 随视频请求发给视频模型，模型用这个嗓子演绎分镜里已有的台词。
 * 台词内容由分镜决定，本面板不写。
 *
 * 三个出口，不能合成一个按钮：
 *  - 「保存」：只存音色。此时还没有样音，视频请求会跳过它；
 *  - 「生成音色样音」：先落库再入队 speech 任务，产出写回 shot.narration.url；
 *    念的是一段固定台词（后端 NarrationSampleText），用户不用写任何话；
 *  - 「上传音色音频」：用户自己录/自己剪的 mp3、wav（不花合成额度）。
 *
 * 表单字段名（enabled / voiceId / speed）同时是提交体的键，与后端
 * handler/narration.go::normalizeNarration 一一对应，改名要两边一起改。
 * text 不再由用户输入：生成时由后端填固定样音台词，前端只把已有值透传回去。
 *
 * 【错误必须写在弹窗里】早先这里只有 focus()：音色没选时按钮点了没反应，
 * 用户以为「生成旁白音听不了 / 没反应」。现在每一处拦下都在表单里写一句红字。
 */
import { h, type VNode } from 'vue'
import { openDialogAsync } from './dialog'
import { mediaUrl } from '@/utils/media'
import { t } from '@/i18n'
import { voiceLabel } from '@/config/voices'
import type { NarrationConfig } from '@/types'

export type NarrationAction =
  /** 只保存配置（保存后视频请求只有在有 url 时才带音色参考） */
  | { kind: 'save'; narration: NarrationConfig }
  /** 保存并立刻合成音色样音 */
  | { kind: 'generate'; narration: NarrationConfig }
  /** 上传自己的音频当音色参考（mp3 / wav） */
  | { kind: 'upload'; narration: NarrationConfig; file: File }
  /** 关闭本镜头的旁白音色（保留配置，只把 enabled 置 false） */
  | { kind: 'disable'; narration: NarrationConfig }

export interface NarrationDialogInput {
  /** 镜头/分段名，只用于标题下方那句「正在配置哪一段」 */
  label: string
  current?: NarrationConfig | null
  /** /config 下发的音色列表 */
  voices: string[]
  /** 本集已保存的旁白音色，作为「还没配过」时的默认值 */
  defaultVoice?: string
}

const AUDIO_MAX_BYTES = 16 * 1024 * 1024

/** 读出表单值；复选框勾选记 'on'，与 dubDialogs.readForm 同一套约定 */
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

function buildNarration(v: Record<string, string>, prev?: NarrationConfig | null): NarrationConfig {
  const speed = Number(v.speed)
  const next: NarrationConfig = {
    enabled: v.enabled === 'on',
    voiceId: (v.voiceId || '').trim(),
    // text 只在「样音已合成」时才有意义（记录当时念了什么），原样带回去，
    // 换音色后第一次生成会被后端覆盖成固定台词。
    text: prev?.text || '',
  }
  if (Number.isFinite(speed) && speed > 0 && speed !== 1) next.speed = speed
  // url / name / model 是上次合成的产物：只改音色时不能把它们丢掉，
  // 否则用户换个语速，已有的样音就从配置里消失了（还得再花一次钱生成）。
  if (prev?.url) next.url = prev.url
  if (prev?.name) next.name = prev.name
  if (prev?.model) next.model = prev.model
  if (typeof prev?.pitch === 'number' && prev.pitch) next.pitch = prev.pitch
  return next
}

/** 表单里的红字。弹窗正文是静态 VNode，这里直接改 DOM，不租一套响应式状态。 */
function setError(form: HTMLFormElement, msg: string) {
  const box = form.querySelector<HTMLElement>('[data-narration-error]')
  if (!box) return
  box.textContent = msg
  box.style.display = msg ? 'block' : 'none'
}

export function openNarrationDialog(input: NarrationDialogInput): Promise<NarrationAction | null> {
  const cur = input.current || null
  return openDialogAsync<NarrationAction>(t('旁白音色'), (finish) => {
    const voices = input.voices || []
    const picked = cur?.voiceId || input.defaultVoice || ''

    const voiceOpts = [h('option', { value: '', selected: !picked }, t('请选择音色'))]
    for (const v of voices) {
      voiceOpts.push(h('option', { value: v, selected: v === picked }, t(voiceLabel(v))))
    }

    /** 音色是唯一的硬门槛：没有音色就没法合成样音，也没法让模型参考 */
    const requireVoice = (form: HTMLFormElement, narration: NarrationConfig): boolean => {
      if (!narration.voiceId) {
        setError(form, t('请先选择旁白音色'))
        form.querySelector<HTMLSelectElement>('select[name="voiceId"]')?.focus()
        return false
      }
      setError(form, '')
      return true
    }

    const onUpload = (e: Event) => {
      const picker = e.target as HTMLInputElement
      const file = picker.files?.[0]
      const form = picker.closest('form') as HTMLFormElement | null
      picker.value = ''
      if (!file || !form) return
      if (!/\.(mp3|wav)$/i.test(file.name)) {
        setError(form, t('只支持 MP3 / WAV 音频文件'))
        return
      }
      if (file.size > AUDIO_MAX_BYTES) {
        setError(form, t('音频文件不能超过 16 MB'))
        return
      }
      const narration = buildNarration(readForm(form), cur)
      narration.enabled = true
      setError(form, '')
      // 上传的是现成音频，音色只是给人看的备注（位子留着，方便对照音色表）
      finish({ kind: 'upload', narration, file })
    }

    return h('div', [
      h(
        'p',
        t(
          '这里配的是旁白「音色」：我们按你选的音色生成一小段样音，随视频请求发给视频模型，模型用这个嗓子演绎分镜里的台词。旁白说什么由分镜内容决定，不需要在这里写。',
        ),
      ),
      h(
        'p',
        { class: 'hint' },
        t('没有样音时这次生成不会带旁白音色；也可以直接上传一段自己录的 MP3 / WAV 当音色参考。'),
      ),
      h(
        'form',
        {
          class: 'dub-profile',
          'data-narration-form': '',
          onSubmit: (e: Event) => {
            e.preventDefault()
            const form = e.currentTarget as HTMLFormElement
            if (!form.reportValidity()) return
            const narration = buildNarration(readForm(form), cur)
            setError(form, '')
            finish({ kind: 'save', narration })
          },
        },
        [
          h('h3', input.label),
          h('label', { class: 'dub-checkbox' }, [
            h('input', { type: 'checkbox', name: 'enabled', checked: cur?.enabled !== false }),
            t('启用旁白音色'),
          ]),
          h('div', { class: 'dub-fields' }, [
            h('label', [t('旁白音色'), h('select', { name: 'voiceId' }, voiceOpts)]),
            h('label', [
              t('语速'),
              h('input', {
                name: 'speed',
                type: 'number',
                min: 0.5,
                max: 2,
                step: '0.1',
                value: cur?.speed || 1,
              }),
            ]),
          ]),
          h('p', { class: 'field-error', 'data-narration-error': '', style: 'display:none' }, ''),
          h('div', { class: 'dub-fields' }, [
            h(
              'button',
              {
                class: 'btn small',
                type: 'button',
                'data-action': 'narration-generate',
                onClick: (e: Event) => {
                  const form = (e.currentTarget as HTMLElement).closest('form') as HTMLFormElement | null
                  if (!form) return
                  const narration = buildNarration(readForm(form), cur)
                  narration.enabled = true
                  // 换音色后旧样音就不再是「这个音色」了：清掉 url，让后端重新合成
                  if (cur?.voiceId && narration.voiceId !== cur.voiceId) {
                    delete narration.url
                    delete narration.name
                    delete narration.model
                  }
                  if (!requireVoice(form, narration)) return
                  finish({ kind: 'generate', narration })
                },
              },
              cur?.url ? t('重新生成音色样音') : t('生成音色样音'),
            ),
            h(
              'button',
              {
                class: 'btn small',
                type: 'button',
                'data-action': 'narration-upload',
                onClick: (e: Event) => {
                  const form = (e.currentTarget as HTMLElement).closest('form') as HTMLFormElement | null
                  ;(form?.querySelector('[data-narration-file]') as HTMLInputElement | null)?.click()
                },
              },
              t('上传音色音频'),
            ),
            h('input', {
              type: 'file',
              accept: 'audio/mpeg,audio/wav,.mp3,.wav',
              'data-narration-file': '',
              style: 'display:none',
              onChange: onUpload,
            }),
            h(
              'button',
              {
                class: 'btn small',
                type: 'button',
                'data-action': 'narration-disable',
                onClick: (e: Event) => {
                  const form = (e.currentTarget as HTMLElement).closest('form') as HTMLFormElement | null
                  const narration = buildNarration(form ? readForm(form) : {}, cur)
                  narration.enabled = false
                  finish({ kind: 'disable', narration })
                },
              },
              t('不使用旁白音色'),
            ),
          ]),
          cur?.url
            ? h('div', [
                h('p', { class: 'hint' }, t('当前音色样音（生成视频时发给模型的就是它）')),
                // preload=metadata：打开面板就能看到时长，用户一眼确认「确实有音频」；
                // none 会一直显示 0:00 / 0:00，看着像没生成成功。
                h('audio', { controls: true, preload: 'metadata', src: mediaUrl(cur.url) }),
              ])
            : null,
          h('button', { class: 'btn', type: 'submit' }, t('保存旁白音色')),
        ],
      ),
    ]) as VNode
  })
}
