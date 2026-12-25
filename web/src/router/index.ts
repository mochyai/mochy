import { watch } from 'vue'
import { createRouter, createWebHistory } from 'vue-router'
import type { RouteLocationNormalized } from 'vue-router'
import { redirectToLogin, setBuiltinLoginNavigator, useAuth } from '@/features/auth'
import { runtimeIdentity } from '@/shared/api/base'
import {
  consumeSpaLoginReturn,
  hasLoginPair,
  restoreLoginReturn,
  spaLoginLocation,
} from '@/shared/lib/loginReturn'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { deploymentRoutes } from '@/extensions/ui'
import { chatRoutes } from './chatRoutes'

const includeDevRoutes = import.meta.env.DEV || import.meta.env.VITE_ENABLE_DEV_ROUTES === 'true'

restoreLoginReturn()

const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes: [
    {
      path: '/login',
      name: 'login',
      component: () => import('@/layout/LoginLayout.vue'),
    },
    {
      path: '/chat/experience',
      name: 'experience',
      component: () => import('@/layout/ExperienceLab.vue'),
      // With a backend: opens on the recording list.
      props: { remote: true },
      meta: { requiresAuth: true },
      // Recordings hold every user's raw traffic: admins only. Runs after the
      // global guard, so the identity is already known (cached or verified);
      // the backend enforces the same rule on every experience API.
      beforeEnter: () => {
        const { isAdmin, isUndetermined } = useAuth()
        if (isAdmin.value) return true
        return {
          name: 'forbidden',
          query: isUndetermined.value ? { reason: 'undetermined' } : {},
          replace: true,
        }
      },
    },
    {
      path: '/chat/forbidden',
      name: 'forbidden',
      component: () => import('@/layout/ForbiddenLayout.vue'),
      meta: { requiresAuth: true },
    },
    {
      path: '/',
      name: 'home',
      redirect: '/chat',
    },
    ...deploymentRoutes(),
    ...chatRoutes,
    ...(includeDevRoutes
      ? [
          {
            path: '/dev/conversation-map',
            name: 'dev-conversation-map',
            component: () => import('@/pages/ConversationMapDemo.vue'),
          },
          {
            path: '/dev/ask-user',
            name: 'dev-ask-user',
            component: () => import('@/pages/AskUserQuestionDemo.vue'),
          },
          {
            path: '/dev/stream',
            name: 'dev-stream',
            component: () => import('@/pages/DevStreamDebug.vue'),
          },
          {
            path: '/dev/screenshot-lab',
            name: 'dev-screenshot-lab',
            component: () => import('@/pages/ScreenshotLab.vue'),
          },
          {
            path: '/dev/provider-fallback-demo',
            name: 'dev-provider-fallback-demo',
            component: () => import('@/pages/ProviderFallbackDemo.vue'),
          },
          {
            path: '/dev/session-inbox-demo',
            name: 'dev-session-inbox-demo',
            component: () => import('@/pages/SessionInboxDemo.vue'),
          },
          {
            path: '/dev/machine-mount-demo',
            name: 'dev-machine-mount-demo',
            component: () => import('@/pages/MachineMountDemo.vue'),
          },
          {
            path: '/dev/tool-views-demo',
            name: 'dev-tool-views-demo',
            component: () => import('@/pages/ToolViewsDemo.vue'),
          },
          {
            path: '/dev/run-stop-demo',
            name: 'dev-run-stop-demo',
            component: () => import('@/pages/RunStopDemo.vue'),
          },
          {
            path: '/dev/async-tools-demo',
            name: 'dev-async-tools-demo',
            component: () => import('@/pages/AsyncToolsDemo.vue'),
          },
        ]
      : []),
    {
      path: '/:pathMatch(.*)*',
      name: 'not-found',
      component: () => import('@/layout/NotFoundLayout.vue'),
    },
  ],
})

setBuiltinLoginNavigator((location) => router.replace(location))

