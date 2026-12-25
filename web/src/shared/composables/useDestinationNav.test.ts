import { describe, expect, it } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createRouter, createMemoryHistory, type RouteLocationRaw, type Router } from 'vue-router'
import {
  legacySettingsRedirect,
  registerExtensionSettingsSection,
  sectionOfParam,
  useDestinationNav,
} from './useDestinationNav'

// Mount a throwaway component that exposes the composable's API, driven by a real
// router so the route-name / query reads and router.push calls are exercised end
// to end (not mocked away).
function setup() {
  // Where what is open under the overlay lives (useConversationRoute's shownLocation).
  const underneath = ref<RouteLocationRaw>({ name: 'chat' })
  const Noop = { render: () => h('div') }
  const router: Router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/chat', name: 'chat', component: Noop },
      { path: '/chat/files/:path*', name: 'files', component: Noop },
      { path: '/chat/environments/:id?', name: 'environments', component: Noop },
      { path: '/chat/c/:id', name: 'conversation', component: Noop },
      { path: '/chat/draft/:key', name: 'draft', component: Noop },
      {
        path: '/chat/settings/:section?/:sub*',
        name: 'settings',
        component: Noop,
        beforeEnter: (to) => legacySettingsRedirect(to) ?? true,
      },
    ],
  })

  let api!: ReturnType<typeof useDestinationNav>
  const Host = defineComponent({
    setup() {
      api = useDestinationNav(underneath)
      return () => h('div')
    },
  })

  return { underneath, router, Host, getApi: () => api }
}

async function mountAt(s: ReturnType<typeof setup>, path: string) {
  await s.router.push(path)
  await s.router.isReady()
  mount(s.Host, { global: { plugins: [s.router] } })
  await nextTick()
}

