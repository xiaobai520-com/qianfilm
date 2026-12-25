<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore, type SmsChallengeAnswer } from '@/stores/auth'
import { toast } from '@/composables/toast'
import LanguagePicker from '@/components/LanguagePicker.vue'
import BonnieLoginForm from '@/components/BonnieLoginForm.vue'
import IcpFooter from '@/components/IcpFooter.vue'
import SmsSlider from '@/components/SmsSlider.vue'
import { assetUrl } from '@/assets'
import { t } from '@/i18n'

const auth = useAuthStore()
const router = useRouter()
const route = useRoute()

const registering = ref(false)
const form = reactive({ phone: '', code: '', password: '', displayName: '' })
const submitting = ref(false)
const sending = ref(false)
const countdown = ref(0)
const smsFlow = ref<'register' | 'legacy'>()
const smsSliderError = ref('')
let timer: number | undefined
let registrationOperationId: string | undefined

const legacy = reactive({ visible: false, phone: '', code: '', busy: false, sending: false, cooldown: 0, error: '' })
let legacyTimer: number | undefined
let legacyOperationId: string | undefined

const phoneValid = computed(() => /^1[3-9]\d{9}$/.test(form.phone.trim()))
const codeValid = computed(() => /^\d{6}$/.test(form.code.trim()))
const registrationReady = computed(() =>
  Boolean(phoneValid.value && codeValid.value && (auth.bonnieApiEnabled || form.password.length >= 10)),
)

function redirectTarget() {
  const r = route.query.redirect
  return typeof r === 'string' && r.startsWith('/') && !r.startsWith('//') && !/[\\\r\n\t]/.test(r) ? r : '/home'
}

function startCountdown(seconds: number) {
  countdown.value = Math.max(0, seconds)
  window.clearInterval(timer)
  if (countdown.value <= 0) return
  timer = window.setInterval(() => {
    countdown.value -= 1
    if (countdown.value <= 0) window.clearInterval(timer)
  }, 1000)
}

onBeforeUnmount(() => {
  window.clearInterval(timer)
  window.clearInterval(legacyTimer)
})

function startRegistration() {
  if (!auth.registrationEnabled || submitting.value || sending.value) return
  registering.value = true
  form.code = ''
  form.password = ''
  registrationOperationId = undefined
}

function cancelRegistration() {
  if (submitting.value || sending.value) return
  registering.value = false
  form.code = ''
  form.password = ''
  form.displayName = ''
}

function openSmsChallenge(flow: 'register' | 'legacy') {
  smsSliderError.value = ''
  smsFlow.value = flow
}

async function sendRegistrationCode(answer: SmsChallengeAnswer) {
  smsSliderError.value = ''
  if (!phoneValid.value || sending.value || countdown.value > 0) {
    smsFlow.value = undefined
    return
  }
  sending.value = true
  try {
    const result = await auth.sendPhoneCode(form.phone.trim(), 'register', answer)
    form.code = ''
    registrationOperationId = undefined
    smsFlow.value = undefined
    startCountdown(result.retryAfter || 60)
    toast(t('验证码已发送，5 分钟内有效'))
  } catch (err) {
    const text = err instanceof Error ? err.message : t('验证码发送失败')
    smsSliderError.value = text
    toast(text, true)
  } finally {
    sending.value = false
  }
}

async function submitRegistration() {
  if (!registrationReady.value || submitting.value) return
  submitting.value = true
  try {
    registrationOperationId ??= globalThis.crypto?.randomUUID?.()
    const inviteCode = typeof route.query.inviteCode === 'string' ? route.query.inviteCode : undefined
    await auth.registerWithPhone(
      form.phone.trim(),
      form.code.trim(),
      auth.bonnieApiEnabled ? '' : form.password,
      form.displayName.trim() || undefined,
      inviteCode,
      registrationOperationId,
    )
    await router.replace(redirectTarget())
  } catch (err) {
    toast(err instanceof Error ? err.message : t('注册失败'), true)
    registrationOperationId = undefined
  } finally {
    submitting.value = false
  }
}

function openLegacyLink(phone: string) {
  legacy.phone = phone
  legacy.code = ''
  legacy.error = ''
  legacy.cooldown = 60
  legacyOperationId = undefined
  legacy.visible = true
  smsSliderError.value = ''
  window.clearInterval(legacyTimer)
  legacyTimer = window.setInterval(() => {
    legacy.cooldown -= 1
    if (legacy.cooldown <= 0) window.clearInterval(legacyTimer)
  }, 1000)
}

async function sendLegacyCode(answer: SmsChallengeAnswer) {
  smsSliderError.value = ''
  if (!legacy.phone || legacy.sending || legacy.cooldown > 0) {
    smsFlow.value = undefined
    return
  }
  legacy.sending = true
  legacy.error = ''
  try {
    const result = await auth.sendBonniePhoneCode(legacy.phone, answer)
    legacy.code = ''
    legacy.cooldown = result.retryAfter
    smsFlow.value = undefined
    window.clearInterval(legacyTimer)
    legacyTimer = window.setInterval(() => {
      legacy.cooldown -= 1
      if (legacy.cooldown <= 0) window.clearInterval(legacyTimer)
    }, 1000)
  } catch (err) {
    const text = err instanceof Error ? err.message : t('验证码发送失败')
    legacy.error = text
    smsSliderError.value = text
  } finally {
    legacy.sending = false
  }
}

