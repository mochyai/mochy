import { inject, provide, shallowReactive, type InjectionKey } from 'vue'

export interface MenuTargetHandler {
  kind: 'file' | 'image'
  canPreview?: () => boolean
  preview?: () => void
  canQuote?: () => boolean
  quote?: () => void
  canDownload?: () => boolean
  download?: () => void
  canSaveSpace?: () => boolean
  saveSpace?: () => void
}

export type DeliverableMenuResolver = (ref: string, label: string) => MenuTargetHandler | undefined

export interface MenuTargetRegistry {
  register: (id: string, handler: MenuTargetHandler) => void
  unregister: (id: string) => void
  registerDeliverableResolver: (messageId: string, resolver: DeliverableMenuResolver) => void
  unregisterDeliverableResolver: (messageId: string) => void
  get: (id: string | undefined) => MenuTargetHandler | undefined
}

const INLINE_DELIVERABLE_PREFIX = 'deliverable:'

export function formatInlineDeliverableTargetId(
  messageId: string,
  ref: string,
  label = ''
): string {
  return `${INLINE_DELIVERABLE_PREFIX}${encodeURIComponent(messageId)}:${encodeURIComponent(ref)}:${encodeURIComponent(label)}`
}

function parseInlineDeliverableTargetId(
  id: string
): { messageId: string; ref: string; label: string } | undefined {
  if (!id.startsWith(INLINE_DELIVERABLE_PREFIX)) return undefined
  const parts = id.slice(INLINE_DELIVERABLE_PREFIX.length).split(':')
  const [rawMsgId, rawRef, rawLabel] = parts
  if (
    parts.length !== 3 ||
    rawMsgId === undefined ||
    rawRef === undefined ||
    rawLabel === undefined
  )
    return undefined
  try {
    return {
      messageId: decodeURIComponent(rawMsgId),
      ref: decodeURIComponent(rawRef),
      label: decodeURIComponent(rawLabel),
    }
  } catch {
    return undefined
  }
}

const MENU_TARGET_REGISTRY_KEY: InjectionKey<MenuTargetRegistry> = Symbol('menu-target-registry')

export function provideMenuTargetRegistry(): MenuTargetRegistry {
  const map = shallowReactive(new Map<string, MenuTargetHandler>())
  const deliverableResolvers = shallowReactive(new Map<string, DeliverableMenuResolver>())
  const registry: MenuTargetRegistry = {
    register: (id, handler) => {
      map.set(id, handler)
    },
    unregister: (id) => {
      map.delete(id)
    },
    registerDeliverableResolver: (messageId, resolver) => {
      deliverableResolvers.set(messageId, resolver)
    },
    unregisterDeliverableResolver: (messageId) => {
      deliverableResolvers.delete(messageId)
    },
    get: (id) => {
      if (!id) return undefined
      const direct = map.get(id)
      if (direct) return direct
      const parsed = parseInlineDeliverableTargetId(id)
      if (!parsed) return undefined
      return deliverableResolvers.get(parsed.messageId)?.(parsed.ref, parsed.label)
    },
  }
  provide(MENU_TARGET_REGISTRY_KEY, registry)
  return registry
}

export function injectMenuTargetRegistry(): MenuTargetRegistry | undefined {
  return inject(MENU_TARGET_REGISTRY_KEY, undefined)
}
