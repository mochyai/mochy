import { computed, onScopeDispose, ref } from 'vue'
import { defineStore } from 'pinia'
import type { ContainerDetail } from '@/features/container-inspector'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import { t } from '@/shared/i18n'
import { onAccountReset } from '@/shared/lib/accountReset'
import type { ContainerTerminalTab, TerminalScope, TerminalStatus } from '../types'
import { preflightTerminal } from '../api/terminalApi'

export const useContainerTerminalStore = defineStore('containerTerminal', () => {
  const tabs = ref<ContainerTerminalTab[]>([])
  const activeContainerId = ref<string | null>(null)
  const activationToken = ref(0)
  const openingContainerId = ref<string | null>(null)
  const openError = ref('')
  const pendingOpens = new Map<string, Promise<void>>()
  let accountEpoch = 0

  const chatTabs = computed(() => tabs.value.filter((tab) => tab.scope !== 'env'))
  const activeTab = computed(
    () => chatTabs.value.find((tab) => tab.containerId === activeContainerId.value) ?? null
  )
  const hasTabs = computed(() => chatTabs.value.length > 0)

  const open = async (
    container: Pick<ContainerDetail, 'id' | 'state'>,
    options: { scope?: TerminalScope } = {}
  ) => {
    const scope: TerminalScope = options.scope ?? 'chat'
    openError.value = ''
    const existing = tabs.value.find((tab) => tab.containerId === container.id)
    if (existing) {
      if (scope === 'chat') {
        existing.scope = 'chat'
        activeContainerId.value = existing.containerId
        activationToken.value++
      }
      return
    }
    const pending = pendingOpens.get(container.id)
    if (pending) {
      await pending
      const opened = tabs.value.find((tab) => tab.containerId === container.id)
      if (opened && scope === 'chat') {
        opened.scope = 'chat'
        activeContainerId.value = container.id
        activationToken.value++
      }
      return
    }
    if (container.state !== 'running') {
      openError.value = t('apiError.container_not_running')
      throw new Error(openError.value)
    }
    openingContainerId.value = container.id
    const epoch = accountEpoch
    const pendingOpen = (async () => {
      await preflightTerminal(container.id)
      if (epoch !== accountEpoch) return
      tabs.value.push({
        containerId: container.id,
        label: container.id.slice(0, 8),
        status: 'connecting',
        error: '',
        exitCode: null,
        generation: 0,
        scope,
      })
      if (scope === 'chat') {
        activeContainerId.value = container.id
        activationToken.value++
      }
    })()
    pendingOpens.set(container.id, pendingOpen)
    try {
      await pendingOpen
    } catch (error) {
      if (epoch === accountEpoch) {
        openError.value = localizeApiErrorMessage(error, t('env.termOpenFailed'))
      }
      throw error
    } finally {
      if (pendingOpens.get(container.id) === pendingOpen) pendingOpens.delete(container.id)
      if (epoch === accountEpoch && openingContainerId.value === container.id)
        openingContainerId.value = null
    }
  }

  const focus = (containerId: string) => {
    if (!tabs.value.some((tab) => tab.containerId === containerId)) return
    activeContainerId.value = containerId
    activationToken.value++
  }

  const update = (
    containerId: string,
    status: TerminalStatus,
    options: { error?: string; exitCode?: number | null } = {}
  ) => {
    const tab = tabs.value.find((item) => item.containerId === containerId)
    if (!tab) return
    tab.status = status
    tab.error = options.error ?? ''
    if (options.exitCode !== undefined) tab.exitCode = options.exitCode
  }

  const close = (containerId: string) => {
    const index = tabs.value.findIndex((tab) => tab.containerId === containerId)
    if (index < 0) return
    tabs.value.splice(index, 1)
    if (activeContainerId.value === containerId) {
      const remaining = chatTabs.value
      activeContainerId.value =
        remaining[Math.min(index, remaining.length - 1)]?.containerId ?? null
    }
  }

  const retry = (containerId: string) => {
    const tab = tabs.value.find((item) => item.containerId === containerId)
    if (!tab) return
    tab.status = 'connecting'
    tab.error = ''
    tab.exitCode = null
    tab.generation++
    if (tab.scope !== 'env') activationToken.value++
  }

  const closeAll = () => {
    tabs.value = []
    activeContainerId.value = null
  }

  const reset = () => {
    accountEpoch++
    pendingOpens.clear()
    tabs.value = []
    activeContainerId.value = null
    openingContainerId.value = null
    openError.value = ''
  }
  onScopeDispose(onAccountReset(reset), true)

  return {
    tabs,
    chatTabs,
    activeContainerId,
    activeTab,
    activationToken,
    openingContainerId,
    openError,
    hasTabs,
    open,
    focus,
    update,
    close,
    retry,
    closeAll,
    reset,
  }
})
