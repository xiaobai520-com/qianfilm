/**
 * 分段剧本预演面板 —— 挂在「镜头视频工作台」的视频预览下方。
 *
 * ## 它做什么
 *
 * 一个分段（连续 N 个镜头）的剧本是纯文字：画面描述、运镜、台词、出场人物。
 * 这个面板把那段剧本**直接编译成三维场景**，在导演台里搭出来看 ——
 * 视频还没生成、甚至分镜图都还没有的时候，就能先看构图、机位、人物走位。
 *
 * ## 走的是引擎原生「按剧本一键预演」
 *
 * 不是自己摆盒子。面板把结构化镜头**反向序列化**成剧本文字
 * （场次标题 + 动作行 + 角色:台词），交给引擎的 `editorPrevisScript`，
 * 也就是用户在编辑器里点「按剧本一键预演」那个按钮的同一条路径：
 *
 *   挑布景（40+ 套真实场景：办公室/审讯室/病房/客栈…）
 *   → 按台词角色站位（没有就新建骨骼人物）
 *   → 按场次标题定日夜
 *   → 按台词切分镜（过肩/正反打/旁白切全景，带遮挡避让）
 *
 * 纯规则实现，不调模型、不花积分、秒级出结果。
 * 只有「认不出人」的纯空镜分段才回退到手写的盒体方案（`buildSegmentPlan`）。
 *
 * ## 为什么以「弹窗里的导演台」呈现
 *
 * trumanMap 引擎的编辑器只有一个渲染出口：节点自己 `openEditor()` 后
 * 用 `el-dialog` 挂 `sceneStudio`（全屏或居中弹窗）。引擎没有「内联到某个
 * 容器里」的能力 —— 硬塞会让 `--stage-w/--stage-h` 拿不到尺寸、
 * ResizeObserver 与 canvas 尺寸互相触发（这个坑在引擎里踩过，主线程打满）。
 *
 * 所以这里的做法是：**面板嵌在视频下面**（入口、剧本摘要、按钮都在这里），
 * 点「按剧本预演」后由 `TrumanEngineHost` 打开导演台并按计划搭景。
 * 用户感知是：视频下方一块预演区 → 点一下就出三维画面。
 *
 * ## 场景目录
 *
 * 一个分段对应一个固定目录 `预演 · <项目> · <集> · 段N`，
 * 写进 `localStorage`，下次打开还是同一个场景（不会每次重建一份）。
 * 想看干净的重新搭景，点「清空重搭」。
 */

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { Episode, Project, Shot } from '@/types'
import { createWorkspaceDirectory } from '@/canvas3/workspaceFiles'
import { buildPrevisPlan, buildRulePlan, buildSegmentPlan, buildSegmentScript, describeSegment, segmentScriptName } from '@/canvas3/segmentPreview'
import type { PrevisPlan } from '@/canvas3/segmentPreview'
import TrumanEngineHost from './canvas3/TrumanEngineHost.vue'

const props = defineProps<{
  project: Project
  episode: Episode
  /** 当前分段的镜头（已按段内顺序排好） */
  shots: Shot[]
  /** 分段序号（从 0 开始），用于标题与目录命名 */
  segmentIndex: number
  /**
   * 只打开已有场景，绝不重新搭景。
   *
   * 父组件在「这个段已经搭过」时传 true —— 用户是来看场景的，
   * 不是来等 2 分钟 Agent 重跑一遍的。重搭走「清空重搭」按钮。
   */
  openOnly?: boolean
  /** 只读（项目归档 / 忙碌中） */
  disabled?: boolean
}>()

type Plan = { title: string; steps: { tool: string; args: Record<string, unknown>; note: string }[] }

const DIR_KEY_PREFIX = 'qianfilm.preview.dir.'

/** 目录名带上项目/集/段，肉眼可辨认，也避免不同分段撞在一起。 */
const dirKey = computed(
  () => `${DIR_KEY_PREFIX}${props.project.id}.${props.episode.id}.${props.segmentIndex}`,
)

/** 剧本摘要：实时跟着镜头变化，不执行任何工具。 */
const script = computed(() => describeSegment(props.episode, props.project, props.shots))

