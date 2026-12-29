import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { ref } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ChatCard from './ChatCard.vue'
import { useToolSourceStore } from '@/features/chat/stores/toolSourceStore'
import type { Message } from '@/features/chat/types'
import { useFilePreviewStore } from '@/features/file-preview'
import type { CloudFile } from '@/features/cloud-space'
import { notifyAccountReset } from '@/shared/lib/accountReset'
import { useCapabilitiesStore } from '@/shared/stores/capabilitiesStore'
import { COMPOSER_FILE_QUOTE_KEY } from './image/composerFileQuote'
import type { SpacePickedAttachment } from './image/useComposerAttachments'
import { RESOLVE_DEBOUNCE_MS } from './messageBubble/useMarkdownAttachments'
import { LONG_PRESS_MS } from './messageMenu/useMessageMenuTrigger'
import { closeMessageMenu, menuActions, openMessageMenu } from '@/test/messageMenu'

const spaceApi = vi.hoisted(() => ({
  resolveCloudSpacePaths: vi.fn<() => Promise<Record<string, CloudFile>>>(),
}))

vi.mock('@/features/cloud-space', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/features/cloud-space')>()
  return {
    ...actual,
    resolveCloudSpacePaths: spaceApi.resolveCloudSpacePaths,
  }
})

vi.mock('@/features/chat/composables/useModelManagement', () => ({
  useModelManagement: () => ({ models: ref([]), getModelById: () => undefined }),
}))
vi.mock('@/features/agent', () => ({
  useAgentManagement: () => ({ agents: ref([]) }),
}))
vi.mock('@/shared/composables/useTheme', () => ({
  useTheme: () => ({ isDark: ref(false) }),
}))

// Markdown as HTML, so a bubble can hold a link.
const mdPreviewStub = { props: ['modelValue'], template: '<div v-html="modelValue" />' }
// The composer an edit opens: it takes the message.
const ChatInputStub = {
  name: 'ChatInput',
  props: { editing: Boolean },
  setup: () => ({ setText: () => {}, focus: () => {} }),
  template: '<div />',
}

const msg = (id: string, role: Message['role'], extra: Partial<Message> = {}): Message => ({
  id,
  conversationId: 'c',
  role,
  content: `${role} ${id}`,
  timestamp: 1,
  status: 'sent',
  ...extra,
})

let wrapper: VueWrapper | undefined
const writeText = vi.fn<(text: string) => Promise<void>>()
beforeEach(() => {
  notifyAccountReset()
  spaceApi.resolveCloudSpacePaths.mockReset().mockResolvedValue({})
  writeText.mockResolvedValue(undefined)
  // jsdom lays nothing out, so it has no lines to move by: the selection stays put.
  Selection.prototype.modify ??= () => {}
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText },
  })
})
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  notifyAccountReset()
  document.getSelection()?.removeAllRanges()
  vi.useRealTimers()
})

function setup(
  messages: Message[],
  props: Record<string, unknown> = {},
  { teleport = false, provide = {} }: { teleport?: boolean; provide?: Record<symbol, unknown> } = {}
) {
  const pinia = createPinia()
  setActivePinia(pinia)
  wrapper = mount(ChatCard, {
    attachTo: document.body,
    props: { messages, conversationId: 'c', isStreaming: false, ...props },
    global: {
      plugins: [pinia],
      provide,
      stubs: {
        MdPreview: mdPreviewStub,
        ChatInput: ChatInputStub,
        ModelAvatar: true,
        // The stub mounts its content again on each update, which loses focus.
        ...(teleport ? { Teleport: false } : {}),
      },
    },
  })
  return wrapper
}

const surface = (w: VueWrapper, id: string, kind?: string) =>
  w.get<HTMLElement>(
    `.chat-share-message-row[data-message-id="${id}"] [data-message-surface${kind ? `="${kind}"` : ''}]`
  ).element
const menu = (w: VueWrapper) => w.find('.message-menu')
const item = (w: VueWrapper, action: string) => w.get(`.message-menu [data-action="${action}"]`)

// jsdom has no PointerEvent and its MouseEvent fields are getters: set what is read.
function fire(target: EventTarget, type: string, fields: Record<string, unknown> = {}) {
  const event = new Event(type, { bubbles: true, cancelable: true })
  for (const [key, value] of Object.entries({ clientX: 0, clientY: 0, ...fields }))
    Object.defineProperty(event, key, { value })
  target.dispatchEvent(event)
  return event
}
const touch = { pointerType: 'touch', pointerId: 7, isPrimary: true, button: 0 }
const rightClick = (target: EventTarget, fields: Record<string, unknown> = {}) => {
  fire(target, 'pointerdown', { pointerType: 'mouse', button: 2, ...fields })
  return fire(target, 'contextmenu', { button: 2, ...fields })
}
async function longPress(target: EventTarget, x = 100, y = 100) {
  fire(target, 'pointerdown', { ...touch, clientX: x, clientY: y })
  await vi.advanceTimersByTimeAsync(LONG_PRESS_MS)
  await flushPromises()
}
// How many times the bubble has gone down or come up since this was called.
function sunkChanges(target: HTMLElement) {
  let count = 0
  const observer = new MutationObserver((records) => (count += records.length))
  observer.observe(target, { attributeFilter: ['data-sunk'] })
  return () => (count += observer.takeRecords().length)
}
const selectText = (node: Node) => {
  const range = document.createRange()
  range.selectNodeContents(node)
  document.getSelection()!.removeAllRanges()
  document.getSelection()!.addRange(range)
}

