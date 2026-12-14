<script setup lang="ts">
/**
 * 从全局素材库挑资产加进当前集。
 *
 * 为什么要有它：资产中心建的角色/场景/道具只活在 library 表里，
 * 项目内「角色、场景与道具」之前只有「管理资产」按钮（跳到资产中心），
 * 回到工作台后没有任何入口把它们拉进来 —— 用户报的「别的剧本里加不进去」。
 *
 * 交互对齐项目其它弹窗：内容自己调用 onDone 结算，DialogHost 负责壳子。
 */
import { computed, ref } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import { assetKinds } from '@/utils/format'
import type { LibraryEntry } from '@/api/workspace'
import type { AssetKind } from '@/types'
import { t } from '@/i18n'

const props = defineProps<{ entries: LibraryEntry[] }>()
const emit = defineEmits<{ done: [ids: string[]]; cancel: [] }>()

const selected = ref<Set<string>>(new Set())

const groups = computed(() =>
  (Object.keys(assetKinds) as AssetKind[])
    .map((key) => ({
      key,
      label: assetKinds[key],
      items: props.entries.filter((e) => e.asset.kind === key),
    }))
    .filter((g) => g.items.length > 0),
)

function toggle(id: string) {
  const next = new Set(selected.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  selected.value = next
}
</script>

<template>
  <div class="lib-picker">
    <p class="dialog-message">
      {{ t('勾选要加入本集的角色、场景或道具，会复制一份到当前项目（素材库里的原件不受影响）。') }}
    </p>

    <div v-for="g in groups" :key="g.key" class="lib-group">
      <h3>{{ g.label }} <span>{{ g.items.length }}</span></h3>
      <div class="lib-grid">
        <label
          v-for="e in g.items"
          :key="e.asset.id"
          class="lib-item"
          :class="{ on: selected.has(e.asset.id) }"
        >
          <input
            type="checkbox"
            :checked="selected.has(e.asset.id)"
            @change="toggle(e.asset.id)"
          />
          <img v-if="e.asset.image" :src="e.asset.image" :alt="e.asset.name" />
          <span v-else class="lib-ph"><AppIcon name="assets" /></span>
          <b :title="e.asset.name">{{ e.asset.name }}</b>
        </label>
      </div>
    </div>

    <div class="dialog-footer">
      <button class="btn" type="button" @click="emit('cancel')">{{ t('取消') }}</button>
      <button
        class="btn primary"
        type="button"
        :disabled="selected.size === 0"
        @click="emit('done', [...selected])"
      >
        {{ selected.size ? `${t('添加')} ${selected.size} ${t('项')}` : t('请选择资产') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.lib-picker {
  display: flex;
  flex-direction: column;
  gap: 14px;
  max-height: 62vh;
  overflow: auto;
}
.lib-group h3 {
  margin: 0 0 8px;
  font-size: 14px;
}
.lib-group h3 span {
  opacity: 0.6;
  margin-left: 6px;
}
.lib-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(112px, 1fr));
  gap: 10px;
}
.lib-item {
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px;
  border: 1px solid rgba(127, 127, 127, 0.28);
  border-radius: 10px;
  cursor: pointer;
  transition: border-color 0.15s, background 0.15s;
}
.lib-item.on {
  border-color: currentColor;
  background: rgba(127, 127, 127, 0.1);
}
.lib-item input {
  position: absolute;
  top: 6px;
  right: 6px;
  margin: 0;
}
.lib-item img,
.lib-ph {
  width: 100%;
  aspect-ratio: 3 / 4;
  object-fit: cover;
  border-radius: 8px;
  background: rgba(127, 127, 127, 0.12);
  display: flex;
  align-items: center;
  justify-content: center;
}
.lib-item b {
  font-size: 12px;
  font-weight: 500;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
