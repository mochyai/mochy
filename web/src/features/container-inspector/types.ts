import { t } from '@/shared/i18n'
import { formatWorldDisplayName } from '@/shared/utils/worldName'

export type EnvironmentKind = 'container' | 'user_machine'
export type EnvironmentTrust = 'personal' | 'isolated'
export type EnvironmentTier = 'primary' | 'persistent' | 'isolated' | (string & {})
export type EnvironmentLifecycle = 'persistent_workspace' | 'ephemeral_sandbox'
export type EnvironmentProfile = 'default' | 'heavy' | (string & {})
export type EnvironmentCapabilityTier = 'standard' | 'elevated' | (string & {})
export type EnvironmentHoldKind =
  | 'run'
  | 'bg_exec'
  | 'monitor_stream'
  | 'monitor_clock'
  | 'terminal'
  | 'preview_ws'
  | 'io'
  | (string & {})

export interface ContainerInfo {
  id: string
  world_id?: string
  // Absent on older backends, which only list Docker containers.
  kind?: EnvironmentKind
  lifecycle?: EnvironmentLifecycle
  trust?: EnvironmentTrust
  tier?: EnvironmentTier
  persistent?: boolean
  is_default?: boolean
  cpu_cores?: number
  memory_bytes?: number
  machine_preview?: boolean
  profile?: EnvironmentProfile
  capability_tier?: EnvironmentCapabilityTier
  image: string
  // 'running' | 'stopped' | 'exited' | …; user machines report 'running' (online) or 'offline'.
  state: string
  status: string
  created: number
  last_active_at?: number
  stopped_at?: number
  reclaim_at?: number
  idle_timeout_sec?: number
  idle_sleep_at?: number
  stopped_retention_sec?: number
  auto_destroy_at?: number
  never_auto_destroy?: boolean
  source_tree_id?: string
  source_branch_id?: string
  source_title?: string
  startup_cmd?: string
  available_tiers?: string[]
  active_holds?: EnvironmentHoldKind[]
  can_upgrade_spec?: boolean
  name?: string
  os?: string
  arch?: string
  hostname?: string
}

export const isUserMachine = (env: Pick<ContainerInfo, 'kind'>): boolean =>
  env.kind === 'user_machine'

export const isIsolatedEnvironment = (
  env: Pick<ContainerInfo, 'kind' | 'lifecycle' | 'trust' | 'tier'>
): boolean =>
  !isUserMachine(env) &&
  (env.lifecycle === 'ephemeral_sandbox' ||
    (!env.lifecycle && (env.trust === 'isolated' || env.tier === 'isolated')))

export const isEphemeralSandbox = (
  env: Pick<ContainerInfo, 'kind' | 'lifecycle' | 'trust' | 'tier' | 'persistent'>
): boolean =>
  !isUserMachine(env) &&
  (env.lifecycle === 'ephemeral_sandbox' ||
    (!env.lifecycle &&
      (env.trust === 'isolated' || env.tier === 'isolated' || env.persistent === false)))

export const isPersistentWorkspace = (
  env: Pick<ContainerInfo, 'kind' | 'lifecycle' | 'trust' | 'tier' | 'persistent'>
): boolean => !isUserMachine(env) && !isEphemeralSandbox(env)

export const isPrimaryPersistentEnvironment = (
  env: Pick<ContainerInfo, 'kind' | 'lifecycle' | 'trust' | 'tier' | 'persistent' | 'is_default'>
): boolean =>
  !isUserMachine(env) &&
  !isIsolatedEnvironment(env) &&
  (env.tier === 'primary' || (Boolean(env.persistent) && Boolean(env.is_default)))

export const isOtherPersistentEnvironment = (
  env: Pick<ContainerInfo, 'kind' | 'lifecycle' | 'trust' | 'tier' | 'persistent' | 'is_default'>
): boolean =>
  !isUserMachine(env) && !isIsolatedEnvironment(env) && !isPrimaryPersistentEnvironment(env)

