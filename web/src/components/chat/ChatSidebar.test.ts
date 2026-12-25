import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { nextTick, reactive } from 'vue'
import ChatSidebar from './ChatSidebar.vue'
import ModelAvatar from './ModelAvatar.vue'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import * as display from './conversationListDisplay'
import { conversationRowGapRem, conversationRowHeightRem } from './conversationListDisplay'
import type { Conversation } from '@/features/chat'
import type { BranchActivity, ConversationActivity } from '@/features/chat/wire'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { chatPaginationKey } from '@/features/chat/composables/chatPaginationContext'
import { searchActivity } from '@/features/chat/api/activityApi'

vi.mock('@/features/chat/api/activityApi', () => ({
  searchActivity: vi.fn(async () => []),
}))

const makeSearchBranch = (id: string, extra: Partial<BranchActivity> = {}): BranchActivity => ({
  session_id: id,
  tree_id: `tree_${id}`,
  title: `Title ${id}`,
  last_message: `preview ${id}`,
  pinned: false,
  updated_at: '2026-10-11T00:00:01Z',
  running: false,
  has_unread: false,
  unread_runs: [],
  ...extra,
})

// jsdom has no layout: the virtualizer reads the scroller's viewport via offsetHeight and
// scrolls via element.scrollTo, so fake both for a deterministic window.
let viewport = 680
beforeEach(() => {
  vi.mocked(searchActivity).mockReset()
  vi.mocked(searchActivity).mockResolvedValue([])
  viewport = 680
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
    configurable: true,
    get(this: HTMLElement) {
      return this.classList?.contains('overflow-y-auto') ? viewport : 0
    },
  })
  HTMLElement.prototype.scrollTo = function (this: HTMLElement, opts?: ScrollToOptions | number) {
    this.scrollTop = typeof opts === 'object' ? (opts.top ?? 0) : 0
    this.dispatchEvent(new Event('scroll'))
  } as HTMLElement['scrollTo']
})
afterEach(() => {
  vi.useRealTimers()
  delete (HTMLElement.prototype as { offsetHeight?: number }).offsetHeight
  delete (HTMLElement.prototype as { scrollTo?: unknown }).scrollTo
  delete (HTMLElement.prototype as { animate?: unknown }).animate
})

describe('ChatSidebar row updates', () => {
  // These cases are about per-row reactivity, so mount every row.
  beforeEach(() => {
    viewport = 10_000
  })
  afterEach(() => vi.restoreAllMocks())

  it.each([false, true])(
    'preserves avatar density and right-side status on collapse (compact=%s)',
    async (compact) => {
      const preferences = usePreferenceStore()
      preferences.setConversationListCompact(compact)
      preferences.setConversationRunningHalo(false)
      const conversations: Conversation[] = [
        { id: 'running', title: 'Running', updatedAt: 2, unreadCount: 0 },
        { id: 'unread', title: 'Unread', updatedAt: 1, unreadCount: 0 },
      ]
      const activities: Record<string, ConversationActivity> = {
        running: { version: 1, running: true, has_unread: false, unread_runs: [] },
        unread: { version: 1, running: false, has_unread: true, unread_runs: [] },
      }
      const wrapper = mount(ChatSidebar, {
        props: { conversations, activities, activeId: null, collapsed: false },
        global: { stubs: { ModelAvatar: true } },
      })
      await nextTick()
      const sizes = () =>
        wrapper.findAllComponents(ModelAvatar).map((avatar) => avatar.props('size'))
      expect(sizes()).toEqual([compact ? 'md' : 'sm', compact ? 'md' : 'sm'])
      expect(wrapper.findAllComponents(ModelAvatar).map((avatar) => avatar.props('state'))).toEqual(
        ['working', 'rest']
      )
      await wrapper.setProps({ collapsed: true })
      expect(sizes()).toEqual([compact ? 'md' : 'sm', compact ? 'md' : 'sm'])
      expect(wrapper.findAll('.collapsed-conversation-status [role="status"]')).toHaveLength(2)
      preferences.setConversationRunningHalo(true)
      await nextTick()
      expect(wrapper.findAll('.avatar-running-halo')).toHaveLength(1)
      expect(wrapper.findAll('.collapsed-conversation-status [role="status"]')).toHaveLength(1)
      await wrapper.setProps({ collapsed: false })
      await vi.waitFor(() =>
        expect(wrapper.find('.collapsed-conversation-status').exists()).toBe(false)
      )
      expect(sizes()).toEqual([compact ? 'md' : 'sm', compact ? 'md' : 'sm'])
      wrapper.unmount()
    }
  )

  it('updates only selected rows while keeping in-place history changes reactive', async () => {
    const formatTime = vi.spyOn(display, 'formatTime')
    const conversations = reactive<Conversation[]>(
      Array.from({ length: 60 }, (_, i) => ({
        id: `c-${i}`,
        title: `Chat ${i}`,
        updatedAt: 1,
        unreadCount: 0,
      }))
    )
    const activities = reactive<Record<string, ConversationActivity>>({})
    const wrapper = mount(ChatSidebar, {
      props: { conversations, activities, activeId: null },
      global: { stubs: { ModelAvatar: true } },
    })
    await nextTick()
    expect(formatTime).toHaveBeenCalledTimes(60)
    // Selection restyles the row surface only; no row's text re-renders.
    const surface = (id: string) =>
      wrapper.get(`[data-conversation-id="${id}"] .conversation-sidebar-item`).classes()
    formatTime.mockClear()
    await wrapper.setProps({ activeId: 'c-0' })
    expect(formatTime).not.toHaveBeenCalled()
    expect(surface('c-0')).toContain('nav-selected')
    await wrapper.setProps({ activeId: 'c-1' })
    expect(formatTime).not.toHaveBeenCalled()
    expect(surface('c-0')).not.toContain('nav-selected')
    expect(surface('c-1')).toContain('nav-selected')

    conversations[5]!.title = 'Updated history'
    activities['c-5'] = { version: 1, running: false, has_unread: true, unread_runs: [] }
    conversations[5]!.lastMessage = {
      id: 'm-5',
      conversationId: 'c-5',
      role: 'assistant',
      content: 'Fresh preview',
      timestamp: 2,
      status: 'sent',
    }
    await nextTick()
    const row = wrapper
      .findAll('[role="button"]')
      .find((button) => button.text().includes('Updated history'))!
    expect(row.text()).toContain('Fresh preview')
    expect(row.find('[aria-label="未读"]').exists()).toBe(true)
    await row.trigger('click')
    expect(wrapper.emitted('select')).toEqual([['c-5']])
    vi.useFakeTimers()
    vi.mocked(searchActivity).mockResolvedValueOnce([
      makeSearchBranch('c-5', { title: 'Updated history', last_message: 'Fresh preview' }),
    ])
    await wrapper.get('input').setValue('updated')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    vi.useRealTimers()
    expect(searchActivity).toHaveBeenCalledWith('updated', 100, expect.any(AbortSignal))
    expect(
      wrapper.findAll('[role="button"]').filter((button) => button.text().includes('Fresh preview'))
    ).toHaveLength(1)
    wrapper.unmount()
  })
})

