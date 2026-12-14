<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { t } from '@/i18n'
import { toast } from '@/composables/toast'
import {
  OFFICIAL_PROMPT_PRESETS,
  readCustomPromptPresets,
  readRecentPromptIds,
  rememberRecentPrompt,
  writeCustomPromptPresets,
  type PromptPreset,
} from './promptLibraryPresets'

/**
 * 画布提示词库弹窗。
 *
 * 交互对齐参考工作台：
 *   - 顶部三个页签：官方 / 我的 / 最近使用
 *   - 搜索 + 网格/列表切换
 *   - 卡片悬停显示「查看」和「填入提示词」
 * 点击「填入提示词」后由 PromptPanel 把文字追加到当前节点。
 */

const props = defineProps<{
  open: boolean
  /** 当前节点的提示词，用来一键存进「我的提示词库」 */
  currentPrompt?: string
  /** 弹窗标题，默认「提示词库」 */
  title?: string
}>()

const emit = defineEmits<{
  close: []
  select: [preset: PromptPreset]
}>()

type TabKey = 'official' | 'mine' | 'recent'

const tab = ref<TabKey>('official')
const query = ref('')
const view = ref<'grid' | 'list'>('grid')
const detail = ref<PromptPreset | null>(null)
const customPresets = ref<PromptPreset[]>([])
const recentIds = ref<string[]>([])

const allPresets = computed<PromptPreset[]>(() => [
  ...OFFICIAL_PROMPT_PRESETS,
  ...customPresets.value,
])

const recentPresets = computed<PromptPreset[]>(() =>
  recentIds.value
    .map((id) => allPresets.value.find((preset) => preset.id === id))
    .filter((preset): preset is PromptPreset => Boolean(preset)),
)

const sourcePresets = computed<PromptPreset[]>(() => {
  if (tab.value === 'mine') return customPresets.value
  if (tab.value === 'recent') return recentPresets.value
  return OFFICIAL_PROMPT_PRESETS
})

const filteredPresets = computed<PromptPreset[]>(() => {
  const keyword = query.value.trim().toLowerCase()
  if (!keyword) return sourcePresets.value
  return sourcePresets.value.filter(
    (preset) =>
      preset.title.toLowerCase().includes(keyword) ||
      preset.text.toLowerCase().includes(keyword),
  )
})

const tabCounts = computed(() => ({
  official: OFFICIAL_PROMPT_PRESETS.length,
  mine: customPresets.value.length,
  recent: recentPresets.value.length,
}))

const kindLabel = computed<Record<PromptPreset['kind'], string>>(() => ({
  general: t('通用'),
  image: t('图片'),
  video: t('视频'),
  audio: t('音频'),
  negative: t('负面'),
}))

function refreshStores() {
  customPresets.value = readCustomPromptPresets()
  recentIds.value = readRecentPromptIds()
}

watch(
  () => props.open,
  (open) => {
    if (!open) {
      detail.value = null
      return
    }
    refreshStores()
    query.value = ''
    detail.value = null
    void nextTick(() => {
      document.body.style.setProperty('overflow', 'hidden', 'important')
    })
  },
  { immediate: true },
)

watch(
  () => props.open,
  (open) => {
    if (!open) document.body.style.overflow = ''
  },
)

function close() {
  document.body.style.overflow = ''
  emit('close')
}

function choose(preset: PromptPreset) {
  rememberRecentPrompt(preset.id)
  recentIds.value = readRecentPromptIds()
  emit('select', preset)
  close()
}

function saveCurrentPrompt() {
  const text = String(props.currentPrompt || '').trim()
  if (!text) {
    toast(t('当前提示词为空，先写一点内容再保存'), true)
    return
  }
  const title = text.replace(/\s+/g, ' ').slice(0, 20) || t('我的提示词')
  const preset: PromptPreset = {
    id: `custom-${Date.now().toString(36)}`,
    title,
    text,
    kind: 'general',
    official: false,
    createdAt: Date.now(),
  }
  customPresets.value = [preset, ...customPresets.value]
  writeCustomPromptPresets(customPresets.value)
  tab.value = 'mine'
  query.value = ''
  toast(t('已保存到我的提示词库'))
}

function removeCustom(preset: PromptPreset) {
  if (preset.official) return
  customPresets.value = customPresets.value.filter((item) => item.id !== preset.id)
  writeCustomPromptPresets(customPresets.value)
  if (detail.value?.id === preset.id) detail.value = null
  toast(t('已从我的提示词库删除'))
}

