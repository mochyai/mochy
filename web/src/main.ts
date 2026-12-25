import { reloadWhenIdle } from '@/shared/services/serviceWorkerUpdate'
import { activeExecutorRequests } from '@/shared/services/clientExecutor'
import { configureRecording, installRecording } from '@/shared/experience/recorder'
import { startPreferencesSync } from '@/features/experience/preferencesSync'
import { recordedPath } from '@/features/experience/recordedDraft'
import { useAuth } from '@/features/auth/composables/useAuth'
import './assets/styles/index.css'
import { loadCjkWebFont } from '@/shared/lib/cjkWebFont'

import { createApp, watch } from 'vue'
import { createPinia } from 'pinia'
import { config } from 'md-editor-v3'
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
import { watchRunEnds } from '@/features/chat/attentionNotification'
import { registerMachineMountHooks } from '@/features/chat/composables/machineMountHooks'
import { createMachineMountHooks } from '@/features/machines/stores/machineStore'
import { createLazyMermaid, whenIdle } from '@/shared/lib/mermaidLoader'
import { createLazyECharts } from '@/shared/lib/echartsLoader'
import { createFenceCachePlugin } from '@/shared/lib/fenceCachePlugin'
import { preloadMarkdownAssets } from '@/shared/lib/markdownAssets'
import { sanitizingMermaid } from '@/shared/lib/markdownSanitizer'
import { darkPie } from '@/shared/theme/palette'
import { initDeploymentUI } from '@/extensions/ui'
import App from './App.vue'
import router from './router'
import { restoreLastConversation } from './router/restoreLastConversation'

loadCjkWebFont()

// mermaid (~600KB) 不进入口 chunk：md-editor 拿到的是同步可用的代理实例（不会回退去 CDN 注入），
// 真实库在首屏可交互后的空闲时间预加载；预加载完成前出现的图表由 render 等待加载后再渲染。
// 画出的 svg 先过 markdown 的净化再交给 md-editor：它把新画的图直接插进页面。
const mermaid = sanitizingMermaid(createLazyMermaid())
// Mermaid's dark theme fills pie slices with near-blacks and writes light text on the light
// done and active gantt bars; both get the palette's slices and their dark label ink.
const pie = darkPie()
const darkThemeVariables = {
  ...Object.fromEntries(pie.slices.map((color, i) => [`pie${i + 1}`, color])),
  pieSectionTextColor: pie.label,
  taskTextDarkColor: pie.label,
}
// Mermaid also paints a done or active task's label with taskTextDarkColor, !important under the
// diagram's id, when the label does not fit its bar and sits beside it on the dark chart. Only a
// rule in mermaid's own id-scoped sheet outranks that, so the light chart ink goes in as themeCSS.
const darkThemeCSS =
  'text.taskTextOutsideRight, text.taskTextOutsideLeft { fill: hsl(var(--mermaid-text)) !important; }'
// md-editor re-initializes mermaid through this on every app theme change; boot goes through it
// too, once the app's theme is known (below).
const mermaidConfig = (base: Parameters<typeof mermaid.initialize>[0]) => ({
  ...base,
  // md-editor draws diagrams off-screen at 1366px or wider and a gantt spans the width it is
  // given, its text fixed in px, so shrunk into a bubble its text came out about 2px. It is laid
  // out about as wide as a bubble lets a diagram be: a phone's, or a desktop window's (470px at
  // 768 wide, 777px at 1280). The window is read when mermaid initializes, at boot and on a theme
  // change; a window resized across 768 keeps the earlier width until then.
  gantt: { useWidth: matchMedia('(min-width: 768px)').matches ? 560 : 300 },
  ...(base.theme === 'dark' && { themeVariables: darkThemeVariables, themeCSS: darkThemeCSS }),
})

config({
  editorExtensions: {
    mermaid: {
      instance: mermaid,
    },
    // 按需加载：只有消息里真的出现 ```echarts 图表时才拉 CDN，否则每次打开会话都会多占 ~1.4MB 内存。
    echarts: {
      instance: createLazyECharts(),
    },
  },
  // Closed code fences keep their highlighted HTML while a reply streams.
  markdownItPlugins: (plugins) => [...plugins, createFenceCachePlugin()],
  mermaidConfig,
})

const app = createApp(App)
const pinia = createPinia()

// 启动阶段先初始化 API 配置，避免首次请求前 baseURL 仍是默认值。
useApiConfigStore(pinia)
// Theme must be initialized once at app bootstrap. Otherwise some navigation flows can render
// without the `dark` class applied, causing the whole page to look "white".
const prefStore = usePreferenceStore(pinia)
prefStore.initTheme()
// Diagrams start in the app's theme, the same one md-editor switches mermaid to on a change.
mermaid.initialize(
  mermaidConfig({ startOnLoad: false, theme: prefStore.isDark ? 'dark' : 'default' })
)

app.use(pinia)
initDeploymentUI()
// Runs carry and learn the conversation's machine mount through these hooks.
registerMachineMountHooks(createMachineMountHooks())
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
