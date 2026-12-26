import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick, ref } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ChatCard from './ChatCard.vue'
import ChatInput from './ChatInput.vue'
import { chooseFromMessageMenu, rowsOffering } from '@/test/messageMenu'
import type { Message } from '@/features/chat'
import { mapSessionMessages } from '@/features/chat/mappers/sessionMappers'
import { nativeRow } from '@/features/chat/__tests__/nativeRowFixture'
import {
  copyConversationImage,
  downloadConversationImage,
  renderConversationImage,
} from '@/features/chat/share/exportConversationImage'

// Sharing starts from the host's session panel, which calls this.
const startShare = async (w: { vm: unknown }) => {
  ;(w.vm as { startShare: () => void }).startShare()
  await nextTick()
}

vi.mock('@/features/chat', async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>()
  return {
    ...actual,
    useModelManagement: () => ({
      models: ref([{ id: 'mock-model', name: 'Mock Model' }]),
    }),
  }
})

vi.mock('@/features/agent', () => ({
  useAgentManagement: () => ({
    agents: ref([]),
    selectedAgentId: ref(null),
    selectAgent: vi.fn(),
    loadAgents: vi.fn(),
  }),
}))

vi.mock('@/features/chat/share/exportConversationImage', async (importOriginal) => {
  const actual =
    await importOriginal<typeof import('@/features/chat/share/exportConversationImage')>()
  return {
    ...actual,
    renderConversationImage: vi.fn(),
    downloadConversationImage: vi.fn(),
    copyConversationImage: vi.fn(),
    createConversationImageFilename: vi.fn(() => 'conversation-share-test.jpg'),
  }
})

const mockedRenderConversationImage = vi.mocked(renderConversationImage)
const mockedDownloadConversationImage = vi.mocked(downloadConversationImage)
const mockedCopyConversationImage = vi.mocked(copyConversationImage)

const MessageBubbleStub = {
  name: 'MessageBubble',
  props: ['message', 'themeOverride', 'hideActions', 'hideLabel', 'hideRetries'],
  template:
    '<article data-testid="share-bubble" :data-message-surface="hideActions ? undefined : message.role" :data-message-id="message.id" :data-hide-label="String(hideLabel)" :data-hide-retries="String(!!hideRetries)" :data-theme-override="themeOverride" :data-hide-actions="hideActions ? \'true\' : \'false\'">{{ message.content }}</article>',
}

function makeMessage(overrides: Partial<Message>): Message {
  return {
    id: 'm-1',
    conversationId: 'c-1',
    role: 'user',
    content: 'hello',
    timestamp: 1,
    status: 'sent',
    ...overrides,
  }
}

function mountCard(messages: Message[], isStreaming = false, conversationId?: string) {
  return mount(ChatCard, {
    props: {
      messages,
      conversationTitle: 'Test Chat',
      isStreaming,
      conversationId,
    },
    global: {
      stubs: {
        MessageBubble: MessageBubbleStub,
        ChatInput: false,
        ModelAvatar: true,
      },
    },
  })
}