const GAP = 2
const ROW = 56 + GAP // 3.5rem row + gap
const COMPACT_ROW = 44 + GAP // 2.75rem row + gap

const makeConversations = (n: number, pinned = 0): Conversation[] =>
  Array.from({ length: n }, (_, i) => ({
    id: `c${i}`,
    title: `Conversation ${i}`,
    pinned: i < pinned,
    // Minutes apart and recent, so every row stays in the unheaded today/yesterday run.
    updatedAt: Date.now() - i * 60_000,
    unreadCount: 0,
    lastMessage: {
      id: `m${i}`,
      conversationId: `c${i}`,
      role: 'assistant',
      content: i === 321 ? 'needle in the haystack' : `preview ${i}`,
      timestamp: 0,
      status: 'sent',
    },
  }))

describe('ChatSidebar windowed list', () => {
  let wrapper: VueWrapper | null = null
  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
  })
  const mountSidebar = async (props: Record<string, unknown> = {}) => {
    wrapper = mount(ChatSidebar, {
      props: { conversations: makeConversations(400), activities: {}, activeId: null, ...props },
      global: { stubs: { ModelAvatar: true } },
      attachTo: document.body,
    })
    await nextTick()
    return wrapper
  }
  const rows = (w: VueWrapper) => w.findAll('[data-conversation-id]')
  const ids = (w: VueWrapper) => rows(w).map((r) => r.attributes('data-conversation-id'))
  const row = (w: VueWrapper, id: string) => {
    const found = w.find(`[data-conversation-id="${id}"]`)
    if (!found.exists()) throw new Error(`row ${id} not rendered`)
    return found
  }
  const scroller = (w: VueWrapper) => w.find('.overflow-y-auto')
  const spacerHeight = (w: VueWrapper) =>
    Number(/height: (\d+)px/.exec(scroller(w).find('.relative').attributes('style') ?? '')?.[1])
  // The positioned wrapper is the row's parent; its translateY is the row's list offset.
  const offsetOf = (w: VueWrapper, id: string) =>
    Number(
      /translateY\((\d+)px\)/.exec(
        (row(w, id).element.parentElement as HTMLElement).getAttribute('style') ?? ''
      )?.[1]
    )
  const scrollTo = async (w: VueWrapper, top: number) => {
    ;(scroller(w).element as HTMLElement).scrollTop = top
    await scroller(w).trigger('scroll')
  }

  it('mounts only the rows near the viewport for 400 conversations', async () => {
    const w = await mountSidebar()
    expect(rows(w).length).toBeGreaterThanOrEqual(Math.ceil(680 / ROW))
    expect(rows(w).length).toBeLessThan(30)
    expect(ids(w)[0]).toBe('c0')
    // The scroll height still spans every conversation.
    expect(spacerHeight(w)).toBe(400 * ROW - GAP)
  })

  it('reveals later rows at their exact offsets when scrolled', async () => {
    const w = await mountSidebar()
    await scrollTo(w, 200 * ROW)
    expect(ids(w)).toContain('c200')
    expect(ids(w)).not.toContain('c0')
    for (const id of ids(w)) expect(offsetOf(w, id!)).toBe(Number(id!.slice(1)) * ROW)
    await scrollTo(w, 400 * ROW - 680)
    expect(ids(w)).toContain('c399')
  })

  it('highlights the active conversation and emits select for a clicked row', async () => {
    const w = await mountSidebar({ activeId: 'c2' })
    expect(row(w, 'c2').find('.conversation-sidebar-item').classes()).toContain('nav-selected')
    expect(row(w, 'c1').find('.conversation-sidebar-item').classes()).not.toContain('nav-selected')
    await row(w, 'c3').find('[role="button"]').trigger('click')
    expect(w.emitted('select')).toEqual([['c3']])
  })

  it('search queries the server, resets scroll, and shows the empty state', async () => {
    vi.useFakeTimers()
    const w = await mountSidebar()
    await scrollTo(w, 100 * ROW)
    vi.mocked(searchActivity).mockResolvedValueOnce([
      makeSearchBranch('c321', {
        title: 'Conversation 321',
        last_message: 'needle in the haystack',
      }),
    ])
    await w.get('input').setValue('needle')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    expect(searchActivity).toHaveBeenLastCalledWith('needle', 100, expect.any(AbortSignal))
    expect(ids(w)).toEqual(['c321'])
    expect((scroller(w).element as HTMLElement).scrollTop).toBe(0)
    expect(w.text()).not.toContain('没有找到对话')
    vi.mocked(searchActivity).mockResolvedValueOnce([])
    await w.get('input').setValue('zzz-no-match')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    vi.useRealTimers()
    expect(rows(w)).toHaveLength(0)
    expect(w.text()).toContain('没有找到对话')
  })

  it('keeps the row stride when collapsed and re-strides when compact toggles', async () => {
    const preferences = usePreferenceStore()
    preferences.setConversationListCompact(false)
    const w = await mountSidebar()
    await w.setProps({ collapsed: true })
    expect(spacerHeight(w)).toBe(400 * ROW - GAP)
    expect(row(w, 'c0').find('.conversation-sidebar-item').attributes('title')).toBe(
      'Conversation 0'
    )
    preferences.setConversationListCompact(true)
    await nextTick()
    await nextTick()
    expect(spacerHeight(w)).toBe(400 * COMPACT_ROW - GAP)
    for (const id of ids(w)) expect(offsetOf(w, id!)).toBe(Number(id!.slice(1)) * COMPACT_ROW)
    // Shorter rows fit more in the same viewport.
    expect(rows(w).length).toBeGreaterThanOrEqual(Math.ceil(680 / COMPACT_ROW))
    preferences.setConversationListCompact(false)
    await nextTick()
    await nextTick()
    expect(spacerHeight(w)).toBe(400 * ROW - GAP)
  })

  it.each([false, true])(
    'renders each row at the height the list strides by (compact=%s)',
    async (compact) => {
      usePreferenceStore().setConversationListCompact(compact)
      const w = await mountSidebar()
      const heightRem = conversationRowHeightRem(compact)
      const surface = row(w, 'c1').find('.conversation-sidebar-item').element as HTMLElement
      expect(surface.style.height).toBe(`${heightRem}rem`)
      // jsdom root font size falls back to 16px.
      expect(offsetOf(w, 'c1')).toBe(heightRem * 16 + conversationRowGapRem * 16)
    }
  )

  it('orders pinned rows first behind one background spanning the run', async () => {
    const conversations = makeConversations(400).map((c, i) => ({
      ...c,
      pinned: i % 50 === 7,
    }))
    const w = await mountSidebar({ conversations })
    expect(ids(w).slice(0, 8)).toEqual([
      'c7',
      'c57',
      'c107',
      'c157',
      'c207',
      'c257',
      'c307',
      'c357',
    ])
    const groups = w.findAll('.pinned-conversations')
    expect(groups).toHaveLength(1)
    expect(groups[0]!.attributes('style')).toContain('translateY(0px)')
    expect(groups[0]!.attributes('style')).toContain(`height: ${8 * ROW - GAP}px`)
    expect(offsetOf(w, 'c0')).toBe(8 * ROW)
  })

  it('measures pinned time labels for all pinned rows, not only mounted ones', async () => {
    const w = await mountSidebar({ conversations: makeConversations(400, 100) })
    expect(rows(w).length).toBeLessThan(30)
    const measure = w.find('span[aria-hidden="true"].invisible')
    expect(measure.findAll('span.block')).toHaveLength(100)
  })

  it('keeps a deleted row in its slot until its exit animation finishes', async () => {
    const animations: { onfinish: (() => void) | null; cancel: () => void }[] = []
    HTMLElement.prototype.animate = function () {
      const animation = { onfinish: null, cancel: vi.fn() }
      animations.push(animation)
      return animation as unknown as Animation
    }
    const conversations = makeConversations(400)
    const w = await mountSidebar({ conversations })
    await w.setProps({ conversations: conversations.filter((c) => c.id !== 'c2') })
    await nextTick()
    await nextTick()
    const leaving = row(w, 'c2')
    expect(leaving.attributes('inert')).toBeDefined()
    expect(offsetOf(w, 'c2')).toBe(2 * ROW)
    expect(offsetOf(w, 'c3')).toBe(3 * ROW)
    expect(animations).toHaveLength(1)
    animations[0]!.onfinish!()
    await nextTick()
    await nextTick()
    expect(ids(w)).not.toContain('c2')
    expect(offsetOf(w, 'c3')).toBe(2 * ROW)
  })

  it('lets a row that only left the loaded window go at once, unanimated', async () => {
    const animate = vi.fn()
    HTMLElement.prototype.animate = animate
    const conversations = makeConversations(6).map((c) => ({ ...c, treeId: 't' }))
    // Its tree still holds it: it only fell out of the list's loaded window.
    useChatStore().treeActivities = {
      t: { version: 1, branches: [{ session_id: 'c2' } as BranchActivity] },
    }
    const w = await mountSidebar({ conversations })
    await w.setProps({ conversations: conversations.filter((c) => c.id !== 'c2') })
    await nextTick()
    await nextTick()
    expect(ids(w)).not.toContain('c2')
    expect(animate).not.toHaveBeenCalled()
  })

  // A spent draft's row gives way to its conversation's in the same update.
  it('lets a draft row go at once, and offers it no swipe actions while listed', async () => {
    const animate = vi.fn()
    HTMLElement.prototype.animate = animate
    const conversations = makeConversations(4)
    const draft = {
      id: 'draft-k',
      draft: true,
      title: 'New Chat',
      updatedAt: Date.now(),
      unreadCount: 0,
    }
    const w = await mountSidebar({ conversations: [draft, ...conversations] })
    await row(w, 'draft-k').find('[role="button"]').trigger('contextmenu')
    expect(row(w, 'draft-k').find('[role="button"]').attributes('aria-expanded')).not.toBe('true')
    const entry = { id: 'b1', title: 'New Chat', updatedAt: Date.now(), unreadCount: 0 }
    await w.setProps({ conversations: [entry, ...conversations] })
    await nextTick()
    await nextTick()
    expect(ids(w)).not.toContain('draft-k')
    expect(ids(w)[0]).toBe('b1')
    expect(animate).not.toHaveBeenCalled()
  })

  it('heads each day group below the pinned run with a rule that takes its own stride', async () => {
    vi.useFakeTimers()
    // Saturday: the week began Monday 10-05.
    vi.setSystemTime(new Date(2026, 9, 10, 12))
    const at = (day: number, hour = 9) => new Date(2026, 9, day, hour).getTime()
    const base = makeConversations(1)[0]!
    const conversation = (id: string, updatedAt: number, pinned = false): Conversation => ({
      ...base,
      id,
      title: id,
      updatedAt,
      pinned,
    })
    const w = await mountSidebar({
      conversations: [
        conversation('pinned-old', at(1), true),
        conversation('today', at(10)),
        conversation('yesterday', at(9)),
        conversation('week', at(5)),
        conversation('month', at(2)),
        conversation('old', new Date(2026, 8, 20).getTime()),
        conversation('capability-demo', at(10, 11)),
      ],
    })
    const labels = () => w.findAll('.sidebar-day-rule').map((rule) => rule.text())
    expect(labels()).toEqual(['本周', '本月', '更早'])
    expect(ids(w)).toEqual([
      'pinned-old',
      'today',
      'yesterday',
      'week',
      'month',
      'old',
      'capability-demo',
    ])
    const RULE = 32 + GAP
    expect(offsetOf(w, 'yesterday')).toBe(2 * ROW)
    expect(offsetOf(w, 'week')).toBe(3 * ROW + RULE)
    expect(offsetOf(w, 'month')).toBe(4 * ROW + 2 * RULE)
    // Demo rows sort last whatever their time and stay under the group before them.
    expect(offsetOf(w, 'capability-demo')).toBe(6 * ROW + 3 * RULE)
    expect(spacerHeight(w)).toBe(7 * ROW + 3 * RULE - GAP)
    const groups = w.findAll('.pinned-conversations')
    expect(groups).toHaveLength(1)
    expect(groups[0]!.attributes('style')).toContain(`height: ${ROW - GAP}px`)
    // Groups follow the filtered list: a lone older match still gets its heading.
    vi.mocked(searchActivity).mockResolvedValueOnce([
      makeSearchBranch('pinned-old', {
        title: 'pinned-old',
        pinned: true,
        updated_at: new Date(at(1)).toISOString(),
      }),
      makeSearchBranch('old', {
        title: 'old',
        pinned: false,
        updated_at: new Date(2026, 8, 20).toISOString(),
      }),
    ])
    await w.get('input').setValue('old')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    expect(searchActivity).toHaveBeenLastCalledWith('old', 100, expect.any(AbortSignal))
    expect(ids(w)).toEqual(['pinned-old', 'old'])
    expect(labels()).toEqual(['更早'])
    expect(offsetOf(w, 'old')).toBe(ROW + RULE)
  })

  it('emits pin and delete from a swiped-open row', async () => {
    const w = await mountSidebar({ conversations: makeConversations(400, 1) })
    const target = row(w, 'c5')
    await target.find('[role="button"]').trigger('contextmenu')
    expect(target.find('[role="button"]').attributes('aria-expanded')).toBe('true')
    const button = (label: string) =>
      target.findAll('.swipe-action').find((b) => b.text().includes(label))!
    await button('置顶').trigger('click')
    expect(w.emitted('pin')).toEqual([['c5', true]])
    await target.find('[role="button"]').trigger('contextmenu')
    await button('删除').trigger('click')
    expect(w.emitted('delete')).toEqual([['c5']])
    await row(w, 'c0').find('[role="button"]').trigger('contextmenu')
    await row(w, 'c0')
      .findAll('.swipe-action')
      .find((b) => b.text().includes('取消置顶'))!
      .trigger('click')
    expect(w.emitted('pin')).toEqual([
      ['c5', true],
      ['c0', false],
    ])
  })

  it.each([false, true])(
    'toggles read status between pin and delete (compact=%s)',
    async (compact) => {
      usePreferenceStore().setConversationListCompact(compact)
      const conversations = makeConversations(10)
      const w = await mountSidebar({ conversations })
      const target = row(w, 'c5')
      await target.find('[role="button"]').trigger('contextmenu')
      expect(target.findAll('.swipe-action').map((b) => b.text())).toEqual([
        '置顶',
        '标为未读',
        '删除',
      ])
      await target.findAll('.swipe-action')[1]!.trigger('click')
      expect(w.emitted('read')).toEqual([['c5', false]])
      expect(target.find('[role="button"]').attributes('aria-expanded')).toBe('false')
      expect(w.emitted('select')).toBeUndefined()

      await w.setProps({
        activities: { c5: { version: 2, running: false, has_unread: true, unread_runs: [] } },
      })
      await target.find('[role="button"]').trigger('contextmenu')
      expect(target.findAll('.swipe-action')[1]!.text()).toBe('标为已读')
      await target.findAll('.swipe-action')[1]!.trigger('click')
      expect(w.emitted('read')).toEqual([
        ['c5', false],
        ['c5', true],
      ])
      w.unmount()
    }
  )
})

