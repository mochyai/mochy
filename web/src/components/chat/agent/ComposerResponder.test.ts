import { mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ComposerResponder from './ComposerResponder.vue'
import AgentIcon from '../AgentIcon.vue'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import { MessageSquare } from '@/shared/icons'
import BrandMark from '@/shared/ui/BrandMark.vue'
import { TEMPORARY_ID } from '@/features/agent/composables/useAgentSession'
import type { WorkMode } from '@/features/agent/sessionTypes'
import type { SpringOwner } from '@/shared/motion/sharedSpring'

// jsdom lays nothing out: the pill is as wide as 10px per character it shows, unless a
// width is set inline; the width spring only records where it is sent.
const springTo = vi.hoisted(() => vi.fn())
vi.mock('@/shared/motion/sharedSpring', () => ({
  layoutSize: (el: HTMLElement) => ({
    width: el.style.width ? parseFloat(el.style.width) : (el.textContent?.length ?? 0) * 10,
    height: 28,
  }),
  sharedSpring: () => ({ to: springTo }),
}))

const models = [
  { id: 'claude-3-5-sonnet', name: 'Claude 3.5' },
  { id: 'gpt-4o', name: 'GPT-4o' },
]
const temporary = { id: TEMPORARY_ID, name: '临时 Agent', status: '默认配置', model: '' }
const reviewer = { id: 'reviewer', name: 'Reviewer', status: '已保存', model: 'gpt-4o' }

let wrapper: VueWrapper | undefined
beforeEach(() => {
  localStorage.clear()
  HTMLElement.prototype.setPointerCapture = vi.fn()
  springTo.mockClear()
})
afterEach(() => wrapper?.unmount())

function mountResponder(
  props: Partial<{
    model: string
    mode: WorkMode
    activeId: string
    currentName: string
    modified: boolean
    models: typeof models
    instances: (typeof temporary)[]
    state: 'loading' | 'failed'
    settingsLabel: string
  }> = {}
) {
  wrapper = mount(ComposerResponder, {
    attachTo: document.body,
    props: {
      model: 'claude-3-5-sonnet',
      mode: 'agent',
      activeId: TEMPORARY_ID,
      currentName: '临时 Agent',
      modified: false,
      models,
      instances: [temporary, reviewer],
      settingsLabel: '「Claude 3.5」的设置',
      'onUpdate:model': (model: string) => wrapper!.setProps({ model }),
      ...props,
    },
  })
  return wrapper
}
const pill = (w: VueWrapper) => w.get('[data-testid="responder"]')
const label = (w: VueWrapper) => w.get('[data-testid="responder-label"]').text()
// jsdom has no PointerEvent; the handlers only read clientX.
async function pointer(w: VueWrapper, type: string, clientX: number) {
  pill(w).element.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX }))
  await w.vm.$nextTick()
}
// A pointer's click carries detail 1; Enter or Space on a button is a click with detail 0.
async function click(w: VueWrapper, detail: number) {
  pill(w).element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail }))
  await w.vm.$nextTick()
}
const menuOpen = (w: VueWrapper) => pill(w).attributes('aria-expanded') === 'true'

