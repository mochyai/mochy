import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { DeploymentCapabilities } from '@/shared/api/capabilitiesApi'

const fetchCapabilities = vi.hoisted(() => vi.fn<() => Promise<DeploymentCapabilities>>())
vi.mock('@/shared/api/capabilitiesApi', () => ({ fetchCapabilities }))

import { useCapabilitiesStore } from './capabilitiesStore'
import { getRuntimeApiOrigin, isAuthEnabled, setBaseUrl } from '@/shared/api/base'

const cloud: DeploymentCapabilities = {
  form: 'cloud',
  identity: 'oidc',
  sandboxes: ['docker'],
  sandboxTiers: ['standard'],
  sandboxProfiles: ['default', 'heavy'],
  previewMode: 'isolated_proxy',
  isolationAvailable: true,
  strongIsolation: true,
  webSearch: true,
  blobPublicUrl: true,
  blobPublicOrigin: 'https://storage.example.com',
  cloudSpace: true,
  machinesEnabled: true,
  memory: true,
}
const desktop: DeploymentCapabilities = {
  form: 'desktop',
  identity: 'local',
  sandboxes: [],
  sandboxTiers: [],
  sandboxProfiles: [],
  previewMode: 'disabled',
  isolationAvailable: false,
  strongIsolation: false,
  webSearch: false,
  blobPublicUrl: false,
  blobPublicOrigin: '',
  cloudSpace: false,
  machinesEnabled: true,
  memory: false,
}

// A reload: a fresh page with whatever this browser kept.
const reload = () => {
  setActivePinia(createPinia())
  return useCapabilitiesStore()
}

