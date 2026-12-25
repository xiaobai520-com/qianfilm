/**
 * 亮色主题生成器（构建期 PostCSS 插件）
 *
 * ## 为什么用生成器而不是手写覆盖层
 * styles/original/*.css 是原项目设计稿快照（只读约定），全站约 1500 处颜色是硬编码
 * 字面量，手写亮色覆盖层必然漏项、也无法随主题演进维护。这里在构建期机械派生：
 * 对每条含颜色的规则，**克隆一份**并加上 `html[data-theme="light"]` 前缀。
 *
 * ## 暗色零风险
 * 插件只 `rule.after(clone)`，不修改任何既有声明。data-theme 不是 light 时，
 * 渲染结果与改造前逐像素一致。
 *
 * ## 克隆体优先级
 * 克隆体 = 原选择器 + 1 个属性选择器，特异性恒高一级；克隆体紧跟原规则之后，
 * 因此同文件内的覆盖顺序完全不变。少数被更高特异性压住的点在
 * styles/theme-light.css 里手工兜底。
 *
 * ## 映射策略（关键：不是简单反色）
 *
 * 规则分两类：
 *
 * ① 芯片（chip）—— 规则自带「亮实底」或「彩色渐变底」，整体保持原样
 *    判定：自身声明的 background 里有彩色色值（chroma>0.13）或亮色色值（L>=85），
 *    实底与渐变都算。例如 `.btn.primary{background:#60a5fa;color:#0c1826}`、
 *    蓝色渐变主按钮 `.pl-btn.mint{background:linear-gradient(135deg,#8cc0ff,#5a92e8)}`、
 *    弹窗里 `background:#e9e9e9;color:#1a1a1a` 的浅色按钮、绿色 badge 的深绿底。
 *    这类是界面的「反相小块」，翻过来就毁了（白底深字会变成黑底灰字）。
 *    → 全部颜色原样保留。
 *
 *    注意渐变必须纳入判定。早期只看实底，导致蓝色渐变按钮「底保留、字翻深」，
 *    亮色下变成深灰字压亮蓝底（实测 1.07~1.67），主按钮与头像字全部糊掉。
 *
 * ② 普通规则 —— 深底或透明底，逐色映射
 *    中性色按属性分三档，因为暗色 UI 的层级在亮色下并不对称：
 *      - 底色 bg : L' = 100 - 0.90L    （层级 82~96，保留「底→面→浮层」的层次）
 *      - 边框 line: L' = 100 - 0.62L    （层级 79~96，暗色边框翻过来会过重）
 *      - 文字 ink : L' = clamp(100-L, 6, 44)（压到深灰区间，保证浅底可读）
 *    彩色：底色/边框保持原色（色块在亮色界面里依然成立），文字压深到 [12,46]。
 *    半透明白 = 「暗底提亮」→ 改成品红灰压暗；纯黑半透明 = 遮罩/黑边 → 保留。
 *    纯黑实底 = 视频黑边/媒体容器 → 保留。
 *
 * ## 必须绕开的东西
 * - mask-*：靠黑白色阶表达透明度，映射即废。
 * - url(...) 内部：`url(#fragment)`、`url(data:image/svg+xml,...#fff...)` 里的 # 不是颜色。
 * - @keyframes / @font-face 里的帧与字体描述符。
 */

const SCOPE = 'html[data-theme="light"]'

const SKIP_PROPS = new Set([
  'mask',
  'mask-image',
  'mask-position',
  '-webkit-mask',
  '-webkit-mask-image',
])

const COLOR_PROPS = new Set([
  'color',
  'caret-color',
  '-webkit-text-fill-color',
  'text-decoration-color',
  'text-emphasis-color',
  'accent-color',
  'background',
  'background-color',
  'background-image',
  'border',
  'border-color',
  'border-top',
  'border-right',
  'border-bottom',
  'border-left',
  'border-top-color',
  'border-right-color',
  'border-bottom-color',
  'border-left-color',
  'outline',
  'outline-color',
  'box-shadow',
  'text-shadow',
  'filter',
  'fill',
  'stroke',
  'column-rule',
  'column-rule-color',
])

