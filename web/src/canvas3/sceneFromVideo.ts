/**
 * 「视频 → 三维场景」的落地层。
 *
 * ## 分工
 *
 *   后端 /ai/scene/from-video  抽帧 + 视觉理解 → 结构化 scene spec（JSON）
 *   本文件                      spec → trumanMap 的世界工具调用序列
 *   trumanMap（UMD）            worldBegin/worldTool/worldApply 真正改场景
 *
 * ## 为什么落在宿主而不是引擎里
 *
 * `web/src/engine/` 是 trumanMap 的源码副本，**不参与主应用构建**；运行时执行的是
 * `public/nodes/trumanMap.umd.js`（5.5MB zstd 包）。改 engine 目录里的代码要重新
 * 编 UMD 才会生效，而 UMD 里 grep 不到源码、出错就是「节点打不开」。
 *
 * 宿主侧调用走的是引擎**已经对外开放**的 nodeTools（`worldBegin` / `worldTool` /
 * `worldApply`），这是引擎自己给外部 Agent 留的正式入口，语义稳定，
 * 也不需要碰 5.5MB 那个包。
 *
 * ## spec → 场景的具体映射
 *
 *   ground       → worldTool(addAsset? 不行，地面用 editTerrain 太重) 这里只按颜色
 *                  记录，实际铺地交给 `props` 里的地面物件（引擎有真实地形时不覆盖）
 *   characters   → worldTool(addAsset, assetId=person/riggedPerson) + updateObject 定朝向
 *   props        → worldTool(createModel) 生成程序化几何体，颜色来自 spec
 *
 * 贴图：引擎 `modelGeometry.ts` 的程序化部件只有 `color`，没有 texture 字段，
 * 所以「拿节点里的贴图」这一步用**颜色采样**近似 —— 视觉模型已经从画面里取到了
 * 每个物体的实际观感色，这里原样写进 color。真贴图需要扩展引擎 schema，
 * 属于后续工作，不在本轮闭环范围内。
 */

import http from '@/api/http'

/** 后端 /ai/scene/from-video 的返回结构。 */
export interface SceneSpecCharacter {
  name: string
  /** human = 引擎胶囊人；animal = 用几何体捏（胶囊人压扁当羊会变成畸形小人） */
  species?: 'human' | 'animal'
  x: number
  z: number
  facingX: number
  facingZ: number
  height: number
  build: 'slim' | 'normal' | 'heavy'
  skin: string
  top: string
  bottom: string
  note?: string
}

export interface SceneSpecProp {
  name: string
  shape: string
  x: number
  y: number
  z: number
  sx: number
  sy: number
  sz: number
  rotY: number
  color: string
}

export interface SceneSpec {
  title: string
  indoor: boolean
  timeOfDay: 'day' | 'sunset' | 'night'
  weather: 'clear' | 'cloudy' | 'rain' | 'snow' | 'fog'
  ground: { color: string; width: number; depth: number }
  characters: SceneSpecCharacter[]
  props: SceneSpecProp[]
  summary: string
}

export interface SceneFrame {
  url: string
  at: number
  bytes: number
}

export interface SceneAnalysis {
  spec: SceneSpec
  frames: SceneFrame[]
  model: string
}

/** 调后端分析视频/图片。video 与 image 二选一。 */
export async function analyzeScene(input: {
  video?: string
  image?: string
  frames?: number
  hint?: string
  signal?: AbortSignal
}): Promise<SceneAnalysis> {
  const { data } = await http.post<{ code: number; data: SceneAnalysis }>(
    '/ai/scene/from-video',
    {
      video: input.video || '',
      image: input.image || '',
      frames: input.frames ?? 4,
      hint: input.hint || '',
    },
    { signal: input.signal, timeout: 300_000 },
  )
  const payload = (data as unknown as { data?: SceneAnalysis }).data
  if (!payload?.spec) throw new Error('画面分析没有返回场景数据，请重试')
  return payload
}

// ---------------------------------------------------------------------------
// spec → 工具调用
// ---------------------------------------------------------------------------

