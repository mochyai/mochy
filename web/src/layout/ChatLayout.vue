<script setup lang="ts">
import { useDeploymentUI } from '@/extensions/ui'
import { ref, computed, watch, nextTick, onMounted, onUnmounted, defineAsyncComponent } from 'vue'
import { storeToRefs } from 'pinia'
import { useChatShell } from '@/features/chat'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import {
  buildPickedAttachment,
  toComposerPickedAttachment,
} from '@/components/chat/image/useComposerAttachments'
import { useI18n } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import ChatSidebar from '@/components/chat/ChatSidebar.vue'
import { SHELL_CHROME } from '@/shared/theme/shell'
import ChatViewportNotice from '@/components/chat/notice/ChatViewportNotice.vue'
import SidebarNavBar from '@/components/chat/SidebarNavBar.vue'
import ChatCard from '@/components/chat/AgentChatCard.vue'
import DesktopWorkspaceHost from './DesktopWorkspaceHost.vue'
import { whenIdle } from '@/shared/lib/mermaidLoader'
import { useMediaQuery } from '@/shared/composables/useMediaQuery'
import { useDestinationNav, type SettingsSection } from '@/shared/composables/useDestinationNav'
import { useConversationRoute } from '@/features/chat/composables/useConversationRoute'
import { machineMountHooks } from '@/features/chat/composables/machineMountHooks'
import { useNativeTraversal } from '@/shared/composables/useNativeTraversal'
import {
  useModelCatalogStore,
  useOfficialChannelStore,
  useProviderStore,
} from '@/features/provider'
import { useAuth } from '@/features/auth/composables/useAuth'
import { cloudEntryKey, type CloudFile } from '@/features/cloud-space'
import {
  normalizePreviewKind,
  useFilePreviewStore,
  useInspectorMetrics,
  type PreviewFile,
} from '@/features/file-preview'
import { bumpFileSpaceTree, normalizeSpacePath } from '@/components/cloud-space/fileSpaceState'
import { MOTION } from '@/shared/motion/tokens'
import { useSidebarCapabilities, type SidebarView } from './useSidebarCapabilities'
import { useDesktopSidebar } from './useDesktopSidebar'
import { useWorkspaceSlot } from './useWorkspaceSlot'

// Neither the list nor a conversation renders these on its first screen, so they stay
// out of the boot chunk (they are precached all the same, see vite.config.ts). Each
// loads once the first screen has settled: by the time one is shown its module is in
// hand and it renders in the same frame as a static import would.
const lazyPanes = {
  settingsView: () => import('@/components/chat/SettingsView.vue'),
  settingsList: () => import('@/components/chat/SettingsList.vue'),
  environmentsMasterList: () => import('@/components/environments/EnvironmentsMasterList.vue'),
  environmentDetailView: () => import('@/components/environments/EnvironmentDetailView.vue'),
  fileSpaceMasterTree: () => import('@/components/cloud-space/FileSpaceMasterTree.vue'),
  fileSpaceDetailView: () => import('@/components/cloud-space/FileSpaceDetailView.vue'),
  filePreviewPane: () => import('@/components/file-preview/FilePreviewPane.vue'),
  containerTerminalPane: () => import('@/components/container-terminal/ContainerTerminalPane.vue'),
  toolSourcePane: () => import('@/components/tool-source/ToolSourcePane.vue'),
}
const ui = useDeploymentUI()
const SettingsView = defineAsyncComponent(lazyPanes.settingsView)
const SettingsList = defineAsyncComponent(lazyPanes.settingsList)
const EnvironmentsMasterList = defineAsyncComponent(lazyPanes.environmentsMasterList)
const EnvironmentDetailView = defineAsyncComponent(lazyPanes.environmentDetailView)
const FileSpaceMasterTree = defineAsyncComponent(lazyPanes.fileSpaceMasterTree)
const FileSpaceDetailView = defineAsyncComponent(lazyPanes.fileSpaceDetailView)

onMounted(() =>
  whenIdle(() => {
    for (const load of Object.values(lazyPanes)) {
      // A failed load is reported (stale-build recovery) and retried when the pane opens.
      load().catch(() => {})
    }
  })
)

const { t } = useI18n()
const { immersiveChat, conversationListCompact, conversationPeek } =
  storeToRefs(usePreferenceStore())
const catalogStore = useModelCatalogStore()
const providerStore = useProviderStore()
const officialChannelStore = useOfficialChannelStore()
const storeInitError = ref(false)

onMounted(async () => {
  try {
    await Promise.all([
      catalogStore.loadFromApi(),
      providerStore.loadFromApi(),
      officialChannelStore.loadFromApi(),
      providerStore.loadRequestFormats(),
    ])
  } catch {
    storeInitError.value = true
  }
})

const {
  conversations,
  activities,
  displayMessages,
  activeConversationId,
  regenerateMessage,
  continueRun,
  editMessage,
  sendMessage,
  switchMessageBranch,
  selectMapTarget,
  pinConversation,
  markConversationRead,
  deleteConversation,
  selectConversation,
  isLoadingMessages,
  isConversationStreaming,
  isConversationRunning,
  stopStreaming,
  showChatSidebar,
  sidebarView,
  setSidebarView,
  activityFeed,
} = useChatShell()