const INK_PROPS = new Set([
  'color',
  'caret-color',
  '-webkit-text-fill-color',
  'text-decoration-color',
  'text-emphasis-color',
  'fill',
  'stroke',
])

const FUNC_RE = /rgba?\(\s*[0-9.]+%?\s*[,\s]\s*[0-9.]+%?\s*[,\s]\s*[0-9.]+%?\s*(?:[,/]\s*[0-9.]+%?\s*)?\)/g
const HEX_RE = /#([0-9a-fA-F]{8}|[0-9a-fA-F]{6}|[0-9a-fA-F]{4}|[0-9a-fA-F]{3})(?![0-9a-zA-Z_-])/g

/* ------------------------------------------------------------------ 颜色工具 */

const clamp = (v, lo, hi) => (v < lo ? lo : v > hi ? hi : v)
const hx = (n) => clamp(Math.round(n), 0, 255).toString(16).padStart(2, '0')

function parseHex(h) {
  let s = h
  let a = 1
  if (s.length === 4) {
    a = parseInt(s[3] + s[3], 16) / 255
    s = s.slice(0, 3)
  } else if (s.length === 8) {
    a = parseInt(s.slice(6, 8), 16) / 255
    s = s.slice(0, 6)
  }
  if (s.length === 3) s = s[0] + s[0] + s[1] + s[1] + s[2] + s[2]
  return {
    r: parseInt(s.slice(0, 2), 16),
    g: parseInt(s.slice(2, 4), 16),
    b: parseInt(s.slice(4, 6), 16),
    a,
  }
}

function parseFunc(str) {
  const inner = str.slice(str.indexOf('(') + 1, str.lastIndexOf(')'))
  const parts = inner.split(/[,/\s]+/).filter(Boolean)
  const to255 = (x) => (x.endsWith('%') ? (parseFloat(x) / 100) * 255 : parseFloat(x))
  let a = 1
  if (parts[3] !== undefined) {
    a = parts[3].endsWith('%') ? parseFloat(parts[3]) / 100 : parseFloat(parts[3])
  }
  return {
    r: clamp(Math.round(to255(parts[0])), 0, 255),
    g: clamp(Math.round(to255(parts[1])), 0, 255),
    b: clamp(Math.round(to255(parts[2])), 0, 255),
    a: clamp(a, 0, 1),
  }
}

function toHsl({ r, g, b }) {
  const R = r / 255
  const G = g / 255
  const B = b / 255
  const max = Math.max(R, G, B)
  const min = Math.min(R, G, B)
  const l = (max + min) / 2
  let h = 0
  let s = 0
  if (max !== min) {
    const d = max - min
    s = l > 0.5 ? d / (2 - max - min) : d / (max + min)
    if (max === R) h = ((G - B) / d + (G < B ? 6 : 0)) / 6
    else if (max === G) h = ((B - R) / d + 2) / 6
    else h = ((R - G) / d + 4) / 6
  }
  return { h: h * 360, s: s * 100, l: l * 100 }
}

function fromHsl(h, s, l) {
  const H = (((h % 360) + 360) % 360) / 360
  const S = clamp(s, 0, 100) / 100
  const L = clamp(l, 0, 100) / 100
  const q = L < 0.5 ? L * (1 + S) : L + S - L * S
  const p = 2 * L - q
  const f = (t) => {
    let x = t
    if (x < 0) x += 1
    if (x > 1) x -= 1
    if (x < 1 / 6) return p + (q - p) * 6 * x
    if (x < 1 / 2) return q
    if (x < 2 / 3) return p + (q - p) * (2 / 3 - x) * 6
    return p
  }
  return {
    r: Math.round(f(H + 1 / 3) * 255),
    g: Math.round(f(H) * 255),
    b: Math.round(f(H - 1 / 3) * 255),
  }
}

function serialize({ r, g, b, a }) {
  if (a === undefined || a >= 0.999) return '#' + hx(r) + hx(g) + hx(b)
  return `rgba(${clamp(Math.round(r), 0, 255)}, ${clamp(Math.round(g), 0, 255)}, ${clamp(Math.round(b), 0, 255)}, ${Math.round(clamp(a, 0, 1) * 1000) / 1000})`
}

