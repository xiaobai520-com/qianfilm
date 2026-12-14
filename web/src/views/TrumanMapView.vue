<!--
  白模预演 —— 1:1 复刻参考项目 cankao/Toonflow-app
  apps/web/src/pages/home/pages/trumanMap/index.vue

  结构照搬：.shotReel（多机位镜头条 + timeline 刻度 + 播放头）
            .intro（渐变标题 + 说明）
            .composer（textarea + 工具胶囊 + 生成按钮）
            .folderHint
            .suggestions（3 个示例 chip）
            .sceneList（.sceneCreate 透视地板 + 场景卡片）

  能力差异（参考项目是本地文件夹 + 内置 Agent，本项目走服务端项目）：
    · 参考的「选择文件夹」→ 本项目没有本地工作区，改为「选择项目」（只读展示，点击去项目中心）
    · 参考的「生成预演」→ 真正生成需要服务端 Agent，这里建一个项目并把描述带过去
    · 参考的「我的白模场景」→ 列出本地已打开过的目录；本项目无此概念，列表读服务端项目里
      kind=truman 的记录，没有就空态，不造演示数据。

  Element Plus 组件全部换成原生元素，--el-* 全部换成 --cn-*。
-->
<template>
  <div class="trumanPage">
    <section class="trumanMap" aria-labelledby="trumanMapTitle">
      <!-- 顶部是同一处白模片场的多机位镜头条，纯装饰；中间一格为当前镜头 -->
      <div class="shotReel" aria-hidden="true">
        <div class="shotTrack">
          <div
            v-for="(shot, index) in shots"
            :key="shot.name"
            class="shotCard"
            :class="{ active: index === activeShot }"
          >
            <StageScene :shot="shot" />
            <span class="shotLabel">{{ String(index + 1).padStart(2, '0') }}&nbsp;&nbsp;{{ shot.name }}</span>
            <span v-if="index === activeShot" class="shotRecording">
              <span class="recordingDot" />REC
            </span>
          </div>
        </div>
        <div class="timeline">
          <span class="timelineTicks" />
          <span class="playhead">00:00:12:08</span>
        </div>
      </div>

      <div class="intro">
        <h1 id="trumanMapTitle">白模预演<span class="titleLatin">TrumanMap</span></h1>
        <p class="introDescription">一句话搭出白模场景，排好人物走位和镜头路线，开拍前先把整场戏走一遍。</p>
      </div>

      <div class="composer">
        <textarea
          v-model="prompt"
          class="composerInput"
          rows="3"
          resize="none"
          placeholder="写下场景布局、人物走位和镜头运动，生成可以反复调整的白模预演"
          aria-label="预演描述"
          :disabled="busy"
        />
        <div class="composerBar">
          <div class="composerTools">
            <!-- 文件夹：选一个白模场景工作目录（参考项目的本地文件夹，这里走服务端工作区） -->
            <button class="toolPill pillWide" type="button" :disabled="busy" @click="openScenePicker">
              <CnIcon name="folder" :size="15" />
              <span class="pillText">{{ sceneLabel }}</span>
              <CnIcon name="chevron-down" :size="13" />
            </button>

            <!-- 模型：读 /config 的文本模型清单 -->
            <select v-model="selectedModel" class="toolPill pillSelect" :disabled="busy" aria-label="模型">
              <option value="">默认模型</option>
              <option v-for="model in textModels" :key="model" :value="model">{{ model }}</option>
            </select>

            <label class="toolPill pillSelect">
              <CnIcon name="aspect-ratio" :size="15" />
              <select v-model="aspectRatio" :disabled="busy" aria-label="画面比例">
                <option v-for="ratio in aspectRatios" :key="ratio" :value="ratio">{{ ratio }}</option>
              </select>
            </label>

            <label class="toolPill pillSelect">
              <CnIcon name="clock-hour-4" :size="15" />
              <select v-model="duration" :disabled="busy" aria-label="预演时长">
                <option v-for="option in durationOptions" :key="option.value" :value="option.value">
                  {{ option.label }}
                </option>
              </select>
            </label>
          </div>

          <button v-if="!sceneDirectory" class="generateButton" type="button" :disabled="busy" @click="generate">
            <CnIcon name="folder" :size="14" />
            <span>选择文件夹</span>
          </button>
          <button
            v-else
            class="generateButton"
            type="button"
            :disabled="busy || !prompt.trim()"
            :aria-busy="generating"
            @click="generate"
          >
            <CnIcon v-if="generating" name="loader-2" :size="14" />
            <CnIcon v-else name="player-play-filled" :size="14" />
            <span>{{ generating ? '创建中…' : '生成预演' }}</span>
          </button>
        </div>
      </div>
      <p v-if="!sceneDirectory" class="folderHint" role="status">
        请先选择一个空文件夹，白模场景和导出的素材会保存在这里。
      </p>

      <div class="suggestions" role="group" aria-label="示例描述">
        <button
          v-for="option in suggestionOptions"
          :key="option"
          class="suggestion"
          type="button"
          @click="prompt = option"
        >
          <span>{{ option }}</span>
          <CnIcon name="arrow-up-right" :size="14" />
        </button>
      </div>

      <section class="sceneList" aria-labelledby="trumanMapScenesTitle">
        <h2 id="trumanMapScenesTitle">我的白模场景</h2>
        <div class="sceneGrid">
          <button
            class="sceneCreate"
            type="button"
            :disabled="busy"
            :aria-busy="generating"
            @click="startScene"
          >
            <span class="createFloor" aria-hidden="true" />
            <span class="createIcon"><CnIcon name="plus" :size="22" /></span>
            <span class="createTitle">新建场景</span>
          </button>

          <article v-for="scene in sceneCards" :key="scene.path" class="sceneCard">
            <button class="sceneCover" type="button" :disabled="busy" @click="openScene(scene)">
              <StageScene :shot="shots[activeShot]!" />
              <span class="sceneName">{{ scene.name }}</span>
            </button>
            <div class="sceneMeta">
              <span class="sceneTime">白模场景</span>
              <button class="sceneRemove" type="button" title="从列表移除，不删除文件" @click="removeScene(scene)">
                <CnIcon name="dots-vertical" :size="14" />
              </button>
            </div>
          </article>
        </div>
        <p v-if="!sceneCards.length" class="sceneEmpty">
          还没有白模场景。上面写好描述后点「生成预演」，会新建一个场景目录并打开三维编辑器。
        </p>
      </section>
    </section>

    <!-- 场景选择：服务端工作目录列表（对应参考项目的文件夹选择器） -->
    <Teleport to="body">
      <div v-if="pickerOpen" class="pickerOverlay" @click.self="pickerOpen = false">
        <div class="pickerDialog" role="dialog" aria-label="选择场景目录">
          <header class="pickerHeader">
            <CnIcon name="folders" :size="16" />
            <strong>选择白模场景</strong>
            <span class="pickerHint">一个目录就是一个场景</span>
            <button class="pickerClose" type="button" aria-label="关闭" @click="pickerOpen = false">
              <CnIcon name="chevron-left" :size="15" />
            </button>
          </header>
          <div class="pickerBody">
            <button
              v-for="dir in workspaceDirs"
              :key="dir.path"
              class="pickerItem"
              :class="{ active: dir.path === sceneDirectory }"
              type="button"
              @click="pickDirectory(dir)"
            >
              <CnIcon name="movie-off" :size="15" />
              <span class="pickerItemTitle">{{ dir.name }}</span>
            </button>
            <p v-if="!workspaceDirs.length" class="pickerEmpty">
              还没有白模场景。点下面「新建场景」直接建一个。
            </p>
          </div>
          <footer class="pickerFooter">
            <button class="pickerGhost" type="button" @click="pickerOpen = false">取消</button>
            <button class="pickerPrimary" type="button" @click="createSceneNow">新建场景</button>
          </footer>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import StageScene, { type StageShot } from '@/components/truman/StageScene.vue'
