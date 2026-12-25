<script setup lang="ts">
/**
 * 资产卡片，对应原项目 app.js:322 的 assetCard(a, projectId, management)。
 *
 * 结构（一字不差）：
 *   article.asset-card[.turnaround]
 *     > [button.asset-remove]        ← 只在「项目内且本集引用」时出现
 *     > div.asset-image
 *         > img | icon(kindIcon[kind])
 *         > span.badge            ← kinds[kind]（示例图时再拼 ' · 示例图'）
 *     > div.asset-card-body
 *         > h3[title]  + p
 *         > div.actions           ← 三分支：本项目 / 别的项目 / 全局资产
 *         > div.section-note      ← 只有带 projectTitle 时才出现
 *
 * .actions 的内容按原版三段拼接：
 *   1) 主操作：本项目=编辑/重绘/上传(+版本)；别的项目=打开项目；全局=编辑文字 + 「可复制到项目」
 *   2) storyTools.assetAction → 「设定版本」
 *   3) assetTools.cardActions → 「形象管理 / 声音素材」+「角色声音（· 已绑定）」
 *
 * 三个调用方（工作台 stage-2、资产中心、资产库弹窗）共用这一份，改结构只改这里。
 */
import { computed } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import { kindIcon, kinds } from '@/utils/format'
import { mediaUrl } from '@/utils/media'
import { openPreview } from '@/composables/imagePreview'
import type { Asset, MediaRef } from '@/types'
import { voiceDesignEnabled } from '@/config/studio'
import { t } from '@/i18n'

const props = withDefaults(
  defineProps<{
    asset: Asset
    /** 资产所属项目 id；为空表示全局资产 */
    projectId?: string
    /** 当前打开的项目 id —— 与 projectId 相同才渲染「编辑 / 重绘 / 上传」 */
    currentProjectId?: string
    /** 兼容旧调用：等价于 projectId === currentProjectId */
    inProject?: boolean
    /** 演示图会在角标后追加 " · 示例图" */
    demo?: boolean
    /** 本集引用了这个资产 → 显示移除按钮 */
    removable?: boolean
    /** 资产中心的条目把来源项目名放在 entry 上，不在 asset 里 */
    projectTitle?: string
    /**
     * 允许在「全局资产」分支也渲染「生成 / 重绘」。
     * 原版资产中心只给当前项目内的资产这个按钮，全局条目只有「编辑文字」；
     * v2 的素材库支持直接出图（POST /assets/:id/jobs），所以由调用方显式开启。
     */
    generatable?: boolean
    /** 该资产正在生成：按钮置灰并显示「生成中…」 */
    generating?: boolean
    /** 图片模型未就绪等硬性条件不满足 */
    generateDisabled?: boolean
    /** 置灰时的悬浮说明 */
    generateHint?: string
    /** 项目内的角色、场景和道具可绑定视频参考声音。 */
    soundBinding?: boolean
    /**
     * 允许彻底删除这个资产（渲染「删除」按钮）。
     *
     * 由调用方显式开启，因为两处语义不同：
     *   - 项目工作台：删的是项目内资产（后端连带清理镜头引用）；
     *   - 资产中心：删的可能是全局库条目，也可能是某个项目里的资产。
     * 与 removable（仅从本集移出）是两颗不同的按钮，不要合并。
     */
    deletable?: boolean
  }>(),
  {
    projectId: '',
    currentProjectId: '',
    inProject: false,
    demo: false,
    removable: false,
    projectTitle: '',
    generatable: false,
    generating: false,
    generateDisabled: false,
    generateHint: '',
    deletable: false,
  },
)

const emit = defineEmits<{
  (e: 'edit', id: string): void
  (e: 'generate', id: string): void
  (e: 'upload', id: string): void
  (e: 'remove', id: string): void
  (e: 'delete', id: string): void
  (e: 'versions', id: string): void
  (e: 'manage', id: string): void
  (e: 'voice', id: string): void
  (e: 'look', id: string, lookId: string): void
}>()

const image = computed(() => (props.asset.image ? mediaUrl(refUrl(props.asset.image)) : ''))
const badge = computed(() => kinds[props.asset.kind] + (image.value && props.demo ? ' · 示例图' : ''))
const icon = computed(() => kindIcon[props.asset.kind] || 'film')
const description = computed(() => props.asset.description || '尚未填写描述')

function refUrl(value: MediaRef | string): string {
  return typeof value === 'string' ? value : value.url
}

/** 原版判断是 `projectId === state.project?.id`，也就是「当前打开的项目」 */
const isCurrent = computed(
  () => props.inProject || (!!props.projectId && props.projectId === props.currentProjectId),
)
const hasProject = computed(() => Boolean(props.projectId))
const isCharacter = computed(() => props.asset.kind === 'character')
const isVoice = computed(() => props.asset.kind === 'voice')
const voiceBound = computed(() => Boolean(
  props.asset.voiceSample?.url || (isCharacter.value && (props.asset.audio || (voiceDesignEnabled.value && props.asset.speechVoice))),
))