const NEUTRAL_S = 26 // 仅用于 hsl 里的辅助判断
const INK_FALLBACK = { r: 17, g: 22, b: 31 }

/**
 * 中性判定：用「绝对色度」(max-min) 而不是 HSL 饱和度。
 *
 * 这是踩过的坑：#04060a 这种极暗蓝黑，HSL 饱和度的分母 (max+min) 很小，
 * 算出来 s≈43%，会被当成「彩色」，于是整页底色不翻转、亮色主题下依旧是黑板。
 * 反过来极亮的 #e8eff8 同理会被算成 s≈53%。
 * 绝对色度对明暗两端都稳定：#04060a → 0.023（中性），#60a5fa → 0.58（彩色）。
 */
const CHROMA_LIMIT = 0.13

function isNeutralColor(c) {
  const { r, g, b } = c
  const chroma = (Math.max(r, g, b) - Math.min(r, g, b)) / 255
  return chroma <= CHROMA_LIMIT
}

/**
 * 纯黑（视频黑边 / 媒体容器）。
 * 只认 r,g,b 全部 <6 的字面量：带一点点冷调的 #04060a 是「页面底色」，必须翻转；
 * 而 <video> 外框那种 #000 才是真的黑边，亮了会很脏。
 */
function isPureBlack(c) {
  return c.r < 6 && c.g < 6 && c.b < 6
}

/**
 * CSS 变量没有属性名可依，只能看变量名猜语义。
 * 猜错的代价很大（--text 若按背景档处理会变成 #c7c7c7 的浅灰，正文直接看不见）。
 */
const VAR_INK = /(text|ink|fg|foreground|content|title|label|caption|hint|placeholder|muted|dim|subtle|strong)/
const VAR_LINE = /(border|line|divider|outline|stroke|rule|separator|edge)/
const VAR_SURFACE = /(bg|background|surface|panel|card|fill|shade|layer|overlay|elevation)/

function varRole(name) {
  const n = name.toLowerCase()
  if (VAR_INK.test(n)) return 'ink'
  if (VAR_LINE.test(n)) return 'line'
  if (VAR_SURFACE.test(n)) return 'surface'
  return 'surface' // 兜底：未知变量按面积最大的底色处理
}

/* ------------------------------------------------------------------ 三档中性 */

/** 底色：压缩翻转，保住「底 → 面 → 浮层」的层次 */
function neutralSurface(c) {
  const { h, s, l } = toHsl(c)
  const nl = clamp(100 - l * 0.9, 78, 97)
  const ns = clamp(s * 0.72, 0, 26)
  return { ...fromHsl(h, ns, nl), a: c.a }
}

/** 边框：更浅的压缩翻转，暗色边框翻过来会过重 */
function neutralLine(c) {
  const { h, s, l } = toHsl(c)
  const nl = clamp(100 - l * 0.62, 74, 96)
  const ns = clamp(s * 0.6, 0, 22)
  return { ...fromHsl(h, ns, nl), a: c.a }
}

/**
 * 文字：压到深灰区间，保证浅底上可读。
 *
 * **本来就是深色的字必须原样保留。**
 * 原公式 clamp(100-l,6,44) 假定「暗色主题的文字一定很亮」，这在绝大多数规则里成立，
 * 但界面里存在少量「深色字 + 亮色/彩色底」的反相小块，例如
 * `.btn.primary{background:var(--accent);color:#25201d}`。
 * #25201d 的 l≈12，套公式得 100-12=88 → clamp 到 44，反而被**翻亮**成灰，
 * 再叠到最后生效的蓝色渐变底上 → 实测 1.59 对比度，「新建第一个角色」直接糊掉。
 * 深字（l<50）翻过来只会更浅，亮底上更糟，所以不翻。
 */
function neutralInk(c) {
  const { h, s, l } = toHsl(c)
  if (l < 50) return { ...c }
  const nl = clamp(100 - l, 6, 44)
  const ns = clamp(s * 0.55, 0, 20)
  return { ...fromHsl(h, ns, nl), a: c.a }
}

