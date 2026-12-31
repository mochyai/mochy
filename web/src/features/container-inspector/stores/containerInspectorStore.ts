import { computed, onScopeDispose, readonly, ref } from 'vue'
import { defineStore, storeToRefs } from 'pinia'
import { t } from '@/shared/i18n'
import { onAccountReset } from '@/shared/lib/accountReset'
import { onMachinesChanged } from '@/shared/lib/machineEvents'
import { reconcileKeyedList } from '@/shared/lib/reconcileList'
import { usePreviewRevocations } from '@/shared/stores/previewRevocations'
import { localizeApiErrorMessage } from '@/shared/api/errorMessage'
import { normalizeApiError } from '@/shared/api/errors'
import { prepareExternalWindow } from '@/shared/services/externalLinks'
import {
  createEnvironment,
  createEnvironmentPreview,
  deleteEnvironment,
  fetchContainers,
  fetchEnvironmentPreviews,
  mintPreviewOpenTicket,
  parseWorldBusyError,
  renameEnvironment,
  revokePreview,
  sleepEnvironment,
  upgradeEnvironmentSpec,
  wakeEnvironment,
} from '../api/containerApi'
import {
  environmentTargetId,
  formatHoldReasons,
  isEphemeralSandbox,
  isPersistentWorkspace,
  isUserMachine,
  type ContainerDetail,
  type ContainerFileEntry,
  type CreateEnvironmentRequest,
  type CreatePreviewRequest,
  type PreviewGrant,
  type UpgradeEnvironmentSpecRequest,
} from '../types'

export type EnvironmentOperation = 'waking' | 'sleeping' | 'upgrading' | 'renaming' | 'deleting'

const formatEnvError = (error: unknown, fallback: string): string => {
  const busy = parseWorldBusyError(error)
  if (busy) {
    const reasons = formatHoldReasons(busy.activeHolds)
    return reasons ? t('env.busyWithReasons', { reasons }) : t('env.busyGeneric')
  }
  return localizeApiErrorMessage(error, fallback)
}

const sameEnv = (a: ContainerDetail, key: string): boolean => a.id === key || a.world_id === key

