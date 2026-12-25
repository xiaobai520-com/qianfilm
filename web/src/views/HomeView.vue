<script setup lang="ts">
/**
 * 首页，严格对应原项目 source/public/app.js 的 home()（第 301-307 行）。
 *
 * 结构、类名、文案、下拉菜单条目、模式卡片背景图全部照抄原实现；
 * 差异只在于：原项目把整个 .tago-create 交给 document 委托监听，
 * 这里换成 Vue 的 v-model 和 @click。视觉上不该有任何区别。
 */
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { Box, Clock, Image, Languages, ListTree, Palette, RectangleHorizontal, Sparkles, Video } from 'lucide-vue-next'
import AppIcon from '@/components/AppIcon.vue'
import HomeBannerCarousel from '@/components/HomeBannerCarousel.vue'
import IcpFooter from '@/components/IcpFooter.vue'
import GalleryView from './GalleryView.vue'
import { useProjectStore, type CreateProjectInput } from '@/stores/project'
import { useDraftStore } from '@/stores/draft'
import { useAuthStore } from '@/stores/auth'
import { assetUrl } from '@/assets'
import { localReferenceUrl } from '@/assets/reference'
import homeBackground from '@/assets/bj.webp'
import { RATIOS, entCanvasAllowed, storyTextModels, textModel, imageModel, imageModels, loadStudioConfig, modelLabel, videoModels, availableVideoResolutions, defaultVideoModel } from '@/config/studio'
import { durationLabel, durations, fmt, inputModes } from '@/utils/format'
import { readStoryFile } from '@/utils/document-import'
import { projectRoute } from '@/utils/projectRoute'
import { getHomeStyles, getPCHomeBanners, type PCHomeBanner } from '@/api/workspace'
import { mediaUrl } from '@/utils/media'
import { toast } from '@/composables/toast'
import { confirmDialog, promptTextDialog } from '@/composables/confirm'
import { t } from '@/i18n'

const router = useRouter()
const projects = useProjectStore()
const auth = useAuthStore()
const homeMascot = assetUrl('ip.png')

type Menu = '' | 'ratio' | 'inputMode' | 'duration' | 'language' | 'style' | 'models'

// 对应原项目 state.draft（app.js:151），抽到共享 store 供「使用教程 → 填入示例开始」跨组件写入
const { draft } = useDraftStore()

const menu = ref<Menu>('')
const styleFilter = ref('全部')
const homeStyles = ref<Array<{ name: string; category: string; image: string }>>([])
const stylesLoading = ref(true)
const stylesFailed = ref(false)
const styleCategories = computed(() => ['全部', ...new Set(homeStyles.value.map((style) => style.category).filter((category) => category && category !== '全部'))])
const selectedStyle = computed(() => homeStyles.value.some((style) => style.name === draft.style) ? draft.style : '')
watch([stylesLoading, () => draft.style, selectedStyle], ([loading, current, allowed]) => {
  if (!loading && current && !allowed) draft.style = ''
})
const submitting = ref(false)
const canvasTitle = ref('')
const canvasTitleEl = ref<HTMLInputElement>()

const cardEl = ref<HTMLElement>()
let tiltFrame = 0

/**
 * 输入卡 3D 跟随鼠标：按指针在卡片里的相对位置换算 rotateX/rotateY
 * （最大 ±9° / ±11°，够有立体感又不会晃得看不清字），
 * 同时把指针坐标写进 CSS 变量，给光斑层定位。
 * 用 rAF 合并高频 pointermove，避免一帧里重复改样式。
 */
function onCardMove(e: PointerEvent) {
  const el = cardEl.value
  if (!el || e.pointerType === 'touch') return
  // 下拉菜单打开时不做倾斜：菜单需要平的才点得准，也不会糊在别的区块下面
  if (menu.value) return
  const rect = el.getBoundingClientRect()
  if (!rect.width || !rect.height) return
  const px = (e.clientX - rect.left) / rect.width
  const py = (e.clientY - rect.top) / rect.height
  if (tiltFrame) cancelAnimationFrame(tiltFrame)
  tiltFrame = requestAnimationFrame(() => {
    el.style.setProperty('--tilt-x', ((0.5 - py) * 9).toFixed(2) + 'deg')
    el.style.setProperty('--tilt-y', ((px - 0.5) * 11).toFixed(2) + 'deg')
    el.style.setProperty('--tilt-mx', (px * 100).toFixed(1) + '%')
    el.style.setProperty('--tilt-my', (py * 100).toFixed(1) + '%')
    el.classList.add('is-tilting')
  })
}

/** 移出：带过渡地回正 */
function resetTilt() {
  const el = cardEl.value
  if (!el) return
  if (tiltFrame) cancelAnimationFrame(tiltFrame)
  el.classList.remove('is-tilting')
  el.style.setProperty('--tilt-x', '0deg')
  el.style.setProperty('--tilt-y', '0deg')
}

/**
 * 整剧模式：按故事长度自动估算集数，不暴露「集数」输入。
 *
 * 用户口径（2026-11-16）：「整剧里面为什么也有集数设置啊，他不是一整部嘛」。
 * 整剧模式的产品语义是「一次把整部作品规划好」，让用户先填"共几集"等于把
 * 分集的活儿又推回给人。这里只在提交时估一个集数给后端用：
 *
 * 每集正文上限约 project.duration × 6 字（大纲提示词里就是这么约束模型的），
 * 取 duration × 5 略保守，保证估算不把故事切碎；故事越长集数越多。
 * 上限 120 与后端一致。故事只有一句想法时自然得到 1 集。
 */
function estimateWholeEpisodes(prompt: string, duration: number): number {
  const chars = (prompt || '').replace(/[\s\p{P}]/gu, '').length
  const perEpisode = Math.max(240, Math.round(duration * 5))
  const n = Math.ceil(chars / perEpisode)
  return Math.min(120, Math.max(1, n || 1))
}

/** 整剧模式估算出来的集数（仅用于展示与提交，不参与逐集模式的输入） */
const wholeEpisodeEstimate = computed(() =>
  estimateWholeEpisodes(draft.prompt, draft.duration),
)


const inputModeLabel = computed(
  () => inputModes.find(([v]) => v === draft.inputMode)?.[1] || '选择创作类型',
)

