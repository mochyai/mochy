import { nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ChatInput from './ChatInput.vue'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { useDraftStore } from '@/features/chat/stores/draftStore'
import { createPinia, disposePinia, getActivePinia, setActivePinia } from 'pinia'
import { readComposerDrafts } from '@/features/chat/composerDraftStorage'

const viewport = vi.hoisted(() => {
  const release = vi.fn()
  return { release, hold: vi.fn(() => release) }
})
vi.mock('@/shared/composables/useVisualViewport', () => ({ holdVisualViewport: viewport.hold }))

describe('configuration readiness at the input boundary', () => {
  it('reports the restored draft when switching between two nonempty composers', async () => {
    useChatStore().setDraft('draft-second', 'second draft')
    const w = mount(ChatInput, { props: { composerKey: 'draft-first' } })
    await w.get('textarea').setValue('first draft')
    const reports = w.emitted('draft')?.length

    await w.setProps({ composerKey: 'draft-second' })

    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('second draft')
    expect(w.emitted('draft')?.slice(reports)).toEqual([[true]])
    w.unmount()
  })

  // A new conversation's draft becomes the branch its first message opened: the composer
  // goes on under the branch, keeping what was typed, and leaves nothing under the draft.
  it('keeps what was typed when a draft becomes its branch', async () => {
    const store = useChatStore()
    const w = mount(ChatInput, { props: { composerKey: 'draft-key' } })
    await w.get('textarea').setValue('typed while it was sent')
    // The 202, as useChat adopts it: what the draft held moves, and the draft is spent.
    store.moveComposer('draft-key', 'branch-1')
    useDraftStore().adopt('draft-key', 'branch-1')
    await w.setProps({ composerKey: 'branch-1' })
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('typed while it was sent')
    expect(store.drafts).toEqual({ 'branch-1': 'typed while it was sent' })
    w.unmount()
  })

  it('restores an ordinary draft after a page reload and clears it after sending', async () => {
    const first = mount(ChatInput, { props: { composerKey: 'reload-draft' } })
    await first.get('textarea').setValue('unfinished during reconnect')
    window.dispatchEvent(new Event('pagehide'))
    first.unmount()
    disposePinia(getActivePinia()!)
    setActivePinia(createPinia())
    const recovered = mount(ChatInput, { props: { composerKey: 'reload-draft' } })
    expect(recovered.get<HTMLTextAreaElement>('textarea').element.value).toBe(
      'unfinished during reconnect'
    )
    await recovered.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(recovered.emitted('send')).toEqual([
      [{ text: 'unfinished during reconnect', attachments: [] }],
    ])
    expect(readComposerDrafts()['reload-draft']).toBeUndefined()
    recovered.unmount()
  })

  it('removes persisted drafts when deleting a conversation or signing out', async () => {
    const store = useChatStore()
    store.setDraft('deleted-draft', 'delete me')
    store.setDraft('other-draft', 'sign out')
    store.removeConversation('deleted-draft')
    await nextTick()
    expect(readComposerDrafts()).toEqual({ 'other-draft': 'sign out' })
    store.reset()
    await nextTick()
    expect(readComposerDrafts()).toEqual({})
  })

  it('retains text and draft on blocked Enter, then sends once after recovery', async () => {
    const w = mount(ChatInput, { props: { sendDisabled: true, composerKey: 'draft-test' } })
    await w.get('textarea').setValue('keep this draft')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(w.emitted('send')).toBeUndefined()
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('keep this draft')
    w.unmount()
    expect(useChatStore().drafts['draft-test']).toBe('keep this draft')
    const recovered = mount(ChatInput, {
      props: { sendDisabled: true, composerKey: 'draft-test' },
    })
    await recovered.setProps({ sendDisabled: false })
    await recovered.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(recovered.emitted('send')).toEqual([[{ text: 'keep this draft', attachments: [] }]])
    expect(recovered.get<HTMLTextAreaElement>('textarea').element.value).toBe('')
    recovered.unmount()
  })
  it('prefills a fork draft after changing context, without sending until confirmed', async () => {
    const w = mount(ChatInput, { props: { composerKey: 'fork-original' } })
    await w.get('textarea').setValue('unfinished original draft')
    await w.setProps({ composerKey: 'fork-parent' })
    w.vm.setText('原消息 **格式**\n第二行')
    await w.vm.$nextTick()
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('原消息 **格式**\n第二行')
    expect(useChatStore().drafts['fork-original']).toBe('unfinished original draft')
    expect(w.emitted('send')).toBeUndefined()
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(w.emitted('send')).toEqual([[{ text: '原消息 **格式**\n第二行', attachments: [] }]])
    w.unmount()
  })
  it('keeps the input focused, and so the keyboard open, when the send button is tapped', async () => {
    const w = mount(ChatInput, { props: { composerKey: 'keep-focus' } })
    await w.get('textarea').setValue('hello')
    const press = new MouseEvent('mousedown', { bubbles: true, cancelable: true })
    w.get('[aria-label="发送消息"]').element.dispatchEvent(press)
    // Cancelling mousedown is what stops the browser moving focus to the button.
    expect(press.defaultPrevented).toBe(true)
    await w.get('[aria-label="发送消息"]').trigger('click')
    expect(w.emitted('send')).toEqual([[{ text: 'hello', attachments: [] }]])
    w.unmount()
  })
  it('keeps stop available even when the next configuration cannot send', async () => {
    const w = mount(ChatInput, { props: { sendDisabled: true, isStreaming: true, canStop: true } })
    const stop = w.get<HTMLButtonElement>('[aria-label="停止生成"]')
    expect(stop.element.disabled).toBe(false)
    await stop.trigger('click')
    expect(w.emitted('stop')).toHaveLength(1)
    w.unmount()
  })
})

describe('queueing while a run is going', () => {
  it('switches between send and stop as the running composer gains or loses content', async () => {
    const w = mount(ChatInput, {
      props: { isStreaming: true, canStop: true, composerKey: 'q-enter' },
    })
    expect(w.find('[aria-label="发送消息"]').exists()).toBe(false)
    await w.get('textarea').setValue('also check B')
    expect(w.find('[aria-label="停止生成"]').exists()).toBe(false)
    expect(w.get<HTMLButtonElement>('[aria-label="发送消息"]').element.disabled).toBe(false)
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(w.emitted('send')).toEqual([[{ text: 'also check B', attachments: [] }]])
    expect(w.emitted('stop')).toBeUndefined()
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('')
    expect(w.find('[aria-label="发送消息"]').exists()).toBe(false)
    expect(w.find('[aria-label="停止生成"]').exists()).toBe(true)
    await w.get('textarea').setValue('more')
    await w.get('[aria-label="发送消息"]').trigger('click')
    expect(w.emitted('send')).toHaveLength(2)
    await w.get('[aria-label="停止生成"]').trigger('click')
    expect(w.emitted('stop')).toHaveLength(1)
    w.unmount()
  })
  it('allows attachment-only messages while running', async () => {
    const wrapper = mount(ChatInput, { props: { isStreaming: true, canStop: true } })
    wrapper.vm.setText('', [{ mimeType: 'image/png', data: 'AA==' }])
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[aria-label="停止生成"]').exists()).toBe(false)
    await wrapper.get('[aria-label="发送消息"]').trigger('click')
    expect(wrapper.emitted('send')).toEqual([
      [{ text: '', attachments: [{ mimeType: 'image/png', data: 'AA==' }] }],
    ])
    expect(wrapper.find('[aria-label="停止生成"]').exists()).toBe(true)
    wrapper.unmount()
  })
  it('shows no stop button when idle', () => {
    const w = mount(ChatInput, { props: { composerKey: 'q-idle' } })
    expect(w.find('[aria-label="停止生成"]').exists()).toBe(false)
    w.unmount()
  })
  it('puts withdrawn text ahead of what is being typed and saves the draft', async () => {
    const store = useChatStore()
    const w = mount(ChatInput, { props: { isStreaming: true, composerKey: 'q-restore' } })
    await w.get('textarea').setValue('new thought')
    store.restoreToComposer('q-restore', 'queued text')
    await w.vm.$nextTick()
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('queued text\nnew thought')
    expect(store.drafts['q-restore']).toBe('queued text\nnew thought')
    expect(store.composerRestores['q-restore']).toBeUndefined()
    w.unmount()
  })
  // A map fork over a failed view: the view gives its turn back as the fork sets its text.
  it('a turn given back as a text is set comes ahead of it, nothing of either lost', async () => {
    const store = useChatStore()
    const w = mount(ChatInput, { props: { composerKey: 'q-fork' } })
    store.restoreToComposer('q-fork', 'failed edit', [{ mimeType: 'image/png', data: 'AA==' }])
    w.vm.setText('fork text', [{ mimeType: 'image/png', data: 'BB==' }])
    await w.vm.$nextTick()
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('failed edit\nfork text')
    expect(w.findAll('img')).toHaveLength(2)
    expect(store.drafts['q-fork']).toBe('failed edit\nfork text')
    expect(store.composerRestores['q-fork']).toBeUndefined()
    w.unmount()
  })
  it('picks up a restore that landed before it mounted', () => {
    const store = useChatStore()
    store.restoreToComposer('q-early', 'waiting', [{ mimeType: 'image/png', data: 'AA==' }])
    const w = mount(ChatInput, { props: { composerKey: 'q-early' } })
    expect(w.get<HTMLTextAreaElement>('textarea').element.value).toBe('waiting')
    expect(w.findAll('img')).toHaveLength(1)
    w.unmount()
  })

  it('keeps restored text and images across remounts and conversation changes', async () => {
    const store = useChatStore()
    const images = [{ mimeType: 'image/png', data: 'AA==' }]
    store.restoreToComposer('q-reload', 'withdrawn', images)
    const wrapper = mount(ChatInput, { props: { composerKey: 'q-reload' } })
    await wrapper.get('textarea').setValue('withdrawn and edited')
    await wrapper.setProps({ composerKey: 'q-other' })
    expect(wrapper.findAll('img')).toHaveLength(0)
    await wrapper.setProps({ composerKey: 'q-reload' })
    expect(wrapper.get<HTMLTextAreaElement>('textarea').element.value).toBe('withdrawn and edited')
    expect(wrapper.findAll('img')).toHaveLength(1)
    wrapper.unmount()
    const recovered = mount(ChatInput, { props: { composerKey: 'q-reload' } })
    expect(recovered.findAll('img')).toHaveLength(1)
    await recovered.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(recovered.emitted('send')).toEqual([
      [{ text: 'withdrawn and edited', attachments: images }],
    ])
    expect(store.inboxComposerDrafts['q-reload']).toBeUndefined()
    recovered.unmount()
  })

  it('updates restored attachment previews when snapshot signing finishes', async () => {
    const store = useChatStore()
    store.saveInboxComposerDraft('q-signed', 'restored', [
      { mimeType: 'image/png', data: '', s3Key: 'image/key' },
    ])
    const wrapper = mount(ChatInput, { props: { composerKey: 'q-signed' } })
    store.saveInboxComposerDraft('q-signed', 'restored', [
      { mimeType: 'image/png', data: '', s3Key: 'image/key', url: 'https://example.com/signed' },
    ])
    await wrapper.vm.$nextTick()
    expect(wrapper.get('img').attributes('src')).toBe('https://example.com/signed')
    wrapper.unmount()
  })

  it('preserves overflow images and restores the next batch after sending', async () => {
    const store = useChatStore()
    const wrapper = mount(ChatInput, { props: { composerKey: 'q-image-overflow' } })
    const images = Array.from({ length: 4 }, (_, index) => ({
      mimeType: 'image/png',
      data: 'AA==',
      name: `image-${index}`,
    }))
    store.restoreToComposer('q-image-overflow', 'first', images)
    store.restoreToComposer('q-image-overflow', 'second', images)
    await wrapper.vm.$nextTick()
    expect(wrapper.findAll('img')).toHaveLength(4)
    expect(wrapper.text()).toContain('还有 4 张退回的图片已保留')
    expect(
      store.composerRestores['q-image-overflow']?.flatMap((item) => item.attachments ?? [])
    ).toHaveLength(4)
    await wrapper.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('send')).toEqual([[{ text: 'first\nsecond', attachments: images }]])
    expect(wrapper.findAll('img')).toHaveLength(4)
    expect(wrapper.get<HTMLTextAreaElement>('textarea').element.value).toBe('')
    expect(store.composerRestores['q-image-overflow']).toBeUndefined()
    await wrapper.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(wrapper.emitted('send')).toHaveLength(2)
    wrapper.unmount()
  })
})

