import type { Asset, SceneCellSelection, ShotSceneCell } from '@/types'
import { mediaFallback, mediaUrl } from './media'

export const SCENE_VIEW_LAYOUTS: Record<SceneCellSelection['count'], { cols: number; rows: number; labels: string[] }> = {
  3: { cols: 3, rows: 1, labels: ['左侧', '正前方', '右侧'] },
  6: { cols: 3, rows: 2, labels: ['左前', '正前', '右前', '左后', '正后', '右后'] },
  9: { cols: 3, rows: 3, labels: ['左后', '正后', '右后', '左侧', '俯视', '右侧', '左前', '正前', '右前'] },
  12: {
    cols: 4, rows: 3,
    labels: ['左前平视', '正前平视', '右前平视', '正右平视', '右后平视', '正后平视', '左后平视', '正左平视',
      '正上方俯视', '左前高位俯视', '右后高位俯视', '正前低位仰视'],
  },
}

/** Ignore legacy crops of a main scene image unless that image is a saved grid. */
export function savedSceneCell(cell: ShotSceneCell | undefined, scene: Asset | undefined): ShotSceneCell | undefined {
  if (!cell?.gridUrl || !scene?.image) return cell
  const key = (url?: string) => mediaUrl(mediaFallback(url))
  const source = key(cell.gridUrl)
  if (source !== key(scene.image)) return cell

  const view = scene.sceneViews?.[String(cell.count)]
  const grid = typeof view === 'string' ? view : view?.url
  return source === key(grid) ? cell : undefined
}

/** Match the server crop's integer bounds, including grids with uneven pixel widths. */
export function sceneCellBackground(
  url: string,
  count: SceneCellSelection['count'],
  index: number,
  size?: { width: number; height: number },
) {
  const { cols, rows } = SCENE_VIEW_LAYOUTS[count]
  const { width, height } = size ?? { width: cols * 160, height: rows * 90 }
  const col = index % cols
  const row = Math.floor(index / cols)
  const x = Math.floor(col * width / cols)
  const y = Math.floor(row * height / rows)
  const cellWidth = Math.max(1, Math.floor((col + 1) * width / cols) - x)
  const cellHeight = Math.max(1, Math.floor((row + 1) * height / rows) - y)
  return {
    backgroundImage: `url("${url.replaceAll('"', '%22')}")`,
    backgroundSize: `${100 * width / cellWidth}% ${100 * height / cellHeight}%`,
    backgroundPosition: `${width > cellWidth ? 100 * x / (width - cellWidth) : 0}% ${height > cellHeight ? 100 * y / (height - cellHeight) : 0}%`,
    aspectRatio: String(cellWidth / cellHeight),
  }
}
