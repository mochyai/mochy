<script setup lang="ts">
import { computed, defineAsyncComponent, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Loader2, MessageSquare, Moon, Play, RefreshCw } from '@/shared/icons'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import { useI18n } from '@/shared/i18n'
import {
  environmentDisplayName,
  isEphemeralSandbox,
  isRunningState,
  type ContainerDetail,
} from '@/features/container-inspector'
import { useContainerTerminalStore } from '@/features/container-terminal'
import { envRootPath } from './envDisplay'

const ContainerTerminalView = defineAsyncComponent(
  () => import('@/components/container-terminal/ContainerTerminalView.vue')
)

const props = defineProps<{
  env: ContainerDetail
  busy?: boolean
}>()

const emit = defineEmits<{
  wake: []
  openConversation: [branchId: string]
}>()

const { t } = useI18n()
const terminalStore = useContainerTerminalStore()
const initError = ref('')
const wellEl = ref<HTMLElement | null>(null)
let ownedContainerId: string | null = null
let connectGen = 0

const releaseOwned = (id: string | null) => {
  if (!id) return
  const tab = terminalStore.tabs.find((item) => item.containerId === id)
  if (tab?.scope === 'env') {
    terminalStore.close(id)
  }
}

const isRunning = computed(() => isRunningState(props.env.state))
const isTemp = computed(() => isEphemeralSandbox(props.env))
const displayName = computed(() => environmentDisplayName(props.env))
const promptPath = computed(() => envRootPath(props.env))
const sourceBranch = computed(() => props.env.source_branch_id || props.env.tree_id || '')

const activeTab = computed(
  () => terminalStore.tabs.find((tab) => tab.containerId === props.env.id) ?? null
)

const lampClass = computed(() => {
  const status = activeTab.value?.status
  if (!status || status === 'connecting') return 'ms-lamp-warn'
  if (status === 'ready') return 'ms-lamp-ok'
  if (status === 'exited') return 'ms-lamp-off'
  return 'ms-lamp-err'
})

const statusMeta = computed(() => {
  const status = activeTab.value?.status
  if (!status || status === 'connecting') return t('env.termStatusConnecting')
  if (status === 'ready') return t('env.termStatusConnected')
  if (status === 'exited') {
    return activeTab.value?.exitCode === null
      ? t('env.termStatusExited')
      : t('env.termStatusExitCode', { code: activeTab.value?.exitCode ?? '' })
  }
  return status === 'disconnected' ? t('env.termStatusDisconnected') : t('env.termStatusError')
})

const ensureConnected = async () => {
  if (!isRunning.value) return
  const targetId = props.env.id
  const gen = ++connectGen
  initError.value = ''
  try {
    await terminalStore.open(props.env, { scope: 'env' })
    if (gen !== connectGen || props.env.id !== targetId) {
      releaseOwned(targetId)
      return
    }
    ownedContainerId = targetId
  } catch (error) {
    if (gen === connectGen) {
      initError.value = localizeApiErrorMessage(error, t('env.termConnectFailed'))
    }
  }
}

const handleReconnect = async () => {
  if (activeTab.value) {
    terminalStore.retry(props.env.id)
    return
  }
  await ensureConnected()
}

const focusTerminalCanvas = () => {
  const textarea = wellEl.value?.querySelector<HTMLElement>('.xterm-helper-textarea')
  textarea?.focus()
}

onMounted(() => {
  void ensureConnected()
})

watch(
  () => [props.env.id, props.env.state] as const,
  ([nextId, state], [prevId]) => {
    if (prevId && prevId !== nextId) {
      connectGen += 1
      releaseOwned(ownedContainerId)
      ownedContainerId = null
    }
    if (isRunningState(state)) {
      void ensureConnected()
    } else {
      connectGen += 1
      releaseOwned(ownedContainerId)
      ownedContainerId = null
    }
  }
)

onBeforeUnmount(() => {
  connectGen += 1
  releaseOwned(ownedContainerId)
  ownedContainerId = null
})
</script>

