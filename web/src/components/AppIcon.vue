<script setup lang="ts">
import { computed } from 'vue'
import { icons } from './icon-paths'
import { t } from '@/i18n'

// 对应原项目 icon(name, extra) 函数
const props = withDefaults(defineProps<{ name: string; extra?: string }>(), { extra: '' })

const path = computed(() => icons[props.name] || icons.film)
const cls = computed(() => (props.extra ? `icon ${props.extra}` : 'icon'))
</script>

<template>
  <svg :class="cls" aria-hidden="true" viewBox="0 0 24 24">
    <path :d="path" />
  </svg>
</template>
