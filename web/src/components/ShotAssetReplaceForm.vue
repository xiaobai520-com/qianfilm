<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowRight, Image as ImageIcon } from 'lucide-vue-next'
import type { Asset } from '@/types'
import type { ShotAssetReplacement, ShotAssetUsage } from '@/api/workspace'
import { mediaUrl } from '@/utils/media'
import { t } from '@/i18n'

const props = defineProps<{ assets: Asset[]; usage: ShotAssetUsage }>()
const emit = defineEmits<{ submit: [replacement: ShotAssetReplacement]; cancel: [] }>()

const kinds = [
  { id: 'character', label: '角色' },
  { id: 'scene', label: '场景' },
  { id: 'prop', label: '道具' },
] as const
type ReplaceableKind = typeof kinds[number]['id']
const catalog = computed(() => props.assets.filter((asset) => !asset.archived))
const availableKinds = computed(() => kinds.filter(({ id }) => {
  const assets = catalog.value.filter((asset) => asset.kind === id)
  return assets.length > 1 && assets.some((asset) => props.usage[asset.id]?.length)
}))
const kind = ref<ReplaceableKind>(availableKinds.value[0]?.id ?? 'character')
const fromAssetId = ref('')
const toAssetId = ref('')
const segmentIds = ref<string[]>([])

const options = computed(() => catalog.value.filter((asset) => asset.kind === kind.value))
const sourceOptions = computed(() => options.value.filter((asset) => props.usage[asset.id]?.length))
const source = computed(() => options.value.find((asset) => asset.id === fromAssetId.value))
const target = computed(() => options.value.find((asset) => asset.id === toAssetId.value))
const scope = computed(() => props.usage[fromAssetId.value] ?? [])
const selectedShotCount = computed(() => scope.value.reduce((total, group) =>
  total + (segmentIds.value.includes(group.id) ? group.shotCount : 0), 0))
const allSelected = computed(() => scope.value.length > 0 && segmentIds.value.length === scope.value.length)

function changeKind(value: ReplaceableKind) {
  kind.value = value
  changeSource('')
}

function changeSource(id: string) {
  fromAssetId.value = id
  if (id === toAssetId.value || !id) toAssetId.value = ''
  segmentIds.value = scope.value.map((group) => group.id)
}

// Preselect the first replaceable asset so the segment scope is visible
// immediately instead of showing an empty form until the user opens the select.
watch(sourceOptions, (list) => {
  if (list.length && !list.some((asset) => asset.id === fromAssetId.value)) {
    changeSource(list[0].id)
  }
}, { immediate: true })

function submit() {
  if (!source.value || !target.value || source.value.id === target.value.id || !selectedShotCount.value) return
  emit('submit', { fromAssetId: source.value.id, toAssetId: target.value.id, segmentIds: segmentIds.value })
}
</script>

<template>
  <form v-if="availableKinds.length" class="sar-form" @submit.prevent="submit">
    <div class="sar-kinds" role="group" :aria-label="t('资产类型')">
      <button v-for="item in availableKinds" :key="item.id" class="btn small" type="button"
        :aria-pressed="kind === item.id" @click="changeKind(item.id)">
        {{ t(item.label) }}
      </button>
    </div>

    <div class="sar-pair">
      <div class="sar-asset">
        <label for="sar-from">{{ t('要替换的资产') }}</label>
        <select id="sar-from" :value="fromAssetId" @change="changeSource(($event.target as HTMLSelectElement).value)">
          <option value="" disabled>{{ t('选择原资产') }}</option>
          <option v-for="asset in sourceOptions" :key="asset.id" :value="asset.id">{{ asset.name }}</option>
        </select>
        <div class="sar-image">
          <img v-if="source?.image" :src="mediaUrl(source.image)" alt="" />
          <ImageIcon v-else :size="21" aria-hidden="true" />
        </div>
      </div>
      <ArrowRight class="sar-arrow" :size="17" aria-hidden="true" />
      <div class="sar-asset">
        <label for="sar-to">{{ t('替换为') }}</label>
        <select id="sar-to" v-model="toAssetId" :disabled="!source">
          <option value="" disabled>{{ t('选择新资产') }}</option>
          <option v-for="asset in options.filter((item) => item.id !== fromAssetId)" :key="asset.id" :value="asset.id">
            {{ asset.name }}{{ asset.image || asset.appearances?.some((look) => look.image) ? '' : ` · ${t('无参考图')}` }}
          </option>
        </select>
        <div class="sar-image">
          <img v-if="target?.image" :src="mediaUrl(target.image)" alt="" />
          <ImageIcon v-else :size="21" aria-hidden="true" />
        </div>
      </div>
    </div>

    <fieldset v-if="scope.length" class="sar-scope">
      <legend>{{ t('本集替换范围') }}</legend>
      <div class="sar-scope-header">
        <span role="status">{{ t('已选 {0} 个分段 · {1} 个镜头', segmentIds.length, selectedShotCount) }}</span>
        <button class="btn small" type="button" @click="segmentIds = allSelected ? [] : scope.map((group) => group.id)">
          {{ t(allSelected ? '取消全选' : '全选') }}
        </button>
      </div>
      <div class="sar-segments">
        <label v-for="group in scope" :key="group.id">
          <input v-model="segmentIds" type="checkbox" :value="group.id" />
          <span>{{ t('分段 {0}', group.index) }}</span>
          <small>{{ t('{0} 个镜头', group.shotCount) }}</small>
        </label>
      </div>
    </fieldset>

    <p class="sar-note">{{ t('替换用于后续生成，已生成的视频可继续播放。') }}</p>
    <div class="dialog-footer sar-footer">
      <button class="btn" type="button" @click="emit('cancel')">{{ t('取消') }}</button>
      <button class="btn primary" type="submit" :disabled="!source || !target || !selectedShotCount">
        {{ selectedShotCount ? t('替换 {0} 个镜头', selectedShotCount) : t('替换') }}
      </button>
    </div>
  </form>
  <p v-else>{{ t('当前分集没有可替换的资产，请在本剧资产中准备另一项同类资产。') }}</p>