/** 彩色文字：保持色相，压深；同样是深色的不翻 */
function chromaInk(c) {
  const { h, s, l } = toHsl(c)
  if (l < 50) return { ...c }
  const nl = clamp(100 - l, 12, 46)
  return { ...fromHsl(h, clamp(s * 0.95, 0, 100), nl), a: c.a }
}

/* ------------------------------------------------------------- 单色映射入口 */

function mapColor(c, prop, chipMode, lockedDark) {
  // 芯片内一律保持；锁定深色底时文字也保持（否则黑底黑字）
  if (chipMode) return c
  if (lockedDark && INK_PROPS.has(prop)) return c

  const { h, s, l } = toHsl(c)
  const neutral = isNeutralColor(c)
  const shadow = /shadow/.test(prop)
  const bg = /^background/.test(prop)
  const ink = INK_PROPS.has(prop)

  /* ---------- 半透明：按「叠加意图」判断，不能按字面 ---------- */
  if (c.a < 0.999) {
    // 纯白叠加 = 在暗底上提亮 → 浅底上改成压暗
    if (neutral && l >= 96) {
      if (shadow) return { ...INK_FALLBACK, a: clamp(c.a * 0.5, 0.03, 0.13) }
      return { ...INK_FALLBACK, a: clamp(c.a * 1.05, 0.02, 0.9) }
    }
    // 纯黑叠加 = 压暗遮罩（弹窗 backdrop、视频黑边）→ 保留；阴影减淡
    if (neutral && l <= 3) {
      if (shadow) return { r: 0, g: 0, b: 0, a: clamp(c.a * 0.4, 0.04, 0.36) }
      return c
    }
    if (shadow) {
      // 彩色光晕在浅底上会糊，整体压淡；中性阴影也减淡
      if (!neutral) return { ...c, a: clamp(c.a * 0.4, 0.05, 1) }
      const n = neutralInk(c)
      return { ...n, a: clamp(c.a * 0.55, 0.04, 1) }
    }
    // 彩色半透明：色块/描边本就在浅底成立，保持
    if (!neutral) return c
    // 中性半透明 → 按属性档位走
    if (ink) return neutralInk(c)
    if (bg) return neutralSurface(c)
    if (l >= 60) return neutralInk(c) // 半透明浅色多用于「弱化的字/图标」
    return neutralLine(c)
  }

  /* ---------- 不透明 ---------- */
  if (neutral) {
    // 纯黑整块 = 视频黑边 / 媒体容器
    if (bg && isPureBlack(c)) return c
    if (ink) return neutralInk(c)
    if (bg) return neutralSurface(c)
    return neutralLine(c)
  }

  // 彩色：色块与描边保持原色（亮色界面里依然成立且更醒目）
  if (ink) return chromaInk(c)
  return c
}

/* ------------------------------------------------------------ 规则级分析 */

