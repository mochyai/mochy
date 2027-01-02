import type { AxiosResponse } from 'axios'
import { chatApiClient, getRuntimeApiOrigin, hasCustomAuthHeader } from '@/shared/api/base'
import { ApiClientError, normalizeApiError } from '@/shared/api/errors'
import { requestWithPolicy } from '@/shared/api/request'
import {
  isDirectSignedTarget,
  parseSafeHttpUrl,
  type SignedTransferTarget,
} from '@/shared/utils/signedUrl'
import type {
  CloudEntryMeta,
  ImagePreviewResult,
  PdfPreviewResult,
  PreviewChunk,
  PreviewFile,
} from '../types'

export const DIRECT_PREVIEW_THRESHOLD_BYTES = 2 * 1024 * 1024

interface CloudDownloadUrlResponse {
  url?: string
  expires_in?: number
  mode?: 'direct' | 'proxy' | (string & {})
}

export interface CloudEntrySaveResponse {
  id: string
  file_id?: string
  entry_token?: string
  version?: number
  size: number
  content_type: string
  updated_at?: string
}

export type SmallPreviewBlobResult =
  | { kind: 'blob'; blob: Blob; total: number; head: Uint8Array; entryToken?: string }
  | { kind: 'too_large'; total: number; entryToken?: string }

const contentPath = (file: PreviewFile): string => {
  if (file.source === 'cloud-space') {
    return `/api/cloud-space/files/${encodeURIComponent(file.id)}/content`
  }
  if (file.source === 'attachment') {
    if (!file.branchId) throw new Error('Attachment preview requires a branch id')
    return `/api/branches/${encodeURIComponent(file.branchId)}/attachments/content`
  }
  if (!file.containerId) throw new Error('Container preview requires a container id')
  return `/api/environments/${encodeURIComponent(file.containerId)}/files/content`
}

const contentParams = (file: PreviewFile, download = false): Record<string, string | number> => {
  const params: Record<string, string | number> = {}
  if (file.source === 'container') params.path = file.path
  if (file.source === 'attachment' && file.ref) params.ref = file.ref
  if (download) params.download = 1
  return params
}

const isKnownSmallOrEmptyPreview = (size: number): boolean =>
  Number.isFinite(size) && size >= 0 && size <= DIRECT_PREVIEW_THRESHOLD_BYTES

const isKnownSmallPreview = (size: number): boolean =>
  Number.isFinite(size) && size > 0 && size <= DIRECT_PREVIEW_THRESHOLD_BYTES

const isPdfBytes = (bytes: Uint8Array): boolean =>
  bytes.byteLength >= 5 &&
  bytes[0] === 0x25 &&
  bytes[1] === 0x50 &&
  bytes[2] === 0x44 &&
  bytes[3] === 0x46 &&
  bytes[4] === 0x2d

interface CloudFileMetaResponse {
  file_id?: unknown
  entry_token?: unknown
  version?: unknown
  size?: unknown
  content_type?: unknown
}

const readHeader = (headers: AxiosResponse['headers'], name: string): string | undefined => {
  if (!headers) return undefined
  const raw =
    typeof (headers as { get?: (key: string) => unknown }).get === 'function'
      ? (headers as { get: (key: string) => unknown }).get(name)
      : ((headers as Record<string, unknown>)[name] ??
        (headers as Record<string, unknown>)[name.toLowerCase()])
  return typeof raw === 'string' && raw.trim() ? raw.trim() : undefined
}

export const fetchCloudEntryMeta = async (
  fileId: string,
  signal?: AbortSignal
): Promise<CloudEntryMeta | null> => {
  try {
    const data = await requestWithPolicy(
      async (requestSignal) => {
        const response = await chatApiClient.get<CloudFileMetaResponse>(
          `/api/cloud-space/files/${encodeURIComponent(fileId)}`,
          { signal: requestSignal }
        )
        return response.data
      },
      { retryCount: 0, timeoutMs: 10000 },
      signal
    )
    if (!data || typeof data !== 'object') return null
    const resolvedFileId =
      typeof data.file_id === 'string' && data.file_id.trim() ? data.file_id.trim() : undefined
    const entryToken =
      typeof data.entry_token === 'string' && data.entry_token.trim()
        ? data.entry_token.trim()
        : undefined
    const version =
      typeof data.version === 'number' && Number.isFinite(data.version) ? data.version : undefined
    const size =
      typeof data.size === 'number' && Number.isFinite(data.size) && data.size >= 0
        ? data.size
        : undefined
    const contentType =
      typeof data.content_type === 'string' && data.content_type.trim()
        ? data.content_type.trim()
        : undefined
    return {
      ...(resolvedFileId ? { fileId: resolvedFileId } : {}),
      ...(entryToken ? { entryToken } : {}),
      ...(version !== undefined ? { version } : {}),
      ...(size !== undefined ? { size } : {}),
      ...(contentType ? { contentType } : {}),
    }
  } catch (error) {
    const normalized = normalizeApiError(error)
    if (
      signal?.aborted ||
      normalized.kind === 'abort' ||
      normalized.kind === 'unauthorized' ||
      normalized.kind === 'forbidden' ||
      normalized.status === 404 ||
      normalized.status === 410
    ) {
      throw normalized
    }
    return null
  }
}

