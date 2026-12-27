import { ref, type ComputedRef, type Ref } from 'vue'
import { t } from '@/shared/i18n'
import { normalizeApiError } from '@/shared/api/errors'
import {
  fetchSessionMachine,
  lastBranchEnvironment,
  lastBranchTrust,
  mountBranchEnvironment,
  putBranchEnvLock,
  putBranchFocus,
  putSessionMachine,
  unmountBranchMachine,
  unmountBranchWorld,
} from '../api/machineApi'
import type {
  BranchEnvironmentResponse,
  BranchFocusTarget,
  BranchWorldMount,
  InitialTreeEnvironment,
  ServerEnvironmentFocus,
} from '../types'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'
import {
  createDraftEnvironmentState,
  emptyBranchEnv,
  hasActiveFocus,
  type BranchEnvState,
} from './draftEnvironmentState'

export { emptyBranchEnv, hasActiveFocus, type BranchEnvState }

export interface MountState {
  selected: string
  synced: string
}

export const normalizeMountedWorlds = (
  raw: Array<string | BranchWorldMount> | undefined
): BranchWorldMount[] =>
  (raw ?? [])
    .map((entry) => (typeof entry === 'string' ? { world_id: entry } : entry))
    .filter((entry) => Boolean(entry.world_id))

export interface BranchEnvironmentDeps {
  defaultMachineId: ComputedRef<string>
  sandbox: Ref<boolean | null>
  sandboxLocked: Ref<boolean>
  loaded: Ref<boolean>
  isDefaultLoaded: () => boolean
  load: () => Promise<void>
  loadDefault: () => Promise<void>
  sandboxDenied: () => void
  machineView: (id: string) => { name: string; online: boolean } | undefined
  actionErrorMessage: (error: unknown, fallback: string) => string
  mountErrorMessage: (error: unknown) => string
  payloadErrorCode: (error: unknown) => string
}

