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
        <p v-if="providers?.source === 'database'" class="text-xs text-gray-500">当前配置来源：数据库 · 版本 {{ providers.view?.revision }}</p>
      </div>
      <ElButton :loading="catalogLoading[activeKind]" :disabled="loading || providersSaving" @click="loadCatalog(activeKind)">拉取上游</ElButton>
    </div>
    <ElAlert v-if="providers && providers.source !== 'database'" title="当前连接的后端未返回数据库配置确认，请同步更新后台和后端后再保存。" type="warning" :closable="false" show-icon class="mb-4" />
    <ElCard v-if="viewData.beatapi" shadow="never" class="mb-4">
      <div class="flex flex-wrap items-center gap-3">
        <span class="font-medium">BeatAPI 共用密钥</span>
        <ElTag size="small" :type="viewData.beatapi.keySet ? 'success' : 'info'">{{ viewData.beatapi.keySet ? '已配置' : '未配置' }}</ElTag>
        <ElInput
          v-model="beatAPIKey"
          type="password"
          autocomplete="off"
          maxlength="255"
          class="!w-72"
          aria-label="BeatAPI API Key"
          :placeholder="viewData.beatapi.keySet ? '留空沿用，输入新密钥可替换' : '填写 BeatAPI API Key'"
        />
        <ElButton :loading="beatAPITesting" :disabled="loading || providersSaving || (!beatAPIKey.trim() && !viewData.beatapi.keySet)" @click="verifyBeatAPI">校验密钥</ElButton>
      </div>
      <p class="mt-2 text-xs text-gray-500">文本、图片、视频和音频共用此密钥。各标签的 BeatAPI 开关只控制该能力的新任务。</p>
    </ElCard>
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
    <ElAlert v-if="providers?.warning" title="积分定价提醒" type="warning" :closable="false" class="mb-4">
      <p class="whitespace-pre-line">{{ providers.warning }}</p>
      <RouterLink class="mr-3 underline" to="/admin-one-click/pricing">一键创作计费</RouterLink>
      <RouterLink class="underline" to="/admin-canvas/pricing">画布创作计费</RouterLink>
    </ElAlert>
    <VideoPlatformSettings v-if="activeKind !== 'video' && viewData[activeKind]?.platforms" :key="activeKind"
      :capability="kindLabels[activeKind]" :platforms="platformChoices(activeKind)" :settings="modelPlatformForm[activeKind]"
      :ready="(id) => modelPlatformReady(activeKind, id)" :loading="loading" :saving="providersSaving"
      :catalog-loading="platformCatalogLoading" can-load-catalog @save="saveProviders" @catalog="loadModelPlatformCatalog" />
    <ElCard v-if="activeKind !== 'video' && viewData[activeKind]?.platforms" shadow="never" class="mb-4">
      <template #header><strong>{{ kindLabels[activeKind] }}模型平台绑定</strong></template>
      <p class="provider-source mb-3">为模型选择所属平台。已绑定的模型使用该平台的连接；未绑定时沿用下方的默认连接。</p>
      <div v-if="platformCatalog?.kind === activeKind" class="mb-3 flex flex-wrap items-center gap-2">
        <span class="provider-source">{{ modelPlatformLabel(activeKind, platformCatalog.id) }} · {{ platformCatalog.models.length }} 个模型</span>
        <ElSelect model-value="" filterable class="!w-64" placeholder="选择模型并绑定到该平台" @change="addCatalogModel">
          <ElOption v-for="item in platformCatalog.models" :key="item.id" :value="item.id" :label="item.id" />
        </ElSelect>
      </div>
      <ElTable :data="modelBindingRows(activeKind)" border size="small" empty-text="先启用模型，或从上方平台拉取模型">
        <ElTableColumn label="模型" prop="id" min-width="220" />
        <ElTableColumn label="所属平台" min-width="240">
          <template #default="{ row }">
            <ElSelect :model-value="provForm[activeKind].bindings?.[row.id] || ''" size="small" clearable :disabled="loading || providersSaving"
              :aria-label="`${row.id} 所属平台`" :placeholder="`现有：${modelPlatformLabel(activeKind, currentModelPlatform(activeKind, row.id))}`"
              @change="setModelPlatform(activeKind, row.id, $event)">
              <ElOption v-for="option in platformChoices(activeKind)" :key="option.id" :value="option.id" :label="modelPlatformOptionLabel(activeKind, option.id)" />
            </ElSelect>
            <ElTag v-if="modelPlatformForm[activeKind]?.[currentModelPlatform(activeKind, row.id)]?.enabled === false" type="warning" size="small" class="mt-1">平台已关闭</ElTag>
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>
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
              <ElSelect v-model="provForm.text.provider" placeholder="请选择" @change="changeProvider('text', $event)">
                <ElOption label="兼容 OpenAI 接口" value="compatible" />
                <ElOption label="DeepSeek" value="deepseek" />
                <ElOption v-if="viewData.beatapi" label="BeatAPI" value="beatapi" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.text.provider !== 'beatapi'" :xs="24" :md="12">
            <ElFormItem label="接口地址">
              <ElInput
                v-model="provForm.text.base"
                placeholder="https://api.yuanjet.com/v1"
                maxlength="255"
              />
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.text.provider !== 'beatapi'" :xs="24" :md="12">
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
                  <ElOption v-if="provForm.text.provider !== 'beatapi'" label="自定义…" :value="CUSTOM_MODEL" />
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
              <ElSelect :model-value="visibleTextModels" multiple filterable collapse-tags collapse-tags-tooltip placeholder="从上游清单选择启用模型" @update:model-value="provForm.text.models = $event">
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
              <ElSelect v-model="provForm.image.provider" placeholder="请选择" @change="changeProvider('image', $event)">
                <ElOption label="兼容 OpenAI 接口" value="compatible" />
                <ElOption label="Seedream" value="seedream" />
                <ElOption v-if="viewData.beatapi" label="BeatAPI" value="beatapi" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.image.provider !== 'beatapi'" :xs="24" :md="12">
            <ElFormItem label="接口地址">
              <ElInput v-model="provForm.image.base" maxlength="255" />
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.image.provider !== 'beatapi'" :xs="24" :md="12">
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
          <ElCol :xs="24" :md="12">
            <ElFormItem label="默认超时（秒）">
              <ElInputNumber v-model="provForm.image.timeoutSeconds" :min="1" :max="3600" :precision="0" controls-position="right" />
            </ElFormItem>
          </ElCol>
        </ElRow>
      </ElForm>
      <ElDivider content-position="left">图片超时（按模型覆盖）</ElDivider>
      <p class="text-xs text-gray-500 mb-2">只计算单次上游生图请求。留空或填 0 沿用默认超时，整剧、逐集和画布共用。</p>
      <ElTable :data="imageTimeoutRows" size="small" border empty-text="先启用图片模型">
        <ElTableColumn prop="id" label="模型" min-width="240" />
        <ElTableColumn label="超时（秒）" min-width="230">
          <template #default="{ row }">
            <ElInputNumber v-model="provForm.image.modelTimeouts[row.id]" :min="0" :max="3600" :precision="0"
              size="small" controls-position="right" :placeholder="`默认 ${provNum(provForm.image.timeoutSeconds, 240)} 秒`" />
          </template>
        </ElTableColumn>
      </ElTable>
    </ElCard>

    <!-- ── 视频模型 ── -->
    <VideoPlatformSettings v-if="activeKind === 'video' && viewData.video?.platforms" :platforms="videoPlatforms"
      :settings="platformForm" :ready="platformReady" :loading="loading" :saving="providersSaving" @save="saveProviders" />
    <ElCard v-if="activeKind === 'video'" shadow="never" class="mb-4">
      <template #header>
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-medium">视频模型</span>
          <ElTag :type="provReady('video') ? 'success' : 'danger'" size="small">
            {{ provReady('video') ? '默认模型已就绪' : '默认模型未就绪' }}
          </ElTag>
          <ElTag v-if="provOverridden('video')" type="warning" size="small" effect="plain">
            改自数据库
          </ElTag>
          <span class="ml-auto text-xs text-gray-400">{{ provLine('video') }}</span>
        </div>
      </template>

      <details class="mb-4">
        <summary class="cursor-pointer text-sm">历史默认连接（未绑定平台的模型沿用）</summary>
        <ElForm label-width="120px" class="mt-3">
        <ElRow :gutter="16">
          <ElCol :xs="24" :md="12">
            <ElFormItem label="服务类型">
              <ElSelect v-model="provForm.video.provider" placeholder="未配置" @change="loadCatalog('video')">
                <ElOption label="未配置" value="" />
                <ElOption label="Seedance（cdance）" value="seedance" />
                <ElOption label="DashScope（万相 / HappyWan）" value="dashscope" />
                <ElOption v-if="viewData.beatapi" label="BeatAPI" value="beatapi" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.video.provider !== 'beatapi'" :xs="24" :md="12">
            <ElFormItem label="接口格式">
              <ElSelect v-model="provForm.video.apiStyle" placeholder="请选择">
                <ElOption label="native" value="native" />
                <ElOption label="yuanjet" value="yuanjet" />
                <ElOption label="Sand.ai（Muse / MAGI）" value="sand" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.video.provider !== 'beatapi'" :xs="24" :md="12">
            <ElFormItem label="接口地址">
              <ElInput v-model="provForm.video.base" maxlength="255" />
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.video.provider !== 'beatapi'" :xs="24" :md="12">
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
        </ElRow>
        </ElForm>
      </details>
      <ElForm label-width="120px">
        <ElRow :gutter="16">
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
              <ElSelect v-model="provForm.video.models" multiple filterable allow-create default-first-option collapse-tags collapse-tags-tooltip placeholder="从上游选择，或输入模型 ID 后回车">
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

      <div v-if="viewData.beatapi?.keySet || beatAPIKey.trim()" class="mb-3 flex flex-wrap items-center gap-2">
        <ElButton size="small" :loading="beatVideoLoading" @click="loadBeatVideoOptions">拉取 BeatAPI 视频模型</ElButton>
        <ElSelect
          v-if="beatVideoCatalog.length"
          model-value=""
          filterable
          size="small"
          class="!w-64"
          placeholder="添加 BeatAPI 视频模型"
          @change="addBeatVideoModel"
        >
          <ElOption v-for="model in beatVideoCatalog" :key="model.id" :label="model.id" :value="model.id" />
        </ElSelect>
        <span class="text-xs text-gray-500">新增模型绑定 BeatAPI；已绑定的其他模型不会切换平台。</span>
      </div>

      <ElDivider content-position="left">模型能力（按模型覆盖）</ElDivider>
      <p class="text-xs text-gray-400 mb-2">
        在「所属平台」里为每个模型选定生成线路。分辨率、时长区间和参考素材限制仍按模型校验。
      </p>
      <ElTable :data="videoCapabilityRows" size="small" border empty-text="先在上方选择并启用视频模型">
        <ElTableColumn type="expand">
          <template #default="{ row }">
            <div class="video-capability-detail">
              <p v-if="isBeatAPIVideo(row.id)" class="text-xs text-gray-500">使用 BeatAPI 对该模型支持的分辨率、时长和参考素材上限。</p>
              <div v-else class="video-capability-switches">
                <label><ElSwitch v-model="videoCapability(row.id).referenceImages" size="small" /> 参考图</label>
                <label><ElSwitch v-model="videoCapability(row.id).referenceVideos" size="small" /> 参考视频</label>
                <label><ElSwitch v-model="videoCapability(row.id).referenceAudios" size="small" /> 参考音频</label>
                <label><ElSwitch v-model="videoCapability(row.id).firstFrame" size="small" /> 首帧</label>
                <label><ElSwitch v-model="videoCapability(row.id).lastFrame" size="small" /> 尾帧</label>
              </div>
              <div v-if="!isBeatAPIVideo(row.id)" class="video-capability-limits">
                <span>参考图上限 <ElInputNumber v-model="videoCapability(row.id).maxImages" :min="0" :max="100" size="small" controls-position="right" /></span>
                <span>参考视频上限 <ElInputNumber v-model="videoCapability(row.id).maxVideos" :min="0" :max="100" size="small" controls-position="right" /></span>
                <span>参考音频上限 <ElInputNumber v-model="videoCapability(row.id).maxAudios" :min="0" :max="100" size="small" controls-position="right" /></span>
              </div>

              <ElDivider content-position="left">服务详情</ElDivider>
              <p class="text-xs text-gray-400 mb-2">{{ videoEndpoint(row.id).platform ? '使用所属平台的地址和密钥。' : '未指定平台时保留原有连接。' }}</p>
              <ElRow :gutter="12">
                <ElCol v-if="!videoEndpoint(row.id).platform" :xs="24" :md="6">
                  <div class="video-endpoint-field">
                    <span>服务类型</span>
                    <ElSelect v-model="videoEndpoint(row.id).provider" size="small" placeholder="沿用默认" clearable @change="selectVideoEndpoint(row.id, $event)">
                      <ElOption label="沿用默认" value="" />
                      <ElOption label="Seedance（cdance）" value="seedance" />
                      <ElOption label="DashScope（万相 / HappyWan）" value="dashscope" />
                      <ElOption v-if="viewData.beatapi" label="BeatAPI" value="beatapi" />
                    </ElSelect>
                  </div>
                </ElCol>
                <ElCol v-if="!videoEndpoint(row.id).platform && !isBeatAPIVideo(row.id)" :xs="24" :md="6">
                  <div class="video-endpoint-field">
                    <span>接口格式</span>
                    <ElSelect v-model="videoEndpoint(row.id).apiStyle" size="small" placeholder="沿用默认" clearable>
                      <ElOption label="沿用默认" value="" />
                      <ElOption label="native" value="native" />
                      <ElOption label="yuanjet" value="yuanjet" />
                      <ElOption label="Sand.ai" value="sand" />
                    </ElSelect>
                  </div>
                </ElCol>
                <ElCol v-if="!videoEndpoint(row.id).platform && !isBeatAPIVideo(row.id)" :xs="24" :md="12">
                  <div class="video-endpoint-field">
                    <span>接口地址</span>
                    <ElInput v-model="videoEndpoint(row.id).base" size="small" maxlength="255" placeholder="留空沿用默认地址" />
                  </div>
                </ElCol>
                <ElCol v-if="!videoEndpoint(row.id).platform && !isBeatAPIVideo(row.id)" :xs="24" :md="8">
                  <div class="video-endpoint-field">
                    <span>API 密钥</span>
                    <ElInput v-model="videoEndpoint(row.id).key" size="small" type="password" show-password autocomplete="off" placeholder="留空沿用默认密钥" maxlength="255" />
                  </div>
                </ElCol>
                <ElCol :xs="12" :md="4">
                  <div class="video-endpoint-field">
                    <span>超时（秒）</span>
                    <ElInputNumber v-model="videoEndpoint(row.id).timeoutSeconds" :min="0" :max="3600" size="small" controls-position="right" placeholder="默认" />
                  </div>
                </ElCol>
                <ElCol :xs="12" :md="4">
                  <div class="video-endpoint-field">
                    <span>轮询（秒）</span>
                    <ElInputNumber v-model="videoEndpoint(row.id).pollSeconds" :min="0" :max="120" size="small" controls-position="right" placeholder="默认" />
                  </div>
                </ElCol>
              </ElRow>
            </div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="模型" prop="id" min-width="220" />
        <ElTableColumn label="所属平台" min-width="200">
          <template #default="{ row }">
            <ElSelect v-if="viewData.video?.platforms" :model-value="provForm.video.endpoints?.[row.id]?.platform || ''" :disabled="loading || providersSaving" size="small" clearable
              :aria-label="`${row.id} 所属平台`" :placeholder="`现有：${videoPlatformLabel(modelVideoPlatform(row.id))}`"
              @change="bindVideoPlatform(row.id, $event)">
              <ElOption v-for="platform in videoPlatforms" :key="platform.id" :label="platformOptionLabel(platform.id)" :value="platform.id" />
            </ElSelect>
            <ElTag v-else size="small" effect="plain">{{ videoPlatformLabel(modelVideoPlatform(row.id)) }}</ElTag>
            <ElTag v-if="platformForm[modelVideoPlatform(row.id)]?.enabled === false" type="warning" size="small" class="mt-1">平台已关闭</ElTag>
          </template>
        </ElTableColumn>
        <ElTableColumn label="分辨率" min-width="230">
          <template #default="{ row }">
            <ElSelect v-model="videoCapability(row.id).resolutions" :disabled="isBeatAPIVideo(row.id)" multiple filterable allow-create default-first-option collapse-tags collapse-tags-tooltip size="small" placeholder="可手填">
              <ElOption v-for="value in videoResolutionChoices" :key="value" :label="value" :value="value" />
            </ElSelect>
          </template>
        </ElTableColumn>
        <ElTableColumn label="时长（秒）" min-width="190">
          <template #default="{ row }">
            <div class="video-capability-duration">
              <ElInputNumber v-model="videoCapability(row.id).minDuration" :disabled="isBeatAPIVideo(row.id)" :min="1" :max="300" size="small" controls-position="right" />
              <span>–</span>
              <ElInputNumber v-model="videoCapability(row.id).maxDuration" :disabled="isBeatAPIVideo(row.id)" :min="1" :max="300" size="small" controls-position="right" />
            </div>
          </template>
        </ElTableColumn>
        <ElTableColumn label="参考素材" min-width="190">
          <template #default="{ row }">
            <ElTag v-for="tag in capabilityTags(row.id)" :key="tag" size="small" class="mr-1 mb-1">{{ tag }}</ElTag>
          </template>
        </ElTableColumn>
      </ElTable>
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
          <ElCol v-if="viewData.beatapi" :xs="24" :md="12">
            <ElFormItem label="接口类型">
              <ElSelect v-model="provForm.speech.provider" @change="changeProvider('speech', $event)">
                <ElOption label="兼容配音接口" value="" />
                <ElOption label="BeatAPI · Seed TTS" value="beatapi" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.speech.provider !== 'beatapi'" :xs="24" :md="12">
            <ElFormItem label="接口地址">
              <ElInput v-model="provForm.speech.base" maxlength="255" />
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.speech.provider !== 'beatapi'" :xs="24" :md="12">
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
                  <ElOption v-for="m in modelChoices('speech')" :key="m" :label="speechModelOptionLabel(m)" :value="m" />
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
              <ElSelect v-model="provForm.speech.models" multiple filterable allow-create default-first-option collapse-tags collapse-tags-tooltip placeholder="选择上游模型，或输入模型 ID 后回车">
                <ElOption v-for="m in modelChoices('speech')" :key="m" :label="speechModelOptionLabel(m)" :value="m" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
          <ElCol v-if="provForm.speech.provider !== 'beatapi'" :xs="24" :md="12">
            <ElFormItem label="网关模型名">
              <ElSelect v-model="provForm.speech.gatewayModel" clearable filterable allow-create default-first-option placeholder="跟随配音模型，或手填网关 ID">
                <ElOption v-for="m in withCurrent(modelChoices('speech'), provForm.speech.gatewayModel)" :key="m" :label="speechModelOptionLabel(m)" :value="m" />
              </ElSelect>
            </ElFormItem>
          </ElCol>
        </ElRow>
        <p v-if="provForm.speech.provider === 'beatapi'" class="mt-1 text-xs text-gray-500">Seed TTS 使用 BeatAPI 的音色，旧配音音色需在项目中重新选择。</p>
        <div v-else class="mt-1 text-xs text-gray-400">
          「拉取上游」只查询模型清单。「待核对」表示网关未标注能力，请确认支持语音合成再启用。
          系统音色内置，按供应商原名显示。
          Seed-Audio 1.5 默认使用上方配音地址和密钥，需要服务支持 contents/generations。模型目录可见不等于接口可用。
          <a class="ml-2" href="https://docs.volcengine.com/docs/DoubaoVoice/Tonelist-1?lang=zh" target="_blank" rel="noopener">豆包官方音色</a>
          <a class="ml-2" href="https://platform.minimax.cn/docs/faq/system-voice-id" target="_blank" rel="noopener">MiniMax 官方音色</a>
        </div>
      </ElForm>
    </ElCard>

    <!-- ── 模型显示名（别名） ── -->
    <ElCard shadow="never" class="mb-4">
      <template #header>
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-medium">模型显示名（别名）</span>
          <span class="text-xs text-gray-400">
            只改前端和小程序的显示文案；模型 ID、积分、计价和实际调用仍按原模型。
          </span>
        </div>
      </template>
      <ElTable :data="aliasRows(activeKind)" size="small" border empty-text="当前类别还没有启用模型">
        <ElTableColumn label="原模型" prop="id" min-width="260" />
        <ElTableColumn label="显示名" min-width="260">
          <template #default="{ row }">
            <ElInput
              v-model="provForm[activeKind].aliases[row.id]"
              maxlength="40"
              clearable
              placeholder="留空显示原名"
            />
          </template>
        </ElTableColumn>
      </ElTable>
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
  import VideoPlatformSettings from './VideoPlatformSettings.vue'

  defineOptions({ name: 'AdminProviders' })

  /** 模型下拉切到「自定义」时的哨兵值 */
  const CUSTOM_MODEL = '__custom__'

  const providers = ref<any>(null)
  const loading = ref(false)
  const providersSaving = ref(false)
  const beatAPIKey = ref('')
  const beatAPITesting = ref(false)
  const beatVideoCatalog = ref<ProviderModelChoice[]>([])
  const beatVideoLoading = ref(false)
  let savedProviderSections: Record<string, string> = {}
  const providersTesting = ref(false)
  const providerTabs = [
    { kind: 'text', label: '文本' }, { kind: 'image', label: '图片' },
    { kind: 'video', label: '视频' }, { kind: 'speech', label: '音频' }
  ] as const
  type Kind = typeof providerTabs[number]['kind']
  const kindLabels: Record<Kind, string> = { text: '文本', image: '图片', speech: '音频', video: '视频' }
  type PlatformForm = { enabled: boolean; base: string; key: string; keySet: boolean }
  const modelPlatformForm = reactive<Record<string, Record<string, PlatformForm>>>({})
  const platformCatalog = shallowRef<{ kind: Kind; id: string; models: ProviderModelChoice[] }>()
  const platformCatalogLoading = ref('')
  const videoPlatforms = [
    { id: 'yuanjet', label: '艺源（Yuanjet）' }, { id: 'sand', label: 'Sand.ai' }, { id: 'beatapi', label: 'BeatAPI' },
    { id: 'seedance', label: 'Seedance 原生直连', direct: true }, { id: 'dashscope', label: 'DashScope 直连', direct: true }
  ] as const
  const platformForm = reactive<Record<string, { enabled: boolean; base: string; key: string; keySet: boolean }>>({})
  for (const { id } of videoPlatforms) platformForm[id] = { enabled: true, base: '', key: '', keySet: false }
  const activeKind = ref<Kind>('text')
  const catalogs = reactive<Partial<Record<Kind, ProviderModelChoice[]>>>({})
  const catalogLoading = reactive<Partial<Record<Kind, boolean>>>({})
  const catalogError = reactive<Partial<Record<Kind, string>>>({})
  const catalogRequests: Partial<Record<Kind, symbol>> = {}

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
      aliases: {} as Record<string, string>,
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
      aliases: {} as Record<string, string>,
      size: '',
      quality: '',
      timeoutSeconds: 240,
       modelTimeouts: {} as Record<string, number>
    },
    video: {
      provider: '',
      apiStyle: 'native',
      base: '',
      key: '',
      model: '',
      models: [] as string[],
      aliases: {} as Record<string, string>,
      capabilities: {} as Record<string, any>,
      endpoints: {} as Record<string, any>,
      resolution: '',
      timeoutSeconds: 900,
      pollSeconds: 15,
      referenceEnabled: false
    },
    speech: { provider: '', base: '', key: '', model: '', models: [] as string[], aliases: {} as Record<string, string>, gatewayModel: '' }
  })
  const seedAudioModelID = 'doubao-seed-audio-1-5-261128'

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

  /** 统一过滤空值/字符串 undefined；历史配置或旧接口可能把 undefined 当模型名带进来。 */
  const cleanModelId = (value: any): string => {
    const model = String(value ?? '').trim()
    return model && model !== 'undefined' && model !== 'null' ? model : ''
  }

  const withCurrent = (values: any[] = [], current: any = '') => {
    const source = Array.isArray(values) ? values : []
    return [...new Set([...source.map(cleanModelId), cleanModelId(current)].filter(Boolean))]
  }
  const visibleTextModels = computed(() => {
    if (provForm.text.provider !== 'beatapi') return provForm.text.models
    return provForm.text.models.filter((id: string) => !!provForm.text.bindings?.[id] || catalogs.text?.some((model) => model.id === id))
  })

