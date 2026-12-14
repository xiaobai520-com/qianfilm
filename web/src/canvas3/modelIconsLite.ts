// 模型品牌图标的轻量替代（对应 @toonflow/model-icons）。
//
// 参考项目的实现依赖 @lobehub/icons-static-svg 全量图标包（上千个 SVG，体积很大）。
// TrumanMap 节点里只用到 modelIcon 组件与 getModelIcon 函数做「模型来源」角标，
// 这里保持同样的接口签名，用内置的少量品牌 SVG + 通用星标兜底，避免拖入整包资源。

import { defineComponent, h, computed } from 'vue'

type IconEntry = { src: string; monochrome: boolean }

const svg = (body: string) =>
  'data:image/svg+xml,' + encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">${body}</svg>`)

const fallbackIcon: IconEntry = {
  src: svg(
    '<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop stop-color="#a855f7"/><stop offset="1" stop-color="#3b82f6"/></linearGradient></defs><path fill="url(#g)" d="M10 3c1.1 5.2 3.8 7.9 9 9-5.2 1.1-7.9 3.8-9 9C8.9 15.8 6.2 13.1 1 12c5.2-1.1 7.9-3.8 9-9ZM19 1c.5 2.3 1.7 3.5 4 4-2.3.5-3.5 1.7-4 4-.5-2.3-1.7-3.5-4-4 2.3-.5 3.5-1.7 4-4Z"/>',
  ),
  monochrome: false,
}

// 仅收录本项目实际会遇到的品牌；未命中的走通用星标。
const brandIcons: Record<string, IconEntry> = {
  openai: { src: svg('<circle cx="12" cy="12" r="9" fill="none" stroke="#10a37f" stroke-width="2"/>'), monochrome: false },
  claude: { src: svg('<path fill="#d97757" d="M12 3l8 18H4z"/>'), monochrome: false },
  qwen: { src: svg('<circle cx="12" cy="12" r="9" fill="#615ced"/>'), monochrome: false },
  bytedance: { src: svg('<rect x="3" y="3" width="18" height="18" rx="5" fill="#1664ff"/>'), monochrome: false },
  doubao: { src: svg('<rect x="3" y="3" width="18" height="18" rx="5" fill="#1664ff"/>'), monochrome: false },
  kling: { src: svg('<rect x="3" y="3" width="18" height="18" rx="9" fill="#0f0f0f"/>'), monochrome: false },
  google: { src: svg('<circle cx="12" cy="12" r="9" fill="#4285f4"/>'), monochrome: false },
  alibaba: { src: svg('<circle cx="12" cy="12" r="9" fill="#ff6a00"/>'), monochrome: false },
}

const aliases: Record<string, string[]> = {
  openai: ['gpt', 'chatgpt', 'codex', 'whisper', 'tts', 'o1', 'o3', 'o4'],
  claude: ['anthropic'],
  qwen: ['qwq', 'qvq', 'qwenimage', 'cosyvoice', '通义千问'],
  bytedance: ['seedance', 'seedream', 'seededit'],
  doubao: ['即梦', 'jimeng'],
  kling: ['klingai', '可灵'],
  google: ['veo', 'imagen', 'gemini'],
  alibaba: ['wan', 'wanx', 'wanvideo', '万相'],
  ark: ['bytedance', 'doubao'],
}

const modelNames = Object.keys(brandIcons).map((name) => ({ prefix: name, brand: name }))
for (const [brand, names] of Object.entries(aliases)) {
  for (const prefix of names) modelNames.unshift({ prefix, brand })
}
modelNames.sort((left, right) => right.prefix.length - left.prefix.length)

export function getModelIcon(model: string): IconEntry {
  const segments = model.trim().toLowerCase().replace(/[_.\s]+/g, '-').split('/').reverse()
  for (const name of segments) {
    const match = modelNames.find(
      ({ prefix }) => name.startsWith(prefix) && (!name[prefix.length] || /[-:0-9]/.test(name[prefix.length]!)),
    )
    const icon = match && brandIcons[match.brand]
    if (icon) return icon
  }
  return fallbackIcon
}

export const modelIcon = defineComponent({
  name: 'ModelIcon',
  props: {
    model: { type: String, required: true },
    size: { type: Number, default: 16 },
  },
  setup(props) {
    const icon = computed(() => getModelIcon(props.model))
    return () =>
      h('img', {
        class: ['modelIcon', { monochrome: icon.value.monochrome }],
        src: icon.value.src,
        width: props.size,
        height: props.size,
        alt: props.model || '未知模型',
        style: { display: 'inline-block', flexShrink: 0, verticalAlign: 'middle', objectFit: 'contain' },
      })
  },
})