import CnIcon from '@/components/canvas3/CnIcon.vue'
import { formatDate } from '@/i18n'
import { textModels } from '@/config/studio'
import { toast } from '@/composables/toast'
import {
  createWorkspaceDirectory,
  createWorkspaceFiles,
  listWorkspaceDirectories,
} from '@/canvas3/workspaceFiles'

const router = useRouter()

type Shot = StageShot & { name: string }

// 同一处片场的不同机位：target 为对准点，distance 为距离，elevation 为俯仰角，
// azimuth 为水平方位（0 在南、90 在东），focal 越大视角越窄。
const shots: Shot[] = [
  { name: 'TOP', target: [640, 820, 0], distance: 640, elevation: 84, azimuth: 0, focal: 1.4, rig: true },
  { name: 'MEDIUM', target: [650, 818, 10], distance: 200, elevation: 12, azimuth: 30, focal: 1.5 },
  { name: 'CLOSE', target: [636, 812, 15], distance: 56, elevation: 6, azimuth: -35, focal: 1.7 },
  { name: 'WIDE', target: [620, 770, 40], distance: 1000, elevation: 28, azimuth: 30, focal: 1.5, rig: true },
  { name: 'LOW', target: [700, 640, 110], distance: 330, elevation: -18, azimuth: 20, focal: 1.4 },
  { name: 'TRACK', target: [650, 820, 10], distance: 260, elevation: 8, azimuth: 90, focal: 1.5 },
  { name: 'OVER', target: [631, 813, 14], distance: 85, elevation: 8, azimuth: 60, focal: 1.5 },
]
const activeShot = 3

