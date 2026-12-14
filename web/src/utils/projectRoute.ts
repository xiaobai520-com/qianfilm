/**
 * 「打开一个项目」到底该进哪个页面。
 *
 * 千影现在有两种项目形态，共用同一个 project 记录：
 *   - 普通项目（whole / episodic）→ 项目工作台 ProjectView：第一步是生成故事大纲，
 *     然后分集 → 分镜 → 成片，是一条固定的流水线；
 *   - 画布模式（canvas）→ 自由画布 CanvasView：后端在创建时就把 episodes 置为
 *     一个空镜头集、canvas 置为空图（见 handler/project.go 的 canvas 分支），
 *     没有大纲也没有分集推进，进工作台只会看到「开始生成故事大纲」这一页。
 *
 * 所以路由分流必须集中在一处。之前首页创建、项目列表、我的项目卡片、首页最近项目
 * 各自写死了 `name: 'project'`，只要有一个入口漏改，用户就会「选了画布却进了大纲页」。
 * 这里给一个唯一入口，调用方只管传项目。
 */
export interface ProjectRouteTarget {
  id: string
  creationMode?: string | null
}

/** 该项目是否应该进自由画布 */
export function isCanvasProject(p?: ProjectRouteTarget | null): boolean {
  return p?.creationMode === 'canvas'
}

/**
 * 解析「打开项目」的路由目标。
 *
 * 只在能确定是画布项目时进 canvas；creationMode 缺失（老数据 / 后端未返回）时
 * 一律回落到 project —— 工作台至少能显示项目内容，而画布页对普通项目是空的，
 * 回落错方向的代价要小得多。
 */
export function projectRoute(p: ProjectRouteTarget): { name: 'canvas' | 'project'; params: { id: string } } {
  return {
    name: isCanvasProject(p) ? 'canvas' : 'project',
    params: { id: p.id },
  }
}