const sessionActionPendingId = ref<string | null>(null)
const sessionActionFailed = ref(false)
const sessionActionError = computed({
  get: () => (sessionActionFailed.value ? t('common.actionFailedRetry') : ''),
  set: (value: string) => {
    sessionActionFailed.value = Boolean(value)
  },
})
const runSessionAction = async (id: string, action: () => Promise<void>) => {
  if (sessionActionPendingId.value) return
  sessionActionPendingId.value = id
  sessionActionFailed.value = false
  try {
    await action()
  } catch {
    sessionActionFailed.value = true
  } finally {
    sessionActionPendingId.value = null
  }
}

const isMobile = useMediaQuery('(max-width: 767.98px)')
const { isAuthEnabled } = useAuth()
const chatFilePreview = useFilePreviewStore()
const chatCardRef = ref<InstanceType<typeof ChatCard> | null>(null)
const drafts = useDraftStore()
const shownKey = computed(() => activeConversationId.value ?? drafts.openKey)

const isDesktop = computed(() => !isMobile.value)
const conversationRoute = useConversationRoute(activeConversationId, selectConversation, isDesktop)
const { openConversation, openDraft, goBack: navigateBack, shownLocation } = conversationRoute
const openRow = (id: string) => {
  closeDrawer()
  return drafts.get(id) ? openDraft(id) : openConversation(id)
}
const listedConversations = computed(() => [...conversations.value, ...drafts.rows])

const programmaticBack = ref(false)
const goBack = () => {
  if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
  setSidebarView('conversations')
  programmaticBack.value = true
  navigateBack()
}

const {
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
} = useDestinationNav(shownLocation)

const nativeTraversal = useNativeTraversal()

const { showCloudSpace, showContainers, resolveView } = useSidebarCapabilities(
  sidebarView,
  setSidebarView
)

// Keep the active sidebar view aligned with top-level destination routes.
// On desktop, browsing File Space or Environments in the left sidebar stays
// active alongside the conversation glass pane until the user switches back.
watch(
  [isFiles, isEnvironments, isSettings],
  ([files, environments, settings]) => {
    if (files && showCloudSpace.value) setSidebarView('cloud-space')
    else if (environments && showContainers.value) setSidebarView('containers')
    else if (
      isMobile.value &&
      !settings &&
      !files &&
      !environments &&
      sidebarView.value !== 'conversations'
    ) {
      setSidebarView('conversations')
    }
  },
  { immediate: true }
)

const effectiveSettingsSection = computed<SettingsSection | ''>(() => {
  if (!isSettings.value) return ''
  if (settingsSection.value) return settingsSection.value
  if (isMobile.value) return ''
  return isAuthEnabled.value ? 'account' : 'features'
})

const handleNavigate = async (view: SidebarView) => {
  if (compact.value && !isSettings.value && view === sidebarView.value) {
    toggleCollapse()
    return
  }
  closeDrawer()
  sidebarHidden.value = false
  const before = sidebarView.value
  const resolved = resolveView(view)
  setSidebarView(resolved)
  if (isMobile.value) {
    if (resolved === 'cloud-space') {
      if (await goToFiles()) setSidebarView(resolveView(before))
      return
    }
    if (resolved === 'containers') {
      if (await goToEnvironments()) setSidebarView(resolveView(before))
      return
    }
  }
  if (isDestination.value && (await leaveDestination())) setSidebarView(resolveView(before))
}

const handleSelectEnvironment = (id: string) => {
  closeDrawer()
  void goToEnvironments(id)
}

const openFilesPath = (path: string) => {
  closeDrawer()
  void goToFiles(path, { openMobile: isMobile.value })
}

const handleTreePreviewFile = (entry: CloudFile) => {
  if (entry.is_dir) return
  closeDrawer()
  const key = cloudEntryKey(entry)
  const previewKind = normalizePreviewKind(entry.preview_kind, entry.name, entry.content_type)
  const previewPayload: PreviewFile = {
    source: 'cloud-space',
    id: key,
    ...(entry.file_id ? { fileId: entry.file_id } : {}),
    ...(entry.entry_token ? { entryToken: entry.entry_token } : {}),
    ...(entry.version !== undefined ? { version: entry.version } : {}),
    name: entry.name,
    path: entry.path,
    size: entry.size ?? 0,
    contentType: entry.content_type || 'application/octet-stream',
    previewKind,
    previewable: entry.previewable ?? previewKind !== 'unsupported',
  }
  if (isFiles.value) {
    const clean = normalizeSpacePath(entry.path)
    const dir = clean.includes('/') ? clean.slice(0, clean.lastIndexOf('/')) : ''
    fileSelection.value = { directory: dir, entryId: entry.id, file: previewPayload }
    void goToFiles(dir, { openMobile: isMobile.value })
    return
  }
  chatFilePreview.requestOpen(previewPayload)
}

type QuotedSpaceFileInput = {
  id: string
  fileId?: string
  name: string
  path: string
  size?: number
  contentType?: string
}

const chatStore = useChatStore()

