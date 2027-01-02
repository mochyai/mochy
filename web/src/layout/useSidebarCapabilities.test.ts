import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { defineComponent, h, ref } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { DeploymentCapabilities } from '@/shared/api/capabilitiesApi'

const fetchCapabilities = vi.hoisted(() => vi.fn<() => Promise<DeploymentCapabilities>>())
vi.mock('@/shared/api/capabilitiesApi', () => ({ fetchCapabilities }))

import { useSidebarCapabilities, type SidebarView } from './useSidebarCapabilities'

const server: DeploymentCapabilities = {
  form: 'single',
  identity: 'oidc',
  machinesEnabled: true,
  sandboxes: ['docker'],
  sandboxTiers: ['standard'],
  sandboxProfiles: ['default', 'heavy'],
  previewMode: 'isolated_proxy',
  isolationAvailable: true,
  strongIsolation: false,
  webSearch: true,
  blobPublicUrl: true,
  blobPublicOrigin: 'https://storage.example.com',
  cloudSpace: true,
  memory: true,
}

const mountSidebar = () => {
  const view = ref<SidebarView>('conversations')
  let shown: ReturnType<typeof useSidebarCapabilities> | undefined
  const Sidebar = defineComponent({
    setup() {
      shown = useSidebarCapabilities(view, (next) => (view.value = next))
      return () => h('div')
    },
  })
  const wrapper = mount(Sidebar, { global: { plugins: [createPinia()] } })
  if (!shown) throw new Error('composable did not run')
  return { wrapper, shown }
}

describe('useSidebarCapabilities', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  for (const event of ['focus', 'online'] as const) {
    it(`loads again on window ${event} after a failed load`, async () => {
      fetchCapabilities.mockRejectedValueOnce(new Error('Network Error'))
      fetchCapabilities.mockResolvedValue(server)
      const { wrapper, shown } = mountSidebar()
      try {
        await flushPromises()
        expect(fetchCapabilities).toHaveBeenCalledTimes(1)
        expect(shown.showCloudSpace.value).toBe(false)
        expect(shown.showContainers.value).toBe(false)

        window.dispatchEvent(new Event(event))
        await flushPromises()
        expect(fetchCapabilities).toHaveBeenCalledTimes(2)
        expect(shown.showCloudSpace.value).toBe(true)
        expect(shown.showContainers.value).toBe(true)
      } finally {
        wrapper.unmount()
      }
    })
  }

  it('does not ask again once loaded', async () => {
    fetchCapabilities.mockResolvedValue(server)
    const { wrapper } = mountSidebar()
    try {
      await flushPromises()
      window.dispatchEvent(new Event('focus'))
      window.dispatchEvent(new Event('online'))
      await flushPromises()
      expect(fetchCapabilities).toHaveBeenCalledTimes(1)
    } finally {
      wrapper.unmount()
    }
  })

  it('stops retrying once unmounted', async () => {
    fetchCapabilities.mockRejectedValue(new Error('Network Error'))
    const { wrapper } = mountSidebar()
    await flushPromises()
    wrapper.unmount()
    window.dispatchEvent(new Event('focus'))
    window.dispatchEvent(new Event('online'))
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(fetchCapabilities).toHaveBeenCalledTimes(1)
  })

  it('loads again on document visibilitychange to visible after a failed load', async () => {
    const ownVisibility = Object.getOwnPropertyDescriptor(document, 'visibilityState')
    const setVisibility = (state: DocumentVisibilityState) =>
      Object.defineProperty(document, 'visibilityState', { configurable: true, value: state })

    fetchCapabilities.mockRejectedValueOnce(new Error('Network Error'))
    fetchCapabilities.mockResolvedValue(server)
    const { wrapper, shown } = mountSidebar()
    try {
      await flushPromises()
      expect(fetchCapabilities).toHaveBeenCalledTimes(1)
      expect(shown.showCloudSpace.value).toBe(false)

      setVisibility('hidden')
      document.dispatchEvent(new Event('visibilitychange'))
      await flushPromises()
      expect(fetchCapabilities).toHaveBeenCalledTimes(1)

      setVisibility('visible')
      document.dispatchEvent(new Event('visibilitychange'))
      await flushPromises()
      expect(fetchCapabilities).toHaveBeenCalledTimes(2)
      expect(shown.showCloudSpace.value).toBe(true)
      expect(shown.showContainers.value).toBe(true)

      document.dispatchEvent(new Event('visibilitychange'))
      await flushPromises()
      expect(fetchCapabilities).toHaveBeenCalledTimes(2)
    } finally {
      wrapper.unmount()
      if (ownVisibility) Object.defineProperty(document, 'visibilityState', ownVisibility)
      else Reflect.deleteProperty(document, 'visibilityState')
    }
  })
})
