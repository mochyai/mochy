import { computed, type Component } from 'vue'
import { getActivePinia } from 'pinia'
import type { RunTrouble } from '@/features/chat/types'
import { registerExtensionSettingsSection } from '@/shared/composables/useDestinationNav'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'

export interface DeploymentSettingsSection {
  section: string
  label: string
  icon: Component
  /** Optional short status note rendered with warning emphasis next to the row label. */
  note?: () => string
  ownHeader?: boolean
  component: Component<{ sub?: string[]; standalone?: boolean; fullBleed?: boolean }>
}

export interface DeploymentUI {
  id: string
  layout?: Component<{ conversationId?: string }>
  runActions?: Component<{ trouble: RunTrouble }>
  balanceActions?: Component<{ channelId: string }>
  sandboxActions?: Component
  settingsSection?: DeploymentSettingsSection
  channelLinks?: Component<{ channelId: string }>
}

// One deployment entry, selected at build time. The server controls availability.
const entry = import.meta.glob<DeploymentUI>('./deployment/index.ts', {
  eager: true,
  import: 'default',
})['./deployment/index.ts']

/**
 * Registers build-time deployment UI navigation seams once Pinia is installed.
 * Availability remains gated reactively on the server's advertised capabilities.
 */
export function initDeploymentUI(): void {
  if (!entry?.settingsSection?.section) return
  const id = entry.id
  registerExtensionSettingsSection(entry.settingsSection.section, () =>
    getActivePinia() ? useCapabilitiesStore().extensions.includes(id) : false
  )
}

export function useDeploymentUI() {
  const capabilities = entry && useCapabilitiesStore()
  return computed(() => (entry && capabilities?.extensions?.includes(entry.id) ? entry : undefined))
}
