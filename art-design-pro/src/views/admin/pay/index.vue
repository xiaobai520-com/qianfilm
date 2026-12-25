<!--
  套餐权益：会员 / 团队 / 积分包 / 合伙人 的权益条目 + 生效权限动态配置。

  两条线要分清：
    权益文案（items）—— 前台会员卡上那一行行文字，纯展示，运行时没人读；
    生效权限（entitlements）—— 模型白名单 / 功能开关 / 数量额度，后端真的会拦。
  运营最容易搞混的就是只改文案以为权限也变了，所以同一张卡里并排放，标题写死区别。
-->
<template>
  <div class="admin-page p-4" v-loading="loading || saving">
    <div class="flex items-center justify-between mb-4 flex-wrap gap-3">
      <div class="flex items-center gap-3">
        <h2 class="text-lg font-semibold">套餐权益</h2>
        <ElTag v-if="dirtyCount" type="warning" effect="light">
          {{ dirtyCount }} 处未保存修改
        </ElTag>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <ElButton size="small" type="primary" @click="openProduct(null, { planMode: true })">新增套餐</ElButton>
        <ElButton size="small" :disabled="!selectedGroup" @click="addProductToSelectedPlan">新增商品</ElButton>
        <ElButton size="small" :loading="importing" @click="importCatalog">导入参考价目表</ElButton>
        <ElButton size="small" :loading="loading" @click="refresh">刷新</ElButton>
        <ElButton size="small" :disabled="!dirtyCount || saving" @click="discard">放弃修改</ElButton>
        <ElButton
          size="small"
          type="primary"
          :loading="saving"
          :disabled="!dirtyCount"
          @click="save()"
        >
          保存全部修改
        </ElButton>
      </div>
    </div>

    <p class="text-sm text-gray-500 mb-4">
      普通用户的视频选项由已启用模型、当前套餐和对应工作区的计价共同决定。
      <RouterLink class="pay-link" to="/admin-users/list">到用户管理查看实际权限</RouterLink>
    </p>

    <ElAlert v-if="entitlementsError" type="error" :closable="false" show-icon class="mb-3">
      <template #title>生效权限不可用</template>
      <p class="text-xs">{{ entitlementsError }}</p>
    </ElAlert>

    <div class="pay-layout">
      <aside class="pay-nav" aria-label="套餐列表">
        <h3>套餐</h3>
        <button v-if="entReady" type="button" :aria-pressed="selectedPlan === 'free'" @click="selectPlan('free')">
          <span>免费档</span><small v-if="freeDirty">未保存</small>
        </button>
        <button v-for="g in groups" :key="g.key" type="button" :aria-pressed="selectedPlan === g.key" @click="selectPlan(g.key)">
          <span>{{ g.name }}</span><small>{{ anyDirty(g.key) ? '未保存' : g.published ? '已上架' : '未上架' }}</small>
        </button>
      </aside>
      <div class="pay-main">
      <!-- 免费档：没有生效会员的用户都走这一份 -->
      <article v-if="selectedPlan === 'free' && entReady && freeDraft" class="pay-card" :class="{ 'is-dirty': freeDirty }">
        <header class="pay-card-head">
          <div class="min-w-0">
            <div class="flex items-center gap-2">
              <h3 class="text-base font-semibold truncate">免费档</h3>
              <ElTag v-if="freeDirty" size="small" type="warning" effect="plain">未保存</ElTag>
            </div>
            <p class="text-xs text-gray-500">所有未开通 / 会员已到期的用户都按这一档执行</p>
          </div>
          <ElButton
            size="small"
            type="primary"
            :loading="saving"
            :disabled="!freeDirty"
            @click="saveFree"
          >
            保存
          </ElButton>
        </header>
         <EntitlementsForm :ent="freeDraft" :catalog="catalog" :resolutions="resolutions" :workspace="entitlementWorkspace" wide />
      </article>

        <article
          v-for="g in selectedGroups"
          :key="g.key"
          class="pay-card"
          :class="{ 'is-dirty': anyDirty(g.key) }"
        >
          <header class="pay-card-head">
            <div class="min-w-0">
              <div class="flex items-center gap-2">
                <h3 class="text-base font-semibold truncate">{{ g.name }}</h3>
                <ElTag size="small" :type="g.published ? 'success' : 'info'" effect="plain">
                  {{ g.published ? '已上架' : '未上架' }}
                </ElTag>
                <ElTag v-if="anyDirty(g.key)" size="small" type="warning" effect="plain">
                  未保存
                </ElTag>
              </div>
              <p class="text-xs text-gray-500">{{ usesEntitlements(g) ? '同档位的不同周期共用一套使用权限' : '购买后发放积分' }}</p>
            </div>
          </header>

          <div class="pay-section">
            <h4>使用权限</h4>
             <EntitlementsForm v-if="entReady && usesEntitlements(g)" :ent="entOf(g.key)" :catalog="catalog" :resolutions="resolutions" :workspace="entitlementWorkspace" />
            <p v-else class="pay-section-note">该套餐不涉及模型与功能权限。</p>
          </div>

          <div class="pay-section">
            <div class="pay-section-head">
              <h4>商品与价格</h4>
              <ElButton size="small" @click="addProductToPlan(g)">+ 添加商品</ElButton>
            </div>
            <div class="pay-card-body">
            <div class="pay-price-list">
              <div v-for="p in detailsOf(g.key)" :key="p.id" class="pay-price-row">
                <div class="pay-price-name">
                  <span class="truncate" :title="p.name || p.id">{{ p.name || p.id }}</span>
                  <ElTag size="small" :type="p.published ? 'success' : 'info'" effect="plain">
                    {{ p.published ? '上架中' : '未上架' }}
                  </ElTag>
                  <span class="pay-price-days">{{ daysLabel(p) }}</span>
                  <ElTag v-if="p.xpayProductId" size="small" type="success" effect="plain">虚拟道具已配</ElTag>
                  <ElTag v-else size="small" type="warning" effect="plain">虚拟道具未配</ElTag>
                  <ElButton size="small" text type="primary" @click="openProductByID(p.id)">编辑商品</ElButton>
                  <ElButton
                    size="small"
                    text
                    type="danger"
                    :loading="deletingProduct === p.id"
                    @click="deleteProduct(g, p)"
                  >删除商品</ElButton>
                </div>
                <div class="pay-price-fields">
                  <div class="pay-price-field is-readonly">
                    <span>金额（元）</span>
                    <strong>¥{{ (Number(p.amountFen || 0) / 100).toFixed(2) }}</strong>
                  </div>
                  <div class="pay-price-field is-readonly">
                    <span>划线价（元）</span>
                    <strong>{{ p.compareAmountFen ? `¥${(Number(p.compareAmountFen) / 100).toFixed(2)}` : '—' }}</strong>
                  </div>
                  <div class="pay-price-field is-readonly">
                    <span>积分</span>
                    <strong>{{ p.credits ?? 0 }}</strong>
                  </div>
                  <span class="pay-price-hint">价格与积分请点「编辑商品」修改</span>
                </div>
                <ElCheckbox v-model="priceDraft[p.id].showOnWeb">网页展示</ElCheckbox>
                <ElCheckbox v-model="priceDraft[p.id].showOnMini">小程序展示</ElCheckbox>

                <div class="pay-product-detail">
                  <div class="pay-detail-stats">
                    <div class="pay-detail-stat">
                      <span>虚拟道具 ID</span>
                      <strong :class="{ 'is-missing': !p.xpayProductId }">{{ p.xpayProductId || '未配置' }}</strong>
                    </div>
                    <div class="pay-detail-stat">
                      <span>积分有效期</span>
                      <strong>{{ p.creditValidityDays || 0 }} 天</strong>
                    </div>
                    <div class="pay-detail-stat">
                      <span>展示顺序</span>
                      <strong>{{ p.sortOrder ?? 0 }}</strong>
                    </div>
                    <div class="pay-detail-stat">
                      <span>卡片角标</span>
                      <strong>{{ p.badge || '无' }}</strong>
                    </div>
                    <div class="pay-detail-stat">
                      <span>突出显示</span>
                      <strong>{{ p.featured ? '是' : '否' }}</strong>
                    </div>
                    <div class="pay-detail-stat">
                      <span>仅付费会员</span>
                      <strong>{{ p.requiresMembership ? '是' : '否' }}</strong>
                    </div>
                  </div>

                  <div class="pay-detail-copy">
                    <div class="pay-detail-copy-row">
                      <span>商品说明</span>
                      <p :class="{ 'is-empty': !p.description }">{{ p.description || '未填写' }}</p>
                    </div>
                    <div class="pay-detail-copy-row">
                      <span>权益说明</span>
                      <ul v-if="(p.benefits || '').trim()" class="pay-benefit-list">
                        <li v-for="(line, i) in (p.benefits || '').split(/\r?\n/).filter((x) => x.trim())" :key="i">
                          <em>✓</em>{{ line }}
                        </li>
                      </ul>
                      <p v-else class="is-empty">未填写</p>
                    </div>
                    <div class="pay-detail-copy-row is-last">
                      <span>退款说明</span>
                      <p :class="{ 'is-empty': !p.refundPolicy }">{{ p.refundPolicy || '未填写' }}</p>
                    </div>
                  </div>
                </div>
              </div>
              <p v-if="!detailsOf(g.key).length" class="text-xs text-gray-400 py-2">
                该套餐下没有可编辑的商品。
              </p>
            </div>

              </div>
          </div>

          <div class="pay-section">
            <h4>展示文案</h4>
            <div class="pay-card-body">
            <ol v-if="draftOf(g.key).length" class="pay-items">
              <li v-for="(__, i) in draftOf(g.key)" :key="i" class="pay-item">
                <span class="pay-item-no">{{ i + 1 }}</span>
                <ElInput
                  v-model="draft[g.key][i]"
                  size="small"
                  :maxlength="limits.maxLength"
                  placeholder="例如：作品不添加品牌水印"
                  :aria-label="`第 ${i + 1} 条权益`"
                />
                <ElButton
                  size="small"
                  text
                  :disabled="i === 0"
                  title="上移"
                  @click="moveItem(g.key, i, -1)"
                >
                  ↑
                </ElButton>
                <ElButton
                  size="small"
                  text
                  :disabled="i === draftOf(g.key).length - 1"
                  title="下移"
                  @click="moveItem(g.key, i, 1)"
                >
                  ↓
                </ElButton>
                <ElButton size="small" text type="danger" title="删除" @click="removeItem(g.key, i)">
                  ✕
                </ElButton>
              </li>
            </ol>
            <p v-else class="text-xs text-gray-400 py-2">暂无权益条目，前台不会显示权益区。</p>
            <div class="pay-inline-actions">
              <ElButton
                size="small"
                :disabled="draftOf(g.key).length >= limits.maxItems"
                @click="addItem(g.key)"
              >
                + 添加一条
              </ElButton>
              <ElButton size="small" :disabled="!templates[g.key]?.length" @click="useTemplate(g.key)">
                恢复默认文案
              </ElButton>
              <span class="pay-foot-gap"></span>
              <span class="text-xs text-gray-400">
                {{ draftOf(g.key).length }} / {{ limits.maxItems }} 条
              </span>
            </div>
              </div>
          </div>

          <footer class="pay-card-foot">
            <span class="text-xs text-gray-400">
              {{ g.ids.length }} 个商品
            </span>
            <span class="pay-foot-gap"></span>
            <ElButton
              size="small"
              type="danger"
              plain
              :loading="deleting === g.key"
              :disabled="saving || !!deleting"
              @click="deletePlan(g)"
            >
              删除套餐
            </ElButton>
            <ElButton
              size="small"
              type="primary"
              :loading="saving"
              :disabled="!anyDirty(g.key)"
              @click="save(g.key)"
            >
              保存
            </ElButton>
          </footer>
        </article>
        <ElEmpty v-if="!loading && selectedPlan !== 'free' && !selectedGroups.length" description="暂无套餐，可用「新增套餐 / 新增商品」创建。" />
      </div>
    </div>

    <!-- 商品编辑：价格、积分、虚拟道具、权益文案都在这里，和套餐配置同一页 -->
    <ElDialog
      v-model="productVisible"
      :title="pf.id ? '编辑商品' : pf.planMode ? '新增套餐' : '新增商品'"
      width="720px"
      top="6vh"
      destroy-on-close
    >
      <ElAlert
        v-if="pf.lockPlan"
        type="info"
        :closable="false"
        show-icon
        class="mb-3"
        :title="`归属套餐：${pf.tierName}（商品不能改套餐档位）`"
      />
      <ElForm label-width="170px" label-position="right">
        <ElFormItem label="商品名称" required>
          <ElInput v-model="pf.name" maxlength="80" :placeholder="pf.planMode ? '例如：基础套餐月付' : '例如：基础套餐年付 / 10000 积分包'" />
        </ElFormItem>
        <ElFormItem label="商品类型">
          <ElSelect v-model="pf.kind" style="width: 100%" :disabled="pf.lockPlan">
            <ElOption label="会员套餐" value="membership" />
            <ElOption label="团队套餐" value="team" />
            <ElOption label="积分包" value="credits" />
            <ElOption label="合伙人" value="partner" />
          </ElSelect>
        </ElFormItem>
        <ElFormItem label="套餐名称" :required="pf.planMode">
          <ElInput
            v-model="pf.tierName"
            maxlength="40"
            :disabled="pf.lockPlan"
            placeholder="同一档位的月付/年付共用一个名称，例如：基础套餐 / 专业版"
          />
        </ElFormItem>
        <ElFormItem label="套餐档位">
          <ElInputNumber v-model="pf.tier" :min="0" :step="1" :disabled="pf.lockPlan" />
          <span class="text-xs text-gray-400 ml-2">数字越大等级越高；同一档位的月付、年付合并在同一张套餐卡里</span>
        </ElFormItem>
        <ElFormItem label="人民币价格（元）" required>
          <ElInputNumber v-model="pf.amountYuan" :min="0.01" :step="0.01" :precision="2" />
        </ElFormItem>
        <ElFormItem label="参考价格（元，可留空）">
          <ElInputNumber v-model="pf.compareYuan" :min="0" :step="0.01" :precision="2" />
        </ElFormItem>
        <ElFormItem label="商品积分">
          <ElInputNumber v-model="pf.credits" :min="0" :step="1" />
        </ElFormItem>
        <ElFormItem label="积分有效天数（0 为永久）">
          <ElInputNumber v-model="pf.creditValidityDays" :min="0" :step="1" />
        </ElFormItem>
        <ElFormItem label="会员天数">
          <ElInputNumber v-model="pf.membershipDays" :min="0" :step="1" />
        </ElFormItem>
        <ElFormItem label="微信虚拟支付道具 ID">
          <ElInput v-model="pf.xpayProductId" maxlength="64" placeholder="MP 虚拟支付 → 道具管理里发布后的道具 ID；小程序下单必填" />
          <p class="text-xs text-gray-400 mt-1">道具价格必须与本商品人民币价格一致；未填时小程序会提示该套餐未接入虚拟支付。</p>
        </ElFormItem>
        <ElFormItem label="展示顺序（小的在前）">
          <ElInputNumber v-model="pf.sortOrder" :min="0" :step="1" />
        </ElFormItem>
        
        <ElFormItem label="商品说明">
          <ElInput v-model="pf.description" type="textarea" :rows="2" maxlength="1000" />
        </ElFormItem>
        <ElFormItem label="权益说明（每行一项）">
          <ElInput v-model="pf.benefits" type="textarea" :rows="3" maxlength="2000" />
        </ElFormItem>
        <ElFormItem label="退款说明" required>
          <ElInput v-model="pf.refundPolicy" type="textarea" :rows="2" maxlength="2000" />
        </ElFormItem>
        <ElFormItem label="卡片角标（可选）">
          <ElInput v-model="pf.badge" maxlength="32" />
        </ElFormItem>
        <ElFormItem label="标记">
          <div class="flex flex-col gap-2">
            <ElCheckbox v-model="pf.published">上架此商品</ElCheckbox>
            <ElCheckbox v-model="pf.featured">突出显示此套餐</ElCheckbox>
            <ElCheckbox v-model="pf.requiresMembership">仅付费会员可购买</ElCheckbox>
          </div>
        </ElFormItem>
        <p class="text-xs text-gray-400">月度套餐填 30 天，年度套餐填 365 天；保存后原地更新当前商品，已有订单价格不变。</p>
      </ElForm>
      <template #footer>
        <ElButton size="small" @click="productVisible = false">取消</ElButton>
        <ElButton size="small" type="primary" :loading="productSaving" @click="saveProduct">保存</ElButton>
      </template>
    </ElDialog>
  </div>
