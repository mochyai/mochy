import { mount } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { describe, expect, it } from 'vitest'
import ToolCallBubble from './ToolCallBubble.vue'
import ToolCallSkillView from './ToolCallSkillView.vue'
import type { FriendlySkillView } from './toolCallFriendly'

function view(overrides: Partial<FriendlySkillView> = {}): FriendlySkillView {
  return {
    kind: 'skill',
    displayName: '启用技能',
    name: 'pdf',
    directory: '/skills/pdf',
    resources: ['scripts/fill.py', 'reference.md'],
    hasResult: true,
    hasBundle: true,
    ...overrides,
  }
}

const mountView = (skill: FriendlySkillView) => mount(ToolCallSkillView, { props: { skill } })

describe('ToolCallSkillView', () => {
  it('shows the skill directory and its files', () => {
    const wrapper = mountView(view())
    expect(wrapper.text()).toContain('/skills/pdf')
    expect(wrapper.findAll('li').map((row) => row.text())).toEqual([
      'scripts/fill.py',
      'reference.md',
    ])
  })

  it('folds files past 4, counts the rest, and expands all on click', async () => {
    const resources = Array.from({ length: 11 }, (_, i) => `f${i}.md`)
    const wrapper = mountView(view({ resources }))
    expect(wrapper.findAll('li')).toHaveLength(5)
    expect(wrapper.text()).toContain('+7')
    await wrapper.get('[aria-label="展开全部内容"]').trigger('click')
    expect(wrapper.findAll('li')).toHaveLength(11)
    expect(wrapper.text()).not.toContain('+7')
  })
})

describe('ToolCallBubble activate_skill', () => {
  const mountBubble = (result?: string) =>
    mount(ToolCallBubble, {
      props: {
        toolCall: {
          id: 's1',
          name: 'activate_skill',
          args: { name: 'pdf' },
          status: result === undefined ? 'running' : 'done',
          ...(result === undefined ? {} : { result }),
        },
      },
      global: { plugins: [createPinia()] },
    })

  it('names the skill on one line while it loads', () => {
    const wrapper = mountBubble()
    expect(wrapper.get('.tool-header').text()).toContain('启用技能')
    expect(wrapper.get('.tool-header').text()).toContain('pdf')
    expect(wrapper.get('.tool-header').find('[data-icon="zap"]').exists()).toBe(true)
    expect(wrapper.find('.tool-disclosure').exists()).toBe(false)
  })

  it('keeps an instruction-only skill on one line', () => {
    const wrapper = mountBubble('<skill_content name="pdf">\nBe brief.\n</skill_content>')
    expect(wrapper.find('.tool-disclosure').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('Be brief.')
  })

  it('offers the bundled files behind a disclosure', () => {
    const wrapper = mountBubble(
      '<skill_content name="pdf">\nUse it.\n\nSkill directory: /skills/pdf\nRelative paths in this skill are relative to the skill directory.\n</skill_content>'
    )
    expect(wrapper.find('.tool-disclosure').exists()).toBe(true)
  })

  it('lights the error lamp, shows a collapsed error strip, and expands once without duplicating', async () => {
    const wrapper = mount(ToolCallBubble, {
      attachTo: document.body,
      props: {
        toolCall: {
          id: 's1',
          name: 'activate_skill',
          args: { name: 'pdf' },
          status: 'done',
          result: JSON.stringify({ error: 'skill "x" not found' }),
        },
      },
      global: { plugins: [createPinia()] },
    })
    try {
      expect(wrapper.get('[data-status]').attributes('data-status')).toBe('error')
      expect(wrapper.get('.tool-header').text()).toContain('启用技能')
      expect(wrapper.findAll('[role="alert"]').map((row) => row.text())).toEqual([
        'skill "x" not found',
      ])
      expect(wrapper.get('[role="alert"]').isVisible()).toBe(true)
      await wrapper.get('[aria-label="展开工具详情"]').trigger('click')
      expect(wrapper.findAll('[role="alert"]')).toHaveLength(1)
      expect(wrapper.get('[role="alert"]').text()).toBe('skill "x" not found')
    } finally {
      wrapper.unmount()
    }
  })
})
