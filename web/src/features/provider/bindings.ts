// Who a channel's binding is (its model and the ID it is called with), which binding holds
// an ID, and the format a model's binding starts on.
import type { ProviderModelBinding, ProviderPriorityEntry } from '@/features/provider/types'
import { t } from '@/shared/i18n'
import { getModelVendorKey, type ModelVendor } from '@/shared/utils/modelIcons'

/** A binding as far as who it is: its model ('' none) and the ID it is called with. */
export type BindingRef = Pick<ProviderModelBinding, 'modelId' | 'overrideApiId'>

export const bindingKey = (b: BindingRef) => b.overrideApiId || b.modelId
export const isUnlinked = (b: BindingRef) => b.modelId === '' && !!b.overrideApiId
/** The binding of an ID: the override is kept only where the ID is not the model's own. */
export const bindingRef = (apiId: string, modelId: string): BindingRef => ({
  modelId,
  overrideApiId: apiId === modelId ? undefined : apiId,
})

/**
 * The binding holding the ID on the channel, if any. Renaming `self`, any other binding of
 * the ID holds it; otherwise only a linked one does (an unlinked one is there to be linked).
 */
export const heldBy = <B extends BindingRef>(
  channel: { bindings: readonly B[] },
  apiId: string,
  self?: BindingRef
): B | undefined =>
  channel.bindings.find((b) => b !== self && bindingKey(b) === apiId && (!!self || !!b.modelId))

/** Why the ID cannot be one of the channel's; '' when it can. `self`: as for heldBy. */
export const channelIdProblem = (
  channel: { name: string; bindings: readonly BindingRef[] },
  apiId: string,
  self?: BindingRef
) => {
  if (!apiId) return t('settings.provider.bindingIdRequired')
  if (/\s/.test(apiId)) return t('settings.provider.bindingIdNoSpace')
  return heldBy(channel, apiId, self)
    ? t('settings.provider.bindingIdDuplicate', { channel: channel.name, apiId })
    : ''
}

const VENDOR_FORMATS: Partial<Record<ModelVendor, string>> = {
  claude: 'anthropic',
  gemini: 'google',
  gpt: 'openairesponses',
}
/** The protocol a model's vendor is native to: a new model on a channel uses it when it can. */
export const nativeFormat = (modelId: string) => {
  const vendor = getModelVendorKey(modelId)
  return (vendor && VENDOR_FORMATS[vendor]) || 'openai'
}
/** The format a model added to the channel uses: its native one if offered, else the first. */
export const formatFor = (formats: string[], modelId: string): string => {
  const native = nativeFormat(modelId)
  return formats.includes(native) ? native : (formats[0] ?? native)
}

// Mirror the committed order, dropping a stale reference to the destination.
export const renamedInPriority = (
  priority: ProviderPriorityEntry[] | undefined,
  providerId: string,
  from: string,
  to: string
): ProviderPriorityEntry[] | undefined => {
  if (
    !priority?.some(
      (p) => p.providerId === providerId && (p.apiModelId === from || p.apiModelId === to)
    )
  )
    return
  return priority
    .filter((p) => p.providerId !== providerId || p.apiModelId !== to)
    .map((p) =>
      p.providerId === providerId && p.apiModelId === from ? { providerId, apiModelId: to } : p
    )
}