describe('message menu: opening', () => {
  it('a right click on a user bubble lists copy, edit and multiselect, without the browser menu', async () => {
    const w = setup([msg('u1', 'user'), msg('a1', 'assistant')])
    const event = rightClick(surface(w, 'u1'), { clientX: 0, clientY: 0 })
    await flushPromises()
    expect(event.defaultPrevented).toBe(true)
    expect(menu(w).classes()).toContain('message-menu--pointer')
    expect(menuActions(w)).toEqual(['copy', 'edit', 'share'])
  })

  it('a right click on a finished reply offers retry; the reply still being written does not', async () => {
    const w = setup(
      [
        msg('u1', 'user'),
        msg('a1', 'assistant'),
        msg('u2', 'user'),
        msg('a2', 'assistant', { status: 'streaming' }),
      ],
      { isStreaming: true, isRunning: true }
    )
    await openMessageMenu(w, 'a1')
    expect(menuActions(w)).toEqual(['copy', 'retry', 'share'])
    await openMessageMenu(w, 'a2')
    expect(menuActions(w)).toEqual(['copy', 'share'])
  })

  it('a reply finishing while its menu is open offers retry then', async () => {
    const w = setup([msg('u1', 'user'), msg('a1', 'assistant', { status: 'streaming' })], {
      isRunning: true,
    })
    await openMessageMenu(w, 'a1')
    expect(menuActions(w)).not.toContain('retry')
    await w.setProps({ isRunning: false })
    expect(menuActions(w)).toContain('retry')
  })

  it('retry from an earlier bubble of a reply retries the whole reply', async () => {
    const w = setup([
      msg('u1', 'user'),
      msg('a1', 'assistant'),
      msg('a2', 'assistant', { content: '', tool_calls: [] }),
      msg('a3', 'assistant'),
    ])
    await openMessageMenu(w, 'a1')
    await item(w, 'retry').trigger('click')
    expect(w.emitted('regenerate')).toEqual([[{ messageId: 'a3' }]])
  })

  it('text selected in a code block keeps the browser menu; elsewhere in the bubble it does not', async () => {
    const w = setup([
      msg('a1', 'assistant', { content: 'see <pre><code>npm ci</code></pre> then' }),
    ])
    selectText(w.get('code').element)
    const inCode = rightClick(surface(w, 'a1'))
    await flushPromises()
    expect(inCode.defaultPrevented).toBe(false)
    expect(menu(w).exists()).toBe(false)
    selectText(surface(w, 'a1').querySelector('[data-message-text]')!)
    const across = rightClick(surface(w, 'a1'))
    await flushPromises()
    expect(across.defaultPrevented).toBe(true)
    expect(menu(w).exists()).toBe(true)
  })

  it('Shift keeps the browser menu, and so does a link inside a bubble', async () => {
    const w = setup([msg('u1', 'user', { content: '<a href="https://example.com">site</a>' })])
    const shift = rightClick(surface(w, 'u1'), { shiftKey: true })
    const link = rightClick(w.get('a[href]').element)
    await flushPromises()
    for (const event of [shift, link]) expect(event.defaultPrevented).toBe(false)
    expect(menu(w).exists()).toBe(false)
  })

  it('right-clicking an inline file link opens the unified file menu without text selection, while surrounding prose keeps the message menu', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    spaceApi.resolveCloudSpacePaths.mockResolvedValueOnce({
      'Projects/demo/config.json': {
        id: 'enc-cfg',
        file_id: 'f-cfg',
        name: 'config.json',
        path: 'Projects/demo/config.json',
        is_dir: false,
        size: 128,
        content_type: 'application/json',
        created_at: '2026-10-01T00:00:00Z',
      },
    })
    const quoteSpaceFile = vi.fn<(item: SpacePickedAttachment) => void>()
    const w = setup(
      [
        msg('u1', 'user'),
        msg('a1', 'assistant', {
          content:
            '查看 [config.json](space:/Projects/demo/config.json) <a href="#" data-deliverable-ref="space:/Projects/demo/config.json"><span data-deliverable-label="">config.json</span></a> 或编辑',
        }),
      ],
      {},
      {
        provide: {
          [COMPOSER_FILE_QUOTE_KEY as symbol]: {
            canQuote: () => true,
            quoteSpaceFile,
          },
        },
      }
    )
    useCapabilitiesStore().cloudSpace = true
    await flushPromises()
    await vi.advanceTimersByTimeAsync(RESOLVE_DEBOUNCE_MS)
    await flushPromises()

    const link = w.get('a[data-deliverable-ref]').element
    selectText(link)
    const event = rightClick(link)
    await flushPromises()
    expect(event.defaultPrevented).toBe(true)
    expect(document.getSelection()!.isCollapsed).toBe(true)
    expect(menuActions(w)).toEqual(['preview', 'quote', 'download', 'retry', 'share'])

    const openSpy = vi.spyOn(useFilePreviewStore(), 'requestOpen').mockImplementation(() => {})
    await item(w, 'preview').trigger('click')
    await flushPromises()
    expect(openSpy).toHaveBeenCalledWith(
      expect.objectContaining({
        source: 'cloud-space',
        id: 'enc-cfg',
        name: 'config.json',
      })
    )

    rightClick(link)
    await flushPromises()
    await item(w, 'quote').trigger('click')
    await flushPromises()
    expect(quoteSpaceFile).toHaveBeenCalledTimes(1)
    expect(quoteSpaceFile).toHaveBeenCalledWith(
      expect.objectContaining({
        fileId: 'f-cfg',
        name: 'config.json',
        spacePath: 'Projects/demo/config.json',
      })
    )

    rightClick(w.get('[data-message-id="a1"] [data-message-text]').element)
    await flushPromises()
    expect(menuActions(w)).toEqual(['copy', 'retry', 'share'])
  })

  it('a reply that ends on a tool card opens its menu on the card: source, retry, share (no copy)', async () => {
    const w = setup([
      msg('u1', 'user'),
      msg('a1', 'assistant', {
        content: '',
        tool_calls: [{ id: 't1', name: 'exec_command', args: { cmd: 'ls' }, status: 'done' }],
      }),
    ])
    const event = rightClick(w.get('[data-tool-ids="t1"]').element)
    await flushPromises()
    expect(event.defaultPrevented).toBe(true)
    expect(menuActions(w)).toEqual(['source', 'retry', 'share'])
    await item(w, 'source').trigger('click')
    await flushPromises()
    expect(menu(w).exists()).toBe(false)
    expect(useToolSourceStore().request).toMatchObject({
      anchorId: 'a1',
      ids: ['t1'],
      keyboard: false,
    })
  })

  it('targets a single file row inside a file group, or the whole bubble from prose', async () => {
    const w = setup([
      msg('u1', 'user'),
      msg('a1', 'assistant', {
        content: 'done reading',
        tool_calls: [
          { id: 'r1', name: 'Read', args: { file_path: '/a.ts' }, status: 'done', result: '1\ta' },
          { id: 'r2', name: 'Read', args: { file_path: '/b.ts' }, status: 'done', result: '1\tb' },
        ],
      }),
    ])
    rightClick(w.get('[data-tool-ids="r2"]').element)
    await flushPromises()
    expect(menuActions(w)).toEqual(['copy', 'source', 'retry', 'share'])
    await item(w, 'source').trigger('click')
    await flushPromises()
    expect(useToolSourceStore().request?.ids).toEqual(['r2'])

    rightClick(w.get('[data-message-id="a1"] [data-message-text]').element)
    await flushPromises()
    await item(w, 'source').trigger('click')
    await flushPromises()
    expect(useToolSourceStore().request?.ids).toEqual(['r1', 'r2'])
  })

  it('disambiguates duplicate tool call IDs across merged messages by originating messageId', async () => {
    const w = setup([
      msg('u1', 'user'),
      msg('m1', 'assistant', {
        content: '',
        tool_calls: [
          {
            id: 'same',
            name: 'Read',
            args: { file_path: '/first.ts' },
            status: 'done',
            result: '1\tfirst',
          },
        ],
      }),
      msg('m2', 'assistant', {
        content: '',
        tool_calls: [
          {
            id: 'same',
            name: 'Read',
            args: { file_path: '/second.ts' },
            status: 'done',
            result: '1\tsecond',
          },
        ],
      }),
    ])

    rightClick(w.get('[data-tool-message-id="m2"]').element)
    await flushPromises()
    await item(w, 'source').trigger('click')
    await flushPromises()
    expect(useToolSourceStore().request).toMatchObject({
      anchorId: 'm1',
      ids: ['same'],
      targets: [{ id: 'same', messageId: 'm2' }],
    })

    rightClick(w.get('[data-tool-ids="same same"] [data-status]').element)
    await flushPromises()
    await item(w, 'source').trigger('click')
    await flushPromises()
    expect(useToolSourceStore().request).toMatchObject({
      anchorId: 'm1',
      ids: ['same'],
      targets: [
        { id: 'same', messageId: 'm1' },
        { id: 'same', messageId: 'm2' },
      ],
    })
  })

  it('a reply of pictures alone opens its menu on them, with retry', async () => {
    const w = setup([
      msg('u1', 'user'),
      msg('a1', 'assistant', { content: '', images: ['data:image/png;base64,AAAA'] }),
    ])
    rightClick(w.get('[data-message-id="a1"] img').element)
    await flushPromises()
    expect(menuActions(w)).toEqual(['retry', 'share'])
    await item(w, 'retry').trigger('click')
    expect(w.emitted('regenerate')).toEqual([[{ messageId: 'a1' }]])
  })

  it('pictures sent alone open their menu, with edit', async () => {
    const picture = { mimeType: 'image/png', data: '', url: 'blob:picture' }
    const w = setup([msg('u1', 'user', { content: '', attachments: [picture] })])
    rightClick(w.get('[data-message-id="u1"] img').element)
    await flushPromises()
    expect(menuActions(w)).toEqual(['edit', 'share'])
  })

  it('pictures beside text offer copy, which copies the text', async () => {
    const picture = { mimeType: 'image/png', data: '', url: 'blob:picture' }
    const w = setup([msg('u1', 'user', { content: 'look', attachments: [picture] })])
    rightClick(w.get('[data-message-id="u1"] img').element)
    await flushPromises()
    await item(w, 'copy').trigger('click')
    expect(writeText).toHaveBeenCalledWith('look')
  })

  it('nothing opens while sharing or while interaction is blocked', async () => {
    const w = setup([msg('u1', 'user')], { interactionBlocked: true })
    rightClick(surface(w, 'u1'))
    await flushPromises()
    expect(menu(w).exists()).toBe(false)
    await w.setProps({ interactionBlocked: false })
    // Sharing starts from the host's session panel.
    ;(w.vm as unknown as { startShare: () => void }).startShare()
    await flushPromises()
    expect(w.find('[data-message-surface]').exists()).toBe(false)
  })
})

