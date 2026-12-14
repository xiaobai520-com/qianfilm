/**
 * 镜头分段剧本 → 三维预演脚本。
 *
 * ## 这个文件解决什么
 *
 * 「镜头视频工作台」里一个分段（screenplay 里连续 N 个镜头）已经写好了：
 * 每个镜头有画面描述 `description`、运镜 `camera`、台词 `dialogue`、
 * 时长 `duration`、出场人物 `staging`、分镜图 `image`。
 *
 * 那这些文字能不能直接「预演」出来？——能。三维引擎（trumanMap）本来就有
 * 一套世界工具（createModel / addAsset / placeCrowd / setTime …），
 * 缺的只是「剧本 → 工具调用」这一层翻译。这就是本文件。
 *
 * ## 和「照视频搭场景」的区别
 *
 *   sceneFromVideo.ts  看**已经出好的画面**（视频/图片）→ 反推场景
 *   本文件              看**还没拍的剧本**（纯文字）→ 先搭出来看
 *
 * 前者是还原，后者是预演。两者最终都用同一套 ScenePlan 交给宿主执行，
 * 所以协议层（worldBegin/worldRead/worldTool/worldApply）完全复用。
 */

import type { Episode, MediaRef, Project, Shot } from '@/types'
import type { ScenePlanStep } from './sceneFromVideo'

/** 剧本文字里的夜/黄昏/日证据词。 */
var NIGHT_WORDS = [
  "深夜",
  "夜里",
  "夜色",
  "夜晚",
  "入夜",
  "晚上",
  "半夜",
  "凌晨",
  "星空",
  "月光",
  "月下",
  // 夜景的「光学证据」：夜色题材的剧本常常只写这些，不写「夜」字。
  // 实测剧本「巷子霓虹在两人身后闪烁」「眺望远处灯火璀璨的城市夜景」都没写「夜」，
  // 漏了这几个词就会把整条夜巷判成白天，光影全反。
  "霓虹",
  "夜景",
  "夜空",
  "街灯",
  "路灯",
  "灯火"
]

const SUNSET_WORDS = ["黄昏", "日落", "傍晚", "夕阳", "斜阳", "余晖", "暮色"]

const DAY_WORDS = ["清晨", "早晨", "早上", "黎明", "日出", "白天", "正午", "午后", "中午", "上午", "下午", "阳光", "烈日"]

/** 地点分类：只用来决定地面/墙体尺寸与配色，不做素材挑选。 */
type PlaceKey = 'room' | 'office' | 'shop' | 'temple' | 'street' | 'forest' | 'yard' | 'outdoor'

interface PlaceSpec {
  key: PlaceKey
  words: string[]
  ground: string
  size: [number, number]
  wall: string | null
  ceiling: boolean
}

const PLACES: PlaceSpec[] = [
  {
    key: "room",
    words: ["卧室", "房间", "屋内", "室内", "客厅", "床上", "屋里", "宿舍", "客房", "房中", "书房"],
    ground: "#6b5a48",
    size: [8, 7],
    wall: "#b8a68e",
    ceiling: true
  },
  {
    key: "office",
    words: ["办公室", "会议室", "工位", "公司", "写字楼", "办公桌", "实验室"],
    ground: "#8d9096",
    size: [12, 9],
    wall: "#d7dade",
    ceiling: true
  },
  {
    key: "shop",
    words: ["店铺", "商店", "超市", "柜台", "便利店", "药店", "书店", "餐馆", "饭店", "餐厅", "咖啡馆", "茶馆", "酒馆", "客栈"],
    ground: "#7a6a55",
    size: [10, 8],
    wall: "#c2a882",
    ceiling: true
  },
  {
    key: "temple",
    words: ["庙", "寺", "祠堂", "道观", "大殿", "佛堂", "神龛"],
    ground: "#6a6155",
    size: [14, 12],
    wall: "#9c8f7a",
    ceiling: false
  },
  {
    key: "street",
    words: [
      "街道",
      "马路",
      "街头",
      "巷子",
      "胡同",
      "路上",
      "人行道",
      "街口",
      "广场",
      "集市",
      "夜市",
      "垃圾桶",
      "垃圾堆",
      "垃圾箱",
      "霓虹",
      "积水",
      "巷口",
      "街灯",
      "路灯下",
      "摊位",
      "店铺门口",
      "弄堂",
      "后门",
      "后巷"
    ],
    ground: "#6e6e70",
    size: [18, 14],
    wall: null,
    ceiling: false
  },
  {
    key: "forest",
    words: ["森林", "树林", "林间", "山林", "丛林", "竹林", "树下", "草地", "草原", "野外", "山坡"],
    ground: "#4a6b3a",
    size: [24, 20],
    wall: null,
    ceiling: false
  },
  {
    key: "yard",
    words: ["院子", "庭院", "院落", "花园", "后院", "阳台", "天台", "屋顶"],
    ground: "#7d7566",
    size: [12, 10],
    wall: "#a89880",
    ceiling: false
  },
  {
    key: "outdoor",
    words: ["海边", "沙滩", "河边", "湖边", "江边", "桥上", "山顶", "旷野", "雪地", "沙漠"],
    ground: "#8a8578",
    size: [30, 26],
    wall: null,
    ceiling: false
  }
];

/**
 * 引擎布景模板的选择规则。
 *
 * 【为什么直接按模板匹配，而不是先分 8 类地点再映射】
 * 一开始是「地点大类 → 一个模板」的映射（shop → 便利店），结果
 * 「茶馆里说书先生拍醒木」被搭成便利店 —— 大类把「茶馆」「药店」
 * 「书店」「餐馆」全吞了，挑哪个都不对。而引擎本来就有 64 套具体布景，
 * 直接按剧本词命中具体模板精度高得多。
 *
 * 顺序有意义：**具体的写在前面**。`茶` 必须排在 `餐厅` 之前，
 * `医院走廊` 必须排在 `病房` 之前，否则宽泛词会先命中。
 *
 * 词表故意只收「明确指向某个场所」的词，避免误判：
 * 宁可没命中（退回盒体白模），也不要把卧室搭成审讯室。
 */
const TEMPLATE_RULES: [RegExp, string][] = [
  // —— 现代室内 ——
  [/总裁|董事长|ceo|老板办公室/i, '总裁办公室'],
  [/会议室|开会|例会|董事会|提案会/, '会议室'],
  [/工位|写字楼|办公室|公司|打卡|加班/, '开放办公室'],
  [/审讯室|讯问室|询问室/, '审讯室'],
  [/法庭|法院|庭审|开庭|法官|陪审/, '法庭'],
  [/病房|病床|icu|输液|吊瓶|住院/i, '医院病房'],
  [/医院|急诊|诊室|走廊尽头的护士站/, '医院走廊'],
  [/手术室|手术台|开刀/, '手术室'],
  [/便利店|小卖部|收银台|货架/, '便利店'],
  [/咖啡|奶茶|甜品|西餐/, '咖啡馆'],
  [/酒吧|清吧|吧台|调酒/, '酒吧'],
  [/ktv|包厢|唱歌/i, 'KTV包间'],
  [/卧室|睡房|床前|床边|床上/, '现代卧室'],
  [/厨房|灶台|炒菜|做饭/, '现代厨房'],
  [/客厅|沙发上|家里|公寓|出租屋/, '现代客厅'],
  [/教室|课堂|讲台|黑板/, '教室'],
  [/报告厅|礼堂|讲座|演讲|发布会/, '报告厅'],
  [/警局|派出所|刑警队|公安局/, '警局办公室'],
  [/健身房|跑步机|举铁/, '健身房'],
  [/演播室|直播间|主播台/, '新闻演播室'],
  [/停车场|车库|地库/, '地下停车场'],
  [/电梯/, '电梯'],
  [/地铁|站台|月台/, '地铁站台'],
  [/楼梯间|楼道|单元楼/, '老小区楼梯间'],
  [/教堂|礼拜/, '教堂婚礼'],
  [/书房|书案|书架前/, '书房'],
  // —— 街市 ——
  [/夜市|灯会|庙会/, '古街夜市'],
  // 「后门 / 垃圾堆 / 垃圾箱」是街巷剧的高频取景点，剧本里常只写这些
  // 而不写「街」字（实测：「面包店后门，昏暗街灯下…」「旁边垃圾堆里」）。
  // 漏掉它们，整段就掉进白模，白白丢掉真实布景。
  [/街道|马路|路口|街头|路边|人行道|十字路|小巷|巷子|巷口|垃圾桶|垃圾堆|垃圾箱|霓虹|积水|弄堂|后门|后巷|街灯/, '现代街道'],
  [/四合院|院子|庭院|后院|府邸|宅院/, '四合院'],
  // —— 古装 ——
  [/客栈|酒楼|酒肆|驿站|小二/, '客栈大堂'],
  [/茶馆|说书|茶楼|醒木/, '茶馆说书'],
  [/药铺|医馆|郎中|抓药/, '药铺'],
  [/大殿|金銮殿|朝堂|王座|皇宫|宫殿/, '王座大殿'],
  [/军营|营帐|大营|校场/, '军营'],
  [/中军大帐|帅帐|大帐/, '中军大帐'],
  [/衙门|升堂|县衙|公堂/, '衙门公堂'],
  [/大牢|牢房|地牢|探监/, '大牢'],
  [/喜堂|拜堂|成亲|大婚/, '喜堂拜堂'],
  [/灵堂|守灵|吊唁|出殡/, '灵堂'],
  [/闺房|绣楼|梳妆/, '闺房'],
  [/客栈客房|上房|天字号|厢房/, '客栈客房'],
]

