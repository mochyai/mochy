import { mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, describe, expect, it } from 'vitest'
import { defineComponent, h, nextTick, ref, type Component, type Ref } from 'vue'
import type { ToolCallState } from '@/features/chat/types'
import { usePreferenceStore } from '@/shared/stores/preferenceStore'
import { provideRetainedRow, provideRetainedStateStore } from '../retainedState'
import CollapsibleContent from './CollapsibleContent.vue'
import ToolCallBubble from './ToolCallBubble.vue'
import ToolCallCommandView from './ToolCallCommandView.vue'
import ToolCallFileGroupBubble from './ToolCallFileGroupBubble.vue'
import ToolCallRawView from './ToolCallRawView.vue'
import type { FriendlyCommandView } from './toolCallFriendly'

let mounted: VueWrapper | undefined
afterEach(() => mounted?.unmount())

// One row of a chat card's list: a store, the row's scope, and a child that can leave and return.
function mountRow(
  child: Component,
  props: Ref<Record<string, unknown>>,
  rowKey: Ref<string>,
  prepare?: () => void
) {
  setActivePinia(createPinia())
  prepare?.()
  const shown = ref(true)
  const Row = defineComponent({
    setup() {
      provideRetainedRow(rowKey.value)
      return () => h(child, props.value)
    },
  })
  const wrapper = mount(
    defineComponent({
      setup() {
        provideRetainedStateStore()
        return () => (shown.value ? h(Row, { key: rowKey.value }) : null)
      },
    }),
    { attachTo: document.body }
  )
  mounted = wrapper
  const remount = async (change?: () => void) => {
    shown.value = false
    await nextTick()
    change?.()
    shown.value = true
    await nextTick()
  }
  return { wrapper, remount }
}

const grep = (id: string): ToolCallState => ({
  id,
  name: 'Grep',
  args: { pattern: 'needle', path: 'src' },
  status: 'done',
  result: 'Found 1 file\nsrc/a.ts',
})
const disclosure = (wrapper: VueWrapper) =>
  wrapper.get('.tool-disclosure').attributes('aria-expanded')

describe('ToolCallBubble across a remount', () => {
  it("restores the reader's opened details; a fresh row starts folded", async () => {
    const key = ref('r1')
    const row = mountRow(
      ToolCallBubble,
      ref({ toolCall: grep('g1'), autoDetails: 'collapsed' }),
      key
    )
    expect(disclosure(row.wrapper)).toBe('false')
    await row.wrapper.get('.tool-disclosure').trigger('click')
    await row.remount()
    expect(disclosure(row.wrapper)).toBe('true')
    await row.remount(() => (key.value = 'r2'))
    expect(disclosure(row.wrapper)).toBe('false')
  })

  it('keeps each tool call of a row apart', async () => {
    setActivePinia(createPinia())
    const shown = ref(true)
    const wrapper = mount(
      defineComponent({
        setup() {
          provideRetainedStateStore()
          provideRetainedRow('r1')
          return () =>
            shown.value
              ? h('div', [
                  h(ToolCallBubble, { toolCall: grep('g1'), autoDetails: 'collapsed' }),
                  h(ToolCallBubble, { toolCall: grep('g2'), autoDetails: 'collapsed' }),
                ])
              : null
        },
      })
    )
    mounted = wrapper
    await wrapper.findAll('.tool-disclosure')[1]!.trigger('click')
    shown.value = false
    await nextTick()
    shown.value = true
    await nextTick()
    const states = wrapper.findAll('.tool-disclosure').map((b) => b.attributes('aria-expanded'))
    expect(states).toEqual(['false', 'true'])
  })
})

describe('file groups across a remount', () => {
  const read = (id: string): ToolCallState => ({
    id,
    name: 'Read',
    args: { file_path: `/workspace/${id}.ts` },
    status: 'done',
    result: 'ok',
  })

  it('keeps its opened details and independent per-file inner folds while the group grows', async () => {
    const key = ref('r1')
    const longRead = (id: string): ToolCallState =>
      read(id) && {
        ...read(id),
        result: Array.from({ length: 8 }, (_, i) => `${i + 1}\tline ${i + 1}`).join('\n'),
      }
    const props = ref<Record<string, unknown>>({
      kind: 'read',
      toolCalls: [longRead('f1'), longRead('f2')],
      autoDetails: 'collapsed',
    })
    const row = mountRow(ToolCallFileGroupBubble, props, key)
    await row.wrapper.get('.tool-disclosure').trigger('click')
    const toggles = () => row.wrapper.findAll('[data-tool-file-details] button')
    expect(toggles().map((b) => b.attributes('aria-expanded'))).toEqual(['false', 'false'])
    await toggles()[0]?.trigger('click')
    expect(toggles().map((b) => b.attributes('aria-expanded'))).toEqual(['true', 'false'])
    await row.remount(() => {
      props.value = {
        ...props.value,
        toolCalls: [longRead('f1'), longRead('f2'), longRead('f3')],
      }
    })
    expect(disclosure(row.wrapper)).toBe('true')
    expect(toggles().map((b) => b.attributes('aria-expanded'))).toEqual(['true', 'false', 'false'])
    await row.remount(() => (key.value = 'r2'))
    expect(disclosure(row.wrapper)).toBe('false')
  })
})

