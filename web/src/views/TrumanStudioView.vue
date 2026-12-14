<!--
  白模预演（TrumanMap）宿主页 —— 真正挂载参考项目的节点插件。

  参考项目 apps/web/src/pages/home/pages/trumanMap/sceneProject.vue 的做法：
  · 起一块「看不见的单节点 VueFlow 画布」，把 remote-trumanMap 节点挂上去
  · 用 provide 提供 workspaceFiles / nodeProject / nodeDocument / nodeConfig 等宿主能力
  · 节点插件自己全屏弹出 el-dialog 里的 sceneStudio（6172 行的三维场景编辑器）
  · 关闭后整块卸载

  这里照抄这个流程，区别只在数据来源：参考项目用「本地文件夹」，
  本项目用服务端 /qianapi/workspaces 下的工作目录（一个目录 = 一个白模场景）。
-->
<template>
  <div class="trumanStudio">
    <!-- 加载 / 错误态：插件没起来时给明确原因，而不是空白 -->
    <div v-if="phase !== 'ready'" class="studioNotice">
      <div class="noticeCard">
        <div class="noticeIcon" :class="phase">
          <CnIcon v-if="phase === 'error'" name="alert-triangle" :size="26" />
          <span v-else class="spinner" />
        </div>
        <h2 class="noticeTitle">{{ phase === 'error' ? '白模预演没能启动' : '正在装配白模预演' }}</h2>
        <p class="noticeText">{{ message || '正在解包三维场景编辑器…' }}</p>
        <div class="noticeActions">
          <button v-if="phase === 'error'" class="btn" type="button" @click="boot(true)">重试</button>
          <button class="btn ghost" type="button" @click="leave()">返回</button>
        </div>
      </div>
    </div>

    <!-- 节点宿主：不可见，只负责让插件拿到画布上下文并弹出编辑器 -->
    <div class="studioMount" inert aria-hidden="true">
      <VueFlow
        v-if="nodes"
        :id="flowId"
        :nodes="nodes"
        :node-types="nodeTypes"
        :nodes-draggable="false"
        :nodes-connectable="false"
        :elements-selectable="false"
        :delete-key-code="null"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { markRaw, onBeforeUnmount, onMounted, provide, shallowRef } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { VueFlow, useVueFlow, type Node, type NodeTypesObject } from '@vue-flow/core'
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'

import CnIcon from '@/components/canvas3/CnIcon.vue'
import { loadTrumanNode, hasProjectSupport, type TrumanNodeComponent } from '@/canvas3/loadTrumanNode'
import { createWorkspaceDirectory, createWorkspaceFiles, listWorkspaceDirectories } from '@/canvas3/workspaceFiles'

type ProjectFile = {
  toonflowCanvas: true
  nodes: Node[]
  edges: unknown[]
  viewport: { x: number; y: number; zoom: number }
}

const NODE_NAME = 'trumanMap'
const NODE_TYPE = `remote-${NODE_NAME}`
const PROJECT_FILE = '白模预演.json'

const route = useRoute()
const router = useRouter()

const phase = shallowRef<'loading' | 'ready' | 'error'>('loading')
const message = shallowRef('')
const nodes = shallowRef<Node[]>()
const nodeTypes = shallowRef<NodeTypesObject>({})
const flowId = `trumanMap-${Math.random().toString(36).slice(2)}`
const flow = useVueFlow(flowId)

const nodeId = shallowRef('')
let directory = ''
let files: ReturnType<typeof createWorkspaceFiles> | undefined
let project: ProjectFile | undefined
let closed = false

// ---------------------------------------------------------------------------
// 宿主注入：节点插件通过这些 key 取能力，名字必须与 nodeScaffold 逐字一致
// ---------------------------------------------------------------------------

provide('workspaceFiles', () => {
  if (!files) throw new Error('白模场景目录还没准备好')
  return files
})

provide('workspaceDirectory', () => {
  if (!directory) throw new Error('白模场景目录还没准备好')
  return directory
})

provide('nodeConfig', () => ({}))

provide('nodeDocument', {
  targets: new Map<string, HTMLElement>(),
  mounts: new Map<string, (target: HTMLElement) => () => void>(),
  states: new Map<string, { dirty: boolean; error?: string }>(),
})

