<script setup lang="ts">
/**
 * 全局弹窗容器，对应原 index.html 的 <dialog id="dialog"> + app.js openDialog()。
 * 结构 1:1：<div class="dialog-head"><h2>标题</h2>语言选择+关闭按钮</div><div class="dialog-body">内容</div>
 * 样式来自原 style.css / tago.css 的通用 dialog 规则，这里不写视觉样式。
 */
import { nextTick, ref, watch, type FunctionalComponent } from 'vue'
import { dialogState, closeDialog } from '@/composables/dialog'
import LanguagePicker from '@/components/LanguagePicker.vue'
import AppIcon from '@/components/AppIcon.vue'
import ToastHost from '@/components/ToastHost.vue'
import { t } from '@/i18n'

const el = ref<HTMLDialogElement | null>(null)

/**
 * 弹窗正文的渲染壳。
 *
 * 原来写的是 <component :is="dialogState.body" />，而 :is 收的是「组件」；
 * 把 VNode 塞进去，Vue 只会把它当普通对象渲染出 DOM 结构，onClick / onSubmit
 * 之类的监听器全部丢失 —— 症状就是弹窗能弹出来，但里面的按钮怎么点都没反应。
 * 用函数式组件把 VNode 原样交回渲染器，才会走正常的 patch 流程。
 */
const DialogBody: FunctionalComponent = () => dialogState.body

watch(
  () => dialogState.open,
  async (open) => {
    await nextTick()
    const d = el.value
    if (!d) return
    if (open && !d.open) d.showModal()
    else if (!open && d.open) d.close()
  },
)
</script>

<template>
  <!-- ESC / 浏览器关闭都会走 close 事件：必须经由 closeDialog 结算 Promise，
       否则 confirmDialog() 的 await 会悬挂 -->
  <dialog id="dialog" ref="el" @close="closeDialog">
    <div class="dialog-head">
      <h2 style="font-size: 18px">{{ dialogState.title }}</h2>
      <LanguagePicker />
      <button class="icon-btn" type="button" :aria-label="t('关闭')" @click="closeDialog">
        <AppIcon name="close" />
      </button>
    </div>
    <div class="dialog-body">
      <!-- key 必须绑 dialogState.key：换内容时强制重建子组件实例。
           否则「关闭 A → 打开 B」会复用 A 的组件实例，setup() 不重跑，
           弹窗里还是 A 的数据（用户报的「B 里显示 A 的信息」）。 -->
      <DialogBody v-if="dialogState.body" :key="dialogState.key" />
    </div>
    <ToastHost v-if="dialogState.open" within-dialog />
  </dialog>
</template>
