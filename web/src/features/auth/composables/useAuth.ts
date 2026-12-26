import { computed, readonly } from 'vue'
import { storeToRefs } from 'pinia'
import {
  getUserInfo as fetchUserInfo,
  loginWithPassword as loginWithPasswordApi,
  logout as logoutApi,
} from '@/features/auth/api/authApi'
import { useAuthStore } from '@/features/auth/stores/authStore'
import { getRuntimeApiUrl, isApiClientError, setUnauthorizedHandler } from '@/shared/api'
import { getRuntimeIdentity, isAuthEnabledRef } from '@/shared/api/base'
import type { AuthState, UserInfo } from '@/shared/types'
import {
  browserLoginPath,
  spaLoginHref,
  spaLoginLocation,
  type SpaLoginLocation,
} from '@/shared/lib/loginReturn'
import { getNavigation } from '@/shared/composables/useNavigation'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import {
  accountStorageKey,
  bindAccountStorage,
  readAccountOwner,
  unbindAccountStorage,
} from '@/shared/lib/storage/accountOwner'
import {
  clearAccountCaches,
  removeAppStorage,
  writeAppStorage,
} from '@/shared/lib/storage/appStorage'
import { readJsonCache, writeJsonCache } from '@/shared/lib/storage/jsonCache'
import { revokeClientExecutor } from '@/shared/services/clientExecutor'

// 认证模式由后端 /api/capabilities 的 identity 动态驱动（仅 'local' 关闭登录态）。
const authEnabled = () => isAuthEnabledRef.value

// 上次确认登录的身份。有它就乐观放行首帧，/userinfo 校验转后台：
// 首帧不再卡在网络上（后台久置回来时连接常是死的，最坏要等满超时+重试）。
// 安全性不变——数据全部来自受保护的 API，401 仍会跳登录。
const AUTH_USER_CACHE_VERSION = 1

// 首次检查只跑一次；并发调用共享同一个 Promise，失败或登出时清空以便重试/重登
let initPromise: Promise<void> | null = null
let logoutPromise: Promise<void> | null = null
let signedOut = false
let authEpoch = 0

// The identity expires with the session. Preserve ownership of the drafts and caches
// so that signing back in with the same account does not discard them.
const endSession = () => {
  const owner = readAccountOwner()
  if (owner) writeAppStorage('accountOwner', owner)
  removeAppStorage('authUser')
}

type BuiltinLoginNavigator = (location: SpaLoginLocation) => void | Promise<unknown>
let builtinLoginNavigator: BuiltinLoginNavigator | null = null

export const setBuiltinLoginNavigator = (navigator: BuiltinLoginNavigator | null): void => {
  builtinLoginNavigator = navigator
}

interface DesktopAuthWindow extends Window {
  webkit?: {
    messageHandlers?: {
      external?: {
        postMessage?: (message: string) => void
      }
    }
  }
  chrome?: {
    webview?: {
      postMessage?: (message: string) => void
    }
  }
  __mochyDesktopAuthAck?: () => void
}

const DESKTOP_AUTH_ACK_TIMEOUT_MS = 200

function getDesktopPostMessage(win: DesktopAuthWindow): ((message: string) => void) | null {
  const webkitHandler = win.webkit?.messageHandlers?.external
  if (typeof webkitHandler?.postMessage === 'function') {
    return (message: string) => webkitHandler.postMessage?.(message)
  }
  const webview = win.chrome?.webview
  if (typeof webview?.postMessage === 'function') {
    return (message: string) => webview.postMessage?.(message)
  }
  return null
}

function extractLoginReturnTo(loginPath: string, fallback: string): string {
  const queryIdx = loginPath.indexOf('?')
  if (queryIdx === -1) return fallback
  const returnTo = new URLSearchParams(loginPath.slice(queryIdx + 1)).get('return_to')
  return returnTo || fallback
}