describe('ComposerResponder label', () => {
  it('shows a neutral "选择模型" with no vendor mark when no model is chosen', () => {
    const w = mountResponder({ model: '', mode: 'chat' })
    expect(pill(w).findComponent(BrandMark).exists()).toBe(false)
    expect(label(w)).toBe('选择模型')
    expect(pill(w).attributes('aria-label')).toBe('Chat：未选择模型，选择回答者')
  })

  // Sliding Chat <-> Agent must not resize the model: one circle, only the Agent marked.
  it('draws the model in the same circle in Chat and in Agent', async () => {
    const w = mountResponder({ mode: 'chat' })
    const chat = { ...pill(w).getComponent(AgentIcon).props() }
    await w.setProps({ mode: 'agent' })
    const agent = { ...pill(w).getComponent(AgentIcon).props() }
    expect(chat).toMatchObject({ modelId: 'claude-3-5-sonnet', mark: false })
    expect(agent).toMatchObject({ modelId: 'claude-3-5-sonnet', mark: true })
    expect(chat.size).toBe(agent.size)
  })

  it('draws the menu rows in the same circle as the pill', async () => {
    const w = mountResponder()
    const size = pill(w).getComponent(AgentIcon).props('size')
    await pill(w).trigger('click')
    const instanceRows = w.findAll('[data-instance]')
    expect(instanceRows.length).toBe(2)
    instanceRows.forEach((row) => expect(row.getComponent(AgentIcon).props('size')).toBe(size))
    const entry = w.get('[data-testid="agent-model-entry"]')
    expect(entry.getComponent(AgentIcon).props('size')).toBe(size)
    await entry.trigger('click')
    const modelRows = w.findAll('[data-model]')
    expect(modelRows.length).toBe(2)
    modelRows.forEach((row) => expect(row.getComponent(AgentIcon).props('size')).toBe(size))
  })

  // No sender yet: a gray slot with the mode's own icon, never the colored sender avatar.
  it.each([
    ['chat', { model: '', mode: 'chat' }, MessageSquare],
    ['agent', { model: '', mode: 'agent' }, AgentSymbol],
    ['a model that is gone', { model: 'removed-model', mode: 'chat' }, MessageSquare],
  ] as const)('leaves an empty gray slot for %s with no model', (_, props, icon) => {
    const w = mountResponder(props)
    const slot = pill(w).get('[data-testid="responder-empty"]')
    expect(slot.findComponent(icon).exists()).toBe(true)
    expect(pill(w).findComponent(AgentIcon).exists()).toBe(false)
  })

  it('reads "--" when there is no model to choose at all', () => {
    const w = mountResponder({ model: '', mode: 'chat', models: [] })
    expect(label(w)).toBe('--')
    expect(pill(w).attributes('aria-label')).toBe('Chat：无可用模型，选择回答者')
  })

  it('shows the chosen model with its mark', () => {
    const w = mountResponder({ mode: 'chat' })
    expect(pill(w).findComponent(BrandMark).exists()).toBe(true)
    expect(label(w)).toBe('Claude 3.5')
  })

  it('reads "--" without a vendor mark for a model that is no longer in the list', () => {
    const w = mountResponder({ model: 'removed-model', mode: 'chat' })
    expect(pill(w).findComponent(BrandMark).exists()).toBe(false)
    expect(label(w)).toBe('--')
    expect(pill(w).attributes('aria-label')).toBe('Chat：所选模型不可用，选择回答者')
  })

  it('reads "--" for a saved preset whose model is gone, not the preset name', () => {
    const w = mountResponder({
      model: 'removed-model',
      activeId: 'reviewer',
      currentName: 'Reviewer',
    })
    expect(label(w)).toBe('--')
  })

  it('leaves the empty state once a model is picked', async () => {
    const w = mountResponder({ model: '', mode: 'chat' })
    await pill(w).trigger('click')
    await w.get('[data-model="claude-3-5-sonnet"]').trigger('click')
    expect(pill(w).findComponent(BrandMark).exists()).toBe(true)
    expect(label(w)).toBe('Claude 3.5')
    expect(menuOpen(w)).toBe(false)
    expect(w.emitted('update:model')).toEqual([['claude-3-5-sonnet']])
  })

  it('names a saved preset by the preset, the temporary agent by its model', async () => {
    const w = mountResponder({ activeId: 'reviewer', currentName: 'Reviewer' })
    expect(label(w)).toBe('Reviewer')
    expect(pill(w).attributes('aria-label')).toBe('Agent：Reviewer，选择回答者')
    await w.setProps({ activeId: TEMPORARY_ID, currentName: '临时 Agent' })
    expect(label(w)).toBe('Claude 3.5')
    await w.setProps({ activeId: 'reviewer', mode: 'chat' })
    expect(label(w)).toBe('Claude 3.5')
  })

  it('marks unsaved changes in Agent mode only', async () => {
    const w = mountResponder({ modified: true })
    expect(w.find('.modified-dot').exists()).toBe(true)
    await w.setProps({ mode: 'chat' })
    expect(w.find('.modified-dot').exists()).toBe(false)
  })
})