/**
 * 一个「世界物件」的创建指令。
 *
 * 引擎的 createModel 接受 `{name, parts}`，每个 part 有 shape/position/scale/color。
 * 这里把 spec 的「包围盒尺寸」翻译成引擎的「基准尺寸 × scale」：
 *
 *   box      基准 1×1×1     → scale 就是真实尺寸
 *   sphere   基准 直径 1    → scale 就是直径（三轴直径）
 *   cylinder 基准 直径1 高1 → scale = {x:直径, y:高, z:直径}
 *   cone     基准 直径1 高1 → 同上
 *   capsule  基准 直径0.5 高1（沿Y，总高约1.5）→ 需要换算
 *   torus    基准 外径1     → scale 为外径
 *
 * 不做这个换算，模型给「桌子宽 1.8 米」就会变成一根 1.8 米粗的柱子。
 */
function partScaleFor(shape: string, sx: number, sy: number, sz: number): { x: number; y: number; z: number } {
  switch (shape) {
    case 'sphere':
      // SphereGeometry(0.5) → 直径 1；三轴都按包围盒给直径
      return { x: sx, y: sy, z: sz }
    case 'cylinder':
    case 'cone':
      // CylinderGeometry(0.5, 0.5, 1) → 直径 1、高 1
      return { x: sx, y: sy, z: sz }
    case 'capsule':
      // CapsuleGeometry(0.25, 0.5) → 直径 0.5、柱段 0.5，总高 1.0
      // 引擎里胶囊人的身高靠整体 scale.y，这里按真实高度归一
      return { x: sx / 0.5, y: sy, z: sz / 0.5 }
    case 'torus':
      // TorusGeometry(0.35, 0.15) → 外径 1
      return { x: sx, y: sy, z: sz }
    default:
      // box 基准 1×1×1
      return { x: sx, y: sy, z: sz }
  }
}

/** 由 yaw（度）与 spec 的 facing 向量换算：引擎 rotation.y 是角度。 */
function yawFromFacing(facingX: number, facingZ: number): number {
  // 引擎约定：rotation.y = 0 时模型朝 +Z；正角度绕 Y 逆时针（朝 +X 为 90°）。
  // 所以 yaw = atan2(x, z) 转成角度即可。
  const deg = (Math.atan2(facingX, facingZ) * 180) / Math.PI
  return Math.round(deg * 10) / 10
}

/**
 * 把 spec 变成**顺序执行**的工具计划。
 *
 * 顺序很重要：先铺地/摆大件，再放人，最后调光照天气 ——
 * 引擎的 placeCrowd / addAsset 会避开已有物体，先放人会被大件挤走。
 */
export interface ScenePlanStep {
  /** worldTool 的 name（引擎世界工具名） */
  tool: string
  args: Record<string, unknown>
  /** 给用户看的一句话进度 */
  note: string
}