async function submitLegacy() {
  if (!/^\d{6}$/.test(legacy.code.trim()) || legacy.busy) return
  legacy.busy = true
  legacy.error = ''
  try {
    legacyOperationId ??= globalThis.crypto?.randomUUID?.()
    await auth.loginWithBonnie({
      phone: legacy.phone,
      code: legacy.code.trim(),
      operationId: legacyOperationId,
    })
    legacy.visible = false
    await router.replace(redirectTarget())
  } catch (err) {
    legacy.error = err instanceof Error ? err.message : t('关联 Bonnie 账号失败')
  } finally {
    legacy.busy = false
  }
}

async function enterGuest() {
  if (submitting.value || !auth.guestEnabled) return
  submitting.value = true
  try {
    await auth.guest()
    await router.replace(redirectTarget())
  } catch (err) {
    toast(err instanceof Error ? err.message : t('进入体验空间失败'), true)
  } finally {
    submitting.value = false
  }
}

const highlights = [
  { k: '01', title: '剧本拆成分镜', desc: '粘贴一篇故事或一段梗概，自动拆出镜头、对白与运镜，可直接改。' },
  { k: '02', title: '角色一张脸到底', desc: '参考图锁住人物长相与造型，跨集跨镜头不换脸。' },
  { k: '03', title: '一集一句话出片', desc: '出图、配音、合成一气呵成，字幕直接烧进画面并附 SRT。' },
]
</script>

