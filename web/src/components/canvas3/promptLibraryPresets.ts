/**
 * 画布提示词库的内置预设。
 *
 * 这些是镜头/图片/视频节点最常用的“官方”提示词，来自参考工作台的提示词库。
 * 卡片只做展示和填入，不绑定具体模型 —— 用户填进去之后仍然可以继续改。
 */

export type PromptPresetKind = 'general' | 'image' | 'video' | 'audio' | 'negative'

export interface PromptPreset {
  id: string
  title: string
  text: string
  kind: PromptPresetKind
  /** 官方内置 / 用户自己保存 */
  official: boolean
  /** 自定义预设的创建时间（最近使用排序用不到，但详情里可以显示） */
  createdAt?: number
}

export const OFFICIAL_PROMPT_PRESETS: PromptPreset[] = [
  {
    id: 'official-negative-ai-comic',
    title: 'AI漫剧通用负面提示词',
    kind: 'negative',
    official: true,
    text:
      '负面提示词：低分辨率，模糊，画质低劣，人体结构畸形，手指残缺多余，五官扭曲，面部漂移换脸，水印，文字，logo，二维码，过曝，噪点，色情擦边，流血，灵异虚影，明星肖像，塑料建模脸。',
  },
  {
    id: 'official-white-model-reference',
    title: '白模素材参考提示词',
    kind: 'video',
    official: true,
    text:
      'Low Poly 三维白模场景视频/图像的画面仅作为机位角度、构图、空间布局，以及环境元素之间相对位置/比例关系的参考——不作为角色身体比例的参考依据。角色按与视频生成风格适配的人体比例重建后，需要在最终画面中保持真实自然的比例和透视。',
  },
  {
    id: 'official-denoise',
    title: 'AI生图降噪去脏',
    kind: 'image',
    official: true,
    text:
      '整体画面必须干净，显示真实自然的光影效果和纹理细节。不要细碎噪点，不要胶片颗粒、不要高频纹理，不要脏污颗粒，不要密集小装饰，无噪点、颗粒、伪影、高频细节、脏纹理、过度锐化、斑驳、混乱细节。保持画面质感干净统一。',
  },
  {
    id: 'official-color-tone',
    title: '影调参考',
    kind: 'image',
    official: true,
    text:
      '完全仅参考【参考图】的调色、配色与光影色彩风格，绝对禁止参考【参考图】中的任何人物、场景、构图与物体，只提取其色彩氛围。全片贯穿与【参考图】一致的影调。',
  },
  {
    id: 'official-physics',
    title: '真实物理运动',
    kind: 'video',
    official: true,
    text:
      '人物动作符合重力和惯性，节奏为正常实时速度，不要慢动作；头发、衣摆、布料随动作和风自然摆动；肢体之间、人与物之间不穿模，接触关系真实。',
  },
  {
    id: 'official-depth-video',
    title: '深度视频参考',
    kind: 'video',
    official: true,
    text:
      '以@视频1作为深度视频参考，保留主体站位、空间层次、遮挡关系、动作节奏、镜头构图与运镜。角色外观、服装、道具和场景按对应参考图或文字设定重新生成，主体逐一对应，原有环境结构与装饰按目标场景改写。参考图优先于文字描述，冲突时以参考图为准。',
  },
  {
    id: 'official-outfit-swap',
    title: '角色换装',
    kind: 'image',
    official: true,
    text:
      '将图1中人物的服装替换为图2中的服装。完整还原图2服装的款式、颜色、材质、图案、logo位置和细节，不要自行添加或删减元素。图1人物的脸、发型、身材、姿势、表情，以及背景、光线、构图全部保持不变。衣服的褶皱、垂坠和贴合度自然。',
  },
  {
    id: 'official-product',
    title: '产品/商品精准还原',
    kind: 'image',
    official: true,
    text:
      '严格还原【参考图】中产品的外形轮廓、比例、颜色、材质质感、logo 与包装文字，不得变形、不得增减或篡改文字和图案，产品始终清晰完整地出现在画面中。',
  },
  {
    id: 'official-music',
    title: '背景配乐（纯音乐）',
    kind: 'audio',
    official: true,
    text:
      '纯音乐，无人声、无歌词。结构完整，有前奏、主体和结尾，结尾自然收束，不突然截断。旋律与节奏清晰稳定，乐器层次分明，情绪与画面内容一致。混音干净均衡，没有失真和底噪；作为画面与对白的背景，音量和编曲密度适中。',
  },
  {
    id: 'official-multi-character',
    title: '多角色特征不串',
    kind: 'image',
    official: true,
    text:
      '画面中的每个角色都是独立的个体，外貌严格对应提示词中的各自描述：脸型、五官、肤色、年龄感、身高和体型各不相同，不撞脸；发型、发色、服装款式与颜色、图案和配饰各自归属正确的角色，不互相交换或混合；角色数量、站位和关系准确。',
  },
  {
    id: 'official-skin',
    title: '真实皮肤（去 AI 感）',
    kind: 'image',
    official: true,
    text:
      '皮肤保留自然毛孔、细纹与轻微不均匀的肤色，光线柔和真实；不要磨皮，不要塑料感、蜡像感，不要大面积油光高光，五官不要过度完美对称，色彩不要过饱和。',
  },
  {
    id: 'official-perspective',
    title: '空间透视正确',
    kind: 'image',
    official: true,
    text:
      '画面透视统一、空间关系合理：所有物体遵循同一套视角和消失点，近大远小比例正确，前景、中景、远景层次清晰；物体之间的相对位置、大小比例和遮挡关系符合真实世界常识；结构完整连贯，不出现错位、扭曲、悬浮、断裂。',
  },
  {
    id: 'official-push-in',
    title: '画幅推进',
    kind: 'video',
    official: true,
    text:
      '将画面镜头向前推近，收紧构图，从当前画幅推进到特写景别。主体的外形、结构、比例、颜色、材质、图案和文字完全不变；拍摄角度、光线方向、色温、色调和整体摄影风格与原图一致。推近后要重新呈现更高清的细节：主体边缘、纹理和材质。',
  },
  {
    id: 'official-hands',
    title: '手部与肢体正常',
    kind: 'image',
    official: true,
    text:
      '每只手五根手指，指节比例自然，手势符合解剖结构；肢体数量正确，关节弯曲方向合理；人物与物体接触处（握持、倚靠）自然贴合，无穿模、无融合。',
  },
  {
    id: 'official-text',
    title: '画面文字准确',
    kind: 'image',
    official: true,
    text:
      '画面中只出现引号内指定的文字“XXX”，字形清晰、笔画完整、无错字乱码，排版端正；除此之外不出现任何其他文字、字母或水印。',
  },
  {
    id: 'official-local-edit',
    title: '局部修改保持不变',
    kind: 'image',
    official: true,
    text:
      '只修改提示词指定的区域或对象，画面其余部分（人物身份、构图、背景、光影、色调）与原图保持完全一致；修改处与周围的光影和透视自然融合。',
  },
  {
    id: 'official-character-sheet',
    title: '角色设定提取',
    kind: 'image',
    official: true,
    text:
      '根据输入的角色图片或文字描述，提取一份可重复使用的角色外貌设定，用于在后续的图像和视频中保持同一角色。按顺序描述：性别与年龄感、脸型与五官、肤色与面部标记（痣、雀斑、疤痕）、发型与发色、体型与身高比例、服装与配饰、标志性特征。',
  },
  {
    id: 'official-lighting',
    title: '光影逻辑统一',
    kind: 'image',
    official: true,
    text:
      '画面中只有统一且明确的光源方向，人物、物体与环境的受光面、背光面和投影方向一致，阴影的长度、软硬与光源强度匹配，反光和高光位置合理，不出现多个互相矛盾的光源或没有来由的亮斑。',
  },
]