describe('double Escape stop shortcut', () => {
  function press(key = 'Escape', options: KeyboardEventInit = {}) {
    const event = new KeyboardEvent('keydown', { key, cancelable: true, ...options })
    window.dispatchEvent(event)
    return event
  }

  it('stops on the second press while preserving a blocked draft', async () => {
    const onStop = vi.fn()
    const wrapper = mount(ChatInput, {
      props: { isStreaming: true, canStop: true, sendDisabled: true },
      attrs: { onStop },
    })
    await wrapper.get('textarea').setValue('unfinished draft')
    expect(wrapper.find('[aria-label="停止生成"]').exists()).toBe(false)
    expect(press().defaultPrevented).toBe(false)
    expect(wrapper.emitted('stop')).toBeUndefined()
    expect(press().defaultPrevented).toBe(true)
    expect(wrapper.emitted('stop')).toHaveLength(1)
    expect(wrapper.get<HTMLTextAreaElement>('textarea').element.value).toBe('unfinished draft')
    expect(wrapper.emitted('send')).toBeUndefined()
    wrapper.unmount()
    press()
    press()
    expect(onStop).toHaveBeenCalledOnce()
  })

  it('requires consecutive presses within 500 milliseconds and ignores key repeat', () => {
    const wrapper = mount(ChatInput, { props: { canStop: true } })
    const now = vi.spyOn(performance, 'now').mockReturnValue(100)
    press()
    press('Escape', { repeat: true })
    expect(wrapper.emitted('stop')).toBeUndefined()
    now.mockReturnValue(601)
    press()
    expect(wrapper.emitted('stop')).toBeUndefined()
    press('a')
    press()
    expect(wrapper.emitted('stop')).toBeUndefined()
    press()
    expect(wrapper.emitted('stop')).toHaveLength(1)
    now.mockRestore()
    wrapper.unmount()
  })

  it('ignores composition and consumed Escape events', async () => {
    const wrapper = mount(ChatInput, { props: { canStop: true } })
    await wrapper.get('textarea').trigger('compositionstart')
    press()
    press()
    await wrapper.get('textarea').trigger('compositionend')
    press('Escape', { isComposing: true })
    press()
    const consumed = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })
    consumed.preventDefault()
    window.dispatchEvent(consumed)
    press()
    expect(wrapper.emitted('stop')).toBeUndefined()
    press()
    expect(wrapper.emitted('stop')).toHaveLength(1)
    wrapper.unmount()
  })

  it('resets across runs and conversation changes', async () => {
    const wrapper = mount(ChatInput, { props: { canStop: false, composerKey: 'esc-first' } })
    press()
    press()
    expect(wrapper.emitted('stop')).toBeUndefined()
    await wrapper.setProps({ canStop: true })
    press()
    await wrapper.setProps({ canStop: false })
    await wrapper.setProps({ canStop: true })
    press()
    expect(wrapper.emitted('stop')).toBeUndefined()
    await wrapper.setProps({ composerKey: 'esc-second' })
    press()
    expect(wrapper.emitted('stop')).toBeUndefined()
    press()
    expect(wrapper.emitted('stop')).toHaveLength(1)
    wrapper.unmount()
  })

  it('reaches a run shown in progress that streams elsewhere (reload probe, another device)', async () => {
    const wrapper = mount(ChatInput, { props: { canStop: true, isStreaming: false } })
    press()
    press()
    expect(wrapper.emitted('stop')).toHaveLength(1)
    await wrapper.get('[aria-label="停止生成"]').trigger('click')
    expect(wrapper.emitted('stop')).toHaveLength(2)
    wrapper.unmount()
  })
})

