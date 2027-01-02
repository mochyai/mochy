import { flushPromises, mount } from '@vue/test-utils'
import type { AxiosResponse, InternalAxiosRequestConfig } from 'axios'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { nativeTransport, setTransport } from '@/shared/api/transport'
import { useInspectorPreviewStore } from '@/features/file-preview'
import { notifySpaceChanged } from '@/shared/lib/spaceEvents'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { bumpFileSpaceTree, fileSpaceDetailRevision, fileSpaceTreeRevision } from './fileSpaceState'
import FileSpaceDetailView from './FileSpaceDetailView.vue'

const reply = (
  config: InternalAxiosRequestConfig,
  data: unknown = {},
  status = 200,
  headers: Record<string, string> = {}
): AxiosResponse => ({
  config,
  data,
  status,
  statusText: status === 206 ? 'Partial Content' : 'OK',
  headers,
})

const createTestRouter = () =>
  createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', name: 'home', component: { template: '<div />' } },
      { path: '/c/:id', name: 'conversation', component: { template: '<div />' } },
    ],
  })

const entryAlpha = {
  id: 'entry-alpha',
  file_id: 'f_alpha',
  name: 'alpha.txt',
  path: 'alpha.txt',
  is_dir: false,
  size: 7,
  content_type: 'text/plain',
  created_at: '2026-01-01T00:00:00Z',
  entry_token: 'tok-alpha',
  version: 1,
  preview_kind: 'text',
  previewable: true,
}

const entryBeta = {
  id: 'entry-beta',
  file_id: 'f_beta',
  name: 'beta.txt',
  path: 'beta.txt',
  is_dir: false,
  size: 6,
  content_type: 'text/plain',
  created_at: '2026-01-01T00:00:00Z',
  entry_token: 'tok-beta',
  version: 1,
  preview_kind: 'text',
  previewable: true,
}

let wrapper: ReturnType<typeof mount<typeof FileSpaceDetailView>> | undefined

afterEach(async () => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
  fileSpaceTreeRevision.value = 0
  fileSpaceDetailRevision.value = 0
  for (const link of document.head.querySelectorAll('link[rel="preconnect"]')) {
    link.remove()
  }
  setTransport()
  await flushPromises()
})

const installSpaceTransport = () => {
  const counts = { alphaContent: 0, betaContent: 0 }
  let deletedAlpha = false

  setTransport({
    ...nativeTransport,
    adapter: async (config) => {
      if (config.url === '/api/cloud-space/files') {
        const files = deletedAlpha ? [entryBeta] : [entryAlpha, entryBeta]
        return reply(config, {
          files,
          total: files.length,
          limit: 100,
          offset: 0,
          current_path: '',
        })
      }
      if (config.url === '/api/cloud-space/files/f_alpha/download-url') {
        return reply(config, {
          url: '/api/cloud-space/files/f_alpha/content',
          expires_in: 300,
          mode: 'proxy',
          size: 7,
          content_type: 'text/plain',
          file_id: 'f_alpha',
          entry_token: 'tok-alpha',
          version: 1,
        })
      }
      if (config.url === '/api/cloud-space/files/f_alpha/content') {
        counts.alphaContent += 1
        return reply(config, new TextEncoder().encode('alpha 1').buffer, 206, {
          'content-range': 'bytes 0-6/7',
          'content-type': 'text/plain',
          'x-entry-token': 'tok-alpha',
          'x-file-id': 'f_alpha',
        })
      }
      if (config.url === '/api/cloud-space/files/f_beta/download-url') {
        return reply(config, {
          url: '/api/cloud-space/files/f_beta/content',
          expires_in: 300,
          mode: 'proxy',
          size: 6,
          content_type: 'text/plain',
          file_id: 'f_beta',
          entry_token: 'tok-beta',
          version: 1,
        })
      }
      if (config.url === '/api/cloud-space/files/f_beta/content') {
        counts.betaContent += 1
        return reply(config, new TextEncoder().encode('beta 2').buffer, 206, {
          'content-range': 'bytes 0-5/6',
          'content-type': 'text/plain',
          'x-entry-token': 'tok-beta',
          'x-file-id': 'f_beta',
        })
      }
      if (
        config.url === '/api/cloud-space/entries/f_alpha/references' ||
        config.url === '/api/cloud-space/entries/f_beta/references'
      ) {
        return reply(config, { references: [] })
      }
      if (config.url === '/api/cloud-space/entries/f_alpha/delete-impact') {
        return reply(config, {
          affected_files: 1,
          session_count: 0,
          total_refs: 0,
          sibling_copies: 0,
          impact_token: 'imp-alpha',
        })
      }
      if (config.method === 'delete' && config.url === '/api/cloud-space/entries/f_alpha') {
        deletedAlpha = true
        return reply(config, {})
      }
      throw new Error(`Unexpected request: ${config.method} ${config.url}`)
    },
  })

  return counts
}

