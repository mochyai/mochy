import { mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ComposerResponder from './ComposerResponder.vue'
import { TEMPORARY_ID } from '@/features/agent/composables/useAgentSession'
import type { WorkMode } from '@/features/agent/sessionTypes'
import type { Model } from '@/shared/types'

vi.mock('@/shared/motion/sharedSpring', () => ({
  layoutSize: (el: HTMLElement) => ({
    width: el.style.width ? parseFloat(el.style.width) : (el.textContent?.length ?? 0) * 10,
    height: 28,
  }),
  sharedSpring: () => ({ to: vi.fn() }),
}))

const textModel: Model = {
  id: 'claude-sonnet',
  name: 'Claude Sonnet',
  description: '',
  modalities: { in: ['text', 'image'], out: ['text'] },
  supportsTools: true,
}
const pureImageModel: Model = {
  id: 'gpt-image',
  name: 'GPT Image',
  description: '',
  modalities: { in: ['text', 'image'], out: ['image'] },
  supportsTools: false,
}
const multimodalImageModel: Model = {
  id: 'nano-banana',
  name: 'Nano Banana',
  description: '',
  modalities: { in: ['text', 'image'], out: ['text', 'image'] },
  supportsTools: false,
}
const models: Model[] = [textModel, pureImageModel, multimodalImageModel]

const temporary = { id: TEMPORARY_ID, name: '临时 Agent', status: '默认配置', model: '' }
const reviewer = { id: 'reviewer', name: 'Reviewer', status: '已保存', model: 'claude-sonnet' }

let wrapper: VueWrapper | undefined
beforeEach(() => {
  localStorage.clear()
  HTMLElement.prototype.setPointerCapture = vi.fn()
})
afterEach(() => wrapper?.unmount())

function mountImageResponder(
  props: Partial<{
    model: string
    mode: WorkMode
    activeId: string
    currentName: string
    modified: boolean
    models: Model[]
    instances: (typeof temporary)[]
    settingsLabel: string
  }> = {}
) {
  wrapper = mount(ComposerResponder, {
    attachTo: document.body,
    props: {
      model: 'claude-sonnet',
      mode: 'chat',
      activeId: TEMPORARY_ID,
      currentName: '临时 Agent',
      modified: false,
      models,
      instances: [temporary],
      settingsLabel: '模型设置',
      'onUpdate:model': (model: string) => {
        void wrapper?.setProps({ model })
      },
      ...props,
    },
  })
  return wrapper
}

async function dispatchPointer(w: VueWrapper, el: Element, type: string, clientX: number) {
  el.dispatchEvent(new MouseEvent(type, { bubbles: true, button: 0, clientX }))
  await w.vm.$nextTick()
}

describe('ComposerResponder image capability presentation', () => {
  it('separates Chat models into 对话 and 画图 tabs, landing on 画图 for image models without 多轮 badges', async () => {
    const w = mountImageResponder({
      model: 'gpt-image',
      currentName: 'GPT Image',
      settingsLabel: '「GPT Image」的设置',
    })

    await w.get('[data-testid="responder"]').trigger('click')

    const tablist = w.get('[role="tablist"][aria-label="模型类别"]')
    const textTab = tablist.get('[data-testid="chat-tab-text"]')
    const imageTab = tablist.get('[data-testid="chat-tab-image"]')
    expect(textTab.text()).toContain('对话')
    expect(textTab.text()).toContain('1')
    expect(imageTab.text()).toContain('画图')
    expect(imageTab.text()).toContain('2')
    expect(textTab.attributes('aria-selected')).toBe('false')
    expect(textTab.attributes('tabindex')).toBe('-1')
    expect(imageTab.attributes('aria-selected')).toBe('true')
    expect(imageTab.attributes('tabindex')).toBe('0')

    // Only the active tab's models are mounted in the DOM.
    expect(
      w.findAll('[role="option"][data-model]').map((el) => el.attributes('data-model'))
    ).toEqual(['gpt-image', 'nano-banana'])

    const pureItem = w.get('[data-model="gpt-image"]')
    expect(pureItem.find('[data-testid="model-badge-image"]').exists()).toBe(false)
    expect(pureItem.find('[data-testid="model-badge-multimodal-image"]').exists()).toBe(false)
    expect(pureItem.text()).not.toContain('多轮')

    const multimodalItem = w.get('[data-model="nano-banana"]')
    expect(multimodalItem.find('[data-testid="model-badge-multimodal-image"]').exists()).toBe(false)
    expect(multimodalItem.text()).not.toContain('多轮')

    // Switching to 对话 unmounts image rows and mounts only conversation models.
    await textTab.trigger('click')
    expect(textTab.attributes('aria-selected')).toBe('true')
    expect(imageTab.attributes('aria-selected')).toBe('false')
    expect(
      w.findAll('[role="option"][data-model]').map((el) => el.attributes('data-model'))
    ).toEqual(['claude-sonnet'])

    const agentSwitch = w.get('[aria-label="切换为 Agent"]')
    expect(agentSwitch.attributes('disabled')).toBeUndefined()
    expect(agentSwitch.attributes('title')).toBe('切换为 Agent（将自动切回兼容模型）')
    expect(agentSwitch.classes()).not.toContain('is-muted')
    await agentSwitch.trigger('click')
    expect(w.emitted('mode-change')).toEqual([['agent']])
  })

  it('opens on 对话 for text or empty selection and on 画图 for multimodal image models', async () => {
    const w = mountImageResponder({ model: 'claude-sonnet' })
    await w.get('[data-testid="responder"]').trigger('click')
    expect(w.get('[data-testid="chat-tab-text"]').attributes('aria-selected')).toBe('true')
    expect(
      w.findAll('[role="option"][data-model]').map((el) => el.attributes('data-model'))
    ).toEqual(['claude-sonnet'])

    // Pick a multimodal image model, closing the menu; reopening lands on 画图.
    await w.get('[data-testid="chat-tab-image"]').trigger('click')
    await w.get('[data-model="nano-banana"]').trigger('click')
    expect(w.emitted('update:model')).toEqual([['nano-banana']])
    expect(w.get('[data-testid="responder"]').attributes('aria-expanded')).toBe('false')

    await w.get('[data-testid="responder"]').trigger('click')
    expect(w.get('[data-testid="chat-tab-image"]').attributes('aria-selected')).toBe('true')
    expect(w.get('[data-model="nano-banana"]').attributes('aria-selected')).toBe('true')
    w.unmount()

    const emptyW = mountImageResponder({ model: '' })
    await emptyW.get('[data-testid="responder"]').trigger('click')
    expect(emptyW.get('[data-testid="chat-tab-text"]').attributes('aria-selected')).toBe('true')
  })

  it('supports roving ArrowLeft/ArrowRight/Home/End keyboard navigation on the Chat tablist', async () => {
    const w = mountImageResponder({ model: 'claude-sonnet' })
    await w.get('[data-testid="responder"]').trigger('click')

    const textTab = w.get('[data-testid="chat-tab-text"]')
    const imageTab = w.get('[data-testid="chat-tab-image"]')
    ;(textTab.element as HTMLElement).focus()

    await textTab.trigger('keydown', { key: 'ArrowRight' })
    await w.vm.$nextTick()
    expect(imageTab.attributes('aria-selected')).toBe('true')
    expect(imageTab.attributes('tabindex')).toBe('0')
    expect(textTab.attributes('tabindex')).toBe('-1')
    expect(document.activeElement).toBe(imageTab.element)
    expect(
      w.findAll('[role="option"][data-model]').map((el) => el.attributes('data-model'))
    ).toEqual(['gpt-image', 'nano-banana'])

    await imageTab.trigger('keydown', { key: 'ArrowLeft' })
    await w.vm.$nextTick()
    expect(textTab.attributes('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(textTab.element)

    await textTab.trigger('keydown', { key: 'End' })
    await w.vm.$nextTick()
    expect(imageTab.attributes('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(imageTab.element)

    await imageTab.trigger('keydown', { key: 'Home' })
    await w.vm.$nextTick()
    expect(textTab.attributes('aria-selected')).toBe('true')
    expect(document.activeElement).toBe(textTab.element)
  })

  it('supports same-direction thumb drag on the Chat tab pill and suppresses trailing click', async () => {
    const w = mountImageResponder({ model: 'claude-sonnet' })
    await w.get('[data-testid="responder"]').trigger('click')

    const textTab = w.get('[data-testid="chat-tab-text"]')
    const imageTab = w.get('[data-testid="chat-tab-image"]')

    // Drag right from 对话 -> 画图.
    await dispatchPointer(w, textTab.element, 'pointerdown', 10)
    await dispatchPointer(w, textTab.element, 'pointermove', 50)
    await dispatchPointer(w, textTab.element, 'pointerup', 50)
    expect(imageTab.attributes('aria-selected')).toBe('true')

    // Trailing pointer click on the original tab is suppressed.
    textTab.element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }))
    await w.vm.$nextTick()
    expect(imageTab.attributes('aria-selected')).toBe('true')

    // Drag left from 画图 -> 对话.
    await dispatchPointer(w, imageTab.element, 'pointerdown', 100)
    await dispatchPointer(w, imageTab.element, 'pointermove', 50)
    await dispatchPointer(w, imageTab.element, 'pointerup', 50)
    expect(textTab.attributes('aria-selected')).toBe('true')

    // Trailing pointer click on 画图 is suppressed too.
    imageTab.element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }))
    await w.vm.$nextTick()
    expect(textTab.attributes('aria-selected')).toBe('true')

    // Dragging on list rows does not switch tabs.
    const row = w.get('[data-model="claude-sonnet"]')
    await dispatchPointer(w, row.element, 'pointerdown', 100)
    await dispatchPointer(w, row.element, 'pointermove', 10)
    await dispatchPointer(w, row.element, 'pointerup', 10)
    expect(textTab.attributes('aria-selected')).toBe('true')
  })

  it('hides the Chat tablist and renders models directly when only one bucket exists', async () => {
    const textOnly = mountImageResponder({
      model: 'claude-sonnet',
      models: [textModel],
    })
    await textOnly.get('[data-testid="responder"]').trigger('click')
    expect(textOnly.find('[role="tablist"]').exists()).toBe(false)
    expect(textOnly.find('[role="tabpanel"]').exists()).toBe(false)
    expect(
      textOnly.findAll('[role="option"][data-model]').map((el) => el.attributes('data-model'))
    ).toEqual(['claude-sonnet'])
    textOnly.unmount()

    // Image-only catalog with no selected model still renders the image models (never empty).
    const imageOnly = mountImageResponder({
      model: '',
      models: [pureImageModel, multimodalImageModel],
    })
    await imageOnly.get('[data-testid="responder"]').trigger('click')
    expect(imageOnly.find('[role="tablist"]').exists()).toBe(false)
    expect(
      imageOnly.findAll('[role="option"][data-model]').map((el) => el.attributes('data-model'))
    ).toEqual(['gpt-image', 'nano-banana'])
    expect(imageOnly.get('[data-model="nano-banana"]').text()).not.toContain('多轮')
    expect(imageOnly.get('[data-model="gpt-image"]').text()).not.toContain('多轮')
  })

  it('locks the tallest observed panel viewport height while open and releases it on close', async () => {
    const w = mountImageResponder({ model: 'claude-sonnet' })
    await w.get('[data-testid="responder"]').trigger('click')

    const viewport = w.get('[role="tabpanel"]').element.parentElement as HTMLElement
    // jsdom reports offsetHeight === 0: never sets a 0px min-height.
    expect(viewport.style.minHeight).toBe('')

    Object.defineProperty(viewport, 'offsetHeight', { configurable: true, get: () => 260 })
    await w.get('[data-testid="chat-tab-image"]').trigger('click')
    expect(viewport.style.minHeight).toBe('260px')

    // Closing unmounts the menu, releasing the session min-height for the next open.
    await w.get('[data-testid="responder"]').trigger('click')
    await w.get('[data-testid="responder"]').trigger('click')
    const reopenedViewport = w.get('[role="tabpanel"]').element.parentElement as HTMLElement
    expect(reopenedViewport.style.minHeight).toBe('')
  })

  it('filters Agent mode model choices by supportsAgentTools in both temp-only and drill-in flows', async () => {
    const tempW = mountImageResponder({
      mode: 'agent',
      model: 'claude-sonnet',
      instances: [temporary],
    })
    await tempW.get('[data-testid="responder"]').trigger('click')
    expect(tempW.findAll('[data-model]').map((el) => el.attributes('data-model'))).toEqual([
      'claude-sonnet',
    ])
    tempW.unmount()

    const savedW = mountImageResponder({
      mode: 'agent',
      model: 'claude-sonnet',
      instances: [temporary, reviewer],
    })
    await savedW.get('[data-testid="responder"]').trigger('click')
    await savedW.get('[data-testid="agent-model-entry"]').trigger('click')
    expect(savedW.findAll('[data-model]').map((el) => el.attributes('data-model'))).toEqual([
      'claude-sonnet',
    ])
  })

  it('shows auto-switch tooltip in Chat mode only when the Agent target model lacks tool support', () => {
    // Remembered saved preset has a tool-capable model: returning to Agent restores it directly.
    const compatibleW = mountImageResponder({
      mode: 'chat',
      model: 'gpt-image',
      activeId: 'reviewer',
      instances: [temporary, reviewer],
    })
    expect(compatibleW.get('[aria-label="切换为 Agent"]').attributes('title')).toBe('切换为 Agent')
    compatibleW.unmount()

    // Remembered saved preset itself points to a non-tool model: returning to Agent will auto-switch.
    const imagePreset = {
      id: 'img-preset',
      name: 'Img Preset',
      status: '已保存',
      model: 'gpt-image',
    }
    const incompatibleW = mountImageResponder({
      mode: 'chat',
      model: 'claude-sonnet',
      activeId: 'img-preset',
      instances: [temporary, imagePreset],
    })
    expect(incompatibleW.get('[aria-label="切换为 Agent"]').attributes('title')).toBe(
      '切换为 Agent（将自动切回兼容模型）'
    )
    incompatibleW.unmount()

    // No tool-capable model exists in the catalog: tooltip must not promise auto-switch.
    const noFallbackW = mountImageResponder({
      mode: 'chat',
      model: 'gpt-image',
      models: [pureImageModel, multimodalImageModel],
      activeId: TEMPORARY_ID,
      instances: [temporary],
    })
    expect(noFallbackW.get('[aria-label="切换为 Agent"]').attributes('title')).toBe('切换为 Agent')
  })
})
