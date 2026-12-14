<script setup lang="ts">
/**
 * 外层框架，对应原项目 app.js:235 的 shell()。
 *
 * 结构：.tago-shell[.home-shell] >
 *        .tago-announcement + .tago-nav(.tago-brand/.tago-main-links/.tago-account)
 *        + content
 *
 * 导航重排（样式见 styles/overrides.css）：
 *   [tago-brand 品牌字标] → [tago-main-links 六个主入口]
 *   → [tago-account 购买积分 → 工作空间 → 中/EN → 教程 → 任务 → 账号]
 * 原版把「工作空间」「界面语言」做成原生 select、账号入口拆成「个人空间」+头像两颗，
 * 这里统一成 34px 控件 + details 弹层，窄屏再折成「品牌/操作 + 导航」两行。
 *
 * 原项目里 isCloud() 决定是否渲染「购买积分」和「团队空间」。
 * 新工程有真实账号体系（本机 MySQL 账号），按云端版渲染这两项，与线上站点一致。
 */
import { computed, h, onBeforeUnmount, onMounted, ref } from 'vue'
import { RouterView, useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useDraftStore, samples } from '@/stores/draft'
import { activeWorkspace, selectWorkspace } from '@/stores/workspace'
import { billingApi } from '@/api/billing'
import { listJobsPage } from '@/api/workspace'
import { onJobEvent } from '@/composables/useJobEvents'
import { openDialog, closeDialog } from '@/composables/dialog'
import AppIcon from '@/components/AppIcon.vue'
import NavLangSwitch from '@/components/NavLangSwitch.vue'
import NavThemeSwitch from '@/components/NavThemeSwitch.vue'
import { assetUrl } from '@/assets'
import { mediaUrl } from '@/utils/media'
import { APP_VERSION, liveMode, dramaReady } from '@/config/studio'
import {
  ADMIN_ENTRY_ENABLED,
  DOWNLOAD_ENTRY_ENABLED,
  PROMOTION_ENTRY_ENABLED,
} from '@/config/features'
import { t, locale } from '@/i18n'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const draftStore = useDraftStore()

// 原项目：[['home','首页'],['projects','项目中心'],['assets','资产中心'],
//          ['books','小说库'],['templates','创作模板'],['promotion','推广中心']]
// 短剧是 v2 新增栏目，排在小说库之后（同样属于「内容源」这一档）。
// 广场同样新增，跟在创作模板之后 —— 它消费的是「导出后的成片」，是创作链路的下游。
//
// 【白模预演入口已下线】2026-11-25 用户要求去掉。
// 它的能力（81,326 素材 / 13 层天气 / 13 种地形 / 机位分镜 / 8 项导出）
// 已经全部并进画布里的「3D 导演台」节点，侧边栏再留一个独立入口
// 会让用户以为这是两个不同的东西、不知道该用哪个。
// 路由 /truman-map 与 /truman-studio 仍然保留（老链接、书签不报 404），
// 只是不再出现在导航里。
const links = [
  { key: 'home', label: '首页', to: '/home' },
  { key: 'projects', label: '项目中心', to: '/projects' },
  { key: 'assets', label: '资产中心', to: '/assets' },
  { key: 'books', label: '小说库', to: '/books' },
  { key: 'dramas', label: '短剧', to: '/dramas' },
  { key: 'templates', label: '创作模板', to: '/templates' },
  { key: 'gallery', label: '广场', to: '/gallery' },
  { key: 'promotion', label: '推广中心', to: '/promotion' },
] as const

/**
 * 实际渲染的导航项：
 * - 短剧入口要跟着后端开关走。后端未接数据源时不注册 /dramas 路由，
 *   这里也不显示，否则用户点进去只会看到一个 404 页。
 * - 推广中心由 PROMOTION_ENTRY_ENABLED 控制（2026-11-18 用户要求先隐藏）。
 */
const visibleLinks = computed(() =>
  links.filter((l) => {
    if (l.key === 'dramas') return dramaReady.value
    if (l.key === 'promotion') return PROMOTION_ENTRY_ENABLED
    return true
  }),
)