<template>
  <!-- Sleeping / Stopped calm empty state -->
  <div
    v-if="!isRunning"
    class="flex flex-1 flex-col items-center justify-center gap-3 px-6 py-12 text-center"
  >
    <div class="grid h-11 w-11 place-items-center rounded-xl bg-fill-1 text-ink-2">
      <Moon :size="20" aria-hidden="true" />
    </div>
    <p class="text-sm font-medium text-ink">
      {{ t('env.termSleepingName', { name: displayName }) }}
    </p>
    <p v-if="!isTemp" class="max-w-sm text-xs text-ink-2">{{ t('env.termWakeHint') }}</p>
    <button
      v-if="isTemp && sourceBranch"
      type="button"
      class="ms-btn ms-btn-quiet mt-1"
      @click="emit('openConversation', sourceBranch)"
    >
      <MessageSquare :size="15" aria-hidden="true" />
      <span>{{ t('env.backToConversation') }}</span>
    </button>
    <button
      v-else
      type="button"
      class="ms-btn ms-btn-primary mt-1"
      :disabled="busy"
      @click="emit('wake')"
    >
      <Loader2 v-if="busy" :size="15" class="animate-spin" aria-hidden="true" />
      <Play v-else :size="15" aria-hidden="true" />
      <span>{{ t('env.termWakeAndConnect') }}</span>
    </button>
  </div>

  <!-- Running: concentric 12px borderless --terminal well inside .detail-plate -->
  <div v-else class="terminal-wrap flex min-h-0 flex-1 flex-col">
    <div ref="wellEl" class="terminal-shell flex min-h-0 flex-1 flex-col overflow-hidden">
      <!-- 38px top bar with inset tapered hairline -->
      <div class="terminal-bar flex shrink-0 items-center justify-between gap-3">
        <div class="terminal-bar-left flex min-w-0 items-center gap-2 font-mono text-xs">
          <span class="ms-lamp" :class="lampClass" aria-hidden="true" />
          <span class="terminal-shell-name shrink-0">shell</span>
          <span class="terminal-shell-path truncate">{{ promptPath }}</span>
        </div>
        <div class="flex shrink-0 items-center gap-1">
          <button
            type="button"
            class="term-icon-btn grid place-items-center rounded-md"
            :title="t('env.termReconnectTitle')"
            :aria-label="t('env.termReconnectAria')"
            @click="handleReconnect"
          >
            <RefreshCw :size="14" aria-hidden="true" />
          </button>
        </div>
      </div>

      <!-- Error notice -->
      <div
        v-if="initError || activeTab?.error"
        class="terminal-error-banner shrink-0 px-4 py-2 text-xs"
        role="alert"
      >
        {{ initError || activeTab?.error }}
      </div>

      <!-- Real xterm.js canvas -->
      <div class="relative min-h-0 flex-1">
        <ContainerTerminalView
          v-if="activeTab"
          :key="`${activeTab.containerId}:${activeTab.generation}`"
          :container-id="activeTab.containerId"
          class="absolute inset-0"
        />
        <div
          v-else
          class="flex h-full items-center justify-center gap-2 text-xs text-ink-3"
          role="status"
        >
          <Loader2 :size="15" class="animate-spin" aria-hidden="true" />
          <span>{{ t('env.termConnecting') }}</span>
        </div>
      </div>

      <!-- 40px bottom bar with inset tapered hairline -->
      <div
        class="terminal-prompt-bar flex shrink-0 items-center justify-between gap-3"
        @click="focusTerminalCanvas"
      >
        <div class="flex min-w-0 items-center gap-2 font-mono text-code">
          <span class="term-prompt-chevron shrink-0" aria-hidden="true">❯</span>
          <span class="term-prompt-hint truncate text-xs">{{ t('env.termClickPrompt') }}</span>
        </div>
        <span class="term-prompt-meta shrink-0 font-mono text-meta">{{ statusMeta }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.terminal-wrap {
  padding: 2px 24px 20px;
}

@media (max-width: 767.98px) {
  .terminal-wrap {
    padding: 4px 12px max(12px, env(safe-area-inset-bottom));
  }
}

.terminal-shell {
  border-radius: var(--radius-lg);
  background: var(--terminal);
  border: none;
  box-shadow: inset 0 1px 2px rgba(0, 0, 0, 0.28);
}

.terminal-bar {
  position: relative;
  height: 38px;
  padding: 0 12px 0 16px;
}

.terminal-bar::after {
  content: '';
  position: absolute;
  left: 16px;
  right: 16px;
  bottom: 0;
  height: 1px;
  background: linear-gradient(
    90deg,
    transparent 0%,
    rgba(255, 255, 255, 0.08) 10%,
    rgba(255, 255, 255, 0.08) 90%,
    transparent 100%
  );
  pointer-events: none;
}

.terminal-shell-name {
  color: rgba(255, 255, 255, 0.44);
}

.terminal-shell-path {
  color: rgba(255, 255, 255, 0.84);
}

.terminal-error-banner {
  background: color-mix(in oklch, var(--danger) 24%, var(--terminal));
  color: color-mix(in oklch, var(--danger) 28%, white);
}

.term-icon-btn {
  width: 28px;
  height: 28px;
  color: rgba(255, 255, 255, 0.56);
  transition:
    background-color 140ms,
    color 140ms;
}

@media (pointer: coarse) {
  .term-icon-btn {
    width: 44px;
    height: 36px;
  }
}

.term-icon-btn:hover {
  background: rgba(255, 255, 255, 0.08);
  color: rgba(255, 255, 255, 0.94);
}

.terminal-prompt-bar {
  position: relative;
  height: 40px;
  padding: 0 16px;
  background: rgba(255, 255, 255, 0.015);
  cursor: text;
}

.terminal-prompt-bar::before {
  content: '';
  position: absolute;
  left: 16px;
  right: 16px;
  top: 0;
  height: 1px;
  background: linear-gradient(
    90deg,
    transparent 0%,
    rgba(255, 255, 255, 0.08) 10%,
    rgba(255, 255, 255, 0.08) 90%,
    transparent 100%
  );
  pointer-events: none;
}

.term-prompt-chevron {
  color: var(--accent-color);
  user-select: none;
}

.term-prompt-hint {
  color: rgba(255, 255, 255, 0.34);
  user-select: none;
}

.term-prompt-meta {
  color: rgba(255, 255, 255, 0.36);
  user-select: none;
}
</style>
