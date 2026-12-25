import http from '@/api/http'
import type { CanvasRecycleKind, RecycleList } from '@/api/recycle'
import { enqueueJob } from '@/api/workspace'
import type { Project } from '@/types'

/** 画布批量执行计划（后端 canvas.Plan） */
export interface PlanTarget {
  kind: string
  nodeId: string
  label: string
  assetId?: string
  episodeId?: string
  shotId?: string
  referenceAssetIds?: string[]
}

export interface PlanSkip {
  nodeId: string
  label: string
  reason: string
}

export interface CanvasPlan {
  revision: number
  targets: PlanTarget[]
  skipped: PlanSkip[]
  units: number
  videoSeconds: number
  options: Record<string, unknown>
}

/** 保存画布（PATCH 项目的 canvas 字段，走 normalize 校验） */
export async function saveCanvas(projectId: string, revision: number, canvas: unknown) {
  const { data } = await http.patch<Project>(`/projects/${projectId}`, { revision, canvas })
  return data
}

export async function listCanvasHistory(projectId: string, offset: number, limit: number) {
  const { data } = await http.get<RecycleList<CanvasRecycleKind>>('/recycle', {
    params: { scope: 'canvas', projectId, offset, limit },
  })
  return data
}

export async function restoreCanvasMedia(projectId: string, itemId: string, revision: number) {
  const { data } = await http.post<{ project: Project; nodeId: string }>(
    `/recycle/${encodeURIComponent(itemId)}/restore`, { projectId, revision },
  )
  return data
}

/** 创建素材/镜头并加入画布 */
export async function addCanvasItem(
  projectId: string,
  body: Record<string, unknown>,
): Promise<{ project: Project; nodeId: string }> {
  const { data } = await http.post(`/projects/${projectId}/canvas-items`, body)
  return data
}

/** 视频节点拆轨：完整音轨可与无声视频一起返回。 */
export type CanvasAudioMode = 'separate' | 'vocal'

interface CanvasAudioResult {
  url: string
  label: string
  mode: CanvasAudioMode
  videoUrl?: string
  model?: string
}

export async function extractCanvasAudio(
  projectId: string,
  body: { url: string; mode: CanvasAudioMode },
  signal: AbortSignal,
): Promise<CanvasAudioResult> {
  const { data } = await http.post<CanvasAudioResult>(`/projects/${projectId}/audio-extract`, body, {
    signal,
    timeout: 280_000,
  })
  return data
}

/** 规划画布批量执行 */
export async function planCanvas(projectId: string, revision: number, options: Record<string, unknown>) {
  const { data } = await http.post<CanvasPlan>(`/projects/${projectId}/canvas-plan`, { revision, options })
  return data
}

/**
 * 画布节点 → 本集镜头。
 *
 * 画布节点的产出只写节点自己的 data，合成成片只读 `episodes[].shots[]`，
 * 这是两者之间唯一的搬运通道：不重跑模型、不计费，只把已生成的视频/图片
 * 与提示词固化成一个镜头。
 */
export async function canvasToShots(
  projectId: string,
  body: { revision: number; nodeIds: string[]; episodeId?: string },
): Promise<{ project: Project; added: number; skipped: number }> {
  const { data } = await http.post(`/projects/${projectId}/canvas-to-shots`, body)
  return data
}

// ---------- 2 代画布：节点运行 ----------

/**
 * 运行画布节点（kind = "canvas-node"）。
 *
 * 后端按画布依赖并发执行：互不依赖的文本、图片、视频节点同时开跑，
 * 下游节点等上游结果写回后再开始。结果写回每个节点自己的 data，不进项目资产/镜头。
 * `nodeIds` 为空表示整张画布；只传一个 id 表示「只跑这一格」——
 * 此时**不会**连带重跑上游（server 侧 includeUpstream 默认为 false），
 * 上游素材直接用它当前已有的产出。
 */
export async function runCanvasNodes(
  projectId: string,
  body: {
    revision: number
    nodeIds?: string[]
    /** 显式要求把上游一起重跑（整图执行时用） */
    includeUpstream?: boolean
    recognizeTimelineSubtitles?: boolean
    quoteHash?: string
    idempotencyKey?: string
  },
) {
  const { revision, nodeIds, includeUpstream, quoteHash, idempotencyKey } = body
  const input: Record<string, unknown> = { revision }
  if (nodeIds && nodeIds.length > 0) input.canvasNodeIds = nodeIds
  if (typeof includeUpstream === 'boolean') input.includeUpstream = includeUpstream
  if (body.recognizeTimelineSubtitles) input.recognizeTimelineSubtitles = true
  return enqueueJob(projectId, {
    kind: 'canvas-node',
    input,
    ...(quoteHash ? { quoteHash } : {}),
    idempotencyKey: idempotencyKey || `${projectId}:canvas-node:${Date.now()}`,
  })
}

/** 运行单个节点（语义糖，便于画布上每个节点的按钮直接调用）。 */
export function runCanvasNode(projectId: string, revision: number, nodeId: string, extra: {
  includeUpstream?: boolean
  quoteHash?: string
} = {}) {
  return runCanvasNodes(projectId, { revision, nodeIds: [nodeId], ...extra })
}
