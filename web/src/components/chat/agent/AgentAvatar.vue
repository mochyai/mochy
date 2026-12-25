<script setup lang="ts">
import { computed } from 'vue'
import BrandMark from '@/shared/ui/BrandMark.vue'
import { getModelIcon } from '@/shared/utils/modelIcons'
import AgentSymbol from '../AgentSymbol.vue'
import type { AgentState } from '../agentState'
const props = withDefaults(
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
const icon = computed(() => (props.modelId ? getModelIcon(props.modelId) : null))
// A model-less Agent is drawn as its symbol; a model is its logo, or else its initial letter.
const isAgentSymbol = computed(() => props.mark && !props.modelId)
// The first letter or digit of the last path segment; an empty name leaves a blank circle.
const initial = computed(() => {
  const segment = props.modelId?.split('/').pop() ?? ''
  return (/[\p{L}\p{N}]/u.exec(segment)?.[0] ?? '').toUpperCase()
})
// The 32px list avatar gets a larger mark so the symbol's motion stays legible; a fill avatar
// takes the smallest. Standalone 20px sender/composer avatars keep the corner mark so Agents
// remain distinguishable from bare models.
const markSize = computed(() => ({ xs: 7, sm: 8, md: 10, title: 11, lg: 12, fill: 7 })[props.size])
// The bare symbol matches the ink footprint of the empty-chat bubble fallback: 17px on the
// 32px list avatar and on the 28px title avatar.
const symbolSize = computed(
  () => ({ xs: 13, sm: 15, md: 18, title: 17, lg: 17, fill: 13 })[props.size]
)
</script>

<template>
  <span
    data-agent-icon-root="true"
    class="agent-avatar"
    :class="[`agent-avatar-${size}`, { 'agent-avatar-bare': isAgentSymbol }]"
  >
    <BrandMark v-if="icon" :art="icon" context="avatar" />
    <AgentSymbol
      v-else-if="isAgentSymbol"
      :size="symbolSize"
      :state="state"
      class="text-accent-ink"
    />
    <span v-else class="agent-initial" aria-hidden="true"
      ><span>{{ initial }}</span></span
    >
    <span v-if="mark && !isAgentSymbol" class="agent-mark"
      ><AgentSymbol :size="markSize" :state="state"
    /></span>
  </span>
</template>

<style scoped>
.agent-avatar {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}
.agent-avatar:not(.agent-avatar-fill) {
  border-radius: 50%;
  background: var(--fill-1);
}
.agent-avatar-lg {
  width: 32px;
  height: 32px;
}
.agent-avatar-md {
  width: 24px;
  height: 24px;
}
.agent-avatar-title {
  width: 28px;
  height: 28px;
}
/* The title's model-less Agent shares the empty-chat fallback's tint. */
.agent-avatar-title.agent-avatar-bare {
  background: var(--accent-fill-1);
}
.agent-avatar-sm {
  width: 20px;
  height: 20px;
}
/* A model logo inline with a row's subtitle. */
.agent-avatar-xs {
  width: 18px;
  height: 18px;
}
/* An unrecognized model's initial on a neutral circle, at about half the circle's height. */
.agent-initial {
  display: grid;
  place-items: center;
  width: 100%;
  height: 100%;
  border-radius: 50%;
  background: var(--fill-2);
  color: var(--ink-2);
  font-weight: 600;
  line-height: 1;
  container-type: size;
}
.agent-initial > span {
  font-size: 50cqh;
}
.agent-mark {
  position: absolute;
  right: -3px;
  bottom: -2px;
  display: grid;
  place-items: center;
  width: 13px;
  height: 13px;
  border-radius: 50%;
  background: var(--plate-solid);
  color: var(--accent-ink);
}
.agent-avatar-sm .agent-mark {
  width: 11px;
  height: 11px;
}
.agent-avatar-xs .agent-mark {
  width: 10px;
  height: 10px;
}
.agent-avatar-title .agent-mark {
  width: 14px;
  height: 14px;
}
.agent-avatar-lg .agent-mark {
  right: -3px;
  bottom: -3px;
  width: 15px;
  height: 15px;
}
</style>
