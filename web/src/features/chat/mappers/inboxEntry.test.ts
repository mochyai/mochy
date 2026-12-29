import { describe, expect, it } from 'vitest'
import { normalizeInboxEntry } from './inboxEntry'
import { extractUserAttachments } from './sessionMappers'
import type { InboxEntry } from '@/features/chat/wire'

const entry = (files: string[], quotedRefs?: string[]): InboxEntry => ({
  seq: 1,
  kind: 'user_message',
  message: { role: 'user', content: 'mix' },
  files,
  ...(quotedRefs ? { quoted_refs: quotedRefs } : {}),
})

describe('normalizeInboxEntry', () => {
  it('keeps the order of a mixed send and marks only the quoted file', () => {
    const normalized = normalizeInboxEntry(
      entry(
        ['image/png;u/new-1.png', 'image/png;u/orig.png', 'image/jpeg;u/new-2.jpg'],
        ['', 'attachment:/n1/0', '']
      )
    )
    const attachments = extractUserAttachments(normalized.message!)
    expect(attachments.map((a) => a.s3Key)).toEqual(['u/new-1.png', 'u/orig.png', 'u/new-2.jpg'])
    expect(attachments.map((a) => a.quotedRef)).toEqual([undefined, 'attachment:/n1/0', undefined])
  })

  it('aligns quotes by position even when a file before them cannot be read', () => {
    const normalized = normalizeInboxEntry(
      entry(['', 'image/png;u/orig.png'], ['', 'attachment:/n2/1'])
    )
    const attachments = extractUserAttachments(normalized.message!)
    expect(attachments).toHaveLength(1)
    expect(attachments[0]?.quotedRef).toBe('attachment:/n2/1')
  })

  it('reads an entry without quoted_refs, as an older server sends it, as uploads', () => {
    const normalized = normalizeInboxEntry(entry(['image/png;u/a.png']))
    const attachments = extractUserAttachments(normalized.message!)
    expect(attachments).toEqual([
      { mimeType: 'image/png', data: '', url: undefined, s3Key: 'u/a.png' },
    ])
  })

  it('attaches non-image file attachments even when there are no images or text', () => {
    const normalized = normalizeInboxEntry({
      seq: 2,
      kind: 'user_message',
      message: { role: 'user', content: '' },
      attachments: [
        {
          key: 'u/doc.pdf',
          file_id: 'f-doc',
          name: 'doc.pdf',
          mime_type: 'application/pdf',
          size: 4096,
        },
        {
          file_id: 'f-live',
          name: 'notes.md',
          mime_type: 'text/markdown',
          size: 128,
        },
        // Malformed entry without key or file_id is ignored.
        { name: 'orphan.txt', mime_type: 'text/plain', size: 10 },
      ],
    })
    expect(extractUserAttachments(normalized.message!)).toEqual([
      {
        kind: 'file',
        mimeType: 'application/pdf',
        data: '',
        name: 'doc.pdf',
        size: 4096,
        s3Key: 'u/doc.pdf',
        fileId: 'f-doc',
      },
      {
        kind: 'file',
        mimeType: 'text/markdown',
        data: '',
        name: 'notes.md',
        size: 128,
        fileId: 'f-live',
      },
    ])
  })

  it('interleaves images and non-image attachments according to part_order', () => {
    const normalized = normalizeInboxEntry({
      seq: 3,
      kind: 'user_message',
      message: { role: 'user', content: 'review all' },
      files: ['image/png;u/img-1.png', 'image/jpeg;u/img-2.jpg'],
      quoted_refs: ['', 'attachment:/n1/0'],
      attachments: [
        {
          key: 'u/file-1.pdf',
          file_id: 'f-1',
          name: 'file-1.pdf',
          mime_type: 'application/pdf',
          size: 1024,
        },
        {
          key: 'u/file-2.md',
          name: 'file-2.md',
          mime_type: 'text/markdown',
          size: 512,
        },
      ],
      part_order: ['file', 'image', 'file', 'image'],
    })
    const attachments = extractUserAttachments(normalized.message!)
    expect(attachments).toEqual([
      {
        kind: 'file',
        mimeType: 'application/pdf',
        data: '',
        name: 'file-1.pdf',
        size: 1024,
        s3Key: 'u/file-1.pdf',
        fileId: 'f-1',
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
        name: 'file-2.md',
        size: 512,
        s3Key: 'u/file-2.md',
      },
      {
        mimeType: 'image/jpeg',
        data: '',
        url: undefined,
        s3Key: 'u/img-2.jpg',
        quotedRef: 'attachment:/n1/0',
      },
    ])
  })

  it('falls back to images-then-files when part_order counts or length do not match', () => {
    const countMismatch = normalizeInboxEntry({
      seq: 4,
      kind: 'user_message',
      message: { role: 'user', content: 'fallback' },
      files: ['image/png;u/img-1.png'],
      attachments: [{ key: 'u/file-1.txt', name: 'file-1.txt', mime_type: 'text/plain', size: 12 }],
      part_order: ['file', 'file'],
    })
    expect(extractUserAttachments(countMismatch.message!).map((a) => a.s3Key)).toEqual([
      'u/img-1.png',
      'u/file-1.txt',
    ])

    const lengthMismatch = normalizeInboxEntry({
      seq: 5,
      kind: 'user_message',
      message: { role: 'user', content: 'short' },
      files: ['image/png;u/img-1.png'],
      attachments: [{ key: 'u/file-1.txt', name: 'file-1.txt', mime_type: 'text/plain', size: 12 }],
      part_order: ['file'],
    })
    expect(extractUserAttachments(lengthMismatch.message!).map((a) => a.s3Key)).toEqual([
      'u/img-1.png',
      'u/file-1.txt',
    ])

    // Entry with only unusable attachments leaves message untouched.
    const empty = normalizeInboxEntry({
      seq: 6,
      kind: 'user_message',
      message: { role: 'user', content: 'plain' },
      attachments: [{ name: 'missing-ref.txt' }],
    })
    expect(empty.message?.user_input_multi_content).toBeUndefined()
  })
})
