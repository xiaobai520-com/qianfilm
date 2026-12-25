<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { ImagePlus, LoaderCircle, X } from 'lucide-vue-next'
import { billingApi, type QuoteResult } from '@/api/billing'
import { enqueueJob, getJob, uploadMedia } from '@/api/workspace'
import { waitJob } from '@/composables/useJobEvents'
import { useAuthStore } from '@/stores/auth'
import { applyRecognizedShape, directorImageSource, importRecognizedScene, parseRecognizedScene, type DirectorImageSource } from '../io/imageAnalysis'
import type { DirectorObject } from '../schema/directorProject'

const props = defineProps<{
  open: boolean
  projectId: string
  instanceId: string
  upstream?: DirectorImageSource
  target?: DirectorObject
}>()
const emit = defineEmits<{ close: []; applied: [id: string, isTargeted: boolean] }>()

type TargetKind = 'character' | 'model'
type DirectorImageJobInput = {
  image: string
  enhanced?: boolean
  targetKind?: TargetKind
  targetName?: string
}
type ImportRecord = {
  id: string
  image: DirectorImageSource
  status: 'pending' | 'done' | 'failed'
  title?: string
  summary?: string
  targetKind?: TargetKind
  targetName?: string
  enhanced?: boolean
}

const kind = 'director-image-analysis'
const storeKey = `qianfilm:director-image:${useAuthStore().user?.id}:${props.projectId}:${props.instanceId}`
const history = ref<ImportRecord[]>([])
try {
  const saved = JSON.parse(localStorage.getItem(storeKey) || '[]')
  if (Array.isArray(saved)) history.value = saved.slice(0, 36)
} catch { /* optional browser history */ }

const tab = ref<'upload' | 'history'>('upload')
const uploaded = ref<DirectorImageSource>()
const source = computed(() => uploaded.value ?? props.upstream)
const targetKind = computed<TargetKind | undefined>(() => {
  if (!props.target) return undefined
  return props.target.kind === 'character' ? 'character' : 'model'
})
const enhanced = ref(false)
const jobInput = computed<DirectorImageJobInput | undefined>(() => {
  if (!source.value) return undefined
  const image = source.value.imageUrl
  const enhancedFlag = enhanced.value ? { enhanced: true } : {}
  if (!targetKind.value || !props.target) return { image, ...enhancedFlag }
  const targetName = props.target.name.trim() || (targetKind.value === 'character' ? '角色' : '模型')
  return { image, ...enhancedFlag, targetKind: targetKind.value, targetName: [...targetName].slice(0, 80).join('') }
})
const historyItems = computed(() => history.value.filter(item => item.targetKind === targetKind.value))
const title = computed(() => props.target ? 'AI 参考图塑形' : 'AI 识图导入')
const replace = ref(false)
const busy = ref(false)
const quoting = ref(false)
const quote = ref<QuoteResult>()
const quoteError = ref('')
const quoteAttempt = ref(0)
const message = ref('')
const error = ref('')
const fileInput = ref<HTMLInputElement>()
const closeButton = ref<HTMLButtonElement>()
const dragging = ref(false)
let mounted = true
let uploadController: AbortController | undefined
let submitKey: { input: string; key: string } | undefined
let dialogSession = 0

function saveRecord(record: ImportRecord) {
  let matching = 0
  history.value = [record, ...history.value.filter(item => item.id !== record.id)]
    .filter(item => item.targetKind !== record.targetKind || ++matching <= 12)
  try { localStorage.setItem(storeKey, JSON.stringify(history.value)) } catch { /* storage may be disabled */ }
}

watch(() => props.open, async (open) => {
  dialogSession += 1
  if (!open) return
  error.value = ''
  await nextTick()
  closeButton.value?.focus()
}, { flush: 'sync' })

watch([() => props.open, tab, jobInput, quoteAttempt], async ([open, currentTab, input], _, onCleanup) => {
  quote.value = undefined
  quoteError.value = ''
  quoting.value = Boolean(open && currentTab === 'upload' && input)
  if (!open || currentTab !== 'upload' || !input) return
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  try {
    const { data } = await billingApi.quote(props.projectId, { kind, ...input }, controller.signal)
    if (controller.signal.aborted) return
    if (typeof data.required !== 'boolean' || !Number.isInteger(data.total) || data.total < 0 || (data.required && !data.hash)) {
      throw new Error('未收到有效的识图报价')
    }
    quote.value = data
  } catch (err) {
    if (!controller.signal.aborted) quoteError.value = err instanceof Error ? err.message : '获取识图报价失败'
  } finally {
    if (!controller.signal.aborted) quoting.value = false
  }
}, { immediate: true })

