<script setup lang="ts">
/**
 * 项目中心的一行：缩略图 + 标题/元信息 + 行内操作。
 * 列表比大卡片更紧凑，一屏能看到更多项目，动作也永远在鼠标边上。
 */
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import AppIcon from '@/components/AppIcon.vue'
import { creationModeNames, durationLabel } from '@/utils/format'
import { mediaUrl } from '@/utils/media'
import { projectRoute } from '@/utils/projectRoute'
import type { ProjectSummary } from '@/types'
import { t, locale } from '@/i18n'

const props = defineProps<{ project: ProjectSummary }>()

const emit = defineEmits<{
  (e: 'archive', id: string, archived: boolean): void
  (e: 'rename', id: string): void
  (e: 'copy', id: string): void
  (e: 'remove', id: string): void
}>()

const router = useRouter()

const cover = computed(() => mediaUrl(props.project.cover))
const episodes = computed(() => props.project.episodeTotal || 0)
const duration = computed(() => t(durationLabel(props.project.duration)))
const mode = computed(() => t(creationModeNames[props.project.creationMode] || '整剧模式'))
const initial = computed(() => (props.project.title || '?').trim().slice(0, 1).toUpperCase())

/** 只取「月 日」这种短日期，一行放得下 */
const updated = computed(() => {
  const raw = props.project.updatedAt || props.project.createdAt
  const d = raw ? new Date(raw) : null
  if (!d || Number.isNaN(d.getTime())) return ''
  return new Intl.DateTimeFormat(locale() === 'en' ? 'en-US' : 'zh-CN', {
    month: 'short',
    day: 'numeric',
  }).format(d)
})

function open() {
  void router.push(projectRoute(props.project))
}
</script>

<template>
  <article class="pl-row" :class="{ 'is-archived': project.archived }">
    <a class="pl-thumb" href="#" :aria-label="t('打开项目')" @click.prevent="open">
      <img v-if="cover" :src="cover" alt="" loading="lazy" decoding="async" />
      <span v-else class="pl-thumb-mono" aria-hidden="true">{{ initial }}</span>
    </a>

    <div class="pl-info">
      <a class="pl-title" href="#" @click.prevent="open">{{ project.title }}</a>
      <div class="pl-meta">
        <span class="pl-badge" :class="project.archived ? 'is-off' : 'is-on'">
          {{ project.archived ? t('已归档') : t('创作中') }}
        </span>
        <span>{{ project.ratio }}</span>
        <i aria-hidden="true" />
        <span>{{ project.style }}</span>
        <i aria-hidden="true" />
        <span>{{ duration }}</span>
        <i aria-hidden="true" />
        <span>{{ t('{0} 集', episodes) }}</span>
        <i aria-hidden="true" />
        <span class="pl-mode">{{ mode }}</span>
        <i aria-hidden="true" />
        <span class="pl-date">{{ updated }}</span>
      </div>
    </div>

    <div class="pl-actions">
      <button type="button" class="pl-btn mint" @click="open">
        <AppIcon name="play" />{{ t('继续创作') }}
      </button>
      <button
        type="button"
        class="pl-btn icon"
        :title="t('编辑信息')"
        :aria-label="t('编辑信息')"
        :disabled="project.archived"
        @click="emit('rename', project.id)"
      >
        <AppIcon name="edit" />
      </button>
      <button
        type="button"
        class="pl-btn icon"
        :title="t('复制项目')"
        :aria-label="t('复制项目')"
        @click="emit('copy', project.id)"
      >
        <AppIcon name="copy" />
      </button>
      <button
        type="button"
        class="pl-btn icon"
        :title="project.archived ? t('恢复项目') : t('归档项目')"
        :aria-label="project.archived ? t('恢复项目') : t('归档项目')"
        @click="emit('archive', project.id, !project.archived)"
      >
        <AppIcon :name="project.archived ? 'refresh' : 'archive'" />
      </button>
      <button
        type="button"
        class="pl-btn icon danger"
        :title="t('删除项目')"
        :aria-label="t('删除项目')"
        @click="emit('remove', project.id)"
      >
        <AppIcon name="trash" />
      </button>
    </div>
  </article>
</template>