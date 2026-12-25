/**
 * 快速入口配置
 * 包含：应用列表、快速链接等配置
 *
 * 千影后台只保留自己的 10 个模块，模板自带的 demo 入口（工作台/分析页/礼花/聊天/
 * 注册/忘记密码/定价/个人中心…）全部移除。
 */
import type { FastEnterConfig } from '@/types/config'

const fastEnterConfig: FastEnterConfig = {
  // 显示条件（屏幕宽度）
  minWidth: 1200,
  // 应用列表：直达后台各模块
  applications: [
    {
      name: '总览',
      description: '运营数据与模型状态',
      icon: 'ri:pie-chart-line',
      iconColor: '#377dff',
      enabled: true,
      order: 1,
      routeName: 'AdminOverview'
    },
    {
      name: '用户管理',
      description: '账号、额度与密码重置',
      icon: 'ri:user-3-line',
      iconColor: '#ff3b30',
      enabled: true,
      order: 2,
      routeName: 'AdminUsers'
    },
    {
      name: '套餐权益',
      description: '套餐、商品价格与权益',
      icon: 'ri:shopping-bag-3-line',
      iconColor: '#ffb100',
      enabled: true,
      order: 3,
      routeName: 'AdminPay'
    },
    {
      name: '生成任务',
      description: '全站任务队列与失败原因',
      icon: 'ri:play-list-line',
      iconColor: '#13DEB9',
      enabled: true,
      order: 4,
      routeName: 'AdminJobs'
    },
    {
      name: '模型与密钥',
      description: '文本/图片/视频/配音模型配置',
      icon: 'ri:key-2-line',
      iconColor: '#7A7FFF',
      enabled: true,
      order: 5,
      routeName: 'AdminProviders'
    },
    {
      name: '一键模型与计费',
      description: '整剧和逐集的模型与价目',
      icon: 'ri:price-tag-3-line',
      iconColor: '#38C0FC',
      enabled: true,
      order: 6,
      routeName: 'AdminStoryPricing'
    },
    {
      name: '画布模型与计费',
      description: '画布节点的模型与价目',
      icon: 'ri:layout-grid-line',
      iconColor: '#38C0FC',
      enabled: true,
      order: 7,
      routeName: 'AdminCanvasPricing'
    }
  ],
  // 快速链接
  quickLinks: [
    {
      name: '登录页',
      enabled: true,
      order: 1,
      routeName: 'Login'
    }
  ]
}

export default Object.freeze(fastEnterConfig)
