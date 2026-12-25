<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { t } from '@/i18n'
import { loadManagedTemplates } from '@/canvas3/managedTemplates'
import { mediaFallback } from '@/utils/media'
import {
  readCustomMovements,
  readMovementFavorites,
  writeMovementFavorites,
  type CameraMovementPreset,
} from './cameraMovements'

const props = defineProps<{
  open: boolean
}>()

const emit = defineEmits<{
  close: []
  select: [movement: CameraMovementPreset]
}>()

type TabKey = 'plaza' | 'favorites' | 'mine'

const tab = ref<TabKey>('plaza')
const query = ref('')
const favorites = ref<string[]>([])
const custom = ref<CameraMovementPreset[]>([])
const managed = ref<CameraMovementPreset[]>([])
const loading = ref(false)
const loadError = ref('')
let loadVersion = 0

const allMovements = computed<CameraMovementPreset[]>(() => [
  ...managed.value,
  ...custom.value,
])

const sourceMovements = computed<CameraMovementPreset[]>(() => {
  if (tab.value === 'favorites') {
    return favorites.value
      .map((id) => allMovements.value.find((item) => item.id === id))
      .filter((item): item is CameraMovementPreset => Boolean(item))
  }
  if (tab.value === 'mine') return custom.value
  return managed.value
})

const filteredMovements = computed<CameraMovementPreset[]>(() => {
  const keyword = query.value.trim().toLowerCase()
  if (!keyword) return sourceMovements.value
  return sourceMovements.value.filter((item) =>
    `${item.name}${item.prompt}`.toLowerCase().includes(keyword),
  )
})

const counts = computed(() => ({
  plaza: managed.value.length,
  favorites: allMovements.value.filter((item) => favorites.value.includes(item.id)).length,
  mine: custom.value.length,
}))

function refresh() {
  favorites.value = readMovementFavorites()
  custom.value = readCustomMovements()
}

async function loadMovements() {
  const version = ++loadVersion
  loading.value = true
  loadError.value = ''
  managed.value = []
  try {
    const items = await loadManagedTemplates('movement')
    if (version === loadVersion) managed.value = items.map((item) => ({ ...item, official: true }))
  } catch (error) {
    if (version === loadVersion) loadError.value = error instanceof Error ? error.message : t('加载失败')
  } finally {
    if (version === loadVersion) loading.value = false
  }
}

watch(
  () => props.open,
  (open) => {
    if (!open) {
      loadVersion++
      document.body.style.overflow = ''
      window.removeEventListener('keydown', onKeydown)
      return
    }
    refresh()
    void loadMovements()
    query.value = ''
    document.body.style.overflow = 'hidden'
    window.addEventListener('keydown', onKeydown)
  },
  { immediate: true },
)

function close() {
  document.body.style.overflow = ''
  window.removeEventListener('keydown', onKeydown)
  emit('close')
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') close()
}

function isFavorite(id: string) {
  return favorites.value.includes(id)
}

function toggleFavorite(id: string) {
  favorites.value = isFavorite(id)
    ? favorites.value.filter((item) => item !== id)
    : [id, ...favorites.value]
  writeMovementFavorites(favorites.value)
}

function choose(movement: CameraMovementPreset) {
  emit('select', movement)
  close()
}

function markBroken(event: Event) {
  const img = event.target as HTMLImageElement
  const fallback = mediaFallback(img.currentSrc)
  if (fallback && fallback !== img.currentSrc && fallback !== img.getAttribute('src')) {
    img.src = fallback
    return
  }
  img.classList.add('is-broken')
}

