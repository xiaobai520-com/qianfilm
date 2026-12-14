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
import AppIcon from '@/components/AppIcon.vue'
import ProjectCard from '@/components/ProjectCard.vue'
import { useProjectStore, type CreateProjectInput } from '@/stores/project'
import { useDraftStore } from '@/stores/draft'
import { useAuthStore } from '@/stores/auth'
import { referenceUrl, localReferenceUrl } from '@/assets/reference'
import homeBackground from '@/assets/bj.webp'
import canvasModeImage from '@/assets/Image.png'
import { STYLE_CATALOG, RATIOS, styleCategories, entCanvasAllowed, storyTextModels, textModel, imageModel, imageModels, loadStudioConfig } from '@/config/studio'
import { durationLabel, durations, fmt, inputModes } from '@/utils/format'
import { readStoryFile } from '@/utils/document-import'
import { projectRoute } from '@/utils/projectRoute'
import { getPreferences, postStyle } from '@/api/workspace'
import { createBook, createTemplate } from '@/api/writing'
import { toast } from '@/composables/toast'
import { confirmDialog, promptDialog, promptTextDialog, formDialog } from '@/composables/confirm'
import { t } from '@/i18n'

const router = useRouter()
const projects = useProjectStore()
const auth = useAuthStore()

type Menu = '' | 'ratio' | 'inputMode' | 'duration' | 'language' | 'style' | 'textModel' | 'imageModel'

// 对应原项目 state.draft（app.js:151），抽到共享 store 供「使用教程 → 填入示例开始」跨组件写入
const { draft } = useDraftStore()

// 对应 state.createMenu / state.styleFilter / state.customStyles
const menu = ref<Menu>('')
const styleFilter = ref('全部')
const customStyles = ref<string[]>(loadCustomStyles())
const submitting = ref(false)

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
 * 灵感推荐：从风格库里随机抽 4 个，点「换一批」重新抽。
 * 抽过的会先避开，凑不满 4 个时才放重复，保证每次点都有变化。
 */
const inspireSeed = ref(0)
const inspireStyles = computed(() => {
  inspireSeed.value // 依赖：点一次换一批就重算
  const pool = STYLE_CATALOG.filter((s) => !!s.image)
  if (pool.length <= 4) return pool
  const picked: typeof pool = []
  const used = new Set<number>()
  while (picked.length < 4 && used.size < pool.length) {
    const i = Math.floor(Math.random() * pool.length)
    if (used.has(i)) continue
    used.add(i)
    picked.push(pool[i])
  }
  return picked
})

/** 换一批：换 key 让卡片重新挂载，入场动画顺带重播一次 */
const inspireKey = ref(0)
function shuffleInspire() {
  inspireSeed.value += 1
  inspireKey.value += 1
}

/** 灵感推荐：点了直接把风格填进创作卡，并滚回输入框 */
function pickStyle(name: string) {
  choose('style', name)
  document.getElementById('create-project')?.scrollIntoView({ behavior: 'smooth', block: 'center' })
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

const creationModeLabel = computed(
  () => ({ canvas: '画布模式', whole: '整剧模式', episodic: '逐集模式' })[draft.creationMode],
)

const inputModeLabel = computed(
  () => inputModes.find(([v]) => v === draft.inputMode)?.[1] || '选择创作类型',
)

const selectedTextModelLabel = computed(() => draft.textModel || textModel.value || t('文本模型'))
const imageModelOptions = computed(() => {
  const list = imageModels.value.length ? imageModels.value : (imageModel.value ? [imageModel.value] : [])
  return [...new Set(list.filter(Boolean))]
})
const selectedImageModelLabel = computed(() => draft.imageModel || imageModel.value || t('图片模型'))

/** 原项目 state.projects.filter(p=>!p.archived).slice(0,2) —— 首页只展示两个 */
const recent = computed(() => projects.list.filter((p) => !p.archived).slice(0, 2))

const filteredStyles = computed(() =>
  STYLE_CATALOG.filter((s) => styleFilter.value === '全部' || s.category === styleFilter.value),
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
  if (next !== 'style') return
  const idx = filteredStyles.value.findIndex((s) => s.name === draft.style)
  const target = idx >= 0 ? Math.floor(idx / STYLE_PAGE_SIZE) + 1 : 1
  stylePage.value = Math.min(target, stylePageCount.value)
  nextTick(() => {
    if (styleScroll.value) styleScroll.value.scrollTop = 0
  })
})

/** 对应原项目 home() 里的 creationStatus() */
const creationStatus = computed(() => {
  if (draft.creationMode === 'canvas') {
    return { mode: '', hint: '自由组织文字、角色、图片与视频。创建画布不会调用模型。' }
  }
  const missing = [
    !draft.prompt.trim() && '填写故事内容',
    !draft.inputMode && '选择创作类型',
    !draft.style && '选择画风',
  ].filter(Boolean) as string[]
  if (draft.inputMode === 'script' && !missing.length) {
    return { mode: '', hint: '原版剧本 · 原文按顺序分集，不改写、不翻译；本步骤不调用模型、不扣积分。' }
  }
  const mode =
    draft.creationMode === 'episodic'
      ? `逐集模式 · 共 ${draft.episodeCount} 集，每集 ${durationLabel(draft.duration)}`
      : // 整剧模式不报集数：集数由故事长度决定，用户不需要（也不应该）填。
        `整剧模式 · 每集 ${durationLabel(draft.duration)}，按故事长度自动分集（约 ${wholeEpisodeEstimate.value} 集）`
  return {
    mode,
    hint: missing.length
      ? `下一步：${missing.join(' → ')}`
      : '已准备好，点击「开始创作」进入工作台',
  }
})

const modeCards = [
  ['whole', '整剧模式', 'AI一次性规划好整部剧内容', referenceUrl('whole.png')],
  ['episodic', '逐集模式', '逐集添加故事或者剧本内容', referenceUrl('episode.png')],
  // 画布模式卡片改用真实画布工作台截图（assets/Image.png），
  // 与整剧/逐集卡片的「界面截图」风格统一，一眼能看出进去是什么样子。
  ['canvas', '画布模式', '自由编排素材，连接创作灵感', canvasModeImage],
] as const

/** 套餐关掉画布时直接不展示这张卡（后端 Create 也会拒，这里只是别让人白点） */
const cards = computed(() => modeCards.filter((c) => c[0] !== 'canvas' || entCanvasAllowed.value))

