/**
 * 三维引擎（trumanMap）导出包的画布侧契约。
 *
 * ## 为什么单独一个文件
 *
 * 类型同时被三处用：
 *   - `components/canvas3/TrumanEngineHost.vue`（宿主，注入给引擎）
 *   - `components/canvas3/Director3dNode.vue`（画布节点，取 exporter）
 *   - `views/CanvasView.vue`（真实画布，实现 exporter）
 *
 * adapter.ts 不能 import `.vue`，所以类型放这里，谁都能引。
 *
 * ## 数据流
 *
 *   引擎导出面板点「导出到画布」
 *     → sceneStudio 攒出 CanvasExportBundle（一堆 File + 文本）
 *     → 调 exportCanvas.deliver(bundle)
 *     → 这一步由 CanvasView 实现：上传文件 → 建节点 → applyNodes
 *
 * 引擎自己也能 deliver，但它只认得那块**宿主临时起的隐藏画布**，
 * 铺上去用户永远看不见 —— 所以必须由外层真实画布接管。
 */

/** 导出到画布时引擎回传的一包成品。字段与 trumanMap/src/exportBundle.ts 逐字对齐。 */
export type CanvasExportBundle = {
  /** 场景微缩图（整场俯视） */
  overview?: { file: File; label: string }
  /** 分镜总览（所有镜头的联系表） */
  sheet?: { file: File; label: string }
  /** 分镜脚本文本 */
  script?: string
  /** 预演小样视频（整场连着演一遍） */
  previs?: { file: File; label: string }
  /** 每镜一行：分镜图 / 四视图 / 白模视频 */
  shots: Array<{
    label: string
    /** 分镜图 */
    frame?: { file: File; label: string }
    /** 四视图 */
    views?: { file: File; label: string }
    /** 白模视频 */
    clip?: { file: File; label: string }
  }>
}

/**
 * 画布导出通道。
 *
 * `check` 先自查画布有没有对应的图片/视频节点插件，缺了就在引擎里弹错误，
 * 免得用户点了导出、进度跑完、最后一步才失败。
 */
export type CanvasExporter = {
  check: (needs: { image: boolean; video: boolean }) => void
  deliver: (bundle: CanvasExportBundle, signal: AbortSignal, onNode?: () => void) => Promise<number>
}
