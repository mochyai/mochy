<script setup lang="ts">
import { computed, watch } from 'vue'
import { t } from '@/shared/i18n'
import { Laptop, Lock, PanelRight } from '@/shared/icons'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { useConversationMount } from './conversationMount'

// The header's way into the session panel. Calm and neutral by default; shows
// mounted computer status or running count, and a subtle accent lock state only
// when environment lock is enabled.
const props = withDefaults(
  defineProps<{
    active?: boolean
    conversationId?: string | null
    draftKey?: string | null
    open: boolean
    running: number
    envLocked?: boolean
    isolated?: boolean
  }>(),
  { active: true }
)

const machines = useMachineStore()
// Mobile keeps the chat mounted behind other pages. Only the active header needs its mount.
watch(
  [() => props.active, () => props.conversationId],
  ([active, id]) => {
    if (active) machines.showMount(id)
  },
  { immediate: true }
)
const conversationMount = useConversationMount(
  () => props.conversationId,
  () => Boolean(props.envLocked ?? props.isolated),
  () => props.draftKey
)
const isLocked = conversationMount.envLocked
// Even a sole computer requires an explicit mount when the sandbox is unavailable to the owner.
const mounted = computed(() =>
  machines.choosesMount || machines.sandboxLocked ? conversationMount.mounted.value : undefined
)
const focusName = conversationMount.focusLabel
const label = computed(() =>
  [
    t('session.panel.capsuleTitle'),
    isLocked.value ? t('session.panel.lockedEnvFocus', { name: focusName.value }) : undefined,
    !isLocked.value &&
      mounted.value &&
      (mounted.value.online
        ? t('session.panel.mountedMachine', { name: mounted.value.name })
        : t('session.panel.mountedMachineOffline', { name: mounted.value.name })),
    props.running && t('session.panel.runningCount', { count: props.running }),
  ]
    .filter(Boolean)
    .join(t('common.commaSep'))
)
</script>

<template>
  <button
    type="button"
    data-session-capsule
    :data-state="isLocked ? 'locked' : undefined"
    class="workspace-island header-island-btn session-capsule"
    :class="{ 'header-island-btn-icon': !isLocked && !mounted && !running }"
    :aria-expanded="open"
    :aria-label="label"
    :title="label"
  >
    <template v-if="isLocked">
      <Lock :size="15" aria-hidden="true" />
      <span class="capsule-locked-text">{{ focusName }}</span>
    </template>
    <template v-else-if="mounted">
      <Laptop :size="16" aria-hidden="true" />
      <span
        class="ms-lamp"
        :class="mounted.online ? 'ms-lamp-ok' : 'ms-lamp-off'"
        aria-hidden="true"
      />
    </template>
    <span v-if="(isLocked || mounted) && running" class="divider" aria-hidden="true" />
    <span v-if="running" class="running" aria-hidden="true"
      ><span class="ms-lamp ms-lamp-run" />{{ running }}</span
    >
    <PanelRight v-if="!isLocked && !mounted && !running" :size="18" aria-hidden="true" />
  </button>
</template>

<style scoped>
.session-capsule {
  gap: 6px;
  font-variant-numeric: tabular-nums;
}
.divider {
  width: 1px;
  height: 14px;
  background: var(--line);
}
.running {
  display: flex;
  align-items: center;
  gap: 5px;
}
.session-capsule[data-state='locked'] {
  color: var(--accent-ink);
  --island-bg: var(--island-active);
  --island-solid-bg: var(--island-active-solid);
}
.capsule-locked-text {
  white-space: nowrap;
}
</style>