/**
 * 按剧本文字挑一个引擎布景。
 *
 * 返回 `null` = 引擎没有合适布景（林地、海边、旷野这类自然景），
 * 调用方要退回盒体白模方案。
 */
function pickTemplate(text: string): string | null {
  for (const [re, name] of TEMPLATE_RULES) if (re.test(text)) return name
  return null
}

function pickPlace(text: string): PlaceSpec {
  let best: PlaceSpec | undefined
  let bestHits = 0
  for (const place of PLACES) {
    let hits = 0
    for (const word of place.words) if (text.includes(word)) hits++
    if (hits > bestHits) {
      best = place
      bestHits = hits
    }
  }
  return best ?? PLACES[0]
}

type TimeOfDay = 'day' | 'sunset' | 'night'

function pickTime(text: string): TimeOfDay | undefined {
  for (const word of NIGHT_WORDS) if (text.includes(word)) return 'night'
  for (const word of SUNSET_WORDS) if (text.includes(word)) return 'sunset'
  for (const word of DAY_WORDS) if (text.includes(word)) return 'day'
  return undefined
}

/**
 * 一个分段的日夜：优先用整集上下文的结果，查不到就退回只看本段文字。
 *
 * 【为什么要兜底】`pickEpisodeTimes()` 是按 `videoSegments` 切的，而
 * 工作台里存在「刚新建、还没被分到任何段里」的镜头（`ShotWorkspace`
 * 允许先加镜头再分段）。这种镜头在映射表里查不到，若直接 `?? 'day'`
 * 就会让一个明明写着「深夜写字楼」的新镜头被判成白天。
 */
/**
 * 整集里各分段的日夜。
 *
 * 【为什么不能只看当前段】剧本是按场景连写的，一个夜戏场景常被切成
 * 好几个分段，而后面几段往往只写动作、不重复写「夜」：
 *
 *   段6  …巷子霓虹在两人身后闪烁        ← 有「霓虹」，能判夜
 *   段7  …林浩立在垃圾堆上，尾巴甩动    ← 一个时间词都没有
 *
 * 段 7 单独判会落到「默认白天」，于是在同一条夜巷里，画面从夜景
 * 突然跳成大白天 —— 光影全反，比不预演更误导人。
 *
 * 所以这里做两件事：
 *   1. 每段先按自己的文字判；
 *   2. 判不出来的，沿用**同地点**的最近一个判得出来的段（前后都找）。
 *
 * 只在「同一地点」里继承：隔着地点切换（巷子 → 面包店后门 → 巷子）
 * 乱继承，会把室内的白天戏染成夜色。地点也判不出来就不继承，
 * 退回默认白天 —— 宁可保守。
 */
export function pickEpisodeTimes(episode: Episode): Map<string, TimeOfDay> {
  const byId = new Map((episode.shots || []).map((s) => [s.id, s]))
  const segments = (episode.videoSegments || [])
    .map((ids) => ids.map((id) => byId.get(id)).filter((s): s is Shot => Boolean(s)))
    .filter((shots) => shots.length)

  const rows = segments.map((shots) => {
    const text = shots.map(shotText).join('\n')
    return { shots, text, place: pickPlace(text).key, time: pickTime(text) }
  })

  const result = new Map<string, TimeOfDay>()
  for (const [index, row] of rows.entries()) {
    let time = row.time
    if (!time) {
      // 同地点、距离最近、且判得出来的那一段
      let bestGap = Infinity
      for (const [other, candidate] of rows.entries()) {
        if (other === index || candidate.place !== row.place || !candidate.time) continue
        const gap = Math.abs(other - index)
        if (gap < bestGap) {
          bestGap = gap
          time = candidate.time
        }
      }
    }
    for (const shot of row.shots) result.set(shot.id, time ?? 'day')
  }
  return result
}

/**
 * 一个分段的日夜：优先用整集上下文的结果，查不到就退回只看本段文字。
 *
 * 【为什么要兜底】`pickEpisodeTimes()` 是按 `videoSegments` 切的，而
 * 工作台里存在「刚新建、还没被分到任何段里」的镜头（`ShotWorkspace`
 * 允许先加镜头再分段）。这种镜头在映射表里查不到，若直接 `?? 'day'`
 * 就会让一个明明写着「深夜写字楼」的新镜头被判成白天。
 */
export function segmentTime(episode: Episode, shots: Shot[]): TimeOfDay {
  if (!shots.length) return 'day'
  // 结构化数据优先：staging.timeOfDay 是工作台里已经写好的场次时间
  // （实测 23/23 镜头都有，值形如「深夜」「夜晚」），比从描述里猜词可靠。
  const staged = stagingTime(shots)
  if (staged) return staged
  const fromEpisode = pickEpisodeTimes(episode).get(shots[0]!.id)
  if (fromEpisode) return fromEpisode
  return pickTime(shots.map(shotText).join('\n')) ?? 'day'
}

/**
 * 读 `staging.timeOfDay`（工作台的结构化场次时间）→ 三档日夜。
 *
 * 只做「夜 / 黄昏 / 日」的分档；认不出来返回 `undefined`，
 * 让调用方退回其它判据。不要在这里猜 —— 数据里写的是什么就是什么。
 */
function stagingTime(shots: Shot[]): TimeOfDay | undefined {
  for (const shot of shots) {
    const raw = String(shot.staging?.timeOfDay || '').trim()
    if (!raw) continue
    if (/夜|晚|凌晨|半夜|深夜|星空|月/.test(raw)) return 'night'
    if (/黄昏|傍晚|日落|夕阳|暮/.test(raw)) return 'sunset'
    if (/日|白天|晨|早|午|阳光|晴/.test(raw)) return 'day'
  }
  return undefined
}

/**
 * 从「出场人物」里拿到角色名。
 *
 * 优先用 `staging`（工作台已经在用的结构化出场安排），它可能有
 * `characters: [{name}]` 或 `entities` 之类的形状，逐个试；
 * 拿不到再退回剧本里出现过的角色名匹配。
 */
function castOf(shot: Shot, known: string[]): string[] {
  const staging = shot.staging as unknown as Record<string, unknown> | undefined
  const out: string[] = []
  const push = (name: unknown) => {
    if (typeof name !== 'string') return
    const n = name.trim()
    if (n && !out.includes(n)) out.push(n)
  }
  if (staging) {
    for (const key of ['characters', 'cast', 'entities', 'people', 'actors']) {
      const list = staging[key]
      if (Array.isArray(list)) {
        for (const item of list) {
          if (typeof item === 'string') push(item)
          else if (item && typeof item === 'object') {
            const rec = item as Record<string, unknown>
            push(rec.name ?? rec.character ?? rec.label)
          }
        }
      }
    }
  }
  // 退回：剧本里提到的已知角色
  const text = `${shot.description || ''} ${shot.dialogue || ''}`
  for (const name of known) if (name && text.includes(name)) push(name)
  return out.slice(0, 6)
}

/** 从描述里抽道具关键词 → 程序化几何体。命不中不要紧，骨架本身就能看。 */
interface PropSpec {
  words: string[]
  name: string
  shape: 'box' | 'sphere' | 'cylinder' | 'cone' | 'torus'
  /** 相对地面的尺寸（x, y, z，米）与离地高度 */
  size: [number, number, number]
  y: number
  color: string
  roughness?: number
}

const PROPS: PropSpec[] = [
  { words: ['桌', '桌子', '书桌', '办公桌', '餐桌', '案'], name: '桌子', shape: 'box', size: [1.6, 0.75, 0.9], y: 0.375, color: '#8a6a4a' },
  { words: ['椅', '椅子', '凳子', '座椅', '沙发'], name: '椅子', shape: 'box', size: [0.5, 0.9, 0.5], y: 0.45, color: '#6e5a45' },
  { words: ['床'], name: '床', shape: 'box', size: [2.0, 0.5, 1.5], y: 0.25, color: '#b0a8a0' },
  { words: ['柜台', '吧台', '收银台', '前台'], name: '柜台', shape: 'box', size: [2.4, 1.05, 0.7], y: 0.525, color: '#8d7150' },
  { words: ['柜子', '书架', '衣柜', '货架', '橱柜'], name: '柜子', shape: 'box', size: [1.2, 1.9, 0.5], y: 0.95, color: '#7c6146' },
  { words: ['门', '门口', '门前'], name: '门', shape: 'box', size: [1.0, 2.1, 0.12], y: 1.05, color: '#6b4f34' },
  { words: ['窗', '窗户', '窗外'], name: '窗', shape: 'box', size: [1.4, 1.2, 0.1], y: 1.6, color: '#9fc4d8' },
  { words: ['灯', '台灯', '吊灯', '路灯', '灯笼'], name: '灯', shape: 'sphere', size: [0.35, 0.35, 0.35], y: 2.2, color: '#ffe6a8' },
  { words: ['树', '大树', '树干', '树下'], name: '树', shape: 'cylinder', size: [0.45, 3.2, 0.45], y: 1.6, color: '#5a4630' },
  { words: ['石头', '石桌', '石凳', '岩石'], name: '石头', shape: 'sphere', size: [1.0, 0.8, 1.0], y: 0.3, color: '#8a8a88' },
  { words: ['车', '汽车', '轿车', '卡车', '出租车'], name: '车', shape: 'box', size: [4.2, 1.5, 1.8], y: 0.75, color: '#3c4a5a' },
  { words: ['台阶', '楼梯', '阶梯'], name: '台阶', shape: 'box', size: [2.4, 0.45, 1.0], y: 0.225, color: '#9a948c' },
  { words: ['屏幕', '电视', '显示器', '电脑', '投影'], name: '屏幕', shape: 'box', size: [1.2, 0.7, 0.08], y: 1.3, color: '#20262e' },
  { words: ['碗', '杯', '茶杯', '酒杯', '盘子'], name: '餐具', shape: 'cylinder', size: [0.18, 0.12, 0.18], y: 0.82, color: '#e6e2da' },
  { words: ['碑', '牌', '招牌', '匾'], name: '牌匾', shape: 'box', size: [1.6, 0.6, 0.1], y: 2.4, color: '#6a5a3a' },
]

