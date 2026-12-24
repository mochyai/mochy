import { computed, type Component } from 'vue'
import type { RunTrouble } from '@/features/chat/types'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'

export interface DeploymentUI {
  id: string
  layout?: Component<{ conversationId?: string }>
  runActions?: Component<{ trouble: RunTrouble }>
  balanceActions?: Component<{ channelId: string }>
  sandboxActions?: Component
}

// One deployment entry, selected at build time. The server controls availability.
const entry = import.meta.glob<DeploymentUI>('./deployment/index.ts', {
  eager: true,
  import: 'default',
})['./deployment/index.ts']

export function useDeploymentUI() {
  const capabilities = entry && useCapabilitiesStore()
  return computed(() => (entry && capabilities?.extensions?.includes(entry.id) ? entry : undefined))
}
