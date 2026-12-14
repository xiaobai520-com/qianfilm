<script setup lang="ts">
const props = defineProps<{
  title: string
  className?: string
}>()
</script>

<template>
  <section class="inspector-section" :class="props.className">
    <h3>{{ props.title }}</h3>
    <slot />
  </section>
</template>