import { mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import ComposerImageTray from './ComposerImageTray.vue'
import { IMAGE_LIGHTBOX_KEY, type ImageLightboxRequest } from './imageLightboxContext'
import { quoteOf } from '@/features/chat/utils/imageQuote'
import type { ComposerImageAttachment } from '@/features/chat/types'

let wrapper: VueWrapper | undefined
afterEach(() => wrapper?.unmount())

const upload = (id: string, extra: Partial<ComposerImageAttachment> = {}) =>
  ({
    id,
    name: `${id}.png`,
    mimeType: 'image/png',
    data: '',
    size: 2048,
    previewUrl: `blob:${id}`,
    s3Key: `images/${id}.png`,
    ...extra,
  }) satisfies ComposerImageAttachment

const quoted = (id: string, ref: string) =>
  ({
    id,
    mimeType: 'image/png',
    data: '',
    size: 0,
    previewUrl: `https://signed.example.test/${id}.png`,
    ...quoteOf(ref),
  }) satisfies ComposerImageAttachment

function setup(images: ComposerImageAttachment[], editing = false) {
  const open = vi.fn<(request: ImageLightboxRequest) => void>()
  wrapper = mount(ComposerImageTray, {
    props: { images, editing },
    global: { provide: { [IMAGE_LIGHTBOX_KEY as symbol]: { open } } },
  })
  return { w: wrapper, open }
}

const tiles = (w: VueWrapper) => w.findAll('[data-testid="composer-image"]')

describe('ComposerImageTray', () => {
  it('lays new uploads and quoted images in one row, in the order they are held', () => {
    const { w } = setup([upload('a'), quoted('q', 'attachment:/n1/0'), upload('c')])
    expect(
      tiles(w).map((tile) => tile.get('[data-testid="composer-image-preview"]').attributes('src'))
    ).toEqual(['blob:a', 'https://signed.example.test/q.png', 'blob:c'])
    expect(w.get('ol').attributes('aria-label')).toBe('待发送图片')
  })

  it('numbers the images 1, 2, 3 only when there are two or more', async () => {
    const { w } = setup([upload('a'), upload('b'), upload('c')])
    expect(w.findAll('[data-testid="composer-image-order"]').map((n) => n.text())).toEqual([
      '1',
      '2',
      '3',
    ])
    await w.setProps({ images: [upload('a')] })
    expect(w.find('[data-testid="composer-image-order"]').exists()).toBe(false)
  })

  it('renders only the image list without instructional hint text, even with multiple images or while editing', async () => {
    const { w } = setup([upload('a'), quoted('q', 'attachment:/n1/0'), upload('c')])
    expect(w.find('[data-testid="composer-image-hint"]').exists()).toBe(false)
    expect(w.get('ol').findAll('li')).toHaveLength(3)
    await w.setProps({ editing: true })
    expect(w.find('[data-testid="composer-image-hint"]').exists()).toBe(false)
  })

  it('marks only quoted images with the quote icon, never a glyph', () => {
    const { w } = setup([upload('a'), quoted('q', 'attachment:/n1/0')])
    const marks = tiles(w).map((tile) => tile.find('[data-testid="composer-image-quote"]'))
    expect(marks.map((mark) => mark.exists())).toEqual([false, true])
    expect(marks[1]!.find('svg[data-icon-library="hugeicons"]').exists()).toBe(true)
    expect(marks[1]!.text()).toBe('')
    expect(marks[1]!.attributes('aria-label')).toBe('引用')
  })

  it('shrinks the cards while editing a sent message', async () => {
    const { w } = setup([upload('a')])
    expect(w.classes()).not.toContain('is-editing')
    await w.setProps({ editing: true })
    expect(w.classes()).toContain('is-editing')
  })

  it('opens the lightbox on the clicked image as a pending image, skipping ones with no preview', async () => {
    const { w, open } = setup([
      upload('a'),
      upload('none', { previewUrl: undefined }),
      quoted('q', 'attachment:/n1/0'),
    ])
    await tiles(w)[2]!.get('[aria-label^="预览"]').trigger('click')
    const request = open.mock.calls[0]![0]
    const items = typeof request.items === 'function' ? request.items() : request.items
    expect(request).toMatchObject({ index: 1, source: 'composer' })
    expect(items.map((item) => item.src)).toEqual(['blob:a', 'https://signed.example.test/q.png'])

    await tiles(w)[1]!.get('[aria-label^="预览"]').trigger('click')
    expect(open).toHaveBeenCalledTimes(1)
  })

  it('removes and moves an image by its id, offering only the moves that exist', async () => {
    const { w } = setup([upload('a'), quoted('q', 'attachment:/n1/0'), upload('c')])
    const [first, middle, last] = tiles(w)
    expect(first!.find('[aria-label^="前移"]').exists()).toBe(false)
    expect(last!.find('[aria-label^="后移"]').exists()).toBe(false)

    await middle!.get('[aria-label^="前移"]').trigger('click')
    await middle!.get('[aria-label^="后移"]').trigger('click')
    await first!.get('[aria-label="移除 a.png"]').trigger('click')
    expect(w.emitted('move')).toEqual([
      ['q', -1],
      ['q', 1],
    ])
    expect(w.emitted('remove')).toEqual([['a']])
  })

  it('offers no reordering for a single image', () => {
    const { w } = setup([upload('a')])
    expect(w.find('[aria-label^="前移"]').exists()).toBe(false)
    expect(w.find('[aria-label^="后移"]').exists()).toBe(false)
    expect(w.find('[aria-label="移除 a.png"]').exists()).toBe(true)
  })

  it('covers an uploading image with its progress, and a failed one with a retry while its bytes remain', async () => {
    const file = new File(['x'], 'b.png', { type: 'image/png' })
    const { w } = setup([
      upload('a', { uploading: true, uploadProgress: 40, file }),
      upload('b', { uploadError: '上传失败', file }),
      upload('c', { uploadError: '原始图片不可用', previewUrl: undefined, url: 'blob:gone' }),
    ])
    const progress = w.get('[role=progressbar]')
    expect(progress.attributes('aria-valuenow')).toBe('40')
    expect(progress.attributes('aria-valuetext')).toBe('上传 40%')
    expect(w.findAll('[aria-label^="重试上传"]')).toHaveLength(1)
    await w.get('[aria-label="重试上传 b.png"]').trigger('click')
    expect(w.emitted('retry')).toEqual([['b']])
  })

  it('renders non-image attachments as file cards with filename, formatted size, and quote badge', () => {
    const { w } = setup([
      {
        id: 'doc-1',
        kind: 'file',
        name: 'quarterly.xlsx',
        mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
        data: '',
        size: 3072,
        s3Key: 'u/1/o/obj_xlsx',
      },
    ])
    const card = w.get('[data-testid="composer-file-card"]')
    expect(card.text()).toContain('quarterly.xlsx')
    expect(card.text()).toContain('3.0 KB')
    expect(w.find('[data-testid="composer-image-preview"]').exists()).toBe(false)
    expect(w.find('[data-testid="composer-image-quote"]').exists()).toBe(true)
  })

  it('omits quote badge on direct File Space images while showing it on conversation-quoted images and all non-image files', () => {
    const { w } = setup([
      {
        id: 'space-file',
        kind: 'file',
        fileId: 'f-1',
        spacePath: 'Documents/spec.md',
        name: 'spec.md',
        mimeType: 'text/markdown',
        data: '',
        size: 1024,
      },
      quoted('q', 'attachment:/n1/0'),
      {
        id: 'space-img',
        fileId: 'f-img',
        spacePath: 'Pictures/arch.png',
        name: 'arch.png',
        mimeType: 'image/png',
        data: '',
        size: 5120,
        previewUrl: '/api/cloud-space/files/f-img/content',
      },
      upload('local'),
    ])
    const items = tiles(w)
    expect(items.map((tile) => tile.find('[data-testid="composer-image-quote"]').exists())).toEqual(
      [true, true, false, false]
    )
    expect(items.map((tile) => tile.get('[data-testid="composer-image-order"]').text())).toEqual([
      '1',
      '2',
      '3',
      '4',
    ])
  })
})