describe('ComposerResponder mode switching', () => {
  it('the track icons switch mode; the current side does nothing', async () => {
    const w = mountResponder()
    await w.get('[aria-label="切换为 Agent"]').trigger('click')
    expect(w.emitted('mode-change')).toBeUndefined()
    await w.get('[aria-label="切换为 Chat"]').trigger('click')
    expect(w.emitted('mode-change')).toEqual([['chat']])
  })

  it('arrow keys on the pill switch mode', async () => {
    const w = mountResponder()
    await pill(w).trigger('keydown', { key: 'ArrowRight' })
    await w.setProps({ mode: 'chat' })
    await pill(w).trigger('keydown', { key: 'ArrowLeft' })
    expect(w.emitted('mode-change')).toEqual([['chat'], ['agent']])
  })

  it('a click opens the menu; a drag switches mode without opening it', async () => {
    const w = mountResponder()
    await pill(w).trigger('click')
    expect(menuOpen(w)).toBe(true)
    await pill(w).trigger('click')
    expect(menuOpen(w)).toBe(false)

    await pointer(w, 'pointerdown', 0)
    await pointer(w, 'pointermove', 20)
    await pointer(w, 'pointerup', 20)
    await click(w, 1)
    expect(w.emitted('mode-change')).toEqual([['chat']])
    expect(menuOpen(w)).toBe(false)
  })

  it('a slide whose capture is lost before the release still lands where the pointer was', async () => {
    const w = mountResponder()
    await pointer(w, 'pointerdown', 0)
    await pointer(w, 'pointermove', 40)
    // Chrome: the capture goes first, and pointerup lands on some other element.
    await pointer(w, 'lostpointercapture', 0)
    document.body.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, clientX: 40 }))
    await w.vm.$nextTick()
    expect(w.emitted('mode-change')).toEqual([['chat']])
    expect(w.find('.responder-track').classes()).not.toContain('is-dragging')
  })

  it('after a slide whose release went elsewhere, Enter still opens the menu', async () => {
    const w = mountResponder()
    await pointer(w, 'pointerdown', 0)
    await pointer(w, 'pointermove', 40)
    await pointer(w, 'lostpointercapture', 0)
    // no click reached the pill to clear the slide
    await click(w, 0)
    expect(menuOpen(w)).toBe(true)
  })

  it('a lost capture after a short wobble snaps back without switching', async () => {
    const w = mountResponder()
    await pointer(w, 'pointerdown', 0)
    await pointer(w, 'pointermove', 8)
    await pointer(w, 'lostpointercapture', 0)
    expect(w.emitted('mode-change')).toBeUndefined()
    expect(w.find('.responder-track').classes()).not.toContain('is-dragging')
  })

  it.each([
    ['agent', 22, 'chat'],
    ['chat', -22, 'agent'],
    ['agent', 16, 'chat'],
  ] as const)(
    'continues the same glass and icon after a %s slide of %ipx',
    async (mode, delta, target) => {
      const w = mountResponder({ mode })
      await pointer(w, 'pointerdown', 100)
      await pointer(w, 'pointermove', 100 + delta)
      const glass = w.get('.mode-transition-glass').element
      const icon = w.get('.mode-icon-sharp').element
      const opacity = (glass as HTMLElement).style.opacity
      await pointer(w, 'pointerup', 100 + delta)
      await w.setProps({ mode: target })
      expect(w.get('.mode-transition-glass').element).toBe(glass)
      expect(w.get('.mode-icon-sharp').element).toBe(icon)
      expect(w.get('.mode-transition-glass').classes()).toContain('is-releasing')
      expect((glass as HTMLElement).style.getPropertyValue('--mode-start-opacity')).toBe(opacity)
      expect(w.findAll('.mode-transition-glass')).toHaveLength(1)
      expect(w.find('.responder-track').classes()).not.toContain('is-dragging')
    }
  )

  it('keeps the glass mounted to fade out after an uncommitted slide', async () => {
    const w = mountResponder()
    await pointer(w, 'pointerdown', 100)
    await pointer(w, 'pointermove', 108)
    const glass = w.get('.mode-transition-glass').element
    await pointer(w, 'pointerup', 108)
    expect(w.get('.mode-transition-glass').element).toBe(glass)
    expect((glass as HTMLElement).style.opacity).toBe('0')
    expect(w.get('.mode-transition-glass').classes()).not.toContain('is-switching')
    expect(w.emitted('mode-change')).toBeUndefined()
  })

  it('restarts consecutive switches without replacing the glass', async () => {
    const w = mountResponder()
    const glass = w.get('.mode-transition-glass').element as HTMLElement
    const effect = { currentTime: 100 }
    glass.getAnimations = vi.fn(() => [effect as unknown as Animation])
    await w.setProps({ mode: 'chat' })
    await w.setProps({ mode: 'agent' })
    await w.vm.$nextTick()
    expect(w.get('.mode-transition-glass').element).toBe(glass)
    expect(effect.currentTime).toBe(0)
    expect(glass.getAnimations).toHaveBeenCalledTimes(2)
  })

  it('a short wobble neither switches mode nor swallows the click', async () => {
    const w = mountResponder()
    await pointer(w, 'pointerdown', 0)
    await pointer(w, 'pointerup', 3)
    await pill(w).trigger('click')
    expect(w.emitted('mode-change')).toBeUndefined()
    expect(menuOpen(w)).toBe(true)
  })

  it('a mode change closes the menu', async () => {
    const w = mountResponder()
    await pill(w).trigger('click')
    await w.setProps({ mode: 'chat' })
    expect(menuOpen(w)).toBe(false)
  })
})

