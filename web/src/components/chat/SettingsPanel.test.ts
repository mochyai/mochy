import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import SettingsPanel from './SettingsPanel.vue'
import { locale, localePreference, setLocalePreference } from '@/shared/i18n'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { hostUi } from '@/shared/services/hostUi'
import { useModelCatalogStore } from '@/features/provider'
import { model, settingsRouter } from '@/components/settings/agents/agentPages.testkit'

vi.mock('@/features/provider/api/providerApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/provider/api/providerApi')>()),
  getRoutingPolicy: async () => ({
    stickyTtlSec: 300,
    slowTtftSec: 20,
    slowTtftAuto: false,
    firstFrameTimeoutSec: 120,
  }),
  fetchOfficialChannels: async () => [],
}))
vi.mock('@/features/machines/api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/machines/api/machineApi')>()),
  fetchMachines: async () => [],
}))

it('refreshes grouped display toggles on entry and re-entry without runtime errors', async () => {
  const errorHandler = vi.fn()
  const router = await settingsRouter('/chat/settings/display')
  const wrapper = mount(SettingsPanel, {
    props: { section: 'display' },
    global: { plugins: [createPinia(), router], config: { errorHandler } },
  })
  try {
    await flushPromises()
    // Theme, language and the two-mode choices stay segmented; yes/no items are switches.
    expect(wrapper.findAll('.settings-toggle')).toHaveLength(11)
    expect(wrapper.findAll('[role="switch"]')).toHaveLength(5)
    expect(errorHandler).not.toHaveBeenCalled()
    await wrapper.setProps({ section: 'features' })
    await flushPromises()
    await wrapper.setProps({ section: 'display' })
    await flushPromises()
    expect(errorHandler).not.toHaveBeenCalled()
    const style = wrapper.get('[role="radiogroup"][aria-label="浅色风格"]')
    const choices = style.findAll('[role="radio"]')
    expect(choices.map((choice) => choice.text())).toEqual(['清透', '经典'])
    expect(choices[0]?.attributes('aria-checked')).toBe('true')
    await choices[1]?.trigger('click')
    expect(choices[1]?.attributes('aria-checked')).toBe('true')
    await choices[0]?.trigger('click')
    expect(choices[0]?.attributes('aria-checked')).toBe('true')
    const theme = wrapper.get('[role="radiogroup"][aria-label="主题"]')
    const options = theme.findAll('[role="radio"]')
    await options[1]?.trigger('click')
    expect(options[1]?.attributes('aria-checked')).toBe('true')
    // One tab stop: the chosen option.
    expect(options.map((o) => o.attributes('tabindex'))).toEqual(['-1', '0', '-1'])
    await options[1]?.trigger('keydown', { key: 'ArrowRight' })
    expect(options[2]?.attributes('aria-checked')).toBe('true')
    const preview = wrapper.get('[role="radiogroup"][aria-label="文件预览样式"]')
    const inspector = preview.findAll('[role="radio"]')
    expect(inspector.map((choice) => choice.text())).toEqual(['单板内嵌', '同底渐隐'])
    expect(inspector[0]?.attributes('aria-checked')).toBe('true')
    await inspector[1]?.trigger('click')
    expect(inspector[1]?.attributes('aria-checked')).toBe('true')
    await inspector[0]?.trigger('click')
    expect(inspector[0]?.attributes('aria-checked')).toBe('true')
  } finally {
    wrapper.unmount()
    document.documentElement.classList.remove('dark')
  }
})

it('shows yes/no preferences as switches that read and flip the stored value', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const store = usePreferenceStore()
  store.setHideTimestamp(true)
  store.setShowShadow(true)
  const wrapper = mount(SettingsPanel, {
    props: { section: 'display' },
    global: { plugins: [pinia] },
  })
  try {
    await flushPromises()
    // "消息时间" is phrased positively, so a hidden timestamp reads as off.
    const timestamp = wrapper.get('[role="switch"][aria-label="消息时间"]')
    expect(timestamp.attributes('aria-checked')).toBe('false')
    await timestamp.trigger('click')
    expect(store.hideTimestamp).toBe(false)
    expect(timestamp.attributes('aria-checked')).toBe('true')

    const shadow = wrapper.get('[role="switch"][aria-label="界面阴影"]')
    expect(shadow.attributes('aria-checked')).toBe('true')
    await shadow.trigger('click')
    expect(store.showShadow).toBe(false)
    expect(shadow.attributes('aria-checked')).toBe('false')

    const peek = wrapper.get('[role="switch"][aria-label="右侧悬停会话"]')
    expect(peek.attributes('aria-checked')).toBe('true')
    await peek.trigger('click')
    expect(store.conversationPeek).toBe(false)
    expect(peek.attributes('aria-checked')).toBe('false')
  } finally {
    wrapper.unmount()
    store.setHideTimestamp(false)
    store.setShowShadow(true)
    store.setConversationPeek(true)
  }
})

