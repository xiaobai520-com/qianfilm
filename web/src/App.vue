<script setup lang="ts">
import { RouterView } from 'vue-router'
import ToastHost from '@/components/ToastHost.vue'
import DialogHost from '@/components/DialogHost.vue'
import ImageViewer from '@/components/ImageViewer.vue'
import BillingDialog from '@/components/BillingDialog.vue'
import PricingDialog from '@/components/PricingDialog.vue'
</script>

<template>
  <!-- 每个页面自己承担外壳（.tago-shell 或 .guest-entry），与原项目一致 -->
  <RouterView />
  <ToastHost />
  <DialogHost />
  <BillingDialog />
  <PricingDialog />
  <!-- 全屏图片查看器：挂在最外层，才能叠在业务弹窗之上（详情弹窗里点主图就是这种场景）。
       对应原项目 image-viewer.js 的 createImageViewer()。 -->
  <ImageViewer />
</template>