describe('ChatSidebar sub-agent conversations', () => {
  beforeEach(() => {
    viewport = 10_000
    window.localStorage.clear()
  })

  // Entries are branches: the parent branch, and the sub-agent's branch in its own tree.
  const conversations: Conversation[] = [
    { id: 'parent', treeId: 'tree_p', title: 'Parent', updatedAt: 2, unreadCount: 0 },
    {
      id: 'child',
      treeId: 'tree_c',
      title: 'Explore auth',
      updatedAt: 3,
      unreadCount: 0,
      origin: {
        kind: 'agent',
        parent_tree_id: 'tree_p',
        parent_session_id: 'parent',
        spawned_by_agent_name: 'common',
      },
    },
  ]
  const titles = (w: VueWrapper) =>
    w.findAll('[data-conversation-id]').map((row) => row.attributes('data-conversation-id'))
  const mountList = async (activeId: string | null = null) => {
    const w = mount(ChatSidebar, {
      props: { conversations, activities: {}, activeId },
      global: { stubs: { ModelAvatar: true } },
    })
    await nextTick()
    return w
  }

  it('lists sub-agent conversations by default with a sub-task badge', async () => {
    const w = await mountList()
    expect(titles(w)).toEqual(['child', 'parent'])
    const badge = w.find('[title="子任务 · 由「Parent」启动"]')
    expect(badge.text()).toBe('子任务')
    expect(w.find('[data-conversation-id="parent"]').text()).not.toContain('子任务')
  })

  it('names the spawning agent when the parent is not listed', async () => {
    const w = mount(ChatSidebar, {
      props: { conversations: [conversations[1]!], activities: {}, activeId: null },
      global: { stubs: { ModelAvatar: true } },
    })
    await nextTick()
    expect(w.find('[title="子任务 · 由「common」启动"]').exists()).toBe(true)
  })

  it('follows the hide preference while mounted', async () => {
    const w = await mountList()
    usePreferenceStore().setHideSubagentConversations(true)
    await nextTick()
    expect(titles(w)).toEqual(['parent'])
    usePreferenceStore().setHideSubagentConversations(false)
    await nextTick()
    expect(titles(w)).toEqual(['child', 'parent'])
  })

  it('keeps the open sub-agent conversation visible while hidden', async () => {
    usePreferenceStore().setHideSubagentConversations(true)
    const w = await mountList('child')
    expect(titles(w)).toEqual(['child', 'parent'])
  })
})