function pickProps(text: string): PropSpec[] {
  const hits: PropSpec[] = []
  const used = new Set<string>()
  for (const prop of PROPS) {
    if (used.has(prop.name)) continue
    if (prop.words.some((w) => text.includes(w))) {
      hits.push(prop)
      used.add(prop.name)
    }
    if (hits.length >= 6) break
  }
  return hits
}

/**
 * 运镜 → 机位。
 *
 * 引擎的机位用 `{ position, target }` 表达（见 sceneFromVideo 里的 camera 字段说明）。
 * 这里按常见运镜给一组「看得出区别」的默认位：
 * 全景退远、特写压近、俯拍抬高、仰拍压低。
 */
interface ShotCamera {
  position: { x: number; y: number; z: number }
  target: { x: number; y: number; z: number }
  /** 一句话说明，展示在进度里 */
  label: string
}

function pickCamera(shot: Shot, sceneWidth: number): ShotCamera {
  const text = `${shot.camera || ''} ${shot.description || ''}`
  const back = Math.max(4, sceneWidth * 0.62)
  if (/特写|近景|细节|面部/.test(text)) {
    return { position: { x: 0, y: 1.55, z: 1.9 }, target: { x: 0, y: 1.5, z: -2.2 }, label: '特写机位' }
  }
  if (/俯|高角度|鸟瞰|大全/.test(text)) {
    return { position: { x: 0, y: Math.max(6, sceneWidth * 0.45), z: back * 0.8 }, target: { x: 0, y: 0.6, z: 0 }, label: '俯拍机位' }
  }
  if (/仰|低角度/.test(text)) {
    return { position: { x: 0, y: 0.45, z: back * 0.8 }, target: { x: 0, y: 1.9, z: -1.5 }, label: '仰拍机位' }
  }
  if (/跟|移动|推进|推镜/.test(text)) {
    return { position: { x: 0, y: 1.6, z: back * 0.55 }, target: { x: 0, y: 1.4, z: -back * 0.6 }, label: '跟随机位' }
  }
  if (/过肩|反打/.test(text)) {
    return { position: { x: 1.4, y: 1.65, z: back * 0.5 }, target: { x: -0.4, y: 1.45, z: -back * 0.4 }, label: '过肩机位' }
  }
  return { position: { x: 0, y: 1.6, z: back }, target: { x: 0, y: 1.3, z: 0 }, label: '中景机位' }
}

// ---------------------------------------------------------------------------
// 编译：一个分段 → 一套工具调用
// ---------------------------------------------------------------------------

export interface SegmentScript {
  /** 这段剧本的可读摘要，展示在面板标题下 */
  summary: string
  /** 段内镜头数 */
  shots: number
  /** 段内总时长（秒） */
  duration: number
  place: PlaceKey
  time: TimeOfDay
  cast: string[]
}

/** 给界面用的摘要，不执行任何工具。 */
export function describeSegment(episode: Episode, project: Project, shots: Shot[]): SegmentScript {
  const text = shots.map(shotText).join('\n')
  const place = pickPlace(text)
  const known = (project.assets || [])
    .filter((a) => a.kind === 'character')
    .map((a) => a.name)
    .filter(Boolean)
  const cast = new Set<string>()
  for (const shot of shots) for (const n of castOf(shot, known)) cast.add(n)
  return {
    summary: shots
      .map((s, i) => `${i + 1}. ${(s.description || s.dialogue || '（未写画面）').slice(0, 40)}`)
      .join(' / '),
    shots: shots.length,
    duration: shots.reduce((n, s) => n + (Number(s.duration) || 0), 0),
    place: place.key,
    // 用整集上下文判日夜：段内没写时间的，沿用同地点最近一段的结果。
    // 直接 `pickTime(text) ?? 'day'` 会让同一条夜巷里后面的段跳成白天。
    time: segmentTime(episode, shots),
    cast: [...cast],
  }
}

function shotText(shot: Shot): string {
  return [shot.description, shot.dialogue, shot.camera, shot.transition]
    .filter((v): v is string => typeof v === 'string' && v.length > 0)
    .join(' ')
}

/** 引擎 part 的基准换算：box 基准 1³、sphere 基准直径 1、cylinder 基准直径1高1。 */
function part(shape: PropSpec['shape'], size: [number, number, number], color: string, name = '部件') {
  return {
    name,
    shape,
    position: { x: 0, y: 0, z: 0 },
    rotation: { x: 0, y: 0, z: 0 },
    scale: { x: size[0], y: size[1], z: size[2] },
    color,
    roughness: 0.85,
    metalness: 0,
  }
}

/** 引擎 time 的小时数：预演要和剧本氛围一致，不然夜戏看起来像中午。 */
const HOUR: Record<TimeOfDay, number> = { day: 12, sunset: 18, night: 21 }

/**
 * 一个分段的剧本 → 世界工具调用序列。
 *
 * 结构固定（顺序不能乱，引擎要先有地面和墙才摆得稳）：
 *
 *   1. 地面
 *   2. 墙体（室内）
 *   3. 道具（按剧本关键词）
 *   4. 人物（引擎内置 person，按站位一字排开并互相面向）
 *   5. 时间 + 天气
 *
 * 每一步都是**独立可失败**的：某件道具建不出来不该毁掉整场预演。
 */
export function buildSegmentPlan(
  episode: Episode,
  project: Project,
  shots: Shot[],
): { summary: string; steps: ScenePlanStep[] } {
  const text = shots.map(shotText).join('\n')
  const place = pickPlace(text)
  // 同 describeSegment：走整集上下文，别让同一条夜巷里的段跳成白天。
  const time = segmentTime(episode, shots)
  const props = pickProps(text)
  const known = (project.assets || [])
    .filter((a) => a.kind === 'character')
    .map((a) => a.name)
    .filter(Boolean)

  const cast = new Set<string>()
  for (const shot of shots) for (const n of castOf(shot, known)) cast.add(n)
  // 一个人都没识别出来时也要有人，否则「预演」看不出机位和走位
  const people = cast.size ? [...cast] : ['人物甲']

  const [width, depth] = place.size
  const steps: ScenePlanStep[] = []

  // ---- 1. 地面 ----
  // 上面一层薄板当"地表铺装"，颜色取自地点模板；引擎有真实地形时会贴在表面。
  steps.push({
    tool: 'createModel',
    note: `铺地面（${width}×${depth} 米）`,
    args: {
      definition: {
        name: '地面',
        parts: [part('box', [width, 0.08, depth], place.ground, '地面')],
      },
      position: { x: 0, y: -0.07, z: 0 },
      gravityEnabled: false,
    },
  })

  // ---- 2. 墙体：只砌后墙 + 左右两面，机位那一侧敞开（影棚第四面墙）----
  if (place.wall) {
    const wallH = place.ceiling ? 3.2 : 4.2
    const t = 0.24
    const walls: { name: string; size: [number, number, number]; x: number; z: number; y: number }[] = [
      { name: '后墙', size: [width, wallH, t], x: 0, z: -depth / 2, y: wallH / 2 },
      { name: '左墙', size: [t, wallH, depth], x: -width / 2, z: 0, y: wallH / 2 },
      { name: '右墙', size: [t, wallH, depth], x: width / 2, z: 0, y: wallH / 2 },
    ]
    for (const w of walls) {
      steps.push({
        tool: 'createModel',
        note: `砌${w.name}`,
        args: {
          definition: {
            name: w.name,
            parts: [{ ...part('box', w.size, place.wall, w.name), position: { x: 0, y: 0, z: 0 } }],
          },
          position: { x: w.x, y: w.y, z: w.z },
          height: 0,
          gravityEnabled: false,
        },
      })
    }
  }

  // ---- 3. 道具 ----
  // 沿后墙一字排开，靠近墙但不穿墙；数量和间距按地面宽度收。
  props.forEach((prop, i) => {
    const gap = width / (props.length + 1)
    const x = -width / 2 + gap * (i + 1)
    // 后墙前面 0.9 米留出通行带
    const z = place.wall ? -depth / 2 + 0.9 : -depth / 4
    steps.push({
      tool: 'createModel',
      note: `摆「${prop.name}」`,
      args: {
        definition: {
          name: prop.name,
          parts: [part(prop.shape, prop.size, prop.color, prop.name)],
        },
        // 部件原点在几何中心，所以模型原点要抬到 prop.y（中心高度）
        position: { x, y: prop.y, z },
        height: Math.round((prop.y - prop.size[1] / 2) * 1000) / 1000,
        gravityEnabled: false,
      },
    })
  })

  // ---- 4. 人物 ----
  // 一字排开面向机位（+Z 方向就是 rotation.y = 0）。人多了就摊开，别叠在一起。
  const perRow = Math.min(people.length, 4)
  const spacing = Math.min(1.6, Math.max(0.9, width / (perRow + 1)))
  people.forEach((name, i) => {
    const row = Math.floor(i / 4)
    const col = i % 4
    const count = Math.min(people.length - row * 4, 4)
    const x = (col - (count - 1) / 2) * spacing
    const z = row === 0 ? depth * 0.08 : depth * 0.08 - row * 1.4
    steps.push({
      tool: 'addAsset',
      note: `放置人物「${name}」`,
      args: {
        assetId: 'person',
        position: { x, y: 0, z },
        name,
        // 朝机位（+Z），让预演第一眼就看到脸
        rotation: { x: 0, y: 0, z: 0 },
        scale: { x: 1, y: 1, z: 1 },
        gravityEnabled: true,
      },
    })
  })

  // ---- 5. 时间 + 天气 ----
  //
  // 【关键】setWeather 的 timeOfDay 默认 "day"，只传 condition 会把夜戏渲染成白天。
  // 必须把 timeOfDay 和 hour 一起给它（见 sceneFromVideo.ts 同一处注释）。
  const hour = HOUR[time]
  steps.push({
    tool: 'setTime',
    note: '对齐剧本时间',
    args: { hour },
  })
  steps.push({
    tool: 'setWeather',
    note: '对齐剧本氛围',
    args: {
      condition: 'clear',
      timeOfDay: time,
      hour,
      ...(time === 'night'
        ? {
            lighting: {
              sunIntensity: 1.4, sunAzimuth: 200, sunElevation: 35, sunColor: '#a9bdf0',
              ambientIntensity: 0.9, ambientColor: '#7f93c9', skyIntensity: 0.6,
              exposure: 1.5, weatherInfluence: 1,
            },
          }
        : time === 'sunset'
          ? {
              lighting: {
                sunIntensity: 2.2, sunAzimuth: 260, sunElevation: 12, sunColor: '#ffb066',
                ambientIntensity: 1.1, ambientColor: '#c99a86', skyIntensity: 0.8,
                exposure: 1.2, weatherInfluence: 1,
              },
            }
          : {}),
    },
  })

  // 机位信息不单独执行 —— 世界工具里没有 setCamera，机位由用户在导演台里手动摆。
  // 但要把建议位带出去，进度文案里告诉用户「该往哪站」，比静默什么都不说要好。
  const cam = pickCamera(shots[0] || ({} as Shot), width)

  const summary = [
    `${shots.length} 个镜头 / ${shots.reduce((n, s) => n + (Number(s.duration) || 0), 0)}s`,
    `${placeName(place.key)} · ${timeName(time)}`,
    `${people.length} 人 · ${props.length} 件道具`,
    `建议${cam.label}`,
  ].join(' · ')

  return { summary, steps }
}

