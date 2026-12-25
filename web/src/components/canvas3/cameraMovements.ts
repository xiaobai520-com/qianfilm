/**
 * 画布运镜快照及用户收藏。广场模板由运营后台维护。
 */

export interface CameraMovementPreset {
  id: string
  name: string
  image: string
  prompt: string
  official: boolean
  createdAt?: number
}

const FAVORITES_KEY = 'qianfilm.camera-movements.favorites.v1'
const CUSTOM_KEY = 'qianfilm.camera-movements.custom.v1'

function readStorage<T>(key: string): T | null {
  try {
    const raw = localStorage.getItem(key)
    return raw ? (JSON.parse(raw) as T) : null
  } catch {
    return null
  }
}

function writeStorage(key: string, value: unknown) {
  try {
    localStorage.setItem(key, JSON.stringify(value))
  } catch {
    /* 本地存储满了不影响本次使用 */
  }
}

export function readMovementFavorites(): string[] {
  const list = readStorage<string[]>(FAVORITES_KEY)
  return Array.isArray(list) ? list.filter((item): item is string => typeof item === 'string') : []
}

export function writeMovementFavorites(ids: string[]) {
  writeStorage(FAVORITES_KEY, ids)
}

export function readCustomMovements(): CameraMovementPreset[] {
  const list = readStorage<CameraMovementPreset[]>(CUSTOM_KEY)
  return Array.isArray(list) ? list.filter((item) => item && item.name && item.prompt) : []
}

export function writeCustomMovements(items: CameraMovementPreset[]) {
  writeStorage(CUSTOM_KEY, items)
}

/** 追加到提示词里的完整一句。 */
export function formatMovementPrompt(movement: Pick<CameraMovementPreset, 'name' | 'prompt'>) {
  return `运镜：${movement.name}。${movement.prompt}`
}
