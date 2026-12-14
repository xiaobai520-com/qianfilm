<!--
  套餐「生效权限」编辑器。

  和上面的权益文案不同：这里每一项都会被后端真正读取 ——
  报价（billing.Quote）、入队（ApplyJobModels）、worker 执行（withJobModels）、
  /config 下拉过滤、创建项目，全都要过这一层。所以空值的语义必须是「不限」，
  否则新建一个套餐就等于把用户锁死。

  直接改 props.ent 的内部字段（父组件用 reactive 持有草稿），脏标记由父组件比对快照得出。
-->
<template>
  <div class="ent" :class="{ 'ent-wide': wide }">
    <div class="ent-head">
      <span class="ent-title">生效权限</span>
      <ElTag size="small" :type="limited ? 'warning' : 'info'" effect="plain">
        {{ limited ? '本套餐受限' : '不限（跟随全局）' }}
      </ElTag>
      <span class="ent-gap"></span>
      <ElButton v-if="limited" size="small" text @click="resetAll">清空限制</ElButton>
    </div>

    <p class="ent-hint model-help">每类都可多选，留空沿用系统配置。没有模型选择器的任务使用该类首个可用模型。</p>
    <div class="ent-grid">
      <label v-for="{ kind, label } in modelKinds" :key="kind" class="ent-field">
        <span class="ent-label">{{ label }}</span>
        <ElSelect
          v-model="ent.models[kind]"
          :aria-label="label"
          size="small"
          multiple
          filterable
          collapse-tags
          collapse-tags-tooltip
          clearable
          placeholder="跟随系统配置"
        >
          <ElOption v-for="m in withSaved(catalog[kind], ent.models[kind])" :key="m" :label="m" :value="m" />
        </ElSelect>
      </label>

      <label class="ent-field">
        <span class="ent-label">视频清晰度上限</span>
        <ElSelect
          v-model="ent.features.maxResolution"
          size="small"
          clearable
          placeholder="不限"
        >
          <ElOption v-for="r in withSaved(resolutions, [ent.features.maxResolution])" :key="r" :label="r" :value="r" />
        </ElSelect>
        <span class="ent-hint">超过上限的清晰度提交时会被拦</span>
      </label>

      <div class="ent-field">
        <span class="ent-label">画布模式</span>
        <div class="ent-switch">
          <ElSwitch v-model="ent.features.canvas" size="small" />
          <span class="ent-switch-text">{{ ent.features.canvas ? '允许创建' : '禁止创建' }}</span>
        </div>
        <span class="ent-hint">关掉后创建项目只能走原版分镜流程</span>
      </div>

      <label class="ent-field">
        <span class="ent-label">项目数上限</span>
        <ElInputNumber
          v-model="ent.limits.projects"
          size="small"
          :min="0"
          :max="100000"
          :step="1"
          controls-position="right"
        />
        <span class="ent-hint">0 = 用全局配置</span>
      </label>

      <label class="ent-field">
        <span class="ent-label">存储上限（MB）</span>
        <ElInputNumber
          v-model="ent.limits.storageMB"
          size="small"
          :min="0"
          :max="10000000"
          :step="100"
          controls-position="right"
        />
        <span class="ent-hint">0 = 用全局配置</span>
      </label>

      <label class="ent-field">
        <span class="ent-label">每日 AI 次数</span>
        <ElInputNumber
          v-model="ent.limits.dailyAI"
          size="small"
          :min="0"
          :max="1000000"
          :step="10"
          controls-position="right"
        />
        <span class="ent-hint">0 = 用全局配置</span>
      </label>

      <label class="ent-field">
        <span class="ent-label">一键图片并发</span>
        <ElInputNumber
          v-model="ent.limits.imageParallel"
          size="small"
          :min="0"
          :max="100"
          :step="1"
          controls-position="right"
        />
        <span class="ent-hint">0 = 不限；一键批量出图同时跑几张</span>
      </label>

      <label class="ent-field">
        <span class="ent-label">一键视频并发</span>
        <ElInputNumber
          v-model="ent.limits.videoParallel"
          size="small"
          :min="0"
          :max="100"
          :step="1"
          controls-position="right"
        />
        <span class="ent-hint">0 = 不限；一键生成多个分段视频时同时跑几段</span>
      </label>

      <label class="ent-field">
        <span class="ent-label">画布节点并发</span>
        <ElInputNumber
          v-model="ent.limits.canvasParallel"
          size="small"
          :min="0"
          :max="100"
          :step="1"
          controls-position="right"
        />
        <span class="ent-hint">0 = 不限；画布一次最多同时执行几个互不依赖的节点</span>
      </label>
    </div>
  </div>