/** Preferred backend path identifier: immutable world_id when available, else container id. */
export const environmentTargetId = (env: Pick<ContainerInfo, 'id' | 'world_id'>): string =>
  env.world_id || env.id

export const environmentDisplayName = (
  env: Pick<
    ContainerInfo,
    | 'id'
    | 'kind'
    | 'lifecycle'
    | 'trust'
    | 'tier'
    | 'persistent'
    | 'is_default'
    | 'name'
    | 'hostname'
    | 'source_title'
  >
): string => {
  const named = env.name?.trim()
  if (named) return formatWorldDisplayName(named)
  if (isUserMachine(env)) return env.hostname?.trim() || env.id.slice(0, 8)
  if (isEphemeralSandbox(env)) {
    const title = env.source_title?.trim()
    return title ? t('env.ephemeralSandboxNamed', { title }) : t('env.ephemeralSandboxName')
  }
  return env.is_default
    ? t('env.workspaceDefaultName')
    : t('env.workspaceShortName', { id: env.id.slice(0, 6) })
}

export const isRunningState = (state: string | undefined): boolean => state === 'running'

/** Docker uses 'stopped'/'exited'; E2B microVMs report 'paused' when hibernated. */
export const isStoppedState = (state: string | undefined): boolean =>
  state === 'stopped' || state === 'exited' || state === 'paused'

export interface ContainerDetail extends ContainerInfo {
  work_dir: string
  network_mode: string
  owner_id?: string
  tree_id?: string
}

export interface CreateEnvironmentRequest {
  name?: string
  trust?: EnvironmentTrust
  persistent?: boolean
  confirm_additional_persistent?: boolean
  profile?: string
  capability_tier?: string
  image?: string
  startup_cmd?: string
}

export interface RenameEnvironmentRequest {
  name: string
}

export interface UploadEnvironmentFileResponse {
  meta: {
    name: string
    path: string
    size: number
    content_type: string
  }
  message: string
}

export interface UpgradeEnvironmentSpecRequest {
  profile?: string
  capability_tier?: string
  image?: string
  startup_cmd?: string
}

export interface PreviewGrant {
  id: string
  target_kind: 'sandbox' | 'local_host' | (string & {})
  world_id?: string
  machine_id?: string
  port: number
  initial_path: string
  title?: string
  expires_at: string
  created_at: string
}

export interface CreatePreviewRequest {
  target_kind?: 'sandbox' | 'local_host'
  world_id?: string
  machine_id?: string
  port: number
  initial_path?: string
  title?: string
  ttl_seconds?: number
}

export interface OpenTicketResult {
  url: string
  expires_at: string
}

export interface ContainerFileEntry {
  name: string
  path: string
  is_dir: boolean
  size: number
  modified_at: string
  content_type: string
  preview_kind: string
  previewable: boolean
}

export interface ContainerFileListResponse {
  current_path: string
  parent_path: string
  entries: ContainerFileEntry[]
  next_cursor: string
  truncated: boolean
}

export const HOLD_KIND_LABELS: Record<string, string> = {
  get run() {
    return t('env.holdRun')
  },
  get bg_exec() {
    return t('env.holdBgExec')
  },
  get monitor_stream() {
    return t('env.holdMonitorStream')
  },
  get monitor_clock() {
    return t('env.holdMonitorClock')
  },
  get terminal() {
    return t('env.holdTerminal')
  },
  get preview_ws() {
    return t('env.holdPreviewWs')
  },
  get io() {
    return t('env.holdIo')
  },
}

export const formatHoldReason = (hold: string): string => HOLD_KIND_LABELS[hold] ?? hold

export const formatHoldReasons = (holds: readonly string[] | undefined): string => {
  if (!holds?.length) return ''
  return [...new Set(holds)].map(formatHoldReason).join(t('common.listSep'))
}