function placeName(key: PlaceKey): string {
  return {
    room: '室内房间', office: '办公室', shop: '店铺', temple: '庙宇',
    street: '街道', forest: '林野', yard: '庭院', outdoor: '户外',
  }[key]
}

function timeName(t: TimeOfDay): string {
  return { day: '日戏', sunset: '黄昏', night: '夜戏' }[t]
}

// ---------------------------------------------------------------------------
// 首选路径：交给引擎原生的布景 / 日夜 / 分镜能力
// ---------------------------------------------------------------------------

/** 时间 → 引擎的氛围预设（`editorWorld.mood`）。 */
const MOOD: Record<TimeOfDay, string> = { day: '日戏', sunset: '黄昏', night: '夜戏' }

/**
 * 人物站位的半径（场景半宽，米）。
 *
 * 取 3 米：引擎的室内布景（办公室/便利店/客栈）可用空间大致在
 * 6×6 到 12×9 之间，人物站在半径 3 米内不会穿墙，两人之间也够
 * 摆出过肩构图（约 1.6 米的对话距离）。街道类布景更宽，这个值
 * 偏保守 —— 保守的好处是人物一定在景里，不会被推到街上。
 */
const TEMPLATE_RADIUS = 3

/** 坐标留两位小数：日志与保存的场景都可读，也避免浮点尾巴。 */
function round2(value: number): number {
  return Math.round(value * 100) / 100
}

/** 一步预演操作：直接对应一个引擎的编辑器事件。 */
export interface PrevisStep {
  /** 引擎工具名（editorSetTemplate / editorWorld / editorAutoCoverage） */
  tool: string
  args: Record<string, unknown>
  /** 一句话说明，展示在进度里 */
  note: string
}

export interface PrevisPlan {
  summary: string
  steps: PrevisStep[]
  /**
   * 走的哪条路，面板用来给出可解释的提示。
   *
   * - `agent`  交给引擎内置的导演 Agent：它自己搜素材、摆物件、排机位。
   *            **这是主路径**，也唯一能真正对得上剧本。
   * - `engine` 规则拼出来的编辑器事件序列（布景模板 + 摆人 + 日夜）。
   *            只在 Agent 不可用（没配模型）时兜底。
   * - `boxes`  连模板都没有，退回白模盒体。
   */
  route: 'agent' | 'engine' | 'boxes'
  /**
   * 交给导演 Agent 的一句话需求（`route === 'agent'` 时才有）。
   *
   * 为什么不写成一串工具调用让它照做：Agent 的价值就在于**它自己**
   * 去库里找「深夜写字楼该有什么家具」「老鼠该用什么模型」。
   * 我们在外面按关键词猜素材，永远猜不对 8 万条素材里哪条是对的。
   */
  prompt?: string
  /**
   * 指定导演 Agent 用的模型（`route === 'agent'` 时才有）。
   *
   * 不传时引擎按 `selectedAiModel ?? models[0]` 取 —— 也就是**模型清单第一项**，
   * 实测是 `glm-5.3-flash`。而搭景要查 8 万条素材、摆几十个物件、算机位遮挡、
   * 跑好几轮工具调用，是这套系统里最重的推理任务。实测快模型的表现：
   * 把人摆了一片在空地上，没人坐在该坐的工位里 —— 正是用户说的
   * 「布局场景人物完全跟剧本一点关系都没有」。
   *
   * 用户的原话也是「你直接调用 deep seek 这种 AI」。所以这里显式挑。
   */
  model?: string
  /**
   * 这场戏该有谁（角色名清单，`route === 'agent'` 时才有）。
   *
   * 宿主拿它做**验收**：Agent 说自己搭完了，但场景里找不到「林浩」，
   * 那就是没搭成，不能报「预演就绪」。
   *
   * 为什么不能只看「场景里有几个人」：实测 Agent 会先清掉布景模板自带的
   * 14 个同事，再放进林浩 —— 人数从 14 掉到 1。用人数差判断，
   * 这种正确操作反而会被判成「没摆人」。
   */
  cast?: string[]
  /**
   * 这一段已经有的画面参考（分镜图 / 场景图 / 道具图，最多 4 张）。
   *
   * 【为什么必须给】用户的原话是「你要给他把当前分段的场景参考给他，
   * 让他生成场景参考和道具参考」。只给文字剧本时，Agent 只能凭
   * 「深夜写字楼」五个字去 8 万条素材里猜；而用户其实已经在工作台里
   * 出过分镜图 —— 桌子的高度、椅子的款式、垃圾堆堆在哪，图上都定死了。
   * 把这张图递过去，它照着图找素材、量比例，比读十遍剧本都准。
   *
   * 元素是**可直接 fetch 的地址**（`/media/xxx.png` 或 CDN 绝对地址）。
   * 落成工作区文件的活由宿主做（它才知道目录在哪），这里只管挑。
   */
  refs?: string[]
}

/**
 * 分段剧本 → 引擎原生预演计划。
 *
 * ## 为什么不是一次 `editorPrevisScript`
 *
 * 那个函数是「一键」，但它内部**先搭景再分镜**，而分镜这一步硬性要求
 * 「说话的人 ≥ 2」（`shotCoverage.ts:343`，只有旁白不算）。单人戏会在
 * 布景已经搭好之后抛错 —— 用户看到「失败」，场景里却有半套东西。
 * 实测：本项目「段1」只有「林浩 + 旁白」，正好撞上这条。
 *
 * 所以这里按能力拆成独立步骤，各步成败互不牵连：
 *
 *   布景   editorSetTemplate   引擎 64 套真实家具门窗（不是盒体）
 *   日夜   editorWorld         日戏 / 黄昏 / 夜戏
 *   分镜   editorAutoCoverage  只有确实 ≥2 个说话人时才加
 */
export function buildPrevisPlan(
  episode: Episode,
  project: Project,
  shots: Shot[],
): PrevisPlan {
  if (!shots.length) return { summary: '', steps: [], route: 'agent', prompt: '' }

  const summary = previsSummary(episode, project, shots)

  // ---------------------------------------------------------------------
  // 主路径：把整段剧本丢给引擎内置的导演 Agent，让它自己搭
  //
  // 【为什么这才是唯一正确的做法】之前我在外面用规则拼：按关键词挑一个
  // 布景模板、按「画面左侧/右侧」算个坐标摆胶囊人。结果是——布景只是
  // 「一套办公室家具」，人物只是几个灰胶囊，跟剧本写的「深夜写字楼、
  // 林浩疲惫地盯着屏幕、老油条探出垃圾堆」毫无关系。用户的原话是
  // 「完全跟剧本一点关系都没有」，这是必然的：8 万条素材里哪条是
  // 「工位全息交互办公桌」、哪条是「灰色老鼠」，只有 Agent 能查得到。
  //
  // 所以这里只负责**把剧本整理成一句话需求**，剩下的交给它：
  // 搜素材 → 摆物件 → 定日夜 → 摆人 → 排机位。
  // 它调的是模型（DeepSeek 之类），能用工具、能看返回的图自己纠错。
  // ---------------------------------------------------------------------
  return {
    summary,
    steps: [],
    route: 'agent',
    prompt: agentPrompt(episode, project, shots),
    model: AGENT_MODEL,
    // 给宿主验收用：场景里必须能找到这些名字（或它们的模型），
    // 否则就是「人没摆进去」，不管模型嘴上说得多好。
    cast: castWithSpots(project, shots, TEMPLATE_RADIUS).map((person) => person.name),
    // 这一段已有的画面参考：分镜图优先，其次场景/道具资产图。
    refs: segmentRefs(project, shots),
  }
}