export const fetchCloudInlineImageUrl = async (
  fileId: string,
  signal?: AbortSignal
): Promise<string | null> => {
  let data: CloudDownloadUrlResponse | undefined
  try {
    data = await requestWithPolicy(
      async (requestSignal) => {
        const response = await chatApiClient.get<CloudDownloadUrlResponse>(
          `/api/cloud-space/files/${encodeURIComponent(fileId)}/download-url?inline=1`,
          { signal: requestSignal }
        )
        return response.data
      },
      { retryCount: 0, timeoutMs: 10000 },
      signal
    )
  } catch (error) {
    const normalized = normalizeApiError(error)
    if (
      signal?.aborted ||
      normalized.kind === 'abort' ||
      normalized.kind === 'unauthorized' ||
      normalized.kind === 'forbidden' ||
      normalized.status === 404 ||
      normalized.status === 410
    ) {
      throw normalized
    }
    return null
  }

  if (!data || typeof data !== 'object') return null
  const rawUrl = typeof data.url === 'string' ? data.url : ''
  const parsed = parseSafeHttpUrl(rawUrl)
  const expiresIn = typeof data.expires_in === 'number' ? data.expires_in : undefined
  if (
    data.mode === 'direct' &&
    parsed &&
    isDirectSignedTarget({ url: rawUrl, mode: data.mode, expiresIn }, parsed)
  ) {
    return parsed.href
  }
  return null
}

