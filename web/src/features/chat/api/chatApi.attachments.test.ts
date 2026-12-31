import { describe, expect, it, vi, beforeEach } from 'vitest'

vi.mock('@/shared/api/base', () => ({
  chatApiClient: { get: vi.fn(), post: vi.fn(), delete: vi.fn(), patch: vi.fn() },
  getRuntimeApiUrl: (path: string) => `http://test-api${path}`,
  isAuthEnabled: false,
  notifyUnauthorized: vi.fn(),
}))

vi.mock('@/shared/api/request', () => ({
  requestWithPolicy: vi.fn(async (op: (signal: AbortSignal) => Promise<unknown>) =>
    op(new AbortController().signal)
  ),
}))

vi.mock('@/shared/api/sse', () => ({
  createAgUiStreamAdapter: vi.fn(() => ({ handleMessage: vi.fn(), ensureCompleted: vi.fn() })),
  streamSse: vi.fn(async () => {}),
}))

import { chatApiClient } from '@/shared/api/base'
import {
  fetchAttachmentContent,
  fetchSessionInbox,
  queueMessage,
  resolveBranchAttachments,
  streamChatMessage,
} from '@/features/chat/api/chatApi'
import type { TurnInput, TurnInputContentPart } from '@/features/chat/wire'

// New image, quoted image, new image: the order the composer holds them.
const quote: TurnInputContentPart = {
  type: 'image_quote',
  quotedRef: 'attachment:/n_1/0',
  mimeType: 'image/png',
}
const mixed: TurnInputContentPart[] = [
  { type: 'text', text: 'combine' },
  { type: 's3_key', s3Key: 'u/new-1.png', mimeType: 'image/png' },
  quote,
  { type: 's3_key', s3Key: 'u/new-2.jpg', mimeType: 'image/jpeg' },
]

const expectedMessage = {
  parts: [
    { t: 'text', text: 'combine' },
    { t: 'image', key: 'u/new-1.png', mime: 'image/png' },
    { t: 'image', quoted: { node: 'n_1', idx: 0 } },
    { t: 'image', key: 'u/new-2.jpg', mime: 'image/jpeg' },
  ],
}

const posted = () => vi.mocked(chatApiClient.post).mock.lastCall
const accepted = { data: { tree: 't1', branch: 'b1', run: 'r1', queued: false } }

describe('sending a quoted image', () => {
  beforeEach(() => {
    vi.mocked(chatApiClient.post).mockReset()
  })

  it('sends a quote alone as an image part, with no text', async () => {
    vi.mocked(chatApiClient.post).mockResolvedValueOnce(accepted)
    await streamChatMessage({ runId: 'r', messages: [{ role: 'user', content: [quote] }] }, {})
    expect((posted()?.[1] as { message: unknown }).message).toEqual({
      parts: [{ t: 'image', quoted: { node: 'n_1', idx: 0 } }],
    })
  })

  it.each<[string, Partial<TurnInput>, string]>([
    ['a new conversation', {}, '/api/trees'],
    ['a branch', { sessionId: 'b1' }, '/api/branches/b1/messages'],
    ['a fork from a message', { threadId: 't1', branchParentMessageId: 4 }, '/api/trees/t1/fork'],
    ['a fork from the root', { threadId: 't1', branchFromRoot: true }, '/api/trees/t1/fork'],
  ])('sends the quote to %s', async (_, request, url) => {
    vi.mocked(chatApiClient.post).mockResolvedValueOnce(accepted)
    await streamChatMessage(
      { runId: 'r', ...request, messages: [{ role: 'user', content: mixed }] },
      {}
    )
    expect(posted()?.[0]).toBe(url)
    expect((posted()?.[1] as { message: unknown }).message).toEqual(expectedMessage)
  })

  it('queues the quote as it sends it', async () => {
    vi.mocked(chatApiClient.post).mockResolvedValueOnce({
      data: { tree: 't1', branch: 'b1', item: 'i1', queued: true, seq: 1, key: 'k1' },
    })
    await queueMessage('b1', {
      role: 'user',
      content: mixed,
      submission_id: 'k1',
    })
    expect((posted()?.[1] as { message: unknown }).message).toEqual(expectedMessage)
  })

  it('reads the quote of a queued image from the inbox, beside its stored key', async () => {
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: {
        items: [
          {
            item: 'i1',
            seq: 3,
            deliver: 'next_call',
            status: 'queued',
            message: {
              text: 'combine',
              images: [
                { key: 'u/new-1.png', url: 'https://s/1', mime_type: 'image/png' },
                {
                  key: 'u/orig.png',
                  url: 'https://s/o',
                  mime_type: 'image/png',
                  quoted_ref: 'attachment:/n_1/0',
                },
              ],
            },
          },
        ],
      },
    })
    const { items } = await fetchSessionInbox('b1')
    const images = items[0]?.message.user_input_multi_content?.filter((p) => p.image)
    expect(images?.map((p) => p.image?.extra)).toEqual([
      { s3_key: 'u/new-1.png' },
      { s3_key: 'u/orig.png', quoted_ref: 'attachment:/n_1/0' },
    ])
  })
})

