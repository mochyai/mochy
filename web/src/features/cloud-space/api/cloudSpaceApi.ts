import type {
  CloudFile,
  CloudFileListResponse,
  CloudSpaceCommitRequest,
  CloudSpaceCommitResponse,
  DeleteImpact,
  DownloadUrlResponse,
  FileReference,
  MoveFolderResponse,
  ResolveCloudSpacePathsResponse,
  SaveAttachmentRequest,
  UploadPlanFile,
  UploadPlanResponse,
} from '../types'
import { chatApiClient, getRuntimeApiUrl } from '@/shared/api/base'
import { isApiClientError } from '@/shared/api/errors'
import { UPLOAD_IDLE_MS } from '@/shared/api/fileUploadApi'
import { requestWithPolicy } from '@/shared/api/request'

/** Canonical runtime URL for streaming a File Space entry's content (thumbnails & inline previews). */
export const cloudFileContentUrl = (fileId: string): string =>
  getRuntimeApiUrl(`/api/cloud-space/files/${encodeURIComponent(fileId)}/content`)

export const fetchCloudFiles = async (
  query?: string,
  limit?: number,
  offset?: number,
  path?: string
): Promise<CloudFileListResponse> => {
  return requestWithPolicy(
    async (signal) => {
      const params: Record<string, string | number> = {}
      if (query) params.q = query
      if (limit !== undefined) params.limit = limit
      if (offset !== undefined) params.offset = offset
      if (path) params.path = path
      const response = await chatApiClient.get<CloudFileListResponse>('/api/cloud-space/files', {
        signal,
        params,
      })
      return response.data
    },
    { retryCount: 1, timeoutMs: 10000 }
  )
}

export interface UploadCloudFileOptions {
  conflict?: 'rename'
  filename?: string
  onProgress?: (loaded: number, total?: number) => void
}

export const uploadCloudFile = async (
  file: File,
  path?: string,
  options?: UploadCloudFileOptions
): Promise<CloudFile> => {
  const formData = new FormData()
  if (options?.filename) formData.append('file', file, options.filename)
  else formData.append('file', file)
  if (path) formData.append('path', path)
  if (options?.conflict) formData.append('conflict', options.conflict)
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<CloudFile>('/api/cloud-space/files', formData, {
        signal,
        headers: { 'Content-Type': 'multipart/form-data' },
        onUploadProgress: options?.onProgress
          ? ({ loaded, total }) => options.onProgress?.(loaded, total)
          : undefined,
      })
      return response.data
    },
    { retryCount: 0, timeoutMs: UPLOAD_IDLE_MS }
  )
}

export const deleteCloudFile = async (id: string): Promise<void> => {
  return requestWithPolicy(
    async (signal) => {
      await chatApiClient.delete(`/api/cloud-space/files/${encodeURIComponent(id)}`, { signal })
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

export const getCloudFileDownloadUrl = async (id: string): Promise<DownloadUrlResponse> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<DownloadUrlResponse>(
        `/api/cloud-space/files/${encodeURIComponent(id)}/download-url`,
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

export const commitCloudSpaceUploads = async (
  payload: CloudSpaceCommitRequest,
  signal?: AbortSignal
): Promise<CloudSpaceCommitResponse> => {
  return requestWithPolicy(
    async (requestSignal) => {
      const response = await chatApiClient.post<CloudSpaceCommitResponse>(
        '/api/cloud-space/commit',
        payload,
        { signal: requestSignal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 30000 },
    signal
  )
}

export const createCloudFolder = async (path: string): Promise<CloudFile> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<CloudFile>(
        '/api/cloud-space/folders',
        { path },
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

export const deleteCloudFolder = async (id: string): Promise<void> => {
  return requestWithPolicy(
    async (signal) => {
      await chatApiClient.delete(`/api/cloud-space/folders/${encodeURIComponent(id)}`, { signal })
    },
    { retryCount: 0, timeoutMs: 30000 }
  )
}

/** Max files per upload-plan request (mirrors the backend limit). */
export const UPLOAD_PLAN_BATCH = 1000

export const requestUploadPlan = async (
  path: string,
  files: UploadPlanFile[]
): Promise<UploadPlanResponse> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<UploadPlanResponse>(
        '/api/cloud-space/upload-plan',
        { path, files },
        { signal }
      )
      return response.data
    },
    { retryCount: 1, timeoutMs: 30000 }
  )
}

export const moveCloudEntry = async (id: string, destPath: string): Promise<CloudFile> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<CloudFile>(
        `/api/cloud-space/entries/${encodeURIComponent(id)}/move`,
        { dest_path: destPath },
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 15000 }
  )
}

export const moveCloudFolder = async (
  id: string,
  destPath: string
): Promise<MoveFolderResponse> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<MoveFolderResponse>(
        `/api/cloud-space/folders/${encodeURIComponent(id)}/move`,
        { dest_path: destPath },
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 30000 }
  )
}