/** 生图按钮文案与悬浮说明：生成中 > 不可用原因 > 生成/重绘 */
const generateLabel = computed(() =>
  props.generating ? t('生成中…') : props.asset.image ? t('重绘') : t('生成'),
)
const generateTitle = computed(() => {
  if (props.generating) return t('生成中…')
  return (props.generateDisabled && props.generateHint) || generateLabel.value
})

/**
 * 造型列表，对齐原版 appearance-core.js::appearances(a)：
 * 非角色返回空；角色没有 appearances 数组时兜底一档「初始造型」。
 */
function looksOf(a: Asset): Array<{ id: string; name: string; image: string }> {
  if (a.kind !== 'character') return []
  if (a.appearances?.length) {
    return a.appearances.map((l) => ({ id: l.id, name: l.name, image: l.image || '' }))
  }
  return [{ id: 'initial', name: '初始造型', image: a.image || '' }]
}

/**
 * 卡片下方「N 套角色造型」区块。
 * 对齐原版 asset-ui.js:78 cardLooks(a, projectId)：
 *   `projectId === state.project?.id && list.length > 1` 才渲染
 *   —— 只有一套造型时显示它没有意义（就是主图），还会把卡片撑高。
 * 之前 CSS（.asset-look-summary，复刻自原版 style.css）早就搬过来了，
 * 但模板里一直没有这段结构，等于「子形象生成了却看不见」。
 */
const cardLooks = computed(() => {
  if (!isCharacter.value || !isCurrent.value) return []
  const list = looksOf(props.asset)
  return list.length > 1 ? list : []
})

/**
 * 点封面开预览。
 *
 * 全局委托（imagePreview.ts）已经会处理带 data-preview-image 的元素，
 * 这里仍然显式调一次，是为了让键盘（回车/空格）也能走到同一条路径 ——
 * 委托只监听 click，键盘事件不会派生成 click。
 * openPreview 是幂等的：同一个 tick 里连开两次只是把同一组值再写一遍。
 */
function openCardPreview() {
  if (!image.value) return
  openPreview(image.value, props.asset.name)
}
</script>

