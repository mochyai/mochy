<script setup lang="ts">
import { computed, defineAsyncComponent } from 'vue'
import { Loader2, RefreshCw, TerminalSquare, X } from '@/shared/icons'
import { useI18n } from '@/shared/i18n'
import { useContainerTerminalStore } from '@/features/container-terminal'
import type { TerminalStatus } from '@/features/container-terminal'

const ContainerTerminalView = defineAsyncComponent(() => import('./ContainerTerminalView.vue'))

defineProps<{ closing?: boolean; hosted?: boolean }>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const store = useContainerTerminalStore()

const statusLabel = computed(() => {
  const tab = store.activeTab
  if (!tab) return ''
  if (tab.status === 'ready') return t('env.termStateConnected')
  if (tab.status === 'connecting') return t('env.termStateConnecting')
  if (tab.status === 'exited') {
    return tab.exitCode === null
      ? t('env.termStateExited')
      : t('env.termStateExitedCode', { code: tab.exitCode })
  }
  return tab.status === 'disconnected' ? t('env.termStateDisconnected') : t('env.termStateError')
})

const panelTitle = computed(() =>
  store.chatTabs.length > 1
    ? t('env.termPaneTitle')
    : store.activeTab?.label || t('env.termPaneTitle')
)

const statusLamp = (status: TerminalStatus) => {
  if (status === 'ready') return 'ms-lamp-ok'
  if (status === 'exited') return 'ms-lamp-off'
  if (status === 'disconnected') return 'ms-lamp-warn'
  return 'ms-lamp-err'
}

// Closing the last tab asks the layout to close the pane, which keeps the tab on
// screen until the pane has slid out.
const closeTab = (containerId: string) => {
  if (store.chatTabs.length === 1 && store.chatTabs[0]?.containerId === containerId) emit('close')
  else store.close(containerId)
}
</script>

<template>
  <aside
    class="container-terminal-pane flex h-full min-h-0 flex-col overflow-hidden text-ink"
    :class="[
      hosted
        ? 'container-terminal-pane--hosted'
        : 'border border-transparent workspace-material workspace-material-mobile-flat',
      { 'is-closing': closing },
    ]"
    :aria-hidden="closing || undefined"
    :inert="closing"
    :aria-label="t('env.termPaneAria')"
  >
    <header class="flex h-12 shrink-0 items-center gap-2 border-b border-edge px-3">
      <span
        class="grid h-7 w-7 shrink-0 place-items-center rounded-md bg-accent-fill-1 text-primary"
      >
        <TerminalSquare class="h-4 w-4" aria-hidden="true" />
      </span>
      <div class="flex min-w-0 flex-1 items-center gap-2">
        <h2 class="truncate text-base font-medium">{{ panelTitle }}</h2>
        <span class="flex shrink-0 items-center gap-1.5 text-xs text-ink-2">
          <Loader2
            v-if="store.activeTab?.status === 'connecting'"
            class="h-2.5 w-2.5 animate-spin"
            aria-hidden="true"
          />
          <span
            v-else-if="store.activeTab"
            class="ms-lamp"
            :class="statusLamp(store.activeTab.status)"
            aria-hidden="true"
          />
          {{ statusLabel }}
        </span>
      </div>
      <button
        v-if="
          store.activeTab && ['exited', 'error', 'disconnected'].includes(store.activeTab.status)
        "
        class="grid h-8 w-8 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-1 hover:text-ink"
        type="button"
        :title="t('env.termRetryTitle')"
        :aria-label="t('env.termRetryAria')"
        @click="store.retry(store.activeTab.containerId)"
      >
        <RefreshCw class="h-4 w-4" />
      </button>
      <button
        class="grid h-8 w-8 shrink-0 place-items-center rounded-md text-ink-2 hover:bg-fill-1 hover:text-ink"
        type="button"
        :title="t('env.termClose')"
        :aria-label="t('env.termClose')"
        @click="store.activeTab && closeTab(store.activeTab.containerId)"
      >
        <X class="h-4 w-4" />
      </button>
    </header>

    <div
      v-if="store.chatTabs.length > 1"
      class="flex h-10 shrink-0 items-center gap-1 overflow-x-auto border-b border-edge bg-fill-1 px-2"
      :aria-label="t('env.termSessionsAria')"
    >
      <div
        v-for="tab in store.chatTabs"
        :key="tab.containerId"
        class="group flex h-8 min-w-28 max-w-44 items-center rounded-md border border-transparent text-xs transition-colors"
        :class="
          tab.containerId === store.activeContainerId
            ? 'border-edge bg-background text-ink shadow-sm'
            : 'text-ink-2 hover:bg-fill-1 hover:text-ink'
        "
      >
        <button
          type="button"
          class="flex min-w-0 flex-1 items-center gap-2 self-stretch rounded-l-md px-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-mark"
          @click="store.focus(tab.containerId)"
        >
          <Loader2 v-if="tab.status === 'connecting'" class="h-3 w-3 shrink-0 animate-spin" />
          <span v-else class="ms-lamp" :class="statusLamp(tab.status)" aria-hidden="true" />
          <span class="min-w-0 flex-1 truncate font-mono">{{ tab.label }}</span>
        </button>
        <button
          type="button"
          class="grid h-7 w-7 shrink-0 place-items-center self-center rounded opacity-50 hover:bg-fill-1 hover:opacity-100"
          :aria-label="t('env.termCloseTabAria', { label: tab.label })"
          @click.stop="closeTab(tab.containerId)"
        >
          <X class="h-3 w-3" />
        </button>
      </div>
    </div>

    <div
      v-if="store.activeTab?.error"
      class="shrink-0 border-b border-destructive/20 bg-destructive/10 px-3 py-2 text-xs text-destructive"
      role="alert"
    >
      {{ store.activeTab.error }}
    </div>

    <div class="relative min-h-0 flex-1 bg-terminal">
      <ContainerTerminalView
        v-for="tab in store.chatTabs"
        v-show="tab.containerId === store.activeContainerId"
        :key="`${tab.containerId}:${tab.generation}`"
        :container-id="tab.containerId"
        class="absolute inset-0"
      />
    </div>
  </aside>
</template>

<style scoped>
.container-terminal-pane:not(.container-terminal-pane--hosted) {
  position: fixed;
  inset: 0;
  z-index: 90;
  /* Full screen on mobile: keep the header (and its close button) below the status bar. */
  padding-top: env(safe-area-inset-top);
}

.container-terminal-pane--hosted {
  position: static;
  width: 100%;
  height: 100%;
  background: transparent;
}

@media (min-width: 768px) {
  .container-terminal-pane:not(.container-terminal-pane--hosted) {
    padding-top: 0;
    position: absolute;
    inset: var(--shell-edge) var(--shell-edge) var(--shell-edge) auto;
    z-index: 40;
    height: auto;
    width: var(--inspector-width, var(--file-preview-width, 420px));
    border-radius: 0.75rem;
    /* The same way in and out as the file preview (FilePreviewPane.vue). */
    opacity: var(--workspace-reveal, 1);
    transform: translateX(calc((1 - var(--workspace-reveal, 1)) * (100% + var(--shell-edge))));
  }

  .container-terminal-pane.is-closing {
    pointer-events: none;
  }
}
</style>
