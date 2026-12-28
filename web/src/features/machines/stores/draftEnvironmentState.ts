import { ref, type ComputedRef, type Ref } from 'vue'
import type { BranchFocusTarget, BranchWorldMount, InitialTreeEnvironment } from '../types'

export interface BranchEnvState {
  envLocked: boolean
  focusKind: 'none' | 'machine' | 'sandbox' | ''
  focusMachineId: string
  focusEnvironmentId: string
  focusWorldId: string
  focusName: string
  mountedMachineIds: string[]
  mountedWorlds: BranchWorldMount[]
}

export interface DraftEnvState extends BranchEnvState {
  edited: boolean
  unmountedMachineIds: string[]
}

const DEFAULT_DRAFT_KEY = '__new__'

export const draftKeyOf = (id: string | null | undefined): string => {
  const trimmed = id?.trim()
  return trimmed ? trimmed : DEFAULT_DRAFT_KEY
}

export const emptyBranchEnv = (): BranchEnvState => ({
  envLocked: false,
  focusKind: '',
  focusMachineId: '',
  focusEnvironmentId: '',
  focusWorldId: '',
  focusName: '',
  mountedMachineIds: [],
  mountedWorlds: [],
})

export const hasActiveFocus = (
  env: Pick<
    BranchEnvState,
    'focusMachineId' | 'focusWorldId' | 'mountedMachineIds' | 'mountedWorlds'
  >,
  hasSandbox: boolean,
  sandboxLocked: boolean
): boolean => {
  if (env.focusMachineId && env.mountedMachineIds.includes(env.focusMachineId)) return true
  if (env.focusWorldId) return true
  return hasSandbox && !sandboxLocked && env.mountedWorlds.length === 0
}

export interface DraftEnvironmentDeps {
  defaultMachineId: ComputedRef<string>
  sandbox: Ref<boolean | null>
  sandboxLocked: Ref<boolean>
  machineView: (id: string) => { name: string; online: boolean } | undefined
}

