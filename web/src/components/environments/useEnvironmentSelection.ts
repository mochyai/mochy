import { computed } from 'vue'
import { useContainerInspectorStore } from '@/features/container-inspector'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { resolveDefaultEnvSelection } from './envDisplay'

// A permission change can arrive before the next container list. Both
// panes must select from the same set of visible environments.
export function useEnvironmentSelection() {
  const machines = useMachineStore()
  const containers = useContainerInspectorStore()
  const capabilities = useCapabilitiesStore()
  const sandboxesEnabled = computed(() => capabilities.sandboxes.length > 0)
  const workspaces = computed(() => (machines.sandboxLocked ? [] : containers.persistentWorkspaces))
  const ephemerals = computed(() => (machines.sandboxLocked ? [] : containers.ephemeralSandboxes))
  const defaultId = computed(() =>
    resolveDefaultEnvSelection({
      host: machines.host,
      machines: machines.machines,
      workspaces: workspaces.value,
      ephemerals: ephemerals.value,
      sandboxesEnabled: sandboxesEnabled.value,
    })
  )
  return { sandboxesEnabled, workspaces, ephemerals, defaultId }
}
