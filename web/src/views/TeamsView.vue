<script setup lang="ts">
/**
 * 团队协作，1:1 对应原 teams-ui.js createTeamTools。
 * 列表态：团队卡片网格 + 空态引导；详情态（/teams/:id）：指标、成员与月度额度、
 * 团队项目、积分明细、最近任务、邀请授权、我的发票申请。
 * 弹窗：加入 / 邀请成员 / 修改名称 / 成员权限 / 移出团队 / 申请发票 / 处理发票。
 */
import { computed, h, onMounted, ref, watch, type VNode } from 'vue'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { billingApi } from '@/api/billing'
import { useAuthStore } from '@/stores/auth'
import { activeWorkspace, selectWorkspace } from '@/stores/workspace'
import { toast } from '@/composables/toast'
import { openDialog, closeDialog } from '@/composables/dialog'
import { t, formatMoney, formatDate } from '@/i18n'
import AppIcon from '@/components/AppIcon.vue'
import LanguagePicker from '@/components/LanguagePicker.vue'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()

const roleNames: Record<string, string> = {
  owner: '所有者',
  manager: '管理员',
  editor: '编辑者',
  viewer: '只读成员',
}
const statuses: Record<string, string> = {
  requested: '待开票',
  issued: '已开票',
  rejected: '已驳回',
  refund_review: '退款待红冲',
  red_issued: '已红冲',
}

interface TeamRow {
  id: string
  name: string
  role: string
  owner_id?: string
  active?: boolean
  seats?: number
  tier?: number
  endsAt?: string
}
interface InvoiceRow {
  id: string
  order_id: string
  created_at: string
  status: string
  data: { title?: string; taxId?: string; email?: string; amountFen?: number; note?: string }
}
interface MemberRow {
  userId: string
  name: string
  username: string
  role: string
  budget: number
  spent: number
  held: number
}

const teams = ref<TeamRow[]>([])
const invoices = ref<InvoiceRow[]>([])
const detail = ref<any>(null)

async function load() {
  if (!auth.user) return
  const { data } = await billingApi.teams()
  teams.value = ((data as any).teams || []) as TeamRow[]
  invoices.value = ((data as any).invoices || []) as InvoiceRow[]
  const id = route.params.id as string
  if (id) {
    const { data: d } = await billingApi.teamsDetails(id)
    detail.value = d
  } else {
    detail.value = null
  }
}

onMounted(load)
watch(() => route.params.id, load)
watch(() => auth.user, load)

const manage = computed(() => !!detail.value && ['owner', 'manager'].includes(detail.value.role))
const nameOf = (key: string) => t((roleNames[key] && roleNames[key]) || (statuses[key] && statuses[key]) || key)

function pickerTeams() {
  return teams.value
}

/** 进入工作区（原版 act('enter'|'project')） */
function enter(id: string) {
  selectWorkspace(id)
  router.push('/home')
}

function openProject(id: string) {
  selectWorkspace(detail.value.id)
  router.push('/project/' + id)
}

/* ---------------- 弹窗（对应原版 openDialog + form） ---------------- */

const noteField = (label: string, name: string, maxlength = 2000, required = true) =>
  h('label', null, [t(label), h('textarea', { name, required, maxlength })])

function formDialog(title: string, action: string, body: VNode[], id = '', onSaved?: (result: any) => void) {
  openDialog(
    title,
    h('form', { class: 'form-stack', onSubmit: (e: Event) => onSubmit(e, action, id, onSaved) }, [
      ...body,
      h('button', { class: 'btn primary', type: 'submit' }, t('保存')),
    ]),
  )
}