</template>

<style scoped>
.sar-form { display: grid; gap: 14px; }
.sar-kinds { display: flex; flex-wrap: wrap; gap: 6px; }
.sar-kinds [aria-pressed='true'] { border-color: #597aa7; background: #23364e; color: #e5efff; }
.sar-pair { display: grid; grid-template-columns: minmax(0, 1fr) auto minmax(0, 1fr); gap: 10px; align-items: center; }
.sar-asset { display: grid; min-width: 0; gap: 7px; color: #e0e7f1; font-size: 13px; }
.sar-asset select { width: 100%; min-width: 0; min-height: 38px; padding: 6px 8px; border: 1px solid #465369; border-radius: 7px; background: #171d27; color: inherit; font: inherit; }
.sar-image { display: grid; place-items: center; height: 66px; overflow: hidden; border: 1px solid #333c4c; border-radius: 7px; color: #8495ae; background: #141a23; }
.sar-image img { width: 100%; height: 66px; object-fit: contain; }
.sar-arrow { color: #8395ac; }
.sar-scope { min-width: 0; margin: 0; padding: 8px 10px 10px; border: 1px solid #3b465a; border-radius: 9px; }
.sar-scope legend { padding: 0 5px; color: #dce6f4; font-size: 13px; }
.sar-scope-header { display: flex; align-items: center; justify-content: space-between; gap: 8px; margin-bottom: 7px; color: #acbdd2; font-size: 12px; }
.sar-segments {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
  gap: 6px;
  max-height: min(38dvh, 280px);
  overflow: auto;
  padding-right: 2px;
  scrollbar-width: thin;
  scrollbar-color: #3a475c transparent;
}
.sar-segments::-webkit-scrollbar { width: 8px; }
.sar-segments::-webkit-scrollbar-track { background: transparent; }
.sar-segments::-webkit-scrollbar-thumb {
  border: 2px solid #171e29;
  border-radius: 999px;
  background: #3a475c;
}
.sar-segments label {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  grid-template-areas: 'check title' 'check meta';
  align-content: center;
  column-gap: 7px;
  row-gap: 1px;
  min-height: 42px;
  padding: 6px 8px;
  border: 1px solid transparent;
  border-radius: 7px;
  background: #171e29;
  cursor: pointer;
  color: #e2e8f3;
  font-size: 12px;
  transition: background-color 0.15s ease, border-color 0.15s ease;
}
.sar-segments label:hover {
  border-color: #2f3b4d;
  background: #1b2430;
}
.sar-segments label:has(input:checked) {
  border-color: rgba(120, 158, 232, 0.28);
  background: rgba(120, 158, 232, 0.1);
}
.sar-segments input { grid-area: check; align-self: center; margin: 0; accent-color: #789ee8; }
.sar-segments span { grid-area: title; white-space: nowrap; }
.sar-segments small { grid-area: meta; margin: 0; color: #9aabc3; font-size: 11px; white-space: nowrap; }
.sar-form .sar-note, .sar-form .sar-footer { margin: 0; }
@media (max-width: 500px) {
  .sar-asset select { font-size: 16px; }
  .sar-pair { gap: 5px; }
  .sar-segments { grid-template-columns: repeat(auto-fill, minmax(132px, 1fr)); }
}
</style>