/** 这个分段有几条视频就绪（决定是否已在"有片"状态）。 */
const readyShots = computed(() => props.shots.filter((s) => Boolean(s.video)).length)

const state = ref<'idle' | 'working' | 'open'>('idle')
const status = ref('')
const error = ref('')
/** 这次预演已经跑了多久（秒）。Agent 搭景要 1~3 分钟，不显示用时用户会以为卡死。 */
const elapsed = ref(0)
let elapsedTimer: ReturnType<typeof setInterval> | undefined
const plan = ref<Plan>()
/** 交给引擎的预演计划（有空 = 走盒体兜底方案） */
const previs = ref<PrevisPlan>()
const dir = ref(localStorage.getItem(dirKey.value) || '')
/** 这次走的是哪条路：engine = 引擎真实布景，boxes = 盒体兜底 */
const route = ref<'agent' | 'engine' | 'boxes'>('agent')
const showHost = ref(false)

/**
 * 这个分段的场景**是否已经搭过**。
 *
 * 【为什么必须存下来】用户搭完后关掉导演台弹窗，面板回到 idle，
 * 按钮变回「按剧本预演」。他下次再点，`build()` 会重新跑一整轮 Agent
 * （1~3 分钟、真烧积分），把他已经调过的场景整个重来一遍 ——
 * 他的原话是「我叉掉重新打开我这个分段的记录就没有了，就要重新创建，不能这样」。
 *
 * 所以「搭过」这件事本身就是一段要持久化的状态：
 * 存在 `localStorage`（跟着 dirKey 走，按项目/集/段区分），
 * 重开面板时如果还没有场景就直接恢复成「已就绪 + 可以回到导演台」。
 */
const doneKey = computed(
  () => `qianfilm.preview.done.${props.project.id}.${props.episode.id}.${props.segmentIndex}`,
)
const built = ref(localStorage.getItem(doneKey.value) === '1')

/** 恢复了「搭过」但不能确定服务端场景还在 —— 先按就绪显示，点进去再看。 */
if (built.value && dir.value) {
  status.value = '预演就绪'
  state.value = 'open'
}

/**
 * 切分段时必须把目录换过来。
 *
 * 【为什么必须有这个 watch】工作台里这个面板长驻在视频下方，用户切换
 * 镜头/分段时 Vue 会复用同一个组件实例（没有 :key，也不会重建）。
 * `dir` 是普通 ref，只在 setup 时读了一次 localStorage —— 不复位就会
 * 把「段 1 的目录」拿去搭「段 2 的剧本」，两段内容混进同一个三维场景，
 * 而且重开时看到的还是上一段的景。这里跟着 dirKey 一起换。
 */
watch(
  dirKey,
  (key) => {
    stop()
    plan.value = undefined
    previs.value = undefined
    error.value = ''
    dir.value = localStorage.getItem(key) || ''
    // 记住的「搭过」也要跟着换：不然切到没搭过的段，按钮还是「回到导演台」。
    built.value = localStorage.getItem(doneKey.value) === '1'
    if (built.value && dir.value) {
      status.value = '预演就绪'
      state.value = 'open'
    }
  },
)

/** 撤销：给「清空重搭」用。 */
let abort: AbortController | undefined

function stop() {
  abort?.abort()
  abort = undefined
  showHost.value = false
  state.value = 'idle'
  status.value = ''
  stopClock()
}

onBeforeUnmount(stop)

/**
 * 按当前剧本搭景。
 *
 * 主路径：`buildPrevisPlan()` → 交给引擎内置的**导演 Agent**。
 * 我们把剧本事实（场次/日夜/光线/角色及外观/逐镜调度/台词）整理成一段
 * 需求文本，剩下的由它自己做：查 8 万条素材、挑模型、摆位置、布光、排机位。
 * 这是唯一能真正对得上剧本的路 —— 素材名只有它查得到。**要调模型，1~3 分钟**。
 *
 * 兜底两条（Agent 没配模型/旧插件时）：
 *   ① `buildRulePlan()` → 引擎原生编辑器事件：`editorSetTemplate` 挑一套
 *      通用布景 + `editorWorld` 定日夜 + `editorAutoCoverage` 分镜。
 *      秒级、不花钱，但**对不上剧本细节**，面板会标成「通用布景」。
 *   ② `buildSegmentPlan()` → 手写世界工具序列（盒体）。连模板都没有时用，
 *      面板标「白模」。它的价值是「至少有个空间关系」，不是「好看」。
 */
