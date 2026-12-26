import { reloadWhenIdle } from '@/shared/services/serviceWorkerUpdate'
import { activeExecutorRequests } from '@/shared/services/clientExecutor'
import { configureRecording, installRecording } from '@/shared/experience/recorder'
import { recordChatActions } from '@/features/experience/actions'
import { startPreferencesSync } from '@/features/experience/preferencesSync'
import { recordedPath } from '@/features/experience/recordedDraft'
import { useAuth } from '@/features/auth/composables/useAuth'
import './assets/styles/index.css'
import { loadCjkWebFont } from '@/shared/lib/cjkWebFont'

import { createApp, watch } from 'vue'
import { createPinia } from 'pinia'
import { useApiConfigStore } from '@/shared/stores/apiConfigStore'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { initVisualViewportFix } from '@/shared/composables/useVisualViewport'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import {
  isClientExecutorAllowed,
  startClientExecutor,
  stopClientExecutor,
} from '@/shared/services/clientExecutor'
import { installStaleBuildRecovery } from '@/shared/lib/staleBuildRecovery'
import { installSystemNotifications } from '@/shared/services/systemNotification'
import { loadHostUi } from '@/shared/services/hostUi'
import { installExternalLinks } from '@/shared/services/externalLinks'
import { useChatStore } from '@/features/chat/stores/chatStore'
import '@/features/agent/branchDraftStorage'
import { watchRunEnds } from '@/features/chat/attentionNotification'
import { registerChatActionsObserver } from '@/features/chat/composables/chatActions'
import { registerMachineMountHooks } from '@/features/chat/composables/machineMountHooks'
import { createMachineMountHooks } from '@/features/machines/stores/machineStore'
import { whenIdle } from '@/shared/lib/mermaidLoader'
import { configureMarkdown } from '@/shared/lib/configureMarkdown'
import { preloadMarkdownAssets } from '@/shared/lib/markdownAssets'
import { initDeploymentUI } from '@/extensions/ui'
import App from './App.vue'
import router from './router'
import { restoreLastConversation } from './router/restoreLastConversation'

loadCjkWebFont()

const app = createApp(App)
const pinia = createPinia()

// 启动阶段先初始化 API 配置，避免首次请求前 baseURL 仍是默认值。
useApiConfigStore(pinia)
// Theme must be initialized once at app bootstrap. Otherwise some navigation flows can render
// without the `dark` class applied, causing the whole page to look "white".
const prefStore = usePreferenceStore(pinia)
prefStore.initTheme()
const { mermaid } = configureMarkdown(prefStore.isDark)

app.use(pinia)
initDeploymentUI(router)
// Runs carry and learn the conversation's machine mount through these hooks.
registerMachineMountHooks(createMachineMountHooks())
// Chat user actions are recorded through this observer without chat importing experience.
registerChatActionsObserver(recordChatActions)
installStaleBuildRecovery(router)
// What the server's own host can do for this page; links to other sites never replace it.
void loadHostUi()
void useCapabilitiesStore(pinia).load()
installExternalLinks(document, () => prefStore.openLinksInNewTab)
// Keep the notification cutoff at page startup, including time spent awaiting login.
const loadedAt = Date.now()
installSystemNotifications((path) => void router.push(path))

const auth = useAuth()
// A turn starts from its own conversation only; history comes from the state reads. A
// draft's key stays in this client: its address is recorded under the recorded key.
configureRecording(
  () => auth.user.value?.sub ?? '',
  (conversationId) => ({
    path: recordedPath(router),
    preferences: prefStore.$state,
    chat: {
      conversations: useChatStore(pinia).conversations.filter((c) => c.id === conversationId),
      messages: {},
    },
  })
)
installRecording()
// Before app.use(router): the initial navigation reads the rewritten history.
restoreLastConversation(router.options.history)
app.use(router)
app.mount('#app')
// 在 mount 之后初始化，直接更新应用容器的可视高度
initVisualViewportFix()
void router.isReady().then(() => {
  startPreferencesSync()
  // The chat store reads drafts once, so wait until the account owner is bound
  // (never while sitting unauthenticated on the in-app /login page).
  let watchingRuns = false
  watch(
    () => !auth.isAuthEnabled.value || auth.isAuthenticated.value || auth.isUndetermined.value,
    (ready) => {
      if (ready && !watchingRuns) {
        watchingRuns = true
        watchRunEnds(loadedAt)
      }
    },
    { immediate: true }
  )
  // Start the client executor only once capabilities and authentication allow it,
  // and stop it whenever authentication is lost or disabled on a switched origin.
  watch(
    () =>
      isClientExecutorAllowed(auth.isAuthEnabled.value) &&
      (!auth.isAuthEnabled.value || auth.isAuthenticated.value),
    (active) => {
      if (active) startClientExecutor()
      else stopClientExecutor()
    },
    { immediate: true }
  )
})

void router.isReady().then(() =>
  whenIdle(() => {
    mermaid.preload().catch(() => {
      // Offline or stale chunk: the next diagram render retries the load.
    })
    // md-editor would fetch these on the first preview anyway; ahead of it, every
    // preview mounts with them and renders once.
    preloadMarkdownAssets().catch(() => {
      // Offline: md-editor injects the same tags on the next mount and retries.
    })
  })
)

// Register the precache service worker (production only). In autoUpdate mode the
// new SW self-activates (skipWaiting + clientsClaim); onNeedReload fires once it has
// taken control, letting us own the reload so we NEVER refresh mid-stream and cut off
// a reply the user is reading.
//
// onNeedReload fires exactly once. The earlier code reloaded only if not streaming and
// otherwise DROPPED the update — if that single event landed mid-stream, the tab stayed
// on the stale build forever (no later trigger), which is why an update appeared "stuck"
// until a manual hard-reload happened to coincide with the new assets being in place.
// Instead we DEFER while this tab is busy, then reload once on the next idle moment, so
// the pending update always lands as soon as it is safe. Busy is a stream on screen OR a
// model request this tab's browser executor is still serving: that request may belong to
// a run in another tab or device, and a reload would abort it.
//
// The update helper and stores are imported statically on purpose: by the time this fires the new
// SW has activated and purged this (old) build's precache, so a lazy import() here
// requested an old hash that origin no longer serves -> 404 -> the reload never ran.
if (import.meta.env.PROD) {
  import('virtual:pwa-register')
    .then(({ registerSW }) => {
      registerSW({
        immediate: true,
        onNeedReload() {
          const chat = useChatStore()
          reloadWhenIdle(
            () => chat.isStreaming || activeExecutorRequests.value > 0,
            () => window.location.reload()
          )
        },
      })
    })
    .catch(() => {
      // SW is a progressive enhancement; ignore registration failures.
    })
}
