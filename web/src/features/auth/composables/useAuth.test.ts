import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { readAppStorage, writeAppStorage } from '@/shared/lib/storage/appStorage'
import { setActivePinia, createPinia } from 'pinia'

// fetchUserInfo is imported by useAuth from authApi; mock at that boundary.
const fetchUserInfo = vi.fn()
const loginWithPasswordApi = vi.fn()
const logoutApi = vi.fn()
vi.mock('@/features/auth/api/authApi', () => ({
  getUserInfo: () => fetchUserInfo(),
  loginWithPassword: (pw: string) => loginWithPasswordApi(pw),
  logout: () => logoutApi(),
}))

let currentIdentity = 'oidc'
const loadUseAuth = async (identity = currentIdentity) => {
  vi.resetModules()
  const base = await import('@/shared/api/base')
  base.setRuntimeIdentity(identity)
  const errors = await import('@/shared/api/errors')
  const nav = await import('@/shared/composables/useNavigation')
  nav.setNavigationService({ getOrigin: () => '', assign: vi.fn(), replace: replaceSpy })
  const storage = await import('@/shared/lib/storage/jsonCache')
  const mod = await import('@/features/auth/composables/useAuth')
  return {
    useAuth: mod.useAuth,
    redirectToLogin: mod.redirectToLogin,
    ApiClientError: errors.ApiClientError,
    readJsonCache: storage.readJsonCache,
    writeJsonCache: storage.writeJsonCache,
  }
}

// useAuth keeps a module-level promise; reset modules per test so
// each initAuth() runs fresh. ApiClientError must come from the SAME (reset)
// module graph as useAuth — otherwise instanceof checks across two copies fail.
const replaceSpy = vi.fn()

beforeEach(() => {
  currentIdentity = 'oidc'
  loginWithPasswordApi.mockReset()
})

it('跨源或含用户信息的返回地址只跳到无参数登录入口', async () => {
  const { browserLoginPath } = await import('@/shared/lib/loginReturn')
  expect(browserLoginPath('https://other.example/chat')).toBe('/api/auth/login')
  const target = new URL('/chat', window.location.origin)
  target.username = 'user'
  expect(browserLoginPath(target.href)).toBe('/api/auth/login')
})

describe('useAuth.initAuth 错误分类', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    fetchUserInfo.mockReset()
    logoutApi.mockReset()
    replaceSpy.mockReset()
    localStorage.clear()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('成功时标记已认证，非待确定', async () => {
    fetchUserInfo.mockResolvedValueOnce({ sub: 'u1', name: 'Alice' })
    const { useAuth } = await loadUseAuth()
    const { initAuth, isAuthenticated, isUndetermined } = useAuth()

    await initAuth()

    expect(isAuthenticated.value).toBe(true)
    expect(isUndetermined.value).toBe(false)
  })

  it('401 时标记未认证且非待确定（守卫据此跳登录）', async () => {
    const { useAuth, ApiClientError } = await loadUseAuth()
    fetchUserInfo.mockRejectedValueOnce(
      new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 })
    )
    const { initAuth, isAuthenticated, isUndetermined } = useAuth()

    await initAuth()

    expect(isAuthenticated.value).toBe(false)
    expect(isUndetermined.value).toBe(false)
  })

  it('网络错误时标记为待确定（不应跳登录）', async () => {
    const { useAuth, ApiClientError } = await loadUseAuth()
    fetchUserInfo.mockRejectedValueOnce(
      new ApiClientError({ kind: 'network', message: 'network down', retryable: true })
    )
    const { initAuth, isAuthenticated, isUndetermined } = useAuth()

    await initAuth()

    expect(isAuthenticated.value).toBe(false)
    expect(isUndetermined.value).toBe(true)
  })

  it('超时错误时同样标记为待确定', async () => {
    const { useAuth, ApiClientError } = await loadUseAuth()
    fetchUserInfo.mockRejectedValueOnce(
      new ApiClientError({ kind: 'timeout', message: 'Request timeout', retryable: true })
    )
    const { initAuth, isUndetermined } = useAuth()

    await initAuth()

    expect(isUndetermined.value).toBe(true)
  })
})

