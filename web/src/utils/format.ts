// 对应原项目 app.js / i18n 中的展示辅助函数。
// 这里的表格与字符串必须与原项目逐字一致，否则界面文案就"不像"了。

/** 原项目 icon-paths.ts 已单独维护；这里只放纯文本映射 */

export const kinds: Record<string, string> = {
  character: '角色',
  scene: '场景',
  prop: '道具',
  voice: '音色',
}

/**
 * 可以**新建 / 筛选**的资产类型：不含音色。
 *
 * 【2026-11-20 用户要求「清除吧」】自定义音色整条链路已经关掉
 * （见 config/studio.ts::voiceDesignEnabled），音色资产不再有意义：
 * 没有配音合成，建出来的音色也不会被任何地方使用。
 *
 * 但 `kinds` 那张表必须保留 voice —— AssetCard 的徽标、老数据的类型名
 * 都靠它，删了会让历史音色卡显示成空白徽标。所以「能显示」和「能新建」
 * 分成两张表：展示走 kinds，入口走 assetKinds。
 *
 * 【注意】资产列表的**筛选 tab** 也不能用这张表过滤历史音色：
 * 老资产库里可能还躺着 voice 类型，去掉 tab 后那些条目会从任何 tab 都
 * 看不到（分组按 kinds 生成，tab 只到 assetKinds）—— 那等于静默藏了数据，
 * 用户搜也搜不到。所以 AssetsView 的 tab / 分组仍走 kinds，只把
 * 「新建」按钮和新建弹窗的类型下拉换成 assetKinds。
 */
export const assetKinds: Record<string, string> = {
  character: '角色',
  scene: '场景',
  prop: '道具',
}

export const kindIcon: Record<string, string> = {
  character: 'user',
  scene: 'scene',
  prop: 'prop',
  voice: 'voice',
}

/** app.js:244 projectCard 里的映射 */
export const inputModeNames: Record<string, string> = {
  idea: '故事想法创作',
  novel: '小说改编',
  adapt: '剧本改编',
  script: '原版剧本',
}

export const creationModeNames: Record<string, string> = {
  whole: '整剧模式',
  episodic: '逐集模式',
  canvas: '画布模式',
}

/** app.js:251 inputModes 表，首页下拉菜单直接用它 */
export const inputModes: [string, string, string][] = [
  ['idea', '故事想法创作', '创作智能体根据用户的故事想法进行故事和剧本创作'],
  ['novel', '小说改编', '剧本智能体对上传的小说进行剧本改编创作'],
  ['adapt', '剧本改编', '剧本智能体对上传的剧本进行改编优化'],
  ['script', '原版剧本', '遵循原剧本内容进行短剧创作，不做剧本改编和优化'],
]

/** app.js:257 durations 表 */
export const durations: [number, string][] = [
  [30, '1分钟内'],
  [90, '1-2分钟'],
  [150, '2-3分钟'],
  [240, '3-5分钟'],
  [450, '5-10分钟'],
]

export function durationLabel(value: number): string {
  return durations.find(([n]) => n === value)?.[1] || `${value}秒`
}

export const stageNames = ['故事大纲', '剧本', '角色、场景与道具', '镜头视频', '字幕与高清']

/** app.js:97 jobNames：任务中心 / 项目横幅的任务名映射，文案逐字一致 */
export const jobNames: Record<string, string> = {
  speech: 'AI 配音生成',
  'voice-design': 'AI 生成角色音色',
  rewrite: 'AI 剧本建议',
  'canvas-structure': 'AI 搭画布',
  'canvas-text-stream': '画布 AI 对话',
  'bonnie-audio': 'Bonnie 生成音频',
  'canvas-prompt-optimize': '提示词优化',
  'director-image-analysis': '3D 导演台 AI 识图',
  'canvas-subtitle-translate': '剪辑字幕翻译',
  'subtitle-align': '识别人声字幕',
  summary: '提炼故事概要',
  outline: '生成故事大纲',
  assets: '识别本集资产',
  shots: '生成镜头脚本',
  'shot-links': '识别分镜资产',
  'shot-layout': 'AI 编排分镜',
  image: '生成资产图片',
  'shot-image': '生成分镜图片',
  batch: '批量生成',
  render: '合成视频',
  'segment-enhance': '分段高清化',
  'episode-merge': '合并视频',
  video: 'AI 视频生成',
  'next-episode': 'AI 续写下一集',
}

/** app.js:113 statusNames */
export const statusNames: Record<string, string> = {
  queued: '排队中',
  running: '执行中',
  completed: '已完成',
  failed: '失败',
  cancelled: '已取消',
}

/** 对白语言（创作表单用）。注意与 uiLanguages（界面语言）不是一回事。 */
export const languages = ['自动', '中文', '英语', '日语', '韩语', '西班牙语']
export const ratios = ['16:9', '9:16', '1:1']

/** 对应原项目 i18n/index.js 的 languages：顶部导航的「界面语言」下拉 */
export const uiLanguages = [
  ['zh-CN', '简体中文'],
  ['en', 'English'],
] as const

/**
 * 对应 i18n/dateHtml，但只返回文本（原版把它包在 `<time data-q-date>` 里，
 * 标签由使用方写，避免这里拼 HTML）。
 *
 * 原版用 `Intl.DateTimeFormat(locale, {dateStyle:'medium', timeStyle:'short'})`，
 * 中文下输出「2026年11月6日 14:33」——不是 ISO 风格。
 * 这里必须保持一致，否则项目卡片、任务列表的文案宽度会整体偏窄。
 */
export function dateHtml(value?: string | Date | null): string {
  if (!value) return ''
  const d = value instanceof Date ? value : new Date(value)
  if (Number.isNaN(d.getTime())) return ''
  return new Intl.DateTimeFormat('zh-CN', { dateStyle: 'medium', timeStyle: 'short' }).format(d)
}

/** 对应原项目 i18n 的 {0}/{1} 占位替换，保持和原模板同一套写法 */
export function fmt(template: string, ...args: (string | number)[]): string {
  return template.replace(/\{(\d+)\}/g, (_, i) => String(args[Number(i)] ?? ''))
}

/**
 * 对应原项目 editor-core.js:14 的 timestamp(seconds, srt)。
 * 输出 "HH:MM:SS.mmm"（srt=true 时毫秒分隔符用逗号），镜头卡片和字幕都用它。
 */
export function timestamp(seconds: number, srt = false): string {
  const ms = Math.max(0, Math.round(seconds * 1000))
  const time = [Math.floor(ms / 3600000), Math.floor(ms / 60000) % 60, Math.floor(ms / 1000) % 60]
    .map((n) => String(n).padStart(2, '0'))
    .join(':')
  return time + (srt ? ',' : '.') + String(ms % 1000).padStart(3, '0')
}