// 撤销画布时不要把文件一起删掉
provide('retainNodeFiles', true)

provide('nodeProject', {
  close(error?: unknown) {
    if (error) console.error('[TrumanMap]', error)
    leave()
  },
  // 导出到素材库：本项目没有「全局素材库」概念，节点会退化成下载
  chooseAssetFolder: undefined,
  saveAssets: undefined,
})

provide('nodePersistence', () =>
  directory
    ? {
        directory,
        canvasPath: PROJECT_FILE,
        async save() {
          await saveProject()
        },
      }
    : undefined,
)

async function saveProject() {
  if (!files || !project) return
  const data = flow.findNode(nodeId.value)?.data
  await files.writeJson(PROJECT_FILE, {
    ...project,
    nodes: project.nodes.map((item) => (item.id === nodeId.value && data ? { ...item, data } : item)),
  })
}

// ---------------------------------------------------------------------------
// 从首页「生成预演」带过来的描述：交给节点自己开对话、自动布景
//
// 参考项目 sceneProject.vue 的 sendRequest()：等 node:editorAgentChat 注册好后，
// 先设画幅再发描述，和画布总 Agent 调用的是同一个入口。
// ---------------------------------------------------------------------------

/** 节点函数注册表挂在共享 VueFlow 实例的 Symbol 上（nodeScaffold/src/nodeTools.ts）。 */
const nodeToolsKey = Symbol.for('toonflow.nodeTools')

type RegisteredTool = { name: string; execute?: (args: unknown, context?: { signal?: AbortSignal }) => unknown }

function nodeToolRegistry(): Map<string, RegisteredTool> | undefined {
  return (flow as unknown as Record<symbol, Map<string, RegisteredTool> | undefined>)[nodeToolsKey]
}

async function callNodeTool(name: string, args: Record<string, unknown>): Promise<unknown> {
  // 插件在节点组件 setup 时注册函数，挂载时机由 Vue Flow 决定，这里轮询。
  const deadline = Date.now() + 10_000
  for (;;) {
    const entry = nodeToolRegistry()?.get(`${nodeId.value}:node:${name}`)
    if (entry?.execute) return await entry.execute(args, { signal: AbortSignal.timeout(120_000) })
    if (Date.now() > deadline) throw new Error(`节点函数 ${name} 长时间未注册，插件可能版本过旧`)
    await new Promise((r) => setTimeout(r, 50))
  }
}

async function sendPrompt() {
  const text = String(route.query.prompt ?? '').trim()
  if (!text) return
  const format = String(route.query.format ?? '').trim() || '16:9'
  const model = String(route.query.model ?? '').trim()
  try {
    await callNodeTool('editorCameras', { action: 'format', format })
    await callNodeTool('editorAgentChat', { message: text, ...(model ? { model } : {}) })
  } catch (error) {
    // 自动布景失败不该把编辑器卡住：场景已经可以手动搭，提示交给控制台。
    console.error('[TrumanMap] 自动布景失败：', error)
  }
}

function leave() {
  if (closed) return
  closed = true
  router.push('/truman-map')
}

// ---------------------------------------------------------------------------
// 启动流程
// ---------------------------------------------------------------------------