async function build() {
  if (props.disabled || state.value === 'working') return
  error.value = ''

  // 【已有场景就别再搭一遍】
  // 这是「记录丢失」那个 bug 的正面修法：只要这个段已经搭过、目录也还在，
  // 点按钮就是**打开已有场景**，一个工具都不调、不花积分、秒开。
  // 想重搭有独立入口（「清空重搭」），不能让「打开」偷偷变成「重来」。
  if (props.openOnly || (built.value && dir.value)) {
    openExisting()
    return
  }

  state.value = 'working'
  status.value = '编译剧本…'

  try {
    // 目录：第一次用就建一个，之后一直复用
    if (!dir.value) {
      status.value = '准备场景目录…'
      const made = await createWorkspaceDirectory(
        `预演 · ${props.project.title || '项目'} · ${props.episode.title || '本集'} · 段${props.segmentIndex + 1}`,
      )
      dir.value = made.name
      localStorage.setItem(dirKey.value, made.name)
    }

    const engine = buildPrevisPlan(props.episode, props.project, props.shots)
    if (engine.route === 'agent' && engine.prompt) {
      previs.value = engine
      plan.value = undefined
      route.value = 'agent'
    } else {
      // Agent 路线拿不到需求文本时才降级：先用规则编辑器事件，
      // 连模板都没有再退白模盒体。
      const rules = buildRulePlan(props.episode, props.project, props.shots)
      if (rules.steps.length) {
        previs.value = { ...rules, route: 'engine' }
        plan.value = undefined
        route.value = 'engine'
      } else {
        const { summary, steps } = buildSegmentPlan(props.episode, props.project, props.shots)
        if (!steps.length) throw new Error('这段剧本里没有可预演的内容')
        previs.value = undefined
        plan.value = { title: summary, steps }
        route.value = 'boxes'
      }
    }

    showHost.value = true
    state.value = 'open'
    startClock()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
    state.value = 'idle'
    stopClock()
  }
}

/**
 * 干净重搭：把目录换成一个全新的。
 *
 * 【为什么不能只清空当前目录】引擎的 workspace 文件在服务端，
 * 前端没有"删除目录"的接口契约；换一个新目录名等价于从零开始，
 * 且不会破坏用户之前那版预演（还能通过 localStorage 找回）。
 */
async function rebuild() {
  if (props.disabled) return
  stop()
  error.value = ''
  // 换目录 = 从零开始。先把「搭过」标记清掉，否则 build() 会以为
  // 新目录已经有场景，直接 openExisting 打开一个空文件夹。
  built.value = false
  localStorage.removeItem(doneKey.value)
  state.value = 'working'
  status.value = '重建场景目录…'
  try {
    const made = await createWorkspaceDirectory(
      `预演 · ${props.project.title || '项目'} · ${props.episode.title || '本集'} · 段${props.segmentIndex + 1} · ${Date.now().toString(36)}`,
    )
    dir.value = made.name
    localStorage.setItem(dirKey.value, made.name)
    await build()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
    state.value = 'idle'
  }
}

/**
 * 打开已经搭好的场景，什么都不改。
 *
 * `previs` / `plan` 都留空 —— 宿主 `boot()` 看到三个计划都为空就直接
 * 载入 `3D导演台.json` 里已保存的场景，不执行任何搭景步骤。
 */
function openExisting() {
  if (!dir.value) {
    error.value = '这个分段的场景目录丢了，请点「清空重搭」重新生成'
    return
  }
  previs.value = undefined
  plan.value = undefined
  status.value = '打开已有场景…'
  showHost.value = true
  state.value = 'open'
}

function onProgress(text: string) {
  status.value = text
}

