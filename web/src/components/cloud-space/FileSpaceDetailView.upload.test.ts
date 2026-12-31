import { flushPromises, mount } from '@vue/test-utils'
import type { AxiosResponse, InternalAxiosRequestConfig } from 'axios'
import { createMemoryHistory, createRouter } from 'vue-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { nativeTransport, setTransport } from '@/shared/api/transport'
import { notifySpaceChanged } from '@/shared/lib/spaceEvents'
import FileSpaceDetailView from './FileSpaceDetailView.vue'
import {
  fileSpaceDetailRevision,
  fileSpaceTreeRevision,
  formatSpaceUploadProgress,
} from './fileSpaceState'

const reply = (config: InternalAxiosRequestConfig, data: unknown = {}): AxiosResponse => ({
  config,
  data,
  status: 200,
  statusText: 'OK',
  headers: {},
})

const emitProgress = (config: InternalAxiosRequestConfig, loaded: number, total?: number) => {
  config.onUploadProgress?.({
    loaded,
    total,
    bytes: loaded,
    lengthComputable: total !== undefined,
  })
}

const createTestRouter = () =>
  createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', name: 'home', component: { template: '<div />' } },
      { path: '/c/:id', name: 'conversation', component: { template: '<div />' } },
    ],
  })

let wrapper: ReturnType<typeof mount<typeof FileSpaceDetailView>> | undefined

afterEach(async () => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
  fileSpaceTreeRevision.value = 0
  fileSpaceDetailRevision.value = 0
  setTransport()
  await flushPromises()
})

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

const pickFiles = async (
  w: ReturnType<typeof mount<typeof FileSpaceDetailView>>,
  files: File[]
) => {
  const input = w.get<HTMLInputElement>('[aria-label="上传文件"]')
  Object.defineProperty(input.element, 'files', {
    configurable: true,
    value: files,
  })
  await input.trigger('change')
}