const isHome = computed(() => route.name === 'home')
/** 画布是全屏工作区：不显示站点导航，画布自己贴四角浮动（对齐 libtv）。 */
const isCanvas = computed(() => route.name === 'canvas')

/** 原项目：route===key || (key==='projects' && route==='project') */
function isActive(key: string) {
  const name = String(route.name || '')
  return name === key || (key === 'projects' && name === 'project')
}

const displayName = computed(() => auth.user?.displayName || 'guest')
const initial = computed(() => displayName.value.slice(0, 1) || 'G')
/** 个人中心可上传头像；没设置时退回昵称首字圆圈 */
const avatarSrc = computed(() => (auth.user?.avatar ? mediaUrl(auth.user.avatar) : ''))

/* ---------------------------------------------------------------------------
 * 工作空间下拉，对应原 teamTools.picker()：
 * 个人空间 + 已加入团队（到期团队追加「已到期」标记），切换后回首页。
 * 导航里用 details 弹层代替原生 select，避免浏览器默认下拉框破坏视觉。
 * ------------------------------------------------------------------------- */
interface PickerTeam {
  id: string
  name: string
  active?: boolean
}
const pickerTeams = ref<PickerTeam[]>([])
const currentSpace = ref(activeWorkspace())
const spaceMenuEl = ref<HTMLElement | null>(null)
const accountMenuEl = ref<HTMLElement | null>(null)

const currentSpaceName = computed(
  () => pickerTeams.value.find((team) => team.id === currentSpace.value)?.name || t('个人空间'),
)

/** 导航里所有 details 弹层（空间、账号）统一收起 */
function closeMenus() {
  document.querySelectorAll<HTMLDetailsElement>('.tago-nav details[open]').forEach((el) => {
    el.open = false
  })
}

async function loadPickerTeams() {
  if (!auth.user) return
  try {
    const { data } = await billingApi.teams()
    pickerTeams.value = ((data as any).teams || []) as PickerTeam[]
    currentSpace.value = activeWorkspace()
  } catch {
    /* 导航栏拉取失败不阻塞页面 */
  }
}

function chooseSpace(id: string) {
  if (id !== currentSpace.value) {
    selectWorkspace(id)
    currentSpace.value = id
  }
  closeMenus()
  router.push('/home')
}

/** 导航跳转：先收起弹层，避免路由切换后弹层还挂在页面上 */
function go(to: string) {
  closeMenus()
  router.push(to)
}

function onDocumentPointerDown(e: PointerEvent) {
  const target = e.target as Node | null
  if (!target) return
  if (spaceMenuEl.value?.contains(target) || accountMenuEl.value?.contains(target)) return
  closeMenus()
}

function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') closeMenus()
}

async function logout() {
  closeMenus()
  await auth.logout()
  await router.replace({ name: 'login' })
}

/* ---------------------------------------------------------------------------
 * 任务角标：对应原版 app.js:205 的 numActive()。
 * 导航「任务中心」与 .notification 图标都显示排队+执行中的任务数。
 *
 * 这里不再拉全量任务列表（原来 limit=200，任务多了纯属浪费），
 * 改为取服务端 GROUP BY 的 counts；SSE 只在**状态发生跃迁**时触发重算，
 * 进度心跳那种 running→running 的推送不会产生请求。
 * ------------------------------------------------------------------------- */
const activeCount = ref(0)
const knownStatus = new Map<string, string>()
const numActive = computed(() => activeCount.value)

let refreshTimer: ReturnType<typeof setTimeout> | undefined
function scheduleRefresh() {
  if (refreshTimer) return
  refreshTimer = setTimeout(() => {
    refreshTimer = undefined
    void loadJobs()
  }, 1200)
}

async function loadJobs() {
  if (!auth.user) return
  try {
    const page = await listJobsPage(undefined, { limit: 1 })
    const c = page.counts || {}
    activeCount.value = (c.queued || 0) + (c.running || 0)
    page.active.forEach((j) => knownStatus.set(j.id, j.status))
  } catch {
    /* 角标拉取失败不阻塞页面 */
  }
}

