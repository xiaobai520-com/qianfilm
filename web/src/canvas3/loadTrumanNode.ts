// 加载 Toonflow 节点 UMD 脚本（trumanMap 白模引擎）。
//
// 对应参考项目 apps/web/src/pages/workspace/panels/canvas/loadNodeComponent.ts，
// 但这里只加载需要的节点，脚本从本项目的 /nodes/ 静态目录取。
//
// ## 为什么从 UMD 走
//
// 参考项目把节点编译成**单个自包含 UMD**（zstd 自解压 + 内联 CSS），
// 体积上限 20MB，靠 `globalThis.toonflowNodeHost` 拿宿主提供的 vue / three /
// element-plus 等。这样 trumanMap 那套完整的编辑器（6172 行 sceneStudio）
// 不需要在本项目里重写一遍。
//
// 3D 导演台（remote-director3dNode）已经 1:1 移植成 `src/director3d` 的
// 纯 Vue + Three.js 版本，不再加载任何 React host，也不走这里的 UMD。

import { installTrumanHost } from './trumanHost'

export type NodeComponent = Record<string, unknown> | ((...args: unknown[]) => unknown)

/** 节点名 → 静态资源路径。name 必须与 UMD 内部注册的名字逐字一致。 */
const NODES = {
  trumanMap: 'trumanMap.umd.js',
} as const

export type NodeName = keyof typeof NODES

/** 兼容旧名字：之前只加载 trumanMap，调用点写的是 `TrumanNodeComponent`。 */
export type TrumanNodeComponent = NodeComponent

const cached = new Map<NodeName, NodeComponent>()
const pending = new Map<NodeName, Promise<NodeComponent>>()

/**
 * 读取构建时写出的内容哈希清单，给脚本 URL 加 ?v=<hash>。
 *
 * 为什么必须有：脚本文件名是固定的（节点名必须逐字匹配），浏览器会按
 * 强缓存一直用旧包。真出过事故 —— 引擎样式漏打包导致导演台黑屏，代码改好了
 * 但用户页面还是坏的，只能手动清缓存。带哈希后每次构建都是新 URL。
 * 拿不到清单就退回 `?t=<时间戳>`，同样能绕过缓存。
 */
let manifestPromise: Promise<Record<string, string> | undefined> | undefined

function loadManifest(): Promise<Record<string, string> | undefined> {
  manifestPromise ??= fetch(`${import.meta.env.BASE_URL}nodes/manifest.json`, { cache: 'no-store' })
    .then((response) => (response.ok ? (response.json() as Promise<Record<string, string>>) : undefined))
    .catch(() => undefined)
  return manifestPromise
}

export function loadNode(name: NodeName, force = false): Promise<NodeComponent> {
  const hit = cached.get(name)
  if (!force && hit) return Promise.resolve(hit)
  const running = pending.get(name)
  if (running) return running

  const file = NODES[name]
  const base = `${import.meta.env.BASE_URL}nodes/${file}`

  const task = (async () => {
    // 必须先挂全局宿主，UMD 一执行就会读 toonflowNodeHost / toonflowTiptapHost。
    installTrumanHost()

    const manifest = await loadManifest()
    const revision = manifest?.[file] ?? String(Date.now())
    const url = `${base}?v=${revision}${force ? `&r=${crypto.randomUUID()}` : ''}`
    const response = await fetch(url, { cache: 'no-cache' })
    if (!response.ok) throw new Error(`${name} 脚本加载失败（HTTP ${response.status}）`)
    // 只做存在性检查：真正执行靠 <script>，否则 UMD 里对 document 的写入会落到错误的文档上下文。
    const code = await response.text()
    if (!code.includes('toonflowNodeHost')) throw new Error(`${name} 脚本内容异常`)

    return new Promise<NodeComponent>((resolve, reject) => {
      delete (globalThis.toonflowNodes ?? {})[name]
      const script = document.createElement('script')
      script.src = url
      script.async = true
      script.onload = () => {
        script.remove()
        const component = globalThis.toonflowNodes?.[name] as NodeComponent | undefined
        if (!component) {
          reject(new Error(`${name} 脚本执行后未注册节点组件`))
          return
        }
        cached.set(name, component)
        resolve(component)
      }
      script.onerror = () => {
        script.remove()
        delete (globalThis.toonflowNodes ?? {})[name]
        reject(new Error(`${name} 脚本加载失败`))
      }
      document.head.append(script)
    })
  })().finally(() => {
    pending.delete(name)
  })

  pending.set(name, task)
  return task
}

/** 兼容旧调用点。 */
export function loadTrumanNode(force = false): Promise<NodeComponent> {
  return loadNode('trumanMap', force)
}

/** 节点是否声明了 `nodeProject = true`（支持「独立场景工程」这种玩法）。 */
export function hasProjectSupport(component: NodeComponent): boolean {
  return (component as { nodeProject?: unknown }).nodeProject === true
}
