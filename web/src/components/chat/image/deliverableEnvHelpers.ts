import { computed, watch } from 'vue'
import { isAuthEnabled } from '@/shared/api/base'
import { localizeApiErrorCode } from '@/shared/api/errorMessage'
import { normalizeApiError } from '@/shared/api/errors'
import { t } from '@/shared/i18n'
import { isEphemeralConversationId } from '@/shared/utils/conversationId'
import { useAuthStore } from '@/features/auth'
import {
  environmentDisplayName,
  environmentTargetId,
  isEphemeralSandbox,
  isRunningState,
  isStoppedState,
  useContainerInspectorStore,
  type ContainerDetail,
} from '@/features/container-inspector'
import { useMachineStore } from '@/features/machines'

/** File Space single-file upload limit (100 MiB) enforced before buffering an environment file. */
export const MAX_ENV_SAVE_BYTES = 100 * 1024 * 1024

export type FocusEnvStatus = 'online' | 'loading' | 'sleeping' | 'offline' | 'unavailable'

export interface ActiveFocusEnv {
  envId: string
  name: string
  workDir: string
  isMachine: boolean
  status: FocusEnvStatus
}

export function isEnvContainersLoaded(
  containerStore: ReturnType<typeof useContainerInspectorStore>
): boolean {
  if (containerStore.isLoading) return false
  return containerStore.containersPrimed || containerStore.containers.length > 0
}

/**
 * Triggers a deduped read-only `GET /api/environments` load when containers have not been
 * fetched yet (e.g. cold chat open). Single-flight deduplication and `containersPrimed`
 * ownership live exclusively in `containerInspectorStore`.
 */
export function ensureEnvContainersLoaded(
  containerStore: ReturnType<typeof useContainerInspectorStore>
): void {
  if (isEnvContainersLoaded(containerStore) || containerStore.isLoading) {
    return
  }
  void containerStore.loadContainers()
}

/**
 * Shared reactive focus-environment resolver. Only runs the lazy `loadContainers`
 * warmup watcher when `enabled()` returns true so plain-text messages stay idle.
 */
export function useActiveFocusEnv(
  branchId: () => string | null | undefined,
  enabled: () => boolean = () => true
) {
  const authStore = useAuthStore()
  const machineStore = useMachineStore()
  const containerStore = useContainerInspectorStore()

  const unauthView = computed(() => isUnauthenticatedView(authStore))
  const focusEnv = computed(() =>
    unauthView.value
      ? null
      : resolveActiveFocusEnv(branchId(), machineStore, containerStore, {
          containersLoaded: isEnvContainersLoaded(containerStore),
        })
  )

  watch(
    () => (enabled() && !unauthView.value ? focusEnv.value?.status : undefined),
    (status) => {
      if (status === 'loading') {
        ensureEnvContainersLoaded(containerStore)
      }
    },
    { immediate: true }
  )

  return { focusEnv, unauthView }
}

export function envStatusLabel(status: FocusEnvStatus | undefined): string {
  if (status === 'loading') return t('deliverable.envChecking')
  if (status === 'offline') return t('deliverable.envOffline')
  if (status === 'sleeping') return t('deliverable.envSleeping')
  return t('deliverable.envUnavailable')
}

export function isUnauthenticatedView(authStore: ReturnType<typeof useAuthStore>): boolean {
  if (!isAuthEnabled) return false
  return !authStore.isLoading && !authStore.isAuthenticated
}

function envWorkDir(
  env: Pick<ContainerDetail, 'kind' | 'work_dir' | 'lifecycle' | 'trust' | 'tier' | 'persistent'>
): string {
  if (env.kind === 'user_machine') {
    const dir = env.work_dir?.replaceAll('\\', '/') || '/'
    return dir.startsWith('/') ? dir : `/${dir}`
  }
  if (env.work_dir?.trim()) return env.work_dir.trim()
  return isEphemeralSandbox(env) ? '/tmp/work' : '/workspace'
}

function resolveMachineFocusStatus(params: {
  machineId: string
  env: ContainerDetail | undefined
  machineStore: ReturnType<typeof useMachineStore>
  containerStore: ReturnType<typeof useContainerInspectorStore>
  containersLoaded: boolean
  unloadedStatus: FocusEnvStatus
  missingEnvStatus: 'offline' | 'unavailable'
}): FocusEnvStatus {
  const {
    machineId,
    env,
    machineStore,
    containerStore,
    containersLoaded,
    unloadedStatus,
    missingEnvStatus,
  } = params
  const isHost = Boolean(machineId && machineId === machineStore.hostId)
  const view = machineStore.machineView(machineId)
  const hostKnown = isHost && (machineStore.host !== null || machineStore.pairing !== null)
  const machineKnown = isHost ? hostKnown : machineStore.loaded

  // Authoritative offline or confirmed-missing device status always wins over stale env cache.
  if (isHost ? hostKnown && !view?.online : Boolean(view && !view.online)) {
    return 'offline'
  }
  if (!isHost && machineStore.loaded && !view) {
    return 'offline'
  }
  if (env) {
    if (isRunningState(env.state)) {
      return 'online'
    }
    if (containerStore.isLoading && (!machineKnown || Boolean(view?.online))) {
      return 'loading'
    }
    return 'offline'
  }
  return containersLoaded ? missingEnvStatus : unloadedStatus
}

