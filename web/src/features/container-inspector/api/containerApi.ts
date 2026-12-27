import type {
  ContainerDetail,
  ContainerFileListResponse,
  CreateEnvironmentRequest,
  CreatePreviewRequest,
  OpenTicketResult,
  PreviewGrant,
  RenameEnvironmentRequest,
  UpgradeEnvironmentSpecRequest,
  UploadEnvironmentFileResponse,
} from '../types'
import { t } from '@/shared/i18n'
import { chatApiClient } from '@/shared/api/base'
import { normalizeApiError } from '@/shared/api/errors'
import { requestWithPolicy } from '@/shared/api/request'

export interface WorldBusyDetails {
  message: string
  activeHolds: string[]
}

/** Extracts active hold reasons when a lifecycle operation fails with HTTP 409 world_busy. */
export const parseWorldBusyError = (error: unknown): WorldBusyDetails | null => {
  const normalized = normalizeApiError(error)
  if (normalized.status !== 409 || !normalized.cause || typeof normalized.cause !== 'object') {
    return null
  }
  const body = normalized.cause as { error?: unknown; message?: unknown; active_holds?: unknown }
  if (body.error !== 'world_busy') return null
  const activeHolds = Array.isArray(body.active_holds)
    ? body.active_holds.filter((item): item is string => typeof item === 'string')
    : []
  return {
    message:
      typeof body.message === 'string' && body.message ? body.message : t('env.busyActiveTasks'),
    activeHolds,
  }
}

export const fetchContainers = async (): Promise<ContainerDetail[]> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<ContainerDetail[]>('/api/environments', { signal })
      return response.data ?? []
    },
    { retryCount: 1, timeoutMs: 10000 }
  )
}

export const fetchContainerFiles = async (
  containerId: string,
  path = '/',
  limit = 100,
  cursor?: string
): Promise<ContainerFileListResponse> => {
  return requestWithPolicy(
    async (signal) => {
      const params: Record<string, string | number> = { path, limit }
      if (cursor) params.cursor = cursor
      const response = await chatApiClient.get<ContainerFileListResponse>(
        `/api/environments/${encodeURIComponent(containerId)}/files`,
        { signal, params }
      )
      return response.data
    },
    { retryCount: 1, timeoutMs: 30000 }
  )
}

export const fetchContainerDetail = async (id: string): Promise<ContainerDetail> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<ContainerDetail>(
        `/api/environments/${encodeURIComponent(id)}`,
        { signal }
      )
      return response.data
    },
    { retryCount: 1, timeoutMs: 10000 }
  )
}

export const createEnvironment = async (
  req: CreateEnvironmentRequest
): Promise<ContainerDetail> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<ContainerDetail>('/api/environments', req, {
        signal,
      })
      return response.data
    },
    { retryCount: 0, timeoutMs: 60000 }
  )
}

export const renameEnvironment = async (
  id: string,
  req: RenameEnvironmentRequest
): Promise<ContainerDetail> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.patch<ContainerDetail>(
        `/api/environments/${encodeURIComponent(id)}`,
        req,
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 15000 }
  )
}

export const uploadContainerFile = async (
  containerId: string,
  file: File
): Promise<UploadEnvironmentFileResponse> => {
  const formData = new FormData()
  formData.append('file', file)
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<UploadEnvironmentFileResponse>(
        `/api/environments/${encodeURIComponent(containerId)}/files`,
        formData,
        {
          signal,
          headers: { 'Content-Type': 'multipart/form-data' },
        }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 120000 }
  )
}

export const upgradeEnvironmentSpec = async (
  id: string,
  req: UpgradeEnvironmentSpecRequest
): Promise<ContainerDetail> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.patch<ContainerDetail>(
        `/api/environments/${encodeURIComponent(id)}/spec`,
        req,
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 60000 }
  )
}

export const wakeEnvironment = async (id: string): Promise<ContainerDetail> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<ContainerDetail>(
        `/api/environments/${encodeURIComponent(id)}/wake`,
        {},
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 60000 }
  )
}

export const sleepEnvironment = async (id: string): Promise<ContainerDetail> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<ContainerDetail>(
        `/api/environments/${encodeURIComponent(id)}/sleep`,
        {},
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 30000 }
  )
}

export const deleteEnvironment = async (id: string): Promise<void> => {
  return requestWithPolicy(
    async (signal) => {
      await chatApiClient.delete(`/api/environments/${encodeURIComponent(id)}`, {
        params: { confirm: 'true' },
        signal,
      })
    },
    { retryCount: 0, timeoutMs: 30000 }
  )
}

export const fetchEnvironmentPreviews = async (
  id: string,
  machine = false
): Promise<PreviewGrant[]> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.get<PreviewGrant[]>(
        `/api/environments/${encodeURIComponent(id)}/previews${machine ? '?target_kind=local_host' : ''}`,
        { signal }
      )
      return response.data ?? []
    },
    { retryCount: 1, timeoutMs: 10000 }
  )
}

export const createEnvironmentPreview = async (
  id: string,
  req: CreatePreviewRequest
): Promise<PreviewGrant> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<PreviewGrant>(
        `/api/environments/${encodeURIComponent(id)}/previews`,
        req,
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 15000 }
  )
}

export const revokePreview = async (previewId: string): Promise<void> => {
  return requestWithPolicy(
    async (signal) => {
      await chatApiClient.delete(`/api/environments/previews/${encodeURIComponent(previewId)}`, {
        signal,
      })
    },
    { retryCount: 0, timeoutMs: 10000 }
  )
}

export const mintPreviewOpenTicket = async (previewId: string): Promise<OpenTicketResult> => {
  return requestWithPolicy(
    async (signal) => {
      const response = await chatApiClient.post<OpenTicketResult>(
        `/api/environments/previews/${encodeURIComponent(previewId)}/open-ticket`,
        {},
        { signal }
      )
      return response.data
    },
    { retryCount: 0, timeoutMs: 15000 }
  )
}