export const getCloudDeleteImpact = async (id: string, isDir: boolean): Promise<DeleteImpact> => {
  const segment = isDir ? 'folders' : 'entries'
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<DeleteImpact>(
        `/api/cloud-space/${segment}/${encodeURIComponent(id)}/delete-impact`,
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

export interface DeleteWithImpactOptions {
  force?: boolean
  impactToken?: string
}

export const deleteCloudWithImpact = async (
  id: string,
  isDir: boolean,
  options: DeleteWithImpactOptions = {}
): Promise<void> => {
  const segment = isDir ? 'folders' : 'entries'
  const params: Record<string, string> = {}
  if (options.force) params.force = 'true'
  if (options.impactToken) params.impact_token = options.impactToken
  return requestWithPolicy(
    async (signal) => {
      await chatApiClient.delete(`/api/cloud-space/${segment}/${encodeURIComponent(id)}`, {
        signal,
        ...(Object.keys(params).length > 0 ? { params } : {}),
      })
    },
    { retryCount: 0, timeoutMs: isDir ? 30000 : 15000 }
  )
}

const isDeleteImpact = (value: unknown): value is DeleteImpact => {
  if (!value || typeof value !== 'object') return false
  const v = value as Record<string, unknown>
  return (
    typeof v.affected_files === 'number' &&
    typeof v.session_count === 'number' &&
    typeof v.total_refs === 'number' &&
    typeof v.sibling_copies === 'number' &&
    typeof v.impact_token === 'string'
  )
}

/** Extracts fresh DeleteImpact from a 409 Conflict (confirmation required or drifted impact_token). */
export const extractDeleteConflictImpact = (
  error: unknown
): { impact: DeleteImpact; drifted: boolean } | null => {
  if (!isApiClientError(error) || error.status !== 409) return null
  const body = error.cause
  if (!body || typeof body !== 'object') return null
  const record = body as Record<string, unknown>
  const candidate = isDeleteImpact(record.impact)
    ? record.impact
    : isDeleteImpact(record)
      ? record
      : null
  if (!candidate) return null
  const drifted = record.error === 'delete_impact_changed' || error.code === 'delete_impact_changed'
  return { impact: candidate, drifted }
}

export const fetchCloudEntryReferences = async (id: string): Promise<FileReference[]> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<{ references?: FileReference[] } | FileReference[]>(
        `/api/cloud-space/entries/${encodeURIComponent(id)}/references`,
        { signal }
      )
      const data = response.data
      if (Array.isArray(data)) return data
      return Array.isArray(data?.references) ? data.references : []
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

export const saveAttachmentToCloudSpace = async (
  request: SaveAttachmentRequest
): Promise<CloudFile> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<CloudFile>(
        '/api/cloud-space/save-attachment',
        request,
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 30000 }
  )
}

export interface SaveEnvironmentFileRequest {
  path: string
  destDir?: string
  filename?: string
  contentType?: string
  conflict?: 'rename'
}

export const SERVER_SAVE_TIMEOUT_MS = 10 * 60 * 1000

export const saveEnvironmentFileToCloudSpace = async (
  envId: string,
  request: SaveEnvironmentFileRequest,
  signal?: AbortSignal
): Promise<CloudFile> => {
  const body: Record<string, string> = { path: request.path }
  if (request.destDir) body.dest_dir = request.destDir
  if (request.filename) body.filename = request.filename
  if (request.contentType) body.content_type = request.contentType
  if (request.conflict) body.conflict = request.conflict
  return requestWithPolicy(
    async (requestSignal) => {
      const response = await chatApiClient.post<CloudFile>(
        `/api/environments/${encodeURIComponent(envId)}/files/save-to-space`,
        body,
        { signal: requestSignal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: SERVER_SAVE_TIMEOUT_MS },
    signal
  )
}

/** Max decoded space-relative paths per resolve-paths request (mirrors backend limit). */
export const RESOLVE_CLOUD_SPACE_PATHS_BATCH = 64

export const resolveCloudSpacePaths = async (
  paths: readonly string[],
  signal?: AbortSignal
): Promise<Record<string, CloudFile>> => {
  const unique = [...new Set(paths.filter(Boolean))]
  if (!unique.length) return {}
  const batches: string[][] = []
  for (let i = 0; i < unique.length; i += RESOLVE_CLOUD_SPACE_PATHS_BATCH) {
    batches.push(unique.slice(i, i + RESOLVE_CLOUD_SPACE_PATHS_BATCH))
  }
  const results = await Promise.all(
    batches.map((batch) =>
      requestWithPolicy(
        async (requestSignal) => {
          const response = await chatApiClient.post<ResolveCloudSpacePathsResponse>(
            '/api/cloud-space/resolve-paths',
            { paths: batch },
            { signal: requestSignal }
          )
          return response.data?.files ?? {}
        },
        { retryCount: 1, timeoutMs: 10000 },
        signal
      )
    )
  )
  return Object.assign({}, ...results) as Record<string, CloudFile>
}
