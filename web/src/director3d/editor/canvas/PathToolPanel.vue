<script setup lang="ts">
import { computed } from 'vue'
import { Brush, Play, X } from 'lucide-vue-next'
import { useDirectorStore } from '../store/directorStore'
import { isCameraFocusableObject } from '../schema/cameraTarget'

const store = useDirectorStore()

const selectedSubject = computed(() =>
  store.project.objects.find(
    (item) => item.id === store.selectedObjectId && isCameraFocusableObject(item) && !item.locked,
  ),
)

const activeDraft = computed(() => {
  const draft = store.pathDraft
  if (!draft) return null
  return selectedSubject.value?.id === draft.objectId ? draft : null
})

function closePanel() {
  store.setPathToolActive(false)
}

function setMotion(event: Event) {
  const value = (event.target as HTMLSelectElement).value === 'run' ? 'run' : 'walk'
  store.updatePathDraft({ motion: value })
}

function setDuration(event: Event) {
  const value = Number((event.target as HTMLInputElement).value)
  store.updatePathDraft({
    duration: Math.min(60, Math.max(1, Number.isFinite(value) ? value : 5)),
  })
}

function applyPath() {
  store.applyPathDraft()
}
</script>

<template>
  <section
    v-if="store.pathToolActive"
    class="path-tool-panel"
    role="dialog"
    aria-label="路径画笔"
  >
    <header class="path-tool-head">
      <span class="path-tool-title">
        <Brush aria-hidden="true" :size="15" :stroke-width="2" />
        路径画笔
      </span>
      <button
        class="path-tool-close"
        type="button"
        aria-label="关闭路径画笔"
        @click="closePanel"
      >
        <X aria-hidden="true" :size="14" :stroke-width="2" />
      </button>
    </header>

    <p v-if="!selectedSubject" class="path-tool-hint">
      先选中要移动的角色或模型，再在视口地面点一下终点。
    </p>

    <template v-else-if="!activeDraft">
      <p class="path-tool-hint">
        当前主体：<b>{{ selectedSubject.name }}</b><br />
        在视口里点一下地面，设置移动的终点。
      </p>
    </template>

    <template v-else>
      <div class="path-tool-row">
        <span>主体</span>
        <b>{{ selectedSubject.name }}</b>
      </div>
      <div class="path-tool-row">
        <span>终点</span>
        <code>X {{ activeDraft.to[0].toFixed(2) }} · Z {{ activeDraft.to[2].toFixed(2) }}</code>
      </div>
      <label v-if="selectedSubject.kind === 'character'" class="path-tool-row">
        <span>动作</span>
        <select :value="activeDraft.motion" aria-label="路径动作" @change="setMotion">
          <option value="walk">走过去</option>
          <option value="run">跑过去</option>
        </select>
      </label>
      <label class="path-tool-row">
        <span>用时</span>
        <span class="path-tool-duration">
          <input
            type="number"
            min="1"
            max="60"
            step="1"
            aria-label="路径用时（秒）"
            :value="activeDraft.duration"
            @input="setDuration"
          />
          <em>秒</em>
        </span>
      </label>
      <button class="path-tool-apply" type="button" @click="applyPath">
        <Play aria-hidden="true" :size="14" :stroke-width="2" />
        生成 {{ activeDraft.duration }} 秒轨迹并跟拍
      </button>
      <p class="path-tool-hint">
        应用后切换到机位视角。机位保持与主体的相对位置，沿路线移动并持续对准主体。
      </p>
    </template>
  </section>
</template>
