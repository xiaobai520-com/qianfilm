/**
 * 「确认生成费用」弹窗，逐字对应原项目 billing-ui.js 的 billingTools.confirmQuote(q)。
 *
 * 原流程（app.js:184）：入队前先 POST /billing/quote，
 * 通常仅付费任务需要确认；高清和多角度等单张编辑也会显示免费报价。
 * 用户确认后把 quote.hash 作为 quoteHash 一起入队。
 *
 * v42 起两处口径变了（用户原话：「显示扣除积分不要显示单条单条的，显示总的扣积分」）：
 *  1. 不再有预留/冻结环节，而是当场扣除，文案统一说「扣除」；
 *  2. 弹窗只报**一个总数**，明细按类型汇总（文本 3 项 · 60 积分），
 *     不再一条一行地列「第 1 段 — 20 积分 / 第 2 段 — 20 积分」。
 */
import { h } from 'vue'
import { openDialogAsync } from './dialog'
import { t } from '@/i18n'
import type { QuoteResult } from '@/api/billing'

const KIND_LABEL: Record<string, string> = {
  text: '文本',
  image: '图片',
  video: '视频',
  speech: '配音',
  'voice-design': '音色设计',
  'canvas-node': '画布节点',
  'canvas-structure': 'AI 搭画布',
  'canvas-prompt-optimize': '提示词优化',
  'canvas-subtitle-translate': '字幕翻译',
  outline: '大纲',
  storyboard: '分镜',
  render: '合成',
}

/** 把逐条报价汇总成「类型 × 次数 → 合计积分」，顺序按首次出现。 */
function summarize(items: QuoteResult['items']) {
  const rows: Array<{ label: string; count: number; credits: number; token: boolean }> = []
  for (const item of items || []) {
    const label = t(item.featureLabel || KIND_LABEL[item.kind || ''] || item.kind || '生成')
    const hit = rows.find((r) => r.label === label)
    if (hit) {
      hit.count += 1
      hit.credits += item.credits || 0
      hit.token = hit.token || !!item.tokenPricing
    } else {
      rows.push({
        label,
        count: 1,
        credits: item.credits || 0,
        token: !!item.tokenPricing,
      })
    }
  }
  return rows
}

/** 返回 true 表示确认生成，false/null 表示取消 */
export function confirmQuote(quote: QuoteResult, canvasPlan = false): Promise<boolean | null> {
  const total = quote.total || 0
  const available = quote.wallet?.available ?? 0
  const rows = summarize(quote.items)
  const tokenBilled = rows.some((r) => r.token)

  return openDialogAsync<boolean>(t(canvasPlan ? '画布已搭好，是否一键生成？' : '确认生成费用'), (finish) =>
    h('div', [
      h('p', { class: 'quote-total' }, t(quote.walletSource === 'bonnie' ? '本次共扣除 {0} Bonnie 积分' : '本次共扣除 {0} 积分', total)),
      quote.wallet ? h('p', t('扣除后可用 {0} 积分', Math.max(0, available - total))) : null,
      quote.resume
        ? h('p', { class: 'section-note' }, t('恢复已有任务，已扣除的费用不会重复扣取。'))
        : null,
      ...rows.map((r) =>
        h(
          'p',
          { class: 'quote-line' },
          `${r.label} × ${r.count} — ${r.credits} ${t('积分')}${
            r.token ? ` · ${t('按实际 token 结算，多扣部分会退回')}` : ''
          }`,
        ),
      ),
      total > 0 ? h(
        'p',
        { class: 'section-note' },
        quote.walletSource === 'bonnie'
          ? t('计费结果写回后结算，失败和未完成的部分退回 Bonnie 钱包。')
          : tokenBilled
          ? t('任务失败全额退回积分；中途取消按已用 token 结算，剩余部分退回。')
          : t('任务失败全额退回积分；中途取消时未开始的部分退回。'),
      ) : null,
      h('div', { class: 'actions' }, [
        h(
          'button',
          { id: 'billing-confirm-quote', class: 'btn primary', type: 'button', onClick: () => finish(true) },
          t(canvasPlan ? '一键生成' : '确认并开始'),
        ),
        h(
          'button',
          { type: 'button', class: 'btn', 'data-action': 'close-dialog', onClick: () => finish(null) },
          t(canvasPlan ? '仅保留画布' : '取消'),
        ),
      ]),
    ]),
  )
}