/**
 * 这一段已经有的画面参考图（最多 4 张，给 Agent 当附图）。
 *
 * ## 挑图顺序为什么是「分镜图优先」
 *
 * 1. **分镜图**（`shot.image`）是这一段最直接的画面依据 —— 构图、光比、
 *    人物站位全在上面，而且是按这一段的剧本出的。
 * 2. **场景图**（`kind === 'scene'`）定的是整场戏的基调（写字楼长什么样），
 *    分镜图没出的时候拿它兜底。
 * 3. **道具图**（`kind === 'prop'`）只在上面两类都没有时才用：单看一张
 *    垃圾桶的照片对搭景帮助有限，还容易把 Agent 带偏成「就摆一个垃圾桶」。
 *
 * ## 为什么最多 4 张
 *
 * `editorAgentChat` 的 `images` 参数上限就是 4 张（见 `editorEvents.ts` 的
 * `max(4)`）。超了整轮请求会被 schema 拒掉，一张都传不进去。
 *
 * 同一张图（同一 URL）只挑一次：一段戏里多个镜头常常复用同一张分镜图，
 * 重复附图既占名额又让 Agent 以为是两张不同的画面。
 */
function segmentRefs(project: Pick<Project, 'assets'>, shots: Shot[]): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  const push = (url: string | undefined) => {
    const value = String(url || '').trim()
    if (!value || seen.has(value) || out.length >= 4) return
    seen.add(value)
    out.push(value)
  }

  // 1. 分镜图：按镜头顺序，先出图的镜头更可能是这一段的主镜。
  for (const shot of shots) push(mediaOf(shot.image))
  // 2. 场景资产图。
  for (const asset of project.assets || []) {
    if (asset.kind !== 'scene') continue
    push(asset.image)
  }
  // 3. 道具资产图（只在还没凑够时补）。
  for (const asset of project.assets || []) {
    if (asset.kind !== 'prop') continue
    push(asset.image)
  }
  return out
}

/** `Shot.image` / `Asset.image` 既可能是字符串也可能是 `{url}`，统一取 URL。 */
function mediaOf(value: MediaRef | string | undefined | null): string {
  if (!value) return ''
  if (typeof value === 'string') return value
  return String(value.url || '')
}

/**
 * 交给导演 Agent 的模型。
 *
 * 为什么写死一个名字而不是让用户在面板上选：这个面板是「按剧本预演」一个
 * 按钮，用户要的是「点一下就对」。而引擎的默认取值（模型清单第一项）实测
 * 是 `glm-5.3-flash`，搭这种活明显不够 —— 它会把人摆一片在空地上。
 *
 * 名字匹配用 `hostFindModel` 的规则（modelId 或 label 全等，忽略大小写），
 * 找不到会抛错。所以这里给的名字必须在 `/api/ai/models` 的返回里存在；
 * 万一以后模型下线，`buildPrevisPlan` 不会因此失败（Agent 仍会跑，只是
 * 用引擎默认模型），宿主那边捕获了这个错误就退回不指定模型。
 */
const AGENT_MODEL = 'deepseek-v4-pro-0817'

/**
 * 分段剧本 → 导演 Agent 的需求描述。
 *
 * ## 写这段 prompt 的原则
 *
 * 1. **给事实，不给指令**。不要把「先用 editorSetTemplate 再用
 *    editorAddAssets」写进去 —— 那等于把 Agent 降级成执行器，又要
 *    我猜素材。它自己知道该怎么查库、怎么摆。
 *
 * 2. **把结构化数据翻译成它读得懂的话**。剧本里的 `staging` 有每个
 *    角色的构图方位（画面左侧/右侧/前景），这是导演真正需要的信息，
 *    但它的字段名（assetId/position）Agent 不认，得写成自然语言。
 *
 * 3. **明确「要什么」而不是「怎么做」**：地点、日夜、有谁、谁在哪、
 *    什么动作、什么台词。这五样齐了，它自己就能搭出对得上的景。
 */
function agentPrompt(episode: Episode, project: Project, shots: Shot[]): string {
  const text = shots.map(shotText).join('\n')
  const place = pickPlace(text)
  const time = segmentTime(episode, shots)
  const lines: string[] = []

  lines.push('按下面这段剧本，把这个镜头段搭成一个可以在导演台里预演的三维场景，并排好机位。')
  // 【说明起点是空的】宿主在发这段话之前已经把上一段的场景清掉了
  // （见 TrumanEngineHost 的 clearScene）。不告诉它，它会先 stageRead 一遍，
  // 看到空地还以为「这里本来就没东西」，或者反过来担心自己的清场操作
  // 把用户的东西删了，于是不敢动手。一句「现在是空的」能省掉一轮犹豫。
  lines.push('（场景现在已经被清空，你要从零开始搭。）')
  lines.push('')

  // 场次：地点 + 日夜 + 内外
  const indoor = place.wall !== null
  lines.push(`【场次】${placeName(place.key)}，${timeName(time)}，${indoor ? '内景' : '外景'}`)

  // 场景氛围：从 staging.lighting 里取（工作台已经写好了光照描述）
  const lighting = shots.map((s) => s.staging?.lighting).find((v) => typeof v === 'string' && v.trim())
  if (lighting) lines.push(`【光线】${lighting}`)

  // 场景资产名：项目里登记过的场景条目，通常就是这场戏的地名
  const scenes = (project.assets || []).filter((a) => a.kind === 'scene').map((a) => a.name).filter(Boolean)
  if (scenes.length) lines.push(`【可用场景】${scenes.slice(0, 6).join('、')}`)

  // 【参考图】把这一段已经出好的分镜图/场景图说明白。
  //
  // 只把图塞进 `images` 而不解释，Agent 会把它当成「要复刻的成品图」，
  // 或者干脆忽略。说清「这是美术参考、照着它找素材摆位置」，
  // 它才会拿图去量桌子高低、判断垃圾堆在哪一侧 —— 这正是用户要的
  // 「给它场景参考，让它生成场景参考和道具参考」。
  const refs = segmentRefs(project, shots)
  if (refs.length) {
    lines.push(`【参考图】附了 ${refs.length} 张这一段已有的画面参考（分镜图/场景图）。`)
    lines.push('这些图是美术基准，不是要你复刻的画面：照着图里**已有的陈设、比例、光线方向**去找最接近的模型摆进场景，让真实三维场景和它看起来是同一个地方。')
    lines.push('图里出现过的陈设和道具（桌子、椅子、垃圾堆、街灯…）都要在场景里摆出来；图里没有的多余东西不要加。')
  }

  // 角色：名字 + 外观描述（Agent 要按描述去库里找模型）
  const cast = castWithSpots(project, shots, TEMPLATE_RADIUS)
  const rawPos = rawPositions(project, shots)
  if (cast.length) {
    const roster = cast.map((person) => {
      const asset = (project.assets || []).find((a) => a.kind === 'character' && a.name === person.name)
      const look = clipLook(asset?.visualDescription || asset?.description || '')
      // 【用原始方位词，不要用坐标反推】`describeSpot(spot)` 只知道自己算出来的
      // x/z，反推回来永远是「画面左侧/右侧/中央 + 靠前/靠后」这九种之一。
      // 而 staging 里写的原话可能是「画面右侧前景」「画面中央垃圾堆上」——
      // 后者带出了「垃圾堆」这个必须一起摆的参照物。给 Agent 看原话，
      // 它才知道该在旁边摆一坨垃圾、而不是把人凭空放在空地。
      const spot = rawPos.get(person.name) || (person.spot ? describeSpot(person.spot) : '')
      const bits = [person.name, look ? `（${look}）` : '', spot ? `站位：${spot}` : '']
      return bits.filter(Boolean).join(' ')
    })
    lines.push(`【角色】${roster.join('；')}`)
  }

  // 逐镜调度：staging.entries 里已经写好了「谁 / 在第几秒 / 在画面哪 / 干什么」。
  // 这是工作台里人写下的结构化数据，**比模型从描述文字里猜走位准得多**，
  // 也是「场景和人物对得上剧本」最直接的依据。
  const beats = stagingBeats(project, shots)
  if (beats.length) {
    lines.push('')
    lines.push('【逐镜调度】（镜号 · 人物/道具在构图里的位置 · 动作）')
    lines.push(...beats)
  }

  // 需要出现在画面里的道具：staging 里登记成 prop/scene 的条目。
  // 「垃圾堆」「垃圾桶」这些是场景的关键锚点，不告诉 Agent，它不会自己摆。
  const props = stagingProps(project, shots)
  if (props.length) lines.push(`【道具】${props.join('、')}`)

  lines.push('')
  lines.push('【剧本】')
  for (const [index, shot] of shots.entries()) {
    const action = (shot.description || '').trim()
    const camera = (shot.camera || '').trim()
    lines.push(`${index + 1}. ${action}${camera ? `（${camera}）` : ''}`)
    for (const raw of String(shot.dialogue || '').split(/\r?\n/)) {
      const line = raw.trim()
      if (line) lines.push(`   ${line}`)
    }
  }

  lines.push('')
  lines.push('要求：')
  lines.push('1. 场景里的家具陈设要符合上面的地点和时代；按剧本的日夜布光。')
  lines.push('2. 每个角色都要有对应的人或生物模型（按外观描述去素材库里找，找最接近的），站在上面写的位置上。')
  lines.push('3. 最后按台词排出机位。')
  // 【必须说清：这是预演这一场戏，不是套模板做演示】
  // 实测（deepseek-v4-pro 跑「深夜写字楼」）栽在这里：办公室模板自带
  // 14 个「同事 1–6 / 职员 1–8」把工位全占了，Agent 想让林浩坐下却发现
  // 「工位附近的座位都有人」，只好让他站着 —— 剧本写的是他坐在工位上敲键盘。
  // 模板的演示人群对一场戏来说是**干扰**，得让它知道可以清掉。
  lines.push('4. 如果套用布景模板，模板自带的路人/同事/职员是演示用的，不是这场戏的角色：先清掉他们，只保留上面列出的角色，把座位、工位这类位置让给剧本里的人。')

  // 【必须给「什么时候停手」的判据】
  // 实测 v92：模型收到需求后连着搜了 5 次素材（笔记本 / 鼠类 / 动物 1320 条…），
  // 越搜越发散，最后**一次 stageAct 都没调**就结束了对话，场景 objects 仍是 0。
  // 它不是不会搭，是陷入了「再找找有没有更合适的模型」的死循环 ——
  // 而素材库有 8 万条，永远能搜出「可能更像」的东西。
  // 所以明确告诉它：这个库是风格化的，不存在完美匹配，搜两次就用手上的。
  lines.push('5. 素材库是风格化模型库，**不存在完全匹配的模型**：同一个东西搜两次还找不到更贴切的，就直接用手上最接近的那个，别继续找。先把场景、人、机位都摆出来，比找「最像的模型」重要得多。')
  lines.push('6. 收尾时确认三件事都做了：场景里有符合地点的陈设、剧本里的角色都站在该在的位置上、按台词排了机位。缺哪件就补哪件，三件齐了再回话。')

  return lines.join('\n')
}