describe('ComposerResponder menu', () => {
  it('Agent mode with saved presets shows presets on page 0 and drills into models via bottom entry', async () => {
    const w = mountResponder({ activeId: 'reviewer', currentName: 'Reviewer', modified: true })
    await pill(w).trigger('click')
    expect(w.findAll('[data-instance]').map((e) => e.attributes('data-instance'))).toEqual([
      TEMPORARY_ID,
      'reviewer',
    ])
    expect(w.get('[data-instance="reviewer"]').attributes('aria-selected')).toBe('true')
    expect(w.get(`[data-instance="${TEMPORARY_ID}"]`).text()).toContain('默认配置')
    expect(w.findAll('[data-model]')).toHaveLength(0)
    expect(w.find('[data-testid="agent-empty-hint"]').exists()).toBe(false)

    // Pinned bottom drill-in row shows 使用模型 + chosen model name, never a modified dot.
    const entry = w.get('[data-testid="agent-model-entry"]')
    expect(entry.text()).toContain('使用模型')
    expect(entry.text()).toContain('Claude 3.5')
    expect(entry.find('[aria-label="有未保存修改"]').exists()).toBe(false)

    // Drilling in unmounts page 0 and mounts only page 1 with settings-only footer.
    await entry.trigger('click')
    await w.vm.$nextTick()
    expect(menuOpen(w)).toBe(true)
    expect(w.findAll('[data-instance]')).toHaveLength(0)
    expect(w.find('[data-testid="agent-model-entry"]').exists()).toBe(false)
    expect(w.find('[data-testid="save-agent-menu"]').exists()).toBe(false)
    expect(w.find('[data-testid="reset-agent-menu"]').exists()).toBe(false)
    expect(w.find('[data-testid="settings-entry"]').exists()).toBe(true)

    const backBtn = w.get('[data-testid="agent-model-back"]')
    expect(backBtn.text()).toContain('Reviewer')
    expect(document.activeElement).toBe(backBtn.element)
    expect(w.findAll('[data-model]').map((e) => e.attributes('data-model'))).toEqual([
      'claude-3-5-sonnet',
      'gpt-4o',
    ])

    // Clicking back returns to page 0 and focuses the model entry row.
    await backBtn.trigger('click')
    await w.vm.$nextTick()
    expect(w.findAll('[data-instance]')).toHaveLength(2)
    expect(document.activeElement).toBe(w.get('[data-testid="agent-model-entry"]').element)

    // Picking a model from page 1 updates model and closes; reopening starts on page 0.
    await w.get('[data-testid="agent-model-entry"]').trigger('click')
    await w.get('[data-model="gpt-4o"]').trigger('click')
    expect(w.emitted('update:model')).toEqual([['gpt-4o']])
    expect(menuOpen(w)).toBe(false)

    await pill(w).trigger('click')
    expect(w.findAll('[data-instance]')).toHaveLength(2)
    expect(w.get('[data-testid="agent-model-entry"]').text()).toContain('GPT-4o')
  })

  it('shows emptyLabel without an avatar on the Agent model entry when no valid model is chosen', async () => {
    const emptyW = mountResponder({ model: '' })
    await pill(emptyW).trigger('click')
    const emptyEntry = emptyW.get('[data-testid="agent-model-entry"]')
    expect(emptyEntry.text()).toContain('选择模型')
    expect(emptyEntry.findComponent(AgentIcon).exists()).toBe(false)
    emptyW.unmount()

    const goneW = mountResponder({ model: 'removed-model' })
    await pill(goneW).trigger('click')
    const goneEntry = goneW.get('[data-testid="agent-model-entry"]')
    expect(goneEntry.text()).toContain('--')
    expect(goneEntry.findComponent(AgentIcon).exists()).toBe(false)
  })

  it('skips the Agent list and shows hint + models directly when only the temporary Agent exists', async () => {
    const w = mountResponder({ instances: [temporary] })
    await pill(w).trigger('click')
    expect(w.findAll('[data-instance]')).toHaveLength(0)
    expect(w.find('[data-testid="agent-model-entry"]').exists()).toBe(false)
    expect(w.find('[data-testid="agent-model-back"]').exists()).toBe(false)
    expect(w.get('[data-testid="agent-empty-hint"]').text()).toContain('还没有保存的 Agent')
    expect(w.text()).toContain('临时 Agent 使用')
    expect(w.findAll('[data-model]').map((e) => e.attributes('data-model'))).toEqual([
      'claude-3-5-sonnet',
      'gpt-4o',
    ])
    expect(w.find('[data-testid="save-agent-menu"]').exists()).toBe(true)
    expect(w.find('[data-testid="reset-agent-menu"]').exists()).toBe(true)
    expect(w.find('[data-testid="settings-entry"]').exists()).toBe(true)
  })

  it('Chat mode lists models only, with no preset actions', async () => {
    const w = mountResponder({ mode: 'chat' })
    await pill(w).trigger('click')
    expect(w.find('[data-instance]').exists()).toBe(false)
    expect(w.find('[data-testid="save-agent-menu"]').exists()).toBe(false)
    expect(w.find('[data-testid="reset-agent-menu"]').exists()).toBe(false)
    expect(w.get('[data-model="claude-3-5-sonnet"]').attributes('aria-selected')).toBe('true')
    expect(w.get('[data-testid="settings-entry"]').text()).toBe('「Claude 3.5」的设置')
  })

  it('the settings entry names what it opens', async () => {
    const w = mountResponder({ activeId: 'reviewer', settingsLabel: '编辑「Reviewer」' })
    await pill(w).trigger('click')
    expect(w.get('[data-testid="settings-entry"]').text()).toBe('编辑「Reviewer」')
  })

  it('picking a preset selects it and closes the menu', async () => {
    const w = mountResponder()
    await pill(w).trigger('click')
    await w.get('[data-instance="reviewer"]').trigger('click')
    expect(w.emitted('select')).toEqual([['reviewer']])
    expect(menuOpen(w)).toBe(false)
  })

  it.each([
    [TEMPORARY_ID, false, '保存为具名 Agent', '恢复默认配置'],
    ['reviewer', true, '保存当前修改', '恢复已保存配置'],
    ['reviewer', false, '另存为新 Agent', null],
  ])('preset %s, modified %s: save "%s", reset "%s"', async (activeId, modified, save, reset) => {
    const w = mountResponder({ activeId, modified })
    await pill(w).trigger('click')
    expect(w.get('[data-testid="save-agent-menu"]').text()).toBe(save)
    const resetButton = w.find('[data-testid="reset-agent-menu"]')
    expect(resetButton.exists() ? resetButton.text() : null).toBe(reset)
  })

  it('save, reset and model settings each close the menu and emit once', async () => {
    const w = mountResponder()
    for (const [selector, event] of [
      ['[data-testid="save-agent-menu"]', 'save'],
      ['[data-testid="reset-agent-menu"]', 'reset'],
    ] as const) {
      await pill(w).trigger('click')
      await w.get(selector).trigger('click')
      expect(w.emitted(event)).toHaveLength(1)
      expect(menuOpen(w)).toBe(false)
    }
    await pill(w).trigger('click')
    await w.get('[data-testid="settings-entry"]').trigger('click')
    expect(w.emitted('open-settings')).toHaveLength(1)
    expect(menuOpen(w)).toBe(false)
  })

  it('Escape steps back from Agent drill-in first, then closes and returns focus only when focus was inside', async () => {
    const w = mountResponder()
    await pill(w).trigger('click')
    await w.get('[data-testid="agent-model-entry"]').trigger('click')
    await w.vm.$nextTick()
    expect(document.activeElement).toBe(w.get('[data-testid="agent-model-back"]').element)

    // First Escape exits drill-in back to page 0 and restores focus to agent-model-entry.
    const backEsc = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })
    document.dispatchEvent(backEsc)
    expect(backEsc.defaultPrevented).toBe(true)
    await w.vm.$nextTick()
    await w.vm.$nextTick()
    expect(menuOpen(w)).toBe(true)
    expect(document.activeElement).toBe(w.get('[data-testid="agent-model-entry"]').element)

    // Second Escape closes the popover and returns focus to the trigger pill.
    const closing = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })
    document.dispatchEvent(closing)
    expect(closing.defaultPrevented).toBe(true)
    await w.vm.$nextTick()
    expect(menuOpen(w)).toBe(false)
    expect(document.activeElement).toBe(pill(w).element)

    // With nothing open, Escape is left alone.
    const idle = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })
    document.dispatchEvent(idle)
    expect(idle.defaultPrevented).toBe(false)

    // When focus lives outside the popover, Escape closes without stealing focus.
    const external = document.createElement('input')
    document.body.appendChild(external)
    try {
      await pill(w).trigger('click')
      external.focus()
      expect(document.activeElement).toBe(external)
      const outsideFocusEsc = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })
      document.dispatchEvent(outsideFocusEsc)
      await w.vm.$nextTick()
      expect(menuOpen(w)).toBe(false)
      expect(document.activeElement).toBe(external)
    } finally {
      external.remove()
    }
  })

  it('keeps the menu open on inside click or drag-out release, and closes on the next outside click', async () => {
    const w = mountResponder()
    await pill(w).trigger('click')
    await w.get('[role="listbox"]').trigger('click')
    expect(menuOpen(w)).toBe(true)

    // Drag-out: pointerdown starts inside, click lands outside on document.body -> stays open.
    w.get('[data-testid="agent-model-entry"]').element.dispatchEvent(
      new MouseEvent('pointerdown', { bubbles: true, composed: true })
    )
    document.body.click()
    await w.vm.$nextTick()
    expect(menuOpen(w)).toBe(true)

    // Next outside click closes immediately.
    document.body.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, composed: true }))
    document.body.click()
    await w.vm.$nextTick()
    expect(menuOpen(w)).toBe(false)

    // A stale pressInside with no click is refreshed by the next outside pointerdown.
    await pill(w).trigger('click')
    w.get('[data-testid="agent-model-entry"]').element.dispatchEvent(
      new MouseEvent('pointerdown', { bubbles: true, composed: true })
    )
    document.body.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, composed: true }))
    document.body.click()
    await w.vm.$nextTick()
    expect(menuOpen(w)).toBe(false)
  })
})

