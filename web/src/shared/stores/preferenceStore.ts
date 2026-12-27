import { setRecordingConsent } from '@/shared/experience/recorder'
import { onScopeDispose, ref } from 'vue'
import { defineStore } from 'pinia'
import { onAccountReset } from '@/shared/lib/accountReset'
import type { ThemeMode } from '@/shared/types'
import {
  DEFAULT_ACCENT,
  isAccentPresetId,
  paletteCss,
  presetById,
  themeColor,
  type AccentPresetId,
  type LightStyle,
} from '@/shared/theme/palette'
import { readAppStorage, writeAppStorage } from '@/shared/lib/storage/appStorage'
import {
  initLocale,
  locale,
  localePreference,
  setLocalePreference,
  type LocalePreference,
} from '@/shared/i18n'
import {
  getPreferences,
  updatePreferences,
  type PreferenceTopic,
  type UserPreferences,
} from '@/shared/api/preferencesApi'

/**
 * 架构约定（为什么这么写）：
 * - 主题属于“全局偏好”，所以放在 Pinia store 里，组件只用读/调用方法，不自己维护一套。
 * - 持久化统一走 appStorage：这样 key、版本迁移、兼容老数据，都集中在一个地方处理。
 * - 这里会直接操作 DOM（给 html 加/去掉 dark class），把副作用集中到 store 里，避免各个组件重复做。
 */
export type FileInspectorStyle = 'inset' | 'tapered'

const isThemeMode = (value: string): value is ThemeMode =>
  value === 'light' || value === 'dark' || value === 'system'