<template>
  <main class="auth-shell">
    <section class="auth-hero" :style="{ backgroundImage: `url(${assetUrl('login-hero.webp')})` }">
      <div class="auth-hero-veil" aria-hidden="true"></div>
      <header class="auth-hero-top">
        <div class="auth-brand">
          <img :src="assetUrl('customer-wordmark.png')" alt="" />
        </div>
      </header>
      <div class="auth-hero-body">
        <p class="auth-eyebrow">{{ t('短剧 AI 制作台') }}</p>
        <h1>{{ t('把一句话') }}<br /><em>{{ t('做成一部剧') }}</em></h1>
        <p class="auth-lede">{{ t('从剧本、分镜到配音成片，千影把短剧的整条产线搬进浏览器。') }}</p>
        <ul class="auth-points">
          <li v-for="p in highlights" :key="p.k">
            <span class="auth-point-k">{{ p.k }}</span>
            <div><strong>{{ t(p.title) }}</strong><p>{{ t(p.desc) }}</p></div>
          </li>
        </ul>
      </div>
      <footer class="auth-hero-foot">
        <span>{{ t('剧本') }}</span><i aria-hidden="true"></i><span>{{ t('分镜') }}</span><i aria-hidden="true"></i>
        <span>{{ t('角色一致性') }}</span><i aria-hidden="true"></i><span>{{ t('配音') }}</span><i aria-hidden="true"></i>
        <span>{{ t('成片导出') }}</span>
      </footer>
    </section>

    <section class="auth-panel">
      <div class="auth-panel-top">
        <div class="auth-brand auth-brand-compact">
          <img :src="assetUrl('customer-wordmark.png')" alt="" />
          <strong><span class="auth-brand-en">QianFilm</span><span class="auth-brand-cn">{{ t('千影') }}</span></strong>
        </div>
        <LanguagePicker />
      </div>

      <div class="auth-box">
        <p v-if="auth.lastError" class="auth-sub" role="alert">{{ auth.lastError }}</p>

        <template v-if="registering">
          <h2>{{ t('创建千影账号') }}</h2>
          <p class="auth-sub">{{ t(auth.bonnieApiEnabled ? '注册时自动创建或关联 Bonnie 账号。' : '使用自己的千影账号保存项目、资产和积分。') }}</p>
          <form class="auth-form" @submit.prevent="submitRegistration">
            <label class="auth-field">
              <span>{{ t('手机号') }}</span>
              <input v-model="form.phone" name="phone" type="tel" inputmode="numeric" autocomplete="tel" maxlength="11" :disabled="submitting || sending" required />
            </label>
            <label class="auth-field">
              <span>{{ t('验证码') }}</span>
              <div class="auth-code-row">
                <input v-model="form.code" name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" :disabled="submitting" required />
                <button class="auth-code-btn" type="button" :disabled="submitting || sending || countdown > 0 || !phoneValid" @click="openSmsChallenge('register')">
                  {{ countdown > 0 ? t('{0} 秒后重发', countdown) : sending ? t('发送中…') : t('获取验证码') }}
                </button>
              </div>
            </label>
            <label v-if="!auth.bonnieApiEnabled" class="auth-field">
              <span>{{ t('设置密码') }}<em>{{ t('至少 10 位') }}</em></span>
              <input v-model="form.password" name="phone-password" type="password" autocomplete="new-password" maxlength="128" :disabled="submitting" required />
            </label>
            <label class="auth-field">
              <span>{{ t('昵称') }}</span>
              <input v-model="form.displayName" name="phone-displayName" autocomplete="name" maxlength="64" :disabled="submitting" />
            </label>
            <button class="auth-submit" type="submit" :disabled="!registrationReady || submitting">
              {{ submitting ? t('处理中…') : t('注册并登录') }}
            </button>
          </form>
          <div class="auth-switch">
            <button type="button" :disabled="submitting || sending" @click="cancelRegistration">{{ t('返回登录') }}</button>
          </div>
        </template>

        <template v-else>
          <h2>{{ t('使用 Bonnie 账号登录') }}</h2>
          <p class="auth-sub">{{ t('使用 Bonnie 手机号或密码登录，首次登录会自动关联千影账号。') }}</p>
          <BonnieLoginForm @complete="router.replace(redirectTarget())" @legacy-link="openLegacyLink" />
          <div v-if="auth.registrationEnabled" class="auth-switch">
            <button type="button" @click="startRegistration">{{ t('注册账号') }}</button>
          </div>
          <div v-if="auth.guestEnabled" class="auth-or"><span>{{ t('或') }}</span></div>
          <button v-if="auth.guestEnabled" class="auth-guest" type="button" :disabled="submitting" @click="enterGuest">
            {{ submitting ? t('处理中…') : t('游客体验') }}
          </button>
        </template>

        <p class="auth-legal">
          {{ t('登录或注册即表示同意') }}
          <RouterLink :to="{ name: 'legal', params: { slug: 'user-agreement' } }" target="_blank" rel="noopener">{{ t('《用户协议》') }}</RouterLink>
          {{ t('和') }}
          <RouterLink :to="{ name: 'legal', params: { slug: 'privacy-agreement' } }" target="_blank" rel="noopener">{{ t('《隐私协议》') }}</RouterLink>
        </p>
      </div>
    </section>

    <IcpFooter class="auth-icp-footer" />

    <!-- 旧账号首次登录：检测到未关联时直接弹窗，输入手机号和验证码关联 -->
    <div v-if="legacy.visible" class="bonnie-link-mask" role="dialog" aria-modal="true" :aria-label="t('关联 Bonnie 账号')">
      <div class="bonnie-link-dialog">
        <h2>{{ t('关联 Bonnie 账号') }}</h2>
        <p class="auth-sub">{{ t('检测到该手机号下有尚未关联 Bonnie 的千影旧账号，验证后会自动关联并登录原账号。') }}</p>
        <form class="auth-form" @submit.prevent="submitLegacy">
          <label class="auth-field">
            <span>{{ t('手机号') }}</span>
            <input v-model="legacy.phone" type="tel" disabled />
          </label>
          <label class="auth-field">
            <span>{{ t('验证码') }}</span>
            <div class="auth-code-row">
              <input v-model="legacy.code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" :disabled="legacy.busy" />
              <button class="auth-code-btn" type="button" :disabled="legacy.busy || legacy.sending || legacy.cooldown > 0" @click="openSmsChallenge('legacy')">
                {{ legacy.cooldown > 0 ? t('{0} 秒后重发', legacy.cooldown) : legacy.sending ? t('发送中…') : t('获取验证码') }}
              </button>
            </div>
          </label>
          <button class="auth-submit" type="submit" :disabled="legacy.busy || !/^\d{6}$/.test(legacy.code.trim())">
            {{ legacy.busy ? t('处理中…') : t('验证并登录') }}
          </button>
        </form>
        <p v-if="legacy.error" class="auth-sub" role="alert">{{ legacy.error }}</p>
        <div class="auth-switch">
          <button type="button" :disabled="legacy.busy" @click="legacy.visible = false">{{ t('取消') }}</button>
        </div>
      </div>
    </div>
    <SmsSlider
      v-if="smsFlow === 'register'"
      :phone="form.phone.trim()"
      flow="phone"
      :busy="sending"
      :error="smsSliderError"
      @close="smsFlow = undefined"
      @verify="sendRegistrationCode"
    />
    <SmsSlider
      v-else-if="smsFlow === 'legacy'"
      :phone="legacy.phone"
      flow="bonnie"
      :busy="legacy.sending"
      :error="smsSliderError"
      @close="smsFlow = undefined"
      @verify="sendLegacyCode"
    />
  </main>
</template>

<style scoped>
.auth-shell { grid-template-rows: 1fr auto; }
.auth-icp-footer { grid-column: 1 / -1; }

.bonnie-link-mask {
  position: fixed;
  inset: 0;
  z-index: 1000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: rgba(8, 10, 14, 0.62);
  backdrop-filter: blur(6px);
}

.bonnie-link-dialog {
  width: min(420px, 100%);
  padding: 28px;
  border: 1px solid rgba(255, 255, 255, 0.1);
  border-radius: 16px;
  background: #191c22;
  box-shadow: 0 24px 80px rgba(0, 0, 0, 0.45);
}

.bonnie-link-dialog h2 {
  margin: 0 0 8px;
  color: #f2f4f6;
  font-size: 20px;
}

.bonnie-link-dialog .auth-sub {
  color: #9aa3ad;
}
</style>
