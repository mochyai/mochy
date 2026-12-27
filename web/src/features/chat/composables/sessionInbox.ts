import {
  fetchSessionInbox,
  queueMessage,
  setQueuedDelivery,
  withdrawQueuedMessage,
} from '@/features/chat/api/chatApi'
import { useChatStore } from '@/features/chat/stores/chatStore'
import { extractUserAttachments } from '@/features/chat/mappers/sessionMappers'
import { nodeView } from '@/features/chat/mappers/nodeView'
import { isSameAttachment } from '@/features/chat/utils/imageQuote'
import type { ImageAttachment, Message, QueuedInput } from '@/features/chat/types'
import { t } from '@/shared/i18n'
import { isApiClientError } from '@/shared/api/errors'
import { recordedValue } from '@/shared/experience/recorder'
import { legacyToSelection } from '@/shared/lib/legacyAgentSelection'
import type { NativeAgentSelection } from '@/shared/types'
import type {
  InboxDeliveryRequest,
  InboxEntry,
  NativeMessageRow,
  QueuedMessageResponse,
  TurnInputContentPart,
  SessionMessage,
} from '@/features/chat/wire'
import type { ImageParams } from '@/shared/models/imageCapabilities'

const MAX_PENDING = 32
const userText = (message: SessionMessage) =>
  message.content ||
  (message.user_input_multi_content ?? [])
    .filter((part) => part.type === 'text')
    .map((part) => part.text ?? '')
    .join('')

