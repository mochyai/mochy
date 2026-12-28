import { mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import MessageUserImages from './MessageUserImages.vue'
import { IMAGE_LIGHTBOX_KEY, type ImageLightboxRequest } from './imageLightboxContext'
import { quoteOf } from '@/features/chat/utils/imageQuote'
import { quotableAttachmentRef } from '@/features/chat/composables/useImageReference'
import type { ImageAttachment } from '@/features/chat/types'

let wrapper: VueWrapper | undefined
afterEach(() => wrapper?.unmount())

const upload = (name: string): ImageAttachment => ({
  mimeType: 'image/png',
  data: '',
  url: `https://signed.example.test/${name}.png`,
  s3Key: `images/${name}.png`,
  name,
})

const quote = (name: string, ref: string): ImageAttachment => ({
  mimeType: 'image/png',
  data: '',
  url: `https://signed.example.test/${name}.png`,
  name,
  ...quoteOf(ref),
})

function setup(attachments: ImageAttachment[]) {
  const open = vi.fn<(request: ImageLightboxRequest) => void>()
  wrapper = mount(MessageUserImages, {
    props: { attachments, conversationId: 'branch-1' },
    global: { provide: { [IMAGE_LIGHTBOX_KEY as symbol]: { open } } },
  })
  return { w: wrapper, open }
}

const opened = (open: ReturnType<typeof setup>['open']) => {
  const request = open.mock.calls.at(-1)?.[0]
  const items = typeof request?.items === 'function' ? request.items() : request?.items
  return { request, srcs: items?.map((item) => item.src) }
}

const quoteIcons = (w: VueWrapper) => w.findAll('svg[data-icon-library="hugeicons"]')

describe('MessageUserImages', () => {
  it('shows new pictures alone as pictures, numbered 1 and 2 only when there are several', () => {
    const { w } = setup([upload('a'), upload('b')])
    expect(w.findAll('[data-testid="chat-image"]')).toHaveLength(2)
    expect(w.findAll('[data-testid="chat-image-order"]').map((n) => n.text())).toEqual(['1', '2'])
    expect(w.find('[data-testid="sent-quote-strip"]').exists()).toBe(false)
    expect(w.find('[data-testid="sent-ordered-band"]').exists()).toBe(false)

    wrapper?.unmount()
    const single = setup([upload('only')]).w
    expect(single.findAll('[data-testid="chat-image"]')).toHaveLength(1)
    expect(single.find('[data-testid="chat-image-order"]').exists()).toBe(false)
  })

  it('folds quoted pictures alone into one strip that names them and opens the originals', async () => {
    const { w, open } = setup([quote('q1', 'attachment:/n1/0'), quote('q2', 'attachment:/n2/1')])
    const strip = w.get('[data-testid="sent-quote-strip"]')
    expect(strip.text()).toContain('引用 2 张图片')
    expect(strip.text()).toContain('点击查看完整原图')
    expect(w.findAll('[data-testid="sent-quote-thumb"]')).toHaveLength(2)
    expect(w.find('[data-testid="chat-image"]').exists()).toBe(false)
    expect(strip.text()).not.toContain('↩')
    expect(quoteIcons(w).length).toBeGreaterThan(0)

    await w.findAll('[data-testid="sent-quote-thumb"]')[1]!.trigger('click')
    expect(open).toHaveBeenCalledTimes(1)
    const { request, srcs } = opened(open)
    expect(request).toMatchObject({ index: 1, source: 'user', conversationId: 'branch-1' })
    expect(srcs).toEqual([
      'https://signed.example.test/q1.png',
      'https://signed.example.test/q2.png',
    ])

    await strip.trigger('click')
    expect(opened(open).request?.index).toBe(0)
  })

  it('names a single quoted picture in the singular, without a number', () => {
    const { w } = setup([quote('q', 'attachment:/n1/0')])
    expect(w.get('[data-testid="sent-quote-strip"]').text()).toContain('引用图片')
    expect(w.get('[data-testid="sent-quote-strip"]').text()).not.toContain('张')
    expect(w.get('[data-testid="sent-quote-thumb"]').text()).toBe('')
  })

  it('keeps a mix of new and quoted pictures in one ordered row, quoted cells marked, with no layout toggle', async () => {
    const { w, open } = setup([upload('a'), quote('q', 'attachment:/n1/0'), upload('c')])
    const band = w.get('[data-testid="sent-ordered-band"]')
    const cells = band.findAll('[data-testid="sent-band-cell"]')
    expect(cells.map((cell) => cell.get('img').attributes('src'))).toEqual([
      'https://signed.example.test/a.png',
      'https://signed.example.test/q.png',
      'https://signed.example.test/c.png',
    ])
    expect(cells.map((cell) => cell.text().replace(/\s+/g, ''))).toEqual(['1', '2', '3'])
    expect(cells.map((cell) => cell.find('[data-testid="sent-band-quote"]').exists())).toEqual([
      false,
      true,
      false,
    ])
    expect(cells[1]!.get('[data-testid="sent-band-quote"]').attributes('aria-label')).toBe('引用')
    expect(
      cells[1]!.find('[data-testid="sent-band-quote"] svg[data-icon-library="hugeicons"]').exists()
    ).toBe(true)
    expect(cells[1]!.attributes('aria-label')).toBe('查看第 2 张图片（引用）')
    expect(w.text()).not.toMatch(/竖排|单行有序带|↩/)
    expect(w.find('[data-testid="chat-image"]').exists()).toBe(false)
    expect(w.find('[data-testid="sent-quote-strip"]').exists()).toBe(false)

    await cells[2]!.trigger('click')
    expect(opened(open).request).toMatchObject({ index: 2, source: 'user' })
    expect(opened(open).srcs).toHaveLength(3)
  })

  it('shows a placeholder for a quoted picture whose link failed, and still opens it', async () => {
    const { w, open } = setup([quote('q', 'attachment:/n1/0'), upload('b')])
    const first = w.findAll('[data-testid="sent-band-cell"]')[0]!
    await first.get('img').trigger('error')
    expect(first.find('img').exists()).toBe(false)
    await first.trigger('click')
    expect(opened(open).request?.index).toBe(0)
  })

  it('shows a placeholder at once, never an empty data: link, for a picture with no link or bytes', async () => {
    const { w, open } = setup([{ ...quote('q', 'attachment:/n1/0'), url: undefined }, upload('b')])
    const first = w.findAll('[data-testid="sent-band-cell"]')[0]!
    expect(first.find('img').exists()).toBe(false)
    // The lightbox gets no link either, so it offers to refresh instead of showing nothing.
    await first.trigger('click')
    expect(opened(open).srcs?.[0]).toBe('')
  })

  it('lets a quote just sent, not yet named by its own node, be quoted again from the lightbox', async () => {
    const { w, open } = setup([quote('q', 'attachment:/n1/0'), upload('b')])
    await w.findAll('[data-testid="sent-band-cell"]')[0]!.trigger('click')
    const request = open.mock.calls.at(-1)?.[0]
    const items = typeof request?.items === 'function' ? request.items() : request?.items
    expect(quotableAttachmentRef(items?.[0])).toBe('attachment:/n1/0')
  })

  it('treats a re-sent upload without a quote reference as a new picture', () => {
    const { w } = setup([{ ...upload('a'), ref: 'attachment:/u1/0' }])
    expect(w.findAll('[data-testid="chat-image"]')).toHaveLength(1)
    expect(w.find('[data-testid="sent-quote-strip"]').exists()).toBe(false)
  })

  it('renders non-image attachments as file cards and calm placeholders when deleted', () => {
    const { w } = setup([
      {
        kind: 'file',
        name: 'budget.xlsx',
        mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
        data: '',
        size: 4096,
        ref: 'attachment:/u2/0',
      },
      {
        kind: 'file',
        name: 'removed.pdf',
        mimeType: 'application/pdf',
        data: '',
        deleted: true,
      },
    ])
    const card = w.get('[data-testid="chat-file-card"]')
    expect(card.text()).toContain('budget.xlsx')
    expect(card.text()).toContain('4.0 KB')
    expect(card.find('[data-testid="chat-file-quote"]').exists()).toBe(true)
    expect(w.get('[data-testid="chat-file-deleted"]').text()).toContain('[附件已删除]')
    expect(
      w.find('[data-testid="chat-file-deleted"] [data-testid="chat-file-quote"]').exists()
    ).toBe(false)
  })
})
