/**
 * 画布视频节点的「运镜广场」预设。
 *
 * 名称和缩略图对齐参考工作台；prompt 是实际追加到提示词里的镜头运动描述。
 */

export interface CameraMovementPreset {
  id: string
  name: string
  image: string
  prompt: string
  official: boolean
  createdAt?: number
}

const IMAGE_BASE = 'https://libtv-res.liblib.art/tool/movement/'

function movement(
  index: number,
  id: string,
  name: string,
  prompt: string,
): CameraMovementPreset {
  return {
    id,
    name,
    image: `${IMAGE_BASE}${index}.webp`,
    prompt,
    official: true,
  }
}

export const CAMERA_MOVEMENTS: CameraMovementPreset[] = [
  movement(1, 'fixed', '固定镜头', '机位保持不动，画面稳定，不进行推拉摇移。'),
  movement(2, 'follow', '跟随拍摄', '镜头跟随主体移动，保持主体在画面中的位置和大小。'),
  movement(3, 'orbit-rise', '盘旋抬升', '镜头围绕主体盘旋，同时逐渐抬升高度。'),
  movement(4, 'orbit-drop', '盘旋下降', '镜头围绕主体盘旋，同时逐渐下降高度。'),
  movement(5, 'tilt-up', '镜头上摇', '镜头向上摇起，从下往上展示场景和主体。'),
  movement(6, 'tilt-down', '镜头下摇', '镜头向下摇落，从上往下展示场景。'),
  movement(7, 'pan-left', '镜头左摇', '镜头向左水平摇摄，画面内容向右移动。'),
  movement(8, 'pan-right', '镜头右摇', '镜头向右水平摇摄，画面内容向左移动。'),
  movement(9, 'pedestal-up', '镜头上升', '机位垂直上升，镜头保持朝向。'),
  movement(10, 'pedestal-down', '镜头下降', '机位垂直下降，镜头保持朝向。'),
  movement(11, 'truck-left', '镜头左移', '机位向左平移，镜头保持朝向。'),
  movement(12, 'truck-right', '镜头右移', '机位向右平移，镜头保持朝向。'),
  movement(13, 'dolly-in', '镜头前推', '镜头向前推进，逐渐靠近主体，空间压缩。'),
  movement(14, 'dolly-out', '镜头后移', '镜头向后拉远，逐渐远离主体，空间展开。'),
  movement(15, 'zoom-in', '变焦推进', '镜头变焦推进，画面逐渐放大，背景压缩。'),
  movement(16, 'zoom-out', '变焦拉远', '镜头变焦拉远，画面逐渐缩小，背景展开。'),
  movement(17, 'dolly-zoom', '柯克变焦', '推拉与变焦同时反向进行，主体大小不变，背景产生压缩或拉伸。'),
  movement(18, 'orbit', '环绕拍摄', '镜头围绕主体做完整的环绕拍摄，主体保持在画面中心。'),
  movement(19, 'roll', '滚筒旋转', '镜头做滚筒旋转，画面围绕光轴滚动。'),
  movement(20, 'first-person', '第一视角', '第一人称视角，镜头模拟角色眼睛观察场景。'),
  movement(21, 'drone', '无人机', '无人机视角，镜头在空中移动并俯拍主体。'),
  movement(22, 'aerial', '高空航拍', '高空航拍视角，大范围俯瞰场景并缓慢移动。'),
  movement(23, 'handheld', '手持拍摄', '手持拍摄，画面有轻微自然的晃动和呼吸感，真实纪实风格。'),
]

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