export function createBranchEnvironmentState(deps: BranchEnvironmentDeps) {
  const mounts = ref<Record<string, MountState>>({})
  const branchEnvs = ref<Record<string, BranchEnvState>>({})
  const draftState = createDraftEnvironmentState(deps)
  const mountErrors = ref<Record<string, string>>({})
  const branchTrust = ref<Record<string, 'personal' | 'isolated'>>({})
  const mountVersions = new Map<string, number>()

  const bump = (id: string) => {
    const next = (mountVersions.get(id) ?? 0) + 1
    mountVersions.set(id, next)
    return next
  }
  const isLatest = (id: string, version: number) => mountVersions.get(id) === version

  const mountOf = (conversationId: string | null | undefined): string =>
    (conversationId && mounts.value[conversationId]?.selected) || ''

  const mountError = (conversationId: string | null | undefined): string =>
    (conversationId && mountErrors.value[conversationId]) || ''

  const setMountError = (id: string, message: string) => {
    if (message) mountErrors.value[id] = message
    else delete mountErrors.value[id]
  }

  const isIsolatedBranch = (conversationId: string | null | undefined): boolean =>
    Boolean(conversationId && branchTrust.value[conversationId] === 'isolated')

  const branchEnvOf = (conversationId: string | null | undefined): BranchEnvState =>
    (conversationId && branchEnvs.value[conversationId]) || emptyBranchEnv()

  const isEnvLocked = (conversationId: string | null | undefined): boolean => {
    if (!conversationId) return false
    const env = branchEnvs.value[conversationId]
    if (env) return env.envLocked
    return branchTrust.value[conversationId] === 'isolated'
  }

  const mountedMachineIdsOf = (conversationId: string | null | undefined): string[] => {
    if (!conversationId) return []
    const env = branchEnvs.value[conversationId]
    if (env) return env.mountedMachineIds
    const single = mounts.value[conversationId]?.selected
    return single ? [single] : []
  }

  const mountedWorldsOf = (conversationId: string | null | undefined): BranchWorldMount[] =>
    (conversationId && branchEnvs.value[conversationId]?.mountedWorlds) || []

  const commitInitialEnvironment = (
    draftId: string,
    branchId: string,
    envLocked: boolean,
    env?: InitialTreeEnvironment
  ) => {
    const draft = draftState.consumeDraft(draftId)
    bump(branchId)
    const mountedMachineIds = env?.machine_ids ? [...env.machine_ids] : []
    const focusMachineId = env?.focus?.kind === 'machine' ? (env.focus.machine_id ?? '') : ''
    const focusWorldId = env?.focus?.kind === 'sandbox' ? (env.focus.world_id ?? '') : ''
    const worldMetaById = new Map((draft?.mountedWorlds ?? []).map((w) => [w.world_id, w]))
    const mountedWorlds: BranchWorldMount[] = (env?.world_ids ?? []).map(
      (world_id) => worldMetaById.get(world_id) ?? { world_id }
    )
    const focusName = focusWorldId ? (worldMetaById.get(focusWorldId)?.name ?? '') : ''
    branchTrust.value[branchId] = envLocked ? 'isolated' : 'personal'
    branchEnvs.value[branchId] = {
      envLocked,
      focusKind: env?.focus?.kind ?? (focusMachineId ? 'machine' : focusWorldId ? 'sandbox' : ''),
      focusMachineId,
      focusEnvironmentId: '',
      focusWorldId,
      focusName,
      mountedMachineIds,
      mountedWorlds,
    }
    mounts.value[branchId] = { selected: focusMachineId, synced: focusMachineId }
    setMountError(branchId, '')
  }

  // --- persisted conversation mounts ---

  const markIsolated = (conversationId: string) => {
    bump(conversationId)
    branchTrust.value[conversationId] = 'isolated'
    mounts.value[conversationId] = { selected: '', synced: '' }
    const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    branchEnvs.value[conversationId] = {
      ...prev,
      envLocked: true,
      focusKind: 'none',
      focusMachineId: '',
      focusEnvironmentId: '',
      focusWorldId: '',
      mountedMachineIds: [],
    }
    setMountError(conversationId, '')
  }

  const loadMount = async (threadId: string) => {
    const version = bump(threadId)
    try {
      const machineId = await fetchSessionMachine(threadId)
      if (!isLatest(threadId, version)) return
      const full = lastBranchEnvironment(threadId)
      if (typeof machineId !== 'string' && !full) return
      const safeMachineId = typeof machineId === 'string' ? machineId : ''
      const trust = full?.trust ?? lastBranchTrust(threadId)
      if (trust) branchTrust.value[threadId] = trust
      const locked = full ? Boolean(full.env_locked ?? trust === 'isolated') : trust === 'isolated'
      const mountedMachineIds = full
        ? (full.mounts ?? []).map((m) => m.machine_id).filter(Boolean)
        : safeMachineId
          ? [safeMachineId]
          : []
      const focusMachineId = full ? (full.focus?.machine_id ?? '') : locked ? '' : safeMachineId
      const focusEnvironmentId = full?.focus?.environment_id ?? ''
      const focusWorldId = full?.focus?.world_id ?? ''
      const focusKind: BranchEnvState['focusKind'] = full
        ? (full.focus?.kind ??
          (focusMachineId ? 'machine' : focusEnvironmentId || focusWorldId ? 'sandbox' : 'none'))
        : focusMachineId
          ? 'machine'
          : ''
      const focusName = full?.focus?.name ?? ''
      const mountedWorlds = normalizeMountedWorlds(full?.mounted_worlds)
      branchEnvs.value[threadId] = {
        envLocked: locked,
        focusKind,
        focusMachineId,
        focusEnvironmentId,
        focusWorldId,
        focusName,
        mountedMachineIds,
        mountedWorlds,
      }
      const effectiveMachine = focusMachineId
      mounts.value[threadId] = { selected: effectiveMachine, synced: effectiveMachine }
      setMountError(threadId, '')
    } catch (e) {
      if (!isLatest(threadId, version)) return
      setMountError(threadId, deps.actionErrorMessage(e, t('devices.errLoadMountFailed')))
    }
  }

  const pendingMount = (conversationId: string, isNew = false): string | undefined => {
    if (!isNew && isIsolatedBranch(conversationId)) return undefined
    if (isNew) return deps.defaultMachineId.value || undefined
    const state = mounts.value[conversationId]
    if (!state || state.selected === state.synced) return undefined
    return state.selected
  }

  const commitMount = async (conversationId: string, machineId: string): Promise<boolean> => {
    if (isIsolatedBranch(conversationId) && !branchEnvs.value[conversationId]) return false
    const version = bump(conversationId)
    const synced = mounts.value[conversationId]?.synced ?? ''
    mounts.value[conversationId] = { selected: machineId, synced }
    setMountError(conversationId, '')
    try {
      const current = await putSessionMachine(conversationId, machineId)
      if (isLatest(conversationId, version)) {
        mounts.value[conversationId] = { selected: current, synced: current }
        const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
        const nextIds = current ? Array.from(new Set([...prev.mountedMachineIds, current])) : []
        branchEnvs.value[conversationId] = {
          ...prev,
          focusKind: current ? 'machine' : 'none',
          focusMachineId: current,
          focusEnvironmentId: '',
          focusWorldId: current ? '' : prev.focusWorldId,
          mountedMachineIds: nextIds,
        }
      }
      return true
    } catch (e) {
      if (isLatest(conversationId, version)) {
        if (deps.payloadErrorCode(e) === 'isolated_boundary_refused') {
          branchTrust.value[conversationId] = 'isolated'
          mounts.value[conversationId] = { selected: '', synced: '' }
        } else {
          const last = mounts.value[conversationId]?.synced ?? ''
          mounts.value[conversationId] = { selected: last, synced: last }
        }
        setMountError(conversationId, deps.mountErrorMessage(e))
      }
      return false
    }
  }

  const mountMachine = async (conversationId: string, machineId: string): Promise<boolean> => {
    const version = bump(conversationId)
    const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    const nextIds = Array.from(new Set([...prev.mountedMachineIds, machineId]))
    // Optimistically add the machine to the authorized set without moving focus;
    // decide auto-focus only after the mount settles so an AI hop mid-request
    // is never clobbered by a stale pre-mount snapshot.
    branchEnvs.value[conversationId] = {
      ...prev,
      mountedMachineIds: nextIds,
    }
    setMountError(conversationId, '')
    let mountSucceeded = false
    try {
      await mountBranchEnvironment(conversationId, { machine_id: machineId })
      mountSucceeded = true
      if (!isLatest(conversationId, version)) return true
      const current = branchEnvs.value[conversationId] ?? { ...prev, mountedMachineIds: nextIds }
      const hadFocus = hasActiveFocus(
        current,
        Boolean(deps.sandbox.value),
        deps.sandboxLocked.value
      )
      const shouldAutoFocus = !hadFocus && Boolean(deps.machineView(machineId)?.online)
      if (shouldAutoFocus) {
        await putBranchFocus(conversationId, { kind: 'machine', machine_id: machineId })
        if (isLatest(conversationId, version)) {
          const latest = branchEnvs.value[conversationId] ?? current
          branchEnvs.value[conversationId] = {
            ...latest,
            mountedMachineIds: Array.from(new Set([...latest.mountedMachineIds, machineId])),
            focusKind: 'machine',
            focusMachineId: machineId,
            focusEnvironmentId: '',
            focusWorldId: '',
            focusName: '',
          }
          mounts.value[conversationId] = { selected: machineId, synced: machineId }
        }
      }
      return true
    } catch (e) {
      if (isLatest(conversationId, version)) {
        if (mountSucceeded) {
          const focusErr = deps.actionErrorMessage(e, t('devices.errMountedFocusFailed'))
          branchEnvs.value[conversationId] = { ...prev, mountedMachineIds: nextIds }
          mounts.value[conversationId] = {
            selected: prev.focusMachineId,
            synced: prev.focusMachineId,
          }
          await loadMount(conversationId)
          setMountError(conversationId, focusErr)
        } else {
          branchEnvs.value[conversationId] = prev
          mounts.value[conversationId] = {
            selected: prev.focusMachineId,
            synced: prev.focusMachineId,
          }
          setMountError(conversationId, deps.mountErrorMessage(e))
        }
      }
      return false
    }
  }

  const unmountMachine = async (conversationId: string, machineId: string): Promise<boolean> => {
    const version = bump(conversationId)
    const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    const nextIds = prev.mountedMachineIds.filter((id) => id !== machineId)
    const wasFocused = prev.focusMachineId === machineId
    const nextFocusMachine = wasFocused
      ? (nextIds.find((id) => deps.machineView(id)?.online !== false) ?? '')
      : prev.focusMachineId
    const nextFocusWorld =
      wasFocused && !nextFocusMachine ? (prev.mountedWorlds[0]?.world_id ?? '') : prev.focusWorldId
    const nextFocusName =
      wasFocused && !nextFocusMachine ? (prev.mountedWorlds[0]?.name ?? '') : prev.focusName
    branchEnvs.value[conversationId] = {
      ...prev,
      focusKind: wasFocused
        ? nextFocusMachine
          ? 'machine'
          : nextFocusWorld
            ? 'sandbox'
            : 'none'
        : prev.focusKind,
      focusMachineId: nextFocusMachine,
      focusEnvironmentId: wasFocused ? '' : prev.focusEnvironmentId,
      focusWorldId: nextFocusWorld,
      focusName: nextFocusName,
      mountedMachineIds: nextIds,
    }
    mounts.value[conversationId] = { selected: nextFocusMachine, synced: nextFocusMachine }
    setMountError(conversationId, '')
    try {
      await unmountBranchMachine(conversationId, machineId)
      if (isLatest(conversationId, version)) {
        mounts.value[conversationId] = { selected: nextFocusMachine, synced: nextFocusMachine }
        if (wasFocused) {
          await loadMount(conversationId)
        }
      }
      return true
    } catch (e) {
      if (isLatest(conversationId, version)) {
        branchEnvs.value[conversationId] = prev
        mounts.value[conversationId] = {
          selected: prev.focusMachineId,
          synced: prev.focusMachineId,
        }
        setMountError(
          conversationId,
          deps.actionErrorMessage(e, t('devices.errUnmountMachineFailed'))
        )
      }
      return false
    }
  }

  const mountWorld = async (conversationId: string, worldId: string): Promise<boolean> => {
    const version = bump(conversationId)
    const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    setMountError(conversationId, '')
    let mountSucceeded = false
    try {
      await mountBranchEnvironment(conversationId, { world_id: worldId })
      mountSucceeded = true
      if (!isLatest(conversationId, version)) return true
      const current = branchEnvs.value[conversationId] ?? prev
      const hadFocus = hasActiveFocus(
        current,
        Boolean(deps.sandbox.value),
        deps.sandboxLocked.value
      )
      const replacingBaseSandbox =
        current.mountedWorlds.length === 0 && !current.focusMachineId && !current.focusWorldId
      const shouldAutoFocus = (!hadFocus || replacingBaseSandbox) && !deps.sandboxLocked.value
      if (shouldAutoFocus) {
        await putBranchFocus(conversationId, { kind: 'sandbox', world_id: worldId })
      }
      if (isLatest(conversationId, version)) {
        await loadMount(conversationId)
      }
      return true
    } catch (e) {
      if (isLatest(conversationId, version)) {
        if (mountSucceeded) {
          const focusErr = deps.actionErrorMessage(e, '工作区已挂载，但切换焦点失败')
          await loadMount(conversationId)
          if (normalizeApiError(e).code === 'sandbox_locked') deps.sandboxDenied()
          setMountError(conversationId, focusErr)
        } else {
          branchEnvs.value[conversationId] = prev
          if (normalizeApiError(e).code === 'sandbox_locked') deps.sandboxDenied()
          setMountError(
            conversationId,
            deps.actionErrorMessage(e, t('devices.errMountWorldFailed'))
          )
        }
      }
      return false
    }
  }

  const unmountWorld = async (conversationId: string, worldId: string): Promise<boolean> => {
    const version = bump(conversationId)
    const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    const wasFocusedWorld = prev.focusWorldId === worldId
    branchEnvs.value[conversationId] = {
      ...prev,
      mountedWorlds: prev.mountedWorlds.filter((w) => w.world_id !== worldId),
      focusKind: wasFocusedWorld ? (prev.focusMachineId ? 'machine' : 'none') : prev.focusKind,
      focusWorldId: wasFocusedWorld ? '' : prev.focusWorldId,
      focusEnvironmentId: wasFocusedWorld ? '' : prev.focusEnvironmentId,
    }
    setMountError(conversationId, '')
    try {
      await unmountBranchWorld(conversationId, worldId)
      if (isLatest(conversationId, version)) {
        await loadMount(conversationId)
      }
      return true
    } catch (e) {
      if (isLatest(conversationId, version)) {
        branchEnvs.value[conversationId] = prev
        setMountError(
          conversationId,
          deps.actionErrorMessage(e, t('devices.errUnmountWorldFailed'))
        )
      }
      return false
    }
  }

  const switchFocus = async (
    conversationId: string,
    target: BranchFocusTarget
  ): Promise<boolean> => {
    const version = bump(conversationId)
    const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    const nextMachine = target.kind === 'machine' ? target.machine_id : ''
    const nextWorld = target.kind === 'sandbox' ? (target.world_id ?? '') : ''
    const nextFocusName = nextWorld
      ? (prev.mountedWorlds.find((w) => w.world_id === nextWorld)?.name ?? '')
      : ''
    branchEnvs.value[conversationId] = {
      ...prev,
      focusKind: target.kind,
      focusMachineId: nextMachine,
      focusEnvironmentId: '',
      focusWorldId: nextWorld,
      focusName: nextFocusName,
    }
    mounts.value[conversationId] = { selected: nextMachine, synced: nextMachine }
    setMountError(conversationId, '')
    try {
      await putBranchFocus(conversationId, target)
      if (isLatest(conversationId, version)) {
        mounts.value[conversationId] = { selected: nextMachine, synced: nextMachine }
      }
      return true
    } catch (e) {
      if (isLatest(conversationId, version)) {
        branchEnvs.value[conversationId] = prev
        mounts.value[conversationId] = {
          selected: prev.focusMachineId,
          synced: prev.focusMachineId,
        }
        if (normalizeApiError(e).code === 'sandbox_locked') deps.sandboxDenied()
        setMountError(
          conversationId,
          deps.actionErrorMessage(e, t('devices.errSwitchFocusFailed'))
        )
      }
      return false
    }
  }

  const applyBranchEnvSnapshot = (conversationId: string, full: BranchEnvironmentResponse) => {
    if (full.trust) branchTrust.value[conversationId] = full.trust
    const mountedMachineIds = (full.mounts ?? []).map((m) => m.machine_id).filter(Boolean)
    const focusMachineId = full.focus?.machine_id ?? ''
    const focusEnvironmentId = full.focus?.environment_id ?? ''
    const focusWorldId = full.focus?.world_id ?? ''
    const focusKind: BranchEnvState['focusKind'] =
      full.focus?.kind ??
      (focusMachineId ? 'machine' : focusEnvironmentId || focusWorldId ? 'sandbox' : 'none')
    branchEnvs.value[conversationId] = {
      envLocked: Boolean(full.env_locked ?? full.trust === 'isolated'),
      focusKind,
      focusMachineId,
      focusEnvironmentId,
      focusWorldId,
      focusName: full.focus?.name ?? '',
      mountedMachineIds,
      mountedWorlds: normalizeMountedWorlds(full.mounted_worlds),
    }
    mounts.value[conversationId] = { selected: focusMachineId, synced: focusMachineId }
  }

  const setEnvLocked = async (conversationId: string, locked: boolean): Promise<boolean> => {
    const version = bump(conversationId)
    const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    branchEnvs.value[conversationId] = { ...prev, envLocked: locked }
    branchTrust.value[conversationId] = locked ? 'isolated' : 'personal'
    setMountError(conversationId, '')
    try {
      const updated = await putBranchEnvLock(conversationId, locked)
      if (updated && isLatest(conversationId, version)) {
        applyBranchEnvSnapshot(conversationId, updated)
      }
      return true
    } catch (e) {
      if (isLatest(conversationId, version)) {
        branchEnvs.value[conversationId] = prev
        branchTrust.value[conversationId] = prev.envLocked ? 'isolated' : 'personal'
        setMountError(
          conversationId,
          deps.actionErrorMessage(e, t('devices.errToggleEnvLockFailed'))
        )
      }
      return false
    }
  }

  const showMount = (conversationId: string | null | undefined) => {
    if (!deps.loaded.value) void deps.load()
    if (!deps.isDefaultLoaded()) void deps.loadDefault()
    if (conversationId && !isEphemeralConversationId(conversationId)) void loadMount(conversationId)
  }

  const markMountSynced = (conversationId: string, machineId: string) => {
    const selected = mounts.value[conversationId]?.selected ?? machineId
    mounts.value[conversationId] = { selected, synced: machineId }
  }

  const applyServerMount = (conversationId: string, machineId: string) => {
    bump(conversationId)
    const current = mounts.value[conversationId]
    const pending = current && current.selected !== current.synced
    mounts.value[conversationId] = {
      selected: pending ? current.selected : machineId,
      synced: machineId,
    }
    const existing = branchEnvs.value[conversationId]
    if (existing) {
      const nextIds = machineId
        ? Array.from(new Set([...existing.mountedMachineIds, machineId]))
        : existing.mountedMachineIds
      branchEnvs.value[conversationId] = {
        ...existing,
        mountedMachineIds: nextIds,
        ...(pending
          ? {}
          : {
              focusKind: machineId ? ('machine' as const) : ('none' as const),
              focusMachineId: machineId,
              focusEnvironmentId: '',
              focusWorldId: machineId ? '' : existing.focusWorldId,
            }),
      }
    }
    setMountError(conversationId, '')
    if (!pending && !isEphemeralConversationId(conversationId) && existing) {
      void loadMount(conversationId)
    }
  }

  const applyServerFocus = (conversationId: string, focus: ServerEnvironmentFocus) => {
    if (!conversationId || isEphemeralConversationId(conversationId)) return
    bump(conversationId)
    const existing = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    if (focus.kind === 'machine') {
      const nextIds = focus.machineId
        ? Array.from(new Set([...existing.mountedMachineIds, focus.machineId]))
        : existing.mountedMachineIds
      branchEnvs.value[conversationId] = {
        ...existing,
        mountedMachineIds: nextIds,
        focusKind: 'machine',
        focusMachineId: focus.machineId,
        focusEnvironmentId: '',
        focusWorldId: '',
        focusName: '',
      }
      mounts.value[conversationId] = { selected: focus.machineId, synced: focus.machineId }
      setMountError(conversationId, '')
      return
    }
    const hadWorld = existing.mountedWorlds.some((w) => w.world_id === focus.worldId)
    const nextWorlds = focus.worldId
      ? hadWorld
        ? existing.mountedWorlds.map((w) =>
            w.world_id === focus.worldId && focus.name ? { ...w, name: focus.name } : w
          )
        : [
            ...existing.mountedWorlds,
            { world_id: focus.worldId, ...(focus.name ? { name: focus.name } : {}) },
          ]
      : existing.mountedWorlds
    branchEnvs.value[conversationId] = {
      ...existing,
      mountedWorlds: nextWorlds,
      focusKind: 'sandbox',
      focusMachineId: '',
      focusEnvironmentId: focus.worldId,
      focusWorldId: focus.worldId,
      focusName: focus.name ?? '',
    }
    mounts.value[conversationId] = { selected: '', synced: '' }
    setMountError(conversationId, '')
    if (focus.worldId && !hadWorld) {
      void loadMount(conversationId)
    }
  }

  const reset = () => {
    for (const id of mountVersions.keys()) bump(id)
    mounts.value = {}
    branchEnvs.value = {}
    draftState.resetAllDrafts()
    mountErrors.value = {}
    branchTrust.value = {}
  }

  return {
    mounts,
    branchEnvs,
    mountErrors,
    branchTrust,
    mountOf,
    branchEnvOf,
    draftEnvOf: draftState.draftEnvOf,
    isEnvLocked,
    mountedMachineIdsOf,
    mountedWorldsOf,
    isIsolatedBranch,
    markIsolated,
    showMount,
    mountError,
    loadMount,
    pendingMount,
    commitMount,
    mountMachine,
    unmountMachine,
    mountWorld,
    unmountWorld,
    switchFocus,
    setEnvLocked,
    mountDraftMachine: draftState.mountDraftMachine,
    unmountDraftMachine: draftState.unmountDraftMachine,
    mountDraftWorld: draftState.mountDraftWorld,
    unmountDraftWorld: draftState.unmountDraftWorld,
    switchDraftFocus: draftState.switchDraftFocus,
    resetDraftEnv: draftState.resetDraftEnv,
    pendingInitialEnvironment: draftState.pendingInitialEnvironment,
    commitInitialEnvironment,
    markMountSynced,
    applyServerMount,
    applyServerFocus,
    reset,
  }
}
