<!--
  模型与密钥（文本 / 图片 / 视频 / 配音）

  逻辑照搬创作端 web/src/views/AdminView.vue 的 providers tab：
  配置存数据库，保存后立即生效；密钥回传的是打码值，原样提交（或留空）表示沿用当前密钥。
-->
<template>
  <div class="admin-page p-4">
    <div class="provider-toolbar mb-4">
      <div>
        <h2 class="text-lg font-semibold">模型与密钥</h2>
        <p class="text-sm text-gray-500">选好网关后拉取该密钥可用的模型，再选择模型和参数。</p>
      </div>
      <ElButton :loading="catalogLoading[activeKind]" :disabled="loading || providersSaving" @click="loadCatalog(activeKind)">拉取上游</ElButton>
    </div>
    <ElTabs v-model="activeKind">
      <ElTabPane v-for="item in providerTabs" :key="item.kind" :label="item.label" :name="item.kind" />
    </ElTabs>
    <ElAlert v-if="catalogError[activeKind]" :title="catalogError[activeKind]" type="error" :closable="false" show-icon class="mb-4" />
    <p v-else-if="catalogs[activeKind]" class="provider-source mb-4">
      {{ catalogs[activeKind]?.length }} 个{{ providerTabs.find((item) => item.kind === activeKind)?.label }}模型来自上游。
      <template v-if="activeKind === 'image' || activeKind === 'video'">
        {{ choice(activeKind)?.parameterSource === 'upstream' ? '参数按上游返回值与千影支持范围取交集。' : '上游只返回模型时，参数按千影已适配的模型能力显示。' }}
      </template>
    </p>
    <ElAlert v-if="providers?.warning" :title="providers.warning" type="warning" :closable="false" class="mb-4" />
    <!-- ── 文本模型 ── -->
    <ElCard v-if="activeKind === 'text'" shadow="never" class="mb-4">
      <template #header>
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-medium">文本模型</span>
          <ElTag :type="provReady('text') ? 'success' : 'danger'" size="small">
            {{ provReady('text') ? '已就绪' : '未就绪' }}
          </ElTag>
          <ElTag v-if="provOverridden('text')" type="warning" size="small" effect="plain">
            改自数据库
          </ElTag>
          <span class="ml-auto text-xs text-gray-400">{{ provLine('text') }}</span>
        </div>
      </template>

      <ElForm label-width="120px">
        <ElRow :gutter="16">
          <ElCol :xs="24" :md="12">
            <ElFormItem label="接口类型">
              <ElSelect v-model="provForm.text.provider" placeholder="请选择">
                <ElOption label="兼容 OpenAI 接口" value="compatible" />
                <ElOption label="DeepSeek" value="deepseek" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="接口地址">
              <ElInput
                v-model="provForm.text.base"
                placeholder="https://api.yuanjet.com/v1"
                maxlength="255"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="API 密钥">
              <ElInput
                v-model="provForm.text.key"
                type="password"
                show-password
                autocomplete="off"
                placeholder="留空表示沿用当前密钥"
                maxlength="255"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="模型名称">
              <div class="flex w-full gap-2">
                <ElSelect
                  :model-value="modelSelectValue('text')"
                  placeholder="请选择"
                  class="flex-1"
                  @change="onModelSelect('text', $event)"
                >
                  <ElOption v-for="m in modelChoices('text')" :key="m" :label="m" :value="m" />
                  <ElOption label="自定义…" :value="CUSTOM_MODEL" />
                </ElSelect>
                <ElInput
                  v-if="provCustom.text"
                  v-model="provForm.text.model"
                  class="flex-1"
                  placeholder="手填模型名"
                />
              </div>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="启用模型">
              <ElSelect v-model="provForm.text.models" multiple filterable collapse-tags collapse-tags-tooltip placeholder="从上游清单选择启用模型">
                <ElOption v-for="m in modelChoices('text')" :key="m" :label="m" :value="m" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="最大输出 token">
              <ElInputNumber
                v-model="provForm.text.maxTokens"
                  :min="Math.min(1024, choice('text')?.maxOutputTokens || 1024)"
                  :max="choice('text')?.maxOutputTokens || 200000"
                :step="1024"
                style="width: 100%"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="思考档位">
              <ElSelect v-model="provForm.text.reasoningEffort" placeholder="默认（关闭思考）">
                <ElOption label="默认（关闭思考）" value="" />
                <ElOption v-for="effort in reasoningChoices" :key="effort" :label="effort" :value="effort" />
                <ElOption label="auto（交给服务商默认）" value="auto" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="超时（秒）">
              <ElInputNumber
                v-model="provForm.text.timeoutSeconds"
                :min="30"
                :max="3600"
                style="width: 100%"
              />
            </ElFormItem>
          </ElCol>
        </ElRow>
      </ElForm>
    </ElCard>

    <!-- ── 图片模型 ── -->
    <ElCard v-if="activeKind === 'image'" shadow="never" class="mb-4">
      <template #header>
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-medium">图片模型</span>
          <ElTag :type="provReady('image') ? 'success' : 'danger'" size="small">
            {{ provReady('image') ? '已就绪' : '未就绪' }}
          </ElTag>
          <ElTag v-if="provOverridden('image')" type="warning" size="small" effect="plain">
            改自数据库
          </ElTag>
          <span class="ml-auto text-xs text-gray-400">{{ provLine('image') }}</span>
        </div>
      </template>

      <ElForm label-width="120px">
        <ElRow :gutter="16">
          <ElCol :xs="24" :md="12">
            <ElFormItem label="接口类型">
              <ElSelect v-model="provForm.image.provider" placeholder="请选择">
                <ElOption label="兼容 OpenAI 接口" value="compatible" />
                <ElOption label="Seedream" value="seedream" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="接口地址">
              <ElInput v-model="provForm.image.base" maxlength="255" />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="API 密钥">
              <ElInput
                v-model="provForm.image.key"
                type="password"
                show-password
                autocomplete="off"
                placeholder="留空表示沿用当前密钥"
                maxlength="255"
              />
            </ElFormItem>
          </ElCol>
          <ElCol v-if="choice('image')?.qualities?.length" :xs="24" :md="12">
            <ElFormItem label="默认画质">
              <ElSelect v-model="provForm.image.quality" placeholder="上游默认">
                <ElOption label="上游默认" value="" />
                <ElOption v-for="quality in choice('image')?.qualities" :key="quality" :label="quality" :value="quality" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="模型名称">
              <div class="flex w-full gap-2">
                <ElSelect
                  :model-value="modelSelectValue('image')"
                  placeholder="请选择"
                  class="flex-1"
                  @change="onModelSelect('image', $event)"
                >
                  <ElOption v-for="m in modelChoices('image')" :key="m" :label="m" :value="m" />
                  <ElOption label="自定义…" :value="CUSTOM_MODEL" />
                </ElSelect>
                <ElInput
                  v-if="provCustom.image"
                  v-model="provForm.image.model"
                  class="flex-1"
                  placeholder="手填模型名"
                />
              </div>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="启用模型">
              <ElSelect v-model="provForm.image.models" multiple filterable collapse-tags collapse-tags-tooltip placeholder="从上游清单选择启用模型">
                <ElOption v-for="m in modelChoices('image')" :key="m" :label="m" :value="m" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="尺寸">
              <ElSelect v-if="choice('image')?.sizes?.length" v-model="provForm.image.size" placeholder="请选择尺寸">
                <ElOption v-for="size in withCurrent(choice('image')?.sizes, provForm.image.size)" :key="size" :label="size" :value="size" />
              </ElSelect>
              <ElInput v-else
                v-model="provForm.image.size"
                placeholder="1024x1024 / 1K"
                maxlength="32"
              />
            </ElFormItem>
          </ElCol>
        </ElRow>
      </ElForm>
    </ElCard>

    <!-- ── 视频模型 ── -->
    <ElCard v-if="activeKind === 'video'" shadow="never" class="mb-4">
      <template #header>
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-medium">视频模型</span>
          <ElTag :type="provReady('video') ? 'success' : 'danger'" size="small">
            {{ provReady('video') ? '已就绪' : '未就绪' }}
          </ElTag>
          <ElTag v-if="provOverridden('video')" type="warning" size="small" effect="plain">
            改自数据库
          </ElTag>
          <span class="ml-auto text-xs text-gray-400">{{ provLine('video') }}</span>
        </div>
      </template>

      <ElForm label-width="120px">
        <ElRow :gutter="16">
          <ElCol :xs="24" :md="12">
            <ElFormItem label="服务类型">
              <ElSelect v-model="provForm.video.provider" placeholder="未配置">
                <ElOption label="未配置" value="" />
                <ElOption label="Seedance（cdance）" value="seedance" />
                <ElOption label="DashScope（万相）" value="dashscope" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="接口格式">
              <ElSelect v-model="provForm.video.apiStyle" placeholder="请选择">
                <ElOption label="native" value="native" />
                <ElOption label="yuanjet" value="yuanjet" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="接口地址">
              <ElInput v-model="provForm.video.base" maxlength="255" />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="API 密钥">
              <ElInput
                v-model="provForm.video.key"
                type="password"
                show-password
                autocomplete="off"
                placeholder="留空表示沿用当前密钥"
                maxlength="255"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="默认模型">
              <div class="flex w-full gap-2">
                <ElSelect
                  :model-value="modelSelectValue('video')"
                  placeholder="请选择"
                  class="flex-1"
                  @change="onModelSelect('video', $event)"
                >
                  <ElOption v-for="m in modelChoices('video')" :key="m" :label="m" :value="m" />
                </ElSelect>
                <ElInput
                  v-if="provCustom.video"
                  v-model="provForm.video.model"
                  class="flex-1"
                  placeholder="手填模型名"
                />
              </div>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="启用模型">
              <ElSelect v-model="provForm.video.models" multiple filterable collapse-tags collapse-tags-tooltip placeholder="从上游清单选择启用模型">
                <ElOption v-for="m in modelChoices('video')" :key="m" :label="m" :value="m" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="默认分辨率">
              <ElSelect v-model="provForm.video.resolution" :disabled="!choice('video')?.resolutions?.length" placeholder="选择模型后读取分辨率">
                <ElOption v-for="resolution in choice('video')?.resolutions" :key="resolution" :label="resolution" :value="resolution" />
              </ElSelect>
              <div v-if="choice('video')?.duration?.length" class="provider-source">时长 {{ choice('video')?.duration?.join('–') }} 秒</div>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="超时（秒）">
              <ElInputNumber
                v-model="provForm.video.timeoutSeconds"
                :min="60"
                :max="3600"
                style="width: 100%"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="轮询间隔（秒）">
              <ElInputNumber
                v-model="provForm.video.pollSeconds"
                :min="1"
                :max="120"
                style="width: 100%"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="参考视频生成">
              <ElSwitch v-model="provForm.video.referenceEnabled" />
            </ElFormItem>
          </ElCol>
        </ElRow>
      </ElForm>
    </ElCard>

    <!-- ── 配音模型 ── -->
    <ElCard v-if="activeKind === 'speech'" shadow="never" class="mb-4">
      <template #header>
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-medium">配音模型</span>
          <ElTag :type="provReady('speech') ? 'success' : 'danger'" size="small">
            {{ provReady('speech') ? '已就绪' : '未就绪' }}
          </ElTag>
          <ElTag v-if="provOverridden('speech')" type="warning" size="small" effect="plain">
            改自数据库
          </ElTag>
          <span class="ml-auto text-xs text-gray-400">{{ provLine('speech') }}</span>
        </div>
      </template>

      <ElForm label-width="120px">
        <ElRow :gutter="16">
          <ElCol :xs="24" :md="12">
            <ElFormItem label="接口地址">
              <ElInput v-model="provForm.speech.base" maxlength="255" />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="API 密钥">
              <ElInput
                v-model="provForm.speech.key"
                type="password"
                show-password
                autocomplete="off"
                placeholder="留空表示沿用当前密钥"
                maxlength="255"
              />
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="模型名称">
              <div class="flex w-full gap-2">
                <ElSelect
                  :model-value="modelSelectValue('speech')"
                  placeholder="请选择"
                  class="flex-1"
                  @change="onModelSelect('speech', $event)"
                >
                  <ElOption v-for="m in modelChoices('speech')" :key="m" :label="m" :value="m" />
                  <ElOption label="自定义…" :value="CUSTOM_MODEL" />
                </ElSelect>
                <ElInput
                  v-if="provCustom.speech"
                  v-model="provForm.speech.model"
                  class="flex-1"
                  placeholder="手填模型名"
                />
              </div>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="启用模型">
              <ElSelect v-model="provForm.speech.models" multiple filterable collapse-tags collapse-tags-tooltip placeholder="从上游清单选择启用模型">
                <ElOption v-for="m in modelChoices('speech')" :key="m" :label="m" :value="m" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol :xs="24" :md="12">
            <ElFormItem label="网关模型名">
              <ElSelect v-model="provForm.speech.gatewayModel" clearable filterable placeholder="跟随配音模型">
                <ElOption v-for="m in withCurrent(modelChoices('speech'), provForm.speech.gatewayModel)" :key="m" :label="m" :value="m" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
        </ElRow>
        <!-- 画布「音频生成」节点使用这里的配音模型；音色清单来自内置音色库
             与 TTS_VOICES 合并结果，不在本页维护。 -->
        <div class="mt-1 text-xs text-gray-400">
          画布「音频生成」节点会使用这里的配音模型；节点上只选音色和语速，不再选文本模型。
          音色清单来自内置音色库与 TTS_VOICES 的合并结果。
        </div>
      </ElForm>
    </ElCard>

    <!-- ── 底部工具条 ── -->
    <div class="flex flex-wrap items-center gap-3">
      <ElButton
        type="primary"
        :loading="providersSaving"
        :disabled="loading"
        @click="saveProviders"
      >
        保存并立即生效
      </ElButton>
        <ElButton v-if="activeKind === 'text'" :loading="providersTesting" :disabled="loading" @click="testProviders">
        试跑文本
      </ElButton>
      <span class="text-xs text-gray-400">
        模型名与密钥保存在数据库里，保存后立即生效，不用改
        .env、也不用重启服务；留空表示沿用当前值。
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage } from 'element-plus'
  import qf, { type ProviderModelChoice } from '@/api/qianfilm'

  defineOptions({ name: 'AdminProviders' })

  /** 模型下拉切到「自定义」时的哨兵值 */
  const CUSTOM_MODEL = '__custom__'

  const providers = ref<any>(null)
  const loading = ref(false)
  const providersSaving = ref(false)
  const providersTesting = ref(false)
  const providerTabs = [
    { kind: 'text', label: '文本' }, { kind: 'image', label: '图片' },
    { kind: 'video', label: '视频' }, { kind: 'speech', label: '配音' }
  ] as const
  type Kind = typeof providerTabs[number]['kind']
  const activeKind = ref<Kind>('text')
  const catalogs = reactive<Partial<Record<Kind, ProviderModelChoice[]>>>({})
  const catalogLoading = reactive<Partial<Record<Kind, boolean>>>({})
  const catalogError = reactive<Partial<Record<Kind, string>>>({})

  /**
   * 表单用「字符串扁平结构」：模型清单 / 音色是数组，表单里用逗号串起来，保存时再切回数组。
   * 密钥框里显示的是后端打码值（sk-abc…wxyz），原样提交或留空都表示「不改」。
   */
  const provForm = reactive<any>({
    text: {
      provider: 'compatible',
      base: '',
      key: '',
      model: '',
      models: [] as string[],
      maxTokens: 32768,
      reasoningEffort: '',
      timeoutSeconds: 180
    },
    image: {
      provider: 'compatible',
      base: '',
      key: '',
      model: '',
      models: [] as string[],
      size: '',
      quality: ''
    },
    video: {
      provider: '',
      apiStyle: 'native',
      base: '',
      key: '',
      model: '',
      models: [] as string[],
      resolution: '',
      timeoutSeconds: 900,
      pollSeconds: 15,
      referenceEnabled: false
    },
    speech: { base: '', key: '', model: '', models: [] as string[], gatewayModel: '' }
  })

  /** 模型下拉切到「自定义…」时才显示输入框 */
  const provCustom = reactive<Record<string, boolean>>({
    text: false,
    image: false,
    video: false,
    speech: false
  })

  const splitList = (v: string) =>
    String(v || '')
      .split(/[,，\n]/)
      .map((s) => s.trim())
      .filter(Boolean)
  const withCurrent = (values: string[] = [], current = '') => [...new Set([...values, current].filter(Boolean))]

  const provNum = (v: any, def: number) => {
    const n = Number(v)
    return Number.isFinite(n) && n > 0 ? n : def
  }

  /** providers 返回的 view：兼容「view.data 里放配置」与「配置直接平铺在 view 上」两种结构 */
  const viewRoot = computed<any>(() => providers.value?.view || {})
  const viewData = computed<any>(() => viewRoot.value?.data || viewRoot.value || {})
  const viewStatus = computed<any>(() => viewRoot.value?.status || {})
  const viewCurrent = computed<any>(
    () => viewStatus.value?.current || viewRoot.value?.current || {}
  )

  function fillProviders(view: any) {
    const d = view?.data || view || {}
    const tx = d.text || {}
    const im = d.image || {}
    const vd = d.video || {}
    const sp = d.speech || {}
    Object.assign(provForm.text, {
      provider: tx.provider || 'compatible',
      base: tx.base || '',
      key: tx.key || '',
      model: tx.model || '',
      models: Array.isArray(tx.models) ? tx.models : splitList(tx.models),
      maxTokens: provNum(tx.maxTokens, 32768),
      reasoningEffort: tx.reasoningEffort || '',
      timeoutSeconds: provNum(tx.timeoutSeconds, 180)
    })
    Object.assign(provForm.image, {
      provider: im.provider || 'compatible',
      base: im.base || '',
      key: im.key || '',
      model: im.model || '',
      models: Array.isArray(im.models) ? im.models : splitList(im.models),
      size: im.size || '',
      quality: im.quality || ''
    })
    Object.assign(provForm.video, {
      provider: vd.provider || '',
      apiStyle: vd.apiStyle || 'native',
      base: vd.base || '',
      key: vd.key || '',
      model: vd.model || '',
      models: Array.isArray(vd.models) ? vd.models : splitList(vd.models),
      resolution: vd.resolution || '',
      timeoutSeconds: provNum(vd.timeoutSeconds, 900),
      pollSeconds: provNum(vd.pollSeconds, 15),
      referenceEnabled: vd.referenceEnabled === true
    })
    Object.assign(provForm.speech, {
      base: sp.base || '',
      key: sp.key || '',
      model: sp.model || '',
      models: Array.isArray(sp.models) ? sp.models : splitList(sp.models),
      gatewayModel: sp.gatewayModel || ''
    })
    for (const k of ['text', 'image', 'video', 'speech']) provCustom[k] = false
  }

  async function loadProviders() {
    loading.value = true
    try {
      const { data } = await qf.providers()
      providers.value = data
      fillProviders(data?.view)
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  function providerPayload() {
    return {
      text: {
        provider: provForm.text.provider,
        base: provForm.text.base,
        key: provForm.text.key,
        model: provForm.text.model,
        models: withCurrent(provForm.text.models, provForm.text.model),
        maxTokens: provNum(provForm.text.maxTokens, 32768),
        reasoningEffort: provForm.text.reasoningEffort,
        timeoutSeconds: provNum(provForm.text.timeoutSeconds, 180)
      },
      image: {
        provider: provForm.image.provider,
        base: provForm.image.base,
        key: provForm.image.key,
        model: provForm.image.model,
        models: withCurrent(provForm.image.models, provForm.image.model),
        size: provForm.image.size,
        quality: provForm.image.quality
      },
      video: {
        provider: provForm.video.provider,
        apiStyle: provForm.video.apiStyle,
        base: provForm.video.base,
        key: provForm.video.key,
        model: provForm.video.model,
        models: withCurrent(provForm.video.models, provForm.video.model),
        resolution: provForm.video.resolution,
        timeoutSeconds: provNum(provForm.video.timeoutSeconds, 900),
        pollSeconds: provNum(provForm.video.pollSeconds, 15),
        referenceEnabled: provForm.video.referenceEnabled === true
      },
      speech: {
        base: provForm.speech.base,
        key: provForm.speech.key,
        model: provForm.speech.model,
        models: withCurrent(provForm.speech.models, provForm.speech.model),
        gatewayModel: provForm.speech.gatewayModel
      }
    }
  }

  async function saveProviders() {
    providersSaving.value = true
    try {
      const { data } = await qf.providersSave(providerPayload())
      const prev = providers.value || {}
      providers.value = {
        ...prev,
        ...(data || {}),
        overrides: data?.overrides || prev.overrides || {},
        view: data?.view || prev.view || {}
      }
      ElMessage.success('已保存，新配置立即生效（无需重启）')
      if (data?.warning) ElMessage.warning(String(data.warning))
      // 再读一次拿最新的就绪状态与「改自数据库」标记；表单保持刚提交的值，
      // 免得后端视图不回显的字段（如手填的密钥）被回写清空。
      fillProviders(data?.view)
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      providersSaving.value = false
    }
  }

  async function testProviders() {
    providersTesting.value = true
    try {
      const { data } = await qf.providersTest(providerPayload())
      // 连通但没正文时后端会带 note（多见于 reasoning 吃满 token），优先展示它
      if (data?.reply) {
        ElMessage.success(
          `连接正常：${data.model || ''} 用时 ${data.elapsedMs ?? 0}ms，回复「${data.reply}」`
        )
      } else if (data?.note) {
        ElMessage.warning(String(data.note))
      } else {
        ElMessage.success(
          `连接正常：${data?.model || ''} 用时 ${data?.elapsedMs ?? 0}ms（模型未返回正文）`
        )
      }
    } catch (e: any) {
      ElMessage.error(e?.message || '连接失败')
    } finally {
      providersTesting.value = false
    }
  }

  function onModelSelect(kind: Kind, value: string) {
    if (value === CUSTOM_MODEL) {
      provCustom[kind] = true
      return
    }
    provCustom[kind] = false
    provForm[kind].model = value
    const selected = choice(kind)
    if (kind === 'video') {
      const resolutions = selected?.resolutions || []
      if (!resolutions.includes(provForm.video.resolution)) provForm.video.resolution = resolutions[0] || ''
    }
    if (kind === 'image') {
      if (selected?.sizes?.length && !selected.sizes.includes(provForm.image.size)) provForm.image.size = selected.sizes[0]
      if (!selected?.qualities?.includes(provForm.image.quality)) provForm.image.quality = ''
    }
    if (kind === 'speech') provForm.speech.gatewayModel = ''
    if (kind === 'text' && selected?.maxOutputTokens && provForm.text.maxTokens > selected.maxOutputTokens) {
      provForm.text.maxTokens = selected.maxOutputTokens
    }
  }

  function choice(kind: Kind): ProviderModelChoice | undefined {
    const id = provForm[kind].model
    return catalogs[kind]?.find((model) => model.id === id) || providers.value?.capabilities?.[kind]?.[id]
  }

  const reasoningChoices = computed(() => choice('text')?.reasoning?.filter((v) => v !== 'auto') || ['none', 'low', 'medium', 'high'])

  for (const { kind } of providerTabs) {
    watch(() => [provForm[kind].base, provForm[kind].key], () => {
      delete catalogs[kind]
      delete catalogError[kind]
    })
  }

  async function loadCatalog(kind: Kind) {
    if (catalogLoading[kind]) return
    const { base, key } = provForm[kind]
    catalogLoading[kind] = true
    delete catalogError[kind]
    try {
      const { data } = await qf.providersCatalog(kind, { base, key })
      if (provForm[kind].base !== base || provForm[kind].key !== key) return
      catalogs[kind] = data.models || []
      if (!data.models?.length) catalogError[kind] = '该密钥未返回这一类别的模型，请核对网关和通道权限。'
    } catch (error: any) {
      if (provForm[kind].base === base && provForm[kind].key === key) {
        catalogError[kind] = error?.message || '上游模型拉取失败'
      }
    } finally {
      catalogLoading[kind] = false
    }
  }

  function modelChoices(kind: Kind): string[] {
    const set = new Set<string>()
    const cur = String(viewCurrent.value?.[kind + 'Model'] || '')
    if (cur) set.add(cur)
    const sec = viewData.value?.[kind] || {}
    if (sec.model) set.add(String(sec.model))
    if (Array.isArray(sec.models)) {
      sec.models.forEach((m: any) => {
        if (m) set.add(String(m))
      })
    }
    for (const model of catalogs[kind] || []) {
      if (!model.unsupported) set.add(model.id)
    }
    if (kind === 'video') provForm.video.models.forEach((id: string) => set.add(id))
    const formModel = String(provForm[kind]?.model || '')
    if (formModel) set.add(formModel)
    return [...set]
  }

  /** 表单里的模型名不在候选里，说明是自定义值 */
  function modelSelectValue(kind: Kind): string {
    const model = String(provForm[kind]?.model || '')
    if (!model) return ''
    return modelChoices(kind).includes(model) ? model : CUSTOM_MODEL
  }

  const provReady = (kind: string) => viewStatus.value?.[kind]?.ready === true

  /** 这一项是不是被后台改过（overrides 里只要有非空字段就算） */
  const provOverridden = (kind: string) => {
    const sec = (providers.value?.overrides || {})[kind]
    if (!sec || typeof sec !== 'object') return false
    return Object.values(sec as Record<string, unknown>).some(
      (v) => (typeof v === 'string' && v !== '') || (typeof v === 'number' && v > 0) || v === true
    )
  }

  /** 一行说明：未就绪时列 issues，就绪时给当前模型名 */
  const provLine = (kind: string) => {
    const st = viewStatus.value?.[kind] || {}
    const issues = (st.issues || []) as string[]
    if (!st.ready) return issues.length ? issues.join('；') : '尚未配置'
    const model = String(viewCurrent.value?.[kind + 'Model'] || '')
    return model ? `当前模型：${model}` : '已配置'
  }

  watch(activeKind, (kind) => {
    if (providers.value && !catalogs[kind] && !catalogError[kind]) void loadCatalog(kind)
  })

  onMounted(async () => {
    await loadProviders()
    if (providers.value) await loadCatalog(activeKind.value)
  })
</script>

<style scoped>
  .provider-toolbar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px; }
  .provider-source { color: var(--el-text-color-secondary); font-size: 12px; line-height: 1.5; }
</style>
