<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { Check, ChevronDown, Plus, Search, Settings2, Wrench } from 'lucide-vue-next'
import { deleteCanvasSkill, listCanvasSkills, uploadCanvasSkill, type CanvasSkill } from '@/api/canvasSkills'
import { t } from '@/i18n'

const props = defineProps<{ selected: CanvasSkill | null; disabled?: boolean }>()
const emit = defineEmits<{ select: [skill: CanvasSkill | null]; refresh: [skills: CanvasSkill[]] }>()
const rows = ref<CanvasSkill[]>([])
const query = ref('')
const managing = ref(false)
const createOpen = ref(false)
const loading = ref(false)
const saving = ref(false)
const errorText = ref('')
const fileInput = ref<HTMLInputElement>()
const preview = ref<{ fileName: string; text: string }>()
const pendingRemoval = ref('')
let request: AbortController | undefined
let disposed = false
const visible = computed(() => {
  const search = query.value.trim().toLocaleLowerCase()
  return rows.value.filter((skill) => (!managing.value || !skill.official) &&
    `${skill.name} ${skill.description}`.toLocaleLowerCase().includes(search))
})

async function load() {
  request?.abort()
  const controller = new AbortController()
  request = controller
  loading.value = true
  errorText.value = ''
  try {
    const { data } = await listCanvasSkills(controller.signal)
    if (controller.signal.aborted) return
    rows.value = data.skills
    emit('refresh', rows.value)
  } catch (error) {
    if (!controller.signal.aborted) errorText.value = error instanceof Error ? error.message : t('Skill 列表加载失败')
  } finally {
    if (!controller.signal.aborted) loading.value = false
  }
}

async function readFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file || props.disabled || saving.value) return
  createOpen.value = false
  errorText.value = ''
  preview.value = undefined
  if (!/\.md$/i.test(file.name) || file.size === 0 || file.size > 32 * 1024) {
    errorText.value = t('请选择不超过 32 KB 的 Markdown 文件。')
    return
  }
  try {
    const text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer()).trim()
    if (!text || text.includes('\0')) throw new Error('invalid markdown')
    if (!disposed) preview.value = { fileName: file.name, text }
  } catch {
    if (!disposed) errorText.value = t('请使用 UTF-8 编码的 Markdown 文件。')
  }
}

async function save() {
  if (!preview.value || saving.value || props.disabled) return
  saving.value = true
  errorText.value = ''
  try {
    const { data } = await uploadCanvasSkill(preview.value.fileName, preview.value.text)
    if (disposed) return
    rows.value = [...rows.value, data.skill]
    emit('refresh', rows.value)
    emit('select', data.skill)
  } catch (error) {
    if (!disposed) errorText.value = error instanceof Error ? error.message : t('Skill 上传失败')
  } finally { saving.value = false }
}

async function remove(skill: CanvasSkill) {
  if (skill.official || saving.value || props.disabled || pendingRemoval.value !== skill.id) return
  saving.value = true
  try {
    await deleteCanvasSkill(skill.id)
    if (disposed) return
    rows.value = rows.value.filter((row) => row.id !== skill.id)
    emit('refresh', rows.value)
  } catch (error) {
    if (!disposed) errorText.value = error instanceof Error ? error.message : t('Skill 删除失败')
  } finally { saving.value = false; pendingRemoval.value = '' }
}

onMounted(load)
onBeforeUnmount(() => { disposed = true; request?.abort() })
</script>

