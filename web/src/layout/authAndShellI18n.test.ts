import { flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import SettingsList from '@/components/chat/SettingsList.vue'
import SettingsPanel from '@/components/chat/SettingsPanel.vue'
import SidebarNavBar from '@/components/chat/SidebarNavBar.vue'
import ForbiddenLayout from '@/layout/ForbiddenLayout.vue'
import LoginLayout from '@/layout/LoginLayout.vue'
import NotFoundLayout from '@/layout/NotFoundLayout.vue'
import { ApiClientError } from '@/shared/api/errors'
import { initLocale, locale, localePreference, setLocalePreference } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'

const loginWithPasswordMock = vi.fn()

vi.mock('@/features/auth', () => ({
  useAuth: () => ({
    loginWithPassword: loginWithPasswordMock,
  }),
}))

vi.mock('@/features/auth/composables/useAuth', () => ({
  useAuth: () => ({
    isAuthEnabled: { value: false },
    isAdmin: { value: true },
    isLoading: { value: false },
    login: vi.fn(),
    logout: vi.fn(),
  }),
}))

vi.mock('@/features/auth/composables/useUserProfile', () => ({
  useUserProfile: () => ({
    user: { value: null },
    userDisplayName: { value: 'Local' },
    userInitials: { value: 'L' },
    avatarUrl: { value: '' },
    bumpAvatarVersion: vi.fn(),
  }),
}))

vi.mock('@/shared/api/systemApi', () => ({
  fetchBackendVersion: async () => 'abc1234',
}))
vi.stubGlobal('__COMMIT_HASH__', 'test')

const makeTestRouter = async (initialPath = '/login') => {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/login', component: LoginLayout },
      { path: '/chat', component: { template: '<div />' } },
      { path: '/forbidden', component: ForbiddenLayout },
      { path: '/404', component: NotFoundLayout },
    ],
  })
  await router.push(initialPath)
  await router.isReady()
  return router
}

describe('Batch 1 outer shell, auth pages, and settings language switcher i18n', () => {
  it('renders LoginLayout in English under en-US browser locale and switches live via the corner 中文 / EN toggle including active error alerts', async () => {
    Object.defineProperty(navigator, 'languages', {
      configurable: true,
      value: ['en-US'],
    })
    initLocale()
    expect(locale.value).toBe('en')

    loginWithPasswordMock.mockRejectedValueOnce(
      new ApiClientError({ kind: 'unauthorized', status: 401, message: 'Unauthorized' })
    )

    const router = await makeTestRouter('/login')
    const wrapper = mount(LoginLayout, {
      global: { plugins: [router] },
    })

    expect(wrapper.get('#mochy-login-title').text()).toBe('Sign in to Mochy')
    expect(wrapper.get('input#mochy-login-password').attributes('placeholder')).toBe(
      'Access password'
    )
    expect(wrapper.get('button[type="submit"]').text()).toBe('Sign in')

    // Trigger a 401 failure in English
    await wrapper.get('input#mochy-login-password').setValue('wrong-secret')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('#mochy-login-error').text()).toContain(
      'Incorrect password. Please try again.'
    )

    // Click the corner 中文 button: heading, button, and live error alert all switch immediately
    const switchGroup = wrapper.get('[data-testid="login-language-switch"]')
    const zhBtn = switchGroup.findAll('button').find((b) => b.text() === '中文')!
    const enBtn = switchGroup.findAll('button').find((b) => b.text() === 'EN')!
    expect(enBtn.attributes('aria-pressed')).toBe('true')
    expect(zhBtn.attributes('aria-pressed')).toBe('false')

    await zhBtn.trigger('click')
    await nextTick()

    expect(locale.value).toBe('zh-CN')
    expect(document.documentElement.lang).toBe('zh-CN')
    expect(wrapper.get('#mochy-login-title').text()).toBe('登录 Mochy')
    expect(wrapper.get('#mochy-login-error').text()).toContain('密码不正确，请重试')
    wrapper.unmount()
  })

  it('localizes ForbiddenLayout and NotFoundLayout across zh-CN and en', async () => {
    setLocalePreference('en')
    const router = await makeTestRouter('/forbidden?reason=undetermined')
    const forbidden = mount(ForbiddenLayout, {
      global: { plugins: [router], stubs: { RouterLink: RouterLinkStub } },
    })
    expect(forbidden.text()).toContain('Unable to verify identity')
    expect(forbidden.text()).toContain('Back to Chat')

    await router.push('/forbidden')
    await nextTick()
    expect(forbidden.text()).toContain('Administrator access required')

    const notFound = mount(NotFoundLayout, {
      global: { plugins: [router], stubs: { RouterLink: RouterLinkStub } },
    })
    expect(notFound.text()).toContain('Page not found')
    expect(notFound.text()).toContain('Back to Home')

    setLocalePreference('zh-CN')
    await nextTick()
    expect(forbidden.text()).toContain('需要管理员权限')
    expect(forbidden.text()).toContain('返回聊天')
    expect(notFound.text()).toContain('页面不存在')
    expect(notFound.text()).toContain('返回首页')

    forbidden.unmount()
    notFound.unmount()
  })

  it('switches SidebarNavBar, SettingsList, and SettingsPanel live via the Appearance Language PillToggle', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const prefs = usePreferenceStore(pinia)
    prefs.initTheme()

    const nav = mount(SidebarNavBar, {
      props: { activeView: 'conversations', orientation: 'horizontal' },
      global: { plugins: [pinia] },
    })
    const list = mount(SettingsList, {
      props: { activeSection: 'display', embedded: true },
      global: { plugins: [pinia] },
    })
    const panel = mount(SettingsPanel, {
      props: { section: 'display' },
      global: {
        plugins: [pinia],
        stubs: {
          SettingsPages: true,
          UsageStatsView: true,
          DevicesView: true,
          WebSearchSettings: true,
        },
      },
    })

    expect(nav.text()).toContain('消息')
    expect(list.text()).toContain('显示')
    expect(panel.text()).toContain('外观')

    const langRadioGroup = panel.get('[role="radiogroup"][aria-label="语言"]')
    const enRadio = langRadioGroup.findAll('[role="radio"]').find((b) => b.text() === 'English')!
    await enRadio.trigger('click')
    await nextTick()

    expect(localePreference.value).toBe('en')
    expect(locale.value).toBe('en')
    expect(document.documentElement.lang).toBe('en')
    expect(nav.text()).toContain('Chats')
    expect(nav.text()).toContain('Files')
    expect(nav.text()).toContain('Environments')
    expect(nav.text()).toContain('Settings')
    expect(list.text()).toContain('Features')
    expect(list.text()).toContain('Display')
    expect(list.text()).toContain('Channels')
    expect(panel.text()).toContain('Appearance')
    expect(panel.text()).toContain('Theme')
    expect(panel.text()).toContain('Language')
    expect(panel.text()).toContain('Accent color')

    // Switch back to System (under default zh-CN test navigator.languages)
    const updatedGroup = panel.get('[role="radiogroup"][aria-label="Language"]')
    const sysRadio = updatedGroup.findAll('[role="radio"]').find((b) => b.text() === 'System')!
    await sysRadio.trigger('click')
    await nextTick()

    expect(localePreference.value).toBe('system')
    expect(locale.value).toBe('zh-CN')
    expect(panel.text()).toContain('外观')

    nav.unmount()
    list.unmount()
    panel.unmount()
  })
})