describe('iOS composer focus', () => {
  function touch(textarea: HTMLTextAreaElement, type: string, x = 20, time = 100, fingers = 1) {
    const event = new Event(type, { bubbles: true, cancelable: true })
    Object.defineProperties(event, {
      touches: {
        value:
          type === 'touchend'
            ? []
            : Array.from({ length: fingers }, () => ({ clientX: x, clientY: 20 })),
      },
      timeStamp: { value: time },
    })
    textarea.dispatchEvent(event)
    return event
  }

  function setup(userAgent = 'iPhone') {
    vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(userAgent)
    const w = mount(ChatInput, { attachTo: document.body })
    const textarea = w.get<HTMLTextAreaElement>('textarea').element
    const focus = vi.spyOn(textarea, 'focus')
    return { w, textarea, focus }
  }

  it('cancels native tap focus and focuses synchronously without scrolling', () => {
    const { w, textarea, focus } = setup()
    touch(textarea, 'touchstart')
    const end = touch(textarea, 'touchend', 20, 150)
    expect(end.defaultPrevented).toBe(true)
    expect(focus).toHaveBeenCalledWith({ preventScroll: true })
    expect(document.activeElement).toBe(textarea)
    w.unmount()
  })

  it('hides the first-focus reveal snapshot and restores the input next task', async () => {
    const { w, textarea, focus } = setup()
    textarea.style.opacity = '0.8'
    focus.mockImplementation((options) => {
      expect(textarea.style.opacity).toBe('0')
      HTMLElement.prototype.focus.call(textarea, options)
    })
    touch(textarea, 'touchstart')
    touch(textarea, 'touchend', 20, 150)
    expect(focus).toHaveBeenCalledOnce()
    expect(document.activeElement).toBe(textarea)
    await new Promise((resolve) => setTimeout(resolve, 10))
    expect(textarea.style.opacity).toBe('0.8')
    textarea.blur()
    w.unmount()
  })

  it('restores visibility if navigation unmounts during first focus', () => {
    const { w, textarea } = setup()
    touch(textarea, 'touchstart')
    touch(textarea, 'touchend', 20, 150)
    expect(textarea.style.opacity).toBe('0')
    w.unmount()
    expect(textarea.style.opacity).toBe('')
  })

  it.each(['drag', 'long-press', 'cancel', 'multi-touch', 'already-focused', 'android'])(
    'preserves native %s interaction',
    (mode) => {
      const { w, textarea, focus } = setup(mode === 'android' ? 'Android' : 'iPhone')
      if (mode === 'already-focused') textarea.focus()
      focus.mockClear()
      touch(textarea, 'touchstart', 20, 100, mode === 'multi-touch' ? 2 : 1)
      if (mode === 'drag') touch(textarea, 'touchmove', 60)
      if (mode === 'cancel') touch(textarea, 'touchcancel')
      const end = touch(textarea, 'touchend', 20, mode === 'long-press' ? 700 : 150)
      expect(end.defaultPrevented).toBe(false)
      expect(focus).not.toHaveBeenCalled()
      w.unmount()
    }
  )
})