export function buildScenePlan(spec: SceneSpec): ScenePlanStep[] {
  const steps: ScenePlanStep[] = []

  // 0) 地面。
  //
  // 不铺地面时物件全悬在引擎默认地面之上，看起来像「浮在虚空里」——
  // 视觉模型给的 ground.color 就是画面里那块地的实际颜色，直接用。
  // 引擎自己有地形时这层薄板会贴在表面上，正好当「地表铺装」。
  steps.push({
    tool: 'createModel',
    note: `铺地面（${Math.round(spec.ground.width)}×${Math.round(spec.ground.depth)} 米）`,
    args: {
      definition: {
        name: '地面',
        parts: [
          {
            name: '地面',
            shape: 'box',
            position: { x: 0, y: 0, z: 0 },
            rotation: { x: 0, y: 0, z: 0 },
            scale: {
              x: clampSize(spec.ground.width, 6, 60, 24),
              // 薄板：太厚会挡住宿舍的底部，太薄会和引擎地形 z-fighting
              y: 0.08,
              z: clampSize(spec.ground.depth, 6, 60, 24),
            },
            color: spec.ground.color,
            roughness: 0.95,
            metalness: 0,
          },
        ],
      },
      // position.y 是模型原点，height 才是底面。板厚 0.08、底面给 -0.07 →
      // 上表面落在 +0.01：物件底面在 0，会「陷进」板子 1cm（视觉上就是踩实了），
      // 又比引擎地形高一点，避免共面 z-fighting。
      position: { x: 0, y: -0.03, z: 0 },
      height: -0.07,
      gravityEnabled: false,
    },
  })

  // 1) 大件（按 y 从小到大：地面物件先落，高的后落）
  const props = [...spec.props].sort((a, b) => a.y - b.y)
  for (const prop of props) {
    // 先把形状敲定，scale 的换算语义要跟着最终形状走（box 是边长、sphere 是直径）。
    const shape = roundishShape(prop.name, normalizeShape(prop.shape))
    // 底面 = 几何中心 - 半高。视觉模型对「长在地上的东西」经常把中心 y 估高
    // 一点点（比如树丛给 y=2、sy=3 → 底面 0.5 米，整丛浮在半空）。
    // 名字命中地表类、且底面只差一点点时直接吸附到地面。
    const rawBottom = prop.y - prop.sy / 2
    const bottom = snapToGround(prop.name, rawBottom)
    steps.push({
      tool: 'createModel',
      note: `搭建「${prop.name}」`,
      args: {
        definition: {
          name: prop.name,
          parts: [
            {
              name: prop.name,
              // 名字明显是圆的（月亮、太阳、球）就别按 box 捏 ——
              // 视觉模型对这类物件的 shape 判断经常退化成 box。
              shape,
              position: { x: 0, y: 0, z: 0 },
              // 绕 Y 的朝向放在**部件**上：外层 rotation 会和 height 一起被
              // 引擎当成摆放参数处理，部件内部旋转更稳，也更好理解。
              rotation: { x: 0, y: prop.rotY, z: 0 },
              // part 的 scale 管形状本身；物件位置由外层 position 决定
              scale: partScaleFor(shape, prop.sx, prop.sy, prop.sz),
              color: prop.color,
              roughness: 0.8,
              metalness: 0,
            },
          ],
        },
        // 【必须给 height】createModel 的 position.y 是**模型原点**，
        // height 才是几何底面的世界 Y；不给 height 时引擎把 position.y
        // 当底面用，整个物件会额外抬高「自身高度的一半」，看着像悬空。
        // spec 的 prop.y 是几何中心，所以底面 = y - sy/2（再经 snapToGround 兜底）。
        position: { x: prop.x, y: prop.y, z: prop.z },
        height: Math.round(bottom * 1000) / 1000,
        gravityEnabled: false,
      },
    })
  }

  // 2) 人物：默认胶囊人（引擎规则：群演/NPC 用 person，主角用 riggedPerson）
  //    这里画面里的人都当「群演」处理，颜色靠 updateObject 的 color 覆盖整体色调。
  //    动物单独走几何体：胶囊人是「头+身+腿三段」的人形，压扁当羊只会变成畸形小人。
  for (const ch of spec.characters) {
    if (ch.species === 'animal') {
      steps.push(...animalSteps(ch))
      continue
    }
    steps.push({
      tool: 'addAsset',
      note: `放置人物「${ch.name}」`,
      args: {
        assetId: 'person',
        position: { x: ch.x, y: 0, z: ch.z },
        name: ch.name,
        rotation: { x: 0, y: yawFromFacing(ch.facingX, ch.facingZ), z: 0 },
        scale: scaleForHeight(ch.height, ch.build),
        gravityEnabled: true,
      },
    })
  }

  // 3) 环境：时间 + 天气（含光照），让画面氛围和原片一致
  //
  // 顺序有讲究：先 setTime 给精确小时，再 setWeather 给氛围层。
  // 但 setWeather 的 timeOfDay **默认是 "day"**，只传 condition 不传 timeOfDay 时，
  // 天气层会按「白天」渲染天空与天光，把 setTime 的 21 点压成大白天的蓝天 ——
  // 真踩过：场景文件里 hour=21，截图上却是明晃晃的白天。
  // 所以这里必须同时把 timeOfDay 和 hour 一起交给 setWeather（传了 hour，
  // 引擎就不会 delete hour，两者保持一致）。
  const hour = spec.timeOfDay === 'night' ? 21 : spec.timeOfDay === 'sunset' ? 18 : 12
  steps.push({
    tool: 'setTime',
    note: '对齐画面时间',
    args: { hour },
  })
  steps.push({
    tool: 'setWeather',
    note: '对齐天气与光照',
    args: {
      condition: spec.weather === 'clear' ? 'clear' : spec.weather,
      timeOfDay: spec.timeOfDay,
      hour,
      ...(spec.timeOfDay === 'night'
        ? {
            lighting: {
              sunIntensity: 1.4, sunAzimuth: 200, sunElevation: 35, sunColor: '#a9bdf0',
              ambientIntensity: 0.9, ambientColor: '#7f93c9', skyIntensity: 0.6,
              exposure: 1.5, weatherInfluence: 1,
            },
          }
        : spec.timeOfDay === 'sunset'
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
  return steps
}

/**
 * 动物：用几何体捏一只四足动物。
 *
 * 为什么不用引擎的 person 胶囊人：它是「头 / 身 / 腿」三段人形，把 Y 压到 0.5
 * 摆在地上就是一个被压扁的小人（真踩过 —— 视频里的小白羊变成了白色小人）。
 *
 * 造型按「躯干 + 头 + 四腿」拼，尺寸全部由 height 推：
 *   height 是肩高（背线高度）。躯干长 ≈ 1.5×height，宽 ≈ 0.5×height。
 *
 * 朝向：引擎 rotation.y = 0 时模型朝 +Z。这里把整组部件绕原点（脚下中心）
 * 转 `yaw`，所以头部在局部 +Z 侧即可 —— 组转过去头就朝 facing 方向了。
 */
function animalSteps(ch: SceneSpecCharacter): ScenePlanStep[] {
  const h = Math.max(0.15, ch.height || 0.6)
  const yaw = yawFromFacing(ch.facingX, ch.facingZ)

  // 主体色：动物的 skin 在后端就是「身上主色」（羊毛白/狗黄/马棕）。
  // 腿/蹄用压暗两级的同色系 —— 腿和身体同色会让四足完全糊成一团。
  const main = ch.skin || ch.top || '#cfc8bb'
  const dark = shade(main, 0.62)
  const legColor = ch.bottom && ch.bottom !== '#2d3748' ? ch.bottom : dark

  // 局部坐标原点放在**脚下地面中心**（y=0 就是地面），这样 createModel
  // 的 position.y=0 就是落地，不用再算几何底面偏移。
  const bodyH = h * 0.5 // 躯干厚度（= 球体直径）
  const bodyY = h * 0.55 // 躯干中心高度
  const bodyBottom = bodyY - bodyH / 2 // 躯干底面 = 腿顶
  const legH = Math.max(0.06, bodyBottom)
  const legX = h * 0.15
  const legZ = h * 0.42

  // 躯干用**球体**而不是 box：box 摆在地上就是一块板子（真踩过 —— 羊变成棕色木板），
  // 球体拉长后自带圆润的背部轮廓，四足动物的辨识度立刻上来。
  const body = {
    name: '躯干',
    shape: 'sphere' as const,
    position: { x: 0, y: bodyY, z: 0 },
    rotation: { x: 0, y: 0, z: 0 },
    scale: { x: h * 0.56, y: bodyH, z: h * 1.3 },
    color: main,
    roughness: 0.9,
    metalness: 0,
  }
  // 头：躯干前端（+Z），略高于背线；稍小并向前探出，形成「颈」的错觉
  const head = {
    name: '头',
    shape: 'sphere' as const,
    position: { x: 0, y: bodyY + h * 0.22, z: h * 0.78 },
    rotation: { x: 0, y: 0, z: 0 },
    scale: { x: h * 0.36, y: h * 0.36, z: h * 0.4 },
    color: main,
    roughness: 0.9,
    metalness: 0,
  }
  // 耳朵：两只扁球贴在头两侧偏后，是「这是动物不是人」最强的一个信号
  const ear = (name: string, x: number) => ({
    name,
    shape: 'sphere' as const,
    position: { x, y: bodyY + h * 0.34, z: h * 0.68 },
    rotation: { x: 0, y: 0, z: 0 },
    scale: { x: h * 0.1, y: h * 0.16, z: h * 0.07 },
    color: dark,
    roughness: 0.9,
    metalness: 0,
  })
  const tail = {
    name: '尾巴',
    shape: 'sphere' as const,
    position: { x: 0, y: bodyY + h * 0.1, z: -h * 0.66 },
    rotation: { x: 0, y: 0, z: 0 },
    scale: { x: h * 0.12, y: h * 0.18, z: h * 0.12 },
    color: dark,
    roughness: 0.9,
    metalness: 0,
  }
  const leg = (name: string, x: number, z: number) => ({
    name,
    shape: 'cylinder' as const,
    // 柱子从地面长到躯干底面：中心在 legH/2
    position: { x, y: legH / 2, z },
    rotation: { x: 0, y: 0, z: 0 },
    scale: { x: h * 0.1, y: legH, z: h * 0.1 },
    color: legColor,
    roughness: 0.95,
    metalness: 0,
  })

  return [
    {
      tool: 'createModel',
      note: `摆出动物「${ch.name}」`,
      args: {
        definition: {
          name: ch.name,
          parts: [
            body,
            head,
            ear('左耳', -h * 0.2),
            ear('右耳', h * 0.2),
            tail,
            leg('左前腿', -legX, legZ),
            leg('右前腿', legX, legZ),
            leg('左后腿', -legX, -legZ),
            leg('右后腿', legX, -legZ),
          ],
        },
        position: { x: ch.x, y: 0, z: ch.z },
        rotation: { x: 0, y: yaw, z: 0 },
        gravityEnabled: true,
      },
    },
  ]
}

/** 把 #rrggbb 按系数压暗/提亮，用来做同色系的暗部（腿、耳、尾）。 */
function shade(hex: string, factor: number): string {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex.trim())
  if (!m) return hex
  const n = parseInt(m[1], 16)
  const ch = [(n >> 16) & 255, (n >> 8) & 255, n & 255].map((v) =>
    Math.max(0, Math.min(255, Math.round(v * factor))),
  )
  return `#${ch.map((v) => v.toString(16).padStart(2, '0')).join('')}`
}

/**
 * 地面吸附：长在地上的东西，底面误差小于 0.6 米就直接落到 0。
 *
 * 视觉模型有系统性偏差 —— 它把「物体中心在画面里的高度」换算成世界 Y 时，
 * 对贴着地面的东西（树丛、土坡、石头、草丛）普遍估高一点。实测：
 * 「远处方块树丛」给 y=2、sy=3 → 底面 0.5 米，整丛浮在半空，截图上非常明显。
 *
 * 只对**名字明确贴地**的物件做，且只在误差小的时候做：
 * 悬空的月亮（底面 7.4）不会被它拉下来，吊灯、招牌也不会。
 */
function snapToGround(name: string, bottom: number): number {
  const grounded = /树|草|丛|坡|石|灌木|花|地面|路|土|沙|砖|篱|墙根|凳|桌|柴|箱|桶|火堆/
  if (!grounded.test(name)) return bottom
  // 已经在地下（负值）或离地太远（>0.6m）就不动 —— 后者可能是真悬空结构
  if (bottom <= 0 || bottom > 0.6) return bottom
  return 0
}

/** 尺寸兜底：视觉模型偶尔给 0、NaN 或离谱的米数，钳到合理区间再用。 */
function clampSize(value: number, min: number, max: number, fallback: number): number {
  const n = Number(value)
  if (!Number.isFinite(n) || n <= 0) return fallback
  return Math.round(Math.min(max, Math.max(min, n)) * 100) / 100
}

/**
 * 名字明显是球体的物件强制用 sphere。
 *
 * 视觉模型对月亮/太阳/灯泡这类物件的 shape 判断经常退化成 box，
 * 结果天上挂一个方块月亮 —— 按名字兜一层，比改提示词可靠。
 */
function roundishShape(name: string, shape: string): string {
  if (shape === 'sphere' || shape === 'capsule') return shape
  const round = /月|太阳|日头|灯|球|珠|气泡|苹果|橙|果实|铃/
  return round.test(name) ? 'sphere' : shape
}

/** 只允许引擎 partSchema 认的 10 种形状；其它一律退化成 box。 */
function normalizeShape(shape: string): string {
  const allowed = ['box', 'sphere', 'cylinder', 'cone', 'torus', 'capsule', 'lathe', 'mesh', 'extrude', 'tube']
  return allowed.includes(shape) ? shape : 'box'
}

/**
 * 身高 → 胶囊人缩放。
 *
 * 引擎的 person 胶囊人基准身高约 1.75 米（头顶到脚底），scale.y 是整体高度倍数。
 * 偏瘦/偏壮只调 XZ，不动高度 —— 三轴等比缩放会让人物整体变大变小而不是变胖。
 */
function scaleForHeight(height: number, build: 'slim' | 'normal' | 'heavy'): { x: number; y: number; z: number } {
  const y = Math.round((height / 1.75) * 1000) / 1000
  const girth = build === 'slim' ? 0.92 : build === 'heavy' ? 1.14 : 1
  return { x: girth, y, z: girth }
}

/** 人性化描述，用于进度提示与结果摘要。 */
export function describeSpec(spec: SceneSpec): string {
  const where = spec.indoor ? '室内' : '室外'
  const when = { day: '白天', sunset: '黄昏', night: '夜戏' }[spec.timeOfDay] || '白天'
  const parts = [`${where}${when}`, `${spec.characters.length} 个人物`, `${spec.props.length} 件道具`]
  return parts.join(' · ')
}