describe('message menu: long press', () => {
  beforeEach(() => vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] }))

  it('a held press opens the touch grid, with select; its release is no tap', async () => {
    const w = setup([msg('u1', 'user')])
    const target = surface(w, 'u1')
    fire(target, 'pointerdown', { ...touch, clientX: 100, clientY: 100 })
    await vi.advanceTimersByTimeAsync(LONG_PRESS_MS - 1)
    expect(menu(w).exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(1)
    await flushPromises()
    expect(menu(w).classes()).toContain('message-menu--touch')
    expect(menuActions(w)).toEqual(['copy', 'select', 'edit', 'share'])
    expect(fire(target, 'touchend').defaultPrevented).toBe(true)
    // A later tap is a tap.
    fire(target, 'pointerdown', { ...touch })
    expect(fire(target, 'touchend').defaultPrevented).toBe(false)
  })

  it('a tap, a scroll, or a press let go or cancelled early neither moves the bubble nor opens its menu', async () => {
    const w = setup([msg('u1', 'user')])
    const target = surface(w, 'u1')
    const changes = sunkChanges(target)
    // A tap.
    fire(target, 'pointerdown', { ...touch })
    await vi.advanceTimersByTimeAsync(80)
    fire(target, 'pointerup', { ...touch })
    // A scroll setting out from the bubble: a press that moves past the slop.
    fire(target, 'pointerdown', { ...touch, clientX: 100, clientY: 100 })
    fire(target, 'pointermove', { ...touch, clientX: 100, clientY: 108 })
    fire(target, 'pointermove', { ...touch, clientX: 100, clientY: 111 })
    await vi.advanceTimersByTimeAsync(LONG_PRESS_MS)
    fire(target, 'pointercancel', { ...touch })
    // Held all but long enough, then let go, or taken over by the browser.
    for (const end of ['pointerup', 'pointercancel']) {
      fire(target, 'pointerdown', { ...touch })
      await vi.advanceTimersByTimeAsync(LONG_PRESS_MS - 1)
      fire(target, end, { ...touch })
      await vi.advanceTimersByTimeAsync(LONG_PRESS_MS)
    }
    await flushPromises()
    expect(changes()).toBe(0)
    expect(menu(w).exists()).toBe(false)
  })

  it('a held bubble goes down only once it is a hold, at once, as the menu opens, and up as the finger lifts', async () => {
    const w = setup([msg('u1', 'user')])
    const target = surface(w, 'u1')
    target.getBoundingClientRect = () =>
      ({ left: 40, top: 300, right: 240, bottom: 340, width: 200, height: 40 }) as DOMRect
    fire(target, 'pointerdown', { ...touch, clientX: 100, clientY: 320 })
    await vi.advanceTimersByTimeAsync(LONG_PRESS_MS - 1)
    expect(target.dataset.sunk).toBeUndefined()
    await vi.advanceTimersByTimeAsync(1)
    // About the point pressed, 8px across its longer side, on the stiffest spring.
    expect(target.dataset.sunk).toBe('')
    expect(target.style.transformOrigin).toBe('60px 20px')
    expect(target.style.getPropertyValue('--sink-scale')).toBe(String(1 - 8 / 200))
    expect(target.style.getPropertyValue('--sink-duration')).toBe('var(--motion-stream-duration)')
    expect(target.style.getPropertyValue('--sink-easing')).toBe('var(--motion-stream)')
    await flushPromises()
    // The strip opens with it (its arrow marks the bubble); the bubble stays down while
    // the finger does, moving or not.
    expect(menu(w).classes()).toContain('message-menu--touch')
    fire(target, 'pointermove', { ...touch, clientX: 100, clientY: 340 })
    expect(target.dataset.sunk).toBe('')
    // Lifted, it comes up on the layout spring; the strip stays.
    fire(target, 'pointerup', { ...touch })
    expect(target.dataset.sunk).toBeUndefined()
    expect(target.style.getPropertyValue('--sink-duration')).toBe('')
    expect(menu(w).classes()).toContain('message-menu--touch')
  })

  it("a press on a tool card's button is the button's: the card neither gives nor opens its menu", async () => {
    const w = setup([
      msg('u1', 'user'),
      msg('a1', 'assistant', {
        content: '',
        tool_calls: [{ id: 't1', name: 'exec_command', args: { cmd: 'ls' }, status: 'done' }],
      }),
    ])
    const card = surface(w, 'a1')
    const button = w.get('[data-tool-ids="t1"] [aria-label="展开工具详情"]').element
    fire(button, 'pointerdown', { ...touch })
    await vi.advanceTimersByTimeAsync(LONG_PRESS_MS)
    await flushPromises()
    expect(card.dataset.sunk).toBeUndefined()
    expect(menu(w).exists()).toBe(false)
    expect(fire(button, 'touchend').defaultPrevented).toBe(false)
    // Elsewhere on the card it is still the card's press.
    await longPress(w.get('[data-tool-ids="t1"]').element)
    expect(menu(w).classes()).toContain('message-menu--touch')
  })

  it('a hold gives a small bubble no more than 4%; the browser taking the touch to scroll lets it up', async () => {
    const w = setup([msg('u1', 'user')])
    const target = surface(w, 'u1')
    target.getBoundingClientRect = () =>
      ({ left: 0, top: 0, right: 60, bottom: 36, width: 60, height: 36 }) as DOMRect
    await longPress(target, 10, 10)
    expect(target.dataset.sunk).toBe('')
    expect(target.style.getPropertyValue('--sink-scale')).toBe('0.96')
    fire(target, 'pointercancel', { ...touch })
    expect(target.dataset.sunk).toBeUndefined()
    expect(menu(w).classes()).toContain('message-menu--touch')
  })

  it('a right click opens at once, with no press, and sinks the bubble about the cursor', async () => {
    const w = setup([msg('u1', 'user')])
    const target = surface(w, 'u1')
    target.getBoundingClientRect = () =>
      ({ left: 40, top: 300, right: 240, bottom: 340, width: 200, height: 40 }) as DOMRect
    rightClick(target, { clientX: 90, clientY: 310 })
    expect(target.dataset.sunk).toBeUndefined()
    await flushPromises()
    // On the layout spring, as it comes back up: no press timing.
    expect(target.dataset.sunk).toBe('')
    expect(target.style.transformOrigin).toBe('50px 10px')
    expect(target.style.getPropertyValue('--sink-scale')).toBe(String(1 - 8 / 200))
    expect(target.style.getPropertyValue('--sink-duration')).toBe('')
    await closeMessageMenu(w)
    expect(target.dataset.sunk).toBeUndefined()
  })

  it("Android's own long press (a touch contextmenu) is kept away; the hold's timer opens the grid", async () => {
    const w = setup([msg('u1', 'user')])
    const target = surface(w, 'u1')
    fire(target, 'pointerdown', { ...touch, clientX: 50, clientY: 60 })
    await vi.advanceTimersByTimeAsync(LONG_PRESS_MS / 2)
    const early = fire(target, 'contextmenu', { pointerType: 'touch', clientX: 50, clientY: 60 })
    await flushPromises()
    expect(early.defaultPrevented).toBe(true)
    expect(menu(w).exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(LONG_PRESS_MS / 2)
    await flushPromises()
    expect(menu(w).classes()).toContain('message-menu--touch')
    const late = fire(target, 'contextmenu', { pointerType: 'touch', clientX: 50, clientY: 60 })
    expect(late.defaultPrevented).toBe(true)
    expect(w.findAll('.message-menu')).toHaveLength(1)
  })

  it('an item acts on a touch released over it, not one slid off it', async () => {
    const w = setup([msg('u1', 'user')])
    await longPress(surface(w, 'u1'))
    const edit = item(w, 'edit').element
    edit.getBoundingClientRect = () => ({ left: 0, top: 0, right: 64, bottom: 64 }) as DOMRect
    const off = fire(edit, 'touchend', { changedTouches: [{ clientX: 100, clientY: 10 }] })
    expect(off.defaultPrevented).toBe(true)
    expect(w.find('[data-testid="message-menu-backdrop"]').exists()).toBe(true)
    fire(edit, 'touchend', { changedTouches: [{ clientX: 10, clientY: 10 }] })
    await flushPromises()
    expect(menu(w).exists()).toBe(false)
    expect(w.findAllComponents({ name: 'ChatInput' }).some((c) => c.props('editing'))).toBe(true)
  })

  it('select text selects in place, until the selection leaves the bubble', async () => {
    const w = setup([msg('u1', 'user', { content: 'hold me' })])
    const target = surface(w, 'u1')
    await longPress(target)
    await item(w, 'select').trigger('click')
    await flushPromises()
    expect(target.dataset.selecting).toBe('')
    // jsdom cannot say what is under the finger: the first word, never the whole text.
    expect(document.getSelection()!.toString()).toBe('hold')
    // A press on the selected bubble adjusts the selection; it opens no menu.
    await longPress(target)
    expect(menu(w).exists()).toBe(false)
    await vi.advanceTimersByTimeAsync(0)
    document.getSelection()!.removeAllRanges()
    document.dispatchEvent(new Event('selectionchange'))
    expect(target.dataset.selecting).toBeUndefined()
  })

  it('select text starts at the word under the finger in a one-line message', async () => {
    const w = setup([msg('u1', 'user', { content: 'hold me tight' })])
    const target = surface(w, 'u1')
    const words = w.get('[data-message-id="u1"] [data-message-text]').element
    const node = words.querySelector('div')!.firstChild as Text
    // Under the finger: the "m" of "me" (no layout here, so no lines either).
    const caret = vi.fn(() => {
      const range = document.createRange()
      range.setStart(node, 5)
      return range
    })
    Object.defineProperty(document, 'caretRangeFromPoint', { configurable: true, value: caret })
    try {
      await longPress(target, 120, 420)
      await item(w, 'select').trigger('click')
      await flushPromises()
      expect(document.getSelection()!.toString()).toBe('me')
      // The menu was out of the way of the hit test: it is the text under the finger.
      expect(caret).toHaveBeenCalledTimes(1)
    } finally {
      delete (document as Partial<Document>).caretRangeFromPoint
    }
  })

  it('a press between words selects the word after it; Chinese is segmented too', async () => {
    const w = setup([msg('u1', 'user', { content: '部署成功了' })])
    const node = w.get('[data-message-id="u1"] [data-message-text] div').element.firstChild as Text
    Object.defineProperty(document, 'caretRangeFromPoint', {
      configurable: true,
      value: () => {
        const range = document.createRange()
        range.setStart(node, 0)
        return range
      },
    })
    try {
      await longPress(surface(w, 'u1'))
      await item(w, 'select').trigger('click')
      await flushPromises()
      const selected = document.getSelection()!.toString()
      expect(selected.length).toBeGreaterThan(0)
      expect(selected.length).toBeLessThan('部署成功了'.length)
      expect('部署成功了'.startsWith(selected)).toBe(true)
    } finally {
      delete (document as Partial<Document>).caretRangeFromPoint
    }
  })

  it('the point pressed moves with its row: a scroll while open still selects under the finger', async () => {
    const w = setup([msg('u1', 'user', { content: 'hold me tight' })])
    const target = surface(w, 'u1')
    const text = w.get<HTMLElement>('[data-message-id="u1"] [data-message-text]').element
    let top = 400
    const box = (h: number) =>
      ({ left: 40, right: 300, top, bottom: top + h, width: 260, height: h }) as DOMRect
    target.closest<HTMLElement>('[data-message-id]')!.getBoundingClientRect = () => box(60)
    text.getBoundingClientRect = () => box(60)
    const caret = vi.fn(() => null)
    Object.defineProperty(document, 'caretRangeFromPoint', { configurable: true, value: caret })
    try {
      await longPress(target, 120, 430)
      top = 300
      w.get('[data-keyboard-scroll]').element.dispatchEvent(new Event('scroll'))
      await flushPromises()
      await item(w, 'select').trigger('click')
      await flushPromises()
      expect(caret).toHaveBeenCalledWith(120, 330)
    } finally {
      delete (document as Partial<Document>).caretRangeFromPoint
    }
  })

  it('text covered at the point (the title bar over it) selects its first word', async () => {
    const w = setup([msg('u1', 'user', { content: 'hold me tight' })])
    Object.defineProperty(document, 'caretRangeFromPoint', {
      configurable: true,
      value: () => {
        const range = document.createRange()
        range.setStart(document.body, 0)
        return range
      },
    })
    try {
      await longPress(surface(w, 'u1'))
      await item(w, 'select').trigger('click')
      await flushPromises()
      expect(document.getSelection()!.toString()).toBe('hold')
    } finally {
      delete (document as Partial<Document>).caretRangeFromPoint
    }
  })

  it('select text from the pictures of a message selects its text', async () => {
    const picture = { mimeType: 'image/png', data: '', url: 'blob:picture' }
    const w = setup([msg('u1', 'user', { content: 'caption', attachments: [picture] })])
    await longPress(w.get('[data-message-id="u1"] img').element)
    await item(w, 'select').trigger('click')
    await flushPromises()
    expect(document.getSelection()!.toString()).toBe('caption')
    expect(w.get('[data-message-id="u1"] [data-selecting]').text()).toBe('caption')
  })
})

