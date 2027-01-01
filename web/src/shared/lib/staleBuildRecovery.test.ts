import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import {
  forceRefreshToLatest,
  installStaleBuildRecovery,
  isChunkLoadError,
} from '@/shared/lib/staleBuildRecovery'

describe('isChunkLoadError', () => {
  it.each([
    'Failed to fetch dynamically imported module: https://x/assets/a.js', // Chromium
    'Importing a module script failed.', // Safari / iOS
    'error loading dynamically imported module: https://x/assets/a.js', // Firefox
    'Unable to preload CSS for /assets/a.css', // Vite CSS preload
  ])('识别 chunk 加载失败：%s', (msg) => {
    expect(isChunkLoadError(new Error(msg))).toBe(true)
  })

  it('其它错误/非 Error 值不算', () => {
    expect(isChunkLoadError(new Error('Cannot read properties of undefined'))).toBe(false)
    expect(isChunkLoadError('Failed to fetch dynamically imported module')).toBe(false)
    expect(isChunkLoadError(null)).toBe(false)
  })
})

describe('installStaleBuildRecovery', () => {
  const recover = vi.fn(() => true)

  const setup = () => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: { render: () => null } },
        {
          path: '/broken',
          component: () => Promise.reject(new Error('Importing a module script failed.')),
        },
        { path: '/buggy', component: () => Promise.reject(new Error('boom')) },
      ],
    })
    installStaleBuildRecovery(router)
    return router
  }

  beforeEach(() => {
    recover.mockClear()
    window.__recoverStaleBuild = recover
  })
  afterEach(() => {
    delete window.__recoverStaleBuild
  })

  it('vite:preloadError 触发恢复', () => {
    setup()
    window.dispatchEvent(new Event('vite:preloadError'))
    expect(recover).toHaveBeenCalledTimes(1)
  })

  it('路由组件 chunk 加载失败触发恢复', async () => {
    const router = setup()
    await router.push('/broken').catch(() => {})
    expect(recover).toHaveBeenCalledTimes(1)
  })

  it('路由组件的普通异常不触发恢复（不掩盖真 bug）', async () => {
    const router = setup()
    await router.push('/buggy').catch(() => {})
    expect(recover).not.toHaveBeenCalled()
  })

  it('内联恢复脚本缺失时静默跳过', async () => {
    delete window.__recoverStaleBuild
    const router = setup()
    expect(() => window.dispatchEvent(new Event('vite:preloadError'))).not.toThrow()
    await router.push('/broken').catch(() => {})
  })
})

describe('forceRefreshToLatest', () => {
  afterEach(() => {
    delete window.__forceRefresh
  })

  it('委托给 index.html 暴露的 __forceRefresh', () => {
    const force = vi.fn()
    window.__forceRefresh = force
    forceRefreshToLatest()
    expect(force).toHaveBeenCalledTimes(1)
  })

  it('缺少 __forceRefresh 时回退到 location.reload', () => {
    const reload = vi.fn()
    forceRefreshToLatest({ location: { reload } } as unknown as Window)
    expect(reload).toHaveBeenCalledTimes(1)
  })
})