// Requirements under test (lines of work):
// - a line lists as one row, its branches under it, folded by default
// - a folded line still shows its branches running, unread or open
// - the row's toggle unfolds and folds the rest; it counts the line's branches
// - a line's row shows and orders by the line's newest activity
// - a search lists every match on its own
// - a pinned line keeps its branches inside the pinned run
// - a server without lines lists every entry as before
describe('ChatSidebar lines of work', () => {
  beforeEach(() => {
    viewport = 10_000
    window.localStorage.clear()
  })
  const NOW = Date.now()
  const entry = (id: string, minutesAgo: number, extra: Partial<Conversation> = {}) =>
    ({
      id,
      treeId: 't1',
      group: '0',
      title: 'TCP 三次握手',
      updatedAt: NOW - minutesAgo * 60_000,
      unreadCount: 0,
      lastMessage: {
        id: `m-${id}`,
        conversationId: id,
        role: 'assistant',
        content: `preview ${id}`,
        timestamp: 0,
        status: 'sent',
      },
      ...extra,
    }) as Conversation
  const line = (): Conversation[] => [
    entry('main', 5, { primary: true }),
    entry('btw1', 2),
    entry('btw2', 9),
    entry('other', 3, { treeId: 't2', title: '部署', group: '0', primary: true }),
  ]
  const mountList = async (conversations: Conversation[], props: Record<string, unknown> = {}) => {
    const w = mount(ChatSidebar, {
      props: { conversations, activities: {}, activeId: null, ...props },
      global: { stubs: { ModelAvatar: true } },
      attachTo: document.body,
    })
    await nextTick()
    return w
  }
  const ids = (w: VueWrapper) =>
    w.findAll('[data-conversation-id]').map((r) => r.attributes('data-conversation-id'))
  const toggle = (w: VueWrapper) => w.find('.line-toggle')
  const offsetOf = (w: VueWrapper, id: string) =>
    Number(
      /translateY\((\d+)px\)/.exec(
        (
          w.find(`[data-conversation-id="${id}"]`).element.parentElement as HTMLElement
        ).getAttribute('style') ?? ''
      )?.[1]
    )

  it('folds a line under its row and unfolds it from the toggle', async () => {
    const w = await mountList(line())
    // The line's newest activity (btw1, 2 minutes ago) puts it above "other".
    expect(ids(w)).toEqual(['main', 'other'])
    expect(toggle(w).text()).toBe('3')
    expect(toggle(w).findAll('svg')).toHaveLength(2)
    // The toggle is not inside the row's button, and the row keeps its place.
    expect(toggle(w).element.closest('[role="button"]')).toBeNull()
    expect(w.find('[data-conversation-id="main"] .line-toggle-place').text()).toBe('3')
    expect(toggle(w).attributes('aria-expanded')).toBe('false')
    expect(toggle(w).attributes('aria-label')).toBe('展开 2 条分支')
    await toggle(w).trigger('click')
    expect(ids(w)).toEqual(['main', 'btw1', 'btw2', 'other'])
    expect(toggle(w).attributes('aria-expanded')).toBe('true')
    expect(w.emitted('select')).toBeUndefined()
    // Nested rows: indented, the preview alone, and their own stride.
    const nested = w.find('[data-conversation-id="btw1"] .conversation-sidebar-item')
    expect(nested.classes()).toContain('sidebar-row-nested')
    expect(nested.text()).toContain('preview btw1')
    expect(nested.text()).not.toContain('TCP 三次握手')
    expect(offsetOf(w, 'btw2') - offsetOf(w, 'btw1')).toBe(32 + GAP)
    expect(
      (w.find('[data-conversation-id="btw1"] .conversation-sidebar-item').element as HTMLElement)
        .style.height
    ).toBe('2rem')
    await toggle(w).trigger('click')
    expect(ids(w)).toEqual(['main', 'other'])
    w.unmount()
  })

  it("shows the line's newest time on its row", async () => {
    const w = await mountList(line())
    const time = (id: string) => w.find(`[data-conversation-id="${id}"] .conversation-time`).text()
    expect(time('main')).toBe(display.formatTime(NOW - 2 * 60_000))
    w.unmount()
  })

  it('keeps branches running, unread or open in view while folded', async () => {
    const running = { version: 1, running: true, has_unread: false, unread_runs: [] }
    const unread = { version: 1, running: false, has_unread: true, unread_runs: [] }
    const conversations = [
      entry('main', 5, { primary: true }),
      entry('run', 2),
      entry('done', 3),
      entry('open', 4),
      entry('idle', 6),
    ]
    const w = await mountList(conversations, {
      activeId: 'open',
      activities: { run: running, done: unread },
    })
    expect(ids(w)).toEqual(['main', 'run', 'done', 'open'])
    w.unmount()
  })

  it("keeps a line row's own unread mark beside its toggle", async () => {
    const unread = { version: 1, running: false, has_unread: true, unread_runs: [] }
    const w = await mountList(line(), { activities: { main: unread } })
    const meta = w.find('[data-conversation-id="main"] .conversation-meta')
    const status = meta.find('[role="status"]')
    expect(status.attributes('aria-label')).toBe('未读')
    // The mark takes the second line's first column; the toggle's place, the second.
    expect(status.classes()).toEqual(expect.arrayContaining(['col-start-1', 'row-start-2']))
    expect(meta.find('.line-toggle-place').classes()).toEqual(
      expect.arrayContaining(['col-start-2', 'row-start-2'])
    )
    w.unmount()
  })

  it('lists every match on its own while searching', async () => {
    vi.useFakeTimers()
    const w = await mountList(line())
    vi.mocked(searchActivity).mockResolvedValueOnce([
      makeSearchBranch('btw1', { tree_id: 't1', group: '0', last_message: 'preview btw1' }),
      makeSearchBranch('btw2', { tree_id: 't1', group: '0', last_message: 'preview btw2' }),
    ])
    await w.get('input').setValue('preview btw')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    vi.useRealTimers()
    expect(ids(w)).toEqual(['btw1', 'btw2'])
    expect(toggle(w).exists()).toBe(false)
    expect(
      w.find('[data-conversation-id="btw1"] .conversation-sidebar-item').classes()
    ).not.toContain('sidebar-row-nested')
    w.unmount()
  })

  it('keeps a pinned line together inside the pinned run', async () => {
    const conversations = [
      entry('main', 50, { primary: true, pinned: true }),
      entry('btw1', 40),
      entry('other', 1, { treeId: 't2', group: '0', primary: true }),
    ]
    const w = await mountList(conversations)
    await toggle(w).trigger('click')
    expect(ids(w)).toEqual(['main', 'btw1', 'other'])
    const runs = w.findAll('.pinned-conversations')
    expect(runs).toHaveLength(1)
    expect(runs[0]!.attributes('style')).toContain(`height: ${ROW + 32}px`)
    w.unmount()
  })

  it('ranks pinned lines by their newest activity', async () => {
    const conversations = [
      entry('old', 50, { primary: true, pinned: true }),
      entry('fresh', 1),
      entry('mid', 10, { treeId: 't2', primary: true, pinned: true }),
    ]
    const w = await mountList(conversations)
    expect(ids(w)).toEqual(['old', 'mid'])
    w.unmount()
  })

  it('lists every entry as a row when the server sends no lines', async () => {
    const conversations = line().map(({ group: _group, primary: _primary, ...c }) => c)
    const w = await mountList(conversations)
    expect(ids(w)).toEqual(['btw1', 'other', 'main', 'btw2'])
    expect(toggle(w).exists()).toBe(false)
    w.unmount()
  })
})

