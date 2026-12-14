<script setup lang="ts">
import { Box, Camera, User, Users } from 'lucide-vue-next'

type IconKind = 'character' | 'crowd' | 'geometry' | 'model' | 'camera'
const props = defineProps<{ icon: IconKind }>()
</script>

<template>
  <span class="object-row-kind-icon" :data-testid="`object-row-icon-${props.icon}`">
    <Camera v-if="props.icon === 'camera'" aria-hidden="true" :size="16" :stroke-width="1.8" />
    <Users v-else-if="props.icon === 'crowd'" aria-hidden="true" :size="16" :stroke-width="1.8" />
    <Box v-else-if="props.icon === 'geometry' || props.icon === 'model'" aria-hidden="true" :size="16" :stroke-width="1.8" />
    <User v-else aria-hidden="true" :size="16" :stroke-width="1.8" />
  </span>
</template>