describe('message menu: actions', () => {
  it('copy copies the message as written and closes, saying so', async () => {
    const w = setup([msg('u1', 'user', { content: '**bold** text' })])
    await openMessageMenu(w, 'u1')
    await item(w, 'copy').trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith('**bold** text')
    expect(menu(w).exists()).toBe(false)
    const notice = w.get('[data-testid="message-copy-result"]')
    expect(notice.text()).toBe('已复制')
    expect(notice.attributes('role')).toBe('status')
    expect(notice.classes()).toContain('chat-notice--success')
  })

  it('the 已复制 pill goes after a moment', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    const w = setup([msg('u1', 'user')])
    await openMessageMenu(w, 'u1')
    await item(w, 'copy').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="message-copy-result"]').exists()).toBe(true)
    await vi.advanceTimersByTimeAsync(1499)
    expect(w.get('[data-testid="message-copy-result"]').classes()).not.toContain(
      'connection-banner-leave-active'
    )
    await vi.advanceTimersByTimeAsync(1)
    // Leaving (jsdom runs no transition to its end).
    expect(w.get('[data-testid="message-copy-result"]').classes()).toContain(
      'connection-banner-leave-active'
    )
  })

  it('copy copies the selection the bubble held when its menu opened', async () => {
    const w = setup([msg('u1', 'user', { content: 'one <b>two</b> three' })])
    selectText(w.get('b').element)
    rightClick(surface(w, 'u1'))
    await flushPromises()
    await item(w, 'copy').trigger('click')
    expect(writeText).toHaveBeenCalledWith('two')
  })

  it('a word the right click itself selected is not the selection: the whole message is copied', async () => {
    const w = setup([msg('u1', 'user', { content: 'one <b>two</b> three' })])
    const target = surface(w, 'u1')
    fire(target, 'pointerdown', { pointerType: 'mouse', button: 2 })
    selectText(w.get('b').element) // macOS selects the word under the pointer
    fire(target, 'contextmenu', { button: 2 })
    await flushPromises()
    expect(document.getSelection()!.isCollapsed).toBe(true)
    await item(w, 'copy').trigger('click')
    expect(writeText).toHaveBeenCalledWith('one <b>two</b> three')
  })

  it("an errored reply's menu copies what it wrote, and offers retry", async () => {
    const w = setup([
      msg('u1', 'user'),
      msg('a1', 'assistant', { content: '写到一半', status: 'error', errorText: 'Error: 超时' }),
    ])
    await openMessageMenu(w, 'a1', 'assistant')
    expect(menuActions(w)).toEqual(['copy', 'retry', 'share'])
    await item(w, 'copy').trigger('click')
    expect(writeText).toHaveBeenCalledWith('写到一半')
  })

  it('a copy that fails says so in the same pill, in red', async () => {
    writeText.mockRejectedValue(new Error('denied'))
    const w = setup([msg('u1', 'user')])
    await openMessageMenu(w, 'u1')
    await item(w, 'copy').trigger('click')
    await flushPromises()
    expect(menu(w).exists()).toBe(false)
    const notice = w.get('[data-testid="message-copy-result"]')
    expect(notice.text()).toBe('复制失败')
    expect(notice.attributes('role')).toBe('alert')
    expect(notice.classes()).not.toContain('chat-notice--success')
  })

  it('no clipboard (an http page) is a failed copy', async () => {
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    const w = setup([msg('u1', 'user')])
    await openMessageMenu(w, 'u1')
    await item(w, 'copy').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid="message-copy-result"]').text()).toBe('复制失败')
  })

  it('edit opens the composer on the message', async () => {
    const w = setup([msg('u1', 'user'), msg('a1', 'assistant')])
    await openMessageMenu(w, 'u1')
    await item(w, 'edit').trigger('click')
    await flushPromises()
    const editor = w.findAllComponents({ name: 'ChatInput' }).find((c) => c.props('editing'))
    expect(editor).toBeDefined()
    expect(menu(w).exists()).toBe(false)
  })

  it('multiselect opens the share preview with that message alone chosen', async () => {
    const w = setup([msg('u1', 'user'), msg('a1', 'assistant'), msg('u2', 'user')])
    await openMessageMenu(w, 'a1')
    await item(w, 'share').trigger('click')
    await flushPromises()
    const chosen = w
      .findAll('.chat-share-message-row[data-share-selected="true"]')
      .map((row) => row.attributes('data-message-id'))
    expect(chosen).toEqual(['a1'])
    expect(menu(w).exists()).toBe(false)
  })
})