describe('ChatSidebar feed status', () => {
  const mountWith = (props: Record<string, unknown>) =>
    mount(ChatSidebar, {
      props: { conversations: [], activities: {}, activeId: null, ...props },
      global: { stubs: { ModelAvatar: true } },
    })
  const status = (w: VueWrapper) => w.find('.sidebar-feed-status')
  const pull = async (w: VueWrapper) => {
    const list = w.find('.overflow-y-auto').element as HTMLElement
    const fire = (type: string, y?: number) => {
      const event = new Event(type) as TouchEvent
      Object.defineProperty(event, 'touches', {
        value: y === undefined ? [] : [{ clientX: 0, clientY: y }],
      })
      list.dispatchEvent(event)
    }
    fire('touchstart', 0)
    fire('touchmove', 200)
    fire('touchend')
    await nextTick()
  }

  it('shows nothing while the feed is live', () => {
    const w = mountWith({ feedState: 'live' })
    expect(status(w).exists()).toBe(false)
    w.unmount()
  })

  it('labels a reconnect as receiving and a failure as not connected', async () => {
    const w = mountWith({ feedState: 'syncing' })
    expect(status(w).classes()).toContain('is-syncing')
    expect(status(w).text()).toBe('收取中')
    await w.setProps({ feedState: 'offline' })
    expect(status(w).classes()).toContain('is-offline')
    expect(status(w).text()).toBe('未连接')
    w.unmount()
  })

  it.each(['live', 'offline'] as const)(
    'a pull shows a spinner until sync settles as %s',
    async (feedState) => {
      let settle!: () => void
      const sync = vi.fn(() => new Promise<void>((resolve) => (settle = resolve)))
      const w = mountWith({ feedState: 'offline', sync })
      await pull(w)
      await pull(w)
      expect(sync).toHaveBeenCalledOnce()
      expect(w.find('.manual-refresh-spinner').exists()).toBe(true)
      expect(status(w).exists()).toBe(false)
      settle()
      await w.setProps({ feedState })
      await nextTick()
      await vi.waitFor(() => expect(w.find('.manual-refresh-spinner').exists()).toBe(false))
      if (feedState === 'live') expect(status(w).exists()).toBe(false)
      else expect(status(w).text()).toBe('未连接')
      w.unmount()
    }
  )

  it('without sync (the desktop list) a pull shows neither the manual spinner nor title status', async () => {
    const w = mountWith({ feedState: 'live' })
    await pull(w)
    expect(w.find('.manual-refresh-spinner').exists()).toBe(false)
    expect(status(w).exists()).toBe(false)
    w.unmount()
  })
})