// 与 TrumanMap 成片画幅一致
const aspectRatios = ['16:9', '9:16', '2.39:1', '1.85:1', '4:3']
const aspectRatio = ref(aspectRatios[0]!)
const durationOptions = [
  { value: 'auto', label: '自动时长' },
  { value: '5', label: '5 秒' },
  { value: '10', label: '10 秒' },
  { value: '15', label: '15 秒' },
]
const duration = ref('auto')
const suggestionOptions = [
  '雨夜巷口两人对峙，镜头从背后缓慢推近',
  '地铁站台追逐戏，手持跟拍穿过人群',
  '黄昏屋顶告别，镜头环绕一圈后拉到全景',
]

const prompt = ref('')
const selectedModel = ref('')
const generating = ref(false)
const pickerOpen = ref(false)
// 只从本页列表里移除（不删目录、不碰服务端文件）
const hiddenIds = ref<string[]>([])

// ---- 白模场景：服务端工作目录（一个目录 = 一个白模预演场景） ----
const sceneDirectory = ref('')
const workspaceDirs = ref<{ name: string; path: string }[]>([])
const dirsLoading = ref(false)

const busy = computed(() => generating.value)

const sceneLabel = computed(() => {
  const dir = sceneDirectory.value
  if (!dir) return '选择文件夹'
  return workspaceDirs.value.find((d) => d.path === dir)?.name || dir
})

/** 「我的白模场景」= 服务端工作目录，去掉本页已隐藏的。 */
const sceneCards = computed(() =>
  workspaceDirs.value.filter((dir) => !hiddenIds.value.includes(dir.path)),
)

function openScenePicker() {
  if (!workspaceDirs.value.length) {
    void loadSceneDirs().then(() => (pickerOpen.value = true))
    return
  }
  pickerOpen.value = true
}

function pickDirectory(dir: { name: string; path: string }) {
  sceneDirectory.value = dir.path
  pickerOpen.value = false
}

async function createSceneNow() {
  pickerOpen.value = false
  generating.value = true
  try {
    const name = `白模场景 ${new Date().toLocaleString('zh-CN', { hour12: false }).replace(/[/:]/g, '-')}`
    const created = await createWorkspaceDirectory(name)
    sceneDirectory.value = created.path
    await loadSceneDirs()
    // 建完直接进编辑器。
    //
    // 原来只弹一句「场景已创建」就停在首页：用户点「新建场景」看到的是一个
    // toast + 下面多出一张灰卡片，体感就是「点了没反应、3D 进不去」。
    // 参考项目 sceneProject 新建后也是立刻进入场景编辑。
    // 这里带 dir 进 studio，但不带 prompt —— 用户还没写描述，进去先手动搭。
    void router.push({ path: '/truman-studio', query: { dir: created.path } })
  } catch (error) {
    toast(error instanceof Error ? error.message : '创建场景失败', true)
  } finally {
    generating.value = false
  }
}