// The route guard and a late 401 can both request login in the same turn.
let isRedirecting = false
export const redirectToLogin = (target?: string): void => {
  if (!authEnabled() || isRedirecting || typeof window === 'undefined') return
  const href = target ?? window.location.href
  if (getRuntimeIdentity() === 'builtin') {
    // Already sitting on /login: a late 401 from an earlier in-flight call must not
    // overwrite the current /login?return_to=... query.
    if (!target && window.location.pathname === '/login') return
    isRedirecting = true
    initPromise = null
    try {
      useAuthStore().setAuthResult({ isAuthenticated: false, user: null, error: null })
    } catch {
      // Pinia may not be mounted in isolated unit tests.
    }
    if (builtinLoginNavigator) {
      Promise.resolve(builtinLoginNavigator(spaLoginLocation(href))).finally(() => {
        isRedirecting = false
      })
    } else {
      try {
        getNavigation().replace(spaLoginHref(href))
      } finally {
        isRedirecting = false
      }
    }
    return
  }
  isRedirecting = true
  const loginPath = browserLoginPath(href)
  const loginUrl = getRuntimeApiUrl(loginPath)
  const desktopWin = window as DesktopAuthWindow
  const postDesktopMessage = getDesktopPostMessage(desktopWin)
  if (postDesktopMessage) {
    const returnTo = extractLoginReturnTo(loginPath, href)
    let settled = false
    const fallbackTimer = window.setTimeout(() => {
      if (settled) return
      settled = true
      delete desktopWin.__mochyDesktopAuthAck
      getNavigation().replace(loginUrl)
    }, DESKTOP_AUTH_ACK_TIMEOUT_MS)
    desktopWin.__mochyDesktopAuthAck = () => {
      if (settled) return
      settled = true
      window.clearTimeout(fallbackTimer)
      delete desktopWin.__mochyDesktopAuthAck
    }
    try {
      postDesktopMessage(JSON.stringify({ type: 'mochy:auth-login', url: loginUrl, returnTo }))
      return
    } catch {
      if (!settled) {
        settled = true
        window.clearTimeout(fallbackTimer)
        delete desktopWin.__mochyDesktopAuthAck
      }
    }
  }
  getNavigation().replace(loginUrl)
}

setUnauthorizedHandler(() => {
  if (signedOut || !authEnabled()) return
  const current = readJsonCache<UserInfo>('authUser', AUTH_USER_CACHE_VERSION)
  if (current && current.sub !== accountStorageKey()) return
  endSession()
  redirectToLogin()
})

