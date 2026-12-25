import { mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { defineComponent, h, type Component } from 'vue'
import ToolCallBubble from '../toolCall/ToolCallBubble.vue'
import ToolCallFileGroupBubble from '../toolCall/ToolCallFileGroupBubble.vue'
import ToolCallReadFileView from '../toolCall/ToolCallReadFileView.vue'
import ToolSourceCall from '@/components/tool-source/ToolSourceCall.vue'
import type { Message, ToolCallState } from '@/features/chat/types'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import { provideToolImageRepeats } from './turnToolImageDedup'

const picture = (name: string, originKey: string, sourceRef?: string): MessageImageItem => ({
  src: `https://signed.example.test/${name}.png`,
  ref: `attachment:/${name}/0`,
  originKey,
  ...(sourceRef ? { sourceRef } : {}),
})

const generatedKey = 'key:images/generated/a.png'
const generated = picture('gen', generatedKey)
const other = picture('gen2', 'key:images/generated/b.png')
// A Read of the generated attachment: a scaled copy that names its original.
const readCopy = picture('read', generatedKey, generated.ref)

const generate = (items: MessageImageItem[], requested = items.length): ToolCallState => ({
  id: 'gen',
  name: 'generate_image',
  status: 'done',
  args: JSON.stringify({ prompt: 'a lake' }),
  result: JSON.stringify({ ok: true }),
  imageItems: items,
  meta: { imageGen: { model: 'gpt-image', requested_count: requested } },
})

const readOf = (id: string, items: MessageImageItem[]): ToolCallState => ({
  id,
  name: 'Read',
  status: 'done',
  args: { file_path: 'attachment:/gen/0' },
  result: 'Read image: attachment:/gen/0',
  imageItems: items,
})

const turn = (...calls: ToolCallState[][]): Message[] => [
  { id: 'u1', conversationId: 'c', role: 'user', content: 'draw', timestamp: 1 },
  ...calls.map((tool_calls, i) => ({
    id: `a${i}`,
    conversationId: 'c',
    role: 'assistant' as const,
    content: '',
    timestamp: 2 + i,
    tool_calls,
  })),
]

let wrapper: VueWrapper | undefined
beforeEach(() => setActivePinia(createPinia()))
afterEach(() => {
  wrapper?.unmount()
  document.body.innerHTML = ''
})

function mountIn(messages: Message[], view: Component, props: Record<string, unknown>) {
  wrapper = mount(
    defineComponent({
      setup() {
        provideToolImageRepeats(() => messages)
        return () => h(view, props)
      },
    }),
    { attachTo: document.body }
  )
  return wrapper
}

const thumbnails = (root: Element | undefined) =>
  [...(root?.querySelectorAll<HTMLImageElement>('.generated-image') ?? [])].map((img) =>
    img.getAttribute('src')
  )
const repeatedLine = (root: Element | undefined) =>
  !!root?.querySelector('[data-testid="tool-image-repeated"]')
const rowsOf = (w: VueWrapper) => w.findAll('[data-tool-ids]').map((row) => row.element)

describe('a tool showing a picture its turn already showed', () => {
  it('keeps the thumbnail on the first tool', () => {
    const gen = generate([generated])
    const w = mountIn(turn([gen], [readOf('r1', [readCopy])]), ToolCallBubble, { toolCall: gen })
    expect(w.find('[data-testid="chat-image-list"] img').attributes('src')).toBe(generated.src)
    expect(w.find('[data-testid="tool-image-repeated"]').exists()).toBe(false)
  })

  it('folds the later Read to one grey line and still opens details to the full image', async () => {
    const read = readOf('r1', [readCopy])
    const w = mountIn(turn([generate([generated])], [read]), ToolCallBubble, { toolCall: read })
    const inline = w.get('[data-testid="tool-image-repeated"]').element.parentElement!
    expect(thumbnails(inline)).toEqual([])
    expect(w.get('[data-testid="tool-image-repeated"]').text()).toBe('图片已在上方显示')

    const full = w.get('[data-testid="tool-images-full"]')
    expect(full.isVisible()).toBe(false)
    await w.get('button.tool-disclosure').trigger('click')
    expect(full.isVisible()).toBe(true)
    expect(thumbnails(full.element)).toEqual([readCopy.src])
  })

  it('names the Read as an image read, with no text preview, even when its picture is folded', () => {
    const read = readOf('r1', [readCopy])
    const w = mountIn(turn([generate([generated])], [read]), ToolCallBubble, { toolCall: read })
    expect(w.getComponent(ToolCallReadFileView).props('hasImages')).toBe(true)
  })

  it('shows a Read in full in its own turn', () => {
    const read = readOf('r1', [readCopy])
    const messages = [...turn([generate([generated])]), ...turn([read])]
    const w = mountIn(messages, ToolCallBubble, { toolCall: read })
    expect(thumbnails(w.element)).toEqual([readCopy.src])
    expect(w.find('[data-testid="tool-image-repeated"]').exists()).toBe(false)
    expect(w.find('button.tool-disclosure').exists()).toBe(false)
  })

  it('counts every image a call made, not only those it shows', () => {
    // A picture of the batch already shown above stays out of the list but not the count.
    const gen = generate([generated, other], 2)
    const w = mountIn(turn([readOf('r0', [generated])], [gen]), ToolCallBubble, { toolCall: gen })
    const list = w.get('[data-testid="chat-image-list"]')
    expect(list.findAll('img').map((img) => img.attributes('src'))).toEqual([other.src])
    expect(w.text()).not.toContain('实际生成')
  })
})

describe('a group of Reads', () => {
  const first = readOf('r1', [readCopy])
  const second = readOf('r2', [readCopy])
  const messages = turn([first, second])

  it('folds a repeated row to one grey line', () => {
    const w = mountIn(messages, ToolCallFileGroupBubble, {
      kind: 'read',
      toolCalls: [first, second],
      autoDetails: 'expanded',
      autoExpandedToolIds: new Set(['r1']),
    })
    const rows = rowsOf(w)
    expect(thumbnails(rows[0])).toEqual([readCopy.src])
    expect(thumbnails(rows[1])).toEqual([])
    expect(repeatedLine(rows[1])).toBe(true)
    expect(w.findAllComponents(ToolCallReadFileView).map((v) => v.props('hasImages'))).toEqual([
      true,
      true,
    ])
  })

  it('shows the full picture in a row whose file details are open', () => {
    const w = mountIn(messages, ToolCallFileGroupBubble, {
      kind: 'read',
      toolCalls: [first, second],
      autoDetails: 'expanded',
      autoExpandedToolIds: new Set(['r2']),
    })
    const rows = rowsOf(w)
    expect(thumbnails(rows[1])).toEqual([readCopy.src])
    expect(repeatedLine(rows[1])).toBe(false)
  })
})

describe('the tool source', () => {
  it('shows every image, repeated or not', () => {
    const read = readOf('r1', [readCopy])
    const w = mountIn(turn([generate([generated])], [read]), ToolSourceCall, { call: read })
    expect(thumbnails(w.element)).toEqual([readCopy.src])
    expect(w.find('[data-testid="tool-image-repeated"]').exists()).toBe(false)
  })
})