const handleQuoteFile = (file: QuotedSpaceFileInput) => {
  // If already in continuous chat with a live AgentChatCard, route straight into
  // its single quote admission path (cap/mode check, focus, and toast).
  if (!isDestination.value && chatCardRef.value?.quoteSpaceFile) {
    chatCardRef.value.quoteSpaceFile(file)
    return
  }

  const existingKey = shownKey.value ?? displayedKey.value
  const targetKey = existingKey ?? drafts.ensureEmptyDraft().key
  if (
    chatCardRef.value?.quoteSpaceFile &&
    displayedKey.value !== null &&
    displayedKey.value === targetKey
  ) {
    chatCardRef.value.quoteSpaceFile(file)
  } else {
    const resolvedFileId = file.fileId || file.id
    const picked = toComposerPickedAttachment(
      buildPickedAttachment({
        fileId: resolvedFileId,
        name: file.name,
        contentType: file.contentType || 'application/octet-stream',
        size: file.size ?? 0,
        spacePath: file.path,
      })
    )
    const currentDraftAttachments = chatStore.composerImageDrafts.get(targetKey) ?? []
    if (!currentDraftAttachments.some((item) => item.fileId === resolvedFileId)) {
      chatStore.composerImageDrafts.set(targetKey, [...currentDraftAttachments, picked])
    }
  }
  if (isMobile.value) setSidebarView('conversations')
  if (shownKey.value) {
    void leaveDestination()
  } else if (existingKey) {
    void openRow(existingKey)
  } else {
    void openDraft(targetKey)
  }
}

const handleOpenInDestination = (target: {
  source: 'cloud-space' | 'container'
  path: string
  containerId?: string
}) => {
  handleClosePreview()
  if (target.source === 'cloud-space' && showCloudSpace.value) {
    fileSelection.value = null
    const clean = target.path.replace(/^\/+/, '')
    const dir = clean.includes('/') ? clean.slice(0, clean.lastIndexOf('/')) : ''
    setSidebarView('cloud-space')
    void goToFiles(dir, { openMobile: isMobile.value })
  } else if (target.source === 'container' && target.containerId && showContainers.value) {
    environmentFile.value = null
    environmentTab.value = null
    setSidebarView('containers')
    void goToEnvironments(target.containerId)
  }
}

const handleCreateConversation = () => {
  closeDrawer()
  const { key } = drafts.ensureEmptyDraft()
  machineMountHooks()?.resetDraftEnv?.(key)
  return openDraft(key)
}

const instantBack = computed(() => isMobile.value && nativeTraversal.value)
const isPreviewDesktop = computed(() => !isMobile.value)
const slideOut = ref(false)
const fullBleed = computed(() => isMobile.value && immersiveChat.value && !slideOut.value)
const chatImmersive = computed(() => isMobile.value && immersiveChat.value)

const mobileSettings = computed(() => isSettings.value && isMobile.value)
const mobileSettingsRoot = computed(() => mobileSettings.value && !settingsSection.value)
const settingsSectionMobile = computed(() => mobileSettings.value && !!settingsSection.value)
const mobileEnvironmentsRoot = computed(
  () => isMobile.value && isEnvironments.value && !environmentId.value
)
const mobileFilesRoot = computed(() => isMobile.value && isFiles.value && !mobileFilesDetail.value)
const mobileDestinationRoot = computed(
  () => mobileSettingsRoot.value || mobileEnvironmentsRoot.value || mobileFilesRoot.value
)

const exitingSettings = ref<{ section: SettingsSection; sub: string[] } | null>(null)
const settlingSettingsExit = ref(false)
let settingsExitTimer: ReturnType<typeof setTimeout> | undefined
const clearSettingsExit = () => {
  if (settingsExitTimer !== undefined) clearTimeout(settingsExitTimer)
  settingsExitTimer = undefined
  exitingSettings.value = null
}
const finishSettingsExit = () => {
  if (!exitingSettings.value) return
  settlingSettingsExit.value = true
  clearSettingsExit()
  afterPaint(() => {
    settlingSettingsExit.value = false
  })
}
watch(
  [isMobile, isSettings, settingsSection, settingsSub],
  ([mobile, settings, section], [wasMobile, wasSettings, previousSection, previousSub]) => {
    clearSettingsExit()
    if (
      mobile &&
      wasMobile &&
      settings &&
      wasSettings &&
      !section &&
      previousSection &&
      !window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      exitingSettings.value = { section: previousSection, sub: previousSub }
      settingsExitTimer = setTimeout(finishSettingsExit, MOTION.layout.duration + 50)
    }
  }
)

const contentActive = computed(
  () =>
    !isMobile.value ||
    (shownKey.value !== null && !programmaticBack.value && !isDestination.value) ||
    (!isDestination.value && workspaceOpen.value) ||
    (isDestination.value && !mobileDestinationRoot.value)
)

watch(
  () => (isMobile.value && !slideOut.value ? shownKey.value !== null : !showChatSidebar.value),
  () => {
    programmaticBack.value = false
  },
  { immediate: true }
)

const LIST_SLIDE_MS = 300
const listEnterDelayBase = computed(() => (isMobile.value ? LIST_SLIDE_MS : 80))