export const useContainerInspectorStore = defineStore('containerInspector', () => {
  const containers = ref<ContainerDetail[]>([])
  const containersPrimed = ref(false)
  const isLoading = ref(false)
  const expandedId = ref<string | null>(null)
  const selectedContainerId = ref<string | null>(null)
  const currentPath = ref('/')
  const parentPath = ref('/')
  const entries = ref<ContainerFileEntry[]>([])
  const nextCursor = ref('')
  const directoryTruncated = ref(false)
  const isFilesLoading = ref(false)
  const filesError = ref('')

  // Lifecycle & preview state
  const creating = ref(false)
  const globalError = ref('')
  const busyOps = ref<Record<string, EnvironmentOperation>>({})
  const envErrors = ref<Record<string, string>>({})
  const previewsByEnv = ref<Record<string, PreviewGrant[]>>({})
  const previewsLoading = ref<Record<string, boolean>>({})
  const previewErrors = ref<Record<string, string>>({})
  const openingPreviewId = ref<string | null>(null)
  const revokingPreviewId = ref<string | null>(null)
  const revocations = usePreviewRevocations()
  const { revokedPreviewIds } = storeToRefs(revocations)

  // Monotonic counters so an in-flight poll that started before a lifecycle
  // mutation (wake/sleep/upgrade/create/delete) never overwrites newer state.
  let accountEpoch = 0
  let mutationEpoch = 0
  let filesRequestGen = 0
  let loadInFlight: Promise<void> | null = null
  let loadQueued = false
  let activeViews = 0
  const previewLoadGenerations = new Map<string, number>()
  const previewMutationEpochs = new Map<string, number>()

  const retainEnvironmentView = (): (() => void) => {
    activeViews++
    let released = false
    return () => {
      if (released) return
      released = true
      activeViews = Math.max(0, activeViews - 1)
    }
  }

  const nextFilesRequestGeneration = () => ++filesRequestGen
  const isFilesRequestCurrent = (gen: number) => gen === filesRequestGen

  const bumpPreviewEpoch = (key?: string) => {
    if (key) {
      previewMutationEpochs.set(key, (previewMutationEpochs.get(key) ?? 0) + 1)
      return
    }
    const keys = new Set([...Object.keys(previewsByEnv.value), ...previewLoadGenerations.keys()])
    for (const k of keys) {
      previewMutationEpochs.set(k, (previewMutationEpochs.get(k) ?? 0) + 1)
    }
  }

  const activePreviews = computed(() =>
    Object.fromEntries(
      Object.entries(previewsByEnv.value).map(
        ([key, list]) => [key, list.filter((item) => !revokedPreviewIds.value[item.id])] as const
      )
    )
  )

  const userMachines = computed(() => containers.value.filter(isUserMachine))
  const persistentWorkspaces = computed(() =>
    containers.value
      .filter(isPersistentWorkspace)
      .slice()
      .sort((a, b) => {
        if (Boolean(a.is_default) !== Boolean(b.is_default)) return a.is_default ? -1 : 1
        return (a.created || 0) - (b.created || 0)
      })
  )
  const ephemeralSandboxes = computed(() =>
    containers.value
      .filter(isEphemeralSandbox)
      .slice()
      .sort((a, b) => (b.created || 0) - (a.created || 0))
  )

  const setBusy = (key: string, op: EnvironmentOperation | null) => {
    const next = { ...busyOps.value }
    if (op) next[key] = op
    else delete next[key]
    busyOps.value = next
  }

  const setEnvError = (key: string, message: string) => {
    const next = { ...envErrors.value }
    if (message) next[key] = message
    else delete next[key]
    envErrors.value = next
  }

  const upsertContainer = (detail: ContainerDetail) => {
    mutationEpoch++
    const idx = containers.value.findIndex(
      (item) =>
        item.id === detail.id || (Boolean(detail.world_id) && item.world_id === detail.world_id)
    )
    if (idx >= 0) {
      const next = [...containers.value]
      next[idx] = detail
      containers.value = next
    } else {
      containers.value = [...containers.value, detail]
    }
  }

  const removeContainer = (key: string) => {
    mutationEpoch++
    containers.value = containers.value.filter((item) => !sameEnv(item, key))
    if (expandedId.value && !containers.value.some((c) => c.id === expandedId.value)) {
      expandedId.value = null
    }
    const selected = selectedContainerId.value
    if (selected && !containers.value.some((c) => sameEnv(c, selected))) {
      selectedContainerId.value = null
    }
  }

  const runLoadContainers = async (acc: number): Promise<void> => {
    isLoading.value = true
    try {
      do {
        loadQueued = false
        const epoch = mutationEpoch
        try {
          const list = await fetchContainers()
          if (acc !== accountEpoch || epoch !== mutationEpoch) continue
          containers.value = reconcileKeyedList(containers.value, list, (c) =>
            environmentTargetId(c)
          )
          globalError.value = ''
          containersPrimed.value = true
        } catch (e) {
          if (acc !== accountEpoch || epoch !== mutationEpoch) continue
          globalError.value = formatEnvError(e, t('env.errLoadList'))
        }
      } while (loadQueued && acc === accountEpoch)
    } finally {
      if (acc === accountEpoch) {
        isLoading.value = false
        loadInFlight = null
      }
    }
  }

  const loadContainers = (): Promise<void> => {
    if (loadInFlight) {
      loadQueued = true
      return loadInFlight
    }
    const acc = accountEpoch
    const task = runLoadContainers(acc)
    loadInFlight = task
    return task
  }

  const createIsolated = async (
    req: Omit<CreateEnvironmentRequest, 'trust' | 'persistent'> = {}
  ): Promise<ContainerDetail | null> => {
    const acc = accountEpoch
    mutationEpoch++
    creating.value = true
    globalError.value = ''
    try {
      const created = await createEnvironment({
        ...req,
        trust: 'isolated',
        persistent: false,
      })
      if (acc !== accountEpoch) return null
      upsertContainer(created)
      return created
    } catch (e) {
      if (acc === accountEpoch) globalError.value = formatEnvError(e, t('env.errCreateIsolated'))
      return null
    } finally {
      if (acc === accountEpoch) creating.value = false
    }
  }

  const createWorkspace = async (
    req: Omit<CreateEnvironmentRequest, 'trust' | 'persistent'> = {}
  ) => {
    const acc = accountEpoch
    mutationEpoch++
    creating.value = true
    globalError.value = ''
    try {
      const hasExisting = persistentWorkspaces.value.length > 0
      const created = await createEnvironment({
        ...req,
        trust: 'personal',
        persistent: true,
        confirm_additional_persistent: req.confirm_additional_persistent ?? hasExisting,
      })
      if (acc !== accountEpoch) return { ok: false, code: undefined } as const
      upsertContainer(created)
      return { ok: true, created } as const
    } catch (e) {
      if (acc === accountEpoch) globalError.value = formatEnvError(e, t('env.errCreateWorkspace'))
      return { ok: false, code: normalizeApiError(e).code } as const
    } finally {
      if (acc === accountEpoch) creating.value = false
    }
  }

  const createAdditionalPersistent = async (
    req: Omit<
      CreateEnvironmentRequest,
      'trust' | 'persistent' | 'confirm_additional_persistent'
    > = {}
  ): Promise<ContainerDetail | null> => {
    const acc = accountEpoch
    mutationEpoch++
    creating.value = true
    globalError.value = ''
    try {
      const created = await createEnvironment({
        ...req,
        trust: 'personal',
        persistent: true,
        confirm_additional_persistent: true,
      })
      if (acc !== accountEpoch) return null
      upsertContainer(created)
      return created
    } catch (e) {
      if (acc === accountEpoch) globalError.value = formatEnvError(e, t('env.errCreateAdditional'))
      return null
    } finally {
      if (acc === accountEpoch) creating.value = false
    }
  }

  const rename = async (
    envOrId: ContainerDetail | string,
    name: string
  ): Promise<ContainerDetail | null> => {
    const trimmed = name.trim()
    if (!trimmed) return null
    const key = typeof envOrId === 'string' ? envOrId : environmentTargetId(envOrId)
    const acc = accountEpoch
    mutationEpoch++
    setBusy(key, 'renaming')
    setEnvError(key, '')
    try {
      const updated = await renameEnvironment(key, { name: trimmed })
      if (acc !== accountEpoch) return null
      upsertContainer(updated)
      return updated
    } catch (e) {
      if (acc === accountEpoch) setEnvError(key, formatEnvError(e, t('env.errRename')))
      return null
    } finally {
      if (acc === accountEpoch) setBusy(key, null)
    }
  }

  const wake = async (envOrId: ContainerDetail | string): Promise<ContainerDetail | null> => {
    const key = typeof envOrId === 'string' ? envOrId : environmentTargetId(envOrId)
    const acc = accountEpoch
    mutationEpoch++
    setBusy(key, 'waking')
    setEnvError(key, '')
    try {
      const updated = await wakeEnvironment(key)
      if (acc !== accountEpoch) return null
      upsertContainer(updated)
      return updated
    } catch (e) {
      if (acc === accountEpoch) setEnvError(key, formatEnvError(e, t('env.errWake')))
      return null
    } finally {
      if (acc === accountEpoch) setBusy(key, null)
    }
  }

  const sleep = async (envOrId: ContainerDetail | string): Promise<ContainerDetail | null> => {
    const key = typeof envOrId === 'string' ? envOrId : environmentTargetId(envOrId)
    const acc = accountEpoch
    mutationEpoch++
    setBusy(key, 'sleeping')
    setEnvError(key, '')
    try {
      const updated = await sleepEnvironment(key)
      if (acc !== accountEpoch) return null
      upsertContainer(updated)
      return updated
    } catch (e) {
      if (acc === accountEpoch) setEnvError(key, formatEnvError(e, t('env.errSleep')))
      return null
    } finally {
      if (acc === accountEpoch) setBusy(key, null)
    }
  }

  const upgradeSpec = async (
    envOrId: ContainerDetail | string,
    req: UpgradeEnvironmentSpecRequest
  ): Promise<ContainerDetail | null> => {
    const key = typeof envOrId === 'string' ? envOrId : environmentTargetId(envOrId)
    const acc = accountEpoch
    mutationEpoch++
    setBusy(key, 'upgrading')
    setEnvError(key, '')
    try {
      const updated = await upgradeEnvironmentSpec(key, req)
      if (acc !== accountEpoch) return null
      upsertContainer(updated)
      return updated
    } catch (e) {
      if (acc === accountEpoch) setEnvError(key, formatEnvError(e, t('env.errUpgradeSpec')))
      return null
    } finally {
      if (acc === accountEpoch) setBusy(key, null)
    }
  }

  const remove = async (envOrId: ContainerDetail | string): Promise<boolean> => {
    const key = typeof envOrId === 'string' ? envOrId : environmentTargetId(envOrId)
    const acc = accountEpoch
    mutationEpoch++
    setBusy(key, 'deleting')
    setEnvError(key, '')
    try {
      await deleteEnvironment(key)
      if (acc !== accountEpoch) return false
      removeContainer(key)
      return true
    } catch (e) {
      if (acc === accountEpoch) setEnvError(key, formatEnvError(e, t('env.errDestroy')))
      return false
    } finally {
      if (acc === accountEpoch) setBusy(key, null)
    }
  }

  const loadPreviews = async (envOrId: ContainerDetail | string): Promise<PreviewGrant[]> => {
    const key = typeof envOrId === 'string' ? envOrId : environmentTargetId(envOrId)
    const gen = (previewLoadGenerations.get(key) ?? 0) + 1
    previewLoadGenerations.set(key, gen)
    const epoch = previewMutationEpochs.get(key) ?? 0
    previewsLoading.value = { ...previewsLoading.value, [key]: true }
    previewErrors.value = { ...previewErrors.value, [key]: '' }
    try {
      const list =
        typeof envOrId !== 'string' && isUserMachine(envOrId)
          ? await fetchEnvironmentPreviews(key, true)
          : await fetchEnvironmentPreviews(key)
      if (
        previewLoadGenerations.get(key) !== gen ||
        (previewMutationEpochs.get(key) ?? 0) !== epoch
      ) {
        return activePreviews.value[key] ?? []
      }
      previewsByEnv.value = { ...previewsByEnv.value, [key]: list }
      return activePreviews.value[key] ?? []
    } catch (e) {
      if (
        previewLoadGenerations.get(key) === gen &&
        (previewMutationEpochs.get(key) ?? 0) === epoch
      ) {
        previewErrors.value = {
          ...previewErrors.value,
          [key]: formatEnvError(e, t('env.errLoadPreviews')),
        }
      }
      return []
    } finally {
      if (previewLoadGenerations.get(key) === gen) {
        previewsLoading.value = { ...previewsLoading.value, [key]: false }
      }
    }
  }

  const createPreview = async (
    envOrId: ContainerDetail | string,
    req: CreatePreviewRequest
  ): Promise<PreviewGrant | null> => {
    const key = typeof envOrId === 'string' ? envOrId : environmentTargetId(envOrId)
    const acc = accountEpoch
    bumpPreviewEpoch(key)
    previewErrors.value = { ...previewErrors.value, [key]: '' }
    try {
      const grant = await createEnvironmentPreview(key, req)
      if (acc !== accountEpoch) return null
      bumpPreviewEpoch(key)
      const current = (previewsByEnv.value[key] ?? []).filter((item) => item.id !== grant.id)
      previewsByEnv.value = { ...previewsByEnv.value, [key]: [grant, ...current] }
      return grant
    } catch (e) {
      if (acc === accountEpoch) {
        previewErrors.value = {
          ...previewErrors.value,
          [key]: formatEnvError(e, t('env.errCreatePreview')),
        }
      }
      return null
    }
  }

  const openPreview = async (
    previewId: string,
    envKey?: string
  ): Promise<{ ok: boolean; error?: string }> => {
    const targetWindow = prepareExternalWindow()
    openingPreviewId.value = previewId
    try {
      const ticket = await mintPreviewOpenTicket(previewId)
      await targetWindow.navigate(ticket.url)
      return { ok: true }
    } catch (e) {
      targetWindow.close()
      if (normalizeApiError(e).status === 410) {
        bumpPreviewEpoch(envKey)
        revocations.markInactive(previewId)
      }
      return { ok: false, error: formatEnvError(e, t('env.errOpenPreview')) }
    } finally {
      if (openingPreviewId.value === previewId) openingPreviewId.value = null
    }
  }

  const revokePreviewById = async (
    previewId: string,
    envKey?: string
  ): Promise<{ ok: boolean; error?: string }> => {
    bumpPreviewEpoch(envKey)
    revokingPreviewId.value = previewId
    try {
      await revokePreview(previewId)
      bumpPreviewEpoch(envKey)
      revocations.markInactive(previewId)
      return { ok: true }
    } catch (e) {
      if (normalizeApiError(e).status === 410) {
        bumpPreviewEpoch(envKey)
        revocations.markInactive(previewId)
        return { ok: true }
      }
      return { ok: false, error: formatEnvError(e, t('env.errRevokePreview')) }
    } finally {
      if (revokingPreviewId.value === previewId) revokingPreviewId.value = null
    }
  }

  const reset = () => {
    accountEpoch++
    mutationEpoch++
    filesRequestGen++
    loadInFlight = null
    loadQueued = false
    bumpPreviewEpoch()
    previewLoadGenerations.clear()
    previewMutationEpochs.clear()
    containers.value = []
    containersPrimed.value = false
    isLoading.value = false
    expandedId.value = null
    selectedContainerId.value = null
    currentPath.value = '/'
    parentPath.value = '/'
    entries.value = []
    nextCursor.value = ''
    directoryTruncated.value = false
    isFilesLoading.value = false
    filesError.value = ''
    creating.value = false
    globalError.value = ''
    busyOps.value = {}
    envErrors.value = {}
    previewsByEnv.value = {}
    previewsLoading.value = {}
    previewErrors.value = {}
    openingPreviewId.value = null
    revokingPreviewId.value = null
  }
  onScopeDispose(onAccountReset(reset), true)

  onScopeDispose(
    onMachinesChanged(() => {
      if (
        containersPrimed.value ||
        isLoading.value ||
        containers.value.length > 0 ||
        activeViews > 0
      ) {
        void loadContainers()
      }
    }),
    true
  )

  return {
    containers,
    containersPrimed: readonly(containersPrimed),
    userMachines,
    persistentWorkspaces,
    ephemeralSandboxes,
    isLoading,
    retainEnvironmentView,
    expandedId,
    selectedContainerId,
    currentPath,
    parentPath,
    entries,
    nextCursor,
    directoryTruncated,
    isFilesLoading,
    filesError,
    nextFilesRequestGeneration,
    isFilesRequestCurrent,
    creating,
    globalError,
    busyOps,
    envErrors,
    previewsByEnv: activePreviews,
    previewsLoading,
    previewErrors,
    openingPreviewId,
    revokingPreviewId,
    revokedPreviewIds,
    loadContainers,
    upsertContainer,
    removeContainer,
    createIsolated,
    createWorkspace,
    createAdditionalPersistent,
    rename,
    wake,
    sleep,
    upgradeSpec,
    remove,
    loadPreviews,
    createPreview,
    openPreview,
    revokePreviewById,
    removePreviewFromState: revocations.markInactive,
    reset,
  }
})