watch(runtimeIdentity, async (nextId, prevId) => {
  if (!prevId || !nextId || nextId === prevId) return
  const current = router.currentRoute.value
  if (current.matched.length === 0) return

  if (nextId === 'local') {
    if (current.name === 'login') {
      await router.replace({ path: '/chat' })
    }
    return
  }

  if (prevId === 'local') {
    const resolvedHref = router.resolve(current.fullPath).href
    const { isAuthenticated, isUndetermined, initAuth } = useAuth()
    await initAuth(resolvedHref)
    const active = router.currentRoute.value
    const requiresAuth = active.matched.some((record) => record.meta.requiresAuth)
    if (requiresAuth && !isAuthenticated.value && !isUndetermined.value) {
      const targetHref = router.resolve(active.fullPath).href
      if (nextId === 'builtin') {
        await router.replace(spaLoginLocation(targetHref))
      } else {
        redirectToLogin(targetHref)
      }
    }
    return
  }

  if (current.name === 'login' && nextId === 'oidc') {
    const dest = consumeSpaLoginReturn(
      typeof current.query.return_to === 'string' ? current.query.return_to : undefined
    )
    redirectToLogin(new URL(dest, window.location.origin).href)
  }
})

// 全局导航守卫
router.beforeEach(async (to: RouteLocationNormalized) => {
  const capabilitiesStore = useCapabilitiesStore()
  if (!capabilitiesStore.loaded && !capabilitiesStore.identity) {
    await capabilitiesStore.load()
  }

  const { isAuthenticated, isLoading, isUndetermined, initAuth, isAuthEnabled } = useAuth()

  // 如果认证被禁用（本机免登），允许所有导航；直接打开 /login 时回聊天页
  if (!isAuthEnabled.value) {
    if (to.name === 'login') {
      return { path: '/chat', replace: true }
    }
    return true
  }

  if (to.name === 'login') {
    if (capabilitiesStore.identity === 'oidc') {
      const dest = consumeSpaLoginReturn(
        typeof to.query.return_to === 'string' ? to.query.return_to : undefined
      )
      redirectToLogin(new URL(dest, window.location.origin).href)
      return false
    }
    if (isLoading.value) {
      await initAuth()
    }
    if (isAuthenticated.value) {
      const dest = consumeSpaLoginReturn(
        typeof to.query.return_to === 'string' ? to.query.return_to : undefined
      )
      const resolved = router.resolve(dest)
      return {
        path: resolved.path,
        query: resolved.query,
        hash: resolved.hash,
        replace: true,
      }
    }
    return true
  }

  // 配对页挂载即消费链接，须等身份检查结束。登录返回时配对参数已从 URL 移入内存。
  const isPairingDestination =
    to.name === 'environments' || (to.name === 'settings' && to.params.section === 'devices')
  const pairing = isPairingDestination && (to.query.pair || hasLoginPair())
  if (isLoading.value || pairing) {
    const pending = initAuth(router.resolve(to.fullPath).href)
    if (isLoading.value || pairing) await pending
  }

  // 检查路由是否需要认证
  const requiresAuth = to.matched.some((record) => record.meta.requiresAuth)

  // 认证态无法确认（网络/超时，非 401）：乐观放行，不跳登录。冷启动的瞬时网络
  // 抖动不应触发整页重登；若用户确实未登录，后续受保护 API 会返回真 401，
  // 由 onUnauthorized 兜底跳登录。
  if (requiresAuth && !isAuthenticated.value && isUndetermined.value) {
    return true
  }

  if (requiresAuth && !isAuthenticated.value) {
    const resolvedHref = router.resolve(to.fullPath).href
    if (capabilitiesStore.identity === 'builtin') {
      return { ...spaLoginLocation(resolvedHref), replace: true }
    }
    redirectToLogin(resolvedHref)
    return false
  }

  return true
})

export default router