/** 坐标 → 人话，喂给 Agent 时它更容易理解「在画面左边还是右边」。 */
function describeSpot(spot: Spot): string {
  const side = spot.x < -0.5 ? '画面左侧' : spot.x > 0.5 ? '画面右侧' : '画面中央'
  const depth = spot.z > 0.3 ? '靠前（近景）' : spot.z < -0.3 ? '靠后（远景）' : ''
  return [side, depth].filter(Boolean).join('，')
}

/**
 * 收短角色外观描述，但**不切断词**。
 *
 * 原来是 `look.slice(0, 60)`，实测切出来是
 * 「…见人要跑），愿提携新来的。profi」—— 半截英文就这样摆在 Agent 面前。
 * 它要靠这段去素材库里找模型（「浑身灰毛、细爪」→ 老鼠），
 * 一句断在中间的描述比没有更糟：容易把它引到别的物种上。
 *
 * 所以按标点收敛：能整句收下就整句，超了就在最后一个句读处断。
 */
function clipLook(text: string, limit = 120): string {
  const value = String(text || '').replace(/\s+/g, ' ').trim()
  if (value.length <= limit) return value
  const head = value.slice(0, limit)
  // 句读优先，其次逗号，实在没有就硬断（但至少是完整字符，不会切到半个词）。
  const cut = Math.max(
    head.lastIndexOf('。'),
    head.lastIndexOf('；'),
    head.lastIndexOf('，'),
    head.lastIndexOf('、'),
    head.lastIndexOf(' '),
  )
  return cut > limit * 0.4 ? head.slice(0, cut) : head
}

/**
 * 每个角色在剧本里写下的**原始**构图方位（不是坐标反推的）。
 *
 * `castWithSpots` 已经把方位算成了坐标，但坐标再反推回文字只剩九种说法，
 * 会把「画面中央垃圾堆上」这种带参照物的信息抹平。给 Agent 看原话。
 */
function rawPositions(project: Project, shots: Shot[]): Map<string, string> {
  const nameOf = new Map<string, string>()
  for (const asset of project.assets || []) {
    if (asset.kind === 'character' && asset.id) nameOf.set(asset.id, asset.name)
  }
  const weight = (position: string) =>
    (/左|右/.test(position) ? 2 : 0) + (/前景|背景|后景|偏下/.test(position) ? 2 : 0)
  const best = new Map<string, string>()
  for (const shot of shots) {
    for (const entry of shot.staging?.entries || []) {
      const name = nameOf.get(entry.assetId)
      if (!name) continue
      const position = String(entry.position || '').trim()
      if (!position) continue
      const prev = best.get(name)
      if (!prev || weight(position) >= weight(prev)) best.set(name, position)
    }
  }
  return best
}

/**
 * 逐镜调度：把 `staging.entries` 翻成「第几镜 · 谁在哪 · 干什么」。
 *
 * 这是整份 prompt 里信息密度最高的一段：方位和动作都是人在工作台里
 * 逐镜标好的，不是从描述文字里猜的。Agent 有了它才知道
 * 「林浩在画面中央垃圾堆上，咬牙切齿地挺直腰板」该摆成什么样。
 */
function stagingBeats(project: Project, shots: Shot[]): string[] {
  const nameOf = new Map<string, string>()
  for (const asset of project.assets || []) if (asset.id) nameOf.set(asset.id, asset.name)

  const out: string[] = []
  for (const [index, shot] of shots.entries()) {
    const entries = shot.staging?.entries || []
    if (!entries.length) continue
    const parts: string[] = []
    for (const entry of entries) {
      const name = nameOf.get(entry.assetId) || entry.assetId
      const position = String(entry.position || '').trim()
      const action = String(entry.action || '').trim()
      const bits = [name, position ? `在${position}` : '', action].filter(Boolean)
      if (bits.length) parts.push(bits.join('，'))
    }
    // 台词也挂到对应镜上，Agent 排机位时要知道哪一镜谁在说话。
    const speech = (shot.staging?.speech || [])
      .map((cue) => `${cue.speaker ? `${cue.speaker}：` : ''}${String(cue.text || '').trim()}`)
      .filter((line) => line.replace(/：$/, '').trim())
    if (parts.length || speech.length) {
      const pieces = [parts.join('；'), speech.length ? `台词（${speech.join(' / ')}）` : ''].filter(Boolean)
      out.push(`第${index + 1}镜：${pieces.join(' · ')}`)
    }
  }
  return out
}

/** 需要在画面里出现的道具/场景锚点（staging 里登记成 prop/scene 的条目名）。 */
function stagingProps(project: Project, shots: Shot[]): string[] {
  const kindOf = new Map<string, string>()
  const nameOf = new Map<string, string>()
  for (const asset of project.assets || []) {
    if (!asset.id) continue
    nameOf.set(asset.id, asset.name)
    kindOf.set(asset.id, asset.kind)
  }
  const seen = new Set<string>()
  for (const shot of shots) {
    for (const entry of shot.staging?.entries || []) {
      const kind = kindOf.get(entry.assetId)
      if (kind !== 'prop' && kind !== 'scene') continue
      const name = nameOf.get(entry.assetId)
      if (name) seen.add(name)
    }
  }
  return [...seen]
}

/**
 * 规则兜底：Agent 不可用时（没配模型 / 旧插件）才走这里。
 *
 * 它只能搭出「一套家具 + 几个胶囊人」，**对不上剧本**，但至少有个
 * 空间关系能看。面板上会明确标成「白模」而不是「真实布景」。
 */
export function buildRulePlan(
  episode: Episode,
  project: Project,
  shots: Shot[],
): PrevisPlan {
  if (!shots.length) return { summary: '', steps: [], route: 'engine' }

  const text = shots.map(shotText).join('\n')
  const time = segmentTime(episode, shots)
  const template = pickTemplate(text)

  if (!template) {
    return { summary: previsSummary(episode, project, shots), steps: [], route: 'boxes' }
  }

  const steps: PrevisStep[] = []

  steps.push({
    tool: 'editorSetTemplate',
    args: { template },
    note: `搭布景「${template}」`,
  })

  const speakers = scriptSpeakers(shots)
  const cast = settleSpots(
    spreadSpots(castWithSpots(project, shots, TEMPLATE_RADIUS), TEMPLATE_RADIUS * 0.7),
    TEMPLATE_RADIUS,
  )
  faceEachOther(cast)
  if (cast.length) {
    const picked = cast.slice(0, 4)
    steps.push({
      tool: 'editorAddAssets',
      args: {
        items: picked.map((person) => ({
          asset: 'person',
          name: person.name,
          ...(person.spot
            ? {
                position: { x: round2(person.spot.x), z: round2(person.spot.z) },
                ...(person.spot.rotation ? { rotation: person.spot.rotation } : {}),
              }
            : {}),
        })),
      },
      note: `按剧本走位摆 ${picked.map((p) => p.name).join('、')}`,
    })
  }

  steps.push({
    tool: 'editorWorld',
    args: { mood: MOOD[time] },
    note: `光线设为${timeName(time)}`,
  })

  if (speakers.length >= 2) {
    steps.push({
      tool: 'editorAutoCoverage',
      args: { script: toPrevisScript(episode, project, shots), pace: 1 },
      note: `按 ${speakers.length} 个角色的对白排分镜`,
    })
  }

  return { summary: previsSummary(episode, project, shots), steps, route: 'engine' }
}

/**
 * 构图方位 → 场景平面坐标。
 *
 * ## 为什么必须做这件事
 *
 * 之前 `editorAddAssets` **一个位置都没传**，引擎就把所有人物摆在
 * 「画面中央附近的空地」—— 全叠在一起，跟剧本写的走位毫无关系。
 * 用户看到的就是「场景和位置一片乱」。
 *
 * 而我们的数据里其实一直有位置：`shot.staging.entries[].position`
 * 写着「画面中央」「画面左侧垃圾桶后」「画面右侧前景」——
 * 那是**构图方位**，正是导演台上该摆的地方。
 *
 * ## 换算方式
 *
 * 以布景中心为原点，相机惯例看向 -Z（场景前方朝镜头）：
 *
 *   画面左侧 → x < 0        画面右侧 → x > 0
 *   前景     → z 更靠镜头    背景     → z 更远
 *   中央     → 靠近原点      偏左/偏右 → 同侧小偏移
 *
 * 半径按布景尺度取，人物之间留出对话距离（约 1.6 米），
 * 否则两个人在画面里会粘成一个。高度交给引擎按重力落地。
 */
