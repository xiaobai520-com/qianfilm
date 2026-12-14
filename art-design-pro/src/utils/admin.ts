/** 后台通用格式化与小工具 */

/** 分 → ¥，后台所有金额字段都是分 */
export function money(fen: unknown): string {
  const n = Number(fen)
  if (!Number.isFinite(n)) return '¥0.00'
  return '¥' + (n / 100).toFixed(2)
}

/** 字节 → MB/GB */
export function bytes(value: unknown): string {
  const n = Number(value)
  if (!Number.isFinite(n) || n <= 0) return '0 MB'
  if (n >= 1024 * 1024 * 1024) return (n / 1024 / 1024 / 1024).toFixed(2) + ' GB'
  return (n / 1024 / 1024).toFixed(1) + ' MB'
}

/** 后端时间字段可能是 RFC3339 或 MySQL 时间串，非法值原样返回 */
export function time(value: unknown): string {
  const s = String(value ?? '').trim()
  if (!s) return '—'
  const d = new Date(s.includes('T') ? s : s.replace(' ', 'T'))
  if (Number.isNaN(d.getTime())) return s
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

/** 生成任务类型（与创作端 kindsMap 一致） */
export const KIND_LABELS: Record<string, string> = {
  'subtitle-align': '原声字幕识别',
  summary: '故事概要提炼',
  outline: '故事大纲',
  assets: '资产识别',
  shots: '镜头脚本',
  'shot-links': '分镜资产识别',
  'shot-layout': 'AI 编排分镜',
  rewrite: '文字改写',
  image: '资产图片',
  'shot-image': '镜头首帧',
  video: '视频生成',
  'speech': 'AI 配音生成',
  batch: '批量生成',
  render: '合成视频'
}

export const kindLabel = (kind: string) => KIND_LABELS[kind] || kind

/** 订单/退款/冻结/流水状态（与创作端 statusLabels 一致） */
export const STATUS_LABELS: Record<string, string> = {
  pending: '待支付',
  paid: '已支付',
  closed: '订单已关闭',
  partially_refunded: '部分退款',
  refunded: '已退款',
  requested: '待审核',
  approved: '已批准',
  processing: '处理中',
  review: '待核对',
  completed: '已完成',
  failed: '失败',
  rejected: '已拒绝',
  settled: '已结算',
  reserved: '已扣费',
  dispatched: '生成中',
  released: '已退回',
  purchase: '充值',
  grant: '奖励积分',
  consume: '消费',
  hold: '扣费',
  release: '退回',
  expire: '到期',
  refund_hold: '退款锁定',
  refund_release: '退款解锁',
  refund: '退款',
  issued: '已开票',
  red_issued: '已红冲',
  refund_review: '退款待红冲',
  paid_order: '好友付费奖励',
  usage: '消费积分返奖',
  direct: '直接邀请返佣',
  indirect: '二级邀请返佣',
  partner_bonus: '合伙人邀请奖励',
  new: '待处理',
  contacted: '已联系',
  queued: '排队中',
  running: '生成中',
  cancelled: '已取消'
}

export const statusLabel = (value: string) => STATUS_LABELS[value] || value

/** 状态 → Element Plus tag 类型 */
export function statusType(value: string): 'success' | 'warning' | 'danger' | 'info' {
  if (['paid', 'completed', 'settled', 'issued', 'approved', 'released'].includes(value)) return 'success'
  if (['pending', 'requested', 'review', 'processing', 'reserved', 'refund_review', 'new'].includes(value)) {
    return 'warning'
  }
  if (['failed', 'rejected', 'closed', 'refunded', 'red_issued'].includes(value)) return 'danger'
  return 'info'
}