describe('useCapabilitiesStore', () => {
  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
    fetchCapabilities.mockReset()
  })

  it('starts hidden on a first visit so desktop never flashes unavailable destinations', () => {
    const store = useCapabilitiesStore()
    expect(store.identity).toBe('')
    expect(isAuthEnabled).toBe(true)
    expect(store.cloudSpace).toBe(false)
    expect(store.sandboxes).toEqual([])
    expect(store.machinesEnabled).toBe(false)
    expect(store.sandboxTiers).toEqual([])
    expect(store.sandboxProfiles).toEqual([])
    expect(store.previewMode).toBe('disabled')
    expect(store.isolationAvailable).toBe(false)
    expect(store.strongIsolation).toBe(false)
    expect(store.blobPublicUrl).toBeNull()
    expect(store.blobPublicOrigin).toBe('')
    expect(store.memory).toBe(false)
    expect(store.loaded).toBe(false)
  })

  it('populates capabilities from GET /capabilities and deduplicates subsequent loads', async () => {
    fetchCapabilities.mockResolvedValue({ ...cloud, extensions: ['extra'] })

    const store = useCapabilitiesStore()
    await Promise.all([store.load(), store.load()])
    expect(fetchCapabilities).toHaveBeenCalledTimes(1)
    expect(store.identity).toBe('oidc')
    expect(isAuthEnabled).toBe(true)
    expect(store.cloudSpace).toBe(true)
    expect(store.sandboxes).toEqual(['docker'])
    expect(store.machinesEnabled).toBe(true)
    expect(store.sandboxTiers).toEqual(['standard'])
    expect(store.sandboxProfiles).toEqual(['default', 'heavy'])
    expect(store.previewMode).toBe('isolated_proxy')
    expect(store.isolationAvailable).toBe(true)
    expect(store.strongIsolation).toBe(true)
    expect(store.blobPublicUrl).toBe(true)
    expect(store.blobPublicOrigin).toBe('https://storage.example.com')
    expect(store.memory).toBe(true)
    expect(store.extensions).toEqual(['extra'])
    expect(store.loaded).toBe(true)

    await store.load()
    expect(fetchCapabilities).toHaveBeenCalledTimes(1)

    fetchCapabilities.mockResolvedValue({ ...desktop })
    await store.load(true)
    expect(fetchCapabilities).toHaveBeenCalledTimes(2)
    expect(store.extensions).toEqual([])
    expect(store.identity).toBe('local')
    expect(isAuthEnabled).toBe(false)
    expect(store.cloudSpace).toBe(false)
    expect(store.sandboxes).toEqual([])
    expect(store.machinesEnabled).toBe(true)
    expect(store.sandboxTiers).toEqual([])
    expect(store.sandboxProfiles).toEqual([])
    expect(store.previewMode).toBe('disabled')
    expect(store.isolationAvailable).toBe(false)
    expect(store.strongIsolation).toBe(false)
    expect(store.blobPublicUrl).toBe(false)
    expect(store.blobPublicOrigin).toBe('')
    expect(store.memory).toBe(false)
  })

  it('handles fetch errors without throwing and retries on a subsequent load', async () => {
    fetchCapabilities.mockRejectedValueOnce(new Error('network down'))

    const store = useCapabilitiesStore()
    await expect(store.load()).resolves.toBeUndefined()
    expect(store.cloudSpace).toBe(false)
    expect(store.sandboxes).toEqual([])
    expect(store.loaded).toBe(false)

    fetchCapabilities.mockResolvedValueOnce({ ...cloud })
    await store.load()
    expect(fetchCapabilities).toHaveBeenCalledTimes(2)
    expect(store.cloudSpace).toBe(true)
    expect(store.sandboxes).toEqual(['docker'])
    expect(store.isolationAvailable).toBe(true)
    expect(store.loaded).toBe(true)
  })

  it("starts from what this origin answered last, until this page's own answer arrives", async () => {
    fetchCapabilities.mockResolvedValue({ ...cloud, extensions: ['extra'] })
    await useCapabilitiesStore().load()

    let answer: (caps: DeploymentCapabilities) => void = () => {}
    fetchCapabilities.mockImplementation(() => new Promise((resolve) => (answer = resolve)))
    const store = reload()
    expect(store.cloudSpace).toBe(true)
    expect(store.sandboxes).toEqual(['docker'])
    expect(store.extensions).toEqual(['extra'])
    expect(store.loaded).toBe(false)

    const loading = store.load()
    answer(desktop)
    await loading
    expect(store.cloudSpace).toBe(false)
    expect(store.sandboxes).toEqual([])
    expect(store.extensions).toEqual([])

    // The newer answer is the one a reload starts from.
    const next = reload()
    expect(next.identity).toBe('local')
    expect(isAuthEnabled).toBe(false)
    expect(next.cloudSpace).toBe(false)
    expect(next.sandboxes).toEqual([])
    expect(next.extensions).toEqual([])
  })

  it('keeps the last known answer shown when this load fails', async () => {
    fetchCapabilities.mockResolvedValue(cloud)
    await useCapabilitiesStore().load()

    fetchCapabilities.mockRejectedValue(new Error('network down'))
    const store = reload()
    await store.load()
    expect(store.cloudSpace).toBe(true)
    expect(store.sandboxes).toEqual(['docker'])
    expect(store.loaded).toBe(false)
  })

  it("does not start from another origin's answer", async () => {
    const origin = getRuntimeApiOrigin()
    fetchCapabilities.mockResolvedValue(cloud)
    await useCapabilitiesStore().load()
    try {
      setBaseUrl('https://other.example')
      const store = reload()
      expect(store.cloudSpace).toBe(false)
      expect(store.sandboxes).toEqual([])
    } finally {
      setBaseUrl(origin)
    }
    expect(reload().cloudSpace).toBe(true)
  })

  it('starts hidden when what was kept cannot be read', async () => {
    fetchCapabilities.mockResolvedValue(cloud)
    await useCapabilitiesStore().load()
    const kept = Object.keys(localStorage).filter((key) => key.includes('capabilities'))
    expect(kept).toHaveLength(1)
    for (const key of kept) localStorage.setItem(key, '{"cloudSpace":')

    const store = reload()
    expect(store.cloudSpace).toBe(false)
    expect(store.sandboxes).toEqual([])
  })

  it('ignores cached sandboxes entries that are not strings', async () => {
    fetchCapabilities.mockResolvedValue(cloud)
    await useCapabilitiesStore().load()
    const kept = Object.keys(localStorage).filter((key) => key.includes('capabilities'))
    expect(kept).toHaveLength(1)
    for (const key of kept) {
      localStorage.setItem(key, JSON.stringify({ cloudSpace: true, sandboxes: ['docker', 42] }))
    }

    const store = reload()
    expect(store.cloudSpace).toBe(false)
    expect(store.sandboxes).toEqual([])
  })

  it('discards an in-flight response and resets state when runtime API origin changes mid-request', async () => {
    const origin = getRuntimeApiOrigin()
    let answer!: (caps: DeploymentCapabilities) => void
    fetchCapabilities.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)))
    const store = useCapabilitiesStore()
    const loading = store.load()

    try {
      setBaseUrl('https://other.example')
      answer(cloud)
      await loading

      expect(store.cloudSpace).toBe(false)
      expect(store.sandboxes).toEqual([])
      expect(store.blobPublicUrl).toBeNull()
      expect(store.blobPublicOrigin).toBe('')
      expect(store.loaded).toBe(false)
      // Neither the new origin nor the switched-away origin was written under the new key.
      expect(reload().cloudSpace).toBe(false)
      expect(reload().sandboxes).toEqual([])

      fetchCapabilities.mockResolvedValueOnce(desktop)
      await store.load()
      expect(fetchCapabilities).toHaveBeenCalledTimes(2)
      expect(store.loaded).toBe(true)
    } finally {
      setBaseUrl(origin)
    }
  })
})