export const usePreferenceStore = defineStore('preference', () => {
  const theme = ref<ThemeMode>('system')
  const accentPreset = ref<AccentPresetId>(DEFAULT_ACCENT)
  const lightStyle = ref<LightStyle>('clear')
  const isDark = ref(false)
  const mediaQuery = ref<MediaQueryList | null>(null)
  const secondaryLongContentAutoCollapse = ref(true)
  const reasoningShowHeader = ref(false)
  const hideTimestamp = ref(false)
  const immersiveChat = ref(true)
  const conversationListCompact = ref(false)
  const conversationRunningHalo = ref(true)
  // Mobile: back to the list leaves the open conversation peeking at the right edge.
  const conversationPeek = ref(true)
  // Sub-agent conversations stay listed unless hidden; the open one always shows.
  const hideSubagentConversations = ref(false)
  const showShadow = ref(true)
  const toolCallCompact = ref(true)
  // Independent of the compact/classic style: whether a run of consecutive tool
  // calls + the first following text reply collapse into one bubble.
  const mergeToolCalls = ref(false)
  const autoExpandStreamingTools = ref(true)
  // File preview sheet presentation inside the workspace glass plate: concentric inset card or same-plane tapered seam.
  const fileInspectorStyle = ref<FileInspectorStyle>('inset')
  // This device's own choice: notification permission is granted per browser.
  const systemNotifications = ref(false)
  // This device's own choice: a link to another site opens in a new tab (on)
  // or in place. Where the server's own host has a screen, links open there
  // whatever this says (externalLinks).
  const openLinksInNewTab = ref(true)
  const memoryEnabled = ref(false)
  // '' takes memoryDefaultModel (deployment memory default or owner default model).
  const memoryModel = ref('')
  const memoryDefaultModel = ref('')
  // RFC3339 time memory upkeep resumes after failures; '' while not paused.
  const memoryRetryAt = ref('')
  const experienceImprovementEnabled = ref(false)
  const manualChannelSwitch = ref(false)
  // '' auto-selects the first available image-capable model when generate_image runs.
  const defaultImageModel = ref('')
  // Auto-summarize and progressively refine session titles (default on).
  const titleSummaryEnabled = ref(true)
  // '' follows each conversation's own model when summarizing titles.
  const titleSummaryModel = ref('')
  // Whether the server has answered for memoryEnabled; until then its false says nothing.
  const memoryLoaded = ref(false)

  const ensureMediaQuery = (): MediaQueryList | null => {
    if (mediaQuery.value) {
      return mediaQuery.value
    }
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return null
    }
    mediaQuery.value = window.matchMedia('(prefers-color-scheme: dark)')
    return mediaQuery.value
  }

  const getStoredTheme = (): ThemeMode | null => {
    const savedTheme = readAppStorage('theme')
    return savedTheme && isThemeMode(savedTheme) ? savedTheme : null
  }

  const saveTheme = (nextTheme: ThemeMode): void => {
    writeAppStorage('theme', nextTheme)
  }

  const applyTheme = (): void => {
    const query = ensureMediaQuery()
    const shouldBeDark =
      theme.value === 'system' ? (query?.matches ?? false) : theme.value === 'dark'
    isDark.value = shouldBeDark

    if (typeof document !== 'undefined') {
      document.documentElement.classList.toggle('dark', shouldBeDark)
    }
    applyThemeColor()
  }

  const applyThemeColor = (): void => {
    if (typeof document === 'undefined') return
    const meta = document.querySelector('meta[name="theme-color"]')
    meta?.setAttribute(
      'content',
      themeColor(presetById(accentPreset.value), isDark.value ? 'dark' : 'light', lightStyle.value)
    )
  }

  // Only the default preset in the clear style ships as static CSS.
  const applyAccent = (): void => {
    if (typeof document === 'undefined') return
    const id = 'accent-preset'
    let style = document.getElementById(id)
    if (accentPreset.value === DEFAULT_ACCENT && lightStyle.value === 'clear') {
      style?.remove()
    } else {
      if (!style) {
        style = document.createElement('style')
        style.id = id
        document.head.appendChild(style)
      }
      style.textContent = paletteCss(presetById(accentPreset.value), true, lightStyle.value)
    }
    applyThemeColor()
  }

  const applyShadow = (): void => {
    if (typeof document !== 'undefined') {
      document.documentElement.classList.toggle('no-shadow', !showShadow.value)
    }
  }

  const handleSystemChange = (): void => {
    if (theme.value === 'system') {
      applyTheme()
    }
  }

  const initTheme = (): void => {
    initLocale()
    theme.value = getStoredTheme() ?? 'system'
    lightStyle.value = readAppStorage('lightStyle') === 'classic' ? 'classic' : 'clear'
    const storedAccent = readAppStorage('accentPreset')
    accentPreset.value =
      storedAccent && isAccentPresetId(storedAccent) ? storedAccent : DEFAULT_ACCENT
    applyAccent()

    const query = ensureMediaQuery()
    query?.removeEventListener('change', handleSystemChange)
    query?.addEventListener('change', handleSystemChange)
    applyTheme()

    // 默认折叠：未显式存过值时默认 true，仅当用户存过 'false' 才展开。
    const storedCollapse = readAppStorage('secondaryLongContentAutoCollapse')
    secondaryLongContentAutoCollapse.value = storedCollapse !== 'false'

    const storedShowHeader = readAppStorage('reasoningShowHeader')
    reasoningShowHeader.value = storedShowHeader === 'true'

    const storedHideTimestamp = readAppStorage('hideTimestamp')
    hideTimestamp.value = storedHideTimestamp === 'true'

    const storedImmersive = readAppStorage('immersiveChat')
    immersiveChat.value = storedImmersive !== 'false'

    conversationListCompact.value = readAppStorage('conversationListCompact') === 'true'
    conversationRunningHalo.value = readAppStorage('conversationRunningHalo') !== 'false'
    conversationPeek.value = readAppStorage('conversationPeek') !== 'false'
    hideSubagentConversations.value = readAppStorage('hideSubagentConversations') === 'true'

    const storedShadow = readAppStorage('showShadow')
    showShadow.value = storedShadow !== 'false'
    applyShadow()

    const storedToolCallCompact = readAppStorage('toolCallCompact')
    toolCallCompact.value = storedToolCallCompact !== 'false'

    const storedMergeToolCalls = readAppStorage('mergeToolCalls')
    mergeToolCalls.value = storedMergeToolCalls === 'true'

    autoExpandStreamingTools.value = readAppStorage('autoExpandStreamingTools') !== 'false'

    fileInspectorStyle.value =
      readAppStorage('fileInspectorStyle') === 'tapered' ? 'tapered' : 'inset'
    systemNotifications.value = readAppStorage('systemNotifications') === 'true'
    openLinksInNewTab.value = readAppStorage('openLinksInNewTab') !== 'false'
  }

  const setLocale = (nextLocale: LocalePreference): void => {
    setLocalePreference(nextLocale)
  }

  const setTheme = (nextTheme: ThemeMode): void => {
    theme.value = nextTheme
    saveTheme(nextTheme)
    applyTheme()
  }

  const setAccentPreset = (id: AccentPresetId): void => {
    accentPreset.value = id
    writeAppStorage('accentPreset', id)
    applyAccent()
  }

  const setLightStyle = (style: LightStyle): void => {
    lightStyle.value = style
    writeAppStorage('lightStyle', style)
    applyAccent()
  }

  const cycleTheme = (): void => {
    const modes: ThemeMode[] = ['light', 'dark', 'system']
    const nextIndex = (modes.indexOf(theme.value) + 1) % modes.length
    const nextTheme = modes[nextIndex]
    if (nextTheme) {
      setTheme(nextTheme)
    }
  }

  const setSecondaryLongContentAutoCollapse = (value: boolean): void => {
    secondaryLongContentAutoCollapse.value = value
    writeAppStorage('secondaryLongContentAutoCollapse', String(value))
  }

  const setReasoningShowHeader = (value: boolean): void => {
    reasoningShowHeader.value = value
    writeAppStorage('reasoningShowHeader', String(value))
  }

  const setHideTimestamp = (value: boolean): void => {
    hideTimestamp.value = value
    writeAppStorage('hideTimestamp', String(value))
  }

  const setImmersiveChat = (value: boolean): void => {
    immersiveChat.value = value
    writeAppStorage('immersiveChat', String(value))
  }

  const setConversationListCompact = (value: boolean): void => {
    conversationListCompact.value = value
    writeAppStorage('conversationListCompact', String(value))
  }

  const setHideSubagentConversations = (value: boolean): void => {
    hideSubagentConversations.value = value
    writeAppStorage('hideSubagentConversations', String(value))
  }

  const setConversationRunningHalo = (value: boolean): void => {
    conversationRunningHalo.value = value
    writeAppStorage('conversationRunningHalo', String(value))
  }

  const setConversationPeek = (value: boolean): void => {
    conversationPeek.value = value
    writeAppStorage('conversationPeek', String(value))
  }

  const setShowShadow = (value: boolean): void => {
    showShadow.value = value
    writeAppStorage('showShadow', String(value))
    applyShadow()
  }

  const setToolCallCompact = (value: boolean): void => {
    toolCallCompact.value = value
    writeAppStorage('toolCallCompact', String(value))
  }

  const setMergeToolCalls = (value: boolean): void => {
    mergeToolCalls.value = value
    writeAppStorage('mergeToolCalls', String(value))
  }

  const setAutoExpandStreamingTools = (value: boolean): void => {
    autoExpandStreamingTools.value = value
    writeAppStorage('autoExpandStreamingTools', String(value))
  }

  const setFileInspectorStyle = (value: FileInspectorStyle): void => {
    fileInspectorStyle.value = value
    writeAppStorage('fileInspectorStyle', value)
  }

  const setSystemNotifications = (value: boolean): void => {
    systemNotifications.value = value
    writeAppStorage('systemNotifications', String(value))
  }

  const setOpenLinksInNewTab = (value: boolean): void => {
    openLinksInNewTab.value = value
    writeAppStorage('openLinksInNewTab', String(value))
  }

  type ServerPreferenceTopic = Exclude<PreferenceTopic, '*'>
  const serverTopics: readonly ServerPreferenceTopic[] = ['memory', 'capture', 'model']
  let accountEpoch = 0
  const topicSeq: Record<ServerPreferenceTopic, number> = { memory: 0, capture: 0, model: 0 }
  const latestWriteSeq: Record<ServerPreferenceTopic, number> = {
    memory: 0,
    capture: 0,
    model: 0,
  }
  const inFlightWrites: Record<ServerPreferenceTopic, number> = {
    memory: 0,
    capture: 0,
    model: 0,
  }
  const pendingRecovery: Record<ServerPreferenceTopic, boolean> = {
    memory: false,
    capture: false,
    model: false,
  }
  // One memory answer carries the switch and the model, and a newer write may set
  // only one of them: a dropped older answer can hold the other's latest value,
  // so the topic is read once the writes settle. A one-field topic's latest
  // answer stands for the field, and its dropped answers stay dropped.
  const rereadOnDroppedWrite: Record<ServerPreferenceTopic, boolean> = {
    memory: true,
    capture: false,
    model: true,
  }
  const droppedWrite: Record<ServerPreferenceTopic, boolean> = {
    memory: false,
    capture: false,
    model: false,
  }

  const applyMemoryEnabled = (enabled: boolean): void => {
    memoryEnabled.value = enabled
    memoryLoaded.value = true
  }
  const applyExperienceImprovementEnabled = (enabled: boolean): void => {
    experienceImprovementEnabled.value = enabled
    setRecordingConsent(enabled)
  }
  const applyManualChannelSwitch = (enabled: boolean): void => {
    manualChannelSwitch.value = enabled
  }
  const applyTopicPreference = (
    topic: ServerPreferenceTopic,
    prefs: Partial<UserPreferences>
  ): boolean => {
    if (topic === 'memory') {
      if (prefs.memory_enabled === undefined) return false
      applyMemoryEnabled(prefs.memory_enabled)
      if (prefs.memory_model !== undefined) memoryModel.value = prefs.memory_model
      if (prefs.memory_default_model !== undefined)
        memoryDefaultModel.value = prefs.memory_default_model
      if (prefs.memory_retry_at !== undefined) memoryRetryAt.value = prefs.memory_retry_at
      return true
    }
    if (topic === 'capture') {
      if (prefs.experience_improvement_enabled === undefined) return false
      applyExperienceImprovementEnabled(prefs.experience_improvement_enabled)
      return true
    }
    if (prefs.manual_channel_switch === undefined) return false
    applyManualChannelSwitch(prefs.manual_channel_switch)
    if (prefs.default_image_model !== undefined) defaultImageModel.value = prefs.default_image_model
    if (prefs.title_summary_enabled !== undefined)
      titleSummaryEnabled.value = prefs.title_summary_enabled
    if (prefs.title_summary_model !== undefined) titleSummaryModel.value = prefs.title_summary_model
    return true
  }
  // Account switch: the previous account's values must not show. Recording
  // consent is bound to its account in the recorder and needs no reset here.
  const resetServerPreferences = (): void => {
    accountEpoch++
    for (const t of serverTopics) {
      topicSeq[t]++
      latestWriteSeq[t]++
      inFlightWrites[t] = 0
      pendingRecovery[t] = false
      droppedWrite[t] = false
    }
    memoryEnabled.value = false
    memoryModel.value = ''
    memoryDefaultModel.value = ''
    memoryRetryAt.value = ''
    experienceImprovementEnabled.value = false
    manualChannelSwitch.value = false
    defaultImageModel.value = ''
    titleSummaryEnabled.value = true
    titleSummaryModel.value = ''
    memoryLoaded.value = false
  }
  onScopeDispose(onAccountReset(resetServerPreferences), true)
  /** Re-read one preference domain or all three ('*'); partial failures or superseded topics preserve newer values. */
  const reloadPreferenceTopic = async (
    topic: PreferenceTopic,
    isCurrent: () => boolean = () => true
  ): Promise<boolean> => {
    const topics: readonly ServerPreferenceTopic[] = topic === '*' ? serverTopics : [topic]
    const epoch = accountEpoch
    const readSeq = {} as Record<ServerPreferenceTopic, number>
    for (const t of topics) {
      readSeq[t] = ++topicSeq[t]
    }
    try {
      const prefs = topic === '*' ? await getPreferences() : await getPreferences(topic)
      if (!isCurrent() || epoch !== accountEpoch) return false
      let confirmed = true
      for (const t of topics) {
        if (inFlightWrites[t] > 0 || readSeq[t] !== topicSeq[t]) {
          confirmed = false
          continue
        }
        if (!applyTopicPreference(t, prefs)) confirmed = false
      }
      return confirmed
    } catch {
      return false
    }
  }
  /** Read once over plain HTTP; false when unavailable, partial, or superseded. */
  const loadServerPreferences = (isCurrent: () => boolean = () => true): Promise<boolean> =>
    reloadPreferenceTopic('*', isCurrent)

  // Server-backed switches take effect only once the server confirms; a
  // failure rejects so the caller can tell the user. A failed answer does not
  // mean a failed save (the response can be lost after the commit, and the
  // change push with it), so one read corrects the shown value either way.
  const updateServerPreference = async (
    topic: ServerPreferenceTopic,
    patch: Partial<UserPreferences>
  ): Promise<void> => {
    const epoch = accountEpoch
    const writeId = ++latestWriteSeq[topic]
    topicSeq[topic]++
    inFlightWrites[topic]++
    let writeErr: unknown
    let failed = false
    try {
      const confirmed = await updatePreferences(patch)
      if (epoch === accountEpoch && writeId === latestWriteSeq[topic]) {
        pendingRecovery[topic] = false
        applyTopicPreference(topic, confirmed)
      } else if (epoch === accountEpoch && rereadOnDroppedWrite[topic]) {
        droppedWrite[topic] = true
      }
    } catch (error) {
      failed = true
      writeErr = error
      if (epoch === accountEpoch && writeId === latestWriteSeq[topic]) {
        pendingRecovery[topic] = true
      }
    } finally {
      if (epoch === accountEpoch) {
        inFlightWrites[topic] = Math.max(0, inFlightWrites[topic] - 1)
        topicSeq[topic]++
        if (inFlightWrites[topic] === 0 && (pendingRecovery[topic] || droppedWrite[topic])) {
          pendingRecovery[topic] = false
          droppedWrite[topic] = false
          await reloadPreferenceTopic(topic)
        }
      }
    }
    if (failed) throw writeErr
  }
  const setMemoryEnabled = (value: boolean): Promise<void> =>
    updateServerPreference('memory', { memory_enabled: value })
  const setMemoryModel = (model: string): Promise<void> =>
    updateServerPreference('memory', { memory_model: model })
  const setExperienceImprovementEnabled = (value: boolean): Promise<void> =>
    updateServerPreference('capture', { experience_improvement_enabled: value })
  const setManualChannelSwitch = (value: boolean): Promise<void> =>
    updateServerPreference('model', { manual_channel_switch: value })
  const setDefaultImageModel = (model: string): Promise<void> =>
    updateServerPreference('model', { default_image_model: model })
  const setTitleSummaryEnabled = (value: boolean): Promise<void> =>
    updateServerPreference('model', { title_summary_enabled: value })
  const setTitleSummaryModel = (model: string): Promise<void> =>
    updateServerPreference('model', { title_summary_model: model })
  return {
    experienceImprovementEnabled,
    setExperienceImprovementEnabled,
    resetServerPreferences,
    reloadPreferenceTopic,
    theme,
    locale,
    localePreference,
    accentPreset,
    lightStyle,
    isDark,
    secondaryLongContentAutoCollapse,
    reasoningShowHeader,
    hideTimestamp,
    immersiveChat,
    conversationListCompact,
    conversationRunningHalo,
    conversationPeek,
    hideSubagentConversations,
    showShadow,
    toolCallCompact,
    mergeToolCalls,
    autoExpandStreamingTools,
    fileInspectorStyle,
    systemNotifications,
    openLinksInNewTab,
    memoryEnabled,
    memoryLoaded,
    memoryModel,
    memoryDefaultModel,
    memoryRetryAt,
    manualChannelSwitch,
    defaultImageModel,
    titleSummaryEnabled,
    titleSummaryModel,
    initTheme,
    loadServerPreferences,
    setLocale,
    setTheme,
    setAccentPreset,
    setLightStyle,
    cycleTheme,
    setSecondaryLongContentAutoCollapse,
    setReasoningShowHeader,
    setHideTimestamp,
    setImmersiveChat,
    setConversationListCompact,
    setConversationRunningHalo,
    setConversationPeek,
    setHideSubagentConversations,
    setShowShadow,
    setToolCallCompact,
    setMergeToolCalls,
    setAutoExpandStreamingTools,
    setFileInspectorStyle,
    setSystemNotifications,
    setOpenLinksInNewTab,
    setMemoryEnabled,
    setMemoryModel,
    setManualChannelSwitch,
    setDefaultImageModel,
    setTitleSummaryEnabled,
    setTitleSummaryModel,
  }
})
