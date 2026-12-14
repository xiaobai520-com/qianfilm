<script setup lang="ts">
/**
 * 创作模板：内置模板 + 个人模板；套用模板填入首页创作输入框（localStorage 桥接）。
 *
 * 排版（2026-11-11 重做）：
 *   顶部概览（模板数/内置/个人）→ 工具条（搜索、在用/归档分段、来源筛选、新建）
 *   → 卡片网格（顶部渐变条 + 类型徽标 + 结构预览 + 参数胶囊 + 操作区）。
 * 样式写在 styles/overrides.css 末节（tpl-* 前缀）。
 */
import { computed, nextTick, onMounted, ref, watch, type Ref } from 'vue'
import { useRouter } from 'vue-router'
import { toast } from '@/composables/toast'
import { confirmDialog } from '@/composables/confirm'
import { applyTemplate, TEMPLATE_FIELDS, type Template } from '@/utils/story-core'
import {
  listTemplates, createTemplate, patchTemplate, getTemplate, listHistory, restoreResource,
  type HistoryRow,
} from '@/api/writing'
import { t as tr } from '@/i18n'

const router = useRouter()

const templates = ref<Template[]>([])
const loading = ref(false)
const filterQuery = ref('')
const showArchived = ref(false)
const sourceFilter = ref<'all' | 'builtin' | 'mine'>('all')

const visible = computed(() =>
  templates.value.filter(
    (t) =>
      t.archived === showArchived.value &&
      (sourceFilter.value === 'all' || (sourceFilter.value === 'builtin') === !!t.builtin) &&
      (t.name + ' ' + t.description).toLowerCase().includes(filterQuery.value.toLowerCase()),
  ),
)

// ---------- 展示派生数据 ----------

const builtinCount = computed(() => templates.value.filter((t) => t.builtin && !t.archived).length)
const mineCount = computed(() => templates.value.filter((t) => !t.builtin && !t.archived).length)
const archivedCount = computed(() => templates.value.filter((t) => t.archived).length)

const INPUT_MODE_LABEL: Record<string, string> = {
  idea: '故事想法',
  novel: '小说改编',
  adapt: '剧本改编',
  script: '原版剧本',
}

function modeLabel(mode: string): string {
  return INPUT_MODE_LABEL[mode] || mode
}

/** 把模板正文压成一段预览，占位符切成可高亮的片段 */
function promptSegments(prompt: string): Array<{ text: string; v: boolean }> {
  return prompt
    .replace(/\s+/g, ' ')
    .trim()
    .slice(0, 110)
    .split(/(\{\{[^}]+\}\})/g)
    .filter(Boolean)
    .map((s) => ({ text: s, v: s.startsWith('{{') }))
}

async function load() {
  loading.value = true
  try {
    templates.value = await listTemplates()
  } catch (err) {
    toast(err instanceof Error ? err.message : '加载失败', true)
  } finally {
    loading.value = false
  }
}

// ---------- 新建 / 编辑模板 ----------

const formOpen = ref(false)
const editingId = ref('')

/**
 * 弹窗开关 → dialog.showModal()。
 *
 * 之前模板里写的是 `<dialog :open="xxx">`：那只是把 open 属性置上（非模态显示），
 * dialog 仍然留在普通文档流里，会被 `.story-page`／工作区的 overflow/transform
 * 裁掉，视觉上就是「点了按钮没反应」。走 showModal() 才会进 top layer，
 * 不受祖先容器裁剪影响，同时拿到 ::backdrop 和 ESC 关闭。
 */
const formDlg = ref<HTMLDialogElement | null>(null)
const applyDlg = ref<HTMLDialogElement | null>(null)
const historyDlg = ref<HTMLDialogElement | null>(null)

function bindModal(open: Ref<boolean>, el: Ref<HTMLDialogElement | null>) {
  watch(open, async (isOpen) => {
    await nextTick()
    const d = el.value
    if (!d) return
    if (isOpen && !d.open) d.showModal()
    else if (!isOpen && d.open) d.close()
  })
}
// 模板里不能直接写字面 {{xx}}（内层 }} 会终止 Vue 插值），放 script 常量
const placeholderHint = '支持 {{主角}}、{{场景}}、{{冲突}}、{{结局}} 四个占位符，也可直接保存固定文本。'
interface TemplateForm {
  name: string
  description: string
  prompt: string
  inputMode: string
  style: string
  ratio: string
  duration: number
  language: string
  defaults: Record<string, string>
}
const form = ref<TemplateForm>({
  name: '',
  description: '',
  prompt: '主角：{{主角}}\n场景：{{场景}}\n冲突：{{冲突}}\n结局：{{结局}}',
  inputMode: 'idea',
  style: '2D 简笔画',
  ratio: '16:9',
  duration: 60,
  language: '中文',
  defaults: { 主角: '', 场景: '', 冲突: '', 结局: '' },
})