export const saveCloudPreviewContent = async (
  fileId: string,
  content: string,
  expectedToken: string,
  expectedFileId?: string,
  signal?: AbortSignal
): Promise<CloudEntrySaveResponse> => {
  return requestWithPolicy(
    async (requestSignal) => {
      const response = await chatApiClient.put<CloudEntrySaveResponse>(
        `/api/cloud-space/entries/${encodeURIComponent(fileId)}/content`,
        {
          content,
          expected_token: expectedToken,
          ...(expectedFileId ? { expected_file_id: expectedFileId } : {}),
        },
        { signal: requestSignal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 30000 },
    signal
  )
}

export const fetchCloudDownloadTarget = async (
  file: PreviewFile
): Promise<SignedTransferTarget | undefined> => {
  const { data } = await chatApiClient.get<CloudDownloadUrlResponse>(
    `/api/cloud-space/files/${encodeURIComponent(file.id)}/download-url`
  )
  if (!data?.url || (data.expires_in !== undefined && data.expires_in <= 0)) return undefined
  return {
    url: data.url,
    mode: data.mode,
    expiresIn: data.expires_in,
  }
}

export const buildPreviewContentUrl = (
  file: PreviewFile,
  options?: { entryToken?: string }
): string => {
  const base = getRuntimeApiOrigin().replace(/\/$/, '')
  const path = `${base}${contentPath(file)}`
  const params = new URLSearchParams()
  if (file.source === 'container') params.set('path', file.path)
  if (file.source === 'cloud-space' && options?.entryToken) {
    params.set('entry_token', options.entryToken)
  }
  if (file.source === 'attachment') {
    if (file.ref) params.set('ref', file.ref)
    if (file.previewKind === 'pdf') params.set('inline', '1')
  }
  const query = params.toString()
  return query ? `${path}?${query}` : path
}

/** Canonical runtime URL for streaming an online environment file (used for confirmed-online images). */
export const envFileContentUrl = (envId: string, absPath: string): string =>
  buildPreviewContentUrl({
    source: 'container',
    id: `${envId}:${absPath}`,
    containerId: envId,
    name: absPath.split('/').pop() || 'file',
    path: absPath,
    size: -1,
    contentType: 'application/octet-stream',
    previewKind: 'unsupported',
    previewable: false,
  })

/** Sends a 1-byte Range probe (with download=1) to verify environment file size before buffering. */
export const probeEnvFileSize = async (
  envId: string,
  absPath: string,
  signal?: AbortSignal
): Promise<{ total: number; empty: boolean }> => {
  const file: PreviewFile = {
    source: 'container',
    id: `${envId}:${absPath}`,
    containerId: envId,
    name: absPath.split('/').pop() || 'file',
    path: absPath,
    size: -1,
    contentType: 'application/octet-stream',
    previewKind: 'unsupported',
    previewable: false,
  }
  try {
    const response: AxiosResponse<ArrayBuffer> = await chatApiClient.get<ArrayBuffer>(
      contentPath(file),
      {
        signal,
        params: contentParams(file, true),
        responseType: 'arraybuffer',
        headers: { Range: 'bytes=0-0' },
      }
    )
    const { total } = parseContentRange(response, 0)
    return { total, empty: total === 0 }
  } catch (error) {
    const normalized = normalizeApiError(error)
    if (normalized.status === 416 || normalized.code === 'range_not_satisfiable') {
      return { total: 0, empty: true }
    }
    throw normalized
  }
}

const parseContentRange = (
  response: AxiosResponse<ArrayBuffer>,
  requestedStart: number,
  knownTotal?: number
): Pick<PreviewChunk, 'start' | 'end' | 'total'> => {
  const header = String(response.headers['content-range'] ?? '')
  const match = /^bytes\s+(\d+)-(\d+)\/(\d+)$/i.exec(header)
  if (match) {
    return {
      start: Number(match[1]),
      end: Number(match[2]),
      total: Number(match[3]),
    }
  }

  const length = response.data.byteLength
  const contentLength = Number(response.headers['content-length'] ?? length)
  return {
    start: requestedStart,
    end: length === 0 ? requestedStart - 1 : requestedStart + length - 1,
    total: Math.max(contentLength, requestedStart + length, knownTotal ?? 0),
  }
}

const toPreviewChunk = (
  response: AxiosResponse<ArrayBuffer>,
  file: PreviewFile,
  start: number,
  end: number
): PreviewChunk => {
  const rawBytes = new Uint8Array(response.data)
  const contentType = String(response.headers['content-type'] ?? file.contentType)
  const resolvedToken = readHeader(response.headers, 'x-entry-token')
  const resolvedFileId = readHeader(response.headers, 'x-file-id')
  const hasContentRange = /^bytes\s+\d+-\d+\/\d+$/i.test(
    String(response.headers['content-range'] ?? '')
  )
  if (response.status !== 206 && !hasContentRange) {
    const total = rawBytes.byteLength
    const sliceStart = Math.min(start, total)
    const sliceEnd = Math.min(end + 1, total)
    const sliced = rawBytes.slice(sliceStart, sliceEnd)
    return {
      bytes: sliced,
      contentType,
      start: sliceStart,
      end: sliced.byteLength === 0 ? sliceStart - 1 : sliceStart + sliced.byteLength - 1,
      total,
      ...(resolvedToken ? { entryToken: resolvedToken } : {}),
      ...(resolvedFileId ? { fileId: resolvedFileId } : {}),
    }
  }
  const range = parseContentRange(response, start)
  return {
    bytes: rawBytes,
    contentType,
    ...range,
    ...(resolvedToken ? { entryToken: resolvedToken } : {}),
    ...(resolvedFileId ? { fileId: resolvedFileId } : {}),
  }
}

const fetchContentRange = async (
  file: PreviewFile,
  start: number,
  end: number,
  signal?: AbortSignal
): Promise<PreviewChunk> => {
  return requestWithPolicy(
    async (requestSignal) => {
      const response: AxiosResponse<ArrayBuffer> = await chatApiClient.get<ArrayBuffer>(
        contentPath(file),
        {
          signal: requestSignal,
          params: contentParams(file),
          responseType: 'arraybuffer',
          headers: { Range: `bytes=${start}-${end}` },
        }
      )
      return toPreviewChunk(response, file, start, end)
    },
    { retryCount: 1, timeoutMs: 30000 },
    signal
  )
}

export const fetchPreviewRange = async (
  file: PreviewFile,
  start: number,
  end: number,
  signal?: AbortSignal
): Promise<PreviewChunk> => fetchContentRange(file, start, end, signal)

interface RangeBoundedResult {
  bytes: Uint8Array<ArrayBuffer>
  contentType: string
  total: number
  head: Uint8Array<ArrayBuffer>
  entryToken?: string
}

const zeroByteRangeResponse = (error: unknown): AxiosResponse<ArrayBuffer> | undefined => {
  if (!error || typeof error !== 'object' || !('response' in error)) return undefined
  const response = (error as { response?: AxiosResponse<ArrayBuffer> }).response
  if (!response || response.status !== 416) return undefined
  const contentRange = readHeader(response.headers, 'content-range') ?? ''
  return /^bytes\s+\*\/0$/i.test(contentRange) ? response : undefined
}

const fetchRangeBoundedBlob = async (
  file: PreviewFile,
  maxBytes: number,
  timeoutMs: number,
  signal?: AbortSignal
): Promise<RangeBoundedResult> => {
  return requestWithPolicy(
    async (requestSignal) => {
      try {
        const response = await chatApiClient.get<ArrayBuffer>(contentPath(file), {
          signal: requestSignal,
          params: contentParams(file),
          responseType: 'arraybuffer',
          headers: { Range: `bytes=0-${maxBytes - 1}` },
        })
        const contentType = readHeader(response.headers, 'content-type') ?? file.contentType
        const contentRange = readHeader(response.headers, 'content-range') ?? ''
        const rangeMatch = /^bytes\s+(\d+)-(\d+)\/(\d+)$/i.exec(contentRange)
        const entryToken = readHeader(response.headers, 'x-entry-token')
        const bytes = new Uint8Array(response.data)
        const total =
          response.status !== 200 && rangeMatch ? Number(rangeMatch[3]) : bytes.byteLength
        return {
          bytes,
          contentType,
          total,
          head: bytes.subarray(0, 5),
          ...(entryToken ? { entryToken } : {}),
        }
      } catch (error) {
        const emptyResponse = zeroByteRangeResponse(error)
        if (!emptyResponse) throw error
        const contentType = readHeader(emptyResponse.headers, 'content-type') ?? file.contentType
        const entryToken = readHeader(emptyResponse.headers, 'x-entry-token')
        return {
          bytes: new Uint8Array(0),
          contentType,
          total: 0,
          head: new Uint8Array(0),
          ...(entryToken ? { entryToken } : {}),
        }
      }
    },
    { retryCount: 1, timeoutMs },
    signal
  )
}

export const fetchSmallPreviewBlob = async (
  file: PreviewFile,
  signal?: AbortSignal
): Promise<SmallPreviewBlobResult> => {
  const result = await fetchRangeBoundedBlob(file, DIRECT_PREVIEW_THRESHOLD_BYTES, 30000, signal)
  if (
    result.total > DIRECT_PREVIEW_THRESHOLD_BYTES ||
    result.bytes.byteLength > DIRECT_PREVIEW_THRESHOLD_BYTES
  ) {
    return {
      kind: 'too_large',
      total: result.total,
      ...(result.entryToken ? { entryToken: result.entryToken } : {}),
    }
  }
  return {
    kind: 'blob',
    blob: new Blob([result.bytes], { type: result.contentType }),
    total: result.total,
    head: result.head,
    ...(result.entryToken ? { entryToken: result.entryToken } : {}),
  }
}

export const fetchPreviewBlob = async (
  file: PreviewFile,
  download = false,
  signal?: AbortSignal
): Promise<Blob> => {
  return requestWithPolicy(
    async (requestSignal) => {
      const response: AxiosResponse<ArrayBuffer> = await chatApiClient.get<ArrayBuffer>(
        contentPath(file),
        {
          signal: requestSignal,
          params: contentParams(file, download),
          responseType: 'arraybuffer',
        }
      )
      const contentType = String(response.headers['content-type'] ?? file.contentType)
      return new Blob([response.data], { type: contentType })
    },
    { retryCount: 1, timeoutMs: 120000 },
    signal
  )
}

export interface BoundedPreviewBlobResult {
  blob: Blob
  total: number
  head: Uint8Array
}

export const fetchBoundedPreviewBlob = async (
  file: PreviewFile,
  maxBlobBytes: number,
  signal?: AbortSignal
): Promise<BoundedPreviewBlobResult> => {
  const result = await fetchRangeBoundedBlob(file, maxBlobBytes, 120000, signal)
  if (result.total > maxBlobBytes || result.bytes.byteLength > maxBlobBytes) {
    throw new ApiClientError({
      kind: 'http',
      status: 413,
      code: 'preview_too_large',
      message: 'File is too large for online preview',
    })
  }
  return {
    blob: new Blob([result.bytes], { type: result.contentType }),
    total: result.total,
    head: result.head,
  }
}

/**
 * Loads an image preview with 2-level routing:
 * - Known small or 0-byte cloud images (0 <= size <= 2 MiB): fetch a single
 *   bounded Range from `/content` in 1 RTT (mapping 416 zero-total responses to an empty
 *   Blob); if stale metadata hid a larger file, fall through directly to the
 *   large-image path.
 * - Large or unknown-size cloud/attachment images under cookie auth: use direct
 *   `/download-url?inline=1` when allowed, otherwise stream progressively via
 *   `/content` without buffering multi-MB blobs in JS memory.
 * - Small attachments/containers or custom Authorization header clients: fetch
 *   a size-bounded preview Blob via `/content` using an explicit Range cap.
 */
export const loadImagePreview = async (
  file: PreviewFile,
  options: { allowDirect: boolean; maxBlobBytes?: number; signal?: AbortSignal }
): Promise<ImagePreviewResult> => {
  const { allowDirect, maxBlobBytes = 50 * 1024 * 1024, signal } = options
  const requiresHeader = hasCustomAuthHeader()
  let knownTotal: number | undefined

  if (file.source === 'cloud-space' && isKnownSmallOrEmptyPreview(file.size)) {
    const small = await fetchSmallPreviewBlob(file, signal)
    if (small.kind === 'blob') {
      return { kind: 'blob', blob: small.blob, total: small.total }
    }
    knownTotal = small.total
  }

  if (!requiresHeader && (knownTotal ?? file.size) !== 0) {
    if (file.source === 'cloud-space') {
      if (allowDirect) {
        const directUrl = await fetchCloudInlineImageUrl(file.id, signal)
        if (directUrl) {
          return {
            kind: 'direct',
            url: directUrl,
            ...(knownTotal !== undefined ? { total: knownTotal } : {}),
          }
        }
      }
      return {
        kind: 'stream',
        url: buildPreviewContentUrl(file),
        ...(knownTotal !== undefined ? { total: knownTotal } : {}),
      }
    }
    if (
      file.source === 'attachment' &&
      (file.size > DIRECT_PREVIEW_THRESHOLD_BYTES || file.size < 0)
    ) {
      return { kind: 'stream', url: buildPreviewContentUrl(file) }
    }
  }

  const bounded = await fetchBoundedPreviewBlob(file, maxBlobBytes, signal)
  return { kind: 'blob', blob: bounded.blob, total: knownTotal ?? bounded.total }
}

/**
 * Loads a PDF preview with 2-level routing:
 * - Known small PDFs (0 < size <= 2 MiB): fetch a single bounded Range from `/content` in 1 RTT,
 *   require `%PDF-` magic bytes, and return an inline `application/pdf` Blob; if stale metadata
 *   hid a larger file, immediately switch to Range streaming without an extra probe.
 * - Large, unknown-size, or 0-byte PDFs: probe 1 byte on `/content` and hand the Range-capable URL
 *   to the native browser PDF viewer (falling back to a size-bounded `%PDF-` Blob only when a custom
 *   Authorization header prevents iframe requests from carrying auth).
 */
export const loadPdfPreview = async (
  file: PreviewFile,
  maxBlobBytes: number,
  signal?: AbortSignal
): Promise<PdfPreviewResult> => {
  const requiresHeader = hasCustomAuthHeader()
  let streamTotal: number
  let entryToken: string | undefined

  if (isKnownSmallPreview(file.size)) {
    const small = await fetchSmallPreviewBlob(file, signal)
    if (small.kind === 'blob') {
      if (!isPdfBytes(small.head)) {
        throw new ApiClientError({
          kind: 'http',
          status: 415,
          code: 'unsupported_preview_type',
          message: 'Online preview is not supported for this file type',
        })
      }
      return {
        kind: 'blob',
        blob: new Blob([small.blob], { type: 'application/pdf' }),
      }
    }
    streamTotal = small.total
    entryToken = small.entryToken
  } else {
    const probe = await fetchContentRange(file, 0, 0, signal)
    streamTotal = probe.total
    entryToken = probe.entryToken
  }

  if (requiresHeader) {
    if (streamTotal > maxBlobBytes) {
      throw new ApiClientError({
        kind: 'http',
        status: 413,
        code: 'preview_too_large',
        message: 'File is too large for online preview',
      })
    }
    const bounded = await fetchBoundedPreviewBlob(file, maxBlobBytes, signal)
    if (!isPdfBytes(bounded.head)) {
      throw new ApiClientError({
        kind: 'http',
        status: 415,
        code: 'unsupported_preview_type',
        message: 'Online preview is not supported for this file type',
      })
    }
    return { kind: 'blob', blob: new Blob([bounded.blob], { type: 'application/pdf' }) }
  }
  return {
    kind: 'stream',
    total: streamTotal,
    url: buildPreviewContentUrl(file, entryToken ? { entryToken } : undefined),
  }
}