async function copyPrompt(preset: PromptPreset) {
  try {
    await navigator.clipboard.writeText(preset.text)
    toast(t('提示词已复制'))
  } catch {
    toast(t('复制失败，请手动选择文本'), true)
  }
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    if (detail.value) detail.value = null
    else close()
  }
}

watch(
  () => props.open,
  (open) => {
    if (open) window.addEventListener('keydown', onKeydown)
    else window.removeEventListener('keydown', onKeydown)
  },
)

onBeforeUnmount(() => {
  document.body.style.overflow = ''
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="cnp-lib-mask" @click.self="close">
      <section class="cnp-lib-dialog cn-glass" role="dialog" :aria-label="title || t('提示词库')" @click.stop>
        <header class="cnp-lib-head">
          <nav class="cnp-lib-tabs" :aria-label="t('提示词库分类')">
            <button
              v-for="item in [
                { key: 'mine' as const, label: t('我的提示词库') },
                { key: 'official' as const, label: t('官方提示词库') },
                { key: 'recent' as const, label: t('最近使用') },
              ]"
              :key="item.key"
              type="button"
              class="cnp-lib-tab"
              :class="{ 'is-on': tab === item.key }"
              @click="tab = item.key"
            >
              {{ item.label }}
              <span>{{ tabCounts[item.key] }}</span>
            </button>
          </nav>
          <button type="button" class="cnp-lib-close" :aria-label="t('关闭')" @click="close">
            <svg viewBox="0 0 16 16" aria-hidden="true">
              <path d="M11.48 3.81a.5.5 0 1 1 .7.71L8.72 8l3.48 3.48a.5.5 0 1 1-.71.7L8 8.72 4.52 12.2a.5.5 0 1 1-.7-.71L7.28 8 3.81 4.52a.5.5 0 1 1 .71-.7L8 7.28z" fill="currentColor" />
            </svg>
          </button>
        </header>

        <div class="cnp-lib-search-row">
          <label class="cnp-lib-search">
            <svg viewBox="0 0 16 16" aria-hidden="true">
              <path d="M7.33 1.5a5.83 5.83 0 0 1 4.47 9.59l2.55 2.56a.5.5 0 1 1-.7.7l-2.56-2.55A5.83 5.83 0 1 1 7.33 1.5m0 1a4.83 4.83 0 1 0 0 9.67 4.83 4.83 0 0 0 0-9.67" fill="currentColor" fill-opacity=".6" />
            </svg>
            <input v-model="query" :aria-label="t('搜索提示词预设')" :placeholder="t('搜索提示词预设...')" type="text" />
          </label>
          <div class="cnp-lib-search-actions">
            <button
              type="button"
              class="cnp-lib-icon-btn"
              :title="view === 'grid' ? t('切换为列表') : t('切换为网格')"
              :aria-label="view === 'grid' ? t('切换为列表') : t('切换为网格')"
              @click="view = view === 'grid' ? 'list' : 'grid'"
            >
              <svg v-if="view === 'grid'" viewBox="0 0 16 16" aria-hidden="true">
                <path d="M2.5 2.5h4v4h-4zM9.5 2.5h4v4h-4zM2.5 9.5h4v4h-4zM9.5 9.5h4v4h-4z" fill="none" stroke="currentColor" stroke-width="1.2" />
              </svg>
              <svg v-else viewBox="0 0 16 16" aria-hidden="true">
                <path d="M3 4h10M3 8h10M3 12h10" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" />
              </svg>
            </button>
            <button
              v-if="tab === 'mine'"
              type="button"
              class="cnp-lib-save-current"
              :disabled="!String(currentPrompt || '').trim()"
              @click="saveCurrentPrompt"
            >
              {{ t('保存当前提示词') }}
            </button>
          </div>
        </div>

        <div class="cnp-lib-scroll">
          <div v-if="!filteredPresets.length" class="cnp-lib-empty">
            <strong>{{ query ? t('没有匹配的提示词') : tab === 'mine' ? t('还没有保存自己的提示词') : t('最近还没有使用记录') }}</strong>
            <span v-if="tab === 'mine'">{{ t('在节点里写好提示词后，点「保存当前提示词」就能存到这里。') }}</span>
            <span v-else-if="tab === 'recent'">{{ t('从官方或我的提示词库里点一条，就会出现在这里。') }}</span>
          </div>

          <div v-else class="cnp-lib-grid" :class="{ 'is-list': view === 'list' }">
            <article v-for="preset in filteredPresets" :key="preset.id" class="cnp-lib-card">
              <div class="cnp-lib-card-preview" @dblclick="choose(preset)">
                <p>{{ preset.text }}</p>
                <span class="cnp-lib-kind">{{ kindLabel[preset.kind] }}</span>
                <div class="cnp-lib-card-actions">
                  <button type="button" class="cnp-lib-eye" :aria-label="t('查看提示词：{0}', preset.title)" @click.stop="detail = preset">
                    <svg viewBox="0 0 18 18" aria-hidden="true">
                      <path d="M9 3c2.8 0 5.55 1.62 7.44 4.72a2.5 2.5 0 0 1 0 2.56C14.54 13.38 11.8 15 9 15s-5.55-1.62-7.44-4.72a2.5 2.5 0 0 1 0-2.56C3.46 4.62 6.2 3 9 3m0 1.13c-2.34 0-4.75 1.34-6.48 4.18-.25.42-.25.96 0 1.38 1.73 2.84 4.14 4.19 6.48 4.19s4.75-1.35 6.47-4.19c.26-.42.26-.96 0-1.38C13.75 5.47 11.34 4.13 9 4.12M10.88 9a1.88 1.88 0 1 0-3.76 0 1.88 1.88 0 0 0 3.76 0M12 9a3 3 0 1 1-6 0 3 3 0 0 1 6 0" fill="currentColor" />
                    </svg>
                  </button>
                  <button type="button" class="cnp-lib-fill" @click.stop="choose(preset)">
                    {{ t('填入提示词') }}
                  </button>
                </div>
              </div>
              <div class="cnp-lib-card-meta">
                <span :title="preset.title">{{ preset.title }}</span>
                <button
                  v-if="!preset.official"
                  type="button"
                  class="cnp-lib-del"
                  :aria-label="t('删除这条提示词')"
                  :title="t('删除这条提示词')"
                  @click.stop="removeCustom(preset)"
                >
                  ✕
                </button>
              </div>
            </article>
          </div>
        </div>
      </section>

      <!-- 查看完整提示词 -->
      <div v-if="detail" class="cnp-lib-detail-mask" @click.self="detail = null">
        <section class="cnp-lib-detail" role="dialog" :aria-label="detail.title">
          <header>
            <strong>{{ detail.title }}</strong>
            <button type="button" :aria-label="t('关闭')" @click="detail = null">✕</button>
          </header>
          <p>{{ detail.text }}</p>
          <footer>
            <button type="button" class="cnp-lib-detail-ghost" @click="copyPrompt(detail)">{{ t('复制') }}</button>
            <button type="button" class="cnp-lib-detail-primary" @click="choose(detail)">{{ t('填入提示词') }}</button>
          </footer>
        </section>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.cnp-lib-mask {
  position: fixed;
  inset: 0;
  z-index: 4000;
  display: grid;
  place-items: center;
  padding: 24px;
  background: rgb(0 0 0 / 0.58);
  backdrop-filter: blur(4px);
}

.cnp-lib-dialog {
  --cn-glass-radius: 24px;
  --cn-glass-fill: .93;
  display: flex;
  width: min(1020px, calc(100vw - 32px));
  height: min(780px, calc(100dvh - 48px));
  flex-direction: column;
  overflow: hidden;
}

.cnp-lib-head {
  display: flex;
  flex: none;
  align-items: center;
  gap: 16px;
  height: 56px;
  padding: 0 20px;
}

.cnp-lib-tabs {
  display: flex;
  align-items: center;
  gap: 20px;
  min-width: 0;
}

.cnp-lib-tab {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  padding: 0;
  border: 0;
  background: transparent;
  color: #8f95a2;
  font: inherit;
  font-size: 13px;
  font-weight: 500;
  line-height: 22px;
  cursor: pointer;
}

.cnp-lib-tab:hover {
  color: #cbd0da;
}

.cnp-lib-tab.is-on {
  color: #f4f5f7;
  font-weight: 600;
}

.cnp-lib-tab span {
  color: #6f7581;
  font-size: 10px;
  font-weight: 400;
}

.cnp-lib-close {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  margin-left: auto;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: #8f95a2;
  cursor: pointer;
}

.cnp-lib-close:hover {
  background: #22252d;
  color: #e7e9ee;
}

.cnp-lib-close svg {
  width: 16px;
  height: 16px;
}

.cnp-lib-search-row {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 36px;
  padding: 0 16px;
}

.cnp-lib-search {
  display: flex;
  width: 240px;
  max-width: 100%;
  height: 32px;
  align-items: center;
  gap: 6px;
  padding: 0 8px;
  border-radius: 10px;
  background: #20232a;
}

.cnp-lib-search svg {
  flex: none;
  width: 16px;
  height: 16px;
  color: #8f95a2;
}

.cnp-lib-search input {
  min-width: 0;
  flex: 1;
  border: 0;
  outline: none;
  background: transparent;
  color: #e7e9ee;
  font: inherit;
  font-size: 13px;
  line-height: 20px;
}

.cnp-lib-search input::placeholder {
  color: #6f7581;
}

.cnp-lib-search-actions {
  display: flex;
  align-items: center;
  gap: 8px;
}

.cnp-lib-icon-btn {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: #8f95a2;
  cursor: pointer;
}

.cnp-lib-icon-btn:hover {
  background: #22252d;
  color: #e7e9ee;
}

.cnp-lib-icon-btn svg {
  width: 16px;
  height: 16px;
}

.cnp-lib-save-current {
  height: 30px;
  padding: 0 10px;
  border: 1px solid #353a45;
  border-radius: 8px;
  background: #20232a;
  color: #cfd4de;
  font: inherit;
  font-size: 11px;
  cursor: pointer;
}

.cnp-lib-save-current:hover:not(:disabled) {
  border-color: #4f8cff;
  color: #fff;
}

.cnp-lib-save-current:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.cnp-lib-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  padding: 14px 16px 22px;
  scrollbar-width: thin;
  scrollbar-color: #343943 transparent;
}

