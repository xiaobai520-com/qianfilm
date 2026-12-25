<script setup lang="ts">
/**
 * 账号与设置，严格对应原项目 cloud-session.js 的 cloudSettings()。
 *
 * 三条硬约束（原来这页是手写近似版，才出现的偏差）：
 * 1. 根节点只能是 <main class="page">，不要加内联 padding —— 边距由 tago.css 的
 *    .page 决定，自己再加一层会让整页右移 50px、卡片列宽全部变化。
 * 2. 不要写 scoped CSS。.settings-grid / .settings-card / .page-header / .actions
 *    在 style.css、tago.css 里都已定义，重复定义会把 2 列网格改成 3 列。
 * 3. 导航按钮用原生 <a href="#/xxx">（原版就是 hash 链接）；
 *    换成 RouterLink 会多出 router-link-active 类，class 结构和样式都会变。
 */
import { computed, h, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import BonnieLoginForm from '@/components/BonnieLoginForm.vue'
import { getConfig, updateProfile, type StudioConfig } from '@/api/workspace'
import { openDialog, closeDialog } from '@/composables/dialog'
import { openBilling } from '@/composables/billingSheet'
import { toast } from '@/composables/toast'
import { t } from '@/i18n'
import http from '@/api/http'
import { PROMOTION_ENTRY_ENABLED } from '@/config/features'

const auth = useAuthStore()
const router = useRouter()

const config = ref<StudioConfig | null>(null)
const displayName = ref('')
const saving = ref(false)
const bonnieBusy = ref(false)
const showBonnieLink = ref(false)

const usage = computed(() => config.value?.usage || {})
const isLive = computed(() => config.value?.mode === 'live')

const navLinks = computed(() =>
  [
    { href: '#/teams', label: '团队空间' },
    // 推广中心入口隐藏时整条去掉，不留死链（页面本身还在）。
    ...(PROMOTION_ENTRY_ENABLED ? [{ href: '#/promotion', label: '推广中心' }] : []),
    { href: '#/jobs', label: '任务中心' },
    { href: '#/projects', label: '我的项目' },
    { href: '#/assets', label: '资产中心' },
  ],
)

/** 存储空间文案，逐字对应原版分支 */
const storageLine = computed(() => {
  const u = usage.value
  if (u.unlimited) return t('管理员 · 存储与项目额度不受限')
  const used = ((u.usedBytes || 0) / 1048576).toFixed(1)
  if (u.maxBytes == null) return t('已使用 {0} MB · 个人不限', used)
  const max = (u.maxBytes / 1048576).toFixed(0)
  return t('已使用 {0} / {1} MB', used, max)
})

const projectLine = computed(() => {
  const u = usage.value
  return t('项目 {0} / {1}', u.projects || 0, u.maxProjects ?? t('不限'))
})

/** AI 额度：aiLimitsEnabled===false 时走「暂不设上限」分支 */
const aiLine = computed(() => {
  const u = usage.value
  if (u.aiLimitsEnabled === false) {
    return t('今日已记录 {0} 次调用，暂不设置次数上限', u.aiUsed ?? 0)
  }
  if (u.siteAiLimit != null && u.aiLimit == null) {
    return t('今日全站剩余 {0} / {1} 项 · 个人不限', u.siteAiRemaining ?? '—', u.siteAiLimit)
  }
  return t('今日生成剩余 {0} / {1} 项', u.aiRemaining ?? '—', u.aiLimit ?? '—')
})

/** 后台别名优先，未配置时显示原模型名。 */
function configModelLabel(kind: 'text' | 'image' | 'video' | 'speech', id: string) {
  return config.value?.modelAliases?.[`${kind}:${id}`] || id
}

const textLine = computed(() => {
  const c = config.value
  if (isLive.value && c?.textReady) {
    return t('文本：{0}', `${c.textProviderLabel || ''} · ${c.textModel ? configModelLabel('text', c.textModel) : ''}`)
  }
  return t('文本：{0}', t('演示草稿，尚未启用真实生成'))
})

const imageLine = computed(() =>
  t('图片：{0}', t(isLive.value && config.value?.imageReady ? '已配置' : '可手动上传，生成服务待开通')),
)

const videoLine = computed(() => {
  const c = config.value
  if (isLive.value && c?.videoReady) return t('视频：{0}', `${t('已配置')} · ${c.videoModel ? configModelLabel('video', c.videoModel) : ''}`)
  return t('视频：{0}', t('可上传已有片段'))
})

async function load() {
  try {
    config.value = await getConfig()
  } catch {
    /* 配置拉取失败不影响页面框架 */
  }
}

/** 对应 form#cloud-profile 的 submit：PATCH /auth/profile */
async function saveProfile() {
  if (saving.value) return
  const name = displayName.value.trim()
  if (!name) {
    toast(t('昵称不能为空'), true)
    return
  }
  saving.value = true
  try {
    const user = await updateProfile(name)
    if (auth.user) auth.user.displayName = user.displayName
    toast(t('资料已保存'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败', true)
  } finally {
    saving.value = false
  }
}

/** 对应 billing-ui.js 的 password()：三字段弹窗，两次新密码必须一致 */
function changePassword() {
  const fields = [
    ['currentPassword', '当前密码', 1],
    ['password', '新密码', 10],
    ['repeat', '再次输入新密码', 10],
  ] as const
  openDialog(
    t('修改密码'),
    h('form', {
      class: 'form-stack',
      onSubmit: async (e: Event) => {
        e.preventDefault()
        const form = e.target as HTMLFormElement
        const data = Object.fromEntries(new FormData(form)) as Record<string, string>
        if (data.password !== data.repeat) {
          toast(t('两次输入的新密码不一致'), true)
          return
        }
        try {
          await http.post('/auth/password', {
            currentPassword: data.currentPassword,
            password: data.password,
          })
          await auth.loadSession()
          closeDialog()
          toast(t('已保存'))
        } catch (err) {
          toast(err instanceof Error ? err.message : '修改失败', true)
        }
      },
    }, [
      ...fields.map(([name, label, min]) =>
        h('label', null, [
          label,
          h('input', {
            type: 'password',
            name,
            minlength: String(min),
            maxlength: '128',
            required: true,
            autocomplete: name === 'currentPassword' ? 'current-password' : 'new-password',
          }),
        ]),
      ),
      h('p', { class: 'section-note' }, t('修改后其他设备需要重新登录。')),
      h('div', { class: 'dialog-footer' }, [
        h('button', { class: 'btn', type: 'button', onClick: () => closeDialog() }, '取消'),
        h('button', { class: 'btn primary', type: 'submit' }, '保存'),
      ]),
    ]),
  )
}

const bonnieLinked = computed(() => auth.user?.bonnieBound === true)

function finishBonnieLink() {
  showBonnieLink.value = false
  toast(t('Bonnie 账号已关联'))
}

async function unlinkBonnie() {
  if (bonnieBusy.value) return
  if (!window.confirm(t('确定解绑当前账号的 Bonnie 关联吗？解绑后积分将不再同步到 Bonnie。'))) return
  bonnieBusy.value = true
  try {
    await http.post('/auth/bonnie/unlink')
    await auth.loadSession()
    toast(t('已解绑 Bonnie 账号'))
  } catch (err) {
    toast(err instanceof Error ? err.message : t('解绑失败'), true)
  } finally {
    bonnieBusy.value = false
  }
}

async function logout() {
  await auth.logout()
  await router.replace({ name: 'login' })
}

onMounted(() => {
  displayName.value = auth.user?.displayName || ''
  load()
})
</script>

<template>
  <main class="page">
    <div class="page-header">
      <div>
        <h1>{{ t('我的云端工作区') }}</h1>
        <p>{{ t('管理个人资料，查看创作服务与存储空间。') }}</p>
      </div>
      <span class="mode-tag" :class="{ live: isLive }">
        <span v-if="isLive" class="dot"></span>{{ isLive ? t(' 真实模型模式') : '◇ ' + t('演示模式') }}
      </span>
    </div>

    <div class="actions">
      <button class="btn" type="button" aria-haspopup="dialog" @click="openBilling()">{{ t('积分与订单') }}</button>
      <a v-for="l in navLinks" :key="l.href" class="btn" :href="l.href">{{ t(l.label) }}</a>
    </div>

    <div class="settings-grid">
      <section class="settings-card">
        <h3>{{ t('个人资料') }}</h3>
        <p>{{ t('登录方式：本地账号') }}</p>

        <template v-if="auth.user?.isGuest">
          <p>{{ t('公共体验空间，所有体验者共享项目、素材和创作额度。') }}</p>
          <button type="button" class="btn ghost" @click="logout">{{ t('退出体验') }}</button>
        </template>

        <form v-else id="cloud-profile" class="tm-auth-form" @submit.prevent="saveProfile">
          <label
            >{{ t('昵称') }}
            <input v-model="displayName" name="displayName" maxlength="40" required />
          </label>
          <button type="submit" class="btn primary" :disabled="saving">{{ t('保存资料') }}</button>
          <button type="button" class="btn" @click="changePassword">{{ t('修改密码') }}</button>
          <button type="button" class="btn ghost" @click="logout">{{ t('退出登录') }}</button>
        </form>
      </section>

      <section class="settings-card">
        <h3>{{ t('Bonnie 账号') }}</h3>
        <p v-if="auth.user?.bonnieWallet">{{ t('已启用 Bonnie 共享积分。') }}</p>
        <p v-else>{{ bonnieLinked ? t('Bonnie 账号已关联') : t('关联后可使用 Bonnie 账号登录当前千影账号。') }}</p>
        <BonnieLoginForm v-if="showBonnieLink && !bonnieLinked" link @complete="finishBonnieLink" />
        <div class="actions" style="margin-top: 12px">
          <button v-if="bonnieLinked && !auth.user?.bonnieWallet" type="button" class="btn ghost" :disabled="bonnieBusy" @click="unlinkBonnie">
            {{ bonnieBusy ? t('处理中…') : t('解绑 Bonnie') }}
          </button>
          <button v-else-if="!bonnieLinked && !auth.user?.isGuest" type="button" class="btn primary" :disabled="bonnieBusy || !auth.bonnieApiEnabled" @click="showBonnieLink = !showBonnieLink">
            {{ showBonnieLink ? t('取消') : auth.bonnieApiEnabled ? t('关联 Bonnie 账号') : t('Bonnie 登录未配置') }}
          </button>
        </div>
      </section>

      <section class="settings-card">
        <h3>{{ t('存储空间') }}</h3>
        <p>{{ storageLine }}</p>
        <p>{{ projectLine }}</p>
        <small>{{ t('素材与项目按账号保存。单个上传文件上限 16 MB。') }}</small>
      </section>

      <section class="settings-card">
        <h3>{{ t('AI 创作服务') }}</h3>
        <p>{{ aiLine }}</p>
        <small>{{ t('批量生成逐项计数；额度按 UTC 日更新，服务商费用以账单为准。') }}</small>
        <p>{{ textLine }}</p>
        <p>{{ imageLine }}</p>
        <p>{{ videoLine }}</p>
        <small>{{ t('服务未开通时会明确提示，不会将演示结果标记为 AI 生成。') }}</small>
      </section>

      <section class="settings-card">
        <h3>{{ t('视频合成') }}</h3>
        <p>
          {{ t('支持镜头起点裁剪、上传旁白与循环配乐、响度调整、720p/1080p/2K/4K MP4，以及独立 SRT 或写入画面的字幕。') }}
        </p>
        <p>{{ t('任务在服务器排队执行，关闭页面后可重新登录查看结果。') }}</p>
      </section>
      <section class="settings-card">
        <h3>{{ t('协议') }}</h3>
        <div class="actions">
          <RouterLink :to="{ name: 'legal', params: { slug: 'user-agreement' } }" class="btn">{{ t('用户协议') }}</RouterLink>
          <RouterLink :to="{ name: 'legal', params: { slug: 'privacy-agreement' } }" class="btn">{{ t('隐私协议') }}</RouterLink>
        </div>
      </section>
    </div>
  </main>
</template>
