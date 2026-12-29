import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { ApiClientError } from '@/shared/api/errors'
import type { InboxEntry, SessionMessage } from '@/features/chat/wire'
import { normalizeInboxEntry } from '@/features/chat/mappers/inboxEntry'
import type { Message } from '@/features/chat/types'
import { nativeRow } from '../__tests__/nativeRowFixture'

vi.mock('@/features/chat/api/chatApi', () => ({
  queueMessage: vi.fn(),
  withdrawQueuedMessage: vi.fn(),
  setQueuedDelivery: vi.fn(),
  fetchSessionInbox: vi.fn(),
}))

const api = await import('@/features/chat/api/chatApi')
const queueApi = vi.mocked(api.queueMessage)
const withdrawApi = vi.mocked(api.withdrawQueuedMessage)
const deliveryApi = vi.mocked(api.setQueuedDelivery)
const snapshotApi = vi.mocked(api.fetchSessionInbox)
const { useSessionInbox } = await import('@/features/chat/composables/sessionInbox')
const { useChatStore } = await import('@/features/chat/stores/chatStore')

const CONV = 'tree_1'
const content = [{ type: 'text' as const, text: 'hi' }]
const stored = (text: string): SessionMessage => ({ role: 'user', content: text })
const entry = (seq: number, message?: SessionMessage, key?: string): InboxEntry => ({
  seq,
  ...(key ? { key } : {}),
  kind: 'user_message',
  message,
})
const httpError = (status: number) =>
  new ApiClientError({ kind: 'http', message: `HTTP ${status}`, status })

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => (resolve = done))
  return { promise, resolve }
}

