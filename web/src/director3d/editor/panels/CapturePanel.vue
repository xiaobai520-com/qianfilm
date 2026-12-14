<script setup lang="ts">
import { computed, ref } from 'vue'
import { requestViewportCapture, type ViewportCapturePreset } from '../io/captureBridge'
import { serializeProject } from '../io/exportProjectJson'
import { parseProject } from '../io/importProjectJson'
import { downloadCaptureResults } from '../io/screenshotExport'
import { useDirectorStore } from '../store/directorStore'

const store = useDirectorStore()
const captureStatus = ref<string | null>(null)
const project = computed(() => store.project)

async function handleCapture(preset: ViewportCapturePreset) {
  try {
    const results = await requestViewportCapture({
      preset,
      source: 'capture-panel',
    })
    const count = downloadCaptureResults(results)
    captureStatus.value = `已导出 ${count} 张截图`
  } catch (error) {
    captureStatus.value = error instanceof Error ? error.message : '截图失败'
  }
}

function handleExportProject() {
  const blob = new Blob([serializeProject(project.value)], { type: 'application/json' })
  const url = URL.createObjectURL(blob)
  window.open(url, '_blank')
}

async function handleImportProject(event: Event) {
  const file = (event.currentTarget as HTMLInputElement).files?.[0]
  if (!file) return
  store.replaceProject(parseProject(await file.text()))
}
</script>

<template>
  <section class="panel-card">
    <h2>截图</h2>
    <button class="capture-action" type="button" @click="void handleCapture('current')">
      当前视角截图
    </button>
    <button class="capture-action" type="button" @click="void handleCapture('four')">
      四方位截图
    </button>
    <button class="capture-action" type="button" @click="void handleCapture('twelve')">
      十二方位截图
    </button>
    <p v-if="captureStatus" class="capture-status">{{ captureStatus }}</p>
    <button class="capture-action" type="button" @click="handleExportProject">
      导出工程 JSON
    </button>
    <input
      class="ui-field"
      aria-label="导入工程 JSON"
      accept="application/json"
      type="file"
      @change="handleImportProject"
    />
    <button class="capture-action" type="button" @click="store.saveLatestSnapshot">
      保存最近工程
    </button>
    <button class="capture-action" type="button" @click="store.restoreLatestSnapshot">
      恢复最近工程
    </button>
  </section>
</template>