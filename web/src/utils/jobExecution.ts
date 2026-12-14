// 对应原项目 job-execution-core.js 的 executionLines()：
// 把后端派生的 execution 字段转成任务中心 / 项目横幅展示的中文行。
import { fmt } from './format'
import type { JobExecutionInfo } from '@/api/workspace'

function durationOf(n: number): string {
  n = Math.max(0, Math.floor(n))
  return n < 60 ? fmt('{0}秒', n) : fmt('{0}分{1}秒', Math.floor(n / 60), n % 60)
}

export interface ExecutionLineJob {
  status: string
  execution?: JobExecutionInfo | null
}

export function executionLines(job: ExecutionLineJob): string[] {
  const e = job.execution
  if (!e) return []
  if (e.kind === 'shots' || e.kind === 'shot-layout') {
    const lines = [
      fmt('文字分析 · 第 {0}/{1} 批 · 总用时 {2}', e.targetIndex + 1, e.targetTotal ?? 0, durationOf(e.totalElapsedSeconds)),
    ]
    if (job.status === 'running' || job.status === 'queued') {
      lines.push(
        fmt(
          '{0} · 本批已用 {1}',
          e.phase === 'saving' ? '校验并保存分镜' : '等待文字模型返回',
          durationOf(e.targetElapsedSeconds),
        ),
      )
    }
    return lines
  }
  const phaseNames: Record<string, string> = {
    preparing: '准备参考图片',
    provider: '等待图片服务返回',
    downloading: '下载生成结果',
    validating: '校验生成图片',
    saving: '保存生成结果',
  }
  const lines = [fmt('逐项执行 · 总用时 {0}', durationOf(e.totalElapsedSeconds))]
  if (job.status === 'failed') {
    lines.push(fmt('失败第 {0} 项：{1}', e.targetIndex + 1, e.targetName || ''))
  } else if (job.status === 'running' || job.status === 'queued') {
    lines.push(fmt('当前第 {0} 项：{1}', e.targetIndex + 1, e.targetName || ''))
    lines.push(fmt('{0} · 本项已用 {1}', phaseNames[e.phase] || e.phase, durationOf(e.targetElapsedSeconds)))
  }
  return lines
}
