import '@/assets/styles/index.css'
import { loadCjkWebFont } from '@/shared/lib/cjkWebFont'
import type { RecordingBundle } from './types'

loadCjkWebFont()

const nativeInterval = window.setInterval.bind(window)
const nativeFrame = window.requestAnimationFrame.bind(window)
const nativeTimeout = window.setTimeout.bind(window)
// The frame's clock is the session clock.
let controls: { control: (data: Record<string, unknown>) => Promise<void> } | undefined
let initialized = false
const post = (data: Record<string, unknown>) => parent.postMessage(data, location.origin)
function memoryStorage(): Storage {
  const values = new Map<string, string>()
  return {
    get length() {
      return values.size
    },
    clear: () => values.clear(),
    getItem: (key) => values.get(key) ?? null,
    key: (index) => [...values.keys()][index] ?? null,
    removeItem: (key) => {
      values.delete(key)
    },
    setItem: (key, value) => {
      values.set(key, String(value))
    },
  }
}

/** Install the clock before any production module loads. */
async function prepare(epoch?: number) {
  Object.defineProperty(window, 'localStorage', { value: memoryStorage() })
  Object.defineProperty(window, 'sessionStorage', { value: memoryStorage() })
  const { createMotionClock } = await import('./clock')
  const clock = createMotionClock(Number.isFinite(epoch) ? epoch : undefined)
  clock.paused.value = true
  clock.speed.value = 1
  return clock
}

/** The real chat page (ChatLayout, real stores and router) at `path`. */
async function mountChat(path: string, preferences?: Record<string, unknown>) {
  const [
    { createApp, nextTick, h },
    { createPinia },
    { createRouter, createMemoryHistory, RouterView },
    { chatRoutes },
    { initLocale },
    { usePreferenceStore },
    { provideChatActionsSlot, bindReplayChatActions },
    { registerChatActionsObserver },
    { configureMarkdown },
    { preloadMarkdownAssets },
  ] = await Promise.all([
    import('vue'),
    import('pinia'),
    import('vue-router'),
    import('@/router/chatRoutes'),
    import('@/shared/i18n'),
    import('@/shared/stores/preferenceStore'),
    import('./replayActions'),
    import('@/features/chat/composables/chatActions'),
    import('@/shared/lib/configureMarkdown'),
    import('@/shared/lib/markdownAssets'),
  ])
  registerChatActionsObserver(bindReplayChatActions)
  const app = createApp({ render: () => h(RouterView) })
  const actions = provideChatActionsSlot(app)
  const pinia = createPinia()
  const prefs = usePreferenceStore(pinia)
  initLocale()
  prefs.initTheme()
  if (preferences) prefs.$patch(preferences)
  document.documentElement.classList.toggle('dark', prefs.isDark)
  configureMarkdown(prefs.isDark)
  void preloadMarkdownAssets().catch(() => {
    // Offline or stale chunk: markdown remains readable without extra highlighting.
  })
  const router = createRouter({ history: createMemoryHistory(), routes: chatRoutes })
  await router.push(path)
  app.use(pinia)
  app.use(router)
  app.mount('#app')
  await router.isReady()
  await nextTick()
  // Let initial API promises settle while the logical clock is paused.
  for (let i = 0; i < 8; i++) await Promise.resolve()
  return { actions, nextTick }
}

/** A constructed scenario or imported bundle, played on the frame's own clock. */
async function startLocal(recorded: RecordingBundle, scenario?: string) {
  const built = scenario ? (await import('./scenarios')).buildScenario(scenario) : undefined
  const bundle = built?.bundle ?? recorded
  const first = bundle.events.find((e) => e.source === 'client')
  const clock = await prepare(first ? Date.parse(first.at) : undefined)
  const { createReplayTransport } = await import('./replayTransport')
  const error = (message: string) => {
    clock.paused.value = true
    post({ type: 'motion-lab:error', message })
  }
  const transport = createReplayTransport(bundle, () => clock.now(), error, {
    lenient: !built,
    unrecorded: (key) => post({ type: 'motion-lab:unrecorded', key }),
  })
  transport.install()
  if (built)
    for (const event of built.bundle.events) post({ type: 'motion-lab:fixture-event', event })
  const { actions, nextTick } = await mountChat(
    transport.initial?.path ?? `/chat/c/${encodeURIComponent(transport.tree)}`,
    transport.initial?.preferences as Record<string, unknown> | undefined
  )
  if (built) post({ type: 'motion-lab:stages', stages: built.stages })
  const { replayChatAction } = await import('./replayAction')
  transport.inputs({ action: (name, args) => replayChatAction(actions, name, args) })
  controls = {
    async control(data) {
      if (typeof data.speed === 'number') clock.speed.value = data.speed
      if (transport.halted) {
        clock.paused.value = true
        return
      }
      if (typeof data.paused === 'boolean') clock.paused.value = data.paused
      if (typeof data.step === 'number') {
        await clock.step(data.step)
        await nextTick()
      }
      if (typeof data.seek === 'number') {
        const played = await clock.seek(data.seek, { exact: data.exact === true })
        post({ type: 'motion-lab:seeked', ...played })
      }
    },
  }
  nativeInterval(() => post({ type: 'motion-lab:position', elapsed: clock.elapsed.value }), 100)
}

/** Scroll the first message matching a timeline selection into view and mark it. */
async function locate(messageIds: string[], toolCallIds: string[]) {
  const match = (id: string) =>
    messageIds.includes(id) ||
    toolCallIds.some((call) => id === `tc-${call}` || id.endsWith(`:tc:${call}`))
  const find = () =>
    [...document.querySelectorAll<HTMLElement>('[data-message-id]')].find((row) =>
      match(row.dataset.messageId ?? '')
    )
  let found = find()
  if (!found) {
    const { revealMessage } = await import('@/components/chat/messageRevealer')
    if (revealMessage(match)) {
      for (let i = 0; i < 4 && !found; i++) {
        await new Promise((resolve) => nativeFrame(resolve))
        found = find()
      }
    }
  }
  if (found) {
    found.scrollIntoView({ block: 'center' })
    found.style.outline = '2px solid hsl(var(--primary))'
    found.style.outlineOffset = '2px'
    nativeTimeout(() => {
      found.style.outline = ''
      found.style.outlineOffset = ''
    }, 1600)
  }
  post({ type: 'motion-lab:located', found: Boolean(found) })
}

async function start(data: Record<string, unknown>) {
  await startLocal(data.bundle as RecordingBundle, data.scenario as string | undefined)
  document.addEventListener(
    'click',
    (event) => {
      if (!event.isTrusted) return
      const row = (event.target as Element).closest('[data-message-id]')
      const id = row?.getAttribute('data-message-id')
      if (id) post({ type: 'motion-lab:message', id })
    },
    true
  )
  post({ type: 'motion-lab:ready' })
}

window.addEventListener('message', (message: MessageEvent<Record<string, unknown>>) => {
  if (message.source !== parent || message.origin !== location.origin) return
  const data = message.data
  if (data.type === 'motion-lab:init' && !initialized) {
    initialized = true
    void start(data).catch((error: unknown) =>
      post({ type: 'motion-lab:error', message: String(error) })
    )
  }
  if (data.type === 'motion-lab:locate')
    void locate(data.messageIds as string[], data.toolCallIds as string[])
  if (data.type === 'motion-lab:control')
    void controls
      ?.control(data)
      .catch((error: unknown) => post({ type: 'motion-lab:error', message: String(error) }))
})
post({ type: 'motion-lab:loaded' })