async function selectFile(file?: File) {
  if (!file || busy.value) return
  if (!(file.type === 'image/png' || file.type === 'image/jpeg' || file.type === 'image/webp' || /\.(jpe?g|png|webp)$/i.test(file.name)) || !file.size || file.size > 16 * 1024 * 1024) {
    error.value = '请选择 16 MB 以内的 PNG、JPEG 或 WebP 图片'
    return
  }
  error.value = ''
  message.value = '正在上传图片…'
  busy.value = true
  const controller = new AbortController()
  uploadController = controller
  try {
    const result = await uploadMedia('image', file, controller.signal)
    if (mounted) uploaded.value = directorImageSource(props.projectId, result.url, file.name)
  } catch (err) {
    if (!controller.signal.aborted) error.value = err instanceof Error ? err.message : '图片上传失败'
  } finally {
    uploadController = undefined
    message.value = ''
    busy.value = false
  }
}

function onFileChange(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  void selectFile(file)
}

function onDrop(event: DragEvent) {
  dragging.value = false
  void selectFile(event.dataTransfer?.files[0])
}

function fallbackImage(event: Event, image: DirectorImageSource) {
  const element = event.currentTarget as HTMLImageElement
  if (image.fallbackUrl && element.getAttribute('src') !== image.fallbackUrl) {
    element.src = image.fallbackUrl
  }
}

async function importResult(record: ImportRecord, mode: boolean, target: DirectorObject | undefined, shouldApply: () => boolean) {
  const job = await getJob(record.id)
  if (!mounted) return
  if (job.projectId !== props.projectId || job.kind !== kind || job.status !== 'completed' || !job.resultText) {
    throw new Error(job.error || '识图结果尚未完成')
  }
  const result = parseRecognizedScene(job.resultText)
  saveRecord({ ...record, status: 'done', title: result.title, summary: result.summary })
  if (props.open && shouldApply()) {
    const id = target ? applyRecognizedShape(result, target) : importRecognizedScene(result, record.image, mode)
    if (id) emit('applied', id, !!target)
    emit('close')
  }
  message.value = ''
}

async function waitAndImport(record: ImportRecord, mode: boolean, target: DirectorObject | undefined, shouldApply: () => boolean) {
  message.value = target ? 'DeepSeek 正在根据参考图塑形…' : 'DeepSeek 正在识别场景和模型…'
  const job = await waitJob(record.id, undefined, () => getJob(record.id), 8_000)
  if (!mounted) return
  if (job.status !== 'completed') {
    if (job.status === 'failed' || job.status === 'cancelled') saveRecord({ ...record, status: 'failed' })
    throw new Error(job.error || '识图任务未完成，可在历史记录查看')
  }
  await importResult(record, mode, target, shouldApply)
}

const insufficient = computed(() => (quote.value?.wallet?.available ?? Infinity) < (quote.value?.total ?? 0))

async function generate() {
  const image = source.value
  const input = jobInput.value
  const price = quote.value
  if (busy.value || quoting.value || !image || !input || !price || insufficient.value) return
  const mode = replace.value
  const target = props.target
  const session = dialogSession
  error.value = ''
  busy.value = true
  try {
    const fingerprint = JSON.stringify(input)
    if (!submitKey || submitKey.input !== fingerprint) {
      submitKey = { input: fingerprint, key: crypto.randomUUID() }
    }
    const job = await enqueueJob(props.projectId, {
      kind, input, quoteHash: price.hash, idempotencyKey: submitKey.key,
    })
    if (!job.id) throw new Error('识图任务未返回编号')
    const record: ImportRecord = { id: job.id, image, status: 'pending', targetKind: input.targetKind, targetName: input.targetName, enhanced: input.enhanced === true }
    saveRecord(record)
    submitKey = undefined
    if (mounted) await waitAndImport(record, mode, target, () => dialogSession === session && tab.value === 'upload')
  } catch (err) {
    if (mounted && dialogSession === session) error.value = err instanceof Error ? err.message : '识图任务失败'
    if (mounted) quoteAttempt.value += 1
  } finally {
    busy.value = false
    message.value = ''
  }
}

async function reopenRecord(record: ImportRecord) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  const session = dialogSession
  const shouldApply = () => dialogSession === session && tab.value === 'history'
  try {
    if (record.status === 'pending') await waitAndImport(record, replace.value, props.target, shouldApply)
    else await importResult(record, replace.value, props.target, shouldApply)
  } catch (err) {
    if (mounted && dialogSession === session) error.value = err instanceof Error ? err.message : '读取识图记录失败'
  } finally {
    busy.value = false
    message.value = ''
  }
}