</template>

<script setup lang="ts">
  import { ElMessage, ElMessageBox } from 'element-plus'
  import { useRoute } from 'vue-router'
  import qf from '@/api/qianfilm'
  import EntitlementsForm from './EntitlementsForm.vue'
  import {
    normalizeEnt,
    cloneEnt,
    entKey,
    type Entitlements,
    type ModelCatalog
  } from './types'

  defineOptions({ name: 'AdminPay' })

  interface PriceDetail {
    id: string
    name: string
    kind?: string
    tier?: number
    tierName?: string
    amountFen: number
    compareAmountFen: number
    credits: number
    showOnWeb?: boolean
    showOnMini?: boolean
    membershipDays: number
    creditValidityDays: number
    xpayProductId?: string
    description?: string
    benefits?: string
    refundPolicy?: string
    badge?: string
    featured?: boolean
    requiresMembership?: boolean
    sortOrder?: number
    published: boolean
    version: number
  }

  interface BenefitGroup {
    key: string
    name: string
    tier?: number
    tierName?: string
    kind: string
    ids: string[]
    products: string[]
    published: number
    items: string[]
    entitlements?: any
    /** 组内每个商品的价格/积分（月付、年付各一条） */
    details?: PriceDetail[]
  }

  /** 编辑态的价格行，单位是「元」（提交时乘 100 换成「分」） */
  interface PriceRow {
    amountYuan: number
    compareYuan: number
    credits: number
    showOnWeb: boolean
    showOnMini: boolean
  }

  const loading = ref(false)
  const saving = ref(false)
  const deleting = ref('')
  const deletingProduct = ref('')
  const importing = ref(false)
  const productSaving = ref(false)
  const overview = ref<Record<string, any> | null>(null)
  const groups = ref<BenefitGroup[]>([])
  const route = useRoute()
  const selectedPlan = ref(typeof route.query.plan === 'string' ? route.query.plan : 'free')
  const entitlementWorkspace = computed(() => {
    if (route.query.workspace === 'canvas') return 'canvas'
    if (['story', 'whole', 'episodic'].includes(String(route.query.workspace))) return 'story'
  })
  watch(() => route.query.plan, (key) => {
    if (route.name === 'AdminPay' && typeof key === 'string' && (key === 'free' || groups.value.some((group) => group.key === key))) {
      selectedPlan.value = key
    }
  })
  const selectedGroup = computed(() => groups.value.find((group) => group.key === selectedPlan.value) || null)
  const selectedGroups = computed(() => (selectedGroup.value ? [selectedGroup.value] : []))
  const templates = ref<Record<string, string[]>>({})
  const limits = ref({ maxItems: 20, maxLength: 60 })
  const catalog = ref<ModelCatalog>({ text: [], image: [], speech: [], video: [] })
  const resolutions = ref<string[]>([])
  /** 权限接口拉不到时的原因（页面顶部提示，避免运营以为是权限真的没配） */
  const entitlementsError = ref('')

  /** 编辑态独立存放，才能算出哪些组被改过（脏标记） */
  const draft = reactive<Record<string, string[]>>({})
  const entDraft = reactive<Record<string, Entitlements>>({})
  /**
   * 价格/积分编辑态，按**商品编号**索引（不是按组）：同一档位的月付与年付
   * 金额本来就不同，按组存一个数会互相覆盖。
   */
  const priceDraft = reactive<Record<string, PriceRow>>({})
  /** 落库快照，用于比对 */
  const benefitBase = reactive<Record<string, string[]>>({})
  const entBase = reactive<Record<string, Entitlements>>({})
  const priceBase = reactive<Record<string, PriceRow>>({})
  const freeDraft = ref<Entitlements | null>(null)
  const freeBase = ref<Entitlements | null>(null)

  /** 后端没有权限接口时整块权限编辑区不渲染，避免「填了却存不进去」 */
  const entReady = computed(() => !entitlementsError.value)

  function usesEntitlements(group: BenefitGroup) {
    return ['membership', 'team', 'partner'].includes(group.kind)
  }

  function selectPlan(key: string) {
    selectedPlan.value = key
  }

  /** 只读取值：渲染期不能改 reactive（否则会触发递归更新），空值统一回落到同一个空数组 */
  const EMPTY_ITEMS: string[] = []

  function draftOf(key: string): string[] {
    return draft[key] || EMPTY_ITEMS
  }

  /** 组内商品明细（后端 details，老后端没有该字段时回落到空数组） */
  function detailsOf(key: string): PriceDetail[] {
    const g = groups.value.find((x) => x.key === key)
    return g?.details || EMPTY_DETAILS
  }

  const EMPTY_DETAILS: PriceDetail[] = []

  /** 月付 30 天 / 年付 365 天 / 积分包 30 天有效，展示在商品名后面 */
  function daysLabel(p: PriceDetail): string {
    const parts: string[] = []
    if (p.membershipDays > 0) parts.push(`${p.membershipDays} 天`)
    if (p.kind === 'credits' && p.creditValidityDays > 0) {
      parts.push(`积分 ${p.creditValidityDays} 天有效`)
    }
    return parts.join(' · ')
  }

  function money2(yuan: number): number {
    return Math.round((Number(yuan) || 0) * 100)
  }

  function entOf(key: string): Entitlements {
    return entDraft[key] || normalizeEnt(null)
  }

  function normalize(list?: string[]): string[] {
    return (list || []).map((s) => String(s ?? '').trim()).filter(Boolean)
  }

  function resetDraft() {
    for (const key of Object.keys(draft)) delete draft[key]
    for (const key of Object.keys(entDraft)) delete entDraft[key]
    for (const key of Object.keys(benefitBase)) delete benefitBase[key]
    for (const key of Object.keys(entBase)) delete entBase[key]
    for (const key of Object.keys(priceDraft)) delete priceDraft[key]
    for (const key of Object.keys(priceBase)) delete priceBase[key]
    for (const g of groups.value) {
      draft[g.key] = [...(g.items || [])]
      benefitBase[g.key] = normalize(g.items)
      const ent = normalizeEnt(g.entitlements)
      entDraft[g.key] = ent
      entBase[g.key] = cloneEnt(ent)
      for (const p of g.details || []) {
        const row: PriceRow = {
          amountYuan: Number(p.amountFen || 0) / 100,
          compareYuan: Number(p.compareAmountFen || 0) / 100,
          credits: Number(p.credits || 0),
          showOnWeb: p.showOnWeb !== false,
          showOnMini: p.showOnMini !== false
        }
        priceDraft[p.id] = { ...row }
        priceBase[p.id] = { ...row }
      }
    }
  }

  /** 与后端同口径比较：去空白、丢空行后逐条比对，空行不算改动 */
  function benefitDirty(key: string): boolean {
    const base = benefitBase[key] || []
    const now = normalize(draft[key])
    return base.length !== now.length || base.some((v, i) => v !== now[i])
  }

  /** 后端没有权限接口时整块权限编辑区不渲染，避免「填了却存不进去」 */
  function entDirty(key: string): boolean {
    if (!entReady.value) return false
    const base = entBase[key]
    const now = entDraft[key]
    if (!base || !now) return false
    return entKey(base) !== entKey(now)
  }

  /** 该组里被改过价格的商品（返回商品编号列表） */
  function changedPriceIDs(key: string): string[] {
    const out: string[] = []
    for (const p of detailsOf(key)) {
      const now = priceDraft[p.id]
      const base = priceBase[p.id]
      if (!now || !base) continue
      if (
        money2(now.amountYuan) !== money2(base.amountYuan) ||
        money2(now.compareYuan) !== money2(base.compareYuan) ||
        Number(now.credits || 0) !== Number(base.credits || 0) ||
        now.showOnWeb !== base.showOnWeb ||
        now.showOnMini !== base.showOnMini
      ) {
        out.push(p.id)
      }
    }
    return out
  }

  function priceDirty(key: string): boolean {
    return changedPriceIDs(key).length > 0
  }

  function anyDirty(key: string): boolean {
    return benefitDirty(key) || entDirty(key) || priceDirty(key)
  }

  const freeDirty = computed(() => {
    if (!freeDraft.value || !freeBase.value) return false
    return entKey(freeBase.value) !== entKey(freeDraft.value)
  })

  const dirtyCount = computed(
    () => groups.value.filter((g) => anyDirty(g.key)).length + (freeDirty.value ? 1 : 0)
  )

  function addItem(key: string) {
    if (!draft[key]) draft[key] = []
    const list = draft[key]
    if (list.length >= limits.value.maxItems) {
      ElMessage.warning(`每个套餐最多 ${limits.value.maxItems} 条权益`)
      return
    }
    list.push('')
  }

  function removeItem(key: string, index: number) {
    draft[key]?.splice(index, 1)
  }

  function moveItem(key: string, index: number, delta: number) {
    const list = draft[key]
    if (!list) return
    const next = index + delta
    if (next < 0 || next >= list.length) return
    const [item] = list.splice(index, 1)
    list.splice(next, 0, item)
  }

  /** 恢复内置模板：只填进编辑态，仍需点保存才落库（避免误触直接改线上文案） */
  function useTemplate(key: string) {
    const tpl = templates.value[key]
    if (!tpl?.length) {
      ElMessage.warning('该套餐没有内置模板')
      return
    }
    draft[key] = [...tpl]
  }

  /** 完整商品数据（商品弹窗要用 version/revision/xpay 等 details 里没有的字段）。 */
  const allProducts = computed<any[]>(() => (overview.value?.products || []) as any[])

  function productByID(id: string) {
    return allProducts.value.find((p) => p.id === id) || null
  }

  const productVisible = ref(false)
  const pf = reactive<Record<string, any>>({
    id: '',
    version: 0,
    revision: 1,
    planMode: false,
    lockPlan: false,
    kind: 'membership',
    tier: 0,
    tierName: '',
    name: '',
    amountYuan: 0.01,
    compareYuan: 0,
    credits: 0,
    creditValidityDays: 30,
    membershipDays: 30,
    xpayProductId: '',
    sortOrder: 0,
    regularBonusPercent: 0,
    annualBonusPercent: 0,
    description: '',
    benefits: '',
    refundPolicy: '',
    badge: '',
    published: true,
    featured: false,
    requiresMembership: false
  })

  function nextPlanTier(kind: string) {
    const used = allProducts.value
      .map((p) => p?.data)
      .filter((d: any) => d && d.kind === kind)
      .map((d: any) => Number(d.tier) || 0)
    return Math.min(999, Math.max(0, ...used) + 1)
  }

  function openProductByID(id: string) {
    const row = productByID(id)
    if (!row) return
    openProduct(row)
  }

  /** 二级操作：在选中的套餐下新增商品，套餐类型/档位/名称都锁定。 */
  function addProductToPlan(group: BenefitGroup) {
    if (!group) return
    openProduct(null, {
      kind: group.kind,
      tier: group.tier ?? 1,
      tierName: group.name,
      lockPlan: true,
    })
  }

  function addProductToSelectedPlan() {
    const group = selectedGroup.value
    if (!group) {
      ElMessage.warning('先在左侧选择一个套餐，再新增商品')
      return
    }
    addProductToPlan(group)
  }

  function openProduct(
    row: any,
    preset?: { kind?: string; tier?: number; tierName?: string; planMode?: boolean; lockPlan?: boolean },
  ) {
    const v = row?.data || {}
    const kind = v.kind || preset?.kind || 'membership'
    const tier = Number(v.tier) || preset?.tier || (kind === 'membership' || kind === 'team' ? nextPlanTier(kind) : 0)
    Object.assign(pf, {
      id: row?.id || '',
      version: Number(row?.version || 0),
      revision: Number(v.revision || 1),
      planMode: Boolean(preset?.planMode),
      lockPlan: Boolean(preset?.lockPlan),
      kind,
      tier,
      tierName: v.tierName || preset?.tierName || '',
      name: v.name || '',
      amountYuan: Number(v.amountFen || 0) / 100 || 0.01,
      compareYuan: v.compareAmountFen ? Number(v.compareAmountFen) / 100 : 0,
      credits: Number(v.credits || 0),
      creditValidityDays: Number(v.creditValidityDays ?? 30),
      membershipDays: Number(v.membershipDays ?? 30),
      xpayProductId: v.xpayProductId || '',
      sortOrder: Number(v.sortOrder || 0),
      regularBonusPercent: Number(v.regularBonusPercent || 0),
      annualBonusPercent: Number(v.annualBonusPercent || 0),
      description: v.description || '',
      benefits: v.benefits || '',
      refundPolicy: v.refundPolicy || '',
      badge: v.badge || '',
      published: row ? Boolean(row.published) : true,
      featured: Boolean(v.featured),
      requiresMembership: Boolean(v.requiresMembership)
    })
    productVisible.value = true
  }

  async function saveProduct() {
    if (pf.planMode && !String(pf.tierName || '').trim()) {
      ElMessage.warning('请填写套餐名称')
      return
    }
    if (!String(pf.name || '').trim()) {
      ElMessage.warning('请填写商品名称')
      return
    }
    if (!(Number(pf.amountYuan) > 0)) {
      ElMessage.warning('请填写有效的人民币价格')
      return
    }
    if (!String(pf.refundPolicy || '').trim()) {
      ElMessage.warning('请填写退款说明')
      return
    }
    productSaving.value = true
    try {
      const payload: Record<string, any> = {
        name: pf.name,
        kind: pf.kind,
        tier: Number(pf.tier || 0),
        tierName: pf.tierName,
        amountFen: Math.round(Number(pf.amountYuan || 0) * 100),
        compareAmountFen: Math.round(Number(pf.compareYuan || 0) * 100),
        credits: Number(pf.credits || 0),
        creditValidityDays: Number(pf.creditValidityDays || 0),
        membershipDays: Number(pf.membershipDays || 0),
        xpayProductId: String(pf.xpayProductId || '').trim(),
        sortOrder: Number(pf.sortOrder || 0),
        regularBonusPercent: Number(pf.regularBonusPercent || 0),
        annualBonusPercent: Number(pf.annualBonusPercent || 0),
        description: pf.description,
        benefits: pf.benefits,
        refundPolicy: pf.refundPolicy,
        badge: pf.badge,
        published: Boolean(pf.published),
        featured: Boolean(pf.featured),
        requiresMembership: Boolean(pf.requiresMembership)
      }
      if (pf.id) {
        payload.id = pf.id
        payload.version = Number(pf.version || 0)
        payload.revision = Number(pf.revision || 1)
      }
      const saved = (await qf.saveProduct(payload)).data
      productVisible.value = false
      ElMessage.success('已保存')
      await load()
      const planKind = String(saved?.data?.kind || pf.kind || '')
      const planTier = Number(saved?.data?.tier || pf.tier || 0)
      if (planKind && planTier > 0) {
        const key = `${planKind}:${planTier}`
        if (groups.value.some((g) => g.key === key)) selectedPlan.value = key
      }
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      productSaving.value = false
    }
  }

  async function importCatalog() {
    try {
      await ElMessageBox.confirm(
        '将导入原站套餐与积分规则初始配置（不覆盖已有商品），是否继续？',
        '导入参考价目表',
        { type: 'warning', confirmButtonText: '导入', cancelButtonText: '取消' }
      )
    } catch {
      return
    }
    importing.value = true
    try {
      await qf.referenceCatalog()
      ElMessage.success('参考价目表已导入')
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '导入失败')
    } finally {
      importing.value = false
    }
  }

  async function load() {
    loading.value = true
    entitlementsError.value = ''
    try {
      // 权益文案是必需项；权限是增强项 ——
      // 老版本后端没有 /admin/entitlements，不能让一个 404 把整页打成空白。
      const bRes = await qf.adminBenefits()
      const body = bRes.data || {}

      templates.value = (body.templates as Record<string, string[]>) || {}
      if (body.limits) limits.value = { ...limits.value, ...body.limits }

      // 权限接口单独兜一层：拉不到就整屏按「不限」渲染，并明确提示原因
      let eBody: Record<string, any> = {}
      try {
        const eRes = await qf.adminEntitlements()
        eBody = eRes.data || {}
      } catch (e: any) {
        entitlementsError.value =
          e?.response?.status === 404
            ? '后端还没有「生效权限」接口，请更新服务端二进制后刷新（当前仅能编辑展示文案）'
            : e?.message || '生效权限加载失败'
        ElMessage.warning(entitlementsError.value)
      }

      // 以 entitlements 返回的分组为准：它带 entitlements 字段，其余字段与 benefits 完全一致
      const list = (Array.isArray(eBody.groups) ? eBody.groups : body.groups) || []
      groups.value = list as BenefitGroup[]

      // 商品目录：弹窗编辑和虚拟道具状态要用完整商品行
      try {
        overview.value = (await qf.billingOverview()).data || null
      } catch {
        overview.value = null
      }
      const productMap = new Map(allProducts.value.map((p) => [p.id, p]))
      for (const group of groups.value) {
        for (const detail of group.details || []) {
          const full = productMap.get(detail.id)
          if (full?.data) {
            detail.xpayProductId = full.data.xpayProductId || ''
            detail.tier = Number(full.data.tier || 0)
            detail.tierName = full.data.tierName || ''
          }
        }
      }

      if (eBody.catalog) catalog.value = { ...catalog.value, ...eBody.catalog }
      if (Array.isArray(eBody.resolutions)) {
        resolutions.value = eBody.resolutions
      }

      resetDraft()

      const free = normalizeEnt(eBody.free)
      freeBase.value = cloneEnt(free)
      freeDraft.value = cloneEnt(free)
      if (selectedPlan.value === 'free' ? !entReady.value : !groups.value.some((group) => group.key === selectedPlan.value)) {
        selectPlan(entReady.value ? 'free' : (groups.value[0]?.key || ''))
      }
    } catch (e: any) {
      ElMessage.error(e?.message || '加载套餐权益失败')
    } finally {
      loading.value = false
    }
  }

  async function saveFree() {
    if (!freeDraft.value || saving.value) return
    saving.value = true
    try {
      const next = normalizeEnt(freeDraft.value)
      await qf.adminSaveBenefits([], next)
      freeBase.value = cloneEnt(next)
      ElMessage.success('免费档权限已保存')
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      saving.value = false
    }
  }

  async function save(onlyKey?: string) {
    if (saving.value) return
    const targets = groups.value.filter((g) => (onlyKey ? g.key === onlyKey : anyDirty(g.key)))
    const benefitPayload = targets.map((g) => {
      const pricing = changedPriceIDs(g.key).map((id) => {
        const row = priceDraft[id]
        return {
          id,
          amountFen: money2(row.amountYuan),
          compareAmountFen: money2(row.compareYuan),
          credits: Math.max(0, Math.round(Number(row.credits) || 0)),
          showOnWeb: row.showOnWeb,
          showOnMini: row.showOnMini
        }
      })
      return {
        key: g.key,
        // 文案没改就不传 items：后端跳过文案写入，避免只改价格把权益清空
        ...(benefitDirty(g.key) ? { items: normalize(draft[g.key]) } : {}),
        ...(entDirty(g.key) ? { entitlements: normalizeEnt(entDraft[g.key]) } : {}),
        ...(pricing.length ? { pricing } : {})
      }
    })
    const saveFreeToo = !onlyKey && freeDirty.value

    if (!benefitPayload.length && !saveFreeToo) {
      ElMessage.info('没有需要保存的修改')
      return
    }
    // 长度先在前端拦一次：整批提交时后端只回一句笼统的错，定位不到是哪条
    for (const g of benefitPayload) {
      for (const s of g.items || []) {
        if (s.length > limits.value.maxLength) {
          ElMessage.error(`「${s.slice(0, 12)}」超过 ${limits.value.maxLength} 字`)
          return
        }
      }
      // 价格先在前端拦：后端也会拦，但这里能直接指出是哪个商品
      for (const p of g.pricing || []) {
        const label = detailsOf(g.key).find((d) => d.id === p.id)?.name || p.id
        if (p.amountFen < 1) {
          ElMessage.error(`「${label}」金额必须大于 0`)
          return
        }
        if (p.compareAmountFen > 0 && p.compareAmountFen < p.amountFen) {
          ElMessage.error(`「${label}」划线价不能低于实际金额`)
          return
        }
      }
    }

    saving.value = true
    try {
      const free = saveFreeToo && freeDraft.value ? normalizeEnt(freeDraft.value) : undefined
      await qf.adminSaveBenefits(benefitPayload, free)
      for (const saved of benefitPayload) {
        const group = groups.value.find((item) => item.key === saved.key)
        if (!group) continue
        if (saved.items) {
          group.items = saved.items
          benefitBase[saved.key] = [...saved.items]
        }
        if (saved.entitlements) {
          group.entitlements = saved.entitlements
          entBase[saved.key] = cloneEnt(saved.entitlements)
        }
        for (const price of saved.pricing || []) {
          const row = detailsOf(saved.key).find((item) => item.id === price.id)
          if (row) Object.assign(row, price)
          priceBase[price.id] = { ...priceDraft[price.id] }
        }
      }
      if (free) freeBase.value = cloneEnt(free)
      ElMessage.success(onlyKey ? '该套餐已保存' : '已保存')
    } catch (e: any) {
      ElMessage.error(e?.message || '保存失败')
    } finally {
      saving.value = false
    }
  }

  async function refresh() {
    if (dirtyCount.value) {
      try {
        await ElMessageBox.confirm(
          `有 ${dirtyCount.value} 处修改还没保存，刷新会丢弃这些修改。继续？`,
          '放弃修改并刷新',
          { type: 'warning', confirmButtonText: '刷新', cancelButtonText: '取消' }
        )
      } catch {
        return
      }
    }
    await load()
  }

  async function discard() {
    try {
      await ElMessageBox.confirm(`确认放弃 ${dirtyCount.value} 处未保存修改？`, '放弃修改', {
        type: 'warning',
        confirmButtonText: '放弃',
        cancelButtonText: '取消'
      })
    } catch {
      return
    }
    resetDraft()
    if (freeBase.value) freeDraft.value = cloneEnt(freeBase.value)
  }

  async function deleteProduct(group: BenefitGroup, product: PriceDetail) {
    const last = detailsOf(group.key).length <= 1
    try {
      await ElMessageBox.confirm(
        last
          ? `确定删除商品「${product.name || product.id}」？这是套餐「${group.name}」的最后一个商品，删除后套餐卡片也会消失。已有订单价格不变。`
          : `确定删除商品「${product.name || product.id}」？已有订单价格不变；有未支付订单时后端会拒绝删除。`,
        '删除商品',
        {
          type: 'warning',
          confirmButtonText: '删除',
          cancelButtonText: '取消',
          confirmButtonClass: 'el-button--danger'
        }
      )
    } catch {
      return
    }
    deletingProduct.value = product.id
    try {
      await qf.deleteProduct(product.id)
      ElMessage.success('商品已删除')
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '删除失败')
    } finally {
      deletingProduct.value = ''
    }
  }

  async function deletePlan(group: BenefitGroup) {
    try {
      await ElMessageBox.confirm(
        `确定删除套餐「${group.name}」？删除后商品目录和前台都不再显示该套餐；已有订单价格不变。还有生效中会员或待支付订单时，后端会拒绝删除。`,
        '删除套餐',
        {
          type: 'warning',
          confirmButtonText: '删除',
          cancelButtonText: '取消',
          confirmButtonClass: 'el-button--danger'
        }
      )
    } catch {
      return
    }
    deleting.value = group.key
    try {
      await qf.deletePlan(group.key)
      ElMessage.success('套餐已删除')
      await load()
    } catch (e: any) {
      ElMessage.error(e?.message || '删除失败')
    } finally {
      deleting.value = ''
    }
  }

  onMounted(load)