/**
 * Resolves the active focus execution environment for `branchId` by composing
 * `machineStore` + `containerInspectorStore`. Never falls back blindly to
 * `mountedMachineIds[0]` and never probes or wakes sleeping sandboxes.
 */
export function resolveActiveFocusEnv(
  branchId: string | null | undefined,
  machineStore: ReturnType<typeof useMachineStore>,
  containerStore: ReturnType<typeof useContainerInspectorStore>,
  options?: { containersLoaded?: boolean }
): ActiveFocusEnv | null {
  if (!branchId || isEphemeralConversationId(branchId)) return null
  const branchEnv = machineStore.branchEnvOf(branchId)
  const containers = containerStore.containers
  const containersLoaded = options?.containersLoaded ?? isEnvContainersLoaded(containerStore)
  const unloadedStatus: FocusEnvStatus =
    containerStore.isLoading || !containerStore.globalError ? 'loading' : 'unavailable'

  if (branchEnv.focusKind === 'machine' || Boolean(branchEnv.focusMachineId)) {
    const machineId = branchEnv.focusMachineId
    if (!machineId) return null
    const env = containers.find((c) => c.id === machineId || c.world_id === machineId)
    const view = machineStore.machineView(machineId)
    const status = resolveMachineFocusStatus({
      machineId,
      env,
      machineStore,
      containerStore,
      containersLoaded,
      unloadedStatus,
      missingEnvStatus: 'offline',
    })
    const name = env
      ? environmentDisplayName(env)
      : branchEnv.focusName || view?.name || t('session.panel.personalComputer')
    return {
      envId: env ? environmentTargetId(env) : machineId,
      name,
      workDir: env ? envWorkDir(env) : '/',
      isMachine: true,
      status,
    }
  }

  if (
    branchEnv.focusKind === 'sandbox' ||
    Boolean(branchEnv.focusEnvironmentId || branchEnv.focusWorldId)
  ) {
    const targetId = branchEnv.focusWorldId || branchEnv.focusEnvironmentId
    const env = containers.find(
      (c) =>
        (Boolean(branchEnv.focusEnvironmentId) &&
          (c.id === branchEnv.focusEnvironmentId || c.world_id === branchEnv.focusEnvironmentId)) ||
        (Boolean(branchEnv.focusWorldId) &&
          (c.world_id === branchEnv.focusWorldId || c.id === branchEnv.focusWorldId))
    )
    if (env) {
      const status: FocusEnvStatus = isRunningState(env.state)
        ? 'online'
        : isStoppedState(env.state)
          ? 'sleeping'
          : 'unavailable'
      return {
        envId: environmentTargetId(env),
        name: branchEnv.focusName || environmentDisplayName(env),
        workDir: envWorkDir(env),
        isMachine: false,
        status,
      }
    }
    if (!targetId) return null
    return {
      envId: targetId,
      name: branchEnv.focusName || t('env.workspaceDefaultName'),
      workDir: '/workspace',
      isMachine: false,
      status: containersLoaded ? 'sleeping' : unloadedStatus,
    }
  }

  // Desktop single-host deployment with no explicit branch focus yet.
  if (
    branchEnv.focusKind === '' &&
    !branchEnv.envLocked &&
    machineStore.hostId &&
    machineStore.sandbox === false &&
    machineStore.machines.length === 0
  ) {
    const env = containers.find(
      (c) => c.id === machineStore.hostId || c.world_id === machineStore.hostId
    )
    const status = resolveMachineFocusStatus({
      machineId: machineStore.hostId,
      env,
      machineStore,
      containerStore,
      containersLoaded,
      unloadedStatus,
      missingEnvStatus: 'unavailable',
    })
    return {
      envId: env ? environmentTargetId(env) : machineStore.hostId,
      name: env ? environmentDisplayName(env) : t('devices.thisDevice'),
      workDir: env ? envWorkDir(env) : '/',
      isMachine: true,
      status,
    }
  }

  return null
}

/** Differentiates environment file HTTP errors into explicit user-facing messages. */
export function formatEnvFileError(error: unknown, fallback: string): string {
  const normalized = normalizeApiError(error, fallback)
  if (normalized.kind === 'network' || normalized.kind === 'timeout') {
    return t('apiError.network')
  }
  const causeCode =
    normalized.cause && typeof normalized.cause === 'object'
      ? (normalized.cause as { error?: unknown }).error
      : undefined
  const code = (typeof causeCode === 'string' && causeCode) || normalized.code || ''
  if (code) {
    const localized = localizeApiErrorCode(code, normalized.message)
    if (localized) return localized
  }
  if (normalized.status === 404) return t('apiError.file_not_found')
  if (normalized.status === 409) return t('deliverable.envSleeping')
  if (normalized.status === 413) return t('apiError.preview_too_large')
  if (normalized.status === 415) return t('apiError.unsupported_preview_type')
  if (normalized.status === 501) return t('apiError.file_browser_unavailable')
  return normalized.message || fallback
}