/**
 * 计时器：`state === 'working'` 期间每秒 +1。
 *
 * 为什么要这个：导演 Agent 是**真的在调模型**，实测一轮 60~160 秒
 * （deepseek-v4-pro 还要多轮工具调用）。而进度文案只有几句粗粒度的
 * 「交给导演 Agent…」「还在搭（第 N 次等待）」，中间会有长达一分多钟
 * 完全不动 —— 用户第一反应是「卡死了，又是个狗屎」。
 * 用秒数证明它还活着，比任何文案都有效。
 */
function startClock() {
  stopClock()
  elapsed.value = 0
  const began = Date.now()
  elapsedTimer = setInterval(() => {
    elapsed.value = Math.round((Date.now() - began) / 1000)
  }, 1000)
}

function stopClock() {
  if (elapsedTimer) {
    clearInterval(elapsedTimer)
    elapsedTimer = undefined
  }
}

function onDone(result: { ok: boolean; error?: string }) {
  stopClock()
  if (result.ok) {
    status.value = '预演就绪'
    // 只有**真的搭成了**才记住。失败的不记，下次点还是重新搭 —— 否则用户
    // 会卡在「按钮说已就绪、点进去是空场景」这个更糟的状态里。
    built.value = true
    localStorage.setItem(doneKey.value, '1')
  } else {
    error.value = result.error || '搭景失败'
    status.value = ''
    built.value = false
    localStorage.removeItem(doneKey.value)
  }
}

const timeLabel = computed(() => ({ day: '日戏', sunset: '黄昏', night: '夜戏' })[script.value.time])
const placeLabel = computed(
  () =>
    ({
      room: '室内房间', office: '办公室', shop: '店铺', temple: '庙宇',
      street: '街道', forest: '林野', yard: '庭院', outdoor: '户外',
    })[script.value.place],
)

/** 走的是哪条路。别把「规则兜底的通用布景」说成真实布景 —— 那是在骗用户。 */
const routeLabel = computed(
  () => ({ agent: '导演 Agent', engine: '通用布景', boxes: '白模' })[route.value],
)
const routeHint = computed(
  () =>
    ({
      agent: '由引擎里的导演 Agent 读剧本、自己搜素材搭景摆人排机位',
      engine: 'Agent 不可用时的兜底：按关键词挑一套通用布景 + 胶囊人（对不上剧本细节）',
      boxes: '这个地点连通用布景都没有，用白模盒体搭出空间关系',
    })[route.value],
)

// ---------------------------------------------------------------------------
// 导出分段脚本
// ---------------------------------------------------------------------------

/**
 * 脚本文本（惰性计算，只在打开浮层时才算）。
 *
 * 【为什么要有一层「预览」而不是点了就直接下载】用户说的是「导出分段脚本，
 * 然后用到对应的分段里面」—— 他多半要先看一眼、挑一段复制走。
 * 直接甩一个 .txt 下载到「下载」文件夹，他还得再找一次。
 */
const scriptText = computed(() => buildSegmentScript(props.episode, props.project, props.shots, props.segmentIndex))

const exporting = ref(false)
/** 导出浮层是否打开。 */
const exportOpen = ref(false)
/** 复制成功后的短暂反馈。 */
const copied = ref(false)
let copyTimer: ReturnType<typeof setTimeout> | undefined

function openExport() {
  exportOpen.value = true
  copied.value = false
  // 浮层挂在 body 上，Esc 只能靠全局键盘事件兜。
  // 监听器在 closeExport 里摘掉，避免反复开关堆一堆回调。
  window.addEventListener('keydown', onExportKey)
}

function onExportKey(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    closeExport()
  }
}

function closeExport() {
  exportOpen.value = false
  window.removeEventListener('keydown', onExportKey)
  if (copyTimer) {
    clearTimeout(copyTimer)
    copyTimer = undefined
  }
}

