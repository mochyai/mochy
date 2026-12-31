import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { ContainerDetail } from '@/features/container-inspector'
import { useInspectorPreviewStore } from '@/features/file-preview'

const containerApi = vi.hoisted(() => ({
  fetchContainerFiles: vi.fn(),
  uploadContainerFile: vi.fn(),
}))

vi.mock('@/features/container-inspector/api/containerApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/container-inspector/api/containerApi')>()),
  ...containerApi,
}))

import EnvironmentFilesTab from './EnvironmentFilesTab.vue'

const makeEnv = (overrides: Partial<ContainerDetail> = {}): ContainerDetail => ({
  id: 'pc-1',
  world_id: undefined,
  kind: 'user_machine',
  image: '',
  state: 'running',
  status: 'online',
  work_dir: '/Users/alice',
  network_mode: '',
  created: 1700000000,
  ...overrides,
})

let wrapper: VueWrapper<InstanceType<typeof EnvironmentFilesTab>> | undefined

describe('EnvironmentFilesTab', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    containerApi.fetchContainerFiles.mockResolvedValue({
      current_path: '/Users/alice',
      parent_path: '/Users',
      entries: [
        {
          name: 'notes.md',
          path: '/Users/alice/notes.md',
          is_dir: false,
          size: 42,
          modified_at: '2026-10-01T00:00:00Z',
          content_type: 'text/markdown',
          preview_kind: 'markdown',
          previewable: true,
        },
      ],
      next_cursor: '',
      truncated: false,
    })
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
  })

  it('preserves open file preview when env object reference refreshes with unchanged id and state', async () => {
    const filePreview = useInspectorPreviewStore()
    vi.spyOn(filePreview, 'open').mockResolvedValue(undefined)

    const env = makeEnv()
    wrapper = mount(EnvironmentFilesTab, {
      props: {
        env,
        plateEl: null,
        inspectorWidth: 420,
        minWidth: 320,
        maxWidth: 680,
        isOverlay: false,
      },
      global: {
        stubs: {
          SharedFileInspector: true,
        },
      },
    })
    await flushPromises()
    expect(containerApi.fetchContainerFiles).toHaveBeenCalledTimes(1)

    await wrapper.get('button[aria-label="预览文件 notes.md"]').trigger('click')
    expect(wrapper.vm.previewOpen).toBe(true)

    // Simulates loadContainers() replacing the env object while id and state stay identical.
    await wrapper.setProps({ env: { ...env } })
    await flushPromises()
    expect(wrapper.vm.previewOpen).toBe(true)
    expect(containerApi.fetchContainerFiles).toHaveBeenCalledTimes(1)

    // Personal computer transient disconnect & reconnect preserves directory, filter, and preview with 0 refetches.
    await wrapper.get('input[role="searchbox"]').setValue('notes')
    await wrapper.setProps({ env: { ...env, state: 'offline' } })
    await flushPromises()
    expect(wrapper.vm.previewOpen).toBe(true)
    await wrapper.setProps({ env: { ...env, state: 'running' } })
    await flushPromises()
    expect(wrapper.vm.previewOpen).toBe(true)
    expect((wrapper.get('input[role="searchbox"]').element as HTMLInputElement).value).toBe('notes')
    expect(containerApi.fetchContainerFiles).toHaveBeenCalledTimes(1)

    // Sandbox transition (running -> stopped) closes preview and clears state cleanly.
    const sandbox = makeEnv({ id: 'c-1', world_id: 'w-1', kind: 'container', state: 'running' })
    await wrapper.setProps({ env: sandbox })
    await flushPromises()
    await wrapper.get('button[aria-label="预览文件 notes.md"]').trigger('click')
    expect(wrapper.vm.previewOpen).toBe(true)
    await wrapper.setProps({ env: { ...sandbox, state: 'stopped' } })
    await flushPromises()
    expect(wrapper.vm.previewOpen).toBe(false)
  })

  it('loads a personal computer directory once when transitioning from initial offline to online', async () => {
    const offlinePc = makeEnv({ id: 'pc-cold', state: 'offline' })
    wrapper = mount(EnvironmentFilesTab, {
      props: {
        env: offlinePc,
        plateEl: null,
        inspectorWidth: 420,
        minWidth: 320,
        maxWidth: 680,
        isOverlay: false,
      },
      global: {
        stubs: {
          SharedFileInspector: true,
        },
      },
    })
    await flushPromises()
    expect(containerApi.fetchContainerFiles).not.toHaveBeenCalled()

    await wrapper.setProps({ env: { ...offlinePc, state: 'running' } })
    await flushPromises()
    expect(containerApi.fetchContainerFiles).toHaveBeenCalledTimes(1)
  })

  it('keeps existing entries rendered and patches them in place during manual same-directory refresh', async () => {
    const { useContainerInspectorStore } = await import('@/features/container-inspector')
    const store = useContainerInspectorStore()

    wrapper = mount(EnvironmentFilesTab, {
      props: {
        env: makeEnv(),
        plateEl: null,
        inspectorWidth: 420,
        minWidth: 320,
        maxWidth: 680,
        isOverlay: false,
      },
      global: {
        stubs: {
          SharedFileInspector: true,
        },
      },
    })
    await flushPromises()
    const prevEntryRef = store.entries[0]
    expect(prevEntryRef?.size).toBe(42)

    let resolveRefresh!: (res: unknown) => void
    containerApi.fetchContainerFiles.mockImplementationOnce(
      () => new Promise((resolve) => (resolveRefresh = resolve))
    )

    await wrapper.get('button[aria-label="刷新文件列表"]').trigger('click')
    // Must not clear entries to [] while refreshing the same directory.
    expect(store.isFilesLoading).toBe(true)
    expect(store.entries).toHaveLength(1)
    expect(store.entries[0]).toBe(prevEntryRef)

    resolveRefresh({
      current_path: '/Users/alice',
      parent_path: '/Users',
      entries: [
        {
          name: 'notes.md',
          path: '/Users/alice/notes.md',
          is_dir: false,
          size: 128,
          modified_at: '2026-10-02T00:00:00Z',
          content_type: 'text/markdown',
          preview_kind: 'markdown',
          previewable: true,
        },
      ],
      next_cursor: '',
      truncated: false,
    })
    await flushPromises()
    expect(store.isFilesLoading).toBe(false)
    expect(store.entries[0]).toBe(prevEntryRef)
    expect(prevEntryRef?.size).toBe(128)
  })
})