export function useSessionInbox() {
  const store = useChatStore()
  const valid = (id: string, generation: number) =>
    generation === store.inboxGeneration && !store.deletedConversationIds.has(id)
  const find = (id: string, reply: QueuedMessageResponse) =>
    store.queuedInputs[id]?.find(
      (item) =>
        (!!reply.item && item.itemId === reply.item) ||
        item.inboxId === reply.id ||
        (!!reply.submission_id && item.submissionId === reply.submission_id)
    )

  // Local image previews take the freshly signed URLs a reply carries.
  const refreshSigned = (id: string, reply: QueuedMessageResponse, item?: QueuedInput) => {
    const signedAttachments = extractUserAttachments(reply.message)
    const refreshAttachments = (attachments?: ImageAttachment[]) => {
      for (const image of attachments ?? []) {
        const signed = signedAttachments.find(
          (candidate) => !!candidate.url && isSameAttachment(image, candidate)
        )
        if (signed) image.url = signed.url
      }
    }
    refreshAttachments(item?.attachments)
    refreshAttachments(store.inboxComposerDrafts[id]?.attachments)
    for (const restore of store.composerRestores[id] ?? []) refreshAttachments(restore.attachments)
  }

  const apply = (
    id: string,
    reply: QueuedMessageResponse,
    bubble?: Message,
    restoreUnknown = true
  ) => {
    const item = find(id, reply)
    refreshSigned(id, reply, item)
    const status = reply.status === 'queued' ? 'pending' : (reply.status ?? 'pending')
    if (status === 'pending') {
      if (store.settledInbox.get(id)?.has(reply.id)) {
        if (item) store.removeQueuedInput(id, item.localId)
        return
      }
      if (item) {
        if (reply.item) item.itemId = reply.item
        item.inboxId = reply.id
        item.status = 'queued'
        item.deliver = reply.deliver ?? 'next_call'
        if (reply.model) item.model = reply.model
        if (reply.image_params) item.imageParams = reply.image_params
        if (reply.isolated) item.isolated = true
        item.error = undefined
      } else {
        store.addQueuedInput(id, {
          localId: `inbox-${reply.id}`,
          ...(reply.item ? { itemId: reply.item } : {}),
          inboxId: reply.id,
          submissionId: reply.submission_id,
          text: userText(reply.message),
          attachments: extractUserAttachments(reply.message),
          status: 'queued',
          deliver: reply.deliver ?? 'next_call',
          ...(reply.model ? { model: reply.model } : {}),
          ...(reply.image_params ? { imageParams: reply.image_params } : {}),
          ...(reply.isolated ? { isolated: true } : {}),
        })
      }
      return
    }
    const first = store.settleInbox(id, reply.id, status)
    if (item) {
      if (status === 'delivered') store.handOffQueuedInput(id, item.localId)
      else store.removeQueuedInput(id, item.localId)
      if (bubble && item.attachments?.length) bubble.attachments = item.attachments
    }
    if (status === 'withdrawn' && first && (item || restoreUnknown)) {
      store.restoreToComposer(
        id,
        item?.text ?? userText(reply.message),
        item?.attachments ?? extractUserAttachments(reply.message)
      )
    }
  }

  // A snapshot can report a delivery before the history that shows it has loaded.
  // The placeholder stays until that history hands it off to the real turn.
  const applySnapshot = (id: string, reply: QueuedMessageResponse) => {
    const item = reply.status === 'delivered' ? find(id, reply) : undefined
    if (item && !store.messages[id]?.some((message) => message.inboxId === reply.id)) {
      refreshSigned(id, reply, item)
      store.settleInbox(id, reply.id, 'delivered')
      if (reply.item) item.itemId = reply.item
      item.inboxId = reply.id
      item.status = 'delivered'
      item.error = undefined
      return
    }
    apply(id, reply, undefined, false)
  }

  const reconcile = async (
    id: string,
    submissionId?: string,
    retryStale = true
  ): Promise<boolean> => {
    const generation = store.inboxGeneration
    const version = store.inboxVersions.get(id) ?? 0
    const request = (store.inboxSnapshotRequests.get(id) ?? 0) + 1
    store.inboxSnapshotRequests.set(id, request)
    try {
      const snapshot = await fetchSessionInbox(id, submissionId)
      if (!valid(id, generation)) return false
      if (store.inboxSnapshotRequests.get(id) !== request) return false
      const stale = (store.inboxVersions.get(id) ?? 0) !== version
      for (const reply of snapshot.items) {
        if (reply.status === 'pending' && stale) continue
        applySnapshot(id, reply)
      }
      if (!submissionId && !stale) {
        const present = new Set(snapshot.items.map((item) => item.id))
        const missing = (store.queuedInputs[id] ?? []).filter(
          (item) => item.submissionId && (item.inboxId === undefined || !present.has(item.inboxId))
        )
        const recovered = await Promise.all(
          missing.map((item) => fetchSessionInbox(id, item.submissionId))
        )
        if (!valid(id, generation) || store.inboxSnapshotRequests.get(id) !== request) return false
        const changed = (store.inboxVersions.get(id) ?? 0) !== version
        for (const response of recovered)
          for (const reply of response.items) {
            if (reply.status === 'pending' && changed) continue
            applySnapshot(id, reply)
          }
      }
      if (stale && retryStale) return reconcile(id, submissionId, false)
      delete store.inboxErrors[id]
      return true
    } catch (error) {
      // Offline, the last known queue is still the best answer; reconnecting
      // (online, focus, stream open) reconciles again.
      const unreachable =
        isApiClientError(error) && (error.kind === 'network' || error.kind === 'timeout')
      if (valid(id, generation) && !unreachable)
        store.inboxErrors[id] = t('chat.inbox.cannotConfirmQueue')
      return false
    }
  }

  const submit = async (id: string, threadId: string, item: QueuedInput): Promise<void> => {
    const generation = store.inboxGeneration
    item.status = 'sending'
    item.error = undefined
    store.touchInbox(id)
    const legacyItem = item as QueuedInput & { forwardedProps?: unknown }
    if (!item.agent && legacyItem.forwardedProps !== undefined) {
      const migrated = legacyToSelection(legacyItem.forwardedProps)
      if (migrated) item.agent = migrated
      delete legacyItem.forwardedProps
    }
    try {
      const reply = await queueMessage(threadId, {
        role: 'user',
        content: item.content ?? [],
        submission_id: item.submissionId,
        deliver: item.deliver,
        ...(item.agent ? { agent: item.agent } : {}),
      })
      if (!valid(id, generation)) return
      apply(id, { ...reply, submission_id: reply.submission_id ?? item.submissionId })
      store.touchInbox(id)
      delete store.inboxErrors[id]
    } catch (error) {
      if (!valid(id, generation)) return
      const current = store.findQueuedInput(id, item.localId)
      if (!current) return
      if (
        isApiClientError(error) &&
        error.status !== undefined &&
        error.status >= 400 &&
        error.status < 500 &&
        error.status !== 408
      ) {
        store.removeQueuedInput(id, item.localId)
        store.restoreToComposer(id, item.text, item.attachments)
        store.inboxErrors[id] = t('chat.inbox.queueRejectedRestored')
        return
      }
      current.status = 'uncertain'
      current.error = t('chat.inbox.sendUncertain')
      await reconcile(id, item.submissionId)
    }
  }

  const queue = async (
    id: string,
    threadId: string,
    text: string,
    attachments: ImageAttachment[],
    content: TurnInputContentPart[],
    options?: {
      model?: string
      imageParams?: ImageParams
      agent?: NativeAgentSelection
      deliver?: QueuedInput['deliver']
    }
  ): Promise<void> => {
    if (store.deletedConversationIds.has(id)) return
    if ((store.queuedInputs[id]?.length ?? 0) >= MAX_PENDING) {
      store.restoreToComposer(id, text, attachments)
      store.inboxErrors[id] = t('chat.inbox.tooManyQueued')
      return
    }
    // Recorded: a replayed queue keys its item and request as the recording did.
    const submissionId = recordedValue('inbox_submission_id', () =>
      Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
        byte.toString(16).padStart(2, '0')
      ).join('')
    )
    const item: QueuedInput = {
      localId: `queued-${submissionId}`,
      submissionId,
      text,
      attachments: attachments.length ? attachments : undefined,
      content,
      status: 'sending',
      deliver: options?.deliver ?? 'next_call',
      ...(options?.model ? { model: options.model } : {}),
      ...(options?.imageParams ? { imageParams: options.imageParams } : {}),
      ...(options?.agent ? { agent: options.agent } : {}),
    }
    store.addQueuedInput(id, item)
    const queued = store.findQueuedInput(id, item.localId)
    if (queued) await submit(id, threadId, queued)
  }

  const retry = async (id: string, localId: string) => {
    const item = store.findQueuedInput(id, localId)
    if (!item || item.status !== 'uncertain') return
    if (item.inboxId !== undefined || !item.submissionId) {
      await reconcile(id)
      return
    }
    await submit(id, id, item)
  }

  const withdraw = async (id: string, localId: string): Promise<void> => {
    const item = store.findQueuedInput(id, localId)
    if (!item || item.inboxId === undefined || item.status !== 'queued') return
    const generation = store.inboxGeneration
    const targetId = item.itemId || String(item.inboxId)
    item.status = 'withdrawing'
    store.touchInbox(id)
    try {
      await withdrawQueuedMessage(targetId)
      if (valid(id, generation)) {
        apply(id, {
          id: item.inboxId,
          ...(item.itemId ? { item: item.itemId } : {}),
          submission_id: item.submissionId,
          status: 'withdrawn',
          message: { role: 'user', content: item.text },
        })
        store.touchInbox(id)
      }
    } catch {
      if (!valid(id, generation)) return
      const current = store.findQueuedInput(id, localId)
      if (current) {
        current.status = 'uncertain'
        current.error = t('chat.inbox.withdrawUncertain')
      }
      await reconcile(id)
    }
  }

  const setDelivery = async (
    id: string,
    localId: string,
    deliver: InboxDeliveryRequest
  ): Promise<void> => {
    const item = store.findQueuedInput(id, localId)
    if (!item || item.inboxId === undefined || item.status !== 'queued' || item.changing) return
    const generation = store.inboxGeneration
    const targetId = item.itemId || String(item.inboxId)
    item.changing = deliver
    store.touchInbox(id)
    try {
      const reply = await setQueuedDelivery(targetId, deliver)
      if (valid(id, generation)) {
        apply(id, reply)
        store.touchInbox(id)
      }
    } catch {
      if (!valid(id, generation)) return
      store.inboxErrors[id] = t('chat.inbox.deliveryUncertain')
      await reconcile(id)
    } finally {
      if (valid(id, generation)) {
        const current = store.findQueuedInput(id, localId)
        if (current) current.changing = undefined
      }
    }
  }

  const onDelivered = (id: string, entry: InboxEntry, bubble?: Message) => {
    if (store.deletedConversationIds.has(id)) return
    apply(
      id,
      {
        id: entry.seq,
        ...(entry.item ? { item: entry.item } : {}),
        submission_id: entry.key,
        message: entry.message ?? { role: 'user', content: '' },
        status: 'delivered',
      },
      bubble
    )
  }
  const onWithdrawn = (id: string, entries: InboxEntry[]) => {
    if (store.deletedConversationIds.has(id)) return
    for (const entry of entries)
      apply(id, {
        id: entry.seq,
        ...(entry.item ? { item: entry.item } : {}),
        submission_id: entry.key,
        message: entry.message ?? { role: 'user', content: '' },
        status: 'withdrawn',
      })
  }
  const settleFromHistory = (id: string, history: NativeMessageRow[]) => {
    const shown = new Set<number | undefined>()
    for (const row of history) {
      const inboxId = nodeView(row.node).inbox_seq
      if (inboxId === undefined) continue
      const text = (row.node.parts ?? [])
        .filter((part) => part.t === 'text')
        .map((part) => part.text ?? '')
        .join('')
      shown.add(inboxId)
      onDelivered(id, {
        seq: inboxId,
        kind: 'user_message',
        message: { role: 'user', content: text },
      })
    }
    // Delivered elsewhere (another branch): nothing here to hand off to.
    for (const item of store.queuedInputs[id] ?? [])
      if (item.status === 'delivered' && !shown.has(item.inboxId))
        store.removeQueuedInput(id, item.localId)
  }
  return {
    accept: applySnapshot,
    queue,
    retry,
    reconcile,
    withdraw,
    setDelivery,
    onDelivered,
    onWithdrawn,
    settleFromHistory,
  }
}