describe('useDestinationNav', () => {
  it('resumes each destination independently and honors explicit navigation and back', async () => {
    const s = setup()
    await mountAt(s, '/chat/settings/channels/p-1/models')
    const nav = s.getApi()
    await nav.goToFiles('文档/项目 A')
    await s.router.push('/chat/environments/env-1?pair=once')
    await nav.leaveDestination()
    await nav.toggleSettings()
    expect(s.router.currentRoute.value.path).toBe('/chat/settings/channels/p-1/models')
    await nav.goToFiles()
    expect(nav.filesPath.value).toBe('文档/项目 A')
    await nav.goToEnvironments()
    expect(s.router.currentRoute.value.fullPath).toBe('/chat/environments/env-1')
    await nav.goToFiles('', { openMobile: true })
    await nav.goToFiles('other')
    s.router.back()
    await flushPromises()
    await nav.toggleSettings()
    await nav.goToFiles()
    expect(s.router.currentRoute.value.fullPath).toBe('/chat/files?open=1')
    await nav.goToSettings('display')
    expect(s.router.currentRoute.value.path).toBe('/chat/settings/display')
  })

  it.each([
    ['/chat/files/a/b', 'leaveFilesDetail', '/chat/files'],
    ['/chat/environments/env-1', 'leaveEnvironmentDetail', '/chat/environments'],
    ['/chat/settings/display', 'leaveSettingsSection', '/chat/settings'],
  ] as const)(
    'returns from %s to its own list after switching destinations',
    async (path, leave, root) => {
      const s = setup()
      await mountAt(s, path)
      s.router.options.history.replace(path, { back: '/chat/c/other' })
      s.getApi()[leave]()
      await flushPromises()
      expect(s.router.currentRoute.value.fullPath).toBe(root)
    }
  )

  it('does not remember a cancelled navigation', async () => {
    const s = setup()
    await mountAt(s, '/chat/files/a/b')
    s.router.beforeEach((to) => to.path !== '/chat/files/blocked')
    await s.getApi().goToFiles('blocked')
    await s.getApi().toggleSettings()
    await s.getApi().goToFiles()
    expect(s.router.currentRoute.value.path).toBe('/chat/files/a/b')
  })

  it('derives destination flags from the route name', async () => {
    const s = setup()
    await mountAt(s, '/chat/settings')
    const api = s.getApi()
    expect(api.isSettings.value).toBe(true)
    expect(api.isDestination.value).toBe(true)
    expect(api.settingsSection.value).toBe('')
    expect(api.settingsSub.value).toEqual([])
  })

  it('parses the settings detail section from the :section param', async () => {
    const display = setup()
    await mountAt(display, '/chat/settings/display')
    expect(display.getApi().settingsSection.value).toBe('display')

    for (const section of ['channels', 'models', 'agents']) {
      const s = setup()
      await mountAt(s, `/chat/settings/${section}`)
      expect(s.getApi().settingsSection.value).toBe(section)
    }

    const bogus = setup()
    await mountAt(bogus, '/chat/settings/nonsense')
    expect(bogus.getApi().settingsSection.value).toBe('')
  })

  it('recognizes a registered extension settings section, respects gating, and rejects built-in collisions', async () => {
    expect(sectionOfParam('custom-panel')).toBe('')
    try {
      const s = setup()
      await mountAt(s, '/chat/settings/custom-panel/detail')
      expect(s.getApi().settingsSection.value).toBe('')

      const enabled = ref(false)
      registerExtensionSettingsSection('  custom-panel  ', () => enabled.value)
      expect(sectionOfParam('custom-panel')).toBe('')
      expect(s.getApi().settingsSection.value).toBe('')

      enabled.value = true
      expect(sectionOfParam('custom-panel')).toBe('custom-panel')
      expect(sectionOfParam('other-panel')).toBe('')
      expect(s.getApi().settingsSection.value).toBe('custom-panel')
      expect(s.getApi().settingsSub.value).toEqual(['detail'])

      // Built-in names cannot be shadowed by an extension registration.
      registerExtensionSettingsSection('display')
      expect(sectionOfParam('custom-panel')).toBe('')
      expect(sectionOfParam('display')).toBe('display')
    } finally {
      registerExtensionSettingsSection('')
    }
    expect(sectionOfParam('custom-panel')).toBe('')
  })

  it('chat route is not a destination', async () => {
    const s = setup()
    await mountAt(s, '/chat')
    expect(s.getApi().isDestination.value).toBe(false)
  })

  it('parses the page within a section from the path after it', async () => {
    const s = setup()
    await mountAt(s, '/chat/settings/channels/p-1/models')
    expect(s.getApi().settingsSection.value).toBe('channels')
    expect(s.getApi().settingsSub.value).toEqual(['p-1', 'models'])
  })

  // The old single 模型与 Agent page had tabs; a link to one lands on its own section.
  it('sends an old ?tab link to the section that tab is now, keeping the rest of the query', async () => {
    for (const [tab, section] of [
      ['providers', 'channels'],
      ['agents', 'agents'],
      ['models', 'models'],
      ['nonsense', 'models'],
    ]) {
      const s = setup()
      await mountAt(s, `/chat/settings/models?tab=${tab}&from=x`)
      expect(s.router.currentRoute.value.params.section, tab).toBe(section)
      expect(s.router.currentRoute.value.query).toEqual({ from: 'x' })
    }
  })

  it('leaves other settings addresses alone', () => {
    expect(legacySettingsRedirect({ params: { section: 'models' }, query: {} })).toBeUndefined()
    expect(
      legacySettingsRedirect({ params: { section: 'display' }, query: { tab: 'agents' } })
    ).toBeUndefined()
  })

  it('toggleSettings enters settings from chat, then leaves on a second tap', async () => {
    const s = setup()
    await mountAt(s, '/chat')

    s.getApi().toggleSettings()
    await flushPromises()
    expect(s.router.currentRoute.value.name).toBe('settings')

    // Second tap while already in settings must route back to chat (a push to the
    // same route would otherwise be ignored and the page would feel stuck).
    s.getApi().toggleSettings()
    await flushPromises()
    expect(s.router.currentRoute.value.name).toBe('chat')
  })

  it('goToSettings drills into a detail section', async () => {
    const s = setup()
    await mountAt(s, '/chat/settings')
    s.getApi().goToSettings('display')
    await flushPromises()
    expect(s.router.currentRoute.value.name).toBe('settings')
    expect(s.router.currentRoute.value.params.section).toBe('display')
  })

  it('goToSettings opens a page below a section, from the chat', async () => {
    const s = setup()
    await mountAt(s, '/chat')
    s.getApi().goToSettings('agents', 'a1')
    await flushPromises()
    expect(s.router.currentRoute.value.path).toBe('/chat/settings/agents/a1')
    expect(s.router.currentRoute.value.params.sub).toEqual(['a1'])
  })

  // leaveDestination returns to what is open underneath the overlay (it was pushed on
  // top of a live chat), not always the list.
  it.each([
    ['a conversation', { name: 'conversation', params: { id: 'conv-7' } }, '/chat/c/conv-7'],
    ['a draft', { name: 'draft', params: { key: 'draft-1' } }, '/chat/draft/draft-1'],
    ['nothing (the list)', { name: 'chat' }, '/chat'],
  ])('leaveDestination returns to where what is open underneath lives: %s', async (_, at, path) => {
    const s = setup()
    s.underneath.value = at
    await mountAt(s, '/chat/settings')

    s.getApi().leaveDestination()
    await flushPromises()
    expect(s.router.currentRoute.value.fullPath).toBe(path)
  })
})
