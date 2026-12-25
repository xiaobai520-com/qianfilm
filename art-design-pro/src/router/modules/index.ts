import { AppRouteRecord } from '@/types/router'
import { adminRoutes, canvasRoutes, financeRoutes, modelsRoutes, storyRoutes, systemRoutes, usersRoutes } from './admin'

/**
 * 导出所有模块化路由
 *
 * 千影后台按职责拆成多组一级菜单；模板自带的 demo 模块全部移除。
 */
export const routeModules: AppRouteRecord[] = [
  adminRoutes,
  usersRoutes,
  storyRoutes,
  canvasRoutes,
  modelsRoutes,
  financeRoutes,
  systemRoutes
]
