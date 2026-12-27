import { inject, provide, type InjectionKey } from 'vue'
import { t } from '@/shared/i18n'
import type { ImageAttachment } from '@/features/chat/types'
import type { MessageImageItem } from '@/shared/models/imageCapabilities'
import { canonicalAttachmentRef } from '../utils/imageQuote'

export interface ImageReferenceResult {
  ok: boolean
  notice?: string
}

export interface InsertReferenceOptions {
  notifyError?: boolean
}

export interface ImageReferenceHost {
  insertReference: (
    item: MessageImageItem,
    options?: InsertReferenceOptions
  ) => ImageReferenceResult
}

export const IMAGE_REFERENCE_KEY: InjectionKey<ImageReferenceHost> = Symbol('image-reference')

export function provideImageReference(host: ImageReferenceHost): void {
  provide(IMAGE_REFERENCE_KEY, host)
}

export function injectImageReference(): ImageReferenceHost | undefined {
  return inject(IMAGE_REFERENCE_KEY, undefined)
}

/**
 * The attachment a quote of this image names, canonical; undefined when it cannot be
 * quoted. The one test of whether an image can be quoted: an image without a stored key
 * has no reference, and a Read of an attachment quotes the original it was scaled from.
 */
export function quotableAttachmentRef(
  item: Pick<MessageImageItem, 'ref' | 'sourceRef'> | undefined
): string | undefined {
  return canonicalAttachmentRef(item?.sourceRef || item?.ref)
}

/** Finds an image of the branch by its attachment reference, for its preview. */
export type AttachmentPreviewLookup = (ref: string) => MessageImageItem | undefined

/**
 * The composer attachment quoting this image, or undefined when it cannot be quoted. It
 * names no stored key: the server resolves what it quotes. A Read copy previews as the
 * original when the branch holds it.
 */
export function toReferenceAttachment(
  item: MessageImageItem,
  previewByRef?: AttachmentPreviewLookup
): ImageAttachment | undefined {
  const quotedRef = quotableAttachmentRef(item)
  if (!quotedRef) return undefined
  const original = item.sourceRef ? previewByRef?.(quotedRef) : undefined
  // A draft can outlive the branch that owns an object URL. Its reference
  // still resolves when the draft reopens, even without a preview link.
  const preview = original?.src || item.src
  return {
    mimeType: original?.mimeType || item.mimeType || 'image/png',
    data: '',
    url: preview.startsWith('blob:') ? '' : preview,
    name: item.alt || t('session.imageRef.defaultAlt'),
    quotedRef,
  }
}

export interface ComposerReferenceTarget {
  addReferenceImage: (attachment: ImageAttachment) => ImageReferenceResult
  focus: () => void
}

/** Quotes an image from the conversation or lightbox into the composer. */
export function useImageReference(options: {
  target: () => ComposerReferenceTarget | null | undefined
  maxImages: () => number
  previewByRef?: AttachmentPreviewLookup
  onNotice?: (message: string, kind?: 'error' | 'success') => void
}): ImageReferenceHost {
  const insertReference = (
    item: MessageImageItem,
    refOptions?: InsertReferenceOptions
  ): ImageReferenceResult => {
    const notifyError = refOptions?.notifyError !== false
    const refuse = (notice: string): ImageReferenceResult => {
      if (notifyError) options.onNotice?.(notice, 'error')
      return { ok: false, notice }
    }
    if (options.maxImages() <= 0) return refuse(t('session.imageRef.modelUnsupported'))
    const attachment = toReferenceAttachment(item, options.previewByRef)
    if (!attachment) return refuse(t('session.imageRef.notSaved'))
    const composer = options.target()
    if (!composer) return refuse(t('session.imageRef.composerUnavailable'))
    const result = composer.addReferenceImage(attachment)
    if (result.ok) {
      composer.focus()
      options.onNotice?.(t('session.imageRef.added'), 'success')
    } else if (result.notice && notifyError) {
      options.onNotice?.(result.notice, 'error')
    }
    return result
  }

  return { insertReference }
}