const imageModelOptions = computed(() => {
  const list = imageModels.value.length ? imageModels.value : (imageModel.value ? [imageModel.value] : [])
  return [...new Set(list.filter(Boolean))]
})
const videoWorkspace = computed(() => draft.creationMode === 'episodic' ? 'episodic' : 'whole')
const modelTabs = [
  { field: 'textModel', kind: 'text', label: '文本模型', tab: 'Agent', icon: Sparkles },
  { field: 'imageModel', kind: 'image', label: '图片模型', tab: '主体图', icon: Image },
  { field: 'videoModel', kind: 'video', label: '视频模型', tab: '视频', icon: Video },
] as const
const activeModelKind = ref<typeof modelTabs[number]['kind']>('text')
const activeModelTab = computed(() => modelTabs.find(tab => tab.kind === activeModelKind.value)!)
const videoModelOptions = computed(() => videoModels.value.filter(model => availableVideoResolutions(model, videoWorkspace.value).length))
const activeModelOptions = computed(() => ({ text: storyTextModels.value, image: imageModelOptions.value, video: videoModelOptions.value })[activeModelKind.value])
const modelDefaults = computed(() => ({ text: textModel.value, image: imageModel.value, video: defaultVideoModel(videoWorkspace.value) }))
const activeModelDefault = computed(() => modelDefaults.value[activeModelKind.value])


const filteredStyles = computed(() =>
  homeStyles.value.filter((s) => styleFilter.value === '全部' || s.category === styleFilter.value),
)

// 画风预设 137 张（现在走 OSS），一次性全渲染会让面板滚动发涩，
// 所以按页取：每页 24 张（6 列 × 4 行），纯前端切片，不影响筛选逻辑。
const STYLE_PAGE_SIZE = 24
const stylePage = ref(1)
const styleScroll = ref<HTMLElement | null>(null)

const stylePageCount = computed(() => Math.max(1, Math.ceil(filteredStyles.value.length / STYLE_PAGE_SIZE)))

const pagedStyles = computed(() => {
  const start = (stylePage.value - 1) * STYLE_PAGE_SIZE
  return filteredStyles.value.slice(start, start + STYLE_PAGE_SIZE)
})

function setStylePage(page: number) {
  const next = Math.min(Math.max(1, Math.round(page) || 1), stylePageCount.value)
  if (next === stylePage.value) return
  stylePage.value = next
  // 翻页后回到列表顶部：不然停在上一页的滚动位置，第一行会被切掉
  nextTick(() => {
    if (styleScroll.value) styleScroll.value.scrollTop = 0
  })
}

// 换分类后总数变了，回到第 1 页，避免停在空页
watch(styleFilter, () => {
  stylePage.value = 1
})

// 打开面板时跳到已选画风所在的那一页，不然选中项可能在第 6 页，看起来像没选中
watch(menu, (next) => {
  if (next) resetTilt()
  if (next !== 'style') return
  const idx = filteredStyles.value.findIndex((s) => s.name === draft.style)
  const target = idx >= 0 ? Math.floor(idx / STYLE_PAGE_SIZE) + 1 : 1
  stylePage.value = Math.min(target, stylePageCount.value)
  nextTick(() => {
    if (styleScroll.value) styleScroll.value.scrollTop = 0
  })
})

const creationHint = computed(() => {
  if (draft.creationMode === 'canvas') return t('名称会显示在画布和项目中心。创建画布不会调用模型。')
  if (draft.inputMode === 'script' && draft.prompt.trim() && draft.style) {
    return t('原版剧本 · 原文按顺序分集，不改写、不翻译；本步骤不调用模型、不扣积分。')
  }
  return ''
})

const creationModes = [
  ['whole', '整剧模式'],
  ['episodic', '逐集模式'],
  ['canvas', '画布模式'],
] as const

const availableCreationModes = computed(() =>
  creationModes.filter(([mode]) => mode !== 'canvas' || entCanvasAllowed.value),
)

const configuredBanners = ref<PCHomeBanner[] | null>(null)
const defaultBanners = computed(() => [
  { id: 'whole', title: '整剧创作', description: '从故事梗概到分集大纲，一次规划整部短剧', image: localReferenceUrl('style-044.webp') },
  { id: 'episodic', title: '逐集创作', description: '按集整理剧本、分镜和视频素材', image: localReferenceUrl('style-026.webp') },
  { id: 'templates', title: '创作模板', description: '从适合你的模板开始写故事', image: localReferenceUrl('style-002.webp') },
  ...(entCanvasAllowed.value ? [
    { id: 'canvas', title: '自由画布', description: '连接文字、图片、视频与声音，自由编排', image: localReferenceUrl('style-129.webp') },
  ] : []),
])

const homeBanners = computed(() => configuredBanners.value === null ? defaultBanners.value : configuredBanners.value.map((banner) => ({
  id: `pc:${banner.id}`,
  title: banner.title,
  badge: banner.badge,
  description: banner.subtitle,
  image: mediaUrl(banner.image),
  interactive: !!banner.link,
})))

function openHomeBanner(id: string) {
  if (id.startsWith('pc:')) {
    const link = configuredBanners.value?.find((banner) => banner.id === id.slice(3))?.link
    if (!link) return
    if (link.startsWith('/') && !link.startsWith('//')) {
      void router.push(link.startsWith('/#/') ? link.slice(2) : link)
    } else if (link.startsWith('https://')) {
      window.open(link, '_blank', 'noopener,noreferrer')
    }
    return
  }
  if (id === 'templates') {
    void router.push('/templates')
    return
  }
  if (id !== 'whole' && id !== 'episodic' && id !== 'canvas') return
  if (submitting.value) return
  selectCreationMode(id)
  cardEl.value?.scrollIntoView({ block: 'center' })
  if (id !== 'canvas') void nextTick(() => cardEl.value?.querySelector('textarea')?.focus({ preventScroll: true }))
}

watch([entCanvasAllowed, () => draft.creationMode], ([allowed, mode]) => {
  if (!allowed && mode === 'canvas') draft.creationMode = 'whole'
}, { immediate: true })

function selectCreationMode(mode: typeof draft.creationMode) {
  if (submitting.value || (mode === 'canvas' && !entCanvasAllowed.value)) return
  menu.value = ''
  if (mode === 'episodic' && draft.episodeCount < 1) draft.episodeCount = 1
  draft.creationMode = mode
  if (mode === 'canvas') void nextTick(() => canvasTitleEl.value?.focus({ preventScroll: true }))
}

/** 对应 data-action="create-menu" */
function toggleMenu(name: Menu) {
  menu.value = menu.value === name ? '' : name
  if (menu.value === 'models') void loadStudioConfig(auth.user?.id, { refresh: true })
}

function dismissCreationMenu(event: PointerEvent) {
  const target = event.target
  if (menu.value && target instanceof Element && !target.closest('.create-field, .style-panel, .home-style-trigger')) menu.value = ''
}

/** 对应 data-action="choose-create" */
function choose(field: Exclude<Menu, ''>, value: string | number) {
  if (field === 'duration') draft.duration = Number(value)
  else if (field === 'style') draft.style = String(value)
  else if (field === 'ratio') draft.ratio = String(value)
  else if (field === 'inputMode') draft.inputMode = String(value)
  else draft.language = String(value)
  // 选完类型/比例/语言/时长就收起，选画风后也收起（原项目同样如此）
  if (field !== 'style' || menu.value === 'style') menu.value = ''
}

