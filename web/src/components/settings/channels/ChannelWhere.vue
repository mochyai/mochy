<template>
  <!-- Where a channel sends from: the server, this browser, or a paired computer. -->
  <section class="ms-group" aria-labelledby="cf-where">
    <div class="ms-group-head">
      <h3 id="cf-where" class="ms-group-title">{{ t('settings.channels.whereTitle') }}</h3>
    </div>
    <div class="ms-fields">
      <PillToggle
        class="self-start"
        :aria-label="t('settings.channels.whereTitle')"
        :model-value="draft.executionMode"
        :options="modeOptions"
        @update:model-value="chooseMode($event as ProviderExecutionMode)"
      />
      <p class="ms-hint -mt-2">{{ modeHint }}</p>
    </div>
    <Collapse :open="draft.executionMode === 'machine'">
      <div
        v-if="machineStore.machines.length"
        class="ms-rows pt-2"
        role="radiogroup"
        :aria-label="t('settings.channels.whereMachineAria')"
        @keydown="rovingKey"
      >
        <button
          v-for="machine in machineStore.machines"
          :key="machine.id"
          type="button"
          role="radio"
          class="ms-row ms-row-single"
          :data-machine-id="machine.id"
          :aria-checked="draft.machineId === machine.id"
          :tabindex="machine.id === machineTabStop ? 0 : -1"
          @click="draft.machineId = machine.id"
        >
          <Laptop :size="16" class="shrink-0 text-ink-3" />
          <span class="ms-row-main text-sm">{{ machineName(machine) }}</span>
          <span class="ms-row-sub !mt-0">
            <span class="ms-lamp" :class="lampOf(machine)" />
            <span>{{ stateLabel(machine) }}</span>
          </span>
          <Check
            :size="16"
            class="shrink-0 text-primary transition-opacity"
            :class="draft.machineId === machine.id ? 'opacity-100' : 'opacity-0'"
            aria-hidden="true"
          />
        </button>
      </div>
      <p v-if="machineGone" class="ms-error mx-2 pt-2">
        {{ t('settings.channels.whereMachineRemoved') }}
      </p>
      <p v-else-if="!machineStore.machines.length && machineStore.loaded" class="ms-hint mx-2 pt-2">
        {{ t('settings.channels.whereNoMachine') }}
      </p>
    </Collapse>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { t, type PlainMessageKey } from '@/shared/i18n'
import { Check, Laptop } from '@/shared/icons'
import Collapse from '@/shared/ui/Collapse.vue'
import PillToggle from '@/shared/ui/PillToggle.vue'
import { executionModeLabel, type ProviderExecutionMode } from '@/features/provider'
import {
  modelRequestState,
  modelRequestStateLabel,
  useMachineStore,
  type UserMachine,
} from '@/features/machines'
import { useAuth } from '@/features/auth'
import { isClientExecutorAllowed } from '@/shared/services/clientExecutor'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { rovingKey } from '../ui/roving'
import { useRefreshOnOpen } from '../ui/useRefreshOnOpen'
import {
  machineName,
  preferredMachine,
  type ChannelDraft,
} from '@/features/settings/channels/channelRules'

const draft = defineModel<ChannelDraft>({ required: true })

const machineStore = useMachineStore()
const capabilitiesStore = useCapabilitiesStore()
const { isAuthEnabled } = useAuth()
const clientSendingAvailable = computed(() =>
  isClientExecutorAllowed(
    isAuthEnabled.value,
    capabilitiesStore.loaded ? capabilitiesStore.clientExecutor : undefined
  )
)
useRefreshOnOpen()

// Browser sending is offered where the deployment runs it, a computer once one is
// paired; a channel already on either keeps it showing.
const modeOptions = computed(() => {
  const modes: ProviderExecutionMode[] = ['server']
  if (clientSendingAvailable.value || draft.value.executionMode === 'client') modes.push('client')
  if (machineStore.machines.length || draft.value.executionMode === 'machine') modes.push('machine')
  return modes.map((value) => ({ value, label: executionModeLabel[value] }))
})
const MODE_HINT_KEYS: Record<ProviderExecutionMode, PlainMessageKey> = {
  server: 'settings.channels.whereHintServer',
  client: 'settings.channels.whereHintClient',
  machine: 'settings.channels.whereHintMachine',
}
const modeHint = computed(() =>
  draft.value.executionMode === 'client' && !clientSendingAvailable.value
    ? t('settings.channels.whereHintClientDisabled')
    : t(MODE_HINT_KEYS[draft.value.executionMode])
)
const ready = (m: UserMachine) => modelRequestState(m) === 'ready'
const chooseMode = (mode: ProviderExecutionMode) => {
  draft.value.executionMode = mode
  if (mode === 'machine' && !draft.value.machineId)
    draft.value.machineId = preferredMachine(machineStore.machines)
}
const lampOf = (m: UserMachine) =>
  ready(m) ? 'ms-lamp-ok' : m.online ? 'ms-lamp-warn' : 'ms-lamp-off'
const stateLabel = (m: UserMachine) => modelRequestStateLabel[modelRequestState(m)]
const machineGone = computed(
  () =>
    draft.value.executionMode === 'machine' &&
    !!draft.value.machineId &&
    machineStore.loaded &&
    !machineStore.machines.some((m) => m.id === draft.value.machineId)
)

// One tab stop for the machines: the chosen one, else the first.
const machineTabStop = computed(() =>
  machineStore.machines.some((m) => m.id === draft.value.machineId)
    ? draft.value.machineId
    : machineStore.machines[0]?.id
)
</script>
