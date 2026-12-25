<script setup lang="ts">
import SharedAgentAvatar from '@/shared/ui/AgentAvatar.vue'
import type { AgentState } from '@/shared/ui/agentState'

withDefaults(
  defineProps<{
    modelId?: string
    /** fill: the caller sizes and shapes the box; a model logo takes its corner radius. */
    size?: 'xs' | 'sm' | 'md' | 'title' | 'lg' | 'fill'
    state?: AgentState
    /** The Agent corner mark. A bare model is the same circle without it. */
    mark?: boolean
  }>(),
  { size: 'md', state: 'rest', mark: true }
)
</script>

<template>
  <SharedAgentAvatar :model-id="modelId" :size="size" :state="state" :mark="mark" />
</template>