interface Spot {
  x: number
  z: number
  /** 面朝角度（度）。对谈的两人要相向而立。 */
  rotation: number
}

/**
 * 解析一个构图方位词 → 平面坐标。
 *
 * @param radius 布景半宽（米），决定左右能站多远
 *
 * 认不出来的方位（比如「画面上方」这种俯拍提示、或者空值）返回 `undefined`，
 * 交给调用方决定是排开还是放弃 —— 不猜。
 */
function spotOf(position: string, radius: number): Spot | undefined {
  const text = String(position || '').trim()
  if (!text) return undefined

  // 纵向：前景靠近镜头（z 正），背景推远（z 负）
  const front = /前景|前侧|近处/.test(text)
  const back = /背景|后景|远处|后方/.test(text)

  // 横向：左右是最强的构图信号
  let x = 0
  let side: -1 | 0 | 1 = 0
  if (/左/.test(text)) { side = -1; x = -radius }
  else if (/右/.test(text)) { side = 1; x = radius }

  // 「中央偏左 / 中央偏右」：有中央又有左右，取半幅
  if (side && /中央|中间/.test(text)) x = side * radius * 0.5

  // 「画面上方 / 画面中央偏下」这类只有纵深的提示：
  // 上方在构图上通常指更高的位置，场景里靠引擎落地，不给额外位移；
  // 但「偏下」往往意味着更靠近镜头，按前景处理。
  if (/偏下/.test(text) && side === 0) return { x: 0, z: radius * 0.35, rotation: 0 }

  // 纯「中央」没有任何左右标记
  if (!side && !front && !back && !/中央|中间|上方|偏下/.test(text)) return undefined

  let z = 0
  if (front) z = radius * 0.45
  else if (back) z = -radius * 0.45

  // 「画面中央」不能真的放在 (0,0)：布景模板的正中央通常是主家具
  // （办公桌、柜台、垃圾堆），人站上去就是穿模。往镜头方向让开一点，
  // 既保留「居中」的构图意图，又不和布景打架。
  if (!side && !z) z = radius * 0.25

  return { x, z, rotation: 0 }
}

/**
 * 从一段剧本里读出每个人的站位。
 *
 * 数据源优先 `staging.entries`（工作台已经在用的结构化出场安排，
 * 带 assetId + position 构图方位）；没有结构化位置时，才退回
 * 「按台词顺序把说话人排开」—— 那只是保底，不代表真实走位。
 *
 * ## 同一个人出现多次时怎么取
 *
 * 一段戏里同一个人会被写好几条（多镜、多段动作），方位从
 * 「画面中央」一路变成「画面右侧前景」。这时不能简单取第一条 ——
 * 「中央」信息量最低，会把有纵深的走位抹平成原点。
 *
 * 所以按**信息量**取：带左/右/前景/背景的优先，等分时取靠后的
 * （越靠后的镜头越接近这段戏的落幅，构图通常已经稳定）。
 */
function castWithSpots(
  project: Project,
  shots: Shot[],
  radius: number,
): { name: string; spot?: Spot }[] {
  const nameOf = new Map<string, string>()
  for (const asset of project.assets || []) {
    if (asset.kind === 'character' && asset.id) nameOf.set(asset.id, asset.name)
  }

  /** 方位词的信息量：带左右/纵深的分更高，「画面中央」最低 */
  const weight = (position: string) =>
    (/左|右/.test(position) ? 2 : 0) + (/前景|背景|后景|偏下/.test(position) ? 2 : 0)

  const best = new Map<string, { position: string; order: number }>()
  let order = 0
  for (const shot of shots) {
    for (const entry of shot.staging?.entries || []) {
      const name = nameOf.get(entry.assetId)
      // 只收「角色」：道具/场景的 assetId 不在 nameOf 里，自然被过滤掉。
      if (!name) continue
      order++
      const position = String(entry.position || '').trim()
      const current = best.get(name)
      if (!current) {
        best.set(name, { position, order })
        continue
      }
      const nextWeight = weight(position)
      const prevWeight = weight(current.position)
      if (nextWeight > prevWeight || (nextWeight === prevWeight && order > current.order)) {
        best.set(name, { position, order })
      }
    }
  }

  const out: { name: string; spot?: Spot }[] = []
  for (const [name, picked] of best) out.push({ name, spot: spotOf(picked.position, radius) })

  // 有台词但 staging 里没有的人（比如刚写的角色）补进来，位置留空
  const seen = new Set(out.map((p) => p.name))
  for (const name of scriptSpeakers(shots)) {
    if (seen.has(name)) continue
    seen.add(name)
    out.push({ name, spot: undefined })
  }

  // 完全没有结构化数据时的保底：按「已登记角色名出现在剧本里」找
  if (!out.length) {
    for (const name of castNames(project, shots)) out.push({ name, spot: undefined })
  }

  return out
}

/**
 * 给没有方位的人排个位：按左右交替分开，至少别叠在同一点。
 *
 * 为什么需要：`staging` 只标了主要人物，配角常常没有 position。
 * 全丢在原点会变成一个肉团，看起来比不摆还糟。
 * 这里只做**均分**，不假装知道真实走位。
 */
function spreadSpots(cast: { name: string; spot?: Spot }[], radius: number) {
  const missing = cast.filter((c) => !c.spot)
  if (!missing.length) return cast
  const step = (radius * 2) / Math.max(missing.length, 1)
  missing.forEach((person, index) => {
    person.spot = {
      x: -radius + step * (index + 0.5),
      z: radius * 0.3,
      rotation: 0,
    }
  })
  return cast
}

/**
 * 所有人统一做一次落点体检。
 *
 * 两个真实问题：
 *
 * ① **两侧分立的人 z 都是 0**，会正好站在布景中轴线上，
 *    而中轴上通常是主家具（柜台、隔断、垃圾堆）—— 人嵌进家具里。
 * ② 单人镜头没什么好避让的，但也不该和中央的布景重叠。
 *
 * 所以：左/右分立时给一点前后差（交错站位，也是过肩构图的基础）；
 * 重合的落点强行推开。
 */
function settleSpots(cast: { name: string; spot?: Spot }[], radius: number) {
  const placed = cast.filter((c): c is { name: string; spot: Spot } => !!c.spot)

  // 中轴上的人交错前后：左侧靠后、右侧靠前，形成自然的对话斜线
  const onAxis = placed.filter((c) => Math.abs(c.spot.z) < 0.01)
  for (const [index, person] of onAxis.entries()) {
    person.spot.z = (index % 2 === 0 ? -1 : 1) * radius * 0.3
  }

  // 落点重合：逐个推开到不同象限
  const used = new Set<string>()
  for (const person of placed) {
    let key = `${person.spot.x},${person.spot.z}`
    if (!used.has(key)) { used.add(key); continue }
    for (const [dx, dz] of [[0, radius * 0.4], [radius * 0.4, 0], [0, -radius * 0.4], [-radius * 0.4, 0]] as const) {
      const next = `${round2(person.spot.x + dx)},${round2(person.spot.z + dz)}`
      if (!used.has(next)) {
        person.spot.x = round2(person.spot.x + dx)
        person.spot.z = round2(person.spot.z + dz)
        key = next
        break
      }
    }
    used.add(key)
  }
  return cast
}

/**
 * 让面对面的人相向而立。
 *
 * 胶囊人默认朝向 +Z。两人对谈时若都朝 +Z，画面上就是一个看镜头、
 * 一个后脑勺 —— 正反打全废。这里按 x 的相对位置互相转向。
 */
function faceEachOther(cast: { name: string; spot?: Spot }[]) {
  const placed = cast.filter((c) => c.spot)
  if (placed.length < 2) return cast
  for (const person of placed) {
    const others = placed.filter((o) => o !== person)
    // 找最近的那一个作为对谈对象
    let nearest = others[0]!
    let best = Infinity
    for (const other of others) {
      const d = Math.hypot(other.spot!.x - person.spot!.x, other.spot!.z - person.spot!.z)
      if (d < best) { best = d; nearest = other }
    }
    const dx = nearest.spot!.x - person.spot!.x
    const dz = nearest.spot!.z - person.spot!.z
    if (Math.hypot(dx, dz) < 0.001) continue
    // atan2(dx, dz) 得到「朝对方」的偏航角（度），胶囊人前方是 +Z
    person.spot!.rotation = Math.round((Math.atan2(dx, dz) * 180) / Math.PI)
  }
  return cast
}
function castNames(project: Project, shots: Shot[]): string[] {
  const names: string[] = []
  const text = shots.map(shotText).join('\n')
  const known = (project.assets || [])
    .filter((a) => a.kind === 'character')
    .map((a) => a.name)
    .filter(Boolean)
  for (const shot of shots) for (const name of castOf(shot, known)) if (!names.includes(name)) names.push(name)
  if (names.length) return names
  return known.filter((name) => text.includes(name))
}

/**
 * 数剧本里「真正说话的人」。
 *
 * 只认 `角色：台词` 这种带标签的行，且排除旁白/画外音 —— 引擎的
 * `coverScript` 也不把旁白算作主体（旁白只会切全景）。
 */
