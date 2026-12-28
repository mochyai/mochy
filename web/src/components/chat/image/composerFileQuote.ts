import { inject, provide, type InjectionKey } from 'vue'
import type { SpacePickedAttachment } from './useComposerAttachments'

export interface ComposerFileQuoteHost {
  canQuote: () => boolean
  quoteSpaceFile: (item: SpacePickedAttachment) => void
  notify?: (message: string, kind?: 'error' | 'success') => void
}

export const COMPOSER_FILE_QUOTE_KEY: InjectionKey<ComposerFileQuoteHost> =
  Symbol('composer-file-quote')

export function provideComposerFileQuote(host: ComposerFileQuoteHost): void {
  provide(COMPOSER_FILE_QUOTE_KEY, host)
}

export function injectComposerFileQuote(): ComposerFileQuoteHost | undefined {
  return inject(COMPOSER_FILE_QUOTE_KEY, undefined)
}