describe('useAuth.initAuth 乐观认证（缓存身份）', () => {
  const cached = { sub: 'u1', name: 'Alice', is_admin: true }

  beforeEach(() => {
    setActivePinia(createPinia())
    fetchUserInfo.mockReset()
    logoutApi.mockReset()
    replaceSpy.mockReset()
    localStorage.clear()
  })

  it('无缓存：阻塞等待校验，成功后写入缓存', async () => {
    fetchUserInfo.mockResolvedValueOnce({ sub: 'u2', name: 'Bob' })
    const { useAuth, readJsonCache } = await loadUseAuth()
    const { initAuth, isLoading, isAuthenticated } = useAuth()

    const pending = initAuth()
    expect(isLoading.value).toBe(true)
    await pending

    expect(isAuthenticated.value).toBe(true)
    expect(readJsonCache('authUser')).toEqual({ sub: 'u2', name: 'Bob' })
  })

  it('有缓存：initAuth 返回时已同步进入已认证态，不等网络', async () => {
    fetchUserInfo.mockReturnValueOnce(new Promise(() => {})) // 永不返回的死连接
    const { useAuth, writeJsonCache } = await loadUseAuth()
    writeJsonCache('authUser', cached)
    const { initAuth, isLoading, isAuthenticated, isAdmin, user } = useAuth()

    void initAuth()

    expect(isLoading.value).toBe(false)
    expect(isAuthenticated.value).toBe(true)
    expect(user.value?.sub).toBe('u1')
    expect(isAdmin.value).toBe(true)
  })

  it('有缓存：后台校验成功后以服务端身份为准并刷新缓存', async () => {
    fetchUserInfo.mockResolvedValueOnce({ sub: 'u1', name: 'Alice2', is_admin: false })
    const { useAuth, writeJsonCache, readJsonCache } = await loadUseAuth()
    writeJsonCache('authUser', cached)
    const { initAuth, isAdmin, user } = useAuth()

    await initAuth()

    expect(user.value?.name).toBe('Alice2')
    expect(isAdmin.value).toBe(false)
    expect(readJsonCache<{ name: string }>('authUser')?.name).toBe('Alice2')
  })

  it('有缓存但后台校验 401：清缓存、置未认证并跳登录', async () => {
    const { useAuth, ApiClientError, writeJsonCache, readJsonCache } = await loadUseAuth()
    writeJsonCache('authUser', cached)
    fetchUserInfo.mockRejectedValueOnce(
      new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 })
    )
    const { initAuth, isAuthenticated } = useAuth()

    await initAuth()

    expect(isAuthenticated.value).toBe(false)
    expect(readJsonCache('authUser')).toBeNull()
    expect(replaceSpy).toHaveBeenCalledTimes(1)
    expect(replaceSpy.mock.calls[0]?.[0]).toContain('/api/auth/login')
  })

  it('缓存过期时配对参数只在当前标签页恢复一次，不进入登录请求', async () => {
    const { useAuth, ApiClientError, writeJsonCache } = await loadUseAuth()
    const { restoreLoginReturn, takeLoginPair } = await import('@/shared/lib/loginReturn')
    writeJsonCache('authUser', cached)
    const link = '/chat/settings/devices?pair=fixture&x=1#details'
    window.history.replaceState(null, '', link)
    fetchUserInfo.mockRejectedValueOnce(
      new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 })
    )
    await useAuth().initAuth()

    const url = new URL(String(replaceSpy.mock.calls[0]?.[0]), 'http://x')
    expect(url.pathname).toBe('/api/auth/login')
    expect([...url.searchParams.keys()]).toEqual(['return_to'])
    expect(url.href).not.toContain('fixture')
    expect(window.location.search).toBe('')
    const target = new URL(url.searchParams.get('return_to')!)
    expect(target.origin).toBe(window.location.origin)
    expect(target.pathname).toBe('/chat/settings/devices')
    expect(target.search).toBe('')
    window.history.replaceState(null, '', target.href)
    restoreLoginReturn()
    expect(window.location.href).toBe(window.location.origin + '/chat/settings/devices?x=1#details')
    expect(takeLoginPair()).toBe('fixture')
    expect(takeLoginPair()).toBe('')
    window.history.replaceState(null, '', target.href)
    restoreLoginReturn()
    expect(window.location.search).toBe('')
    window.history.replaceState(null, '', '/')
  })

  it('有缓存但后台校验网络失败：沿用缓存身份，不跳登录', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const { useAuth, ApiClientError, writeJsonCache, readJsonCache } = await loadUseAuth()
    writeJsonCache('authUser', cached)
    fetchUserInfo.mockRejectedValueOnce(
      new ApiClientError({ kind: 'network', message: 'network down', retryable: true })
    )
    const { initAuth, isAuthenticated, isUndetermined } = useAuth()

    await initAuth()

    expect(isAuthenticated.value).toBe(true)
    expect(isUndetermined.value).toBe(false)
    expect(readJsonCache('authUser')).toEqual(cached)
    expect(replaceSpy).not.toHaveBeenCalled()
  })

  it('无缓存且 401：不在 initAuth 里跳登录（交给守卫），也不写缓存', async () => {
    const { useAuth, ApiClientError, readJsonCache } = await loadUseAuth()
    fetchUserInfo.mockRejectedValueOnce(
      new ApiClientError({ kind: 'unauthorized', message: 'Unauthorized', status: 401 })
    )
    const { initAuth, isAuthenticated } = useAuth()

    await initAuth()

    expect(isAuthenticated.value).toBe(false)
    expect(replaceSpy).not.toHaveBeenCalled()
    expect(readJsonCache('authUser')).toBeNull()
  })

  it('缓存版本不符视为无缓存，回退阻塞校验', async () => {
    fetchUserInfo.mockResolvedValueOnce(cached)
    const { useAuth, writeJsonCache } = await loadUseAuth()
    writeJsonCache('authUser', cached, 999)
    const { initAuth, isLoading } = useAuth()

    const pending = initAuth()
    expect(isLoading.value).toBe(true)
    await pending
  })

  it('并发/重复调用只发一次校验请求，且共享同一结果', async () => {
    fetchUserInfo.mockResolvedValueOnce(cached)
    const { useAuth } = await loadUseAuth()
    const { initAuth } = useAuth()

    const a = initAuth()
    const b = initAuth()
    await Promise.all([a, b])
    await initAuth()

    expect(a).toBe(b)
    expect(fetchUserInfo).toHaveBeenCalledTimes(1)
  })

  it('logout 清除缓存身份，避免下一位用户被乐观放行', async () => {
    logoutApi.mockResolvedValueOnce(undefined)
    const { useAuth, writeJsonCache, readJsonCache } = await loadUseAuth()
    writeJsonCache('authUser', cached)
    const { logout } = useAuth()
    const { useChatStore } = await import('@/features/chat/stores/chatStore')
    const chat = useChatStore()
    chat.restoreToComposer('tree', 'private input')
    chat.flushInboxRecovery()
    const { useDraftStore } = await import('@/features/chat/stores/draftStore')
    const drafts = useDraftStore()
    chat.setDraft(drafts.ensureEmptyDraft().key, 'private draft')
    const { questionRecovery } = await import('@/features/chat/questionRecoveryStorage')
    const question = questionRecovery('conversation', 'call')
    question.write({ drafts: [{ selected: ['private answer'], other: '', otherChosen: false }] })
    const { writeFollowedEntries } = await import('@/features/chat/followedEntriesStorage')
    writeFollowedEntries(['private-entry'])
    const generation = chat.inboxGeneration

    await logout()

    expect(readJsonCache('authUser')).toBeNull()
    expect(chat.composerRestores).toEqual({})
    expect(drafts.drafts).toEqual({})
    expect(drafts.rows).toEqual([])
    expect(chat.inboxGeneration).toBe(generation + 1)
    expect(question.read()).toBeUndefined()
    expect(
      Object.keys(sessionStorage).some((key) => key.startsWith('eino_flow_ui:v1:followed_entries:'))
    ).toBe(false)
    expect(Object.keys(sessionStorage).some((key) => key.includes(cached.sub))).toBe(false)
  })
})