describe('useSessionInbox', () => {
  let store: ReturnType<typeof useChatStore>
  let inbox: ReturnType<typeof useSessionInbox>

  beforeEach(() => {
    sessionStorage.clear()
    setActivePinia(createPinia())
    store = useChatStore()
    inbox = useSessionInbox()
    queueApi.mockReset()
    withdrawApi.mockReset()
    deliveryApi.mockReset()
    snapshotApi.mockReset()
    snapshotApi.mockResolvedValue({ items: [] })
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })

  const queued = () => store.queuedInputs[CONV] ?? []

  it('queues over HTTP when randomUUID is unavailable and keeps a secure retry identity', async () => {
    const browserCrypto = globalThis.crypto
    vi.stubGlobal('crypto', {
      getRandomValues: browserCrypto.getRandomValues.bind(browserCrypto),
    })
    try {
      queueApi.mockRejectedValueOnce(new Error('response lost'))
      await inbox.queue(CONV, CONV, 'hi', [], content)
      const item = queued()[0]!
      expect(item.submissionId).toMatch(/^[0-9a-f]{32}$/)
      queueApi.mockResolvedValueOnce({ id: 7, message: stored('hi'), status: 'pending' })
      await inbox.retry(CONV, item.localId)
      expect(queueApi.mock.calls[1]![1].submission_id).toBe(item.submissionId)
      expect(queued()).toMatchObject([{ inboxId: 7, status: 'queued' }])
    } finally {
      vi.stubGlobal('crypto', browserCrypto)
    }
  })

  it('does not restore delivered input when its POST response is lost', async () => {
    let rejectPost!: (error: Error) => void
    queueApi.mockReturnValueOnce(
      new Promise((_, reject) => {
        rejectPost = reject
      })
    )
    const pending = inbox.queue(CONV, CONV, 'hi', [], content)
    const submissionId = queued()[0]!.submissionId
    inbox.onDelivered(CONV, entry(7, stored('hi'), submissionId))
    rejectPost(new Error('response lost'))
    await pending
    expect(queued()).toEqual([])
    expect(store.takeComposerRestores(CONV)).toEqual([])
  })

  it('keeps the submission id when retrying an uncertain POST', async () => {
    queueApi.mockRejectedValueOnce(new Error('response lost'))
    await inbox.queue(CONV, CONV, 'hi', [], content)
    const item = queued()[0]!
    expect(item.status).toBe('uncertain')
    queueApi.mockResolvedValueOnce({ id: 7, message: stored('hi'), status: 'pending' })
    await inbox.retry(CONV, item.localId)
    expect(queueApi.mock.calls[0]![1].submission_id).toBe(queueApi.mock.calls[1]![1].submission_id)
    expect(queued()).toMatchObject([{ inboxId: 7, status: 'queued' }])
  })

  it('restores a withdrawal whose DELETE response was lost using its snapshot', async () => {
    queueApi.mockResolvedValueOnce({ id: 7, message: stored('hi'), status: 'pending' })
    await inbox.queue(CONV, CONV, 'hi', [], content)
    withdrawApi.mockRejectedValueOnce(new Error('response lost'))
    snapshotApi.mockResolvedValueOnce({
      items: [{ id: 7, message: stored('hi'), status: 'withdrawn' }],
    })
    await inbox.withdraw(CONV, queued()[0]!.localId)
    expect(queued()).toEqual([])
    expect(store.takeComposerRestores(CONV)).toMatchObject([{ text: 'hi' }])
  })

  it('does not restore a message when DELETE gets 409 and snapshot reports delivered', async () => {
    queueApi.mockResolvedValueOnce({
      id: 7,
      item: 'item-7',
      message: stored('hi'),
      status: 'pending',
    })
    await inbox.queue(CONV, CONV, 'hi', [], content)
    withdrawApi.mockRejectedValueOnce(httpError(409))
    snapshotApi.mockResolvedValueOnce({
      items: [{ id: 7, item: 'item-7', message: stored('hi'), status: 'delivered' }],
    })
    await inbox.withdraw(CONV, queued()[0]!.localId)
    expect(withdrawApi).toHaveBeenCalledWith('item-7')
    expect(queued()).toMatchObject([{ inboxId: 7, status: 'delivered' }])
    expect(store.takeComposerRestores(CONV)).toEqual([])
  })

  it('restores an unrelated cross-tab withdrawal while a local POST is pending', async () => {
    const post = deferred<{ id: number; message: SessionMessage }>()
    queueApi.mockReturnValueOnce(post.promise)
    const pending = inbox.queue(CONV, CONV, 'hi', [], content)
    inbox.onWithdrawn(CONV, [entry(8, stored('other tab'), 'other-submission')])
    post.resolve({ id: 7, message: stored('hi') })
    await pending
    expect(queued()).toMatchObject([{ inboxId: 7 }])
    expect(store.takeComposerRestores(CONV)).toMatchObject([{ text: 'other tab' }])
  })

  it('rebuilds pending entries after reload without replaying consumed withdrawals', async () => {
    store.addQueuedInput(CONV, {
      localId: 'withdrawn-local',
      inboxId: 8,
      text: 'withdrawn',
      status: 'queued',
      deliver: 'next_call',
    })
    snapshotApi.mockResolvedValue({
      items: [
        { id: 7, message: stored('hi'), status: 'pending', submission_id: 'pending' },
        { id: 8, message: stored('withdrawn'), status: 'withdrawn', submission_id: 'withdrawn' },
      ],
    })
    await inbox.reconcile(CONV)
    expect(store.takeComposerRestores(CONV)).toMatchObject([{ text: 'withdrawn' }])
    store.flushInboxRecovery()
    setActivePinia(createPinia())
    store = useChatStore()
    inbox = useSessionInbox()
    await inbox.reconcile(CONV)
    expect(queued()).toMatchObject([{ inboxId: 7 }])
    expect(store.takeComposerRestores(CONV)).toEqual([])
    expect(store.inboxComposerDrafts[CONV]?.text).toBe('withdrawn')
  })

  it('rebuilds an isolated pending turn from the snapshot as isolated', async () => {
    snapshotApi.mockResolvedValue({
      items: [
        { id: 7, message: stored('draw'), status: 'pending', deliver: 'run_end', isolated: true },
      ],
    })
    await inbox.reconcile(CONV)
    expect(queued()).toMatchObject([{ inboxId: 7, deliver: 'run_end', isolated: true }])
  })

  it('does not restore old withdrawals when opening a conversation on a new tab', async () => {
    snapshotApi.mockResolvedValueOnce({
      items: [{ id: 8, message: stored('old withdrawn input'), status: 'withdrawn' }],
    })
    await inbox.reconcile(CONV)
    expect(store.takeComposerRestores(CONV)).toEqual([])
  })

  it('refreshes restored image previews from signed snapshot data', async () => {
    store.saveInboxComposerDraft(CONV, '', [
      { mimeType: 'image/png', data: '', s3Key: 'stored-key' },
    ])
    snapshotApi.mockResolvedValueOnce({
      items: [
        {
          id: 8,
          status: 'withdrawn',
          message: {
            role: 'user',
            content: '',
            user_input_multi_content: [
              {
                type: 'image_url',
                image: { url: 'https://signed/preview', extra: { s3_key: 'stored-key' } },
              },
            ],
          },
        },
      ],
    })
    await inbox.reconcile(CONV)
    expect(store.inboxComposerDrafts[CONV]?.attachments?.[0]?.url).toBe('https://signed/preview')
    expect(store.takeComposerRestores(CONV)).toEqual([])
  })

  it('refreshes a quoted image preview by the attachment it quotes, keeping its quote', async () => {
    const quote = {
      mimeType: 'image/png',
      data: '',
      url: 'https://old/quote',
      quotedRef: 'attachment:/n1/0',
    }
    const upload = { mimeType: 'image/png', data: '', s3Key: 'u/new.png', url: 'https://old/new' }
    store.saveInboxComposerDraft(CONV, '', [upload, quote])
    snapshotApi.mockResolvedValueOnce({
      items: [
        {
          id: 9,
          status: 'withdrawn',
          message: {
            role: 'user',
            content: '',
            user_input_multi_content: [
              {
                type: 'image_url',
                image: { url: 'https://signed/new', extra: { s3_key: 'u/new.png' } },
              },
              {
                type: 'image_url',
                image: {
                  url: 'https://signed/quote',
                  extra: { s3_key: 'u/orig.png', quoted_ref: 'attachment:/n1/0' },
                },
              },
            ],
          },
        },
      ],
    })
    await inbox.reconcile(CONV)
    expect(store.inboxComposerDrafts[CONV]?.attachments).toEqual([
      { ...upload, url: 'https://signed/new' },
      { ...quote, url: 'https://signed/quote' },
    ])
  })

  it('does not revive a terminal entry from a stale snapshot', async () => {
    const snapshot = deferred<{
      items: { id: number; message: SessionMessage; status: 'pending' }[]
    }>()
    snapshotApi.mockReturnValueOnce(snapshot.promise)
    const pending = inbox.reconcile(CONV)
    inbox.onDelivered(CONV, entry(7, stored('hi')))
    snapshot.resolve({ items: [{ id: 7, message: stored('hi'), status: 'pending' }] })
    await pending
    expect(queued()).toEqual([])
  })

  it('does not accept late responses after logout', async () => {
    const post = deferred<{ id: number; message: SessionMessage }>()
    queueApi.mockReturnValueOnce(post.promise)
    const pending = inbox.queue(CONV, CONV, 'hi', [], content)
    store.reset()
    post.resolve({ id: 7, message: stored('hi') })
    await pending
    expect(queued()).toEqual([])
  })

  it('bounds terminal deduplication state', () => {
    for (let index = 0; index < 600; index++) inbox.onDelivered(CONV, entry(index))
    expect(store.settledInbox.get(CONV)?.size).toBe(512)
  })

  describe('queue', () => {
    it('shows the turn as sending, then queued with its server id', async () => {
      const post = deferred<{ id: number; message: SessionMessage }>()
      queueApi.mockReturnValueOnce(post.promise)
      const pending = inbox.queue(CONV, CONV, 'hi', [], content)
      expect(queued()).toMatchObject([{ text: 'hi', status: 'sending' }])
      expect(queueApi).toHaveBeenCalledWith(CONV, {
        role: 'user',
        content,
        submission_id: expect.any(String),
        deliver: 'next_call',
      })
      post.resolve({ id: 7, message: stored('hi') })
      await pending
      expect(queued()).toMatchObject([
        { text: 'hi', status: 'queued', inboxId: 7, deliver: 'next_call' },
      ])
    })

    it('marks the turn isolated when the server says it runs alone', async () => {
      queueApi.mockResolvedValueOnce({
        id: 7,
        message: stored('draw'),
        deliver: 'run_end',
        isolated: true,
      })
      await inbox.queue(CONV, CONV, 'draw', [], content)
      queueApi.mockResolvedValueOnce({ id: 8, message: stored('hi') })
      await inbox.queue(CONV, CONV, 'hi', [], content)
      expect(queued().map(({ deliver, isolated }) => ({ deliver, isolated }))).toEqual([
        { deliver: 'run_end', isolated: true },
        { deliver: 'next_call', isolated: undefined },
      ])
    })

    it('hands the text back when the server explicitly rejects the POST', async () => {
      queueApi.mockRejectedValueOnce(httpError(400))
      const image = { mimeType: 'image/png', data: '', s3Key: 'k' }
      await inbox.queue(CONV, CONV, 'hi', [image], content)
      expect(store.queuedInputs[CONV]).toBeUndefined()
      expect(store.takeComposerRestores(CONV)).toEqual([{ text: 'hi', attachments: [image] }])
    })

    it('settles a delivery that arrived before the POST returned', async () => {
      const post = deferred<{ id: number; message: SessionMessage }>()
      queueApi.mockReturnValueOnce(post.promise)
      const pending = inbox.queue(CONV, CONV, 'hi', [], content)
      inbox.onDelivered(CONV, entry(7))
      post.resolve({ id: 7, message: stored('hi') })
      await pending
      expect(store.queuedInputs[CONV]).toBeUndefined()
      expect(store.takeComposerRestores(CONV)).toEqual([])
    })

    it('restores a withdrawal that arrived before the POST returned', async () => {
      const post = deferred<{ id: number; message: SessionMessage }>()
      queueApi.mockReturnValueOnce(post.promise)
      const pending = inbox.queue(CONV, CONV, 'hi', [], content)
      inbox.onWithdrawn(CONV, [entry(7, stored('hi'), queued()[0]!.submissionId)])
      // Not restored twice: once from the local item, never from the server copy.
      expect(store.takeComposerRestores(CONV)).toMatchObject([{ text: 'hi' }])
      post.resolve({ id: 7, message: stored('hi') })
      await pending
      expect(store.queuedInputs[CONV]).toBeUndefined()
      expect(store.takeComposerRestores(CONV)).toEqual([])
    })
  })

  describe('withdraw', () => {
    async function queueOne(id = 7, item = `item-${id}`) {
      queueApi.mockResolvedValueOnce({ id, item, message: stored('hi') })
      await inbox.queue(CONV, CONV, 'hi', [], content)
      return queued()[0]!.localId
    }

    it('removes the turn and restores it to the composer on 204', async () => {
      const localId = await queueOne()
      withdrawApi.mockResolvedValueOnce(undefined)
      await inbox.withdraw(CONV, localId)
      expect(withdrawApi).toHaveBeenCalledWith('item-7')
      expect(store.queuedInputs[CONV]).toBeUndefined()
      expect(store.takeComposerRestores(CONV)).toMatchObject([{ text: 'hi' }])
    })

    it.each([409, 404])('reconciles the terminal state after %i', async (status) => {
      const localId = await queueOne()
      withdrawApi.mockRejectedValueOnce(httpError(status))
      snapshotApi.mockResolvedValueOnce({
        items: [{ id: 7, message: stored('hi'), status: 'delivered' }],
      })
      await inbox.withdraw(CONV, localId)
      // Delivered, its turn still to come from history: held, no longer withdrawable.
      expect(queued()).toMatchObject([{ localId, status: 'delivered' }])
      expect(store.takeComposerRestores(CONV)).toEqual([])
    })

    it('keeps the turn queued when the DELETE fails otherwise', async () => {
      const localId = await queueOne()
      withdrawApi.mockRejectedValueOnce(httpError(500))
      await inbox.withdraw(CONV, localId)
      expect(queued()).toMatchObject([{ localId, status: 'uncertain' }])
      expect(store.takeComposerRestores(CONV)).toEqual([])
    })

    it('ignores turns still sending or already withdrawing', async () => {
      queueApi.mockReturnValueOnce(new Promise(() => {}))
      void inbox.queue(CONV, CONV, 'hi', [], content)
      await inbox.withdraw(CONV, queued()[0]!.localId)
      expect(withdrawApi).not.toHaveBeenCalled()
    })
  })

  describe('setDelivery', () => {
    async function queueOne(id = 7, item = `item-${id}`) {
      queueApi.mockResolvedValueOnce({ id, item, message: stored('hi') })
      await inbox.queue(CONV, CONV, 'hi', [], content)
      return queued()[0]!.localId
    }

    it('defers to the run end and back', async () => {
      const localId = await queueOne()
      deliveryApi.mockResolvedValueOnce({
        id: 7,
        item: 'item-7',
        message: stored('hi'),
        deliver: 'run_end',
      })
      await inbox.setDelivery(CONV, localId, 'run_end')
      expect(deliveryApi).toHaveBeenCalledWith('item-7', 'run_end')
      expect(queued()).toMatchObject([{ deliver: 'run_end', changing: undefined }])
      deliveryApi.mockResolvedValueOnce({
        id: 7,
        item: 'item-7',
        message: stored('hi'),
        deliver: 'next_call',
      })
      await inbox.setDelivery(CONV, localId, 'next_call')
      expect(queued()).toMatchObject([{ deliver: 'next_call' }])
    })

    it('send now keeps the turn queued for the next call and marks it in flight meanwhile', async () => {
      const localId = await queueOne()
      const patch = deferred<{ id: number; message: SessionMessage; deliver: 'next_call' }>()
      deliveryApi.mockReturnValueOnce(patch.promise)
      const pending = inbox.setDelivery(CONV, localId, 'now')
      expect(queued()).toMatchObject([{ changing: 'now' }])
      // A second change while one is in flight is ignored.
      await inbox.setDelivery(CONV, localId, 'run_end')
      expect(deliveryApi).toHaveBeenCalledTimes(1)
      patch.resolve({ id: 7, message: stored('hi'), deliver: 'next_call' })
      await pending
      expect(queued()).toMatchObject([{ deliver: 'next_call', changing: undefined }])
    })

    it.each([409, 404])('settles a turn delivered meanwhile on %i', async (status) => {
      const localId = await queueOne()
      deliveryApi.mockRejectedValueOnce(httpError(status))
      snapshotApi.mockResolvedValueOnce({
        items: [{ id: 7, message: stored('hi'), status: 'delivered' }],
      })
      await inbox.setDelivery(CONV, localId, 'now')
      expect(queued()).toMatchObject([{ localId, status: 'delivered', changing: undefined }])
      expect(store.takeComposerRestores(CONV)).toEqual([])
    })

    it('keeps the old delivery when the PATCH fails otherwise', async () => {
      const localId = await queueOne()
      deliveryApi.mockRejectedValueOnce(httpError(500))
      await inbox.setDelivery(CONV, localId, 'run_end')
      expect(queued()).toMatchObject([{ deliver: 'next_call', changing: undefined }])
    })

    it('ignores turns without a server id', async () => {
      queueApi.mockReturnValueOnce(new Promise(() => {}))
      void inbox.queue(CONV, CONV, 'hi', [], content)
      await inbox.setDelivery(CONV, queued()[0]!.localId, 'now')
      expect(deliveryApi).not.toHaveBeenCalled()
    })
  })

  describe('stream outcomes', () => {
    it('delivery removes the turn and keeps local image previews on the bubble', async () => {
      const image = { mimeType: 'image/png', data: '', s3Key: 'k', url: 'blob:local' }
      queueApi.mockResolvedValueOnce({ id: 7, message: stored('hi') })
      await inbox.queue(CONV, CONV, 'hi', [image], content)
      const bubble = { id: 'm', role: 'user', content: 'hi' } as Message
      inbox.onDelivered(CONV, entry(7), bubble)
      expect(store.queuedInputs[CONV]).toBeUndefined()
      expect(bubble.attachments).toEqual([image])
    })

    it('withdrawal restores the queued turn once across replays', async () => {
      queueApi.mockResolvedValueOnce({ id: 7, message: stored('hi') })
      await inbox.queue(CONV, CONV, 'hi', [], content)
      inbox.onWithdrawn(CONV, [entry(7, stored('hi'))])
      inbox.onWithdrawn(CONV, [entry(7, stored('hi'))])
      expect(store.queuedInputs[CONV]).toBeUndefined()
      expect(store.takeComposerRestores(CONV)).toMatchObject([{ text: 'hi' }])
    })

    it('rebuilds a withdrawal queued elsewhere from the server copy', () => {
      const message: SessionMessage = {
        role: 'user',
        content: '',
        user_input_multi_content: [{ type: 'text', text: 'from another tab' }],
      }
      inbox.onWithdrawn(CONV, [entry(8, message)])
      expect(store.takeComposerRestores(CONV)).toMatchObject([{ text: 'from another tab' }])
    })

    it('restores mixed non-image files and images in exact order from SSE inbox_withdrawn and REST snapshot', async () => {
      // Cross-tab SSE inbox_withdrawn normalized via normalizeInboxEntry
      const sseEntry = normalizeInboxEntry({
        seq: 11,
        kind: 'user_message',
        message: { role: 'user', content: 'withdrawn mix' },
        files: ['image/png;u/img-1.png'],
        attachments: [
          {
            key: 'u/doc-1.pdf',
            file_id: 'f-doc-1',
            name: 'doc-1.pdf',
            mime_type: 'application/pdf',
            size: 2048,
          },
          {
            key: 'u/doc-2.md',
            name: 'doc-2.md',
            mime_type: 'text/markdown',
            size: 256,
          },
        ],
        part_order: ['file', 'image', 'file'],
      })
      inbox.onWithdrawn(CONV, [sseEntry])
      expect(store.takeComposerRestores(CONV)).toEqual([
        {
          text: 'withdrawn mix',
          attachments: [
            {
              kind: 'file',
              mimeType: 'application/pdf',
              data: '',
              name: 'doc-1.pdf',
              size: 2048,
              s3Key: 'u/doc-1.pdf',
              fileId: 'f-doc-1',
            },
            {
              mimeType: 'image/png',
              data: '',
              url: undefined,
              s3Key: 'u/img-1.png',
            },
            {
              kind: 'file',
              mimeType: 'text/markdown',
              data: '',
              name: 'doc-2.md',
              size: 256,
              s3Key: 'u/doc-2.md',
            },
          ],
        },
      ])

      // REST inbox snapshot rebuild preserves exact file + image order on pending items
      snapshotApi.mockResolvedValueOnce({
        items: [
          {
            id: 12,
            item: 'item-12',
            status: 'pending',
            deliver: 'next_call',
            message: {
              role: 'user',
              content: '',
              user_input_multi_content: [
                { type: 'text', text: 'queued mix' },
                {
                  type: 'file_url',
                  file: {
                    name: 'report.pdf',
                    mime_type: 'application/pdf',
                    size: 5120,
                    extra: { s3_key: 'u/report.pdf', file_id: 'f-report' },
                  },
                },
                {
                  type: 'image_url',
                  image: {
                    url: 'https://signed/photo.png',
                    mime_type: 'image/png',
                    extra: { s3_key: 'u/photo.png', file_id: 'f-photo', size: 1024 },
                  },
                },
              ],
            },
          },
        ],
      })
      await inbox.reconcile(CONV)
      expect(queued()).toMatchObject([
        {
          inboxId: 12,
          text: 'queued mix',
          attachments: [
            {
              kind: 'file',
              mimeType: 'application/pdf',
              name: 'report.pdf',
              size: 5120,
              s3Key: 'u/report.pdf',
              fileId: 'f-report',
            },
            {
              mimeType: 'image/png',
              url: 'https://signed/photo.png',
              s3Key: 'u/photo.png',
              fileId: 'f-photo',
              size: 1024,
            },
          ],
        },
      ])
    })

    it('without a view, history reload settles turns only from canonical positive user inbox ids', async () => {
      queueApi.mockResolvedValueOnce({ id: 7, item: 'item-7', message: stored('a') })
      await inbox.queue(CONV, CONV, 'a', [], content)
      queueApi.mockResolvedValueOnce({ id: 8, item: 'item-8', message: stored('b') })
      await inbox.queue(CONV, CONV, 'b', [], content)
      inbox.settleFromHistory(CONV, [
        nativeRow({
          no: 1,
          branch_id: CONV,
          role: 'user',
          text: 'zero',
          client_id: 'inbox_0',
          view: undefined,
        }),
        nativeRow({
          no: 2,
          parent_no: 1,
          branch_id: CONV,
          role: 'user',
          text: 'leading zero',
          client_id: 'inbox_008',
          view: undefined,
        }),
        nativeRow({
          no: 3,
          parent_no: 2,
          branch_id: CONV,
          role: 'tool',
          parts: [{ t: 'tool_result', call: 'c1', text: 'ok' }],
          client_id: 'inbox_8',
          view: undefined,
        }),
        nativeRow({
          no: 4,
          parent_no: 3,
          branch_id: CONV,
          role: 'assistant',
          text: 'reply',
          client_id: 'inbox_8',
          view: undefined,
        }),
        nativeRow({
          no: 5,
          parent_no: 4,
          branch_id: CONV,
          role: 'system',
          text: 'sys',
          client_id: 'inbox_8',
          view: undefined,
        }),
        nativeRow({
          no: 6,
          parent_no: 5,
          branch_id: CONV,
          role: 'user',
          text: 'a',
          client_id: 'inbox_7',
          view: undefined,
        }),
      ])
      expect(queued()).toMatchObject([{ text: 'b', inboxId: 8 }])
      expect(store.settledInbox.get(CONV)?.has(0)).toBeFalsy()
      expect(store.settledInbox.get(CONV)?.has(8)).toBeFalsy()
    })

    it('history reload settles turns the stream never reported', async () => {
      queueApi.mockResolvedValueOnce({ id: 7, message: stored('a') })
      await inbox.queue(CONV, CONV, 'a', [], content)
      queueApi.mockResolvedValueOnce({ id: 8, message: stored('b') })
      await inbox.queue(CONV, CONV, 'b', [], content)
      inbox.settleFromHistory(CONV, [
        nativeRow({ no: 1, branch_id: CONV, role: 'user', text: 'x' }),
        nativeRow({
          no: 2,
          parent_no: 1,
          branch_id: CONV,
          role: 'user',
          text: 'a',
          client_id: 'inbox_7',
        }),
      ])
      expect(queued()).toMatchObject([{ text: 'b', inboxId: 8 }])
    })

    it('history reload settles turns by the delivery the server view reports', async () => {
      queueApi.mockResolvedValueOnce({ id: 7, message: stored('a') })
      await inbox.queue(CONV, CONV, 'a', [], content)
      queueApi.mockResolvedValueOnce({ id: 8, message: stored('b') })
      await inbox.queue(CONV, CONV, 'b', [], content)
      inbox.settleFromHistory(CONV, [
        nativeRow({
          no: 1,
          branch_id: CONV,
          role: 'user',
          text: 'a',
          client_id: 'k-a',
          view: { uid: 'k-a', inbox_seq: 7 },
        }),
        nativeRow({
          no: 2,
          parent_no: 1,
          branch_id: CONV,
          role: 'user',
          text: 'b',
          client_id: 'inbox_8',
          view: { uid: 'inbox_8' },
        }),
      ])
      expect(queued()).toMatchObject([{ text: 'b', inboxId: 8 }])
    })
  })

  describe('outage', () => {
    const offline = new ApiClientError({ kind: 'network', message: 'Network Error' })
    const pending = (id: number, text: string) => ({
      id,
      message: stored(text),
      status: 'pending' as const,
    })
    const rebuild = async (...items: ReturnType<typeof pending>[]) => {
      snapshotApi.mockResolvedValueOnce({ items })
      await inbox.reconcile(CONV)
    }

    it.each([offline, new ApiClientError({ kind: 'timeout', message: 'Request timeout' })])(
      'keeps the queue as it was, with no notice, when the inbox is unreachable ($kind)',
      async (error) => {
        await rebuild(pending(7, 'a'), pending(8, 'b'))
        snapshotApi.mockRejectedValueOnce(error)
        expect(await inbox.reconcile(CONV)).toBe(false)
        expect(queued()).toMatchObject([
          { inboxId: 7, status: 'queued' },
          { inboxId: 8, status: 'queued' },
        ])
        expect(store.inboxErrors[CONV]).toBeUndefined()
      }
    )

    it('shows nothing for an empty queue while unreachable', async () => {
      snapshotApi.mockRejectedValueOnce(offline)
      await inbox.reconcile(CONV)
      expect(store.queuedInputs[CONV]).toBeUndefined()
      expect(store.inboxErrors[CONV]).toBeUndefined()
    })

    it('still reports a server that answers with an error', async () => {
      snapshotApi.mockRejectedValueOnce(httpError(502))
      await inbox.reconcile(CONV)
      expect(store.inboxErrors[CONV]).toBe('暂时无法确认排队状态，请重试')
    })

    it('keeps the last notice through an outage and clears it once reachable', async () => {
      snapshotApi.mockRejectedValueOnce(httpError(502))
      await inbox.reconcile(CONV)
      snapshotApi.mockRejectedValueOnce(offline)
      await inbox.reconcile(CONV)
      expect(store.inboxErrors[CONV]).toBe('暂时无法确认排队状态，请重试')
      await rebuild()
      expect(store.inboxErrors[CONV]).toBeUndefined()
    })

    it('holds a turn delivered while away until history hands it to the conversation', async () => {
      await rebuild(pending(7, 'a'), pending(8, 'b'))
      snapshotApi.mockResolvedValueOnce({
        items: [{ ...pending(7, 'a'), status: 'delivered' }, pending(8, 'b')],
      })
      await inbox.reconcile(CONV)
      expect(queued()).toMatchObject([
        { inboxId: 7, status: 'delivered' },
        { inboxId: 8, status: 'queued' },
      ])
      expect(store.takeComposerRestores(CONV)).toEqual([])

      inbox.settleFromHistory(CONV, [
        nativeRow({ no: 1, branch_id: CONV, role: 'user', text: 'a', client_id: 'inbox_7' }),
      ])
      expect(queued()).toMatchObject([{ inboxId: 8, status: 'queued' }])
      expect(store.takeComposerRestores(CONV)).toEqual([])
    })

    it('removes a delivered turn at once when the conversation already shows it', async () => {
      await rebuild(pending(7, 'a'))
      store.messages[CONV] = [
        { id: 'm7', conversationId: CONV, role: 'user', content: 'a', inboxId: 7 } as Message,
      ]
      snapshotApi.mockResolvedValueOnce({ items: [{ ...pending(7, 'a'), status: 'delivered' }] })
      await inbox.reconcile(CONV)
      expect(store.queuedInputs[CONV]).toBeUndefined()
    })

    it('refreshes a held turn image to the signed URL the snapshot carries', async () => {
      const image = { mimeType: 'image/png', data: '', s3Key: 'k', url: 'https://old' }
      queueApi.mockResolvedValueOnce({ id: 7, message: stored('a') })
      await inbox.queue(CONV, CONV, 'a', [image], content)
      snapshotApi.mockResolvedValueOnce({
        items: [
          {
            id: 7,
            status: 'delivered',
            message: {
              role: 'user',
              content: '',
              user_input_multi_content: [
                { type: 'image_url', image: { url: 'https://signed', extra: { s3_key: 'k' } } },
              ],
            } as SessionMessage,
          },
        ],
      })
      await inbox.reconcile(CONV)
      expect(queued()).toMatchObject([
        { status: 'delivered', attachments: [{ url: 'https://signed' }] },
      ])
    })

    it('drops a held turn whose delivery the loaded history does not show', async () => {
      await rebuild(pending(7, 'a'))
      snapshotApi.mockResolvedValueOnce({ items: [{ ...pending(7, 'a'), status: 'delivered' }] })
      await inbox.reconcile(CONV)
      inbox.settleFromHistory(CONV, [
        nativeRow({ no: 1, branch_id: CONV, role: 'user', text: 'other branch' }),
      ])
      expect(store.queuedInputs[CONV]).toBeUndefined()
      expect(store.takeComposerRestores(CONV)).toEqual([])
    })

    it('a pending reply after the delivery does not bring the held turn back', async () => {
      await rebuild(pending(7, 'a'))
      snapshotApi.mockResolvedValueOnce({ items: [{ ...pending(7, 'a'), status: 'delivered' }] })
      await inbox.reconcile(CONV)
      await rebuild(pending(7, 'a'))
      expect(store.queuedInputs[CONV]).toBeUndefined()
    })

    it('hands a turn withdrawn while away back to the composer', async () => {
      await rebuild(pending(7, 'a'))
      snapshotApi.mockResolvedValueOnce({ items: [{ ...pending(7, 'a'), status: 'withdrawn' }] })
      await inbox.reconcile(CONV)
      expect(store.queuedInputs[CONV]).toBeUndefined()
      expect(store.takeComposerRestores(CONV)).toMatchObject([{ text: 'a' }])
    })

    it('migrates legacy v1 forwardedProps on uncertain queued items when retrying after upgrade', async () => {
      store.addQueuedInput(CONV, {
        localId: 'legacy-1',
        submissionId: 'sub-legacy-1',
        text: 'hello',
        content,
        status: 'uncertain',
        deliver: 'next_call',
        forwardedProps: {
          mode: 'agent',
          agent: 'preset-1',
          model: 'model-b',
          thinking: 'low',
          image_model: 'img-1',
          agent_config: { system_prompt: 'ignored', tools: ['web'], skills: ['review'] },
        },
      } as unknown as Parameters<typeof store.addQueuedInput>[1])

      queueApi.mockResolvedValueOnce({ id: 9, message: stored('hello'), status: 'pending' })
      await inbox.retry(CONV, 'legacy-1')

      expect(queueApi).toHaveBeenCalledWith(
        CONV,
        expect.objectContaining({
          submission_id: 'sub-legacy-1',
          agent: {
            kind: 'preset',
            presetId: 'preset-1',
            chat: false,
            overrides: {
              model: 'model-b',
              thinking: 'low',
              tools: ['web'],
              skills: ['review'],
              image_model: 'img-1',
            },
          },
        })
      )
    })
  })
})
