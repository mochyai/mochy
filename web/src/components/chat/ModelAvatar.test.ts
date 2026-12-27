import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import type { AvatarItem } from '@/features/chat/types'
import BrandMark from '@/shared/ui/BrandMark.vue'
import AgentIcon from './AgentIcon.vue'
import AgentSymbol from '@/shared/ui/AgentSymbol.vue'
import ModelAvatar from './ModelAvatar.vue'

const agent = (id: string): AvatarItem => ({ type: 'agent', id, modelId: 'gpt-4o' })
const model = (id: string): AvatarItem => ({ type: 'model', id })
const states = (wrapper: ReturnType<typeof mount>) =>
  wrapper.findAllComponents(AgentIcon).map((icon) => icon.props('state'))
const width = (cell: { element: Element }) => (cell.element as HTMLElement).style.width
const style = (cell: Element | null) => (cell as HTMLElement | null)?.style
// A cell's shift towards the box centre, from its transform, in px.
const shift = (cell: Element | null) => {
  const m = /translate\((-?[\d.]+)px,\s*(-?[\d.]+)px\)/.exec(style(cell)?.transform ?? '')
  return { x: Number(m?.[1]), y: Number(m?.[2]) }
}

describe('ModelAvatar run state', () => {
  it.each(['working', 'done', 'failed'] as const)(
    'forwards %s to a single Agent avatar',
    (state) => {
      const wrapper = mount(ModelAvatar, { props: { avatars: [agent('a')], state } })
      expect(states(wrapper)).toEqual([state])
    }
  )

  it('omits micro corner marks inside 2x2 grid cells regardless of run state', () => {
    const wrapper = mount(ModelAvatar, {
      props: { avatars: [agent('a'), model('m'), agent('b')], state: 'done' },
    })
    expect(wrapper.findAllComponents(AgentIcon)).toHaveLength(0)
    expect(wrapper.findAllComponents(BrandMark)).toHaveLength(2)
  })

  it('renders two-agent grid cells cleanly as model marks without corner badges', () => {
    const wrapper = mount(ModelAvatar, { props: { avatars: [agent('a'), agent('b')] } })
    expect(wrapper.findAllComponents(AgentIcon)).toHaveLength(0)
    expect(wrapper.findAllComponents(BrandMark)).toHaveLength(2)
  })

  it('fits compact grid Agent cells into their 15px cell', () => {
    const wrapper = mount(ModelAvatar, {
      props: { avatars: [agent('a'), { type: 'agent', id: 'b' }, model('m')], size: 'md' },
    })
    expect(wrapper.findAllComponents(AgentIcon)).toHaveLength(0)
    // the recognized Agent model is its logo, the unrecognized model its initial
    expect(wrapper.findAllComponents(BrandMark)).toHaveLength(1)
    expect(wrapper.findAll('.agent-initial').map((c) => c.text())).toEqual(['M'])
    expect(wrapper.findAllComponents(AgentSymbol).map((s) => s.props('size'))).toEqual([10])
    wrapper.findAll('.grid > div').forEach((cell) => expect(width(cell)).toBe('15px'))
  })

  // The title avatar is 28px; the compact sidebar keeps its 24px avatar; the message sender is
  // the composer pill's 20px circle. A group's cells are 5/8 of its box.
  it.each([
    ['md', '24px', '15px', 'md'],
    ['title', '28px', '17.5px', 'title'],
    ['message', '20px', '12.5px', 'sm'],
  ] as const)('sizes the %s avatar in every form', (size, box, cell, agentSize) => {
    const grid = mount(ModelAvatar, { props: { avatars: [model('a'), model('b')], size } })
    expect(width(grid.find('div'))).toBe(box)
    grid.findAll('.grid > div').forEach((c) => expect(width(c)).toBe(cell))
    expect(width(mount(ModelAvatar, { props: { avatars: [], size } }).find('div'))).toBe(box)
    // A bare model and an Agent are one circle: same component, same size.
    for (const single of [agent('a'), model('a')])
      expect(
        mount(ModelAvatar, { props: { avatars: [single], size } })
          .findComponent(AgentIcon)
          .props('size')
      ).toBe(agentSize)
  })

  it('marks only an Agent, and lets its model fill the circle', () => {
    const bare = mount(ModelAvatar, { props: { avatars: [model('gpt-4o')] } }).findComponent(
      AgentIcon
    )
    expect(bare.props()).toMatchObject({ modelId: 'gpt-4o', mark: false })
    const marked = mount(ModelAvatar, { props: { avatars: [agent('a')] } }).findComponent(AgentIcon)
    expect(marked.props()).toMatchObject({ modelId: 'gpt-4o', mark: true })
  })

  // A circle's logo sits on its paper with no edge, alone or in a group.
  it('draws no border on any model logo', () => {
    const logos = [model('gpt-4o')]
    for (const avatars of [logos, [...logos, model('claude')], [agent('a'), ...logos]]) {
      const wrapper = mount(ModelAvatar, { props: { avatars } })
      const marks = wrapper.findAllComponents(BrandMark)
      expect(marks.length).toBeGreaterThan(0)
      marks.forEach((mark) => {
        expect(mark.props('context')).toBe('avatar')
        expect((mark.element as SVGElement).style.boxShadow).toBe('')
        let el: Element | null = mark.element
        while (el && el !== wrapper.element.parentElement) {
          expect(el.getAttribute('class') ?? '').not.toMatch(/(^|\s)border(\s|-)/)
          el = el.parentElement
        }
      })
    }
  })

  it('shows clean model marks without corner badges in the 20px standard grid cells', () => {
    const wrapper = mount(ModelAvatar, { props: { avatars: [agent('a'), model('m')], size: 'sm' } })
    expect(wrapper.findAllComponents(AgentIcon)).toHaveLength(0)
    expect(wrapper.find('.agent-mark').exists()).toBe(false)
    expect(wrapper.findAllComponents(BrandMark)).toHaveLength(1)
    wrapper.findAll('.grid > div').forEach((c) => expect(width(c)).toBe('20px'))
  })

  it('shows no Agent symbol on a plain model or an empty avatar', () => {
    for (const avatars of [[model('m')], []]) {
      const wrapper = mount(ModelAvatar, { props: { avatars, state: 'working' } })
      expect(wrapper.find('.agent-mark').exists()).toBe(false)
      expect(wrapper.findComponent(AgentSymbol).exists()).toBe(false)
    }
  })

  // A group closes into its box: the outer cells reach the box edge, every cell covers the box
  // centre, and the box's corners are the corner cells' own curve.
  it.each([
    ['sm', 32],
    ['md', 24],
    ['title', 28],
    ['message', 20],
  ] as const)('closes the %s group into its box with no gap, hole or cut corner', (size, box) => {
    const four = mount(ModelAvatar, {
      props: { avatars: [model('a'), model('b'), model('c'), model('d')], size },
    }).find('div')
    expect(four.classes()).toContain('grid-rows-2')
    const grid = four.element as HTMLElement
    expect(grid.children).toHaveLength(4)
    const first = grid.firstElementChild
    const last = grid.lastElementChild
    const cell = parseFloat(style(first)?.width ?? '')
    // each cell sits centred in its quarter of the box, then shifts towards the centre
    expect(box / 4 - cell / 2 + shift(first).x).toBeCloseTo(0)
    expect(box / 4 - cell / 2 + shift(first).y).toBeCloseTo(0)
    expect((3 * box) / 4 + cell / 2 + shift(last).x).toBeCloseTo(box)
    expect((3 * box) / 4 + cell / 2 + shift(last).y).toBeCloseTo(box)
    expect(Math.SQRT2 * Math.abs(box / 2 - (box / 4 + shift(first).x))).toBeLessThan(cell / 2)
    expect(grid.style.borderRadius).toBe(`${cell / 2}px`)
  })

  it('centres a two-member group in one row, closing in sideways only', () => {
    const two = mount(ModelAvatar, { props: { avatars: [model('a'), model('b')] } }).find('div')
    expect(two.classes()).toContain('grid-rows-1')
    expect([...two.element.children].map(shift)).toEqual([
      { x: 2, y: 0 },
      { x: -2, y: 0 },
    ])
  })

  it('gives an unrecognized model in a grid cell its initial, not a broken image', () => {
    const wrapper = mount(ModelAvatar, {
      props: { avatars: [model('gpt-4o'), model('mistral-large')], size: 'md' },
    })
    const cells = wrapper.findAll('.grid > div')
    expect(cells[0]!.findComponent(BrandMark).exists()).toBe(true)
    expect(cells[1]!.findComponent(BrandMark).exists()).toBe(false)
    expect(cells[1]!.get('.agent-initial').text()).toBe('M')
  })
})