/** 从规则声明里取「实底」背景色（忽略渐变与图片） */
function solidBackgrounds(decls) {
  const out = []
  for (const d of decls) {
    if (!/^background(-color)?$/.test(d.prop.toLowerCase())) continue
    if (/gradient|url\(/i.test(d.value)) continue
    const nums = scanColors(d.value)
    if (nums.length !== 1) continue
    const c = toColor(nums[0])
    if (c.a >= 0.55) out.push(c)
  }
  return out
}

/**
 * 规则背景里出现的**所有**色值，含渐变里的每一档。
 *
 * 这里踩过大坑：芯片判定原来只看「实底」（solidBackgrounds 显式跳过 gradient），
 * 于是所有「蓝色渐变主按钮」都不被认定为芯片 ——
 * 背景是彩色的，mapColor 走「彩色保持原色」分支原样留下；
 * 但同一条规则里的 color 走 ink 分支被压成深灰。
 * 结果亮色下变成「深灰字 + 亮蓝底」，实测对比度 1.07~1.67，
 * 主按钮（开始创建 / 新建项目 / + 新建角色）和头像字全部糊掉。
 *
 * 芯片的本质是「界面的反相小块」：它自带一个亮或彩的底，
 * 底和字是一起设计的，必须整条保持。渐变底显然也属于这一类。
 */
function backgroundColors(decls) {
  const out = []
  for (const d of decls) {
    const prop = d.prop.toLowerCase()
    // background-color 也要算：`.create-submit{background:#4c91ee;color:#fff}`
    // 用的是 background 简写，但另一些按钮写的是 background-color，漏了同样会误判。
    if (!/^background(-color)?$/.test(prop)) continue
    if (/url\(/i.test(d.value)) continue // 图片背景没有色值可比
    const nums = scanColors(d.value)
    for (const n of nums) {
      const c = toColor(n)
      if (c.a >= 0.55) out.push(c)
    }
  }
  return out
}

/**
 * 背景完全由 CSS 变量表达（`linear-gradient(120deg, var(--a), var(--b))`），
 * 且同一条规则里的文字是**浅色**（l>=70）—— 典型的「浅字 + 彩色渐变主按钮」。
 *
 * 生成器读不到变量的最终色值，但能确定两件事：底不是透明；字是给彩色底配的。
 * 界面里这么写的基本都是主按钮（首页「开始创作」），文字若被翻深就会压在亮色渐变上。
 * 踩过：该按钮 color:#fff 被翻成 #0f0f0f，叠在亮蓝渐变上对比度 2.85，白字变大黑字。
 * → 按芯片处理，整条保持。
 *
 * 必须同时要求「浅色字」：`.tago-home{--home-card:...}` 这类规则也可能带 var 背景，
 * 若不加这一条就会把变量定义也一起锁住，首页亮色主题直接失效。
 */
function varBgWithLightInk(decls) {
  let hasVarBg = false
  let lightInk = false
  for (const d of decls) {
    const prop = d.prop.toLowerCase()
    if (/^background(-color)?$/.test(prop) && /\bvar\(\s*--/.test(d.value)) hasVarBg = true
    if (INK_PROPS.has(prop)) {
      const nums = scanColors(d.value)
      for (const n of nums) {
        if (toHsl(toColor(n)).l >= 70) lightInk = true
      }
    }
  }
  return hasVarBg && lightInk
}

function isChip(bgs) {
  for (const c of bgs) {
    const { l } = toHsl(c)
    if (!isNeutralColor(c)) return true // 彩色底：主按钮 / badge / 深蓝选中态 / 蓝色渐变
    if (l >= 85) return true // 浅实底：白按钮 / 浅色芯片
  }
  return false
}

/**
 * 锁定深色：规则自己是纯黑实底（视频黑边、媒体容器、黑底浮层）。
 * 这时底色保持不变，文字也必须保持浅色 —— 否则就是「黑底黑字」直接看不见。
 * 踩过：`.q{background:#000;color:#fff}` 曾把 #fff 翻成 #0f0f0f。
 */
function isLockedDark(bgs) {
  return bgs.some((c) => isPureBlack(c) && c.a >= 0.55)
}

/* ------------------------------------------------ url() 保护与颜色扫描工具 */

const URL_RE = /url\(\s*(?:'[^']*'|"[^"]*"|[^)'"]*)\s*\)/gi

/** 备份 url(...)，避免 url(#id) / data:svg 里的 # 被当成颜色 */
function protectUrls(value) {
  const stash = []
  const text = value.replace(URL_RE, (m) => {
    stash.push(m)
    return `\u0000URL${stash.length - 1}\u0000`
  })
  return { text, stash }
}

function restoreUrls(text, stash) {
  return text.replace(/\u0000URL(\d+)\u0000/g, (_, i) => stash[Number(i)])
}

/** 在（已剥离 url 的）值里找出所有颜色字面量，返回原始子串 */
function scanColors(value) {
  const found = []
  const re = new RegExp(`${HEX_RE.source}|${FUNC_RE.source}`, 'g')
  let m
  while ((m = re.exec(value))) found.push(m[0])
  return found
}

function toColor(literal) {
  return literal.startsWith('#') ? parseHex(literal.slice(1)) : parseFunc(literal)
}

function mapValue(value, prop, chipMode, lockedDark) {
  const { text, stash } = protectUrls(value)
  let changed = false
  const out = text.replace(new RegExp(`${HEX_RE.source}|${FUNC_RE.source}`, 'g'), (m) => {
    const c = toColor(m)
    const next = mapColor(c, prop, chipMode, lockedDark)
    const same =
      Math.round(next.r) === Math.round(c.r) &&
      Math.round(next.g) === Math.round(c.g) &&
      Math.round(next.b) === Math.round(c.b) &&
      Math.abs((next.a ?? 1) - c.a) < 1e-3
    if (!same) changed = true
    return serialize(next)
  })
  return changed ? restoreUrls(out, stash) : null
}

/**
 * 整片区域保持暗色：会员/充值页是「深色 + 金色」的品牌区块，
 * 亮色下把金色翻成深棕会让整块失去质感，也不符合付费页面的惯例。
 *
 * 注意锁的层级：必须锁到**外层容器**（.billing-storefront / .membership-hero），
 * 而不是只锁里面的卡片。踩过：只锁 .membership-card 时，外层
 * `.billing-storefront{color:#f7f0e3}` 被翻成 #16130e（近黑），
 * 卡片内部仍是深底 + 浅字，于是浅底容器里的深底卡片上出现「浅字叠浅底」的
 * 二次污染 —— 实测 /billing 冒出 9 处 1.03 对比度。
 *
 * 匹配用「前缀族」而不是枚举清单：billing-storefront.css 里 membership-* 有 30+ 个类，
 * 逐个列必然漏（漏了 membership-eyebrow 就冒出深棕小字）。
 *
 * image-lightbox / image-viewer-* 同理必须锁：全屏图片查看器的意义就是
 * 「把图放在一块中性的深色画布上看」，底板翻成浅灰后：
 *   1) 看白色/浅色底的图（角色立绘、白背板道具图）边界完全消失；
 *   2) 头部按钮 #1b2027 深底会被翻成 #dde1e5 浅底，配着被翻深的字，
 *      工具栏在浅色图上也糊成一片。
 * 这是「看图工具」，不是「界面的一部分」，不随站点主题走。
 */
const LOCKED_PREFIXES = [
  'billing-storefront',
  'billing-page',
  'membership-',
  'image-lightbox',
  'image-viewer-',
  // 首页三张创作模式卡：底是**界面截图**（whole.png / episode.png / Image.png
  // 全是深蓝界面图），只有一层 40%→5% 的渐变压暗，文字天生为深底而设。
  // 生成器判不出「背景是照片」（backgroundColors() 显式跳过 url(...)），
  // 于是没有彩底/亮底可供 isChip() 判定，文字按 ink 档被压深：
  //   strong #f9fff9 → #0c120c、span #d0dedc → #242c2b、.mode-canvas strong #b3f0e1 → #114a3c
  // ——深色截图上的近黑字，就是「亮色模式下这三块文字没了」。
  // 不能改成「把底翻亮」：底是照片，翻亮等于把截图毁掉。
  // 锁成暗色后，亮色下与暗色逐像素一致。
  'creation-mode-card',
  'mode-canvas',
  // 登录页整体是「片场夜景」的深色品牌面板，左栏文字天生为深底而设：
  // 生成器判不出左栏背景是照片（backgroundColors 跳过 url/渐变），
  // 于是把 h1/#b9c1c9 这类浅字按 ink 档压深 —— 亮色模式下左侧标题
  // 直接变成近黑压在深色剧照上。右栏的深底登录框同理会被翻成白底，
  // 但输入框边框/placeholder 仍是给深底调的灰，整页会「半黑半白」。
  // 这页不随站点主题走（和 image-lightbox 是同一个理由），锁成暗色。
  'auth-',
  // 白模编辑器（/truman-studio）：3D 场景编辑台，**天生是暗色工具**。
  //
  // 它和上面几项是同一类，但坑更深，必须锁：
  //   trumanMap 的 sceneStudio.vue 整份配色 100% 走 `--el-*` 变量
  //   （`background: var(--el-bg-color); color: var(--el-text-color-primary)`），
  //   自己一档颜色都不写。参考项目里它跑在 Toonflow 的暗色宿主里，
  //   所以在那边是「深底浅字」。
  //
  // 我们站点主题是 light，生成器看到 `.trumanStudio { --el-bg-color: #12151d }`
  // 会按变量名猜语义（varRole），把这一堆深色令牌**翻成浅色**：
  //     --el-bg-color      #12151d → #e6e8ed
  //     --el-text-color-…  #e8ecf5 → #0d0f14
  //     --el-fill-color    rgba(255,255,255,.09) → rgba(17,22,31,.095)
  //     连 `color-scheme: dark` 都被改成 light（见主流程 576 行）
  //   结果：三维世界整片灰雾、左侧「世界/素材/画笔/演绎」四栏只剩图标
  //   （文字 #0d0f14 压在 #e6e8ed 上有值但被灰雾视觉淹没）、
  //   右下素材面板浮空无边。功能全在，就是看不清。
  //
  // 3D 编辑器不该跟随站点亮色：亮底会让 WebGL 场景失去对比、色板/地形笔刷
  // 全部失准。所以锁成暗色，亮色模式下与暗色逐像素一致。
  // 具体暗色令牌在 styles/truman.css 的 `.sceneStudio` 块里（此处不再重复生成）。
  //
  // 注意这两个类名都要锁：
  //   trumanStudio —— 宿主页根节点（隐藏的 320×240 挂载位，本身不重要）
  //   sceneStudio  —— 编辑器真正的根。sceneStudio.vue 用 <el-dialog fullscreen>
  //                   把整棵 UI **Teleport 到 body**，所以它既不在 .trumanStudio
  //                   里面，也不继承那边的变量，必须自己锁。
  'trumanStudio',
  'sceneStudio',
  // 3D 导演台（画布节点 director3dNode）：和白模编辑器同一套毛病。
  //
  // sceneEditor.vue 用 `<el-dialog class="directorDialog" appendToBody>`，
  // 面板配色同样 100% 走 `--el-*`（lightingPanel / directorHeader 都写
  // `color: var(--el-text-color-regular)`）。不锁的话实测：
  //     .directorDialog bg = rgb(199,199,199)      ← 脏灰
  //     --el-bg-color      = #c7c7c7
  //     --el-text-color-primary = #303133          ← 近黑
  //     color-scheme       = light
  // 表现就是「导演台打开了，但整块糊成一片浅灰、按钮几乎看不清」。
  //
  // 注意：它是 el-dialog（不是 fullscreen），类名挂在 `.el-dialog.directorDialog` 上，
  // 所以锁 `directorDialog` 这一个词就够，不需要像 sceneStudio 那样再配 :has()。
  'directorDialog',
  // 白模引擎的弹窗模式（画布节点打开 trumanMap 时 layout:'dialog'）。
  //
  // 同一个 el-dialog 在独立页是全屏、在画布里是居中弹窗，两种都锁：
  // 不锁的话 `--el-bg-color` 被派生器翻成 #e6e8ed，弹窗头部/边框变浅，
  // 而里面填的是暗色三维画面 —— 出现「白边框包黑画布」的割裂感。
  'trumanMapDialog',
  // 分段脚本预览浮层（ShotPreviewPanel 里的「导出脚本」）。
  //
  // 这一层是**故意**写死暗色的：用户看过第一版（跟着站点主题的浅色面板），
  // 原话是「不要搞白色的，而且太大了」。所以组件里已经手工定义了一组
  // `--spx-bg / --spx-panel / --spx-text / --spx-muted` 深色令牌。
  //
  // 但派生器不认识这个意图 —— 它看到 `.spx-mask{--spx-bg:#14161a; … }` 就走
  // varRole() 按变量名猜语义（bg/panel → surface，text/muted → ink），
  // 于是自动生成一条 `html[data-theme="light"] .spx-mask{--spx-bg:#e8eaec;
  // --spx-panel:#e0e2e6; --spx-text:#171a1e; background:#f5f6f99e}`，
  // 把手工暗色整组覆盖回浅灰。实测（v100）：面板底色 rgb(224,226,230)、
  // 文字 rgb(23,26,30) —— 就是用户否掉的那个白面板。
  //
  // 判据：只要站点是 light 主题（本机默认就是），这个浮层 100% 是白的。
  // 这不是「漏了亮色适配」，是「它本来就不该适配」—— 和 image-lightbox
  // 是同一类：脚本文本是给人「看一眼、复制走」的临时浮层，不是界面的一部分。
  'spx',
]

function isLockedSelector(sel) {
  // 只取类名本身，避免被属性选择器/伪类里的字符串误命中
  const classes = sel.match(/\.([a-zA-Z0-9_-]+)/g) || []
  return classes.some((c) => {
    const name = c.slice(1)
    return LOCKED_PREFIXES.some((p) =>
      p.endsWith('-') ? name.startsWith(p) : name === p || name.startsWith(p + '-'),
    )
  })
}

function scopeSelector(sel) {
  return sel
    .split(',')
    .map((raw) => {
      const t = raw.trim()
      if (!t) return raw
      if (t === ':root' || t === 'html') return SCOPE
      if (/^:root\b/.test(t)) return t.replace(/^:root/, SCOPE)
      if (/^html\b/.test(t)) return t.replace(/^html/, SCOPE)
      return `${SCOPE} ${t}`
    })
    .join(', ')
}

/* ------------------------------------------------------------------ 主流程 */

export default function themeLight(opts = {}) {
  return {
    postcssPlugin: 'qianfilm-theme-light',
    Once(root, { result }) {
      let rules = 0
      let declsCount = 0

      root.walkRules((rule) => {
        for (let p = rule.parent; p; p = p.parent) {
          if (p.type === 'atrule' && (/keyframes$/i.test(p.name) || p.name === 'font-face')) return
        }
        if (!rule.selector || rule.selector.includes('data-theme=')) return
        // 会员/充值区块整体保持暗色品牌感，不生成亮色克隆
        if (isLockedSelector(rule.selector)) return

        const original = []
        rule.each((node) => {
          if (node.type === 'decl') original.push({ prop: node.prop, value: node.value })
        })
        if (!original.length) return

        // 芯片判定：自带亮实底/彩色渐变底就整条保持，翻过去会毁掉「反相小块」
        const bgs = backgroundColors(original)
        const chipMode = isChip(bgs) || varBgWithLightInk(original)
        // 纯黑实底：底色保留黑，文字也必须保持浅色
        const lockedDark = isLockedDark(bgs)

        const mapped = []
        rule.each((node) => {
          if (node.type !== 'decl') return
          const prop = node.prop.toLowerCase()
          if (SKIP_PROPS.has(prop)) return
          // 原生控件配色：不翻会让 <select>/滚动条/日期选择器在亮色下仍是深色
          if (prop === 'color-scheme') {
            const v = node.value.trim().toLowerCase()
            if (v === 'dark') mapped.push({ prop: node.prop, value: 'light', important: node.important })
            else if (v === 'light') mapped.push({ prop: node.prop, value: 'dark', important: node.important })
            else if (v.includes('dark') && !v.includes('light'))
              mapped.push({ prop: node.prop, value: v.replace('dark', 'light'), important: node.important })
            return
          }
          if (prop.startsWith('--')) {
            // CSS 变量定义也要跟着翻（:root 令牌表）。变量没有属性名，
            // 按变量名猜语义，否则 --text 会被当成底色翻成浅灰，正文直接不可见。
            const role = varRole(prop)
            const next = mapValue(node.value, role === 'ink' ? 'color' : role === 'line' ? 'border-color' : 'background', chipMode, lockedDark)
            if (next !== null) mapped.push({ prop: node.prop, value: next, important: node.important })
            return
          }
          if (!COLOR_PROPS.has(prop)) return
          const next = mapValue(node.value, prop, chipMode, lockedDark)
          if (next !== null) mapped.push({ prop: node.prop, value: next, important: node.important })
        })
        if (!mapped.length) return

        const clone = rule.clone()
        clone.selector = scopeSelector(rule.selector)
        clone.removeAll()
        for (const d of mapped) {
          clone.append({ prop: d.prop, value: d.value, important: d.important })
        }
        rule.after(clone)
        rules++
        declsCount += mapped.length
      })

      if (opts.debug) {
        // eslint-disable-next-line no-console
        console.log(
          `[theme-light] ${root.source?.input?.file || '?'} → ${rules} 条克隆 / ${declsCount} 条声明`,
        )
      }
    },
  }
}

themeLight.postcss = true