describe('message menu: the ⋯ beside a bubble, for a mouse', () => {
  const hoverPointer = (matches: boolean) =>
    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      writable: true,
      value: (query: string) => ({
        matches: matches && query.includes('hover: hover'),
        media: query,
        addEventListener: () => {},
        removeEventListener: () => {},
      }),
    })
  // Size changes reported to the observers watching their target, as the browser does.
  let observers: { callback: ResizeObserverCallback; targets: Element[] }[]
  const resized = (target: Element) => {
    for (const { callback, targets } of observers)
      if (targets.includes(target)) callback([], {} as ResizeObserver)
  }
  beforeEach(() => {
    hoverPointer(true)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    observers = []
    vi.stubGlobal(
      'ResizeObserver',
      class {
        targets: Element[] = []
        constructor(callback: ResizeObserverCallback) {
          observers.push({ callback, targets: this.targets })
        }
        observe(target: Element) {
          this.targets.push(target)
        }
        unobserve() {}
        disconnect() {
          this.targets.length = 0
        }
      }
    )
  })
  afterEach(() => vi.unstubAllGlobals())
  const rect = (el: HTMLElement, left: number, top: number, width: number, height: number) =>
    (el.getBoundingClientRect = () =>
      ({ left, top, width, height, right: left + width, bottom: top + height }) as DOMRect)
  // The one shown, not one still fading out (jsdom ends no transition).
  const handle = (w: VueWrapper) =>
    w.find('[data-testid="message-menu-handle"]:not(.message-menu-handle-leave-active)')
  const mouse = { pointerType: 'mouse', pointerId: 1, isPrimary: true, button: 0 }
  const layer = (w: VueWrapper) => w.get<HTMLElement>('.message-menu-handle-layer').element
  // jsdom lays nothing out: the list, its content (scrolled 50 down, so its top is above
  // the list's) and the two bubbles get boxes.
  async function layOut(w: VueWrapper) {
    // The list's ref reaches the handle on the render after mount.
    await flushPromises()
    rect(w.get<HTMLElement>('[data-keyboard-scroll]').element, 0, 0, 800, 600)
    if (w.find('.message-menu-handle-layer').exists()) rect(layer(w), 24, -50, 752, 1000)
    rect(surface(w, 'u1'), 500, 100, 200, 40)
    if (w.find('[data-message-id="a1"]').exists()) rect(surface(w, 'a1'), 40, 200, 300, 60)
  }
  const hover = async (target: HTMLElement) => {
    fire(target, 'pointerover', mouse)
    await flushPromises()
  }

  it('shows beside the bubble pointed at, on its far side, at its bottom', async () => {
    const w = setup([msg('u1', 'user'), msg('a1', 'assistant')])
    await layOut(w)
    await hover(surface(w, 'u1'))
    // Left of a user bubble: 500 - 4 - 24; its bottom 140 - 24. Both from the content's
    // corner (24, -50).
    expect(handle(w).attributes('style')).toContain('left: 448px')
    expect(handle(w).attributes('style')).toContain('top: 166px')
    await hover(surface(w, 'a1'))
    // Right of a reply: 340 + 4.
    expect(handle(w).attributes('style')).toContain('left: 320px')
    expect(handle(w).attributes('style')).toContain('top: 286px')
  })

  it('lies in the content, at its bubble bottom, under the header and the composer', async () => {
    const w = setup([msg('u1', 'user'), msg('a1', 'assistant')])
    await layOut(w)
    // In the list's content with the bubbles, not over the page: what floats over the
    // list covers it as it does them, and it scrolls with them.
    rect(surface(w, 'a1'), 40, 400, 300, 120)
    await hover(surface(w, 'a1'))
    expect(w.get('[data-keyboard-content]').element.contains(handle(w).element)).toBe(true)
    // Its bubble's bottom under the composer: there still, held to no edge (520 - 24 + 50).
    expect(handle(w).attributes('style')).toContain('top: 546px')
    // Rows above it grow: placed again with its bubble.
    rect(surface(w, 'a1'), 40, 460, 300, 120)
    resized(layer(w))
    await flushPromises()
    expect(handle(w).attributes('style')).toContain('top: 606px')
    // So does the reply streaming in.
    rect(surface(w, 'a1'), 40, 460, 300, 180)
    resized(surface(w, 'a1'))
    await flushPromises()
    expect(handle(w).attributes('style')).toContain('top: 666px')
  })

  it('opens the same menu as a right click, below itself, and steps aside while it is open', async () => {
    const w = setup([msg('u1', 'user'), msg('a1', 'assistant')])
    await layOut(w)
    await hover(surface(w, 'a1'))
    rect(handle(w).element as HTMLElement, 344, 236, 24, 24)
    await handle(w).trigger('click')
    await flushPromises()
    expect(menu(w).classes()).toContain('message-menu--pointer')
    expect(menuActions(w)).toEqual(['copy', 'retry', 'share'])
    // The bubble sinks about its edge nearest the handle (the point is outside it).
    expect(surface(w, 'a1').dataset.sunk).toBe('')
    expect(surface(w, 'a1').style.transformOrigin).toBe('300px 60px')
    expect(handle(w).exists()).toBe(false)
    await closeMessageMenu(w)
    expect(handle(w).exists()).toBe(true)
  })

  it('stays while the pointer crosses to it, and goes once it has left both', async () => {
    const w = setup([msg('u1', 'user')])
    await layOut(w)
    await hover(surface(w, 'u1'))
    const row = surface(w, 'u1').closest<HTMLElement>('[data-message-id]')!
    fire(row, 'pointerover', mouse)
    await vi.advanceTimersByTimeAsync(100)
    fire(handle(w).element, 'pointerover', mouse)
    await vi.advanceTimersByTimeAsync(500)
    expect(handle(w).exists()).toBe(true)
    fire(document.body, 'pointerover', mouse)
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    expect(handle(w).exists()).toBe(false)
  })

  it('is not there for a touch, while sharing, or without a mouse that hovers', async () => {
    const w = setup([msg('u1', 'user')])
    await layOut(w)
    fire(surface(w, 'u1'), 'pointerover', { ...mouse, pointerType: 'touch' })
    await flushPromises()
    expect(handle(w).exists()).toBe(false)
    await w.setProps({ interactionBlocked: true })
    await hover(surface(w, 'u1'))
    expect(handle(w).exists()).toBe(false)
    wrapper?.unmount()
    hoverPointer(false)
    const touchOnly = setup([msg('u1', 'user')])
    await layOut(touchOnly)
    await hover(surface(touchOnly, 'u1'))
    expect(handle(touchOnly).exists()).toBe(false)
  })
})

