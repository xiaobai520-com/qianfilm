import { AppRouteRecord } from '@/types/router'

/**
 * 千影运营后台路由
 *
 * 按职责拆成独立一级分组，不再把用户、模型、交易、系统全部塞进「运营管理」：
 *   总览
 *   用户与创作：用户管理（含用户详情）、生成任务
 *   模型与配置：模型与密钥、模型积分价、功能开关
 *   交易与财务：支付配置（套餐+商品+权益）、支付记录、积分赠送、推广与提现、发票管理、流水报表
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

/** 模型与配置 */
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
      component: '/admin/pricing',
      meta: {
        title: 'menus.admin.pricing',
        icon: 'ri:price-tag-3-line',
        keepAlive: true
      }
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