describe('FileSpaceDetailView upload progress', () => {
  it('shows live byte progress while uploading a single file', async () => {
    const fileSize = 10 * 1024
    let putConfig: InternalAxiosRequestConfig | undefined
    let finishPut: (() => void) | undefined
    let listRequests = 0

    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === '/api/cloud-space/files') {
          listRequests += 1
          return reply(config, { files: [], total: 0, limit: 100, offset: 0, current_path: '' })
        }
        if (config.url === '/api/cloud-space/upload-plan') {
          return reply(config, {
            expires_in: 600,
            files: [
              {
                rel: 'video.mp4',
                status: 'upload',
                mode: 'direct',
                object_id: 'obj-1',
                upload_url: 'https://storage.test/video.mp4',
                content_type: 'video/mp4',
              },
            ],
          })
        }
        if (config.url === 'https://storage.test/video.mp4') {
          putConfig = config
          await new Promise<void>((resolve) => {
            finishPut = resolve
          })
          return reply(config)
        }
        if (config.url === '/api/cloud-space/commit') {
          return reply(config, { files: [] })
        }
        throw new Error(`Unexpected request: ${config.method} ${config.url}`)
      },
    })

    const w = await mountDetailView()
    await pickFiles(w, [new File([new Uint8Array(fileSize)], 'video.mp4', { type: 'video/mp4' })])
    await vi.waitFor(() => expect(putConfig).toBeDefined())

    const bar = w.get('[role="progressbar"]')
    expect(bar.attributes('aria-valuenow')).toBe('0')
    expect(bar.attributes('aria-valuetext')).toBe('正在上传 · 0 B / 10.0 KB')

    if (putConfig) emitProgress(putConfig, 4 * 1024, fileSize)
    await w.vm.$nextTick()

    expect(bar.attributes('aria-valuenow')).toBe('40')
    expect(bar.attributes('aria-valuetext')).toBe('正在上传 · 4.0 KB / 10.0 KB')
    expect(w.get('[role="status"]').element.textContent).toContain('40%')

    finishPut?.()
    await vi.waitFor(() => expect(w.find('[role="progressbar"]').exists()).toBe(false))
    expect(listRequests).toBe(2)
  })

  it('weights multi-file upload progress by total byte size', async () => {
    const smallSize = 1024
    const largeSize = 99 * 1024
    let largeConfig: InternalAxiosRequestConfig | undefined
    let finishLarge: (() => void) | undefined

    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === '/api/cloud-space/files') {
          return reply(config, { files: [], total: 0, limit: 100, offset: 0, current_path: '' })
        }
        if (config.url === '/api/cloud-space/upload-plan') {
          return reply(config, {
            expires_in: 600,
            files: [
              {
                rel: 'small.txt',
                status: 'upload',
                mode: 'proxy',
                upload_url: 'https://storage.test/small.txt',
                content_type: 'text/plain',
              },
              {
                rel: 'large.bin',
                status: 'upload',
                mode: 'proxy',
                upload_url: 'https://storage.test/large.bin',
                content_type: 'application/octet-stream',
              },
            ],
          })
        }
        if (config.url === 'https://storage.test/small.txt') {
          emitProgress(config, smallSize, smallSize)
          return reply(config)
        }
        if (config.url === 'https://storage.test/large.bin') {
          largeConfig = config
          await new Promise<void>((resolve) => {
            finishLarge = resolve
          })
          return reply(config)
        }
        throw new Error(`Unexpected request: ${config.method} ${config.url}`)
      },
    })

    const w = await mountDetailView()
    await pickFiles(w, [
      new File([new Uint8Array(smallSize)], 'small.txt', { type: 'text/plain' }),
      new File([new Uint8Array(largeSize)], 'large.bin', { type: 'application/octet-stream' }),
    ])

    await vi.waitFor(() => {
      expect(largeConfig).toBeDefined()
      expect(w.get('[role="progressbar"]').attributes('aria-valuetext')).toBe(
        '正在上传 1/2 · 1.0 KB / 100.0 KB'
      )
    })
    expect(w.get('[role="progressbar"]').attributes('aria-valuenow')).toBe('1')

    if (largeConfig) emitProgress(largeConfig, 24 * 1024, largeSize)
    await w.vm.$nextTick()

    expect(w.get('[role="progressbar"]').attributes('aria-valuenow')).toBe('25')
    expect(w.get('[role="progressbar"]').attributes('aria-valuetext')).toBe(
      '正在上传 1/2 · 25.0 KB / 100.0 KB'
    )

    finishLarge?.()
    await vi.waitFor(() => expect(w.find('[role="progressbar"]').exists()).toBe(false))
  })

  it('formats zero-byte fallbacks and B/KB/MB/GB labels accurately', () => {
    expect(
      formatSpaceUploadProgress({
        total: 0,
        uploaded: 0,
        skipped: 0,
        failed: 0,
        loadedBytes: 0,
        totalBytes: 0,
      })
    ).toEqual({ pct: 0, label: '正在上传' })

    expect(
      formatSpaceUploadProgress({
        total: 4,
        uploaded: 1,
        skipped: 1,
        failed: 0,
        loadedBytes: 0,
        totalBytes: 0,
      })
    ).toEqual({ pct: 50, label: '正在上传 2/4' })

    expect(
      formatSpaceUploadProgress({
        total: 1,
        uploaded: 0,
        skipped: 0,
        failed: 0,
        loadedBytes: 512,
        totalBytes: 1536,
      })
    ).toEqual({ pct: 33, label: '正在上传 · 512 B / 1.5 KB' })

    expect(
      formatSpaceUploadProgress({
        total: 1,
        uploaded: 0,
        skipped: 0,
        failed: 0,
        loadedBytes: 2.5 * 1024 * 1024,
        totalBytes: 1.5 * 1024 * 1024 * 1024,
      })
    ).toEqual({ pct: 0, label: '正在上传 · 2.5 MB / 1.5 GB' })

    expect(
      formatSpaceUploadProgress({
        total: 1,
        uploaded: 0,
        skipped: 0,
        failed: 0,
        loadedBytes: 999,
        totalBytes: 1000,
      })
    ).toEqual({ pct: 99, label: '正在上传 · 999 B / 1000 B' })
  })

  it('defers space-changed reloads while an upload is active and flushes once upload finishes', async () => {
    let putConfig: InternalAxiosRequestConfig | undefined
    let finishPut: (() => void) | undefined
    let listRequests = 0

    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === '/api/cloud-space/files') {
          listRequests += 1
          return reply(config, { files: [], total: 0, limit: 100, offset: 0, current_path: '' })
        }
        if (config.url === '/api/cloud-space/upload-plan') {
          return reply(config, {
            expires_in: 600,
            files: [
              {
                rel: 'clip.bin',
                status: 'upload',
                mode: 'direct',
                object_id: 'obj-clip',
                upload_url: 'https://storage.test/clip.bin',
                content_type: 'application/octet-stream',
              },
            ],
          })
        }
        if (config.url === 'https://storage.test/clip.bin') {
          putConfig = config
          await new Promise<void>((resolve) => {
            finishPut = resolve
          })
          return reply(config)
        }
        if (config.url === '/api/cloud-space/commit') {
          throw new Error('commit failed')
        }
        throw new Error(`Unexpected request: ${config.method} ${config.url}`)
      },
    })

    const w = await mountDetailView()
    expect(listRequests).toBe(1)

    await pickFiles(w, [
      new File([new Uint8Array(1024)], 'clip.bin', { type: 'application/octet-stream' }),
    ])
    await vi.waitFor(() => expect(putConfig).toBeDefined())

    // Space-changed events arriving mid-upload must not trigger list fetches while uploading.
    vi.useFakeTimers()
    notifySpaceChanged()
    notifySpaceChanged()
    await vi.advanceTimersByTimeAsync(3000)
    expect(listRequests).toBe(1)
    vi.useRealTimers()

    // Finishing the upload (with 0 committed uploads) flushes the deferred refresh once.
    finishPut?.()
    await vi.waitFor(() => expect(w.find('[role="progressbar"]').exists()).toBe(false))
    await vi.waitFor(() => expect(listRequests).toBe(2))
  })

  it('does not double-reload when a space-changed event arrives during a successful upload', async () => {
    let putConfig: InternalAxiosRequestConfig | undefined
    let finishPut: (() => void) | undefined
    let listRequests = 0

    setTransport({
      ...nativeTransport,
      adapter: async (config) => {
        if (config.url === '/api/cloud-space/files') {
          listRequests += 1
          return reply(config, { files: [], total: 0, limit: 100, offset: 0, current_path: '' })
        }
        if (config.url === '/api/cloud-space/upload-plan') {
          return reply(config, {
            expires_in: 600,
            files: [
              {
                rel: 'ok.bin',
                status: 'upload',
                mode: 'direct',
                object_id: 'obj-ok',
                upload_url: 'https://storage.test/ok.bin',
                content_type: 'application/octet-stream',
              },
            ],
          })
        }
        if (config.url === 'https://storage.test/ok.bin') {
          putConfig = config
          await new Promise<void>((resolve) => {
            finishPut = resolve
          })
          return reply(config)
        }
        if (config.url === '/api/cloud-space/commit') {
          notifySpaceChanged()
          return reply(config, { files: [] })
        }
        throw new Error(`Unexpected request: ${config.method} ${config.url}`)
      },
    })

    const w = await mountDetailView()
    expect(listRequests).toBe(1)

    await pickFiles(w, [
      new File([new Uint8Array(1024)], 'ok.bin', { type: 'application/octet-stream' }),
    ])
    await vi.waitFor(() => expect(putConfig).toBeDefined())

    finishPut?.()
    await vi.waitFor(() => expect(w.find('[role="progressbar"]').exists()).toBe(false))
    await flushPromises()
    // Exactly 1 mount fetch + 1 handleUploadComplete reload (no duplicate flush from watch(isUploading)).
    expect(listRequests).toBe(2)
  })
})
