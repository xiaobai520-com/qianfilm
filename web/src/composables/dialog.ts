// 全局弹窗状态，对应原 app.js openDialog/closeDialog + <dialog id="dialog">。
// 弹窗内容用 VNode 传入（各视图用 h() 构造表单），DialogHost 统一渲染。
//
// 必须是 shallowReactive：reactive() 会深度代理，把传进来的 VNode 也包成 Proxy，
// 渲染器拿到代理对象后判定不了「这是一个 VNode」，事件监听器随之丢失
// （典型症状：弹窗能弹出来，但里面的按钮点了没反应）。
import { shallowReactive } from 'vue'
import type { VNode } from 'vue'

export interface DialogState {
  open: boolean
  title: string
  body: VNode | null
  /**
   * 弹窗正文的实例令牌，每次 openDialog 自增。
   *
   * DialogHost 用它当 key。不这么做的话：关闭 A 再打开 B，dialogState.body 虽然
   * 换成了 B 的 VNode，但 Vue 在同一个位置看到的是「同类型组件」，会**复用 A 的
   * 组件实例**——setup() 不再执行，AssetManagerDialog 里那些
   * refreshProfileForm()/refreshLookForm() 也不会再跑。
   *
   * 症状就是用户报的「点 A 的编辑再点 B 的编辑，B 里面显示的是 A 的信息」；
   * 更糟的是此时点保存，用的是 A 的表单值 + B 的 asset.id —— 会把 A 的资料
   * 写进 B。必须强制重建，不能靠 patch props。
   */
  key: number
}

let dialogKeySeed = 0

export const dialogState = shallowReactive<DialogState>({
  open: false,
  title: '',
  body: null,
  key: 0,
})

/**
 * 待结算的取消回调。
 *
 * 浏览器原生 <dialog> 支持 ESC 关闭，这条路径不会走我们自己的按钮，
 * 如果不在这里兜底，confirmDialog() 的 Promise 会永远悬着（await 卡死）。
 */
let pendingCancel: (() => void) | null = null

export function setPendingCancel(fn: (() => void) | null) {
  pendingCancel = fn
}

export function openDialog(title: string, body: VNode | null) {
  dialogState.title = title
  dialogState.body = body
  dialogState.key = ++dialogKeySeed
  dialogState.open = true
}

export function closeDialog() {
  dialogState.open = false
  // 正文一起清掉。只把 open 置 false 的话，body 还挂着上一条 VNode，
  // 下次 openDialog 之前若触发一次 render（例如某个 watch），
  // 会先渲染出上一次的弹窗内容，闪一下旧数据。
  dialogState.body = null
  const fn = pendingCancel
  pendingCancel = null
  fn?.()
}

/**
 * 把 openDialog 包成 Promise：内容自己调用 finish 结算，返回 null 表示取消。
 *
 * keepOpen=true 时不关弹窗 —— 原版「保存后原地重开面板」的交互（音色面板、
 * 连续性检查切换镜头）靠它，先 close 再 open 会闪一下。
 */
export function openDialogAsync<T>(
  title: string,
  build: (finish: (value: T | null, opts?: { keepOpen?: boolean }) => void) => VNode,
): Promise<T | null> {
  return new Promise((resolve) => {
    let settled = false
    const finish = (value: T | null, opts?: { keepOpen?: boolean }) => {
      if (settled) return
      settled = true
      resolve(value)
      if (!opts?.keepOpen) closeDialog()
    }
    setPendingCancel(() => {
      if (!settled) {
        settled = true
        resolve(null)
      }
    })
    openDialog(title, build(finish))
  })
}
