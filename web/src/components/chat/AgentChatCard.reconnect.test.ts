import { flushPromises, mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { defineComponent, ref } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AgentChatCard from './AgentChatCard.vue'
import { fetchAgents, fetchRegistrySkills, fetchRegistryTools } from '@/features/agent/api/agentApi'

vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/features/chat', () => ({
  useModelManagement: () => ({
    models: ref([{ id: 'model-a', name: 'A', description: '' }]),
  }),
}))
// The model list as the rules read it: the same one model, no channels.
vi.mock('@/features/settings/models/useModelWorld', () => ({
  useModelWorld: () =>
    ref({
      entries: [],
      catalog: [{ id: 'model-a', name: 'A' }],
      machines: [],
      machinesLoaded: false,
    }),
}))
vi.mock('@/features/agent/api/agentApi', () => ({
  fetchAgents: vi.fn(),
  fetchRegistryTools: vi.fn(),
  fetchRegistrySkills: vi.fn(),
  patchAgentOverrides: vi.fn(),
}))

const ChatCard = defineComponent({
  props: { sendDisabled: Boolean },
  methods: { canShare: () => false, startShare: () => {} },
  template:
    '<div><button data-send :disabled="sendDisabled" /><slot name="composer-toolbar" /></div>',
})
const ComposerResponder = defineComponent({
  props: { state: { type: String, default: undefined } },
  emits: ['retry'],
  template: `<button data-responder :data-state="state ?? ''" @click="$emit('retry')" />`,
})

const backendDown = () => {
  vi.mocked(fetchAgents).mockRejectedValue(new Error('500'))
  vi.mocked(fetchRegistryTools).mockRejectedValue(new Error('500'))
  vi.mocked(fetchRegistrySkills).mockRejectedValue(new Error('500'))
}
const backendUp = () => {
  vi.mocked(fetchAgents).mockResolvedValue({ agents: [] })
  vi.mocked(fetchRegistryTools).mockResolvedValue({ tools: [] })
  vi.mocked(fetchRegistrySkills).mockResolvedValue({ skills: [] })
}

async function setup(connected: boolean) {
  const w = mount(AgentChatCard, {
    props: { messages: [], conversationId: 'c', connected },
    global: {
      plugins: [createPinia()],
      stubs: {
        ChatCard,
        ComposerResponder,
        ConversationMap: true,
        SaveAgentDialog: true,
      },
    },
  })
  await flushPromises()
  return w
}
const sendDisabled = (w: Awaited<ReturnType<typeof setup>>) =>
  w.get('[data-send]').attributes('disabled') !== undefined
const uploadDisabled = (w: Awaited<ReturnType<typeof setup>>) =>
  w.get('[aria-label="上传文件或图片"]').attributes('disabled') !== undefined
const responderState = (w: Awaited<ReturnType<typeof setup>>) =>
  w.get('[data-responder]').attributes('data-state')

describe('AgentChatCard configuration after a server outage', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.clearAllMocks()
  })

  it('reloads a failed configuration once the server is reachable again', async () => {
    backendDown()
    const w = await setup(false)
    expect(sendDisabled(w)).toBe(true)
    expect(uploadDisabled(w)).toBe(true)
    expect(responderState(w)).toBe('failed')

    backendUp()
    await w.setProps({ connected: true })
    await flushPromises()

    expect(fetchAgents).toHaveBeenCalledTimes(2)
    expect(fetchRegistryTools).toHaveBeenCalledTimes(2)
    expect(sendDisabled(w)).toBe(false)
    expect(uploadDisabled(w)).toBe(false)
    expect(responderState(w)).toBe('')
    w.unmount()
  })

  it('reloads once per recovery, again only after another outage', async () => {
    backendDown()
    const w = await setup(false)
    // Still down when the feed first comes back: the reload fails too.
    await w.setProps({ connected: true })
    await flushPromises()
    expect(fetchAgents).toHaveBeenCalledTimes(2)
    expect(sendDisabled(w)).toBe(true)

    backendUp()
    await w.setProps({ connected: false })
    await flushPromises()
    expect(fetchAgents).toHaveBeenCalledTimes(2)
    await w.setProps({ connected: true })
    await flushPromises()
    expect(fetchAgents).toHaveBeenCalledTimes(3)
    expect(sendDisabled(w)).toBe(false)
    w.unmount()
  })

  it('does not reload a configuration that loaded', async () => {
    backendUp()
    const w = await setup(true)
    expect(sendDisabled(w)).toBe(false)

    await w.setProps({ connected: false })
    await w.setProps({ connected: true })
    await flushPromises()

    expect(fetchAgents).toHaveBeenCalledTimes(1)
    expect(fetchRegistryTools).toHaveBeenCalledTimes(1)
    expect(sendDisabled(w)).toBe(false)
    w.unmount()
  })

  it('still reloads on the manual retry while the feed has not reconnected', async () => {
    backendDown()
    const w = await setup(false)
    expect(sendDisabled(w)).toBe(true)

    backendUp()
    await w.get('[data-responder]').trigger('click')
    await flushPromises()

    expect(fetchAgents).toHaveBeenCalledTimes(2)
    expect(sendDisabled(w)).toBe(false)
    expect(responderState(w)).toBe('')
    w.unmount()
  })
})
