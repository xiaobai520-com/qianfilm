export type SearchablePrompt = { key: string; episode: string; location: string; text: string }

export function previewPromptMatches(prompts: SearchablePrompt[], find: string, limit: number) {
  const rows: Array<Omit<SearchablePrompt, 'text'> & {
    offset: number; line: number; column: number; before: string; match: string; after: string
  }> = []
  let matches = 0
  let matchedPrompts = 0
  if (!find.trim()) return { rows, matches, matchedPrompts }

  for (const { key, episode, location, text } of prompts) {
    let offset = text.indexOf(find)
    if (offset < 0) continue
    matchedPrompts++
    let line = 1
    let lineStart = 0
    let newline = text.indexOf('\n')
    while (offset >= 0) {
      matches++
      const end = offset + find.length
      if (rows.length < limit) {
        while (newline >= 0 && newline < offset) {
          line++
          lineStart = newline + 1
          newline = text.indexOf('\n', lineStart)
        }
        const beforeStart = Math.max(0, offset - 28)
        const afterEnd = Math.min(text.length, end + 36)
        rows.push({
          key, episode, location, offset, line, column: Array.from(text.slice(lineStart, offset)).length + 1,
          before: (beforeStart ? '…' : '') + text.slice(beforeStart, offset),
          match: find.length > 160 ? find.slice(0, 160) + '…' : find,
          after: text.slice(end, afterEnd) + (afterEnd < text.length ? '…' : ''),
        })
      }
      // 与后端 strings.Count / ReplaceAll 一样，只统计不重叠的逐字匹配。
      offset = text.indexOf(find, end)
    }
  }
  return { rows, matches, matchedPrompts }
}