describe('message menu: the bubble it is open on', () => {
  it('a right click keeps it sunk while its menu is open, and only that one', async () => {
    const w = setup([msg('u1', 'user'), msg('a1', 'assistant')])
    const user = surface(w, 'u1')
    const reply = surface(w, 'a1')
    await openMessageMenu(w, 'u1')
    expect(user.dataset.sunk).toBe('')
    await openMessageMenu(w, 'a1')
    expect(user.dataset.sunk).toBeUndefined()
    expect(reply.dataset.sunk).toBe('')
    await closeMessageMenu(w)
    expect(reply.dataset.sunk).toBeUndefined()
  })

  it('the menu grows from the cursor; the strip from its arrow', async () => {
    const w = setup([msg('u1', 'user')])
    const target = surface(w, 'u1')
    rightClick(target, { clientX: 120, clientY: 410 })
    await flushPromises()
    const panel = () => w.get<HTMLElement>('.message-menu').element
    const left = parseFloat(panel().style.left)
    const top = parseFloat(panel().style.top)
    expect(panel().style.transformOrigin).toBe(`${120 - left}px ${410 - top}px`)
    await closeMessageMenu(w)
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await longPress(target, 120, 420)
    expect(panel().style.transformOrigin).toMatch(/^\d+(\.\d+)?px 100%$/)
  })
})

