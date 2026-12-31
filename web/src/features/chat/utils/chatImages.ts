import { t } from '@/shared/i18n'

// The image types a chat message may carry: the server's rule
// (internal/files/domain imageExt), and the one list the composer admits by.
// internal/files/domain/testdata/chat-image-types.json holds it for both
// sides' tests.
export const CHAT_IMAGE_TYPES = ['image/png', 'image/jpeg', 'image/webp', 'image/gif'] as const

export type ChatImageType = (typeof CHAT_IMAGE_TYPES)[number]

export const chatImageRefusal = (): string => t('chat.error.imageRefusal')

const BY_EXTENSION = new Map<string, ChatImageType>([
  ['png', 'image/png'],
  ['jpg', 'image/jpeg'],
  ['jpeg', 'image/jpeg'],
  ['webp', 'image/webp'],
  ['gif', 'image/gif'],
])

// Common image extensions a message may not carry, recognised when a pasted file has no MIME type
// so the composer gives the image format notice while leaving untyped non-images to the textarea.
const OTHER_IMAGE_EXTENSIONS = new Set([
  'heic',
  'heif',
  'bmp',
  'avif',
  'tif',
  'tiff',
  'svg',
  'ico',
  'jfif',
  'jxl',
])

const fileExtension = (name: string): string => {
  const dot = name.lastIndexOf('.')
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : ''
}

/** The chat image type of a media type as the server reads it (parameters cut, trimmed, lower-cased). */
export const chatImageMime = (mime: string | undefined): ChatImageType | undefined => {
  const bare = (mime ?? '').split(';')[0]?.trim().toLowerCase() ?? ''
  return (CHAT_IMAGE_TYPES as readonly string[]).includes(bare)
    ? (bare as ChatImageType)
    : undefined
}

/**
 * The chat image type of a file, or undefined when a message may not carry it. A file
 * with a type is judged by that type alone; one with none, by its name's extension.
 */
export const chatImageType = (file: { type: string; name: string }): ChatImageType | undefined => {
  if (file.type.trim()) return chatImageMime(file.type)
  return BY_EXTENSION.get(fileExtension(file.name))
}

/** The file as a chat image, typed by its chat image type; undefined when a message may not carry it. */
export const chatImageFile = (file: File): File | undefined => {
  const type = chatImageType(file)
  if (!type) return undefined
  return file.type === type
    ? file
    : new File([file], file.name, { type, lastModified: file.lastModified })
}

/** Whether a pasted file is meant as an image: typed image/*, or untyped with an image extension. */
export const pastedAsImage = (file: File) => {
  const type = file.type.trim().toLowerCase()
  if (type) return type.startsWith('image/')
  const ext = fileExtension(file.name)
  return BY_EXTENSION.has(ext) || OTHER_IMAGE_EXTENSIONS.has(ext)
}

/**
 * Images (an edit's or a restore's) split into those a message may carry and the notice
 * for the last it may not, as choosing one would show; the notice is empty when none.
 */
export const admitChatImages = <T extends { mimeType: string; name?: string }>(
  images: T[]
): [T[], string] => {
  let refusal = ''
  const kept = images.filter((image) => {
    if (chatImageMime(image.mimeType)) return true
    refusal = t('chat.error.imageFileRefusal', {
      name: image.name || t('chat.error.imageFileFallback'),
      reason: chatImageRefusal(),
    })
    return false
  })
  return [kept, refusal]
}

