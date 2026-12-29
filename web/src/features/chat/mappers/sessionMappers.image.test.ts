import { describe, expect, it } from 'vitest'
import { extractUserAttachments, mapSessionMessages } from './sessionMappers'
import { parseTokenUsage } from '../usage'
import type { NativeMessageRow } from '@/features/chat/wire'

const baseRow = (
  no: number,
  node: NativeMessageRow['node'],
  overrides: Partial<NativeMessageRow> = {}
): NativeMessageRow => ({
  no,
  parent_no: no > 1 ? no - 1 : 0,
  branch_id: 'branch-1',
  created_at: '2026-11-24T00:00:00Z',
  starts_branch: false,
  node,
  ...overrides,
})

describe('mapSessionMessages image extensions', () => {
  it('keeps the count of history images a text reply left out as too large to inline', () => {
    const rows: NativeMessageRow[] = [
      baseRow(1, { id: 'node-u1', role: 'user', parts: [{ t: 'text', text: 'describe' }] }),
      baseRow(2, {
        id: 'node-a1',
        role: 'assistant',
        parts: [{ t: 'text', text: 'noted' }],
        display: { image_gen: { oversized_count: 2 } },
      }),
    ]
    const [, reply] = mapSessionMessages(rows, 'branch-1')
    expect(reply?.imageGen).toEqual({ oversized_count: 2 })
  })

  it('takes every image reference from the server and numbers none itself', () => {
    const rows: NativeMessageRow[] = [
      baseRow(1, {
        id: 'node-u1',
        role: 'user',
        parts: [
          { t: 'text', text: 'make a poster' },
          // A file before the image: the image is the node's second binary, /1.
          { t: 'file', name: 'brief.pdf', key: 'u/o1/files/brief.pdf' },
          {
            t: 'image',
            url: 'https://signed.example.test/u.png',
            key: 'images/uploaded/u.png',
            mime: 'image/png',
            ref: 'attachment:/node-u1/1',
          },
          // Inline bytes without a stored key: the server gives no reference.
          { t: 'image', data: 'AAAA', mime: 'image/png' },
        ],
      }),
      baseRow(2, {
        id: 'node-a1',
        role: 'assistant',
        origin: { model: 'gpt-image', mode: 'chat' },
        parts: [
          {
            t: 'image',
            url: 'https://signed.example.test/gen0.png',
            key: 'images/generated/gen0.png',
            mime: 'image/png',
            ref: 'attachment:/node-a1/0',
            origin_key: 'key:images/generated/gen0.png',
          },
          {
            t: 'image',
            url: 'https://signed.example.test/gen1.png',
            key: 'images/generated/gen1.png',
            mime: 'image/webp',
          },
        ],
        display: {
          image_gen: {
            model: 'gpt-image',
            model_name: 'GPT Image',
            params: { aspect_ratio: '16:9', n: 2 },
            revised_prompt: 'clean poster',
          },
        },
        usage: { input: 0, output: 0, total: 0, generated_images: 2 },
      }),
    ]

    const [userMsg, assistantMsg] = mapSessionMessages(rows, 'branch-1')
    expect(userMsg?.attachments).toEqual([
      {
        kind: 'file',
        mimeType: 'application/octet-stream',
        data: '',
        name: 'brief.pdf',
        s3Key: 'u/o1/files/brief.pdf',
      },
      {
        mimeType: 'image/png',
        data: '',
        url: 'https://signed.example.test/u.png',
        s3Key: 'images/uploaded/u.png',
        ref: 'attachment:/node-u1/1',
      },
      { mimeType: 'image/png', data: 'AAAA', url: undefined, s3Key: undefined },
    ])
    expect(assistantMsg?.imageItems).toEqual([
      {
        src: 'https://signed.example.test/gen0.png',
        s3Key: 'images/generated/gen0.png',
        mimeType: 'image/png',
        ref: 'attachment:/node-a1/0',
        originKey: 'key:images/generated/gen0.png',
      },
      {
        src: 'https://signed.example.test/gen1.png',
        s3Key: 'images/generated/gen1.png',
        mimeType: 'image/webp',
      },
    ])
    expect(assistantMsg?.imageGen?.model_name).toBe('GPT Image')
    expect(assistantMsg?.usage?.generatedImages).toBe(2)
  })

  it("puts a Read of an attachment on its call with the original's reference and origin key", () => {
    const rows: NativeMessageRow[] = [
      baseRow(1, {
        id: 'node-a2',
        role: 'assistant',
        origin: { model: 'claude', mode: 'agent' },
        parts: [
          {
            t: 'tool_call',
            call: 'call-gen',
            name: 'generate_image',
            args: JSON.stringify({ prompt: 'sunrise' }),
          },
          {
            t: 'tool_call',
            call: 'call-read',
            name: 'Read',
            args: JSON.stringify({ file_path: 'attachment:/node-t1/0' }),
          },
        ],
      }),
      baseRow(2, {
        id: 'node-t1',
        role: 'tool',
        parts: [
          { t: 'tool_result', call: 'call-gen', name: 'generate_image', text: '{"ok":true}' },
          {
            t: 'image',
            url: 'https://signed.example.test/tool-gen.png',
            key: 'images/generated/tool-gen.png',
            mime: 'image/png',
            ref: 'attachment:/node-t1/0',
            origin_key: 'key:images/generated/tool-gen.png',
          },
        ],
        display: { image_gen: { model: 'gpt-image', model_name: 'GPT Image' } },
      }),
      baseRow(3, {
        id: 'node-t2',
        role: 'tool',
        parts: [
          { t: 'tool_result', call: 'call-read', name: 'Read', text: 'Read image' },
          {
            t: 'image',
            url: 'https://signed.example.test/scaled.jpg',
            key: 'images/scaled/scaled.jpg',
            mime: 'image/jpeg',
            ref: 'attachment:/node-t2/0',
            source_ref: 'attachment:/node-t1/0',
            origin_key: 'key:images/generated/tool-gen.png',
          },
        ],
      }),
    ]

    const [genMsg, readMsg] = mapSessionMessages(rows, 'branch-1')
    expect(genMsg?.tool_calls?.[0]?.imageItems).toEqual([
      {
        src: 'https://signed.example.test/tool-gen.png',
        s3Key: 'images/generated/tool-gen.png',
        mimeType: 'image/png',
        ref: 'attachment:/node-t1/0',
        originKey: 'key:images/generated/tool-gen.png',
      },
    ])
    expect(genMsg?.tool_calls?.[0]?.meta?.imageGen).toEqual({
      model: 'gpt-image',
      model_name: 'GPT Image',
    })
    const copy = readMsg?.tool_calls?.[0]?.imageItems?.[0]
    expect(copy?.ref).toBe('attachment:/node-t2/0')
    expect(copy?.sourceRef).toBe('attachment:/node-t1/0')
    // The same picture as the generated one: one origin key for both.
    expect(copy?.originKey).toBe(genMsg?.tool_calls?.[0]?.imageItems?.[0]?.originKey)
  })

  it('marks only an explicit quote as a reference, keeping order and the quoted attachment', () => {
    const rows: NativeMessageRow[] = [
      baseRow(1, {
        id: 'node-u2',
        role: 'user',
        parts: [
          { t: 'text', text: 'combine these' },
          {
            t: 'image',
            key: 'images/uploaded/new.png',
            mime: 'image/png',
            url: 'https://signed.example.test/new.png',
            ref: 'attachment:/node-u2/0',
          },
          {
            t: 'image',
            key: 'images/generated/old.png',
            mime: 'image/png',
            url: 'https://signed.example.test/old.png',
            ref: 'attachment:/node-u2/1',
            quoted_ref: 'attachment:/node-a1/0',
          },
          // The same stored key uploaded again is not a quote.
          {
            t: 'image',
            key: 'images/generated/old.png',
            mime: 'image/png',
            url: 'https://signed.example.test/old.png',
            ref: 'attachment:/node-u2/2',
          },
        ],
      }),
    ]

    const attachments = mapSessionMessages(rows, 'branch-1')[0]?.attachments
    expect(attachments?.map((a) => a.ref)).toEqual([
      'attachment:/node-u2/0',
      'attachment:/node-u2/1',
      'attachment:/node-u2/2',
    ])
    expect(attachments?.map((a) => a.quotedRef)).toEqual([
      undefined,
      'attachment:/node-a1/0',
      undefined,
    ])
    expect(attachments?.[1]?.s3Key).toBe('images/generated/old.png')
  })

  it("keeps the server's resolved attachments on the reply that shows them", () => {
    const resolved = {
      'attachment:/node-t1/0': {
        key: 'images/generated/tool-gen.png',
        mime: 'image/png',
        url: 'https://signed.example.test/tool-gen.png',
        origin_key: 'key:images/generated/tool-gen.png',
        expires_in: 240,
      },
    }
    const rows: NativeMessageRow[] = [
      baseRow(1, {
        id: 'node-a3',
        role: 'assistant',
        parts: [{ t: 'text', text: 'Here it is:\n\n![](attachment:/node-t1/0)' }],
        view: { uid: 'node-a3', resolved_attachments: resolved },
      }),
      baseRow(2, {
        id: 'node-a4',
        role: 'assistant',
        parts: [{ t: 'text', text: 'no pictures' }],
        view: { uid: 'node-a4' },
      }),
    ]
    const [shown, plain] = mapSessionMessages(rows, 'branch-1')
    expect(shown?.resolvedAttachments).toEqual(resolved)
    expect(plain).not.toHaveProperty('resolvedAttachments')
  })

  it('keeps zero-token per-image usage entries visible in parseTokenUsage', () => {
    expect(parseTokenUsage({ input: 0, output: 0, total: 0, generated_images: 3 })).toEqual({
      prompt: 0,
      completion: 0,
      cached: 0,
      generatedImages: 3,
    })
    expect(parseTokenUsage({ input: 0, output: 0, total: 0 })).toBeUndefined()
  })

  it('keeps an image whose link failed to sign by its identity, so the UI can offer a refresh', () => {
    const rows: NativeMessageRow[] = [
      baseRow(1, {
        id: 'node-sign-fail',
        role: 'assistant',
        parts: [
          {
            t: 'image',
            key: 'images/generated/unsigned.png',
            mime: 'image/png',
            ref: 'attachment:/node-sign-fail/0',
            origin_key: 'key:images/generated/unsigned.png',
          },
        ],
      }),
    ]
    const messages = mapSessionMessages(rows, 'branch-1')
    expect(messages).toHaveLength(1)
    expect(messages[0]?.images).toBeUndefined()
    expect(messages[0]?.imageItems).toEqual([
      {
        src: '',
        s3Key: 'images/generated/unsigned.png',
        mimeType: 'image/png',
        ref: 'attachment:/node-sign-fail/0',
        originKey: 'key:images/generated/unsigned.png',
      },
    ])
  })
})