function scriptSpeakers(shots: Shot[]): string[] {
  const names: string[] = []
  const NARRATOR = /^(旁白|画外音|解说|字幕|OS|VO|V\.O\.)$/i
  for (const shot of shots) {
    for (const raw of String(shot.dialogue || '').split(/\r?\n/)) {
      const m = raw.trim().match(/^([^：:]{1,20})[：:]\s*\S/)
      if (!m) continue
      // 「旁白（生气）」这类带括号注释的也要归到旁白
      const name = m[1]!.replace(/[（(].*$/, '').trim()
      if (!name || NARRATOR.test(name)) continue
      if (!names.includes(name)) names.push(name)
    }
  }
  return names
}

/** 时间 → 场次标题里的日/夜标记（引擎按它挑日夜预设）。 */
const TIME_TAG: Record<TimeOfDay, string> = { day: '日', sunset: '黄昏', night: '夜' }

/**
 * 分段剧本 → 引擎原生预演用的剧本文字。
 *
 * ## 为什么要把结构化镜头再拼回文字
 *
 * 引擎的 `editorPrevisScript` 只吃文字剧本（它自己的解析器认
 * 「场次标题 / 角色：台词 / （动作行）」这套格式）。而工作台里存的是
 * 结构化 `Shot[]`。所以这里做一次**反向序列化**：把镜头重新拼成
 * 引擎解析器能读懂的样子，剩下的（挑布景、摆人、分镜、挡避让、
 * 活动墙）全部交给引擎 —— 那些是它积累的 40+ 套真实布景，
 * 自己实现只会退化成盒体。
 *
 * ## 输出格式（每一行都有用处，别随手改）
 *
 * ```text
 * 场景：办公室 夜 内          ← matchSetTemplate 认地点、moodFromHeading 认日夜
 * （林浩面色惨白地盯着屏幕）    ← 括号行是动作说明，不占台词
 * 林浩：改完这版我就回家       ← parseDialogue 认「角色：台词」，据此切分镜
 * ```
 *
 * 注意：
 * - **场次标题只写一行**，写在最前面。`firstScene()` 会按标题切场，
 *   出现多个标题会被当成「多场剧本，只做第一场」，后面的镜头全丢。
 * - 旁白保留成 `旁白：…`。引擎对旁白/画外音的处理是「切全景」，
 *   这正是旁白该有的镜头。
 * - 没有台词的镜头写成括号动作行，否则它会被当成一句无名台词。
 */
export function toPrevisScript(episode: Episode, project: Project, shots: Shot[]): string {
  if (!shots.length) return ''

  const text = shots.map(shotText).join('\n')
  const place = pickPlace(text)
  const time = segmentTime(episode, shots)
  const lines: string[] = []

  // 场次标题：地点 + 日夜 + 内外。引擎靠这一行挑布景和光照预设。
  const indoor = place.wall !== null
  lines.push(`场景：${placeName(place.key)} ${TIME_TAG[time]} ${indoor ? '内' : '外'}`)

  // 集数标题当补充说明（有的模板靠「集/场」关键词切场，这里不另起标题）
  const title = (episode.title || project.title || '').trim()
  if (title) lines.push(`（${title}）`)

  for (const shot of shots) {
    const action = (shot.description || '').trim()
    if (action) lines.push(`（${action}）`)

    // 台词可能有多行、多个角色，逐行拆开分别成句（引擎按句切镜）。
    for (const raw of String(shot.dialogue || '').split(/\r?\n/)) {
      const line = raw.trim()
      if (!line) continue
      lines.push(line)
    }
  }

  return lines.join('\n')
}

/**
 * 这个分段适不适合交给引擎原生预演。
 *
 * 【为什么需要这个判断】引擎只有 40+ 套「室内/街市」布景，没有林地、
 * 海边、旷野这类自然景。硬套模板会把「森林里的追逐」搭成「现代街道」——
 * 比白模更误导人。所以先问一句：这套剧本的地点在引擎模板覆盖范围内吗？
 *
 * 判据只看地点，不看有没有台词：单人或纯旁白的戏引擎照样能搭景，
 * 只是不排分镜（这一点在 `buildPrevisPlan` 里已按说话人数处理）。
 */
export function canPrevis(episode: Episode, project: Project, shots: Shot[]): boolean {
  if (!shots.length) return false
  const text = shots.map(shotText).join('\n')
  return pickTemplate(text) !== null
}

/** 一段剧本的「一行摘要」，给面板标题用；不跑任何工具。 */
export function previsSummary(episode: Episode, project: Project, shots: Shot[]): string {
  const script = describeSegment(episode, project, shots)
  const parts = [
    `${script.shots} 镜 / ${script.duration}s`,
    `${placeName(script.place)} · ${timeName(script.time)}`,
  ]
  if (script.cast.length) parts.push(script.cast.slice(0, 4).join('、'))
  return parts.join(' · ')
}

// ---------------------------------------------------------------------------
// 导出分段脚本
// ---------------------------------------------------------------------------

/**
 * 把一个分段整理成**可以直接用的拍摄脚本**（纯文本）。
 *
 * ## 为什么是纯文本而不是图片/PDF
 *
 * 用户说的是「导出分段脚本，然后用到对应的分段里面」—— 他要把这段脚本
 * 拿去喂别的工具（AI 出图、发给同事、贴到别的软件里）。纯文本能复制、
 * 能粘、能被任何模型直接读懂；截图反而要多一步 OCR。
 *
 * ## 格式为什么长这样
 *
 * 学的是行业里通用的分镜脚本表：一行一镜，镜头号 / 时长 / 画面 / 运镜 /
 * 台词，最后附角色与道具清单。这种结构人和模型都读得顺 ——
 * 模型看到「镜 3 · 4s / 画面：… / 运镜：… / 台词：…」就知道该怎么出图。
 *
 * ## 什么不写进来
 *
 * 不写素材 id、不写坐标、不写引擎字段名。那些是本项目的内部结构，
 * 用户拿去别处完全没用，还会让文本变得难读。
 */
export function buildSegmentScript(
  episode: Episode,
  project: Project,
  shots: Shot[],
  segmentIndex: number,
): string {
  const script = describeSegment(episode, project, shots)
  const lines: string[] = []

  const title = [project.title, episode.title, `段 ${segmentIndex + 1}`].filter(Boolean).join(' · ')
  lines.push(`# ${title}`)
  lines.push('')

  // 场次头：地点 / 日夜 / 内外 / 总时长。开拍前必须知道的信息。
  const place = pickPlace(shots.map(shotText).join('\n'))
  const indoor = place.wall !== null
  lines.push(`【场次】${placeName(script.place)}，${timeName(script.time)}，${indoor ? '内景' : '外景'}`)
  lines.push(`【本段】${script.shots} 镜 · ${Math.round(script.duration)} 秒`)

  if (script.cast.length) lines.push(`【角色】${script.cast.join('、')}`)

  const props = stagingProps(project, shots)
  if (props.length) lines.push(`【道具/陈设】${props.join('、')}`)

  const lighting = shots.map((s) => s.staging?.lighting).find((v) => typeof v === 'string' && v.trim())
  if (lighting) lines.push(`【光线】${lighting}`)

  lines.push('')
  lines.push('## 分镜')
  lines.push('')

  const nameOf = new Map<string, string>()
  for (const asset of project.assets || []) if (asset.id) nameOf.set(asset.id, asset.name)

  for (const [index, shot] of shots.entries()) {
    const action = (shot.description || '').trim()
    const camera = (shot.camera || '').trim()
    const duration = Number(shot.duration) || 0
    lines.push(`镜 ${index + 1} · ${duration}s`)

    lines.push(`　画面：${action || '（未写画面描述）'}`)
    if (camera) lines.push(`　运镜：${camera}`)
    // transition 既可能是字符串，也可能是 {type, duration} —— 直接 String()
    // 会写出「[object Object]」，导出的脚本里出现这种垃圾很扎眼。
    const transition = transitionText(shot.transition)
    if (transition) lines.push(`　转场：${transition}`)

    // 走位：人在哪、在干什么。这是「同一个镜头的画面细节」，不能并到台词里。
    const staging = shot.staging?.entries || []
    if (staging.length) {
      const parts = staging.map((entry) => {
        const name = nameOf.get(entry.assetId) || entry.assetId
        const bits = [name, String(entry.position || '').trim(), String(entry.action || '').trim()].filter(Boolean)
        return bits.join('，')
      })
      lines.push(`　走位：${parts.join('；')}`)
    }

    // 台词逐行写，保留原有换行 —— 台词的行内停顿是有意义的。
    const dialogue = String(shot.dialogue || '')
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean)
    for (const line of dialogue) lines.push(`　台词：${line}`)
    lines.push('')
  }

  // 收尾给个「怎么用」的提示。用户导出后通常直接贴进别的模型，
  // 一句话说明能让它照着这个结构出图，而不是重新编一个故事。
  lines.push('---')
  lines.push('（本脚本按镜拆分，可直接用于出图/配音/剪辑。请保持镜头顺序、时长与台词不改。）')

  return lines.join('\n')
}

/**
 * 导出文件名。
 *
 * 带项目/集/段，用户一次导出多段也不会互相覆盖；冒号斜杠这类字符
 * 在 Windows 上非法（下载会变成 `_`），统一换成中划线。
 */
export function segmentScriptName(project: Project, episode: Episode, segmentIndex: number): string {
  const raw = [project.title, episode.title, `段${segmentIndex + 1}`, '脚本'].filter(Boolean).join('-')
  return `${raw.replace(/[\\/:*?"<>|]/g, '-')}.txt`
}

/** 转场 → 可读文本。`{type:'淡入', duration:0.5}` 要写成「淡入 0.5s」。 */
function transitionText(value: Shot['transition']): string {
  if (!value) return ''
  if (typeof value === 'string') return value.trim()
  const type = String(value.type || '').trim()
  const duration = Number(value.duration)
  if (!type) return ''
  return Number.isFinite(duration) && duration > 0 ? `${type} ${duration}s` : type
}