let offJobEvent: (() => void) | null = null

/* ---------------------------------------------------------------------------
 * 使用教程弹窗：对应原版 app.js:779 的 data-action="tutorial"。
 * 填入示例开始 = use-example：把 samples[0] 写入草稿后跳回首页。
 * ------------------------------------------------------------------------- */
function openTutorial() {
  closeMenus()
  // 步骤文案全部走 t()，否则切英文后弹窗仍是中文（教程是新人第一站，最容易暴露这个问题）
  const steps = [
    '选择整剧或逐集模式，输入故事，设置创作类型与画风。',
    '生成并确认故事大纲，进入分集剧本。',
    '识别角色、场景与道具，生成或上传图片。',
    '生成分镜脚本，选择参考形象与首尾帧，生成或上传每个镜头的视频。',
    '使用 FFmpeg 合成视频，下载 MP4 和同步字幕。',
  ]
  openDialog(
    t('使用教程'),
    h('div', { class: 'form-stack' }, [
      h(
        'ol',
        { class: 'tutorial-steps' },
        steps.map((step) => h('li', null, t(step))),
      ),
      h('p', null, t('可在“个人空间”查看已开通的模型服务、生成额度与任务记录。')),
      h('div', { class: 'dialog-footer' }, [
        h('button', { class: 'btn', type: 'button', onClick: () => closeDialog() }, t('关闭')),
        h(
          'button',
          {
            class: 'btn primary',
            type: 'button',
            onClick: () => {
              closeDialog()
              const sample = samples[0]
              Object.assign(draftStore.draft, {
                title: sample.title,
                prompt: sample.prompt,
                inputMode: 'script',
                style: '2D简笔画',
                duration: 30,
              })
              if (route.name === 'home') return
              router.push('/home')
            },
          },
          t('填入示例开始'),
        ),
      ]),
    ]),
  )
}

/* ---------------------------------------------------------------------------
 * --qf-chrome-height：对应原项目 app.js:163 的 syncShellHeight()。
 *
 * 这个变量决定工作台/资产页的内容区高度
 * （promotion.css：`.tago-shell .tago-workspace{height:calc(100dvh - var(--qf-chrome-height,106px))}`）。
 * 原项目不是写死 106px，而是实测「公告栏 + 导航」两块的实际高度求和——
 * 默认构造下是 57（公告）+ 49（导航）= 106，但 state.banner 关掉公告栏后就是 57。
 * 写死 106 会让内容区矮 49px、内容溢出、多出一条 15px 滚动条，
 * 内容区宽度就从 1416 掉到 1401，横向布局全部偏移。
 * 所以这里照抄：用 ResizeObserver 实测，随字体/换行/响应式断点自动更新。
 * ------------------------------------------------------------------------- */
const shellRef = ref<HTMLElement | null>(null)
const chromeHeight = ref('106px')
let chromeObserver: ResizeObserver | null = null

function syncShellHeight() {
  chromeObserver?.disconnect()
  const shell = shellRef.value
  if (!shell) return
  const nodes = [
    ...shell.querySelectorAll<HTMLElement>(':scope > .tago-announcement, :scope > .tago-nav'),
  ]
  const measure = () => {
    const total = nodes.reduce((sum, el) => sum + el.getBoundingClientRect().height, 0)
    chromeHeight.value = `${total}px`
  }
  measure()
  chromeObserver = new ResizeObserver(measure)
  nodes.forEach((el) => chromeObserver!.observe(el))
}

onMounted(() => {
  loadPickerTeams()
  loadJobs()
  syncShellHeight()
  document.addEventListener('pointerdown', onDocumentPointerDown)
  document.addEventListener('keydown', onKeydown)
  offJobEvent = onJobEvent((job) => {
    const prev = knownStatus.get(job.id)
    knownStatus.set(job.id, job.status)
    // 只有状态跃迁（含首次出现）才重算角标，进度推送不触发请求
    if (prev !== job.status) scheduleRefresh()
  })
})
onBeforeUnmount(() => {
  chromeObserver?.disconnect()
  offJobEvent?.()
  document.removeEventListener('pointerdown', onDocumentPointerDown)
  document.removeEventListener('keydown', onKeydown)
  if (refreshTimer) clearTimeout(refreshTimer)
})
</script>

