import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'

const fetchUserInfo = vi.fn()
const fetchCapabilities = vi.fn()
vi.mock('@/features/auth/api/authApi', () => ({
  getUserInfo: () => fetchUserInfo(),
  loginWithPassword: vi.fn(),
  logout: vi.fn(),
}))
vi.mock('@/shared/api/capabilitiesApi', () => ({
  fetchCapabilities: () => fetchCapabilities(),
}))
vi.mock('@/layout/ChatLayout.vue', () => ({ default: { render: () => null } }))
vi.mock('@/layout/LoginLayout.vue', () => ({ default: { render: () => null } }))
vi.mock('@/layout/NotFoundLayout.vue', () => ({ default: { render: () => null } }))
vi.mock('@/layout/ForbiddenLayout.vue', () => ({ default: { render: () => null } }))

const defaultCaps = (identity = 'oidc') => ({
  form: identity === 'local' ? 'single' : 'cloud',
  identity,
  sandboxes: [],
  sandboxTiers: [],
  sandboxProfiles: [],
  previewMode: 'disabled' as const,
  isolationAvailable: false,
  strongIsolation: false,
  webSearch: false,
  blobPublicUrl: false,
  blobPublicOrigin: '',
  cloudSpace: identity === 'oidc',
  machinesEnabled: false,
  memory: false,
})

const replaceSpy = vi.fn()

// router 与 useAuth 都有模块级状态（initPromise / 当前路由），每个用例重载一份。
const loadRouter = async () => {
  vi.resetModules()
  const nav = await import('@/shared/composables/useNavigation')
  nav.setNavigationService({ getOrigin: () => '', assign: vi.fn(), replace: replaceSpy })
  const { writeJsonCache } = await import('@/shared/lib/storage/jsonCache')
  const { ApiClientError } = await import('@/shared/api/errors')
  const router = (await import('@/router')).default
  return { router, writeJsonCache, ApiClientError }
}

// 让出一个宏任务：足以让不依赖网络的导航（含懒加载组件）完成。
const flush = () => new Promise((r) => setTimeout(r, 20))