/** 对应 validateCreation()：校验失败时把光标带到出问题的下拉上 */
function validate(): boolean {
  if (draft.creationMode === 'canvas') return true
  if (!draft.prompt.trim()) {
    toast(
      draft.creationMode === 'episodic'
        ? '请先填写第 1 集故事或剧本，也可以上传 TXT 文本。'
        : '请先填写故事想法、小说或完整剧本，也可以上传 TXT 文本。',
      true,
    )
    return false
  }
  if (!draft.inputMode) {
    menu.value = 'inputMode'
    toast(t('请选择创作类型，再继续开始创作。'), true)
    return false
  }
  if (stylesLoading.value) {
    toast(t('正在加载画风，请稍后重试'), true)
    return false
  }
  if (homeStyles.value.length && !selectedStyle.value) {
    menu.value = 'style'
    toast(t('请选择一种画风，再继续开始创作。'), true)
    return false
  }
  // 集数只在逐集模式校验：整剧模式按故事长度自动分集，没有这个输入。
  if (draft.creationMode === 'episodic') {
    const n = Number(draft.episodeCount)
    if (!Number.isInteger(n) || n < 1 || n > 120) {
      menu.value = 'duration'
      toast(t('集数请填写 1–120 的整数。'), true)
      return false
    }
  }
  return true
}

async function createAndOpenProject(input: CreateProjectInput) {
  submitting.value = true
  try {
    const project = await projects.create(input)
    await router.push(projectRoute({ id: project.id, creationMode: input.creationMode }))
  } catch {
    toast(projects.lastError || t('创建失败'), true)
  } finally {
    submitting.value = false
  }
}

async function submit() {
  if (submitting.value || !validate()) return
  const creationMode = draft.creationMode
  if (creationMode === 'canvas') {
    await createAndOpenProject({ title: canvasTitle.value.trim() || t('未命名画布'), creationMode })
    return
  }
  const title =
    draft.title.trim() ||
    draft.prompt.trim().replace(/\s+/g, ' ').slice(0, 20) ||
    '未命名项目'
  await createAndOpenProject({
    title,
    prompt: draft.prompt,
    inputMode: draft.inputMode,
    style: selectedStyle.value,
    creationMode,
    textModel: draft.textModel || undefined,
    imageModel: draft.imageModel || undefined,
    videoModel: draft.videoModel || undefined,
    language: draft.language,
    ratio: draft.ratio,
    duration: draft.duration,
    episodeCount: creationMode === 'episodic' ? draft.episodeCount : wholeEpisodeEstimate.value,
  })
}

/** 上传 TXT / DOC / DOCX：本地解析后填入正文（对齐原 document-import.js + app.js 的导入分支） */
const fileInput = ref<HTMLInputElement | null>(null)

function pickStoryFile() {
  fileInput.value?.click()
}

async function onStoryFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  try {
    const { text, kind } = await readStoryFile(file)
    if (draft.prompt.trim() && !(await confirmDialog(`已填写内容将被「${kind}」导入内容覆盖，继续吗？`))) return
    draft.prompt = text
    toast(`已导入${kind === 'DOCX' ? ' Word 文档' : '文本'} ${text.length} 字`)
  } catch (err) {
    toast(err instanceof Error ? err.message : '导入失败', true)
  }
}

onMounted(() => {
  try { localStorage.removeItem('tago-custom-styles') } catch { /* Storage can be unavailable. */ }
  getHomeStyles().then((styles) => {
    const configured = new Map<string, typeof homeStyles.value[number]>()
    for (const style of styles) {
      if (style.name && !configured.has(style.name)) configured.set(style.name, { name: style.name, category: style.description, image: style.imageUrl })
    }
    homeStyles.value = [...configured.values()]
  }).catch(() => { stylesFailed.value = true }).finally(() => { stylesLoading.value = false })
  getPCHomeBanners().then(({ configured, banners }) => {
    if (configured && Array.isArray(banners)) configuredBanners.value = banners
  }).catch(() => undefined)
  // 恢复「套用创作模板」桥接过来的首页草稿
  const pending = localStorage.getItem('qianfilm-home-draft')
  if (pending) {
    try {
      const d = JSON.parse(pending)
      Object.assign(draft, {
        title: typeof d.title === 'string' ? d.title : '',
        prompt: typeof d.prompt === 'string' ? d.prompt : '',
        inputMode: typeof d.inputMode === 'string' ? d.inputMode : '',
        style: typeof d.style === 'string' ? d.style : '',
        ratio: typeof d.ratio === 'string' ? d.ratio : '16:9',
        duration: typeof d.duration === 'number' ? d.duration : 90,
        creationMode: typeof d.creationMode === 'string' ? d.creationMode : 'whole',
        language: typeof d.language === 'string' ? d.language : '自动',
      })
      toast(t('模板已套用，请检查内容后开始创作'))
    } catch {
      /* 忽略损坏的草稿 */
    }
    localStorage.removeItem('qianfilm-home-draft')
  }
})
</script>