onBeforeUnmount(() => {
  document.body.style.overflow = ''
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="cnm-mask" @click.self="close">
      <section class="cnm-dialog cn-glass" role="dialog" :aria-label="t('运镜广场')" @click.stop>
        <header class="cnm-head">
          <div class="cnm-tabs" role="tablist">
            <button
              v-for="item in [
                { key: 'plaza' as const, label: t('运镜广场') },
                { key: 'favorites' as const, label: t('我的收藏') },
                { key: 'mine' as const, label: t('我的运镜') },
              ]"
              :key="item.key"
              type="button"
              role="tab"
              class="cnm-tab"
              :class="{ 'is-on': tab === item.key }"
              :aria-selected="tab === item.key"
              @click="tab = item.key"
            >
              {{ item.label }}
              <span>{{ counts[item.key] }}</span>
            </button>
          </div>

          <label class="cnm-search">
            <input
              v-model="query"
              type="text"
              :placeholder="t('搜索运镜名称')"
              :aria-label="t('搜索运镜名称')"
            />
            <svg viewBox="0 0 20.5 20.91" aria-hidden="true">
              <path d="M9.04 0a9.04 9.04 0 0 1 6.86 14.92l4.6 4.58-1.42 1.41-4.64-4.63A9.04 9.04 0 1 1 9.04 0m0 2a7.04 7.04 0 1 0 0 14.08A7.04 7.04 0 0 0 9.04 2" fill="currentColor" />
            </svg>
          </label>

          <button type="button" class="cnm-close" :aria-label="t('关闭')" @click="close">
            <svg viewBox="0 0 17.19 17.19" aria-hidden="true">
              <path d="M15.8.12a.4.4 0 0 1 .56 0l.7.7a.4.4 0 0 1 0 .57l-7.2 7.2 7.2 7.2a.4.4 0 0 1 0 .57l-.7.7a.4.4 0 0 1-.56 0l-7.2-7.2-7.2 7.2a.4.4 0 0 1-.57 0l-.71-.7a.4.4 0 0 1 0-.57l7.2-7.2-7.2-7.2a.4.4 0 0 1 0-.57l.7-.7a.4.4 0 0 1 .57 0l7.2 7.2z" fill="currentColor" />
            </svg>
          </button>
        </header>

        <div class="cnm-body">
          <div v-if="tab !== 'mine' && loading" class="cnm-empty" role="status">{{ t('正在读取后台运镜模板…') }}</div>
          <div v-else-if="tab !== 'mine' && loadError" class="cnm-empty" role="alert">
            {{ t('后台运镜模板加载失败') }}：{{ loadError }}
            <button class="btn small" type="button" @click="loadMovements">{{ t('重试') }}</button>
          </div>
          <div v-else-if="!filteredMovements.length" class="cnm-empty">
            <strong>
              {{ query ? t('没有匹配的运镜') : tab === 'favorites' ? t('还没有收藏运镜') : tab === 'plaza' ? t('后台还没有启用的运镜模板') : t('还没有自己的运镜') }}
            </strong>
            <span v-if="tab === 'favorites'">{{ t('把鼠标移到运镜卡片上，点右上角星标即可收藏。') }}</span>
            <span v-else-if="tab === 'mine'">{{ t('当前版本先使用运镜广场和收藏，后续可在这里保存自定义运镜。') }}</span>
          </div>

          <div v-else class="cnm-grid">
            <button
              v-for="movement in filteredMovements"
              :key="movement.id"
              type="button"
              class="cnm-card"
              :title="`${movement.name}：${movement.prompt}`"
              @click="choose(movement)"
            >
              <span class="cnm-thumb">
                <img
                  v-if="movement.image"
                  :src="movement.image"
                  :alt="movement.name"
                  loading="lazy"
                  @error="markBroken"
                />
                <i v-else class="cnm-thumb-fallback" aria-hidden="true">
                  <svg viewBox="0 0 24 24">
                    <path d="M4 7h11v10H4zM15 10l5-3v10l-5-3z" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linejoin="round" />
                  </svg>
                </i>
                <span
                  class="cnm-favorite"
                  :class="{ 'is-on': isFavorite(movement.id) }"
                  role="button"
                  tabindex="0"
                  :aria-label="isFavorite(movement.id) ? t('取消收藏') : t('收藏运镜')"
                  @click.stop="toggleFavorite(movement.id)"
                >
                  <svg viewBox="0 0 22.13 20.8" aria-hidden="true">
                    <path d="M9.65.87a1.58 1.58 0 0 1 2.83 0l2.57 5.14 5.72.8c1.25.17 1.8 1.67.96 2.6l-4.03 4.56.72 5.02a1.58 1.58 0 0 1-2.3 1.62l-5.05-2.66L6 20.61l-.1.05A1.58 1.58 0 0 1 3.7 19l.73-5.02L.4 9.42a1.58 1.58 0 0 1 .96-2.61l5.73-.8zm-1.38 6.8-6.25.87 4.31 4.86-.78 5.41 5.52-2.9 5.5 2.9-.77-5.41 4.31-4.86-6.25-.88-2.8-5.59z" fill="currentColor" />
                  </svg>
                </span>
              </span>
              <span class="cnm-name">{{ movement.name }}</span>
            </button>
          </div>
        </div>
      </section>
    </div>
  </Teleport>
</template>

<style scoped>
.cnm-mask {
  position: fixed;
  inset: 0;
  z-index: 4000;
  display: grid;
  place-items: center;
  padding: 24px;
  background: rgb(0 0 0 / 0.52);
  backdrop-filter: blur(4px);
}

.cnm-dialog {
  --cn-glass-radius: 24px;
  --cn-glass-fill: .93;
  display: flex;
  width: min(820px, calc(100vw - 32px));
  height: min(620px, calc(100dvh - 48px));
  flex-direction: column;
  overflow: hidden;
}

.cnm-head {
  display: flex;
  flex: none;
  align-items: center;
  gap: 16px;
  padding: 12px 16px;
}

.cnm-tabs {
  display: flex;
  align-items: center;
  gap: 8px;
}

.cnm-tab {
  display: inline-flex;
  height: 32px;
  align-items: center;
  gap: 5px;
  padding: 0 12px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: #8f95a2;
  font: inherit;
  font-size: 13px;
  white-space: nowrap;
  cursor: pointer;
}

.cnm-tab:hover {
  color: #d5d8df;
}

.cnm-tab.is-on {
  background: #2a2e37;
  color: #f5f6f8;
}

.cnm-tab span {
  color: #6f7581;
  font-size: 10px;
}

.cnm-search {
  display: flex;
  width: 336px;
  max-width: 100%;
  height: 32px;
  align-items: center;
  gap: 4px;
  margin-left: auto;
  padding: 0 4px 0 12px;
  border-radius: 8px;
  background: #22252c;
}

.cnm-search input {
  min-width: 0;
  flex: 1;
  border: 0;
  outline: none;
  background: transparent;
  color: #e7e9ee;
  font: inherit;
  font-size: 13px;
}

.cnm-search input::placeholder {
  color: #7d8490;
}

.cnm-search svg {
  flex: none;
  width: 14px;
  height: 14px;
  color: #8f95a2;
}

.cnm-close {
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  flex: none;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: #8f95a2;
  cursor: pointer;
}

.cnm-close:hover {
  background: #272b34;
  color: #f5f6f8;
}

.cnm-close svg {
  width: 14px;
  height: 14px;
}

.cnm-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 4px 16px 18px;
  scrollbar-width: thin;
  scrollbar-color: #343943 transparent;
}

