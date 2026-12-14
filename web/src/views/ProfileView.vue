<script setup lang="ts">
/**
 * 个人中心：改头像 / 昵称 / 简介，看自己的数据。
 *
 * 和「账号与设置」的分工：
 *   这里是「我是谁」（对外展示的形象 + 数据），设置页是「系统怎么跑」（模型、密钥、密码）。
 *   密码修改留在设置页，不在这里再放一份 —— 两个入口维护两套校验最容易飘。
 *
 * 数据来源 GET /profile：自己看自己，「作品」把已撤下的也计进去（和广场口径不同，
 * 后者只算公开的），否则用户会以为作品丢了。
 */
import { computed, onMounted, ref } from 'vue'
import { toast } from '@/composables/toast'
import { useAuthStore } from '@/stores/auth'
import { uploadMedia } from '@/api/workspace'
import { getProfile, updateProfile, type ProfileStats, type ProfileUser } from '@/api/profile'
import { mediaUrl } from '@/utils/media'
import { t as tr } from '@/i18n'

const auth = useAuthStore()

const user = ref<ProfileUser | null>(null)
const stats = ref<ProfileStats>({ works: 0, likes: 0, followers: 0, following: 0 })
const loading = ref(true)
const saving = ref(false)
const uploading = ref(false)

const form = ref({ displayName: '', bio: '', avatar: '' })

const initials = computed(() => (form.value.displayName || user.value?.displayName || '?').slice(0, 1))
const avatarSrc = computed(() => (form.value.avatar ? mediaUrl(form.value.avatar) : ''))
const joined = computed(() => {
  const iso = user.value?.createdAt
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
})

/** 有改动才点亮保存按钮：三个字段任一变化 */
const dirty = computed(() => {
  const u = user.value
  if (!u) return false
  return (
    form.value.displayName.trim() !== u.displayName ||
    form.value.bio.trim() !== u.bio ||
    form.value.avatar !== u.avatar
  )
})

async function load() {
  loading.value = true
  try {
    const data = await getProfile()
    user.value = data.user
    stats.value = data.stats
    form.value = { displayName: data.user.displayName, bio: data.user.bio, avatar: data.user.avatar }
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('加载个人资料失败'), true)
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!form.value.displayName.trim()) {
    toast(tr('昵称不能为空'), true)
    return
  }
  saving.value = true
  try {
    const updated = await updateProfile({
      displayName: form.value.displayName.trim(),
      bio: form.value.bio.trim(),
      avatar: form.value.avatar,
    })
    if (user.value) user.value = { ...user.value, ...updated }
    form.value = { displayName: updated.displayName, bio: updated.bio, avatar: updated.avatar }
    // 导航栏的昵称/头像读的是 auth store，保存后必须重新拉一次会话
    await auth.loadSession()
    toast(tr('资料已保存'))
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('保存失败'), true)
  } finally {
    saving.value = false
  }
}

const fileEl = ref<HTMLInputElement | null>(null)

function pickAvatar() {
  if (uploading.value) return
  fileEl.value?.click()
}

async function onAvatarFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (!file.type.startsWith('image/')) {
    toast(tr('头像需要是图片文件'), true)
    return
  }
  if (file.size > 4 * 1024 * 1024) {
    toast(tr('头像请控制在 4MB 以内'), true)
    return
  }
  uploading.value = true
  try {
    const { url } = await uploadMedia('image', file)
    form.value.avatar = url
    toast(tr('头像已上传，记得点保存'))
  } catch (err) {
    toast(err instanceof Error ? err.message : tr('上传失败'), true)
  } finally {
    uploading.value = false
  }
}

function clearAvatar() {
  form.value.avatar = ''
}

onMounted(() => void load())
</script>

