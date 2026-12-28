import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ChatInput from './ChatInput.vue'
import ChatNotice from './ChatNotice.vue'
import type { UploadFileOptions, UploadResult } from '@/shared/composables/useFileUpload'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'

const { upload } = vi.hoisted(() => ({ upload: vi.fn() }))
vi.mock('@/shared/composables/useFileUpload', () => ({ uploadFileToS3: upload }))

interface Attempt {
  file: File
  options: UploadFileOptions
  resolve: (result: UploadResult) => void
  reject: (error: Error) => void
}
let attempts: Attempt[]
let wrapper: ReturnType<typeof mount<typeof ChatInput>> | undefined
const image = (name = 'photo.jpg', size = 16, type = 'image/jpeg') =>
  new File([new Uint8Array(size)], name, { type, lastModified: 123 })
const setup = () =>
  (wrapper = mount(ChatInput, { props: { composerKey: 'upload', showUploadButton: true } }))

beforeEach(() => {
  attempts = []
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL = vi.fn(() => `blob:photo-${attempts.length}`)
      static revokeObjectURL = vi.fn()
    }
  )
  upload.mockImplementation(
    (file: File, _path: string, _filename: string, options: UploadFileOptions) =>
      new Promise<UploadResult>((resolve, reject) => {
        attempts.push({ file, options, resolve, reject })
        options.signal?.addEventListener('abort', () =>
          reject(new DOMException('Aborted', 'AbortError'))
        )
      })
  )
})

afterEach(async () => {
  wrapper?.unmount()
  wrapper = undefined
  await flushPromises()
  vi.unstubAllGlobals()
})

describe('clipboard images', () => {
  const paste = (files: File[], text = '') => {
    const event = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'clipboardData', {
      value: { files, getData: (type: string) => (type === 'text/plain' ? text : '') },
    })
    wrapper!.get('textarea').element.dispatchEvent(event)
    return event
  }

  it('pastes an untyped image by its name, and refuses one of another type, saying so', async () => {
    const w = setup()
    paste([image('IMG_0002.JPG', 16, '')])
    await w.vm.$nextTick()
    expect(attempts[0]?.file.type).toBe('image/jpeg')
    paste([image('IMG_0003.HEIC', 16, '')])
    await w.vm.$nextTick()
    expect(w.getComponent(ChatNotice).text()).toContain('IMG_0003.HEIC：只支持')
    expect(attempts).toHaveLength(1)
  })

  it('previews a pasted screenshot, waits for upload, and sends it with the draft', async () => {
    const w = setup()
    await w.setProps({ showUploadButton: false, enableDropZone: false })
    await w.get('textarea').setValue('看看这张截图')
    const screenshot = image('image.png', 32, 'image/png')
    expect(paste([screenshot]).defaultPrevented).toBe(true)
    await w.vm.$nextTick()
    expect(attempts[0]!.file).toBe(screenshot)
    expect(w.findAll('[data-testid="composer-image-preview"]')).toHaveLength(1)
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('看看这张截图')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(w.emitted('send')).toBeUndefined()
    attempts[0]!.resolve({ s3Key: 'images/pasted.png', method: 'direct' })
    await flushPromises()
    expect(w.emitted('send')).toBeUndefined()
    await w.get('[aria-label="发送消息"]').trigger('click')
    expect(w.emitted('send')![0]![0]).toMatchObject({
      text: '看看这张截图',
      attachments: [{ mimeType: 'image/png', name: 'image.png', s3Key: 'images/pasted.png' }],
    })
    expect(w.find('[data-testid="composer-image-preview"]').exists()).toBe(false)
  })

  it('adds multiple pasted images after existing attachments within the four-image limit', async () => {
    const w = setup()
    await w.vm.addImageFiles([image('existing.jpg')])
    paste([image('first.jpg'), image('second.jpg'), image('third.jpg'), image('overflow.jpg')])
    await w.vm.$nextTick()
    expect(attempts.map((attempt) => attempt.file.name)).toEqual([
      'existing.jpg',
      'first.jpg',
      'second.jpg',
      'third.jpg',
    ])
    expect(w.findAll('[data-testid="composer-image-preview"]')).toHaveLength(4)
    expect(w.getComponent(ChatNotice).text()).toBe('最多添加 4 张图片')
    paste([image('still-full.jpg')])
    expect(attempts).toHaveLength(4)
  })

  it('leaves native text pasting available when the clipboard also contains an image', async () => {
    const w = setup()
    const file = image()
    expect(paste([file], '图片说明').defaultPrevented).toBe(false)
    await w.vm.$nextTick()
    expect(attempts[0]!.file).toBe(file)
    expect(w.findAll('[data-testid="composer-image-preview"]')).toHaveLength(1)
  })

  it('leaves text and non-image clipboard content to the textarea', () => {
    const w = setup()
    expect(paste([], '普通文字').defaultPrevented).toBe(false)
    expect(paste([image('notes.txt', 16, 'text/plain')]).defaultPrevented).toBe(false)
    expect(paste([image('notes.txt', 16, '')]).defaultPrevented).toBe(false)
    expect(attempts).toHaveLength(0)
    expect(w.find('[data-testid="composer-image-preview"]').exists()).toBe(false)
    expect(w.findComponent(ChatNotice).exists()).toBe(false)
  })
})

