import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import BrandMark from '@/shared/ui/BrandMark.vue'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import AgentAvatar from './AgentAvatar.vue'

vi.mock('@/shared/utils/modelIcons', () => ({
  getModelIcon: (id: string) =>
    id === 'known'
      ? {
          svg: '<svg viewBox="0 0 8 8" data-avatar-viewbox="-1 -1 10 10"><path d="M0 0h8v8z"/></svg>',
        }
      : null,
}))

const symbols = (wrapper: ReturnType<typeof mount>) => wrapper.findAllComponents(AgentSymbol)

describe('AgentAvatar', () => {
  it('rests by default', () => {
    const wrapper = mount(AgentAvatar, { props: { modelId: 'known' } })
    expect(symbols(wrapper).map((s) => s.props('state'))).toEqual(['rest'])
  })

  it.each([
    ['sm', 8],
    ['md', 10],
    ['title', 11],
    ['lg', 12],
  ] as const)('gives the corner mark the run state (%s → %ipx)', (size, markSize) => {
    const wrapper = mount(AgentAvatar, { props: { modelId: 'known', size, state: 'working' } })
    const [mark] = symbols(wrapper)
    expect(wrapper.find('.agent-avatar > .agent-mark').exists()).toBe(true)
    expect(mark?.props()).toMatchObject({ state: 'working', size: markSize })
  })

  it.each([
    ['sm', 15],
    ['md', 18],
    ['title', 17],
    ['lg', 17],
  ] as const)('sizes the fallback symbol for the %s avatar (%ipx)', (size, symbolSize) => {
    const wrapper = mount(AgentAvatar, { props: { size } })
    expect(symbols(wrapper).map((s) => s.props('size'))).toEqual([symbolSize])
  })

  it('tints only the bare title avatar, leaving the compact list avatar as it was', () => {
    expect(mount(AgentAvatar, { props: { size: 'title' } }).classes()).toContain(
      'agent-avatar-bare'
    )
    expect(mount(AgentAvatar, { props: { size: 'title' } }).classes()).toContain(
      'agent-avatar-title'
    )
    expect(mount(AgentAvatar, { props: { size: 'md' } }).classes()).toContain('agent-avatar-md')
    expect(mount(AgentAvatar, { props: { size: 'md', modelId: 'known' } }).classes()).not.toContain(
      'agent-avatar-bare'
    )
  })

  it('gives the full symbol the state when there is no model icon', () => {
    const wrapper = mount(AgentAvatar, { props: { state: 'failed' } })
    expect(wrapper.find('.agent-mark').exists()).toBe(false)
    expect(symbols(wrapper).map((s) => s.props('state'))).toEqual(['failed'])
  })

  it('follows the state as the run ends', async () => {
    const wrapper = mount(AgentAvatar, { props: { modelId: 'known', state: 'working' } })
    await wrapper.setProps({ state: 'done' })
    expect(symbols(wrapper)[0]?.props('state')).toBe('done')
  })

  it.each([
    ['mistral-large', 'M'],
    ['accounts/fireworks/models/wizardlm-2', 'W'],
    ['vendor/-yi-large', 'Y'],
    ['文心一言', '文'],
  ])('draws the initial of the unrecognized model %s (%s) on a neutral circle', (id, letter) => {
    const wrapper = mount(AgentAvatar, { props: { modelId: id, mark: false } })
    expect(wrapper.findComponent(BrandMark).exists()).toBe(false)
    expect(wrapper.findComponent(AgentSymbol).exists()).toBe(false)
    expect(wrapper.get('.agent-initial').text()).toBe(letter)
  })

  it('leaves a blank neutral circle for a model with an empty name', () => {
    const wrapper = mount(AgentAvatar, { props: { modelId: '', mark: false } })
    expect(wrapper.findComponent(BrandMark).exists()).toBe(false)
    expect(wrapper.findComponent(AgentSymbol).exists()).toBe(false)
    expect(wrapper.get('.agent-initial').text()).toBe('')
  })

  it('keeps the corner mark on an Agent whose model is unrecognized', () => {
    const wrapper = mount(AgentAvatar, { props: { modelId: 'mistral-large', state: 'working' } })
    expect(wrapper.get('.agent-initial').text()).toBe('M')
    expect(symbols(wrapper).map((s) => s.props('state'))).toEqual(['working'])
    expect(wrapper.find('.agent-avatar > .agent-mark').exists()).toBe(true)
  })

  it('shows a recognized model as its logo, framed for the circle, not an initial', () => {
    const wrapper = mount(AgentAvatar, { props: { modelId: 'known', mark: false } })
    expect(wrapper.getComponent(BrandMark).props('context')).toBe('avatar')
    expect(wrapper.get('svg').attributes('viewBox')).toBe('-1 -1 10 10')
    expect(wrapper.find('.agent-initial').exists()).toBe(false)
  })

  it('lets the caller size and shape a fill avatar', () => {
    const wrapper = mount(AgentAvatar, {
      props: { modelId: 'known', size: 'fill', mark: false },
      attrs: { class: 'w-4 h-4 rounded-sm' },
    })
    expect(wrapper.classes()).toEqual(
      expect.arrayContaining(['agent-avatar-fill', 'w-4', 'rounded-sm'])
    )
  })
})