// Requirement: the list and the open card read one run state. An entry the server stops
// listing (a branch grew from its tail) while it is open is kept, and ends its run in
// both places at once.
describe('ChatSidebar run state from the store', () => {
  it('shows a kept, no-longer-listed entry as not running, like its card', async () => {
    const store = useChatStore()
    const run = { run_id: 'r', session_id: 'b', status: 'running' as const, final_message_id: 0 }
    const branch = (session: string, partial: Partial<BranchActivity> = {}): BranchActivity => ({
      running: false,
      has_unread: false,
      unread_runs: [],
      session_id: session,
      tree_id: 'tree',
      title: session,
      last_message: `${session} preview`,
      pinned: false,
      updated_at: '2026-10-11T00:00:01Z',
      ...partial,
    })
    store.applyActivities({
      tree: {
        version: 1,
        branches: [branch('a'), branch('b', { running: true, active_run: run })],
      },
    })
    store.activeConversationId = 'b'
    const w = mount(ChatSidebar, {
      props: { conversations: store.conversations, activities: store.activities, activeId: 'b' },
      global: { stubs: { ModelAvatar: true } },
    })
    await nextTick()
    const running = () => w.find('[data-conversation-id="b"] [aria-label="运行中"]').exists()
    expect(running()).toBe(true)

    store.applyActivities({ tree: { version: 2, branches: [branch('a'), branch('grown')] } })
    await w.setProps({ conversations: store.conversations, activities: store.activities })
    expect(store.conversations.some((c) => c.id === 'b')).toBe(true)
    expect(store.isConversationRunning('b')).toBe(false)
    expect(running()).toBe(false)
    w.unmount()
  })
})

