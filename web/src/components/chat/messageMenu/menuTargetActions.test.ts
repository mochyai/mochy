import { mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import { describe, expect, it, vi } from 'vitest'
import {
  formatInlineDeliverableTargetId,
  injectMenuTargetRegistry,
  provideMenuTargetRegistry,
  type MenuTargetHandler,
  type MenuTargetRegistry,
} from './menuTargetActions'

describe('menuTargetActions', () => {
  it('formats inline deliverable target IDs with URI encoding', () => {
    expect(formatInlineDeliverableTargetId('msg:1', 'space:/Documents/a b.pdf', 'a:b')).toBe(
      'deliverable:msg%3A1:space%3A%2FDocuments%2Fa%20b.pdf:a%3Ab'
    )
    expect(formatInlineDeliverableTargetId('m1', '/workspace/report.pdf')).toBe(
      'deliverable:m1:%2Fworkspace%2Freport.pdf:'
    )
  })

  it('returns undefined when injected outside a provider', () => {
    let injected: MenuTargetRegistry | undefined
    mount(
      defineComponent({
        setup() {
          injected = injectMenuTargetRegistry()
          return () => h('div')
        },
      })
    )
    expect(injected).toBeUndefined()
  })

  it('registers, resolves, and unregisters direct targets and inline deliverable resolvers', () => {
    let provided!: MenuTargetRegistry
    let injected: MenuTargetRegistry | undefined

    const Child = defineComponent({
      setup() {
        injected = injectMenuTargetRegistry()
        return () => h('span')
      },
    })
    mount(
      defineComponent({
        setup() {
          provided = provideMenuTargetRegistry()
          return () => h(Child)
        },
      })
    )

    expect(injected).toBe(provided)
    expect(provided.get(undefined)).toBeUndefined()
    expect(provided.get('')).toBeUndefined()
    expect(provided.get('missing-id')).toBeUndefined()

    const directHandler: MenuTargetHandler = {
      kind: 'file',
      canPreview: () => true,
      preview: vi.fn(),
    }
    provided.register('file-1', directHandler)
    expect(provided.get('file-1')).toBe(directHandler)

    provided.unregister('file-1')
    expect(provided.get('file-1')).toBeUndefined()

    const inlineHandler: MenuTargetHandler = {
      kind: 'file',
      canDownload: () => true,
      download: vi.fn(),
    }
    const resolver = vi.fn(() => inlineHandler)
    provided.registerDeliverableResolver('m-1', resolver)

    const inlineId = formatInlineDeliverableTargetId('m-1', 'space:/docs/a.md', 'a.md')
    expect(provided.get(inlineId)).toBe(inlineHandler)
    expect(resolver).toHaveBeenCalledWith('space:/docs/a.md', 'a.md')

    // Malformed inline target IDs fail safely.
    expect(provided.get('deliverable:only-two')).toBeUndefined()
    expect(provided.get('deliverable:%E0%A4%A:ref:label')).toBeUndefined()

    provided.unregisterDeliverableResolver('m-1')
    expect(provided.get(inlineId)).toBeUndefined()
  })
})