// The inline <script id="stale-build-recovery"> in index.html runs before any bundle,
// so it's tested as shipped: extract its source and run it against fake globals.
describe('index.html 内联 stale-build 恢复脚本', () => {
  const html = readFileSync(resolve(__dirname, '../../../index.html'), 'utf-8')
  const source = html.match(/<script id="stale-build-recovery">([\s\S]*?)<\/script>/)?.[1] ?? ''

  it('index.html 中存在该脚本', () => {
    expect(source).toContain('__recoverStaleBuild')
  })

  type Listener = (e: { target: unknown }) => void
  type Probe = (url: string, init: RequestInit) => Promise<{ ok: boolean }>
  const online: Probe = () => Promise.resolve({ ok: true })
  const boot = (
    opts: {
      storage?: Storage
      sw?: unknown
      fetch?: Probe | null
      location?: {
        reload: ReturnType<typeof vi.fn>
        replace?: ReturnType<typeof vi.fn>
        pathname?: string
        search?: string
        hash?: string
      }
      history?: { state: unknown; replaceState: ReturnType<typeof vi.fn> }
      caches?: { keys: () => Promise<string[]>; delete: (k: string) => Promise<boolean> }
      onLine?: boolean
    } = {}
  ) => {
    const win: {
      __recoverStaleBuild?: () => boolean
      __forceRefresh?: () => void
      history?: { state: unknown; replaceState: ReturnType<typeof vi.fn> }
      caches?: { keys: () => Promise<string[]>; delete: (k: string) => Promise<boolean> }
    } = {}
    if (opts.history) win.history = opts.history
    if (opts.caches) win.caches = opts.caches
    const location = opts.location ?? { reload: vi.fn() }
    const unregister = vi.fn(() => Promise.resolve(true))
    const navigator = {
      ...(opts.onLine !== undefined ? { onLine: opts.onLine } : {}),
      serviceWorker:
        'sw' in opts
          ? opts.sw
          : { getRegistrations: () => Promise.resolve([{ unregister }, { unregister }]) },
    }
    let onError: Listener = () => {}
    const addEventListener = (type: string, fn: Listener, capture: boolean) => {
      if (type === 'error' && capture) onError = fn
    }
    const fetch = vi.fn(opts.fetch === undefined ? online : (opts.fetch ?? undefined))
    new Function(
      'window',
      'location',
      'navigator',
      'sessionStorage',
      'addEventListener',
      'fetch',
      source
    )(
      win,
      location,
      navigator,
      opts.storage ?? sessionStorage,
      addEventListener,
      opts.fetch === null ? undefined : fetch
    )
    return {
      fetch,
      recover: () => win.__recoverStaleBuild!(),
      forceRefresh: () => win.__forceRefresh!(),
      fail: (target: unknown) => onError({ target }),
      reload: location.reload,
      replace: location.replace,
      unregister,
    }
  }
  const settle = () => new Promise((r) => setTimeout(r, 0))
  const useAllFakeTimers = () => {
    vi.useRealTimers()
    vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
    vi.setSystemTime(1_000_000)
  }

  beforeEach(() => {
    sessionStorage.clear()
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(1_000_000)
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('入口 JS 404：第一次直接 reload，不动 SW', async () => {
    const env = boot()
    env.fail({ src: 'https://h/assets/index-OLD.js' })
    await settle()
    expect(env.reload).toHaveBeenCalledTimes(1)
    expect(env.unregister).not.toHaveBeenCalled()
  })

  it('reload 后仍失败（SW 预缓存的 HTML 本身就是旧的）：注销 SW 再 reload', async () => {
    boot().fail({ src: 'https://h/assets/index-OLD.js' })
    await settle()
    vi.setSystemTime(1_002_000)
    const env = boot() // 新页面
    env.fail({ src: 'https://h/assets/index-OLD.js' })
    await settle()
    expect(env.unregister).toHaveBeenCalledTimes(2)
    expect(env.reload).toHaveBeenCalledTimes(1)
  })

  it('窗口内第三次失败放弃，避免源站故障时无限刷新', async () => {
    boot().recover()
    await settle()
    boot().recover()
    await settle()
    const env = boot()
    expect(env.recover()).toBe(false)
    await settle()
    expect(env.reload).not.toHaveBeenCalled()
  })

  it('超出时间窗后重新从第一级开始', async () => {
    boot().recover()
    await settle()
    boot().recover()
    await settle()
    vi.setSystemTime(1_000_000 + 61_000)
    const env = boot()
    expect(env.recover()).toBe(true)
    await settle()
    expect(env.unregister).not.toHaveBeenCalled()
    expect(env.reload).toHaveBeenCalledTimes(1)
  })

  it('同一页面内多路上报（资源 error + preloadError + router.onError）只算一次', async () => {
    const env = boot()
    env.fail({ src: 'https://h/assets/ChatLayout-OLD.js' })
    expect(env.recover()).toBe(true)
    expect(env.recover()).toBe(true)
    await settle()
    expect(env.reload).toHaveBeenCalledTimes(1)
    expect(env.unregister).not.toHaveBeenCalled()
    expect(JSON.parse(sessionStorage.getItem('eino_flow_ui:stale_build_recovery') ?? '{}').n).toBe(
      1
    )
  })

  it('CSS 资源失败同样触发', async () => {
    const env = boot()
    env.fail({ href: 'https://h/assets/index-OLD.css' })
    await settle()
    expect(env.reload).toHaveBeenCalledTimes(1)
  })

  it('标了 data-optional 的构建产物失败不触发（可有可无的资源，如 Windows 中文字体）', async () => {
    const env = boot()
    env.fail({ href: 'https://h/assets/index-NOTO.css', dataset: { optional: '' } })
    await settle()
    expect(env.reload).not.toHaveBeenCalled()
  })

  it('非构建产物（图片、API、外链脚本）失败不触发', async () => {
    const env = boot()
    env.fail({ src: 'https://h/assets/logo.svg' })
    env.fail({ src: 'https://h/api/files/a.js' })
    env.fail({ src: 'https://cdn.example.com/lib.js' })
    env.fail({ src: '' })
    env.fail(null)
    await settle()
    expect(env.reload).not.toHaveBeenCalled()
  })

  it('sessionStorage 不可用时不自动刷新（没有防循环保护）', () => {
    const broken = {
      getItem: () => {
        throw new Error('SecurityError')
      },
    } as unknown as Storage
    const env = boot({ storage: broken })
    expect(env.recover()).toBe(false)
    expect(env.reload).not.toHaveBeenCalled()
  })

  it('第二级但浏览器不支持 SW：直接 reload', async () => {
    boot({ sw: undefined }).recover()
    await settle()
    const env = boot({ sw: undefined })
    env.recover()
    await settle()
    expect(env.reload).toHaveBeenCalledTimes(1)
  })

  it('注销 SW 失败也照样 reload', async () => {
    boot().recover()
    await settle()
    const env = boot({ sw: { getRegistrations: () => Promise.reject(new Error('x')) } })
    env.recover()
    await settle()
    expect(env.reload).toHaveBeenCalledTimes(1)
  })

  it('离线（探测请求失败）：不刷新、不消耗预算，恢复联网后照常从第一级开始', async () => {
    const offline = boot({ fetch: () => Promise.reject(new TypeError('Failed to fetch')) })
    expect(offline.recover()).toBe(true)
    await settle()
    expect(offline.reload).not.toHaveBeenCalled()
    expect(sessionStorage.getItem('eino_flow_ui:stale_build_recovery')).toBeNull()
    // Same page, later failure while online again: not stuck behind the in-flight guard.
    offline.fetch.mockImplementation(online)
    offline.fail({ src: 'https://h/assets/mermaid.core-OLD.js' })
    await settle()
    expect(offline.reload).toHaveBeenCalledTimes(1)
    expect(offline.unregister).not.toHaveBeenCalled()
  })

  it('源站异常（非 2xx）：不刷新，避免把 App 换成网关错误页', async () => {
    const env = boot({ fetch: () => Promise.resolve({ ok: false }) })
    env.recover()
    await settle()
    expect(env.reload).not.toHaveBeenCalled()
    expect(env.unregister).not.toHaveBeenCalled()
  })

  it('探测绕过 HTTP 缓存与 SW 预缓存（HEAD + no-store + 唯一 query）', async () => {
    const env = boot()
    env.recover()
    await settle()
    const [url, init] = env.fetch.mock.calls[0] ?? []
    expect(url).toMatch(/^\/index\.html\?stale-probe=\d+$/)
    expect(init).toEqual({ method: 'HEAD', cache: 'no-store' })
  })

  it('没有 fetch 的环境不探测，按原策略恢复', async () => {
    const env = boot({ fetch: null })
    env.recover()
    await settle()
    expect(env.reload).toHaveBeenCalledTimes(1)
  })

  it('启动时同步剥离 URL 中的 __reload 参数，保留路径、其他参数和 hash', () => {
    const replaceState = vi.fn()
    boot({
      location: {
        pathname: '/chat/c/123',
        search: '?foo=1&__reload=999&bar=2',
        hash: '#bottom',
        reload: vi.fn(),
        replace: vi.fn(),
      },
      history: { state: { keep: true }, replaceState },
    })
    expect(replaceState).toHaveBeenCalledWith({ keep: true }, '', '/chat/c/123?foo=1&bar=2#bottom')

    const cleanReplaceState = vi.fn()
    boot({
      location: {
        pathname: '/chat/c/123',
        search: '?foo=1',
        hash: '',
        reload: vi.fn(),
        replace: vi.fn(),
      },
      history: { state: null, replaceState: cleanReplaceState },
    })
    expect(cleanReplaceState).not.toHaveBeenCalled()
  })

  it('支持 location.replace 时用同路径 ?__reload 绕开 SW 预缓存壳（含空问号边界）', async () => {
    const replace = vi.fn()
    const reload = vi.fn()
    const env = boot({
      location: { pathname: '/chat/c/abc', search: '?a=1', hash: '#h', replace, reload },
    })
    env.fail({ src: 'https://h/assets/index-OLD.js' })
    await settle()
    expect(replace).toHaveBeenCalledWith('/chat/c/abc?a=1&__reload=1000000#h')
    expect(reload).not.toHaveBeenCalled()

    const bareReplace = vi.fn()
    const bareEnv = boot({
      location: { pathname: '/chat', search: '?', hash: '', replace: bareReplace, reload: vi.fn() },
    })
    bareEnv.forceRefresh()
    await settle()
    expect(bareReplace).toHaveBeenCalledWith('/chat?__reload=1000000')
  })

  it('__forceRefresh 正常注销 SW、清缓存并带 __reload 刷新；SW/缓存都卡死时 1.5s 兜底刷新', async () => {
    useAllFakeTimers()

    const del = vi.fn(() => Promise.resolve(true))
    const replace = vi.fn()
    const okEnv = boot({
      location: { pathname: '/chat/settings', search: '', hash: '', replace, reload: vi.fn() },
      caches: { keys: () => Promise.resolve(['workbox-precache', 'lazy-assets']), delete: del },
    })
    okEnv.forceRefresh()
    await vi.advanceTimersByTimeAsync(0)
    expect(okEnv.unregister).toHaveBeenCalledTimes(2)
    expect(del).toHaveBeenCalledWith('workbox-precache')
    expect(del).toHaveBeenCalledWith('lazy-assets')
    expect(replace).toHaveBeenCalledWith('/chat/settings?__reload=1000000')

    const stuckReplace = vi.fn()
    const stuckEnv = boot({
      location: { pathname: '/chat', search: '', hash: '', replace: stuckReplace, reload: vi.fn() },
      sw: { getRegistrations: () => new Promise(() => {}) },
      caches: {
        keys: () => new Promise<string[]>(() => {}),
        delete: vi.fn(() => new Promise<boolean>(() => {})),
      },
    })
    stuckEnv.forceRefresh()
    await vi.advanceTimersByTimeAsync(1499)
    expect(stuckReplace).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(stuckReplace).toHaveBeenCalledWith('/chat?__reload=1001500')
  })

  it('第二级清理时 SW 卡死不阻塞：并行清缓存并在 1.5s 后强制刷新', async () => {
    useAllFakeTimers()

    const first = boot()
    first.recover()
    await vi.advanceTimersByTimeAsync(0)

    const del = vi.fn(() => Promise.resolve(true))
    const replace = vi.fn()
    const second = boot({
      location: { pathname: '/chat', search: '', hash: '', replace, reload: vi.fn() },
      sw: { getRegistrations: () => new Promise(() => {}) },
      caches: { keys: () => Promise.resolve(['workbox-precache']), delete: del },
    })
    second.recover()
    await vi.advanceTimersByTimeAsync(0)
    await vi.advanceTimersByTimeAsync(1499)
    expect(del).toHaveBeenCalledWith('workbox-precache')
    expect(replace).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(1)
    expect(replace).toHaveBeenCalledWith('/chat?__reload=1001500')
  })

  it('黑洞弱网（HEAD 探测超时 3s，但本地 SW 正常返回）：不刷新、不消耗预算', async () => {
    useAllFakeTimers()

    const replace = vi.fn()
    const env = boot({
      onLine: true,
      location: { pathname: '/chat', search: '', hash: '', replace, reload: vi.fn() },
      fetch: () => new Promise(() => {}),
      sw: {
        controller: {},
        getRegistrations: () => Promise.resolve([]),
      },
    })
    expect(env.recover()).toBe(true)
    await vi.advanceTimersByTimeAsync(4000)
    expect(replace).not.toHaveBeenCalled()
    expect(sessionStorage.getItem('eino_flow_ui:stale_build_recovery')).toBeNull()
  })

  it('慢探测在 3.0s–3.8s 间返回 200 OK 时不会被提前丢弃', async () => {
    useAllFakeTimers()

    let resolveFetch!: (res: { ok: boolean }) => void
    const replace = vi.fn()
    const env = boot({
      onLine: true,
      location: { pathname: '/chat/c/5', search: '', hash: '', replace, reload: vi.fn() },
      fetch: () =>
        new Promise<{ ok: boolean }>((r) => {
          resolveFetch = r
        }),
      sw: {
        controller: {},
        getRegistrations: () => new Promise(() => {}),
      },
    })
    env.recover()
    await vi.advanceTimersByTimeAsync(3200)
    expect(replace).not.toHaveBeenCalled()

    resolveFetch({ ok: true })
    await vi.advanceTimersByTimeAsync(0)
    expect(replace).toHaveBeenCalledWith('/chat/c/5?__reload=1003200')
  })

  it('Safari SW 守护进程死锁（HEAD 超时 3s 且 getRegistrations 也卡住）：第 1 级带 __reload 刷新，第 2 级并行清缓存并限时刷新', async () => {
    useAllFakeTimers()

    const replace1 = vi.fn()
    const first = boot({
      onLine: true,
      location: { pathname: '/chat/c/9', search: '', hash: '', replace: replace1, reload: vi.fn() },
      fetch: () => new Promise(() => {}),
      sw: {
        controller: {},
        getRegistrations: () => new Promise(() => {}),
      },
    })
    expect(first.recover()).toBe(true)
    await vi.advanceTimersByTimeAsync(3799)
    expect(replace1).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(1)
    expect(replace1).toHaveBeenCalledWith('/chat/c/9?__reload=1003800')
    expect(JSON.parse(sessionStorage.getItem('eino_flow_ui:stale_build_recovery') ?? '{}').n).toBe(
      1
    )

    const del = vi.fn(() => Promise.resolve(true))
    const replace2 = vi.fn()
    const second = boot({
      onLine: true,
      location: { pathname: '/chat/c/9', search: '', hash: '', replace: replace2, reload: vi.fn() },
      fetch: () => new Promise(() => {}),
      sw: {
        controller: {},
        getRegistrations: () => new Promise(() => {}),
      },
      caches: { keys: () => Promise.resolve(['workbox-precache']), delete: del },
    })
    expect(second.recover()).toBe(true)
    await vi.advanceTimersByTimeAsync(3800)
    expect(del).toHaveBeenCalledWith('workbox-precache')
    expect(replace2).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1500)
    expect(replace2).toHaveBeenCalledWith('/chat/c/9?__reload=1009100')
    expect(JSON.parse(sessionStorage.getItem('eino_flow_ui:stale_build_recovery') ?? '{}').n).toBe(
      2
    )
  })

  it('读取 serviceWorker 或 caches 同步抛 SecurityError 时仍能完成强制刷新并释放恢复锁', async () => {
    useAllFakeTimers()

    const forceReplace = vi.fn()
    const winWithThrowingCaches: { __forceRefresh?: () => void } = {}
    Object.defineProperty(winWithThrowingCaches, 'caches', {
      get() {
        throw new Error('SecurityError')
      },
    })
    const navWithThrowingSw = {}
    Object.defineProperty(navWithThrowingSw, 'serviceWorker', {
      get() {
        throw new Error('SecurityError')
      },
    })
    let fetchCalls = 0
    const fetchMock = vi.fn(() => {
      fetchCalls++
      return fetchCalls === 1 ? new Promise(() => {}) : Promise.resolve({ ok: true })
    })
    const recoverReplace = vi.fn()

    new Function(
      'window',
      'location',
      'navigator',
      'sessionStorage',
      'addEventListener',
      'fetch',
      source
    )(
      winWithThrowingCaches,
      { pathname: '/chat/settings', search: '', hash: '', replace: forceReplace, reload: vi.fn() },
      navWithThrowingSw,
      sessionStorage,
      () => {},
      fetchMock
    )
    expect(() => winWithThrowingCaches.__forceRefresh!()).not.toThrow()
    await vi.advanceTimersByTimeAsync(0)
    expect(forceReplace).toHaveBeenCalledWith('/chat/settings?__reload=1000000')

    const recoverWin: { __recoverStaleBuild?: () => boolean } = {}
    new Function(
      'window',
      'location',
      'navigator',
      'sessionStorage',
      'addEventListener',
      'fetch',
      source
    )(
      recoverWin,
      { pathname: '/chat', search: '', hash: '', replace: recoverReplace, reload: vi.fn() },
      navWithThrowingSw,
      sessionStorage,
      () => {},
      fetchMock
    )
    expect(recoverWin.__recoverStaleBuild!()).toBe(true)
    await vi.advanceTimersByTimeAsync(3000)
    expect(recoverReplace).not.toHaveBeenCalled()

    // Lock must have been released after the SecurityError on probe timeout.
    expect(recoverWin.__recoverStaleBuild!()).toBe(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(recoverReplace).toHaveBeenCalledWith('/chat?__reload=1003000')
  })
})