<template>
  <article class="asset-card" :class="{ turnaround: asset.imageLayout === 'turnaround' }">
    <button
      v-if="removable"
      type="button"
      class="asset-remove"
      :aria-label="`从本集移除：${asset.name}`"
      :title="`从本集移除：${asset.name}`"
      @click="emit('remove', asset.id)"
    >
      <span aria-hidden="true">×</span>
    </button>

    <!-- 封面即预览入口（原版 asset-ui.js 只在详情弹窗里挂 data-preview-image，
         卡片封面点了没反应；这里补上，对应「在外面点击图片也能预览」）。

         鼠标/触摸点击由全局委托（composables/imagePreview.ts）统一处理，
         所以这里不写 @click —— 写了会和委托重复触发。
         键盘不走 click，必须单独挂 keydown，否则键盘用户点不到预览。

         用 div 不用 button：.asset-image 里已有绝对定位的 badge，
         套进 button 会继承按钮的居中与字体继承，badge 位置会错。 -->
    <div
      class="asset-image"
      :class="{ 'is-previewable': image }"
      :data-preview-image="image || undefined"
      :data-preview-title="asset.name"
      :role="image ? 'button' : undefined"
      :tabindex="image ? 0 : undefined"
      :aria-label="image ? `${t('图片预览')}：${asset.name}` : undefined"
      @keydown.enter.prevent="openCardPreview"
      @keydown.space.prevent="openCardPreview"
    >
      <img v-if="image" :src="image" :alt="asset.name" loading="lazy" />
      <AppIcon v-else :name="icon" />
      <span class="badge">{{ badge }}</span>
    </div>

    <div class="asset-card-body">
      <h3 :title="asset.description || asset.name">{{ asset.name }}</h3>
      <p>{{ description }}</p>

      <!-- 角色造型一览（对齐原版 asset-ui.js cardLooks）：位置在描述之后、操作之前；
           至少两套才出现，只有一套时它就是主图，显示只会把卡片撑高。 -->
      <div v-if="cardLooks.length" class="asset-look-summary">
        <strong>{{ t('{0} 套角色造型', cardLooks.length) }}</strong>
        <div>
          <figure v-for="look in cardLooks" :key="look.id" :title="look.name">
            <img v-if="look.image" :src="mediaUrl(look.image)" :alt="look.name" loading="lazy" />
            <span v-else aria-hidden="true">♙</span>
            <figcaption>{{ look.name }}</figcaption>
          </figure>
        </div>
        <button class="btn small" type="button" @click="emit('look', asset.id, '')">
          {{ t('查看全部形象') }}
        </button>
      </div>

      <!-- 操作区拆两层：上层是这一张卡要「对它本身做什么」（编辑/生成/打开），
           下层是元操作（设定版本、形象管理、角色声音）。
           原来七颗按钮平铺一行，主次不分、还会折成三行把封面压小。 -->
      <div class="actions">
        <div class="actions-primary">
          <!-- 1) 主操作 -->
          <template v-if="isCurrent">
            <button class="btn small" type="button" @click="emit('edit', asset.id)">
              <AppIcon name="edit" />{{ t('编辑') }}
            </button>
            <template v-if="!isVoice">
              <button
                class="btn small soft"
                type="button"
                :title="generateTitle"
                :disabled="generating || generateDisabled"
                @click="emit('generate', asset.id)"
              >
                <AppIcon name="spark" />{{ generateLabel }}</button
              >
              <button
                class="icon-btn"
                type="button"
                :title="t('上传图片')"
                :aria-label="`为${asset.name}上传图片`"
                @click="emit('upload', asset.id)"
              >
                <AppIcon name="upload" />
              </button>
            </template>
            <button
              v-if="asset.versions?.length"
              class="icon-btn"
              type="button"
              :title="t('图片版本')"
              :aria-label="`查看${asset.name}图片版本`"
              @click="emit('versions', asset.id)"
            >
              <AppIcon name="clock" />
            </button>
          </template>
          <a v-else-if="hasProject" class="btn small" :href="`#/project/${projectId}/2`">
            {{ t('打开项目') }} <AppIcon name="arrow" />
          </a>
          <template v-else>
            <button class="btn small" type="button" @click="emit('edit', asset.id)">
              {{ t('编辑文字') }}
            </button>
            <button
              v-if="generatable && !isVoice"
              class="btn small soft"
              type="button"
              :title="generateTitle"
              :disabled="generating || generateDisabled"
              @click="emit('generate', asset.id)"
            >
              <AppIcon name="spark" />{{ generateLabel }}
            </button>
          </template>
          <span v-if="!isCurrent && !hasProject" class="badge">{{ t('可复制到项目') }}</span>
        </div>

        <div class="actions-secondary">
          <!-- 2) 设定版本 -->
          <button class="btn small ghost" type="button" @click="emit('versions', asset.id)">
            {{ t('设定版本') }}
          </button>

          <!-- 3) 声音素材（仅音色资产）
               「形象管理」入口已隐藏：角色/场景/道具点它打开的是和「编辑」
               完全同一个左右两栏详情弹窗，纯重复的一个按钮。
               只有 voice 的 legacyShow() 单栏是真正独立的，所以只留它。

               2026-11-20 用户要求「清除吧」：音色整条链路已关闭（没有配音合成），
               这个按钮点进去只剩一个没有任何可用操作的音频面板，一并收起。
               历史 voice 资产本身仍会显示（列表/徽标/删除都在），只是不再有管理入口。 -->
          <button v-if="isVoice && voiceDesignEnabled" class="btn small ghost" type="button" @click="emit('manage', asset.id)">
            {{ t('声音素材') }}
          </button>
          <button
            v-if="(soundBinding && !isVoice) || (isCharacter && voiceDesignEnabled)"
            class="btn small ghost"
            type="button"
            @click="emit('voice', asset.id)"
          >
            {{ t(soundBinding ? '参考声音' : '角色声音') }}{{ voiceBound ? t(' · 已绑定') : '' }}
          </button>
          <!-- 彻底删除：与封面左上角的「从本集移除」不是一件事。
               那颗只是把资产移出当前这一集（资产还在、可恢复）；
               这颗是把资产从整个项目/资产库拿掉。所以文案与位置都分开。 -->
          <button
            v-if="deletable"
            class="btn small ghost asset-delete"
            type="button"
            :title="`${t('删除')}：${asset.name}`"
            @click="emit('delete', asset.id)"
          >
            {{ t('删除') }}
          </button>
        </div>
      </div>

      <div v-if="projectTitle || asset.projectTitle" class="section-note">
        {{ projectTitle || asset.projectTitle }}
      </div>
    </div>
  </article>
</template>

<style scoped>
.asset-card .actions-secondary .asset-delete { color: #a82732; border: 1px solid #cf8a90; }
.asset-card .actions-secondary .asset-delete:hover { color: #8c1d26; background: #ffe7e8; }
:global(html:not([data-theme='light']) .asset-card .actions-secondary .asset-delete) { color: #ffb3b7; border-color: #a95259; background: #42252a; }
:global(html:not([data-theme='light']) .asset-card .actions-secondary .asset-delete:hover) { color: #fff1f2; background: #603239; }
</style>