export function useAuth() {
  const authStore = useAuthStore()
  const { isAuthenticated, isLoading, isUndetermined, user, error } = storeToRefs(authStore)

  /**
   * 初始化认证状态
   * 在应用挂载时调用一次
   */
  // returnTo is where a late 401 sends the user back to: the destination being
  // navigated to, which can differ from the address bar (redirected legacy URLs).
  const initAuth = (returnTo?: string): Promise<void> => {
    if (initPromise) return initPromise
    let current: Promise<void> | undefined
    let failed = false
    // eslint-disable-next-line prefer-const -- referenced inside onFailed callback before assignment completes
    current = runInitAuth(returnTo, () => {
      failed = true
      if (current && initPromise === current) initPromise = null
    })
    if (!failed) initPromise = current
    return current
  }

  // 注意：第一个 await 之前的部分同步执行——调用方在 initAuth() 返回后立刻就能
  // 看到乐观态（isLoading=false, isAuthenticated=true），据此决定是否等待。
  const runInitAuth = async (returnTo: string | undefined, onFailed: () => void): Promise<void> => {
    const epoch = authEpoch
    // 如果认证被禁用，立即设置为已认证状态
    if (!authEnabled()) {
      unbindAccountStorage()
      authStore.setAuthResult({
        isAuthenticated: true,
        user: null,
        error: null,
      })
      authStore.setLoading(false)
      return
    }
    if (logoutPromise) {
      await logoutPromise
      onFailed()
      if (signedOut || epoch !== authEpoch) return
    }

    authStore.clearError()
    authStore.setUndetermined(false)

    const cachedUser = readJsonCache<UserInfo>('authUser', AUTH_USER_CACHE_VERSION)
    const ownerAtStart = readAccountOwner()
    bindAccountStorage(cachedUser?.sub ?? null)
    const optimistic = cachedUser !== null
    if (optimistic) {
      authStore.setAuthResult({ isAuthenticated: true, user: cachedUser, error: null })
      authStore.setLoading(false)
    } else {
      authStore.setLoading(true)
    }

    try {
      const userInfo = await fetchUserInfo()
      if (epoch !== authEpoch || isRedirecting) return
      // A late response for this tab must not replace another tab's newer session.
      const owner = readAccountOwner()
      if (owner !== ownerAtStart && owner !== userInfo.sub) return
      signedOut = false
      const switching = owner !== userInfo.sub
      if (switching || (cachedUser && cachedUser.sub !== userInfo.sub)) notifyAccountReset()
      bindAccountStorage(userInfo.sub)
      writeAppStorage('accountOwner', userInfo.sub)
      if (switching) clearAccountCaches()
      authStore.setAuthResult({
        isAuthenticated: true,
        user: userInfo,
        error: null,
      })
      writeJsonCache('authUser', userInfo, AUTH_USER_CACHE_VERSION)
    } catch (err) {
      onFailed()
      if (epoch !== authEpoch || isRedirecting) return
      const isUnauthorized = isApiClientError(err) && err.kind === 'unauthorized'

      if (isUnauthorized) {
        const owner = readAccountOwner()
        if (owner && owner !== ownerAtStart) return
        // 确认未登录（401）：明确的状态。阻塞模式下守卫据此跳登录；乐观模式下
        // 守卫早已放行，只能由这里跳。
        endSession()
        authStore.setAuthResult({
          isAuthenticated: false,
          user: null,
          error: null,
        })
        authStore.setUndetermined(false)
        if (optimistic) redirectToLogin(returnTo)
      } else if (optimistic) {
        // 乐观态下校验失败（网络/超时）：保留缓存身份继续用；若会话真的失效，
        // 后续受保护 API 的 401 由 onUnauthorized 兜底跳登录。
        console.error('认证校验失败，沿用缓存身份:', err)
      } else {
        // 无法确认（网络/超时，已重试仍失败）：不要当成未登录而跳登录，
        // 否则移动端冷启动的瞬时网络抖动会被误判为掉登录。标记为待确定，
        // 由后续真正的 API 401 来兜底触发登录。
        authStore.setUndetermined(true)
        authStore.setAuthResult({
          isAuthenticated: false,
          user: null,
          error: '无法检查认证状态',
        })
        console.error('认证初始化错误:', err)
      }
    } finally {
      authStore.setLoading(false)
    }
  }

  /**
   * 登出用户并重定向到首页
   */
  const logout = async (): Promise<void> => {
    if (!authEnabled()) return
    signedOut = true
    authEpoch++
    initPromise = null
    notifyAccountReset()
    clearAccountCaches()
    bindAccountStorage(null)
    removeAppStorage('accountOwner')
    removeAppStorage('authUser')

    let currentLogout: Promise<void> | undefined
    // eslint-disable-next-line prefer-const -- self-referenced inside async finally block before assignment
    currentLogout = (async () => {
      try {
        // Revoke while the auth cookie is still valid, and notify the user's other tabs.
        await revokeClientExecutor()
        await logoutApi()
      } catch (err) {
        console.error('登出错误:', err)
      } finally {
        // 即使登出失败，也清除本地状态，并失效登出期间任何并发 initAuth
        authEpoch++
        initPromise = null
        if (currentLogout && logoutPromise === currentLogout) logoutPromise = null
        authStore.setAuthResult({ isAuthenticated: false, user: null, error: null })
      }
    })()
    logoutPromise = currentLogout
    await currentLogout
  }

  /**
   * 手动触发登录重定向
   */
  const login = (): void => {
    redirectToLogin()
  }

  /**
   * 极简内建密码登录：校验成功后刷新当前会话身份，不触发整页刷新
   */
  const loginWithPassword = async (password: string): Promise<void> => {
    await loginWithPasswordApi(password)
    signedOut = false
    isRedirecting = false
    initPromise = null
    await initAuth()
    if (!isAuthenticated.value && !isUndetermined.value) {
      throw new Error(error.value || '登录状态确认失败')
    }
  }

  /**
   * 清除错误状态
   */
  const clearError = (): void => {
    authStore.clearError()
  }

  // 计算的状态对象（便于使用）
  const authState = computed<AuthState>(() => ({
    isAuthenticated: isAuthenticated.value,
    isLoading: isLoading.value,
    user: user.value,
    error: error.value,
  }))

  // 管理员标志：来自后端 /userinfo 注入的 is_admin。认证关闭时为单租户本地部署，
  // 当前用户即所有者（管理员），与后端 requireAdmin 的判断保持一致。
  const isAdmin = computed<boolean>(() => {
    if (!isAuthEnabledRef.value) return true
    return user.value?.is_admin === true
  })

  return {
    // 状态（只读 refs 防止外部修改）
    isAuthenticated: readonly(isAuthenticated),
    isLoading: readonly(isLoading),
    isUndetermined: readonly(isUndetermined),
    user: readonly(user),
    error: readonly(error),
    isAuthEnabled: isAuthEnabledRef,
    isAdmin: readonly(isAdmin),
    authState: readonly(authState),

    // 操作方法
    initAuth,
    login,
    loginWithPassword,
    logout,
    clearError,
  }
}