describe('image upload feedback', () => {
  it('accepts original images above 5 MB and totals above 10 MB without compression', async () => {
    const w = setup()
    const files = [image('a.jpg', 6 * 1024 * 1024), image('b.jpg', 6 * 1024 * 1024)]
    const input = w.get<HTMLInputElement>('input[type=file]')
    Object.defineProperty(input.element, 'files', { value: files, configurable: true })
    await input.trigger('change')
    expect(attempts.map((a) => a.file)).toEqual(files)
    expect(w.findAll('[data-testid="composer-image-preview"]')).toHaveLength(2)
    expect(w.findAll('[role=progressbar]')).toHaveLength(2)
    expect(w.find('[role=alert]').exists()).toBe(false)
    expect(input.element.value).toBe('')
  })

  it('shows byte progress and waits for server confirmation at 100%', async () => {
    const w = setup()
    await w.vm.addImageFiles([image()])
    attempts[0]!.options.onProgress?.(37)
    await w.vm.$nextTick()
    expect(w.get('[role=progressbar]').attributes('aria-valuenow')).toBe('37')
    expect(w.get('[data-testid="upload-clock"]').attributes('style')).toContain(
      '--upload-progress: 37%'
    )
    expect(w.text()).not.toContain('上传 37%')
    expect(w.get<HTMLButtonElement>('[aria-label="发送消息"]').element.disabled).toBe(true)
    attempts[0]!.options.onProgress?.(100)
    await w.vm.$nextTick()
    expect(w.get('[role=progressbar]').attributes('aria-valuetext')).toBe('正在确认…')
    expect(w.text()).not.toContain('正在确认…')
    expect(w.get<HTMLButtonElement>('[aria-label="发送消息"]').element.disabled).toBe(true)
    attempts[0]!.resolve({ s3Key: 'images/photo.jpg', method: 'direct' })
    await flushPromises()
    expect(w.find('[role=progressbar]').exists()).toBe(false)
    await w.get('[aria-label="发送消息"]').trigger('click')
    expect(w.emitted('send')).toEqual([
      [
        {
          text: '',
          attachments: [
            {
              mimeType: 'image/jpeg',
              name: 'photo.jpg',
              data: '',
              size: 16,
              s3Key: 'images/photo.jpg',
              url: 'blob:photo-0',
            },
          ],
        },
      ],
    ])
  })

  it('keeps composer order when uploads finish in reverse order, including an edited image', async () => {
    const w = setup()
    await w.setProps({ composerKey: undefined, editing: true })
    w.vm.setText('', [
      { mimeType: 'image/png', data: '', s3Key: 'existing-first', url: 'blob:existing' },
    ])
    await w.vm.addImageFiles([image('second.jpg'), image('third.jpg')])
    attempts[1]!.resolve({ s3Key: 'new-third', method: 'direct' })
    await flushPromises()
    expect(w.get<HTMLButtonElement>('[aria-label="确认编辑"]').element.disabled).toBe(true)
    attempts[0]!.reject(new Error('upload failed'))
    await flushPromises()
    expect(w.get<HTMLButtonElement>('[aria-label="确认编辑"]').element.disabled).toBe(true)
    await w.get('[aria-label="重试上传 second.jpg"]').trigger('click')
    attempts[2]!.resolve({ s3Key: 'new-second', method: 'direct' })
    await flushPromises()
    await w.get('[aria-label="确认编辑"]').trigger('click')
    const payload = w.emitted('send')![0]![0] as { attachments: { s3Key: string }[] }
    expect(payload.attachments.map((p) => p.s3Key)).toEqual([
      'existing-first',
      'new-second',
      'new-third',
    ])
    expect(URL.revokeObjectURL).not.toHaveBeenCalledWith('blob:existing')
  })

  it('reads and uploads URL-only history before confirming edits, keeping the original bytes', async () => {
    const w = setup()
    await w.setProps({ composerKey: undefined, editing: true })
    const original = new Uint8Array([1, 2, 3, 4])
    const fetchOriginal = vi
      .fn()
      .mockResolvedValue({ ok: true, blob: async () => new Blob([original]) })
    vi.stubGlobal('fetch', fetchOriginal)
    w.vm.setText('edited', [{ mimeType: 'image/png', data: '', url: 'https://history/image.png' }])
    await w.vm.$nextTick()
    expect(w.get<HTMLButtonElement>('[aria-label="确认编辑"]').element.disabled).toBe(true)
    await flushPromises()
    expect(fetchOriginal).toHaveBeenCalledWith('https://history/image.png', {
      signal: expect.any(AbortSignal),
    })
    const bytes = await new Promise<ArrayBuffer>((resolve, reject) => {
      const reader = new FileReader()
      reader.onload = () => resolve(reader.result as ArrayBuffer)
      reader.onerror = reject
      reader.readAsArrayBuffer(attempts[0]!.file)
    })
    expect(new Uint8Array(bytes)).toEqual(original)
    attempts[0]!.resolve({ s3Key: 'restored-history', method: 'direct' })
    await flushPromises()
    await w.get('[aria-label="确认编辑"]').trigger('click')
    expect(w.emitted('send')![0]![0]).toMatchObject({
      text: 'edited',
      attachments: [{ s3Key: 'restored-history' }],
    })
  })

  it('retains URL-only history when reading fails and retries before uploading', async () => {
    const w = setup()
    await w.setProps({ composerKey: undefined, editing: true })
    const fetchOriginal = vi
      .fn()
      .mockResolvedValueOnce(new Response(null, { status: 503 }))
      .mockResolvedValueOnce({ ok: true, blob: async () => new Blob([new Uint8Array([1, 2])]) })
    vi.stubGlobal('fetch', fetchOriginal)
    w.vm.setText('', [{ mimeType: 'image/png', data: '', url: 'https://history/image.png' }])
    await flushPromises()
    expect(w.getComponent(ChatNotice).text()).toContain('读取原图失败（HTTP 503）')
    expect(w.get('img').attributes('src')).toBe('https://history/image.png')
    expect(w.get<HTMLButtonElement>('[aria-label="确认编辑"]').element.disabled).toBe(true)
    expect(attempts).toHaveLength(0)
    await w.get('[aria-label^="重试上传"]').trigger('click')
    await flushPromises()
    expect(attempts).toHaveLength(1)
    attempts[0]!.resolve({ s3Key: 'retried-history', method: 'direct' })
    await flushPromises()
    expect(w.get<HTMLButtonElement>('[aria-label="确认编辑"]').element.disabled).toBe(false)
  })

  it('does not invent a percentage when the upload length is unknown', async () => {
    const w = setup()
    await w.vm.addImageFiles([image()])
    attempts[0]!.options.onProgress?.(null)
    await w.vm.$nextTick()
    expect(w.get('[role=progressbar]').attributes('aria-valuenow')).toBeUndefined()
    expect(w.get('[data-testid="upload-clock"]').classes()).toContain(
      'image-upload-clock--indeterminate'
    )
    expect(w.get('[role=progressbar]').attributes('aria-valuetext')).toBe('正在上传…')
    expect(w.text()).not.toContain('%')
  })

  it('keeps a failed image, shows the original error in ChatNotice, and retries the same file', async () => {
    const w = setup()
    const file = image()
    await w.vm.addImageFiles([file])
    const preview = w.get('[data-testid="composer-image-preview"]').attributes('src')
    attempts[0]!.reject(new Error('file too large: max 10485760 bytes'))
    await flushPromises()
    expect(w.getComponent(ChatNotice).text()).toBe('photo.jpg：file too large: max 10485760 bytes')
    expect(w.get('[data-testid="composer-image-preview"]').attributes('src')).toBe(preview)
    expect(w.get<HTMLButtonElement>('[aria-label="发送消息"]').element.disabled).toBe(true)
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(w.emitted('send')).toBeUndefined()
    await w.get('[aria-label^="重试上传"]').trigger('click')
    expect(attempts[1]!.file).toBe(file)
    expect(w.find('[role=alert]').exists()).toBe(false)
    attempts[1]!.resolve({ s3Key: 'retry.jpg', method: 'proxy' })
    await flushPromises()
    expect(w.get<HTMLButtonElement>('[aria-label="发送消息"]').element.disabled).toBe(false)
  })

  it('cancels only the removed upload, including when file names are identical', async () => {
    const w = setup()
    await w.vm.addImageFiles([image(), image()])
    await w.findAll('[aria-label="移除 photo.jpg"]')[0]!.trigger('click')
    expect(attempts[0]!.options.signal?.aborted).toBe(true)
    expect(attempts[1]!.options.signal?.aborted).toBe(false)
    attempts[0]!.options.onProgress?.(90)
    attempts[1]!.options.onProgress?.(25)
    await flushPromises()
    expect(w.find('[role=alert]').exists()).toBe(false)
    expect(w.findAll('[data-testid="composer-image-preview"]')).toHaveLength(1)
    expect(w.get('[role=progressbar]').attributes('aria-valuenow')).toBe('25')
    expect(URL.revokeObjectURL).toHaveBeenCalledOnce()
  })

  it('cancels an upload on conversation change and ignores its late response', async () => {
    const w = setup()
    await w.vm.addImageFiles([image()])
    await w.setProps({ composerKey: 'other' })
    expect(attempts[0]!.options.signal?.aborted).toBe(true)
    attempts[0]!.options.onProgress?.(100)
    await flushPromises()
    expect(w.find('[role=progressbar]').exists()).toBe(false)
    expect(w.find('[role=alert]').exists()).toBe(false)
    expect(w.find('[data-testid="composer-image-preview"]').exists()).toBe(false)
  })

  it('infers a missing JPEG MIME type while preserving the original bytes', async () => {
    const w = setup()
    const file = image('IMG_1234.JPG', 123, '')
    await w.vm.addImageFiles([file])
    expect(attempts[0]!.file.type).toBe('image/jpeg')
    expect(attempts[0]!.file.size).toBe(file.size)
    expect(attempts[0]!.file.lastModified).toBe(file.lastModified)
    expect(w.find('[role=alert]').exists()).toBe(false)
  })

  // A message carries only the server's chat image types: anything else is refused when
  // chosen, by its type or, untyped, by its name, and never uploaded.
  it('refuses image types a message may not carry, typed or named', async () => {
    const w = setup()
    for (const file of [
      image('IMG_0001.HEIC', 16, ''),
      image('scan.bmp', 16, 'image/bmp'),
      image('photo.png', 16, 'image/heic'),
    ]) {
      await w.vm.addImageFiles([file])
      expect(w.getComponent(ChatNotice).text()).toContain(`${file.name}：只支持`)
    }
    expect(attempts).toHaveLength(0)
  })

  // An edited message's image of another type stays out, refused as when chosen: nothing
  // to retry or upload, and the rest of the edit goes on.
  it('leaves out an edited image of another type, saying so', async () => {
    const w = setup()
    await w.setProps({ composerKey: undefined, editing: true })
    w.vm.setText('look', [
      { mimeType: 'image/heic', data: '', s3Key: 'k', url: 'https://x/k' },
      { mimeType: 'image/png', data: '', s3Key: 'kept', url: 'https://x/kept' },
    ])
    await flushPromises()
    expect(w.getComponent(ChatNotice).text()).toContain('图片：只支持 PNG、JPEG、WebP、GIF 图片')
    expect(w.findAll('[aria-label^="重试上传"]')).toHaveLength(0)
    expect(attempts).toHaveLength(0)
    await w.get('[aria-label="确认编辑"]').trigger('click')
    const payload = w.emitted('send')?.[0]?.[0] as { attachments: { s3Key: string }[] }
    expect(payload.attachments.map((a) => a.s3Key)).toEqual(['kept'])
  })

  it('offers the picker only the chat image types', () => {
    const w = setup()
    expect(w.get('input[type="file"]').attributes('accept')).toBe(
      'image/png,image/jpeg,image/webp,image/gif'
    )
  })

  it('reports an invalid selection and the existing four-image count limit', async () => {
    const w = setup()
    await w.vm.addImageFiles([image('notes.txt', 16, 'text/plain')])
    expect(w.getComponent(ChatNotice).text()).toContain(
      'notes.txt：只支持 PNG、JPEG、WebP、GIF 图片'
    )
    expect(attempts).toHaveLength(0)
    await w.vm.addImageFiles(Array.from({ length: 5 }, (_, i) => image(`${i}.jpg`)))
    expect(attempts).toHaveLength(4)
    expect(w.getComponent(ChatNotice).text()).toBe('最多添加 4 张图片')
    await w.get('[aria-label="移除 0.jpg"]').trigger('click')
    expect(w.find('[role=alert]').exists()).toBe(false)
    expect(w.get<HTMLButtonElement>('[title="上传图片"]').element.disabled).toBe(false)
  })

  it('keeps the original file after a preview read failure and retries reading it', async () => {
    const w = setup()
    const file = image()
    vi.mocked(URL.createObjectURL).mockImplementationOnce(() => {
      throw new Error('照片暂时无法读取')
    })
    await w.vm.addImageFiles([file])
    expect(w.getComponent(ChatNotice).text()).toContain('照片暂时无法读取')
    expect(w.text()).toContain('photo.jpg')
    expect(attempts).toHaveLength(0)
    await w.get('[aria-label^="重试上传"]').trigger('click')
    expect(attempts[0]!.file).toBe(file)
    attempts[0]!.resolve({ s3Key: 'read-retry.jpg', method: 'direct' })
    await flushPromises()
    expect(w.find('[role=alert]').exists()).toBe(false)
    expect(w.get<HTMLButtonElement>('[aria-label="发送消息"]').element.disabled).toBe(false)
  })

  it('retains a failed original and its error across conversation switches and composer remounts', async () => {
    const store = useChatStore()
    store.restoreToComposer('upload', '撤回草稿', [{ mimeType: 'image/png', data: 'AA==' }])
    const w = setup()
    const file = image()
    await w.vm.addImageFiles([file])
    attempts[0]!.reject(new Error('storage unavailable'))
    await flushPromises()
    await w.setProps({ composerKey: 'other' })
    await w.setProps({ composerKey: 'upload' })
    expect(w.getComponent(ChatNotice).text()).toBe('photo.jpg：storage unavailable')
    expect(w.get<HTMLButtonElement>('[aria-label="发送消息"]').element.disabled).toBe(true)
    w.unmount()
    const restored = setup()
    expect(restored.getComponent(ChatNotice).text()).toBe('photo.jpg：storage unavailable')
    await restored.get('[aria-label^="重试上传"]').trigger('click')
    expect(attempts[1]!.file).toBe(file)
    attempts[1]!.resolve({ s3Key: 'restored.jpg', method: 'direct' })
    await flushPromises()
    expect(restored.get<HTMLButtonElement>('[aria-label="发送消息"]').element.disabled).toBe(false)
  })

  it('does not turn a persisted attachment with a missing File into a sendable image', () => {
    const store = useChatStore()
    store.saveInboxComposerDraft('upload', '', [
      { mimeType: 'image/jpeg', data: '', name: 'photo.jpg', url: 'blob:expired' },
    ])
    const w = setup()
    expect(w.getComponent(ChatNotice).text()).toBe('原始图片不可用，请重新选择')
    expect(w.get<HTMLButtonElement>('[aria-label="发送消息"]').element.disabled).toBe(true)
    expect(w.find('[aria-label^="重试上传"]').exists()).toBe(false)
  })

  it('leaves out unsupported images from a persisted draft on reload, keeping text and valid images', async () => {
    const store = useChatStore()
    store.saveInboxComposerDraft('upload', '保留文字', [
      { mimeType: 'image/heic', data: '', name: 'bad.heic', s3Key: 'k/bad', url: 'https://x/bad' },
      { mimeType: 'image/png', data: '', name: 'ok.png', s3Key: 'k/ok', url: 'https://x/ok' },
    ])
    const w = setup()
    await flushPromises()
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('保留文字')
    expect(w.getComponent(ChatNotice).text()).toContain(
      'bad.heic：只支持 PNG、JPEG、WebP、GIF 图片'
    )
    expect(attempts).toHaveLength(0)
    expect(store.inboxComposerDrafts.upload?.attachments?.map((a) => a.s3Key)).toEqual(['k/ok'])
    await w.get('[aria-label="发送消息"]').trigger('click')
    expect(w.emitted('send')?.[0]?.[0]).toMatchObject({
      text: '保留文字',
      attachments: [{ s3Key: 'k/ok' }],
    })
  })

  it('leaves out unsupported images from a withdrawn turn restored to the composer', async () => {
    const store = useChatStore()
    store.restoreToComposer('upload', '撤回内容', [
      { mimeType: 'image/bmp', data: '', name: 'scan.bmp', s3Key: 'k/bmp', url: 'https://x/bmp' },
      { mimeType: 'image/webp', data: '', name: 'ok.webp', s3Key: 'k/webp', url: 'https://x/webp' },
    ])
    const w = setup()
    await flushPromises()
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('撤回内容')
    expect(w.getComponent(ChatNotice).text()).toContain(
      'scan.bmp：只支持 PNG、JPEG、WebP、GIF 图片'
    )
    expect(attempts).toHaveLength(0)
    await w.get('[aria-label="发送消息"]').trigger('click')
    expect(w.emitted('send')?.[0]?.[0]).toMatchObject({
      text: '撤回内容',
      attachments: [{ s3Key: 'k/webp' }],
    })
  })
})

