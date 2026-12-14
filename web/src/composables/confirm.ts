/**
 * 统一确认 / 输入 / 提示弹窗。
 *
 * 为什么需要它：项目里原本混用了 window.confirm / prompt / alert（浏览器原生样式，
 * 与产品主题完全不一致，alert 还会阻断主线程），
 * 而原项目用的是 <dialog id="dialog"> + 自定义按钮。
 *
 * 这里把三者统一到同一套 <dialog> 壳子（DialogHost 渲染，样式来自原项目 CSS），
 * 调用方式保持和原生 API 一样简洁：
 *
 *   if (!(await confirmDialog('确定删除？'))) return
 *   const name = await promptDialog('项目名称', old)
 *   await alertDialog(text)
 *
 * 注意：调用方必须是 async 函数；ESC 关闭等价于「取消」，Promise 一定会结算。
 */
import { h } from 'vue'
import type { VNode } from 'vue'
import { openDialog, closeDialog, setPendingCancel } from './dialog'

export interface ConfirmOptions {
  title?: string
  confirmText?: string
  cancelText?: string
  /** 危险操作：确认按钮用警示色 */
  danger?: boolean
}

function buttons(nodes: VNode[]) {
  return h('div', { class: 'dialog-footer' }, nodes)
}

function button(label: string, onClick: () => void, variant = 'btn') {
  return h('button', { class: variant, type: 'button', onClick }, label)
}

/** 确认弹窗：确定返回 true，取消/ESC 返回 false */
export function confirmDialog(message: string, opts: ConfirmOptions = {}): Promise<boolean> {
  return new Promise((resolve) => {
    let settled = false
    const finish = (value: boolean) => {
      if (settled) return
      settled = true
      resolve(value)
      closeDialog()
    }
    setPendingCancel(() => {
      if (!settled) {
        settled = true
        resolve(false)
      }
    })
    openDialog(
      opts.title ?? '请确认',
      h('div', { class: 'form-stack' }, [
        h('p', { class: 'dialog-message' }, message),
        buttons([
          button(opts.cancelText ?? '取消', () => finish(false)),
          button(
            opts.confirmText ?? '确定',
            () => finish(true),
            opts.danger ? 'btn primary danger' : 'btn primary',
          ),
        ]),
      ]),
    )
  })
}

/** 单行输入弹窗：确定返回 trim 后的输入值，取消返回 null */
export function promptDialog(
  message: string,
  value = '',
  opts: ConfirmOptions = {},
): Promise<string | null> {
  return new Promise((resolve) => {
    let settled = false
    let current = value
    const finish = (v: string | null) => {
      if (settled) return
      settled = true
      resolve(v === null ? null : v.trim())
      closeDialog()
    }
    setPendingCancel(() => {
      if (!settled) {
        settled = true
        resolve(null)
      }
    })
    const title = opts.title ?? message
    openDialog(
      title,
      h('div', { class: 'form-stack' }, [
        message !== title ? h('p', { class: 'dialog-message' }, message) : null,
        h('input', {
          class: 'search',
          type: 'text',
          value,
          maxlength: 120,
          'aria-label': message,
          onInput: (e: Event) => {
            current = (e.target as HTMLInputElement).value
          },
          onKeydown: (e: KeyboardEvent) => {
            if (e.key === 'Enter') finish(current)
          },
          onVnodeMounted: (vnode: VNode) => {
            const el = vnode.el as HTMLInputElement | null
            el?.focus()
            el?.select()
          },
        }),
        buttons([
          button(opts.cancelText ?? '取消', () => finish(null)),
          button(opts.confirmText ?? '确定', () => finish(current), 'btn primary'),
        ]),
      ]),
    )
  })
}

/** 只读提示弹窗（替代 alert） */
export function alertDialog(message: string, opts: ConfirmOptions = {}): Promise<void> {
  return new Promise((resolve) => {
    let settled = false
    const finish = () => {
      if (settled) return
      settled = true
      resolve()
      closeDialog()
    }
    setPendingCancel(() => {
      if (!settled) {
        settled = true
        resolve()
      }
    })
    openDialog(
      opts.title ?? '提示',
      h('div', { class: 'form-stack' }, [
        h('p', { class: 'dialog-message dialog-message-pre' }, message),
        buttons([button(opts.confirmText ?? '知道了', finish, 'btn primary')]),
      ]),
    )
  })
}

export interface TextDialogOptions extends ConfirmOptions {
  /** 初始内容 */
  initial?: string
  /** 占位提示 */
  placeholder?: string
  /** 文本行数 */
  rows?: number
}