describe('image picker over the keyboard', () => {
  function setup() {
    const w = mount(ChatInput)
    const input = w.get<HTMLInputElement>('input[type="file"]').element
    const click = vi.spyOn(input, 'click').mockImplementation(() => {})
    return { w, input, click }
  }

  it.each(['change', 'cancel'])('holds the layout until the picker ends with %s', (settle) => {
    const { w, input, click } = setup()
    w.vm.openImagePicker()
    expect(click).toHaveBeenCalledOnce()
    expect(viewport.hold).toHaveBeenCalledOnce()
    expect(viewport.release).not.toHaveBeenCalled()
    input.dispatchEvent(new Event(settle))
    expect(viewport.release).toHaveBeenCalledOnce()
    input.dispatchEvent(new Event(settle === 'change' ? 'cancel' : 'change'))
    expect(viewport.release).toHaveBeenCalledOnce()
    w.unmount()
  })

  it('does not hold when no more images fit', async () => {
    const { w, click } = setup()
    w.vm.setText(
      '',
      Array.from({ length: 4 }, () => ({ mimeType: 'image/png', data: 'AA==' }))
    )
    await w.vm.$nextTick()
    w.vm.openImagePicker()
    expect(click).not.toHaveBeenCalled()
    expect(viewport.hold).not.toHaveBeenCalled()
    w.unmount()
  })
})