function modeBg(url: string) {
  return `linear-gradient(90deg,rgba(5,10,18,.4),rgba(5,10,18,.05)),url('${url}')`
}

/** 画风卡片走 OSS；万一 OSS 上缺这张，退回打包进前端的本地图，避免裂图 */
function onStyleImageError(e: Event, file: string) {
  const img = e.target as HTMLImageElement
  if (img.dataset.fallback) return
  const local = localReferenceUrl(file)
  if (local && local !== img.src) {
    img.dataset.fallback = '1'
    img.src = local
  }
}

function loadCustomStyles(): string[] {
  try {
    const saved = JSON.parse(localStorage.getItem('tago-custom-styles') || '[]')
    return Array.isArray(saved) ? saved.filter((v) => typeof v === 'string' && v.length <= 100).slice(0, 100) : []
  } catch {
    return []
  }
}

function saveCustomStyles() {
  localStorage.setItem('tago-custom-styles', JSON.stringify(customStyles.value))
}

/** 故事表单只切换整剧和逐集，画布由独立的卡片打开。 */
function switchCreation() {
  selectCreationMode(draft.creationMode === 'whole' ? 'episodic' : 'whole')
  // 集数只在逐集模式有意义（计划集数 = 一次要规划多少集）。
  // 整剧模式按故事长度自动分集，切过去时保留 draft.episodeCount 无副作用，
  // 切回逐集模式还能接着用上次填的数。
  if (draft.episodeCount < 1) draft.episodeCount = 1
}

function selectCreationMode(mode: typeof draft.creationMode) {
  if (submitting.value) return
  menu.value = ''
  if (mode === 'canvas') {
    if (entCanvasAllowed.value) {
      void createAndOpenProject({ title: t('未命名画布'), creationMode: 'canvas' })
    }
    return
  }
  draft.creationMode = mode
}

/** 对应 data-action="create-menu" */
function toggleMenu(name: Menu) {
  menu.value = menu.value === name ? '' : name
  if (menu.value === 'textModel' || menu.value === 'imageModel') void loadStudioConfig(auth.user?.id, { refresh: true })
}

