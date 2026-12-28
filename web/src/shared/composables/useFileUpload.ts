import { normalizeApiError, type ApiClientError } from '../api/errors'
import {
  commitUploadedFile,
  requestPresignedUrl,
  uploadToPresignedUrl,
  uploadViaBackendProxy,
  type UploadOptions,
} from '../api/fileUploadApi'
import { sha256File } from '../lib/sha256'
import { randomUUID } from '../utils/randomUUID'

export interface UploadResult {
  s3Key: string
  objectId?: string
  method: 'direct' | 'proxy'
}

export interface UploadFileOptions extends Omit<UploadOptions, 'onProgress'> {
  onProgress?: (percent: number | null) => void
  /** Compute and declare size + sha256 + idem_key for single-entity attachment uploads. */
  measured?: boolean
}

export function canUseProxy(
  { kind, status, code, cause }: ApiClientError,
  stage: 'presign' | 'put' | 'commit'
) {
  if (kind === 'abort' || kind === 'unauthorized' || kind === 'forbidden') return false
  if (code === 'file_too_large' || code === 'quota_exceeded') return false
  if (!status) return stage !== 'commit' || kind === 'network'
  if ([402, 413, 429, 507].includes(status)) return false
  if (stage === 'commit') return status >= 500
  // S3 reports an oversized PUT as HTTP 400 with an XML error body.
  if (stage === 'put' && status === 400 && typeof cause === 'string') {
    const xml = new DOMParser().parseFromString(cause, 'application/xml')
    return xml.querySelector('Error > Code')?.textContent?.trim() !== 'EntityTooLarge'
  }
  // A signed PUT can fail because the storage route rejects its signature or
  // headers. The API's own input errors still apply to a multipart upload.
  return stage === 'put' || [404, 405, 408].includes(status) || status >= 500 || kind === 'network'
}

export async function uploadFileToS3(
  file: File,
  path?: string,
  filename?: string,
  options: UploadFileOptions = {}
): Promise<UploadResult> {
  const name = filename || file.name
  const contentType = file.type || 'application/octet-stream'
  const idemKey = options.idemKey ?? (options.measured ? randomUUID() : undefined)
  const onWireProgress: UploadOptions['onProgress'] = options.onProgress
    ? (loaded, total) =>
        options.onProgress?.(total ? Math.min(100, Math.floor((loaded / total) * 100)) : null)
    : undefined
  let stage: 'presign' | 'put' | 'commit' = 'presign'
  options.onProgress?.(0)
  try {
    options.signal?.throwIfAborted()
    const meta = options.measured
      ? {
          size: file.size,
          sha256: await sha256File(file),
          idemKey,
        }
      : idemKey
        ? { idemKey }
        : undefined
    options.signal?.throwIfAborted()
    const signed = await requestPresignedUrl(name, contentType, path, options.signal, meta)
    const uploadUrl = signed?.upload_url || signed?.signed_url
    const targetKey = signed?.s3_key || signed?.object_id || ''
    if (uploadUrl && (targetKey || signed?.upload_id)) {
      stage = 'put'
      await uploadToPresignedUrl(uploadUrl, file, contentType, {
        ...options,
        onProgress: onWireProgress,
        headers: signed.headers,
        staged: true,
      })
      if (signed.upload_id || signed.object_id) {
        stage = 'commit'
        const committed = await commitUploadedFile(
          {
            ...(signed.upload_id ? { upload_id: signed.upload_id } : {}),
            ...(signed.object_id ? { object_id: signed.object_id } : {}),
          },
          options.signal
        )
        const s3Key =
          committed.s3_key || signed.s3_key || committed.object_id || signed.object_id || ''
        const objectId = committed.object_id || signed.object_id
        return { s3Key, ...(objectId ? { objectId } : {}), method: 'direct' }
      }
      return { s3Key: targetKey, method: 'direct' }
    }
  } catch (e) {
    const error = normalizeApiError(e)
    if (options.signal?.aborted || !canUseProxy(error, stage)) throw error
    console.warn(`[upload] ${stage} failed, falling back to proxy`, error.status ?? error.kind)
  }

  // The staged object is committed only on first use of its key. Even if the
  // PUT response was lost, only return the proxy key and let the stage expire.
  options.onProgress?.(0)
  options.signal?.throwIfAborted()
  const res = await uploadViaBackendProxy(file, path, name, {
    ...options,
    onProgress: onWireProgress,
    idemKey,
  })
  const s3Key = res.s3_key || res.object_id || ''
  return { s3Key, ...(res.object_id ? { objectId: res.object_id } : {}), method: 'proxy' }
}
