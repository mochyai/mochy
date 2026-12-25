import { computed, ref, watch, type Ref } from 'vue'
import { useRoute, useRouter, type LocationQuery, type RouteLocationRaw } from 'vue-router'
import { backInApp } from './useNativeTraversal'

/** The tabs of the old single 模型与 Agent page; old links (?tab=) still arrive with them. */
export type ModelsTab = 'models' | 'providers' | 'agents'
// Settings is a master-detail page: the bare route is the list, an optional
// :section param drills into one detail pane, and the sections that have pages of
// their own (a channel, its models) address them by the path segments after it.
export type BuiltInSettingsSection =
  | 'account'
  | 'features'
  | 'display'
  | 'channels'
  | 'models'
  | 'agents'
  | 'search'
  | 'devices'
  | 'usage'
export type SettingsSection = BuiltInSettingsSection | (string & {})
// Single source of truth for built-in settings sections, read through sectionOfParam.
const SETTINGS_SECTIONS: readonly BuiltInSettingsSection[] = [
  'account',
  'features',
  'display',
  'channels',
  'models',
  'agents',
  'search',
  'devices',
  'usage',
]

const extensionSection = ref('')
let extensionSectionEnabled: () => boolean = () => true

/**
 * Registers an optional deployment-supplied settings section slug.
 * Built-in section names cannot be shadowed. The optional `isEnabled`
 * predicate lets callers gate recognition on server capabilities.
 */
export const registerExtensionSettingsSection = (
  section: string,
  isEnabled: () => boolean = () => true
): void => {
  const trimmed = section.trim()
  if (trimmed === '' || SETTINGS_SECTIONS.includes(trimmed as BuiltInSettingsSection)) {
    extensionSection.value = ''
    extensionSectionEnabled = () => false
    return
  }
  extensionSection.value = trimmed
  extensionSectionEnabled = isEnabled
}

/** A route's settings section, or '' for none (the settings list, or any other value). */
export const sectionOfParam = (s: unknown): SettingsSection | '' => {
  if (SETTINGS_SECTIONS.includes(s as BuiltInSettingsSection)) return s as BuiltInSettingsSection
  if (
    typeof s === 'string' &&
    extensionSection.value !== '' &&
    s === extensionSection.value &&
    extensionSectionEnabled()
  ) {
    return s
  }
  return ''
}
/** A route's path below the section, as segments; [] at the section's own page. */
export const subOfParam = (sub: unknown): string[] =>
  Array.isArray(sub) ? sub : typeof sub === 'string' && sub ? [sub] : []

const TAB_SECTIONS: Record<ModelsTab, SettingsSection> = {
  models: 'models',
  providers: 'channels',
  agents: 'agents',
}
/** The section an old 模型与 Agent tab now is. */
export const sectionOfTab = (tab: unknown): SettingsSection =>
  TAB_SECTIONS[tab as ModelsTab] ?? 'models'

/** A settings page: its section and the path below it, e.g. ('channels', id, 'models'). */
export const settingsLocation = (section?: SettingsSection | '', ...sub: string[]) =>
  ({ name: 'settings', params: { section: section ?? '', sub } }) satisfies RouteLocationRaw

/**
 * An old link into the single 模型与 Agent page (`models?tab=…`): where it is now, the
 * query's other keys kept. Undefined for any other settings address.
 */
export const legacySettingsRedirect = (to: {
  params: { section?: unknown }
  query: LocationQuery
}) => {
  if (to.params.section === 'devices') {
    return { name: 'environments', query: to.query, replace: true }
  }
  if (to.params.section !== 'models' || to.query.tab === undefined) return undefined
  const { tab, ...query } = to.query
  return { ...settingsLocation(sectionOfTab(tab)), query, replace: true }
}

/** Normalize a file-space path param (string or string[]) to a slash-joined path without leading slash. */
export const filesPathOfParam = (path: unknown): string => {
  if (Array.isArray(path))
    return path.filter((s): s is string => typeof s === 'string' && s.length > 0).join('/')
  if (typeof path === 'string') return path.replace(/^\/+/, '').replace(/\/+$/, '')
  return ''
}

export const environmentsLocation = (id?: string) =>
  (id
    ? { name: 'environments', params: { id } }
    : { name: 'environments' }) satisfies RouteLocationRaw

