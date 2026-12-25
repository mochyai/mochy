import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const machineApi = vi.hoisted(() => ({
  fetchMachines: vi.fn(),
  fetchSessionMachine: vi.fn(),
  putSessionMachine: vi.fn(),
  fetchDefaultMachine: vi.fn(),
  putDefaultMachine: vi.fn(),
}))
vi.mock('@/features/machines/api/machineApi', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/features/machines/api/machineApi')>()),
  ...machineApi,
}))

import SessionPanel from './SessionPanel.vue'
import { summarizeUsage } from '@/features/chat/usage'
import type { DraftConfig } from '@/features/agent/sessionTypes'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { useModelCatalogStore } from '@/features/provider'
import { model as catalogModel } from '@/components/settings/agents/agentPages.testkit'
import { draft as makeDraft } from './testSupport'

let wrapper: VueWrapper | undefined

beforeEach(() => {
  setActivePinia(createPinia())
  machineApi.fetchMachines.mockResolvedValue([])
  machineApi.fetchSessionMachine.mockResolvedValue('')
  machineApi.putSessionMachine.mockResolvedValue('')
  machineApi.fetchDefaultMachine.mockResolvedValue({ machineId: '', hostId: '', sandbox: true })
  machineApi.putDefaultMachine.mockResolvedValue('')
  useModelCatalogStore().models = [
    catalogModel('gpt-image', 'GPT Image', {
      modalities: { in: ['text'], out: ['image'] },
    }),
    catalogModel('nano-banana', 'Nano Banana', {
      modalities: { in: ['text'], out: ['image'] },
    }),
  ]
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

const openToolsSection = async (w: VueWrapper) => {
  const tile = w.findAll('button').find((b) => b.text().includes('能力'))
  expect(tile).toBeDefined()
  await tile!.trigger('click')
  await flushPromises()
}

describe('SessionPanel capabilities and global default image model drill-in', () => {
  it('shows info on demand, drills into level-3 global default image model, and saves through preferenceStore', async () => {
    const prefs = usePreferenceStore()
    const save = vi.spyOn(prefs, 'setDefaultImageModel').mockImplementation(async (id: string) => {
      prefs.defaultImageModel = id
    })
    let model: DraftConfig = makeDraft({ tools: ['web', 'image'] })
    wrapper = mount(SessionPanel, {
      attachTo: document.body,
      props: {
        open: true,
        conversationId: 'thread-img',
        mode: 'agent',
        tools: [
          { id: 'web', name: '联网搜索', description: '搜索与读取网页' },
          { id: 'image', name: '画图', description: '按需生成与编辑图片' },
        ],
        skills: [],
        usage: summarizeUsage([], 128_000),
        canShare: false,
        manageLabel: '管理 Agent',
        running: [],
        ended: [],
        monitors: { active: [], ended: [] },
        draft: model,
        onUpdateTools: (nextTools: string[]) => {
          model = { ...model, tools: nextTools }
          void wrapper?.setProps({ draft: model })
        },
        onUpdateSkills: (nextSkills: string[]) => {
          model = { ...model, skills: nextSkills }
          void wrapper?.setProps({ draft: model })
        },
      },
    })
    await flushPromises()

    await openToolsSection(wrapper)

    // Descriptions stay hidden until the info button is toggled.
    expect(wrapper.find('[data-cap-desc="web"]').exists()).toBe(false)
    await wrapper.get('[data-cap-info="web"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-cap-desc="web"]').text()).toBe('搜索与读取网页')

    // Image row shows current global default and drills into level-3 picker page.
    const trigger = wrapper.get('[data-testid="session-image-model-trigger"]')
    expect(trigger.text()).toContain('全局默认 · 自动')

    await trigger.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('默认画图模型')

    await wrapper.get('[data-image-model="nano-banana"]').trigger('click')
    await flushPromises()
    expect(save).toHaveBeenCalledWith('nano-banana')

    // Back returns to Capabilities showing the updated global default.
    await wrapper.get('button[aria-label="返回"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="session-image-model-trigger"]').text()).toContain(
      '全局默认 · Nano Banana'
    )
  })

  it('hides the default image model shortcut while the image tool group is turned off', async () => {
    const model: DraftConfig = makeDraft({ tools: ['web'] })
    wrapper = mount(SessionPanel, {
      attachTo: document.body,
      props: {
        open: true,
        conversationId: 'thread-no-img',
        mode: 'agent',
        tools: [
          { id: 'web', name: '联网搜索', description: '' },
          { id: 'image', name: '画图', description: '' },
        ],
        skills: [],
        usage: summarizeUsage([], 128_000),
        canShare: false,
        manageLabel: '管理 Agent',
        running: [],
        ended: [],
        monitors: { active: [], ended: [] },
        draft: model,
      },
    })
    await flushPromises()

    await openToolsSection(wrapper)

    expect(wrapper.find('[data-testid="session-image-model-trigger"]').exists()).toBe(false)
  })

  it('steps back from level-3 image model to tools on Escape and resets to tile grid on close', async () => {
    const model: DraftConfig = makeDraft({ tools: ['web', 'image'] })
    wrapper = mount(SessionPanel, {
      attachTo: document.body,
      props: {
        open: true,
        conversationId: 'thread-drawer',
        mode: 'agent',
        tools: [
          { id: 'web', name: '联网搜索', description: '' },
          { id: 'image', name: '画图', description: '' },
        ],
        skills: [],
        usage: summarizeUsage([], 128_000),
        canShare: false,
        manageLabel: '管理 Agent',
        running: [],
        ended: [],
        monitors: { active: [], ended: [] },
        draft: model,
      },
    })
    await flushPromises()

    await openToolsSection(wrapper)
    await wrapper.get('[data-testid="session-image-model-trigger"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[role="menu"][aria-label="默认画图模型"]').exists()).toBe(true)

    // Escape steps back to tools without closing the popover.
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.find('[data-testid="session-image-model-trigger"]').exists()).toBe(true)

    // Closing while on level-3 resets page back to the tile grid for next open.
    await wrapper.get('[data-testid="session-image-model-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="session-tile-grid"]').exists()).toBe(true)
  })
})
