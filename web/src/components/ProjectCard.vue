// 对应原项目 app.js:244 projectCard()。
// 后端的 summary 接口只有 cover / episodeTotal，没有 assets[].image，
// 所以这里直接用 summary.cover 作为 .project-background。
// 归档按钮只在项目中心出现（原项目用 state.route[0]==='projects' 判断），
// 由父组件通过 showActions 传入，结构保持一致。
<script setup lang="ts">
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import AppIcon from '@/components/AppIcon.vue'
import { creationModeNames, inputModeNames, durationLabel, fmt, dateHtml } from '@/utils/format'
import { mediaUrl } from '@/utils/media'
import { projectRoute } from '@/utils/projectRoute'
import type { ProjectSummary } from '@/types'
import { t } from '@/i18n'

const props = withDefaults(
  defineProps<{
    project: ProjectSummary
    /** 项目中心传 true，首页最近项目不传 —— 与原项目一致 */
    showActions?: boolean
  }>(),
  { showActions: false },
)

const emit = defineEmits<{
  (e: 'archive', id: string, archived: boolean): void
  (e: 'rename', id: string): void
  (e: 'copy', id: string): void
}>()

const router = useRouter()

const image = computed(() => mediaUrl(props.project.cover))
// 后端 summary 不含 inputMode，这里退回空串，与原项目 "字段缺失时不显示标签" 的行为一致
const mode = computed(() => inputModeNames[(props.project as { inputMode?: string }).inputMode || ''] || '')
const creation = computed(() => creationModeNames[props.project.creationMode] || '整剧模式')
const total = computed(
  () => props.project.episodeTotal || (props.project as unknown as { episodeCount?: number }).episodeCount || 0,
)
const created = computed(() => dateHtml(props.project.createdAt))

function open() {
  router.push(projectRoute(props.project))
}
</script>

<template>
  <article class="tago-project-card" :class="{ archived: project.archived }">
    <img
      v-if="image"
      class="project-background"
      loading="lazy"
      decoding="async"
      :src="image"
      alt=""
    />
    <a class="project-hit" href="#" @click.prevent="open">
      <h3>{{ project.title }}</h3>
      <div class="project-tags">
        <span>{{ creation }}</span>
        <span>{{ mode }}</span>
      </div>
      <p>{{ fmt('{0} · {1} · {2}/集', project.ratio, project.style, durationLabel(project.duration)) }}</p>
      <strong>{{ fmt('{0} 集', total) }}</strong>
      <small><AppIcon name="clock" /> <time :data-q-date="project.createdAt">{{ created }}</time></small>
    </a>
    <!-- 对应原版 workflowTools.card(p)：项目中心才有「重命名 / 复制」两个按钮 -->
    <div v-if="showActions" class="tm-project-actions">
      <button
        type="button"
        class="btn small"
        :disabled="project.archived"
        @click="emit('rename', project.id)"
      >
        {{ t('重命名') }}
      </button>
      <button type="button" class="btn small" @click="emit('copy', project.id)">{{ t('复制') }}</button>
    </div>
    <button
      v-if="showActions"
      class="project-card-action icon-btn"
      :aria-label="`${project.archived ? '恢复' : '归档'}${project.title}`"
      :title="project.archived ? '恢复项目' : '归档项目'"
      @click="emit('archive', project.id, !project.archived)"
    >
      <AppIcon :name="project.archived ? 'refresh' : 'archive'" />
    </button>
  </article>
</template>
