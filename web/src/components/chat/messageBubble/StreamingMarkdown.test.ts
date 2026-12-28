import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick } from 'vue'
import StreamingMarkdown from './StreamingMarkdown.vue'

const renderCounts = new Map<string, number>()
const mdPreviewStub = defineComponent({
  props: {
    editorId: String,
    modelValue: String,
    sanitize: Function,
    theme: String,
  },
  setup(props) {
    return () => {
      const id = props.editorId ?? 'unknown'
      renderCounts.set(id, (renderCounts.get(id) ?? 0) + 1)
      const html = (props.sanitize as ((v: string) => string) | undefined)?.(
        `<p>${props.modelValue ?? ''}</p>`
      )
      return h('div', {
        'data-testid': 'md-preview',
        'data-editor-id': id,
        innerHTML: html ?? '',
      })
    }
  },
})

describe('StreamingMarkdown', () => {
  it('renders a single direct MdPreview without wrapper when freeze is false', () => {
    renderCounts.clear()
    const resting = vi.fn((html: string) => html)
    const live = vi.fn((html: string) => html)
    const wrapper = mount(StreamingMarkdown, {
      props: {
        editorId: 'preview-hist',
        markdown: '```ts\nconst x = 1\n```\n\nMiddle.\n\nTail.',
        freeze: false,
        active: false,
        liveSanitize: live,
        restingSanitize: resting,
        theme: 'light',
      },
      global: { stubs: { MdPreview: mdPreviewStub } },
    })
    expect(wrapper.findAll('[data-testid="md-preview"]')).toHaveLength(1)
    expect(wrapper.element.getAttribute('data-testid')).toBe('md-preview')
    expect(resting).toHaveBeenCalledTimes(1)
    expect(live).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('freezes settled chunks without re-rendering them as tail tokens arrive and preserves the tail instance', async () => {
    renderCounts.clear()
    const resting = vi.fn((html: string) => html)
    const live = vi.fn((html: string) => html)
    const onTailBoundary = vi.fn()

    const wrapper = mount(StreamingMarkdown, {
      props: {
        editorId: 'preview-live',
        markdown: '```ts\nconst x = 1\n```\n\nMiddle paragraph.',
        freeze: true,
        active: true,
        segmentKey: 'lead',
        liveSanitize: live,
        restingSanitize: resting,
        theme: 'light',
        onTailBoundary,
      },
      global: { stubs: { MdPreview: mdPreviewStub } },
    })

    const initialTailEl = wrapper.get('[data-editor-id="preview-live"]').element
    expect(wrapper.findAll('[data-testid="md-preview"]')).toHaveLength(1)

    // Third top-level block settles the code fence into chunk b-0 while keeping the tail mounted.
    await wrapper.setProps({
      markdown: '```ts\nconst x = 1\n```\n\nMiddle paragraph.\n\nThird block start',
    })
    await nextTick()
    expect(wrapper.findAll('[data-testid="md-preview"]')).toHaveLength(2)
    expect(wrapper.get('[data-editor-id="preview-live"]').element).toBe(initialTailEl)
    expect(renderCounts.get('preview-live-b-0')).toBe(1)
    expect(onTailBoundary).toHaveBeenLastCalledWith({
      segmentKey: 'lead',
      settledLength: expect.any(Number),
      settledBlockCount: 1,
    })

    // Appending more tokens to the tail must NOT re-render the settled chunk b-0.
    for (const suffix of [' a', ' ab', ' abc']) {
      await wrapper.setProps({
        markdown: `\`\`\`ts\nconst x = 1\n\`\`\`\n\nMiddle paragraph.\n\nThird block start${suffix}`,
      })
    }
    expect(renderCounts.get('preview-live-b-0')).toBe(1)
    expect(renderCounts.get('preview-live')).toBeGreaterThanOrEqual(5)
    wrapper.unmount()
  })

  it('remounts only blocks holding attachment URIs when attachmentVersion changes', async () => {
    renderCounts.clear()
    const wrapper = mount(StreamingMarkdown, {
      props: {
        editorId: 'preview-att',
        markdown: [
          '```ts\nconst plain = 1\n```',
          '> ![](attachment:/n1/0)\n\n```ts\nconst after = 2\n```',
          'Middle prose block.',
          'Frontier prose block.',
        ].join('\n\n'),
        freeze: true,
        active: true,
        liveSanitize: (h) => h,
        restingSanitize: (h) => h,
        attachmentVersion: 'v1',
        theme: 'light',
      },
      global: { stubs: { MdPreview: mdPreviewStub } },
    })

    const plainEl = wrapper.get('[data-editor-id="preview-att-b-0"]').element
    const attEl = wrapper.get('[data-editor-id="preview-att-b-1"]').element

    await wrapper.setProps({ attachmentVersion: 'v2' })
    await nextTick()

    expect(wrapper.get('[data-editor-id="preview-att-b-0"]').element).toBe(plainEl)
    expect(wrapper.get('[data-editor-id="preview-att-b-1"]').element).not.toBe(attEl)
    wrapper.unmount()
  })

  it('calls onUnchangedTail when the very first freeze leaves an identical tail string', async () => {
    const onUnchangedTail = vi.fn()
    const longPara = 'A'.repeat(720)
    const wrapper = mount(StreamingMarkdown, {
      props: {
        editorId: 'preview-same-tail',
        markdown: `${longPara}\n\n${longPara}`,
        freeze: true,
        active: true,
        liveSanitize: (h) => h,
        restingSanitize: (h) => h,
        theme: 'light',
        onUnchangedTail,
      },
      global: { stubs: { MdPreview: mdPreviewStub } },
    })

    // First freeze settles block 0; tail remains `${longPara}\n\n${longPara}` (identical string).
    await wrapper.setProps({
      markdown: `${longPara}\n\n${longPara}\n\n${longPara}`,
    })
    expect(onUnchangedTail).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})