const mountDetailView = async () => {
  const router = createTestRouter()
  await router.push('/')
  await router.isReady()
  wrapper = mount(FileSpaceDetailView, {
    props: { activePath: '' },
    global: { plugins: [router] },
  })
  await flushPromises()
  return wrapper
}

describe('FileSpaceDetailView unsaved edit protection', () => {
  it('preconnects to capabilities.blobPublicOrigin when mounted or updated', async () => {
    installSpaceTransport()
    const capabilities = useCapabilitiesStore()
    capabilities.blobPublicOrigin = 'https://storage.example.com'
    await mountDetailView()
    expect(document.head.querySelector('link[rel="preconnect"]')?.getAttribute('href')).toBe(
      'https://storage.example.com'
    )
  })

  it('keeps active edit on re-click, prompts on file switch and inspector close, and respects external selection changes', async () => {
    const counts = installSpaceTransport()
    const w = await mountDetailView()
    const inspectorStore = useInspectorPreviewStore()

    await w.get('[aria-label="预览文件 alpha.txt"]').trigger('click')
    await vi.waitFor(() => expect(inspectorStore.text).toBe('alpha 1'))
    expect(counts.alphaContent).toBe(1)

    await w.get('[data-testid="inspector-start-edit"]').trigger('click')
    await w.get('[data-testid="file-preview-editor"]').setValue('alpha unsaved edit')
    expect(inspectorStore.hasUnsavedChanges).toBe(true)

    // Re-clicking the currently open file must not wipe the edit or refetch.
    await w.get('[aria-label="预览文件 alpha.txt"]').trigger('click')
    await flushPromises()
    expect(counts.alphaContent).toBe(1)
    expect(inspectorStore.isEditing).toBe(true)
    expect(inspectorStore.draftText).toBe('alpha unsaved edit')
    expect(w.find('[data-testid="preview-discard-dialog"]').exists()).toBe(false)

    // Clicking another file prompts; cancelling preserves draft and selection.
    await w.get('[aria-label="预览文件 beta.txt"]').trigger('click')
    expect(w.get('[data-testid="preview-discard-dialog"]').text()).toContain('放弃未保存的修改？')
    await w.get('[data-testid="preview-discard-cancel"]').trigger('click')
    expect(w.find('[data-testid="preview-discard-dialog"]').exists()).toBe(false)
    expect(inspectorStore.currentFile?.id).toBe('f_alpha')
    expect(inspectorStore.draftText).toBe('alpha unsaved edit')

    // External selection prop update (e.g. from master tree) also guards and keeps current selection intact on cancel.
    await w.setProps({
      selection: {
        directory: '',
        entryId: entryBeta.id,
        file: {
          source: 'cloud-space',
          id: 'f_beta',
          fileId: 'f_beta',
          name: 'beta.txt',
          path: 'beta.txt',
          size: 6,
          contentType: 'text/plain',
          previewKind: 'text',
          previewable: true,
        },
      },
    })
    await flushPromises()
    expect(w.find('[data-testid="preview-discard-dialog"]').exists()).toBe(true)
    await w.get('[data-testid="preview-discard-cancel"]').trigger('click')
    expect(inspectorStore.currentFile?.id).toBe('f_alpha')
    expect(inspectorStore.draftText).toBe('alpha unsaved edit')

    // Confirming switch opens beta.txt.
    await w.get('[aria-label="预览文件 beta.txt"]').trigger('click')
    await w.get('[data-testid="preview-discard-confirm"]').trigger('click')
    await vi.waitFor(() => expect(inspectorStore.text).toBe('beta 2'))
    expect(inspectorStore.currentFile?.id).toBe('f_beta')
    expect(inspectorStore.isEditing).toBe(false)

    // Closing the inspector with unsaved changes prompts and closes only on confirm.
    await w.get('[data-testid="inspector-start-edit"]').trigger('click')
    await w.get('[data-testid="file-preview-editor"]').setValue('beta unsaved')
    await w.get('button[aria-label="关闭预览"]').trigger('click')
    expect(w.find('[data-testid="preview-discard-dialog"]').exists()).toBe(true)
    expect(w.vm.previewOpen).toBe(true)

    await w.get('[data-testid="preview-discard-confirm"]').trigger('click')
    await flushPromises()
    expect(w.vm.previewOpen).toBe(false)
    expect(inspectorStore.isEditing).toBe(false)
  })

  it('closes the inspector directly without prompting when the open edited file is deleted', async () => {
    installSpaceTransport()
    const w = await mountDetailView()
    const inspectorStore = useInspectorPreviewStore()

    await w.get('[aria-label="预览文件 alpha.txt"]').trigger('click')
    await vi.waitFor(() => expect(inspectorStore.text).toBe('alpha 1'))

    await w.get('[data-testid="inspector-start-edit"]').trigger('click')
    await w.get('[data-testid="file-preview-editor"]').setValue('unsaved before delete')
    expect(inspectorStore.hasUnsavedChanges).toBe(true)

    await w.get('[aria-label="更多操作 alpha.txt"]').trigger('click')
    const deleteItem = w.findAll('[role="menuitem"]').find((item) => item.text().includes('删除'))
    expect(deleteItem).toBeDefined()
    await deleteItem!.trigger('click')
    await vi.waitFor(() =>
      expect(w.find('[data-testid="file-delete-confirm"]').exists()).toBe(true)
    )
    await vi.waitFor(() =>
      expect(w.get('[data-testid="file-delete-confirm"]').attributes('disabled')).toBeUndefined()
    )

    await w.get('[data-testid="file-delete-confirm"]').trigger('click')
    await vi.waitFor(() => expect(w.vm.previewOpen).toBe(false))
    expect(inspectorStore.currentFile).toBeNull()
    expect(w.find('[data-testid="preview-discard-dialog"]').exists()).toBe(false)
  })

  it('silently refreshes on fileSpaceTreeRevision bumps and space-changed events without disrupting an open unsaved edit', async () => {
    let listRequests = 0
    let entries = [entryAlpha, entryBeta]
    const entryGamma = {
      ...entryBeta,
      id: 'entry-gamma',
      file_id: 'f_gamma',
      name: 'gamma.txt',
      path: 'gamma.txt',
    }

    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === '/api/cloud-space/files') {
          listRequests += 1
          return reply(config, {
            files: entries,
            total: entries.length,
            limit: 100,
            offset: 0,
            current_path: '',
          })
        }
        if (config.url === '/api/cloud-space/files/f_alpha/download-url') {
          return reply(config, {
            url: '/api/cloud-space/files/f_alpha/content',
            expires_in: 300,
            mode: 'proxy',
            size: 7,
            content_type: 'text/plain',
            file_id: 'f_alpha',
            entry_token: 'tok-alpha',
            version: 1,
          })
        }
        if (config.url === '/api/cloud-space/files/f_alpha/content') {
          return reply(config, new TextEncoder().encode('alpha 1').buffer, 206, {
            'content-range': 'bytes 0-6/7',
            'content-type': 'text/plain',
            'x-entry-token': 'tok-alpha',
            'x-file-id': 'f_alpha',
          })
        }
        if (config.url === '/api/cloud-space/entries/f_alpha/references') {
          return reply(config, { references: [] })
        }
        throw new Error(`Unexpected request: ${config.method} ${config.url}`)
      },
    })

    const w = await mountDetailView()
    const inspectorStore = useInspectorPreviewStore()
    expect(listRequests).toBe(1)

    // Open alpha.txt and start editing with unsaved changes.
    await w.get('[aria-label="预览文件 alpha.txt"]').trigger('click')
    await vi.waitFor(() => expect(inspectorStore.text).toBe('alpha 1'))
    await w.get('[data-testid="inspector-start-edit"]').trigger('click')
    await w.get('[data-testid="file-preview-editor"]').setValue('still editing')

    // External sidebar tree bump triggers a silent reload while keeping editor state intact;
    // detailSynced bumps do not re-trigger the detail view.
    bumpFileSpaceTree({ detailSynced: true })
    await flushPromises()
    expect(listRequests).toBe(1)

    entries = [entryAlpha, entryBeta, entryGamma]
    bumpFileSpaceTree()
    await flushPromises()
    expect(listRequests).toBe(2)
    expect(w.text()).toContain('gamma.txt')
    expect(w.vm.previewOpen).toBe(true)
    expect(inspectorStore.isEditing).toBe(true)
    expect(inspectorStore.draftText).toBe('still editing')

    // Server space-changed burst coalesces into one silent reload and preserves inspector edit.
    vi.useFakeTimers()
    const entryDelta = {
      ...entryBeta,
      id: 'entry-delta',
      file_id: 'f_delta',
      name: 'delta.txt',
      path: 'delta.txt',
    }
    entries = [entryAlpha, entryBeta, entryGamma, entryDelta]
    notifySpaceChanged()
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(299)
    expect(listRequests).toBe(2)
    await vi.advanceTimersByTimeAsync(1)
    await flushPromises()
    expect(listRequests).toBe(3)
    expect(w.text()).toContain('delta.txt')
    expect(w.vm.previewOpen).toBe(true)
    expect(inspectorStore.isEditing).toBe(true)
    expect(inspectorStore.draftText).toBe('still editing')

    // Scoped push for an already-known subfolder does 0 requests for root, while a new folder scope refreshes.
    const docsFolder = {
      ...entryAlpha,
      id: 'dir-docs',
      file_id: '',
      name: 'Documents',
      path: 'Documents/',
      is_dir: true,
      size: 0,
    }
    entries = [docsFolder, entryAlpha, entryBeta, entryGamma, entryDelta]
    notifySpaceChanged({ paths: ['Documents'] })
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(listRequests).toBe(4)

    // Now Documents is in root: deeper writes under Documents/sub skip root entirely.
    notifySpaceChanged({ paths: ['Documents/sub'] })
    await vi.advanceTimersByTimeAsync(2000)
    await flushPromises()
    expect(listRequests).toBe(4)

    // In-place reconciliation preserves unchanged entry references when only one file changes size.
    const cloudStore = (
      await import('@/features/cloud-space/stores/cloudSpaceStore')
    ).useCloudSpaceStore()
    const prevAlphaRef = cloudStore.files.find((f) => f.id === entryAlpha.id)
    const prevBetaRef = cloudStore.files.find((f) => f.id === entryBeta.id)
    entries = [docsFolder, { ...entryAlpha, size: 99 }, entryBeta, entryGamma, entryDelta]
    notifySpaceChanged({ paths: ['.'] })
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(listRequests).toBe(5)
    expect(cloudStore.files.find((f) => f.id === entryAlpha.id)).toBe(prevAlphaRef)
    expect(cloudStore.files.find((f) => f.id === entryBeta.id)).toBe(prevBetaRef)
    expect(prevAlphaRef?.size).toBe(99)

    // Navigating to another directory within the 300ms debounce cancels the pending refresh for the old directory.
    notifySpaceChanged({ paths: ['.'] })
    await vi.advanceTimersByTimeAsync(100)
    await w.setProps({ activePath: 'Documents' })
    await flushPromises()
    expect(listRequests).toBe(6)
    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(listRequests).toBe(6)

    // Scoped external bump targeting another directory does 0 requests for Documents.
    bumpFileSpaceTree({ paths: ['Projects'] })
    await flushPromises()
    expect(listRequests).toBe(6)
  })
})
