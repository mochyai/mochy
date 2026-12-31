import { afterEach, describe, expect, it, vi } from 'vitest'
import { shallowMount } from '@vue/test-utils'
import { setLocalePreference } from '@/shared/i18n'
import { useContainerTerminalStore } from '@/features/container-terminal'
import ContainerTerminalPane from './ContainerTerminalPane.vue'

// Do not resolve the lazy xterm bundle while testing only pane navigation.
vi.mock('./ContainerTerminalView.vue', () => ({
  default: { name: 'ContainerTerminalView', template: '<div />' },
}))

const mountPane = () =>
  shallowMount(ContainerTerminalPane, {
    global: { stubs: { ContainerTerminalView: true } },
  })

const addTab = (containerId: string, status: 'ready' | 'connecting' = 'ready') => {
  const store = useContainerTerminalStore()
  store.tabs.push({
    containerId,
    label: containerId.slice(0, 8),
    status,
    error: '',
    exitCode: null,
    generation: 0,
  })
  store.activeContainerId = containerId
  return store
}

describe('ContainerTerminalPane', () => {
  afterEach(() => {
    setLocalePreference('zh-CN')
  })

  it('shows a single terminal in one header row without a redundant tab strip', () => {
    addTab('alpha123456')
    const wrapper = mountPane()

    expect(wrapper.find('[aria-label="已打开的终端会话"]').exists()).toBe(false)
    expect(wrapper.get('header').text()).toContain('alpha123')
    expect(wrapper.get('header').text()).toContain('已连接')
    expect(wrapper.text().match(/alpha123/g)).toHaveLength(1)
  })

  it('shows lightweight navigation only when multiple terminal sessions are open', async () => {
    const store = addTab('alpha123456')
    addTab('bravo123456')
    const wrapper = mountPane()
    const sessions = wrapper.get('[aria-label="已打开的终端会话"]')

    expect(wrapper.get('h2').text()).toBe('终端')
    expect(sessions.text()).toContain('alpha123')
    expect(sessions.text()).toContain('bravo123')
    expect(sessions.classes()).not.toContain('bg-terminal')

    const firstTab = sessions.findAll('button').find((button) => button.text() === 'alpha123')
    await firstTab?.trigger('click')
    expect(store.activeContainerId).toBe('alpha123456')
  })

  it('closes other tabs itself; closing the last asks the layout to close the panel', async () => {
    const store = addTab('alpha123456')
    addTab('bravo123456')
    const wrapper = mountPane()

    await wrapper.get('button[aria-label="关闭终端"]').trigger('click')
    expect(store.tabs).toHaveLength(1)
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.find('[aria-label="已打开的终端会话"]').exists()).toBe(false)

    // The last shell stays on screen while the panel slides out; the layout closes it.
    await wrapper.get('button[aria-label="关闭终端"]').trigger('click')
    expect(store.tabs).toHaveLength(1)
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('is inert and hidden from assistive tech while it closes', async () => {
    addTab('alpha123456')
    const wrapper = shallowMount(ContainerTerminalPane, {
      props: { closing: true },
      global: { stubs: { ContainerTerminalView: true } },
    })
    const pane = wrapper.get('[aria-label="容器终端"]')
    expect(pane.classes()).toContain('is-closing')
    expect(pane.attributes('aria-hidden')).toBe('true')
    expect(pane.attributes('inert')).toBeDefined()
  })

  it('renders English titles, status labels, and accessible labels when switched to English', () => {
    setLocalePreference('en')
    addTab('alpha123456')
    addTab('bravo123456')
    const wrapper = mountPane()

    expect(wrapper.find('[aria-label="Container terminal"]').exists()).toBe(true)
    expect(wrapper.get('h2').text()).toBe('Terminal')
    expect(wrapper.get('header').text()).toContain('Connected')
    expect(wrapper.find('[aria-label="Open terminal sessions"]').exists()).toBe(true)
    expect(wrapper.find('button[aria-label="Close terminal"]').exists()).toBe(true)
  })
})