export function createDraftEnvironmentState(deps: DraftEnvironmentDeps) {
  const draftEnvs = ref<Record<string, DraftEnvState>>({})

  const draftEnvOf = (id: string | null | undefined, envLocked = false): BranchEnvState => {
    const existing = draftEnvs.value[draftKeyOf(id)]
    if (existing?.edited) {
      return { ...existing, envLocked }
    }
    if (envLocked) {
      return { ...emptyBranchEnv(), envLocked: true }
    }
    const def = deps.defaultMachineId.value
    const defOnline = def ? deps.machineView(def)?.online !== false : false
    return {
      envLocked: false,
      focusKind: def ? (defOnline ? 'machine' : 'none') : '',
      focusMachineId: defOnline ? def : '',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: '',
      mountedMachineIds: def ? [def] : [],
      mountedWorlds: [],
    }
  }

  const materializeDraft = (id: string | null | undefined, envLocked: boolean): DraftEnvState => {
    const key = draftKeyOf(id)
    const existing = draftEnvs.value[key]
    if (existing?.edited) return existing
    const seed = draftEnvOf(id, envLocked)
    const next: DraftEnvState = {
      ...seed,
      mountedMachineIds: [...seed.mountedMachineIds],
      mountedWorlds: [...seed.mountedWorlds],
      edited: true,
      unmountedMachineIds: [],
    }
    draftEnvs.value[key] = next
    return next
  }

  const mountDraftMachine = (
    id: string | null | undefined,
    machineId: string,
    envLocked = false
  ): boolean => {
    const cur = materializeDraft(id, envLocked)
    const hadFocus = hasActiveFocus(cur, Boolean(deps.sandbox.value), deps.sandboxLocked.value)
    const nextIds = Array.from(new Set([...cur.mountedMachineIds, machineId]))
    const nextUnmounted = cur.unmountedMachineIds.filter((m) => m !== machineId)
    const shouldAutoFocus = !hadFocus && Boolean(deps.machineView(machineId)?.online)
    draftEnvs.value[draftKeyOf(id)] = {
      ...cur,
      mountedMachineIds: nextIds,
      unmountedMachineIds: nextUnmounted,
      focusKind: shouldAutoFocus ? 'machine' : cur.focusKind,
      focusMachineId: shouldAutoFocus ? machineId : cur.focusMachineId,
      focusEnvironmentId: shouldAutoFocus ? '' : cur.focusEnvironmentId,
      focusWorldId: shouldAutoFocus ? '' : cur.focusWorldId,
      focusName: shouldAutoFocus ? '' : cur.focusName,
    }
    return true
  }

  const unmountDraftMachine = (
    id: string | null | undefined,
    machineId: string,
    envLocked = false
  ): boolean => {
    const cur = materializeDraft(id, envLocked)
    const nextIds = cur.mountedMachineIds.filter((m) => m !== machineId)
    const nextUnmounted = Array.from(new Set([...cur.unmountedMachineIds, machineId]))
    let focusKind = cur.focusKind
    let focusMachineId = cur.focusMachineId
    let focusEnvironmentId = cur.focusEnvironmentId
    let focusWorldId = cur.focusWorldId
    let focusName = cur.focusName
    if (focusMachineId === machineId) {
      const nextOnline = nextIds.find((m) => Boolean(deps.machineView(m)?.online))
      focusEnvironmentId = ''
      if (nextOnline) {
        focusKind = 'machine'
        focusMachineId = nextOnline
        focusWorldId = ''
        focusName = ''
      } else if (cur.mountedWorlds.length > 0) {
        focusKind = 'sandbox'
        focusMachineId = ''
        focusWorldId = cur.mountedWorlds[0]?.world_id ?? ''
        focusName = cur.mountedWorlds[0]?.name ?? ''
      } else {
        focusKind = 'none'
        focusMachineId = ''
        focusWorldId = ''
        focusName = ''
      }
    }
    draftEnvs.value[draftKeyOf(id)] = {
      ...cur,
      mountedMachineIds: nextIds,
      unmountedMachineIds: nextUnmounted,
      focusKind,
      focusMachineId,
      focusEnvironmentId,
      focusWorldId,
      focusName,
    }
    return true
  }

  const mountDraftWorld = (
    id: string | null | undefined,
    world: BranchWorldMount,
    envLocked = false
  ): boolean => {
    const cur = materializeDraft(id, envLocked)
    if (cur.mountedWorlds.some((w) => w.world_id === world.world_id)) return true
    const hadFocus = hasActiveFocus(cur, Boolean(deps.sandbox.value), deps.sandboxLocked.value)
    const replacingBaseSandbox =
      cur.mountedWorlds.length === 0 && !cur.focusMachineId && !cur.focusWorldId
    const shouldAutoFocus = (!hadFocus || replacingBaseSandbox) && !deps.sandboxLocked.value
    draftEnvs.value[draftKeyOf(id)] = {
      ...cur,
      mountedWorlds: [...cur.mountedWorlds, world],
      focusKind: shouldAutoFocus ? 'sandbox' : cur.focusKind,
      focusMachineId: shouldAutoFocus ? '' : cur.focusMachineId,
      focusEnvironmentId: shouldAutoFocus ? '' : cur.focusEnvironmentId,
      focusWorldId: shouldAutoFocus ? world.world_id : cur.focusWorldId,
      focusName: shouldAutoFocus ? (world.name ?? '') : cur.focusName,
    }
    return true
  }

  const unmountDraftWorld = (
    id: string | null | undefined,
    worldId: string,
    envLocked = false
  ): boolean => {
    const cur = materializeDraft(id, envLocked)
    const nextWorlds = cur.mountedWorlds.filter((w) => w.world_id !== worldId)
    let focusKind = cur.focusKind
    let focusMachineId = cur.focusMachineId
    let focusEnvironmentId = cur.focusEnvironmentId
    let focusWorldId = cur.focusWorldId
    let focusName = cur.focusName
    if (focusWorldId === worldId) {
      const nextOnline = cur.mountedMachineIds.find((m) => Boolean(deps.machineView(m)?.online))
      focusEnvironmentId = ''
      if (nextOnline) {
        focusKind = 'machine'
        focusMachineId = nextOnline
        focusWorldId = ''
        focusName = ''
      } else if (nextWorlds.length > 0) {
        focusKind = 'sandbox'
        focusMachineId = ''
        focusWorldId = nextWorlds[0]?.world_id ?? ''
        focusName = nextWorlds[0]?.name ?? ''
      } else {
        focusKind = 'none'
        focusMachineId = ''
        focusWorldId = ''
        focusName = ''
      }
    }
    draftEnvs.value[draftKeyOf(id)] = {
      ...cur,
      mountedWorlds: nextWorlds,
      focusKind,
      focusMachineId,
      focusEnvironmentId,
      focusWorldId,
      focusName,
    }
    return true
  }

  const switchDraftFocus = (
    id: string | null | undefined,
    target: BranchFocusTarget,
    envLocked = false
  ): boolean => {
    const cur = materializeDraft(id, envLocked)
    if (target.kind === 'machine') {
      if (!cur.mountedMachineIds.includes(target.machine_id)) return false
      draftEnvs.value[draftKeyOf(id)] = {
        ...cur,
        focusKind: 'machine',
        focusMachineId: target.machine_id,
        focusEnvironmentId: '',
        focusWorldId: '',
        focusName: '',
      }
      return true
    }
    if (target.kind === 'sandbox') {
      const worldId = target.world_id ?? ''
      const world = cur.mountedWorlds.find((w) => w.world_id === worldId)
      draftEnvs.value[draftKeyOf(id)] = {
        ...cur,
        focusKind: 'sandbox',
        focusMachineId: '',
        focusEnvironmentId: '',
        focusWorldId: worldId,
        focusName: world?.name ?? '',
      }
      return true
    }
    draftEnvs.value[draftKeyOf(id)] = {
      ...cur,
      focusKind: 'none',
      focusMachineId: '',
      focusEnvironmentId: '',
      focusWorldId: '',
      focusName: '',
    }
    return true
  }

  const resetDraftEnv = (id?: string | null) => {
    delete draftEnvs.value[draftKeyOf(id)]
  }

  const pendingInitialEnvironment = (
    draftId: string,
    envLocked: boolean
  ): InitialTreeEnvironment | undefined => {
    const draft = draftEnvs.value[draftKeyOf(draftId)]
    if (!draft?.edited) {
      if (envLocked) return undefined
      const def = deps.defaultMachineId.value
      if (!def) return undefined
      const defOnline = deps.machineView(def)?.online !== false
      return {
        machine_ids: [def],
        focus: defOnline ? { kind: 'machine', machine_id: def } : { kind: 'none' },
      }
    }
    const focus: InitialTreeEnvironment['focus'] =
      draft.focusMachineId && draft.mountedMachineIds.includes(draft.focusMachineId)
        ? { kind: 'machine', machine_id: draft.focusMachineId }
        : draft.focusWorldId
          ? { kind: 'sandbox', world_id: draft.focusWorldId }
          : { kind: 'none' }
    return {
      ...(draft.mountedMachineIds.length ? { machine_ids: [...draft.mountedMachineIds] } : {}),
      ...(draft.mountedWorlds.length
        ? { world_ids: draft.mountedWorlds.map((w) => w.world_id) }
        : {}),
      ...(draft.unmountedMachineIds.length
        ? { unmounted_machine_ids: [...draft.unmountedMachineIds] }
        : {}),
      focus,
    }
  }

  const consumeDraft = (draftId: string): DraftEnvState | undefined => {
    const key = draftKeyOf(draftId)
    const draft = draftEnvs.value[key]
    delete draftEnvs.value[key]
    return draft
  }

  const resetAllDrafts = () => {
    draftEnvs.value = {}
  }

  return {
    draftEnvOf,
    mountDraftMachine,
    unmountDraftMachine,
    mountDraftWorld,
    unmountDraftWorld,
    switchDraftFocus,
    resetDraftEnv,
    pendingInitialEnvironment,
    consumeDraft,
    resetAllDrafts,
  }
}
