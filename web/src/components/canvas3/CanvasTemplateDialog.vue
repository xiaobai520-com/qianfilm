<script setup lang="ts">
import { computed, onMounted, ref, useId } from 'vue'
import { Search, Star, X } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'
import { t } from '@/i18n'
import { loadManagedTemplates, type ManagedCanvasTemplate } from '@/canvas3/managedTemplates'
import { mediaFallback } from '@/utils/media'

const props = defineProps<{ kind: 'character' | 'shot' | 'scene-rule'; heading?: string; selectedId?: string }>()
const emit = defineEmits<{ close: []; select: [template: ManagedCanvasTemplate] }>()
const dialog = ref<HTMLDialogElement>()
const titleId = useId()
const auth = useAuthStore()
const favoritesKey = `qianfilm-${props.kind}-template-favorites:${auth.user?.id || 'local'}`
const character = props.kind === 'character'
const scene = props.kind === 'scene-rule'
const title = t(props.heading || (character ? '新增形象' : scene ? '场景生图规则' : '镜头模板'))
const searchLabel = t(character ? '搜索形象模板' : scene ? '搜索场景规则' : '搜索镜头模板')
const managed = ref<ManagedCanvasTemplate[]>([])
const favorites = ref<string[]>([])
const official = ref(true)
const query = ref('')
const selected = ref(props.selectedId || '')
const loading = ref(false)
const loadError = ref('')
const emptyMessage = computed(() => !managed.value.length
  ? t(character ? '后台还没有启用的形象模板' : scene ? '后台还没有启用的场景规则' : '后台还没有启用的镜头模板')
  : query.value.trim() ? t('没有匹配的模板') : t('还没有收藏模板'))

const visible = computed(() => {
  const keyword = query.value.trim().toLowerCase()
  return managed.value.filter((item) =>
    (official.value || favorites.value.includes(item.id)) &&
    (!keyword || `${item.name} ${item.description}`.toLowerCase().includes(keyword)),
  )
})
const selectedTemplate = computed(() => visible.value.find((item) => item.id === selected.value))

async function refreshTemplates() {
  loading.value = true
  loadError.value = ''
  try {
    managed.value = await loadManagedTemplates(props.kind)
  } catch (error) {
    loadError.value = error instanceof Error ? error.message : t('加载失败')
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  dialog.value?.showModal()
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(favoritesKey) || '[]')
    if (Array.isArray(saved)) favorites.value = saved.filter((id): id is string => typeof id === 'string')
  } catch { /* A restricted browser can still use the template picker. */ }
  void refreshTemplates()
})

function toggleFavorite(id: string) {
  favorites.value = favorites.value.includes(id) ? favorites.value.filter((value) => value !== id) : [...favorites.value, id]
  try { localStorage.setItem(favoritesKey, JSON.stringify(favorites.value)) } catch { /* Keep the in-memory choice. */ }
}

function confirm() {
  if (!selectedTemplate.value) return
  dialog.value?.close()
  emit('select', selectedTemplate.value)
}

function cancel() {
  dialog.value?.close()
  emit('close')
}

function retryImage(event: Event) {
  const image = event.currentTarget as HTMLImageElement
  const fallback = mediaFallback(image.currentSrc)
  if (fallback && fallback !== image.currentSrc && fallback !== image.getAttribute('src')) image.src = fallback
}
</script>

<template>
  <Teleport to="body">
    <dialog ref="dialog" class="shot-picker" :aria-labelledby="titleId" @cancel.prevent="cancel" @click.self="cancel">
      <div class="shot-picker-layout">
        <header class="shot-picker-header">
          <h2 :id="titleId">{{ title }}</h2>
          <button class="shot-picker-close" type="button" :aria-label="t('关闭')" @click="cancel"><X :size="17" /></button>
        </header>
        <div class="shot-picker-tools">
          <div class="shot-picker-tabs" role="group" :aria-label="t('模板分类')">
            <button type="button" :aria-pressed="!official" @click="official = false; selected = ''">{{ t('我的收藏') }}</button>
            <button type="button" :aria-pressed="official" @click="official = true; selected = ''">{{ t('官方模板') }}</button>
          </div>
          <label class="shot-picker-search"><Search :size="15" />
            <input v-model="query" type="search" :aria-label="searchLabel" :placeholder="searchLabel" />
          </label>
        </div>
        <div class="shot-picker-scroll">
          <p v-if="loading" class="shot-empty" role="status">{{ t('正在读取后台模板…') }}</p>
          <p v-else-if="loadError" class="shot-empty" role="alert">
            {{ t('后台模板加载失败') }}：{{ loadError }} <button type="button" class="btn small" @click="refreshTemplates">{{ t('重试') }}</button>
          </p>
          <div v-else-if="visible.length" class="shot-picker-grid">
            <article v-for="item in visible" :key="item.id" class="shot-picker-card">
              <button class="shot-choice" type="button" :aria-pressed="selected === item.id" @click="selected = item.id">
                <span class="shot-preview">
                  <img :src="item.image" alt="" loading="lazy" decoding="async" draggable="false" @error="retryImage" />
                </span>
                <strong>{{ t(item.name) }}</strong>
              </button>
              <button class="shot-favorite" type="button" :aria-pressed="favorites.includes(item.id)"
                :aria-label="t(favorites.includes(item.id) ? '取消收藏' : '收藏')" @click="toggleFavorite(item.id)"><Star :size="15" /></button>
            </article>
          </div>
          <p v-else class="shot-empty">{{ emptyMessage }}</p>
        </div>
        <footer class="shot-picker-footer">
          <p v-if="selectedTemplate">{{ t(selectedTemplate.description || selectedTemplate.prompt) }}</p>
          <div><button type="button" @click="cancel">{{ t('取消') }}</button>
          <button class="shot-picker-confirm" type="button" :disabled="!selectedTemplate" @click="confirm">{{ t('确定') }}</button></div>
        </footer>
      </div>
    </dialog>
  </Teleport>