async function onSubmit(e: Event, action: string, id: string, onSaved?: (result: any) => void) {
  e.preventDefault()
  const form = e.target as HTMLFormElement
  const values = Object.fromEntries(new FormData(form) as unknown as Array<[string, string]>)
  try {
    let result: any
    if (action === 'invoice-review') {
      result = (await billingApi.adminPromotionAction('invoices/' + id, values)).data
    } else if (action === 'invoice') {
      result = (await billingApi.teamsInvoice({ ...values, orderId: id })).data
    } else if (action === 'join') {
      result = (await billingApi.teamsJoin(String(values.token || ''))).data
    } else if (action === 'member' || action === 'remove') {
      result = (
        await billingApi.teamsMember(detail.value.id, {
          ...values,
          budget: Number(values.budget),
          userId: id,
          remove: action === 'remove',
        })
      ).data
    } else if (action === 'rename') {
      result = (await billingApi.teamsAction(id, 'rename', values)).data
    } else if (action === 'revoke') {
      result = (await billingApi.teamsAction(detail.value.id, 'revoke-invite', { id })).data
    } else {
      result = (await billingApi.teamsAction(id, action, values)).data
    }
    closeDialog()
    await load()
    if (onSaved) onSaved(result)
    else toast(t('已保存'))
  } catch (error) {
    toast((error as Error).message, true)
  }
}

const roleSelect = (role: string) =>
  h(
    'select',
    { name: 'role' },
    ['manager', 'editor', 'viewer'].map((v) => h('option', { value: v, selected: v === role }, t(roleNames[v]))),
  )

function act(name: string, id = '') {
  if (name === 'join') {
    formDialog(t('加入团队'), 'join', [
      h('label', null, [t('邀请授权码'), h('input', { name: 'token', required: true, maxlength: 100 })]),
    ])
    return
  }
  if (name === 'invite') {
    formDialog(
      t('邀请成员'),
      'invite',
      [
        h('p', null, t('授权码七天内有效，只能使用一次。请自行交给指定成员。')),
        h('label', null, [t('角色'), roleSelect('editor')]),
      ],
      id,
      (result) => {
        // 原版：邀请成功后弹授权码展示
        openDialog(
          t('成员邀请授权码'),
          h('div', { class: 'form-stack' }, [
            h('p', null, t('复制给指定成员，在团队空间选择使用邀请码加入。')),
            h('textarea', { readonly: true, 'aria-label': t('邀请授权码') }, result.token),
            h('p', null, formatDate(result.expires)),
          ]),
        )
      },
    )
    return
  }
  if (name === 'rename') {
    formDialog(t('修改团队名称'), 'rename', [
      h('label', null, [
        t('名称'),
        h('input', { name: 'name', value: detail.value.name, maxlength: 80, required: true }),
      ]),
    ])
    return
  }
  if (name === 'member') {
    const m = (detail.value.members as MemberRow[]).find((x) => x.userId === id)!
    formDialog(t('成员权限与额度'), 'member', [
      h('label', null, [t('角色'), roleSelect(m.role)]),
      h('label', null, [
        t('月度积分额度（0 为不限）'),
        h('input', { type: 'number', name: 'budget', value: m.budget, min: 0, step: 1, max: 10000000, required: true }),
      ]),
    ])
    return
  }
  if (name === 'remove') {
    formDialog(t('移出团队'), 'remove', [
      h('p', null, t('移除后该成员失去团队项目和素材访问权限，团队内容保留。')),
    ])
    return
  }
  if (name === 'revoke') {
    onSubmit(
      { preventDefault() {} } as Event,
      'revoke',
      id,
    )
    return
  }
  if (name === 'invoice') return invoiceForm(id)
  if (name === 'invoice-review') {
    formDialog(t('处理发票'), 'invoice-review', [
      h(
        'label',
        null,
        [
          t('状态'),
          h(
            'select',
            { name: 'status' },
            ['issued', 'rejected', 'red_issued'].map((v) => h('option', { value: v }, t(statuses[v]))),
          ),
        ],
      ),
      noteField('处理说明与发票号码', 'note'),
    ], id)
  }
}

function invoiceForm(orderId: string) {
  formDialog(t('申请发票'), 'invoice', [
    h('label', null, [t('发票抬头'), h('input', { name: 'title', required: true, maxlength: 120 })]),
    h('label', null, [t('纳税人识别号（企业必填）'), h('input', { name: 'taxId', maxlength: 80 })]),
    h('label', null, [t('接收邮箱'), h('input', { name: 'email', required: true, type: 'email', maxlength: 160 })]),
  ], orderId)
}