describe('ChatSidebar server search and bottom pagination', () => {
  afterEach(() => {
    usePreferenceStore().setHideSubagentConversations(false)
    const store = useChatStore()
    store.hasMoreActivities = false
    store.isLoadingMoreActivities = false
  })

  it('respects hideSubagents in search results and records branch tree mapping on select', async () => {
    vi.useFakeTimers()
    usePreferenceStore().setHideSubagentConversations(true)
    const store = useChatStore()
    vi.mocked(searchActivity).mockResolvedValueOnce([
      makeSearchBranch('user_match', { tree_id: 'tree_remote', title: 'Matched chat' }),
      makeSearchBranch('sub_match', {
        tree_id: 'tree_sub',
        title: 'Subagent task',
        origin: { kind: 'agent', parent_tree_id: 'tree_remote', parent_session_id: 'user_match' },
      }),
    ])
    const w = mount(ChatSidebar, {
      props: { conversations: [], activities: {}, activeId: null },
      global: { stubs: { ModelAvatar: true } },
      attachTo: document.body,
    })
    await nextTick()
    await w.get('input').setValue('matched')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()

    const visibleIds = w
      .findAll('[data-conversation-id]')
      .map((el) => el.attributes('data-conversation-id'))
    expect(visibleIds).toEqual(['user_match'])

    await w.get('[data-conversation-id="user_match"] [role="button"]').trigger('click')
    expect(store.treeIdOf('user_match')).toBe('tree_remote')
    expect(w.emitted('select')).toEqual([['user_match']])
    w.unmount()
  })

  it('shows a clean offline search error when the feed is offline', async () => {
    vi.useFakeTimers()
    vi.mocked(searchActivity).mockRejectedValueOnce(new Error('network down'))
    const w = mount(ChatSidebar, {
      props: { conversations: [], activities: {}, activeId: null, feedState: 'offline' },
      global: { stubs: { ModelAvatar: true } },
      attachTo: document.body,
    })
    await w.get('input').setValue('hello')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()

    expect(w.get('[data-testid="sidebar-search-error"]').text()).toContain('当前未连接')
    w.unmount()
  })

  it('does not trigger delete-exit animations when changing or clearing out-of-window search results', async () => {
    vi.useFakeTimers()
    const animate = vi.fn(() => ({ cancel: vi.fn(), onfinish: null }))
    HTMLElement.prototype.animate = animate as unknown as HTMLElement['animate']
    vi.mocked(searchActivity).mockResolvedValueOnce([
      makeSearchBranch('out_of_window', { tree_id: 'tree_far', title: 'Archived match' }),
    ])
    const w = mount(ChatSidebar, {
      props: { conversations: makeConversations(2), activities: {}, activeId: null },
      global: { stubs: { ModelAvatar: true } },
      attachTo: document.body,
    })
    await nextTick()
    await w.get('input').setValue('archived')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    expect(w.find('[data-conversation-id="out_of_window"]').exists()).toBe(true)

    await w.get('input').setValue('')
    await nextTick()
    expect(animate).not.toHaveBeenCalled()
    expect(w.find('[data-conversation-id="out_of_window"]').exists()).toBe(false)
    w.unmount()
  })

  it('triggers loadMoreSessions near the bottom and shows loading indicator while loadingMore is true', async () => {
    const store = useChatStore()
    store.hasMoreActivities = true
    store.isLoadingMoreActivities = false
    const loadMoreSessions = vi.fn(async () => {})
    const w = mount(ChatSidebar, {
      props: {
        conversations: makeConversations(50),
        activities: {},
        activeId: null,
      },
      global: {
        stubs: { ModelAvatar: true },
        provide: {
          [chatPaginationKey as symbol]: {
            loadMoreSessions,
            loadOlderMessages: vi.fn(async () => false),
          },
        },
      },
      attachTo: document.body,
    })
    await nextTick()
    const list = w.get('[data-testid="sidebar-scroll-list"]')
    ;(list.element as HTMLElement).scrollTop = 50 * ROW - 680
    await list.trigger('scroll')
    expect(loadMoreSessions).toHaveBeenCalledTimes(1)

    store.isLoadingMoreActivities = true
    await nextTick()
    expect(w.find('[data-testid="sidebar-load-more"]').exists()).toBe(true)
    await list.trigger('scroll')
    expect(loadMoreSessions).toHaveBeenCalledTimes(1)
    store.hasMoreActivities = false
    store.isLoadingMoreActivities = false
    w.unmount()
  })

  it('automatically triggers loadMoreSessions when hideSubagents leaves viewport underfilled', async () => {
    usePreferenceStore().setHideSubagentConversations(true)
    const store = useChatStore()
    store.hasMoreActivities = true
    store.isLoadingMoreActivities = false
    const loadMoreSessions = vi.fn(async () => {})
    const conversations: Conversation[] = [
      ...makeConversations(2),
      ...Array.from({ length: 48 }, (_, i) => ({
        id: `sub_${i}`,
        title: `Subagent ${i}`,
        updatedAt: Date.now() - (i + 3) * 60_000,
        unreadCount: 0,
        origin: { kind: 'agent', parent_tree_id: 't_p', parent_session_id: 'c0' },
      })),
    ]
    const w = mount(ChatSidebar, {
      props: { conversations, activities: {}, activeId: null },
      global: {
        stubs: { ModelAvatar: true },
        provide: {
          [chatPaginationKey as symbol]: {
            loadMoreSessions,
            loadOlderMessages: vi.fn(async () => false),
          },
        },
      },
      attachTo: document.body,
    })
    await nextTick()
    await nextTick()
    expect(loadMoreSessions).toHaveBeenCalledTimes(1)
    w.unmount()
  })
})
