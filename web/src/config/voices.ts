import { speechVoiceLabels } from './studio'

/**
 * 配音音色清单（MiniMax 系统音色）。
 *
 * 为什么要有这张表：
 *   后端 /config 的 speechVoices 只回 voice_id 字符串（如 female-yujie），
 *   原版 dubbing-ui.js / asset-ui.js 各自内嵌了一份「id → 中文名」的小映射，
 *   只覆盖 3 个默认音色。一声色一旦在后台（模型与密钥 → 音色）加多了，
 *   下拉框就会直接显示裸 id，运营根本不知道是男声还是女声。
 *
 * 所以这里收成唯一一份：
 *   - dubDialogs.ts（配音工作台四个弹窗）用它渲染 <option>
 *   - AssetManagerDialog.vue（资产弹窗「角色声音」）用它渲染 <option>
 *   - 后台音色输入框的「快速添加」候选也用它
 *
 * 未命中的 id 一律回落显示 id 本身（运营自己填了自定义/克隆音色也不会白屏）。
 *
 * 清单来源：MiniMax 开放平台「系统音色列表」中文（普通话）段落。
 *
 * 2026-11-19 起收入了「Chinese (Mandarin)_Warm_Girl」这类带空格与括号的 id：
 * 这条 TTS 通道只支持系统音色（没有 voice_design / voice_clone 接口），
 * AI 按人物资料选角只能从这批里挑，靠 pitch（半音）与语速塑形。
 * 后端 provider/voicecatalog.go 是同一份清单的权威版本（含性别/年龄/音色描述），
 * 改动时两边要一起改，否则下拉框会显示裸 id。
 */

/** 音色中文名（值同时也是 i18n 的 key，英文界面靠 en.json 翻译）。 */
export const VOICE_NAMES: Record<string, string> = {
  // —— 男声 ——
  'male-qn-qingse': '青年男声',
  'male-qn-jingying': '沉稳男声',
  'male-qn-badao': '霸道青年',
  'male-qn-daxuesheng': '青年大学生',
  junlang_nanyou: '俊朗男友',
  chunzhen_xuedi: '纯真学弟',
  lengdan_xiongzhang: '冷淡学长',
  badao_shaoye: '霸道少爷',
  // —— 女声 ——
  'female-yujie': '成熟女声',
  'female-shaonv': '少女音色',
  'female-chengshu': '成熟女性',
  'female-tianmei': '甜美女性',
  qiaopi_mengmei: '俏皮萌妹',
  wumei_yujie: '妩媚御姐',
  tianxin_xiaoling: '甜心小玲',
  diadia_xuemei: '嗲嗲学妹',
  // —— 男声（MiniMax 新版系统音色，AI 选角主要用这批） ——
  'Chinese (Mandarin)_Gentleman': '绅士',
  'Chinese (Mandarin)_Gentle_Youth': '温润青年',
  'Chinese (Mandarin)_Unrestrained_Young_Man': '不羁青年',
  'Chinese (Mandarin)_Southern_Young_Man': '南方青年',
  'Chinese (Mandarin)_Male_Announcer': '男播音',
  'Chinese (Mandarin)_News_Anchor': '新闻主播',
  'Chinese (Mandarin)_Reliable_Executive': '稳重高管',
  'Chinese (Mandarin)_Stubborn_Friend': '倔强兄弟',
  'Chinese (Mandarin)_Sincere_Adult': '朴实成年',
  'Chinese (Mandarin)_Humorous_Elder': '幽默长辈',
  // —— 女声（同上） ——
  'Chinese (Mandarin)_Warm_Girl': '温柔女孩',
  'Chinese (Mandarin)_Sweet_Lady': '甜美女士',
  'Chinese (Mandarin)_Soft_Girl': '轻柔女孩',
  'Chinese (Mandarin)_Mature_Woman': '成熟女士',
  'Chinese (Mandarin)_Wise_Women': '知性女性',
  'Chinese (Mandarin)_IntellectualGirl': '文艺少女',
  'Chinese (Mandarin)_Cute_Spirit': '俏皮精灵',
  'Chinese (Mandarin)_Warm_Bestie': '贴心闺蜜',
  'Chinese (Mandarin)_Crisp_Girl': '清脆少女',
  'Chinese (Mandarin)_Kind-hearted_Antie': '热心阿姨',
  'Chinese (Mandarin)_Gentle_Senior': '慈祥长辈',
  // —— 童声 ——
  clever_boy: '聪明男童',
  cute_boy: '可爱男童',
  lovely_girl: '萌萌女童',
}

