import { computed, onScopeDispose, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { t } from '@/shared/i18n'
import { localizeApiErrorCode } from '@/shared/api/errorMessage'
import { isApiClientError, normalizeApiError } from '@/shared/api/errors'
import {
  confirmPair as apiConfirmPair,
  confirmPairByToken,
  fetchDefaultMachine,
  fetchHostMachine,
  fetchMachines,
  fetchPairPreview,
  fetchPairPreviewByToken,
  isValidPairCode,
  putDefaultMachine,
  normalizePairCode,
  renameMachine,
  revokeMachine,
} from '../api/machineApi'
import type {
  InitialTreeEnvironment,
  PairPreview,
  ServerEnvironmentFocus,
  UserMachine,
} from '../types'
import { onAccountReset } from '@/shared/lib/accountReset'
import { notifyMachinesChanged, onMachinesChanged } from '@/shared/lib/machineEvents'
import { patchRecordInPlace, reconcileKeyedList } from '@/shared/lib/reconcileList'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import {
  createBranchEnvironmentState,
  type BranchEnvState,
  type MountState,
} from './branchEnvironmentState'

export type { BranchEnvState }

const pairErrorMessage = (error: unknown, viaLink = false): string => {
  const e = normalizeApiError(error)
  if (e.status === 404 && viaLink) return t('devices.errLinkExpired')
  if (e.status === 404) return t('devices.errCodeInvalid')
  if (e.status === 429) return t('devices.errRateLimited')
  return e.message || t('devices.errRequestFailed')
}

const actionErrorMessage = (error: unknown, fallback: string): string => {
  if (!isApiClientError(error)) return fallback
  if (error.kind === 'network' || error.kind === 'timeout') {
    return t('common.networkErrorRetry', { action: fallback })
  }
  const reason = localizeApiErrorCode(error.code) || error.message
  return reason ? t('common.errorWithReason', { action: fallback, reason }) : fallback
}

const payloadErrorCode = (error: unknown): string => {
  const cause = normalizeApiError(error).cause
  if (!cause || typeof cause !== 'object') return ''
  const code = (cause as { error?: unknown }).error
  return typeof code === 'string' ? code : ''
}

const mountErrorMessage = (error: unknown): string => {
  const normalized = normalizeApiError(error)
  if (normalized.status === 403 && payloadErrorCode(error) === 'isolated_boundary_refused') {
    return t('devices.errIsolatedRefused')
  }
  if (normalized.status === 403 || normalized.status === 404) {
    return t('devices.errNoPermission')
  }
  if (normalized.status === 409 && payloadErrorCode(error) === 'machine_revoked') {
    return t('devices.errRevoked')
  }
  return actionErrorMessage(error, t('devices.errMountFailed'))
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

  // The owner's default machine, which a new conversation seeds from,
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
  let defaultReadVersion = 0
  let defaultWriteVersion = 0
  let defaultWritesInFlight = 0
  let pendingDefaultReload: {
    afterDenial: boolean
    promise: Promise<void>
    resolve: () => void
  } | null = null

  const onlineMachines = computed(() => machines.value.filter((m) => m.online))

  // Once the deployment has answered that it has no devices, /api/machines* does
  // not exist there: skip the calls and show an empty list. Until it has answered,
  // ask as before.
  const capabilities = useCapabilitiesStore()
  const machinesOff = () => capabilities.loaded && !capabilities.machinesEnabled

  let accountVersion = 0
  let loadInFlight: Promise<void> | null = null
  let loadQueued = false
  let machinesEventEpoch = 0
  let suppressEventListReload = false

  const runLoad = async (version: number): Promise<void> => {
    loading.value = true
    try {
      do {
        loadQueued = false
        if (machinesOff()) {
          if (version !== accountVersion) return
          machines.value = []
          error.value = ''
          loaded.value = true
          return
        }
        try {
          const data = await fetchMachines()
          if (version !== accountVersion) return
          machines.value = reconcileKeyedList(machines.value, data, (m) => m.id)
          error.value = ''
        } catch (e) {
          if (version !== accountVersion) return
          error.value = actionErrorMessage(e, t('devices.errLoadListFailed'))
        } finally {
          if (version === accountVersion) {
            loaded.value = true
          }
        }
      } while (loadQueued && version === accountVersion)
    } finally {
      if (version === accountVersion) {
        loading.value = false
        loadInFlight = null
      }
    }
  }

  const load = (): Promise<void> => {
    if (machinesOff()) {
      machines.value = []
      error.value = ''
      loaded.value = true
      return Promise.resolve()
    }
    if (loadInFlight) {
      loadQueued = true
      return loadInFlight
    }
    const version = accountVersion
    const task = runLoad(version)
    loadInFlight = task
    return task
  }

  // Fallback poll used while waiting for local CLI pairing confirmation.
  // If polling discovers a newly paired device without a concurrent push event,
  // fan out to associated slices and other stores without re-fetching /api/machines.
  const pollMachines = async (): Promise<void> => {
    const version = accountVersion
    const prevIds = new Set(machines.value.map((m) => m.id))
    const prevEpoch = machinesEventEpoch
    await load()
    if (
      version !== accountVersion ||
      machinesEventEpoch !== prevEpoch ||
      !machines.value.some((m) => !prevIds.has(m.id))
    ) {
      return
    }
    suppressEventListReload = true
    try {
      notifyMachinesChanged({ resync: false })
    } finally {
      suppressEventListReload = false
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
      if (host.value && here.host && host.value.id === here.host.id) {
        patchRecordInPlace(host.value, here.host)
      } else {
        host.value = here.host
      }
      hostError.value = ''
    } catch (e) {
      if (version !== hostVersion) return
      hostError.value = actionErrorMessage(e, t('devices.errLoadHostFailed'))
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
    () =>
      (Boolean(hostId.value) && !machinesOff()) ||
      (sandboxLocked.value && capabilities.machinesEnabled),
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
      error.value = actionErrorMessage(e, t('devices.errRenameFailed'))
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
      error.value = actionErrorMessage(e, t('devices.errRevokeFailed'))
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
      pairError.value = t('devices.errCodeFormat')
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

  // --- the owner's default machine ---

  const readDefault = (afterDenial: boolean): Promise<void> => {
    // Defer background refreshes while a user write is in flight so a push never
    // clobbers the optimistic selection before the PUT settles.
    if (defaultWritesInFlight > 0) {
      if (!pendingDefaultReload) {
        let resolve!: () => void
        const promise = new Promise<void>((r) => {
          resolve = r
        })
        pendingDefaultReload = { afterDenial, promise, resolve }
      } else if (afterDenial) {
        pendingDefaultReload.afterDenial = true
      }
      return pendingDefaultReload.promise
    }
    const readVersion = ++defaultReadVersion
    defaultLoaded = true
    const run = (async () => {
      try {
        const {
          machineId,
          hostId: host,
          sandbox: hasSandbox,
          sandboxLocked: locked,
        } = await fetchDefaultMachine()
        if (readVersion !== defaultReadVersion) {
          return
        }
        defaultMount.value = { selected: machineId, synced: machineId }
        hostId.value = host
        sandboxLocked.value = locked === true
        sandbox.value = hasSandbox
        defaultError.value = ''
      } catch (e) {
        if (readVersion === defaultReadVersion) {
          defaultError.value = actionErrorMessage(e, t('devices.errLoadDefaultFailed'))
        }
      } finally {
        if (readVersion === defaultReadVersion) {
          defaultLoad = null
        }
      }
    })()
    defaultLoad = { promise: run, afterDenial }
    return run
  }

  const loadDefault = () => readDefault(false)

  // An earlier read may still report access. Only a read started after
  // the rejection can settle it, even when several tools fail together.
  const sandboxDenied = () => {
    if (defaultLoad) {
      if (defaultLoad.afterDenial) return
    } else if (pendingDefaultReload) {
      if (pendingDefaultReload.afterDenial) return
    } else if (sandboxLocked.value) {
      return
    }
    void readDefault(true)
  }

  const ensureDefaultLoaded = (refresh = false): Promise<void> | undefined => {
    if (defaultLoad) return defaultLoad.promise
    if (pendingDefaultReload) return pendingDefaultReload.promise
    if (refresh || !defaultLoaded) return loadDefault()
    return undefined
  }

  // Sets the owner's default machine ("" = none) now; on failure the choice
  // falls back to the last known default.
  const chooseDefault = async (machineId: string): Promise<void> => {
    const accVersion = accountVersion
    const writeVersion = ++defaultWriteVersion
    defaultReadVersion++
    defaultLoaded = true
    defaultLoad = null
    defaultWritesInFlight++
    defaultMount.value = { selected: machineId, synced: defaultMount.value.synced }
    defaultError.value = ''
    try {
      const current = await putDefaultMachine(machineId)
      if (accVersion === accountVersion && writeVersion === defaultWriteVersion) {
        defaultMount.value = { selected: current, synced: current }
      }
    } catch (e) {
      if (accVersion !== accountVersion || writeVersion !== defaultWriteVersion) return
      const last = defaultMount.value.synced
      defaultMount.value = { selected: last, synced: last }
      defaultError.value = mountErrorMessage(e)
    } finally {
      if (accVersion === accountVersion) {
        defaultWritesInFlight = Math.max(0, defaultWritesInFlight - 1)
        if (defaultWritesInFlight === 0 && pendingDefaultReload) {
          const deferred = pendingDefaultReload
          pendingDefaultReload = null
          void readDefault(deferred.afterDenial).finally(deferred.resolve)
        }
      }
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
  // server's own host. Unknown host status never defaults to online.
  const machineView = (id: string): { name: string; online: boolean } | undefined => {
    if (id && id === hostId.value) {
      return {
        name: host.value?.name || host.value?.hostname || t('devices.thisDevice'),
        online: host.value?.online ?? false,
      }
    }
    const m = machines.value.find((m) => m.id === id)
    return m && { name: m.name || m.hostname, online: m.online }
  }

  const branchEnv = createBranchEnvironmentState({
    defaultMachineId,
    sandbox,
    sandboxLocked,
    loaded,
    isDefaultLoaded: () => defaultLoaded,
    load,
    loadDefault,
    sandboxDenied,
    machineView,
    actionErrorMessage,
    mountErrorMessage,
    payloadErrorCode,
  })

  // Only the server's own host is shared between accounts.
  const reset = () => {
    accountVersion++
    loadInFlight = null
    loadQueued = false
    machines.value = []
    loading.value = false
    loaded.value = false
    error.value = ''
    resetPair()
    branchEnv.reset()
    defaultReadVersion++
    defaultWriteVersion++
    defaultWritesInFlight = 0
    if (pendingDefaultReload) {
      pendingDefaultReload.resolve()
      pendingDefaultReload = null
    }
    sandbox.value = null
    sandboxLocked.value = false
    defaultLoaded = false
    defaultLoad = null
    defaultMount.value = { selected: '', synced: '' }
    defaultError.value = ''
  }
  onScopeDispose(onAccountReset(reset), true)

  onScopeDispose(
    onMachinesChanged(({ resync }) => {
      const hostNeeded =
        pairing.value !== null || host.value !== null || Boolean(hostLoad) || Boolean(hostId.value)
      if (resync) {
        if (loaded.value || loading.value) void load()
        if (defaultLoaded || defaultLoad || pendingDefaultReload) void loadDefault()
        if (hostNeeded) void loadHost()
        return
      }
      if (!suppressEventListReload) {
        machinesEventEpoch += 1
        void load()
      }
      if (!machinesOff() || defaultLoaded) void loadDefault()
      if (hostNeeded) void loadHost()
    }),
    true
  )

  if (typeof window !== 'undefined') {
    const onWindowMachinesChanged = () => {
      notifyMachinesChanged({ resync: false })
    }
    window.addEventListener('mochy:machines-changed', onWindowMachinesChanged)
    onScopeDispose(() => {
      window.removeEventListener('mochy:machines-changed', onWindowMachinesChanged)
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
    defaultMachineId,
    defaultError,
    hostId,
    sandboxLocked,
    sandbox,
    firstPairBecomesDefault,
    choosesMount,
    load,
    pollMachines,
    rename,
    revoke,
    resetPair,
    previewPair,
    previewPairLink,
    confirmPair,
    loadDefault,
    ensureDefaultLoaded,
    sandboxDenied,
    chooseDefault,
    machineView,
    ...branchEnv,
  }
})

// Mount callbacks for the chat run loop. Chat never imports this feature: the
// application shell passes these to registerMachineMountHooks.
export const createMachineMountHooks = () => ({
  ensureDefaultLoaded: () => useMachineStore().ensureDefaultLoaded(),
  sandboxDenied: () => useMachineStore().sandboxDenied(),
  pendingMount: (id: string, isNew?: boolean) => useMachineStore().pendingMount(id, isNew),
  pendingInitialEnvironment: (draftId: string, locked: boolean) =>
    useMachineStore().pendingInitialEnvironment(draftId, locked),
  commitInitialEnvironment: (
    draftId: string,
    branchId: string,
    locked: boolean,
    env?: InitialTreeEnvironment
  ) => useMachineStore().commitInitialEnvironment(draftId, branchId, locked, env),
  resetDraftEnv: (draftId?: string | null) => useMachineStore().resetDraftEnv(draftId),
  markSynced: (id: string, machineId: string) => useMachineStore().markMountSynced(id, machineId),
  applyServerMount: (id: string, machineId: string) =>
    useMachineStore().applyServerMount(id, machineId),
  applyServerFocus: (id: string, focus: ServerEnvironmentFocus) =>
    useMachineStore().applyServerFocus(id, focus),
  markIsolated: (id: string) => useMachineStore().markIsolated(id),
})