// A new conversation's draft becomes the branch its first message opened while its composer
// is on screen: the same composer goes on, keeping the text, the images and an upload in
// flight, kept under the branch's key alone.
describe('a draft becoming its branch', () => {
  it('keeps the composer going, an upload in flight included, under the branch alone', async () => {
    const w = (wrapper = mount(ChatInput, {
      props: { composerKey: 'draft-key', showUploadButton: true },
    }))
    const store = useChatStore()
    const drafts = useDraftStore()
    drafts.create('draft-key')
    await w.get('textarea').setValue('typed while it was sent')
    await w.vm.addImageFiles([image('photo.jpg')])
    const [attempt] = attempts
    store.moveComposer('draft-key', 'branch-1')
    drafts.adopt('draft-key', 'branch-1')
    await w.setProps({ composerKey: 'branch-1' })
    expect(attempt?.options.signal?.aborted).toBe(false)
    expect(w.findComponent(ChatNotice).exists()).toBe(false)
    attempt?.resolve({ s3Key: 'images/photo.jpg', method: 'direct' })
    await flushPromises()
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('typed while it was sent')
    expect(store.drafts).toEqual({ 'branch-1': 'typed while it was sent' })
    expect(store.composerImageDrafts.get('branch-1')).toMatchObject([
      { name: 'photo.jpg', s3Key: 'images/photo.jpg' },
    ])
    expect(store.composerImageDrafts.has('draft-key')).toBe(false)
    await w.get('[aria-label="发送消息"]').trigger('click')
    expect(w.emitted('send')?.[0]?.[0]).toMatchObject({
      text: 'typed while it was sent',
      attachments: [{ s3Key: 'images/photo.jpg' }],
    })
  })
})