/** 后台「音色」输入框的默认清单 = 上表 key 顺序（男 → 女 → 童）。 */
export const DEFAULT_VOICES: string[] = Object.keys(VOICE_NAMES)

/**
 * 音色性别，给画布音频节点的下拉分组用。
 *
 * 为什么不靠 id 前缀正则猜：MiniMax 命名不规范，`Chinese (Mandarin)_IntellectualGirl`
 * 以 `Girl` 结尾而不是 `_Girl`，`_Cute_Spirit`（俏皮精灵）名字里根本没有性别词。
 * 正则猜的结果是这两个女声掉进「其他」组 —— 用户找「文艺少女」得翻到最后。
 * 2026-11-25 实测踩到过，所以改成显式表。
 *
 * 这张表与后端 `provider/voicecatalog.go` 的 `Gender` 字段逐条对应，
 * 加音色时两边一起改。表里没收录的 id（运营自填的克隆音色）归「其他」，
 * 不进任何一个性别组，但**一定仍在列表里**，不会消失。
 */
export const VOICE_GENDER: Record<string, 'male' | 'female' | 'child'> = {
  // —— 男 ——
  'male-qn-qingse': 'male',
  'male-qn-jingying': 'male',
  'male-qn-badao': 'male',
  'male-qn-daxuesheng': 'male',
  junlang_nanyou: 'male',
  chunzhen_xuedi: 'male',
  lengdan_xiongzhang: 'male',
  badao_shaoye: 'male',
  'Chinese (Mandarin)_Gentleman': 'male',
  'Chinese (Mandarin)_Gentle_Youth': 'male',
  'Chinese (Mandarin)_Unrestrained_Young_Man': 'male',
  'Chinese (Mandarin)_Southern_Young_Man': 'male',
  'Chinese (Mandarin)_Male_Announcer': 'male',
  'Chinese (Mandarin)_News_Anchor': 'male',
  'Chinese (Mandarin)_Reliable_Executive': 'male',
  'Chinese (Mandarin)_Stubborn_Friend': 'male',
  'Chinese (Mandarin)_Sincere_Adult': 'male',
  'Chinese (Mandarin)_Humorous_Elder': 'male',
  // —— 女 ——
  'female-yujie': 'female',
  'female-shaonv': 'female',
  'female-chengshu': 'female',
  'female-tianmei': 'female',
  qiaopi_mengmei: 'female',
  wumei_yujie: 'female',
  tianxin_xiaoling: 'female',
  diadia_xuemei: 'female',
  'Chinese (Mandarin)_Warm_Girl': 'female',
  'Chinese (Mandarin)_Sweet_Lady': 'female',
  'Chinese (Mandarin)_Soft_Girl': 'female',
  'Chinese (Mandarin)_Mature_Woman': 'female',
  'Chinese (Mandarin)_Wise_Women': 'female',
  'Chinese (Mandarin)_IntellectualGirl': 'female',
  'Chinese (Mandarin)_Cute_Spirit': 'female',
  'Chinese (Mandarin)_Warm_Bestie': 'female',
  'Chinese (Mandarin)_Crisp_Girl': 'female',
  'Chinese (Mandarin)_Kind-hearted_Antie': 'female',
  'Chinese (Mandarin)_Gentle_Senior': 'female',
  // —— 童 ——
  clever_boy: 'child',
  cute_boy: 'child',
  lovely_girl: 'child',
}

/** 取音色的性别分组键，未收录返回空串（调用方归入「其他」）。 */
export function voiceGender(id: string): 'male' | 'female' | 'child' | '' {
  return VOICE_GENDER[id] || ''
}

/** id → 中文名，未命中回落 id。 */
export function voiceLabel(id: string): string {
  return speechVoiceLabels.value[id] || VOICE_NAMES[id] || id
}
