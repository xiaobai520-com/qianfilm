import { inject, onScopeDispose, reactive } from "vue";
import { useNodeId } from "@vue-flow/core";

export type NodeDocumentState = { dirty: boolean; error: string; deleted: boolean };

export type NodePersistenceContext = {
  directory: string;
  canvasPath: string;
  save(signal?: AbortSignal): Promise<void>;
};

export function useNodePersistence() {
  return inject<(() => NodePersistenceContext | undefined) | undefined>("nodePersistence", undefined);
}

/**
 * 节点作为独立项目全屏打开（如白模预演），不在画布里；画布中为 undefined。
 * 支持此模式的节点须在 defineOptions 中声明 `nodeProject: true`，挂载后自行打开编辑界面，结束或失败时调用 close。
 */
export type NodeProjectContext = {
  /** 退出项目；打开失败时带上原因，由宿主提示。 */
  close(error?: unknown): void;
  /**
   * 编辑器窗口形态（默认 `fullscreen`）。
   *
   * 独立页（/truman-studio、/director-studio）整页就是编辑器，用全屏；
   * 但**画布里的节点**打开时，全屏铺满会让用户以为跳到了新页面 ——
   * 而他要的是「就在当前画布上弹一块工作区」。那种场景传 `dialog`，
   * 节点把 el-dialog 换成居中固定尺寸（1440×860 上限）+ 圆角 + 半透明遮罩。
   */
  layout?: 'fullscreen' | 'dialog';
  /** 让用户在全局素材库里选位置、给导出文件夹命名（默认 defaultName），返回素材库内路径；取消返回 undefined。无素材库权限时为 undefined。 */
  chooseAssetFolder?(defaultName: string): Promise<string | undefined>;
  /** 存进全局素材库的新文件夹（folder 可带上级目录，重名自动编号，不覆盖），files 的 path 相对该文件夹；返回实际文件夹路径。无素材库权限时为 undefined。 */
  saveAssets?(folder: string, files: { path: string; file: Blob }[], signal?: AbortSignal): Promise<string>;
  /**
   * 把导出包铺到**外层真实画布**。
   *
   * 为什么需要：节点当独立工程打开时（白模预演 / 3D 导演台），它内部那块
   * 隐藏画布是宿主临时起的、用户看不见，`flow.addNodes()` 铺上去等于丢进黑洞。
   * 但独立工程模式恰恰是最需要「导出一堆镜头节点到画布」的场景。
   *
   * 于是宿主通过这个回调把成品接出去，由外层画布自己建节点。
   * 不提供时节点退回「下载 ZIP」。
   */
  toCanvas?: {
    check(needs: { image: boolean; video: boolean }): void;
    /**
     * bundle 的结构由节点自己定（trumanMap 是 CanvasExportBundle），
     * scaffold 这层是宿主契约、不认识具体包，所以用 unknown，
     * 节点侧自己 cast 成自己的类型。
     */
    deliver(bundle: unknown, signal: AbortSignal, onNode?: () => void): Promise<number>;
  };
};

export function useNodeProject() {
  return inject<NodeProjectContext | undefined>("nodeProject", undefined);
}

export type NodeDocumentContext = {
  targets: Map<string, HTMLElement>;
  mounts: Map<string, (target: HTMLElement) => () => void>;
  states: Map<string, { dirty: boolean; error: string }>;
};

export function useNodeDocumentState() {
  const context = inject<NodeDocumentContext | undefined>("nodeDocument", undefined);
  const id = useNodeId();
  const state = reactive({ dirty: false, error: "" });
  if (id) context?.states?.set(id, state);
  onScopeDispose(() => { if (id && context?.states?.get(id) === state) context.states.delete(id); });
  return state;
}