/** 下载成 .txt。走 Blob + a[download]，不依赖后端。 */
function downloadScript() {
  if (!scriptText.value) return
  exporting.value = true
  try {
    const blob = new Blob([scriptText.value], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = segmentScriptName(props.project, props.episode, props.segmentIndex)
    document.body.appendChild(a)
    a.click()
    a.remove()
    // revoke 要等浏览器真正开始下载之后再放，同步 revoke 会让部分浏览器
    // 拿不到内容（下载出来是 0 字节）。
    setTimeout(() => URL.revokeObjectURL(url), 4000)
  } finally {
    exporting.value = false
  }
}

/** 复制到剪贴板。navigator.clipboard 在 http 或旧浏览器上不可用，要兜底。 */
async function copyScript() {
  const text = scriptText.value
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
  } catch {
    // 兜底：临时 textarea + execCommand。局域网 http 访问时 clipboard API 会被拒。
    const area = document.createElement('textarea')
    area.value = text
    area.style.position = 'fixed'
    area.style.opacity = '0'
    document.body.appendChild(area)
    area.select()
    try {
      document.execCommand('copy')
    } catch {
      /* 复制不了就让用户自己全选 */
    }
    area.remove()
  }
  copied.value = true
  if (copyTimer) clearTimeout(copyTimer)
  copyTimer = setTimeout(() => {
    copied.value = false
  }, 1800)
}

/** 卸载时清掉定时器，避免组件已销毁还去写 ref。 */
onBeforeUnmount(() => {
  if (copyTimer) clearTimeout(copyTimer)
  window.removeEventListener('keydown', onExportKey)
})
</script>

<template>
  <section class="spv" :aria-label="'分段剧本预演'">
    <header class="spv-head">
      <div>
        <strong>剧本预演</strong>
        <span class="spv-sub">
          段 {{ segmentIndex + 1 }} · {{ shots.length }} 镜 · {{ Math.round(script.duration) }}s
        </span>
      </div>
      <span class="spv-tag">{{ placeLabel }} · {{ timeLabel }}</span>
    </header>

    <!-- 剧本摘要：让用户看到"拿哪段剧本去预演了"，不是黑箱 -->
    <p class="spv-script" :title="script.summary">{{ script.summary || '这段还没有画面描述' }}</p>

    <div class="spv-meta">
      <span>人物 <b>{{ script.cast.length || 1 }}</b></span>
      <span>视频就绪 <b>{{ readyShots }}/{{ shots.length }}</b></span>
      <span v-if="state !== 'idle'" class="spv-route" :title="routeHint">
        {{ routeLabel }}
      </span>
      <span v-if="dir" class="spv-dir" :title="dir">{{ dir }}</span>
    </div>

    <div class="spv-actions">
      <button class="btn small spv-main" type="button" :disabled="disabled || state === 'working'" @click="build">
        {{ state === 'working' ? '准备中…' : built ? '打开导演台' : '按剧本预演' }}
      </button>
      <button
        v-if="dir"
        class="btn small"
        type="button"
        :disabled="disabled || state === 'working'"
        title="换一个全新场景目录，从零搭一遍（原来那版仍保留在服务端）"
        @click="rebuild"
      >
        清空重搭
      </button>
      <button v-if="state === 'open'" class="btn small" type="button" @click="stop">收起</button>
      <!--
        「导出分段脚本」是镜头视频工作台特有的能力（画布上没有分段的概念），
        所以按钮就放在这个面板里，不往顶部工具栏加。
      -->
      <button
        class="btn small spv-export"
        type="button"
        :disabled="disabled || !shots.length"
        title="按镜导出这一段的拍摄脚本（纯文本，可直接贴给 AI 或发给同事）"
        @click="openExport"
      >
        导出脚本
      </button>
    </div>

    <p v-if="status" class="spv-status">
      {{ status }}
      <span v-if="state === 'open' && elapsed > 0" class="spv-elapsed">{{ elapsed }}s</span>
    </p>
    <p v-if="error" class="spv-error" role="alert">{{ error }}</p>

    <!--
      脚本预览浮层。
      【为什么是深色小窗】用户看过第一版直接否掉了：「不要搞白色的，而且太大了」。
      他要的是「点一下看一眼、复制走」，不是又一整屏的白底文档阅读器。
      所以这里：暗色底、宽 620px 上限、高度跟内容走（最高 72vh 才滚），
      右侧留一条竖排的操作列，不占正文宽度。
    -->
    <Teleport to="body">
      <Transition name="spx">
        <div v-if="exportOpen" class="spx-mask" @click.self="closeExport">
          <section class="spx" role="dialog" aria-label="分段脚本">
            <header class="spx-head">
              <div class="spx-title">
                分段脚本
                <span class="spx-sub">段 {{ segmentIndex + 1 }} · {{ shots.length }} 镜 · {{ Math.round(script.duration) }}s</span>
              </div>
              <button type="button" class="spx-x" title="关闭（Esc）" @click="closeExport">✕</button>
            </header>

            <pre class="spx-body" spellcheck="false">{{ scriptText }}</pre>

            <footer class="spx-foot">
              <span class="spx-hint">复制后可粘到任意 AI 出图/配音工具，或直接发给同事</span>
              <button type="button" class="spx-btn" @click="copyScript">{{ copied ? '已复制' : '复制全文' }}</button>
              <button type="button" class="spx-btn is-main" :disabled="exporting" @click="downloadScript">
                下载 .txt
              </button>
            </footer>
          </section>
        </div>
      </Transition>
    </Teleport>

    <!-- 导演台宿主：只在要预演时挂载。挂载即启动引擎，代价不小，不做常驻。 -->
    <div v-if="showHost" class="spv-host">
      <TrumanEngineHost
        :directory="dir"
        :scene-plan="plan"
        :previs="previs"
        @plan-progress="onProgress"
        @plan-done="onDone"
        @close="stop"
      />
    </div>
  </section>