.cnp-lib-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, max(108px, 16.6667% - 10.5px)), 1fr));
  gap: 18px 12px;
}

.cnp-lib-grid.is-list {
  grid-template-columns: 1fr;
  gap: 10px;
}

.cnp-lib-card {
  display: flex;
  min-width: 0;
  flex-direction: column;
  gap: 7px;
}

.cnp-lib-card-preview {
  position: relative;
  width: 100%;
  aspect-ratio: 3 / 4;
  overflow: hidden;
  padding: 9px 13px;
  border-radius: 16px;
  background: #1e2128;
  box-shadow: inset 0 0 0 1px #2c3039;
  cursor: pointer;
}

.cnp-lib-card-preview:hover {
  background: #242830;
}

.cnp-lib-card-preview p {
  height: 100%;
  margin: 0;
  overflow: hidden;
  color: #aeb4c0;
  font-size: 11.5px;
  line-height: 1.6;
  white-space: pre-line;
  overflow-wrap: anywhere;
  mask-image: linear-gradient(180deg, #000 72%, transparent);
}

.cnp-lib-kind {
  position: absolute;
  top: 8px;
  left: 10px;
  padding: 1px 5px;
  border-radius: 4px;
  background: #15171cbb;
  color: #8f95a2;
  font-size: 9px;
  line-height: 1.5;
  backdrop-filter: blur(4px);
}

.cnp-lib-card-actions {
  position: absolute;
  inset: 0;
  z-index: 2;
  display: flex;
  align-items: flex-end;
  justify-content: center;
  padding: 10px;
  background: linear-gradient(180deg, transparent 45%, rgb(0 0 0 / 0.46) 100%);
  opacity: 0;
  pointer-events: none;
  transition: opacity 0.14s ease;
}

.cnp-lib-card-preview:hover .cnp-lib-card-actions,
.cnp-lib-card-preview:focus-within .cnp-lib-card-actions {
  opacity: 1;
  pointer-events: auto;
}

.cnp-lib-eye {
  position: absolute;
  top: 8px;
  right: 8px;
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: #444;
  color: #fff;
  cursor: pointer;
  backdrop-filter: blur(5px);
}

.cnp-lib-eye svg {
  width: 14px;
  height: 14px;
}

.cnp-lib-fill {
  display: flex;
  height: 28px;
  align-items: center;
  justify-content: center;
  padding: 0 10px;
  border: 0;
  border-radius: 8px;
  background: #e7e9ee;
  color: #17191e;
  font: inherit;
  font-size: 12px;
  line-height: 20px;
  white-space: nowrap;
  cursor: pointer;
}

.cnp-lib-fill:hover {
  background: #fff;
}

.cnp-lib-card-meta {
  display: flex;
  min-width: 0;
  align-items: center;
  gap: 4px;
}

.cnp-lib-card-meta > span {
  min-width: 0;
  flex: 1;
  overflow: hidden;
  color: #d5d8df;
  font-size: 12px;
  line-height: 18px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cnp-lib-del {
  flex: none;
  width: 18px;
  height: 18px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: #6f7581;
  font-size: 10px;
  cursor: pointer;
}

.cnp-lib-del:hover {
  color: #ff9b9b;
  background: #3a2225;
}

/* 列表视图 */
.cnp-lib-grid.is-list .cnp-lib-card {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid #2c3039;
  border-radius: 12px;
  background: #1b1e24;
}

.cnp-lib-grid.is-list .cnp-lib-card-preview {
  aspect-ratio: auto;
  min-height: 48px;
  padding: 0;
  border-radius: 0;
  background: transparent;
  box-shadow: none;
}

.cnp-lib-grid.is-list .cnp-lib-card-preview:hover {
  background: transparent;
}

.cnp-lib-grid.is-list .cnp-lib-card-preview p {
  display: -webkit-box;
  overflow: hidden;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  mask-image: none;
}

.cnp-lib-grid.is-list .cnp-lib-kind {
  display: none;
}

.cnp-lib-grid.is-list .cnp-lib-card-actions {
  position: static;
  display: flex;
  gap: 6px;
  padding: 0;
  background: none;
  opacity: 1;
  pointer-events: auto;
}

.cnp-lib-grid.is-list .cnp-lib-eye {
  position: static;
}

.cnp-lib-grid.is-list .cnp-lib-card-meta {
  grid-column: 1 / -1;
}

.cnp-lib-empty {
  display: flex;
  min-height: 280px;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  color: #7d8490;
  text-align: center;
}

.cnp-lib-empty strong {
  color: #b9bec9;
  font-size: 13px;
}

.cnp-lib-empty span {
  max-width: 360px;
  font-size: 11px;
  line-height: 1.6;
}

.cnp-lib-detail-mask {
  position: fixed;
  inset: 0;
  z-index: 4010;
  display: grid;
  place-items: center;
  padding: 24px;
  background: rgb(0 0 0 / 0.52);
}

.cnp-lib-detail {
  display: flex;
  width: min(620px, calc(100vw - 40px));
  max-height: min(640px, calc(100dvh - 60px));
  flex-direction: column;
  overflow: hidden;
  border: 1px solid #30343d;
  border-radius: 16px;
  background: #1a1d23;
  box-shadow: 0 24px 64px rgb(0 0 0 / 0.55);
}

.cnp-lib-detail header {
  display: flex;
  flex: none;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 16px;
  border-bottom: 1px solid #2a2e36;
}

.cnp-lib-detail header strong {
  font-size: 13px;
  font-weight: 600;
}

.cnp-lib-detail header button {
  width: 26px;
  height: 26px;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: #8f95a2;
  cursor: pointer;
}

.cnp-lib-detail header button:hover {
  background: #252932;
  color: #fff;
}

.cnp-lib-detail > p {
  flex: 1;
  margin: 0;
  overflow-y: auto;
  padding: 16px;
  color: #cdd1d9;
  font-size: 12.5px;
  line-height: 1.8;
  white-space: pre-wrap;
}

.cnp-lib-detail footer {
  display: flex;
  flex: none;
  justify-content: flex-end;
  gap: 8px;
  padding: 12px 16px;
  border-top: 1px solid #2a2e36;
}

.cnp-lib-detail-ghost,
.cnp-lib-detail-primary {
  height: 30px;
  padding: 0 12px;
  border-radius: 7px;
  font: inherit;
  font-size: 11.5px;
  cursor: pointer;
}

.cnp-lib-detail-ghost {
  border: 1px solid #353a45;
  background: #20232a;
  color: #cfd4de;
}

.cnp-lib-detail-primary {
  border: 0;
  background: #4f8cff;
  color: #fff;
}

.cnp-lib-detail-primary:hover {
  background: #6da0ff;
}

@media (max-width: 720px) {
  .cnp-lib-mask {
    padding: 8px;
  }

  .cnp-lib-dialog {
    width: calc(100vw - 16px);
    height: calc(100dvh - 16px);
    border-radius: 16px;
  }

  .cnp-lib-head {
    height: 48px;
    padding: 0 12px;
  }

  .cnp-lib-tabs {
    gap: 12px;
  }

  .cnp-lib-tab {
    font-size: 11.5px;
  }

  .cnp-lib-tab span {
    display: none;
  }

  .cnp-lib-search-row {
    padding: 0 10px;
  }

  .cnp-lib-search {
    width: 180px;
  }

  .cnp-lib-scroll {
    padding: 10px 10px 18px;
  }

  .cnp-lib-grid {
    grid-template-columns: repeat(auto-fill, minmax(112px, 1fr));
    gap: 14px 9px;
  }
}
</style>
