<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import http from '@/api/http'
import { t } from '@/i18n'
import { useAuthStore, type SmsChallengeAnswer } from '@/stores/auth'
import SmsSlider from './SmsSlider.vue'

const props = defineProps<{ link?: boolean }>()
const emit = defineEmits<{ complete: []; legacyLink: [phone: string] }>()
const auth = useAuthStore()
const mode = ref<'sms' | 'password'>('sms')
const phone = ref('')
const code = ref('')
const password = ref('')
const message = ref('')
const busy = ref(false)
const cooldown = ref(0)
const verifying = ref(false)
const sliderError = ref('')
const validPhone = computed(() => /^1[3-9]\d{9}$/.test(phone.value.trim()))
const validCode = computed(() => /^\d{6}$/.test(code.value.trim()))
let countdown: number | undefined
let operationId: string | undefined

watch([phone, code], () => { operationId = undefined })

onBeforeUnmount(() => window.clearInterval(countdown))

function choose(next: typeof mode.value) {
  if (busy.value) return
  mode.value = next
  message.value = ''
  password.value = ''
}

function openSlider() {
  if (busy.value || cooldown.value > 0 || !validPhone.value) return
  sliderError.value = ''
  verifying.value = true
}

async function sendCode(answer: SmsChallengeAnswer) {
  sliderError.value = ''
  if (!validPhone.value || busy.value || cooldown.value > 0) {
    verifying.value = false
    return
  }
  busy.value = true
  message.value = ''
  try {
    const result = await auth.sendBonniePhoneCode(phone.value.trim(), answer)
    code.value = ''
    operationId = undefined
    cooldown.value = result.retryAfter
    if (result.legacyLinkRequired) emit('legacyLink', phone.value.trim())
    verifying.value = false
    window.clearInterval(countdown)
    countdown = window.setInterval(() => {
      cooldown.value--
      if (cooldown.value <= 0) window.clearInterval(countdown)
    }, 1000)
  } catch (error) {
    const text = error instanceof Error ? error.message : t('验证码发送失败')
    message.value = text
    sliderError.value = text
  } finally {
    busy.value = false
  }
}

async function submit() {
  if (!validPhone.value || busy.value || (mode.value === 'sms' ? !validCode.value : !password.value)) return
  busy.value = true
  message.value = ''
  try {
    const payload = mode.value === 'sms'
      ? { phone: phone.value.trim(), code: code.value.trim(), operationId: operationId ??= globalThis.crypto?.randomUUID?.() }
      : { phone: phone.value.trim(), password: password.value }
    if (props.link) {
      await http.post('/auth/bonnie/link/phone', payload)
      await auth.loadSession()
    } else {
      await auth.loginWithBonnie(payload)
    }
    emit('complete')
  } catch (error) {
    message.value = error instanceof Error ? error.message : t('登录失败')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <nav class="auth-tabs" :aria-label="t('登录方式')">
    <button type="button" :class="{ on: mode === 'sms' }" @click="choose('sms')">{{ t('验证码') }}</button>
    <button type="button" :class="{ on: mode === 'password' }" @click="choose('password')">{{ t('Bonnie 密码') }}</button>
  </nav>

  <form class="auth-form" @submit.prevent="submit">
    <label class="auth-field">
      <span>{{ t('手机号') }}</span>
      <input v-model="phone" type="tel" inputmode="numeric" autocomplete="tel" maxlength="11" :disabled="busy" required />
    </label>
    <label v-if="mode === 'password'" class="auth-field">
      <span>{{ t('密码') }}</span>
      <input v-model="password" type="password" autocomplete="current-password" maxlength="128" :disabled="busy" required />
    </label>
    <label v-else class="auth-field">
      <span>{{ t('验证码') }}</span>
      <div class="auth-code-row">
        <input v-model="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" :disabled="busy" required />
        <button type="button" class="auth-code-btn" :disabled="busy || cooldown > 0 || !validPhone || verifying" @click="openSlider">
          {{ cooldown > 0 ? t('{0} 秒后重发', cooldown) : t('获取验证码') }}
        </button>
      </div>
    </label>
    <button class="auth-submit" type="submit" :disabled="busy || !validPhone || (mode === 'sms' ? !validCode : !password)">
      {{ busy ? t('处理中…') : link ? t('关联 Bonnie 账号') : t('登录') }}
    </button>
  </form>
  <SmsSlider
    v-if="verifying"
    :phone="phone.trim()"
    flow="bonnie"
    :busy="busy"
    :error="sliderError"
    @close="verifying = false"
    @verify="sendCode"
  />
  <p v-if="message" class="auth-sub" role="alert">{{ message }}</p>
</template>
