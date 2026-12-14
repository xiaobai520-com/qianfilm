<!-- 登录页面：千影账号登录（只有管理员能进后台） -->
<template>
  <div class="flex w-full h-screen">
    <LoginLeftView />

    <div class="relative flex-1">
      <AuthTopBar />

      <div class="auth-right-wrap">
        <div class="form">
          <h3 class="title">{{ $t('login.title') }}</h3>
          <p class="sub-title">{{ $t('login.subTitle') }}</p>
          <ElForm
            ref="formRef"
            :model="formData"
            :rules="rules"
            :key="formKey"
            @keyup.enter="handleSubmit"
            style="margin-top: 25px"
          >
            <ElFormItem prop="username">
              <ElInput
                class="custom-height"
                :placeholder="$t('login.placeholder.username')"
                v-model.trim="formData.username"
                autocomplete="username"
              />
            </ElFormItem>
            <ElFormItem prop="password">
              <ElInput
                class="custom-height"
                :placeholder="$t('login.placeholder.password')"
                v-model.trim="formData.password"
                type="password"
                autocomplete="current-password"
                show-password
              />
            </ElFormItem>

            <div class="flex-cb mt-2 text-sm">
              <ElCheckbox v-model="formData.rememberPassword">{{
                $t('login.rememberPwd')
              }}</ElCheckbox>
            </div>

            <div style="margin-top: 30px">
              <ElButton
                class="w-full custom-height"
                type="primary"
                @click="handleSubmit"
                :loading="loading"
                v-ripple
              >
                {{ $t('login.btnText') }}
              </ElButton>
            </div>

            <p class="mt-5 text-xs text-gray-500">
              {{ $t('login.adminOnlyTip') }}
            </p>
          </ElForm>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
  import { useUserStore } from '@/store/modules/user'
  import { useI18n } from 'vue-i18n'
  import { qf, type QfUser } from '@/api/qianfilm'
  import { setCsrfToken } from '@/api/http'
  import { ElNotification, type FormInstance, type FormRules } from 'element-plus'

  defineOptions({ name: 'Login' })

  const { t, locale } = useI18n()
  const formKey = ref(0)

  // 监听语言切换，重置表单
  watch(locale, () => {
    formKey.value++
  })

  const userStore = useUserStore()
  const router = useRouter()
  const route = useRoute()
  const formRef = ref<FormInstance>()
  const loading = ref(false)

  const formData = reactive({
    username: '',
    password: '',
    rememberPassword: true
  })

  // 记住账号（只记账号，不记密码）
  const REMEMBER_KEY = 'qianfilm-admin-account'
  onMounted(() => {
    const saved = localStorage.getItem(REMEMBER_KEY)
    if (saved) formData.username = saved
  })

  const rules = computed<FormRules>(() => ({
    username: [{ required: true, message: t('login.placeholder.username'), trigger: 'blur' }],
    password: [{ required: true, message: t('login.placeholder.password'), trigger: 'blur' }]
  }))

  /** 把后端 user 映射成模板 user store 需要的结构 */
  function applyUser(user: QfUser) {
    userStore.setUserInfo({
      userId: Number(user.id) || 0,
      userName: user.username,
      displayName: user.displayName,
      roles: user.isAdmin ? ['R_SUPER'] : ['R_USER'],
      buttons: [],
      email: '',
      avatar: '',
      isAdmin: user.isAdmin
    } as any)
    userStore.setLoginStatus(true)
  }

  async function handleSubmit() {
    if (!formRef.value || loading.value) return
    const valid = await formRef.value.validate().catch(() => false)
    if (!valid) return

    loading.value = true
    try {
      const { data } = await qf.login(formData.username, formData.password)
      if (!data.user) throw new Error('登录失败，请稍后重试')
      if (!data.user.isAdmin) {
        // 普通账号能登录创作端，但不能进运营后台：立刻把会话退掉，避免留着一个无权限会话
        await qf.logout().catch(() => undefined)
        ElMessage.error(t('login.notAdmin'))
        return
      }

      setCsrfToken(data.csrf || '')
      applyUser(data.user)
      if (formData.rememberPassword) {
        localStorage.setItem(REMEMBER_KEY, formData.username)
      } else {
        localStorage.removeItem(REMEMBER_KEY)
      }

      ElNotification({
        title: t('login.success.title'),
        type: 'success',
        duration: 2000,
        message: `${t('login.success.message')}，${data.user.displayName || data.user.username}`
      })

      const redirect = route.query.redirect as string
      router.push(redirect || '/admin/overview')
    } catch (error: any) {
      ElMessage.error(error?.message || t('login.failed'))
    } finally {
      loading.value = false
    }
  }
</script>

<style scoped>
  @import './style.css';
</style>