async function loadSceneDirs() {
  dirsLoading.value = true
  try {
    workspaceDirs.value = await listWorkspaceDirectories()
  } catch {
    workspaceDirs.value = []
  } finally {
    dirsLoading.value = false
  }
}

/** 记住这个目录里第一条描述，重开场景时能带回去（写进场景 JSON 的同级文件）。 */
async function rememberScene(dir: string, text: string) {
  if (!text) return
  try {
    const files = createWorkspaceFiles(dir)
    await files.writeJson('白模预演.prompt.json', { prompt: text, at: new Date().toISOString() })
  } catch {
    /* 提示词落盘失败不影响进入编辑器 */
  }
}

/**
 * 场景列表里的「+ 新建场景」。
 *
 * ⚠️ 以前的逻辑是个死循环，用户根本进不去编辑器：
 *   - 没有目录 → `openScenePicker()` 弹「选择白模场景」浮层；
 *   - 有目录但没写提示词 → toast「先写下场景布局…」；
 *   - 于是想「新建一个空场景自己搭」这条路**完全走不通**，
 *     点按钮只会看到一层浮层或一句提示，3D 一次都打不开。
 *
 * 现在：没目录就直接建一个目录并进编辑器（空场景，自己搭）；
 * 已经选好目录、也写了描述，才走 AI 生成那条路。
 */
function startScene() {
  if (!sceneDirectory.value) {
    void createSceneNow()
    return
  }
  if (!prompt.value.trim()) {
    // 有目录没描述：直接进编辑器手动搭，不拦用户。
    void router.push({ path: '/truman-studio', query: { dir: sceneDirectory.value } })
    return
  }
  void generate()
}

async function generate() {
  if (busy.value) return
  const text = prompt.value.trim()
  if (!text && !sceneDirectory.value) {
    toast('先写下场景布局、人物走位和镜头运动')
    return
  }
  generating.value = true
  try {
    // 白模预演的真实形态是参考项目的 trumanMap 节点插件：
    // 选一个工作目录 → 进全屏三维场景编辑器（首页只负责选目录与首条描述）。
    let dir = sceneDirectory.value
    if (!dir) {
      const name = `白模场景 ${new Date().toLocaleString('zh-CN', { hour12: false }).replace(/[/:]/g, '-')}`
      dir = (await createWorkspaceDirectory(name)).path
      sceneDirectory.value = dir
    }
    await rememberScene(dir, text)
    void router.push({
      path: '/truman-studio',
      query: {
        dir,
        // prompt / format / model 都会由宿主页在编辑器就绪后交给节点 Agent，
        // 对应参考项目 sceneProject 的 sendRequest()。
        prompt: text || undefined,
        format: aspectRatio.value || undefined,
        model: selectedModel.value || undefined,
      },
    })
  } catch (error) {
    toast(error instanceof Error ? error.message : '打开白模场景失败', true)
  } finally {
    generating.value = false
  }
}

function openScene(scene: { path: string }) {
  void router.push({ path: '/truman-studio', query: { dir: scene.path } })
}

function removeScene(scene: { path: string }) {
  hiddenIds.value = [...hiddenIds.value, scene.path]
}

onMounted(() => {
  void loadSceneDirs()
})
</script>

<style scoped>
.trumanPage {
  padding: 8px 0 40px;
}

/* 参考的 --el-* 全量映射到项目 token。
   参考要求 container-type: inline-size，用来做窄屏容器查询。 */