/** 对应 data-action="choose-create" */
function choose(field: Exclude<Menu, ''>, value: string | number) {
  if (field === 'duration') draft.duration = Number(value)
  else if (field === 'style') draft.style = String(value)
  else if (field === 'ratio') draft.ratio = String(value)
  else if (field === 'inputMode') draft.inputMode = String(value)
  else if (field === 'textModel') draft.textModel = String(value)
  else if (field === 'imageModel') draft.imageModel = String(value)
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
  if (!draft.style) {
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
  const isCanvas = creationMode === 'canvas'
  const title =
    draft.title.trim() ||
    draft.prompt.trim().replace(/\s+/g, ' ').slice(0, 20) ||
    (isCanvas ? t('未命名画布') : '未命名项目')
  await createAndOpenProject({
    title,
    prompt: draft.prompt,
    inputMode: draft.inputMode,
    style: isCanvas ? undefined : draft.style,
    creationMode,
    textModel: !isCanvas && draft.textModel ? draft.textModel : undefined,
    imageModel: !isCanvas && draft.imageModel ? draft.imageModel : undefined,
    language: draft.language,
    ratio: isCanvas ? undefined : draft.ratio,
    duration: isCanvas ? undefined : draft.duration,
    episodeCount: isCanvas ? 1 : creationMode === 'episodic' ? draft.episodeCount : wholeEpisodeEstimate.value,
  })
}

async function addCustomStyle() {
  const name = await promptDialog(t('自定义风格名称'))
  if (!name) return
  const v = name.trim().slice(0, 100)
  if (!v || customStyles.value.includes(v)) return
  // 先本地生效再同步服务端，失败回滚（原版直接走 POST /preferences/styles）
  customStyles.value.push(v)
  saveCustomStyles()
  draft.style = v
  menu.value = ''
  postStyle(v).catch(() => {
    removeCustomStyle(v)
    toast(t('风格保存失败，请稍后重试'), true)
  })
}

function removeCustomStyle(name: string) {
  customStyles.value = customStyles.value.filter((v) => v !== name)
  saveCustomStyles()
  postStyle(name, 'remove').catch(() => undefined)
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

/** 长篇小说分章：单个表单（书名 + 正文 + 分章方式 + 目标字数），对齐原 story-import-form。 */
async function importBook() {
  const values = await formDialog(
    t('长篇小说分章'),
    [
      { name: 'title', label: t('书名'), type: 'text', value: draft.title || t('我的小说'), maxlength: 80, required: true },
      {
        name: 'text',
        label: t('小说正文'),
        type: 'textarea',
        maxlength: 1000000,
        required: true,
        placeholder: t('粘贴完整小说，或先在首页导入 TXT / DOCX 文件'),
        rows: 14,
      },
      {
        name: 'mode',
        label: t('分章方式'),
        type: 'select',
        value: 'headings',
        options: [
          ['headings', t('优先识别章标题')],
          ['length', t('按字数分章')],
        ],
      },
      { name: 'targetLength', label: t('无标题或超长章的目标字数'), type: 'number', value: 8000, min: 500, max: 30000, required: true },
    ],
    { intro: t('识别“第一章”“第1章”“Chapter 1”等标题。没有标题时按字数分段，保存前可预览。'), submitText: t('保存到小说库') },
  )
  if (!values) return
  if (!values.text.trim()) {
    toast(t('小说正文不能为空'), true)
    return
  }
  try {
    await createBook({
      title: values.title.trim(),
      text: values.text,
      mode: values.mode,
      targetLength: Number(values.targetLength),
    })
    toast(t('小说已保存到小说库'))
    await router.push('/books')
  } catch (err) {
    toast(err instanceof Error ? err.message : t('保存失败'), true)
  }
}

/** 保存为模板：单个表单（名称 + 说明 + 正文 + 创作类型），对齐原 story-template-form。 */
async function saveAsTemplate() {
  const values = await formDialog(
    t('保存为模板'),
    [
      { name: 'name', label: t('模板名称'), type: 'text', value: draft.title || t('我的创作模板'), maxlength: 80, required: true },
      { name: 'description', label: t('用途说明'), type: 'text', maxlength: 240 },
      {
        name: 'prompt',
        label: t('模板正文'),
        type: 'textarea',
        value: draft.prompt,
        maxlength: 50000,
        required: true,
        rows: 10,
      },
      {
        name: 'inputMode',
        label: t('创作类型'),
        type: 'select',
        value: draft.inputMode || 'idea',
        options: [
          ['idea', t('故事想法')],
          ['novel', t('小说改编')],
          ['adapt', t('剧本改编')],
          ['script', t('原版剧本')],
        ],
      },
    ],
    { submitText: t('保存个人模板') },
  )
  if (!values) return
  try {
    await createTemplate({
      name: values.name.trim(),
      description: values.description,
      prompt: values.prompt,
      inputMode: values.inputMode,
      style: draft.style,
      ratio: draft.ratio,
      duration: draft.duration,
      language: draft.language,
    })
    toast(t('已保存为个人模板'))
    await router.push('/templates')
  } catch (err) {
    toast(err instanceof Error ? err.message : t('保存失败'), true)
  }
}

onMounted(() => {
  projects.fetchList({ archived: 'false' }).catch(() => undefined)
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
  // 自定义风格与服务端同步（原版存 preferences.styles）
  getPreferences()
    .then((prefs) => {
      if (Array.isArray(prefs.styles)) {
        customStyles.value = prefs.styles.filter((v) => typeof v === 'string').slice(0, 100)
        saveCustomStyles()
      }
    })
    .catch(() => undefined)
})
</script>

<template>
  <main class="tago-home">
    <div class="home-atmosphere" aria-hidden="true" :style="{ '--home-bg': `url(${homeBackground})` }" />

    <section class="home-creation">
      <p class="home-kicker">
        <span class="kicker-line" aria-hidden="true" />
        <span class="kicker-text">{{ t('AI 短剧创作工作台') }}</span>
        <span class="kicker-line" aria-hidden="true" />
      </p>
      <!-- 标题只留「千影」两个字：平面字，不做任何厚度/描边/掠光。
           原来那套三层结构（千影 + QIANFILM + 让故事成为影片）信息过载，
           而且立体字的侧壁在小字号下只会显脏，所以整体回到最简。 -->
      <h1 class="home-title" :aria-label="t('千影 QianFilm，让故事成为影片')">
        <span class="home-title-name" aria-hidden="true">千影</span>
      </h1>
      <p class="home-subtitle">{{ t('输入创意，一键生成短剧脚本、镜头与视频素材') }}</p>

      <div
        ref="cardEl"
        class="creation-wrap"
        @pointermove="onCardMove"
        @pointerleave="resetTilt"
        @pointercancel="resetTilt"
      >
        <div class="tilt-glare" aria-hidden="true" />
        <form
          id="create-project"
          class="tago-create"
          :data-creation-mode="draft.creationMode"
          novalidate
          @submit.prevent="submit"
        >
          <div class="creation-hint">
            <button
              type="button"
              class="creation-mode-name"
              :aria-label="t('点击切换创作模式')"
              :disabled="submitting"
              @click="switchCreation"
            >
              {{ creationModeLabel }}
            </button>
            <span>
              {{
                draft.creationMode === 'canvas'
                  ? '自由组织文字、角色、图片与视频，按自己的节奏创作'
                  : `输入你的${
                      draft.creationMode === 'whole' ? '一个故事想法、整本小说或者完整剧本' : '本集故事或者剧本内容'
                    }开始创作 `
              }}
              <small>{{
                draft.creationMode === 'canvas' ? t('（可留空直接创建）') : t('（支持 TXT / DOC / DOCX，长篇可分章）')
              }}</small>
            </span>
          </div>

          <textarea
            v-model="draft.prompt"
            class="tago-story-input"
            name="prompt"
            :aria-label="t('故事创作输入框')"
            aria-describedby="creation-status"
            :placeholder="
              draft.creationMode === 'canvas'
                ? '记录一个灵感（选填），或直接创建空白画布…'
                : draft.creationMode === 'episodic'
                  ? '输入故事想法，或第 1 集的剧本；集数在下方设置，生成大纲时按每集时长拆分…'
                  : '输入整部剧的故事想法、小说或完整剧本…'
            "
            maxlength="50000"
            required
          />

          <!-- 原版把 title 与 7 个创作参数写成 hidden input，共 8 个，
               用于原生表单提交时带上全部字段。少一个都会让 form 的子节点序列错位。 -->
          <input type="hidden" name="title" :value="draft.title" />
          <input v-if="draft.creationMode !== 'canvas'" type="hidden" name="ratio" :value="draft.ratio" />
          <input type="hidden" name="inputMode" :value="draft.inputMode" />
          <input v-if="draft.creationMode !== 'canvas'" type="hidden" name="duration" :value="draft.duration" />
          <input v-if="draft.creationMode !== 'canvas'" type="hidden" name="style" :value="draft.style" />
          <input type="hidden" name="episodeCount" :value="draft.episodeCount" />
          <input type="hidden" name="creationMode" :value="draft.creationMode" />
          <input type="hidden" name="language" :value="draft.language" />

          <div class="creation-toolbar">
            <button type="button" class="create-control" @click="pickStoryFile">
              <AppIcon name="upload" /> {{ t('上传 TXT / DOC / DOCX') }}
            </button>

            <div v-if="draft.creationMode !== 'canvas'" class="create-field">
              <button
                type="button"
                class="create-control"
                :class="{ selected: menu === 'ratio' }"
                role="button"
                :aria-expanded="menu === 'ratio'"
                :aria-label="t('选择比例')"
                @click="toggleMenu('ratio')"
              >
                <i class="ratio-symbol" /> {{ draft.ratio }}
              </button>
              <div v-if="menu === 'ratio'" class="create-popover ratio" role="listbox" :aria-label="t('选择比例')">
                <button
                  v-for="r in RATIOS"
                  :key="r"
                  type="button"
                  role="option"
                  :aria-selected="draft.ratio === r"
                  @click="choose('ratio', r)"
                >
                  <span>▱ {{ r }}</span>
                  <AppIcon v-if="draft.ratio === r" name="check" />
                </button>
              </div>
            </div>

            <div class="create-field">
              <button
                type="button"
                class="create-control"
                :class="{ selected: menu === 'inputMode' }"
                :aria-expanded="menu === 'inputMode'"
                :aria-label="t('选择创作类型')"
                @click="toggleMenu('inputMode')"
              >
                {{ inputModeLabel }} <AppIcon name="down" />
              </button>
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
            </div>

            <div v-if="draft.creationMode !== 'canvas'" class="create-field">
              <button
                type="button"
                class="create-control"
                :class="{ selected: menu === 'duration' }"
                :aria-expanded="menu === 'duration'"
                :aria-label="draft.creationMode === 'episodic' ? t('选择单集时长与集数') : t('选择单集时长')"
                @click="toggleMenu('duration')"
              >
                <!-- 整剧模式不显示集数：那是一整部，集数由故事长度决定。
                     只有逐集模式才显示「共 N 集」这个计划值。 -->
                {{ durationLabel(draft.duration) }}<template v-if="draft.creationMode === 'episodic'">
                  · {{ draft.episodeCount }} 集</template>
                <AppIcon name="down" />
              </button>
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
            </div>

            <button
              v-if="draft.creationMode !== 'canvas'"
              type="button"
              class="create-control"
              :class="{ selected: menu === 'style' }"
              :aria-expanded="menu === 'style'"
              :aria-label="t('选择风格')"
              @click="toggleMenu('style')"
            >
              {{ draft.style || t('选择风格') }}
            </button>

            <div class="create-field create-field-end">
              <button
                type="button"
                class="create-control"
                :class="{ selected: menu === 'language' }"
                :aria-expanded="menu === 'language'"
                :aria-label="t('对白语言')"
                @click="toggleMenu('language')"
              >
                对白语言：{{ draft.language }} <AppIcon name="down" />
              </button>
              <div v-if="menu === 'language'" class="create-popover language" role="listbox" :aria-label="t('对白语言')">
                <button
                  v-for="l in ['自动', '中文', '英语', '日语', '韩语', '西班牙语']"
                  :key="l"
                  type="button"
                  role="option"
                  :aria-selected="draft.language === l"
                  @click="choose('language', l)"
                >
                  <span>{{ l }}</span>
                  <AppIcon v-if="draft.language === l" name="check" />
                </button>
              </div>
            </div>

            <div v-if="draft.creationMode !== 'canvas'" class="create-field">
              <button
                type="button"
                class="create-control create-model-control"
                :class="{ selected: menu === 'textModel' }"
                :aria-expanded="menu === 'textModel'"
                :aria-label="t('选择文本模型')"
                :title="selectedTextModelLabel"
                @click="toggleMenu('textModel')"
              >
                <span>{{ selectedTextModelLabel }}</span><AppIcon name="down" />
              </button>
              <div v-if="menu === 'textModel'" class="create-popover text-model-popover" role="listbox" :aria-label="t('文本模型')">
                <div class="popover-heading">{{ t('文本模型') }}</div>
                <button type="button" role="option" :aria-selected="!draft.textModel" @click="choose('textModel', '')">
                  <span>{{ t('跟随套餐默认模型') }}</span>
                  <AppIcon v-if="!draft.textModel" name="check" />
                </button>
                <button
                  v-for="model in storyTextModels"
                  :key="model"
                  type="button"
                  role="option"
                  :aria-selected="draft.textModel === model"
                  @click="choose('textModel', model)"
                >
                  <span>{{ model }}</span><AppIcon v-if="draft.textModel === model" name="check" />
                </button>
                <small v-if="!storyTextModels.length" class="popover-note">{{ t('当前没有可选的文本模型') }}</small>
              </div>
            </div>

            <div v-if="draft.creationMode !== 'canvas'" class="create-field">
              <button
                type="button"
                class="create-control create-model-control"
                :class="{ selected: menu === 'imageModel' }"
                :aria-expanded="menu === 'imageModel'"
                :aria-label="t('选择图片模型')"
                :title="selectedImageModelLabel"
                @click="toggleMenu('imageModel')"
              >
                <span>{{ selectedImageModelLabel }}</span><AppIcon name="down" />
              </button>
              <div v-if="menu === 'imageModel'" class="create-popover text-model-popover" role="listbox" :aria-label="t('图片模型')">
                <div class="popover-heading">{{ t('图片模型') }}</div>
                <button type="button" role="option" :aria-selected="!draft.imageModel" @click="choose('imageModel', '')">
                  <span>{{ t('跟随套餐默认模型') }}</span>
                  <AppIcon v-if="!draft.imageModel" name="check" />
                </button>
                <button
                  v-for="model in imageModelOptions"
                  :key="model"
                  type="button"
                  role="option"
                  :aria-selected="draft.imageModel === model"
                  @click="choose('imageModel', model)"
                >
                  <span>{{ model }}</span><AppIcon v-if="draft.imageModel === model" name="check" />
                </button>
                <small v-if="!imageModelOptions.length" class="popover-note">{{ t('当前没有可选的图片模型') }}</small>
              </div>
            </div>

            <button class="create-submit" type="submit" :disabled="submitting">
              {{ draft.creationMode === 'canvas' ? t('创建画布') : t('开始创作') }}
            </button>
          </div>

          <div id="creation-status" class="creation-status" role="status">
            <strong v-if="creationStatus.mode">{{ creationStatus.mode }}</strong>
            <span>{{ creationStatus.hint }}</span>
          </div>

        </form>

        <!-- 对应 stylePanel()：原版是 `</form>${stylePanel()}</div>`，
             也就是它在 <form> 之外、.creation-wrap 之内。位置影响 style-panel 的定位基准。 -->
        <section v-if="draft.creationMode !== 'canvas' && menu === 'style'" class="style-panel" :aria-label="t('选择风格')">
            <div class="style-panel-title">{{ t('画风列表') }}</div>
            <div ref="styleScroll" class="style-scroll">
              <div class="style-section">
                <h3>{{ t('我的风格') }}</h3>
                <button type="button" class="btn small" @click="addCustomStyle">
                  <AppIcon name="plus" />{{ t('自定义风格') }}
                </button>
              </div>
              <div v-if="customStyles.length" class="custom-style-list">
                <template v-for="name in customStyles" :key="name">
                  <button class="btn small" type="button" @click="choose('style', name)">{{ name }}</button>
                  <button
                    type="button"
                    class="btn small"
                    :aria-label="`移除风格 ${name}`"
                    @click="removeCustomStyle(name)"
                  >
                    ×
                  </button>
                </template>
              </div>
              <p v-else class="style-none">{{ t('暂无自定义风格') }}</p>

              <div class="style-section">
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

              <div class="style-grid">
                <button
                  v-for="s in pagedStyles"
                  :key="s.name"
                  type="button"
                  class="style-card"
                  :class="{ selected: draft.style === s.name }"
                  @click="choose('style', s.name)"
                >
                  <img
                    :src="referenceUrl(s.image, 240)"
                    loading="lazy"
                    decoding="async"
                    :alt="s.name"
                    @error="onStyleImageError($event, s.image)"
                  />
                  <span>{{ s.name }}</span>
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
            <button type="button" class="style-close" @click="menu = ''">{{ t('关闭') }}</button>
        </section>
      </div>

      <!-- 对应 storyTools.homeTools()：与 .creation-wrap 同级，直接挂在 .home-creation 下，
           宽度按整行算；放进 .creation-wrap 会跟着 818px 收窄。 -->
      <div class="story-home-tools">
        <button type="button" class="btn small" @click="importBook">{{ t('长篇小说分章') }}</button>
        <a class="btn small" href="/templates" @click.prevent="router.push('/templates')">{{ t('选择创作模板') }}</a>
        <button type="button" class="btn small" @click="saveAsTemplate">{{ t('保存为模板') }}</button>
      </div>

      <!-- 原版 import-text 是动态创建 <input type="file"> 挂到 body 上，
           这里用 Teleport 保持页面 DOM 不多出节点。 -->
      <Teleport to="body">
        <input ref="fileInput" type="file" accept=".txt,.doc,.docx" hidden @change="onStoryFile" />
      </Teleport>

      <!-- 原项目里 .creation-mode-cards 挂在 .home-creation 下、.creation-wrap 之外，
           宽度是整行 1401 而不是 818，卡片才能并排撑开。位置不要往 .creation-wrap 里挪。 -->
      <div class="creation-mode-cards" role="group" :aria-label="t('选择创作模式')">
        <button
          v-for="[key, title, desc, img] in cards"
          :key="key"
          type="button"
          :aria-pressed="key === 'canvas' ? undefined : draft.creationMode === key"
          :disabled="submitting"
          class="creation-mode-card"
          :class="[`mode-${key}`, { active: draft.creationMode === key }]"
          :style="{ backgroundImage: modeBg(img) }"
          @click="selectCreationMode(key)"
        >
          <strong>{{ title }}</strong>
          <span>{{ desc }}</span>
          <small v-if="key === 'whole'">{{ t('推荐') }}</small>
        </button>
      </div>
    </section>

    <section class="home-features" :aria-label="t('能做什么')">
      <article class="feature-card">
        <div class="feature-icon"><AppIcon name="spark" /></div>
        <h3>{{ t('智能剧本生成') }}</h3>
        <p>{{ t('输入创意，一键生成短剧剧本：分集纲、场次、角色、台词与旁白，直接进入制作。') }}</p>
        <div class="feature-art art-script" aria-hidden="true">
          <span class="art-line" /><span class="art-line short" /><span class="art-line" /><span class="art-line tiny" />
        </div>
      </article>
      <article class="feature-card">
        <div class="feature-icon"><AppIcon name="scene" /></div>
        <h3>{{ t('镜头画面拆解') }}</h3>
        <p>{{ t('按故事或分镜拆成一个个镜头，自动补齐景别、运镜与画面提示词，方便逐镜生成。') }}</p>
        <div class="feature-art art-shot" aria-hidden="true">
          <span class="art-frame" /><span class="art-frame small" /><span class="art-frame" />
        </div>
      </article>
      <article class="feature-card">
        <div class="feature-icon"><AppIcon name="film" /></div>
        <h3>{{ t('视频素材制作') }}</h3>
        <p>{{ t('按镜头生成视频素材，支持多模型、多比例与首尾帧，配套字幕和配乐一起导出。') }}</p>
        <div class="feature-art art-video" aria-hidden="true">
          <span class="art-play"><AppIcon name="play" /></span>
        </div>
      </article>
    </section>

    <section class="home-gallery">
      <div class="gallery-main">
        <div class="home-section-heading">
          <h2>{{ t('热门创作') }}</h2>
          <a href="/projects" @click.prevent="router.push('/projects')">{{ t('查看全部 →') }}</a>
        </div>
        <div class="recent-projects">
          <template v-if="recent.length">
            <ProjectCard v-for="p in recent" :key="p.id" :project="p" />
          </template>
          <a v-else class="recent-empty" href="/projects" @click.prevent="router.push('/projects')">
            <AppIcon name="folder" />
            <span>{{ t('暂无项目，开始你的第一部作品') }}</span>
          </a>
        </div>

        <div class="home-links">
          <a class="link-pill" href="/books" @click.prevent="router.push('/books')">{{ t('打开小说库') }}</a>
          <a class="link-pill" href="/templates" @click.prevent="router.push('/templates')">{{ t('选择模板') }}</a>
          <button class="link-pill" type="button" @click="router.push('/projects')">{{ t('查看创作流程') }}</button>
        </div>
      </div>

      <aside class="gallery-side">
        <div class="home-section-heading">
          <h2>{{ t('灵感推荐') }}</h2>
          <button type="button" class="heading-action" @click="shuffleInspire">
            <AppIcon name="refresh" />{{ t('换一批') }}
          </button>
        </div>
        <div :key="inspireKey" class="inspire-list">
          <button
            v-for="st in inspireStyles"
            :key="st.name"
            type="button"
            class="inspire-card"
            @click="pickStyle(st.name)"
          >
            <img :src="referenceUrl(st.image, 240)" loading="lazy" decoding="async" :alt="st.name" />
            <span>{{ st.name }}</span>
          </button>
        </div>
      </aside>
    </section>
  </main>
</template>

<style scoped>
/* ============================================================
   首页视觉：对齐参考稿 —— 居中大标题 + 副标、玻璃质感输入卡、
   三张能力卡、热门创作 / 灵感推荐两栏。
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
  --home-accent: #60a5fa;
  --home-accent-2: #4f93f7;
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
.home-features,
.home-gallery {
  position: relative;
  z-index: 1;
}

/* ---- 标题区 ---- */
/* 上方小字：宽字距 + 两侧渐隐细线，压住整块的「高级感」 */
.home-kicker {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 16px;
  margin: 0 0 16px;
  font-size: 11px;
  font-weight: 400;
  letter-spacing: 0.44em;
  text-indent: 0.44em;
  color: #93a5be;
}

.kicker-line {
  display: block;
  width: 40px;
  height: 1px;
  background: linear-gradient(90deg, rgba(96, 165, 250, 0), rgba(96, 165, 250, 0.8));
}

.kicker-line:last-of-type {
  background: linear-gradient(90deg, rgba(96, 165, 250, 0.8), rgba(96, 165, 250, 0));
}

/* ============================================================
   主标题：只有两个字
   ------------------------------------------------------------
   2026-11-11 用户明确要求：只留「千影」，改小，不要立体。
   原来的三层（千影 / ── QIANFILM ── / 让故事成为影片）已删两行，
   立体侧壁 + 掠光也一并退役 —— 现在的厚度是 0，唯一的装饰是
   背后的冷蓝光晕（下面 .home-title::before），字安静浮在光里。
   ============================================================ */
.home-creation > h1.home-title {
  position: relative;
  isolation: isolate;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 0;
  max-width: 100%;
  margin: 4px auto 18px;
  /* 上下留给光晕溢出，左右不能留：::before 的负 left/right 会把 h1 的
     scrollWidth 撑到 clientWidth + 20~34px（实测 390px 屏上 385 vs 362），
     而 .tago-home 是 overflow:hidden，多出来那圈光晕被硬切，
     右边缘会看到一条突兀的亮痕。左右靠 ::before 自身宽度自适应即可。 */
  padding: 8px 0 0;
  /* 光晕的 title-breathe 会 scale(1.06)，仍然把 scrollWidth 顶出 1~10px。
     clip 只裁溢出、不建立滚动容器，也不会像 hidden 那样影响外部布局，
     正好把这点残余溢出收干净，避免 .tago-home 的 overflow:hidden 再切一刀。 */
  overflow: clip;
  font-family: 'SourceHanSansCN', 'Source Han Sans CN', 'QianFilm Sans', 'Noto Sans SC',
    'PingFang SC', 'Microsoft YaHei', sans-serif;
  font-weight: 400;
  letter-spacing: 0;
  text-align: center;
}

/* 标题背后的冷蓝光晕：与背景光带同源，让文字浮在光里而不是贴在一块黑板上。
   inset 的左右两值保持 0：光晕本来就是径向渐变、到边缘已经透明，
   不需要靠负 inset 再往外扩，扩了只会把父级 h1 的 scrollWidth 撑超并触发裁切。 */
.home-title::before {
  content: '';
  position: absolute;
  inset: -34% 0 -26%;
  z-index: -1;
  /* background:
    radial-gradient(ellipse 52% 60% at 50% 44%, rgba(72, 132, 255, 0.24), transparent 68%),
    radial-gradient(ellipse 24% 38% at 50% 42%, rgba(150, 190, 255, 0.15), transparent 70%); */
  pointer-events: none;
  animation: title-breathe 9s ease-in-out infinite;
}

@keyframes title-breathe {
  0%,
  100% {
    opacity: 0.72;
    transform: scale(1);
  }
  50% {
    opacity: 1;
    transform: scale(1.06);
  }
}

/* ---- 千影 ----
   纯平面：没有侧壁、没有描边、没有掠光。
   之前那套「::before 克隆字下移当侧壁」在 82px 上成立，但字一旦缩小，
   侧壁露出的边宽不变而笔画变细，比例立刻失衡、看着像糊了一层脏边；
   而且「立体」这件事在这版设计里并不是必需品 —— 标题只需要安静地待在光晕里。
   保留的只有一条：字面用的浅钢蓝竖向渐变（顶白底蓝），它给的是「金属片」的
   质地而不是厚度，单层也能成立。 */
.home-title-name {
  display: block;
  padding: 0 0.04em;
  /* 34px 起跳、封顶 54px。上一版 82px 已经压到输入卡，再砍一档让首屏呼吸。 */
  font-size: clamp(34px, 3.9vw, 54px);
  font-weight: 400;
  line-height: 1.1;
  letter-spacing: 0.2em;
  text-indent: 0.2em;
  color: transparent;
  background: linear-gradient(178deg, #ffffff 0%, #eef5ff 38%, #c3d7ef 76%, #a6bedd 100%);
  -webkit-background-clip: text;
  background-clip: text;
  /* 只留一层柔光落影，把字从背景里托起来一点点，不做厚度 */
  text-shadow: 0 10px 26px rgba(6, 18, 38, 0.55);
}

/* QIANFILM 与标语已从模板移除（标题只留「千影」两个字），
   对应样式一并删掉，避免残留选择器继续被 @media 里的规则覆盖。 */

.home-subtitle {
  margin: 12px auto 26px;
  max-width: 640px;
  font-size: 14px;
  letter-spacing: 0.05em;
  text-align: center;
  color: #8d9bb0;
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

.tago-home .creation-mode-name {
  flex: none;
  padding: 3px 10px;
  border-radius: 999px;
  /* 原来这里是薄荷绿，与冷蓝主色冲突；改成同色系淡蓝，靠明度区分而非换色 */
  border: 1px solid rgba(124, 176, 255, 0.42);
  background: rgba(124, 176, 255, 0.14);
  color: #a8cdff;
  font-size: 12px;
  font-weight: 600;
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

.tago-home .create-field .create-popover {
  top: calc(100% + 8px);
  left: 0;
  right: auto;
  width: max-content;
  min-width: 100%;
  max-width: min(340px, calc(100vw - 40px));
  z-index: 40;
}

.tago-home .create-field .create-popover.inputMode {
  width: min(320px, calc(100vw - 40px));
}

.tago-home .create-model-control {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 225px;
}

.tago-home .create-model-control span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tago-home .create-field .text-model-popover {
  max-height: 300px;
  overflow-y: auto;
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
  color: #fff;
  background: linear-gradient(120deg, var(--home-accent), var(--home-accent-2));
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

.tago-home .story-home-tools {
  display: flex;
  justify-content: center;
  gap: 10px;
  flex-wrap: wrap;
  margin-top: 14px;
}

/* ---- 三张能力卡 ---- */
.home-features {
  width: min(1076px, calc(100% - 48px));
  margin: 34px auto 0;
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 16px;
}

.feature-card {
  position: relative;
  overflow: hidden;
  padding: 18px;
  min-height: 158px;
  border-radius: 18px;
  border: 1px solid var(--home-line);
  background: var(--home-card);
  transition: transform 0.22s ease, border-color 0.22s ease, background 0.22s ease;
}

.feature-card:hover {
  transform: translateY(-3px);
  border-color: var(--home-line-strong);
  background: rgba(255, 255, 255, 0.06);
}

.feature-icon {
  width: 34px;
  height: 34px;
  display: grid;
  place-items: center;
  border-radius: 10px;
  background: rgba(96, 165, 250, 0.16);
  color: #bfdbfe;
  margin-bottom: 12px;
}

.feature-icon .icon {
  width: 18px;
  height: 18px;
}

.feature-card h3 {
  margin: 0 0 8px;
  max-width: 62%;
  font-size: 15.5px;
  font-weight: 600;
  color: var(--home-text);
}

.feature-card p {
  margin: 0;
  max-width: 62%;
  font-size: 12.5px;
  line-height: 1.75;
  color: var(--home-muted);
}

/* 每张卡右下角一小块渐变「插画」，纯 CSS，不额外加载图片 */
.feature-art {
  position: absolute;
  right: 14px;
  bottom: 16px;
  width: 96px;
  height: 92px;
  border-radius: 16px;
  opacity: 0.9;
  pointer-events: none;
}

.art-script {
  background: radial-gradient(120% 120% at 20% 20%, rgba(96, 165, 250, 0.55), rgba(96, 165, 250, 0) 70%);
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 7px;
  padding: 0 18px;
}

.art-script .art-line {
  height: 5px;
  border-radius: 3px;
  background: rgba(255, 255, 255, 0.35);
}

.art-script .art-line.short {
  width: 62%;
}

.art-script .art-line.tiny {
  width: 40%;
  background: rgba(255, 255, 255, 0.22);
}

.art-shot {
  background: radial-gradient(120% 120% at 80% 20%, rgba(88, 160, 255, 0.5), rgba(88, 160, 255, 0) 70%);
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
}

.art-shot .art-frame {
  width: 22px;
  height: 34px;
  border-radius: 6px;
  border: 1px solid rgba(255, 255, 255, 0.45);
  background: rgba(255, 255, 255, 0.12);
}

.art-shot .art-frame.small {
  height: 24px;
  opacity: 0.7;
}

.art-video {
  background: radial-gradient(120% 120% at 50% 30%, rgba(124, 176, 255, 0.42), rgba(124, 176, 255, 0) 70%);
  display: grid;
  place-items: center;
}

.art-video .art-play {
  width: 40px;
  height: 40px;
  display: grid;
  place-items: center;
  border-radius: 50%;
  border: 1px solid rgba(255, 255, 255, 0.5);
  background: rgba(255, 255, 255, 0.12);
  color: #eaf3ff;
}

.art-video .art-play .icon {
  width: 16px;
  height: 16px;
}

/* ---- 热门创作 / 灵感推荐 ---- */
.home-gallery {
  width: min(1076px, calc(100% - 48px));
  margin: 30px auto 0;
  display: grid;
  grid-template-columns: minmax(0, 1.35fr) minmax(0, 1fr);
  gap: 26px;
  align-items: start;
}

.home-section-heading {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}

.home-section-heading h2 {
  margin: 0;
  font-size: 17px;
  font-weight: 600;
  color: var(--home-text);
}

.home-section-heading a,
.home-section-heading span {
  font-size: 12px;
  color: var(--home-muted);
  text-decoration: none;
}

.home-section-heading a:hover {
  color: #bfdbfe;
}

.home-gallery .recent-projects {
  display: grid;
  /* 原版 tago.css 就是固定两列（`repeat(2,minmax(0,1fr))`）+ 固定高度，
     两者是配套的：两张卡并排一行。这里之前写成 auto-fill minmax(230px,1fr)，
     手机端 .home-gallery 只有 328px 宽，放不下 230*2+14，于是塌成单列，
     两张卡上下排成两行 —— 这就是「灵感推荐被热门创作盖住」的根因。
     改回两列，与原版一致，也保证永远只有一行。 */
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px;
  /* 原版把这里写死成固定高度（桌面 227px、手机 175px）。万一将来行数真的变多
     （比如放宽了项目数上限），固定高度会让卡片从盒子底下溢出来压住下一区块。
     解除固定高度，让容器跟着行数长。卡片自身高度仍由原版规则管，视觉一致。 */
  height: auto;
}

.home-gallery .recent-empty {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 26px 18px;
  border-radius: 16px;
  border: 1px dashed var(--home-line-strong);
  color: var(--home-muted);
  font-size: 13px;
  text-decoration: none;
}

.inspire-list {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}

.inspire-card {
  position: relative;
  overflow: hidden;
  aspect-ratio: 4 / 3;
  padding: 0;
  border-radius: 14px;
  border: 1px solid var(--home-line);
  background: rgba(255, 255, 255, 0.04);
  cursor: pointer;
  transition: transform 0.2s ease, border-color 0.2s ease;
}

.inspire-card:hover {
  transform: translateY(-2px);
  border-color: rgba(96, 165, 250, 0.55);
}

.inspire-card img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  display: block;
  opacity: 0.85;
}

.inspire-card span {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  padding: 18px 10px 8px;
  font-size: 12.5px;
  color: #fff;
  text-align: left;
  background: linear-gradient(180deg, rgba(6, 9, 18, 0), rgba(6, 9, 18, 0.85));
}

.home-links {
  display: flex;
  gap: 10px;
  flex-wrap: wrap;
  margin-top: 16px;
}

.link-pill {
  padding: 7px 14px;
  border-radius: 999px;
  border: 1px solid var(--home-line);
  background: rgba(255, 255, 255, 0.03);
  color: var(--home-muted);
  font-size: 12.5px;
  text-decoration: none;
  cursor: pointer;
  transition: color 0.18s ease, border-color 0.18s ease;
}

.link-pill:hover {
  color: var(--home-text);
  border-color: var(--home-line-strong);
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

/* 「换一批」：区块标题右侧的小按钮 */
.heading-action {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 10px;
  border-radius: 999px;
  border: 1px solid var(--home-line);
  background: rgba(255, 255, 255, 0.03);
  color: var(--home-muted);
  font-size: 12px;
  cursor: pointer;
  transition:
    color 0.24s ease,
    border-color 0.24s ease,
    transform 0.24s ease !important;
}

.heading-action .icon {
  width: 12px;
  height: 12px;
}

.heading-action:hover {
  color: var(--home-text);
  border-color: rgba(96, 165, 250, 0.6);
  transform: translateY(-1px);
}

.heading-action:active {
  transform: rotate(180deg);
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
.feature-card,
.inspire-card,
.creation-mode-card,
.home-gallery .tago-project-card,
.home-gallery .recent-empty,
.link-pill,
.create-control,
.create-submit,
.feature-icon,
.feature-art,
.inspire-card img,
.inspire-card span,
.project-background {
  transition:
    transform 0.34s cubic-bezier(0.22, 0.61, 0.36, 1),
    box-shadow 0.34s ease,
    border-color 0.34s ease,
    background-color 0.34s ease,
    color 0.34s ease,
    opacity 0.34s ease !important;
}

.feature-card:hover {
  transform: translateY(-6px);
  border-color: rgba(96, 165, 250, 0.5);
  background: rgba(255, 255, 255, 0.07);
  box-shadow: 0 22px 46px -22px rgba(96, 165, 250, 0.75);
}

.feature-card:hover .feature-icon {
  transform: translateY(-2px) scale(1.1) rotate(-6deg);
  background: rgba(96, 165, 250, 0.32);
  color: #eaf3ff;
}

.feature-card:hover .feature-art {
  transform: translateY(-4px) scale(1.06);
}

.feature-card:hover h3 {
  color: #fff;
}

.inspire-card:hover {
  transform: translateY(-5px);
  border-color: rgba(96, 165, 250, 0.65);
  box-shadow: 0 20px 40px -20px rgba(96, 165, 250, 0.8);
}

.inspire-card:hover img {
  transform: scale(1.08);
  opacity: 1;
}

.inspire-card:hover span {
  color: #fff;
  padding-bottom: 10px;
}

/* 模式卡选中态：原版是薄荷绿描边 + 绿色「推荐」角标（tago.css），
   与冷蓝主题冲突，这里统一换成冷蓝。放在 scoped 里靠 [data-v-*] 提升特异性，
   不用 !important 也能盖住原版 —— 原版选择器是 `.creation-mode-card.active`。 */
.tago-home .creation-mode-card.active {
  border-color: rgba(140, 192, 255, 0.85);
  box-shadow:
    0 0 0 3px rgba(96, 165, 250, 0.18),
    inset 0 0 30px rgba(0, 0, 0, 0.2);
}

.tago-home .creation-mode-card small {
  color: #06192e;
  background: #a6d0ff;
}

.creation-mode-card:focus-visible {
  outline: 2px solid rgba(124, 176, 255, 0.9);
  outline-offset: 4px;
}

.creation-mode-card:hover {
  transform: translateY(-4px);
  border-color: rgba(124, 176, 255, 0.62);
  box-shadow: 0 18px 36px -20px rgba(96, 165, 250, 0.75);
}

.home-gallery .tago-project-card:hover {
  transform: translateY(-5px);
  border-color: rgba(96, 165, 250, 0.55);
  box-shadow: 0 22px 44px -22px rgba(96, 165, 250, 0.8);
}

.home-gallery .tago-project-card:hover .project-background {
  transform: scale(1.06);
}

.home-gallery .recent-empty:hover {
  transform: translateY(-3px);
  border-color: rgba(96, 165, 250, 0.55);
  color: var(--home-text);
}

.link-pill:hover {
  transform: translateY(-2px);
  border-color: rgba(96, 165, 250, 0.6);
  box-shadow: 0 10px 24px -14px rgba(96, 165, 250, 0.8);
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
.home-kicker,
.home-subtitle,
.creation-wrap,
.story-home-tools,
.creation-mode-card,
.feature-card,
.home-section-heading,
.recent-projects > *,
.inspire-card,
.home-links,
.home-atmosphere {
  animation: home-pop 0.7s cubic-bezier(0.22, 0.61, 0.36, 1) both !important;
}

/* 标题入场：只有一层字了，就只留「字距收紧 + 淡入」。
   原来还从「纯平」长到「有厚度」，现在没有厚度这回事，动画也别再假装有。 */
.home-title {
  animation: title-fade 0.9s ease-out both !important;
}
.home-title-name {
  animation: title-tighten 1.2s cubic-bezier(0.16, 0.84, 0.28, 1) both !important;
}

@keyframes title-fade {
  from {
    opacity: 0;
  }
  to {
    opacity: 1;
  }
}

@keyframes title-tighten {
  0% {
    opacity: 0;
    letter-spacing: 0.46em;
    text-indent: 0.46em;
    filter: blur(7px);
  }
  55% {
    opacity: 1;
    filter: blur(0);
  }
  100% {
    opacity: 1;
    letter-spacing: 0.2em;
    text-indent: 0.2em;
    filter: blur(0);
  }
}

.home-kicker {
  animation-delay: 0.02s !important;
}
.home-subtitle {
  animation-delay: 0.06s !important;
}
.creation-wrap {
  animation-delay: 0.12s !important;
}
.story-home-tools {
  animation-delay: 0.2s !important;
}
.creation-mode-card:nth-child(1) {
  animation-delay: 0.26s !important;
}
.creation-mode-card:nth-child(2) {
  animation-delay: 0.32s !important;
}
.creation-mode-card:nth-child(3) {
  animation-delay: 0.38s !important;
}
.feature-card:nth-child(1) {
  animation-delay: 0.4s !important;
}
.feature-card:nth-child(2) {
  animation-delay: 0.46s !important;
}
.feature-card:nth-child(3) {
  animation-delay: 0.52s !important;
}
.home-gallery .gallery-main .home-section-heading {
  animation-delay: 0.56s !important;
}
.home-gallery .gallery-side .home-section-heading {
  animation-delay: 0.6s !important;
}
.recent-projects > *:nth-child(1),
.inspire-list .inspire-card:nth-child(1) {
  animation-delay: 0.62s !important;
}
.recent-projects > *:nth-child(2),
.inspire-list .inspire-card:nth-child(2) {
  animation-delay: 0.68s !important;
}
.recent-projects > *:nth-child(3),
.inspire-list .inspire-card:nth-child(3) {
  animation-delay: 0.74s !important;
}
.recent-projects > *:nth-child(n + 4),
.inspire-list .inspire-card:nth-child(n + 4) {
  animation-delay: 0.8s !important;
}
.home-links {
  animation-delay: 0.86s !important;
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
  .home-creation > h1.home-title {
    margin: 2px 14px 18px;
    padding: 4px 0 0;
  }
  .home-title-name {
    font-size: clamp(30px, 9.6vw, 40px);
    letter-spacing: 0.16em;
    text-indent: 0.16em;
  }
  .home-subtitle {
    margin: 8px 14px 18px;
    font-size: 12.5px;
  }
  .tago-home .creation-wrap {
    width: calc(100% - 28px);
  }
  .home-features,
  .home-gallery {
    width: calc(100% - 28px);
  }
  .feature-card h3,
  .feature-card p {
    max-width: 58%;
  }
  .feature-art {
    width: 78px;
    height: 76px;
    right: 10px;
    bottom: 12px;
  }
}

/* 窄屏：能力卡与两栏都改成单列 */
@media (max-width: 1080px) {
  .home-features {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .home-gallery {
    grid-template-columns: minmax(0, 1fr);
  }
}

@media (max-width: 720px) {
  .home-features {
    grid-template-columns: minmax(0, 1fr);
  }
  .inspire-list {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