<template>
  <section class="agent-skills" :aria-label="t('选择 Skill')">
    <header class="skill-head">
      <strong>{{ managing ? t('我的 Skills') : 'Skill' }}</strong>
      <button type="button" class="skill-head-action" :aria-pressed="managing" @click="managing = !managing; createOpen = false; query = ''; pendingRemoval = ''">
        <Settings2 :size="13" aria-hidden="true" />{{ t(managing ? '返回' : '设置') }}
      </button>
      <div class="skill-create">
        <button type="button" class="skill-head-action" :aria-expanded="createOpen" :disabled="disabled || loading || saving" @click="createOpen = !createOpen">
          <Plus :size="13" aria-hidden="true" />{{ t('创建') }}<ChevronDown :size="11" aria-hidden="true" />
        </button>
        <div v-if="createOpen" class="skill-create-menu">
          <button type="button" @click="fileInput?.click()">{{ t('上传 Markdown') }}</button>
        </div>
      </div>
      <input ref="fileInput" type="file" accept=".md,text/markdown" hidden @change="readFile" />
    </header>
    <label v-if="!preview" class="skill-search">
      <Search :size="15" aria-hidden="true" />
      <input v-model="query" type="search" :aria-label="t('搜索 Skill')" :placeholder="t('搜索 Skill')" />
    </label>
    <p v-if="errorText" role="alert" class="skill-error">{{ errorText }} <button type="button" @click="load">{{ t('刷新') }}</button></p>
    <div v-if="preview" class="skill-items">
      <strong>{{ preview.fileName }}</strong>
      <pre>{{ preview.text }}</pre>
      <button type="button" :disabled="disabled || saving" @click="save">{{ t('保存并选用') }}</button>
      <button type="button" :disabled="saving" @click="preview = undefined">{{ t('取消') }}</button>
    </div>
    <div v-else class="skill-items">
      <p v-if="loading" role="status">{{ t('加载中…') }}</p>
      <p v-else-if="!visible.length">{{ t(query ? '没有匹配的 Skill' : managing ? '还没有上传 Skill' : '暂无可用 Skill') }}</p>
      <div v-for="skill in visible" :key="skill.id" class="skill-item">
        <button type="button" class="skill-row" :aria-pressed="selected?.id === skill.id" :disabled="disabled || saving" @click="emit('select', skill)">
          <span class="skill-icon"><Wrench :size="13" aria-hidden="true" /></span>
          <span class="skill-summary"><strong>{{ skill.name }}</strong><small v-if="skill.description">{{ skill.description }}</small></span>
          <Check v-if="selected?.id === skill.id" :size="14" aria-hidden="true" />
        </button>
        <template v-if="managing && !skill.official">
          <button v-if="pendingRemoval !== skill.id" type="button" :disabled="disabled || saving" @click="pendingRemoval = skill.id">{{ t('删除') }}</button>
          <template v-else>
            <button type="button" :disabled="disabled || saving" @click="remove(skill)">{{ t('确认删除') }}</button>
            <button type="button" :disabled="saving" @click="pendingRemoval = ''">{{ t('取消') }}</button>
          </template>
        </template>
      </div>
    </div>
  </section>
</template>

<style scoped>
.agent-skills { position: absolute; bottom: 54px; inset-inline: 16px; z-index: 5; border-radius: 11px; background: var(--agent-bg, #212121); border: 1px solid var(--agent-border, #292f3b); color: var(--agent-text, #e8eaf0); box-shadow: 0 14px 40px #0007; font-size: 12px; }
.agent-skills button { border: 0; color: inherit; cursor: pointer; font: inherit; background: transparent; border-radius: 6px; padding: 6px 8px; }
.agent-skills button:hover:not(:disabled), .agent-skills button[aria-pressed='true'] { background: var(--agent-chip, #272f3a); }
.agent-skills button:disabled { opacity: .5; cursor: default; }
.skill-head { display: flex; align-items: center; gap: 6px; padding: 11px 11px 8px; }
.skill-head > strong { flex: 1; min-width: 0; font-size: 13px; }
.skill-head button.skill-head-action { display: inline-flex; align-items: center; gap: 4px; padding: 5px 8px; border-radius: 999px; border: 1px solid var(--agent-border); background: var(--agent-chip); }
.skill-create { position: relative; }
.skill-create-menu { position: absolute; z-index: 2; top: calc(100% + 5px); right: 0; width: max-content; padding: 4px; border-radius: 8px; border: 1px solid var(--agent-border); background: var(--agent-panel); box-shadow: 0 7px 18px #0006; }
.skill-search { margin: 2px 11px 5px; padding-inline: 10px; display: flex; align-items: center; gap: 7px; border-radius: 7px; border: 1px solid var(--agent-border); background: var(--agent-composer); color: var(--agent-muted); }
.skill-search input { min-width: 0; width: 100%; padding-block: 8px; border: 0; outline: none; background: transparent; color: var(--agent-text); font: inherit; }
.skill-search:focus-within { border-color: var(--agent-muted); }
.skill-items { max-height: min(42dvh, 310px); overflow: auto; padding: 4px 10px 9px; }
.skill-items p { margin: 8px; color: var(--agent-muted, #a1aaba); }
.skill-item { display: flex; align-items: center; gap: 4px; }
.agent-skills button.skill-row { display: flex; align-items: center; gap: 9px; flex: 1; width: 100%; min-width: 0; padding: 8px; text-align: left; }
.skill-icon { display: grid; flex: none; width: 30px; height: 30px; place-items: center; border-radius: 8px; border: 1px solid var(--agent-border); background: var(--agent-chip); }
.skill-summary { flex: 1; min-width: 0; }
.skill-row strong, .skill-row small { display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.skill-row small { color: var(--agent-muted, #a1aaba); margin-top: 3px; }
.skill-error { color: #ff999c; margin: 6px 8px; }
.skill-items pre { max-height: 130px; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; background: var(--agent-chip, #272f3a); padding: 8px; border-radius: 7px; }
</style>