// Event shapes recorded on an iPhone third-party keyboard under enterkeyhint=send:
// tap = Enter keydown, long-press newline = keydown key "\n\n" / keyCode 229.
describe('soft keyboard return key', () => {
  it('asks the keyboard for a send key', () => {
    const w = mount(ChatInput)
    expect(w.get('textarea').attributes('enterkeyhint')).toBe('send')
    w.unmount()
  })

  it('keeps a long-press newline in the draft instead of sending', async () => {
    const w = mount(ChatInput, { props: { composerKey: 'ime-newline' } })
    await w.get('textarea').setValue('第一行')
    const newline = new KeyboardEvent('keydown', { key: '\n\n', keyCode: 229, cancelable: true })
    w.get('textarea').element.dispatchEvent(newline)
    expect(newline.defaultPrevented).toBe(false)
    expect(w.emitted('send')).toBeUndefined()
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(w.emitted('send')).toEqual([[{ text: '第一行', attachments: [] }]])
    w.unmount()
  })
})

describe('composer copy', () => {
  it('prompts in Chinese without advertising a command palette', () => {
    const w = mount(ChatInput, { props: { integrated: true } })
    expect(w.get('textarea').attributes('placeholder')).toBe('输入消息')
    w.unmount()
  })
  it('omits inline keycap hints and switches the send button title to queueing while running', async () => {
    const w = mount(ChatInput, { props: { integrated: true } })
    expect(w.find('.chat-input-shortcut').exists()).toBe(false)
    expect(w.get('[aria-label="发送消息"]').attributes('title')).toBe('发送消息')
    await w.setProps({ isStreaming: true })
    expect(w.get('[aria-label="发送消息"]').attributes('title')).toBe('排队发送，下一步送达')
    w.unmount()
  })
  it('keeps send disabled until there is something to send', async () => {
    const w = mount(ChatInput, { props: { composerKey: 'copy-empty' } })
    const send = () => w.get<HTMLButtonElement>('[aria-label="发送消息"]').element
    expect(send().disabled).toBe(true)
    await w.get('textarea').setValue('hi')
    expect(send().disabled).toBe(false)
    w.unmount()
  })
})

