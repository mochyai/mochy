import type { AvatarItem, Message } from '@/features/chat/types'
import type { ModelResolver } from '@/shared/lib/modelRef'
import type { Responder } from '@/features/chat/wire'

export type { ModelResolver }

// Who wrote each visible reply, oldest first: the same facts the server sends
// for an entry it lists (BranchActivity.responders, where an agent counts once
// whatever model it ran, else the model; responderAvatars applies the same).
export const messageResponders = (messages: Message[]): Responder[] =>
  messages
    .filter((m) => m.role === 'assistant' && !m.hidden && (m.model || m.mode === 'agent'))
    .map((m) => ({ mode: m.mode, model: m.model, agent_id: m.agent }))

/** The avatars of a conversation: its latest distinct responders, an agent over its model. */
export function responderAvatars(
  responders: Responder[],
  limit = 4,
  resolveModel?: ModelResolver
): AvatarItem[] {
  const seen = new Set<string>()
  const result: AvatarItem[] = []
  for (let i = responders.length - 1; i >= 0 && result.length < limit; i--) {
    const responder = responders[i]
    if (!responder) continue
    const { mode, model: rawModel, agent_id } = responder
    const model = resolveModel ? resolveModel(rawModel) : rawModel
    if (mode === 'agent') {
      const id = agent_id || `mode:agent:${model ?? ''}`
      if (seen.has(`agent:${id}`)) continue
      seen.add(`agent:${id}`)
      result.push({ type: 'agent', id, modelId: model })
    } else if (model && !seen.has(`model:${model}`)) {
      seen.add(`model:${model}`)
      result.push({ type: 'model', id: model })
    }
  }
  return result.reverse()
}

/** A conversation's avatars from its loaded replies. `listed` is what the server lists
 * for the whole branch, oldest first, so history not loaded yet still counts; a reply
 * loaded here is newer than anything listed or the same. */
export const extractConversationAvatars = (
  msgs: Message[],
  resolveModel?: ModelResolver,
  listed: Responder[] = []
): AvatarItem[] => responderAvatars([...listed, ...messageResponders(msgs)], 4, resolveModel)

/** Resolves raw model catalog IDs on already-extracted conversation avatars reactively. */
export const resolveAvatarModels = (
  avatars: AvatarItem[] | undefined,
  resolveModel: ModelResolver
): AvatarItem[] | undefined => {
  if (!avatars?.length) return avatars
  const seen = new Set<string>()
  const result: AvatarItem[] = []
  for (const avatar of avatars) {
    if (avatar.type === 'model') {
      const id = resolveModel(avatar.id) ?? avatar.id
      if (seen.has(`model:${id}`)) continue
      seen.add(`model:${id}`)
      result.push(id === avatar.id ? avatar : { ...avatar, id })
    } else {
      const modelId = resolveModel(avatar.modelId)
      const id =
        avatar.id.startsWith('mode:agent:') && modelId ? `mode:agent:${modelId}` : avatar.id
      if (seen.has(`agent:${id}`)) continue
      seen.add(`agent:${id}`)
      result.push(
        modelId === avatar.modelId && id === avatar.id ? avatar : { ...avatar, id, modelId }
      )
    }
  }
  return result
}
