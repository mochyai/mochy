import { computed, onScopeDispose, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { isApiClientError, normalizeApiError } from '@/shared/api/errors'
import {
  confirmPair as apiConfirmPair,
  confirmPairByToken,
  fetchDefaultMachine,
  fetchHostMachine,
  fetchMachines,
  fetchPairPreview,
  fetchPairPreviewByToken,
  fetchSessionMachine,
  isValidPairCode,
  lastBranchEnvironment,
  lastBranchTrust,
  mountBranchEnvironment,
  putBranchEnvLock,
  putBranchFocus,
  putDefaultMachine,
  putSessionMachine,
  normalizePairCode,
  renameMachine,
  revokeMachine,
  unmountBranchMachine,
  unmountBranchWorld,
} from '../api/machineApi'
import type {
  BranchEnvironmentResponse,
  BranchFocusTarget,
  BranchWorldMount,
  PairPreview,
  UserMachine,
} from '../types'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'
import { onAccountReset } from '@/shared/lib/accountReset'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'

// Per-conversation mount. `synced` is what the backend last knew; `selected` is
// what the chip shows. A persisted conversation writes a change through PUT at
// once; a run carries machineId while the two differ (omitted = keep the server's
// mount), as one sent while that PUT is out does. A new conversation shows the
// owner's default machine instead (useConversationMount), which its first run
// carries (pendingMount's isNew).
interface MountState {
  selected: string
  synced: string
}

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

const normalizeMountedWorlds = (
  raw: Array<string | BranchWorldMount> | undefined
): BranchWorldMount[] =>
  (raw ?? [])
    .map((entry) => (typeof entry === 'string' ? { world_id: entry } : entry))
    .filter((entry) => Boolean(entry.world_id))

const emptyBranchEnv = (): BranchEnvState => ({
  envLocked: false,
  focusKind: '',
  focusMachineId: '',
  focusEnvironmentId: '',
  focusWorldId: '',
  focusName: '',
  mountedMachineIds: [],
  mountedWorlds: [],
})

const pairErrorMessage = (error: unknown, viaLink = false): string => {
  const e = normalizeApiError(error)
  if (e.status === 404 && viaLink)
    return '确认链接已失效（已使用或已过期），请在电脑上重新运行 mochy'
  if (e.status === 404) return '配对码无效或已过期，请在电脑上重新运行 mochy'
  if (e.status === 429) return '尝试过于频繁，请稍后再试'
  return e.message || '请求失败，请重试'
}

const actionErrorMessage = (error: unknown, fallback: string): string =>
  isApiClientError(error) && error.message ? `${fallback}：${error.message}` : fallback

const payloadErrorCode = (error: unknown): string => {
  const cause = normalizeApiError(error).cause
  if (!cause || typeof cause !== 'object') return ''
  const code = (cause as { error?: unknown }).error
  return typeof code === 'string' ? code : ''
}

const mountErrorMessage = (error: unknown): string => {
  const normalized = normalizeApiError(error)
  if (normalized.status === 403 && payloadErrorCode(error) === 'isolated_boundary_refused') {
    return '隔离环境不支持挂载个人电脑'
  }
  if (normalized.status === 403 || normalized.status === 404) {
    return '无权在本会话使用该设备'
  }
  if (normalized.status === 409 && payloadErrorCode(error) === 'machine_revoked') {
    return '该设备已撤销，无法使用'
  }
  return actionErrorMessage(error, '挂载失败')
}

export const useMachineStore = defineStore('machines', () => {
  const machines = ref<UserMachine[]>([])
  const loading = ref(false)
  const loaded = ref(false)
  const error = ref('')
  // Whether other computers can pair here, and this server's own host as
  // the devices page shows it, read-only; null until the server says (a
  // failed read says nothing). A failed read keeps its own message, so
  // the device list cannot clear it while pairing stays unknown.
  const pairing = ref<boolean | null>(null)
  const host = ref<UserMachine | null>(null)
  const hostError = ref('')

  const pairPreview = ref<PairPreview | null>(null)
  // Set when the preview came from a link; confirm then sends it instead of the code.
  const pairToken = ref('')
  const pairError = ref('')
  const pairBusy = ref(false)
  const pairViaLink = computed(() => !!pairToken.value)

  const mounts = ref<Record<string, MountState>>({})
  const branchEnvs = ref<Record<string, BranchEnvState>>({})
  const mountErrors = ref<Record<string, string>>({})
  const branchTrust = ref<Record<string, 'personal' | 'isolated'>>({})
  // The owner's default machine, which a new conversation shows and mounts,
  // and this server's own host, which the device list leaves out.
  const defaultMount = ref<MountState>({ selected: '', synced: '' })
  const defaultMachineId = computed(() => defaultMount.value.selected)
  const defaultError = ref('')
  const hostId = ref('')
  // Availability is account-specific and unknown until the default loads.
  const sandbox = ref<boolean | null>(null)
  const sandboxLocked = ref(false)
  let defaultLoaded = false
  let defaultLoad: { promise: Promise<void>; afterDenial: boolean } | null = null
  let defaultVersion = 0
  // Bumped by every change to a conversation's mount. A response that started
  // under an older version is stale and dropped.
  const mountVersions = new Map<string, number>()
  const bump = (id: string) => {
    const next = (mountVersions.get(id) ?? 0) + 1
    mountVersions.set(id, next)
    return next
  }
  const isLatest = (id: string, version: number) => mountVersions.get(id) === version

  const onlineMachines = computed(() => machines.value.filter((m) => m.online))

  // Once the deployment has answered that it has no devices, /api/machines* does
  // not exist there: skip the calls and show an empty list. Until it has answered,
  // ask as before.
  const capabilities = useCapabilitiesStore()
  const machinesOff = () => capabilities.loaded && !capabilities.machinesEnabled

  let accountVersion = 0
  const load = async () => {
    const version = accountVersion
    if (machinesOff()) {
      machines.value = []
      error.value = ''
      loaded.value = true
      return
    }
    loading.value = true
    try {
      const data = await fetchMachines()
      if (version !== accountVersion) return
      machines.value = data
      error.value = ''
    } catch (e) {
      if (version === accountVersion) error.value = actionErrorMessage(e, '设备列表加载失败')
    } finally {
      if (version === accountVersion) {
        loading.value = false
        loaded.value = true
      }
    }
  }

  let hostVersion = 0
  let hostLoad: Promise<void> | undefined
  const readHost = async (version: number) => {
    if (machinesOff()) {
      pairing.value = false
      host.value = null
      hostError.value = ''
      return
    }
    try {
      const here = await fetchHostMachine()
      if (version !== hostVersion) return
      pairing.value = here.pairing
      host.value = here.host
      hostError.value = ''
    } catch (e) {
      if (version !== hostVersion) return
      hostError.value = actionErrorMessage(e, '本机信息加载失败')
    }
  }

  const loadHost = () => {
    const version = ++hostVersion
    hostLoad = readHost(version).finally(() => {
      if (version === hostVersion) hostLoad = undefined
    })
    return hostLoad
  }
  const ensureHostLoaded = (refresh = false) =>
    hostLoad ?? (refresh || pairing.value === null ? loadHost() : undefined)

  watch(
    () => sandboxLocked.value && capabilities.machinesEnabled,
    (needed) => {
      if (needed) void ensureHostLoaded()
    }
  )

  const rename = async (id: string, name: string): Promise<boolean> => {
    const trimmed = name.trim()
    if (!trimmed) return false
    try {
      const updated = await renameMachine(id, trimmed)
      machines.value = machines.value.map((m) => (m.id === id ? { ...m, ...updated } : m))
      error.value = ''
      return true
    } catch (e) {
      error.value = actionErrorMessage(e, '重命名失败')
      return false
    }
  }

  const revoke = async (id: string): Promise<boolean> => {
    try {
      await revokeMachine(id)
      machines.value = machines.value.filter((m) => m.id !== id)
      error.value = ''
      // A revoked default no longer counts; the server says what does now.
      void loadDefault()
      return true
    } catch (e) {
      error.value = actionErrorMessage(e, '撤销失败')
      return false
    }
  }

  const resetPair = () => {
    pairPreview.value = null
    pairToken.value = ''
    pairError.value = ''
    pairBusy.value = false
  }

  // Opened from the link mochy put in the browser. The CLI does not ask
  // again after a link confirmation, so this preview is the only check.
  const previewPairLink = async (token: string): Promise<boolean> => {
    resetPair()
    pairBusy.value = true
    try {
      pairPreview.value = await fetchPairPreviewByToken(token)
      pairToken.value = token
      return true
    } catch (e) {
      pairError.value = pairErrorMessage(e, true)
      return false
    } finally {
      pairBusy.value = false
    }
  }

  const previewPair = async (code: string): Promise<boolean> => {
    pairToken.value = ''
    if (!isValidPairCode(code)) {
      pairError.value = '配对码格式应为 XXXX-XXXX'
      return false
    }
    pairBusy.value = true
    pairError.value = ''
    try {
      pairPreview.value = await fetchPairPreview(normalizePairCode(code))
      return true
    } catch (e) {
      pairPreview.value = null
      pairError.value = pairErrorMessage(e)
      return false
    } finally {
      pairBusy.value = false
    }
  }

  const confirmPair = async (name: string): Promise<boolean> => {
    const preview = pairPreview.value
    if (!preview) return false
    pairBusy.value = true
    pairError.value = ''
    const label = name.trim() || preview.hostname
    try {
      if (pairToken.value) await confirmPairByToken(pairToken.value, label)
      else await apiConfirmPair(preview.code, label)
      return true
    } catch (e) {
      pairError.value = pairErrorMessage(e, !!pairToken.value)
      return false
    } finally {
      pairBusy.value = false
    }
  }

  // --- conversation mounts ---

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

  // Read the server-side mount for a persisted conversation. Any change made
  // while the read was in flight is newer, so the response is then dropped.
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
      // Preserve authoritative empty/sandbox focus instead of substituting the first mounted computer.
      const effectiveMachine = focusMachineId
      mounts.value[threadId] = { selected: effectiveMachine, synced: effectiveMachine }
      setMountError(threadId, '')
    } catch (e) {
      if (!isLatest(threadId, version)) return
      setMountError(threadId, actionErrorMessage(e, '挂载状态读取失败'))
    }
  }

  // machineId for the next run: undefined when unchanged since last load/send.
  // A new conversation (isNew) carries the owner's default, so it starts
  // with that machine mounted.
  const pendingMount = (conversationId: string, isNew = false): string | undefined => {
    if (!isNew && isIsolatedBranch(conversationId)) return undefined
    if (isNew) return defaultMount.value.selected || undefined
    const state = mounts.value[conversationId]
    if (!state || state.selected === state.synced) return undefined
    return state.selected
  }

  // A choice from a mount control: mount ("" = unmount) a persisted conversation now and
  // show what the server returned. On failure the chip falls back to the last known mount.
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
        if (payloadErrorCode(e) === 'isolated_boundary_refused') {
          branchTrust.value[conversationId] = 'isolated'
          mounts.value[conversationId] = { selected: '', synced: '' }
        } else {
          const last = mounts.value[conversationId]?.synced ?? ''
          mounts.value[conversationId] = { selected: last, synced: last }
        }
        setMountError(conversationId, mountErrorMessage(e))
      }
      return false
    }
  }

  const mountMachine = async (conversationId: string, machineId: string): Promise<boolean> => {
    const version = bump(conversationId)
    const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    const nextIds = Array.from(new Set([...prev.mountedMachineIds, machineId]))
    branchEnvs.value[conversationId] = {
      ...prev,
      focusKind: 'machine',
      focusMachineId: machineId,
      focusEnvironmentId: '',
      focusWorldId: '',
      mountedMachineIds: nextIds,
    }
    mounts.value[conversationId] = {
      selected: machineId,
      synced: mounts.value[conversationId]?.synced ?? '',
    }
    setMountError(conversationId, '')
    let mountSucceeded = false
    try {
      await mountBranchEnvironment(conversationId, { machine_id: machineId })
      mountSucceeded = true
      await putBranchFocus(conversationId, { kind: 'machine', machine_id: machineId })
      if (isLatest(conversationId, version)) {
        mounts.value[conversationId] = { selected: machineId, synced: machineId }
      }
      return true
    } catch (e) {
      if (isLatest(conversationId, version)) {
        if (mountSucceeded) {
          // The computer is already authorized on the server; keep it visible and reload the
          // authoritative branch snapshot while surfacing the separate focus error.
          const focusErr = actionErrorMessage(e, '设备已挂载，但切换焦点失败')
          branchEnvs.value[conversationId] = {
            ...prev,
            mountedMachineIds: nextIds,
          }
          const last = mounts.value[conversationId]?.synced ?? ''
          mounts.value[conversationId] = { selected: last, synced: last }
          await loadMount(conversationId)
          setMountError(conversationId, focusErr)
        } else {
          branchEnvs.value[conversationId] = prev
          const last = mounts.value[conversationId]?.synced ?? ''
          mounts.value[conversationId] = { selected: last, synced: last }
          setMountError(conversationId, mountErrorMessage(e))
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
    const nextFocusMachine = wasFocused ? '' : prev.focusMachineId
    branchEnvs.value[conversationId] = {
      ...prev,
      focusKind: wasFocused ? 'none' : prev.focusKind,
      focusMachineId: nextFocusMachine,
      focusEnvironmentId: wasFocused ? '' : prev.focusEnvironmentId,
      mountedMachineIds: nextIds,
    }
    mounts.value[conversationId] = {
      selected: nextFocusMachine,
      synced: mounts.value[conversationId]?.synced ?? '',
    }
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
        const last = mounts.value[conversationId]?.synced ?? ''
        mounts.value[conversationId] = { selected: last, synced: last }
        setMountError(conversationId, actionErrorMessage(e, '移除设备失败'))
      }
      return false
    }
  }

  const mountWorld = async (conversationId: string, worldId: string): Promise<boolean> => {
    const version = bump(conversationId)
    const prev = branchEnvs.value[conversationId] ?? emptyBranchEnv()
    setMountError(conversationId, '')
    try {
      await mountBranchEnvironment(conversationId, { world_id: worldId })
      if (isLatest(conversationId, version)) {
        await loadMount(conversationId)
      }
      return true
    } catch (e) {
      if (isLatest(conversationId, version)) {
        branchEnvs.value[conversationId] = prev
        if (normalizeApiError(e).code === 'sandbox_locked') sandboxDenied()
        setMountError(conversationId, actionErrorMessage(e, '挂载环境失败'))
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
        setMountError(conversationId, actionErrorMessage(e, '移除环境失败'))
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
    branchEnvs.value[conversationId] = {
      ...prev,
      focusKind: target.kind,
      focusMachineId: nextMachine,
      focusEnvironmentId: '',
      focusWorldId: nextWorld,
      focusName: '',
    }
    mounts.value[conversationId] = {
      selected: nextMachine,
      synced: mounts.value[conversationId]?.synced ?? '',
    }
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
        const last = mounts.value[conversationId]?.synced ?? ''
        mounts.value[conversationId] = { selected: last, synced: last }
        if (normalizeApiError(e).code === 'sandbox_locked') sandboxDenied()
        setMountError(conversationId, actionErrorMessage(e, '切换焦点环境失败'))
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
        setMountError(conversationId, actionErrorMessage(e, '切换环境锁定失败'))
      }
      return false
    }
  }

  // What a control showing a conversation's mount reads: the devices, once, and the
  // server's mount when the server knows the conversation.
  const showMount = (conversationId: string | null | undefined) => {
    if (!loaded.value) void load()
    if (!defaultLoaded) void loadDefault()
    if (conversationId && !isEphemeralConversationId(conversationId)) void loadMount(conversationId)
  }

  // The backend accepted a run carrying `machineId`.
  const markMountSynced = (conversationId: string, machineId: string) => {
    const selected = mounts.value[conversationId]?.selected ?? machineId
    mounts.value[conversationId] = { selected, synced: machineId }
  }

  // The server changed the mount during a run (e.g. the user approved an
  // agent's request). It is already stored, so it becomes the synced value and
  // any read in flight is stale. A choice not sent yet still wins.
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

  // --- the owner's default machine ---

  const readDefault = (afterDenial: boolean) => {
    const version = ++defaultVersion
    defaultLoaded = true
    const run = (async () => {
      try {
        const {
          machineId,
          hostId: host,
          sandbox: hasSandbox,
          sandboxLocked: locked,
        } = await fetchDefaultMachine()
        if (version !== defaultVersion) return
        defaultMount.value = { selected: machineId, synced: machineId }
        hostId.value = host
        sandboxLocked.value = locked === true
        sandbox.value = hasSandbox
        defaultError.value = ''
      } catch (e) {
        if (version === defaultVersion)
          defaultError.value = actionErrorMessage(e, '默认电脑读取失败')
      } finally {
        if (version === defaultVersion) defaultLoad = null
      }
    })()
    defaultLoad = { promise: run, afterDenial }
    return run
  }

  const loadDefault = () => readDefault(false)

  // An earlier read may still report access. Only a read started after
  // the rejection can settle it, even when several tools fail together.
  const sandboxDenied = () => {
    if (defaultLoad ? defaultLoad.afterDenial : sandboxLocked.value) return
    void readDefault(true)
  }

  const ensureDefaultLoaded = (refresh = false): Promise<void> | undefined => {
    if (defaultLoad) return defaultLoad.promise
    if (refresh || !defaultLoaded) return loadDefault()
    return undefined
  }

  // Sets the owner's default machine ("" = none) now; on failure the choice
  // falls back to the last known default.
  const chooseDefault = async (machineId: string): Promise<void> => {
    const version = ++defaultVersion
    defaultLoaded = true
    defaultLoad = null
    defaultMount.value = { selected: machineId, synced: defaultMount.value.synced }
    defaultError.value = ''
    try {
      const current = await putDefaultMachine(machineId)
      if (version === defaultVersion) defaultMount.value = { selected: current, synced: current }
    } catch (e) {
      if (version !== defaultVersion) return
      const last = defaultMount.value.synced
      defaultMount.value = { selected: last, synced: last }
      defaultError.value = mountErrorMessage(e)
    }
  }

  const firstPairBecomesDefault = computed(
    () => loaded.value && sandbox.value === false && !sandboxLocked.value && !machines.value.length
  )

  // Whether a conversation has a choice of where it works: two or more of
  // this server's own host, the paired devices and, where a sandbox runs, no
  // machine. With one place only there is nothing to choose or to show, so
  // until both are read nothing shows.
  const choosesMount = computed(
    () =>
      loaded.value &&
      sandbox.value !== null &&
      (hostId.value ? 1 : 0) + machines.value.length + (sandbox.value ? 1 : 0) >= 2
  )

  // What a mount control shows for a machine id: a paired device, or this
  // server's own host.
  const machineView = (id: string): { name: string; online: boolean } | undefined => {
    if (id && id === hostId.value) return { name: '本机', online: true }
    const m = machines.value.find((m) => m.id === id)
    return m && { name: m.name || m.hostname, online: m.online }
  }

  // Only the server's own host is shared between accounts.
  const reset = () => {
    accountVersion++
    machines.value = []
    loading.value = false
    for (const id of mountVersions.keys()) bump(id)
    loaded.value = false
    error.value = ''
    resetPair()
    mounts.value = {}
    branchEnvs.value = {}
    mountErrors.value = {}
    branchTrust.value = {}
    defaultVersion++
    sandbox.value = null
    sandboxLocked.value = false
    defaultLoaded = false
    defaultLoad = null
    defaultMount.value = { selected: '', synced: '' }
    defaultError.value = ''
  }
  onScopeDispose(onAccountReset(reset), true)

  if (typeof window !== 'undefined') {
    const onMachinesChanged = () => {
      void load()
      void loadDefault()
    }
    window.addEventListener('mochy:machines-changed', onMachinesChanged)
    onScopeDispose(() => {
      window.removeEventListener('mochy:machines-changed', onMachinesChanged)
    }, true)
  }

  return {
    machines,
    onlineMachines,
    loading,
    loaded,
    error,
    pairing,
    host,
    hostError,
    loadHost,
    ensureHostLoaded,
    pairPreview,
    pairViaLink,
    pairError,
    pairBusy,
    mounts,
    branchEnvs,
    mountErrors,
    branchTrust,
    defaultMachineId,
    defaultError,
    hostId,
    sandboxLocked,
    sandbox,
    firstPairBecomesDefault,
    choosesMount,
    load,
    rename,
    revoke,
    resetPair,
    previewPair,
    previewPairLink,
    confirmPair,
    mountOf,
    branchEnvOf,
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
    markMountSynced,
    applyServerMount,
    loadDefault,
    ensureDefaultLoaded,
    sandboxDenied,
    chooseDefault,
    machineView,
  }
})

// Mount callbacks for the chat run loop. Chat never imports this feature: the
// application shell passes these to registerMachineMountHooks.
export const createMachineMountHooks = () => ({
  ensureDefaultLoaded: () => useMachineStore().ensureDefaultLoaded(),
  sandboxDenied: () => useMachineStore().sandboxDenied(),
  pendingMount: (id: string, isNew?: boolean) => useMachineStore().pendingMount(id, isNew),
  markSynced: (id: string, machineId: string) => useMachineStore().markMountSynced(id, machineId),
  applyServerMount: (id: string, machineId: string) =>
    useMachineStore().applyServerMount(id, machineId),
  markIsolated: (id: string) => useMachineStore().markIsolated(id),
})
