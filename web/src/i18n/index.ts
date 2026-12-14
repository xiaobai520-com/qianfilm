// 界面语言 i18n：中文为 key，英文查表（对齐原版 i18n/index.js）。
// 中文文案直接写 key 本身，切换英文时用 en.json 的映射替换。
import { ref } from 'vue'
import en from './en.json'

export const languages: Array<[string, string]> = [
  ['zh-CN', '简体中文'],
  ['en', 'English'],
]

const preferenceKey = 'qianfilm-ui-locale'
const current = ref<'zh-CN' | 'en'>('zh-CN')

try {
  const saved = localStorage.getItem(preferenceKey)
  if (languages.some(([code]) => code === saved)) current.value = saved as 'zh-CN' | 'en'
} catch {
  /* ignore */
}

// locale 只读暴露，语言切换用 setLocale。
export function locale(): 'zh-CN' | 'en' {
  return current.value
}

export function translate(key: string, args: unknown[] = [], language = current.value): string {
  const k = String(key ?? '')
  const template = language === 'en' ? ((en as Record<string, string>)[k] ?? k) : k
  return template.replace(/\{(\d+)\}/g, (all, index) =>
    Number(index) < args.length ? String(args[Number(index)] ?? '') : all,
  )
}

// t 内部读取 current.value，Vue 模板里直接调用可追踪语言切换。
export function t(key: string, ...args: unknown[]): string {
  return translate(key, args)
}

let saveHandler: ((lang: string) => void | Promise<void>) | null = null
export function bindLocaleSave(save: (lang: string) => void | Promise<void>): void {
  saveHandler = save
}

export async function setLocale(value: string, { persist = true }: { persist?: boolean } = {}): Promise<void> {
  if (!languages.some(([code]) => code === value)) return
  current.value = value as 'zh-CN' | 'en'
  if (persist) {
    try {
      localStorage.setItem(preferenceKey, value)
    } catch {
      /* ignore */
    }
  }
  document.documentElement.lang = value
  if (saveHandler) {
    try {
      await saveHandler(value)
    } catch {
      /* 后端保存失败不阻断本地切换 */
    }
  }
}

export function formatMoney(fen: number): string {
  return new Intl.NumberFormat(current.value, { style: 'currency', currency: 'CNY' }).format(fen / 100)
}

export function formatNumber(value: number): string {
  return new Intl.NumberFormat(current.value).format(value)
}

export function formatDate(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '—'
  return new Intl.DateTimeFormat(current.value, { dateStyle: 'medium', timeStyle: 'short' }).format(date)
}