<template>
  <main class="page me-page">
    <header class="me-hero">
      <button
        type="button"
        class="me-avatar"
        :class="{ busy: uploading }"
        :aria-label="tr('更换头像')"
        :disabled="uploading"
        @click="pickAvatar"
      >
        <img v-if="avatarSrc" :src="avatarSrc" :alt="form.displayName" />
        <span v-else class="me-avatar-char">{{ initials }}</span>
        <span class="me-avatar-mask">{{ uploading ? tr('上传中…') : tr('更换头像') }}</span>
      </button>
      <input ref="fileEl" type="file" accept="image/*" hidden @change="onAvatarFile" />

      <div class="me-hero-copy">
        <p class="me-kicker">{{ tr('MY PROFILE') }}</p>
        <h1>{{ form.displayName || tr('未命名创作者') }}</h1>
        <p class="me-handle">
          @{{ user?.username || '—' }}
          <span v-if="joined"> · {{ tr('加入于') }} {{ joined }}</span>
        </p>
        <p class="me-bio">{{ form.bio || tr('还没有简介。写一句，让别人在广场认识你。') }}</p>
      </div>

      <dl class="me-stats">
        <div>
          <dt>{{ tr('作品') }}</dt>
          <dd>{{ stats.works }}</dd>
        </div>
        <div>
          <dt>{{ tr('获赞') }}</dt>
          <dd>{{ stats.likes }}</dd>
        </div>
        <div>
          <dt>{{ tr('关注') }}</dt>
          <dd>{{ stats.following }}</dd>
        </div>
        <div>
          <dt>{{ tr('粉丝') }}</dt>
          <dd>{{ stats.followers }}</dd>
        </div>
      </dl>
    </header>

    <section class="me-card">
      <div class="me-card-head">
        <h2>{{ tr('编辑资料') }}</h2>
        <small>{{ tr('昵称与头像会显示在广场的作品卡片上') }}</small>
      </div>

      <div class="me-form">
        <label class="me-field">
          <span>{{ tr('昵称') }}</span>
          <input v-model="form.displayName" maxlength="40" :placeholder="tr('展示给别人的名字')" />
        </label>

        <label class="me-field">
          <span>{{ tr('个人简介') }}<em>{{ form.bio.length }}/200</em></span>
          <textarea
            v-model="form.bio"
            rows="3"
            maxlength="200"
            :placeholder="tr('一句话介绍你自己，比如擅长的题材或风格')"
          />
        </label>

        <div class="me-field me-avatar-row">
          <span>{{ tr('头像') }}</span>
          <div class="me-avatar-actions">
            <button class="btn small" type="button" :disabled="uploading" @click="pickAvatar">
              {{ uploading ? tr('上传中…') : tr('上传图片') }}
            </button>
            <button v-if="form.avatar" class="btn small ghost" type="button" @click="clearAvatar">
              {{ tr('恢复默认') }}
            </button>
            <small>{{ tr('建议 1:1 正方形，4MB 以内；不上传则用昵称首字') }}</small>
          </div>
        </div>

        <div class="me-actions">
          <button class="btn primary" type="button" :disabled="saving || !dirty" @click="save">
            {{ saving ? tr('保存中…') : tr('保存资料') }}
          </button>
          <button v-if="dirty" class="btn ghost" type="button" :disabled="saving" @click="load">
            {{ tr('放弃修改') }}
          </button>
        </div>
      </div>
    </section>

    <section class="me-card">
      <div class="me-card-head">
        <h2>{{ tr('账号与安全') }}</h2>
        <small>{{ tr('本地账号为主，Bonnie 用于身份关联与积分同步') }}</small>
      </div>

      <dl class="me-facts">
        <div>
          <dt>{{ tr('本地账号') }}</dt>
          <dd>{{ user?.username || '—' }}</dd>
        </div>
        <div>
          <dt>{{ tr('手机号') }}</dt>
          <dd>
            <span v-if="user?.phoneBound">{{ user?.phone }}</span>
            <span v-else class="me-unbound">{{ tr('未绑定') }}</span>
          </dd>
        </div>
        <div>
          <dt>{{ tr('Bonnie 关联') }}</dt>
          <dd>
            <span v-if="auth.user?.bonnieBound">{{ tr('已关联') }}</span>
            <span v-else class="me-unbound">{{ tr('未关联') }}</span>
          </dd>
        </div>
        <div>
          <dt>{{ tr('账号类型') }}</dt>
          <dd>{{ auth.user?.isGuest ? tr('公共体验账号') : auth.user?.isAdmin ? tr('管理员') : tr('普通用户') }}</dd>
        </div>
      </dl>

      <div class="me-actions">
        <router-link class="btn small" to="/settings">{{ tr('前往账号与设置') }}</router-link>
        <router-link class="btn small" to="/gallery">{{ tr('去广场看看') }}</router-link>
      </div>
    </section>
  </main>
</template>
