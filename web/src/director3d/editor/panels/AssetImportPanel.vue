<script setup lang="ts">
import { computed, ref } from 'vue'
import { readLocalModelFile } from '../loaders/localModelImport'
import { readPanoramaFile } from '../loaders/panoramaImport'
import { useDirectorStore } from '../store/directorStore'

const store = useDirectorStore()
const importError = ref<string | null>(null)

const latestLocalModel = computed(() =>
  [...store.project.assets].reverse().find((item) => item.kind !== 'panorama'),
)
const panoramaAsset = computed(() =>
  store.project.assets.find((item) => item.id === store.project.panoramaAssetId),
)

async function handleLocalModel(file: File) {
  importError.value = null
  const result = await readLocalModelFile(file)
  store.addImportedAsset({ kind: 'prop', ...result })
}

async function handlePanorama(file: File) {
  importError.value = null
  const result = await readPanoramaFile(file)
  store.addImportedAsset({ kind: 'panorama', ...result })
}

async function handleLocalModelInput(event: Event) {
  const input = event.currentTarget as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  try {
    await handleLocalModel(file)
  } catch (error) {
    importError.value = error instanceof Error ? error.message : '本地模型导入失败'
  } finally {
    input.value = ''
  }
}

async function handlePanoramaInput(event: Event) {
  const input = event.currentTarget as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  try {
    await handlePanorama(file)
  } catch (error) {
    importError.value = error instanceof Error ? error.message : '全景图导入失败'
  } finally {
    input.value = ''
  }
}
</script>

<template>
  <section class="panel-card">
    <h2>导入</h2>
    <label class="asset-import-item">
      导入本地模型
      <input
        aria-label="导入本地模型"
        accept=".fbx,.obj,.glb,.gltf"
        type="file"
        @change="handleLocalModelInput"
      />
      <p class="asset-import-status">
        {{ latestLocalModel ? `已导入本地模型: ${latestLocalModel.fileName}` : '支持 FBX / OBJ / GLB / GLTF 模型文件' }}
      </p>
    </label>
    <label class="asset-import-item">
      导入全景图
      <input
        aria-label="导入全景图"
        accept=".jpg,.jpeg,.png,.webp"
        type="file"
        @change="handlePanoramaInput"
      />
      <p class="asset-import-status">
        {{ panoramaAsset ? `已导入全景图: ${panoramaAsset.fileName}` : '支持 JPG / PNG / WEBP，普通图片会自动适配为全景背景' }}
      </p>
    </label>
    <p v-if="importError" class="capture-status">{{ importError }}</p>
  </section>
</template>