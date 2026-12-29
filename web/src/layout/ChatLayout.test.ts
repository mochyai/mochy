import { afterEach, describe, expect, it, vi } from 'vitest'
import { h, ref, type Ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { Conversation, Message } from '@/features/chat/types'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useFilePreviewStore } from '@/features/file-preview'
import { useContainerTerminalStore } from '@/features/container-terminal'
import { useToolSourceStore } from '@/features/chat/stores/toolSourceStore'
import ChatLayout from './ChatLayout.vue'

// Opening a terminal reads its container over the network first; the layout has no
// part in that. Hoist the mock so every import of the store sees it.
vi.mock('@/features/container-terminal/api/terminalApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/container-terminal/api/terminalApi')>()),
  preflightTerminal: async () => {},
}))

// Module mocks are stable. Their composables read the fresh fixture on mount.
let current: ReturnType<typeof setupMocks>

const setupMocks = (
  mobile = false,
  initialConversation: string | null = 'c-1',
  reducedMotion = false
) => {
  if (mobile) {
    const media = window.matchMedia('(max-width: 767.98px)')
    vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
      ...media,
      media: query,
      matches:
        query === '(max-width: 767.98px)' ||
        (reducedMotion && query === '(prefers-reduced-motion: reduce)'),
    }))
  }
  const activeConversationId = ref<string | null>(null)
  const conversations = ref<Conversation[]>([
    {
      id: 'c-1',
      title: 'Restored conversation',
      updatedAt: 1,
      unreadCount: 0,
    },
  ])
  const messages = ref<Record<string, Message[]>>({
    'c-1': [
      {
        id: 'm-1',
        conversationId: 'c-1',
        role: 'assistant',
        content: 'loaded message',
        timestamp: 1,
        status: 'sent',
      },
    ],
  })
  const isLoadingMessages = ref(false)
  const isSettings = ref(false)
  const isEnvironments = ref(false)
  const isFiles = ref(false)
  const isDestination = ref(false)
  const environmentId = ref('')
  const filesPath = ref('')
  const mobileFilesDetail = ref(false)
  const openConversation = vi.fn((id: string) => {
    activeConversationId.value = id
  })
  // Opening a draft from its route: no conversation is active then.
  const openDraft = vi.fn((key: string) => {
    activeConversationId.value = null
    useDraftStore().open(key)
  })
  const sidebarView = ref<'conversations' | 'cloud-space' | 'containers'>('conversations')
  const setSidebarView = vi.fn((view: 'conversations' | 'cloud-space' | 'containers') => {
    sidebarView.value = view
  })
  const cloudSpace = ref(false)
  const sandboxes = ref<string[]>([])
  const machinesEnabled = ref(false)
  const state = {
    initialConversation,
    activeConversationId,
    showChatSidebar: ref(true),
    autoHidden: ref(false),
    sidebarView,
    setSidebarView,
    cloudSpace,
    sandboxes,
    machinesEnabled,
    loadCapabilities: vi.fn(async () => {}),
    conversations,
    activities: ref<Record<string, { running?: boolean }>>({}),
    messages,
    isLoadingMessages,
    isSettings,
    isEnvironments,
    isFiles,
    isDestination,
    environmentId,
    filesPath,
    mobileFilesDetail,
    leaveDestination: vi.fn<() => Promise<unknown>>(async () => undefined),
    goToEnvironments: vi.fn<() => Promise<unknown>>(async () => undefined),
    goToFiles: vi.fn<() => Promise<unknown>>(async () => undefined),
    settingsSection: ref(''),
    nativeTraversal: ref(false),
    openConversation,
    navigateBack: vi.fn(() => {
      activeConversationId.value = null
    }),
    openDraft,
    selectConversation: vi.fn((id: string) => {
      activeConversationId.value = id
    }),
    switchMessageBranch: vi.fn(),
    stopStreaming: vi.fn(),
    loadCatalog: vi.fn(async () => {}),
    loadProviders: vi.fn(async () => {}),
    loadOfficialChannels: vi.fn(async () => {}),
    loadRequestFormats: vi.fn(async () => {}),
    idle: [] as Array<() => void>,
    historyLayers: {} as Record<string, { open: Readonly<Ref<boolean>>; close: () => void }>,
  }

  current = state
  return state
}

vi.mock('@/shared/stores/capabilitiesStore', () => ({
  useCapabilitiesStore: () => {
    const state = current
    return {
      get cloudSpace() {
        return state.cloudSpace.value
      },
      get sandboxes() {
        return state.sandboxes.value
      },
      get machinesEnabled() {
        return state.machinesEnabled.value
      },
      load: state.loadCapabilities,
    }
  },
}))

vi.mock('@/features/provider', () => ({
  useModelCatalogStore: () => ({
    syncing: false,
    loadFromApi: current.loadCatalog,
  }),
  useProviderStore: () => ({
    syncing: false,
    loadFromApi: current.loadProviders,
    loadRequestFormats: current.loadRequestFormats,
  }),
  useOfficialChannelStore: () => ({
    loadFromApi: current.loadOfficialChannels,
  }),
}))

vi.mock('@/shared/composables/useDestinationNav', () => ({
  useDestinationNav: () => ({
    isSettings: current.isSettings,
    isEnvironments: current.isEnvironments,
    isFiles: current.isFiles,
    isDestination: current.isDestination,
    settingsSection: current.settingsSection,
    settingsSub: ref([]),
    environmentId: current.environmentId,
    filesPath: current.filesPath,
    mobileFilesDetail: current.mobileFilesDetail,
    leaveDestination: current.leaveDestination,
    toggleSettings: vi.fn(),
    goToSettings: vi.fn(),
    leaveSettingsSection: vi.fn(),
    goToEnvironments: current.goToEnvironments,
    leaveEnvironmentDetail: vi.fn(),
    goToFiles: current.goToFiles,
    leaveFilesDetail: vi.fn(),
  }),
}))

// Idle work runs only when a test runs it.
vi.mock('@/shared/lib/mermaidLoader', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/shared/lib/mermaidLoader')>()),
  whenIdle: (task: () => void) => current.idle.push(task),
}))

vi.mock('@/shared/composables/useNativeTraversal', () => ({
  useNativeTraversal: () => current.nativeTraversal,
}))

vi.mock('@/shared/composables/useHistoryLayer', () => ({
  useHistoryLayer: (key: string, open: Readonly<Ref<boolean>>, close: () => void) => {
    current.historyLayers[key] = { open, close }
  },
}))

vi.mock('@/features/chat', () => ({
  useChatShell: () => {
    const state = current
    return {
      conversations: state.conversations,
      activities: state.activities,
      messages: state.messages,
      // As useChat's: a draft's exchange, the view over an entry, else its messages.
      displayMessages: (key: string | null) =>
        useDraftStore().get(key)?.messages ??
        useChatStore().viewMessages(key) ??
        state.messages.value[key ?? ''],
      activeConversationId: state.activeConversationId,
      isLoadingMessages: state.isLoadingMessages,
      sendMessage: vi.fn(),
      regenerateMessage: vi.fn(),
      selectConversation: state.selectConversation,
      switchMessageBranch: state.switchMessageBranch,
      isConversationStreaming: vi.fn(() => false),
      isConversationRunning: vi.fn(
        (id: string | null) => !!id && state.activities.value[id]?.running === true
      ),
      stopStreaming: state.stopStreaming,
      showChatSidebar: state.showChatSidebar,
      sidebarView: state.sidebarView,
      setSidebarView: state.setSidebarView,
      activityFeed: { state: ref('live'), sync: vi.fn(async () => {}) },
    }
  },
  useSidebarResize: () => ({
    sidebarWidth: ref(344),
    drawerWidth: ref(344),
    autoHidden: current.autoHidden,
    isDragging: ref(false),
    setContainer: vi.fn(),
    onPointerDown: vi.fn(),
    nudgeWidth: vi.fn(),
    toggleCollapse: vi.fn(),
    hidden: ref(false),
  }),
}))

