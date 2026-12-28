import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'

// Requirements under test:
// - the replay frame routes exactly like the main app: same names, params and
//   redirects (including /chat/models → the section its ?tab is now)
// - the frame's router carries none of the main router's auth/admin guards

const fetchUserInfo = vi.fn()
vi.mock('@/features/auth/api/authApi', () => ({
  getUserInfo: () => fetchUserInfo(),
  logout: vi.fn(),
}))
vi.mock('@/layout/ChatLayout.vue', () => ({ default: { render: () => null } }))
// The settings panes load as late as a test lets them: `settingsPanes.release()`.
const settingsPanes = vi.hoisted(() => {
  let release = () => {}
  const loaded = new Promise<void>((resolve) => (release = resolve))
  return { loaded, release: () => release() }
})
vi.mock('@/components/chat/SettingsView.vue', async () => {
  await settingsPanes.loaded
  return { default: { render: () => null } }
})
vi.mock('@/components/chat/SettingsList.vue', async () => {
  await settingsPanes.loaded
  return { default: { render: () => null } }
})
vi.mock('@/layout/NotFoundLayout.vue', () => ({ default: { render: () => null } }))
vi.mock('@/layout/LoginLayout.vue', () => ({ default: { render: () => null } }))
vi.mock('@/layout/ForbiddenLayout.vue', () => ({ default: { render: () => null } }))

import { chatRoutes, isChatRoute } from '@/router/chatRoutes'

// The frame's router, built as src/dev/motion-lab/frame.ts builds it.
const frameRouter = () => createRouter({ history: createMemoryHistory(), routes: chatRoutes })

const PATHS = [
  '/chat',
  '/chat/c/tree_1',
  '/chat/draft/5f0c3b8e-2d1a-4c6b-9e7f-0a1b2c3d4e5f',
  '/chat/environments',
  '/chat/environments/env-1',
  '/chat/files',
  '/chat/files/Documents/reports',
  '/chat/settings',
  '/chat/settings/display',
  '/chat/settings/channels/p-1/models',
  '/chat/settings/devices?pair=tok-1',
  '/chat/models',
  '/chat/models?tab=agents',
]

describe('chat routes shared by the app and the replay frame', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    fetchUserInfo.mockReset()
    localStorage.clear()
  })

  it('resolve every chat path the same way in both routers', async () => {
    const main = (await import('@/router')).default
    const frame = frameRouter()
    for (const path of PATHS) {
      const expected = main.resolve(path)
      const actual = frame.resolve(path)
      expect({ name: actual.name, params: actual.params, fullPath: actual.fullPath }, path).toEqual(
        { name: expected.name, params: expected.params, fullPath: expected.fullPath }
      )
    }
  })

  // Must run before any other test lands on settings: the loaded route is cached.
  it('land on settings only once its panes have loaded, so they render with the layout', async () => {
    const frame = frameRouter()
    let landed = false
    const pushed = frame.push('/chat/settings/display').then(() => (landed = true))
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(landed).toBe(false)
    expect(frame.currentRoute.value.name).not.toBe('settings')

    settingsPanes.release()
    await pushed
    expect(frame.currentRoute.value.name).toBe('settings')
  })

  it('redirect /chat/models to the section its tab is now, keeping the rest of the query', async () => {
    const frame = frameRouter()
    await frame.push('/chat/models?tab=agents&x=1')
    expect(frame.currentRoute.value.name).toBe('settings')
    expect(frame.currentRoute.value.params.section).toBe('agents')
    expect(frame.currentRoute.value.fullPath).toBe('/chat/settings/agents?x=1')
    await frame.push('/chat/models')
    expect(frame.currentRoute.value.fullPath).toBe('/chat/settings/models')
  })

  it('redirect an old settings tab link to its own section', async () => {
    const frame = frameRouter()
    await frame.push('/chat/settings/models?tab=providers')
    expect(frame.currentRoute.value.fullPath).toBe('/chat/settings/channels')
  })

  it('redirect /chat/settings/devices to /chat/environments preserving ?pair=', async () => {
    const frame = frameRouter()
    await frame.push('/chat/settings/devices?pair=abc-123')
    expect(frame.currentRoute.value.name).toBe('environments')
    expect(frame.currentRoute.value.query.pair).toBe('abc-123')
  })

  it('navigate in the frame without any auth or admin guard', async () => {
    fetchUserInfo.mockReturnValue(new Promise(() => {}))
    const frame = frameRouter()
    await frame.push('/chat/c/tree_1')
    expect(frame.currentRoute.value.name).toBe('conversation')
    await frame.push('/chat/draft/key-1')
    expect(frame.currentRoute.value).toMatchObject({ name: 'draft', params: { key: 'key-1' } })
    expect(fetchUserInfo).not.toHaveBeenCalled()
  })

  it('isChatRoute names exactly where chat navigations land', async () => {
    const frame = frameRouter()
    for (const path of PATHS) {
      // Judged on the landed route, as router.afterEach sees it (redirects followed).
      await frame.push(path)
      expect(isChatRoute(frame.currentRoute.value), path).toBe(true)
    }
    const main = (await import('@/router')).default
    expect(isChatRoute(main.resolve('/login'))).toBe(false)
    expect(isChatRoute(main.resolve('/chat/forbidden'))).toBe(false)
  })
})