// A branch that ended short: the empty composer's send button is 继续; typing
// turns it back into send, and Enter never continues by accident.
describe('continue in place of send', () => {
  it('shows 继续 while empty, send once there is text, and back when cleared', async () => {
    const w = mount(ChatInput, { props: { canContinue: true, composerKey: 'c-continue' } })
    expect(w.find('[aria-label="发送消息"]').exists()).toBe(false)
    await w.get('[data-testid="continue-run"]').trigger('click')
    expect(w.emitted('continue')).toHaveLength(1)
    await w.get('textarea').setValue('换个方向')
    expect(w.find('[data-testid="continue-run"]').exists()).toBe(false)
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(w.emitted('send')).toHaveLength(1)
    expect(w.emitted('continue')).toHaveLength(1)
    expect(w.find('[data-testid="continue-run"]').exists()).toBe(true)
    w.unmount()
  })

  it('Enter in an empty composer does not continue', async () => {
    const w = mount(ChatInput, { props: { canContinue: true, composerKey: 'c-enter' } })
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(w.emitted('continue')).toBeUndefined()
    w.unmount()
  })

  it('not offered while streaming or when the branch can not continue', () => {
    for (const props of [
      { canContinue: true, isStreaming: true, canStop: true },
      { canContinue: false },
    ]) {
      const w = mount(ChatInput, { props: { ...props, composerKey: 'c-none' } })
      expect(w.find('[data-testid="continue-run"]').exists()).toBe(false)
      w.unmount()
    }
  })
})

describe('draft: tells its card whether there is something to send', () => {
  const last = (w: ReturnType<typeof mount>) => w.emitted('draft')?.at(-1)
  it('reports empty at once, then follows typing, clearing and sending', async () => {
    const w = mount(ChatInput, { props: { composerKey: 'draft-flag' } })
    expect(w.emitted('draft')).toEqual([[false]])
    await w.get('textarea').setValue('看下这个报错')
    expect(last(w)).toEqual([true])
    await w.get('textarea').setValue('   ')
    expect(last(w)).toEqual([false])
    await w.get('textarea').setValue('再来')
    await w.get('textarea').trigger('keydown', { key: 'Enter' })
    expect(last(w)).toEqual([false])
    // One event per change, not per keystroke.
    expect(w.emitted('draft')).toEqual([[false], [true], [false], [true], [false]])
    w.unmount()
  })
  it('a restored draft counts from the start', () => {
    useChatStore().drafts['draft-restored'] = '没写完的'
    const w = mount(ChatInput, { props: { composerKey: 'draft-restored' } })
    expect(w.emitted('draft')).toEqual([[true]])
    w.unmount()
  })
})

