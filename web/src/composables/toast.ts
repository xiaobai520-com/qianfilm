import { reactive } from 'vue'

/** 对应原项目 toast(message, error)，用 #toast 容器渲染 */
export interface ToastItem {
  id: number
  message: string
  error: boolean
}

let seed = 0
export const toasts = reactive<ToastItem[]>([])

export function toast(message: string, error = false) {
  const id = ++seed
  toasts.push({ id, message, error })
  setTimeout(() => {
    const i = toasts.findIndex((t) => t.id === id)
    if (i >= 0) toasts.splice(i, 1)
  }, 5000)
}