const FILE_MIME_BY_EXT = new Map<string, string>([
  ['pdf', 'application/pdf'],
  ['txt', 'text/plain'],
  ['text', 'text/plain'],
  ['md', 'text/markdown'],
  ['markdown', 'text/markdown'],
  ['csv', 'text/csv'],
  ['tsv', 'text/tab-separated-values'],
  ['json', 'application/json'],
  ['jsonl', 'application/x-ndjson'],
  ['yaml', 'application/yaml'],
  ['yml', 'application/yaml'],
  ['toml', 'application/toml'],
  ['ini', 'text/plain'],
  ['cfg', 'text/plain'],
  ['conf', 'text/plain'],
  ['properties', 'text/plain'],
  ['xml', 'application/xml'],
  ['html', 'text/html'],
  ['htm', 'text/html'],
  ['css', 'text/css'],
  ['scss', 'text/x-scss'],
  ['less', 'text/x-less'],
  ['js', 'text/javascript'],
  ['mjs', 'text/javascript'],
  ['cjs', 'text/javascript'],
  ['ts', 'text/typescript'],
  ['tsx', 'text/tsx'],
  ['jsx', 'text/jsx'],
  ['vue', 'text/plain'],
  ['c', 'text/x-c'],
  ['h', 'text/x-c'],
  ['cc', 'text/x-c++'],
  ['cpp', 'text/x-c++'],
  ['cxx', 'text/x-c++'],
  ['hpp', 'text/x-c++'],
  ['hh', 'text/x-c++'],
  ['py', 'text/x-python'],
  ['go', 'text/x-go'],
  ['rs', 'text/x-rust'],
  ['java', 'text/x-java'],
  ['kt', 'text/x-kotlin'],
  ['swift', 'text/x-swift'],
  ['rb', 'text/x-ruby'],
  ['php', 'text/x-php'],
  ['sh', 'text/x-shellscript'],
  ['bash', 'text/x-shellscript'],
  ['zsh', 'text/x-shellscript'],
  ['fish', 'text/x-shellscript'],
  ['sql', 'application/sql'],
  ['log', 'text/plain'],
  ['zip', 'application/zip'],
  ['tar', 'application/x-tar'],
  ['gz', 'application/gzip'],
  ['xlsx', 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'],
  ['xls', 'application/vnd.ms-excel'],
  ['docx', 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'],
  ['doc', 'application/msword'],
  ['pptx', 'application/vnd.openxmlformats-officedocument.presentationml.presentation'],
  ['mp3', 'audio/mpeg'],
  ['wav', 'audio/wav'],
  ['m4a', 'audio/mp4'],
  ['ogg', 'audio/ogg'],
  ['mp4', 'video/mp4'],
])

/** Whether an attachment is a chat image (rather than a generic file card). */
export const isChatImageAttachment = (attachment: {
  kind?: 'image' | 'file'
  mimeType?: string
}): boolean => {
  if (attachment.kind === 'file') return false
  if (attachment.kind === 'image') return true
  return !!chatImageMime(attachment.mimeType)
}

/**
 * Whether a user attachment is delivered as a reference rather than fed directly
 * as a fresh multimodal image:
 * - Images: true only when quoting an existing conversation attachment (`quotedRef`).
 *   New local uploads and images picked from File Space are sent directly to the model.
 * - Non-image files: always true (all user file attachments carry the quote mark).
 */
export const isIndirectModelAttachment = (attachment: {
  kind?: 'image' | 'file'
  mimeType?: string
  quotedRef?: string
}): boolean => (isChatImageAttachment(attachment) ? Boolean(attachment.quotedRef) : true)

/** Infer a MIME type for an arbitrary uploaded file when the browser leaves file.type empty. */
export const inferAttachmentMime = (file: { type: string; name: string }): string => {
  const imageType = chatImageType(file)
  if (imageType) return imageType
  const declared = file.type.split(';')[0]?.trim().toLowerCase()
  if (declared) return declared
  return FILE_MIME_BY_EXT.get(fileExtension(file.name)) ?? 'application/octet-stream'
}

/**
 * Normalizes a composer file. In image-only mode (pure-image / chat-only), behaves identically
 * to chatImageFile; in arbitrary-file mode (Agent), admits any file format with an inferred MIME.
 */
export const normalizeComposerFile = (file: File, allowAnyFile: boolean): File | undefined => {
  if (!allowAnyFile) return chatImageFile(file)
  const image = chatImageFile(file)
  if (image) return image
  const mime = inferAttachmentMime(file)
  return file.type === mime
    ? file
    : new File([file], file.name, { type: mime, lastModified: file.lastModified })
}

/** Filters restored/edited attachments according to whether arbitrary files are permitted. */
export const admitChatAttachments = <T extends { mimeType: string; name?: string }>(
  items: T[],
  allowAnyFile = false
): [T[], string] => (allowAnyFile ? [items, ''] : admitChatImages(items))