const displayedConversationId = ref<string | null>(null)
const displayedDraftKey = ref<string | null>(null)
const displayedKey = computed(() => displayedConversationId.value ?? displayedDraftKey.value)
const chatWorkspaceActive = computed(() => !isDestination.value)
const {
  activeWorkspace,
  workspaceOpen,
  previewClosing,
  previewFile,
  hasTerminalTabs,
  toolSourceRequest,
  closeFile: handleClosePreview,
  closeTerminal: handleCloseTerminalPane,
  closeToolSource: handleCloseToolSource,
  setRoot: setWorkspaceRoot,
} = useWorkspaceSlot({
  isMobile,
  isDesktop: isPreviewDesktop,
  conversationId: displayedConversationId,
  draftKey: displayedDraftKey,
  active: chatWorkspaceActive,
  historyKey: 'workspace-chat',
})

const initialContentPending = ref(false)
const listInsetReady = ref(false)
let initialContentTimer: ReturnType<typeof setTimeout> | undefined
const finishInitialEntry = () => {
  clearTimeout(initialContentTimer)
  initialContentPending.value = false
  if (isMobile.value && displayedKey.value) listInsetReady.value = true
}
const onSheetTransitionEnd = (event: TransitionEvent) => {
  if (event.target !== event.currentTarget || event.propertyName !== 'transform') return
  finishInitialEntry()
  hideParkedContent()
}
onUnmounted(() => clearTimeout(initialContentTimer))

watch(
  shownKey,
  (newKey, previousKey) => {
    if (
      newKey &&
      previousKey === null &&
      displayedKey.value === null &&
      isMobile.value &&
      !window.matchMedia('(prefers-reduced-motion: reduce)').matches
    )
      initialContentPending.value = true
    if (initialContentPending.value) {
      clearTimeout(initialContentTimer)
      initialContentTimer = setTimeout(finishInitialEntry, MOTION.layout.duration + 50)
    }
    if (newKey !== null) {
      displayedConversationId.value = activeConversationId.value
      displayedDraftKey.value = activeConversationId.value === null ? newKey : null
      if (!initialContentPending.value) listInsetReady.value = true
    } else if (previousKey && isMobile.value) {
      finishInitialEntry()
    }
  },
  { immediate: true }
)
watch(
  () => drafts.adopted[displayedDraftKey.value ?? ''],
  (branch) => {
    if (branch) [displayedConversationId.value, displayedDraftKey.value] = [branch, null]
  }
)

const displayedConversation = computed(() =>
  conversations.value.find((c) => c.id === displayedConversationId.value)
)

const mobileConversationStack = computed(
  () =>
    isMobile.value &&
    !slideOut.value &&
    !exitingSettings.value &&
    (!isDestination.value || mobileDestinationRoot.value) &&
    !workspaceOpen.value
)
const mobileListRevealed = computed(
  () =>
    mobileConversationStack.value &&
    conversationPeek.value &&
    !!displayedKey.value &&
    !contentActive.value &&
    sidebarView.value === 'conversations' &&
    !isDestination.value
)
const mobileSheetParked = computed(
  () => mobileConversationStack.value && !contentActive.value && !mobileListRevealed.value
)
const sheetSnaps = computed(
  () => mobileConversationStack.value && (instantBack.value || settlingSettingsExit.value)
)
const resumeConversation = () => {
  if (displayedConversationId.value) openConversation(displayedConversationId.value)
  else if (displayedDraftKey.value) openDraft(displayedDraftKey.value)
}

const parkedContentHidden = ref(mobileSheetParked.value)
let parkedHideTimer: ReturnType<typeof setTimeout> | undefined
const hideParkedContent = () => {
  clearTimeout(parkedHideTimer)
  if (mobileSheetParked.value) parkedContentHidden.value = true
}
watch(mobileSheetParked, (parked) => {
  clearTimeout(parkedHideTimer)
  if (!parked) {
    parkedContentHidden.value = false
    return
  }
  if (sheetSnaps.value || window.matchMedia('(prefers-reduced-motion: reduce)').matches)
    afterPaint(hideParkedContent)
  else parkedHideTimer = setTimeout(hideParkedContent, 1000)
})
onUnmounted(() => clearTimeout(parkedHideTimer))
const conversationSheet = ref<HTMLElement | null>(null)
watch(mobileListRevealed, async (revealed, wasRevealed) => {
  await nextTick()
  if (revealed) sidebarEl.value?.focus({ preventScroll: true })
  else if (wasRevealed && shownKey.value) {
    conversationSheet.value
      ?.querySelector<HTMLButtonElement>('[data-mobile-list-trigger]')
      ?.focus({ preventScroll: true })
  }
})

const displayedMessages = computed(() => {
  if (initialContentPending.value) return []
  return displayMessages(displayedKey.value) ?? []
})

const displayedIsRunning = computed(() => isConversationRunning(displayedKey.value))
const displayedIsStreaming = computed(() => isConversationStreaming(displayedKey.value))
const toolSourceKey = ref<string | null>(null)
watch(
  toolSourceRequest,
  (request) => {
    toolSourceKey.value = request ? displayedKey.value : null
  },
  { flush: 'sync', immediate: true }
)
const toolSourceRunActive = computed(() =>
  isConversationRunning(toolSourceKey.value ?? displayedKey.value)
)
const mobileWorkspaceOverlay = computed(
  () => isMobile.value && workspaceOpen.value && !isDestination.value
)
const sidebarOffscreen = computed(() => isMobile.value && contentActive.value && !slideOut.value)