it('keeps two named modes as a segmented choice', async () => {
  const wrapper = mount(SettingsPanel, {
    props: { section: 'display' },
    global: { plugins: [createPinia()] },
  })
  try {
    await flushPromises()
    const list = wrapper.get('[aria-label="会话列表"]')
    expect(list.findAll('button').map((b) => b.text())).toEqual(['标准', '紧凑'])
    expect(wrapper.find('[role="switch"][aria-label="会话列表"]').exists()).toBe(false)
  } finally {
    wrapper.unmount()
  }
})

it('switches UI language live from the display appearance section', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const store = usePreferenceStore()
  store.initTheme()
  const wrapper = mount(SettingsPanel, {
    props: { section: 'display' },
    global: { plugins: [pinia] },
  })
  try {
    await flushPromises()
    const langGroup = wrapper.get('[role="radiogroup"][aria-label="语言"]')
    const options = langGroup.findAll('[role="radio"]')
    expect(options.map((o) => o.text())).toEqual(['跟随系统', '简体中文', 'English'])
    expect(options[0]?.attributes('aria-checked')).toBe('true')

    await options[2]?.trigger('click')
    await flushPromises()
    expect(localePreference.value).toBe('en')
    expect(locale.value).toBe('en')
    expect(document.documentElement.lang).toBe('en')
    const enGroup = wrapper.get('[role="radiogroup"][aria-label="Language"]')
    expect(enGroup.findAll('[role="radio"]').map((o) => o.text())).toEqual([
      'System',
      '简体中文',
      'English',
    ])
    expect(wrapper.find('[role="radiogroup"][aria-label="Theme"]').exists()).toBe(true)

    await enGroup.findAll('[role="radio"]')[0]?.trigger('click')
    await flushPromises()
    expect(localePreference.value).toBe('system')
    expect(locale.value).toBe('zh-CN')
    expect(document.documentElement.lang).toBe('zh-CN')
  } finally {
    wrapper.unmount()
    setLocalePreference('system')
  }
})

it('does not offer a title-bar message fade toggle', async () => {
  const pinia = createPinia()
  const wrapper = mount(SettingsPanel, {
    props: { section: 'display' },
    global: { plugins: [pinia] },
  })
  try {
    await flushPromises()
    expect(wrapper.find('[aria-label="标题栏下的消息"]').exists()).toBe(false)
  } finally {
    wrapper.unmount()
  }
})

it('does not offer a stall indicator switch', async () => {
  const pinia = createPinia()
  const wrapper = mount(SettingsPanel, {
    props: { section: 'display' },
    global: { plugins: [pinia] },
  })
  try {
    await flushPromises()
    const row = wrapper
      .findAll('[role="switch"]')
      .find((el) => el.attributes('aria-label') === '停顿提示')
    expect(row).toBeUndefined()
  } finally {
    wrapper.unmount()
  }
})

it('drills into routing subpage and offers channel switching as a named auto/manual choice', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const store = usePreferenceStore()
  const save = vi.spyOn(store, 'setManualChannelSwitch').mockResolvedValue()
  const router = await settingsRouter('/chat/settings/features')
  const wrapper = mount(SettingsPanel, {
    props: { section: 'features' },
    global: { plugins: [pinia, router] },
  })
  try {
    await flushPromises()
    const entry = wrapper.get('[data-testid="features-routing-entry"]')
    expect(entry.text()).toContain('自动切换')
    await entry.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/chat/settings/features/routing')
    await wrapper.setProps({ sub: ['routing'] })
    await flushPromises()

    expect(wrapper.find('[role="switch"][aria-label="渠道切换"]').exists()).toBe(false)
    const choice = wrapper.get('[role="radiogroup"][aria-label="渠道切换"]')
    const options = choice.findAll('[role="radio"]')
    expect(options.map((o) => o.text())).toEqual(['自动', '手动'])
    // Off (the default) switches channels by itself.
    expect(options.map((o) => o.attributes('aria-checked'))).toEqual(['true', 'false'])

    await options[1]?.trigger('click')
    expect(save).toHaveBeenLastCalledWith(true)
    store.manualChannelSwitch = true
    await flushPromises()
    expect(options.map((o) => o.attributes('aria-checked'))).toEqual(['false', 'true'])

    await options[0]?.trigger('click')
    expect(save).toHaveBeenLastCalledWith(false)
  } finally {
    wrapper.unmount()
  }
})