/** 别名表只保留非空项；空值表示回退原名。 */
const cleanAliases = (value: any): Record<string, string> =>
  Object.fromEntries(
    Object.entries(value && typeof value === 'object' ? value : {})
      .map(([model, alias]) => [cleanModelId(model), String(alias ?? '').trim()])
      .filter(([model, alias]) => model && alias)
  )

/** 视频能力只提交已知字段，避免把界面临时状态写进配置。 */
const cleanCapabilities = (value: any): Record<string, any> => {
  const out: Record<string, any> = {}
  const source = value && typeof value === 'object' ? value : {}
  for (const [rawModel, raw] of Object.entries(source)) {
    const model = cleanModelId(rawModel)
    if (!model || !raw || typeof raw !== 'object') continue
    const item = raw as Record<string, any>
    const resolutions = Array.isArray(item.resolutions)
      ? [...new Set(item.resolutions.map((value: any) => String(value || '').trim().toLowerCase()).filter(Boolean))]
      : []
    out[model] = {
      resolutions,
      minDuration: Number(item.minDuration) || 0,
      maxDuration: Number(item.maxDuration) || 0,
      referenceImages: item.referenceImages === true,
      referenceVideos: item.referenceVideos === true,
      referenceAudios: item.referenceAudios === true,
      firstFrame: item.firstFrame === true,
      lastFrame: item.lastFrame === true,
      maxImages: Number(item.maxImages) || 0,
      maxVideos: Number(item.maxVideos) || 0,
      maxAudios: Number(item.maxAudios) || 0
    }
  }
  return out
}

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

  function platformChoices(kind: Kind) {
    const platforms: Record<string, { label?: string }> = viewData.value[kind]?.platforms || {}
    const ids = Object.keys(platforms)
    return [...new Set(['yuanjet', 'beatapi', ...ids])].filter((id) => platforms[id]).map((id) => ({
      id, label: platforms[id].label || id, direct: !['yuanjet', 'beatapi'].includes(id)
    }))
  }

  function modelPlatformReady(kind: Kind, id: string) {
    if (id === 'beatapi') return Boolean(viewData.value.beatapi?.keySet || beatAPIKey.value.trim())
    const platform = modelPlatformForm[kind]?.[id]
    return Boolean(platform?.base && (platform.key || platform.keySet))
  }

  function currentModelPlatform(kind: Kind, model: string): string {
    const binding = provForm[kind].bindings?.[model]
    if (binding) return binding
    const saved = viewData.value[kind]
    if (saved?.provider === provForm[kind].provider && !saved?.bindings?.[model] && saved?.modelPlatforms?.[model]) {
      return saved.modelPlatforms[model]
    }
    if (provForm[kind].provider === 'beatapi') return 'beatapi'
    try {
      const host = new URL(provForm[kind].base).hostname.toLowerCase()
      if (host === 'api.yuanjet.com' || host.endsWith('.yuanjet.com')) return 'yuanjet'
    } catch { /* An unfinished legacy URL has no platform match. */ }
    return provForm[kind].provider === 'deepseek' || provForm[kind].provider === 'seedream' ? provForm[kind].provider : 'compatible'
  }

  function modelPlatformLabel(kind: Kind, id: string): string {
    return viewData.value[kind]?.platforms?.[id]?.label || '默认连接'
  }

  function modelPlatformOptionLabel(kind: Kind, id: string): string {
    return `${modelPlatformLabel(kind, id)}${modelPlatformForm[kind]?.[id]?.enabled === false ? ' · 已关闭' : modelPlatformReady(kind, id) ? '' : ' · 待配置'}`
  }

  function setModelPlatform(kind: Kind, model: string, id?: string) {
    const bindings = provForm[kind].bindings
    if (id) bindings[model] = id
    else delete bindings[model]
  }

  function modelBindingRows(kind: Kind) {
    return withCurrent([...provForm[kind].models, ...Object.keys(provForm[kind].bindings || {})], provForm[kind].model).map((id) => ({ id }))
  }

  function modelPlatformPayload(kind: Kind) {
    if (!viewData.value[kind]?.platforms) return {}
    const platforms = Object.fromEntries(Object.entries(modelPlatformForm[kind] || {}).map(([id, { enabled, base, key }]) => [
      id, id === 'beatapi' ? { enabled } : { enabled, base, key }
    ]))
    return { platforms, bindings: { ...provForm[kind].bindings } }
  }

  async function loadModelPlatformCatalog(id: string) {
    const kind = activeKind.value
    const settings = modelPlatformForm[kind]?.[id]
    if (kind === 'video' || !settings || platformCatalogLoading.value) return
    const draft = { platform: id, base: id === 'beatapi' ? '' : settings.base,
      key: id === 'beatapi' ? beatAPIKey.value.trim() : settings.key }
    platformCatalogLoading.value = id
    platformCatalog.value = undefined
    try {
      const { data } = await qf.providersCatalog(kind, draft)
      if (activeKind.value !== kind) return
      const models = data.models.filter((model) => !model.unsupported)
      if (models.length) platformCatalog.value = { kind, id, models }
      else ElMessage.info('该平台未返回此类模型，可手动填写模型 ID')
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '平台目录拉取失败')
    } finally { platformCatalogLoading.value = '' }
  }

  function addCatalogModel(id: string) {
    const catalog = platformCatalog.value
    if (!catalog || catalog.kind !== activeKind.value || !catalog.models.some((model) => model.id === id)) return
    const section = provForm[catalog.kind]
    if (section.bindings[id] && section.bindings[id] !== catalog.id) {
      ElMessage.info('此模型已绑定其他平台，请在模型表里确认后切换。')
      return
    }
    section.models = withCurrent(section.models, id)
    setModelPlatform(catalog.kind, id, catalog.id)
  }

  function fillProviders(view: any) {
    beatAPIKey.value = ''
    const d = view?.data || view || {}
    const tx = d.text || {}
    const im = d.image || {}
    const vd = d.video || {}
    const sp = d.speech || {}
    for (const kind of ['text', 'image', 'speech']) {
      const section = d[kind] || {}
      provForm[kind].bindings = { ...(section.bindings || {}) }
      modelPlatformForm[kind] = Object.fromEntries(Object.entries<Partial<PlatformForm>>(section.platforms || {}).map(([id, platform]) => [id, {
        enabled: platform.enabled !== false, base: platform.base || '', key: '', keySet: platform.keySet === true
      }]))
    }
    for (const { id } of videoPlatforms) {
      const platform = vd.platforms?.[id]
      platformForm[id] = { enabled: platform?.enabled !== false, base: platform?.base || '', key: '', keySet: platform?.keySet === true }
    }
    Object.assign(provForm.text, {
      provider: tx.provider || 'compatible',
      base: tx.base || '',
      key: tx.key || '',
      model: tx.model || '',
      models: Array.isArray(tx.models) ? tx.models : splitList(tx.models),
      aliases: cleanAliases(tx.aliases),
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
      aliases: cleanAliases(im.aliases),
      size: im.size || '',
      quality: im.quality || '',
      timeoutSeconds: provNum(im.timeoutSeconds, 240),
       modelTimeouts: cleanImageTimeouts(im.modelTimeouts)
    })
    Object.assign(provForm.video, {
      provider: vd.provider || '',
      apiStyle: vd.apiStyle || 'native',
      base: vd.base || '',
      key: vd.key || '',
      model: vd.model || '',
      models: Array.isArray(vd.models) ? vd.models : splitList(vd.models),
      aliases: cleanAliases(vd.aliases),
      capabilities: vd.capabilities && typeof vd.capabilities === 'object' ? JSON.parse(JSON.stringify(vd.capabilities)) : {},
      endpoints: vd.endpoints && typeof vd.endpoints === 'object' ? JSON.parse(JSON.stringify(vd.endpoints)) : {},
      resolution: vd.resolution || '',
      timeoutSeconds: provNum(vd.timeoutSeconds, 900),
      pollSeconds: provNum(vd.pollSeconds, 15),
      referenceEnabled: vd.referenceEnabled === true
    })
    Object.assign(provForm.speech, {
      provider: sp.provider || '',
      base: sp.base || '',
      key: sp.key || '',
      model: sp.model || '',
      models: Array.isArray(sp.models) ? sp.models : splitList(sp.models),
      aliases: cleanAliases(sp.aliases),
      gatewayModel: sp.gatewayModel || '',
    })
    for (const k of ['text', 'image', 'video', 'speech']) provCustom[k] = false
    // 先把已启用模型的能力对象补齐，表格渲染时不再就地改响应式数据。
    withCurrent(provForm.video.models, provForm.video.model).forEach((id: string) => videoCapability(id))
  }

  async function loadProviders() {
    loading.value = true
    try {
      const { data } = await qf.providers()
      providers.value = data
      fillProviders(data?.view)
      rememberProviderSections()
    } catch (e: any) {
      ElMessage.error(e?.message || '加载失败')
    } finally {
      loading.value = false
    }
  }

  function providerPayload() {
    return {
      beatapi: { key: beatAPIKey.value.trim() },
      text: {
        ...modelPlatformPayload('text'),
        provider: provForm.text.provider,
        base: provForm.text.base,
        key: provForm.text.key,
        model: provForm.text.model,
        models: withCurrent(provForm.text.models, provForm.text.model),
        aliases: cleanAliases(provForm.text.aliases),
        maxTokens: provNum(provForm.text.maxTokens, 32768),
        reasoningEffort: provForm.text.reasoningEffort,
        timeoutSeconds: provNum(provForm.text.timeoutSeconds, 180)
      },
      image: {
        ...modelPlatformPayload('image'),
        provider: provForm.image.provider,
        base: provForm.image.base,
        key: provForm.image.key,
        model: provForm.image.model,
        models: withCurrent(provForm.image.models, provForm.image.model),
        aliases: cleanAliases(provForm.image.aliases),
        size: provForm.image.size,
        quality: provForm.image.quality,
        timeoutSeconds: provNum(provForm.image.timeoutSeconds, 240),
        modelTimeouts: cleanImageTimeouts(provForm.image.modelTimeouts)
      },
      video: {
        provider: provForm.video.provider,
        apiStyle: provForm.video.apiStyle,
        base: provForm.video.base,
        key: provForm.video.key,
        model: provForm.video.model,
        models: withCurrent(provForm.video.models, provForm.video.model),
        aliases: cleanAliases(provForm.video.aliases),
        capabilities: cleanCapabilities(provForm.video.capabilities),
        endpoints: Object.fromEntries(Object.entries<Record<string, any>>(provForm.video.endpoints).filter(([, endpoint]) => hasVideoEndpoint(endpoint))),
        ...(viewData.value.video?.platforms ? { platforms: Object.fromEntries(videoPlatforms.map(({ id }) => {
          const { enabled, base, key } = platformForm[id]
          return [id, id === 'beatapi' ? { enabled } : { enabled, base, key }]
        })) } : {}),
        resolution: provForm.video.resolution,
        timeoutSeconds: provNum(provForm.video.timeoutSeconds, 900),
        pollSeconds: provNum(provForm.video.pollSeconds, 15),
        referenceEnabled: provForm.video.referenceEnabled === true
      },
      speech: {
        ...modelPlatformPayload('speech'),
        provider: provForm.speech.provider,
        base: provForm.speech.base,
        key: provForm.speech.key,
        model: provForm.speech.model,
        models: withCurrent(provForm.speech.models, provForm.speech.model),
        aliases: cleanAliases(provForm.speech.aliases),
        gatewayModel: provForm.speech.gatewayModel,
      }
    }
  }

  function rememberProviderSections() {
    savedProviderSections = Object.fromEntries(Object.entries(providerPayload()).map(([kind, section]) => [kind, JSON.stringify(section)]))
  }

  async function saveProviders() {
    if (providersSaving.value) return
    const revision = providers.value?.view?.revision
    if (providers.value?.source !== 'database' || !Number.isInteger(revision) || revision < 1 || loading.value) {
      ElMessage.error('请先确认后台和后端已同时更新，再刷新页面读取数据库配置')
      return
    }
    const patch = Object.fromEntries(Object.entries(providerPayload()).filter(([kind, section]) => JSON.stringify(section) !== savedProviderSections[kind]))
    if (!Object.keys(patch).length) {
      ElMessage.info('配置没有修改')
      return
    }
    providersSaving.value = true
    try {
      const { data } = await qf.providersSave(patch, revision)
      if (data?.source !== 'database' || data?.revision !== revision + 1 || data?.view?.revision !== data.revision) {
        throw new Error('未收到数据库写入确认，请刷新核对配置后再操作')
      }
      const prev = providers.value || {}
      providers.value = {
        ...prev,
        ...(data || {}),
        overrides: data?.overrides || prev.overrides || {},
        view: data?.view || prev.view || {}
      }
      ElMessage.success(`已写入数据库并生效（版本 ${data.revision}）`)
      if (data?.warning) ElMessage.warning('部分默认模型的积分价未设置，详见页面顶部提醒')
      // 再读一次拿最新的就绪状态与「改自数据库」标记；表单保持刚提交的值，
      // 免得后端视图不回显的字段（如手填的密钥）被回写清空。
      fillProviders(data?.view)
      rememberProviderSections()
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
    if (kind === 'text' && provForm.text.provider === 'beatapi') provForm.text.models = [...visibleTextModels.value]
    if (kind === 'text' && selected?.maxOutputTokens && provForm.text.maxTokens > selected.maxOutputTokens) {
      provForm.text.maxTokens = selected.maxOutputTokens
    }
  }

  async function verifyBeatAPI() {
    beatAPITesting.value = true
    try {
      const { data } = await qf.providersCatalog('text', { provider: 'beatapi', base: '', key: beatAPIKey.value.trim() })
      if (data.models.length) ElMessage.success(`BeatAPI 密钥验证通过 · ${data.models.length} 个对话模型`)
      else ElMessage.info('BeatAPI 密钥有效，当前未开放对话模型，可在视频页拉取视频模型')
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : 'BeatAPI 密钥校验失败')
    } finally {
      beatAPITesting.value = false
    }
  }

  function changeProvider(kind: Kind, selected: string) {
    if (Object.keys(provForm[kind].bindings || {}).length) {
      void loadCatalog(kind)
      return
    }
    const saved = viewData.value?.[kind] || {}
    if (selected === (saved.provider || '')) {
      // Returning to the saved service restores its model selection. A tour
      // of the BeatAPI options should not erase the previous default model.
      provForm[kind].model = saved.model || ''
      provForm[kind].models = Array.isArray(saved.models) ? [...saved.models] : splitList(saved.models)
      provCustom[kind] = false
      if (kind === 'image') {
        provForm.image.size = saved.size || ''
        provForm.image.quality = saved.quality || ''
      }
      if (kind === 'video') provForm.video.resolution = saved.resolution || ''
      if (kind === 'speech') provForm.speech.gatewayModel = saved.gatewayModel || ''
    } else if (selected === 'beatapi' || saved.provider === 'beatapi') {
      provForm[kind].model = ''
      provForm[kind].models = []
      provCustom[kind] = false
      if (kind === 'image') {
        provForm.image.quality = ''
      }
      if (kind === 'video') provForm.video.resolution = ''
    }
    void loadCatalog(kind)
  }

  function choice(kind: Kind): ProviderModelChoice | undefined {
    const id = provForm[kind].model
    if (kind === 'video' && isBeatAPIVideo(id)) {
      return beatVideoCatalog.value.find((model) => model.id === id) || providers.value?.capabilities?.video?.[id]
    }
    return catalogs[kind]?.find((model) => model.id === id) || providers.value?.capabilities?.[kind]?.[id]
  }

  const reasoningChoices = computed(() => choice('text')?.reasoning?.filter((v) => v !== 'auto') || ['none', 'low', 'medium', 'high'])

  for (const { kind } of providerTabs) {
    watch(() => catalogInput(kind), () => {
      delete catalogs[kind]
      delete catalogError[kind]
    })
  }

  function catalogInput(kind: Kind) {
    const { base, key, provider } = provForm[kind]
    return provider === 'beatapi'
      ? { provider, base: '', key: beatAPIKey.value.trim() }
      : { provider, base, key }
  }

  async function loadCatalog(kind: Kind) {
    const draft = catalogInput(kind)
    const request = Symbol(kind)
    catalogRequests[kind] = request
    const sameDraft = () => catalogRequests[kind] === request && JSON.stringify(catalogInput(kind)) === JSON.stringify(draft)
    catalogLoading[kind] = true
    delete catalogError[kind]
    try {
      const { data } = await qf.providersCatalog(kind, draft)
      if (!sameDraft()) return
      catalogs[kind] = data.models || []
      if (kind === 'video' && draft.provider === 'beatapi') beatVideoCatalog.value = catalogs.video || []
      if (!data.models?.length) catalogError[kind] = kind === 'text' && draft.provider === 'beatapi'
        ? '当前 BeatAPI 密钥未开放对话模型；视频型号请在视频页拉取。'
        : kind === 'speech'
        ? `上游返回 ${data.upstreamCount || 0} 个模型，未找到配音模型。可核对网关权限，或手动填写供应商的配音模型 ID。`
        : '该密钥未返回这一类别的模型，请核对网关和通道权限。'
    } catch (error: any) {
      if (sameDraft()) {
        catalogError[kind] = error?.message || '上游模型拉取失败'
      }
    } finally {
      if (catalogRequests[kind] === request) catalogLoading[kind] = false
    }
  }

  function modelChoices(kind: Kind): string[] {
    if (kind === 'text' && provForm.text.provider === 'beatapi') {
      return [...new Set([...(catalogs.text || []).map((model) => model.id), ...Object.keys(provForm.text.bindings || {})])]
    }
    const set = new Set<string>()
    const add = (value: any) => {
      const model = cleanModelId(value)
      if (model) set.add(model)
    }
    const sec = viewData.value?.[kind] || {}
    if ((sec.provider === 'beatapi') === (provForm[kind].provider === 'beatapi')) {
      add(viewCurrent.value?.[kind + 'Model'])
      add(sec.model)
      if (Array.isArray(sec.models)) sec.models.forEach(add)
    }
    for (const model of catalogs[kind] || []) {
      if (!model.unsupported) add(model.id)
    }
    provForm[kind].models.forEach(add)
    if (kind === 'speech' && provForm.speech.provider !== 'beatapi') add(seedAudioModelID)
    add(provForm[kind]?.model)
    return [...set]
  }

  /** 视频能力编辑：启用模型 + 当前默认模型 + 已经配过能力的模型。 */
  const VIDEO_RESOLUTION_CHOICES = ['480p', '720p', '1080p', '2k', '4k', '768p']

  const videoCapabilityRows = computed(() => {
    const ids = new Set<string>()
    withCurrent(provForm.video.models, provForm.video.model).forEach((id: string) => ids.add(id))
    Object.keys(provForm.video.capabilities || {}).forEach((id) => {
      const model = cleanModelId(id)
      if (model) ids.add(model)
    })
    Object.keys(provForm.video.endpoints || {}).forEach((id) => {
      const model = cleanModelId(id)
      if (model) ids.add(model)
    })
    return [...ids].map((id) => ({ id }))
  })

  const videoResolutionChoices = computed(() => {
    const values = new Set<string>(VIDEO_RESOLUTION_CHOICES)
    Object.values(provForm.video.capabilities || {}).forEach((capability: any) => {
      ;(capability?.resolutions || []).forEach((value: string) => values.add(value))
    })
    return [...values]
  })

  /** 新模型先从后台返回的默认能力初始化，运营只改需要覆盖的项。 */
  function videoCapability(id: string): Record<string, any> {
    const model = cleanModelId(id)
    if (!model) {
      return {
        resolutions: [], minDuration: 4, maxDuration: 15,
        referenceImages: true, referenceVideos: false, referenceAudios: false,
        firstFrame: true, lastFrame: true, maxImages: 9, maxVideos: 0, maxAudios: 0
      }
    }
    const beatAPI = isBeatAPIVideo(model) ? beatVideoCatalog.value.find((choice) => choice.id === model) : undefined
    const existing = provForm.video.capabilities?.[model]
    if (beatAPI && !existing?.resolutions?.length) {
      provForm.video.capabilities[model] = { ...beatAPI }
      return provForm.video.capabilities[model]
    }
    if (existing) return existing
    const fallback = providers.value?.capabilities?.video?.[model] || {}
    const capability = {
      resolutions: Array.isArray(fallback.resolutions) ? [...fallback.resolutions] : [],
      minDuration: Number(fallback.minDuration) || Number(fallback.duration?.[0]) || 4,
      maxDuration: Number(fallback.maxDuration) || Number(fallback.duration?.[1]) || 15,
      referenceImages: fallback.referenceImages !== false,
      referenceVideos: fallback.referenceVideos === true,
      referenceAudios: fallback.referenceAudios === true,
      firstFrame: fallback.firstFrame !== false,
      lastFrame: fallback.lastFrame !== false,
      maxImages: Number(fallback.maxImages) || 9,
      maxVideos: Number(fallback.maxVideos) || 10,
      maxAudios: Number(fallback.maxAudios) || 5
    }
    provForm.video.capabilities = { ...(provForm.video.capabilities || {}), [model]: capability }
    return capability
  }

  /**
   * 单模型服务配置覆盖。
   *
   * 空字段沿用上方全局视频服务；填了服务类型/地址/密钥/超时后，
   * 这个模型的任务会用自己这一套，不会和其它模型混用。
   */
  function videoEndpoint(id: string): Record<string, any> {
    const model = cleanModelId(id)
    if (!model) {
      return { platform: '', provider: '', apiStyle: '', base: '', key: '', timeoutSeconds: 0, pollSeconds: 0 }
    }
    if (Object.prototype.hasOwnProperty.call(provForm.video.endpoints, model)) return provForm.video.endpoints[model]
    const endpoint = {
      platform: '',
      provider: '',
      apiStyle: '',
      base: '',
      key: '',
      timeoutSeconds: 0,
      pollSeconds: 0
    }
    provForm.video.endpoints = { ...(provForm.video.endpoints || {}), [model]: endpoint }
    return provForm.video.endpoints[model]
  }

  function isBeatAPIVideo(id: string) {
    return modelVideoPlatform(id) === 'beatapi'
  }

  function modelVideoPlatform(id: string): string {
    const endpoint = provForm.video.endpoints?.[id]
    if (endpoint?.platform) return endpoint.platform
    const video = viewData.value.video
    const saved = video?.endpoints?.[id]
    const provider = endpoint?.provider || provForm.video.provider
    const style = endpoint?.apiStyle || provForm.video.apiStyle
    if (!saved?.platform && provider === (saved?.provider || video?.provider) && style === (saved?.apiStyle || video?.apiStyle)) {
      const route = video?.modelPlatforms?.[id]
      if (route) return route
    }
    if (provider === 'beatapi') return 'beatapi'
    if (/^happywan(?:-|$)/i.test(id)) return 'dashscope'
    const muse = /^(?:muse-video(?:-cdn)?|magi-2)$/.test(id)
    if (muse && style === 'sand') return 'sand'
    if (style === 'yuanjet' && (muse || provider === 'seedance')) return 'yuanjet'
    return provider === 'dashscope' || provider === 'seedance' ? provider : ''
  }

  function platformReady(id: string): boolean {
    const platform = platformForm[id]
    if (id === 'beatapi') return Boolean(viewData.value.beatapi?.keySet || beatAPIKey.value.trim())
    return Boolean(platform?.base && (platform.key || platform.keySet))
  }

  function videoPlatformLabel(id: string): string {
    return videoPlatforms.find((platform) => platform.id === id)?.label || '默认连接'
  }

  function platformOptionLabel(id: string): string {
    return `${videoPlatformLabel(id)}${!platformForm[id]?.enabled ? ' · 已关闭' : platformReady(id) ? '' : ' · 待配置'}`
  }

  function bindVideoPlatform(id: string, platform?: string) {
    videoEndpoint(id).platform = platform || ''
    if (platform) void selectVideoEndpoint(id, platform)
  }

  async function loadBeatVideoOptions() {
    if (beatVideoLoading.value) return
    const key = beatAPIKey.value.trim()
    beatVideoLoading.value = true
    try {
      const { data } = await qf.providersCatalog('video', { provider: 'beatapi', base: '', key })
      if (key !== beatAPIKey.value.trim()) return
      beatVideoCatalog.value = data.models.filter((model) => !model.unsupported)
      if (!beatVideoCatalog.value.length) ElMessage.info('BeatAPI 视频目录暂无可用模型')
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '无法读取 BeatAPI 视频目录')
    } finally {
      beatVideoLoading.value = false
    }
  }

  function addBeatVideoModel(id: string) {
    const model = beatVideoCatalog.value.find((item) => item.id === id)
    if (!model) return
    const enabled = withCurrent(provForm.video.models, provForm.video.model)
    if (enabled.includes(id) && !isBeatAPIVideo(id)) {
      ElMessage.info('这个型号已使用其他服务。请在下方单模型配置中切换到 BeatAPI。')
      return
    }
    provForm.video.models = withCurrent(enabled, id)
    videoEndpoint(id).platform = 'beatapi'
    provForm.video.capabilities[id] = { ...model }
  }

  async function selectVideoEndpoint(id: string, selected: string) {
    if (selected !== 'beatapi' || !platformForm.beatapi.enabled || !platformReady('beatapi')) return
    try {
      const { data } = await qf.providersCatalog('video', { provider: 'beatapi', base: '', key: beatAPIKey.value.trim() })
      if (!isBeatAPIVideo(id)) return
      beatVideoCatalog.value = data.models
      const model = data.models.find((item) => item.id === id)
      if (!model) throw new Error('BeatAPI 模型目录未返回这个型号')
      provForm.video.capabilities[id] = { ...model }
      if (provForm.video.model === id && !model.resolutions?.includes(provForm.video.resolution)) {
        provForm.video.resolution = model.resolutions?.[0] || ''
      }
    } catch (error) {
      ElMessage.error(error instanceof Error ? error.message : '无法读取 BeatAPI 视频模型能力')
    }
  }

  function speechModelOptionLabel(id: string) {
    if (id === seedAudioModelID) {
      const item = catalogs.speech?.find((model) => model.id === id)
      return `${id}（${item ? item.unverified ? '已从上游拉取 · 待核对生成路由' : '已从上游拉取' : '官方型号 · 未从上游确认'}）`
    }
    return catalogs.speech?.find((model) => model.id === id)?.unverified ? `${id}（待核对）` : id
  }

  function cleanImageTimeouts(raw: unknown): Record<string, number> {
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {}
    return Object.fromEntries(Object.entries(raw).filter(([id, seconds]) =>
      !!cleanModelId(id) && Number.isInteger(seconds) && seconds > 0 && seconds <= 3600))
  }

  const imageTimeoutRows = computed(() => withCurrent([
    ...provForm.image.models, ...Object.keys(provForm.image.modelTimeouts)
  ], provForm.image.model).map((id) => ({ id })))

  function hasVideoEndpoint(endpoint: Record<string, any>): boolean {
    return Boolean(endpoint.platform || endpoint.provider || endpoint.apiStyle || endpoint.base?.trim() || endpoint.key?.trim() ||
      endpoint.timeoutSeconds > 0 || endpoint.pollSeconds > 0 || endpoint.hosts?.length)
  }

  function capabilityTags(id: string): string[] {
    if (!cleanModelId(id)) return []
    const capability = videoCapability(id)
    const tags: string[] = []
    if (capability.referenceImages) tags.push('参考图')
    if (capability.referenceVideos) tags.push('参考视频')
    if (capability.referenceAudios) tags.push('参考音频')
    if (capability.firstFrame) tags.push('首帧')
    if (capability.lastFrame) tags.push('尾帧')
    return tags
  }

  /** 别名编辑表：当前类别所有可选模型 + 已启用模型 + 已配别名。 */
  function aliasRows(kind: Kind): Array<{ id: string }> {
    if (kind === 'text' && provForm.text.provider === 'beatapi') return modelChoices(kind).map((id) => ({ id }))
    const ids = new Set<string>()
    modelChoices(kind).forEach((id) => ids.add(id))
    withCurrent(provForm[kind].models, provForm[kind].model).forEach((id: string) => ids.add(id))
    Object.keys(provForm[kind].aliases || {}).forEach((id) => {
      const model = cleanModelId(id)
      if (model) ids.add(model)
    })
    return [...ids].map((id) => ({ id }))
  }

  /** 表单里的模型名不在候选里，说明是自定义值 */
  function modelSelectValue(kind: Kind): string {
    const model = String(provForm[kind]?.model || '')
    if (!model) return ''
    if (kind === 'text' && provForm.text.provider === 'beatapi' && !modelChoices(kind).includes(model)) return ''
    return modelChoices(kind).includes(model) ? model : CUSTOM_MODEL
  }

  const savedBeatTextUnavailable = computed(() => viewData.value?.text?.provider === 'beatapi' &&
    catalogs.text !== undefined && !catalogs.text.some((model) => model.id === viewCurrent.value?.textModel))

  const provReady = (kind: string) => viewStatus.value?.[kind]?.ready === true &&
    !(kind === 'text' && savedBeatTextUnavailable.value)

  /** 这一项是不是被后台改过（overrides 里只要有非空字段就算） */
  const provOverridden = (kind: string) => {
    const sec = (providers.value?.overrides || {})[kind]
    if (!sec || typeof sec !== 'object') return false
    return Object.values(sec as Record<string, unknown>).some(
      (v) =>
        (typeof v === 'string' && v !== '') ||
        (typeof v === 'number' && v > 0) ||
        v === true ||
        (Boolean(v) && typeof v === 'object' && Object.keys(v as Record<string, unknown>).length > 0)
    )
  }

  /** 一行说明：未就绪时列 issues，就绪时给当前模型名 */
  const provLine = (kind: string) => {
    if (kind === 'text' && savedBeatTextUnavailable.value) return '当前密钥的对话目录不包含已保存的文本模型'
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
  .video-capability-detail { padding: 4px 8px 8px; }
  .video-capability-switches { display: flex; flex-wrap: wrap; gap: 18px; align-items: center; }
  .video-capability-switches label { display: inline-flex; align-items: center; gap: 6px; font-size: 12px; }
  .video-capability-limits { display: flex; flex-wrap: wrap; gap: 22px; align-items: center; margin-top: 12px; font-size: 12px; }
  .video-capability-limits span { display: inline-flex; align-items: center; gap: 8px; }
  .video-capability-limits :deep(.el-input-number) { width: 100px; }
  .video-endpoint-field { display: flex; flex-direction: column; gap: 4px; margin-bottom: 8px; font-size: 12px; color: #6b7280; }
  .video-endpoint-field :deep(.el-select), .video-endpoint-field :deep(.el-input), .video-endpoint-field :deep(.el-input-number) { width: 100%; }
  .video-capability-duration { display: flex; align-items: center; gap: 6px; }
  .video-capability-duration :deep(.el-input-number) { width: 82px; }
</style>
