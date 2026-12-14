/**
 * Zustand 兼容层（Vue 版）。
 *
 * React 导演台的 store 逻辑与框架无关，原文件几乎可以原样复用；这里只把
 * `create()` 换成 Vue 的 reactive 实现，保留 `getState / setState / subscribe`
 * 以及 `useDirectorStore(selector)` 的调用形态。
 *
 * 组件里不要直接把 selector 结果当响应式值用：Vue 组件应写
 * `const viewMode = computed(() => useDirectorStore((s) => s.viewMode))`。
 * 在 computed 里读取 reactive state 会自动收集依赖。
 */
import { reactive, toRaw } from 'vue'

type SetState<T> = (
  partial: Partial<T> | ((state: T) => Partial<T> | T | null | undefined),
  replace?: boolean,
) => void

type GetState<T> = () => T
type Listener<T> = (state: T, previous: T) => void

export interface StoreApi<T> {
  getState: GetState<T>
  setState: SetState<T>
  subscribe: (listener: Listener<T>) => () => void
  getInitialState: () => T
}

export type UseStore<T> = {
  (): T
  <U>(selector: (state: T) => U): U
} & StoreApi<T>

function shallowCopy<T extends object>(value: T): T {
  return { ...toRaw(value) } as T
}

export function create<T extends object>(
  initializer: (set: SetState<T>, get: GetState<T>, api: StoreApi<T>) => T,
): UseStore<T> {
  const state = reactive({}) as T
  const listeners = new Set<Listener<T>>()
  let initialState: T | null = null

  const getState: GetState<T> = () => state

  const setState: SetState<T> = (partial, replace) => {
    const previous = shallowCopy(state)
    const next = typeof partial === 'function' ? partial(state) : partial
    if (!next) return

    if (replace) {
      for (const key of Object.keys(state)) {
        delete (state as Record<string, unknown>)[key]
      }
    }

    Object.assign(state, next)
    listeners.forEach((listener) => listener(state, previous))
  }

  const api: StoreApi<T> = {
    getState,
    setState,
    subscribe: (listener) => {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    },
    getInitialState: () => initialState ?? state,
  }

  Object.assign(state, initializer(setState, getState, api))
  initialState = shallowCopy(state)

  const useStore = ((selector?: (value: T) => unknown) =>
    selector ? selector(state) : state) as UseStore<T>

  Object.assign(useStore, api)
  return useStore
}