<template>
  <div
    ref="shellRef"
    class="tago-shell"
    :class="{ 'home-shell': isHome, 'canvas-shell': isCanvas }"
    :style="{ '--qf-chrome-height': chromeHeight }"
  >
    <!-- 原项目的 class 是 `tago-shell ${route==='home'?'home-shell':''} ${state.banner?'':'no-banner'}`。
         state.banner 默认为 true，所以 no-banner 永远不出现，非首页时 class 是 "tago-shell  "
         （两个尾随空格，属 template literal 的空位）。不保留它——没有 .no-banner 就不产生样式差异；
         工作台/资产页高度走 promotion.css 的
         `.tago-shell .tago-workspace{height:calc(100dvh - var(--qf-chrome-height,106px))}`。 -->
    <!-- nav-en：英文标签比中文长，1261–1499 这一档收掉教程/语言两个次要控件，
         首尾仍然保持单行，不会和购买积分按钮挤在一起 -->
    <nav class="tago-nav" :class="{ 'nav-en': locale() === 'en' }" :aria-label="t('主导航')">
      <a class="tago-brand" href="/home" @click.prevent="go('/home')">
        <img :src="assetUrl('qianfilm-wordmark.png')" :alt="t('QianFilm 千影')" />
        <strong>
          <span class="brand-en">QianFilm</span>
          <span class="brand-cn">{{ t('千影') }}</span>
        </strong>
      </a>

      <div class="tago-main-links">
        <!-- 只在窄屏显示的「购买积分」，原项目挂在 links 前面 -->
        <a class="membership-mobile-entry" href="/billing" @click.prevent="go('/billing')">
          {{ t('购买积分') }}
        </a>
        <a
          v-for="l in visibleLinks"
          :key="l.key"
          :class="{ active: isActive(l.key) }"
          :href="l.to"
          @click.prevent="go(l.to)"
        >
          {{ t(l.label) }}
        </a>
      </div>

      <div class="tago-account">
        <a class="membership-entry" href="/billing" @click.prevent="go('/billing')">
          <AppIcon name="spark" />
          <span>{{ t('购买积分') }}</span>
        </a>

        <!-- 对应 teamTools.picker()：个人空间 + 已加入团队（到期标记） -->
        <details ref="spaceMenuEl" class="space-menu">
          <summary :aria-label="t('工作空间')">
            <AppIcon name="user" />
            <span class="nav-menu-label">{{ currentSpaceName }}</span>
            <AppIcon name="down" class="nav-caret" />
          </summary>
          <div class="nav-pop space-pop">
            <p class="nav-pop-title">{{ t('工作空间') }}</p>
            <button
              type="button"
              class="nav-pop-item"
              :class="{ active: !currentSpace }"
              @click="chooseSpace('')"
            >
              <AppIcon name="user" />
              <span>{{ t('个人空间') }}</span>
              <AppIcon v-if="!currentSpace" name="check" class="nav-pop-check" />
            </button>
            <button
              v-for="team in pickerTeams"
              :key="team.id"
              type="button"
              class="nav-pop-item"
              :class="{ active: currentSpace === team.id }"
              @click="chooseSpace(team.id)"
            >
              <AppIcon name="folder" />
              <span>
                {{ team.name }}
                <small v-if="!team.active"> · {{ t('已到期') }}</small>
              </span>
              <AppIcon v-if="currentSpace === team.id" name="check" class="nav-pop-check" />
            </button>
          </div>
        </details>

        <!-- 界面语言：两档分段控件，替代原来的原生 select -->
        <NavLangSwitch />

        <!-- 明/暗主题：日/月图标切换，选择写进 localStorage（见 composables/theme.ts） -->
        <NavThemeSwitch />

        <button
          class="nav-icon nav-tutorial"
          type="button"
          :aria-label="t('使用教程')"
          :title="t('使用教程')"
          @click="openTutorial"
        >
          <AppIcon name="info" />
        </button>

        <a
          class="nav-icon nav-bell"
          href="/jobs"
          :aria-label="t('任务中心')"
          :title="t('任务中心')"
          @click.prevent="go('/jobs')"
        >
          <AppIcon name="jobs" />
          <span v-if="numActive" class="nav-badge">{{ numActive }}</span>
        </a>

        <details ref="accountMenuEl" class="account-menu">
          <summary class="account-trigger">
            <span class="account-avatar">
              <img v-if="avatarSrc" :src="avatarSrc" :alt="displayName" />
              <template v-else>{{ initial }}</template>
            </span>
            <span class="account-name nav-menu-label">{{ displayName }}</span>
            <AppIcon name="down" class="nav-caret" />
          </summary>
          <div class="nav-pop account-pop">
            <div class="account-head">
              <span class="account-avatar">
                <img v-if="avatarSrc" :src="avatarSrc" :alt="displayName" />
                <template v-else>{{ initial }}</template>
              </span>
              <span class="account-head-text">
                <strong>{{ displayName }}</strong>
                <small>{{ t('云端账号') }}</small>
              </span>
            </div>

            <!-- 与原项目逐项对应：isAdmin / isCloud 分支在新工程恒为真，
                 所以保留「管理后台」「积分与订单」，顺序不能动 -->
            <!-- 运营后台是独立构建产物 art-design-pro，部署在 /admin-pro/ -->
            <div class="account-lang">
              <span>{{ t('界面语言') }}</span>
              <NavLangSwitch />
            </div>

            <div class="nav-pop-list">
              <a href="/profile" @click.prevent="go('/profile')">
                <AppIcon name="user" />{{ t('个人中心') }}
              </a>
              <a
                v-if="ADMIN_ENTRY_ENABLED && auth.user?.isAdmin"
                href="/admin-pro/"
                target="_blank"
                rel="noopener"
              >
                <AppIcon name="settings" />{{ t('管理后台') }}
              </a>
              <a href="/billing" @click.prevent="go('/billing')">
                <AppIcon name="spark" />{{ t('积分与订单') }}
              </a>
              <a href="/teams" @click.prevent="go('/teams')">
                <AppIcon name="user" />{{ t('团队空间') }}
              </a>
              <a href="/settings" @click.prevent="go('/settings')">
                <AppIcon name="settings" />{{ t('模型与设置') }}
              </a>
              <a href="/jobs" @click.prevent="go('/jobs')">
                <AppIcon name="jobs" />{{ t('任务中心') }}
                <span v-if="numActive" class="nav-pop-count">{{ numActive }}</span>
              </a>
              <a href="/projects" @click.prevent="go('/projects')">
                <AppIcon name="folder" />{{ t('我的项目') }}
              </a>
              <a href="/recycle" @click.prevent="go('/recycle')">
                <AppIcon name="archive" />{{ t('回收站') }}
              </a>
              <!-- 客户端下载页（#/download，独立于主站壳子，未登录也能开）。
                   2026-11-18 用户要求先隐藏：客户端还没准备好，指过去只有空页，
                   留着入口反而像坏了。路由与页面都保留，接好再放开这一行。 -->
              <a v-if="DOWNLOAD_ENTRY_ENABLED" href="/download" @click.prevent="go('/download')">
                <AppIcon name="down" />{{ t('下载客户端') }}
              </a>
              <button type="button" @click="openTutorial">
                <AppIcon name="info" />{{ t('使用教程') }}
              </button>
            </div>

            <button class="account-logout" type="button" @click="logout">
              <AppIcon name="back" />{{ t('退出登录') }}
            </button>

            <div class="account-foot">
              <span>{{ liveMode ? t('真实模型模式') : t('演示模式') }}</span>
              <small>v{{ APP_VERSION }}</small>
            </div>
          </div>
        </details>
      </div>
    </nav>

    <RouterView v-slot="{ Component, route: viewRoute }">
      <component :is="Component" :key="viewRoute.name === 'canvas' ? String(viewRoute.params.id) : undefined" />
    </RouterView>
  </div>
</template>