</template>

<script setup lang="ts">
  import type { Entitlements, ModelCatalog } from './types'

  const props = defineProps<{
    /** 父组件持有的 reactive 草稿，这里只改内部字段 */
    ent: Entitlements
    catalog: ModelCatalog
    resolutions: string[]
    /** 免费档独占一行，宽屏下多铺几列，避免单个下拉拉得过长 */
    wide?: boolean
  }>()

  const modelKinds = [
    { kind: 'text', label: '文本模型' },
    { kind: 'image', label: '图片模型' },
    { kind: 'video', label: '视频模型' },
    { kind: 'speech', label: '配音模型' }
  ] as const

  function withSaved(options: string[], saved: string[]) {
    return [...new Set([...options, ...saved].filter(Boolean))]
  }

  /** 与后端 Entitlements.Active() 同口径：任何一项配了就算受限 */
  const limited = computed(
    () =>
      modelKinds.some(({ kind }) => props.ent.models[kind].length > 0) ||
      !props.ent.features.canvas ||
      !!props.ent.features.maxResolution ||
      props.ent.limits.projects > 0 ||
      props.ent.limits.storageMB > 0 ||
      props.ent.limits.dailyAI > 0 ||
      props.ent.limits.imageParallel > 0 ||
      props.ent.limits.videoParallel > 0 ||
      props.ent.limits.canvasParallel > 0
  )

  function resetAll() {
    for (const { kind } of modelKinds) props.ent.models[kind] = []
    props.ent.features.canvas = true
    props.ent.features.maxResolution = ''
    props.ent.limits.projects = 0
    props.ent.limits.storageMB = 0
    props.ent.limits.dailyAI = 0
    props.ent.limits.imageParallel = 0
    props.ent.limits.videoParallel = 0
    props.ent.limits.canvasParallel = 0
  }
</script>

<style scoped>
  .ent {
    border-top: 1px dashed var(--el-border-color-lighter);
    padding: 10px 14px 12px;
    background: var(--el-fill-color-blank);
  }

  .ent-head {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-bottom: 8px;
  }

  .ent-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--el-text-color-primary);
  }

  .ent-gap {
    flex: 1;
  }

  .ent-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 10px 12px;
  }

  .model-help { margin-bottom: 10px; }

  /* 免费档独占整行，铺 4 列；≥1500px 时铺 6 列，一行放下全部九项 */
  .ent-wide .ent-grid {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }

  @media (min-width: 1500px) {
    .ent-wide .ent-grid {
      grid-template-columns: repeat(6, minmax(0, 1fr));
    }
  }

  .ent-field {
    display: flex;
    flex-direction: column;
    gap: 4px;
    min-width: 0;
  }

  .ent-label {
    font-size: 12px;
    color: var(--el-text-color-regular);
  }

  .ent-hint {
    font-size: 11px;
    line-height: 1.35;
    color: var(--el-text-color-placeholder);
  }

  .ent-switch {
    display: flex;
    align-items: center;
    gap: 8px;
    height: 24px;
  }

  .ent-switch-text {
    font-size: 12px;
    color: var(--el-text-color-regular);
  }

  @media (max-width: 900px) {
    .ent-grid {
      grid-template-columns: 1fr;
    }
  }
</style>