describe('ChatCard screenshot sharing', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockedRenderConversationImage.mockResolvedValue({
      ok: true,
      blob: new Blob(['image'], { type: 'image/jpeg' }),
    })
    mockedDownloadConversationImage.mockResolvedValue({ ok: true, method: 'download' })
    mockedCopyConversationImage.mockResolvedValue({ ok: true })
  })

  it('allows opening and submitting edits while generation is active', async () => {
    const wrapper = mountCard([makeMessage({ id: 'stable-edit' })])
    await flushPromises()
    await wrapper.setProps({ isRunning: true, isStreaming: true })
    expect(await chooseFromMessageMenu(wrapper, 'stable-edit', 'edit')).toBe(true)
    await wrapper.get('[aria-label="编辑消息内容"]').setValue('updated during generation')
    expect(wrapper.get<HTMLButtonElement>('[aria-label="确认编辑"]').element.disabled).toBe(false)
    await wrapper.get('[aria-label="确认编辑"]').trigger('click')
    expect(wrapper.emitted('edit-message')).toEqual([
      [
        {
          messageId: 'stable-edit',
          text: 'updated during generation',
          attachments: [],
        },
      ],
    ])
    wrapper.unmount()
  })

  it('edits image-only history without sending the display placeholder and can remove pictures', async () => {
    const pictures = ['first', 'second', 'third'].map((id) => ({
      mimeType: 'image/jpeg',
      data: '',
      s3Key: `images/${id}.jpg`,
      url: `https://preview/${id}`,
    }))
    const original = makeMessage({
      id: 'images-edit',
      content: '[已上传 3 张图片]',
      inputText: '',
      attachments: pictures,
    })
    const wrapper = mountCard([original])
    await chooseFromMessageMenu(wrapper, original.id, 'edit')
    const editor = wrapper.findAllComponents(ChatInput).find((c) => c.props('editing'))!
    expect(editor.get('[title="上传图片"]').isVisible()).toBe(true)
    expect(editor.get<HTMLTextAreaElement>('textarea').element.value).toBe('')
    expect(editor.findAll('img').map((img) => img.attributes('src'))).toEqual(
      pictures.map((p) => p.url)
    )
    await editor.get('[aria-label^="移除 "]').trigger('click')
    expect(original.attachments).toEqual(pictures)
    await editor.get('[aria-label="确认编辑"]').trigger('click')
    const payload = wrapper.emitted('edit-message')![0]![0] as {
      text: string
      attachments: typeof pictures
    }
    expect(payload.text).toBe('')
    expect(payload.attachments.map((p) => p.s3Key)).toEqual([
      'images/second.jpg',
      'images/third.jpg',
    ])
    expect(wrapper.find('[aria-label="编辑消息内容"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('cancels picture changes without changing the original, and allows removing all images with text', async () => {
    const attachment = { mimeType: 'image/jpeg', data: '', s3Key: 'original', url: 'blob:original' }
    const original = makeMessage({ id: 'cancel-image-edit', attachments: [attachment] })
    const wrapper = mountCard([original])
    const start = async () => {
      await chooseFromMessageMenu(wrapper, original.id, 'edit')
      return wrapper.findAllComponents(ChatInput).find((c) => c.props('editing'))!
    }
    let editor = await start()
    await editor.get('[aria-label^="移除 "]').trigger('click')
    await editor.get('textarea').setValue('discarded')
    await editor.get('textarea').trigger('keydown', { key: 'Escape' })
    expect(wrapper.emitted('edit-message')).toBeUndefined()
    expect(original.attachments).toEqual([attachment])
    editor = await start()
    expect(editor.get('img').attributes('src')).toBe('blob:original')
    expect(editor.get<HTMLTextAreaElement>('textarea').element.value).toBe('hello')
    await editor.get('[aria-label^="移除 "]').trigger('click')
    await editor.get('textarea').setValue('text only')
    await editor.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('edit-message')).toBeUndefined()
    await editor.get('textarea').trigger('keydown', { key: 'Enter', ctrlKey: true })
    expect(wrapper.emitted('edit-message')).toEqual([
      [{ messageId: original.id, text: 'text only', attachments: [] }],
    ])
    wrapper.unmount()
  })

  it('offers no retry on the turn still being written, and retry once it is done', async () => {
    const wrapper = mountCard([
      makeMessage({ id: 'retry-running', role: 'assistant', status: 'streaming' }),
    ])
    await wrapper.setProps({ isRunning: true, isStreaming: true })
    expect(await chooseFromMessageMenu(wrapper, 'retry-running', 'retry')).toBe(false)
    await wrapper.setProps({ isRunning: false, isStreaming: false })
    expect(await chooseFromMessageMenu(wrapper, 'retry-running', 'retry')).toBe(true)
    expect(wrapper.emitted('regenerate')).toEqual([[{ messageId: 'retry-running' }]])
    wrapper.unmount()
  })

  it('blocks edit and retry while the parent cannot send, keeping an open edit', async () => {
    const wrapper = mountCard([
      makeMessage({ id: 'blocked-edit' }),
      makeMessage({ id: 'blocked-retry', role: 'assistant' }),
    ])
    await flushPromises()
    await wrapper.setProps({ sendDisabled: true })
    expect(await rowsOffering(wrapper, 'edit')).toEqual([])
    expect(await rowsOffering(wrapper, 'retry')).toEqual([])

    await wrapper.setProps({ sendDisabled: false })
    await chooseFromMessageMenu(wrapper, 'blocked-edit', 'edit')
    const editor = wrapper.get<HTMLTextAreaElement>('[aria-label="编辑消息内容"]')
    await editor.setValue('draft kept')
    // Losing the ability to send mid-edit must not drop the draft.
    await wrapper.setProps({ sendDisabled: true })
    expect(wrapper.get<HTMLButtonElement>('[aria-label="确认编辑"]').element.disabled).toBe(true)
    await wrapper.get('[aria-label="确认编辑"]').trigger('click')
    expect(wrapper.emitted('edit-message')).toBeUndefined()
    expect(editor.element.value).toBe('draft kept')

    await wrapper.setProps({ sendDisabled: false })
    await wrapper.get('[aria-label="确认编辑"]').trigger('click')
    expect(wrapper.emitted('edit-message')).toEqual([
      [{ messageId: 'blocked-edit', text: 'draft kept', attachments: [] }],
    ])
    expect(await rowsOffering(wrapper, 'retry')).toEqual(['blocked-retry'])
    wrapper.unmount()
  })

  it('animates the first appended message in an already mounted conversation', async () => {
    const wrapper = mountCard([], false, 'c-1')
    await flushPromises()
    await wrapper.setProps({ messages: [makeMessage({ id: 'first-live-user' })] })
    expect(wrapper.get('.chat-share-message-row').attributes('data-flow-enter')).toBe('true')
    wrapper.unmount()
  })

  it('hydrates delayed history without entrance motion, then animates actual new messages', async () => {
    const wrapper = mountCard([])
    await flushPromises()
    await wrapper.setProps({ conversationId: 'c-1', historyLoading: true })
    expect(wrapper.find('[data-testid="conversation-history-loading"]').exists()).toBe(true)
    const history = [
      makeMessage({ id: 'history-1' }),
      makeMessage({ id: 'history-2', role: 'assistant' }),
    ]
    await wrapper.setProps({ messages: history, historyLoading: false })
    await flushPromises()
    expect(wrapper.find('[data-flow-enter="true"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="conversation-history-loading"]').exists()).toBe(false)
    await wrapper.setProps({ messages: [...history, makeMessage({ id: 'live-1' })] })
    expect(wrapper.findAll('[data-flow-enter="true"]')).toHaveLength(1)
    await wrapper.setProps({
      conversationId: 'c-2',
      messages: [makeMessage({ id: 'cached-history', conversationId: 'c-2' })],
    })
    expect(wrapper.find('[data-flow-enter="true"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps the mounted bubble when streaming assigns its server message ID', async () => {
    const message = ref(
      makeMessage({
        id: 'stream-placeholder',
        role: 'assistant',
        status: 'streaming',
        content: '',
        reasoning_content: '正在检查',
        reasoningStatus: 'done',
      })
    )
    const wrapper = mountCard([message.value], true)
    const before = wrapper.get('[data-testid="share-bubble"]').element
    message.value.id = 'server-message'
    message.value.content = '检查完成'
    await flushPromises()
    const after = wrapper.get('[data-testid="share-bubble"]')
    expect(after.element).toBe(before)
    expect(after.attributes('data-message-id')).toBe('server-message')
    expect(after.text()).toBe('检查完成')
    wrapper.unmount()
  })

  it('recognizes new tool messages even if their IDs change before rendering', async () => {
    const messages = ref<Message[]>([])
    const wrapper = mountCard(messages.value, true)
    await flushPromises()
    const message = ref(
      makeMessage({ id: 'temporary-tool', role: 'assistant', status: 'streaming' })
    )
    messages.value.push(message.value)
    message.value.id = 'tc-server-id'
    await flushPromises()
    expect(wrapper.get('.chat-share-message-row').attributes('data-flow-enter')).toBe('true')
    wrapper.unmount()
  })

  it('enters an outer share shell while keeping the chat window as the inner surface', async () => {
    const wrapper = mountCard([
      makeMessage({ id: 'm-1', content: 'question' }),
      makeMessage({ id: 'm-2', role: 'assistant', content: 'answer' }),
    ])

    await startShare(wrapper)

    expect(wrapper.get('.chat-frame').classes()).toContain('chat-frame--sharing')
    expect(wrapper.get('.chat-window-core').classes()).toContain('chat-window-core--sharing')
    expect(wrapper.find('.chat-share-shellbar').exists()).toBe(true)
    expect(wrapper.find('.chat-share-export-header').exists()).toBe(false)
    expect(wrapper.text()).toContain('已选择 2 / 2 条')
  })

  it('toggles individual messages and all selection from the inline controls', async () => {
    const wrapper = mountCard([
      makeMessage({ id: 'm-1', content: 'question' }),
      makeMessage({ id: 'm-2', role: 'assistant', content: 'answer' }),
    ])

    await startShare(wrapper)
    const firstOption = wrapper.get('[data-testid="share-message-option-m-1"]')
    expect(firstOption.classes()).toContain('chat-share-check-button--selected')
    expect(firstOption.get('.chat-share-check-icon').classes()).toContain(
      'chat-share-check-icon--selected'
    )
    expect(firstOption.find('[data-icon="check-square"]').exists()).toBe(true)
    expect(firstOption.find('.chat-share-check-closure').exists()).toBe(true)
    expect(firstOption.find('.chat-share-check-mark').exists()).toBe(true)

    await firstOption.trigger('click')

    expect(wrapper.text()).toContain('已选择 1 / 2 条')
    expect(firstOption.classes()).not.toContain('chat-share-check-button--selected')
    expect(firstOption.get('.chat-share-check-icon').classes()).toContain(
      'chat-share-check-icon--idle'
    )
    expect(wrapper.find('[data-share-selected="false"]').exists()).toBe(true)

    const toggleAll = wrapper.get('[data-testid="share-toggle-all"]')
    await toggleAll.trigger('click')
    expect(wrapper.text()).toContain('已选择 2 / 2 条')
    expect(toggleAll.classes()).toContain('chat-share-check-button--selected')
    expect(toggleAll.find('[data-icon="check-square"]').exists()).toBe(true)
    expect(toggleAll.find('.chat-share-check-closure').exists()).toBe(true)
    expect(toggleAll.find('.chat-share-check-mark').exists()).toBe(true)

    await toggleAll.trigger('click')
    expect(wrapper.text()).toContain('已选择 0 / 2 条')
    expect(toggleAll.classes()).not.toContain('chat-share-check-button--selected')
    expect(wrapper.get('[data-testid="share-download"]').attributes('disabled')).toBeDefined()
  })

  it.each(['share-download', 'share-copy'])(
    'exports only selected messages through %s',
    async (action) => {
      const wrapper = mountCard([
        makeMessage({ id: 'm-1', role: 'assistant', content: 'excluded answer' }),
        makeMessage({ id: 'm-2', role: 'assistant', content: 'selected answer' }),
        makeMessage({ id: 'm-3', content: 'excluded question' }),
      ])
      await startShare(wrapper)
      await wrapper.get('[data-testid="share-toggle-all"]').trigger('click')
      await wrapper.get('[data-testid="share-message-option-m-2"]').trigger('click')
      let capturedCard: Element | null = null
      mockedRenderConversationImage.mockImplementationOnce(async (node) => {
        capturedCard = node!
          .querySelector('.chat-share-card:not(.chat-share-card--dummy)')!
          .cloneNode(true) as Element
        return { ok: true, blob: new Blob(['image'], { type: 'image/jpeg' }) }
      })
      await wrapper.get(`[data-testid="${action}"]`).trigger('click')
      await flushPromises()
      expect(mockedRenderConversationImage).toHaveBeenCalledOnce()
      const card = capturedCard as Element | null
      const bubbles = card!.querySelectorAll('[data-testid="share-bubble"]')
      expect([...bubbles].map((bubble) => bubble.getAttribute('data-message-id'))).toEqual(['m-2'])
      expect(bubbles[0]!.getAttribute('data-hide-label')).toBe('false')
      expect(card!.textContent).not.toContain('excluded')
      wrapper.unmount()
    }
  )

  it('preserves exclusions across refreshes and streaming updates, selecting only new messages', async () => {
    const messages = [
      makeMessage({ id: 'm-1', content: 'question' }),
      makeMessage({ id: 'm-2', role: 'assistant', content: 'partial answer' }),
    ]
    const wrapper = mountCard(messages, true)
    await startShare(wrapper)
    await wrapper.get('[data-testid="share-message-option-m-1"]').trigger('click')
    await wrapper.setProps({ messages: messages.map((message) => ({ ...message })) })
    expect(wrapper.text()).toContain('已选择 1 / 2 条')
    await wrapper.setProps({
      messages: [messages[0]!, { ...messages[1]!, content: 'complete answer' }],
    })
    expect(wrapper.get('[data-testid="share-message-option-m-1"]').attributes('aria-pressed')).toBe(
      'false'
    )
    await wrapper.setProps({ messages: [...messages, makeMessage({ id: 'm-3' })] })
    expect(wrapper.text()).toContain('已选择 2 / 3 条')
    expect(wrapper.get('[data-testid="share-message-option-m-3"]').attributes('aria-pressed')).toBe(
      'true'
    )
    await wrapper.setProps({ messages: [messages[0]!] })
    expect(wrapper.text()).toContain('已选择 0 / 1 条')
    expect(wrapper.get('[data-testid="share-download"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('keeps an empty selection after the message list is refreshed', async () => {
    const messages = [makeMessage({ id: 'm-1' }), makeMessage({ id: 'm-2' })]
    const wrapper = mountCard(messages)
    await startShare(wrapper)
    await wrapper.get('[data-testid="share-toggle-all"]').trigger('click')
    await wrapper.setProps({ messages: [...messages] })
    expect(wrapper.text()).toContain('已选择 0 / 2 条')
    expect(wrapper.get('[data-testid="share-copy"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('selects a persisted reply independently from its tool call', async () => {
    const messages = mapSessionMessages(
      [
        nativeRow({
          no: 3053,
          role: 'assistant',
          parts: [
            { t: 'text', text: 'checking the source' },
            { t: 'tool_call', call: 'call-1', name: 'WebFetch', args: '{}' },
          ],
        }),
      ],
      'c-1'
    )
    const wrapper = mountCard(messages)
    await startShare(wrapper)
    const options = wrapper.findAll('[data-testid^="share-message-option-"]')
    await options[0]!.trigger('click')
    expect(wrapper.text()).toContain('已选择 1 / 2 条')
    expect(options[1]!.attributes('aria-pressed')).toBe('true')
    wrapper.unmount()
  })

  it('downloads a generated JPG from the selected chat content', async () => {
    const wrapper = mountCard([makeMessage({ id: 'm-1', content: 'question' })])

    await startShare(wrapper)
    await wrapper.get('[data-testid="share-download"]').trigger('click')
    await flushPromises()

    expect(mockedRenderConversationImage).toHaveBeenCalledWith(expect.any(HTMLDivElement), {
      backgroundColor: expect.any(String),
      pixelRatio: 4,
      quality: 0.95,
    })
    expect(mockedDownloadConversationImage).toHaveBeenCalledWith(
      expect.any(Blob),
      'conversation-share-test.jpg'
    )
    expect(wrapper.text()).toContain('JPG 已开始下载')
  })

  it('reports system save panel when iOS standalone uses file share', async () => {
    mockedDownloadConversationImage.mockResolvedValueOnce({ ok: true, method: 'file-share' })
    const wrapper = mountCard([makeMessage({ id: 'm-1', content: 'question' })])

    await startShare(wrapper)
    await wrapper.get('[data-testid="share-download"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('已打开系统保存面板')
  })

  it('reports download errors when neither direct download nor file share can save', async () => {
    mockedDownloadConversationImage.mockResolvedValueOnce({
      ok: false,
      error: 'file-share-unsupported',
    })
    const wrapper = mountCard([makeMessage({ id: 'm-1', content: 'question' })])

    await startShare(wrapper)
    await wrapper.get('[data-testid="share-download"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('当前环境不支持直接下载，请使用复制或在浏览器中打开后保存')
  })

  it('renders the export card in shadow-safe mode while exporting', async () => {
    mockedRenderConversationImage.mockImplementationOnce(async (node) => {
      const exportRoot = node as HTMLDivElement
      const cropDummies = exportRoot.querySelector<HTMLElement>('[data-share-crop-before="true"]')
      const realCard = cropDummies?.nextElementSibling

      expect(exportRoot.classList.contains('chat-share-export-root')).toBe(true)
      expect(exportRoot.classList.contains('is-share-exporting')).toBe(true)
      expect(exportRoot.classList.contains('chat-share-export-root--shadow-safe')).toBe(true)
      expect(exportRoot.classList.contains('chat-share-theme-dark')).toBe(true)
      expect(exportRoot.parentElement?.classList.contains('chat-share-theme-dark')).toBe(true)
      expect(exportRoot.getAttribute('aria-hidden')).toBe('true')
      expect(cropDummies).not.toBeNull()
      expect(cropDummies?.dataset.shareCropBleed).toBe('16')
      expect(cropDummies?.querySelector('.chat-share-crop-dummy')).not.toBeNull()
      expect(cropDummies?.querySelector('.chat-share-card--dummy')).not.toBeNull()
      expect(realCard).toBeInstanceOf(HTMLElement)
      expect(realCard?.classList.contains('chat-share-card')).toBe(true)
      expect(realCard?.classList.contains('chat-share-card--dummy')).toBe(false)
      const exportTitle = realCard?.querySelector('.chat-share-export-title-chip')
      expect(exportTitle?.classList.contains('header-chip')).toBe(false)
      expect((exportTitle as HTMLElement | null)?.getAttribute('style')).toBeNull()
      expect((exportTitle?.querySelector('h3') as HTMLElement | null)?.getAttribute('style')).toBe(
        null
      )
      expect(exportTitle?.textContent).toContain('Test Chat')

      return {
        ok: true,
        blob: new Blob(['image'], { type: 'image/jpeg' }),
      }
    })
    const wrapper = mountCard([makeMessage({ id: 'm-1', content: 'question' })])

    await startShare(wrapper)
    await wrapper.get('[data-testid="share-theme-dark"]').trigger('click')
    await wrapper.get('[data-testid="share-download"]').trigger('click')
    await flushPromises()

    expect(mockedDownloadConversationImage).toHaveBeenCalledWith(
      expect.any(Blob),
      'conversation-share-test.jpg'
    )
  })

  it('switches the temporary screenshot theme without leaving share mode', async () => {
    const wrapper = mountCard([makeMessage({ id: 'm-1', content: 'question' })])

    await startShare(wrapper)
    const lightButton = wrapper.get('[data-testid="share-theme-light"]')
    const darkButton = wrapper.get('[data-testid="share-theme-dark"]')

    expect(lightButton.attributes('aria-pressed')).toBe('true')
    expect(wrapper.get('[data-testid="share-bubble"]').attributes('data-theme-override')).toBe(
      'light'
    )
    expect(wrapper.get('[data-testid="share-bubble"]').attributes('data-hide-actions')).toBe('true')

    await darkButton.trigger('click')

    expect(darkButton.attributes('aria-pressed')).toBe('true')
    expect(lightButton.attributes('aria-pressed')).toBe('false')
    expect(wrapper.get('.chat-frame').classes()).toContain('chat-share-theme-dark')
    expect(wrapper.get('.chat-window-core').classes()).toContain('chat-share-theme-dark')
    expect(wrapper.get('.chat-share-shellbar').classes()).toContain('chat-share-theme-dark')
    expect(wrapper.get('.chat-window-core h3').classes()).toContain('text-ink')
    expect(wrapper.get('.chat-window-core h3').attributes('style')).toBeUndefined()
    expect(wrapper.get('[data-testid="share-bubble"]').attributes('data-theme-override')).toBe(
      'dark'
    )
    expect(wrapper.find('.chat-share-shellbar').exists()).toBe(true)
  })

  // What went wrong on the way is left out of a screenshot unless asked for.
  it('leaves retries out of the preview and the export by default, and in when asked', async () => {
    let exported: string[] = []
    mockedRenderConversationImage.mockImplementation(async (node) => {
      exported = [...(node as HTMLElement).querySelectorAll('[data-testid="share-bubble"]')]
        .filter((el) => el.closest('.chat-share-card:not(.chat-share-card--dummy)'))
        .map((el) => el.getAttribute('data-hide-retries')!)
      return { ok: true, blob: new Blob(['image'], { type: 'image/jpeg' }) }
    })
    const trouble = { state: 'recovered' as const, channel: 'A', attempts: [] }
    const wrapper = mountCard([
      makeMessage({ id: 'u-1', content: 'question' }),
      makeMessage({ id: 'a-1', role: 'assistant', content: 'answer', trouble }),
    ])
    const preview = () =>
      wrapper.findAll('[data-testid="share-bubble"]').map((b) => b.attributes('data-hide-retries'))

    // Outside sharing nothing is left out.
    expect(preview()).toEqual(['false', 'false'])
    await startShare(wrapper)
    const toggle = wrapper.get('[data-testid="share-toggle-retries"]')
    expect(toggle.attributes('aria-pressed')).toBe('false')
    expect(preview()).toEqual(['true', 'true'])
    await wrapper.get('[data-testid="share-download"]').trigger('click')
    await flushPromises()
    expect(exported).toEqual(['true', 'true'])

    await toggle.trigger('click')
    expect(toggle.attributes('aria-pressed')).toBe('true')
    expect(preview()).toEqual(['false', 'false'])
    await wrapper.get('[data-testid="share-download"]').trigger('click')
    await flushPromises()
    expect(exported).toEqual(['false', 'false'])
  })

  it('offers the retries toggle only when a message has retries to show', async () => {
    // A stop is the reply's outcome, always shown: nothing to toggle.
    for (const messages of [
      [makeMessage({ id: 'u-1', content: 'question' })],
      [makeMessage({ id: 'a-1', role: 'assistant', status: 'error', errorText: '上游 503' })],
    ]) {
      const wrapper = mountCard(messages)
      await startShare(wrapper)
      expect(wrapper.find('[data-testid="share-toggle-retries"]').exists()).toBe(false)
      wrapper.unmount()
    }
  })

  it('a new share starts with the retries left out again', async () => {
    const trouble = { state: 'switched' as const, from: 'A', channel: 'B', attempts: [] }
    const wrapper = mountCard([
      makeMessage({ id: 'a-1', role: 'assistant', content: 'answer', trouble }),
    ])
    await startShare(wrapper)
    await wrapper.get('[data-testid="share-toggle-retries"]').trigger('click')
    // Starting again while sharing is the same share: kept.
    await startShare(wrapper)
    expect(wrapper.get('[data-testid="share-toggle-retries"]').attributes('aria-pressed')).toBe(
      'true'
    )
    await wrapper.get('button[aria-label="退出截图分享"]').trigger('click')
    await startShare(wrapper)
    expect(wrapper.get('[data-testid="share-toggle-retries"]').attributes('aria-pressed')).toBe(
      'false'
    )
  })

  it('copies the generated JPG and reports unsupported clipboard writes', async () => {
    const wrapper = mountCard([makeMessage({ id: 'm-1', content: 'question' })])

    await startShare(wrapper)
    await wrapper.get('[data-testid="share-copy"]').trigger('click')
    await flushPromises()

    expect(mockedCopyConversationImage).toHaveBeenCalledWith(expect.any(Blob))
    expect(wrapper.text()).toContain('JPG 已复制到剪贴板')

    mockedCopyConversationImage.mockResolvedValueOnce({
      ok: false,
      error: 'clipboard-unsupported',
    })
    await wrapper.get('[data-testid="share-copy"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('当前浏览器不支持复制 JPG 图片，请使用下载')
  })

  it('does not enter sharing when the conversation has no messages', async () => {
    const wrapper = mountCard([])

    await startShare(wrapper)
    expect(wrapper.find('.chat-share-shellbar').exists()).toBe(false)
  })

  it('leaves sharing from the button that stands in the header meanwhile', async () => {
    const wrapper = mountCard([makeMessage({ id: 'm-1', content: 'question' })])

    expect(wrapper.find('button[aria-label="退出截图分享"]').exists()).toBe(false)
    await startShare(wrapper)
    await wrapper.get('button[aria-label="退出截图分享"]').trigger('click')
    expect(wrapper.find('.chat-share-shellbar').exists()).toBe(false)
  })

  it('keeps ChatInput mounted across share preview so drafts and uploads survive', async () => {
    const wrapper = mountCard([makeMessage({ id: 'm-1', content: 'question' })])
    const before = wrapper.getComponent(ChatInput).element

    await startShare(wrapper)
    expect(wrapper.getComponent(ChatInput).element).toBe(before)

    await wrapper.get('button[aria-label="退出截图分享"]').trigger('click')
    expect(wrapper.getComponent(ChatInput).element).toBe(before)
    wrapper.unmount()
  })

  it('starting again while sharing keeps sharing, and says whether there is anything to share', async () => {
    const wrapper = mountCard([makeMessage({ id: 'm-1', content: 'question' })])
    const vm = wrapper.vm as unknown as { canShare: () => boolean }

    expect(vm.canShare()).toBe(true)
    await startShare(wrapper)
    await startShare(wrapper)
    expect(wrapper.find('.chat-share-shellbar').exists()).toBe(true)
    expect((mountCard([]).vm as unknown as { canShare: () => boolean }).canShare()).toBe(false)
  })

  it('expands new inner folds and hides their toggle buttons when sharing', async () => {
    const hits = Array.from({ length: 6 }, (_, i) => ({
      title: `Result ${i + 1}`,
      url: `https://example.com/${i + 1}`,
      snippet: `Snippet ${i + 1}`,
    }))
    let exportedText = ''
    let exportedToggleCount = -1
    mockedRenderConversationImage.mockImplementationOnce(async (node) => {
      const root = node as HTMLElement
      exportedText = root.textContent ?? ''
      exportedToggleCount = root.querySelectorAll(
        '[aria-label="展开全部内容"], [aria-label="收起内容"]'
      ).length
      return { ok: true, blob: new Blob(['image'], { type: 'image/jpeg' }) }
    })
    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mount(ChatCard, {
      props: {
        messages: [
          makeMessage({
            id: 'm-search',
            role: 'assistant',
            content: '',
            tool_calls: [
              {
                id: 'tc-search',
                name: 'WebSearch',
                status: 'done',
                args: JSON.stringify({ query: 'folds' }),
                result: `Web search results for query: "folds"\n\nLinks: ${JSON.stringify(hits)}`,
              },
            ],
          }),
        ],
        conversationTitle: 'Test Chat',
        isStreaming: false,
      },
      global: {
        plugins: [pinia],
        stubs: {
          ToolCallDetailsTransition: { template: '<div><slot /></div>' },
          ChatInput: true,
          ModelAvatar: true,
          MdPreview: { props: ['modelValue'], template: '<p>{{modelValue}}</p>' },
        },
      },
    })
    try {
      await flushPromises()
      // Outside sharing, opening the WebSearch bubble folds past row 4 with "+2" and a toggle.
      await wrapper.get('[aria-label="展开工具详情"]').trigger('click')
      expect(wrapper.text()).toContain('Result 5')
      expect(wrapper.text()).not.toContain('Result 6')
      expect(wrapper.text()).toContain('+2')
      expect(wrapper.find('[aria-label="展开全部内容"]').exists()).toBe(true)

      // In share preview and share export, all 6 results render with no "+2" and no fold toggle.
      await startShare(wrapper)
      await flushPromises()
      expect(wrapper.text()).toContain('Result 6')
      expect(wrapper.text()).not.toContain('+2')
      expect(wrapper.find('[aria-label="展开全部内容"]').exists()).toBe(false)

      await wrapper.get('[data-testid="share-download"]').trigger('click')
      await flushPromises()
      expect(exportedText).toContain('Result 6')
      expect(exportedText).not.toContain('+2')
      expect(exportedToggleCount).toBe(0)
    } finally {
      wrapper.unmount()
    }
  })
})