function invoiceStatusOf(i: InvoiceRow) {
  return t(statuses[i.status] || i.status)
}

const inviteUsable = (i: any) => !i.used_by && Date.parse(i.expires_at) > Date.now()
</script>

<template>
  <main class="page teams-page">
    <div class="page-header">
      <div>
        <span class="membership-eyebrow">QIANFILM WORKSPACES</span>
        <h1>{{ detail ? detail.name : t('团队空间') }}</h1>
        <p>{{ t('成员、项目、资产和账务集中管理') }}</p>
      </div>
      <div class="actions">
        <RouterLink class="btn" to="/billing">{{ t('购买团队套餐') }}</RouterLink>
        <button class="btn small" type="button" @click="act('join')">{{ t('使用邀请码加入') }}</button>
      </div>
    </div>

    <!-- 团队列表 -->
    <div v-if="!detail" class="settings-grid">
      <article v-for="team in teams" :key="team.id" class="settings-card">
        <h2>{{ team.name }}</h2>
        <p>{{ t(roleNames[team.role] || team.role) }} · {{ team.seats }} {{ t('席位') }}</p>
        <p>{{ team.active ? formatDate(team.endsAt || t('')) : t('团队会员已到期') }}</p>
        <div class="actions">
          <button class="btn small" type="button" @click="enter(team.id)">{{ t('进入工作区') }}</button>
          <RouterLink class="btn" :to="'/teams/' + team.id">{{ t('团队管理') }}</RouterLink>
        </div>
      </article>
      <section v-if="!teams.length" class="settings-card">
        <h2>{{ t('组建你的创作团队') }}</h2>
        <p>{{ t('购买团队套餐后自动建立独立工作区；已有团队可使用授权码加入。') }}</p>
      </section>
    </div>

    <!-- 团队详情 -->
    <template v-else>
      <div class="actions">
        <button class="btn small" type="button" @click="enter(detail.id)">{{ t('进入工作区') }}</button>
        <RouterLink class="btn" to="/teams">{{ t('全部团队') }}</RouterLink>
        <template v-if="manage">
          <button class="btn small" type="button" @click="act('invite', detail.id)">{{ t('邀请成员') }}</button>
          <button class="btn small" type="button" @click="act('rename', detail.id)">{{ t('修改名称') }}</button>
        </template>
      </div>
      <div class="promo-metrics">
        <article>
          <span>{{ t('席位') }}</span>
          <strong>{{ detail.members.length }} / {{ detail.seats }}</strong>
        </article>
        <article>
          <span>{{ t('共享积分') }}</span>
          <strong>{{ detail.wallet.available }}</strong>
        </article>
        <article>
          <span>{{ t('本月消耗') }}</span>
          <strong>{{ detail.usage.spent }}</strong>
        </article>
        <!-- v42 起生成任务改为「入队即扣费、失败全退」，不再预留额度。
             老任务留下的 held 仍会显示，全为 0 时整张卡不出现。 -->
        <article v-if="detail.usage.held">
          <span>{{ t('进行中扣费') }}</span>
          <strong>{{ detail.usage.held }}</strong>
        </article>
        <article>
          <span>{{ t('项目数') }}</span>
          <strong>{{ detail.projects.length }}</strong>
        </article>
      </div>
      <p>
        {{ t(detail.active ? t('团队有效期至') : t('团队会员已到期')) }}
        {{ detail.endsAt ? formatDate(detail.endsAt) : '' }}
      </p>

      <h2>{{ t('成员与月度额度') }}</h2>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{{ t('成员') }}</th>
              <th>{{ t('角色') }}</th>
              <th>{{ t('月度额度') }}</th>
              <th>{{ t('已用 / 进行中') }}</th>
              <th>{{ t('操作') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!detail.members.length">
              <td colspan="5">{{ t('暂无记录') }}</td>
            </tr>
            <tr v-for="m in detail.members" :key="m.userId">
              <td>{{ m.name }}<small>{{ m.username }}</small></td>
              <td>{{ t(roleNames[m.role] || m.role) }}</td>
              <td>{{ m.budget || t('不限') }}</td>
              <td>{{ m.spent }} / {{ m.held }}</td>
              <td>
                <div v-if="manage && m.role !== 'owner'" class="actions">
                  <button class="btn small" type="button" @click="act('member', m.userId)">
                    {{ t('编辑权限') }}
                  </button>
                  <button class="btn small" type="button" @click="act('remove', m.userId)">
                    {{ t('移出团队') }}
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <h2>{{ t('团队项目') }}</h2>
      <div class="settings-grid">
        <article v-for="p in detail.projects" :key="p.id" class="settings-card">
          <h3>{{ p.title }}</h3>
          <button class="btn small" type="button" @click="openProject(p.id)">{{ t('打开项目') }}</button>
        </article>
        <span v-if="!detail.projects.length">{{ t('暂无项目') }}</span>
      </div>

      <h2>{{ t('团队积分明细') }}</h2>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{{ t('时间') }}</th>
              <th>{{ t('说明') }}</th>
              <th>{{ t('积分变化') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!detail.ledger.length">
              <td colspan="3">{{ t('暂无记录') }}</td>
            </tr>
            <tr v-for="(l, i) in detail.ledger" :key="i">
              <td>{{ formatDate(l.created_at) }}</td>
              <td>{{ l.note }}</td>
              <td>{{ l.credit_delta }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <h2>{{ t('最近任务') }}</h2>
      <div class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>{{ t('任务') }}</th>
              <th>{{ t('状态') }}</th>
              <th>{{ t('时间') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="!detail.jobs.length">
              <td colspan="3">{{ t('暂无记录') }}</td>
            </tr>
            <tr v-for="j in detail.jobs" :key="j.id">
              <td>{{ j.kind }}</td>
              <td>{{ j.status }}</td>
              <td>{{ formatDate(j.updated_at) }}</td>
            </tr>
          </tbody>
        </table>
      </div>

      <template v-if="manage">
        <h2>{{ t('邀请授权') }}</h2>
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th>{{ t('角色') }}</th>
                <th>{{ t('到期时间') }}</th>
                <th>{{ t('状态') }}</th>
                <th>{{ t('操作') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-if="!detail.invitations.length">
                <td colspan="4">{{ t('暂无记录') }}</td>
              </tr>
              <tr v-for="i in detail.invitations" :key="i.id">
                <td>{{ t(roleNames[i.role] || i.role) }}</td>
                <td>{{ formatDate(i.expires_at) }}</td>
                <td>{{ t(i.used_by ? t('已使用') : Date.parse(i.expires_at) > Date.now() ? t('可使用') : t('已失效')) }}</td>
                <td>
                  <button v-if="inviteUsable(i)" class="btn small" type="button" @click="act('revoke', i.id)">
                    {{ t('撤销邀请') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </template>

    <h2>{{ t('我的发票申请') }}</h2>
    <p>{{ t('在积分与订单页，对已支付订单申请发票。管理员开具后登记发票信息并发送至接收邮箱。') }}</p>
    <div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>{{ t('订单') }}</th>
            <th>{{ t('发票抬头') }}</th>
            <th>{{ t('金额') }}</th>
            <th>{{ t('状态') }}</th>
            <th>{{ t('处理说明') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!invoices.length">
            <td colspan="5">{{ t('暂无记录') }}</td>
          </tr>
          <tr v-for="i in invoices" :key="i.id">
            <td>{{ i.order_id }}<small>{{ formatDate(i.created_at) }}</small></td>
            <td>
              {{ i.data.title }}
              <small>{{ i.data.taxId || '' }}</small>
              <small>{{ i.data.email }}</small>
            </td>
            <td>{{ formatMoney(i.data.amountFen || 0) }}</td>
            <td>{{ invoiceStatusOf(i) }}</td>
            <td>{{ i.data.note || '' }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </main>
</template>

<style scoped>
.teams-page td small {
  display: block;
}
.teams-page .actions {
  flex-wrap: wrap;
}
</style>
