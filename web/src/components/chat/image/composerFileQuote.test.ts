import { describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount } from '@vue/test-utils'
import {
  COMPOSER_FILE_QUOTE_KEY,
  injectComposerFileQuote,
  provideComposerFileQuote,
  type ComposerFileQuoteHost,
} from './composerFileQuote'
import type { SpacePickedAttachment } from './useComposerAttachments'

describe('composerFileQuote', () => {
  it('provides and injects the composer file quote host across descendant components', () => {
    const canQuote = vi.fn(() => true)
    const quoteSpaceFile = vi.fn()
    const notify = vi.fn()
    const host: ComposerFileQuoteHost = {
      canQuote,
      quoteSpaceFile,
      notify,
    }

    let injected: ComposerFileQuoteHost | undefined
    const Consumer = defineComponent({
      setup() {
        injected = injectComposerFileQuote()
        return () => h('div')
      },
    })
    const Provider = defineComponent({
      setup() {
        provideComposerFileQuote(host)
        return () => h(Consumer)
      },
    })

    const wrapper = mount(Provider)
    expect(injected).toBe(host)

    const sample: SpacePickedAttachment = {
      fileId: 'f-1',
      name: 'report.pdf',
      mimeType: 'application/pdf',
      size: 2048,
      kind: 'file',
      spacePath: 'Documents/report.pdf',
    }
    expect(injected?.canQuote()).toBe(true)
    injected?.quoteSpaceFile(sample)
    injected?.notify?.('已引用', 'success')

    expect(canQuote).toHaveBeenCalledTimes(1)
    expect(quoteSpaceFile).toHaveBeenCalledWith(sample)
    expect(notify).toHaveBeenCalledWith('已引用', 'success')
    wrapper.unmount()
  })

  it('returns undefined when no provider exists in the component tree', () => {
    let injected: ComposerFileQuoteHost | undefined = {
      canQuote: () => false,
      quoteSpaceFile: () => {},
    }
    const Standalone = defineComponent({
      setup() {
        injected = injectComposerFileQuote()
        return () => h('div')
      },
    })

    const wrapper = mount(Standalone)
    expect(typeof COMPOSER_FILE_QUOTE_KEY).toBe('symbol')
    expect(injected).toBeUndefined()
    wrapper.unmount()
  })
})