export const filesLocation = (path?: string, options?: { openMobile?: boolean }) => {
  const clean = (path ?? '').replace(/^\/+/, '').replace(/\/+$/, '')
  const segments = clean ? clean.split('/').filter(Boolean) : []
  return {
    name: 'files',
    params: { path: segments },
    ...(options?.openMobile && segments.length === 0 ? { query: { open: '1' } } : {}),
  } satisfies RouteLocationRaw
}

// Routing logic for non-chat "destination" pages (settings, model management)
// that overlay the content area while ChatLayout/chat state stays alive.
// Extracted from ChatLayout so the navigation invariants are unit-testable.
export function useDestinationNav(
  // Where what is open underneath lives: a conversation, a draft, else the list.
  underneath: Readonly<Ref<RouteLocationRaw>>
) {
  const route = useRoute()
  const router = useRouter()

  const isSettings = computed(() => route.name === 'settings')
  const isEnvironments = computed(() => route.name === 'environments')
  const isFiles = computed(() => route.name === 'files')
  // The active settings detail section, or '' on the settings list itself.
  const settingsSection = computed(() => sectionOfParam(route.params.section))
  // The page within the section, as path segments; [] at the section's own page.
  const settingsSub = computed(() => subOfParam(route.params.sub))
  // The active environment id on /chat/environments/:id?, or '' on the list root.
  const environmentId = computed(() => (typeof route.params.id === 'string' ? route.params.id : ''))
  // The active file-space directory path on /chat/files/:path* ('' = root).
  const filesPath = computed(() => filesPathOfParam(route.params.path))
  // Mobile file-space detail is open when viewing a subfolder or explicitly opened root (?open=1).
  const mobileFilesDetail = computed(
    () => isFiles.value && (filesPath.value.length > 0 || route.query.open === '1')
  )
  // A "destination" is any non-chat content page overlaying the content area.
  const isDestination = computed(() => isSettings.value || isEnvironments.value || isFiles.value)

  // Remember only committed pages for the lifetime of this layout. Rebuild their
  // addresses so one-shot actions such as device pairing never run a second time.
  let lastSettings = settingsLocation()
  let lastFiles = filesLocation()
  let lastEnvironment = environmentsLocation()
  watch(
    () => route.fullPath,
    () => {
      if (isSettings.value)
        lastSettings = settingsLocation(settingsSection.value, ...settingsSub.value)
      if (isFiles.value)
        lastFiles = filesLocation(filesPath.value, { openMobile: mobileFilesDetail.value })
      if (isEnvironments.value) lastEnvironment = environmentsLocation(environmentId.value)
    },
    { immediate: true }
  )

  // Leaving an overlay returns to what is open underneath it, not always the list — the
  // overlay was opened on top of a live chat.
  const leaveDestination = () => router.push(underneath.value)

  // Gear acts as a toggle: tapping it while already in settings leaves (otherwise
  // a push to the same route is silently ignored and the page feels stuck).
  const toggleSettings = () => (isSettings.value ? leaveDestination() : router.push(lastSettings))

  // Open a settings page: a section, or a page below it by its path (pushes a history
  // layer so a back gesture returns to where it was opened from). Leaving a section
  // returns to the list.
  const goToSettings = (section: SettingsSection, ...sub: string[]) =>
    router.push(settingsLocation(section, ...sub))
  // A restored detail may sit directly above a different destination in history.
  const leaveDetail = (name: 'settings' | 'environments' | 'files') => {
    const back = router.options.history.state?.back
    if (typeof back === 'string' && router.resolve(back).name === name) backInApp(router)
    else void router.replace({ name })
  }
  const leaveSettingsSection = () => leaveDetail('settings')

  const goToEnvironments = (id?: string) =>
    router.push(id === undefined ? lastEnvironment : environmentsLocation(id))
  const leaveEnvironmentDetail = () => leaveDetail('environments')

  const goToFiles = (path?: string, options?: { openMobile?: boolean }) =>
    router.push(path === undefined ? lastFiles : filesLocation(path, options))
  const leaveFilesDetail = () => leaveDetail('files')

  return {
    isSettings,
    isEnvironments,
    isFiles,
    isDestination,
    settingsSection,
    settingsSub,
    environmentId,
    filesPath,
    mobileFilesDetail,
    leaveDestination,
    toggleSettings,
    goToSettings,
    leaveSettingsSection,
    goToEnvironments,
    leaveEnvironmentDetail,
    goToFiles,
    leaveFilesDetail,
  }
}