async function boot(force = false) {
  phase.value = 'loading'
  message.value = ''
  closed = false
  try {
    const component: TrumanNodeComponent = await loadTrumanNode(force)
    if (!hasProjectSupport(component)) {
      throw new Error('插件版本过旧：不支持独立白模场景（缺少 nodeProject）')
    }

    // 目录优先取路由 query；没有就取用户工作区里的第一个；一个都没有就**自动建一个**。
    //
    // ⚠️ 原来第三种情况是直接抛错「还没有白模场景，请先在白模预演首页新建一个」，
    // 用户从任何入口直接进 /truman-studio 都只会看到这个提示，编辑器一次打不开。
    // 白模预演是「打开就能搭」的工具，空工作区不该是错误态。
    let dir = String(route.query.dir ?? '').trim()
    if (!dir) {
      const list = await listWorkspaceDirectories()
      dir = list[0]?.path ?? ''
    }
    if (!dir) {
      const created = await createWorkspaceDirectory(
        `白模场景 ${new Date().toLocaleString('zh-CN', { hour12: false }).replace(/[/:]/g, '-')}`,
      )
      dir = created.path
      // 把 dir 写回地址栏，刷新时不会再建第二个
      void router.replace({ path: '/truman-studio', query: { ...route.query, dir } })
    }

    files = createWorkspaceFiles(dir)
    directory = dir

    // 目录里已有场景就打开，没有就新建（只新建，不覆盖）
    const listing = await files.list()
    let saved: ProjectFile | undefined
    const exists = listing.entries.some((e) => e.path === PROJECT_FILE && e.type === 'file')
    if (exists) {
      saved = await files.readJson<ProjectFile>(PROJECT_FILE)
    } else {
      saved = {
        toonflowCanvas: true,
        nodes: [{ id: crypto.randomUUID(), type: NODE_TYPE, position: { x: 0, y: 0 }, data: { label: NODE_NAME } }],
        edges: [],
        viewport: { x: 0, y: 0, zoom: 1 },
      }
      await files.writeJson(PROJECT_FILE, saved, true)
    }

    const node =
      saved?.toonflowCanvas === true && Array.isArray(saved.nodes)
        ? saved.nodes.find((item) => item?.type === NODE_TYPE && typeof item.id === 'string')
        : undefined
    if (!node) throw new Error(`「${PROJECT_FILE}」不是白模预演场景`)

    project = saved
    nodeId.value = node.id
    nodeTypes.value = { [NODE_TYPE]: markRaw(component) }
    nodes.value = [node]
    phase.value = 'ready'

    // 从首页「生成预演」进来时，把描述作为第一条消息发给内置 Agent。
    if (route.query.prompt) void sendPrompt()
  } catch (error) {
    message.value = error instanceof Error ? error.message : String(error)
    phase.value = 'error'
  }
}

onMounted(() => {
  void boot()
})

onBeforeUnmount(() => {
  nodes.value = undefined
  nodeTypes.value = {}
})
</script>

<style scoped>
.trumanStudio {
  position: fixed;
  inset: 0;
  background: #0a0d14;
}

.studioMount {
  position: absolute;
  top: 0;
  left: 0;
  width: 320px;
  height: 240px;
  visibility: hidden;
  pointer-events: none;
}

.studioNotice {
  position: absolute;
  inset: 0;
  display: grid;
  place-items: center;
  padding: 24px;
}

.noticeCard {
  max-width: 420px;
  padding: 32px 28px;
  border: 1px solid rgba(255, 255, 255, 0.08);
  border-radius: 16px;
  background: rgba(18, 22, 32, 0.92);
  text-align: center;
}

.noticeIcon {
  display: grid;
  place-items: center;
  width: 56px;
  height: 56px;
  margin: 0 auto 18px;
  border-radius: 16px;
  background: rgba(255, 255, 255, 0.05);
  color: #9aa7bd;
}

.noticeIcon.error {
  background: rgba(255, 92, 92, 0.12);
  color: #ff8a8a;
}

.spinner {
  width: 22px;
  height: 22px;
  border: 2px solid rgba(255, 255, 255, 0.18);
  border-top-color: #7aa2ff;
  border-radius: 50%;
  animation: spin 0.8s linear infinite;
}

@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

.noticeTitle {
  margin: 0 0 10px;
  font-size: 17px;
  font-weight: 600;
  color: #e8edf6;
}

.noticeText {
  margin: 0 0 22px;
  font-size: 13px;
  line-height: 1.7;
  color: #8d99ad;
  word-break: break-word;
}

.noticeActions {
  display: flex;
  justify-content: center;
  gap: 10px;
}

.btn {
  padding: 8px 20px;
  border: none;
  border-radius: 999px;
  background: #e8edf6;
  color: #0a0d14;
  font-size: 13px;
  font-weight: 600;
  cursor: pointer;
}

.btn.ghost {
  background: rgba(255, 255, 255, 0.06);
  color: #c3ccdb;
}

.btn:hover {
  opacity: 0.88;
}
</style>
