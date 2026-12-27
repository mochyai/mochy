import '@/assets/styles/index.css'
import { loadCjkWebFont } from '@/shared/lib/cjkWebFont'
import type { RecordingBundle } from '@/shared/experience/types'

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
  const { createMotionClock } = await import('@/features/experience/lab/clock')
  const clock = createMotionClock(Number.isFinite(epoch) ? epoch : undefined)
  clock.paused.value = true
  clock.speed.value = 1
  const { disableRecordingForReplay } = await import('@/shared/experience/recorder')
  disableRecordingForReplay()
  return clock
}

/** The real chat page (ChatLayout, real stores and router) at `path`. */
async function mountChat(path: string, preferences?: Record<string, unknown>) {
  const [
    { createApp, nextTick, h },
    { createPinia },
    { createRouter, createMemoryHistory, RouterView },
    { chatRoutes },
    { usePreferenceStore },
    { provideChatActionsSlot, recordChatActions },
    { registerChatActionsObserver },
    { configureMarkdown },
  ] = await Promise.all([
    import('vue'),
    import('pinia'),
    import('vue-router'),
    import('@/router/chatRoutes'),
    import('@/shared/stores/preferenceStore'),
    import('@/features/experience/actions'),
    import('@/features/chat/composables/chatActions'),
    import('@/shared/lib/configureMarkdown'),
  ])
  registerChatActionsObserver(recordChatActions)
  const app = createApp({ render: () => h(RouterView) })
  const actions = provideChatActionsSlot(app)
  const pinia = createPinia()
  const prefs = usePreferenceStore(pinia)
  prefs.initTheme()
  if (preferences) prefs.$patch(preferences)
  document.documentElement.classList.toggle('dark', prefs.isDark)
  configureMarkdown(prefs.isDark)
  // The main app's chat routes, in memory. Not the main router: its auth and
  // admin guards belong to a signed-in page, not to a replay.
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

/**
 * A client recording or constructed scenario, played on the frame's own clock.
 * A scenario is scripted, so any difference from it stops playback; a recorded
 * turn (stored or imported) holds only its streams, so its writes never do.
 */
async function startLocal(recorded: RecordingBundle, scenario?: string) {
  // A constructed scenario is a client recording written by script; from here on
  // it takes exactly the path of a recorded one.
  const built = scenario
    ? (await import('@/features/experience/lab/scenarios')).buildScenario(scenario)
    : undefined
  const bundle = built?.bundle ?? recorded
  const first = bundle.events.find((e) => e.source === 'client')
  const clock = await prepare(first ? Date.parse(first.at) : undefined)
  const { createReplayTransport } = await import('@/features/experience/replayTransport')
  // A difference stops playback where it happened.
  const error = (message: string) => {
    clock.paused.value = true
    post({ type: 'experience:error', message })
  }
  const transport = createReplayTransport(bundle, () => clock.now(), error, {
    lenient: !built,
    unrecorded: (key) => post({ type: 'experience:unrecorded', key }),
  })
  transport.install()
  if (built)
    for (const event of built.bundle.events) post({ type: 'experience:fixture-event', event })
  const { actions, nextTick } = await mountChat(
    transport.initial?.path ?? `/chat/c/${encodeURIComponent(transport.tree)}`,
    transport.initial?.preferences as Record<string, unknown> | undefined
  )
  if (built) post({ type: 'experience:stages', stages: built.stages })
  const { replayChatAction } = await import('@/features/experience/replayAction')
  transport.inputs({ action: (name, args) => replayChatAction(actions, name, args) })
  controls = {
    async control(data) {
      if (typeof data.speed === 'number') clock.speed.value = data.speed
      // Playback that stopped at a difference stays stopped; restart replays it.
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
        // Fast replay from the initial state; `exact` steps idle frames too.
        const played = await clock.seek(data.seek, { exact: data.exact === true })
        post({ type: 'experience:seeked', ...played })
      }
    },
  }
  nativeInterval(() => post({ type: 'experience:position', elapsed: clock.elapsed.value }), 100)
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
  // The chat list is virtualized: an offscreen row mounts once scrolled to.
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
    // The replay clock owns setTimeout; the highlight fades on wall time.
    nativeTimeout(() => {
      found.style.outline = ''
      found.style.outlineOffset = ''
    }, 1600)
  }
  post({ type: 'experience:located', found: Boolean(found) })
}

async function start(data: Record<string, unknown>) {
  await startLocal(data.bundle as RecordingBundle, data.scenario as string | undefined)
  // A person's click on a rendered message locates it on the parent's timeline.
  document.addEventListener(
    'click',
    (event) => {
      if (!event.isTrusted) return
      const row = (event.target as Element).closest('[data-message-id]')
      const id = row?.getAttribute('data-message-id')
      if (id) post({ type: 'experience:message', id })
    },
    true
  )
  post({ type: 'experience:ready' })
}

window.addEventListener('message', (message: MessageEvent<Record<string, unknown>>) => {
  if (message.source !== parent || message.origin !== location.origin) return
  const data = message.data
  if (data.type === 'experience:init' && !initialized) {
    initialized = true
    void start(data).catch((error: unknown) =>
      post({ type: 'experience:error', message: String(error) })
    )
  }
  if (data.type === 'experience:locate')
    void locate(data.messageIds as string[], data.toolCallIds as string[])
  if (data.type === 'experience:control')
    void controls
      ?.control(data)
      .catch((error: unknown) => post({ type: 'experience:error', message: String(error) }))
})
post({ type: 'experience:loaded' })