vi.mock('@/features/chat/composables/useConversationRoute', () => ({
  useConversationRoute: (
    _activeConversationId: Ref<string | null>,
    selectConversation: (id: string) => void
  ) => {
    if (current.initialConversation) selectConversation(current.initialConversation)
    return {
      openConversation: current.openConversation,
      openDraft: current.openDraft,
      goBack: current.navigateBack,
      shownLocation: ref({ name: 'chat' }),
    }
  },
}))

const makeStub = (name: string, props?: string[]) => ({
  name,
  ...(props ? { props } : {}),
  setup: () => () => h('div'),
})

const ChatSidebarCreateStub = {
  name: 'ChatSidebar',
  emits: ['create'],
  setup(_props: unknown, { emit }: { emit: (event: 'create') => void }) {
    return () =>
      h(
        'button',
        {
          'data-testid': 'new-chat',
          onClick: () => emit('create'),
        },
        'new'
      )
  },
}

// Says which row the list highlights.
const ChatSidebarRowStub = {
  name: 'ChatSidebar',
  props: { activeId: String },
  setup(props: { activeId?: string }) {
    return () => h('nav', { 'data-testid': 'list', 'data-active-id': props.activeId })
  },
}

const ChatCardStub = {
  name: 'ChatCard',
  emits: ['back', 'switch-branch', 'stop'],
  props: {
    conversationId: String,
    historyLoading: Boolean,
    conversationTitle: String,
    messages: {
      type: Array,
      default: () => [],
    },
  },
  setup(props: {
    conversationId?: string
    conversationTitle?: string
    messages?: unknown[]
    historyLoading?: boolean
  }) {
    return () =>
      h('section', {
        'data-testid': 'chat-card',
        'data-conversation-id': props.conversationId,
        'data-title': props.conversationTitle,
        'data-history-loading': String(!!props.historyLoading),
        'data-message-count': String((props.messages ?? []).length),
      })
  },
}

const paneStubs = {
  ChatCard: ChatCardStub,
  ChatSidebar: makeStub('ChatSidebar'),
  FileSpaceMasterTree: makeStub('FileSpaceMasterTree'),
  FileSpaceDetailView: makeStub('FileSpaceDetailView'),
  EnvironmentsMasterList: makeStub('EnvironmentsMasterList'),
  EnvironmentDetailView: makeStub('EnvironmentDetailView'),
  SettingsList: makeStub('SettingsList'),
  SettingsView: makeStub('SettingsView'),
}
const stubs = { ...paneStubs, SidebarNavBar: makeStub('SidebarNavBar') }
const settingsStubs = { ...stubs, SettingsPanel: makeStub('SettingsPanel') }