const RESIZE_STEP = 16
// Only the selection survives a destination switch. The panes release requests,
// blobs and subscriptions on unmount.
const fileSelection = ref<{ directory: string; entryId: string; file: PreviewFile } | null>(null)
const environmentTab = ref<{ id: string; tab: 'files' | 'terminal' | 'previews' } | null>(null)
const environmentFile = ref<PreviewFile | null>(null)
const filesDetail = ref<InstanceType<typeof FileSpaceDetailView> | null>(null)
const envDetail = ref<InstanceType<typeof EnvironmentDetailView> | null>(null)
const {
  parkedOffscreen,
  sidebarEl,
  sidebarStyle,
  sidebarHidden,
  sidebarWidth,
  sidebarMinWidth,
  sidebarMaxWidth,
  listHidden,
  listExpanded,
  isDraggingHandle,
  setContainer,
  onHandlePointerDown,
  nudgeWidth,
  toggleCollapse,
  compact,
  drawerOpen,
  drawerWidth,
  closeDrawer,
  hideList,
} = useDesktopSidebar(
  showChatSidebar,
  sidebarView,
  conversationListCompact,
  isMobile,
  slideOut,
  () =>
    isDestination.value
      ? !!(filesDetail.value?.previewOpen || envDetail.value?.previewOpen)
      : workspaceOpen.value
)
watch(isSettings, closeDrawer)
const sidebarCollapsed = computed(() => desktopChrome.value && !listExpanded.value)

// Single-plate inspector width metrics for the Chat `.detail-plate`.
const {
  inspectorWidth: chatInspectorWidth,
  minWidth: chatInspectorMinWidth,
  maxWidth: chatInspectorMaxWidth,
  isOverlay: chatInspectorOverlay,
  layoutAttr: chatLayoutAttr,
  plateStyle: chatPlateStyle,
  setPlate: setChatPlate,
  grow: growChatInspector,
  shrink: shrinkChatInspector,
} = useInspectorMetrics({ mode: 'chat', persist: true })

const onTrackTransitionEnd = (e: TransitionEvent) => {
  if (e.propertyName === 'translate' || e.propertyName === 'transform') finishSettingsExit()
}

const bindRoot = (el: unknown) => {
  setContainer((el as HTMLElement) ?? null)
}

const bindChatPlate = (el: unknown) => {
  const element = (el as HTMLElement) ?? null
  setChatPlate(element)
  setWorkspaceRoot(element)
}

const suppressBreakpointTransition = ref(false)
const SLIDE_MS = 350

const desktopChrome = computed(() => !isMobile.value || slideOut.value)
const chatHostedInPlate = computed(() => desktopChrome.value && !isMobile.value)
const mobileNavVisible = computed(
  () =>
    !desktopChrome.value &&
    !mobileWorkspaceOverlay.value &&
    (mobileDestinationRoot.value || !contentActive.value)
)

const mobileNavRevealed = ref(mobileNavVisible.value)
watch(
  [mobileNavVisible, instantBack, suppressBreakpointTransition],
  ([visible, instant, breakpoint], _previous, onCleanup) => {
    if (
      !visible ||
      instant ||
      breakpoint ||
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      mobileNavRevealed.value = visible
      return
    }
    if (mobileNavRevealed.value) return
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => {
        mobileNavRevealed.value = true
      })
    })
    onCleanup(() => cancelAnimationFrame(frame))
  },
  { flush: 'post' }
)

const afterPaint = (fn: () => void) => requestAnimationFrame(() => requestAnimationFrame(fn))

let farewellFallback: ReturnType<typeof setTimeout> | undefined
const finishFarewell = () => {
  if (!slideOut.value) return
  if (farewellFallback !== undefined) {
    clearTimeout(farewellFallback)
    farewellFallback = undefined
  }
  sidebarEl.value?.removeEventListener('transitionend', onFarewellTransitionEnd)
  suppressBreakpointTransition.value = true
  slideOut.value = false
  parkedOffscreen.value = false
  afterPaint(() => {
    suppressBreakpointTransition.value = false
  })
}
const onFarewellTransitionEnd = (e: TransitionEvent) => {
  if (e.target !== sidebarEl.value || e.propertyName !== 'margin-left') return
  finishFarewell()
}
const armFarewellFinish = () => {
  sidebarEl.value?.addEventListener('transitionend', onFarewellTransitionEnd)
  farewellFallback = setTimeout(finishFarewell, SLIDE_MS)
}

onUnmounted(() => {
  clearSettingsExit()
  if (farewellFallback !== undefined) clearTimeout(farewellFallback)
  sidebarEl.value?.removeEventListener('transitionend', onFarewellTransitionEnd)
})