describe('attachment content', () => {
  it('uses the authenticated client and an encoded branch and reference', async () => {
    const data = new Blob(['preview'], { type: 'image/png' })
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({ data })
    const read = () =>
      fetchAttachmentContent('b/1', 'attachment:/n/2', new AbortController().signal)
    await expect(read()).resolves.toBe(data)
    expect(chatApiClient.get).toHaveBeenCalledWith(
      '/api/branches/b%2F1/attachments/content?ref=attachment%3A%2Fn%2F2',
      {
        signal: expect.any(AbortSignal),
        responseType: 'blob',
      }
    )
    vi.mocked(chatApiClient.get).mockResolvedValueOnce({
      data: new Blob(['login'], { type: 'text/html' }),
    })
    await expect(read()).rejects.toThrow('Invalid image response')
  })
})

describe('resolveBranchAttachments', () => {
  beforeEach(() => {
    vi.mocked(chatApiClient.post).mockReset()
  })

  const entry = (ref: string) => ({ key: `k/${ref}`, mime: 'image/png', origin_key: ref })
  const answer = (refs: string[]) => ({
    data: { resolved: Object.fromEntries(refs.map((ref) => [ref, entry(ref)])) },
  })

  it('asks once for up to 64 references, each once', async () => {
    const refs = Array.from({ length: 64 }, (_, i) => `attachment:/n/${i}`)
    vi.mocked(chatApiClient.post).mockImplementation(async (_url, body) =>
      answer((body as { refs: string[] }).refs)
    )
    const resolved = await resolveBranchAttachments('b/1', [...refs, refs[0]!])
    expect(chatApiClient.post).toHaveBeenCalledOnce()
    expect(posted()?.[0]).toBe('/api/branches/b%2F1/attachments/resolve')
    expect((posted()?.[1] as { refs: string[] }).refs).toEqual(refs)
    expect(Object.keys(resolved)).toHaveLength(64)
  })

  it('splits more than 64 references into requests of at most 64 and merges the answers', async () => {
    const refs = Array.from({ length: 130 }, (_, i) => `attachment:/n/${i}`)
    vi.mocked(chatApiClient.post).mockImplementation(async (_url, body) =>
      answer((body as { refs: string[] }).refs)
    )
    const resolved = await resolveBranchAttachments('b1', refs)
    const sizes = vi
      .mocked(chatApiClient.post)
      .mock.calls.map((call) => (call[1] as { refs: string[] }).refs.length)
    expect(sizes).toEqual([64, 64, 2])
    expect(resolved['attachment:/n/129']).toEqual(entry('attachment:/n/129'))
    expect(Object.keys(resolved)).toHaveLength(130)
  })

  it('leaves out what the server leaves out', async () => {
    vi.mocked(chatApiClient.post).mockResolvedValueOnce(answer(['attachment:/n/0']))
    await expect(
      resolveBranchAttachments('b1', ['attachment:/n/0', 'attachment:/other/1'])
    ).resolves.toEqual({ 'attachment:/n/0': entry('attachment:/n/0') })
  })

  it('asks nothing for no references', async () => {
    await expect(resolveBranchAttachments('b1', [])).resolves.toEqual({})
    expect(chatApiClient.post).not.toHaveBeenCalled()
  })

  it('fails when a request fails', async () => {
    vi.mocked(chatApiClient.post).mockRejectedValueOnce(new Error('503'))
    await expect(resolveBranchAttachments('b1', ['attachment:/n/0'])).rejects.toThrow('503')
  })
})