describe('extractUserAttachments', () => {
  it('reads a quote from an inbox message image and leaves an upload as it is', () => {
    const attachments = extractUserAttachments({
      role: 'user',
      content: '',
      user_input_multi_content: [
        { type: 'text', text: 'again' },
        { type: 'image_url', image: { url: '/api/blob/a', extra: { s3_key: 'u/a.png' } } },
        {
          type: 'image_url',
          image: {
            url: '/api/blob/b',
            extra: { s3_key: 'u/b.png', quoted_ref: 'attachment:/n9/2' },
          },
        },
      ],
    })
    expect(attachments.map((a) => a.quotedRef)).toEqual([undefined, 'attachment:/n9/2'])
    expect(attachments[0]).not.toHaveProperty('quotedRef')
  })

  it('preserves mixed image_url and file_url order along with fileId and size metadata', () => {
    const attachments = extractUserAttachments({
      role: 'user',
      content: '',
      user_input_multi_content: [
        { type: 'text', text: 'mixed' },
        {
          type: 'file_url',
          file: {
            name: 'brief.pdf',
            mime_type: 'application/pdf',
            size: 4096,
            extra: { s3_key: 'u/brief.pdf', file_id: 'f-brief' },
          },
        },
        {
          type: 'image_url',
          image: {
            url: '/api/blob/img',
            mime_type: 'image/png',
            extra: { s3_key: 'u/img.png', file_id: 'f-img', size: 1024 },
          },
        },
        {
          type: 'file_url',
          file: {
            name: 'raw.bin',
            url: '/api/blob/raw',
            extra: { file_id: 'f-raw' },
          },
        },
        {
          type: 'image_url',
          image: {
            mime_type: 'image/webp',
            extra: { file_id: 'f-live-img' },
          },
        },
        // Empty parts without any backing reference are skipped.
        { type: 'file_url', file: { name: 'empty.txt' } },
      ],
    })

    expect(attachments).toEqual([
      {
        kind: 'file',
        mimeType: 'application/pdf',
        data: '',
        name: 'brief.pdf',
        size: 4096,
        s3Key: 'u/brief.pdf',
        fileId: 'f-brief',
      },
      {
        mimeType: 'image/png',
        data: '',
        url: '/api/blob/img',
        s3Key: 'u/img.png',
        fileId: 'f-img',
        size: 1024,
      },
      {
        kind: 'file',
        mimeType: 'application/octet-stream',
        data: '',
        name: 'raw.bin',
        url: '/api/blob/raw',
        fileId: 'f-raw',
      },
      {
        mimeType: 'image/webp',
        data: '',
        url: undefined,
        s3Key: undefined,
        fileId: 'f-live-img',
      },
    ])
  })
})