</script>

<style scoped>
  .pay-section {
    padding: 14px 16px;
    border-top: 1px solid var(--el-border-color-lighter);
  }
  .pay-section:first-of-type { border-top: 0; }
  .pay-section h4 {
    margin: 0 0 10px;
    font-size: 13px;
    font-weight: 600;
  }
  .pay-section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    margin-bottom: 10px;
  }
  .pay-section-head h4 { margin: 0; }
  .pay-section-note {
    margin: 0;
    font-size: 12px;
    color: var(--el-text-color-secondary);
  }
  .pay-product-detail {
    flex: 0 0 100%;
    box-sizing: border-box;
    margin-top: 10px;
    padding: 12px;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: 10px;
    background: var(--el-fill-color-lighter);
  }
  .pay-detail-stats {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(128px, 1fr));
    gap: 8px;
  }
  .pay-detail-stat {
    display: flex;
    flex-direction: column;
    gap: 3px;
    padding: 7px 10px;
    border-radius: 7px;
    background: var(--el-bg-color);
  }
  .pay-detail-stat span {
    font-size: 11px;
    color: var(--el-text-color-secondary);
  }
  .pay-detail-stat strong {
    overflow: hidden;
    font-size: 12px;
    font-weight: 600;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .pay-detail-stat strong.is-missing { color: var(--el-color-warning); }

  .pay-detail-copy {
    margin-top: 10px;
    border-radius: 7px;
    background: var(--el-bg-color);
    overflow: hidden;
  }
  .pay-detail-copy-row {
    display: grid;
    grid-template-columns: 74px minmax(0, 1fr);
    gap: 10px;
    padding: 9px 12px;
    border-bottom: 1px dashed var(--el-border-color-lighter);
    font-size: 12px;
  }
  .pay-detail-copy-row.is-last { border-bottom: 0; }
  .pay-detail-copy-row > span {
    color: var(--el-text-color-secondary);
    line-height: 1.7;
  }
  .pay-detail-copy-row p {
    margin: 0;
    color: var(--el-text-color-regular);
    line-height: 1.7;
    white-space: pre-wrap;
    word-break: break-word;
  }
  .pay-detail-copy-row p.is-empty { color: var(--el-text-color-placeholder); }
  .pay-benefit-list {
    display: flex;
    flex-direction: column;
    gap: 3px;
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .pay-benefit-list li {
    display: flex;
    gap: 6px;
    color: var(--el-text-color-regular);
    line-height: 1.7;
  }
  .pay-benefit-list em {
    flex: none;
    color: var(--el-color-success);
    font-style: normal;
    font-weight: 700;
  }

  .pay-layout {
    display: grid;
    grid-template-columns: minmax(175px, 226px) minmax(0, 1fr);
    gap: 16px;
    align-items: start;
  }

  .pay-nav { border: 1px solid var(--el-border-color-lighter); border-radius: 10px; padding: 8px; background: var(--el-bg-color); }
  .pay-nav h3 { padding: 6px 8px; font-size: 13px; color: var(--el-text-color-secondary); }
  .pay-nav button { display: flex; align-items: center; justify-content: space-between; width: 100%; gap: 6px; border-radius: 5px; text-align: left; padding: 9px 8px; cursor: pointer; }
  .pay-nav button[aria-pressed='true'] { background: var(--el-color-primary-light-9); color: var(--el-color-primary); font-weight: 600; }
  .pay-nav small { flex: none; font-size: 11px; color: var(--el-text-color-secondary); }
  .pay-link { color: var(--el-color-primary); margin-left: 6px; }
  .pay-tabs { padding: 0 14px; }

  .pay-card {
    display: flex;
    flex-direction: column;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: 10px;
    background: var(--el-bg-color);
    overflow: hidden;
    transition:
      border-color 0.2s,
      box-shadow 0.2s;
  }

  .pay-card.is-dirty {
    border-color: var(--el-color-warning);
    box-shadow: 0 0 0 1px var(--el-color-warning-light-5);
  }

  .pay-card-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 10px;
    padding: 12px 14px;
    border-bottom: 1px dashed var(--el-border-color-lighter);
  }

  .pay-card-body {
    padding: 10px 14px;
    flex: 1;
  }

  .pay-items {
    display: flex;
    flex-direction: column;
    gap: 6px;
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .pay-item {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .pay-item-no {
    flex: 0 0 18px;
    font-size: 12px;
    color: var(--el-text-color-placeholder);
    text-align: right;
  }

  /* 价格与积分：每个商品一行，商品名 + 三个数字输入 */
  .pay-price-list {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .pay-price-row {
    padding: 8px 10px;
    border: 1px solid var(--el-border-color-lighter);
    border-radius: 8px;
    background: var(--el-fill-color-blank);
  }

  .pay-price-name {
    display: flex;
    align-items: center;
    gap: 6px;
    margin-bottom: 6px;
    font-size: 12px;
    font-weight: 600;
    color: var(--el-text-color-regular);
  }

  .pay-price-days {
    font-weight: 400;
    color: var(--el-text-color-placeholder);
  }

  .pay-price-fields {
    display: flex;
    flex-wrap: wrap;
    gap: 10px;
  }

  .pay-price-field {
    display: flex;
    flex-direction: column;
    gap: 2px;
    min-width: 108px;
    font-size: 11px;
    color: var(--el-text-color-secondary);
  }
  .pay-price-field.is-readonly strong {
    font-size: 13px;
    font-weight: 600;
    color: var(--el-text-color-primary);
    line-height: 24px;
  }
  .pay-price-hint {
    align-self: flex-end;
    margin-left: auto;
    color: var(--el-text-color-placeholder);
    font-size: 11px;
    line-height: 24px;
  }

  .pay-inline-actions {
    display: flex;
    align-items: center;
    gap: 8px;
    margin-top: 8px;
  }

  .pay-card-foot {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 10px 14px;
    border-top: 1px solid var(--el-border-color-lighter);
    background: var(--el-fill-color-lighter);
  }

  .pay-foot-gap {
    flex: 1;
  }

  @media (max-width: 720px) {
    .pay-layout {
      grid-template-columns: 1fr;
    }
  }
</style>