function openNew() {
  editingId.value = ''
  form.value = {
    name: '',
    description: '',
    prompt: '主角：{{主角}}\n场景：{{场景}}\n冲突：{{冲突}}\n结局：{{结局}}',
    inputMode: 'idea',
    style: '2D 简笔画',
    ratio: '16:9',
    duration: 60,
    language: '中文',
    defaults: { 主角: '', 场景: '', 冲突: '', 结局: '' },
  }
  formOpen.value = true
}

function openEdit(t: Template) {
  editingId.value = t.builtin ? '' : t.id
  form.value = {
    name: t.builtin ? t.name.slice(0, 73) + ' · 我的' : t.name,
    description: t.description,
    prompt: t.prompt,
    inputMode: t.inputMode,
    style: t.style,
    ratio: t.ratio,
    duration: t.duration,
    language: t.language,
    defaults: { ...t.defaults },
  }
  formOpen.value = true
}

async function saveForm() {
  const body: Record<string, unknown> = {
    name: form.value.name,
    description: form.value.description,
    prompt: form.value.prompt,
    inputMode: form.value.inputMode,
    style: form.value.style,
    ratio: form.value.ratio,
    duration: form.value.duration,
    language: form.value.language,
    defaults: form.value.defaults,
  }
  try {
    if (editingId.value) {
      const cur = templates.value.find((t) => t.id === editingId.value)
      await patchTemplate(editingId.value, { ...body, revision: cur?.revision ?? 1 })
    } else {
      await createTemplate(body)
    }
    formOpen.value = false
    await load()
    toast(tr('个人模板已保存'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '保存失败', true)
  }
}

// ---------- 套用模板 ----------

const applyOpen = ref(false)
const applying = ref<Template | null>(null)
const applyValues = ref<Record<string, string>>({})

function openApply(t: Template) {
  applying.value = t
  applyValues.value = { ...t.defaults }
  applyOpen.value = true
}

async function doApply() {
  if (!applying.value) return
  try {
    const draft = applyTemplate(applying.value, applyValues.value)
    // 桥接到首页：写入 localStorage，HomeView 启动时读取
    localStorage.setItem('qianfilm-home-draft', JSON.stringify(draft))
    applyOpen.value = false
    toast(tr('模板已套用，请检查内容后开始创作'))
    await router.push('/home')
  } catch (err) {
    toast(err instanceof Error ? err.message : '套用失败', true)
  }
}

// ---------- 归档 / 历史 ----------

async function toggleArchive(t: Template) {
  try {
    await patchTemplate(t.id, { revision: t.revision, action: 'archive', archived: !t.archived })
    await load()
  } catch (err) {
    toast(err instanceof Error ? err.message : '操作失败', true)
  }
}

const historyOpen = ref(false)
const historyRows = ref<HistoryRow[]>([])
const historyId = ref('')
const historyRevision = ref(1)

async function openHistory(t: Template) {
  try {
    historyRows.value = await listHistory('templates', t.id)
    historyId.value = t.id
    historyRevision.value = t.revision
    historyOpen.value = true
  } catch (err) {
    toast(err instanceof Error ? err.message : '加载历史失败', true)
  }
}

async function doRestore(version: number) {
  if (!(await confirmDialog(tr('恢复资料版本？\\n当前内容会保留在历史记录。')))) return
  try {
    await restoreResource('templates', historyId.value, { revision: historyRevision.value, version })
    historyOpen.value = false
    await load()
    toast(tr('资料已恢复'))
  } catch (err) {
    toast(err instanceof Error ? err.message : '恢复失败', true)
  }
}

function fmtDate(v: string) {
  return new Date(v).toLocaleString()
}

// 三个 dialog 都在这里统一绑定（此时所有 open ref 已声明）
bindModal(formOpen, formDlg)
bindModal(applyOpen, applyDlg)
bindModal(historyOpen, historyDlg)

onMounted(load)
</script>

<template>
  <main class="page tpl-page">
    <header class="tpl-hero">
      <div class="tpl-hero-copy">
        <p class="tpl-kicker">{{ tr('STORY BLUEPRINTS') }}</p>
        <h1>{{ tr('创作模板') }}</h1>
        <p>{{ tr('选择故事结构，填写人物和冲突，再开始创作。套用模板不会调用 AI。') }}</p>
      </div>
      <dl class="tpl-stats">
        <div>
          <dt>{{ tr('内置') }}</dt>
          <dd>{{ builtinCount }}</dd>
        </div>
        <div>
          <dt>{{ tr('个人') }}</dt>
          <dd>{{ mineCount }}</dd>
        </div>
        <div>
          <dt>{{ tr('已归档') }}</dt>
          <dd>{{ archivedCount }}</dd>
        </div>
      </dl>
    </header>

    <div class="tpl-bar">
      <div class="tpl-search">
        <input v-model="filterQuery" type="search" :aria-label="tr('搜索创作模板')" :placeholder="tr('搜索模板名称或说明')" />
        <button class="btn small" type="button" @click="filterQuery = filterQuery.trim()">{{ tr('搜索') }}</button>
      </div>

      <div class="tpl-segment" role="tablist" :aria-label="tr('模板来源')">
        <button type="button" role="tab" :aria-selected="sourceFilter === 'all'" :class="{ active: sourceFilter === 'all' }" @click="sourceFilter = 'all'">{{ tr('全部') }}</button>
        <button type="button" role="tab" :aria-selected="sourceFilter === 'builtin'" :class="{ active: sourceFilter === 'builtin' }" @click="sourceFilter = 'builtin'">{{ tr('内置模板') }}</button>
        <button type="button" role="tab" :aria-selected="sourceFilter === 'mine'" :class="{ active: sourceFilter === 'mine' }" @click="sourceFilter = 'mine'">{{ tr('个人模板') }}</button>
      </div>

      <div class="tpl-bar-right">
        <button class="btn small ghost" type="button" @click="showArchived = !showArchived">
          {{ showArchived ? tr('查看在用模板') : tr('查看已归档') }}
        </button>
        <button class="btn primary small" type="button" @click="openNew()">+ {{ tr('新建个人模板') }}</button>
      </div>
    </div>

    <div class="tpl-grid">
      <article v-for="t in visible" :key="t.id" class="tpl-card" :class="{ archived: t.archived }">
        <span class="tpl-card-glow" aria-hidden="true" />
        <header class="tpl-card-head">
          <span class="tpl-card-badge" :class="{ builtin: t.builtin }">{{ t.builtin ? tr('内置模板') : tr('个人模板') }}</span>
          <span class="tpl-card-mode">{{ tr(modeLabel(t.inputMode)) }}</span>
        </header>

        <h2 class="tpl-card-name" :title="t.name">{{ t.name }}</h2>
        <p class="tpl-card-desc">{{ t.description || tr('未填写用途说明') }}</p>

        <div class="tpl-card-chips">
          <span class="tpl-chip">{{ t.ratio }}</span>
          <span class="tpl-chip">{{ t.duration }} {{ tr('秒') }}</span>
          <span class="tpl-chip" :title="t.style">{{ t.style }}</span>
          <span class="tpl-chip">{{ tr(t.language) }}</span>
        </div>

        <div class="tpl-prompt">
          <span v-for="(seg, i) in promptSegments(t.prompt)" :key="i" :class="{ v: seg.v }">{{ seg.text }}</span>
        </div>

        <div class="tpl-card-actions">
          <button class="btn primary small" type="button" :disabled="t.archived" @click="openApply(t)">{{ tr('套用模板') }}</button>
          <button class="btn small" type="button" :disabled="t.archived" @click="openEdit(t)">
            {{ t.builtin ? tr('复制编辑') : tr('编辑') }}
          </button>
          <template v-if="!t.builtin">
            <button class="btn small ghost" type="button" @click="toggleArchive(t)">{{ t.archived ? tr('恢复') : tr('归档') }}</button>
            <button class="btn small ghost" type="button" @click="openHistory(t)">{{ tr('历史') }}</button>
          </template>
        </div>
      </article>

      <div v-if="!visible.length" class="tpl-empty">
        <span class="tpl-empty-mark" aria-hidden="true">◇</span>
        <h3>{{ filterQuery ? tr('没有匹配的模板') : showArchived ? tr('没有已归档的模板') : tr('还没有个人模板') }}</h3>
        <p>{{ tr('用模板把故事结构固定下来，下次创作直接套用。') }}</p>
        <button class="btn primary small" type="button" @click="openNew()">{{ tr('新建个人模板') }}</button>
      </div>
    </div>

    <!-- 模板表单 dialog -->
    <dialog ref="formDlg" @close="formOpen = false">
      <div class="dialog-head">
        <h3>{{ editingId ? tr('编辑创作模板') : tr('新建创作模板') }}</h3>
        <button class="icon-btn" type="button" @click="formOpen = false">×</button>
      </div>
      <div class="dialog-body">
        <form @submit.prevent="saveForm()">
          <div class="form-field"><label>{{ tr('模板名称') }}<input v-model="form.name" maxlength="80" required /></label></div>
          <div class="form-field"><label>{{ tr('用途说明') }}<input v-model="form.description" maxlength="240" /></label></div>
          <div class="form-field">
            <label>{{ tr('模板正文') }}<textarea v-model="form.prompt" maxlength="50000" required /></label>
            <small>{{ placeholderHint }}</small>
          </div>
          <div class="form-field two">
            <label v-for="k in TEMPLATE_FIELDS" :key="k">{{ k }}默认值<input v-model="form.defaults[k]" maxlength="500" /></label>
          </div>
          <div class="form-field">
            <label>
              {{ tr('创作类型') }}
              <select v-model="form.inputMode">
                <option value="idea">{{ tr('故事想法') }}</option>
                <option value="novel">{{ tr('小说改编') }}</option>
                <option value="adapt">{{ tr('剧本改编') }}</option>
                <option value="script">{{ tr('原版剧本') }}</option>
              </select>
            </label>
          </div>
          <div class="form-field two">
            <label>{{ tr('画面比例') }}<select v-model="form.ratio"><option>16:9</option><option>9:16</option><option>1:1</option></select></label>
            <label>{{ tr('单集目标时长（秒）') }}<input v-model.number="form.duration" type="number" min="5" max="600" /></label>
          </div>
          <div class="form-field two">
            <label>{{ tr('画风') }}<input v-model="form.style" maxlength="100" /></label>
            <label>{{ tr('对白语言') }}<select v-model="form.language"><option>{{ tr('自动') }}</option><option>{{ tr('中文') }}</option><option>{{ tr('英语') }}</option><option>{{ tr('日语') }}</option><option>{{ tr('韩语') }}</option><option>{{ tr('西班牙语') }}</option></select></label>
          </div>
          <div class="dialog-footer"><button class="btn primary" type="submit">{{ tr('保存个人模板') }}</button></div>
        </form>
      </div>
    </dialog>

    <!-- 套用模板 dialog -->
    <dialog ref="applyDlg" @close="applyOpen = false">
      <div class="dialog-head">
        <h3>套用：{{ applying?.name }}</h3>
        <button class="icon-btn" type="button" @click="applyOpen = false">×</button>
      </div>
      <div class="dialog-body">
        <form @submit.prevent="doApply()">
          <p>{{ applying?.description }}</p>
          <div
            v-for="k in TEMPLATE_FIELDS.filter((k) => applying?.prompt.includes('{{' + k + '}}'))"
            :key="k"
            class="form-field"
          >
            <label>{{ k }}<textarea v-model="applyValues[k]" maxlength="500" required /></label>
          </div>
          <label>{{ tr('模板预览') }}<textarea readonly :value="applying?.prompt" /></label>
          <div class="dialog-footer"><button class="btn primary" type="submit">{{ tr('填入创作输入框') }}</button></div>
        </form>
      </div>
    </dialog>

    <!-- 历史 dialog -->
    <dialog ref="historyDlg" @close="historyOpen = false">
      <div class="dialog-head"><h3>{{ tr('资料修订历史') }}</h3><button class="icon-btn" type="button" @click="historyOpen = false">×</button></div>
      <div class="dialog-body">
        <p>{{ tr('保留最近 5 次修改。恢复会保留当前内容为新的历史记录。') }}</p>
        <div class="story-history-list">
          <div v-for="h in historyRows" :key="h.version">
            <span>版本 {{ h.version }} · {{ fmtDate(h.created_at) }}</span>
            <button class="btn small" type="button" @click="doRestore(h.version)">{{ tr('恢复此版本') }}</button>
          </div>
          <p v-if="!historyRows.length">{{ tr('尚无历史修改。') }}</p>
        </div>
      </div>
    </dialog>
  </main>
</template>
