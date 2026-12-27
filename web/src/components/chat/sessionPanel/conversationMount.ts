import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { formatWorldDisplayName } from '@/shared/utils/worldName'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import type { BranchFocusTarget } from '@/features/machines/types'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'

// The execution environment set (Mounts=0..N, Focus=1) and live lock state a session
// panel control shows and updates. A new draft shows and sets the owner's default machine;
// a persisted conversation manages its branch's mounted machines, worlds, focus, and lock.
export function useConversationMount(
  conversationId: () => string | null | undefined,
  lockedOverride?: () => boolean
) {
  const machines = useMachineStore()
  const isNew = computed(() => {
    const id = conversationId()
    return !id || isEphemeralConversationId(id)
  })
  const hasAuthoritativeEnv = computed(() => {
    const id = conversationId()
    return !isNew.value && Boolean(id && machines.branchEnvs[id])
  })
  const branchEnv = computed(() => {
    const id = conversationId()
    return !isNew.value && id ? machines.branchEnvOf(id) : null
  })
  const envLocked = computed(() => {
    if (isNew.value) return Boolean(lockedOverride?.())
    const id = conversationId()
    return Boolean(lockedOverride?.()) || machines.isEnvLocked(id)
  })
  const mountedMachineIds = computed<string[]>(() => {
    if (isNew.value) {
      if (envLocked.value) return []
      return machines.defaultMachineId ? [machines.defaultMachineId] : []
    }
    return machines.mountedMachineIdsOf(conversationId())
  })
  const mountedWorlds = computed(() =>
    isNew.value ? [] : machines.mountedWorldsOf(conversationId())
  )
  const focusMachineId = computed(() => {
    if (isNew.value) {
      if (envLocked.value) return ''
      return machines.defaultMachineId
    }
    if (hasAuthoritativeEnv.value) return branchEnv.value?.focusMachineId ?? ''
    return machines.mountOf(conversationId())
  })
  const focusWorldId = computed(() => branchEnv.value?.focusWorldId ?? '')
  const mountedId = focusMachineId
  const mounted = computed(() => machines.machineView(focusMachineId.value))

  const focusLabel = computed(() => {
    if (mounted.value) return mounted.value.name
    if (branchEnv.value?.focusName) return formatWorldDisplayName(branchEnv.value.focusName)
    const focusedWorld = mountedWorlds.value.find((w) => w.world_id === focusWorldId.value)
    if (focusedWorld?.name) return formatWorldDisplayName(focusedWorld.name)
    if (envLocked.value && machines.sandbox) return t('session.panel.isolatedSandbox')
    if (machines.sandbox) return t('session.panel.workspace')
    return t('session.panel.notSelected')
  })

  const mountedCount = computed(() => {
    const baseSandboxCount = machines.sandbox && mountedWorlds.value.length === 0 ? 1 : 0
    return mountedMachineIds.value.length + mountedWorlds.value.length + baseSandboxCount
  })

  const error = computed(() =>
    isNew.value ? machines.defaultError : machines.mountError(conversationId())
  )

  const choose = async (machineId: string) => {
    const id = conversationId()
    if (isNew.value) await machines.chooseDefault(machineId)
    else if (id) await machines.commitMount(id, machineId)
  }

  const mountMachine = async (machineId: string) => {
    const id = conversationId()
    if (isNew.value) {
      await machines.chooseDefault(machineId)
      return true
    }
    if (!id) return false
    return machines.mountMachine(id, machineId)
  }

  const unmountMachine = async (machineId: string) => {
    const id = conversationId()
    if (isNew.value) {
      if (machines.defaultMachineId === machineId) await machines.chooseDefault('')
      return true
    }
    if (!id) return false
    return machines.unmountMachine(id, machineId)
  }

  const mountWorld = async (worldId: string) => {
    const id = conversationId()
    if (isNew.value || !id) return false
    return machines.mountWorld(id, worldId)
  }

  const unmountWorld = async (worldId: string) => {
    const id = conversationId()
    if (isNew.value || !id) return false
    return machines.unmountWorld(id, worldId)
  }

  const switchFocus = async (target: BranchFocusTarget) => {
    const id = conversationId()
    if (isNew.value) {
      await machines.chooseDefault(target.kind === 'machine' ? target.machine_id : '')
      return true
    }
    if (!id) return false
    return machines.switchFocus(id, target)
  }

  const setLocked = async (locked: boolean) => {
    const id = conversationId()
    if (isNew.value || !id) return false
    return machines.setEnvLocked(id, locked)
  }

  return {
    isNew,
    isIsolated: envLocked,
    envLocked,
    mountedMachineIds,
    mountedWorlds,
    focusMachineId,
    focusWorldId,
    focusLabel,
    mountedCount,
    mountedId,
    mounted,
    error,
    choose,
    mountMachine,
    unmountMachine,
    mountWorld,
    unmountWorld,
    switchFocus,
    setLocked,
  }
}
