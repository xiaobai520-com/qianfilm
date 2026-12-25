import { AppRouteRecord } from '@/types/router'

/**
 * 千影运营后台路由
 *
 * 按职责拆成独立一级分组，不再把用户、模型、交易、系统全部塞进「运营管理」：
 *   总览
 *   用户与创作：用户管理（含用户详情）、生成任务
 *   一键创作 / 画布创作：工作区定价和各自的模板与设置
 *   通用设置：模型服务、共享素材、全站开关
 *   交易与财务：套餐权益、支付记录、积分赠送、推广与提现、发票管理、流水报表
 *   系统与发布：协议管理、版本管理、操作记录
 *
 * component 用 views 下的目录名，ComponentLoader 会自动拼 /index.vue。
 */
export const adminRoutes: AppRouteRecord = {
  path: '/admin/overview',
  name: 'AdminOverview',
  component: '/admin/overview',
  meta: {
    title: 'menus.admin.overview',
    icon: 'ri:pie-chart-line',
    keepAlive: true,
    affix: true
  }
}

/** 用户与创作 */
export const usersRoutes: AppRouteRecord = {
  path: '/admin-users',
  name: 'AdminUsersRoot',
  component: '/index/index',
  redirect: '/admin-users/list',
  meta: {
    title: 'menus.admin.groupUsers',
    icon: 'ri:user-3-line'
  },
  children: [
    {
      path: 'list',
      name: 'AdminUsers',
      component: '/admin/users',
      meta: {
        title: 'menus.admin.users',
        icon: 'ri:user-settings-line',
        keepAlive: true
      }
    },
    {
      path: 'detail/:id',
      name: 'AdminUserDetail',
      component: '/admin/user-detail',
      meta: {
        title: 'menus.admin.userDetail',
        icon: 'ri:profile-line',
        isHide: true,
        activePath: '/admin-users/list'
      }
    },
    {
      path: 'jobs',
      name: 'AdminJobs',
      component: '/admin/jobs',
      meta: {
        title: 'menus.admin.jobs',
        icon: 'ri:play-list-line',
        keepAlive: true
      }
    }
  ]
}

export const storyRoutes: AppRouteRecord = {
  path: '/admin-one-click',
  name: 'AdminStoryRoot',
  component: '/index/index',
  redirect: '/admin-one-click/pricing',
  meta: { title: 'menus.admin.groupStory', icon: 'ri:movie-2-line' },
  children: [
    {
      path: 'pricing', name: 'AdminStoryPricing', component: '/admin/pricing',
      meta: { title: 'menus.admin.modelPricing', icon: 'ri:price-tag-3-line', pricingFamily: 'story' }
    },
    {
      path: 'scene-rule', name: 'AdminOneClickSceneRule', component: '/admin/canvas-config',
      meta: { title: 'menus.admin.sceneRules', icon: 'ri:landscape-line' }
    }
  ]
}

export const canvasRoutes: AppRouteRecord = {
  path: '/admin-canvas',
  name: 'AdminCanvasRoot',
  component: '/index/index',
  redirect: '/admin-canvas/pricing',
  meta: { title: 'menus.admin.groupCanvas', icon: 'ri:layout-grid-line' },
  children: [
    {
      path: 'pricing', name: 'AdminCanvasPricing', component: '/admin/pricing',
      meta: { title: 'menus.admin.modelPricing', icon: 'ri:price-tag-3-line', pricingFamily: 'canvas' }
    },
    {
      path: 'templates', name: 'AdminCanvasConfiguration', component: '/admin/canvas-config',
      meta: { title: 'menus.admin.canvasConfiguration', icon: 'ri:quill-pen-line' }
    },
    {
      path: 'limits', name: 'AdminCanvasLimits', component: '/admin/canvas-limits',
      meta: { title: 'menus.admin.canvasLimits', icon: 'ri:equalizer-line' }
    }
  ]
}