</template>

<style scoped>
.shot-picker {
  position: fixed;
  inset: 0;
  box-sizing: border-box;
  width: min(1014px, calc(100% - 28px));
  max-width: none;
  max-height: calc(100dvh - 32px);
  margin: auto;
  padding: 0;
  overflow: hidden;
  background: #18191b;
  border: 1px solid #33363b;
  border-radius: 17px;
  color: #f1f2f4;
  color-scheme: dark;
  box-shadow: 0 24px 80px #0008;
}
.shot-picker::backdrop { background: #050609ad; backdrop-filter: blur(5px); }
.shot-picker-layout { display: flex; flex-direction: column; max-height: calc(100dvh - 34px); min-height: min(540px, calc(100dvh - 34px)); }
.shot-picker-header, .shot-picker-tools, .shot-picker-footer { display: flex; align-items: center; flex: none; justify-content: space-between; gap: 12px; padding: 13px 18px; }
.shot-picker-header { padding-bottom: 4px; }
.shot-picker-header h2 { margin: 0; font-size: 17px; }
.shot-picker-close { display: grid; place-items: center; width: 30px; height: 30px; border: 0; border-radius: 8px; background: transparent; color: #c6c8ce; cursor: pointer; }
.shot-picker-close:hover { background: #ffffff13; }
.shot-picker-tabs { display: flex; align-items: center; gap: 14px; }
.shot-picker-tabs button { border: 0; padding: 7px 0; background: transparent; color: #aaacb3; font: inherit; cursor: pointer; }
.shot-picker-tabs button[aria-pressed='true'] { color: white; font-weight: 700; }
.shot-picker-search { display: flex; align-items: center; gap: 6px; width: min(250px, 48%); min-width: 0; padding: 0 10px; border: 1px solid #ffffff0a; border-radius: 8px; background: #ffffff10; color: #a6a9af; }
.shot-picker-search input { width: 100%; min-width: 0; height: 32px; padding: 0; border: 0; border-radius: 0; outline: none; background: transparent; color: white; font: inherit; }
.shot-picker-search:focus-within { border-color: #a6c6ff70; }
.shot-picker-scroll { flex: 1 1 auto; min-height: 0; overflow: auto; padding: 7px 18px 18px; overscroll-behavior: contain; scrollbar-width: thin; scrollbar-color: #666b74 transparent; }
.shot-picker-grid { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; }
.shot-picker-card { position: relative; min-width: 0; }
.shot-choice { display: grid; gap: 7px; width: 100%; min-width: 0; padding: 0 0 2px; border: 0; background: transparent; color: #e8e9ec; font: inherit; text-align: left; cursor: pointer; }
.shot-choice strong { margin-inline: 2px; overflow: hidden; font-size: 12px; white-space: nowrap; text-overflow: ellipsis; }
.shot-preview { display: block; position: relative; overflow: hidden; aspect-ratio: 16 / 9; border: 1px solid #ffffff22; border-radius: 12px; background: linear-gradient(140deg, #34445d, #181a23); }
.shot-preview img { display: block; width: 100%; height: 100%; object-fit: cover; }
.shot-choice:hover .shot-preview { border-color: #c7d6ef70; }
.shot-choice[aria-pressed='true'] .shot-preview { border-color: #a8cdff; box-shadow: 0 0 0 2px #8bb7f357; }
.shot-choice:focus-visible, .shot-favorite:focus-visible { outline: 2px solid #a8cdff; outline-offset: 3px; border-radius: 10px; }
.shot-favorite { position: absolute; top: 7px; right: 7px; display: grid; place-items: center; width: 26px; height: 26px; padding: 0; color: #fff; border: 1px solid #ffffff38; border-radius: 7px; background: #111827a8; cursor: pointer; }
.shot-favorite[aria-pressed='true'] { color: #facc72; }
.shot-favorite[aria-pressed='true'] svg { fill: currentColor; }
.shot-empty { margin: 70px 0; color: #a7aab2; text-align: center; }
.shot-picker-footer { border-top: 1px solid #ffffff12; }
.shot-picker-footer p { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden; margin: 0; color: #aaafbb; font-size: 12px; }
.shot-picker-footer > div { display: flex; gap: 8px; flex: none; margin-left: auto; }
.shot-picker-footer button { padding: 7px 17px; border: 1px solid #ffffff15; border-radius: 8px; background: #282a2e; color: #e9ebef; cursor: pointer; }
.shot-picker-footer .shot-picker-confirm:not(:disabled) { border-color: #8cb9ff; background: #8cb9ff; color: #111d31; font-weight: 700; }
.shot-picker-footer button:disabled { opacity: .42; cursor: not-allowed; }
@media (max-width: 750px) { .shot-picker-grid { grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 11px; } }
@media (max-width: 520px) { .shot-picker-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); } .shot-picker-header, .shot-picker-tools, .shot-picker-footer, .shot-picker-scroll { padding-inline: 12px; } }
</style>