describe('ComposerResponder veil: the state is shown over the pill, never as text under it', () => {
  const veil = (w: VueWrapper) => w.find('.responder-veil')
  const disabled = (el: { element: Element }) => el.element.matches(':disabled')

  it('has no veil when nothing holds the pill', () => {
    expect(veil(mountResponder()).exists()).toBe(false)
  })

  it('loading: a spinner over the pill, which cannot be opened or slid', () => {
    const w = mountResponder({ state: 'loading' })
    expect(veil(w).attributes('role')).toBe('status')
    expect(veil(w).attributes('aria-label')).toBe('正在加载配置')
    expect(disabled(pill(w))).toBe(true)
    expect(disabled(w.get('[aria-label="切换为 Chat"]'))).toBe(true)
  })

  it('failed: a red veil whose retry icon asks to load again', async () => {
    const w = mountResponder({ state: 'failed' })
    expect(veil(w).classes()).toContain('is-failed')
    expect(veil(w).attributes('aria-label')).toBe('重试加载配置')
    expect(disabled(pill(w))).toBe(true)
    expect(disabled(veil(w))).toBe(false)
    await veil(w).trigger('click')
    expect(w.emitted('retry')).toHaveLength(1)
  })

  it('lifts once the state clears, and the pill works again', async () => {
    const w = mountResponder({ state: 'failed' })
    await w.setProps({ state: undefined })
    // The veil fades out over the pill (no transition times in jsdom: it ends at once
    // once its frames have run); the pill is usable as soon as the state clears.
    expect(disabled(pill(w))).toBe(false)
    await vi.waitFor(() => expect(veil(w).exists()).toBe(false))
    await pill(w).trigger('click')
    expect(menuOpen(w)).toBe(true)
  })
})