<template>
  <main class="tago-home" @pointerdown="dismissCreationMenu" @keydown.esc="menu = ''">
    <div class="home-atmosphere" aria-hidden="true" :style="{ '--home-bg': `url(${homeBackground})` }" />

    <section class="home-creation">
      <div class="home-intro">
        <p class="home-greeting"><span>Hey</span> {{ t('导演～') }}</p>
        <h1 class="home-title">
          <span class="home-title-lead">{{ t('这里是') }}</span> <span class="home-title-name">{{ t('千影') }}</span>
          {{ t('短剧创作工作台') }}
        </h1>
        <p class="home-subtitle">{{ t('您今天想创作什么内容？') }}</p>
      </div>

      <div
        ref="cardEl"
        class="creation-wrap"
        @pointermove="onCardMove"
        @pointerleave="resetTilt"
        @pointercancel="resetTilt"
      >
        <img class="creation-mascot" :src="homeMascot" alt="" width="1280" height="720" draggable="false" decoding="async" />
        <div class="tilt-glare" aria-hidden="true" />
        <form
          id="create-project"
          class="tago-create"
          :data-creation-mode="draft.creationMode"
          novalidate
          @submit.prevent="submit"
        >
          <div class="creation-mode-switch" role="group" :aria-label="t('选择创作模式')">
            <button
              v-for="[mode, label] in availableCreationModes"
              :key="mode"
              type="button"
              :aria-pressed="draft.creationMode === mode"
              :disabled="submitting"
              @click="selectCreationMode(mode)"
            >
              {{ t(label) }}
            </button>
          </div>
          <label v-if="draft.creationMode === 'canvas'" for="home-canvas-title" class="creation-hint">
            {{ t('画布名称') }}
          </label>
          <input
            v-if="draft.creationMode === 'canvas'"
            id="home-canvas-title"
            ref="canvasTitleEl"
            v-model="canvasTitle"
            type="text"
            class="tago-story-input canvas-name-input"
            name="title"
            :aria-describedby="creationHint ? 'creation-status' : undefined"
            :placeholder="t('给画布起个名字，例如：雨夜便利店')"
            maxlength="80"
          />
          <textarea
            v-else
            v-model="draft.prompt"
            class="tago-story-input"
            name="prompt"
            :aria-label="t('故事创作输入框')"
            aria-describedby="creation-status"
            :placeholder="draft.creationMode === 'episodic'
              ? '输入故事想法，或第 1 集的剧本；集数在下方设置，生成大纲时按每集时长拆分…'
              : '输入整部剧的故事想法、小说或完整剧本…'"
            maxlength="50000"
            required
          />

          <!-- 原版把 title 与 7 个创作参数写成 hidden input，共 8 个，
               用于原生表单提交时带上全部字段。少一个都会让 form 的子节点序列错位。 -->
          <input v-if="draft.creationMode !== 'canvas'" type="hidden" name="title" :value="draft.title" />
          <input v-if="draft.creationMode !== 'canvas'" type="hidden" name="ratio" :value="draft.ratio" />
          <input type="hidden" name="inputMode" :value="draft.inputMode" />
          <input v-if="draft.creationMode !== 'canvas'" type="hidden" name="duration" :value="draft.duration" />
          <input v-if="draft.creationMode !== 'canvas'" type="hidden" name="style" :value="selectedStyle" />
          <input type="hidden" name="episodeCount" :value="draft.episodeCount" />
          <input type="hidden" name="creationMode" :value="draft.creationMode" />
          <input type="hidden" name="language" :value="draft.language" />

          <div class="creation-toolbar">
            <button v-if="draft.creationMode !== 'canvas'" type="button" class="create-control home-icon-control"
              :aria-label="t('上传 TXT / DOC / DOCX')" :title="t('上传 TXT / DOC / DOCX')" @click="pickStoryFile">
              <AppIcon name="upload" />
            </button>

            <div v-if="draft.creationMode !== 'canvas'" class="create-field">
              <button
                type="button"
                class="create-control home-icon-control"
                :class="{ selected: menu === 'ratio' }"
                :aria-expanded="menu === 'ratio'"
                :aria-label="t('选择比例')"
                :title="`${t('选择比例')}：${draft.ratio}`"
                @click="toggleMenu('ratio')"
              >
                <RectangleHorizontal :size="17" aria-hidden="true" />
              </button>
              <Transition name="home-menu">
              <div v-if="menu === 'ratio'" class="create-popover ratio" role="listbox" :aria-label="t('选择比例')">
                <div class="popover-heading">{{ t('选择比例') }}</div>
                <button
                  v-for="r in RATIOS"
                  :key="r"
                  type="button"
                  role="option"
                  :aria-selected="draft.ratio === r"
                  @click="choose('ratio', r)"
                >
                  <span class="home-option-label"><i class="ratio-symbol" />{{ r }}</span>
                  <AppIcon v-if="draft.ratio === r" name="check" />
                </button>
              </div>
              </Transition>
            </div>

            <div class="create-field">
              <button
                type="button"
                class="create-control home-icon-control"
                :class="{ selected: menu === 'inputMode' }"
                :aria-expanded="menu === 'inputMode'"
                :aria-label="t('选择创作类型')"
                :title="draft.inputMode ? `${t('选择创作类型')}：${t(inputModeLabel)}` : t('选择创作类型')"
                @click="toggleMenu('inputMode')"
              >
                <ListTree :size="17" aria-hidden="true" />
              </button>
              <Transition name="home-menu">
              <div
                v-if="menu === 'inputMode'"
                class="create-popover inputMode"
                role="listbox"
                :aria-label="t('选择创作类型')"
              >
                <div class="popover-heading">{{ t('选择创作类型') }}</div>
                <button
                  v-for="[v, n, desc] in inputModes"
                  :key="v"
                  type="button"
                  role="option"
                  :aria-selected="draft.inputMode === v"
                  @click="choose('inputMode', v)"
                >
                  <span>{{ n }}</span>
                  <small>{{ desc }}</small>
                  <AppIcon v-if="draft.inputMode === v" name="check" />
                </button>
              </div>
              </Transition>
            </div>

            <div v-if="draft.creationMode !== 'canvas'" class="create-field">
              <button
                type="button"
                class="create-control home-icon-control"
                :class="{ selected: menu === 'duration' }"
                :aria-expanded="menu === 'duration'"
                :aria-label="draft.creationMode === 'episodic' ? t('选择单集时长与集数') : t('选择单集时长')"
                :title="draft.creationMode === 'episodic' ? `${durationLabel(draft.duration)} · ${t('{0} 集', draft.episodeCount)}` : `${t('单集时长')}：${durationLabel(draft.duration)}`"
                @click="toggleMenu('duration')"
              >
                <Clock :size="17" aria-hidden="true" />
              </button>
              <Transition name="home-menu">
              <div
                v-if="menu === 'duration'"
                class="create-popover duration"
                role="listbox"
                :aria-label="draft.creationMode === 'episodic' ? t('单集时长与集数') : t('单集时长')"
              >
                <div class="popover-heading">{{ t('单集时长') }}</div>
                <button
                  v-for="[v, n] in durations"
                  :key="v"
                  type="button"
                  role="option"
                  :aria-selected="draft.duration === v"
                  @click="choose('duration', v)"
                >
                  <span>{{ n }}</span>
                  <AppIcon v-if="draft.duration === v" name="check" />
                </button>
                <!-- 集数输入只属于逐集模式 -->
                <label v-if="draft.creationMode === 'episodic'" class="episode-count-label">
                  {{ t('集数') }}
                  <input
                    v-model.number="draft.episodeCount"
                    :aria-label="t('集数')"
                    type="number"
                    min="1"
                    max="120"
                  />
                </label>
                <small class="popover-note">{{
                  draft.creationMode === 'episodic'
                    ? t('支持 1–120 集：按集数生成大纲与分集剧本，每集都按上面的单集时长规划；后续还能逐集添加')
                     : fmt('整剧模式一次规划整部作品：每集 {0}，按故事长度自动分集（当前约 {1} 集），无需填集数', durationLabel(draft.duration), wholeEpisodeEstimate)
                }}</small>
              </div>
              </Transition>
            </div>

            <button
              v-if="draft.creationMode !== 'canvas'"
              type="button"
              class="create-control home-icon-control home-style-trigger"
              :class="{ selected: menu === 'style' }"
              :aria-expanded="menu === 'style'"
              :aria-label="t('选择风格')"
              :title="selectedStyle ? `${t('选择风格')}：${selectedStyle}` : t('选择风格')"
              @click="toggleMenu('style')"
            >
              <Palette :size="17" aria-hidden="true" />
            </button>

            <div class="create-field create-field-end">
              <button
                type="button"
                class="create-control home-icon-control"
                :class="{ selected: menu === 'language' }"
                :aria-expanded="menu === 'language'"
                :aria-label="t('对白语言')"
                :title="`${t('对白语言')}：${t(draft.language)}`"
                @click="toggleMenu('language')"
              >
                <Languages :size="17" aria-hidden="true" />
              </button>
              <Transition name="home-menu">
              <div v-if="menu === 'language'" class="create-popover language" role="listbox" :aria-label="t('对白语言')">
                <div class="popover-heading">{{ t('对白语言') }}</div>
                <button
                  v-for="l in ['自动', '中文', '英语', '日语', '韩语', '西班牙语']"
                  :key="l"
                  type="button"
                  role="option"
                  :aria-selected="draft.language === l"
                  @click="choose('language', l)"
                >
                  <span class="home-option-label"><Languages :size="15" aria-hidden="true" />{{ l }}</span>
                  <AppIcon v-if="draft.language === l" name="check" />
                </button>
              </div>
              </Transition>
            </div>

            <div v-if="draft.creationMode !== 'canvas'" class="create-field home-model-field">
              <button
                type="button"
                class="create-control home-icon-control home-model-trigger"
                :class="{ selected: menu === 'models' }"
                :aria-expanded="menu === 'models'"
                aria-haspopup="dialog"
                :aria-label="t('选择模型')"
                @click="toggleMenu('models')"
              >
                <Box :size="17" aria-hidden="true" />
              </button>
              <div v-if="!menu" class="home-model-summary" aria-hidden="true">
                <div v-for="tab in modelTabs" :key="tab.kind">
                  <component :is="tab.icon" :size="13" aria-hidden="true" /><span>{{ t(tab.kind === 'text' ? 'Agent模型' : tab.label) }}：</span>
                  <strong>{{ draft[tab.field] ? modelLabel(tab.kind, draft[tab.field]) : t('智能选择') }}</strong>
                </div>
              </div>
              <Transition name="home-menu">
              <div v-if="menu === 'models'" class="create-popover home-model-popover" role="dialog" :aria-label="t('模型选择')" @keydown.esc.stop="menu = ''">
                <div class="home-popover-tabs" role="group" :aria-label="t('模型类别')">
                  <button v-for="tab in modelTabs" :key="tab.field" type="button" :aria-pressed="activeModelKind === tab.kind" @click="activeModelKind = tab.kind">
                    {{ t(tab.tab) }}
                  </button>
                </div>
                <div :key="activeModelKind" class="home-model-options" role="listbox" :aria-label="t(activeModelTab.label)">
                  <button type="button" role="option" :aria-selected="!draft[activeModelTab.field]" @click="draft[activeModelTab.field] = ''">
                    <component :is="activeModelTab.icon" :size="16" aria-hidden="true" />
                    <span class="home-model-option-copy"><span>{{ t('跟随套餐默认模型') }}</span>
                      <small v-if="activeModelDefault">{{ modelLabel(activeModelTab.kind, activeModelDefault) }}</small>
                    </span>
                    <AppIcon v-if="!draft[activeModelTab.field]" name="check" />
                  </button>
                  <button v-for="model in activeModelOptions" :key="model" type="button" role="option"
                    :aria-selected="draft[activeModelTab.field] === model" @click="draft[activeModelTab.field] = model">
                    <component :is="activeModelTab.icon" :size="16" aria-hidden="true" />
                    <span class="home-model-option-copy">{{ modelLabel(activeModelTab.kind, model) }}
                      <span v-if="activeModelKind === 'video'" class="home-video-specs">
                        <small v-for="resolution in availableVideoResolutions(model, videoWorkspace)" :key="resolution">{{ resolution.toUpperCase() }}</small>
                      </span>
                    </span>
                    <AppIcon v-if="draft[activeModelTab.field] === model" name="check" />
                  </button>
                  <small v-if="!activeModelOptions.length" class="popover-note">{{ t('当前没有可选模型') }}</small>
                </div>
              </div>
              </Transition>
            </div>

            <button class="create-submit" type="submit" :disabled="submitting">
              {{ draft.creationMode === 'canvas' ? t('创建画布') : t('开始创作') }}
            </button>
          </div>

           <div v-if="creationHint" id="creation-status" class="creation-status" role="status">{{ creationHint }}</div>

        </form>

        <!-- 对应 stylePanel()：原版是 `</form>${stylePanel()}</div>`，
             也就是它在 <form> 之外、.creation-wrap 之内。位置影响 style-panel 的定位基准。 -->
        <Transition name="home-menu">
        <section v-if="draft.creationMode !== 'canvas' && menu === 'style'" class="style-panel" role="dialog" :aria-label="t('选择风格')" @keydown.esc.stop="menu = ''">
            <div class="style-panel-title">{{ t('画风列表') }}<button type="button" :aria-label="t('关闭')" @click="menu = ''">×</button></div>
            <div ref="styleScroll" class="style-scroll">
              <div v-if="homeStyles.length" class="style-section">
                <h3>{{ t('平台预设') }}</h3>
                <div class="style-filters">
                  <button
                    v-for="c in styleCategories"
                    :key="c"
                    type="button"
                    :class="{ active: styleFilter === c }"
                    @click="styleFilter = c"
                  >
                    {{ c }}
                  </button>
                </div>
              </div>
              <p v-else class="style-none" role="status">{{ t(stylesLoading ? '正在加载画风…' : stylesFailed ? '画风加载失败' : '暂无可选画风') }}</p>
              <div v-if="homeStyles.length" class="style-grid">
                <button
                  v-for="s in pagedStyles"
                  :key="s.name"
                  type="button"
                  class="style-card"
                  :class="{ selected: draft.style === s.name }"
                  @click="choose('style', s.name)"
                >
                  <img v-if="s.image"
                    :src="mediaUrl(s.image)"
                    loading="lazy"
                    decoding="async"
                    :alt="s.name"
                  />
                  <span>{{ s.name }}</span>
                  <AppIcon v-if="draft.style === s.name" name="check" />
                </button>
              </div>
            </div>
            <!-- 每页 24 张，翻页而不是一次性塞满 DOM（原版是长列表滚动，这里只改加载策略） -->
            <div v-if="stylePageCount > 1" class="style-pager">
              <button type="button" :disabled="stylePage <= 1" @click="setStylePage(stylePage - 1)">
                {{ t('上一页') }}
              </button>
              <span>{{ stylePage }} / {{ stylePageCount }}</span>
              <button type="button" :disabled="stylePage >= stylePageCount" @click="setStylePage(stylePage + 1)">
                {{ t('下一页') }}
              </button>
            </div>
        </section>
        </Transition>
      </div>

      <!-- 原版 import-text 是动态创建 <input type="file"> 挂到 body 上，
           这里用 Teleport 保持页面 DOM 不多出节点。 -->
      <Teleport to="body">
        <input ref="fileInput" type="file" accept=".txt,.doc,.docx" hidden @change="onStoryFile" />
      </Teleport>

    </section>

    <HomeBannerCarousel v-if="homeBanners.length" :items="homeBanners" @activate="openHomeBanner" />

    <GalleryView home />
    <IcpFooter class="home-icp-footer" />
  </main>