describe('account changes', () => {
  const A = { sub: 'owner-a', name: 'Alice' }
  beforeEach(() => {
    setActivePinia(createPinia())
    fetchUserInfo.mockReset()
    logoutApi.mockReset()
    replaceSpy.mockReset()
    localStorage.clear()
    sessionStorage.clear()
  })
  it.each([A.sub, 'owner-b'])(
    'preserves only the returning owner’s data after a 401 (%s)',
    async (sub) => {
      const expired = await loadUseAuth()
      expired.writeJsonCache('authUser', A)
      writeAppStorage('conversationList', 'private')
      const { writeComposerDrafts } = await import('@/features/chat/composerDraftStorage')
      writeComposerDrafts({ branch: 'private' })
      fetchUserInfo.mockRejectedValueOnce(
        new expired.ApiClientError({ kind: 'unauthorized', message: 'expired' })
      )
      await expired.useAuth().initAuth()
      expect(expired.readJsonCache('authUser')).toBeNull()
      expect(readAppStorage('accountOwner')).toBe(A.sub)

      setActivePinia(createPinia())
      const offline = await loadUseAuth()
      fetchUserInfo.mockRejectedValueOnce(new Error('offline'))
      await offline.useAuth().initAuth()
      const drafts = await import('@/features/chat/composerDraftStorage')
      expect(drafts.readComposerDrafts()).toEqual({})
      expect(readAppStorage('accountOwner')).toBe(A.sub)

      setActivePinia(createPinia())
      const back = await loadUseAuth()
      fetchUserInfo.mockResolvedValueOnce({ sub })
      await back.useAuth().initAuth()
      expect(readAppStorage('accountOwner')).toBe(sub)
      expect(readAppStorage('conversationList')).toBe(sub === A.sub ? 'private' : null)
      const { readComposerDrafts } = await import('@/features/chat/composerDraftStorage')
      expect(readComposerDrafts()).toEqual(sub === A.sub ? { branch: 'private' } : {})
    }
  )
  it('keeps edits and deletions made while the cached account is being confirmed', async () => {
    const tab = await loadUseAuth()
    tab.writeJsonCache('authUser', A)
    const composer = await import('@/features/chat/composerDraftStorage')
    composer.writeComposerDrafts({ one: 'first', two: 'second' })
    const { useChatStore } = await import('@/features/chat/stores/chatStore')
    let confirm!: (user: typeof A) => void
    fetchUserInfo.mockReturnValueOnce(new Promise((resolve) => (confirm = resolve)))
    const pending = tab.useAuth().initAuth()
    const chat = useChatStore()
    expect(chat.drafts).toEqual({ one: 'first', two: 'second' })
    chat.setDraft('one', 'edited')
    chat.clearDraft('two')
    confirm(A)
    await pending
    expect(chat.drafts).toEqual({ one: 'edited' })
    expect(composer.readComposerDrafts()).toEqual({ one: 'edited' })
  })

  it('blocks stale reads, delayed writes and eviction after another tab switches accounts', async () => {
    const keys = [
      'lastConversationId',
      'lastConversationMessages',
      'conversationList',
      'providerData',
      'modelCatalog',
      'requestFormats',
      'lastManualChatSelection',
      'chatModels',
    ] as const
    const first = await loadUseAuth()
    const oldTab = await import('@/shared/lib/storage/appStorage')
    // Before the separate owner marker, authUser alone identified the cache.
    first.writeJsonCache('authUser', A)
    for (const key of keys) oldTab.writeAppStorage(key, 'original')
    fetchUserInfo.mockResolvedValueOnce(A)
    await first.useAuth().initAuth()
    for (const key of keys) expect(oldTab.readAppStorage(key)).toBe('original')

    setActivePinia(createPinia())
    const second = await loadUseAuth()
    const currentTab = await import('@/shared/lib/storage/appStorage')
    fetchUserInfo.mockResolvedValueOnce({ sub: 'owner-b' })
    await second.useAuth().initAuth()
    for (const key of keys) {
      expect(currentTab.readAppStorage(key)).toBeNull()
      oldTab.writeAppStorage(key, 'late')
      expect(currentTab.readAppStorage(key)).toBeNull()
      currentTab.writeAppStorage(key, 'current')
      expect(oldTab.readAppStorage(key)).toBeNull()
      oldTab.removeAppStorage(key)
      expect(currentTab.readAppStorage(key)).toBe('current')
    }
    oldTab.clearAccountCaches()
    for (const key of keys) expect(currentTab.readAppStorage(key)).toBe('current')

    oldTab.writeAppStorage('theme', 'dark')
    expect(currentTab.readAppStorage('theme')).toBe('dark')
  })

  it('clears account sessionStorage drafts and recovery keys on logout even when chat/draft stores are not initialized', async () => {
    logoutApi.mockResolvedValueOnce(undefined)
    sessionStorage.setItem('eino_flow_ui:v1:new_chat_drafts:owner-a', '[{"key":"d1","listedAt":1}]')
    sessionStorage.setItem('eino_flow_ui:v1:composer_drafts:owner-a', '{"c1":"secret"}')
    sessionStorage.setItem('eino_flow_ui:v1:inbox_recovery:owner-a', '{"queued":{}}')
    sessionStorage.setItem('eino_flow_ui:v1:question_recovery:["owner-a","c1","q1"]', '{}')
    sessionStorage.setItem('eino_flow_ui:v1:followed_entries:owner-a', '["c1"]')
    sessionStorage.setItem('unrelated_session_key', 'keep')

    const { useAuth } = await loadUseAuth()
    await useAuth().logout()

    expect(sessionStorage.getItem('eino_flow_ui:v1:new_chat_drafts:owner-a')).toBeNull()
    expect(sessionStorage.getItem('eino_flow_ui:v1:composer_drafts:owner-a')).toBeNull()
    expect(sessionStorage.getItem('eino_flow_ui:v1:inbox_recovery:owner-a')).toBeNull()
    expect(
      sessionStorage.getItem('eino_flow_ui:v1:question_recovery:["owner-a","c1","q1"]')
    ).toBeNull()
    expect(sessionStorage.getItem('eino_flow_ui:v1:followed_entries:owner-a')).toBeNull()
    expect(sessionStorage.getItem('unrelated_session_key')).toBe('keep')
  })

  it('keeps local caches usable when authentication is disabled', async () => {
    const { useAuth } = await loadUseAuth('local')
    const storage = await import('@/shared/lib/storage/appStorage')
    storage.writeAppStorage('conversationList', 'local')
    await useAuth().initAuth()
    expect(storage.readAppStorage('conversationList')).toBe('local')
    storage.writeAppStorage('conversationList', 'updated')
    expect(storage.readAppStorage('conversationList')).toBe('updated')
    storage.removeAppStorage('conversationList')
    expect(storage.readAppStorage('conversationList')).toBeNull()
    expect(fetchUserInfo).not.toHaveBeenCalled()
  })

  it('supports builtin password login and routes late 401s to /login preserving pairing state', async () => {
    loginWithPasswordApi.mockResolvedValueOnce(undefined)
    fetchUserInfo.mockResolvedValueOnce({ sub: 'single-owner', name: 'Owner', is_admin: true })
    const { useAuth, redirectToLogin } = await loadUseAuth('builtin')
    const auth = useAuth()
    expect(auth.isAuthEnabled.value).toBe(true)

    await auth.loginWithPassword('secret-pw')
    expect(loginWithPasswordApi).toHaveBeenCalledWith('secret-pw')
    expect(auth.isAuthenticated.value).toBe(true)
    expect(auth.isAdmin.value).toBe(true)

    redirectToLogin('/chat/environments?pair=secret-pair')
    expect(replaceSpy).toHaveBeenCalledTimes(1)
    const redirected = String(replaceSpy.mock.calls[0]?.[0])
    expect(redirected.startsWith('/login?return_to=')).toBe(true)
    expect(redirected).not.toContain('secret-pair')

    // A second late 401 arriving while already on /login must not clobber return_to.
    window.history.replaceState(null, '', redirected)
    redirectToLogin()
    expect(replaceSpy).toHaveBeenCalledTimes(1)
    expect(window.location.pathname + window.location.search).toBe(redirected)

    const { consumeSpaLoginReturn, takeLoginPair } = await import('@/shared/lib/loginReturn')
    const returnTo = new URL(redirected, window.location.origin).searchParams.get('return_to')!
    expect(consumeSpaLoginReturn(returnTo)).toBe('/chat/environments')
    expect(takeLoginPair()).toBe('secret-pair')

    // Once back in the app, a future 401 redirects again (isRedirecting was reset).
    window.history.replaceState(null, '', '/chat/c/later')
    redirectToLogin()
    expect(replaceSpy).toHaveBeenCalledTimes(2)
    expect(replaceSpy.mock.calls[1]?.[0]).toBe('/login?return_to=%2Fchat%2Fc%2Flater')
    const { spaLoginHref } = await import('@/shared/lib/loginReturn')
    expect(spaLoginHref('/chat')).toBe('/login')
    window.history.replaceState(null, '', '/')
  })

  it('keeps a pending draft write with the account that owns this tab', async () => {
    const tab = await loadUseAuth()
    fetchUserInfo.mockResolvedValueOnce(A)
    await tab.useAuth().initAuth()
    const { useChatStore } = await import('@/features/chat/stores/chatStore')
    const { useDraftStore } = await import('@/features/chat/stores/draftStore')
    const { nextTick } = await import('vue')
    const composer = await import('@/features/chat/composerDraftStorage')
    const drafts = await import('@/features/chat/draftStorage')
    const draft = useDraftStore().ensureEmptyDraft()
    useChatStore().setDraft(draft.key, 'private input')

    // Another tab signs in before the post-flush watchers persist the draft.
    const B = { sub: 'owner-b' }
    writeAppStorage('accountOwner', B.sub)
    tab.writeJsonCache('authUser', B)
    await nextTick()
    expect(composer.readComposerDrafts()).toEqual({ [draft.key]: 'private input' })
    expect(drafts.readStoredDrafts().map((item) => item.key)).toEqual([draft.key])
    const { notifyUnauthorized } = await import('@/shared/api/base')
    notifyUnauthorized()
    expect(tab.readJsonCache('authUser')).toEqual(B)
    expect(replaceSpy).not.toHaveBeenCalled()

    // Reload this tab with its sessionStorage intact.
    setActivePinia(createPinia())
    const reloaded = await loadUseAuth()
    fetchUserInfo.mockResolvedValueOnce(B)
    await reloaded.useAuth().initAuth()
    const { readComposerDrafts } = await import('@/features/chat/composerDraftStorage')
    const { readStoredDrafts } = await import('@/features/chat/draftStorage')
    expect(readComposerDrafts()).toEqual({})
    expect(readStoredDrafts()).toEqual([])
  })

  it.each(['success', '401'])(
    'ignores a late %s for a session another tab replaced',
    async (result) => {
      const tab = await loadUseAuth()
      tab.writeJsonCache('authUser', A)
      const B = { sub: 'owner-b' }
      if (result === 'success') fetchUserInfo.mockResolvedValueOnce(A)
      else
        fetchUserInfo.mockRejectedValueOnce(
          new tab.ApiClientError({ kind: 'unauthorized', message: 'expired' })
        )
      const composer = await import('@/features/chat/composerDraftStorage')
      composer.writeComposerDrafts({ branch: 'private' })
      const checked = tab.useAuth().initAuth()
      writeAppStorage('accountOwner', B.sub)
      tab.writeJsonCache('authUser', B)
      await checked

      expect(readAppStorage('accountOwner')).toBe(B.sub)
      expect(tab.readJsonCache('authUser')).toEqual(B)
      expect(replaceSpy).not.toHaveBeenCalled()
      expect(composer.readComposerDrafts()).toEqual({ branch: 'private' })
    }
  )

  it('a check still on its way when the user signs out signs nobody back in', async () => {
    let answer!: (user: typeof A) => void
    fetchUserInfo.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)))
    logoutApi.mockResolvedValueOnce(undefined)
    const { useAuth, writeJsonCache, readJsonCache } = await loadUseAuth()
    writeJsonCache('authUser', A)
    writeAppStorage('accountOwner', A.sub)
    const { initAuth, logout, isAuthenticated } = useAuth()
    const checked = initAuth()

    await logout()
    answer(A)
    await checked

    expect(isAuthenticated.value).toBe(false)
    expect(readJsonCache('authUser')).toBeNull()
    expect(readAppStorage('accountOwner')).toBeNull()
  })

  it('clears initPromise on failure and logout so subsequent retry and re-login work cleanly', async () => {
    logoutApi.mockResolvedValue(undefined)
    const { useAuth, ApiClientError } = await loadUseAuth()
    const { initAuth, logout, isAuthenticated, isUndetermined, user } = useAuth()

    // First check fails with a transient network error -> initPromise cleared -> retry succeeds.
    fetchUserInfo.mockRejectedValueOnce(
      new ApiClientError({ kind: 'network', message: 'offline', retryable: true })
    )
    await initAuth()
    expect(isUndetermined.value).toBe(true)
    expect(isAuthenticated.value).toBe(false)

    fetchUserInfo.mockResolvedValueOnce(A)
    await initAuth()
    expect(isAuthenticated.value).toBe(true)
    expect(user.value?.sub).toBe(A.sub)

    // Logout clears initPromise -> subsequent initAuth re-fetches and signs in the new user.
    await logout()
    expect(isAuthenticated.value).toBe(false)

    const B = { sub: 'owner-b', name: 'Bob' }
    fetchUserInfo.mockResolvedValueOnce(B)
    await initAuth()
    expect(isAuthenticated.value).toBe(true)
    expect(user.value?.sub).toBe(B.sub)
    expect(fetchUserInfo).toHaveBeenCalledTimes(3)
  })

  it('clears initPromise safely when fetchUserInfo throws synchronously', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const { useAuth } = await loadUseAuth()
    const { initAuth, isAuthenticated, isUndetermined, user } = useAuth()

    fetchUserInfo.mockImplementationOnce(() => {
      throw new Error('sync transport failure')
    })
    await initAuth()
    expect(isUndetermined.value).toBe(true)
    expect(isAuthenticated.value).toBe(false)

    fetchUserInfo.mockResolvedValueOnce(A)
    await initAuth()
    expect(isAuthenticated.value).toBe(true)
    expect(user.value?.sub).toBe(A.sub)
  })
})