const longText = Array.from({ length: 8 }, (_, i) => `line ${i + 1}`).join('\n')
const folded = (el: VueWrapper | ReturnType<VueWrapper['get']>) =>
  el.get('button').attributes('aria-expanded') === 'false'

describe('CollapsibleContent across a remount', () => {
  const content = (retainName?: string) =>
    ref<Record<string, unknown>>({ text: longText, collapsible: true, retainName })

  it("restores the reader's opening, with no inline animation styles left", async () => {
    const key = ref('r1')
    const row = mountRow(CollapsibleContent, content('result'), key)
    expect(folded(row.wrapper)).toBe(true)
    await row.wrapper.get('button').trigger('click')
    await row.remount()
    expect(folded(row.wrapper)).toBe(false)
    expect(row.wrapper.get('button').text()).toBe('收起')
    const el = row.wrapper.get('[data-fold-pin]').element as HTMLElement
    expect([el.style.maxHeight, el.style.transition]).toEqual(['', ''])
    await row.remount(() => (key.value = 'r2'))
    expect(folded(row.wrapper)).toBe(true)
  })

  it("restores a reader's fold when long content starts open", async () => {
    const key = ref('r1')
    const row = mountRow(CollapsibleContent, content('result'), key, () => {
      usePreferenceStore().secondaryLongContentAutoCollapse = false
    })
    expect(folded(row.wrapper)).toBe(false)
    await row.wrapper.get('button').trigger('click')
    await row.remount()
    expect(folded(row.wrapper)).toBe(true)
    await row.remount(() => (key.value = 'r2'))
    expect(folded(row.wrapper)).toBe(false)
  })
})

describe('raw view folds across a remount', () => {
  const rawProps = (id: string, compact: boolean) => ({
    toolCall: { id, name: 'Tool', status: 'done', args: {}, result: longText } as ToolCallState,
    toolCallCompact: compact,
    status: 'done' as const,
    parsedArgs: { body: longText },
    parsedResult: longText,
    hasArgs: true,
    hasResult: true,
    blockArgs: [['body', longText]] as [string, unknown][],
    displayInlineArgs: '',
    displayOutput: longText,
    argsComplete: true,
  })

  it.each([true, false])(
    'keeps args and result apart, per call (compact = %s)',
    async (compact) => {
      setActivePinia(createPinia())
      const shown = ref(true)
      const wrapper = mount(
        defineComponent({
          setup() {
            provideRetainedStateStore()
            provideRetainedRow('r1')
            return () =>
              shown.value
                ? h('div', [
                    h(ToolCallRawView, rawProps('a', compact)),
                    h(ToolCallRawView, rawProps('b', compact)),
                  ])
                : null
          },
        })
      )
      mounted = wrapper
      const toggles = () => wrapper.findAll('button[aria-expanded]')
      expect(toggles().map((b) => b.attributes('aria-expanded') === 'false')).toEqual([
        true,
        true,
        true,
        true,
      ])
      await toggles()[1]!.trigger('click') // a's result
      shown.value = false
      await nextTick()
      shown.value = true
      await nextTick()
      expect(toggles().map((b) => b.attributes('aria-expanded') === 'false')).toEqual([
        true,
        false,
        true,
        true,
      ])
    }
  )
})

describe('ToolCallCommandView across a remount', () => {
  const command: FriendlyCommandView = {
    kind: 'command',
    displayName: '运行命令',
    description: '',
    command: longText,
    workdir: '',
    notes: [],
    exited: true,
    exitCode: '0',
    output: longText,
    savedPath: '',
  }
  const toggle = (wrapper: VueWrapper, label: string) =>
    wrapper.get(`[aria-label="${label}"]`).trigger('click')

  it("restores the reader's opened command and output independently", async () => {
    const key = ref('r1')
    const row = mountRow(ToolCallCommandView, ref({ command }), key)
    await toggle(row.wrapper, '展开完整输出')
    await row.remount()
    expect(row.wrapper.find('[aria-label="展开完整命令"]').exists()).toBe(true)
    expect(row.wrapper.find('[aria-label="收起命令输出"]').exists()).toBe(true)
    await toggle(row.wrapper, '展开完整命令')
    await row.remount()
    expect(row.wrapper.find('[aria-label="收起命令"]').exists()).toBe(true)
    expect(row.wrapper.findAll('.overflow-hidden')).toHaveLength(0)
    await row.remount(() => (key.value = 'r2'))
    expect(row.wrapper.find('[aria-label="展开完整命令"]').exists()).toBe(true)
    expect(row.wrapper.find('[aria-label="展开完整输出"]').exists()).toBe(true)
  })
})