const CUSTOM_STORAGE_KEY = 'qianfilm.prompt-library.custom.v1'
const RECENT_STORAGE_KEY = 'qianfilm.prompt-library.recent.v1'

function readStorage<T>(key: string): T | null {
  try {
    const raw = localStorage.getItem(key)
    return raw ? (JSON.parse(raw) as T) : null
  } catch {
    return null
  }
}

function writeStorage(key: string, value: unknown) {
  try {
    localStorage.setItem(key, JSON.stringify(value))
  } catch {
    /* 本地存储满了也不影响本次使用 */
  }
}

export function readCustomPromptPresets(): PromptPreset[] {
  const list = readStorage<PromptPreset[]>(CUSTOM_STORAGE_KEY)
  return Array.isArray(list) ? list.filter((item) => item && item.title && item.text) : []
}

export function writeCustomPromptPresets(presets: PromptPreset[]) {
  writeStorage(CUSTOM_STORAGE_KEY, presets)
}

export function readRecentPromptIds(): string[] {
  const list = readStorage<string[]>(RECENT_STORAGE_KEY)
  return Array.isArray(list) ? list.filter((item): item is string => typeof item === 'string') : []
}

export function rememberRecentPrompt(id: string) {
  const list = readRecentPromptIds().filter((item) => item !== id)
  writeStorage(RECENT_STORAGE_KEY, [id, ...list].slice(0, 24))
}