/** 多行文本输入弹窗（textarea）。确定返回 trim 后的文本，取消返回 null。 */
export function promptTextDialog(message: string, opts: TextDialogOptions = {}): Promise<string | null> {
  return new Promise((resolve) => {
    let settled = false
    let current = opts.initial ?? ''
    const finish = (v: string | null) => {
      if (settled) return
      settled = true
      resolve(v)
      closeDialog()
    }
    setPendingCancel(() => {
      if (!settled) {
        settled = true
        resolve(null)
      }
    })
    const title = opts.title ?? message
    openDialog(
      title,
      h('div', { class: 'form-stack' }, [
        message !== title ? h('p', { class: 'dialog-message' }, message) : null,
        h('textarea', {
          class: 'search',
          rows: opts.rows ?? 12,
          value: current,
          placeholder: opts.placeholder,
          'aria-label': message,
          onInput: (e: Event) => {
            current = (e.target as HTMLTextAreaElement).value
          },
          onVnodeMounted: (vnode: VNode) => {
            const el = vnode.el as HTMLTextAreaElement | null
            el?.focus()
          },
        }),
        buttons([
          button(opts.cancelText ?? '取消', () => finish(null)),
          button(opts.confirmText ?? '确定', () => finish(current), 'btn primary'),
        ]),
      ]),
    )
  })
}

/* ---------------------------------------------------------------------------
 * 通用表单弹窗，对应原项目各视图里「<form id="xxx-form">」的 openDialog 用法
 * （asset-form / story-import-form / story-template-form / project-form 等）。
 *
 * 原项目所有表单弹窗都是同一个骨架：
 *   <div class="form-field"><label>…</label><input|select|textarea></div>…
 *   <div class="dialog-footer"><button class="btn">取消</button><button class="btn primary">提交</button></div>
 * 这里把它参数化：提交返回整份字段值（required 校验失败时不出弹窗）。
 * ------------------------------------------------------------------------- */
export interface FormFieldSpec {
  name: string
  label: string
  type?: 'text' | 'textarea' | 'select' | 'number'
  value?: string | number
  placeholder?: string
  maxlength?: number
  required?: boolean
  /** select 可选项 [value, label] */
  options?: Array<[string, string]>
  min?: number
  max?: number
  step?: string
  disabled?: boolean
  rows?: number
}

export type FormValues = Record<string, string>

/** 表单弹窗：确定返回各字段值（未过 required 校验时阻止提交），取消/ESC 返回 null。 */
export function formDialog(
  title: string,
  fields: FormFieldSpec[],
  opts: ConfirmOptions & { intro?: string; submitText?: string } = {},
): Promise<Record<string, string> | null> {
  return new Promise((resolve) => {
    let settled = false
    const finish = (v: Record<string, string> | null) => {
      if (settled) return
      settled = true
      resolve(v)
      closeDialog()
    }
    setPendingCancel(() => {
      if (!settled) {
        settled = true
        resolve(null)
      }
    })

    let formEl: HTMLFormElement | null = null
    const submit = () => {
      if (!formEl) return
      if (!formEl.reportValidity()) return
      const values: Record<string, string> = {}
      for (const f of fields) {
        const el = formEl.elements.namedItem(f.name) as HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement | null
        values[f.name] = el ? el.value : ''
      }
      finish(values)
    }

    const control = (f: FormFieldSpec) => {
      if (f.type === 'textarea') {
        return h('textarea', {
          name: f.name,
          id: `ff-${f.name}`,
          placeholder: f.placeholder,
          maxlength: f.maxlength,
          required: f.required,
          disabled: f.disabled,
          rows: f.rows ?? 8,
        }, f.value ? String(f.value) : '')
      }
      if (f.type === 'select') {
        return h(
          'select',
          { name: f.name, id: `ff-${f.name}`, required: f.required, disabled: f.disabled },
          (f.options ?? []).map(([v, label]) =>
            h('option', { value: v, selected: String(f.value ?? '') === v }, label),
          ),
        )
      }
      return h('input', {
        name: f.name,
        id: `ff-${f.name}`,
        type: f.type === 'number' ? 'number' : 'text',
        value: f.value,
        placeholder: f.placeholder,
        maxlength: f.maxlength,
        required: f.required,
        disabled: f.disabled,
        min: f.min,
        max: f.max,
        step: f.step,
      })
    }

    openDialog(
      title,
      h('form', {
        class: 'dialog-form',
        onSubmit: (e: Event) => {
          e.preventDefault()
          submit()
        },
        onVnodeMounted: (vnode: VNode) => {
          formEl = vnode.el as HTMLFormElement
        },
      }, [
        opts.intro ? h('p', { class: 'dialog-message' }, opts.intro) : null,
        ...fields.map((f) =>
          h('div', { class: 'form-field' }, [h('label', { for: `ff-${f.name}` }, f.label), control(f)]),
        ),
        buttons([
          button(opts.cancelText ?? '取消', () => finish(null)),
          button(opts.submitText ?? opts.confirmText ?? '确定', submit, 'btn primary'),
        ]),
      ]),
    )
  })
}