.trumanMap {
  --el-text-color-primary: var(--cn-text, #1d1d1f);
  --el-text-color-secondary: var(--cn-muted, #5c5c60);
  --el-text-color-regular: var(--cn-text, #1d1d1f);
  --el-color-primary: var(--cn-accent, #3b6cf6);
  --el-bg-color: var(--cn-bg, #f7f7f8);
  --el-bg-color-overlay: var(--cn-node-bg, #fff);
  --el-fill-color-light: color-mix(in srgb, var(--cn-text, #1d1d1f) 6%, transparent);
  --el-fill-color: color-mix(in srgb, var(--cn-text, #1d1d1f) 10%, transparent);

  container-type: inline-size;
  max-width: 1080px;
  margin: 0 auto;
  color: var(--el-text-color-primary);
}

/* ---------- 1. 镜头条 ---------- */
.shotReel {
  position: relative;
  margin: 4px 0 22px;
}
.shotTrack {
  display: flex;
  justify-content: center;
  align-items: center;
  gap: 12px;
  overflow: hidden;
  padding: 8px 0 18px;
  -webkit-mask-image: linear-gradient(90deg, transparent, #000 14%, #000 86%, transparent);
  mask-image: linear-gradient(90deg, transparent, #000 14%, #000 86%, transparent);
}
.shotCard {
  --frameBg: linear-gradient(#c6cdd8, #eef1f5 70%);
  position: relative;
  flex-shrink: 0;
  width: 176px;
  aspect-ratio: 16 / 9;
  overflow: hidden;
  border: 1px solid color-mix(in srgb, var(--el-text-color-primary) 10%, transparent);
  border-radius: 10px;
  background: var(--frameBg);
  opacity: 0.72;
}
.shotCard.active {
  width: 224px;
  border-color: color-mix(in srgb, var(--el-color-primary) 70%, transparent);
  box-shadow:
    0 0 0 3px color-mix(in srgb, var(--el-color-primary) 18%, transparent),
    0 14px 30px -14px color-mix(in srgb, var(--el-color-primary) 60%, transparent);
  opacity: 1;
}
.shotLabel,
.shotRecording {
  position: absolute;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 6px;
  border-radius: 4px;
  background: rgb(0 0 0 / 45%);
  color: rgb(255 255 255 / 85%);
  font-size: 10px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  letter-spacing: 0.08em;
  line-height: 1.4;
  pointer-events: none;
}
.shotLabel {
  bottom: 6px;
  left: 6px;
}
.shotRecording {
  top: 6px;
  left: 6px;
}
.recordingDot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #ff4d4f;
  animation: recordingBlink 1.2s steps(2, jump-none) infinite;
}

/* 刻度单独渐隐，播放头不在遮罩内，避免时间码被裁掉 */
.timeline {
  position: relative;
  height: 34px;
  margin-top: -8px;
}
.timelineTicks {
  position: absolute;
  inset: 0 0 auto;
  height: 10px;
  background:
    repeating-linear-gradient(
        90deg,
        color-mix(in srgb, var(--el-text-color-primary) 30%, transparent) 0 1px,
        transparent 1px 48px
      )
      left top / 100% 10px no-repeat,
    repeating-linear-gradient(
        90deg,
        color-mix(in srgb, var(--el-text-color-primary) 16%, transparent) 0 1px,
        transparent 1px 12px
      )
      left top / 100% 5px no-repeat;
  -webkit-mask-image: linear-gradient(90deg, transparent, #000 14%, #000 86%, transparent);
  mask-image: linear-gradient(90deg, transparent, #000 14%, #000 86%, transparent);
}
.playhead {
  position: absolute;
  top: 14px;
  left: 50%;
  padding: 1px 8px;
  border-radius: 999px;
  background: var(--el-color-primary);
  color: #fff;
  font-size: 10px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  letter-spacing: 0.04em;
  line-height: 1.6;
  white-space: nowrap;
  transform: translateX(-50%);
}
.playhead::before {
  position: absolute;
  bottom: 100%;
  left: 50%;
  width: 2px;
  height: 22px;
  margin-left: -1px;
  background: var(--el-color-primary);
  content: '';
}

/* ---------- 2. 标题 ---------- */
.intro {
  text-align: center;
}
.intro h1 {
  margin: 0;
  background: linear-gradient(
    180deg,
    var(--el-text-color-primary) 35%,
    color-mix(in srgb, var(--el-text-color-primary) 60%, transparent)
  );
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
  font-size: clamp(28px, 3.4vw, 38px);
  font-weight: 700;
  line-height: 1.25;
  letter-spacing: -0.01em;
}
.titleLatin {
  margin-inline-start: 12px;
  color: var(--el-text-color-secondary);
  font-weight: 300;
  letter-spacing: 0.02em;
}
.introDescription {
  max-width: 560px;
  margin: 10px auto 0;
  color: var(--el-text-color-secondary);
  font-size: 14px;
  line-height: 1.8;
}

/* ---------- 3. 输入区 ---------- */
.composer {
  max-width: 800px;
  margin: 24px auto 0;
  padding: 16px 18px 12px;
  border: 1px solid color-mix(in srgb, var(--el-text-color-primary) 12%, transparent);
  border-radius: 22px;
  background: color-mix(in srgb, var(--el-bg-color-overlay) 78%, transparent);
  box-shadow:
    0 30px 60px -30px rgb(0 0 0 / 45%),
    inset 0 1px 0 color-mix(in srgb, var(--el-text-color-primary) 6%, transparent);
  backdrop-filter: blur(16px);
  transition:
    border-color 0.2s,
    box-shadow 0.2s;
}
.composer:focus-within {
  border-color: color-mix(in srgb, var(--el-color-primary) 55%, transparent);
  box-shadow:
    0 30px 60px -30px rgb(0 0 0 / 45%),
    0 0 0 4px color-mix(in srgb, var(--el-color-primary) 10%, transparent);
}
.composerInput {
  display: block;
  width: 100%;
  min-height: 84px;
  max-height: 220px;
  padding: 2px 2px 6px;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: 15px;
  line-height: 1.85;
  resize: none;
  outline: none;
}
.composerInput::placeholder {
  color: color-mix(in srgb, var(--el-text-color-secondary) 80%, transparent);
}

.composerBar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  margin-top: 6px;
}
.composerTools {
  display: flex;
  align-items: center;
  flex: 1 1 280px;
  flex-wrap: wrap;
  min-width: 0;
  gap: 6px;
}

/* 胶囊工具：参考里 workspacePicker / modelPopover / el-select 三件套 */
.toolPill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  padding: 0 12px;
  border: 0;
  border-radius: 999px;
  background: var(--el-fill-color-light);
  color: var(--el-text-color-regular);
  font: inherit;
  font-size: 13px;
  cursor: pointer;
  transition: background-color 0.2s;
}
.toolPill:hover:not(:disabled) {
  background: var(--el-fill-color);
}
.toolPill:disabled {
  cursor: not-allowed;
  opacity: 0.5;
}
.pillWide {
  max-width: 200px;
}
.pillText {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pillSelect {
  position: relative;
  width: 124px;
  padding: 0;
  overflow: hidden;
}
.pillSelect > svg {
  position: absolute;
  left: 12px;
  pointer-events: none;
  color: var(--el-text-color-secondary);
}
.pillSelect select {
  width: 100%;
  height: 100%;
  padding: 0 12px 0 32px;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: 13px;
  appearance: none;
  cursor: pointer;
  outline: none;
  text-overflow: ellipsis;
}
.pillSelect select:disabled {
  cursor: not-allowed;
}

.generateButton {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  height: 38px;
  margin-inline-start: auto;
  padding: 0 18px;
  border: 0;
  border-radius: 999px;
  background: var(--el-text-color-primary);
  color: var(--el-bg-color);
  font: inherit;
  font-size: 14px;
  font-weight: 600;
  cursor: pointer;
  transition:
    opacity 0.2s,
    transform 0.2s;
}
.generateButton:hover:not(:disabled) {
  transform: translateY(-1px);
}
.generateButton:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 3px;
}
.generateButton:disabled {
  cursor: not-allowed;
  opacity: 0.32;
}

.folderHint {
  max-width: 800px;
  margin: 10px auto 0;
  padding: 0 18px;
  color: var(--el-text-color-secondary);
  font-size: 12px;
  line-height: 1.7;
}

/* ---------- 4. 示例 chip ---------- */
.suggestions {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px;
  max-width: 800px;
  margin: 16px auto 0;
}
.suggestion {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  padding: 7px 12px 7px 14px;
  border: 1px solid color-mix(in srgb, var(--el-text-color-primary) 10%, transparent);
  border-radius: 999px;
  background: color-mix(in srgb, var(--el-bg-color-overlay) 45%, transparent);
  color: var(--el-text-color-secondary);
  font: inherit;
  font-size: 13px;
  line-height: 1.5;
  cursor: pointer;
  transition:
    color 0.2s,
    border-color 0.2s;
}
.suggestion span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.suggestion svg {
  flex-shrink: 0;
  opacity: 0.6;
}
.suggestion:hover {
  border-color: color-mix(in srgb, var(--el-text-color-primary) 26%, transparent);
  color: var(--el-text-color-primary);
}
.suggestion:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 2px;
}

/* ---------- 5. 场景列表 ---------- */
.sceneList {
  margin: 56px 0 40px;
}
.sceneList h2 {
  margin: 0 0 16px;
  font-size: 18px;
  font-weight: 600;
  line-height: 1.5;
}
.sceneGrid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 260px), 1fr));
  gap: 16px;
}

/* 「新建场景」：透视地板 + 圆形加号 */
.sceneCreate {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  aspect-ratio: 16 / 10;
  place-self: stretch;
  overflow: hidden;
  border: 1px solid color-mix(in srgb, var(--el-text-color-primary) 10%, transparent);
  border-radius: 18px;
  background: color-mix(in srgb, var(--el-bg-color-overlay) 55%, transparent);
  color: var(--el-text-color-regular);
  font: inherit;
  cursor: pointer;
  transition:
    border-color 0.2s,
    color 0.2s;
}
.createFloor {
  position: absolute;
  inset: 46% -40% -50%;
  background-image:
    linear-gradient(color-mix(in srgb, var(--el-text-color-primary) 12%, transparent) 1px, transparent 1px),
    linear-gradient(
      90deg,
      color-mix(in srgb, var(--el-text-color-primary) 12%, transparent) 1px,
      transparent 1px
    );
  background-size: 32px 32px;
  transform: perspective(360px) rotateX(58deg);
  transform-origin: top;
  -webkit-mask-image: linear-gradient(transparent, #000 30%);
  mask-image: linear-gradient(transparent, #000 30%);
}
.createIcon {
  position: relative;
  display: grid;
  place-items: center;
  width: 52px;
  height: 52px;
  border: 1px solid color-mix(in srgb, var(--el-text-color-primary) 16%, transparent);
  border-radius: 50%;
  background: color-mix(in srgb, var(--el-bg-color-overlay) 80%, transparent);
  backdrop-filter: blur(6px);
  transition:
    transform 0.2s,
    background-color 0.2s,
    color 0.2s;
}
.createTitle {
  position: relative;
  font-size: 14px;
  font-weight: 500;
}
.sceneCreate:hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--el-color-primary) 45%, transparent);
  color: var(--el-text-color-primary);
}
.sceneCreate:hover:not(:disabled) .createIcon {
  transform: scale(1.06);
  background: var(--el-color-primary);
  color: #fff;
}
.sceneCreate:focus-visible {
  outline: 2px solid var(--el-color-primary);
  outline-offset: 3px;
}
.sceneCreate:disabled {
  cursor: not-allowed;
  opacity: 0.6;
}

/* 已有场景卡片 */
.sceneCard {
  display: flex;
  flex-direction: column;
  overflow: hidden;
  border: 1px solid color-mix(in srgb, var(--el-text-color-primary) 10%, transparent);
  border-radius: 18px;
  background: color-mix(in srgb, var(--el-bg-color-overlay) 60%, transparent);
  transition: border-color 0.2s;
}
.sceneCard:hover {
  border-color: color-mix(in srgb, var(--el-color-primary) 45%, transparent);
}
.sceneCover {
  position: relative;
  aspect-ratio: 16 / 10;
  overflow: hidden;
  border: 0;
  background: linear-gradient(#c6cdd8, #eef1f5 70%);
  cursor: pointer;
  padding: 0;
}
.sceneName {
  position: absolute;
  bottom: 8px;
  left: 8px;
  max-width: calc(100% - 16px);
  overflow: hidden;
  padding: 2px 7px;
  border-radius: 4px;
  background: rgb(0 0 0 / 45%);
  color: rgb(255 255 255 / 90%);
  font-size: 11px;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sceneMeta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 8px 10px 8px 12px;
}
.sceneTime {
  color: var(--el-text-color-secondary);
  font-size: 12px;
  font-variant-numeric: tabular-nums;
}
.sceneRemove {
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--el-text-color-secondary);
  cursor: pointer;
}
.sceneRemove:hover {
  background: var(--el-fill-color-light);
  color: var(--el-text-color-primary);
}
.sceneEmpty {
  margin: 14px 0 0;
  color: var(--el-text-color-secondary);
  font-size: 13px;
  line-height: 1.7;
}

/* ---------- 6. 项目选择弹窗 ---------- */
.pickerOverlay {
  position: fixed;
  inset: 0;
  z-index: 5200;
  display: grid;
  place-items: center;
  padding: 24px;
  background: rgba(2, 6, 22, 0.42);
  backdrop-filter: blur(4px);
}
.pickerDialog {
  display: flex;
  flex-direction: column;
  width: min(520px, calc(100vw - 32px));
  max-height: min(560px, calc(100dvh - 80px));
  overflow: hidden;
  border: 1px solid var(--cn-card-border, rgba(0, 0, 0, 0.1));
  border-radius: 16px;
  background: var(--cn-node-bg, #fff);
  box-shadow: 0 24px 64px -24px rgba(2, 6, 22, 0.45);
  color: var(--cn-text, #1d1d1f);
}
.pickerHeader {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 14px 14px 12px 16px;
  border-bottom: 1px solid var(--cn-card-border, rgba(0, 0, 0, 0.08));
}
.pickerHeader strong {
  font-size: 14px;
}
.pickerHint {
  color: var(--cn-muted, #5c5c60);
  font-size: 12px;
}
.pickerClose {
  display: grid;
  place-items: center;
  width: 26px;
  height: 26px;
  margin-inline-start: auto;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--cn-muted, #5c5c60);
  cursor: pointer;
}
.pickerClose:hover {
  background: rgba(0, 0, 0, 0.06);
}
.pickerBody {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 8px;
}
.pickerItem {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 9px 10px;
  border: 0;
  border-radius: 9px;
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: 13px;
  text-align: left;
  cursor: pointer;
}
.pickerItem:hover {
  background: rgba(0, 0, 0, 0.05);
}
.pickerItem.active {
  background: color-mix(in srgb, var(--cn-accent, #3b6cf6) 12%, transparent);
  color: var(--cn-accent, #3b6cf6);
}
.pickerItemTitle {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pickerItemTime {
  color: var(--cn-dim, #8e8e93);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}
.pickerEmpty {
  margin: 18px 10px;
  color: var(--cn-muted, #5c5c60);
  font-size: 13px;
}
.pickerFooter {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding: 12px 14px;
  border-top: 1px solid var(--cn-card-border, rgba(0, 0, 0, 0.08));
}
.pickerGhost,
.pickerPrimary {
  height: 32px;
  padding: 0 14px;
  border-radius: 8px;
  font: inherit;
  font-size: 13px;
  cursor: pointer;
}
.pickerGhost {
  border: 1px solid var(--cn-card-border, rgba(0, 0, 0, 0.12));
  background: transparent;
  color: inherit;
}
.pickerPrimary {
  border: 0;
  background: var(--cn-accent, #3b6cf6);
  color: #fff;
}

/* 窄容器（参考用容器查询，这里照搬） */
@container (max-width: 640px) {
  .shotTrack :deep(.shotCard) {
    width: 140px;
  }
  .shotCard {
    width: 140px;
  }
  .shotCard.active {
    width: 176px;
  }
  .composer {
    padding: 14px 14px 10px;
  }
}

@media (prefers-reduced-motion: reduce) {
  .recordingDot {
    animation: none;
  }
  .composer,
  .generateButton,
  .sceneCreate,
  .createIcon,
  .suggestion,
  .toolPill {
    transition: none;
  }
}

@keyframes recordingBlink {
  50% {
    opacity: 0.2;
  }
}
</style>
