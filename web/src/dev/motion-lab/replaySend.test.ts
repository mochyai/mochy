import { createPinia } from 'pinia'
import { createApp, defineComponent, h } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import { provideChatActionsSlot, bindReplayChatActions, type ShellActions } from './replayActions'
import { replayChatAction } from './replayAction'

// A recording keeps a send as its action's arguments; every recording, whichever shape
// the send had when it was made, replays as the one send the person made.
describe('replaying a send', () => {
  it('replays a send as the one send it was, from a recording of any shape', async () => {
    const sendMessage = vi.fn(async () => {})
    const regenerateMessage = vi.fn(async () => {})
    const continueRun = vi.fn(async () => {})
    const editMessage = vi.fn(async () => {})
    const source = {
      sendMessage,
      regenerateMessage,
      continueRun,
      editMessage,
      stopStreaming: vi.fn(),
    } as unknown as ShellActions
    const app = createApp(
      defineComponent({
        setup() {
          bindReplayChatActions(source)
          return () => h('div')
        },
      })
    )
    app.use(createPinia())
    const slot = provideChatActionsSlot(app)
    app.mount(document.createElement('div'))

    const image = { mimeType: 'image/png', data: '', s3Key: 'u/a.png' }
    const expected = {
      text: 'hi',
      attachments: [image],
      selection: { kind: 'temporary', chat: false, model: 'm1', imageModel: 'g' },
    }
    // Current typed selection shape
    await replayChatAction(slot, 'sendMessage', [expected])
    // Legacy flat object shape
    const legacyFlat = {
      text: 'hi',
      model: 'm1',
      attachments: [image],
      mode: 'agent',
      imageModel: 'g',
    }
    await replayChatAction(slot, 'sendMessage', [legacyFlat])
    // Legacy positional shape
    const legacyPositional = [
      'hi',
      'm1',
      undefined,
      [image],
      undefined,
      undefined,
      undefined,
      'agent',
    ]
    await replayChatAction(slot, 'sendMessage', [...legacyPositional, { imageModel: 'g' }])

    expect(sendMessage).toHaveBeenCalledTimes(3)
    for (const [call] of sendMessage.mock.calls as unknown as [unknown][])
      expect(call).toEqual(expected)

    // Legacy regenerate / continue / edit recorded settings also normalize to NativeAgentSelection
    await replayChatAction(slot, 'regenerateMessage', [
      's1',
      'a1',
      { agent: 'p1', mode: 'chat', model: 'm1' },
    ])
    expect(regenerateMessage).toHaveBeenCalledWith('s1', 'a1', {
      kind: 'preset',
      presetId: 'p1',
      chat: true,
      overrides: { model: 'm1' },
    })
    await replayChatAction(slot, 'continueRun', ['s1', {}])
    expect(continueRun).toHaveBeenCalledWith('s1', undefined)
    await replayChatAction(slot, 'editMessage', [
      's1',
      'u1',
      'next',
      { model: 'm1', mode: 'agent' },
    ])
    expect(editMessage).toHaveBeenCalledWith('s1', 'u1', 'next', {
      kind: 'temporary',
      chat: false,
      model: 'm1',
    })

    // Legacy model-only recording translates to Chat mode (builtin:chat);
    // legacy mode='agent' + standalone systemPrompt preserves systemPrompt without agentConfig.
    await replayChatAction(slot, 'sendMessage', [{ text: 'chat-only', model: 'm1' }])
    expect(sendMessage).toHaveBeenLastCalledWith({
      text: 'chat-only',
      selection: { kind: 'temporary', chat: true, model: 'm1' },
    })
    await replayChatAction(slot, 'sendMessage', [
      { text: 'agent-prompt', model: 'm1', mode: 'agent', systemPrompt: 'Be terse.' },
    ])
    expect(sendMessage).toHaveBeenLastCalledWith({
      text: 'agent-prompt',
      selection: { kind: 'temporary', chat: false, model: 'm1', systemPrompt: 'Be terse.' },
    })

    // Unknown action names are rejected by RECORDED_CHAT_ACTIONS whitelist.
    expect(() => replayChatAction(slot, 'notARecordedAction', [])).toThrow('未知聊天操作')
    app.unmount()
  })
})