describe('ComposerResponder width: every change of what the pill shows eases its width', () => {
  // A ResizeObserver that reports each observed element once, as layout would.
  beforeEach(() => {
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(private report: () => void) {}
        observe() {
          this.report()
        }
        disconnect() {}
      }
    )
  })
  afterEach(() => vi.unstubAllGlobals())
  const settle = () => new Promise((resolve) => setTimeout(resolve))
  const natural = (w: VueWrapper) => (pill(w).element.textContent ?? '').length * 10
  const lastMove = () =>
    springTo.mock.lastCall as [{ width: number }, SpringOwner, { width: number }]

  it('a new label heads for its natural width from the width laid out before', async () => {
    const w = mountResponder()
    const before = natural(w)
    await w.setProps({ model: 'gpt-4o' })
    await settle()
    const [target, , start] = lastMove()
    expect(start.width).toBe(before)
    expect(target.width).toBe(natural(w))
    // Held at the old width until the spring's first frame moves it.
    expect((pill(w).element as HTMLElement).style.width).toBe(`${before}px`)
  })

  it('the unsaved-changes dot appearing eases the width too', async () => {
    const w = mountResponder()
    await w.setProps({ modified: true })
    await settle()
    expect(springTo).toHaveBeenCalled()
  })

  it('a rename on save eases the width too', async () => {
    const w = mountResponder({ activeId: 'reviewer', currentName: 'Reviewer' })
    await w.setProps({ currentName: 'Code Reviewer' })
    await settle()
    expect(lastMove()[0].width).toBe(natural(w))
  })

  it('at rest the inline width is cleared, back to the natural width', async () => {
    const w = mountResponder()
    await w.setProps({ model: 'gpt-4o' })
    await settle()
    lastMove()[1].onRest?.()
    expect((pill(w).element as HTMLElement).style.width).toBe('')
  })

  it('does not animate width changes while covered by the loading veil', async () => {
    const w = mountResponder({ model: '', models: [], state: 'loading' })
    await w.setProps({ model: 'gpt-4o', models })
    await settle()
    expect(springTo).not.toHaveBeenCalled()
    expect((pill(w).element as HTMLElement).style.width).toBe('')
  })

  it('snaps to natural width when loading clears alongside model hydration, then animates later changes', async () => {
    const w = mountResponder({ model: '', models: [], state: 'loading' })
    await w.setProps({ state: undefined, model: 'gpt-4o', models })
    await settle()
    expect(springTo).not.toHaveBeenCalled()
    expect((pill(w).element as HTMLElement).style.width).toBe('')

    const afterHydrate = natural(w)
    await w.setProps({ model: 'claude-3-5-sonnet' })
    await settle()
    expect(springTo).toHaveBeenCalledTimes(1)
    const [target, , start] = lastMove()
    expect(start.width).toBe(afterHydrate)
    expect(target.width).toBe(natural(w))
  })

  it('reduced motion changes the width at once, with no inline width left', async () => {
    const reduce = vi.spyOn(window, 'matchMedia').mockImplementation(
      (media: string) =>
        ({
          matches: media.includes('reduce'),
          media,
          addEventListener: vi.fn(),
          removeEventListener: vi.fn(),
        }) as unknown as MediaQueryList
    )
    const w = mountResponder()
    reduce.mockRestore()
    await w.setProps({ model: 'gpt-4o' })
    await settle()
    expect(springTo).not.toHaveBeenCalled()
    expect((pill(w).element as HTMLElement).style.width).toBe('')
  })
})
