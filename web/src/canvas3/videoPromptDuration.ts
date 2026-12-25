const durationToken = /([0-9]+(?:\.[0-9]+)?|[零〇一二两三四五六七八九十百千半]+)[\s-]*(分钟|秒钟?|minutes?\b|mins?\b|seconds?\b|secs?\b|[ms]\b)/giu
const totalBefore = /(?:总时长|时长|全片|整段|总共|共计|(?:视频|短片|成片|片长)(?:总长|长度|长)?|(?:video\s+)?duration|total(?:\s+length)?)\s*[:：=]?\s*(?:为|是|设为|约(?:为)?|大约|about|approximately)?\s*$/iu
const videoAfter = /^\s*(?:左右\s*)?(?:的\s*)?(?:视频|短片|成片|(?:long\s+)?(?:video|clip)\b)/iu
const localBefore = /(?:第|前|后|最后|开头|开场|结尾|停留|持续|保持|等待|倒计时|延迟|静止|定格|每隔|at|after|before|hold for)\s*$/iu
const localAfter = /^\s*(?:后|之后|前|以内(?:出现|开始)|处|时[，,]|开始|结束|切换|切到|出现|after\b|later\b)/iu
const rangeBefore = /[0-9零〇一二两三四五六七八九十百千]\s*(?:秒钟?|分钟|s|sec(?:onds?)?)?\s*[-–—~～到至]\s*$/iu
const rangeAfter = /^\s*[-–—~～到至]\s*[0-9零〇一二两三四五六七八九十百千]/u

function numericAmount(text: string) {
  if (/^\d/.test(text)) return Number(text)
  if (text === '半') return .5
  let digit = 0
  let total = 0
  for (const char of text.replaceAll('两', '二').replaceAll('〇', '零')) {
    const value = '零一二三四五六七八九'.indexOf(char)
    if (value >= 0) digit = digit * 10 + value
    else if (char === '十' || char === '百' || char === '千') {
      total += (digit || 1) * (char === '十' ? 10 : char === '百' ? 100 : 1000)
      digit = 0
    } else return 0
  }
  return total + digit
}

/** Prefer explicit total length; a lone duration is usable unless it is a time cue. */
export function videoPromptDuration(prompt: string): number | undefined {
  const text = prompt.replace(/[０-９．]/g, (char) => String.fromCharCode(char.charCodeAt(0) - 0xfee0))
  let explicit: number | undefined
  const plain: number[] = []
  for (const match of text.matchAll(durationToken)) {
    const [token, amount, unit] = match
    if (!amount || !unit) continue
    const before = text.slice(Math.max(0, match.index - 80), match.index)
    const after = text.slice(match.index + token.length, match.index + token.length + 80)
    if (/[\d.\p{Script=Latin}_]$/u.test(before) || rangeBefore.test(before) || rangeAfter.test(after)) continue
    const seconds = numericAmount(amount) * (/^m|^分/i.test(unit) ? 60 : 1)
    if (!Number.isFinite(seconds) || seconds <= 0 || seconds > 86400) continue
    if (totalBefore.test(before) || videoAfter.test(after)) explicit = seconds
    else if (!localBefore.test(before) && !localAfter.test(after)) plain.push(seconds)
  }
  return explicit ?? (plain.length === 1 ? plain[0] : undefined)
}