.cnm-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px 4px;
  align-content: start;
}

.cnm-card {
  display: flex;
  min-width: 0;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: #e7e9ee;
  font: inherit;
  cursor: pointer;
}

.cnm-thumb {
  position: relative;
  display: grid;
  width: 100%;
  aspect-ratio: 1 / 1;
  place-items: center;
  overflow: hidden;
  border-radius: 3px;
  background:
    linear-gradient(135deg, rgb(79 140 255 / 0.18), transparent 70%),
    #2a2e36;
}

.cnm-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.cnm-thumb img.is-broken {
  opacity: 0;
}

.cnm-thumb-fallback {
  display: grid;
  place-items: center;
  width: 34px;
  height: 34px;
  color: #8f95a2;
}

.cnm-thumb-fallback svg {
  width: 100%;
  height: 100%;
}

.cnm-card:hover .cnm-thumb {
  box-shadow: 0 0 0 1px rgb(79 140 255 / 0.75);
}

.cnm-favorite {
  position: absolute;
  top: 4px;
  right: 4px;
  z-index: 2;
  display: grid;
  width: 24px;
  height: 24px;
  place-items: center;
  border-radius: 8px;
  background: rgb(0 0 0 / 0.65);
  color: #fff;
  opacity: 0;
  cursor: pointer;
  transition: opacity 0.12s ease;
}

.cnm-card:hover .cnm-favorite,
.cnm-favorite.is-on {
  opacity: 1;
}

.cnm-favorite svg {
  width: 14px;
  height: 14px;
}

.cnm-favorite.is-on {
  color: #ffd166;
}

.cnm-name {
  display: block;
  width: 100%;
  height: 17px;
  overflow: hidden;
  color: #dfe2e8;
  font-size: 12px;
  line-height: 17px;
  text-align: center;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cnm-empty {
  display: flex;
  min-height: 320px;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  color: #7d8490;
  text-align: center;
}

.cnm-empty strong {
  color: #b9bec9;
  font-size: 13px;
}

.cnm-empty span {
  max-width: 360px;
  font-size: 11px;
  line-height: 1.6;
}

@media (max-width: 720px) {
  .cnm-mask {
    padding: 8px;
  }

  .cnm-dialog {
    width: calc(100vw - 16px);
    height: calc(100dvh - 16px);
    border-radius: 12px;
  }

  .cnm-head {
    flex-wrap: wrap;
    gap: 8px;
    padding: 10px;
  }

  .cnm-tabs {
    width: 100%;
  }

  .cnm-tab {
    flex: 1;
    justify-content: center;
    padding: 0 6px;
    font-size: 12px;
  }

  .cnm-search {
    width: 100%;
    margin-left: 0;
  }

  .cnm-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}
</style>
