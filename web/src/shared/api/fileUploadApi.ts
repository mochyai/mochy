import axios, { type AxiosProgressEvent } from 'axios'
import { chatApiClient, getRuntimeApiUrl } from './base'
import { requestWithPolicy } from './request'
import { transportAdapter } from './transport'

export interface UploadOptions {
  onProgress?: (loaded: number, total?: number) => void
  signal?: AbortSignal
  headers?: Record<string, string>
  idemKey?: string
}

export interface PresignUploadMeta {
  size?: number
  sha256?: string
  idemKey?: string
}

const reportProgress = (onProgress: UploadOptions['onProgress']) =>
  onProgress ? ({ loaded, total }: AxiosProgressEvent) => onProgress(loaded, total) : undefined

// Server uploads and the wait for storage to acknowledge the last byte.
export const UPLOAD_IDLE_MS = 120_000
const DIRECT_START_MS = 12_000
const DIRECT_STALL_MS = 25_000

export interface PresignedUrlResponse {
  upload_url?: string
  signed_url?: string
  s3_key?: string
  upload_id?: string
  object_id?: string
  headers?: Record<string, string>
  mode?: 'direct' | 'proxy' | (string & {})
  expires_in?: number
}

export interface CommitUploadRequest {
  upload_id?: string
  object_id?: string
}

export interface CommitUploadResponse {
  object_id?: string
  s3_key?: string
  name?: string
  mime?: string
  size?: number
  meta?: { name: string; size: number; content_type: string }
}

export interface UploadToS3Response {
  s3_key?: string
  object_id?: string
  name?: string
  mime?: string
  size?: number
  meta?: { name: string; size: number; content_type: string }
}

export const requestPresignedUrl = async (
  filename: string,
  contentType: string,
  path?: string,
  signal?: AbortSignal,
  meta?: PresignUploadMeta
): Promise<PresignedUrlResponse> => {
  return requestWithPolicy(
    async (signal) => {
      const mime = contentType || 'application/octet-stream'
      const body: Record<string, string | number> = {
        filename,
        content_type: mime,
        mime,
      }
      if (path) body.path = path
      if (meta?.size !== undefined) body.size = meta.size
      if (meta?.sha256) body.sha256 = meta.sha256
      if (meta?.idemKey) body.idem_key = meta.idemKey
      const response = await chatApiClient.post<PresignedUrlResponse>(
        '/api/files/presign-upload',
        body,
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 10000 },
    signal
  )
}

export const commitUploadedFile = async (
  payload: CommitUploadRequest,
  signal?: AbortSignal
): Promise<CommitUploadResponse> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<CommitUploadResponse>(
        '/api/files/commit',
        payload,
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 15000 },
    signal
  )
}

export const uploadToPresignedUrl = async (
  uploadUrl: string,
  file: File | Blob,
  contentType: string,
  options: UploadOptions & { staged?: boolean } = {}
): Promise<void> => {
  // Folder grants PUT through the server. Only staged attachments have a
  // separate storage route we can abandon without committing a second copy.
  let sent = 0
  const uploadIdleMs = ({ loaded, total }: AxiosProgressEvent) => {
    if (loaded <= sent) return undefined
    sent = loaded
    return loaded >= (total || file.size) ? UPLOAD_IDLE_MS : DIRECT_STALL_MS
  }
  const headers: Record<string, string> = {
    'Content-Type': contentType || 'application/octet-stream',
    ...options.headers,
  }
  const targetUrl =
    uploadUrl.startsWith('/') && !uploadUrl.startsWith('//')
      ? getRuntimeApiUrl(uploadUrl)
      : uploadUrl
  await requestWithPolicy(
    async (signal) => {
      // Use the bare client: signed object-storage URLs must not receive API credentials.
      await axios.put(targetUrl, file, {
        adapter: transportAdapter,
        headers,
        signal,
        onUploadProgress: reportProgress(options.onProgress),
      })
    },
    options.staged && file.size > 0
      ? { timeoutMs: DIRECT_START_MS, uploadIdleMs }
      : { timeoutMs: UPLOAD_IDLE_MS },
    options.signal
  )
}

export const uploadViaBackendProxy = async (
  file: File,
  path?: string,
  filename?: string,
  options: UploadOptions = {}
): Promise<UploadToS3Response> => {
  const formData = new FormData()
  formData.append('file', file, filename || file.name)
  if (path) formData.append('path', path)
  if (options.idemKey) formData.append('idem_key', options.idemKey)
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<UploadToS3Response>('/api/files/upload', formData, {
        signal,
        headers: { 'Content-Type': 'multipart/form-data' },
        onUploadProgress: reportProgress(options.onProgress),
      })
      return response.data
    },
    { retryCount: 0, timeoutMs: UPLOAD_IDLE_MS },
    options.signal
  )
}
