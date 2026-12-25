export interface ImageAngleSettings {
  azimuth: number
  elevation: number
  zoom: number
  roll: number
  lens: 'standard' | 'fisheye'
  prompt: string
}

export interface ImageAngleRequest {
  source: string
  settings: ImageAngleSettings
}

export const DEFAULT_IMAGE_ANGLE: ImageAngleSettings = {
  azimuth: 0, elevation: 0, zoom: 5, roll: 0, lens: 'standard', prompt: '',
}

export const IMAGE_ANGLE_PRESETS = [
  { label: '自定义', values: {} },
  { label: '鱼眼视角', values: { lens: 'fisheye', zoom: 0 } },
  { label: '倾斜视角', values: { roll: 30 } },
  { label: '正面俯拍', values: { elevation: 45 } },
  { label: '正面仰拍', values: { elevation: -30 } },
  { label: '全景俯拍', values: { elevation: 60, zoom: 0 } },
  { label: '背面视角', values: { azimuth: 180 } },
] satisfies Array<{ label: string; values: Partial<ImageAngleSettings> }>

export function anglePrompt(settings: ImageAngleSettings) {
  const { azimuth, elevation, zoom, roll, lens, prompt } = settings
  const directions = ['正面', '右前侧', '右侧', '右后侧', '背面', '左后侧', '左侧', '左前侧']
  const direction = directions[Math.round(azimuth / 45) % 8]
  const pitch = elevation > 0 ? `相机升高至 ${elevation}°，向下俯拍主体`
    : elevation < 0 ? `相机降低至 ${Math.abs(elevation)}°，向上仰拍主体` : '相机与主体保持平视'
  return [
    '根据参考图片重新拍摄同一主体，输出一张完整的单幅画面。',
    `以参考图原机位为 0°，相机向主体右侧水平环绕 ${azimuth}°，得到${direction}视角；${pitch}。`,
    `景别为${zoom === 0 ? '全景，拉远相机，完整呈现场景与主体' : zoom === 10 ? '近景，推近相机，突出主体细节' : '中景，保留主体及周围必要环境'}。`,
    lens === 'fisheye' ? '使用超广角鱼眼镜头，呈现明显的桶形畸变和夸张透视。' : '使用标准摄影镜头，透视自然。',
    roll ? `镜头沿光轴顺时针倾斜 ${roll}°，呈现倾斜构图。` : '保持镜头水平。',
    '保持同一人物身份、面部特征、发型、服饰、道具、材质、建筑结构、光照与美术风格，随相机位置自然改变遮挡和透视。',
    '请生成该机位看到的真实画面，整幅只有一个机位，不要出现宫格、拼图、相机模型、坐标线、文字或水印。',
    prompt.trim(),
  ].filter(Boolean).join('\n')
}
