import axios, { type AxiosResponse } from 'axios'
import { chatApiClient, getRuntimeApiOrigin } from '@/shared/api/base'
import { normalizeApiError } from '@/shared/api/errors'
import { requestWithPolicy } from '@/shared/api/request'
import { transportAdapter } from '@/shared/api/transport'
import { onAccountReset } from '@/shared/lib/accountReset'
import {
  isDirectSignedTarget,
  parseSafeHttpUrl,
  type SignedTransferTarget,
} from '@/shared/utils/signedUrl'
import type { CloudEntryMeta, PdfPreviewResult, PreviewChunk, PreviewFile } from '../types'

interface CloudDownloadUrlResponse {
  url?: string
  expires_in?: number
  mode?: 'direct' | 'proxy' | (string & {})
  size?: number
  content_type?: string
  file_id?: string
  entry_token?: string
  version?: number
}

interface CloudPreviewUrlInfo {
  url: string
  expiresAt: number
  mode: 'direct' | 'proxy'
  size?: number
  contentType?: string
  fileId?: string
  entryToken?: string
  version?: number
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

const CLOUD_URL_REFRESH_MARGIN_MS = 30_000
const PROXY_META_TTL_MS = 60_000
const cloudPreviewUrlCache = new Map<string, CloudPreviewUrlInfo>()
let accountEpoch = 0

onAccountReset(() => {
  accountEpoch++
  cloudPreviewUrlCache.clear()
})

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

const isAbortFailure = (error: unknown, signal?: AbortSignal): boolean =>
  Boolean(signal?.aborted) || normalizeApiError(error).kind === 'abort'

export const invalidateCloudPreviewUrl = (fileId?: string): void => {
  if (fileId === undefined) {
    cloudPreviewUrlCache.clear()
    return
  }
  cloudPreviewUrlCache.delete(fileId)
}

const getCachedCloudPreviewUrl = (fileId: string): CloudPreviewUrlInfo | null => {
  const cached = cloudPreviewUrlCache.get(fileId)
  if (!cached) return null
  if (cached.expiresAt - CLOUD_URL_REFRESH_MARGIN_MS <= Date.now()) {
    cloudPreviewUrlCache.delete(fileId)
    return null
  }
  return cached
}

const resolveCloudPreviewUrl = async (
  fileId: string,
  signal?: AbortSignal
): Promise<CloudPreviewUrlInfo | null> => {
  const cached = getCachedCloudPreviewUrl(fileId)
  if (cached) return cached

  const epoch = accountEpoch
  let data: CloudDownloadUrlResponse | undefined
  try {
    data = await requestWithPolicy(
      async (requestSignal) => {
        const response = await chatApiClient.get<CloudDownloadUrlResponse>(
          `/api/cloud-space/files/${encodeURIComponent(fileId)}/download-url`,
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
  const isDirect = isDirectSignedTarget({ url: rawUrl, mode: data.mode, expiresIn }, parsed)

  const expiresAt = isDirect
    ? Date.now() + (expiresIn && expiresIn > 0 ? expiresIn * 1000 : PROXY_META_TTL_MS)
    : Date.now() + PROXY_META_TTL_MS

  const info: CloudPreviewUrlInfo = {
    url: parsed ? parsed.href : '',
    expiresAt,
    mode: isDirect ? 'direct' : 'proxy',
    size: typeof data.size === 'number' ? data.size : undefined,
    contentType: typeof data.content_type === 'string' ? data.content_type : undefined,
    fileId:
      typeof data.file_id === 'string' && data.file_id.trim() ? data.file_id.trim() : undefined,
    entryToken: typeof data.entry_token === 'string' ? data.entry_token : undefined,
    version: typeof data.version === 'number' ? data.version : undefined,
  }

  if (epoch === accountEpoch && info.expiresAt - CLOUD_URL_REFRESH_MARGIN_MS > Date.now()) {
    cloudPreviewUrlCache.set(fileId, info)
  }
  return info
}

export const fetchCloudEntryMeta = async (
  fileId: string,
  signal?: AbortSignal
): Promise<CloudEntryMeta | null> => {
  const info = await resolveCloudPreviewUrl(fileId, signal)
  if (!info) return null
  return {
    ...(info.fileId ? { fileId: info.fileId } : {}),
    entryToken: info.entryToken,
    version: info.version,
    size: info.size,
    contentType: info.contentType,
  }
}

export const saveCloudPreviewContent = async (
  fileId: string,
  content: string,
  expectedToken: string,
  expectedFileId?: string,
  signal?: AbortSignal
): Promise<CloudEntrySaveResponse> => {
  const result = await requestWithPolicy(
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
  invalidateCloudPreviewUrl(fileId)
  if (expectedFileId && expectedFileId !== fileId) {
    invalidateCloudPreviewUrl(expectedFileId)
  }
  return result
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

export const buildPreviewContentUrl = (file: PreviewFile): string => {
  const base = getRuntimeApiOrigin().replace(/\/$/, '')
  const path = `${base}${contentPath(file)}`
  const params = new URLSearchParams()
  if (file.source === 'container') params.set('path', file.path)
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

const readHeader = (headers: AxiosResponse['headers'], name: string): string | undefined => {
  if (!headers) return undefined
  const raw =
    typeof (headers as { get?: (key: string) => unknown }).get === 'function'
      ? (headers as { get: (key: string) => unknown }).get(name)
      : ((headers as Record<string, unknown>)[name] ??
        (headers as Record<string, unknown>)[name.toLowerCase()])
  return typeof raw === 'string' && raw.trim() ? raw.trim() : undefined
}

const toPreviewChunk = (
  response: AxiosResponse<ArrayBuffer>,
  file: PreviewFile,
  start: number,
  end: number,
  knownTotal?: number,
  entryToken?: string,
  fileId?: string
): PreviewChunk => {
  const rawBytes = new Uint8Array(response.data)
  const contentType = String(response.headers['content-type'] ?? file.contentType)
  const resolvedToken = readHeader(response.headers, 'x-entry-token') ?? entryToken
  const resolvedFileId = readHeader(response.headers, 'x-file-id') ?? fileId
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
  const range = parseContentRange(response, start, knownTotal)
  return {
    bytes: rawBytes,
    contentType,
    ...range,
    ...(resolvedToken ? { entryToken: resolvedToken } : {}),
    ...(resolvedFileId ? { fileId: resolvedFileId } : {}),
  }
}

const toDirectBlob = (
  response: AxiosResponse<ArrayBuffer>,
  cloudInfo: CloudPreviewUrlInfo,
  file: PreviewFile
): Blob => {
  const headerType = String(response.headers['content-type'] ?? '')
    .split(';')[0]
    ?.trim()
  const contentType =
    headerType && headerType !== 'application/octet-stream'
      ? headerType
      : cloudInfo.contentType || file.contentType || 'application/octet-stream'
  return new Blob([response.data], { type: contentType })
}

const fetchContentRange = async (
  file: PreviewFile,
  start: number,
  end: number,
  signal?: AbortSignal,
  fallbackFileId?: string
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
      return toPreviewChunk(response, file, start, end, undefined, undefined, fallbackFileId)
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
): Promise<PreviewChunk> => {
  let fallbackFileId: string | undefined
  if (file.source === 'cloud-space') {
    const cloudInfo = await resolveCloudPreviewUrl(file.id, signal)
    fallbackFileId = cloudInfo?.fileId
    if (cloudInfo?.mode === 'direct' && cloudInfo.url) {
      try {
        const directResponse = await requestWithPolicy(
          async (requestSignal) =>
            axios.get<ArrayBuffer>(cloudInfo.url, {
              adapter: transportAdapter,
              signal: requestSignal,
              responseType: 'arraybuffer',
              headers: { Range: `bytes=${start}-${end}` },
            }),
          { retryCount: 0, timeoutMs: 30000 },
          signal
        )
        return toPreviewChunk(
          directResponse,
          file,
          start,
          end,
          cloudInfo.size ?? file.size,
          cloudInfo.entryToken,
          cloudInfo.fileId
        )
      } catch (error) {
        if (isAbortFailure(error, signal)) throw normalizeApiError(error)
        fallbackFileId = undefined
        invalidateCloudPreviewUrl(file.id)
      }
    }
  }

  return fetchContentRange(file, start, end, signal, fallbackFileId)
}

export const fetchPreviewBlob = async (
  file: PreviewFile,
  download = false,
  signal?: AbortSignal
): Promise<Blob> => {
  if (file.source === 'cloud-space' && !download) {
    const cloudInfo = await resolveCloudPreviewUrl(file.id, signal)
    if (cloudInfo?.mode === 'direct' && cloudInfo.url) {
      try {
        const directResponse = await requestWithPolicy(
          async (requestSignal) =>
            axios.get<ArrayBuffer>(cloudInfo.url, {
              adapter: transportAdapter,
              signal: requestSignal,
              responseType: 'arraybuffer',
            }),
          { retryCount: 0, timeoutMs: 120000 },
          signal
        )
        return toDirectBlob(directResponse, cloudInfo, file)
      } catch (error) {
        if (isAbortFailure(error, signal)) throw normalizeApiError(error)
        invalidateCloudPreviewUrl(file.id)
      }
    }
  }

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

/**
 * Loads a PDF preview: for cloud-space PDFs up to maxBlobBytes in direct
 * storage mode, downloads raw bytes directly into a Blob so the browser renders
 * it without hitting storage's attachment disposition or sandbox CSP; otherwise
 * probes the authenticated Range-capable content URL directly.
 */
export const loadPdfPreview = async (
  file: PreviewFile,
  maxBlobBytes: number,
  signal?: AbortSignal
): Promise<PdfPreviewResult> => {
  if (file.source === 'cloud-space' && file.size <= maxBlobBytes) {
    const cloudInfo = await resolveCloudPreviewUrl(file.id, signal)
    if (cloudInfo?.mode === 'direct' && cloudInfo.url) {
      try {
        const directResponse = await requestWithPolicy(
          async (requestSignal) =>
            axios.get<ArrayBuffer>(cloudInfo.url, {
              adapter: transportAdapter,
              signal: requestSignal,
              responseType: 'arraybuffer',
            }),
          { retryCount: 0, timeoutMs: 120000 },
          signal
        )
        return { kind: 'blob', blob: toDirectBlob(directResponse, cloudInfo, file) }
      } catch (error) {
        if (isAbortFailure(error, signal)) throw normalizeApiError(error)
        invalidateCloudPreviewUrl(file.id)
      }
    }
  }

  const probe = await fetchContentRange(file, 0, 0, signal)
  return { kind: 'stream', total: probe.total, url: buildPreviewContentUrl(file) }
}