describe('message menu: closing and following', () => {
  it('closes on a click outside, a right click outside, and Escape', async () => {
    const w = setup([msg('u1', 'user')])
    await openMessageMenu(w, 'u1')
    await closeMessageMenu(w)
    expect(menu(w).exists()).toBe(false)
    await openMessageMenu(w, 'u1')
    const outside = fire(w.get('[data-testid="message-menu-backdrop"]').element, 'contextmenu')
    await flushPromises()
    expect(outside.defaultPrevented).toBe(true)
    expect(menu(w).exists()).toBe(false)
    await openMessageMenu(w, 'u1')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(menu(w).exists()).toBe(false)
  })

  it('closes when its message goes or the conversation changes', async () => {
    const w = setup([msg('u1', 'user'), msg('u2', 'user')])
    await openMessageMenu(w, 'u2')
    await w.setProps({ messages: [msg('u1', 'user')] })
    expect(menu(w).exists()).toBe(false)
    await openMessageMenu(w, 'u1')
    await w.setProps({ conversationId: 'other' })
    expect(menu(w).exists()).toBe(false)
  })

  it('opens above the point pressed and moves with its bubble as the list scrolls', async () => {
    const w = setup([msg('u1', 'user')])
    const target = surface(w, 'u1')
    let top = 400
    // The list moves the row (the bubble's own box may be scaled while it is pressed).
    target.closest<HTMLElement>('[data-message-id]')!.getBoundingClientRect = () =>
      ({ left: 40, right: 300, top, bottom: top + 40, width: 260, height: 40 }) as DOMRect
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    await longPress(target, 120, 420)
    const panel = () => w.get<HTMLElement>('.message-menu').element
    const opened = parseFloat(panel().style.top)
    expect(opened).toBeLessThan(420)
    top = 300
    w.get('[data-keyboard-scroll]').element.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(parseFloat(panel().style.top)).toBe(opened - 100)
    top = -100
    w.get('[data-keyboard-scroll]').element.dispatchEvent(new Event('scroll'))
    await flushPromises()
    expect(menu(w).exists()).toBe(false)
  })

  it('from the keyboard: the menu key opens it on the focused bubble, Escape returns there', async () => {
    window.matchMedia = ((query: string) => ({
      matches: query === '(pointer: fine)',
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
    })) as unknown as typeof window.matchMedia
    const w = setup([msg('u1', 'user'), msg('a1', 'assistant')], {}, { teleport: true })
    const target = surface(w, 'a1')
    const onBody = (selector: string) => document.body.querySelector<HTMLElement>(selector)
    expect(target.tabIndex).toBe(0)
    target.focus()
    target.dispatchEvent(new KeyboardEvent('keydown', { key: 'ContextMenu', bubbles: true }))
    await flushPromises()
    expect(onBody('.message-menu')!.classList).toContain('message-menu--pointer')
    expect(document.activeElement).toBe(onBody('[data-action="copy"]'))
    document.activeElement!.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true })
    )
    expect(document.activeElement).toBe(onBody('[data-action="retry"]'))
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(onBody('.message-menu')).toBeNull()
    expect(document.activeElement).toBe(target)
    target.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'F10', shiftKey: true, bubbles: true })
    )
    await flushPromises()
    expect(onBody('.message-menu')).not.toBeNull()
  })
})