describe('composer height follows its lines', () => {
  // jsdom has no layout: model a textarea of 20px lines, 4px of border, whose
  // scrollHeight is the content height but never less than the box it is given.
  const LINE = 20
  const BORDER = 4
  function layout(textarea: HTMLTextAreaElement) {
    const contentHeight = () => textarea.value.split('\n').length * LINE
    const boxHeight = () =>
      textarea.style.height === 'auto' || !textarea.style.height
        ? contentHeight() + BORDER
        : parseFloat(textarea.style.height)
    const reads = { auto: 0 }
    Object.defineProperty(textarea, 'offsetHeight', { configurable: true, get: boxHeight })
    Object.defineProperty(textarea, 'clientHeight', {
      configurable: true,
      get: () => boxHeight() - BORDER,
    })
    Object.defineProperty(textarea, 'scrollHeight', {
      configurable: true,
      get: () => {
        if (textarea.style.height === 'auto') reads.auto++
        return Math.max(contentHeight(), boxHeight() - BORDER)
      },
    })
    textarea.getBoundingClientRect = () => ({ height: boxHeight() }) as DOMRect
    return reads
  }
  const expected = (text: string) => `${Math.min(text.split('\n').length * LINE + BORDER, 160)}px`
  // The height moves on the layout spring: run its frames until it rests.
  let now = 0
  let frames: FrameRequestCallback[] = []
  beforeEach(() => {
    now = 0
    frames = []
    vi.spyOn(performance, 'now').mockImplementation(() => now)
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => frames.push(cb))
    vi.stubGlobal('cancelAnimationFrame', () => {})
  })
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })
  const settle = () => {
    for (let i = 0; frames.length && i < 600; i++) {
      now += 1000 / 60
      const run = frames
      frames = []
      for (const cb of run) cb(now)
    }
  }
  async function type(textarea: HTMLTextAreaElement, text: string, caret = text.length) {
    textarea.value = text
    textarea.setSelectionRange(caret, caret)
    textarea.dispatchEvent(new Event('input'))
    settle()
  }

  it('matches a full measurement through typing, new lines, deleting and replacing', async () => {
    const w = mount(ChatInput, { props: { composerKey: 'height' } })
    const textarea = w.get<HTMLTextAreaElement>('textarea').element
    layout(textarea)
    const steps: Array<[string, number?]> = [
      ['a'],
      ['ab'],
      ['ab\n'],
      ['ab\nc'],
      ['ab\nc\nd\ne'],
      // Delete a line.
      ['ab\nc\nd'],
      // Insert in the middle.
      ['ab\nXc\nd', 4],
      // Replace a multi-line selection with longer text on one line.
      ['ab-replaced-with-a-longer-line'],
      ['1\n2\n3\n4\n5\n6\n7\n8\n9'],
      [''],
    ]
    for (const [text, caret] of steps) {
      await type(textarea, text, caret)
      expect(textarea.style.height, JSON.stringify(text)).toBe(expected(text))
    }
    w.unmount()
  })

  it('does not lay out at height auto while typing within a line', async () => {
    const w = mount(ChatInput, { props: { composerKey: 'height-fast' } })
    const textarea = w.get<HTMLTextAreaElement>('textarea').element
    const reads = layout(textarea)
    await type(textarea, 'h')
    const afterFirst = reads.auto
    for (const text of ['he', 'hel', 'hell', 'hello']) await type(textarea, text)
    expect(reads.auto).toBe(afterFirst)
    // A new line still measures and grows.
    await type(textarea, 'hello\nworld')
    expect(reads.auto).toBeGreaterThan(afterFirst)
    expect(textarea.style.height).toBe(expected('hello\nworld'))
    w.unmount()
  })

  it('typing within a line while the height springs keeps its course to the new height', async () => {
    const w = mount(ChatInput, { props: { composerKey: 'height-moving' } })
    const textarea = w.get<HTMLTextAreaElement>('textarea').element
    const reads = layout(textarea)
    await type(textarea, 'a')
    // A new line starts the spring; type on before it rests.
    textarea.value = 'a\nb'
    textarea.setSelectionRange(3, 3)
    textarea.dispatchEvent(new Event('input'))
    now += 1000 / 60
    const run = frames
    frames = []
    for (const cb of run) cb(now)
    const moving = parseFloat(textarea.style.height)
    expect(moving).toBeLessThan(44)
    const before = reads.auto
    for (const text of ['a\nbc', 'a\nbcd']) {
      textarea.value = text
      textarea.setSelectionRange(text.length, text.length)
      textarea.dispatchEvent(new Event('input'))
    }
    // No re-measure, and the motion is not restarted or stopped.
    expect(reads.auto).toBe(before)
    expect(frames.length).toBeGreaterThan(0)
    settle()
    expect(textarea.style.height).toBe(expected('a\nbcd'))
    w.unmount()
  })
})
