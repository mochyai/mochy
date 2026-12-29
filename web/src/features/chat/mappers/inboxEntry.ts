import type {
  InboxEntry,
  InboxEntryAttachment,
  SessionMessage,
  SessionMessageInputPart,
} from '@/features/chat/wire'

const DATA_URL_RE = /^data:([^;,]+);base64,(.+)$/

export const isInboxEntry = (value: unknown): value is InboxEntry =>
  typeof value === 'object' &&
  value !== null &&
  !Array.isArray(value) &&
  typeof (value as Record<string, unknown>).seq === 'number' &&
  typeof (value as Record<string, unknown>).kind === 'string'

export const interleaveInboxParts = (
  imageParts: SessionMessageInputPart[],
  fileParts: SessionMessageInputPart[],
  partOrder?: ReadonlyArray<'image' | 'file'>
): SessionMessageInputPart[] => {
  if (partOrder && partOrder.length === imageParts.length + fileParts.length) {
    let imageCount = 0
    let fileCount = 0
    let valid = true
    for (const kind of partOrder) {
      if (kind === 'image') imageCount++
      else if (kind === 'file') fileCount++
      else {
        valid = false
        break
      }
    }
    if (valid && imageCount === imageParts.length && fileCount === fileParts.length) {
      const merged: SessionMessageInputPart[] = []
      let imgIdx = 0
      let fileIdx = 0
      for (const kind of partOrder) {
        const next = kind === 'image' ? imageParts[imgIdx++] : fileParts[fileIdx++]
        if (next) merged.push(next)
      }
      return merged
    }
  }
  return [...imageParts, ...fileParts]
}

const fileToInputPart = (file: string): SessionMessageInputPart | undefined => {
  if (!file) return undefined
  const dataMatch = DATA_URL_RE.exec(file)
  if (dataMatch) {
    return {
      type: 'image_url',
      image: { mime_type: dataMatch[1], base64data: dataMatch[2] },
    }
  }
  if (file.startsWith('http://') || file.startsWith('https://') || file.startsWith('/')) {
    return { type: 'image_url', image: { url: file } }
  }
  const semi = file.indexOf(';')
  if (semi > 0) {
    const mime = file.slice(0, semi)
    const key = file.slice(semi + 1)
    if (key) {
      return { type: 'image_url', image: { mime_type: mime, extra: { s3_key: key } } }
    }
  }
  return undefined
}

// A file that quotes an attachment names it beside its stored key, as history does.
const quotedFilePart = (file: string, quotedRef: string | undefined) => {
  const part = fileToInputPart(file)
  if (!part?.image || !quotedRef) return part
  return {
    ...part,
    image: { ...part.image, extra: { ...part.image.extra, quoted_ref: quotedRef } },
  }
}

export const attachmentToInputPart = (
  attachment: InboxEntryAttachment
): SessionMessageInputPart | undefined => {
  if (!attachment.key && !attachment.file_id) return undefined
  return {
    type: 'file_url',
    file: {
      ...(attachment.name ? { name: attachment.name } : {}),
      ...(attachment.mime_type ? { mime_type: attachment.mime_type } : {}),
      ...(typeof attachment.size === 'number' && Number.isFinite(attachment.size)
        ? { size: attachment.size }
        : {}),
      extra: {
        ...(attachment.key ? { s3_key: attachment.key } : {}),
        ...(attachment.file_id ? { file_id: attachment.file_id } : {}),
      },
    },
  }
}

const attachFilesToMessage = (
  message: SessionMessage | undefined,
  files: string[] | undefined,
  quotedRefs: string[] | undefined,
  attachments: InboxEntryAttachment[] | undefined,
  partOrder: ReadonlyArray<'image' | 'file'> | undefined
): SessionMessage | undefined => {
  if (
    !message ||
    (!files?.length && !attachments?.length) ||
    message.user_input_multi_content?.length
  ) {
    return message
  }
  // quoted_refs is aligned with files, so it is read by position before any file is dropped.
  const imageParts = (files ?? []).flatMap((file, i) => {
    const part = quotedFilePart(file, quotedRefs?.[i])
    return part ? [part] : []
  })
  const fileParts = (attachments ?? []).flatMap((attachment) => {
    const part = attachmentToInputPart(attachment)
    return part ? [part] : []
  })
  const ordered = interleaveInboxParts(imageParts, fileParts, partOrder)
  if (!ordered.length) return message
  const parts: SessionMessageInputPart[] = []
  if (message.content) parts.push({ type: 'text', text: message.content })
  parts.push(...ordered)
  return { ...message, user_input_multi_content: parts }
}

/** Attaches native agui.InboxEntry `files` and `attachments` onto `entry.message` for rendering. */
export const normalizeInboxEntry = (entry: InboxEntry): InboxEntry => {
  const message = attachFilesToMessage(
    entry.message,
    entry.files,
    entry.quoted_refs,
    entry.attachments,
    entry.part_order
  )
  return {
    ...entry,
    ...(message ? { message } : {}),
  }
}
