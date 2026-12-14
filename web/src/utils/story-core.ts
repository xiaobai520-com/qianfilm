// 1:1 移植原项目 public/story-core.js（前端需要的纯函数子集）。
// 与后端 internal/story 保持一致：分章/模板/备份/套用。

export const BOOK_LIMIT = 1000000
export const CHAPTER_LIMIT = 500
export const CHAPTER_TEXT_LIMIT = 50000

export const TEMPLATE_FIELDS = ['主角', '场景', '冲突', '结局'] as const

export interface Chapter {
  id: string
  title: string
  text: string
}

export interface SplitResult {
  chapters: Chapter[]
  detected: boolean
  totalCharacters: number
}

export interface TemplateSettings {
  style: string
  ratio: string
  duration: number
  language: string
}

export interface Template {
  id: string
  name: string
  description: string
  prompt: string
  inputMode: string
  style: string
  ratio: string
  duration: number
  language: string
  defaults: Record<string, string>
  revision: number
  archived: boolean
  builtin?: boolean
  createdAt?: string
  updatedAt?: string
}

export interface BookBackup {
  format: 'tago-novel-book'
  version: 1
  title: string
  chapters: { title: string; text: string }[]
}

const fail = (message: string): never => {
  throw Object.assign(new Error(message), { status: 400 })
}

const stringVal = (value: unknown, label: string, max: number, required = true): string => {
  if (typeof value === 'string' && value.length <= max && (!required || value.trim())) return value.trim()
  return fail(`${label}无效或超过 ${max} 字`)
}

const pick = <T extends string>(v: T, values: T[], label: string): T => {
  if (values.includes(v)) return v
  return fail(`${label}无效`)
}

const intVal = (v: number, min: number, max: number, label: string): number => {
  if (Number.isInteger(v) && v >= min && v <= max) return v
  return fail(`${label}无效`)
}

const heading = (line: string): boolean =>
  /^(?:第[〇零一二三四五六七八九十百千万两\d０-９]+[章节回卷部篇]|(?:chapter|part|book)\s+[\dIVXLCDM]+(?:\s|[.:：-]|$)|(?:序章|楔子|前言|尾声|后记|终章)(?:\s|[：:、.．-]|$))/iu.test(line.trim()) &&
  line.trim().length <= 80

function chunks(text: string, max: number): string[] {
  const result: string[] = []
  let rest = text.trim()
  while (rest.length > max) {
    let cut = rest.lastIndexOf('\n', max)
    if (cut < max / 2) cut = max
    if (/[\uD800-\uDBFF]/.test(rest[cut - 1])) cut--
    result.push(rest.slice(0, cut).trim())
    rest = rest.slice(cut).trim()
  }
  if (rest) result.push(rest)
  return result
}

function normalizeText(value: string): string {
  return stringVal(value, '正文', BOOK_LIMIT)
    .replace(/^\uFEFF/, '')
    .replace(/\r\n?/g, '\n')
    .replace(/\u0000/g, '')
}

export function splitNovel(
  value: string,
  opts: { mode?: 'headings' | 'length'; targetLength?: number } = {},
): SplitResult {
  const text = normalizeText(value)
  const mode = pick(opts.mode ?? 'headings', ['headings', 'length'], '分章方式')
  const targetLength = intVal(opts.targetLength ?? 8000, 500, 30000, '目标章节字数')

  let sections: { title: string; text: string }[] = []
  if (mode === 'headings') {
    let title = '序言'
    let lines: string[] = []
    for (const line of text.split('\n')) {
      if (heading(line)) {
        const joined = lines.join('\n').trim()
        if (joined) sections.push({ title, text: joined })
        else if (title !== '序言') sections.push({ title, text: '' })
        title = line.trim()
        lines = []
      } else lines.push(line)
    }
    const joined = lines.join('\n').trim()
    if (joined || title !== '序言') sections.push({ title, text: joined })
  }
  const detected = mode === 'headings' && sections.some((s) => heading(s.title))
  if (!detected) sections = [{ title: '正文', text }]

  const chapters: Chapter[] = sections.flatMap((s) => {
    const pieces = s.text.length > (detected ? CHAPTER_TEXT_LIMIT : targetLength) ? chunks(s.text, targetLength) : [s.text]
    return pieces.map((content, j) => ({
      id: crypto.randomUUID(),
      title: (detected ? s.title + (pieces.length > 1 ? ` · ${j + 1}` : '') : `第 ${j + 1} 章`).slice(0, 80),
      text: content,
    }))
  })
  if (chapters.length > CHAPTER_LIMIT) fail(`分章超过 ${CHAPTER_LIMIT} 章，请增加目标字数或分卷导入`)
  return { chapters, detected, totalCharacters: chapters.reduce((n, c) => n + c.text.length, 0) }
}

