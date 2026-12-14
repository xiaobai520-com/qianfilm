// 白模预演（TrumanMap）宿主注入。
//
// 参考项目 Toonflow 的 TrumanMap 是一个「画布节点插件」：构建成 UMD 后把 vue / element-plus /
// @vue-flow/core / three / pi-ai / model-icons / marked / dompurify 全部外部化，运行时从
// globalThis.toonflowNodeHost 与 globalThis.toonflowTiptapHost 上取。
// 见 cankao/Toonflow-app/packages/nodeScaffold/index.ts 的 rolldownOptions.globals。
//
// 这里只负责「把依赖挂上去」，必须在加载 trumanMap.umd.js 之前调用（幂等）。

import * as vue from 'vue'
import * as elementPlus from 'element-plus'
import * as vueFlow from '@vue-flow/core'
import * as three from 'three'
import * as piAgentCore from '@earendil-works/pi-agent-core'
import * as piAi from '@earendil-works/pi-ai'
import { modelIcon, getModelIcon } from './modelIconsLite'
import * as marked from 'marked'
import dompurify from 'dompurify'

import 'element-plus/dist/index.css'

type NodeHost = {
  vue: typeof vue
  elementPlus: typeof elementPlus
  vueFlow: typeof vueFlow
  three: typeof three
  modelIcons: { modelIcon: typeof modelIcon; getModelIcon: typeof getModelIcon }
  ai: Record<string, unknown>
}

type TiptapHost = {
  marked: typeof marked
  dompurify: typeof dompurify
}

declare global {
  // eslint-disable-next-line no-var
  var toonflowNodeHost: NodeHost | undefined
  // eslint-disable-next-line no-var
  var toonflowTiptapHost: TiptapHost | undefined
  // eslint-disable-next-line no-var
  var toonflowNodes: Record<string, unknown> | undefined
}

let installed = false

export function installTrumanHost(): void {
  if (installed) return
  installed = true

  const host: NodeHost = {
    vue,
    elementPlus,
    vueFlow,
    three,
    modelIcons: { modelIcon, getModelIcon },
    // 节点只用 ai.runAgentLoop / ai.createAssistantMessageEventStream（见 nodeAi.ts），
    // 两个包各导出这两个名字，合并成一个对象即可。
    ai: { ...piAgentCore, ...piAi },
  }

  globalThis.toonflowNodeHost = host
  globalThis.toonflowTiptapHost = { marked, dompurify }
  globalThis.toonflowNodes = globalThis.toonflowNodes ?? {}
}

// 返回给调用方做「是否已就绪」判断，便于在 UI 上给出明确提示。
export function trumanHostReady(): boolean {
  return Boolean(globalThis.toonflowNodeHost && globalThis.toonflowTiptapHost)
}