describe('ChatLayout', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.clearAllMocks()
  })

  it('prepares the initial mobile sheet offscreen and reuses its card and navigation', async () => {
    const state = setupMocks(true, null)
    const wrapper = mount(ChatLayout, { global: { stubs } })
    await flushPromises()
    const sheet = wrapper.get('.conversation-sheet').element
    const card = wrapper.get('[data-testid="chat-card"]').element
    const nav = wrapper.get('.mobile-nav-shell').element
    const list = wrapper.findComponent({ name: 'ChatSidebar' }).element
    state.isSettings.value = true
    state.isDestination.value = true
    await flushPromises()
    expect(wrapper.findComponent({ name: 'ChatSidebar' }).element).toBe(list)
    expect((list as HTMLElement).style.display).toBe('none')
    state.isSettings.value = false
    state.isDestination.value = false
    await flushPromises()
    expect(wrapper.findComponent({ name: 'ChatSidebar' }).element).toBe(list)
    expect((list as HTMLElement).style.display).not.toBe('none')
    expect(wrapper.find('.mobile-sheet-parked').exists()).toBe(true)
    expect(wrapper.find('.conversation-resume').exists()).toBe(false)
    expect(wrapper.get('.conversation-sheet').attributes('inert')).toBeDefined()

    state.openConversation('c-1')
    await flushPromises()
    expect(wrapper.find('.mobile-sheet-parked').exists()).toBe(false)
    expect(wrapper.get('.conversation-sheet').element).toBe(sheet)
    expect(wrapper.get('[data-testid="chat-card"]').element).toBe(card)
    expect(wrapper.get('.mobile-nav-shell').element).toBe(nav)
    // Hiding a conversation's nav must preserve its rendered offscreen origin.
    expect((nav as HTMLElement).style.display).not.toBe('none')
    expect(nav.classList.contains('mobile-nav-hidden')).toBe(true)
    expect(nav.hasAttribute('inert')).toBe(true)
    expect(nav.getAttribute('aria-hidden')).toBe('true')
    // Rendering the first history waits for the lightweight sheet to arrive.
    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-message-count')).toBe('0')
    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-history-loading')).toBe('true')
    expect(wrapper.find('.mobile-message-list').exists()).toBe(false)
    await wrapper
      .get('.conversation-sheet')
      .trigger('transitionend', { propertyName: 'border-radius' })
    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-message-count')).toBe('0')
    await wrapper.get('.conversation-sheet').trigger('transitionend', { propertyName: 'transform' })
    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-message-count')).toBe('1')
    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-history-loading')).toBe(
      'false'
    )
    expect(wrapper.find('.mobile-message-list').exists()).toBe(true)

    // Edge-swipe back: the router flags the traversal before the route clears the id.
    state.nativeTraversal.value = true
    state.activeConversationId.value = null
    await flushPromises()
    expect(wrapper.find('.mobile-list-revealed').exists()).toBe(true)
    expect(wrapper.get('[data-testid="chat-card"]').element).toBe(card)
    expect(wrapper.get('.mobile-nav-shell').element).toBe(nav)
    expect((nav as HTMLElement).style.display).not.toBe('none')
    expect(nav.classList.contains('mobile-nav-hidden')).toBe(false)
    expect(nav.hasAttribute('inert')).toBe(false)
    expect(nav.hasAttribute('aria-hidden')).toBe(false)
    expect(nav.classList.contains('mobile-nav-instant')).toBe(true)
    wrapper.unmount()
  })

  it.each([false, true])(
    'settles the first sheet when back interrupts entry (reduced motion: %s)',
    async (reducedMotion) => {
      const state = setupMocks(true, null, reducedMotion)
      const wrapper = mount(ChatLayout, { global: { stubs } })
      await flushPromises()
      state.openConversation('c-1')
      await flushPromises()
      if (reducedMotion) {
        expect(wrapper.get('[data-testid="chat-card"]').attributes('data-message-count')).toBe('1')
        expect(wrapper.find('.mobile-message-list').exists()).toBe(true)
      }
      state.activeConversationId.value = null
      await flushPromises()
      expect(wrapper.find('.mobile-list-revealed').exists()).toBe(true)
      expect(wrapper.find('.mobile-message-list').exists()).toBe(true)
      expect(wrapper.get('[data-testid="chat-card"]').attributes('data-history-loading')).toBe(
        'false'
      )
      wrapper.unmount()
    }
  )

  it('starts button-back motion before the browser completes history navigation', async () => {
    const state = setupMocks(true)
    state.navigateBack.mockImplementation(() => {})
    const frames: FrameRequestCallback[] = []
    const raf = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
      frames.push(callback)
      return frames.length
    })
    const wrapper = mount(ChatLayout, { global: { stubs } })
    await flushPromises()
    wrapper.findComponent(ChatCardStub).vm.$emit('back')
    await flushPromises()
    expect(state.navigateBack).toHaveBeenCalledOnce()
    expect(state.activeConversationId.value).toBe('c-1')
    expect(wrapper.find('.mobile-list-revealed').exists()).toBe(true)
    expect(wrapper.find('.mobile-native-back').exists()).toBe(false)
    expect(wrapper.get('.mobile-nav-shell').classes()).not.toContain('mobile-nav-instant')
    expect(wrapper.get('.mobile-nav-shell').classes()).toContain('mobile-nav-hidden')
    frames.shift()?.(16)
    await flushPromises()
    expect(wrapper.get('.mobile-nav-shell').classes()).toContain('mobile-nav-hidden')
    frames.shift()?.(32)
    await flushPromises()
    expect(wrapper.get('.mobile-nav-shell').classes()).not.toContain('mobile-nav-hidden')

    // Delayed popstate finishes without replaying or reversing the slide.
    state.activeConversationId.value = null
    await flushPromises()
    expect(wrapper.find('.mobile-list-revealed').exists()).toBe(true)
    expect(wrapper.find('.mobile-native-back').exists()).toBe(false)
    expect(wrapper.get('.mobile-nav-shell').classes()).not.toContain('mobile-nav-instant')
    expect(wrapper.get('.mobile-nav-shell').classes()).not.toContain('mobile-nav-hidden')
    raf.mockRestore()
    wrapper.unmount()
  })

  // The button back resets once what is shown (a conversation or a draft) is gone, so
  // the next one slides in again.
  it('on the phone a draft is a layer over the list, again after the button back', async () => {
    const state = setupMocks(true, null)
    const drafts = useDraftStore()
    state.navigateBack.mockImplementation(() => drafts.close())
    const wrapper = mount(ChatLayout, { global: { stubs } })
    await flushPromises()
    // The plate holding the card (and its inspector) is hidden from readers while
    // nothing is shown or the list is.
    const hidden = () =>
      wrapper
        .get('[data-testid="chat-card"]')
        .element.closest('.detail-plate')!
        .getAttribute('aria-hidden')
    expect(hidden()).toBe('true')
    state.openDraft(drafts.ensureEmptyDraft().key)
    await flushPromises()
    expect(hidden()).toBeNull()
    wrapper.findComponent(ChatCardStub).vm.$emit('back')
    await flushPromises()
    expect(hidden()).toBe('true')
    state.openDraft(drafts.ensureEmptyDraft().key)
    await flushPromises()
    expect(hidden()).toBeNull()
    wrapper.unmount()
  })

  describe('leaving a mobile settings section', () => {
    const mountInSection = async () => {
      const state = setupMocks(true, null)
      state.isSettings.value = true
      state.isDestination.value = true
      state.settingsSection.value = 'display'
      const wrapper = mount(ChatLayout, { global: { stubs } })
      await flushPromises()
      expect(wrapper.get('.mobile-nav-shell').classes()).toContain('mobile-nav-hidden')
      return { state, wrapper }
    }

    it('lands on the settings list without replaying motion after an edge swipe', async () => {
      const { state, wrapper } = await mountInSection()
      state.nativeTraversal.value = true
      state.settingsSection.value = ''
      await flushPromises()
      const nav = wrapper.get('.mobile-nav-shell')
      expect(nav.classes()).not.toContain('mobile-nav-hidden')
      expect(nav.classes()).toContain('mobile-nav-instant')
      expect(wrapper.get('.file-preview-track').classes()).toContain('transition-none')
      wrapper.unmount()
    })

    it('keeps the animated reveal for the in-app back button', async () => {
      const frames: FrameRequestCallback[] = []
      const raf = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
        frames.push(callback)
        return frames.length
      })
      const { state, wrapper } = await mountInSection()
      state.settingsSection.value = ''
      await flushPromises()
      const nav = wrapper.get('.mobile-nav-shell')
      expect(nav.classes()).not.toContain('mobile-nav-instant')
      expect(nav.classes()).toContain('mobile-nav-hidden')
      expect(wrapper.get('.file-preview-track').classes()).toContain('transition-transform')
      for (let i = 0; i < 2; i++) {
        frames.splice(0).forEach((frame) => frame(16 * (i + 1)))
        await flushPromises()
      }
      expect(nav.classes()).not.toContain('mobile-nav-hidden')
      raf.mockRestore()
      wrapper.unmount()
    })
  })

  it('keeps the mobile conversation mounted beside the list and restores it on tap', async () => {
    vi.useFakeTimers()
    const state = setupMocks(true)
    const wrapper = mount(ChatLayout, { global: { stubs } })
    await flushPromises()
    const card = wrapper.get('[data-testid="chat-card"]').element
    expect(wrapper.get('.sidebar-container').attributes('inert')).toBeDefined()

    // A native browser back updates the active route without invoking the button.
    state.activeConversationId.value = null
    await flushPromises()
    await vi.advanceTimersByTimeAsync(500)
    expect(wrapper.find('.mobile-list-revealed').exists()).toBe(true)
    expect(wrapper.get('[data-testid="chat-card"]').element).toBe(card)
    expect(wrapper.get('.conversation-content').attributes('inert')).toBeDefined()
    expect(wrapper.get('.sidebar-container').attributes('inert')).toBeUndefined()

    await wrapper.get('[aria-label="回到当前对话"]').trigger('click')
    expect(state.openConversation).toHaveBeenCalledWith('c-1')
    expect(wrapper.find('.mobile-list-revealed').exists()).toBe(false)
    expect(wrapper.get('[data-testid="chat-card"]').element).toBe(card)
    expect(wrapper.get('.conversation-content').attributes('inert')).toBeUndefined()

    state.activeConversationId.value = null
    state.isDestination.value = true
    state.isSettings.value = true
    await flushPromises()
    expect(wrapper.get('[data-testid="chat-card"]').element).toBe(card)
    expect(wrapper.find('.conversation-resume').exists()).toBe(false)
    expect(wrapper.find('.mobile-sheet-parked').exists()).toBe(true)
    expect(wrapper.get('.conversation-sheet').attributes('inert')).toBeDefined()

    state.settingsSection.value = 'display'
    await flushPromises()
    expect(wrapper.find('.conversation-resume').exists()).toBe(false)
    expect(wrapper.find('.mobile-conversation-stack').exists()).toBe(false)

    const settings = wrapper.findComponent({ name: 'SettingsView' }).element
    state.settingsSection.value = ''
    await flushPromises()
    // Preserve the outgoing page AND its section while the list slides back in.
    expect(wrapper.findComponent({ name: 'SettingsView' }).element).toBe(settings)
    expect(wrapper.findComponent({ name: 'SettingsView' }).attributes('retained-section')).toBe(
      'display'
    )
    expect(wrapper.find('[data-testid="chat-card"]').exists()).toBe(false)
    expect(wrapper.find('.mobile-conversation-stack').exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(150)
    expect(wrapper.find('[data-testid="chat-card"]').exists()).toBe(false)
    await wrapper.get('.file-preview-track').trigger('transitionend', { propertyName: 'translate' })
    expect(wrapper.findComponent({ name: 'SettingsView' }).exists()).toBe(false)
    expect(wrapper.find('.mobile-sheet-parked.mobile-native-back').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-card"]').exists()).toBe(true)

    // Re-entering a section cancels the old exit timer instead of unmounting it later.
    state.settingsSection.value = 'display'
    await flushPromises()
    state.settingsSection.value = ''
    await flushPromises()
    state.settingsSection.value = 'models'
    await flushPromises()
    await vi.advanceTimersByTimeAsync(400)
    expect(wrapper.findComponent({ name: 'SettingsView' }).exists()).toBe(true)
    expect(
      wrapper.findComponent({ name: 'SettingsView' }).attributes('retained-section')
    ).toBeUndefined()
    expect(wrapper.find('[data-testid="chat-card"]').exists()).toBe(false)

    // A missing transition event still releases the outgoing page (its fallback outlasts
    // the layout spring's slide).
    state.settingsSection.value = ''
    await flushPromises()
    await vi.advanceTimersByTimeAsync(500)
    expect(wrapper.findComponent({ name: 'SettingsView' }).exists()).toBe(false)
    expect(wrapper.find('.mobile-sheet-parked').exists()).toBe(true)
    wrapper.unmount()
  })

  describe('the conversation parked beside the mobile list', () => {
    afterEach(() => vi.restoreAllMocks())
    // Open c-1, then leave it for the list with the peek off so the card parks offscreen.
    const parkFrom = async ({ native }: { native: boolean }) => {
      vi.useFakeTimers()
      const state = setupMocks(true)
      usePreferenceStore().setConversationPeek(false)
      const frames: FrameRequestCallback[] = []
      vi.spyOn(window, 'requestAnimationFrame').mockImplementation((callback) => {
        frames.push(callback)
        return frames.length
      })
      const wrapper = mount(ChatLayout, { global: { stubs } })
      await flushPromises()
      const sheet = wrapper.get('.conversation-sheet')
      await sheet.trigger('transitionend', { propertyName: 'transform' })
      frames.splice(0)
      state.nativeTraversal.value = native
      state.activeConversationId.value = null
      await flushPromises()
      const frame = async () => {
        frames.splice(0).forEach((callback) => callback(0))
        await flushPromises()
      }
      const hidden = () =>
        (wrapper.get('.conversation-content').element as HTMLElement).style.display === 'none'
      return { state, wrapper, sheet, frame, hidden }
    }

    it('keeps the card rendered while it slides away, then drops it', async () => {
      const { wrapper, sheet, hidden } = await parkFrom({ native: false })
      expect(wrapper.find('.mobile-sheet-parked').exists()).toBe(true)
      expect(hidden()).toBe(false)
      await sheet.trigger('transitionend', { propertyName: 'background-color' })
      expect(hidden()).toBe(false)
      await sheet.trigger('transitionend', { propertyName: 'transform' })
      expect(hidden()).toBe(true)
      wrapper.unmount()
    })

    it('drops it even when the slide never reports its end', async () => {
      const { wrapper, hidden } = await parkFrom({ native: false })
      await vi.advanceTimersByTimeAsync(999)
      expect(hidden()).toBe(false)
      await vi.advanceTimersByTimeAsync(1)
      expect(hidden()).toBe(true)
      wrapper.unmount()
    })

    it('keeps the card for the first live frame after an edge swipe', async () => {
      const { wrapper, frame, hidden } = await parkFrom({ native: true })
      // That frame is measured against the list snapshot recorded on leaving.
      expect(hidden()).toBe(false)
      await frame()
      expect(hidden()).toBe(false)
      await frame()
      expect(hidden()).toBe(true)
      wrapper.unmount()
    })

    it('renders it again in the same frame the card is reopened', async () => {
      const { state, wrapper, sheet, hidden } = await parkFrom({ native: false })
      await sheet.trigger('transitionend', { propertyName: 'transform' })
      expect(hidden()).toBe(true)
      state.openConversation('c-1')
      await flushPromises()
      expect(wrapper.find('.mobile-sheet-parked').exists()).toBe(false)
      expect(hidden()).toBe(false)
      wrapper.unmount()
    })

    it('never drops a card that peeks beside the list', async () => {
      vi.useFakeTimers()
      const state = setupMocks(true)
      const wrapper = mount(ChatLayout, { global: { stubs } })
      await flushPromises()
      state.activeConversationId.value = null
      await flushPromises()
      await vi.advanceTimersByTimeAsync(2000)
      expect(wrapper.find('.mobile-list-revealed').exists()).toBe(true)
      expect((wrapper.get('.conversation-content').element as HTMLElement).style.display).not.toBe(
        'none'
      )
      wrapper.unmount()
    })
  })

  it('with the peek turned off, back to the list parks the conversation and gives the list its full width', async () => {
    vi.useFakeTimers()
    const state = setupMocks(true)
    usePreferenceStore().setConversationPeek(false)
    const wrapper = mount(ChatLayout, { global: { stubs } })
    await flushPromises()
    await wrapper.get('.conversation-sheet').trigger('transitionend', { propertyName: 'transform' })
    const card = wrapper.get('[data-testid="chat-card"]').element
    expect(wrapper.find('.mobile-message-list').exists()).toBe(false)

    state.activeConversationId.value = null
    await flushPromises()
    await vi.advanceTimersByTimeAsync(500)
    expect(wrapper.find('.mobile-list-revealed').exists()).toBe(false)
    expect(wrapper.find('.mobile-sheet-parked').exists()).toBe(true)
    expect(wrapper.find('.conversation-resume').exists()).toBe(false)
    expect(wrapper.find('.mobile-message-list').exists()).toBe(false)
    // Still mounted offscreen, so reopening it is instant.
    expect(wrapper.get('[data-testid="chat-card"]').element).toBe(card)
    expect(wrapper.get('.conversation-sheet').attributes('inert')).toBeDefined()
    wrapper.unmount()
  })

  it('renders the active conversation when route sync selects it during setup', async () => {
    const state = setupMocks()

    const wrapper = mount(ChatLayout, { global: { stubs: settingsStubs } })
    await flushPromises()

    const chatCard = wrapper.get('[data-testid="chat-card"]')
    expect(chatCard.attributes('data-conversation-id')).toBe('c-1')
    expect(chatCard.attributes('data-title')).toBe('Restored conversation')
    expect(chatCard.attributes('data-message-count')).toBe('1')
    expect(state.activeConversationId.value).toBe('c-1')
    wrapper.findComponent(ChatCardStub).vm.$emit('switch-branch', 's-b')
    expect(state.switchMessageBranch).toHaveBeenCalledExactlyOnceWith('c-1', 's-b')
    wrapper.unmount()
  })

  it('shows a spinner while uncached conversation history is loading', async () => {
    const state = setupMocks()
    state.messages.value = {}
    state.isLoadingMessages.value = true

    const wrapper = mount(ChatLayout, { global: { stubs: settingsStubs } })
    await flushPromises()

    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-history-loading')).toBe('true')

    state.messages.value['c-1'] = [
      {
        id: 'm-loaded',
        conversationId: 'c-1',
        role: 'assistant',
        content: 'history loaded',
        timestamp: 2,
        status: 'sent',
      },
    ]
    state.isLoadingMessages.value = false
    await flushPromises()

    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-history-loading')).toBe(
      'false'
    )
    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-message-count')).toBe('1')
    wrapper.unmount()
  })

  it('keeps cached messages visible during a background history refresh', async () => {
    const state = setupMocks()
    state.isLoadingMessages.value = true

    const wrapper = mount(ChatLayout, { global: { stubs: settingsStubs } })
    await flushPromises()

    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-history-loading')).toBe('true')
    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-message-count')).toBe('1')
    wrapper.unmount()
  })

  it('hides the spinner when an empty history request finishes', async () => {
    const state = setupMocks()
    state.messages.value = {}
    state.isLoadingMessages.value = true

    const wrapper = mount(ChatLayout, { global: { stubs: settingsStubs } })
    await flushPromises()

    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-history-loading')).toBe('true')

    state.isLoadingMessages.value = false
    await flushPromises()

    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-history-loading')).toBe(
      'false'
    )
    expect(wrapper.get('[data-testid="chat-card"]').attributes('data-message-count')).toBe('0')
    wrapper.unmount()
  })

  const rowStubs = { ...stubs, ChatSidebar: ChatSidebarRowStub }

  it('a stop names what is shown: the conversation, or the draft by its key', async () => {
    const state = setupMocks()
    const wrapper = mount(ChatLayout, { global: { stubs: rowStubs } })
    await flushPromises()
    wrapper.findComponent(ChatCardStub).vm.$emit('stop')
    expect(state.stopStreaming).toHaveBeenLastCalledWith('c-1')
    const { key } = useDraftStore().ensureEmptyDraft()
    state.openDraft(key)
    await flushPromises()
    wrapper.findComponent(ChatCardStub).vm.$emit('stop')
    expect(state.stopStreaming).toHaveBeenLastCalledWith(key)
    wrapper.unmount()
  })

  // A fork (an edit, a retry, a send from a node) is a layer over the open conversation.
  it('on the phone, a conversation left for the list with a fork over it waits there as itself', async () => {
    vi.useFakeTimers()
    const state = setupMocks(true)
    const wrapper = mount(ChatLayout, { global: { stubs: rowStubs } })
    await flushPromises()
    const chat = useChatStore()
    const asked = { conversationId: 'c-1', role: 'user' as const, timestamp: 2 }
    chat.showView({
      sourceId: 'c-1',
      path: [],
      messages: [
        { ...asked, id: 'u-1', content: 'a' },
        { ...asked, id: 'u-2', content: 'b' },
      ],
    })
    await flushPromises()
    const card = () => wrapper.get('[data-testid="chat-card"]')
    expect(card().attributes('data-message-count')).toBe('2')
    // Back to the list, as its route opens nothing there.
    state.navigateBack()
    chat.setActiveConversation(null)
    await flushPromises()
    await vi.advanceTimersByTimeAsync(500)
    expect(card().attributes('data-conversation-id')).toBe('c-1')
    expect(card().attributes('data-message-count')).toBe('1')
    expect(wrapper.get('[data-testid="list"]').attributes('data-active-id')).toBe('c-1')
    await wrapper.get('[aria-label="回到当前对话"]').trigger('click')
    expect(state.openConversation).toHaveBeenCalledWith('c-1')
    wrapper.unmount()
  })

  it('on the phone, a draft left for the list in flight shows what its 202 made of it', async () => {
    vi.useFakeTimers()
    const state = setupMocks(true, null)
    const wrapper = mount(ChatLayout, { global: { stubs: rowStubs } })
    await flushPromises()
    const drafts = useDraftStore()
    const draft = drafts.ensureEmptyDraft()
    draft.messages.push({ id: 'u-1', conversationId: '', role: 'user', content: 'a', timestamp: 2 })
    draft.pending = { controller: new AbortController() }
    state.openDraft(draft.key)
    await flushPromises()
    await vi.advanceTimersByTimeAsync(500)
    state.navigateBack()
    drafts.close()
    await flushPromises()
    await vi.advanceTimersByTimeAsync(500)
    const card = () => wrapper.get('[data-testid="chat-card"]')
    expect(card().attributes('data-conversation-id')).toBeUndefined()
    expect(card().attributes('data-message-count')).toBe('1')
    // The 202 named its branch (useChat's adoption): its row and messages are the branch's.
    state.conversations.value.unshift({
      id: 'c-2',
      title: 'New Chat',
      updatedAt: 3,
      unreadCount: 0,
    })
    state.messages.value['c-2'] = [...draft.messages]
    drafts.adopt(draft.key, 'c-2')
    await flushPromises()
    expect(card().attributes('data-conversation-id')).toBe('c-2')
    expect(card().attributes('data-message-count')).toBe('1')
    expect(wrapper.get('[data-testid="list"]').attributes('data-active-id')).toBe('c-2')
    await wrapper.get('[aria-label="回到当前对话"]').trigger('click')
    expect(state.openConversation).toHaveBeenCalledWith('c-2')
    wrapper.unmount()
  })

  it('opens a temporary list without changing the saved rail mode, and dismisses on selection or outside press', async () => {
    const state = setupMocks()
    state.autoHidden.value = true
    state.showChatSidebar.value = false
    const wrapper = mount(ChatLayout, { attachTo: document.body, global: { stubs } })
    await flushPromises()
    const grip = wrapper.get('[aria-label="展开侧边栏"]')
    const list = wrapper.getComponent({ name: 'ChatSidebar' }).element
    expect(list.closest('[inert]')).not.toBeNull()
    await grip.trigger('click')
    expect(list.closest('[inert]')).toBeNull()
    expect((wrapper.get('.sidebar-container').element as HTMLElement).style.width).toBe('48px')
    await wrapper.get('.sidebar-container').trigger('keydown', { key: 'Escape' })
    expect(list.closest('[inert]')).not.toBeNull()
    await grip.trigger('click')
    expect(list.closest('[inert]')).toBeNull()
    await wrapper.get('.conversation-sheet').trigger('pointerdown')
    expect(list.closest('[inert]')).not.toBeNull()
    await grip.trigger('keydown', { key: 'Enter' })
    expect(list.closest('[inert]')).toBeNull()
    wrapper.getComponent({ name: 'ChatSidebar' }).vm.$emit('select', 'c-1')
    await flushPromises()
    expect(list.closest('[inert]')).not.toBeNull()
    expect(state.openConversation).toHaveBeenCalledWith('c-1')
    expect(state.showChatSidebar.value).toBe(false)
    wrapper.unmount()
  })

  it('on desktop something always shows beside the list: it never widens over the row', async () => {
    const state = setupMocks()
    const wrapper = mount(ChatLayout, { attachTo: document.body, global: { stubs } })
    await flushPromises()
    const sidebar = wrapper.get('.sidebar-container').element as HTMLElement
    expect(sidebar.style.width).toBe('344px')
    // Leaving the conversation for a draft: the list keeps its width, the content stays.
    state.openDraft(useDraftStore().ensureEmptyDraft().key)
    await flushPromises()
    expect(sidebar.style.width).toBe('344px')
    expect(wrapper.find('[data-testid="chat-card"]').exists()).toBe(true)
    expect(wrapper.find('[role="separator"]').exists()).toBe(true)
    // Even with nothing open for a moment (/chat before its draft opens).
    useDraftStore().close()
    await flushPromises()
    expect(sidebar.style.width).toBe('344px')
    expect(wrapper.find('[data-testid="chat-card"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('on desktop a list mode change mid-step carries on from where the list is', async () => {
    let now = 0
    let frames: FrameRequestCallback[] = []
    vi.spyOn(performance, 'now').mockImplementation(() => now)
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => frames.push(cb))
    vi.stubGlobal('cancelAnimationFrame', () => {})
    const step = () => {
      now += 1000 / 60
      const run = frames
      frames = []
      for (const cb of run) cb(now)
    }
    const state = setupMocks()
    const wrapper = mount(ChatLayout, { attachTo: document.body, global: { stubs } })
    await flushPromises()
    const sidebar = wrapper.get('.sidebar-container').element as HTMLElement
    // jsdom has no layout: the list is where its inline width puts it.
    let shown = 344
    Object.defineProperty(sidebar, 'offsetWidth', { configurable: true, get: () => shown })
    // The list collapses to its icon rail on the layout spring.
    state.showChatSidebar.value = false
    await flushPromises()
    expect(parseFloat(sidebar.style.width)).toBeCloseTo(344, 0)
    for (let i = 0; i < 6; i++) {
      step()
      await flushPromises()
    }
    const mid = parseFloat(sidebar.style.width)
    expect(mid).toBeLessThan(344)
    shown = mid
    // Expanded again mid-step: it bends from the frame on screen, not from where the
    // old offset lands on the new width.
    state.showChatSidebar.value = true
    await flushPromises()
    expect(parseFloat(sidebar.style.width)).toBeCloseTo(mid, 0)
    step()
    await flushPromises()
    expect(Math.abs(parseFloat(sidebar.style.width) - mid)).toBeLessThan(344 / 6)
    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('the new-conversation button opens the empty draft, from a settings destination too', async () => {
    const state = setupMocks()
    state.isSettings.value = true
    state.isDestination.value = true

    const wrapper = mount(ChatLayout, {
      global: { stubs: { ...settingsStubs, ChatSidebar: ChatSidebarCreateStub } },
    })
    await flushPromises()

    await wrapper.get('[data-testid="new-chat"]').trigger('click')
    await flushPromises()
    expect(state.openDraft).toHaveBeenCalledTimes(1)
    const key = state.openDraft.mock.calls[0]![0]
    expect(useDraftStore().openKey).toBe(key)
    // The draft is still empty: the button comes back to it instead of a new one.
    await wrapper.get('[data-testid="new-chat"]').trigger('click')
    expect(state.openDraft).toHaveBeenLastCalledWith(key)
    expect(Object.keys(useDraftStore().drafts)).toEqual([key])
    wrapper.unmount()
  })

  describe('back over the workspace', () => {
    const mountWorkspace = async (mobile: boolean, realToolSource = false) => {
      const state = setupMocks(mobile)
      const wrapper = mount(ChatLayout, {
        ...(realToolSource ? { attachTo: document.body } : {}),
        global: {
          stubs: {
            ChatCard: ChatCardStub,
            ChatSidebar: makeStub('ChatSidebar'),
            SidebarNavBar: makeStub('SidebarNavBar'),
            FilePreviewPane: makeStub('FilePreviewPane'),
            ContainerTerminalPane: makeStub('ContainerTerminalPane'),
            ...(realToolSource
              ? {}
              : { ToolSourcePane: makeStub('ToolSourcePane', ['runActive']) }),
          },
        },
      })
      await flushPromises()
      const preview = useFilePreviewStore()
      const terminal = useContainerTerminalStore()
      const toolSource = useToolSourceStore()
      const openFile = () =>
        preview.open({
          source: 'cloud-space',
          id: 'f-1',
          name: 'notes.bin',
          path: '/notes.bin',
          size: 1,
          contentType: 'application/octet-stream',
          previewKind: 'unsupported',
          previewable: false,
        })
      const openTerminal = () => terminal.open({ id: 'container-1', state: 'running' })
      const openToolSource = () =>
        toolSource.open({ anchorId: 'm-1', ids: ['tc-1'], keyboard: false })
      const layer = state.historyLayers['workspace-chat']
      if (!layer) throw new Error('workspace-chat history layer not registered')
      return {
        state,
        wrapper,
        layer,
        preview,
        terminal,
        toolSource,
        openFile,
        openTerminal,
        openToolSource,
      }
    }

    it.each([true, false])(
      'takes the layer for the file preview only on mobile (mobile: %s)',
      async (mobile) => {
        const { wrapper, layer, preview, openFile } = await mountWorkspace(mobile)
        expect(layer.open.value).toBe(false)
        await openFile()
        await flushPromises()
        expect(layer.open.value).toBe(mobile)
        if (mobile) {
          layer.close()
          await flushPromises()
          expect(preview.currentFile).toBeNull()
          expect(layer.open.value).toBe(false)
        }
        wrapper.unmount()
      }
    )

    it('closes the shown terminal tab on mobile', async () => {
      const { wrapper, layer, terminal, openTerminal } = await mountWorkspace(true)
      await openTerminal()
      await flushPromises()
      expect(layer.open.value).toBe(true)
      layer.close()
      await flushPromises()
      expect(terminal.hasTabs).toBe(false)
      expect(layer.open.value).toBe(false)
      wrapper.unmount()
    })

    it('closes the terminal first, then the preview it was opened over', async () => {
      const { wrapper, layer, preview, terminal, openFile, openTerminal } =
        await mountWorkspace(true)
      await openFile()
      await openTerminal()
      await flushPromises()
      expect(layer.open.value).toBe(true)

      layer.close()
      await flushPromises()
      expect(terminal.hasTabs).toBe(false)
      expect(preview.currentFile).not.toBeNull()
      expect(layer.open.value).toBe(true)

      layer.close()
      await flushPromises()
      expect(preview.currentFile).toBeNull()
      expect(layer.open.value).toBe(false)
      wrapper.unmount()
    })

    it('closes a file preview opened over tool source first, then the tool source beneath it', async () => {
      const { wrapper, layer, preview, toolSource, openFile, openToolSource } =
        await mountWorkspace(true)
      const bg = [
        wrapper.get('.sidebar-container').element,
        wrapper.get('[data-testid="chat-card"]').element.parentElement?.parentElement
          ?.parentElement,
      ]
      openToolSource()
      await openFile()
      await flushPromises()
      expect(layer.open.value).toBe(true)
      expect(bg.map((el) => [el?.hasAttribute('inert'), el?.getAttribute('aria-hidden')])).toEqual([
        [true, 'true'],
        [true, 'true'],
      ])

      layer.close()
      await flushPromises()
      expect(preview.currentFile).toBeNull()
      expect(toolSource.request).not.toBeNull()
      expect(layer.open.value).toBe(true)

      layer.close()
      await flushPromises()
      expect(toolSource.request).toBeNull()
      expect(layer.open.value).toBe(false)
      expect(bg.map((el) => el?.getAttribute('aria-hidden'))).toEqual([null, null])
      wrapper.unmount()
    })

    it('keeps tool source open across same-tree branch switches and closes on another tree or draft', async () => {
      const { state, wrapper, toolSource, openToolSource } = await mountWorkspace(false)
      const chatStore = useChatStore()
      chatStore.recordBranchTree('c-1', 'tree-1')
      chatStore.recordBranchTree('c-1-branch', 'tree-1')
      chatStore.recordBranchTree('c-2', 'tree-2')
      state.activities.value = { 'c-1': { running: true }, 'c-1-branch': { running: false } }
      openToolSource()
      await flushPromises()
      state.openConversation('c-1-branch')
      await flushPromises()
      expect(toolSource.request).not.toBeNull()
      expect(wrapper.findComponent({ name: 'ToolSourcePane' }).props('runActive')).toBe(true)
      state.openConversation('c-2')
      await flushPromises()
      expect(toolSource.request).toBeNull()
      openToolSource()
      await flushPromises()
      state.openDraft('draft-1')
      await flushPromises()
      expect(toolSource.request).toBeNull()
      wrapper.unmount()
    })

    it('returns keyboard focus to the trigger when ToolSourcePane unmounts via v-if', async () => {
      const { state, wrapper, toolSource } = await mountWorkspace(false, true)
      await import('@/components/tool-source/ToolSourcePane.vue')
      const first = state.messages.value['c-1']?.[0]
      if (first) {
        first.tool_calls = [{ id: 'tc-1', name: 'Read', status: 'done', args: '{}', result: 'ok' }]
      }
      const trigger = document.createElement('button')
      document.body.appendChild(trigger)
      try {
        trigger.focus()
        toolSource.open({ anchorId: 'm-1', ids: ['tc-1'], keyboard: true })
        await flushPromises()
        await flushPromises()
        expect(document.activeElement).not.toBe(trigger)

        toolSource.close()
        await flushPromises()
        expect(document.activeElement).toBe(trigger)
      } finally {
        wrapper.unmount()
        trigger.remove()
      }
    })
  })

  it('loads the panes its first screen does not show only once idle, then shows them', async () => {
    const state = setupMocks()
    // Only this test needs a cold import to detect eager pane dependencies.
    vi.resetModules()
    const panes: Record<string, string> = {
      SettingsView: '@/components/chat/SettingsView.vue',
      SettingsList: '@/components/chat/SettingsList.vue',
      EnvironmentsMasterList: '@/components/environments/EnvironmentsMasterList.vue',
      EnvironmentDetailView: '@/components/environments/EnvironmentDetailView.vue',
      FileSpaceMasterTree: '@/components/cloud-space/FileSpaceMasterTree.vue',
      FileSpaceDetailView: '@/components/cloud-space/FileSpaceDetailView.vue',
      FilePreviewPane: '@/components/file-preview/FilePreviewPane.vue',
      ContainerTerminalPane: '@/components/container-terminal/ContainerTerminalPane.vue',
      ToolSourcePane: '@/components/tool-source/ToolSourcePane.vue',
    }
    const loaded: string[] = []
    for (const [name, path] of Object.entries(panes)) {
      vi.doMock(path, () => {
        loaded.push(name)
        return { __esModule: true, default: makeStub(name) }
      })
    }
    try {
      const ColdLayout = (await import('./ChatLayout.vue')).default
      const wrapper = mount(ColdLayout, {
        global: {
          stubs: {
            ChatCard: ChatCardStub,
            ChatSidebar: makeStub('ChatSidebar'),
            SidebarNavBar: makeStub('SidebarNavBar'),
          },
        },
      })
      await flushPromises()
      expect(wrapper.find('[data-testid="chat-card"]').exists()).toBe(true)
      expect(loaded).toEqual([])

      state.idle.forEach((task) => task())
      await flushPromises()
      expect(loaded.sort()).toEqual(Object.keys(panes).sort())

      state.isSettings.value = true
      state.isDestination.value = true
      await flushPromises()
      expect(wrapper.findComponent({ name: 'SettingsView' }).exists()).toBe(true)
      wrapper.unmount()
    } finally {
      for (const path of Object.values(panes)) vi.doUnmock(path)
      vi.resetModules()
    }
  })

  describe('deployment capability gating for cloud space and containers', () => {
    it('hides cloud space and containers until capabilities enable them, and loads capabilities on mount', async () => {
      const state = setupMocks()
      const wrapper = mount(ChatLayout, { global: { stubs: paneStubs } })
      await flushPromises()

      expect(state.loadCapabilities).toHaveBeenCalledTimes(1)

      const desktopNav = wrapper.get('nav[aria-label="主导航"]')
      expect(desktopNav.findAll('button').map((b) => b.attributes('title'))).toEqual([
        '消息',
        '设置',
      ])
      expect(wrapper.findComponent({ name: 'FileSpaceMasterTree' }).exists()).toBe(false)
      expect(wrapper.findComponent({ name: 'EnvironmentsMasterList' }).exists()).toBe(false)

      // Enable cloud space only (e.g., single server without Docker sandbox).
      state.cloudSpace.value = true
      state.sandboxes.value = []
      await flushPromises()
      expect(desktopNav.findAll('button').map((b) => b.attributes('title'))).toEqual([
        '消息',
        '文件空间',
        '设置',
      ])

      await desktopNav.get('button[title="文件空间"]').trigger('click')
      await flushPromises()
      expect(state.sidebarView.value).toBe('cloud-space')
      expect(wrapper.findComponent({ name: 'FileSpaceMasterTree' }).exists()).toBe(true)
      expect(wrapper.findComponent({ name: 'EnvironmentsMasterList' }).exists()).toBe(false)

      // Enable environments too via deployment sandboxes.
      state.sandboxes.value = ['docker']
      await flushPromises()
      expect(desktopNav.findAll('button').map((b) => b.attributes('title'))).toEqual([
        '消息',
        '文件空间',
        '环境',
        '设置',
      ])
      await desktopNav.get('button[title="环境"]').trigger('click')
      await flushPromises()
      expect(state.sidebarView.value).toBe('containers')
      expect(wrapper.findComponent({ name: 'EnvironmentsMasterList' }).exists()).toBe(true)
      expect(wrapper.findComponent({ name: 'FileSpaceMasterTree' }).exists()).toBe(false)

      wrapper.unmount()
    })

    it('falls back to conversations and unmounts sidebars when an active optional view becomes unavailable', async () => {
      const state = setupMocks()
      state.cloudSpace.value = true
      state.sandboxes.value = ['docker']
      // The sidebar view follows the destination route: open /chat/files.
      state.isFiles.value = true
      state.sidebarView.value = 'cloud-space'

      const wrapper = mount(ChatLayout, { global: { stubs: paneStubs } })
      await flushPromises()
      expect(wrapper.findComponent({ name: 'FileSpaceMasterTree' }).exists()).toBe(true)

      // Disabling cloud space falls back immediately to conversations.
      state.cloudSpace.value = false
      await flushPromises()
      expect(state.sidebarView.value).toBe('conversations')
      expect(wrapper.findComponent({ name: 'FileSpaceMasterTree' }).exists()).toBe(false)

      // Switch to environments, then empty sandboxes -> falls back to conversations.
      state.isFiles.value = false
      state.isEnvironments.value = true
      state.sidebarView.value = 'containers'
      await flushPromises()
      expect(wrapper.findComponent({ name: 'EnvironmentsMasterList' }).exists()).toBe(true)

      state.sandboxes.value = []
      await flushPromises()
      expect(state.sidebarView.value).toBe('conversations')
      expect(wrapper.findComponent({ name: 'EnvironmentsMasterList' }).exists()).toBe(false)

      wrapper.unmount()
    })

    it('keeps the previous sidebar view when leaving a destination is cancelled', async () => {
      const state = setupMocks()
      state.cloudSpace.value = true
      state.sandboxes.value = ['docker']
      state.isDestination.value = true
      state.isSettings.value = true
      state.sidebarView.value = 'cloud-space'
      state.leaveDestination.mockResolvedValueOnce(true)

      const wrapper = mount(ChatLayout, { global: { stubs: paneStubs } })
      await flushPromises()

      await wrapper.get('nav[aria-label="主导航"] button[title="环境"]').trigger('click')
      await flushPromises()

      expect(state.leaveDestination).toHaveBeenCalledTimes(1)
      expect(state.sidebarView.value).toBe('cloud-space')
      wrapper.unmount()
    })

    it('opens the quoted draft directly on cold /chat/files entry without leaving to stale /chat', async () => {
      const state = setupMocks(false, null)
      state.cloudSpace.value = true
      state.isFiles.value = true
      state.isDestination.value = true
      state.sidebarView.value = 'cloud-space'

      const wrapper = mount(ChatLayout, { global: { stubs: paneStubs } })
      await flushPromises()

      wrapper.findComponent({ name: 'FileSpaceDetailView' }).vm.$emit('quote-file', {
        id: 'f-1',
        fileId: 'f-1',
        name: 'readme.md',
        path: 'docs/readme.md',
        size: 128,
        contentType: 'text/markdown',
      })
      await flushPromises()

      expect(state.openDraft).toHaveBeenCalledTimes(1)
      const draftKey = state.openDraft.mock.calls[0]![0]
      expect(useChatStore().drafts[draftKey]).toBeUndefined()
      expect(useChatStore().composerImageDrafts.get(draftKey)).toEqual([
        expect.objectContaining({
          fileId: 'f-1',
          name: 'readme.md',
          spacePath: 'docs/readme.md',
          kind: 'file',
        }),
      ])
      expect(state.leaveDestination).not.toHaveBeenCalled()
      expect(state.sidebarView.value).toBe('cloud-space')
      wrapper.unmount()
    })

    it('marks the offscreen sidebar inert on mobile file-space detail and restores it on the master list', async () => {
      const state = setupMocks(true, null)
      state.cloudSpace.value = true
      state.isFiles.value = true
      state.isDestination.value = true
      state.sidebarView.value = 'cloud-space'
      state.mobileFilesDetail.value = false

      const wrapper = mount(ChatLayout, { global: { stubs } })
      await flushPromises()

      const tree = wrapper.getComponent({ name: 'FileSpaceMasterTree' }).element
      const sidebar = tree.closest('[tabindex="-1"]')
      expect(sidebar).not.toBeNull()
      expect(sidebar?.hasAttribute('inert')).toBe(false)
      expect(sidebar?.getAttribute('aria-hidden')).toBeNull()
      expect(tree.closest('[inert]')).toBeNull()

      state.mobileFilesDetail.value = true
      await flushPromises()
      expect(sidebar?.hasAttribute('inert')).toBe(true)
      expect(sidebar?.getAttribute('aria-hidden')).toBe('true')
      expect(tree.closest('[inert]')).toBe(sidebar)
      expect(
        wrapper.getComponent({ name: 'FileSpaceDetailView' }).element.closest('[inert]')
      ).toBeNull()

      state.mobileFilesDetail.value = false
      await flushPromises()
      expect(sidebar?.hasAttribute('inert')).toBe(false)
      expect(sidebar?.getAttribute('aria-hidden')).toBeNull()
      expect(tree.closest('[inert]')).toBeNull()
      wrapper.unmount()
    })

    it('keeps the file-space sidebar interactive on desktop regardless of mobileFilesDetail', async () => {
      const state = setupMocks(false, null)
      state.cloudSpace.value = true
      state.isFiles.value = true
      state.isDestination.value = true
      state.sidebarView.value = 'cloud-space'
      state.mobileFilesDetail.value = true

      const wrapper = mount(ChatLayout, { global: { stubs } })
      await flushPromises()

      const tree = wrapper.getComponent({ name: 'FileSpaceMasterTree' }).element
      const sidebar = tree.closest('[tabindex="-1"]')
      expect(sidebar).not.toBeNull()
      expect(sidebar?.hasAttribute('inert')).toBe(false)
      expect(sidebar?.getAttribute('aria-hidden')).toBeNull()
      expect(tree.closest('[inert]')).toBeNull()
      expect(
        wrapper.getComponent({ name: 'FileSpaceDetailView' }).element.closest('[inert]')
      ).toBeNull()
      wrapper.unmount()
    })

    it('routes cross-directory tree file clicks in /chat/files with normalized directory selection', async () => {
      const state = setupMocks(false, null)
      state.cloudSpace.value = true
      state.isFiles.value = true
      state.isDestination.value = true
      state.sidebarView.value = 'cloud-space'
      state.filesPath.value = 'Documents'

      const detailStub = makeStub('FileSpaceDetailView', ['activePath', 'selection'])
      const wrapper = mount(ChatLayout, {
        global: { stubs: { ...stubs, FileSpaceDetailView: detailStub } },
      })
      await flushPromises()

      wrapper.getComponent({ name: 'FileSpaceMasterTree' }).vm.$emit('preview-file', {
        id: 'entry-demo',
        file_id: 'f-demo',
        name: 'demo.md',
        path: '/Projects/demo.md',
        is_dir: false,
        size: 42,
        content_type: 'text/markdown',
        created_at: '2026-10-01T00:00:00Z',
      })
      await flushPromises()

      expect(state.goToFiles).toHaveBeenCalledWith('Projects', { openMobile: false })
      expect(wrapper.getComponent({ name: 'FileSpaceDetailView' }).props('selection')).toEqual({
        directory: 'Projects',
        entryId: 'entry-demo',
        file: expect.objectContaining({
          source: 'cloud-space',
          id: 'f-demo',
          fileId: 'f-demo',
          name: 'demo.md',
          path: '/Projects/demo.md',
          previewKind: 'markdown',
        }),
      })
      wrapper.unmount()
    })

    it('routes non-files tree preview clicks through chatFilePreview.requestOpen to protect unsaved edits', async () => {
      const state = setupMocks(false, 'c-1')
      state.cloudSpace.value = true
      state.sidebarView.value = 'cloud-space'

      const wrapper = mount(ChatLayout, { global: { stubs } })
      await flushPromises()

      const preview = useFilePreviewStore()
      const requestOpen = vi.spyOn(preview, 'requestOpen').mockImplementation(() => {})
      wrapper.getComponent({ name: 'FileSpaceMasterTree' }).vm.$emit('preview-file', {
        id: 'entry-chat',
        file_id: 'f_chat_1',
        name: 'note.md',
        path: 'Documents/note.md',
        is_dir: false,
        size: 16,
        content_type: 'text/markdown',
        created_at: '2026-10-01T00:00:00Z',
      })
      await flushPromises()

      expect(requestOpen).toHaveBeenCalledWith(
        expect.objectContaining({
          source: 'cloud-space',
          id: 'f_chat_1',
          fileId: 'f_chat_1',
          name: 'note.md',
          path: 'Documents/note.md',
        })
      )
      wrapper.unmount()
    })
  })
})