</template>

<style scoped>
.spv {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 10px;
  padding: 10px 12px;
  border: 1px solid var(--qf-line, #e2e6ec);
  border-radius: 10px;
  background: var(--qf-panel, #fafbfd);
}

.spv-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
}

.spv-head strong {
  font-size: 13px;
}

.spv-sub {
  margin-left: 6px;
  color: var(--qf-muted, #8a929e);
  font-size: 12px;
}

.spv-tag {
  flex: none;
  padding: 2px 7px;
  border-radius: 20px;
  background: var(--qf-chip, #eef2f8);
  color: var(--qf-text, #3c4553);
  font-size: 11px;
}

/* 两行截断：剧本可能很长，摘要只给"哪一段"，完整内容在 tooltip */
.spv-script {
  margin: 0;
  color: var(--qf-text, #3c4553);
  font-size: 12px;
  line-height: 1.5;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.spv-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  color: var(--qf-muted, #8a929e);
  font-size: 11px;
}

.spv-meta b {
  color: var(--qf-text, #3c4553);
  font-weight: 600;
}

.spv-dir {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  opacity: 0.8;
}

.spv-route {
  padding: 1px 6px;
  border-radius: 20px;
  background: var(--qf-chip, #eef2f8);
  color: var(--qf-muted, #8a929e);
  font-size: 10px;
}

.spv-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.spv-main {
  font-weight: 600;
}

.spv-status {
  margin: 0;
  color: var(--qf-muted, #8a929e);
  font-size: 11px;
}

/* 已用时：等 Agent 时它每秒都在跳，是「还活着」的唯一证据 */
.spv-elapsed {
  margin-left: 6px;
  font-variant-numeric: tabular-nums;
  color: var(--qf-accent, #4c8dff);
}

.spv-error {
  margin: 0;
  color: #d14343;
  font-size: 11px;
}

/*
 * 宿主容器不占位，但**不能**用 height:0 + overflow:hidden 藏起来：
 * 宿主自己已经 `position:fixed; inset:0`（弹窗由插件 Teleport 到 body），
 * 而 overflow:hidden 只要祖先链里有 transform（弹窗/动画容器很常见）
 * 就会把 fixed 变成相对该祖先定位 —— 编辑台直接缩成一条缝。
 * display:contents 不生成盒子，不参与布局、不裁剪、不创建包含块。
 */
.spv-host {
  display: contents;
}

/* ---------- 脚本导出浮层 ---------- */

/*
 * 【为什么自己写一套 --spx-* 而不是复用站点的 --qf-*】
 * 这一层是 Teleport 到 body 的，拿不到 `.spv` 上的变量作用域；
 * 更重要的是它**必须是深色的** —— 用户看过浅色版，原话是
 * 「不要搞白色的，而且太大了」。写死一组暗色值，不跟站点主题联动，
 * 免得用户在浅色主题下又看到一个白色大面板。
 */
.spx-mask {
  --spx-bg: #14161a;
  --spx-panel: #1b1e24;
  --spx-line: rgba(255, 255, 255, 0.09);
  --spx-text: #dfe3ea;
  --spx-muted: #8d95a3;
  --spx-accent: #5b8cff;

  position: fixed;
  inset: 0;
  z-index: 4800;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: rgba(6, 8, 12, 0.62);
  backdrop-filter: blur(3px);
}

/*
 * 尺寸：宽 620 上限、高度跟内容走但不超过 72vh。
 * 第一版做成了「铺满的大白页」，用户直接否掉。这里按「一眼能看完一段脚本」
 * 的体量来定 —— 16 镜的段大约 60 行，620×72vh 正好一屏出头。
 */
.spx {
  display: flex;
  flex-direction: column;
  box-sizing: border-box;
  width: min(620px, 100%);
  max-height: 72vh;
  overflow: hidden;
  border: 1px solid var(--spx-line);
  border-radius: 12px;
  background: var(--spx-panel);
  color: var(--spx-text);
  box-shadow: 0 24px 64px rgba(0, 0, 0, 0.5);
}

.spx-head {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--spx-line);
}

.spx-title {
  font-size: 12.5px;
  font-weight: 600;
  letter-spacing: 0.01em;
}

.spx-sub {
  margin-left: 8px;
  color: var(--spx-muted);
  font-size: 11px;
  font-weight: 400;
}

.spx-x {
  flex: none;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--spx-muted);
  font: inherit;
  font-size: 12px;
  cursor: pointer;
}

.spx-x:hover {
  background: rgba(255, 255, 255, 0.08);
  color: var(--spx-text);
}

/*
 * 正文用等宽字体：脚本文本里有大量对齐说明（「画面：」「台词：」），
 * 等宽比比例字体更容易一眼扫到行首的字段名。
 * 只在超长时才滚动，短脚本就是一块刚好的小窗。
 */
.spx-body {
  flex: 1;
  min-height: 0;
  margin: 0;
  padding: 12px 14px;
  overflow: auto;
  background: var(--spx-bg);
  color: var(--spx-text);
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 11.5px;
  line-height: 1.7;
  white-space: pre-wrap;
  word-break: break-word;
  /* 用户要复制就让他能选；不做 user-select:none。 */
  user-select: text;
}

.spx-foot {
  display: flex;
  flex: none;
  align-items: center;
  gap: 8px;
  padding: 9px 12px;
  border-top: 1px solid var(--spx-line);
}

.spx-hint {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  color: var(--spx-muted);
  font-size: 10.5px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.spx-btn {
  flex: none;
  padding: 4px 12px;
  border: 1px solid var(--spx-line);
  border-radius: 7px;
  background: transparent;
  color: var(--spx-text);
  font: inherit;
  font-size: 11.5px;
  cursor: pointer;
  transition: border-color 120ms ease, background 120ms ease;
}

.spx-btn:hover {
  border-color: var(--spx-accent);
  color: var(--spx-accent);
}

.spx-btn.is-main {
  border-color: transparent;
  background: var(--spx-accent);
  color: #fff;
}

.spx-btn.is-main:hover {
  background: #6f9bff;
  color: #fff;
}

.spx-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

/* 进出场：轻微上浮 + 淡入。比弹窗式放大更安静，符合「随手看一眼」的定位。 */
.spx-enter-active,
.spx-leave-active {
  transition: opacity 180ms ease;
}

.spx-enter-active .spx,
.spx-leave-active .spx {
  transition: transform 200ms cubic-bezier(0.22, 0.9, 0.3, 1);
}

.spx-enter-from,
.spx-leave-to {
  opacity: 0;
}

.spx-enter-from .spx,
.spx-leave-to .spx {
  transform: translateY(10px) scale(0.985);
}


</style>