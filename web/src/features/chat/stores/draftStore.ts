import { computed, onScopeDispose, reactive, ref, watch } from 'vue'
import { defineStore } from 'pinia'
import { onAccountReset } from '@/shared/lib/accountReset'
import { randomUUID } from '@/shared/utils/randomUUID'
import type { Conversation, HeldSend } from '../types'
import { lastTextPreview, previewMessage } from '../utils/conversationPreview'
import {
  clearStoredDrafts,
  readStoredDrafts,
  writeStoredDrafts,
  type StoredDraft,
} from '../draftStorage'
import { useChatStore } from './chatStore'

/**
 * A new conversation before its first message is admitted: a place on screen, not
 * an entry. Its key lives only in this client (the route, the composer); the
 * server's 202 names the branch it becomes, and the draft is spent.
 */
export interface Draft extends HeldSend {
  key: string
  /** When it got its text, which places its row; kept while it has text, so typing does not
   * move it. */
  listedAt: number
}

// The list a computed shows stays the one it showed while nothing in it changed, so
// what reads it does not rebuild on every keystroke in a composer.
const unchanged = <T>(previous: T[] | undefined, next: T[], same: (a: T, b: T) => boolean) =>
  previous?.length === next.length && next.every((item, i) => same(previous[i] as T, item))

export const useDraftStore = defineStore('drafts', () => {
  const chat = useChatStore()
  const drafts = reactive<Record<string, Draft>>({})
  // The draft on screen, which a send from the composer comes from.
  const openKey = ref<string | null>(null)
  // A spent draft's key opens the branch its first message named (back, forward).
  const adopted = reactive<Record<string, string>>({})

  const get = (key: string | null | undefined): Draft | undefined => (key ? drafts[key] : undefined)
  // 有字才进列表: text in its composer, or its exchange (its user turn). Images alone do not
  // list a draft: they are not kept across a reload.
  const hasText = (draft: Draft) => !!chat.drafts[draft.key] || draft.messages.length > 0

  // Read back from the store: the reactive draft, not the object put in.
  const create = (key = randomUUID()): Draft => {
    drafts[key] = { key, listedAt: Date.now(), messages: [] }
    return drafts[key] as Draft
  }

  // Restored before anything reads the list, so a draft with text never pops in.
  for (const { key, listedAt } of readStoredDrafts())
    if (chat.drafts[key]) drafts[key] = { key, listedAt, messages: [] }
  // Only the text is kept: an exchange never sent is not.
  const stored = computed<StoredDraft[]>((previous) => {
    const next = Object.values(drafts)
      .filter((draft) => !!chat.drafts[draft.key])
      .map(({ key, listedAt }) => ({ key, listedAt }))
    return previous && unchanged(previous, next, (a, b) => a.key === b.key) ? previous : next
  })
  watch(stored, writeStoredDrafts, { flush: 'post' })
  // A draft takes its row's time when it first gets its text.
  watch(
    () => Object.values(drafts).filter(hasText),
    (now, before) => {
      for (const draft of now) if (!before.includes(draft)) draft.listedAt = Date.now()
    },
    { flush: 'sync' }
  )

  // What a new conversation opens: the empty draft on screen, else any empty one, else
  // a new one. The other drafts without text go (with any image picked in them), so empty
  // ones never pile up.
  const ensureEmptyDraft = (): Draft => {
    const shown = get(openKey.value)
    const kept =
      (shown && !hasText(shown) ? shown : undefined) ??
      Object.values(drafts).find((draft) => !hasText(draft)) ??
      create()
    for (const draft of Object.values(drafts)) {
      if (draft === kept || draft === shown || hasText(draft)) continue
      chat.composerImageDrafts.delete(draft.key)
      delete drafts[draft.key]
    }
    return kept
  }

  // Shows a draft; a key this client does not hold (a reload of an empty draft, another
  // tab) is a new empty draft under that key, so the screen stays as it was.
  const open = (key: string) => {
    if (!drafts[key]) create(key)
    openKey.value = key
    chat.setActiveConversation(null)
  }
  const close = () => {
    openKey.value = null
  }

  // The server named the branch the draft's first message opened: the draft is spent.
  const adopt = (key: string, branch: string) => {
    adopted[key] = branch
    delete drafts[key]
    if (openKey.value === key) openKey.value = null
  }

  // A draft is listed once it has text, by when it got it.
  const rows = computed<Conversation[]>((previous) => {
    const next = Object.values(drafts)
      .filter(hasText)
      .map((draft): Conversation => {
        const text = chat.drafts[draft.key]
        const lastMessage = text
          ? previewMessage({
              id: draft.key,
              conversationId: '',
              role: 'user',
              content: text,
              timestamp: draft.listedAt,
            })
          : lastTextPreview(draft.messages)
        return {
          id: draft.key,
          draft: true,
          title: 'New Chat',
          updatedAt: draft.listedAt,
          unreadCount: 0,
          lastMessage,
        }
      })
    const same = (a: Conversation, b: Conversation) =>
      a.id === b.id && a.lastMessage?.content === b.lastMessage?.content
    return previous && unchanged(previous, next, same) ? previous : next
  })

  const reset = () => {
    for (const key of Object.keys(drafts)) delete drafts[key]
    for (const key of Object.keys(adopted)) delete adopted[key]
    openKey.value = null
    clearStoredDrafts()
  }
  onScopeDispose(onAccountReset(reset), true)

  return {
    drafts,
    openKey,
    adopted,
    get,
    create,
    ensureEmptyDraft,
    open,
    close,
    adopt,
    rows,
    reset,
  }
})
