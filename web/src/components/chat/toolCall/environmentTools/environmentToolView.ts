import { t } from '@/shared/i18n'
import { formatWorldDisplayName } from '@/shared/utils/worldName'
import { getStringField, isPlainObject } from '../toolCallFormat'
import { buildPreviewToolView, type FriendlyPreviewView } from './previewToolView'
export { buildPreviewToolView, type FriendlyPreviewView } from './previewToolView'

export type EnvironmentToolView =
  | FriendlyEnvironmentView
  | FriendlyEnvironmentListView
  | FriendlyPreviewView

// '' when the backend states nothing (containers, or a machine seen through use_environment).
export type FriendlyEnvironmentState = 'offline' | 'mounted' | 'unmounted' | ''

export interface FriendlyEnvironmentInfo {
  id: string
  isMachine: boolean
  name: string
  // os/arch for a machine, image for a container.
  platform: string
  workDir: string
  state: FriendlyEnvironmentState
}

export interface FriendlyEnvironmentView {
  kind: 'environment'
  displayName: string
  // A switch names its target; a create learns its id from the result.
  environmentId: string
  isMachine: boolean
  info: FriendlyEnvironmentInfo | null
}

export interface FriendlyEnvironmentListView {
  kind: 'environment-list'
  displayName: string
  environmentId: string
  currentId?: string
  allSessions: boolean
  environments: FriendlyEnvironmentInfo[]
  hasResult: boolean
}

export const ENVIRONMENT_LIST_TOOL_NAME = 'query_environments'
export const ENVIRONMENT_TOOL_NAME = 'use_environment'
// The backend's MachineIDPrefix: tells a machine from a container before the result.
const MACHINE_ID_PREFIX = 'm-'

// One EnvironmentInfo {id, type, work_dir, meta} (or legacy {ID, Kind, WorkDir, Meta}).
// A machine's meta carries status ("online"/"offline") and mounted ("true"/"false") when listed.
function buildEnvironmentInfo(info: Record<string, unknown>): FriendlyEnvironmentInfo {
  const rawMeta = isPlainObject(info.meta) ? info.meta : isPlainObject(info.Meta) ? info.Meta : {}
  const envType = getStringField(info, ['type', 'Type', 'Kind'])
  const isMachine = envType === 'user_machine'
  const mounted = getStringField(rawMeta, ['mounted'])
  let state: FriendlyEnvironmentState = ''
  if (isMachine && getStringField(rawMeta, ['status']) === 'offline') state = 'offline'
  else if (isMachine && mounted) state = mounted === 'true' ? 'mounted' : 'unmounted'
  const rawName = getStringField(rawMeta, ['name'])
  return {
    id: getStringField(info, ['id', 'ID']),
    isMachine,
    name: isMachine ? rawName : formatWorldDisplayName(rawName),
    platform: isMachine
      ? [getStringField(rawMeta, ['os']), getStringField(rawMeta, ['arch'])]
          .filter(Boolean)
          .join('/')
      : getStringField(rawMeta, ['image']),
    workDir: getStringField(info, ['work_dir', 'WorkDir']),
    state,
  }
}

// Result is {environment_id, info: EnvironmentInfo}, or {error}.
export function buildEnvironmentView(
  parsedArgs: unknown,
  parsedResult: unknown
): FriendlyEnvironmentView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const result = isPlainObject(parsedResult) ? parsedResult : {}
  const info = isPlainObject(result.info) ? buildEnvironmentInfo(result.info) : null
  const environmentId =
    getStringField(result, ['environment_id']) || getStringField(args, ['environment_id'])
  return {
    kind: 'environment',
    displayName: args.action === 'create' ? t('tools.name.envCreate') : t('tools.name.envSwitch'),
    environmentId,
    isMachine: info ? info.isMachine : environmentId.startsWith(MACHINE_ID_PREFIX),
    info,
  }
}

// Result is {environments: EnvironmentInfo[], count}, or {error}.
export function buildEnvironmentListView(
  parsedArgs: unknown,
  parsedResult: unknown
): FriendlyEnvironmentListView {
  const args = isPlainObject(parsedArgs) ? parsedArgs : {}
  const list =
    isPlainObject(parsedResult) && Array.isArray(parsedResult.environments)
      ? parsedResult.environments
      : null
  return {
    kind: 'environment-list',
    displayName: t('tools.name.envList'),
    environmentId: getStringField(args, ['environment_id']),
    ...(isPlainObject(parsedResult) && isPlainObject(parsedResult.current)
      ? { currentId: getStringField(parsedResult.current, ['id', 'ID']) }
      : {}),
    allSessions: getStringField(args, ['scope']) === 'all',
    environments: (list ?? []).filter(isPlainObject).map(buildEnvironmentInfo),
    hasResult: list !== null,
  }
}

export function buildEnvironmentToolView(
  toolName: string,
  parsedArgs: unknown,
  parsedResult: unknown,
  options: { settled: boolean; gated?: boolean }
): EnvironmentToolView | null {
  const normalized = toolName.trim().replace(/\s+/g, '').toLowerCase()
  const action =
    normalized === 'environment' && isPlainObject(parsedArgs) ? parsedArgs.action : undefined
  if (normalized === ENVIRONMENT_TOOL_NAME || action === 'switch' || action === 'create') {
    const view = buildEnvironmentView(parsedArgs, parsedResult)
    const answered = options.gated === true && typeof parsedResult === 'string'
    return options.settled && !view.info && !answered ? null : view
  }
  if (normalized === ENVIRONMENT_LIST_TOOL_NAME || action === 'list') {
    const view = buildEnvironmentListView(parsedArgs, parsedResult)
    return options.settled && !view.hasResult ? null : view
  }
  return buildPreviewToolView(toolName, parsedArgs, parsedResult, options.settled)
}
