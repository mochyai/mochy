<script setup lang="ts">
import AgentAvatar from '@/shared/ui/AgentAvatar.vue'
import type { AgentState } from './agentState'
withDefaults(
  defineProps<{
    modelId?: string
    size?: 'xs' | 'sm' | 'md' | 'title' | 'lg'
    state?: AgentState
    mark?: boolean
  }>(),
  { size: 'sm', state: 'rest', mark: true }
)
</script>
<template>
  <AgentAvatar :model-id="modelId" :size="size" :state="state" :mark="mark" />
</template>