export function bookBackup(book: { title: string; chapters: Chapter[] }): BookBackup {
  return {
    format: 'tago-novel-book',
    version: 1,
    title: book.title,
    chapters: book.chapters.map((c) => ({ title: c.title, text: c.text })),
  }
}

function templateSettings(b: Partial<TemplateSettings>): TemplateSettings {
  return {
    style: stringVal(b.style ?? '2D 简笔画', '画风', 100),
    ratio: pick(b.ratio ?? '16:9', ['16:9', '9:16', '1:1'] as const, '比例'),
    duration: intVal(b.duration ?? 60, 5, 600, '时长'),
    language: pick(b.language ?? '中文', ['自动', '中文', '英语', '日语', '韩语', '西班牙语'] as const, '语言'),
  }
}

export const BUILTIN_TEMPLATES: Template[] = (
  [
    ['warm', '温情治愈', '以一个日常行动完成情绪转变。', '温情短剧。主角：{{主角}}。场景：{{场景}}。困境：{{冲突}}。结局：{{结局}}。用具体行动表达情绪，克制对白，避免说教。'],
    ['mystery', '悬疑反转', '线索、误导与合理反转。', '悬疑短剧。主角：{{主角}}。场景：{{场景}}。谜题：{{冲突}}。真相：{{结局}}。提前埋下可回看的线索，反转须有因果依据。'],
    ['comedy', '轻喜剧', '建立期待，再用行动制造反差。', '轻喜剧。主角：{{主角}}。场景：{{场景}}。麻烦：{{冲突}}。收尾：{{结局}}。三段式升级，以人物行动制造反差，不依赖冒犯或刻板印象。'],
    ['science', '知识科普', '用问题、演示、结论解释概念。', '知识短片。讲述者：{{主角}}。演示环境：{{场景}}。要解释的问题：{{冲突}}。观众应记住：{{结局}}。区分事实、比喻和不确定结论，不编造数据来源。'],
    ['brand', '产品故事', '从使用场景展示具体价值。', '产品故事短片。使用者：{{主角}}。使用环境：{{场景}}。实际问题：{{冲突}}。体验结果：{{结局}}。用可观察的动作和前后变化讲述，不编造功效或客户评价。'],
    ['adapt', '小说改编', '保留人物与因果，转换为可拍摄场景。', '小说改编策划。核心人物：{{主角}}。主要场景：{{场景}}。主线冲突：{{冲突}}。本集结局：{{结局}}。将心理描述转成动作、画面和必要对白，保持原有人物关系。'],
  ] as const
).map(([id, name, description, prompt]) => {
  const s = templateSettings({})
  return {
    id: 'builtin-' + id,
    name,
    description,
    prompt,
    inputMode: 'idea',
    ...s,
    defaults: { 主角: '小林', 场景: '雨后的小院', 冲突: '一次计划外的小麻烦', 结局: '主角迈出一个具体的小步' },
    builtin: true,
    revision: 1,
    archived: false,
  } as Template
})

export function applyTemplate(
  template: Template,
  values: Record<string, string>,
): { title: string; prompt: string; inputMode: string; creationMode: string; episodeCount: number } & TemplateSettings {
  const prompt = template.prompt.replace(/\{\{([^{}]+)\}\}/g, (_, key: string) =>
    stringVal(values[key] ?? template.defaults?.[key] ?? '', key, 500, false),
  )
  if (prompt.length > 50000) fail('套用后文本超过 5 万字')
  const s = templateSettings(template)
  return { title: template.name, prompt, inputMode: template.inputMode, creationMode: 'whole', episodeCount: 1, ...s }
}