describe('router 首次导航的认证守卫', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    fetchUserInfo.mockReset()
    fetchCapabilities.mockReset()
    fetchCapabilities.mockResolvedValue(defaultCaps('oidc'))
    replaceSpy.mockReset()
    localStorage.clear()
    window.history.replaceState(null, '', '/')
  })

  it('有缓存身份：/userinfo 未返回时首次导航即完成（首帧不等网络）', async () => {
    fetchUserInfo.mockReturnValue(new Promise(() => {})) // 后台久置后的死连接
    const { router, writeJsonCache } = await loadRouter()
    writeJsonCache('authUser', { sub: 'u1' })

    let done = false
    void router.push('/chat/c/abc').then(() => (done = true))
    await flush()

    expect(done).toBe(true)
    expect(router.currentRoute.value.name).toBe('conversation')
    expect(replaceSpy).not.toHaveBeenCalled()
  })

  it('无缓存身份：首次导航阻塞到 /userinfo 返回', async () => {
    let resolve!: (v: unknown) => void
    fetchUserInfo.mockReturnValue(new Promise((r) => (resolve = r)))
    const { router } = await loadRouter()

    let done = false
    const nav = router.push('/chat').then(() => (done = true))
    await flush()
    expect(done).toBe(false)

    resolve({ sub: 'u1' })
    await nav
    expect(router.currentRoute.value.name).toBe('chat')
    expect(replaceSpy).not.toHaveBeenCalled()
  })

  it.each([
    ['/', '/chat'],
    ['/chat/c/abc', '/chat/c/abc'],
    ['/chat/settings/devices?pair=fixture', '/chat/environments'],
    ['/chat/environments?pair=fixture', '/chat/environments'],
  ])('无缓存且 401，浏览器登录保留目标 %s', async (link, path) => {
    const { router, ApiClientError } = await loadRouter()
    fetchUserInfo.mockRejectedValue(
      new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 })
    )

    await router.push(link).catch(() => {})
    expect(replaceSpy).toHaveBeenCalledTimes(1)
    const login = new URL(replaceSpy.mock.calls[0]?.[0], window.location.origin)
    expect(login.pathname).toBe('/api/auth/login')
    expect([...login.searchParams.keys()]).toEqual(['return_to'])
    expect(login.href).not.toContain('fixture')
    const target = new URL(login.searchParams.get('return_to')!)
    expect(target.origin).toBe(window.location.origin)
    expect(target.pathname).toBe(path)
    expect(router.currentRoute.value.matched).toHaveLength(0)
  })

  it('配对链接先等缓存身份确认，401 时只跳一次登录', async () => {
    let reject!: (e: unknown) => void
    fetchUserInfo.mockReturnValue(new Promise((_, r) => (reject = r)))
    const link = '/chat/settings/devices?pair=fixture'
    window.history.replaceState(null, '', link)
    const { router, writeJsonCache, ApiClientError } = await loadRouter()
    writeJsonCache('authUser', { sub: 'u1' })
    const nav = router.push(link).catch(() => {})
    await flush()
    expect(router.currentRoute.value.matched).toHaveLength(0)
    reject(new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 }))
    await nav
    expect(replaceSpy).toHaveBeenCalledTimes(1)
    expect(replaceSpy.mock.calls[0]?.[0]).not.toContain('fixture')
    const { restoreLoginReturn, takeLoginPair } = await import('@/shared/lib/loginReturn')
    const login = new URL(replaceSpy.mock.calls[0]?.[0], window.location.origin)
    window.history.replaceState(null, '', login.searchParams.get('return_to'))
    restoreLoginReturn()
    expect(window.location.href).toBe(window.location.origin + '/chat/environments')
    expect(takeLoginPair()).toBe('fixture')
    expect(takeLoginPair()).toBe('')
  })

  it('登录返回后即使 URL 已无配对参数，也等身份检查结束再放行设备页', async () => {
    const { browserLoginPath } = await import('@/shared/lib/loginReturn')
    const path = browserLoginPath('/chat/environments?pair=fixture')
    const login = new URL(path, window.location.origin)
    window.history.replaceState(null, '', login.searchParams.get('return_to'))
    const { router, writeJsonCache } = await loadRouter()
    const { hasLoginPair, takeLoginPair } = await import('@/shared/lib/loginReturn')
    expect(window.location.href).toBe(window.location.origin + '/chat/environments')
    writeJsonCache('authUser', { sub: 'u1' })
    let resolve!: (v: unknown) => void
    fetchUserInfo.mockReturnValue(new Promise((r) => (resolve = r)))
    const nextGuard = vi.fn(() => true)
    router.beforeEach(nextGuard)
    const nav = router.push(window.location.pathname)
    await flushPromises()
    expect(fetchUserInfo).toHaveBeenCalledTimes(1)
    expect(nextGuard).not.toHaveBeenCalled()
    expect(hasLoginPair()).toBe(true)

    resolve({ sub: 'u1' })
    await nav
    expect(router.currentRoute.value.name).toBe('environments')
    expect(nextGuard).toHaveBeenCalledTimes(1)
    expect(takeLoginPair()).toBe('fixture')
    expect(hasLoginPair()).toBe(false)
    expect(takeLoginPair()).toBe('')
  })

  it('有缓存身份但后台校验 401：先放行，校验返回后跳登录', async () => {
    let reject!: (e: unknown) => void
    fetchUserInfo.mockReturnValue(new Promise((_, r) => (reject = r)))
    const { router, writeJsonCache, ApiClientError } = await loadRouter()
    writeJsonCache('authUser', { sub: 'u1' })

    await router.push('/chat')
    expect(router.currentRoute.value.name).toBe('chat')
    expect(replaceSpy).not.toHaveBeenCalled()

    reject(new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 }))
    await flush()
    expect(replaceSpy).toHaveBeenCalledTimes(1)
  })

  it('后续导航不再触发校验请求', async () => {
    fetchUserInfo.mockResolvedValue({ sub: 'u1' })
    const { router } = await loadRouter()

    await router.push('/chat')
    await router.push('/chat/settings')

    expect(fetchUserInfo).toHaveBeenCalledTimes(1)
  })

  it('identity=local：本机免登模式不请求 /userinfo，访问 /login 直接回 /chat', async () => {
    fetchCapabilities.mockResolvedValue(defaultCaps('local'))
    const { router } = await loadRouter()

    await router.push('/chat/c/abc')
    expect(router.currentRoute.value.name).toBe('conversation')
    expect(fetchUserInfo).not.toHaveBeenCalled()

    await router.push('/login')
    expect(router.currentRoute.value.name).toBe('chat')
    expect(replaceSpy).not.toHaveBeenCalled()
  })

  it('identity=builtin：未登录导航进入应用内 /login，已登录访问 /login 回目标页', async () => {
    fetchCapabilities.mockResolvedValue(defaultCaps('builtin'))
    const { router, ApiClientError } = await loadRouter()
    fetchUserInfo.mockRejectedValueOnce(
      new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 })
    )

    await router.push('/chat/c/abc')
    expect(router.currentRoute.value.name).toBe('login')
    expect(router.currentRoute.value.query.return_to).toBe('/chat/c/abc')
    expect(replaceSpy).not.toHaveBeenCalled()

    fetchUserInfo.mockResolvedValueOnce({ sub: 'single-owner', is_admin: true })
    const { useAuth } = await import('@/features/auth')
    await useAuth().loginWithPassword('secret')
    await router.push('/login?return_to=' + encodeURIComponent('/chat/c/abc?x=1#top'))
    expect(router.currentRoute.value.name).toBe('conversation')
    expect(router.currentRoute.value.params.id).toBe('abc')
    expect(router.currentRoute.value.query).toEqual({ x: '1' })
    expect(router.currentRoute.value.hash).toBe('#top')
  })

  it('同一源由缓存的 local 切换为 builtin：能力刷新后立即补验并跳转 /login', async () => {
    const { getRuntimeApiOrigin } = await import('@/shared/api/base')
    localStorage.setItem(
      `eino_flow_ui:v1:capabilities:${getRuntimeApiOrigin()}`,
      JSON.stringify({ identity: 'local', cloudSpace: false, sandboxes: [] })
    )
    fetchCapabilities.mockResolvedValue(defaultCaps('builtin'))
    const { router, ApiClientError } = await loadRouter()
    fetchUserInfo.mockRejectedValue(
      new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 })
    )

    await router.push('/chat/c/abc')
    const { useCapabilitiesStore } = await import('@/shared/stores/capabilitiesStore')
    await useCapabilitiesStore().load()
    await flushPromises()
    await flush()

    expect(router.currentRoute.value.name).toBe('login')
    expect(router.currentRoute.value.query.return_to).toBe('/chat/c/abc')
  })
})