onBeforeUnmount(() => {
  mounted = false
  uploadController?.abort()
})
</script>

<template>
  <div v-if="open" class="director-image-overlay" @click.self="emit('close')">
    <section class="director-image-dialog" role="dialog" aria-modal="true" :aria-label="title" @keydown.esc.stop="emit('close')">
      <header>
        <strong>{{ title }}</strong>
        <button ref="closeButton" type="button" aria-label="关闭识图导入" @click="emit('close')"><X :size="18" /></button>
      </header>
      <div class="director-image-content">
        <p v-if="target" class="director-image-target">当前模型 · {{ target.name }}</p>
        <nav aria-label="识图来源">
          <button type="button" :aria-pressed="tab === 'upload'" @click="tab = 'upload'">本地上传</button>
          <button type="button" :aria-pressed="tab === 'history'" @click="tab = 'history'">历史记录</button>
        </nav>
        <label class="director-image-enhanced" :class="{ 'is-selected': enhanced }">
          <input v-model="enhanced" type="checkbox" :disabled="busy" />
          <span>
            增强模式
            <small>提高细节、材质和灯光还原度；参考图只用于识图，不会作为 3D 背景导入</small>
          </span>
        </label>
        <template v-if="tab === 'upload'">
          <input ref="fileInput" type="file" accept="image/jpeg,image/png,image/webp" hidden @change="onFileChange" />
          <button
            type="button"
            class="director-image-drop"
            :class="{ 'is-dragging': dragging }"
            :disabled="busy"
            @click="fileInput?.click()"
            @dragover.prevent="dragging = true"
            @dragleave="dragging = false"
            @drop.prevent="onDrop"
          >
            <img v-if="source" :src="source.imageUrl" :alt="source.fileName" @error="fallbackImage($event, source)" />
            <ImagePlus v-else :size="26" aria-hidden="true" />
            <span>{{ source ? `${source.fileName} · 点击更换` : '点击上传图片，或拖拽图片到这里' }}</span>
            <small>{{ source && !uploaded ? '来自上游图片节点' : 'PNG、JPEG、WebP，最大 16 MB' }}</small>
          </button>
          <button v-if="uploaded && upstream" type="button" class="director-image-use-upstream" :disabled="busy" @click="uploaded = undefined; error = ''">
            使用上游图片
          </button>
        </template>
        <div v-else class="director-image-history">
          <p v-if="!historyItems.length">暂无{{ target ? '塑形' : '识图' }}记录</p>
          <button v-for="item in historyItems" :key="item.id" type="button" :disabled="busy || item.status === 'failed'" @click="reopenRecord(item)">
            <img :src="item.image.imageUrl" alt="" @error="fallbackImage($event, item.image)" />
            <span>{{ item.targetName || item.title || item.image.fileName }}<small v-if="item.summary" :title="item.summary">{{ item.summary }}</small></span>
            <small>{{ item.status === 'failed' ? '识图失败' : item.status === 'pending' ? '查看任务' : target ? '应用造型' : '再次导入' }}</small>
          </button>
        </div>
        <fieldset v-if="!target" class="director-image-mode" :disabled="busy">
          <legend>是否覆盖场景</legend>
          <label :class="{ 'is-selected': !replace }">
            <input v-model="replace" type="radio" :value="false" name="director-image-mode" />
            <span>插入当前导演台<small>在现有场景中加入识别出的角色和道具</small></span>
          </label>
          <label :class="{ 'is-selected': replace }">
            <input v-model="replace" type="radio" :value="true" name="director-image-mode" />
            <span>覆盖当前导演台<small>用当前图片和识别结果重建场景</small></span>
          </label>
        </fieldset>
      </div>
      <footer>
        <p v-if="error" class="director-image-error" role="alert">{{ error }}</p>
        <p v-else-if="quoteError" class="director-image-error" role="alert">{{ quoteError }}</p>
        <p v-else-if="insufficient" class="director-image-error" role="alert">可用积分不足</p>
        <p v-else role="status">{{ message || (target ? '按参考图重建当前模型的外形和配色' : '识图完成后会导入可编辑的 3D 造型') }}</p>
        <button v-if="quoteError" type="button" @click="quoteAttempt += 1">重试报价</button>
        <button v-else-if="tab === 'upload'" type="button" :disabled="!source || !quote || busy || quoting || insufficient" @click="generate">
          <LoaderCircle v-if="busy || quoting" :size="14" class="is-spin" aria-hidden="true" />
          {{ quoting ? '计算积分…' : target ? '生成造型' : '生成 3D 场景' }}{{ !quoting && quote?.required ? ` · ${quote.total} 积分` : '' }}
        </button>
      </footer>
    </section>
  </div>
</template>