/** 通用设置 */
export const modelsRoutes: AppRouteRecord = {
  path: '/admin-models',
  name: 'AdminModelsRoot',
  component: '/index/index',
  redirect: '/admin-models/providers',
  meta: {
    title: 'menus.admin.groupModels',
    icon: 'ri:cpu-line'
  },
  children: [
    {
      path: 'providers',
      name: 'AdminProviders',
      component: '/admin/providers',
      meta: {
        title: 'menus.admin.providers',
        icon: 'ri:key-2-line',
        keepAlive: true
      }
    },
    {
      path: 'pricing',
      name: 'AdminPricing',
      redirect: '/admin-one-click/pricing',
      meta: { title: 'menus.admin.pricing', isHide: true, isHideTab: true }
    },
    {
      path: 'features',
      name: 'AdminFeatures',
      component: '/admin/features',
      meta: {
        title: 'menus.admin.features',
        icon: 'ri:toggle-line',
        keepAlive: true
      }
    },
    {
      path: 'subtitles',
      name: 'AdminSubtitles',
      component: '/admin/subtitles',
      meta: { title: 'menus.admin.subtitles', icon: 'ri:closed-captioning-line' }
    },
    {
      path: 'music-library',
      name: 'AdminMusicLibrary',
      component: '/admin/timeline-media',
      meta: { title: 'menus.admin.musicLibrary', icon: 'ri:music-2-line' }
    },
    {
      path: 'subtitle-library',
      name: 'AdminSubtitleLibrary',
      component: '/admin/timeline-media',
      meta: { title: 'menus.admin.subtitleLibrary', icon: 'ri:image-line' }
    },
    {
      path: 'one-click-scene-rule',
      name: 'AdminLegacySceneRules',
      redirect: '/admin-one-click/scene-rule',
      meta: { title: 'menus.admin.sceneRules', isHide: true, isHideTab: true }
    },
    {
      path: 'canvas-config',
      name: 'AdminLegacyCanvasConfiguration',
      redirect: '/admin-canvas/templates',
      meta: { title: 'menus.admin.canvasConfiguration', isHide: true, isHideTab: true }
    },
    {
      path: 'character-templates',
      name: 'AdminCharacterTemplates',
      component: '/admin/canvas-config',
      meta: { title: 'menus.admin.characterTemplates', icon: 'ri:user-3-line' }
    },
    {
      path: 'style-config',
      name: 'AdminStyleConfiguration',
      component: '/admin/canvas-config',
      meta: { title: '风格配置', icon: 'ri:palette-line', keepAlive: false }
    }
  ]
}

/** 交易与财务 */
export const financeRoutes: AppRouteRecord = {
  path: '/admin-finance',
  name: 'AdminFinanceRoot',
  component: '/index/index',
  redirect: '/admin-finance/cashflow',
  meta: {
    title: 'menus.admin.groupFinance',
    icon: 'ri:money-cny-circle-line'
  },
  children: [
    {
      path: 'billing',
      name: 'AdminBilling',
      component: '/admin/billing',
      meta: {
        title: 'menus.admin.billing',
        icon: 'ri:shopping-bag-3-line',
        keepAlive: true
      }
    },
    {
      path: 'pay',
      name: 'AdminPay',
      component: '/admin/pay',
      meta: {
        title: 'menus.admin.pay',
        icon: 'ri:bank-card-line',
        keepAlive: true
      }
    },
    {
      path: 'credits',
      name: 'AdminCredits',
      component: '/admin/credits',
      meta: {
        title: 'menus.admin.credits',
        icon: 'ri:coin-line',
        keepAlive: true
      }
    },
    {
      path: 'promotion',
      name: 'AdminPromotion',
      component: '/admin/promotion',
      meta: {
        title: 'menus.admin.promotion',
        icon: 'ri:share-forward-line',
        keepAlive: true
      }
    },
    {
      path: 'invoices',
      name: 'AdminInvoices',
      component: '/admin/invoices',
      meta: {
        title: 'menus.admin.invoices',
        icon: 'ri:file-list-3-line',
        keepAlive: true
      }
    },
    {
      path: 'cashflow',
      name: 'AdminCashflow',
      component: '/admin/cashflow',
      meta: {
        title: 'menus.admin.cashflow',
        icon: 'ri:line-chart-line',
        keepAlive: true
      }
    }
  ]
}

/** 系统与发布 */
export const systemRoutes: AppRouteRecord = {
  path: '/admin-system',
  name: 'AdminSystemRoot',
  component: '/index/index',
  redirect: '/admin-system/legal',
  meta: {
    title: 'menus.admin.groupSystem',
    icon: 'ri:settings-3-line'
  },
  children: [
    {
      path: 'legal',
      name: 'AdminLegal',
      component: '/admin/legal',
      meta: {
        title: 'menus.admin.legal',
        icon: 'ri:file-text-line',
        keepAlive: true
      }
    },
    {
      path: 'app-versions',
      name: 'AdminAppVersions',
      component: '/admin/appversions',
      meta: {
        title: 'menus.admin.appVersions',
        icon: 'ri:install-line',
        keepAlive: true
      }
    },
    {
      path: 'miniapp-banners',
      name: 'AdminMiniAppBanners',
      component: '/admin/miniapp-banners',
      meta: {
        title: 'menus.admin.miniappBanners',
        icon: 'ri:image-line',
        keepAlive: true
      }
    },
    {
      path: 'pc-banners',
      name: 'AdminPCBanners',
      component: '/admin/pc-banners',
      meta: {
        title: 'menus.admin.pcBanners',
        icon: 'ri:slideshow-line',
        keepAlive: true
      }
    },
    {
      path: 'audit',
      name: 'AdminAudit',
      component: '/admin/audit',
      meta: {
        title: 'menus.admin.audit',
        icon: 'ri:history-line',
        keepAlive: true
      }
    }
  ]
}
