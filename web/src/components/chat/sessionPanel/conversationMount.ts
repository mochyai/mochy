import { computed } from 'vue'
import { t } from '@/shared/i18n'
import { formatWorldDisplayName } from '@/shared/utils/worldName'
import { useMachineStore } from '@/features/machines/stores/machineStore'
import type { BranchFocusTarget, BranchWorldMount } from '@/features/machines/types'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'

// The execution environment set (Mounts=0..N, Focus=1) and live lock state a session
// panel control shows and updates. Both new drafts and persisted conversations support
// multi-mount with a single focus; draft edits apply on POST /api/trees without mutating
// the owner's global default computer.
export function useConversationMount(
  conversationId: () => string | null | undefined,
  lockedOverride?: () => boolean,
  draftKey?: () => string | null | undefined
) {
  const machines = useMachineStore()
  const isNew = computed(() => {
    const id = conversationId()
    return !id || isEphemeralConversationId(id)
  })
  const draftTargetKey = () => conversationId() || draftKey?.()
  const hasAuthoritativeEnv = computed(() => {
    const id = conversationId()
    return !isNew.value && Boolean(id && machines.branchEnvs[id])
  })
  const envLocked = computed(() => {
    if (isNew.value) return Boolean(lockedOverride?.())
    const id = conversationId()
    return Boolean(lockedOverride?.()) || machines.isEnvLocked(id)
  })
  const branchEnv = computed(() => {
    const id = conversationId()
    if (isNew.value) return machines.draftEnvOf(draftTargetKey(), envLocked.value)
    return id ? machines.branchEnvOf(id) : null
  })
  const mountedMachineIds = computed<string[]>(() => {
    if (isNew.value) return branchEnv.value?.mountedMachineIds ?? []
    return machines.mountedMachineIdsOf(conversationId())
  })
  const mountedWorlds = computed(() =>
    isNew.value
      ? (branchEnv.value?.mountedWorlds ?? [])
      : machines.mountedWorldsOf(conversationId())
  )
  const focusMachineId = computed(() => {
    if (isNew.value) return branchEnv.value?.focusMachineId ?? ''
    if (hasAuthoritativeEnv.value) return branchEnv.value?.focusMachineId ?? ''
    return machines.mountOf(conversationId())
  })
  const focusWorldId = computed(() => branchEnv.value?.focusWorldId ?? '')
  const focusedMachine = computed(() => machines.machineView(focusMachineId.value))
  const mountedId = computed(() => focusMachineId.value || mountedMachineIds.value[0] || '')
  const mounted = computed(() => machines.machineView(mountedId.value))

  const focusLabel = computed(() => {
    if (focusedMachine.value) return focusedMachine.value.name
    if (branchEnv.value?.focusName) return formatWorldDisplayName(branchEnv.value.focusName)
    const focusedWorld = mountedWorlds.value.find((w) => w.world_id === focusWorldId.value)
    if (focusedWorld?.name) return formatWorldDisplayName(focusedWorld.name)
    if (envLocked.value && machines.sandbox) return t('session.panel.isolatedSandbox')
    if (machines.sandbox) return t('session.panel.workspace')
    if (mounted.value) return mounted.value.name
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
    if (isNew.value) {
      if (machineId) machines.mountDraftMachine(draftTargetKey(), machineId, envLocked.value)
      else machines.switchDraftFocus(draftTargetKey(), { kind: 'none' }, envLocked.value)
    } else if (id) {
      await machines.commitMount(id, machineId)
    }
  }

  const mountMachine = async (machineId: string) => {
    const id = conversationId()
    if (isNew.value) {
      return machines.mountDraftMachine(draftTargetKey(), machineId, envLocked.value)
    }
    if (!id) return false
    return machines.mountMachine(id, machineId)
  }

  const unmountMachine = async (machineId: string) => {
    const id = conversationId()
    if (isNew.value) {
      return machines.unmountDraftMachine(draftTargetKey(), machineId, envLocked.value)
    }
    if (!id) return false
    return machines.unmountMachine(id, machineId)
  }

  const mountWorld = async (worldId: string, meta?: Omit<BranchWorldMount, 'world_id'>) => {
    const id = conversationId()
    if (isNew.value) {
      return machines.mountDraftWorld(
        draftTargetKey(),
        { world_id: worldId, ...meta },
        envLocked.value
      )
    }
    if (!id) return false
    return machines.mountWorld(id, worldId)
  }

  const unmountWorld = async (worldId: string) => {
    const id = conversationId()
    if (isNew.value) {
      return machines.unmountDraftWorld(draftTargetKey(), worldId, envLocked.value)
    }
    if (!id) return false
    return machines.unmountWorld(id, worldId)
  }

  const switchFocus = async (target: BranchFocusTarget) => {
    const id = conversationId()
    if (isNew.value) {
      return machines.switchDraftFocus(draftTargetKey(), target, envLocked.value)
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
    focusedMachine,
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
