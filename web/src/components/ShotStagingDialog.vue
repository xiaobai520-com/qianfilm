<script setup lang="ts">
import { ref, watch } from 'vue'
import { X } from 'lucide-vue-next'
import type { Project, Shot } from '@/types'
import type { StagingDraft } from '@/api/workspace'
import { confirmDialog } from '@/composables/confirm'
import { t } from '@/i18n'
import ShotStagingSketch from './ShotStagingSketch.vue'

const props = defineProps<{
  open: boolean
  project: Project
  episodeId: string
  shot: Shot
  relatedShots?: Shot[]
  shotOptions: Array<{ id: string; label: string }>
  busy?: boolean
  saving?: boolean
  saveResult?: { error?: string }
  overheadJob?: { id: string; status: string; progress: number } | null
}>()

const emit = defineEmits<{
  close: []
  select: [shotId: string]
  apply: [shotId: string, draft: StagingDraft, assetId: string, background: string]
  overhead: [assetId: string]
}>()

const sketch = ref<InstanceType<typeof ShotStagingSketch>>()
let confirming = false

async function canLeave() {
  if (props.saving || confirming) return false
  if (!sketch.value?.canApply) return true
  confirming = true
  try {
    return await confirmDialog(t('当前镜头的站位还未应用，是否放弃这次修改？'))
  } finally {
    confirming = false
  }
}

async function close() {
  if (await canLeave()) emit('close')
}

async function selectShot(id: string) {
  if (id !== props.shot.id && await canLeave()) emit('select', id)
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && !document.querySelector('dialog[open]')) void close()
}

watch(
  () => props.open,
  (open, _, onCleanup) => {
    if (!open) return
    const overflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    window.addEventListener('keydown', onKeydown)
    onCleanup(() => {
      document.body.style.overflow = overflow
      window.removeEventListener('keydown', onKeydown)
    })
  },
  { immediate: true },
)

</script>

<template>
  <Teleport to="body">
    <Transition name="ssd">
      <div v-if="open" class="ssd-mask" @click.self="close">
        <section class="ssd-dialog" role="dialog" aria-modal="true" :aria-label="t('站位草图')" @click.stop>
        <header class="ssd-head">
          <div>
            <strong>{{ t('站位草图') }}</strong>
            <nav class="ssd-shots" :aria-label="t('本段镜头')">
              <button
                v-for="option in shotOptions"
                :key="option.id"
                type="button"
                :aria-pressed="option.id === shot.id"
                :disabled="saving"
                @click="selectShot(option.id)"
              >{{ option.label }}</button>
            </nav>
          </div>
          <button type="button" class="ssd-close" :aria-label="t('关闭')" :title="t('关闭')" :disabled="saving" @click="close">
            <X :size="16" />
          </button>
        </header>

        <div class="ssd-body">
          <ShotStagingSketch
            :key="`${episodeId}:${shot.id}`"
            ref="sketch"
            :project="project"
            :episode-id="episodeId"
            :shot="shot"
            :related-shots="relatedShots"
            :busy="busy"
            :saving="saving"
            :save-result="saveResult"
            :overhead-job="overheadJob"
            @apply="(draft, assetId, background) => emit('apply', shot.id, draft, assetId, background)"
            @overhead="emit('overhead', $event)"
          />
        </div>
      </section>
      </div>
    </Transition>
  </Teleport>
</template>

<style scoped>
.ssd-mask {
  position: fixed;
  inset: 0;
  z-index: 4000;
  display: grid;
  place-items: center;
  padding: 20px;
  background: rgb(0 0 0 / 0.56);
  backdrop-filter: blur(4px);
}

.ssd-enter-active,
.ssd-leave-active {
  transition: opacity 180ms ease;
}

.ssd-enter-active .ssd-dialog,
.ssd-leave-active .ssd-dialog {
  transition: transform 260ms cubic-bezier(0.2, 0.85, 0.3, 1), opacity 180ms ease;
}

.ssd-enter-from,
.ssd-leave-to {
  opacity: 0;
}

.ssd-enter-from .ssd-dialog,
.ssd-leave-to .ssd-dialog {
  opacity: 0;
  transform: translateY(12px) scale(0.96);
}

.ssd-dialog {
  display: flex;
  width: min(980px, calc(100vw - 32px));
  max-height: calc(100dvh - 40px);
  flex-direction: column;
  overflow: hidden;
  border: 1px solid #2d313a;
  border-radius: 14px;
  background: #17191e;
  box-shadow: 0 28px 80px rgb(0 0 0 / 0.55);
  color: #e7e9ee;
}

.ssd-head {
  display: flex;
  flex: none;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 18px;
  border-bottom: 1px solid #2a2e37;
}

.ssd-head > div {
  display: flex;
  min-width: 0;
  flex-direction: column;
  gap: 4px;
}

.ssd-head strong {
  font-size: 14px;
}

.ssd-shots {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin-top: 4px;
}

.ssd-shots button {
  padding: 4px 9px;
  border: 1px solid #343842;
  border-radius: 5px;
  background: transparent;
  color: #aeb6c4;
  font: inherit;
  font-size: 12px;
  cursor: pointer;
}

.ssd-shots button[aria-pressed='true'] {
  border-color: #58769a;
  background: #263447;
  color: #e3eeff;
}

.ssd-close {
  display: grid;
  width: 28px;
  height: 28px;
  flex: none;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: #8f95a2;
  font: inherit;
  font-size: 13px;
  cursor: pointer;
}

.ssd-close:hover {
  background: #272b34;
  color: #f5f6f8;
}

.ssd-body {
  display: flex;
  flex-direction: column;
  min-height: 0;
  overflow: hidden;
}

@media (max-width: 720px) {
  .ssd-mask {
    padding: 8px;
  }

  .ssd-dialog {
    width: calc(100vw - 16px);
    max-height: calc(100dvh - 16px);
    border-radius: 12px;
  }

  .ssd-head {
    padding-right: 12px;
    padding-left: 12px;
  }
}
</style>