watch(
  isMobile,
  (mobile) => {
    if (!mobile) {
      suppressBreakpointTransition.value = true
      parkedOffscreen.value = true
      afterPaint(() => {
        suppressBreakpointTransition.value = false
        parkedOffscreen.value = false
      })
      return
    }
    if (contentActive.value) {
      slideOut.value = true
      parkedOffscreen.value = false
      afterPaint(() => {
        parkedOffscreen.value = true
      })
      armFarewellFinish()
      return
    }
    suppressBreakpointTransition.value = true
    afterPaint(() => {
      suppressBreakpointTransition.value = false
    })
  },
  { flush: 'sync' }
)
</script>

<template>
  <component
    :is="ui.layout"
    v-if="ui?.layout"
    :conversation-id="displayedConversationId ?? undefined"
  />
  <ChatViewportNotice v-model:message="sessionActionError" />
  <div
    :ref="bindRoot"
    class="h-app w-full overflow-hidden text-ink relative z-[1]"
    :class="[
      { 'is-resizing': isDraggingHandle },
      isMobile && isFiles
        ? 'workspace-material workspace-material-under workspace-material-flat'
        : 'bg-muted/20 md:bg-transparent',
    ]"
  >
    <div
      class="file-preview-track flex h-full md:!translate-none"
      :class="[
        {
          'mobile-conversation-stack': mobileConversationStack,
          'mobile-list-revealed': mobileListRevealed,
          'mobile-sheet-parked': mobileSheetParked,
          'mobile-native-back': sheetSnaps,
        },
        isMobile && !suppressBreakpointTransition && !instantBack
          ? 'transition-transform ease-layout duration-(--motion-layout-duration)'
          : 'transition-none',
        sidebarOffscreen ? '-translate-x-full' : '',
        slideOut ? '!translate-x-0' : '',
      ]"
      @transitionend.self="onTrackTransitionEnd"
    >
      <!-- Sidebar -->
      <div
        ref="sidebarEl"
        tabindex="-1"
        :inert="sidebarOffscreen || mobileWorkspaceOverlay || undefined"
        :aria-hidden="(sidebarOffscreen && isDestination) || mobileWorkspaceOverlay || undefined"
        class="w-full shrink-0 h-full relative sidebar-container z-30 flex md:flex-row md:gap-[var(--shell-seam)] md:py-[var(--shell-edge)] md:pl-[var(--shell-edge)] md:pr-0"
        :class="[
          slideOut
            ? '!flex-row gap-[var(--shell-seam)] py-[var(--shell-edge)] pl-[var(--shell-edge)] pr-0 transition-[width,margin] duration-300 ease-in-out'
            : suppressBreakpointTransition
              ? 'transition-none'
              : 'transition-[margin] duration-300 ease-in-out',
        ]"
        :style="sidebarStyle"
        @keydown.esc="!$event.defaultPrevented && closeDrawer()"
      >
        <SidebarNavBar
          v-if="desktopChrome"
          :aria-label="t('nav.primary')"
          class="w-10 shrink-0"
          orientation="vertical"
          :active-view="sidebarView"
          :settings-active="isSettings"
          :show-cloud-space="showCloudSpace"
          :show-containers="showContainers"
          @navigate="handleNavigate"
          @settings="toggleSettings"
        />
        <div
          class="sidebar-list contents md:flex flex-1 min-w-0 min-h-0"
          :class="{
            'sidebar-drawer': compact,
            'is-open': drawerOpen,
            'opacity-0 overflow-hidden': listHidden && !compact,
          }"
          :role="compact && drawerOpen ? 'region' : undefined"
          :aria-label="compact && drawerOpen ? t('nav.sidebarRegion') : undefined"
          :style="compact ? { width: `${drawerWidth - SHELL_CHROME}px` } : undefined"
          :inert="listHidden || undefined"
        >
          <SettingsList
            v-if="isSettings"
            embedded
            :collapsed="sidebarCollapsed"
            :full-bleed="fullBleed"
            :active-section="effectiveSettingsSection"
            class="flex-1 min-w-0 min-h-0"
            @select="goToSettings"
          />
          <ChatSidebar
            v-if="sidebarView === 'conversations' && !isFiles && !isEnvironments"
            v-show="!isSettings"
            class="flex-1 min-w-0 min-h-0"
            :class="{
              'mobile-message-list': mobileConversationStack && conversationPeek && listInsetReady,
            }"
            :conversations="listedConversations"
            :activities="activities"
            :active-id="displayedKey"
            :collapsed="sidebarCollapsed"
            :skip-enter-animation="mobileConversationStack || instantBack"
            :action-pending-id="sessionActionPendingId"
            :enter-delay-base="listEnterDelayBase"
            :collapsible="desktopChrome"
            :feed-state="activityFeed.state.value"
            :sync="isMobile ? activityFeed.sync : undefined"
            @hide="hideList"
            @pin="(id, pinned) => runSessionAction(id, () => pinConversation(id, pinned))"
            @read="(id, read) => runSessionAction(id, () => markConversationRead(id, read))"
            @delete="(id) => runSessionAction(id, () => deleteConversation(id))"
            @select="openRow"
            @create="handleCreateConversation"
          />
          <FileSpaceMasterTree
            v-else-if="showCloudSpace && !isSettings && (isFiles || sidebarView === 'cloud-space')"
            class="flex-1 min-w-0 min-h-0"
            :active-path="filesPath"
            :active-file-id="!isFiles ? chatFilePreview.currentFile?.id : fileSelection?.file.id"
            :collapsed="sidebarCollapsed"
            :inactive="listHidden || sidebarOffscreen || mobileWorkspaceOverlay"
            :in-chat="!isFiles && !isMobile"
            embedded
            :full-bleed="fullBleed"
            @select="openFilesPath"
            @open-manager="openFilesPath"
            @preview-file="handleTreePreviewFile"
            @quote-file="
              (f) =>
                handleQuoteFile({
                  id: f.id,
                  fileId: f.file_id || f.id,
                  name: f.name,
                  path: f.path,
                  size: f.size,
                  contentType: f.content_type,
                })
            "
          />
          <EnvironmentsMasterList
            v-else-if="
              showContainers && !isSettings && (isEnvironments || sidebarView === 'containers')
            "
            class="flex-1 min-w-0 min-h-0"
            :active-id="environmentId"
            :detail-visible="isEnvironments && isDesktop"
            :collapsed="sidebarCollapsed"
            embedded
            :full-bleed="fullBleed"
            @select="handleSelectEnvironment"
          />
        </div>
        <!-- Sidebar resize handle (kept intact; inspector grip bar removed). -->
        <div
          class="resize-handle hidden md:flex absolute top-0 -right-3 w-3 h-full z-50 items-center justify-center cursor-col-resize touch-none select-none focus-visible:outline-none"
          :class="{ 'is-dragging': isDraggingHandle }"
          role="separator"
          aria-orientation="vertical"
          tabindex="0"
          :aria-label="
            drawerOpen
              ? t('layout.collapseSidebar')
              : listExpanded
                ? t('layout.resizeSidebar')
                : t('layout.expandSidebar')
          "
          :aria-valuemin="sidebarMinWidth"
          :aria-valuemax="Math.round(sidebarMaxWidth)"
          :aria-valuenow="listExpanded && !compact ? Math.round(sidebarWidth) : sidebarMinWidth"
          :title="
            drawerOpen
              ? t('layout.collapseSidebar')
              : listExpanded
                ? t('layout.resizeSidebarHint')
                : t('layout.expandSidebar')
          "
          @pointerdown="onHandlePointerDown"
          @click="compact && toggleCollapse()"
          @keydown.left.prevent="nudgeWidth(-RESIZE_STEP)"
          @keydown.right.prevent="nudgeWidth(RESIZE_STEP)"
          @keydown.enter.prevent="toggleCollapse"
          @keydown.space.prevent="toggleCollapse"
        >
          <span class="resize-grip w-1 h-12 rounded-full transition-colors duration-200" />
        </div>
      </div>

      <!-- Content Area: single-plate chat + inspector, or full-canvas destination -->
      <div
        ref="conversationSheet"
        :inert="(!contentActive && !mobileListRevealed) || mobileWorkspaceOverlay || undefined"
        :aria-hidden="mobileWorkspaceOverlay || undefined"
        class="conversation-sheet w-full shrink-0 md:flex-1 md:min-w-0 min-h-0 flex flex-col h-full relative"
        :class="[
          contentActive ? 'transition-[padding] duration-300 ease-in-out' : 'p-3',
          slideOut ? '!flex-1 !shrink min-w-0' : '',
        ]"
        :style="
          contentActive || exitingSettings
            ? {
                padding: chatImmersive
                  ? '0px'
                  : 'var(--shell-edge) var(--shell-edge) var(--shell-edge) var(--shell-seam)',
              }
            : undefined
        "
        @pointerdown.capture="closeDrawer"
        @focusin="closeDrawer"
        @click.capture="closeDrawer"
        @transitionend.self="onSheetTransitionEnd"
      >
        <SettingsView
          v-if="isSettings && (!isMobile || settingsSectionMobile || exitingSettings)"
          :retained-section="exitingSettings?.section"
          :retained-sub="exitingSettings?.sub"
          :mobile="isMobile"
          :full-bleed="fullBleed"
          class="w-full h-full"
          @back="leaveSettingsSection"
        />

        <EnvironmentDetailView
          v-if="isEnvironments && showContainers && (!isMobile || !!environmentId)"
          ref="envDetail"
          v-model:selection="environmentTab"
          v-model:preview="environmentFile"
          :active-id="environmentId"
          :mobile="isMobile"
          :full-bleed="fullBleed"
          class="w-full h-full"
          @back="leaveEnvironmentDetail"
          @select="handleSelectEnvironment"
          @open-conversation="openConversation"
        />

        <FileSpaceDetailView
          v-if="isFiles && showCloudSpace && (!isMobile || mobileFilesDetail)"
          ref="filesDetail"
          v-model:selection="fileSelection"
          :active-path="filesPath"
          :mobile="isMobile"
          :full-bleed="fullBleed"
          class="w-full h-full"
          @back="leaveFilesDetail"
          @navigate="openFilesPath"
          @quote-file="handleQuoteFile"
        />

        <div
          v-if="storeInitError"
          class="absolute top-3 left-1/2 -translate-x-1/2 z-40 px-3 py-1.5 text-xs text-destructive bg-destructive/10 rounded-md"
        >
          {{ t('layout.storeInitError') }}
        </div>

        <!-- Unified single 20px glass plate wrapping Chat + DesktopWorkspaceHost -->
        <div
          v-if="
            (displayedKey || mobileConversationStack) && (!isDestination || mobileConversationStack)
          "
          v-show="!parkedContentHidden"
          :ref="bindChatPlate"
          class="conversation-content detail-plate w-full h-full min-h-0 flex relative overflow-hidden"
          :class="
            chatHostedInPlate
              ? 'workspace-material workspace-material-under rounded-2xl border'
              : ''
          "
          :style="chatHostedInPlate ? chatPlateStyle : undefined"
          :data-inspector-layout="chatHostedInPlate ? chatLayoutAttr : undefined"
          :inert="mobileListRevealed || !displayedKey || undefined"
          :aria-hidden="mobileListRevealed || !displayedKey || undefined"
        >
          <div
            :inert="(chatHostedInPlate && workspaceOpen && chatInspectorOverlay) || undefined"
            class="split-main flex-1 min-w-0 min-h-0 h-full flex flex-col"
          >
            <ChatCard
              ref="chatCardRef"
              :configuration-active="!isDestination && !!displayedKey && !initialContentPending"
              :connected="activityFeed.state.value === 'live'"
              :conversation="displayedConversation"
              :messages="displayedMessages"
              :history-loading="initialContentPending || isLoadingMessages"
              :reading-active="!mobileListRevealed && !isDestination && !!displayedKey"
              :conversation-title="displayedConversation?.title"
              :is-streaming="displayedIsStreaming"
              :is-running="displayedIsRunning"
              :conversation-id="displayedConversationId"
              :draft-key="displayedDraftKey"
              :full-bleed="fullBleed"
              :immersive="chatImmersive"
              :hosted-in-plate="chatHostedInPlate"
              class="w-full h-full"
              @map-target="
                (target) =>
                  displayedConversationId && selectMapTarget(displayedConversationId, target)
              "
              @send="sendMessage"
              @regenerate="
                ({ messageId, selection }) =>
                  displayedKey && regenerateMessage(displayedKey, messageId, selection)
              "
              @continue="
                ({ switchChannel, channel, selection }) =>
                  displayedConversationId &&
                  continueRun(displayedConversationId, selection, { switchChannel, channel })
              "
              @edit-message="
                ({ messageId, text, attachments, selection }) =>
                  displayedKey && editMessage(displayedKey, messageId, text, selection, attachments)
              "
              @switch-branch="
                (sessionId) =>
                  displayedConversationId && switchMessageBranch(displayedConversationId, sessionId)
              "
              @stop="stopStreaming(displayedKey)"
              @back="goBack"
              @open-files="openFilesPath"
              @open-settings="goToSettings"
            />
          </div>

          <DesktopWorkspaceHost
            v-if="!isDestination"
            :active-workspace="activeWorkspace"
            :workspace-open="workspaceOpen"
            :closing="previewClosing"
            :has-file="!!previewFile"
            :has-tool-source="!!toolSourceRequest"
            :has-terminal="hasTerminalTabs"
            :messages="displayedMessages"
            :tool-source-run-active="toolSourceRunActive"
            :mobile="isMobile"
            :inspector-width="chatInspectorWidth"
            :min-width="chatInspectorMinWidth"
            :max-width="chatInspectorMaxWidth"
            :is-overlay="chatInspectorOverlay"
            @close-file="handleClosePreview"
            @close-tool-source="handleCloseToolSource"
            @close-terminal="handleCloseTerminalPane"
            @file-saved="bumpFileSpaceTree"
            @open-in-destination="handleOpenInDestination"
            @grow="growChatInspector"
            @shrink="shrinkChatInspector"
          />
        </div>
        <button
          v-if="mobileListRevealed"
          type="button"
          class="conversation-resume absolute inset-0 z-50 cursor-pointer rounded-[inherit] focus-visible:-outline-offset-4"
          :aria-label="t('layout.resumeConversation')"
          @click="resumeConversation"
        />
      </div>
    </div>

    <!-- Global navigation floats above both layers on mobile. -->
    <div
      v-show="!desktopChrome"
      class="mobile-nav-shell absolute inset-x-3 bottom-[max(0.75rem,env(safe-area-inset-bottom))] z-[60]"
      :class="{
        'mobile-nav-hidden': !mobileNavRevealed,
        'mobile-nav-instant': suppressBreakpointTransition || instantBack,
      }"
      :inert="!mobileNavRevealed || undefined"
      :aria-hidden="!mobileNavRevealed || undefined"
    >
      <SidebarNavBar
        :aria-label="t('nav.primary')"
        class="relative w-full"
        orientation="horizontal"
        :active-view="sidebarView"
        :settings-active="isSettings"
        :show-cloud-space="showCloudSpace"
        :show-containers="showContainers"
        @navigate="handleNavigate"
        @settings="toggleSettings"
      />
    </div>
  </div>
</template>

<style scoped src="./chatLayoutMobile.css"></style>

<style scoped src="./chatLayoutSidebar.css"></style>