</template>

<style scoped>
/* ============================================================
   首页视觉：左侧问候语、玻璃质感输入卡、
   推荐轮播与公开作品。
   动画全部写死在 CSS 里（nth-child 控制错峰），不依赖 JS，
   所以无论脚本顺序如何都会播；系统「减少动态效果」时退化成淡入。
   ============================================================ */

.tago-home {
  padding-top: 18px;
  padding-bottom: 64px;
  --home-card: rgba(255, 255, 255, 0.045);
  --home-line: rgba(255, 255, 255, 0.1);
  --home-line-strong: rgba(255, 255, 255, 0.16);
  --home-text: rgba(255, 255, 255, 0.92);
  --home-muted: rgba(255, 255, 255, 0.55);
  --home-menu-surface: rgb(24 27 33 / 70%);
  --home-menu-line: rgb(255 255 255 / 18%);
}

/* 背景：整页固定一张图（bj.webp），上面压一层由浅到深的暗色，
   保证标题/卡片在图上依然清晰；底部自然淡出到纯色。 */
.tago-home .home-atmosphere {
  position: fixed;
  inset: 0;
  height: 100vh;
  width: 100%;
  background-image:
    linear-gradient(180deg, rgba(5, 8, 16, 0.3), rgba(5, 8, 16, 0.55) 52%, rgba(4, 6, 12, 0.92)),
    var(--home-bg);
  background-size: cover;
  background-position: center;
  background-repeat: no-repeat;
  mask-image: linear-gradient(#000 82%, transparent);
  -webkit-mask-image: linear-gradient(#000 82%, transparent);
  pointer-events: none;
  z-index: 0;
}

/* 内容浮在背景层之上 */
.home-creation,
.home-banners,
.home-icp-footer {
  position: relative;
  z-index: 1;
}

.home-creation { z-index: 2; }
.home-icp-footer { margin-top: 24px; }

/* Home introduction follows the left edge of the creation card. */
.home-intro {
  box-sizing: border-box;
  width: min(818px, calc(100% - 40px));
  margin: 15px auto 25px;
  padding-right: clamp(152px, 27vw, 255px);
  text-align: left;
}

.home-greeting,
.home-intro > .home-title {
  margin: 0;
  color: var(--home-text);
  font-family: system-ui, 'PingFang SC', 'Microsoft YaHei', 'Noto Sans SC', 'SourceHanSansCN', sans-serif;
  font-size: clamp(23px, 3.6vw, 36px);
  font-weight: 800;
  line-height: 1.32;
  letter-spacing: -0.035em;
}

.home-greeting span,
.home-title-lead { color: #aebcff; }

.home-intro > .home-title {
  margin-top: 4px;
  overflow-wrap: anywhere;
}

.home-title-name {
  color: #a7a2ff;
  background: linear-gradient(105deg, #e0aaff, #8ca4ff);
  -webkit-background-clip: text;
  background-clip: text;
  -webkit-text-fill-color: transparent;
  white-space: nowrap;
}

.home-subtitle {
  margin: 9px 0 0;
  color: #aab6ca;
  font-size: 13px;
  line-height: 1.55;
}

/* ---- 输入卡：玻璃质感 + 柔光描边 ---- */
.tago-home .creation-wrap {
  position: relative;
  padding: 2px;
  border-radius: 22px;
  background: linear-gradient(140deg, rgba(96, 165, 250, 0.55), rgba(96, 165, 250, 0.18) 45%, rgba(255, 255, 255, 0.06));
  box-shadow: 0 24px 60px -30px rgba(96, 165, 250, 0.55);
}

.tago-home .tago-create {
  position: relative;
  padding: 18px 20px 16px;
  border-radius: 20px;
  background: linear-gradient(180deg, rgba(16, 20, 34, 0.92), rgba(12, 15, 26, 0.96));
  border: 1px solid var(--home-line);
}

.tago-home .creation-hint {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  font-size: 12.5px;
  color: var(--home-muted);
  line-height: 1.7;
}

.creation-mode-switch {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  width: fit-content;
  max-width: 100%;
  margin: 0 0 12px;
  padding: 4px;
  border: 1px solid var(--home-line);
  border-radius: 13px;
  background: rgba(124, 176, 255, 0.06);
}

.creation-mode-switch button {
  min-height: 34px;
  padding: 4px clamp(10px, 2vw, 18px);
  border: 1px solid transparent;
  border-radius: 9px;
  background: transparent;
  color: var(--home-muted);
  font-size: 13px;
  font-weight: 600;
  white-space: nowrap;
  transition: background-color 0.18s ease, color 0.18s ease;
}

.creation-mode-switch button:hover:not(:disabled) {
  background: rgba(124, 176, 255, 0.09);
  color: var(--home-text);
}

.creation-mode-switch button[aria-pressed='true'] {
  border-color: rgba(140, 192, 255, 0.38);
  background: rgba(124, 176, 255, 0.16);
  color: #a8cdff;
}

.creation-mode-switch button:focus-visible {
  outline: 2px solid var(--primary-action-start);
  outline-offset: 2px;
}

.creation-mascot {
  position: absolute;
  right: clamp(-46px, -3.6vw, -16px);
  bottom: calc(100% - 22px);
  width: clamp(218px, 32vw, 360px);
  height: auto;
  pointer-events: none;
}

.tago-home .tago-story-input {
  margin: 14px 0 12px;
  padding: 12px 14px;
  min-height: 118px;
  border-radius: 14px;
  border: 1px solid var(--home-line);
  background: rgba(255, 255, 255, 0.025);
  color: var(--home-text);
  font-size: 14px;
  line-height: 1.7;
  resize: vertical;
}

.tago-home .tago-story-input:focus {
  outline: none;
  border-color: rgba(96, 165, 250, 0.55);
  box-shadow: 0 0 0 3px rgba(96, 165, 250, 0.16);
}

.tago-home .canvas-name-input {
  width: 100%;
  min-height: 49px;
  height: 49px;
  margin-top: 8px;
}

.tago-home .creation-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.tago-home .creation-toolbar .create-control {
  padding: 6px 12px;
  border-radius: 999px;
  border: 1px solid var(--home-line);
  background: rgba(255, 255, 255, 0.03);
  color: var(--home-muted);
  font-size: 12.5px;
  transition: color 0.18s ease, border-color 0.18s ease, background 0.18s ease;
}

/* 每个下拉的定位基准：按钮自己（tago.css 里那套 left:88/176/307px 是
   原版胶囊宽度下的硬编码坐标，这里改了胶囊尺寸后必须换成相对按钮定位）。 */
.tago-home .create-field {
  position: relative;
  display: inline-flex;
}

.tago-home :is(.create-field .create-popover, .style-panel, .home-model-summary) {
  border: 1px solid var(--home-menu-line);
  background: var(--home-menu-surface);
  color: var(--home-text);
  box-shadow: 0 18px 42px #0006;
  -webkit-backdrop-filter: blur(24px) saturate(135%);
  backdrop-filter: blur(24px) saturate(135%);
}

.tago-home .create-field .create-popover {
  --popover-text: #f0f0f1;
  --popover-muted: #c0c0c6;
  --popover-accent: rgb(255 255 255 / 10%);
  top: calc(100% + 8px);
  left: 0;
  right: auto;
  width: max-content;
  min-width: 160px;
  max-width: min(340px, calc(100vw - 40px));
  max-height: min(380px, 55dvh);
  z-index: 40;
  padding: 6px;
  border-radius: 16px;
  color: var(--popover-text);
  transform-origin: top center;
}

.tago-home .create-field .create-popover .popover-heading {
  flex: none;
  padding: 5px 9px;
  margin-bottom: 4px;
  border-radius: 10px;
  background: var(--popover-accent);
  color: var(--popover-text);
  font-size: 12px;
}

.tago-home .create-popover :is(button[role='option']) {
  border-radius: 10px;
  color: var(--popover-text);
  background: transparent;
  font-size: 13px;
}
.tago-home .create-popover :is(button[role='option']):is(:hover, :focus-visible, [aria-selected='true']) { background: var(--popover-accent); }
.tago-home .create-popover button[role='option'] small, .tago-home .create-popover .popover-note { color: var(--popover-muted); }
.home-option-label { display: flex; align-items: center; gap: 8px; }

.tago-home .create-field .create-popover.inputMode {
  width: min(320px, calc(100vw - 40px));
}

.tago-home .creation-toolbar .home-icon-control {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  padding: 0;
}
.tago-home .creation-toolbar .home-icon-control .icon { width: 17px; height: 17px; }

.home-model-summary { display: none; position: absolute; z-index: 41; bottom: calc(100% + 8px); left: 0; width: max-content; max-width: min(300px, calc(100vw - 40px)); padding: 8px 10px; border-radius: 12px; pointer-events: none; }
.home-model-trigger:is(:hover, :focus-visible) + .home-model-summary { display: grid; gap: 5px; }
.home-model-summary > div { display: flex; align-items: center; gap: 5px; min-width: 0; font-size: 12px; }
.home-model-summary svg, .home-model-summary span { color: var(--home-muted); flex: none; }
.home-model-summary strong { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.tago-home .home-model-field .home-model-popover {
  display: flex;
  flex-direction: column;
  width: min(310px, calc(100vw - 40px));
  left: 50%;
  right: auto;
  translate: -50% 0;
  overflow: hidden;
}
.home-popover-tabs { display: flex; gap: 4px; padding: 4px; margin-bottom: 4px; border-radius: 11px; background: var(--popover-accent); }
.home-popover-tabs button { flex: 1; min-height: 28px; padding: 0 10px; border: 0; border-radius: 8px; background: transparent; color: var(--popover-muted); font-size: 12px; }
.home-popover-tabs button:is(:hover, :focus-visible) { color: var(--popover-text); background: var(--popover-accent); }
.home-popover-tabs button[aria-pressed='true'] { background: var(--popover-text); color: #141415; }
.home-model-options { min-height: 0; overflow: auto; overscroll-behavior: contain; scrollbar-width: none; }
.home-model-options::-webkit-scrollbar, .tago-home .style-panel .style-scroll::-webkit-scrollbar { display: none; }
.home-model-options button { display: flex; align-items: center; gap: 8px; width: 100%; padding: 8px 10px; border: 0; text-align: left; }
.home-model-options button > svg { flex: none; width: 16px; height: 16px; }
.home-model-option-copy { display: grid; flex: 1; min-width: 0; gap: 3px; overflow-wrap: anywhere; }
.home-model-option-copy small { justify-self: start; padding: 1px 5px; border-radius: 5px; background: var(--popover-accent); }
.home-video-specs { display: flex; flex-wrap: wrap; gap: 4px; }
.home-model-options > .popover-note { display: block; padding: 8px; }

.tago-home .style-panel { position: absolute; z-index: 40; top: calc(100% + 12px); left: 50%; translate: -50% 0; box-sizing: border-box; width: min(860px, calc(100vw - 40px)); height: min(480px, 65dvh); margin: 0; border-radius: 18px; transform-origin: top center; }
.tago-home .style-panel-title, .tago-home .style-filters { border-radius: 10px; background: rgb(255 255 255 / 8%); padding: 5px 8px; }
.tago-home .style-panel-title { display: flex; align-items: center; justify-content: space-between; background: none; }
.tago-home .style-panel-title button { border: 0; background: none; color: inherit; font: inherit; padding: 0 5px; }
.tago-home .style-panel .style-scroll { scrollbar-width: none; }
.tago-home .style-panel .style-grid { grid-template-columns: repeat(5, minmax(0, 1fr)); gap: 10px; }
.tago-home .style-panel .style-card { position: relative; min-width: 0; aspect-ratio: 1; padding: 0; overflow: hidden; border-radius: 9px; }
.tago-home .style-panel .style-card img { display: block; width: 100%; height: 100%; object-fit: cover; }
.tago-home .style-panel .style-card span { position: absolute; inset: auto 0 0; color: white; background: linear-gradient(transparent, #000b); padding: 13px 8px 8px; text-align: left; }
.tago-home .style-panel .style-card .icon { position: absolute; top: 7px; right: 7px; color: white; background: #0009; border-radius: 4px; }
.tago-home .style-filters { flex-wrap: wrap; }
.tago-home .style-filters button.active { background: #f0f0f1; color: #141415; }

:global(html[data-theme='light']) .tago-home {
  --home-menu-surface: rgb(248 250 255 / 74%);
  --home-menu-line: rgb(30 40 65 / 18%);
}
:global(html[data-theme='light']) .tago-home .create-field .create-popover {
  --popover-text: #202535;
  --popover-muted: #555c6d;
  --popover-accent: rgb(30 40 65 / 8%);
}
:global(html[data-theme='light']) .home-popover-tabs button[aria-pressed='true'] { color: white; }
:global(html[data-theme='light']) .tago-home :is(.style-panel-title, .style-filters) { background: rgb(30 40 65 / 8%); }

.home-menu-enter-active { transition: opacity 240ms ease-out, transform 340ms cubic-bezier(.18,.88,.3,1); }
.home-menu-leave-active { transition: opacity 180ms ease-in, transform 210ms ease-in; pointer-events: none; }
.home-menu-enter-from { opacity: 0; transform: translateY(-14px) scale(.93); }
.home-menu-leave-to { opacity: 0; transform: translateY(-10px) scale(.95); }
@media (prefers-reduced-motion: reduce) { .home-menu-enter-active, .home-menu-leave-active { transition: none; } }

@media (max-width: 760px) {
  .tago-home .creation-toolbar { position: relative; }
  .tago-home .creation-toolbar .create-field { position: static; }
  .tago-home .creation-toolbar .create-field .create-popover { left: 0; right: auto; max-width: 100%; }
  .tago-home .creation-toolbar .home-model-popover { translate: none; }
  .tago-home .style-panel { width: 100%; }
  .tago-home .style-panel .style-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); }
}

/* 最右边那个语言下拉右对齐，避免超出卡片 */
.tago-home .create-field-end .create-popover {
  left: auto;
  right: 0;
}

.tago-home .creation-toolbar .create-control:hover,
.tago-home .creation-toolbar .create-control.selected {
  color: var(--home-text);
  border-color: var(--home-line-strong);
  background: rgba(255, 255, 255, 0.07);
}

.tago-home .create-submit {
  margin-left: auto;
  padding: 9px 26px;
  border: none;
  border-radius: 10px;
  font-size: 14px;
  font-weight: 600;
  color: var(--primary-action-foreground);
  background: var(--primary-action-gradient);
  box-shadow: 0 12px 28px -12px rgba(96, 165, 250, 0.85);
  transition: transform 0.16s ease, box-shadow 0.16s ease;
}

.tago-home .create-submit:hover:not(:disabled) {
  transform: translateY(-1px);
  box-shadow: 0 16px 34px -12px rgba(96, 165, 250, 0.95);
}

.tago-home .creation-status {
  margin-top: 10px;
  font-size: 12px;
  color: var(--home-muted);
}


/* ============================================================
   输入卡：3D 跟随鼠标倾斜 + 跟随指针的高光
   ============================================================ */
.tago-home .creation-wrap {
  transform: perspective(1400px) rotateX(var(--tilt-x, 0deg)) rotateY(var(--tilt-y, 0deg));
  transform-style: preserve-3d;
  transition:
    transform 0.55s cubic-bezier(0.22, 0.61, 0.36, 1),
    box-shadow 0.45s ease !important;
  will-change: transform;
}

/* transform 会把卡片变成一个独立的层叠上下文：不抬 z-index 的话，
   卡片上的下拉菜单会被后面的「整剧/逐集/画布」和能力卡整块盖住。
   这里把输入卡整体抬到内容层之上（导航是 30，菜单不会盖住导航）。 */
.tago-home .creation-wrap {
  z-index: 20;
}

/* 指针在卡上时把过渡压短，跟随更跟手；离开后回到 0.55s 平滑回正 */
.tago-home .creation-wrap.is-tilting {
  transition: transform 0.1s linear, box-shadow 0.45s ease !important;
  box-shadow: 0 34px 80px -36px rgba(96, 165, 250, 0.85);
}

.tilt-glare {
  position: absolute;
  inset: 2px;
  border-radius: 20px;
  pointer-events: none;
  opacity: 0;
  transition: opacity 0.3s ease !important;
  background: radial-gradient(
    420px circle at var(--tilt-mx, 50%) var(--tilt-my, 50%),
    rgba(255, 255, 255, 0.16),
    rgba(255, 255, 255, 0) 62%
  );
}

.tago-home .creation-wrap.is-tilting .tilt-glare {
  opacity: 1;
}

/* 指针设备才做倾斜，触屏保持静态 */
@media (hover: none) {
  .tago-home .creation-wrap {
    transform: none;
  }
}

/* ============================================================
   鼠标 hover：卡片抬起 + 描边提亮 + 阴影，插画/图片轻微放大
   ============================================================ */
.create-control,
.create-submit {
  transition:
    transform 0.34s cubic-bezier(0.22, 0.61, 0.36, 1),
    box-shadow 0.34s ease,
    border-color 0.34s ease,
    background-color 0.34s ease,
    color 0.34s ease,
    opacity 0.34s ease !important;
}

.create-submit:hover:not(:disabled) {
  transform: translateY(-2px) scale(1.02);
}

/* ============================================================
   入场动画：纯 CSS，按顺序错峰
   ------------------------------------------------------------
   标题不走通用的上浮（那样像普通卡片），单独一套「字距收紧」入场：
   千影从 0.46em 收到 0.2em、同时淡入 —— 片头字幕的经典做法。
   ============================================================ */
.home-intro,
.creation-wrap,
.home-atmosphere {
  animation: home-pop 0.7s cubic-bezier(0.22, 0.61, 0.36, 1) both !important;
}

.home-intro {
  animation-delay: 0.02s !important;
}
.creation-wrap {
  animation-delay: 0.12s !important;
}

/* 弹出感：从下方 26px 处浮起并轻微放大。
   注意 home-pop 是十几个元素（卡片、输入框、区块）共用的通用上浮，
   绝不能在这里加 text-shadow 之类的文字装饰，否则会给每个元素都套上。 */
@keyframes home-pop {
  0% {
    opacity: 0;
    translate: 0 26px;
    scale: 0.975;
  }
  60% {
    opacity: 1;
  }
  100% {
    opacity: 1;
    translate: 0 0;
    scale: 1;
  }
}

/* 手机：标题缩小、区块左右各留 14px，避免横向溢出 */
@media (max-width: 600px) {
  .creation-mascot {
    right: -10px;
    bottom: calc(100% - 11px);
    width: clamp(138px, 42vw, 198px);
  }
  .home-intro {
    width: calc(100% - 28px);
    margin-bottom: 14px;
    padding-right: 0;
  }
  .home-subtitle {
    font-size: 12.5px;
  }
  .tago-home .creation-wrap {
    width: calc(100% - 28px);
    margin-top: clamp(62px, 20vw, 91px);
  }
}
</style>
