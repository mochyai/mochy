import type { RouteRecordRaw } from 'vue-router'

export const devRoutes: RouteRecordRaw[] = [
  {
    path: '/dev/conversation-map',
    name: 'dev-conversation-map',
    component: () => import('@/dev/ConversationMapDemo.vue'),
  },
  {
    path: '/dev/ask-user',
    name: 'dev-ask-user',
    component: () => import('@/dev/AskUserQuestionDemo.vue'),
  },
  {
    path: '/dev/stream',
    name: 'dev-stream',
    component: () => import('@/dev/DevStreamDebug.vue'),
  },
  {
    path: '/dev/screenshot-lab',
    name: 'dev-screenshot-lab',
    component: () => import('@/dev/ScreenshotLab.vue'),
  },
  {
    path: '/dev/provider-fallback-demo',
    name: 'dev-provider-fallback-demo',
    component: () => import('@/dev/ProviderFallbackDemo.vue'),
  },
  {
    path: '/dev/session-inbox-demo',
    name: 'dev-session-inbox-demo',
    component: () => import('@/dev/SessionInboxDemo.vue'),
  },
  {
    path: '/dev/machine-mount-demo',
    name: 'dev-machine-mount-demo',
    component: () => import('@/dev/MachineMountDemo.vue'),
  },
  {
    path: '/dev/tool-views-demo',
    name: 'dev-tool-views-demo',
    component: () => import('@/dev/ToolViewsDemo.vue'),
  },
  {
    path: '/dev/run-stop-demo',
    name: 'dev-run-stop-demo',
    component: () => import('@/dev/RunStopDemo.vue'),
  },
  {
    path: '/dev/async-tools-demo',
    name: 'dev-async-tools-demo',
    component: () => import('@/dev/AsyncToolsDemo.vue'),
  },
]