it('reports a failed channel switching save', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const store = usePreferenceStore()
  vi.spyOn(store, 'setManualChannelSwitch').mockRejectedValue(new Error('offline'))
  const router = await settingsRouter('/chat/settings/features/routing')
  const wrapper = mount(SettingsPanel, {
    props: { section: 'features', sub: ['routing'] },
    global: { plugins: [pinia, router] },
  })
  try {
    await flushPromises()
    await wrapper
      .get('[role="radiogroup"][aria-label="渠道切换"] [role="radio"]:last-child')
      .trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toBe('设置保存失败，请重试')
  } finally {
    wrapper.unmount()
  }
})

it('puts the memory model under the memory switch and reports a failed save, keeping its value', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const store = usePreferenceStore()
  store.memoryEnabled = true
  store.memoryModel = 'grok-5'
  useModelCatalogStore().models = [
    model('grok-5', 'Grok 5'),
    model('claude-opus-5-5', 'Claude Opus 5.5'),
  ]
  const save = vi.spyOn(store, 'setMemoryModel').mockRejectedValue(new Error('offline'))
  const router = await settingsRouter('/chat/settings/features')
  const wrapper = mount(SettingsPanel, {
    props: { section: 'features' },
    global: { plugins: [pinia, router] },
    attachTo: document.body,
  })
  try {
    await flushPromises()
    const text = wrapper.text()
    expect(text.indexOf('Agent 记忆')).toBeLessThan(text.indexOf('记忆模型'))
    expect(text.indexOf('记忆模型')).toBeLessThan(text.indexOf('渠道切换'))
    const value = wrapper.get(
      'button[aria-haspopup="dialog"][aria-labelledby~="memory-model-label"]'
    )
    expect(value.text()).toBe('Grok 5')

    await value.trigger('click')
    const pick = [...document.querySelectorAll<HTMLElement>('[role="option"]')].find((o) =>
      o.textContent?.includes('Claude Opus 5.5')
    )
    pick!.click()
    await flushPromises()
    expect(save).toHaveBeenCalledWith('claude-opus-5-5')
    expect(wrapper.get('[role="alert"]').text()).toBe('设置保存失败，请重试')
    expect(value.text()).toBe('Grok 5')
  } finally {
    wrapper.unmount()
    document.body.innerHTML = ''
  }
})

it('offers the external links choice where this page opens links itself', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const store = usePreferenceStore()
  const router = await settingsRouter('/chat/settings/features')
  const wrapper = mount(SettingsPanel, {
    props: { section: 'features' },
    global: { plugins: [pinia, router] },
  })
  try {
    await flushPromises()
    const choice = wrapper.get('[role="radiogroup"][aria-label="外部链接"]')
    expect(choice.attributes('aria-disabled')).toBeUndefined()
    expect(choice.attributes('data-veiled')).toBeUndefined()
    expect(wrapper.text()).toContain('在新标签页打开还是替换当前页面')

    await choice.findAll('[role="radio"]')[1]?.trigger('click')
    expect(store.openLinksInNewTab).toBe(false)
  } finally {
    wrapper.unmount()
    store.setOpenLinksInNewTab(true)
  }
})

it('keeps the external links choice in place, veiled, where the host opens links itself', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  const store = usePreferenceStore()
  const router = await settingsRouter('/chat/settings/features')
  const wrapper = mount(SettingsPanel, {
    props: { section: 'features' },
    global: { plugins: [pinia, router] },
  })
  const rows = () => wrapper.findAll('[role="radiogroup"]').map((g) => g.attributes('aria-label'))
  try {
    await flushPromises()
    const before = rows()
    // The host's answer arrives after the page is drawn.
    hostUi.available = true
    await flushPromises()
    expect(rows()).toEqual(before)

    const choice = wrapper.get('[role="radiogroup"][aria-label="外部链接"]')
    expect(choice.attributes('aria-disabled')).toBe('true')
    expect(choice.attributes('data-veiled')).toBe('true')
    expect(wrapper.text()).toContain('其他网站的链接都用电脑的默认浏览器打开')
    expect(wrapper.text()).not.toContain('在新标签页打开还是替换当前页面')

    const options = choice.findAll('[role="radio"]')
    expect(options.every((o) => o.attributes('disabled') !== undefined)).toBe(true)
    await options[1]?.trigger('click')
    expect(store.openLinksInNewTab).toBe(true)
  } finally {
    wrapper.unmount()
    hostUi.available = false
  }
})