describe('arbitrary file uploads when allowAnyFile is enabled', () => {
  it('accepts documents, archives, and code files and persists size and objectId', async () => {
    const w = (wrapper = mount(ChatInput, {
      props: { composerKey: 'agent-files', showUploadButton: true, allowAnyFile: true },
    }))
    expect(w.get('input[type="file"]').attributes('accept')).toBeUndefined()
    const pdf = new File([new Uint8Array(2048)], 'spec.pdf', { type: 'application/pdf' })
    const script = new File(['print(1)'], 'analyze.py', { type: '' })
    await w.vm.addImageFiles([pdf, script])
    await w.vm.$nextTick()
    expect(w.findAll('[data-testid="composer-file-card"]')).toHaveLength(2)
    expect(attempts.map((a) => a.file.type)).toEqual(['application/pdf', 'text/x-python'])
    attempts[0]!.resolve({ s3Key: 'u/1/o/obj_pdf', objectId: 'obj_pdf', method: 'direct' })
    attempts[1]!.resolve({ s3Key: 'u/1/o/obj_py', objectId: 'obj_py', method: 'proxy' })
    await flushPromises()
    await w.get('[aria-label="发送消息"]').trigger('click')
    expect(w.emitted('send')?.[0]?.[0]).toMatchObject({
      text: '',
      attachments: [
        {
          kind: 'file',
          name: 'spec.pdf',
          mimeType: 'application/pdf',
          size: 2048,
          s3Key: 'u/1/o/obj_pdf',
          objectId: 'obj_pdf',
        },
        {
          kind: 'file',
          name: 'analyze.py',
          mimeType: 'text/x-python',
          size: 8,
          s3Key: 'u/1/o/obj_py',
          objectId: 'obj_py',
        },
      ],
    })
  })
})
